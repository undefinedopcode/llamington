package core

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/undefinedopcode/ollama-acp/internal/cron"
	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

// WorkflowRescheduler returns a workflows.Rescheduler that schedules a future
// run of a workflow by creating a one-shot cron entry whose prompt carries a
// restart directive (see workflows.EncodeRestartDirective). When that entry
// fires, EnqueueCronPrompt recognises the directive and starts a fresh workflow
// instance directly — no model prompt involved — so a self-rescheduling
// workflow becomes a fully unattended periodic loop.
//
// It requires the engine's cronScheduler to be set (SetCronScheduler) and the
// workflowStore to be set (SetWorkflowStore); otherwise it returns nil, meaning
// reschedules are a no-op. The composition root supplies this to the workflow
// engine via workflows.Engine.SetRescheduler after wiring both stores.
func (e *Engine) WorkflowRescheduler() workflows.Rescheduler {
	if e.cronScheduler == nil || !e.cronScheduler.Enabled() {
		slog.Debug("workflow rescheduler disabled: no cron scheduler")
		return nil
	}
	if e.workflowStore == nil {
		slog.Debug("workflow rescheduler disabled: no workflow store")
		return nil
	}
	return workflows.ReschedulerFunc(func(ctx context.Context, req workflows.RescheduleRequest) error {
		return e.scheduleWorkflowRestart(ctx, req)
	})
}

// scheduleWorkflowRestart implements the Rescheduler seam. It encodes a restart
// directive and creates a one-off cron entry that fires after the requested
// delay. The entry is project-scoped to the request's CWD and routed to the
// requesting session so the restart runs in the same context.
func (e *Engine) scheduleWorkflowRestart(ctx context.Context, req workflows.RescheduleRequest) error {
	directive, err := workflows.EncodeRestartDirective(workflows.RestartDirective{
		Definition: req.Definition,
		Inputs:     req.Inputs,
		CWD:        req.CWD,
	})
	if err != nil {
		return err
	}
	title := "workflow " + req.Definition + " re-run"
	entry, err := e.cronScheduler.Create(ctx, cron.CreateArgs{
		Title:           title,
		Prompt:          directive,
		Schedule:        req.Schedule,
		OneOff:          true,
		CollisionPolicy: cron.CollisionPolicyQueue,
		SessionID:       req.SessionID,
		Project:         req.CWD,
	})
	if err != nil {
		return fmt.Errorf("schedule workflow restart for %q: %w", req.Definition, err)
	}
	slog.Info("scheduled workflow re-run", "workflow", req.Definition, "schedule", req.Schedule, "entry", entry.ID)
	return nil
}

// startRestartedWorkflow is the cron-fire path for a workflow-restart
// directive. It starts a fresh instance of the directive's workflow directly
// (no model prompt), scoped to the request's CWD, and wires a notifier so the
// restart's completion lands back in the owning session — mirroring what
// bridge.createWorkflowStartTool does for a model-initiated workflow_start.
//
// It returns a short decision string (for logging parity with EnqueueCronPrompt)
// and an error if the workflow could not be started.
func (e *Engine) startRestartedWorkflow(ctx context.Context, sessionID string, d *workflows.RestartDirective) (string, error) {
	if e.workflowStore == nil {
		return "", fmt.Errorf("workflow store not configured; cannot start restarted workflow %q", d.Definition)
	}
	// Route completion/failure/cancel back to the session that owns the
	// schedule, reusing the cron-enqueue path so the restart's lifecycle is
	// visible without polling.
	var notifier workflows.Notifier
	if sessionID != "" {
		notifier = workflows.NotifierFunc(func(ctx context.Context, sid, prompt string) error {
			_, err := e.EnqueueCronPrompt(ctx, sid, prompt, "queue")
			return err
		})
	}
	inst, err := e.workflowStore.Start(ctx, workflows.StartArgs{
		Name:      d.Definition,
		Inputs:    d.Inputs,
		CWD:       d.CWD,
		SessionID: sessionID,
		Notifier:  notifier,
	})
	if err != nil {
		return "", fmt.Errorf("start restarted workflow %q: %w", d.Definition, err)
	}
	return fmt.Sprintf("started workflow %q (id=%s)", inst.Definition, inst.ID), nil
}
