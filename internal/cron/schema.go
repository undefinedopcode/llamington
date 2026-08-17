// Package cron — schema definitions for the cron/scheduled-prompt tools
// exposed to the agent. The tool names and JSON Schemas live here so the bridge
// can register the tools without a structural dependency on the manager.
package cron

// Tool name constants for the cron tools registered with the agent.
const (
	ToolSchedule = "cron.schedule"
	ToolUpdate   = "cron.update"
	ToolList     = "cron.list"
	ToolPause    = "cron.pause"
	ToolResume   = "cron.resume"
	ToolDelete   = "cron.delete"
)

// ToolDescriptions returns human-readable descriptions for each cron tool,
// keyed by tool name.
var ToolDescriptions = map[string]string{
	ToolSchedule: "Schedule a one-off or recurring prompt that fires as a full agent turn in this session. The schedule is a crontab 5-field expression (e.g. \"0 */2 * * *\" for every 2 hours) or a Go duration string (e.g. \"2h\", \"45m\"). A fired prompt runs with the same tools and permissions as the session that created it. Use for periodic monitoring, recurring housekeeping, or one-off delayed reminders — not for long-running shell processes (use task_start for those).",
	ToolUpdate:   "Update an existing scheduled prompt: its prompt text, schedule, or collision policy. Pass only the fields you want to change.",
	ToolList:     "List scheduled prompts for this session. Returns each entry's id, title, schedule, next-fire time, paused state, and last-fire time.",
	ToolPause:    "Pause a scheduled prompt so it stops firing until resumed. The entry is kept (not deleted).",
	ToolResume:   "Resume a paused scheduled prompt.",
	ToolDelete:   "Permanently remove a scheduled prompt. Destructive.",
}

// CollisionPolicyQueue (default) appends a fired prompt to the session's prompt
// queue and runs it when the session is idle.
const CollisionPolicyQueue = "queue"

// CollisionPolicySkip drops a fired prompt when the session is busy (or the
// queue is non-empty) and reschedules for the next interval. Prevents pile-up
// from high-frequency recurring tasks.
const CollisionPolicySkip = "skip"

// CollisionPolicyInterrupt cancels the active turn (as session Cancel) then
// runs the fired prompt next. Gated behind config AllowInterrupt (default
// false) because it can discard in-flight work.
const CollisionPolicyInterrupt = "interrupt"

// SchemaSchedule is the JSON Schema for the cron.schedule tool.
const SchemaSchedule = `{
	"type": "object",
	"properties": {
		"title": {
			"type": "string",
			"description": "Short human label for the schedule (shown in listings and notifications)."
		},
		"prompt": {
			"type": "string",
			"description": "The prompt text to fire as a full agent turn. Keep it self-contained — a fired turn has no access to the user's current attention; spell out the task fully (which boards, which commands, what summary format)."
		},
		"schedule": {
			"type": "string",
			"description": "Either a crontab 5-field expression (min hour dom month dow, e.g. \"0 */2 * * *\" for every 2 hours, \"0 18 * * 1-5\" for weekdays at 18:00) or a Go duration string (e.g. \"2h\", \"45m\", \"10m\"). Crontab expressions use the host local timezone."
		},
		"one_off": {
			"type": "boolean",
			"description": "If true, the schedule fires once and is then auto-deleted. Defaults to false (recurring)."
		},
		"collision_policy": {
			"type": "string",
			"enum": ["queue", "skip", "interrupt"],
			"description": "What to do when a fire collides with an already-active turn. \"queue\" (default) waits its turn; \"skip\" drops this fire and reschedules; \"interrupt\" cancels the active turn then runs this fire (only allowed when the host enables it)."
		}
	},
	"required": ["title", "prompt", "schedule"]
}`

// SchemaUpdate is the JSON Schema for the cron.update tool.
const SchemaUpdate = `{
	"type": "object",
	"properties": {
		"id": {
			"type": "string",
			"description": "The schedule entry id to update."
		},
		"prompt": {
			"type": "string",
			"description": "New prompt text (optional; omitted keeps existing)."
		},
		"schedule": {
			"type": "string",
			"description": "New schedule expression (optional; omitted keeps existing). Changing the schedule recomputes the next-fire time."
		},
		"collision_policy": {
			"type": "string",
			"enum": ["queue", "skip", "interrupt"],
			"description": "New collision policy (optional; omitted keeps existing)."
		}
	},
	"required": ["id"]
}`

// SchemaList is the JSON Schema for the cron.list tool.
const SchemaList = `{
	"type": "object",
	"properties": {
		"paused": {
			"type": "boolean",
			"description": "Optional: when true return only paused entries; when false return only active entries; omit for all."
		}
	}
}`

// SchemaPause is the JSON Schema for the cron.pause tool.
const SchemaPause = `{
	"type": "object",
	"properties": {
		"id": {
			"type": "string",
			"description": "The schedule entry id to pause."
		}
	},
	"required": ["id"]
}`

// SchemaResume is the JSON Schema for the cron.resume tool.
const SchemaResume = `{
	"type": "object",
	"properties": {
		"id": {
			"type": "string",
			"description": "The schedule entry id to resume."
		}
	},
	"required": ["id"]
}`

// SchemaDelete is the JSON Schema for the cron.delete tool.
const SchemaDelete = `{
	"type": "object",
	"properties": {
		"id": {
			"type": "string",
			"description": "The schedule entry id to permanently delete."
		}
	},
	"required": ["id"]
}`