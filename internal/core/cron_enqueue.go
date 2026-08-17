package core

import (
	"context"
	"fmt"
	"log/slog"
)

// EnqueueCronPrompt delivers a cron-fired prompt to its owning session. It
// looks up the session, builds the same streaming/permission callbacks a user
// prompt uses (so the fired turn is visible in the UI and gated by the same
// bash authz + permission dialogs), and enqueues it through the session's
// prompt queue with the given collision policy (queue/skip/interrupt).
//
// It is non-blocking: the policy decision is returned immediately and the turn
// runs asynchronously, streaming its result via the callbacks. Returns the
// policy decision ("queued", "skipped", "interrupted") or an error if the
// session cannot be found. The composition root wires the cron manager's fire
// callback to this method.
//
// The bridge must be bound (Bind) before this is called; it is, because cron
// fires come from the manager's ticker which the composition root starts after
// the engine is bound.
func (e *Engine) EnqueueCronPrompt(ctx context.Context, sessionID, prompt, policy string) (string, error) {
	if e.bridge == nil {
		return "", fmt.Errorf("engine not bound")
	}
	sess, err := e.sessionMgr.GetSession(sessionID)
	if err != nil {
		// The session is gone (closed). This is expected for webui tabs that
		// disconnected; the schedule should be paused. We return an error so the
		// caller (the cron fire func) can mark the entry stale and notify.
		slog.Warn("cron fire: session not found", "session", sessionID)
		return "", fmt.Errorf("session %s not found", sessionID)
	}
	srv := &server{engine: e, bridge: e.bridge}
	callbacks := srv.buildPromptCallbacks(ctx, sess)
	decision := sess.EnqueueCronPrompt(ctx, prompt, policy, callbacks)
	// After enqueuing, signal the end of any streamed message chunk sequence
	// so the UI finalizes. The fired turn runs async; we don't wait for it.
	return decision, nil
}