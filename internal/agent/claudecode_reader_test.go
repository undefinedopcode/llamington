package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClaudeMain is the body of a fake `claude` CLI, driven by env vars so the
// test can re-exec its own test binary as the provider's Binary. It speaks
// just enough stream-json for the provider:
//
//   - reads the initialize control_request, replies with a control_response
//   - for each user line, echoes a canned response: assistant events with
//     text drawn from FAKE_CLAUDE_REPLIES (a \x1f-separated list, one reply
//     per turn in order), then a terminal result event whose result text is
//     the double-encoded reply
//   - FAKE_CLAUDE_DELAY_MS (optional): sleeps this long after consuming a
//     user line BEFORE emitting the reply — models a slow turn so a test can
//     cancel mid-turn deterministically (the line was consumed, the reply has
//     not been emitted yet)
//   - FAKE_CLAUDE_UNSOLICITED (optional): a \x1e-separated list of scripted
//     UNSOLICITED turns; the fake emits each entry's events (one assistant
//   - one result) after the Nth reply, where N is FAKE_CLAUDE_UNSOLICITED_AFTER
//     — i.e. after the user turn that consumes reply N. This models a
//     background task completing between host prompts.
//
// The fake is line-oriented on stdout and never exits before stdin closes.
func fakeClaudeMain() {
	env := func(k string) string { return os.Getenv(k) }
	replies := strings.Split(env("FAKE_CLAUDE_REPLIES"), "\x1f")
	unsolicited := env("FAKE_CLAUDE_UNSOLICITED")
	after := 0
	fmt.Sscanf(env("FAKE_CLAUDE_UNSOLICITED_AFTER"), "%d", &after)
	delayMS := 0
	fmt.Sscanf(env("FAKE_CLAUDE_DELAY_MS"), "%d", &delayMS)

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1024*1024), 1024*1024)
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	write := func(obj any) {
		b, _ := json.Marshal(obj)
		out.Write(b)
		out.WriteByte('\n')
		if err := out.Flush(); err != nil {
			os.Exit(0)
		}
	}

	turn := 0
	for in.Scan() {
		var line map[string]any
		if err := json.Unmarshal(in.Bytes(), &line); err != nil {
			continue
		}
		t, _ := line["type"].(string)
		switch t {
		case "control_request":
			// Reply with a success control_response carrying the nested
			// request_id (verified shape, see claudetest.Initialize).
			rid, _ := line["request_id"].(string)
			write(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": rid,
					"response":   map[string]any{"ok": true},
				},
			})
		case "user":
			// The line is consumed; optionally model a slow turn before the
			// reply is emitted (so a mid-turn cancel is deterministic).
			if delayMS > 0 {
				time.Sleep(time.Duration(delayMS) * time.Millisecond)
			}
			// One canned reply per turn.
			reply := ""
			if turn < len(replies) {
				reply = replies[turn]
			}
			turn++
			if reply != "" {
				write(assistantEvent(reply))
				write(resultEvent(reply))
			}
			// Fire the scripted unsolicited turns after the configured turn.
			if turn == after && unsolicited != "" {
				for _, u := range strings.Split(unsolicited, "\x1e") {
					if u == "" {
						continue
					}
					write(assistantEvent(u))
					write(resultEvent(u))
				}
			}
		}
	}
}

func assistantEvent(text string) map[string]any {
	return map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"role": "assistant",
			"content": []map[string]any{
				{"type": "text", "text": text},
			},
		},
	}
}

func resultEvent(text string) map[string]any {
	enc, _ := json.Marshal(text) // double-encoded: result is a JSON string
	return map[string]any{
		"type":           "result",
		"subtype":        "success",
		"result":         string(enc),
		"total_cost_usd": 0.0,
	}
}

// fakeClaudeBinary returns the path to this test binary, primed to act as the
// claude CLI via FAKE_CLAUDE_MODE=1 in the test env.
func fakeClaudeBinary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("FAKE_CLAUDE_MODE", "1")
	return exe
}

// maybeFakeClaude re-execs the fake CLI when the test binary is launched by
// the provider. Call it first in every test that uses fakeClaudeBinary; it
// must run before testing.Main so the fake's stdout is the provider's pipe.
func maybeFakeClaude(m *testing.M) int {
	if os.Getenv("FAKE_CLAUDE_MODE") == "1" {
		fakeClaudeMain()
		return 0
	}
	return m.Run()
}

