// Package bridge — cron tool builders.
//
// These build the six built-in cron.* tools that schedule and manage one-off
// or recurring prompts firing as full agent turns, via an injected
// CronScheduler (a shared *cron.Manager). The tools are registered in
// SetupSession after the artifact tools when a scheduler is present and
// enabled.
package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/cron"
)

// createCronScheduleTool builds the cron_schedule tool. The sessionID stamps
// each created entry so the manager's fire callback can route the prompt back
// to this session; projectDir scopes persistence.
func (b *Bridge) createCronScheduleTool(sched CronScheduler, sessionID, projectDir string) agent.Tool {
	return agent.Tool{
		Name:        cron.ToolSchedule,
		Description: cron.ToolDescriptions[cron.ToolSchedule],
		Parameters:  json.RawMessage(cron.SchemaSchedule),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			title, _ := args["title"].(string)
			prompt, _ := args["prompt"].(string)
			schedule, _ := args["schedule"].(string)
			oneOff, _ := args["one_off"].(bool)
			policy, _ := args["collision_policy"].(string)

			e, err := sched.Create(ctx, cron.CreateArgs{
				Title:           title,
				Prompt:          prompt,
				Schedule:        schedule,
				OneOff:          oneOff,
				CollisionPolicy: policy,
				SessionID:       sessionID,
				Project:         projectDir,
			})
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			next := "—"
			if !e.NextFire.IsZero() {
				next = e.NextFire.Format("2006-01-02 15:04 MST")
			}
			return fmt.Sprintf("Scheduled %q (id=%s).\nNext fire: %s\nPolicy: %s\nOne-off: %v",
				e.Title, e.ID, next, e.CollisionPolicy, e.OneOff), nil
		},
	}
}

// createCronUpdateTool builds the cron_update tool.
func (b *Bridge) createCronUpdateTool(sched CronScheduler) agent.Tool {
	return agent.Tool{
		Name:        cron.ToolUpdate,
		Description: cron.ToolDescriptions[cron.ToolUpdate],
		Parameters:  json.RawMessage(cron.SchemaUpdate),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			id, _ := args["id"].(string)
			if strings.TrimSpace(id) == "" {
				return "Error: id is required", nil
			}
			var upd cron.UpdateArgs
			upd.ID = id
			if v, ok := args["prompt"].(string); ok && strings.TrimSpace(v) != "" {
				upd.Prompt = &v
			}
			if v, ok := args["schedule"].(string); ok && strings.TrimSpace(v) != "" {
				upd.Schedule = &v
			}
			if v, ok := args["collision_policy"].(string); ok && strings.TrimSpace(v) != "" {
				upd.CollisionPolicy = &v
			}
			e, err := sched.Update(ctx, upd)
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			next := "—"
			if !e.NextFire.IsZero() {
				next = e.NextFire.Format("2006-01-02 15:04 MST")
			}
			return fmt.Sprintf("Updated schedule %q (id=%s).\nNext fire: %s\nPaused: %v",
				e.Title, e.ID, next, e.Paused), nil
		},
	}
}

// createCronListTool builds the cron_list tool. It lists entries scoped to the
// owning session so an agent only sees its own schedules.
func (b *Bridge) createCronListTool(sched CronScheduler, sessionID string) agent.Tool {
	return agent.Tool{
		Name:        cron.ToolList,
		Description: cron.ToolDescriptions[cron.ToolList],
		Parameters:  json.RawMessage(cron.SchemaList),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			listArgs := cron.ListArgs{SessionID: sessionID}
			if v, ok := args["paused"].(bool); ok {
				listArgs.Paused = &v
			}
			entries, err := sched.List(ctx, listArgs)
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			if len(entries) == 0 {
				return "No scheduled prompts for this session.", nil
			}
			var sb strings.Builder
			sb.WriteString(fmt.Sprintf("%d scheduled prompt(s):\n\n", len(entries)))
			for _, e := range entries {
				next := "—"
				if !e.NextFire.IsZero() {
					next = e.NextFire.Format("2006-01-02 15:04 MST")
				}
				last := "never"
				if !e.LastFire.IsZero() {
					last = e.LastFire.Format("2006-01-02 15:04 MST")
				}
				state := "active"
				if e.Paused {
					state = "paused"
				}
				sb.WriteString(fmt.Sprintf("- %s  id=%s  title=%q  schedule=%q  policy=%s  state=%s  next=%s  last=%s  runs=%d\n",
					e.ID, e.ID, e.Title, e.Schedule, e.CollisionPolicy, state, next, last, e.RunCount))
			}
			return sb.String(), nil
		},
	}
}

// createCronPauseTool builds the cron_pause tool.
func (b *Bridge) createCronPauseTool(sched CronScheduler) agent.Tool {
	return agent.Tool{
		Name:        cron.ToolPause,
		Description: cron.ToolDescriptions[cron.ToolPause],
		Parameters:  json.RawMessage(cron.SchemaPause),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			id, _ := args["id"].(string)
			if strings.TrimSpace(id) == "" {
				return "Error: id is required", nil
			}
			if err := sched.Pause(ctx, id); err != nil {
				return "Error: " + err.Error(), nil
			}
			return fmt.Sprintf("Paused schedule %s.", id), nil
		},
	}
}

// createCronResumeTool builds the cron_resume tool.
func (b *Bridge) createCronResumeTool(sched CronScheduler) agent.Tool {
	return agent.Tool{
		Name:        cron.ToolResume,
		Description: cron.ToolDescriptions[cron.ToolResume],
		Parameters:  json.RawMessage(cron.SchemaResume),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			id, _ := args["id"].(string)
			if strings.TrimSpace(id) == "" {
				return "Error: id is required", nil
			}
			if err := sched.Resume(ctx, id); err != nil {
				return "Error: " + err.Error(), nil
			}
			return fmt.Sprintf("Resumed schedule %s.", id), nil
		},
	}
}

// createCronDeleteTool builds the cron_delete tool.
func (b *Bridge) createCronDeleteTool(sched CronScheduler) agent.Tool {
	return agent.Tool{
		Name:        cron.ToolDelete,
		Description: cron.ToolDescriptions[cron.ToolDelete],
		Parameters:  json.RawMessage(cron.SchemaDelete),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			id, _ := args["id"].(string)
			if strings.TrimSpace(id) == "" {
				return "Error: id is required", nil
			}
			if err := sched.Delete(ctx, id); err != nil {
				return "Error: " + err.Error(), nil
			}
			return fmt.Sprintf("Deleted schedule %s.", id), nil
		},
	}
}

// Compile-time check that *cron.Manager satisfies CronScheduler.
var _ CronScheduler = (*cron.Manager)(nil)