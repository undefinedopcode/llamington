// Package workflows — tool name constants and JSON Schemas for the workflow.*
// agent tools. Mirrors internal/artifacts/schema.go and internal/cron/schema.go
// so the bridge can register the tools without a structural dependency on the
// engine.
package workflows

// Tool name constants for the workflow tools registered with the agent.
const (
	ToolStart  = "workflow_start"
	ToolStatus = "workflow_status"
	ToolList   = "workflow_list"
	ToolCancel = "workflow_cancel"
)

// ToolDescriptions returns human-readable descriptions for each workflow tool,
// keyed by tool name.
var ToolDescriptions = map[string]string{
	ToolStart:  "Start a new instance of a defined workflow, passing named inputs. The workflow runs to completion (or until a gate/terminal state) and returns the instance id and final status. Use for codified, multi-step, stateful agent processes that should be repeatable and resumable. When notifications are configured, a new turn is delivered to this session when the workflow completes, fails, or is cancelled — no need to poll workflow_status. A workflow may cap how many of its instances run at once; starting one past the cap fails with a concurrency-limit error instead of queueing, so wait for the running instance or cancel it.",
	ToolStatus: "Get the current status, state, and history of a workflow instance by id. Returns the current state, the context snapshot, and the per-state step log.",
	ToolList:   "List available workflow definitions and any running/recent instances. Returns each definition's name, description, and state count, plus instance ids with their current status.",
	ToolCancel: "Cancel a running workflow instance. The current step (if any) is abandoned and the instance is marked cancelled. Destructive to in-flight work.",
}

// SchemaStart is the JSON Schema for the workflow_start tool.
const SchemaStart = `{
	"type": "object",
	"properties": {
		"name": {
			"type": "string",
			"description": "The workflow definition name to start (from workflow_list)."
		},
		"inputs": {
			"type": "object",
			"description": "Named input values for this run, keyed by the workflow's input names. Missing inputs use their defaults.",
			"additionalProperties": true
		}
	},
	"required": ["name"]
}`

// SchemaStatus is the JSON Schema for the workflow_status tool.
const SchemaStatus = `{
	"type": "object",
	"properties": {
		"id": {
			"type": "string",
			"description": "The workflow instance id (returned by workflow_start)."
		}
	},
	"required": ["id"]
}`

// SchemaList is the JSON Schema for the workflow_list tool.
const SchemaList = `{
	"type": "object",
	"properties": {
		"include_definitions": {
			"type": "boolean",
			"description": "If true (default), include the catalog of available workflow definitions alongside instances."
		}
	}
}`

// SchemaCancel is the JSON Schema for the workflow_cancel tool.
const SchemaCancel = `{
	"type": "object",
	"properties": {
		"id": {
			"type": "string",
			"description": "The workflow instance id to cancel."
		}
	},
	"required": ["id"]
}`