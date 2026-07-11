package agent

import (
	"strings"
	"testing"
)

func TestContextManagerEstimateTokens(t *testing.T) {
	cm := NewContextManager(8192)

	// ~3.5 chars per token
	text := "Hello, world!" // 13 chars
	tokens := cm.EstimateTokens(text)

	if tokens < 3 || tokens > 5 {
		t.Errorf("expected 3-5 tokens for %q, got %d", text, tokens)
	}
}

func TestContextManagerTruncateMessages(t *testing.T) {
	cm := NewContextManager(1000) // Small context for testing

	// Create messages that exceed context
	messages := []Message{
		{Role: RoleSystem, Content: "You are a helpful assistant."},
		{Role: RoleUser, Content: "First message with some content."},
		{Role: RoleAssistant, Content: "First response with some content."},
		{Role: RoleUser, Content: "Second message with more content here."},
		{Role: RoleAssistant, Content: "Second response with even more content."},
		{Role: RoleUser, Content: "Third message."},
		{Role: RoleAssistant, Content: "Third response."},
	}

	// No tools for simplicity
	truncated, result := cm.TruncateMessages(messages, nil)

	// Should keep system message and recent messages
	if len(truncated) == 0 {
		t.Error("truncated messages should not be empty")
	}

	// First message should still be system
	if truncated[0].Role != RoleSystem {
		t.Errorf("first message should be system, got %s", truncated[0].Role)
	}

	t.Logf("Result: original=%d, kept=%d, removed=%d, truncated=%v",
		result.Original, result.Kept, result.Removed, result.WasTruncated)
}

func TestContextManagerKeepsToolPairs(t *testing.T) {
	cm := NewContextManager(2000)

	messages := []Message{
		{Role: RoleSystem, Content: "System prompt."},
		{Role: RoleUser, Content: "Do something."},
		{Role: RoleAssistant, Content: "", ToolCalls: []ToolCall{{ID: "1", Name: "test"}}},
		{Role: RoleTool, ToolCallID: "1", Content: "Tool result here."},
		{Role: RoleAssistant, Content: "Done!"},
		{Role: RoleUser, Content: "Another request."},
		{Role: RoleAssistant, Content: "Another response."},
	}

	truncated, result := cm.TruncateMessages(messages, nil)

	// If tool call is kept, its result must be kept too
	hasToolCall := false
	hasToolResult := false
	for _, msg := range truncated {
		if len(msg.ToolCalls) > 0 {
			hasToolCall = true
		}
		if msg.Role == RoleTool {
			hasToolResult = true
		}
	}

	if hasToolCall && !hasToolResult {
		t.Error("tool call kept but tool result was not")
	}
	if hasToolResult && !hasToolCall {
		t.Error("tool result kept but tool call was not")
	}

	t.Logf("Result: kept=%d, hasToolCall=%v, hasToolResult=%v",
		result.Kept, hasToolCall, hasToolResult)
}

func TestSummarizeMessages(t *testing.T) {
	cm := NewContextManager(8192)

	messages := []Message{
		{Role: RoleUser, Content: "I need help implementing a custom agent loop to replace mcphost in my Go project."},
		{Role: RoleAssistant, Content: "I can help you with that. Let me first explore the current codebase to understand how mcphost is integrated."},
		{Role: RoleUser, Content: "The main pain points are that mcphost manages message history internally and I can't control when context gets truncated."},
		{Role: RoleAssistant, Content: "I recommend creating a new internal/agent package with a Provider interface for LLM communication and an Agent struct for loop orchestration."},
		{Role: RoleUser, Content: "That sounds good. Can you implement the Ollama provider first?"},
		{Role: RoleAssistant, Content: "I've created the Ollama provider with Chat and ChatStream methods that handle the /api/chat endpoint."},
	}

	summary := cm.SummarizeMessages(messages)

	t.Logf("Summary: %s", summary)

	// Should produce a non-empty summary
	if summary == "" {
		t.Error("expected non-empty summary")
	}

	// Summary should be shorter than original
	originalLen := 0
	for _, m := range messages {
		originalLen += len(m.Content)
	}
	if len(summary) >= originalLen {
		t.Errorf("summary (%d chars) should be shorter than original (%d chars)", len(summary), originalLen)
	}

	// Summary should contain key concepts (at least some of these)
	keywords := []string{"agent", "mcphost", "provider", "Ollama"}
	found := 0
	for _, kw := range keywords {
		if strings.Contains(strings.ToLower(summary), strings.ToLower(kw)) {
			found++
		}
	}
	if found == 0 {
		t.Errorf("summary should contain at least one key concept, got: %s", summary)
	}
}

