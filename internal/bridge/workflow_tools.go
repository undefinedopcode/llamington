// Package bridge — workflow tool builders.
//
// These build the four built-in workflow.* tools that start and manage
// stateful, resumable agent workflows via an injected WorkflowStore (a shared
// *workflows.Engine). The tools are registered in SetupSession after the cron
// tools when a store is present and enabled.
//
// Step execution inside the workflow engine reuses the bridge's SubagentRunner.
// The adapter below converts the bridge.SubagentRunner (which speaks
// bridge.SubagentRequest/Result) to the workflows.StepRunner interface (which
// speaks workflows.StepRequest/Result), so internal/workflows never imports
// the bridge package — keeping the dependency graph acyclic.
package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

// Compile-time check that *workflows.Engine satisfies WorkflowStore.
var _ WorkflowStore = (*workflows.Engine)(nil)

// stepRunnerAdapter adapts a bridge.SubagentRunner to workflows.StepRunner.
// It lives here (in the bridge) because the bridge owns the SubagentRunner
// type and already imports workflows for the tool builders; workflows cannot
// import bridge without forming a cycle.
type stepRunnerAdapter struct {
	runner SubagentRunner
	depth  int
}

// NewWorkflowStepRunner wraps a bridge.SubagentRunner as a workflows.StepRunner.
// depth is the subagent nesting depth to stamp on child sessions (workflow
// steps run as depth-1 subagents when the workflow is started at the top
// level). The composition root calls this when wiring the engine.
func NewWorkflowStepRunner(r SubagentRunner, depth int) workflows.StepRunner {
	return &stepRunnerAdapter{runner: r, depth: depth}
}

// Run implements workflows.StepRunner.
func (a *stepRunnerAdapter) Run(ctx context.Context, req workflows.StepRequest) (*workflows.StepResult, error) {
	if a.runner == nil {
		return nil, fmt.Errorf("no subagent runner configured")
	}
	res, err := a.runner.Run(ctx, SubagentRequest{
		Prompt:        req.Prompt,
		CWD:           req.CWD,
		AllowedTools:  req.AllowedTools,
		Skills:        req.Skills,
		SubagentDepth: a.depth,
		Model:         req.Model,
		MCPServers:    req.MCPServers,
		MaxTurns:      req.MaxTurns,
		SystemPrompt:  req.SystemPrompt,
		ExtraTools:    req.ExtraTools,
	})
	if err != nil {
		return nil, err
	}
	return &workflows.StepResult{
		StopReason:    res.StopReason,
		AssistantText: res.AssistantText,
		Error:         res.Error,
	}, nil
}

// createWorkflowStartTool builds the workflow_start tool. The cwd (session
// CWD) is passed to the engine so child sessions inherit the project context.
// sessionID is the parent session that started the workflow; when b.enqueueFunc
// is set, a per-instance workflows.Notifier delivers completion/failure/cancel
// messages back to this session as a full agent turn (reusing the cron-enqueue
// path), so the model doesn't have to poll workflow_status.
func (b *Bridge) createWorkflowStartTool(store WorkflowStore, cwd, sessionID string) agent.Tool {
	// Build the per-instance notifier once. When enqueueFunc is nil, no
	// notifier is configured and the engine falls back to no notifications.
	var notifier workflows.Notifier
	if b.enqueueFunc != nil && sessionID != "" {
		ef := b.enqueueFunc // capture to avoid racing Close
		notifier = workflows.NotifierFunc(func(ctx context.Context, sid, prompt string) error {
			_, err := ef(ctx, sid, prompt, "queue")
			return err
		})
	}
	return agent.Tool{
		Name:        workflows.ToolStart,
		Description: workflows.ToolDescriptions[workflows.ToolStart],
		Parameters:  json.RawMessage(workflows.SchemaStart),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			name, _ := args["name"].(string)
			if strings.TrimSpace(name) == "" {
				return "Error: name is required", nil
			}
			inputs, _ := args["inputs"].(map[string]any)
			inst, err := store.Start(ctx, workflows.StartArgs{
				Name:      name,
				Inputs:    inputs,
				CWD:       cwd,
				SessionID: sessionID,
				Notifier:  notifier,
			})
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			out := fmt.Sprintf("Started workflow %q (id=%s).\nStatus: %s\nCurrent state: %s",
				inst.Definition, inst.ID, inst.Status, inst.CurrentState)
			if notifier != nil {
				out += "\nYou will be notified in a new turn when it completes, fails, or is cancelled — no need to poll workflow_status."
			}
			return out, nil
		},
	}
}

