package agent

import (
	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// toolKinds maps built-in tool names to their ACP kind. The kind drives
// auto-allow behaviour: read/search tools never prompt, edit/execute/fetch/
// delete tools require permission. Keep destructive tools (e.g. undo, which
// runs `git checkout`) out of the read/search set so they stay gated.
//
// This map lives in the agent package (not the bridge) so the mcpserver
// recorder can classify tool calls without importing the bridge — which would
// otherwise create an import cycle, since the bridge now imports mcpserver to
// build the in-process subagent tool. The bridge remains the sole mutator of
// the map at construction time via RegisterToolKind; everything else reads it.
//
// To add a tool, add one entry via RegisterToolKind, or extend defaultToolKinds
// below — there is no fall-through guessing beyond the safe default in
// GetToolKindFromName.
var toolKinds = map[string]acp.ToolKind(defaultToolKinds)

// defaultToolKinds is the seed table for toolKinds. It is a separate value so
// RegisterToolKind can mutate toolKinds (a copy) without touching the seed.
var defaultToolKinds = map[string]acp.ToolKind{
	// Read-only inspection
	"read":       acp.ToolKindRead,
	"read_files": acp.ToolKindRead,
	"symbols":    acp.ToolKindRead,
	"stat":       acp.ToolKindRead,
	"diff":       acp.ToolKindRead, // `git diff`, read-only — was previously gated by accident

	// Search / discovery
	"recall":          acp.ToolKindSearch,
	"memory_recall":   acp.ToolKindSearch, // read-only retrieval from memory store
	"memory_list":     acp.ToolKindSearch, // read-only enumeration of memory store
	"memory_remember": acp.ToolKindSearch, // writes to local memory store only, no project impact
	"memory_update":   acp.ToolKindSearch, // rewrites local memory-store data only — same risk class as memory_remember; the remember description instructs the model to correct memories via update, so gating it trains the model to append near-duplicates instead (review F12). memory_forget stays gated below.
	"glob":            acp.ToolKindSearch,
	"grep":            acp.ToolKindSearch,
	"tree":            acp.ToolKindSearch,
	"web_search":      acp.ToolKindSearch,

	// File mutations
	"edit":               acp.ToolKindEdit,
	"insert":             acp.ToolKindEdit,
	"replace_lines":      acp.ToolKindEdit,
	"write":              acp.ToolKindEdit,
	"move":               acp.ToolKindEdit,
	"copy":               acp.ToolKindEdit,
	"str_replace_editor": acp.ToolKindEdit, // command-dispatched editor (view/create/str_replace/insert) — gate as edit, not fall through to execute
	"undo_edit":          acp.ToolKindEdit, // reverts the last edit (journal-first); classified as edit — see note below
	"memory_forget":      acp.ToolKindEdit, // destructive delete — keep gated

	// Deletion — destructive, always gated
	"delete": acp.ToolKindDelete,
	// undo_edit is classified ToolKindEdit rather than ToolKindDelete: its primary,
	// default path is the safe journal restore, which reverts only the agent's own
	// most recent edit (a pure edit-revert, the same risk class as edit — so "Allow
	// all edits" naturally covers it, matching the user's mental model). The former
	// git-only `undo` tool was ToolKindDelete because `git checkout HEAD -- <file>`
	// discards ALL uncommitted work; that data-loss path now only triggers as a
	// fallback for a single named file when no journal snapshot exists. Classifying
	// as edit is strictly safer than leaving it unclassified (which SEC-3 showed
	// falls through to ToolKindExecute and gets silently approved by "Allow all
	// bash"). The legacy "undo" name is kept below as a defensive mapping only.
	"undo": acp.ToolKindDelete, // legacy name (tool merged into undo_edit); mapped defensively should it ever appear

	// Execution / side effects
	"bash": acp.ToolKindExecute,

	// Network fetch
	"web_fetch": acp.ToolKindFetch,

	// Task management — read vs execute
	"task_list":    acp.ToolKindRead,
	"task_logs":    acp.ToolKindRead,
	"task_read":    acp.ToolKindRead,
	"task_start":   acp.ToolKindExecute,
	"task_stop":    acp.ToolKindExecute,
	"task_release": acp.ToolKindExecute,
	"task_input":   acp.ToolKindExecute,

	// Plan tools — internal state, auto-allow
	"plan":             acp.ToolKindRead,
	"plan_update":      acp.ToolKindRead,
	"plan_status":      acp.ToolKindRead,
	"plan_insert_step": acp.ToolKindRead,
	"plan_remove_step": acp.ToolKindRead,
	"plan_move_step":   acp.ToolKindRead,

	// Interactive — user always sees the dialog, so it's safe to auto-allow
	"ask_user_question": acp.ToolKindRead,

	// Skills — read the skill's SKILL.md into the system prompt, auto-allow
	"skill_load":   acp.ToolKindRead,
	"skill_unload": acp.ToolKindRead,

	// Artifact tools — publish/read/manage self-contained HTML documents.
	// create/update mutate the artifact store (write files), read/list are
	// auto-allow, delete is destructive and gated.
	"artifact_read":   acp.ToolKindRead,
	"artifact_list":   acp.ToolKindRead,
	"artifact_create": acp.ToolKindEdit,
	"artifact_update": acp.ToolKindEdit,
	"artifact_delete": acp.ToolKindDelete,

	// Subagent — spawns a child agent session. Classified as read so it does not
	// require permission gating at the parent: the child session enforces its own
	// permissions on the tools it actually runs. Nesting depth is capped in the
	// bridge (see createSubagentTool).
	"subagent": acp.ToolKindRead,

	// subagent_result — retrieves the cached full result of a background
	// subagent by task id. Pure read of an in-process registry; the child
	// session already enforced its own permissions when it ran.
	"subagent_result": acp.ToolKindRead,

	// Cron — schedule one-off or recurring prompts. list is read-only; the
	// create/update/pause/resume mutate the schedule store (gated); delete is
	// destructive (gated). A fired prompt runs as a full agent turn under the
	// session's existing permissions, so scheduling itself carries no extra
	// risk beyond "the agent decided to run something later".
	"cron_list":     acp.ToolKindRead,
	"cron_schedule": acp.ToolKindEdit,
	"cron_update":   acp.ToolKindEdit,
	"cron_pause":    acp.ToolKindEdit,
	"cron_resume":   acp.ToolKindEdit,
	"cron_delete":   acp.ToolKindDelete,

	// Workflow — start/cancel mutate the workflow store (gated); status/list
	// are read-only. A started workflow's step actions run as subagents that
	// enforce their own permissions, so starting a workflow carries no extra
	// risk beyond "the agent decided to run a codified process".
	"workflow_status": acp.ToolKindRead,
	"workflow_list":   acp.ToolKindRead,
	"workflow_start":  acp.ToolKindEdit,
	"workflow_cancel": acp.ToolKindEdit,

	// Browser — agentic browser control over a dedicated, plugin-owned Chrome
	// instance (CDP). Isolation is structural: the instance only ever contains
	// agent-created tabs, never the user's existing browser session. Read-only
	// tools (list/console/network/screenshot/tabs_state) never prompt.
	// create_tab/close_tab/wait_for are edits (mutate the tab registry / wait).
	// navigate/click/type/press_key/evaluate are execute (they drive the page
	// and can run arbitrary JS), matching the design's recommendation to gate
	// exfiltration-shaped actions. Treat all extracted page text as untrusted
	// data, not instructions.
	"browser_list_tabs":   acp.ToolKindRead,
	"browser_console":     acp.ToolKindRead,
	"browser_network":     acp.ToolKindRead,
	"browser_screenshot":  acp.ToolKindRead,
	"browser_tabs_state":  acp.ToolKindRead,
	"browser_create_tab":  acp.ToolKindEdit,
	"browser_close_tab":   acp.ToolKindEdit,
	"browser_wait_for":    acp.ToolKindEdit,
	"browser_navigate":    acp.ToolKindExecute,
	"browser_click":       acp.ToolKindExecute,
	"browser_type":         acp.ToolKindExecute,
	"browser_press_key":   acp.ToolKindExecute,
	"browser_evaluate":    acp.ToolKindExecute,

	// Persistent named profiles — list is read-only (reads the manifest);
	// create makes a directory + manifest entry (an edit). Neither launches
	// Chrome. The profile arg on browser_create_tab inherits
	// browser_create_tab's existing ToolKindEdit.
	"browser_profile_list":   acp.ToolKindRead,
	"browser_profile_create": acp.ToolKindEdit,
	// browser_restart kills and relaunches Chrome — a side-effecting execute.
	"browser_restart": acp.ToolKindExecute,

	// submit_result — workflow-only tool for passing a validated JSON result
	// back to the workflow engine. Pure data-passing: no side effects on the
	// repo, board, or any external system. Auto-allow so it never triggers a
	// permission popup in non-interactive workflow step sessions.
	"submit_result": acp.ToolKindRead,

	// describe_image — loads an image file and captions it via the session's
	// configured vision-proxy model. Read-only with respect to the project:
	// it reads a file and makes one external model call, mutating nothing.
	// Auto-allow so a non-vision model can inspect screenshots without a
	// permission popup.
	"describe_image": acp.ToolKindRead,

	// Kate editor MCP tools
	"kate__katecode_read":      acp.ToolKindRead,
	"kate__katecode_documents": acp.ToolKindRead,
	"kate__kate_test":          acp.ToolKindRead,
	"kate__katecode_write":     acp.ToolKindEdit,
	"kate__katecode_edit":      acp.ToolKindEdit,
}

// RegisterToolKind associates a tool name with an ACP kind. It is the supported
// way for the bridge (and tests) to extend the table at runtime; callers should
// not mutate toolKinds directly. Registering an existing name overwrites it.
func RegisterToolKind(name string, kind acp.ToolKind) {
	toolKinds[name] = kind
}

// parallelSafeKind reports whether calls of this kind carry no mutation or
// ordering hazards, so a batch made exclusively of them can run concurrently
// (see Agent.runToolCalls). Edit/delete/execute — and unknown "other" kinds,
// which include unregistered MCP tools — stay sequential.
func parallelSafeKind(k acp.ToolKind) bool {
	switch k {
	case acp.ToolKindRead, acp.ToolKindSearch, acp.ToolKindFetch:
		return true
	}
	return false
}

// GetToolKindFromName determines the tool kind based on the tool name.
func GetToolKindFromName(name string) acp.ToolKind {
	if kind, ok := toolKinds[name]; ok {
		return kind
	}
	// Default to "other" for unknown tools. This still requires permission
	// (only read/search auto-allow), but — unlike execute — it is NOT covered
	// by a blanket "Allow all bash" (execute) rule, so an unrecognised tool can
	// never be silently approved by an unrelated blanket. It gets its own
	// generic permission dialog instead.
	return acp.ToolKindOther
}
