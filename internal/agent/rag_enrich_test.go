package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// capturingProvider records every ChatRequest it receives (deep-copying the
// messages so later mutations to the agent's slice can't retroactively change
// what we captured) and replays a fixed script of responses.
type capturingProvider struct {
	responses []ChatResponse
	idx       int
	requests  [][]Message
}

func (p *capturingProvider) Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
	snapshot := make([]Message, len(req.Messages))
	copy(snapshot, req.Messages)
	p.requests = append(p.requests, snapshot)

	if p.idx >= len(p.responses) {
		return &ChatResponse{Content: "done", FinishReason: "stop"}, nil
	}
	resp := p.responses[p.idx]
	p.idx++
	return &resp, nil
}

func (p *capturingProvider) ChatStream(ctx context.Context, req *ChatRequest, cb StreamCallback) (*ChatResponse, error) {
	return p.Chat(ctx, req)
}

// lastUserMessage returns the content of the final user-role message in a
// captured request. The enriched user message is what we assert on.
func lastUserMessage(t *testing.T, msgs []Message) string {
	t.Helper()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleUser {
			return msgs[i].Content
		}
	}
	t.Fatalf("no user message in request: %+v", msgs)
	return ""
}

// firstUserMessage returns the content of the first user-role message. Across a
// tool-call loop the enriched prompt stays the first (and only) user turn while
// tool results are appended after it.
func firstUserMessage(t *testing.T, msgs []Message) string {
	t.Helper()
	for i := range msgs {
		if msgs[i].Role == RoleUser {
			return msgs[i].Content
		}
	}
	t.Fatalf("no user message in request: %+v", msgs)
	return ""
}

func newEnrichAgent(p Provider, rag, mem string) *Agent {
	opts := []Option{WithModel("test")}
	if rag != "" {
		opts = append(opts, WithRAG(func(ctx context.Context, prompt string, topK int) string {
			return rag
		}, 3))
	}
	if mem != "" {
		opts = append(opts, WithMemory(func(ctx context.Context, prompt string, topK int) string {
			return mem
		}, 3))
	}
	return New(p, opts...)
}

// TestEnrichedMessageStableAcrossToolLoop verifies the core RAG-3 fix: the
// enriched user message sent on iteration 1 (before any tool result) is byte
// identical to the user message sent on iteration 2 (after tool results). The
// old code only prefixed the last message when it was a user message, so the
// RAG context vanished from iteration 2 onward and the user turn's bytes
// changed mid-conversation.
func TestEnrichedMessageStableAcrossToolLoop(t *testing.T) {
	toolArgs, _ := json.Marshal(map[string]any{})
	provider := &capturingProvider{
		responses: []ChatResponse{
			{ToolCalls: []ToolCall{{ID: "c1", Name: "probe", Args: toolArgs}}, FinishReason: "tool_calls"},
			{Content: "final", FinishReason: "stop"},
		},
	}

	params, _ := json.Marshal(map[string]any{"type": "object"})
	tools := []Tool{{
		Name:        "probe",
		Description: "probe",
		Parameters:  params,
		Handler:     func(ctx context.Context, args map[string]any) (string, error) { return "probe-result", nil },
	}}

	ag := newEnrichAgent(provider, "RAG-FACTS", "MEM-FACTS")
	ag.tools = tools

	prompt := "This is a sufficiently long prompt to pass the length gate."
	if _, err := ag.Run(context.Background(), prompt, nil, nil); err != nil {
		t.Fatalf("run: %v", err)
	}

	if len(provider.requests) != 2 {
		t.Fatalf("expected 2 requests (tool loop), got %d", len(provider.requests))
	}

	// The enriched prompt is the first user turn in both requests.
	first := firstUserMessage(t, provider.requests[0])
	second := firstUserMessage(t, provider.requests[1])

	if first != second {
		t.Fatalf("user message differs between iterations:\niter1=%q\niter2=%q", first, second)
	}
	if !strings.Contains(first, "<context>\nRAG-FACTS\n</context>") {
		t.Errorf("iteration 1 missing RAG context block: %q", first)
	}
	if !strings.Contains(first, "<memories>\nMEM-FACTS\n</memories>") {
		t.Errorf("iteration 1 missing memories block: %q", first)
	}
	if !strings.Contains(second, "RAG-FACTS") || !strings.Contains(second, "MEM-FACTS") {
		t.Errorf("iteration 2 lost grounding after tool result: %q", second)
	}
	if !strings.HasSuffix(first, prompt) {
		t.Errorf("enriched message should end with the raw prompt: %q", first)
	}

	// The second request must carry the tool result AFTER the enriched user
	// turn (sanity check that iteration 2 really is post-tool-call).
	last := provider.requests[1][len(provider.requests[1])-1]
	if last.Role != RoleTool || last.Content != "probe-result" {
		t.Errorf("expected iteration 2 to end with tool result, got role=%s content=%q", last.Role, last.Content)
	}
}

