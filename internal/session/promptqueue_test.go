package session

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// queueStats is reserved for future single-flight concurrency tests that
// drive the queue with a fake runOne hook. Kept minimal for now.
type queueStats struct {
	concurrent atomic.Int32
	maxConc    atomic.Int32
}

// TestQueueSingleFlight verifies that two concurrent user prompts are NOT run
// concurrently — the queue serializes them. We use a fake Prompt by calling
// runOne with a blocking callback... but runOne calls sess.Prompt which needs
// an agent. Instead we test the queue's enqueueCron policy logic directly
// (non-blocking) and the single-flight via the active flag.
func TestQueueCronSkipWhenBusy(t *testing.T) {
	sess := NewSession("s", "/tmp", nil, nil, nil, 0, nil, nil, nil, 0)
	sess.queue = newPromptQueue(sess, 4)
	// Simulate a busy session by marking active and not starting the drain.
	sess.queue.mu.Lock()
	sess.queue.active = true
	sess.queue.mu.Unlock()
	decision := sess.queue.enqueueCron(context.Background(), "p", collisionSkip, PromptCallbacks{})
	if decision != "skipped" {
		t.Errorf("busy+skip: got %q, want skipped", decision)
	}
}

func TestQueueCronQueueWhenBusy(t *testing.T) {
	sess := NewSession("s", "/tmp", nil, nil, nil, 0, nil, nil, nil, 0)
	sess.queue = newPromptQueue(sess, 4)
	sess.queue.mu.Lock()
	sess.queue.active = true
	sess.queue.mu.Unlock()
	decision := sess.queue.enqueueCron(context.Background(), "p", collisionQueue, PromptCallbacks{})
	if decision != "queued" {
		t.Errorf("busy+queue: got %q, want queued", decision)
	}
	if got := sess.queue.queueLen(); got != 1 {
		t.Errorf("queue len: got %d, want 1", got)
	}
}

func TestQueueCronSkipWhenFull(t *testing.T) {
	sess := NewSession("s", "/tmp", nil, nil, nil, 0, nil, nil, nil, 0)
	sess.queue = newPromptQueue(sess, 2)
	sess.queue.mu.Lock()
	sess.queue.active = true
	sess.queue.q = make([]queueEntry, 2) // full
	sess.queue.mu.Unlock()
	decision := sess.queue.enqueueCron(context.Background(), "p", collisionQueue, PromptCallbacks{})
	if decision != "skipped" {
		t.Errorf("full+queue: got %q, want skipped", decision)
	}
}

func TestQueueCronRunsWhenIdle(t *testing.T) {
	sess := NewSession("s", "/tmp", nil, nil, nil, 0, nil, nil, nil, 0)
	sess.queue = newPromptQueue(sess, 4)
	ran := make(chan string, 1)
	sess.queue.runOneHook = func(e queueEntry) queueResult {
		ran <- e.text
		return queueResult{}
	}
	decision := sess.queue.enqueueCron(context.Background(), "p", collisionQueue, PromptCallbacks{})
	if decision != "queued" {
		t.Errorf("idle: got %q, want queued", decision)
	}
	select {
	case txt := <-ran:
		if txt != "p" {
			t.Errorf("ran prompt %q, want %q", txt, "p")
		}
	case <-time.After(time.Second):
		t.Fatal("idle cron did not run")
	}
}

// TestQueueUserAlwaysQueues verifies a user prompt queues even when busy and
// is not dropped by depth (it appends regardless of maxDepth).
func TestQueueUserAlwaysQueuesBeyondDepth(t *testing.T) {
	sess := NewSession("s", "/tmp", nil, nil, nil, 0, nil, nil, nil, 0)
	sess.queue = newPromptQueue(sess, 1)
	// runOneHook blocks until the test cancels, keeping the first turn "active"
	// so the queue is busy when we enqueue the user prompt.
	turnDone := make(chan struct{})
	sess.queue.runOneHook = func(e queueEntry) queueResult {
		<-turnDone
		return queueResult{stopReason: acp.StopReasonEndTurn}
	}
	// Start a cron fire to occupy the active slot.
	sess.queue.mu.Lock()
	sess.queue.q = append(sess.queue.q, queueEntry{
		ctx:    context.Background(),
		text:   "cron",
		kind:   PromptKindCron,
		policy: collisionQueue,
		result: make(chan queueResult, 1),
	})
	sess.queue.started = true
	sess.queue.mu.Unlock()
	go sess.queue.drain()
	// Wait for the active turn to start (so the queue is genuinely busy).
	time.Sleep(50 * time.Millisecond)

	// Now enqueue a user prompt beyond depth (maxDepth=1, but there's already
	// an active turn). The user prompt must still queue (never dropped).
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_, _, _ = sess.queue.enqueueUser(ctx, "p", nil, PromptCallbacks{})
	}()
	time.Sleep(50 * time.Millisecond)
	sess.queue.mu.Lock()
	n := len(sess.queue.q)
	sess.queue.mu.Unlock()
	if n < 1 {
		t.Errorf("user prompt did not queue beyond depth: q len=%d", n)
	}
	cancel()
	close(turnDone)
}

func TestQueueCronInterruptCancelsActive(t *testing.T) {
	sess := NewSession("s", "/tmp", nil, nil, nil, 0, nil, nil, nil, 0)
	sess.queue = newPromptQueue(sess, 4)
	cancelCalled := false
	// Stub sess.Cancel by setting a promptCancel that flips the flag.
	sess.mu.Lock()
	sess.promptCancel = func() { cancelCalled = true }
	sess.activePrompt = true
	sess.mu.Unlock()
	sess.queue.mu.Lock()
	sess.queue.active = true
	sess.queue.mu.Unlock()
	decision := sess.queue.enqueueCron(context.Background(), "p", collisionInterrupt, PromptCallbacks{})
	if decision != "interrupted" {
		t.Errorf("interrupt: got %q, want interrupted", decision)
	}
	if !cancelCalled {
		t.Error("interrupt did not cancel the active turn")
	}
	// The cron entry should be at the front of the queue.
	sess.queue.mu.Lock()
	front := sess.queue.q[0]
	n := len(sess.queue.q)
	sess.queue.mu.Unlock()
	if front.kind != PromptKindCron {
		t.Errorf("interrupt: front of queue is not the cron entry")
	}
	if n != 1 {
		t.Errorf("interrupt: queue len %d, want 1", n)
	}
}

// Compile-time check that StopReason constants we reference exist.
var _ acp.StopReason = acp.StopReasonEndTurn