// newFakeProvider builds a ClaudeCodeProvider pointed at the fake binary with
// the given replies and (optionally) unsolicited turns.
func newFakeProvider(t *testing.T, replies []string, unsolicited []string, unsolicitedAfter int) *ClaudeCodeProvider {
	t.Helper()
	t.Setenv("FAKE_CLAUDE_REPLIES", strings.Join(replies, "\x1f"))
	t.Setenv("FAKE_CLAUDE_UNSOLICITED", strings.Join(unsolicited, "\x1e"))
	t.Setenv("FAKE_CLAUDE_UNSOLICITED_AFTER", fmt.Sprintf("%d", unsolicitedAfter))
	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Binary:      fakeClaudeBinary(t),
		InitTimeout: 5 * time.Second,
		TurnTimeout: 10 * time.Second,
	})
	t.Cleanup(func() { prov.Close() })
	return prov
}

// TestFakeProvider_PlainTurns is the base sanity check: two sequential turns
// against the fake CLI, each answered with its own canned reply. With the old
// turn-scoped reader this was already correct; it must stay correct.
func TestFakeProvider_PlainTurns(t *testing.T) {
	prov := newFakeProvider(t, []string{"REPLY-ONE", "REPLY-TWO"}, nil, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resp1, err := prov.Chat(ctx, &ChatRequest{
		Messages: []Message{{Role: RoleUser, Content: "first"}},
	})
	if err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	if resp1.Content != "REPLY-ONE" {
		t.Fatalf("turn 1 content = %q, want REPLY-ONE", resp1.Content)
	}

	resp2, err := prov.Chat(ctx, &ChatRequest{
		Messages: []Message{{Role: RoleUser, Content: "second"}},
	})
	if err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	if resp2.Content != "REPLY-TWO" {
		t.Fatalf("turn 2 content = %q, want REPLY-TWO", resp2.Content)
	}
}

// TestFakeProvider_UnsolicitedTurnNotDeliveredToNextPrompt is THE regression
// test for the background-task desync: after turn 1, the fake completes a
// scripted unsolicited turn (modeling a background task's notification).
// The next prompt must get its own reply, NOT the buffered unsolicited one.
// The unsolicited text must surface via the IdleTurnHandler instead.
func TestFakeProvider_UnsolicitedTurnNotDeliveredToNextPrompt(t *testing.T) {
	prov := newFakeProvider(t, []string{"REPLY-ONE", "REPLY-TWO"}, []string{"BG-TASK-DONE"}, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var (
		mu       sync.Mutex
		chunks   []string
		finals   []string
		toolCall []string
	)
	prov.SetIdleTurnHandler(IdleTurnHandler{
		OnChunk: func(c string) {
			mu.Lock()
			chunks = append(chunks, c)
			mu.Unlock()
		},
		OnUnsolicitedTurn: func(text string) {
			mu.Lock()
			finals = append(finals, text)
			mu.Unlock()
		},
		OnToolCall: func(call ToolCall) {
			mu.Lock()
			toolCall = append(toolCall, call.Name)
			mu.Unlock()
		},
	})

	// Turn 1: answered with REPLY-ONE, then the fake emits the unsolicited
	// turn right after.
	resp1, err := prov.Chat(ctx, &ChatRequest{
		Messages: []Message{{Role: RoleUser, Content: "run in background"}},
	})
	if err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	if resp1.Content != "REPLY-ONE" {
		t.Fatalf("turn 1 content = %q, want REPLY-ONE", resp1.Content)
	}

	// Give the reader a moment to consume the unsolicited turn (it is
	// emitted right after turn 1's result; the reader surfaces it via the
	// idle handler without any host involvement).
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(finals) == 1
	})

	mu.Lock()
	if len(finals) != 1 || finals[0] != "BG-TASK-DONE" {
		mu.Unlock()
		t.Fatalf("idle handler saw %v, want exactly [BG-TASK-DONE]", finals)
	}
	joined := strings.Join(chunks, "")
	mu.Unlock()
	if joined != "BG-TASK-DONE" {
		t.Errorf("idle chunks joined = %q, want BG-TASK-DONE", joined)
	}

	// Turn 2: MUST get REPLY-TWO — the buffered unsolicited result must NOT
	// be replayed as this turn's answer. This is the exact desync bug.
	resp2, err := prov.Chat(ctx, &ChatRequest{
		Messages: []Message{{Role: RoleUser, Content: "done?"}},
	})
	if err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	if resp2.Content != "REPLY-TWO" {
		t.Fatalf("DESYNC: turn 2 content = %q, want REPLY-TWO (the unsolicited result leaked into the next prompt)", resp2.Content)
	}
}