// TestNoRePrefixingOnSubsequentRun verifies that a second Run does not stack a
// second <context> block onto the first turn, and that the stored history holds
// exactly one enriched copy per user turn (the prefix is baked in once).
func TestNoRePrefixingOnSubsequentRun(t *testing.T) {
	provider := &capturingProvider{
		responses: []ChatResponse{
			{Content: "r1", FinishReason: "stop"},
			{Content: "r2", FinishReason: "stop"},
		},
	}
	ag := newEnrichAgent(provider, "RAG-FACTS", "")

	long := "First long enough prompt to pass the length gate please."
	if _, err := ag.Run(context.Background(), long, nil, nil); err != nil {
		t.Fatalf("run1: %v", err)
	}
	long2 := "Second long enough prompt to pass the length gate please."
	if _, err := ag.Run(context.Background(), long2, nil, nil); err != nil {
		t.Fatalf("run2: %v", err)
	}

	// The first user turn, as seen in the SECOND request, must be unchanged
	// from the first request — no additional prefix stacked on.
	firstTurnReq1 := firstUserMessage(t, provider.requests[0])
	firstTurnReq2 := firstUserMessage(t, provider.requests[1])
	if firstTurnReq1 != firstTurnReq2 {
		t.Fatalf("first user turn mutated across runs:\nrun1=%q\nrun2=%q", firstTurnReq1, firstTurnReq2)
	}
	if strings.Count(firstTurnReq2, "<context>") != 1 {
		t.Errorf("first turn should have exactly one <context> block, got %d: %q",
			strings.Count(firstTurnReq2, "<context>"), firstTurnReq2)
	}

	// The stored history should contain two enriched user turns, each with
	// exactly one <context> block.
	userTurns := 0
	for _, m := range ag.Messages() {
		if m.Role == RoleUser {
			userTurns++
			if strings.Count(m.Content, "<context>") != 1 {
				t.Errorf("stored user turn has %d context blocks: %q",
					strings.Count(m.Content, "<context>"), m.Content)
			}
		}
	}
	if userTurns != 2 {
		t.Errorf("expected 2 stored user turns, got %d", userTurns)
	}
}

// TestShortPromptSkipsEnrichment guards the length gate: prompts under 32 chars
// get no RAG/memory query and thus no prefix.
func TestShortPromptSkipsEnrichment(t *testing.T) {
	provider := &capturingProvider{responses: []ChatResponse{{Content: "hi", FinishReason: "stop"}}}
	ag := newEnrichAgent(provider, "RAG-FACTS", "MEM-FACTS")

	if _, err := ag.Run(context.Background(), "Hi", nil, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	got := lastUserMessage(t, provider.requests[0])
	if got != "Hi" {
		t.Errorf("short prompt should not be enriched, got %q", got)
	}
}

// TestTruncationPreservesEnrichment verifies that when TruncateMessages runs,
// the enriched user turn is treated like any user message — its <context>
// prefix survives into the request sent to the provider (nothing special-cases
// user-message content during truncation).
func TestTruncationPreservesEnrichment(t *testing.T) {
	provider := &capturingProvider{responses: []ChatResponse{{Content: "ok", FinishReason: "stop"}}}

	// Context sized so the budget (numCtx*0.75 - reserveForReply) comfortably
	// holds the recent enriched turn but not the bulky prior history, forcing
	// truncation to drop old turns while keeping the most recent user message
	// (carrying its prefix) from the end.
	ag := newEnrichAgent(provider, "RAG-FACTS", "")
	ag.numCtx = 8000
	ag.contextManager = NewContextManager(8000)

	// Seed bulky prior history so there is plenty to truncate away.
	for i := 0; i < 6; i++ {
		ag.messages = append(ag.messages,
			Message{Role: RoleUser, Content: strings.Repeat("old user filler ", 200)},
			Message{Role: RoleAssistant, Content: strings.Repeat("old assistant filler ", 200)},
		)
	}

	prompt := "A fresh prompt long enough to pass the RAG length gate here."
	if _, err := ag.Run(context.Background(), prompt, nil, nil); err != nil {
		t.Fatalf("run: %v", err)
	}

	// Confirm truncation actually engaged (the request must be smaller than the
	// seeded history and carry the summary notice), so this genuinely exercises
	// the truncation path rather than passing on a no-op.
	sent := provider.requests[0]
	if len(sent) >= len(ag.messages) {
		t.Fatalf("expected truncation to shrink the request (%d) below stored history (%d)",
			len(sent), len(ag.messages))
	}
	sawSummary := false
	for _, m := range sent {
		if strings.Contains(m.Content, "Earlier conversation summary") {
			sawSummary = true
		}
	}
	if !sawSummary {
		t.Errorf("expected a truncation summary notice in the sent request")
	}

	got := lastUserMessage(t, sent)
	if !strings.Contains(got, "<context>\nRAG-FACTS\n</context>") {
		t.Errorf("enrichment lost through truncation: %q", got)
	}
	if !strings.HasSuffix(got, prompt) {
		t.Errorf("enriched prompt should end with raw prompt, got %q", got)
	}
}
