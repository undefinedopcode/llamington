package agent

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestClaudeCodeProvider_TurnContextCancelledBetweenTurns is the regression test
// for the connection-drop bug: the claude stream-json subprocess is long-lived
// and reused across turns, but each turn's prompt context is cancelled at the
// end of session.Prompt (defer cancel()). If the subprocess were started with
// exec.CommandContext(turnCtx, …) — as it originally was — cancelling turn 1's
// context would SIGKILL claude, and turn 2 would read EOF / broken pipe.
//
// This test reproduces that exact pattern: it calls Chat with a cancellable
// context, cancels it after turn 1 completes (mimicking session.Prompt's defer
// cancel()), then issues turn 2 with a fresh context. It must succeed. With the
// bug present, turn 2 fails with "broken pipe" or "EOF".
func TestClaudeCodeProvider_TurnContextCancelledBetweenTurns(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude not found: %v", err)
	}

	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:         true,
		InitTimeout:  20 * time.Second,
		TurnTimeout:  60 * time.Second,
	})
	defer prov.Close()

	// Turn 1: use a per-turn cancellable context, like session.Prompt does.
	turn1Ctx, cancel1 := context.WithCancel(context.Background())
	resp1, err := prov.Chat(turn1Ctx, &ChatRequest{
		Model:    "claude:",
		Messages: []Message{{Role: RoleUser, Content: "Remember the secret word ZEPLYNX. Reply only with OK."}},
	})
	if err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	t.Logf("turn 1 content: %q", resp1.Content)
	// Mimic session.Prompt's `defer cancel()` — this is the trigger: with the
	// bug, this killed the claude subprocess.
	cancel1()
	// Let os/exec's context-cancel handler run.
	time.Sleep(300 * time.Millisecond)

	// Turn 2: fresh context. Must NOT get EOF/broken pipe.
	turn2Ctx, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	resp2, err := prov.Chat(turn2Ctx, &ChatRequest{
		Model:    "claude:",
		Messages: []Message{{Role: RoleUser, Content: "What was the secret word I just told you? Reply with only that word."}},
	})
	if err != nil {
		t.Fatalf("turn 2 (after cancelling turn 1 ctx): %v", err)
	}
	t.Logf("turn 2 content: %q", resp2.Content)
	if !strings.Contains(strings.ToUpper(resp2.Content), "ZEPLYNX") {
		t.Errorf("turn 2 did not recall the secret word: %q", resp2.Content)
	}
}

// TestClaudeCodeProvider_MultiTurnStreamPerm verifies the streaming path with the
// permission bridge active survives two turns — the production wiring (the
// bridge always sets OnApproval via callbacks.OnToolApproval).
func TestClaudeCodeProvider_MultiTurnStreamPerm(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude not found: %v", err)
	}
	ccpermBin := findCcpermBinary(t)

	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:            true,
		InitTimeout:     20 * time.Second,
		TurnTimeout:     60 * time.Second,
		PartialMessages: true,
		CcpermBinary:    ccpermBin,
	})
	defer prov.Close()

	var mu sync.Mutex
	var approvals []ToolCall
	prov.SetToolEventHandler(ToolEventHandler{
		OnApproval: func(call ToolCall) (bool, string, error) {
			mu.Lock()
			approvals = append(approvals, call)
			mu.Unlock()
			return true, "", nil
		},
	})

	// Mimic the bridge: a large system prompt via the leading RoleSystem msg.
	bigSP := strings.Repeat("You are a helpful coding assistant. ", 450)

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()

	resp1, err := prov.ChatStream(ctx, &ChatRequest{
		Model: "claude:",
		Messages: []Message{
			{Role: RoleSystem, Content: bigSP},
			{Role: RoleUser, Content: "Remember the secret word ZEPHYR. Reply only with OK."},
		},
	}, func(c StreamChunk) {})
	if err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	t.Logf("turn 1 content: %q", resp1.Content)

	resp2, err := prov.ChatStream(ctx, &ChatRequest{
		Model: "claude:",
		Messages: []Message{
			{Role: RoleSystem, Content: bigSP},
			{Role: RoleUser, Content: "What was the secret word I just told you? Reply with only that word."},
		},
	}, func(c StreamChunk) {})
	if err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	t.Logf("turn 2 content: %q", resp2.Content)
	if !strings.Contains(strings.ToUpper(resp2.Content), "ZEPHYR") {
		t.Errorf("turn 2 did not recall: %q", resp2.Content)
	}
}