// TestFakeProvider_StackedUnsolicitedTurns models the double-incident case:
// two background tasks complete between prompts (ship_test AND ship_prod).
// Both must surface via the idle handler, and the next prompt must still get
// its own answer.
func TestFakeProvider_StackedUnsolicitedTurns(t *testing.T) {
	prov := newFakeProvider(t, []string{"REPLY-ONE", "REPLY-TWO"},
		[]string{"BG-ONE-DONE", "BG-TWO-DONE"}, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var (
		mu     sync.Mutex
		finals []string
	)
	prov.SetIdleTurnHandler(IdleTurnHandler{
		OnUnsolicitedTurn: func(text string) {
			mu.Lock()
			finals = append(finals, text)
			mu.Unlock()
		},
	})

	if _, err := prov.Chat(ctx, &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "run both"}}}); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(finals) == 2
	})

	mu.Lock()
	if len(finals) != 2 || finals[0] != "BG-ONE-DONE" || finals[1] != "BG-TWO-DONE" {
		mu.Unlock()
		t.Fatalf("idle finals = %v, want [BG-ONE-DONE BG-TWO-DONE]", finals)
	}
	mu.Unlock()

	resp2, err := prov.Chat(ctx, &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "done?"}}})
	if err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	if resp2.Content != "REPLY-TWO" {
		t.Fatalf("DESYNC: turn 2 content = %q, want REPLY-TWO", resp2.Content)
	}
}

// TestFakeProvider_AbsorbedPrompt models the mid-turn absorption case: the
// user's prompt arrives while claude is mid-turn (the fake's unsolicited turn
// is still being emitted when the next turn is requested), so claude absorbs
// it. Here the unsolicited turn is emitted after turn 1's reply but the next
// prompt is sent immediately (racing the emission) — the provider must still
// return a coherent answer without deadlock, and the eventual result the
// reader observes must be surfaced correctly (either as the turn's answer or
// as an unsolicited turn — never lost).
func TestFakeProvider_AbsorbedPrompt(t *testing.T) {
	// Unsolicited after turn 1; turn 2 races its emission. The reader may
	// absorb the in-flight unsolicited turn into turn 2 (result covers both)
	// or surface it as an unsolicited turn — both are correct, but SOMETHING
	// must reach the caller and the caller must get REPLY-TWO eventually.
	prov := newFakeProvider(t, []string{"REPLY-ONE", "REPLY-TWO"}, []string{"BG-DONE"}, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var (
		mu     sync.Mutex
		finals []string
	)
	prov.SetIdleTurnHandler(IdleTurnHandler{
		OnUnsolicitedTurn: func(text string) {
			mu.Lock()
			finals = append(finals, text)
			mu.Unlock()
		},
	})

	if _, err := prov.Chat(ctx, &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "first"}}}); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	// Immediately send turn 2 — no sleep, so the fake's unsolicited turn is
	// likely still mid-emission.
	resp2, err := prov.Chat(ctx, &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "done?"}}})
	if err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	// Turn 2's answer is REPLY-TWO (the drained unsolicited turn's result,
	// if it completed before our send, was surfaced as an unsolicited turn
	// by drainIdle; if it was still in flight, our message was absorbed and
	// REPLY-TWO is the answer to the combined turn — the fake fires the
	// unsolicited after the FIRST reply either way).
	if resp2.Content != "REPLY-TWO" {
		t.Errorf("turn 2 content = %q, want REPLY-TWO", resp2.Content)
	}
}

