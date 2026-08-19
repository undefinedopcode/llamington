package bridge

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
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

// blockingRunner is a SubagentRunner stub that blocks until release is closed,
// then records the call. It lets tests verify the background path returns
// immediately while the child is still running.
type blockingRunner struct {
	mu      sync.Mutex
	calls   int
	release chan struct{}
	done    chan struct{}
	result  *SubagentResult
}

func newBlockingRunner() *blockingRunner {
	return &blockingRunner{
		release: make(chan struct{}),
		done:    make(chan struct{}),
		result:  &SubagentResult{AssistantText: "child done", StopReason: "end_turn"},
	}
}

func (r *blockingRunner) Run(ctx context.Context, req SubagentRequest) (*SubagentResult, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	select {
	case <-r.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	close(r.done)
	return r.result, nil
}

// recordingEnqueue is a stub EnqueueFunc that records deliveries.
type recordingEnqueue struct {
	mu       sync.Mutex
	delivers []struct{ sessionID, prompt, policy string }
}

func (e *recordingEnqueue) enqueue(ctx context.Context, sessionID, prompt, policy string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.delivers = append(e.delivers, struct{ sessionID, prompt, policy string }{sessionID, prompt, policy})
	return "queued", nil
}

func (e *recordingEnqueue) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.delivers)
}

func (e *recordingEnqueue) last() (string, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.delivers) == 0 {
		return "", ""
	}
	d := e.delivers[len(e.delivers)-1]
	return d.sessionID, d.prompt
}

// TestSubagentBackgroundReturnsImmediately verifies that background=true makes
// the tool return an ack with a task_id right away, without waiting for the
// child to finish. The child runner blocks until released; the tool must have
// already returned by then.
func TestSubagentBackgroundReturnsImmediately(t *testing.T) {
	runner := newBlockingRunner()
	ens := &recordingEnqueue{}
	b := NewBridge(nil, BridgeConfig{
		Model:           "ollama:test",
		SubagentRunner:  runner,
		MaxSubagentDepth: 3,
		EnqueueFunc:     ens.enqueue,
	})
	tool := b.createSubagentTool("parent-sess")

	start := time.Now()
	out, err := tool.Handler(context.Background(), map[string]any{
		"prompt":     "explore the repo",
		"background":  true,
	})
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("background subagent should not error, got: %v", err)
	}
	// The blocking runner hasn't been released, so if we got here at all the
	// tool returned without waiting. Still, assert it was fast.
	if elapsed > time.Second {
		t.Fatalf("background subagent should return immediately, took %v", elapsed)
	}
	if !strings.Contains(out, "task_id") {
		t.Fatalf("background ack should contain task_id, got: %q", out)
	}
	if !strings.Contains(out, "running") {
		t.Fatalf("background ack should report running status, got: %q", out)
	}

	// The child should have been called (goroutine launched) but not finished.
	// The goroutine may not have called Run yet, so poll briefly for the call.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runner.mu.Lock()
		calls := runner.calls
		runner.mu.Unlock()
		if calls >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	runner.mu.Lock()
	calls := runner.calls
	runner.mu.Unlock()
	if calls != 1 {
		t.Fatalf("runner should have been called once, got %d", calls)
	}
	// No notification yet — the child is still blocked.
	if got := ens.count(); got != 0 {
		t.Fatalf("no notification expected before child completes, got %d", got)
	}

	// Release the child and wait for it to finish + notify.
	close(runner.release)
	select {
	case <-runner.done:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not complete after release")
	}
	// The notify happens after Run returns, in the same goroutine. Give it a
	// moment to deliver.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ens.count() >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := ens.count(); got != 1 {
		t.Fatalf("expected 1 notification on completion, got %d", got)
	}
	sid, prompt := ens.last()
	if sid != "parent-sess" {
		t.Errorf("notification sessionID = %q, want parent-sess", sid)
	}
	if !strings.Contains(prompt, "Subagent notification") {
		t.Errorf("notification should be a subagent notification, got: %s", prompt)
	}
	if !strings.Contains(prompt, "child done") {
		t.Errorf("notification should contain the child's assistant text, got: %s", prompt)
	}
}

