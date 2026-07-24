// Package artifacts — schema definitions for artifact tools exposed to the agent.
package artifacts

// Tool name constants for the artifact tools registered with the agent.
const (
	ToolCreate = "artifact.create"
	ToolRead   = "artifact.read"
	ToolList   = "artifact.list"
	ToolUpdate = "artifact.update"
	ToolDelete = "artifact.delete"
)

// ToolDescriptions returns human-readable descriptions for each artifact tool,
// keyed by tool name. Mirrors the toolDescriptions map used by the bridge.
var ToolDescriptions = map[string]string{
	ToolCreate: "Create a new self-contained HTML artifact document (analysis, plan, report, diagram, etc.) and publish it at /artifact/<uuid>. Returns the UUID and URL. With style=\"default\", structure the page as a designed document (hero header, table of contents, numbered sections, cards/grids, and callout boxes) using the built-in theme classes, rather than plain prose.",
	ToolRead:   "Retrieve the full HTML content of an artifact by UUID.",
	ToolList:   "List artifacts, optionally filtered by tag or project. Returns UUID, title, tags, and timestamps.",
	ToolUpdate: "Replace the HTML content of an existing artifact by UUID. Title and tags may also be updated.",
	ToolDelete: "Permanently delete an artifact by UUID. Destructive.",
}

// SchemaCreate is the JSON Schema for the artifact.create tool.
const SchemaCreate = `{
	"type": "object",
	"properties": {
		"title": {
			"type": "string",
			"description": "Human-readable title for the document. Used in listings and as the page <title>."
		},
		"html": {
			"type": "string",
			"description": "The full HTML document body content (what goes inside <body>). Must be self-contained: no external scripts/stylesheets. Inline <style> and inline SVG/canvas are fine. For rich output with style=\"default\", use the built-in theme component classes: .hero/.eyebrow/.subtitle/.meta, nav.toc, .num, section, .card/.grid-2/.grid-3, .series/.tag/.label, .callout (+.info/.tip/.warning/.danger/.callout-title), blockquote.pull-quote, .finale/.stamp, footer.foot, .charlist. Avoid unbroken walls of text."
		},
		"tags": {
			"type": "array",
			"items": { "type": "string" },
			"description": "Optional tags for grouping/filtering (e.g. [\"plan\",\"api\"])."
		},
		"style": {
			"type": "string",
			"enum": ["default", "none"],
			"description": "Stylesheet to apply. 'default' injects the built-in theme (dark by default with a light fallback) which ships hero, TOC, card, grid, callout, pull-quote, and footer component classes. 'none' uses only the inline <style> in your html. Default 'default'."
		}
	},
	"required": ["title", "html"]
}`

// SchemaRead is the JSON Schema for the artifact.read tool.
const SchemaRead = `{
	"type": "object",
	"properties": {
		"uuid": {
			"type": "string",
			"description": "The UUID of the artifact to read."
		}
	},
	"required": ["uuid"]
}`

// SchemaList is the JSON Schema for the artifact.list tool.
const SchemaList = `{
	"type": "object",
	"properties": {
		"tag": {
			"type": "string",
			"description": "Optional: only return artifacts with this tag."
		},
		"project": {
			"type": "string",
			"description": "Optional: only return artifacts whose project field matches."
		}
	}
}`

// SchemaUpdate is the JSON Schema for the artifact.update tool.
const SchemaUpdate = `{
	"type": "object",
	"properties": {
		"uuid": {
			"type": "string",
			"description": "The UUID of the artifact to update."
		},
		"html": {
			"type": "string",
			"description": "New HTML body content (optional; omitted keeps existing)."
		},
		"title": {
			"type": "string",
			"description": "New title (optional; omitted keeps existing)."
		},
		"tags": {
			"type": "array",
			"items": { "type": "string" },
			"description": "New tags (optional; omitted keeps existing). Replaces existing tags."
		}
	},
	"required": ["uuid"]
}`

// SchemaDelete is the JSON Schema for the artifact.delete tool.
const SchemaDelete = `{
	"type": "object",
	"properties": {
		"uuid": {
			"type": "string",
			"description": "The UUID of the artifact to permanently delete."
		}
	},
	"required": ["uuid"]
}`