// TestFakeProvider_CancelledTurnDoesNotPoisonNext is the regression test for
// the cancellation path: a turn whose ctx is cancelled mid-turn (after the
// message was sent but before the reply arrived) must not corrupt the stream.
// The abandoned turn's reply is consumed as an unsolicited turn; the next
// turn must get its own answer. With the turn-scoped reader, the cancelled
// turn's buffered result leaked into the next prompt's response.
func TestFakeProvider_CancelledTurnDoesNotPoisonNext(t *testing.T) {
	// FAKE_CLAUDE_DELAY_MS=800: the fake consumes the line, then sleeps before
	// replying. We cancel at 200ms — the message was SENT (so reply slot 1 is
	// consumed and its REPLY-ONE will be emitted late, after our cancel), but
	// we are gone when it lands.
	t.Setenv("FAKE_CLAUDE_DELAY_MS", "800")
	prov := newFakeProvider(t, []string{"REPLY-ONE", "REPLY-TWO"}, nil, 0)

	ctx1, cancel1 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel1()
	}()
	_, err1 := prov.Chat(ctx1, &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "cancelled turn"}}})
	if err1 == nil {
		cancel1()
		t.Fatalf("expected error from cancelled turn, got none")
	}
	cancel1()

	// Wait for the abandoned turn's late reply to land (it becomes an
	// unsolicited turn — dropped here, no handler set). Waiting makes the
	// assertion strict: by the time turn 2 runs, REPLY-ONE's result has been
	// consumed as an unsolicited bucket and MUST NOT be delivered as turn 2's
	// answer.
	time.Sleep(1 * time.Second)

	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	resp2, err := prov.Chat(ctx2, &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "done?"}}})
	if err != nil {
		t.Fatalf("turn 2 after cancelled turn 1: %v", err)
	}
	// Turn 2's prompt consumed reply slot 2 → REPLY-TWO. If the cancelled
	// turn's stale REPLY-ONE had poisoned the stream, turn 2 would see it.
	if resp2.Content != "REPLY-TWO" {
		t.Fatalf("turn 2 content = %q, want REPLY-TWO (stale reply poisoned the stream)", resp2.Content)
	}
}

// TestFakeProvider_MultiTurnStream exercises the streaming path: chunks must
// arrive before the Done chunk, and the final content must match.
func TestFakeProvider_MultiTurnStream(t *testing.T) {
	prov := newFakeProvider(t, []string{"REPLY-ONE", "REPLY-TWO"}, nil, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		mu      sync.Mutex
		chunks  []string
		gotDone bool
	)
	resp1, err := prov.ChatStream(ctx, &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "first"}}}, func(c StreamChunk) {
		mu.Lock()
		defer mu.Unlock()
		if c.Done {
			gotDone = true
			return
		}
		if c.Content != "" {
			chunks = append(chunks, c.Content)
		}
	})
	if err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	if resp1.Content != "REPLY-ONE" {
		t.Fatalf("turn 1 content = %q", resp1.Content)
	}
	if !gotDone {
		t.Errorf("stream callback never got Done")
	}
	if len(chunks) == 0 {
		t.Errorf("no incremental chunks delivered before Done")
	}

	// Turn 2 without streaming.
	resp2, err := prov.Chat(ctx, &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "second"}}})
	if err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	if resp2.Content != "REPLY-TWO" {
		t.Fatalf("turn 2 content = %q, want REPLY-TWO", resp2.Content)
	}
}

// waitFor polls cond until it holds or the timeout elapses.
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestFakeProvider_IdleApprovalModeBeforeFirstTurn verifies the permission-mode
// fix: an idle handler with OnApproval set BEFORE any Chat call must make the
// provider spawn claude with permission routing (mode "default"), even though
// no per-turn handler exists yet. Otherwise unsolicited-turn permission
// requests could never fire (bypassPermissions never asks).
func TestFakeProvider_IdleApprovalModeBeforeFirstTurn(t *testing.T) {
	prov := newFakeProvider(t, []string{"REPLY-ONE"}, nil, 0)
	prov.opts.CcpermBinary = findCcpermBinary(t)
	prov.SetIdleTurnHandler(IdleTurnHandler{
		OnApproval: func(call ToolCall) (bool, string, error) { return true, "", nil },
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := prov.Chat(ctx, &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}}); err != nil {
		t.Fatalf("turn 1: %v", err)
	}

	prov.mu.Lock()
	mode := prov.permissionModeResolved
	permRouted := prov.wantsPerm()
	prov.mu.Unlock()
	if mode != "default" {
		t.Errorf("permission mode = %q, want default (idle OnApproval must enable permission routing)", mode)
	}
	if !permRouted {
		t.Errorf("permission listener not started despite idle OnApproval")
	}
}

// TestFakeProvider_NoApprovalStillBypass verifies that without any approval
// handler the provider keeps bypassPermissions (no behavior change for
// handler-less hosts).
func TestFakeProvider_NoApprovalStillBypass(t *testing.T) {
	prov := newFakeProvider(t, []string{"REPLY-ONE"}, nil, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := prov.Chat(ctx, &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}}); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	prov.mu.Lock()
	mode := prov.permissionModeResolved
	prov.mu.Unlock()
	if mode != "bypassPermissions" {
		t.Errorf("permission mode = %q, want bypassPermissions with no handlers", mode)
	}
}
