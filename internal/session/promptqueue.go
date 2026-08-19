// Package session — per-session prompt queue.
//
// Session.Prompt is the low-level runner: it executes exactly one agent turn
// and returns. It is NOT re-entrant-safe (a second concurrent call would
// clobber promptCancel and stomp the active turn). Callers used to serialize
// externally (the TUI/transport layer); the cron scheduler breaks that
// assumption because a cron fire is an asynchronous, unpredictable caller
// that routinely collides with a user-driven turn or another schedule's fire.
//
// The prompt queue is the single serialization point for a session. It
// guarantees at most one agent turn runs at a time and FIFO-delivers the rest.
// Two entry kinds share the queue:
//   - UserPrompt: always queues, never dropped. Lets the user type ahead while
//     the agent is working; the queued prompt runs when the session is idle.
//   - CronPrompt: applies the entry's collision policy (queue/skip/interrupt).
//
// RunQueuedPrompt blocks until the turn runs and returns its result; it is what
// the prompt RPC handler calls. EnqueueCronPrompt returns immediately after
// the policy decision (the fired turn streams its result through the supplied
// callbacks, exactly like a user turn).
package session

import (
	"context"
	"log/slog"
	"sync"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

// PromptKind classifies a queued prompt for policy decisions.
type PromptKind int

const (
	// PromptKindUser is a user-initiated prompt (typed in the TUI/web UI or
	// sent by a client). User prompts always queue — they are never dropped.
	PromptKindUser PromptKind = iota
	// PromptKindCron is a prompt fired by a cron schedule. It carries a
	// collision policy (queue/skip/interrupt) governing what happens when the
	// session is busy.
	PromptKindCron
)

// Collision policies for cron prompts. Mirror internal/cron constants.
const (
	collisionQueue     = "queue"
	collisionSkip      = "skip"
	collisionInterrupt = "interrupt"
)

// queueEntry is one item in the prompt queue.
type queueEntry struct {
	ctx       context.Context
	text      string
	images    []agent.ImageContent
	callbacks PromptCallbacks
	kind      PromptKind
	policy    string // cron only
	// result is signaled when the turn completes. User prompts block on it;
	// cron prompts use a buffered channel so enqueue is non-blocking.
	result chan queueResult
}

// queueResult is the outcome of running one queued turn.
type queueResult struct {
	response   string
	stopReason acp.StopReason
	err        error
}

// promptQueue serializes prompt delivery for one session. It owns a single
// drain goroutine that runs one entry at a time through sess.Prompt.
type promptQueue struct {
	sess     *Session
	maxDepth int

	mu      sync.Mutex
	cond    *sync.Cond
	q       []queueEntry
	active  bool
	started bool

	// runOneHook, when set, replaces the default runOne for testing. It lets
	// tests exercise queue policy without a real agent. Nil in production.
	runOneHook func(e queueEntry) queueResult
}

func newPromptQueue(sess *Session, maxDepth int) *promptQueue {
	q := &promptQueue{sess: sess, maxDepth: maxDepth}
	q.cond = sync.NewCond(&q.mu)
	return q
}

// ensureStartedLocked launches the drain goroutine if it isn't running. Caller
// holds q.mu.
func (q *promptQueue) ensureStartedLocked() {
	if q.started {
		return
	}
	q.started = true
	go q.drain()
}

// drain is the single goroutine that runs queued prompts one at a time.
func (q *promptQueue) drain() {
	for {
		q.mu.Lock()
		for len(q.q) == 0 {
			// No work: go idle and let a future enqueue wake us.
			q.started = false
			q.cond.Wait()
			q.started = true
		}
		entry := q.q[0]
		q.q = q.q[1:]
		q.active = true
		q.mu.Unlock()

		res := q.runOne(entry)
		select {
		case entry.result <- res:
		default:
		}

		q.mu.Lock()
		q.active = false
		if len(q.q) == 0 {
			q.started = false
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
	}
}

// enqueueUser appends a user prompt and blocks until it runs and returns the
// result. User prompts always queue (they are never dropped by depth).
func (q *promptQueue) enqueueUser(ctx context.Context, text string, images []agent.ImageContent, cb PromptCallbacks) (string, acp.StopReason, error) {
	entry := queueEntry{
		ctx:       ctx,
		text:      text,
		images:    images,
		callbacks: cb,
		kind:      PromptKindUser,
		result:    make(chan queueResult, 1),
	}
	q.mu.Lock()
	if q.active || len(q.q) > 0 {
		slog.Info("prompt queue: busy, user prompt queued", "ahead", len(q.q))
	}
	q.q = append(q.q, entry)
	q.cond.Signal()
	q.ensureStartedLocked()
	q.mu.Unlock()

	res := <-entry.result
	return res.response, res.stopReason, res.err
}

// enqueueCron applies the collision policy and enqueues a cron-fired prompt.
// enqueueCron applies the collision policy and enqueues a cron-fired prompt.
// Returns the policy decision taken: "queued", "skipped", or "interrupted".
// It is non-blocking: the fired turn runs asynchronously and its result is
// delivered via the callbacks (result channel is buffered and discarded).
func (q *promptQueue) enqueueCron(ctx context.Context, text, policy string, cb PromptCallbacks) string {
	if policy == "" {
		policy = collisionQueue
	}
	entry := queueEntry{
		ctx:       ctx,
		text:      text,
		callbacks: cb,
		kind:      PromptKindCron,
		policy:    policy,
		result:    make(chan queueResult, 1), // buffered so the runner never blocks
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	switch {
	case !q.active && len(q.q) == 0:
		// Idle — queue it and start the drain.
		q.q = append(q.q, entry)
		q.cond.Signal()
		q.ensureStartedLocked()
		slog.Info("prompt queue: cron fire running (idle)", "policy", policy)
		return "queued"
	case policy == collisionSkip:
		slog.Info("prompt queue: cron fire skipped (busy)", "policy", policy)
		return "skipped"
	case policy == collisionInterrupt:
		// Cancel the active turn, then queue this at the front so it runs next.
		// User prompts already in the queue still run after, in FIFO order —
		// we don't drop user work.
		q.sess.Cancel()
		q.q = append([]queueEntry{entry}, q.q...)
		q.cond.Signal()
		q.ensureStartedLocked()
		slog.Info("prompt queue: cron fire interrupted active turn", "policy", policy)
		return "interrupted"
	default: // queue
		if q.maxDepth > 0 && len(q.q) >= q.maxDepth {
			slog.Info("prompt queue: cron fire skipped (queue full)", "depth", q.maxDepth)
			return "skipped"
		}
		q.q = append(q.q, entry)
		q.cond.Signal()
		q.ensureStartedLocked()
		slog.Info("prompt queue: cron fire queued", "ahead", len(q.q))
		return "queued"
	}
}

// runOne executes one prompt through the session's low-level runner. The
// queue guarantees this is the only goroutine calling sess.Prompt at a time.
func (q *promptQueue) runOne(e queueEntry) queueResult {
	if q.runOneHook != nil {
		return q.runOneHook(e)
	}
	// Keep Session.activePrompt in sync so IsActivePrompt()/Cancel() keep
	// working for the UI; the queue is the real authority on "is a turn
	// running".
	q.sess.SetActivePrompt(true)
	defer q.sess.SetActivePrompt(false)
	resp, sr, err := q.sess.Prompt(e.ctx, e.text, e.images, e.callbacks)
	// Notify async initiators (cron/fire, workflow notifications, background
	// subagents) that the turn is done so they can send the agent_message
	// finalize marker. The synchronous user-prompt path leaves OnDone nil and
	// sends the marker itself (core/handlers.go).
	if e.callbacks.OnDone != nil {
		e.callbacks.OnDone(sr, err)
	}
	return queueResult{response: resp, stopReason: sr, err: err}
}

// queueLen returns the number of queued (not-yet-running) entries, for
// diagnostics. Cron uses this indirectly via the maxDepth check.
func (q *promptQueue) queueLen() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.q)
}