// createWorkflowStatusTool builds the workflow_status tool.
func (b *Bridge) createWorkflowStatusTool(store WorkflowStore) agent.Tool {
	return agent.Tool{
		Name:        workflows.ToolStatus,
		Description: workflows.ToolDescriptions[workflows.ToolStatus],
		Parameters:  json.RawMessage(workflows.SchemaStatus),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			id, _ := args["id"].(string)
			if strings.TrimSpace(id) == "" {
				return "Error: id is required", nil
			}
			inst, err := store.Status(ctx, id)
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			return formatInstance(inst), nil
		},
	}
}

// createWorkflowListTool builds the workflow_list tool. It lists available
// definitions (via the store's Definitions method when exposed) plus running
// instances.
func (b *Bridge) createWorkflowListTool(store WorkflowStore) agent.Tool {
	return agent.Tool{
		Name:        workflows.ToolList,
		Description: workflows.ToolDescriptions[workflows.ToolList],
		Parameters:  json.RawMessage(workflows.SchemaList),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			summaries, err := store.List(ctx)
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			var sb strings.Builder
			if len(summaries) == 0 {
				sb.WriteString("No workflow instances.\n")
			} else {
				sb.WriteString(fmt.Sprintf("%d workflow instance(s):\n\n", len(summaries)))
				for _, s := range summaries {
					sb.WriteString(fmt.Sprintf("- id=%s  workflow=%q  status=%s  state=%s  updated=%s\n",
						s.ID, s.Definition, s.Status, s.CurrentState,
						s.UpdatedAt.Format("2006-01-02 15:04:05")))
				}
			}
			// Append definitions catalog when the store exposes it.
			if we, ok := store.(interface {
				Definitions() []*workflows.Workflow
			}); ok {
				defs := we.Definitions()
				if len(defs) > 0 {
					sb.WriteString(fmt.Sprintf("\n%d workflow definition(s) available:\n", len(defs)))
					for _, d := range defs {
						sb.WriteString(fmt.Sprintf("- %s", d.Name))
						if d.Description != "" {
							sb.WriteString(" — " + d.Description)
						}
						sb.WriteString(fmt.Sprintf(" (%d states)\n", len(d.States)))
					}
				}
			}
			return sb.String(), nil
		},
	}
}

// createWorkflowCancelTool builds the workflow_cancel tool.
func (b *Bridge) createWorkflowCancelTool(store WorkflowStore) agent.Tool {
	return agent.Tool{
		Name:        workflows.ToolCancel,
		Description: workflows.ToolDescriptions[workflows.ToolCancel],
		Parameters:  json.RawMessage(workflows.SchemaCancel),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			id, _ := args["id"].(string)
			if strings.TrimSpace(id) == "" {
				return "Error: id is required", nil
			}
			if err := store.Cancel(ctx, id); err != nil {
				return "Error: " + err.Error(), nil
			}
			return fmt.Sprintf("Cancelled workflow instance %s.", id), nil
		},
	}
}

// formatInstance renders an instance snapshot for the agent.
func formatInstance(inst *workflows.Instance) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Workflow %q (id=%s)\n", inst.Definition, inst.ID))
	sb.WriteString(fmt.Sprintf("Status: %s\n", inst.Status))
	sb.WriteString(fmt.Sprintf("Current state: %s\n", inst.CurrentState))
	if inst.Error != "" {
		sb.WriteString(fmt.Sprintf("Error: %s\n", inst.Error))
	}
	if len(inst.History) > 0 {
		sb.WriteString(fmt.Sprintf("\nHistory (%d steps):\n", len(inst.History)))
		for i, step := range inst.History {
			line := fmt.Sprintf("  %d. %s → %s", i+1, step.State, step.NextState)
			if step.Error != "" {
				line += " [error: " + step.Error + "]"
			}
			if step.Captured != "" {
				line += "\n     output: " + truncate(strings.ReplaceAll(step.Captured, "\n", " "), 120)
			}
			sb.WriteString(line + "\n")
		}
	}
	if len(inst.Context) > 0 {
		sb.WriteString(fmt.Sprintf("\nContext (%d keys):\n", len(inst.Context)))
		for k, v := range inst.Context {
			sb.WriteString(fmt.Sprintf("  %s: %v\n", k, truncate(fmt.Sprintf("%v", v), 80)))
		}
	}
	return sb.String()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}