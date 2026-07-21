package bridge

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

// recordingRunner is a SubagentRunner stub for unit tests. It records
// invocations and returns a fixed result, so the nesting cap can be tested
// without spinning up a real engine.
type recordingRunner struct {
	calls int
}

func (r *recordingRunner) Run(ctx context.Context, req SubagentRequest) (*SubagentResult, error) {
	r.calls++
	return &SubagentResult{AssistantText: req.Prompt, StopReason: "end_turn"}, nil
}

// TestCreateSubagentToolDepthGuard verifies the built-in subagent tool refuses
// to spawn a child once the nesting depth exceeds MaxSubagentDepth, and that
// MaxSubagentDepth==0 disables the tool entirely. The recording runner asserts
// the real Run path is never reached once the cap is hit.
func TestCreateSubagentToolDepthGuard(t *testing.T) {
	rec := &recordingRunner{}

	// Cap of 1: depth 0 (top level) may spawn one child at depth 1.
	b := NewBridge(nil, BridgeConfig{Model: "ollama:test", SubagentRunner: rec, MaxSubagentDepth: 1})
	tool := b.createSubagentTool("sess")

	out, err := tool.Handler(context.Background(), map[string]any{"prompt": "go"})
	if err != nil {
		t.Fatalf("depth 0 should be allowed, got error: %v", err)
	}
	if !strings.Contains(out, "go") {
		t.Fatalf("expected the stub result to echo the prompt, got %q", out)
	}
	if rec.calls != 1 {
		t.Fatalf("expected 1 runner call at depth 0, got %d", rec.calls)
	}

	// depth 1 -> child depth 2 exceeds cap of 1: must refuse without calling.
	ctx := agent.WithSubagentDepth(context.Background(), 1)
	_, err = tool.Handler(ctx, map[string]any{"prompt": "go deeper"})
	if err == nil {
		t.Fatal("expected an error at depth 1 (cap 1), got nil")
	}
	if rec.calls != 1 {
		t.Fatalf("runner must not be called when depth is exceeded; calls = %d", rec.calls)
	}

	// Cap of 0 disables the tool entirely; even depth 0 is refused.
	b2 := NewBridge(nil, BridgeConfig{Model: "ollama:test", SubagentRunner: rec, MaxSubagentDepth: 0})
	tool2 := b2.createSubagentTool("sess")
	_, err = tool2.Handler(context.Background(), map[string]any{"prompt": "x"})
	if err == nil {
		t.Fatal("expected an error when MaxSubagentDepth is 0 (disabled), got nil")
	}
}

// TestCreateSubagentToolMissingPrompt asserts the tool rejects an empty prompt
// with a model-facing ToolResultError rather than invoking the runner.
func TestCreateSubagentToolMissingPrompt(t *testing.T) {
	rec := &recordingRunner{}
	b := NewBridge(nil, BridgeConfig{Model: "ollama:test", SubagentRunner: rec, MaxSubagentDepth: 3})
	tool := b.createSubagentTool("sess")

	_, err := tool.Handler(context.Background(), map[string]any{"prompt": ""})
	if err == nil {
		t.Fatal("expected an error for an empty prompt")
	}
	if rec.calls != 0 {
		t.Fatalf("runner must not be called for an empty prompt; calls = %d", rec.calls)
	}
}

// TestSubagentToolTimeoutExempt guards the agent-loop exemption that keeps the
// subagent tool out of the per-call timeout. Without it, a nested subagent
// would inherit the parent's remaining deadline and starve.
func TestSubagentToolTimeoutExempt(t *testing.T) {
	if !agent.IsToolTimeoutExempt("subagent") {
		t.Fatal("subagent must be exempt from the agent per-call timeout")
	}
	if agent.IsToolTimeoutExempt("bash") != true {
		t.Fatal("bash must remain exempt")
	}
	if agent.IsToolTimeoutExempt("edit") {
		t.Fatal("edit must NOT be exempt")
	}
}

// TestDetachedDeadlineCtx asserts the helper gives the child a fresh deadline
// while still propagating parent cancellation.
func TestDetachedDeadlineCtx(t *testing.T) {
	// Parent with a tight deadline should NOT clip the child's fresh 10m budget.
	parent, pcancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer pcancel()

	child := detachedDeadlineCtx(parent, time.Minute)
	if _, ok := child.Deadline(); !ok {
		t.Fatal("child should have its own deadline")
	}
	d, _ := child.Deadline()
	if d.Sub(time.Now()) < time.Second {
		t.Fatal("child deadline should be ~1m, not the parent's 5ms")
	}

	// Cancelling the parent must cancel the child (propagation).
	pcancel()
	select {
	case <-child.Done():
	case <-time.After(time.Second):
		t.Fatal("child was not cancelled when parent was cancelled")
	}
}