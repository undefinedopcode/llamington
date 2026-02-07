package planner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

// Tools returns the planner tools bound to the given session.
func (p *Planner) Tools(sessionID string) []agent.Tool {
	return []agent.Tool{
		p.planTool(sessionID),
		p.planUpdateTool(sessionID),
		p.planStatusTool(sessionID),
	}
}

// planTool creates a new plan for the session.
func (p *Planner) planTool(sessionID string) agent.Tool {
	params := json.RawMessage(`{
  "type": "object",
  "required": ["title", "steps"],
  "properties": {
    "title": {
      "type": "string",
      "description": "A short title describing the overall task."
    },
    "steps": {
      "type": "array",
      "description": "The steps to complete the task. Each step should be a concrete, actionable item.",
      "minItems": 2,
      "items": {
        "type": "object",
        "required": ["title"],
        "properties": {
          "title": {
            "type": "string",
            "description": "A short title for this step."
          },
          "description": {
            "type": "string",
            "description": "Optional details about what this step involves."
          }
        }
      }
    }
  }
}`)

	return agent.Tool{
		Name:        "plan",
		Description: "Create a step-by-step plan for a multi-step task. Use this BEFORE starting work on any task that requires more than 2 steps. Replace any existing plan. Each step should be a concrete, actionable item.",
		Parameters:  params,
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			title, _ := args["title"].(string)
			if title == "" {
				return "Error: title is required.", nil
			}

			stepsRaw, ok := args["steps"]
			if !ok {
				return "Error: steps is required.", nil
			}

			stepsSlice, ok := stepsRaw.([]any)
			if !ok {
				return "Error: steps must be an array.", nil
			}

			if len(stepsSlice) < 2 {
				return "Error: plan must have at least 2 steps.", nil
			}

			plan := &Plan{
				Title: title,
				Steps: make([]*Step, 0, len(stepsSlice)),
			}

			for i, raw := range stepsSlice {
				stepMap, ok := raw.(map[string]any)
				if !ok {
					return fmt.Sprintf("Error: step %d is not a valid object.", i+1), nil
				}

				stepTitle, _ := stepMap["title"].(string)
				if stepTitle == "" {
					return fmt.Sprintf("Error: step %d is missing a title.", i+1), nil
				}

				stepDesc, _ := stepMap["description"].(string)

				plan.Steps = append(plan.Steps, &Step{
					ID:          fmt.Sprintf("step-%d", i+1),
					Title:       stepTitle,
					Description: stepDesc,
					Status:      StepPending,
				})
			}

			p.SetPlan(sessionID, plan)

			result := p.FormatPlan(plan)
			result += fmt.Sprintf("\nPlan created with %d steps. Start by setting step-1 to in_progress.", len(plan.Steps))

			return result, nil
		},
	}
}

// planUpdateTool updates the status of a plan step.
func (p *Planner) planUpdateTool(sessionID string) agent.Tool {
	params := json.RawMessage(`{
  "type": "object",
  "required": ["step_id", "status"],
  "properties": {
    "step_id": {
      "type": "string",
      "description": "The ID of the step to update (e.g. step-1, step-2)."
    },
    "status": {
      "type": "string",
      "enum": ["in_progress", "completed", "skipped"],
      "description": "The new status: in_progress when starting, completed when done, skipped if not needed."
    }
  }
}`)

	return agent.Tool{
		Name:        "plan_update",
		Description: "Update the status of a plan step. Set to 'in_progress' when starting a step, 'completed' when done, or 'skipped' if not needed. ALWAYS update step status as you work through the plan.",
		Parameters:  params,
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			stepID, _ := args["step_id"].(string)
			if stepID == "" {
				return "Error: step_id is required.", nil
			}

			status, _ := args["status"].(string)
			if status == "" {
				return "Error: status is required.", nil
			}

			if err := p.UpdateStep(sessionID, stepID, status); err != nil {
				return fmt.Sprintf("Error: %s", err.Error()), nil
			}

			plan := p.GetPlan(sessionID)
			result := p.FormatPlan(plan)

			// Find next pending step for a hint.
			if next := p.nextPendingStep(sessionID); next != nil {
				result += fmt.Sprintf("\nNext step: %s — %s", next.ID, next.Title)
			}

			return result, nil
		},
	}
}

// planStatusTool returns the current plan and progress.
func (p *Planner) planStatusTool(sessionID string) agent.Tool {
	params := json.RawMessage(`{
  "type": "object",
  "properties": {}
}`)

	return agent.Tool{
		Name:        "plan_status",
		Description: "View the current plan and progress. Use this to check what steps remain.",
		Parameters:  params,
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			plan := p.GetPlan(sessionID)
			if plan == nil {
				return "No active plan.", nil
			}
			return p.FormatPlan(plan), nil
		},
	}
}

// nextPendingStep returns the first pending step in the session's plan, or nil.
func (p *Planner) nextPendingStep(sessionID string) *Step {
	p.mu.RLock()
	defer p.mu.RUnlock()

	plan, ok := p.plans[sessionID]
	if !ok {
		return nil
	}

	for _, step := range plan.Steps {
		if step.Status == StepPending {
			return step
		}
	}

	return nil
}

// formatPlanWithNextHint formats the plan and appends a next-step hint if applicable.
func (p *Planner) formatPlanWithNextHint(sessionID string) string {
	plan := p.GetPlan(sessionID)
	if plan == nil {
		return "No active plan."
	}

	var b strings.Builder
	b.WriteString(p.FormatPlan(plan))

	if next := p.nextPendingStep(sessionID); next != nil {
		fmt.Fprintf(&b, "\nNext step: %s — %s", next.ID, next.Title)
	}

	return b.String()
}