// TestSubagentBackgroundNoEnqueue verifies that background=true without an
// EnqueueFunc returns a model-facing error rather than silently falling back
// to blocking or dropping the result.
func TestSubagentBackgroundNoEnqueue(t *testing.T) {
	runner := newBlockingRunner()
	b := NewBridge(nil, BridgeConfig{
		Model:            "ollama:test",
		SubagentRunner:   runner,
		MaxSubagentDepth: 3,
		// No EnqueueFunc — notifications not configured.
	})
	tool := b.createSubagentTool("parent-sess")

	_, err := tool.Handler(context.Background(), map[string]any{
		"prompt":    "go",
		"background": true,
	})
	if err == nil {
		t.Fatal("expected an error for background=true without EnqueueFunc")
	}
	// The runner must not have been called.
	runner.mu.Lock()
	calls := runner.calls
	runner.mu.Unlock()
	if calls != 0 {
		t.Fatalf("runner must not be called when notifications are unconfigured; calls = %d", calls)
	}
	// Clean up the unused release channel so the blockingRunner doesn't leak.
	close(runner.release)
}

// TestSubagentForegroundStillBlocks verifies that background=false (the
// default) still uses the synchronous blocking path and returns the digest
// directly. This guards against the background branch accidentally swallowing
// the foreground path.
func TestSubagentForegroundStillBlocks(t *testing.T) {
	rec := &recordingRunner{}
	ens := &recordingEnqueue{}
	b := NewBridge(nil, BridgeConfig{
		Model:            "ollama:test",
		SubagentRunner:   rec,
		MaxSubagentDepth: 3,
		EnqueueFunc:      ens.enqueue,
	})
	tool := b.createSubagentTool("parent-sess")

	out, err := tool.Handler(context.Background(), map[string]any{
		"prompt":    "hello",
		"background": false,
	})
	if err != nil {
		t.Fatalf("foreground subagent should not error, got: %v", err)
	}
	// Foreground returns the JSON-marshalled SubagentResult, which the
	// recordingRunner echoes as the assistant text.
	if !strings.Contains(out, "hello") {
		t.Fatalf("foreground result should contain the echoed prompt, got: %q", out)
	}
	// No notification should be delivered in foreground mode.
	if got := ens.count(); got != 0 {
		t.Fatalf("foreground subagent must not notify, got %d deliveries", got)
	}
	if rec.calls != 1 {
		t.Fatalf("runner should have been called once, got %d", rec.calls)
	}
}

