// Package memory — schema definitions for memory tools exposed to the agent.
package memory

// Tool name constants for the memory tools registered with the agent.
const (
	ToolRemember = "memory_remember"
	ToolRecall   = "memory_recall"
	ToolUpdate   = "memory_update"
	ToolForget   = "memory_forget"
)

// ToolDescriptions returns human-readable descriptions for each memory tool,
// keyed by tool name. Mirrors the toolDescriptions map used by the bridge.
var ToolDescriptions = map[string]string{
	ToolRemember: "Store a fact, decision, or preference worth keeping across sessions. Use only for genuinely reusable knowledge, not transient task state. Recall first to avoid duplicates; if the new knowledge contradicts or supersedes an existing memory, use memory_update on that entry's id instead of storing a conflicting one.",
	ToolRecall:   "Retrieve memories previously stored with memory_remember. Returns the most relevant entries (facts, decisions, preferences), each with its id. If anything you learn later contradicts a recalled memory, correct it with memory_update (or memory_forget) using that id.",
	ToolUpdate:   "Modify an existing memory entry's content and/or importance by ID (shown as id=... in recall results). Use to refine or correct a remembered fact, or to replace one that new information has contradicted.",
	ToolForget:   "Permanently delete a memory entry by ID. Use when a memory is outdated or wrong. Destructive — prefer memory_update when possible.",
}

// SchemaRemember is the JSON Schema for the memory_remember tool.
const SchemaRemember = `{
	"type": "object",
	"properties": {
		"kind": {
			"type": "string",
			"description": "Category of memory. One of: fact, preference, decision, task, episode.",
			"enum": ["fact", "preference", "decision", "task", "episode"]
		},
		"content": {
			"type": "string",
			"description": "The knowledge to remember, stated concisely and self-contained."
		},
		"importance": {
			"type": "number",
			"description": "How important this memory is, 0.0 to 1.0. Higher means more likely to surface in recall. Default 0.5.",
			"minimum": 0,
			"maximum": 1
		},
		"tags": {
			"type": "array",
			"items": { "type": "string" },
			"description": "Optional tags for grouping/filtering (e.g. [\"api\",\"config\"])."
		}
	},
	"required": ["kind", "content"]
}`

// SchemaRecall is the JSON Schema for the memory_recall tool.
const SchemaRecall = `{
	"type": "object",
	"properties": {
		"query": {
			"type": "string",
			"description": "What you want to recall (e.g. 'logging conventions', 'why we chose SQLite')."
		},
		"k": {
			"type": "integer",
			"description": "Maximum number of memories to return (optional, default 5).",
			"minimum": 1
		}
	},
	"required": ["query"]
}`

// SchemaUpdate is the JSON Schema for the memory_update tool.
const SchemaUpdate = `{
	"type": "object",
	"properties": {
		"id": {
			"type": "string",
			"description": "The ID of the memory entry to update."
		},
		"content": {
			"type": "string",
			"description": "New content for the entry (optional; omitted keeps existing content)."
		},
		"importance": {
			"type": "number",
			"description": "New importance 0.0-1.0 (optional; omitted keeps existing).",
			"minimum": 0,
			"maximum": 1
		}
	},
	"required": ["id"]
}`

// SchemaForget is the JSON Schema for the memory_forget tool.
const SchemaForget = `{
	"type": "object",
	"properties": {
		"id": {
			"type": "string",
			"description": "The ID of the memory entry to permanently delete."
		}
	},
	"required": ["id"]
}`