func TestCompressToolResult(t *testing.T) {
	cm := NewContextManager(8192)

	// Short result - no compression
	short := "Hello world"
	compressed := cm.CompressToolResult(short, 100)
	if compressed != short {
		t.Errorf("short result should not be compressed")
	}

	// Long result - should be compressed
	long := ""
	for i := 0; i < 1000; i++ {
		long += "This is a line of text that will be repeated many times. "
	}
	compressed = cm.CompressToolResult(long, 100)
	if len(compressed) >= len(long) {
		t.Error("long result should be compressed")
	}
	if len(compressed) > 500 { // 100 tokens * ~3.5 chars + overhead
		t.Errorf("compressed result too long: %d chars", len(compressed))
	}
}

func TestFormatTokenCount(t *testing.T) {
	cases := []struct {
		tokens int
		want   string
	}{
		{12000, "12k+ tokens"},
		{1000, "1k+ tokens"},
		{1999, "1k+ tokens"},
		{999, "999 tokens"},
		{0, "0 tokens"},
	}
	for _, tc := range cases {
		got := formatTokenCount(tc.tokens)
		if got != tc.want {
			t.Errorf("formatTokenCount(%d) = %q, want %q", tc.tokens, got, tc.want)
		}
		// Regression: the old json.Number(string(rune(...))) emitted control
		// characters. The marker must be printable ASCII.
		for _, r := range got {
			if r < 0x20 || r > 0x7e {
				t.Errorf("formatTokenCount(%d) contains non-printable rune %q", tc.tokens, r)
			}
		}
	}
}

// TestCompressPreservesGrepContent verifies that oversized listing-style output
// (grep) is truncated with the real content preserved plus recovery guidance —
// NOT replaced by a bare summary that destroys the matches.
func TestCompressPreservesGrepContent(t *testing.T) {
	cm := NewContextManager(8192)

	var sb strings.Builder
	for i := 0; i < 400; i++ {
		sb.WriteString("internal/agent/agent.go:")
		sb.WriteString("123:")
		sb.WriteString("some matching line of code here\n")
	}
	result := sb.String()

	compressed := cm.CompressToolResultWithName("grep", result, 100)

	if strings.HasPrefix(compressed, "[Summarized]") {
		t.Errorf("grep output should not be destructively summarized: %q", compressed[:60])
	}
	// Real content must survive.
	if !strings.Contains(compressed, "internal/agent/agent.go:123:some matching line") {
		t.Error("expected the head of the real grep content to be preserved")
	}
	// Actionable recovery guidance must be present.
	if !strings.Contains(compressed, "truncated") {
		t.Errorf("expected a truncation notice, got: %q", compressed)
	}
	if !strings.Contains(compressed, "files_with_matches") {
		t.Errorf("expected grep-specific guidance, got tail: %q", compressed[len(compressed)-120:])
	}
	if len(compressed) >= len(result) {
		t.Error("compressed output should be shorter than the original")
	}
}

// TestCompressReportStillSummarized verifies report-style output (git status)
// keeps the genuinely-helpful one-line summary behavior.
func TestCompressReportStillSummarized(t *testing.T) {
	cm := NewContextManager(8192)

	output := `On branch main
Your branch is ahead of 'origin/main' by 2 commits.

Changes to be committed:
        modified:   internal/agent/context.go
        modified:   internal/agent/tool_summary.go

Changes not staged for commit:
        modified:   cmd/ollama-acp-tools/main.go
`

	compressed := cm.CompressToolResultWithName("bash", output, 20)

	if !strings.HasPrefix(compressed, "[Summarized]") {
		t.Errorf("git status should still be summarized, got: %q", compressed)
	}
	if !strings.Contains(compressed, "main") {
		t.Errorf("summary should mention the branch, got: %q", compressed)
	}
}
