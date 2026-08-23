package core

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/workflows"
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
	// A workflow-restart directive (created by WorkflowRescheduler) is not a
	// model prompt: when it fires we start a fresh workflow instance directly
	// instead of enqueuing a text turn. This keeps self-rescheduling workflows
	// fully unattended — no model in the loop.
	if d, ok, err := workflows.ParseRestartDirective(prompt); ok || err != nil {
		if err != nil {
			slog.Warn("cron fire: malformed workflow restart directive", "session", sessionID, "error", err)
			return "", err
		}
		decision, derr := e.startRestartedWorkflow(ctx, sessionID, d)
		slog.Info("cron fire delivered workflow restart", "session", sessionID, "workflow", d.Definition, "decision", decision)
		return decision, derr
	}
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
	// The fired turn runs asynchronously through the prompt queue, so the
	// caller can't send the agent_message finalize marker itself (unlike the
	// synchronous user-prompt path in handlers.go, which calls SendMessage
	// after RunQueuedPrompt returns). OnDone fires when the queued turn
	// completes — sending the marker then tells the client to flush its
	// streaming buffer into a permanent message. Without this, async turns
	// (cron fires, workflow notifications, background-subagent completion)
	// never finalize on the client and their chunks either vanish or, worse,
	// append to the prior turn's flushed message (TUI bug: streamFlushedIdx
	// still pointed at the previous message).
	bridge := e.bridge
	sid := sess.ID
	callbacks.OnDone = func(stopReason acp.StopReason, err error) {
		bridge.SendMessage(context.Background(), sid)
		if a := sess.Agent(); a != nil {
			info := a.ContextInfo()
			bridge.SendContextInfo(context.Background(), sid, info.EstimatedTokens, info.MaxTokens, a.Model())
		}
		bridge.NotifyTurnEnd(stopReason, err)
	}
	decision := sess.EnqueueCronPrompt(ctx, prompt, policy, callbacks)
	// After enqueuing, signal the end of any streamed message chunk sequence
	// so the UI finalizes. The fired turn runs async; we don't wait for it.
	return decision, nil
}