// TestSubagentResultToolRetrievesFullResult verifies that after a background
// subagent completes, the subagent_result tool returns the FULL result
// (untruncated assistant text), not just the 1500-char digest from the
// notification. This is the regression guard for the friction the user hit:
// having to parse transcript JSONL to recover a long writeup.
func TestSubagentResultToolRetrievesFullResult(t *testing.T) {
	runner := newBlockingRunner()
	// A long assistant text that exceeds the 1500-char notification clamp.
	longText := strings.Repeat("the quick brown fox. ", 200) // ~4400 chars
	runner.result = &SubagentResult{AssistantText: longText, StopReason: "end_turn"}
	ens := &recordingEnqueue{}
	b := NewBridge(nil, BridgeConfig{
		Model:            "ollama:test",
		SubagentRunner:   runner,
		MaxSubagentDepth: 3,
		EnqueueFunc:      ens.enqueue,
	})
	spawn := b.createSubagentTool("parent-sess")
	resTool := b.createSubagentResultTool("parent-sess")

	// Launch the background subagent and extract the task id.
	out, err := spawn.Handler(context.Background(), map[string]any{
		"prompt":    "write a long essay",
		"background": true,
	})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	var ack struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal([]byte(out), &ack); err != nil || ack.TaskID == "" {
		t.Fatalf("could not parse task_id from ack %q: %v", out, err)
	}

	// Before release: the result is not yet available.
	pre, _ := resTool.Handler(context.Background(), map[string]any{"task_id": ack.TaskID})
	if strings.Contains(pre, longText) {
		t.Fatal("result should not be available before the child completes")
	}
	if !strings.Contains(pre, "running or unknown") {
		t.Fatalf("pre-completion result should say running/unknown, got: %q", pre)
	}

	// Release the child and wait for completion + notification.
	close(runner.release)
	select {
	case <-runner.done:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not complete after release")
	}
	// Wait for the notification (which fires after storeSubagentResult).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ens.count() >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ens.count() != 1 {
		t.Fatalf("expected 1 notification, got %d", ens.count())
	}

	// Now the subagent_result tool must return the FULL text.
	got, err := resTool.Handler(context.Background(), map[string]any{"task_id": ack.TaskID})
	if err != nil {
		t.Fatalf("subagent_result: %v", err)
	}
	if !strings.Contains(got, longText) {
		// Find how much of the text IS present to diagnose truncation.
		t.Fatalf("subagent_result should return the FULL assistant text (%d chars), but it was truncated (got %d chars)", len(longText), len(got))
	}
	if !strings.Contains(got, `"status": "completed"`) {
		t.Errorf("result should report completed status, got: %q", got)
	}
	// The notification, by contrast, must be truncated.
	_, notif := ens.last()
	if strings.Contains(notif, longText) {
		t.Error("notification should NOT contain the full text (it must be truncated)")
	}
	if !strings.Contains(notif, "subagent_result") {
		t.Error("notification should point the model at the subagent_result tool")
	}
}

// TestSubagentResultToolUnknownID verifies the tool handles an unknown or
// evicted task id gracefully (returns running/unknown, not an error).
func TestSubagentResultToolUnknownID(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{
		Model:            "ollama:test",
		SubagentRunner:   newBlockingRunner(),
		MaxSubagentDepth: 3,
	})
	resTool := b.createSubagentResultTool("parent-sess")
	out, err := resTool.Handler(context.Background(), map[string]any{"task_id": "sa_deadbeef"})
	if err != nil {
		t.Fatalf("unknown id should not error, got: %v", err)
	}
	if !strings.Contains(out, "running or unknown") {
		t.Fatalf("unknown id should report running/unknown, got: %q", out)
	}
}

// TestSubagentResultToolMissingID verifies the tool requires a task_id.
func TestSubagentResultToolMissingID(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{
		Model:            "ollama:test",
		SubagentRunner:   newBlockingRunner(),
		MaxSubagentDepth: 3,
	})
	resTool := b.createSubagentResultTool("parent-sess")
	out, _ := resTool.Handler(context.Background(), map[string]any{})
	if !strings.Contains(out, "task_id is required") {
		t.Fatalf("missing id should error, got: %q", out)
	}
}

// TestSubagentResultRegistryEviction verifies the registry evicts the oldest
// entry when at capacity, so a long-lived session can't leak. With a tiny cap
// (set directly), storing cap+1 entries evicts the first.
func TestSubagentResultRegistryEviction(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{
		Model:            "ollama:test",
		SubagentRunner:   newBlockingRunner(),
		MaxSubagentDepth: 3,
	})
	b.subagentResultsMax = 2
	b.storeSubagentResult("sa_1", "p1", &SubagentResult{AssistantText: "r1"}, nil)
	b.storeSubagentResult("sa_2", "p2", &SubagentResult{AssistantText: "r2"}, nil)
	b.storeSubagentResult("sa_3", "p3", &SubagentResult{AssistantText: "r3"}, nil)
	// sa_1 should be evicted (oldest); sa_2 and sa_3 present.
	if b.getSubagentResult("sa_1") != nil {
		t.Error("sa_1 should have been evicted")
	}
	if b.getSubagentResult("sa_2") == nil || b.getSubagentResult("sa_3") == nil {
		t.Error("sa_2 and sa_3 should still be present")
	}
}