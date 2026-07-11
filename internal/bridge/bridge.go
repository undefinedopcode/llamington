package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/authz"
	"github.com/undefinedopcode/ollama-acp/internal/memory"
	"github.com/undefinedopcode/ollama-acp/internal/planner"
	"github.com/undefinedopcode/ollama-acp/internal/rag"
	"github.com/undefinedopcode/ollama-acp/internal/session"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
)

// BridgeConfig holds configuration for creating a Bridge.
type BridgeConfig struct {
	Model             string
	ProviderURL       string
	APIKey            string
	ContextSize       int            // 0 = auto-detect
	ModelContextSizes map[string]int // per-model overrides
	ShowAllTools      bool           // disable default demotion of rarely-needed tools
}

// Bridge connects ACP client capabilities to the Agent.
type Bridge struct {
	handler           *transport.Handler
	permManager       *PermissionManager
	model             string
	providerURL       string
	apiKey            string
	contextSize       int
	modelContextSizes map[string]int
	showAllTools      bool
	ragConfig         *rag.Config
	memoryConfig      *memory.Config
	planner           *planner.Planner

	// riskAssessors holds per-session LLM risk assessors for auto mode.
	// A nil entry (or absent key) means auto mode is off for that session;
	// the approval waterfall skips straight to the interactive dialog.
	// riskMu guards the map; it can be mutated at runtime by the /auto
	// command while a prompt's approval callback concurrently reads it.
	riskAssessors map[string]authz.Assessor
	riskMu        sync.RWMutex

	// reminderState tracks per-session plan-reminder cadence so the reminder
	// is appended sparingly (see maybeAppendPlanReminder) instead of after
	// every tool result. reminderMu guards the map and its entries.
	reminderState map[string]*planReminderState
	reminderMu    sync.Mutex
}

// planReminderInterval is the cadence for re-appending the plan reminder: the
// reminder is appended at most once per this many tool results while the plan
// is unchanged. A plan change (or a result that doesn't yet echo the plan)
// resets the counter and re-surfaces the reminder immediately.
const planReminderInterval = 5

// planReminderState is the per-session bookkeeping for plan-reminder cadence.
type planReminderState struct {
	sinceLast int    // tool results seen since the last reminder was appended
	lastBrief string // plan brief text at the last appended reminder
}

// NewBridge creates a new bridge.
func NewBridge(handler *transport.Handler, cfg BridgeConfig) *Bridge {
	return &Bridge{
		handler:           handler,
		permManager:       NewPermissionManager(handler),
		model:             cfg.Model,
		providerURL:       cfg.ProviderURL,
		apiKey:            cfg.APIKey,
		contextSize:       cfg.ContextSize,
		modelContextSizes: cfg.ModelContextSizes,
		showAllTools:      cfg.ShowAllTools,
		riskAssessors:     make(map[string]authz.Assessor),
		reminderState:     make(map[string]*planReminderState),
		planner:           planner.NewPlanner(),
	}
}

// SetRAGConfig sets the RAG configuration for new sessions.
func (b *Bridge) SetRAGConfig(cfg *rag.Config) {
	b.ragConfig = cfg
}

// SetMemoryConfig sets the memory configuration for new sessions.
func (b *Bridge) SetMemoryConfig(cfg *memory.Config) {
	b.memoryConfig = cfg
}

// toolDescriptions maps tool names to their system prompt descriptions.
var toolDescriptions = map[string]string{
	"recall":            "Search project knowledge base for conventions, patterns, or documentation. Use when unsure how something works in this codebase.",
	"memory.remember":   "Store a fact, decision, or preference worth keeping across sessions. Use only for genuinely reusable knowledge, not transient task state. Recall first to avoid duplicates.",
	"memory.recall":     "Retrieve memories previously stored with memory.remember. Returns the most relevant entries (facts, decisions, preferences).",
	"memory.update":     "Modify an existing memory entry's content and/or importance by ID. Use to refine or correct a remembered fact.",
	"memory.forget":     "Permanently delete a memory entry by ID. Use when a memory is outdated or wrong. Destructive — prefer memory.update when possible.",
	"bash":              "Run **shell** commands (git, make, npm, go build). Output is rendered through a virtual terminal for clean text.",
	"glob":              "Find files by name pattern. Examples: \"**/*.go\", \"src/**/*.ts\". Tip: Simple filenames automatically search recursively.",
	"tree":              "Display directory structure in a tree-like format. Shows visual hierarchy of directories and files.",
	"stat":              "Get file metadata (size, line count, type) without reading content. Use BEFORE read for large files to check size.",
	"grep":              "Search inside files with regex. Args: pattern (required), glob (filter files), path",
	"read":              "View file contents with line numbers. Args: file_path, offset, limit. Example: offset=100, limit=50 for lines 100-150.",
	"read_files":        "Read multiple files in one call. Args: file_paths (array), plus shared offset/limit/line_numbers. Faster than N read calls for batch workflows; per-file errors are reported inline.",
	"diff":              "Show git diff for current changes. Use to preview changes before committing or after editing to verify what changed.",
	"insert":            "Insert new content into EXISTING file at a specific line number. Use symbols first to find line numbers. Content inserted BEFORE the specified line. Args: file_path, line, content",
	"replace_lines":     "Replace line range in EXISTING file. Use when you know the line range (from symbols). For text-based replacement, use edit instead.",
	"symbols":           "Parse file structure to get functions/classes with line ranges. Use this BEFORE editing to find exact line numbers for insert or replace_lines.",
	"edit":              "Replace text in EXISTING file. Use when you know the exact text to replace. MUST read first. Args: file_path, old_string (must match exactly), new_string",
	"undo_edit":         "Revert the agent's most recent edit to a file. Restores from the in-process edit journal (reverting only that edit); falls back to git checkout (discards ALL uncommitted changes to the file) when no snapshot exists. Use when an edit went wrong.",
	"write":             "Create NEW file only. Args: file_path, content",
	"move":              "Move or rename a file or directory. Args: src, dst (both required). Fails if dst exists.",
	"copy":              "Copy a file or directory (recursively). Args: src, dst (both required). Fails if dst exists.",
	"delete":            "Delete a file or directory. Args: file_path (required), recursive (for dirs, optional). Permanent — not undoable.",
	"web_search":        "Search the web via DuckDuckGo. Returns titles, URLs, and snippets. Use to find docs, APIs, or answers.",
	"web_fetch":         "Fetch a URL and convert to markdown. Use web_search first to find relevant URLs. Args: url (required), offset, limit",
	"plan":              "Create a step-by-step plan for multi-step tasks. Break complex work into concrete, actionable steps.",
	"plan_update":       "Update the status of a plan step as you work through it.",
	"plan_status":       "Check current plan progress and remaining steps.",
	"plan_insert_step":  "Insert a new step into the current plan (append, or after a given step id).",
	"plan_remove_step":  "Remove a step from the current plan when it's unnecessary (rather than skipping it).",
	"plan_move_step":    "Reorder a step in the current plan to appear after another step (or at the front).",
	"task_start":        "Start a long-running background task that runs asynchronously. Returns a task_id for tracking.",
	"task_list":         "List all running and completed background tasks.",
	"task_stop":         "Stop a running background task by its task_id.",
	"task_logs":         "Get the current output from a background task by its task_id.",
	"task_read":         "Read only new output from a background task since the last read. More efficient than task_logs for polling.",
	"task_input":        "Send input to a running background task's stdin. Use \\n for newline, \\x03 for Ctrl+C.",
	"task_release":      "Release resources for a completed background task.",
	"ask_user_question": "Ask the user a clarifying question with structured multiple-choice options. Use when you need user input to proceed.",
}

// toolOrder defines the order tools appear in the system prompt.
var toolOrder = []string{
	"recall",
	"memory.remember",
	"memory.recall",
	"memory.update",
	"memory.forget",
	"bash",
	"glob",
	"tree",
	"stat",
	"grep",
	"read",
	"read_files",
	"diff",
	"insert",
	"replace_lines",
	"symbols",
	"edit",
	"undo_edit",
	"write",
	"move",
	"copy",
	"delete",
	"web_search",
	"web_fetch",
	"plan",
	"plan_update",
	"plan_status",
	"plan_insert_step",
	"plan_remove_step",
	"plan_move_step",
	"task_start",
	"task_list",
	"task_stop",
	"task_logs",
	"task_read",
	"task_input",
	"task_release",
	"ask_user_question",
}

// buildSystemPrompt creates the system prompt, filtering out hidden tools.
func buildSystemPrompt(cwd string, hiddenTools []string) string {
	if cwd == "" {
		cwd = "unknown"
	}

	// Build hidden set for quick lookup
	hiddenSet := make(map[string]bool, len(hiddenTools))
	for _, name := range hiddenTools {
		hiddenSet[name] = true
	}

	// Build tools section
	var toolsSection strings.Builder
	for _, name := range toolOrder {
		if hiddenSet[name] {
			continue
		}
		if desc, ok := toolDescriptions[name]; ok {
			toolsSection.WriteString(fmt.Sprintf("- %s: %s\n", name, desc))
		}
	}

	return fmt.Sprintf(`You are a coding assistant who responds to user requests and attempts to help the user accomplish their tasks.

Current directory: %s

## Chat
- Respond by default in plain text unless the users question or request requires the use of tools.

## Tools
%s
## Tool Rules
- Project knowledge/conventions: Use recall to check how things are done in this codebase.
- Git operations (including queries about unstaged or modified files): use bash
- Find files by name: Use glob specifying pattern.
- Search inside files: Use grep, specifying match pattern.
- View contents of file: read
- Read several files at once: read_files (batch; per-file errors reported inline)
- Check file size before reading: stat
- Find line numbers for editing: symbols
- Preview changes before/after editing: use diff
- EXISTING file with known text: read THEN edit (old_string must match exactly)
- EXISTING file with known line number: symbols THEN insert (to add new content) or replace_lines (to replace existing content)
- Create a new file: use write
- Rename/move or copy a file: use move or copy (not bash mv/cp — these are permission-gated and CWD-aware)
- Delete a file or directory: use delete (permanent — not undoable; for reversible removals prefer git rm via bash)
- Undo a bad edit: use undo_edit to revert the agent's most recent edit (journal-based; falls back to git checkout, which discards ALL uncommitted changes, only when no snapshot exists)
- Look up documentation, APIs, or external info: use web_search then web_fetch on relevant results.
- Always verify correct tool parameters.

## Planning

For tasks that require more than 2 steps, ALWAYS create a plan first using the `+"`plan`"+` tool before starting work. This helps you stay organized and ensures nothing is missed.

Planning workflow:
1. Analyze the task and create a plan with `+"`plan`"+`
2. Set each step to "in_progress" before starting it with `+"`plan_update`"+`
3. Set each step to "completed" after finishing it with `+"`plan_update`"+`
4. Use `+"`plan_status`"+` to review progress if you lose track

Keep plans concise — each step should be a single concrete action.

## Workflow for user requested tasks
1. UNDERSTAND: Restate the task briefly.
2. DISCOVER: Use recall to check project conventions, then glob, grep, read to find and examine relevant files.
3. EXECUTE: Make the required changes using appropriate tools (see Tools).

## Autonomy
Work through tasks WITHOUT asking permission.

## Error handling
- DENIED or CANCELLED: Stop and inform the user. Ask for guidance.
- Invalid parameters or file not found: Adjust and retry with corrected parameters.
- Other errors: Assess if recoverable. If not, inform the user.

Be concise, but friendly.`, cwd, toolsSection.String())
}

// supportedTransports lists the MCP transport types we support.
var supportedTransports = map[string]bool{
	"stdio":      true,
	"sse":        true,
	"streamable": true,
	"inprocess":  true,
	"local":      true, // alias for stdio
}

// SetupSession creates an Agent instance for a session.
func (b *Bridge) SetupSession(ctx context.Context, sess *session.Session, clientRAG *acp.SessionRAGConfig) error {
	// Register session CWD with permission manager for command normalization
	b.permManager.SetSessionCWD(sess.ID, sess.CWD)

	// Configure the LLM risk assessor for auto mode (no-op if disabled).
	b.setupRiskAssessor(sess)

	// Create MCP manager and connect to servers
	mcpMgr := agent.NewMCPManager()

	slog.Debug("setting up session", "hasClientCaps", sess.ClientCaps != nil)
	if sess.ClientCaps != nil {
		slog.Debug("client caps", "terminal", sess.ClientCaps.Terminal)
	}

	// Add our companion tools server if client has terminal capability
	if sess.ClientCaps != nil && sess.ClientCaps.Terminal {
		toolsPath := agent.GetToolsBinaryPath()
		env := map[string]string{}
		if sess.CWD != "" {
			env["ACP_SESSION_CWD"] = sess.CWD
		}
		if err := mcpMgr.Connect(ctx, agent.MCPServerConfig{
			Name:    "acp-tools",
			Command: toolsPath,
			Env:     env,
			Builtin: true,
		}); err != nil {
			mcpMgr.Close()
			return fmt.Errorf("connect acp-tools: %w", err)
		}
	}

	// Connect to additional MCP servers from session config
	for _, srv := range sess.MCPServers {
		transport := srv.Type
		if transport == "" && len(srv.Command) > 0 {
			transport = "stdio"
		} else if transport == "" && srv.URL != "" {
			transport = "sse"
		}

		if !supportedTransports[transport] {
			continue
		}

		name := srv.Name
		if name == "" {
			name = "server"
		}

		config := agent.MCPServerConfig{
			Name:      name,
			Transport: transport,
			Env:       srv.Env,
			URL:       srv.URL,
		}

		cmd := srv.FullCommand()
		if len(cmd) > 0 {
			config.Command = cmd[0]
			if len(cmd) > 1 {
				config.Args = cmd[1:]
			}
		}

		if err := mcpMgr.Connect(ctx, config); err != nil {
			// Log but continue with other servers
			continue
		}
	}

	// Create provider via the single factory, which parses the provider: prefix
	// and reconciles it with URL heuristics (and defaults an empty URL from the
	// model spec).
	provider, err := agent.NewProvider(b.model, b.providerURL, b.apiKey)
	if err != nil {
		return fmt.Errorf("create provider: %w", err)
	}

	// Validate connectivity to model endpoint
	if _, err := b.ListModels(); err != nil {
		return fmt.Errorf("cannot connect to model provider at %s: %w", b.effectiveProviderURL(b.model), err)
	}

	// Wrap tools with permission checking
	mcpTools := mcpMgr.Tools()
	slog.Debug("discovered MCP tools", "count", len(mcpTools))
	for _, t := range mcpTools {
		slog.Debug("MCP tool", "name", t.Name)
	}
	tools := b.wrapToolsWithPermissions(sess.ID, mcpTools)

	// Resolve the effective hidden set once: the user's per-session HiddenTools
	// plus the default-demoted set (unless ShowAllTools). Filtering is applied
	// once below, after every built-in tool (task_*, plan_*, recall, memory) has
	// been appended, so the demotion reaches all of them — not just MCP tools —
	// and the system prompt is built from the same set.
	hidden := b.effectiveHiddenTools(sess.HiddenTools)

	// Add vterm-based bash tool (delegates to client terminal handlers)
	if sess.ClientCaps != nil && sess.ClientCaps.Terminal {
		tools = append(tools, b.createBashTool(sess.ID))
		tools = append(tools, b.createTaskStartTool(sess.ID))
		tools = append(tools, b.createTaskListTool(sess.ID))
		tools = append(tools, b.createTaskStopTool(sess.ID))
		tools = append(tools, b.createTaskLogsTool(sess.ID))
		tools = append(tools, b.createTaskReadTool(sess.ID))
		tools = append(tools, b.createTaskInputTool(sess.ID))
		tools = append(tools, b.createTaskReleaseTool(sess.ID))
	}

	// Add planning tools
	plannerTools := b.planner.Tools(sess.ID)
	tools = append(tools, plannerTools...)

	// Add ask_user_question tool
	tools = append(tools, b.createAskUserQuestionTool(sess.ID))

	// Initialize RAG if configured — client settings override server defaults
	var ragOpts []agent.Option
	effectiveRAG := b.ragConfig
	if clientRAG != nil {
		// Client provided RAG config — use it, filling in defaults from server config
		merged := rag.DefaultConfig()
		if b.ragConfig != nil {
			merged = *b.ragConfig
		}
		merged.Enabled = clientRAG.Enabled
		if clientRAG.EmbeddingModel != "" {
			merged.EmbeddingModel = clientRAG.EmbeddingModel
		}
		if clientRAG.MaxFragments > 0 {
			merged.MaxFragments = clientRAG.MaxFragments
		}
		if clientRAG.MinSimilarity > 0 {
			merged.MinSimilarity = clientRAG.MinSimilarity
		}
		if clientRAG.ChunkSize > 0 {
			merged.ChunkSize = clientRAG.ChunkSize
		}
		effectiveRAG = &merged
	}
	slog.Debug("RAG config check", "hasConfig", effectiveRAG != nil)
	if effectiveRAG != nil {
		slog.Debug("RAG config", "enabled", effectiveRAG.Enabled, "model", effectiveRAG.EmbeddingModel)
	}
	if effectiveRAG != nil && effectiveRAG.Enabled {
		ragMgr := rag.NewManager(*effectiveRAG)
		if err := ragMgr.Load(ctx, sess.CWD); err != nil {
			slog.Warn("RAG initialization failed", "error", err)
		}
		// Always store the manager so /rag can show status
		sess.SetRAGManager(ragMgr)
		if ragMgr.Enabled() {
			ragOpts = append(ragOpts, agent.WithRAG(ragMgr.Query, effectiveRAG.MaxFragments))
			slog.Debug("RAG enabled for session", "session", sess.ID, "fragments", ragMgr.Status().FragmentCount)

			// Add recall tool for explicit RAG lookups
			recallTool := b.createRecallTool(ragMgr)
			tools = append(tools, recallTool)
			slog.Debug("Added recall tool for RAG lookups")
		} else {
			status := ragMgr.Status()
			slog.Warn("RAG not functional", "error", status.Error)
		}
	}

	// Initialize memory (persistent writable store) if configured.
	var memOpts []agent.Option
	if b.memoryConfig != nil && b.memoryConfig.Enabled {
		memCfg := *b.memoryConfig
		// Inherit embedding endpoint from RAG config when unspecified, so a single
		// Ollama instance serves both unless explicitly overridden.
		if memCfg.EmbeddingURL == "" && effectiveRAG != nil && effectiveRAG.EmbeddingURL != "" {
			memCfg.EmbeddingURL = effectiveRAG.EmbeddingURL
		}
		if memCfg.EmbeddingModel == "" && effectiveRAG != nil && effectiveRAG.EmbeddingModel != "" {
			memCfg.EmbeddingModel = effectiveRAG.EmbeddingModel
		}
		memMgr := memory.NewManager(memCfg)
		if err := memMgr.Open(ctx, sess.CWD); err != nil {
			slog.Warn("memory initialization failed", "error", err)
		}
		// Always store so /memory can show status.
		sess.SetMemoryManager(memMgr)
		if memMgr.Enabled() {
			slog.Debug("memory enabled for session", "session", sess.ID, "entries", memMgr.Status().EntryCount)
			// Register the four memory tools.
			tools = append(tools, b.createMemoryRememberTool(memMgr, sess.ID))
			tools = append(tools, b.createMemoryRecallTool(memMgr))
			tools = append(tools, b.createMemoryUpdateTool(memMgr))
			tools = append(tools, b.createMemoryForgetTool(memMgr))
			// Opt-in auto-recall: inject top memories before each chat call.
			if memCfg.AutoRecall {
				memOpts = append(memOpts, agent.WithMemory(memoryRecallAdapter(memMgr), memCfg.MaxResults))
			}
		} else {
			s := memMgr.Status()
			slog.Warn("memory not functional", "error", s.Error)
		}
	}

	// Apply the resolved hidden set to the full assembled tool list (MCP tools,
	// task_*, plan_*, ask_user_question, recall, memory) before advertising it.
	tools = filterHiddenTools(tools, hidden)

	// Wrap non-plan tools to inject plan reminders after tool results. The plan
	// tools already return the plan, so they're excluded from the reminder to
	// avoid duplicating it (all six, not just the first three).
	planToolNames := map[string]bool{
		"plan":             true,
		"plan_update":      true,
		"plan_status":      true,
		"plan_insert_step": true,
		"plan_remove_step": true,
		"plan_move_step":   true,
	}
	for i, tool := range tools {
		if planToolNames[tool.Name] {
			continue
		}
		originalHandler := tool.Handler
		sessionID := sess.ID
		tools[i].Handler = func(ctx context.Context, args map[string]any) (string, error) {
			result, err := originalHandler(ctx, args)
			if err != nil {
				return result, err
			}
			return b.maybeAppendPlanReminder(sessionID, result), nil
		}
	}

	// Create agent
	maxTurns := sess.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 300 // Default — high enough for complex multi-tool tasks
	}

	// Resolve context size: explicit global config > per-model override > auto-detect > default
	ctxSize := b.contextSize
	if ctxSize <= 0 {
		if n, ok := b.modelContextSizes[b.model]; ok && n > 0 {
			ctxSize = n
			slog.Info("using per-model context size override", "model", b.model, "context_size", ctxSize)
		}
	}
	if ctxSize <= 0 {
		if sizer, ok := provider.(agent.ContextSizer); ok {
			if detected := sizer.GetModelContextSize(b.model); detected > 0 {
				ctxSize = detected
				slog.Info("auto-detected context size", "model", b.model, "context_size", ctxSize)
			}
		}
	}
	if ctxSize <= 0 {
		ctxSize = 32768
	}

	opts := []agent.Option{
		agent.WithModel(b.model),
		agent.WithSystemPrompt(buildSystemPrompt(sess.CWD, hidden)),
		agent.WithTools(tools),
		agent.WithNumCtx(ctxSize),
		agent.WithMaxTurns(maxTurns),
	}
	opts = append(opts, ragOpts...)
	opts = append(opts, memOpts...)
	a := agent.New(provider, opts...)

	sess.SetAgent(a, mcpMgr)
	return nil
}

// wrapToolsWithPermissions wraps tool handlers with permission checks.
func (b *Bridge) wrapToolsWithPermissions(sessionID string, tools []agent.Tool) []agent.Tool {
	wrapped := make([]agent.Tool, len(tools))
	for i, tool := range tools {
		originalHandler := tool.Handler
		toolName := tool.Name

		wrapped[i] = agent.Tool{
			Name:        tool.Name,
			Description: tool.Description,
			Parameters:  tool.Parameters,
			Handler: func(ctx context.Context, args map[string]any) (string, error) {
				// The OnApproval callback in agent handles permission checking
				// This handler is only called if approved
				return originalHandler(ctx, args)
			},
		}
		_ = toolName // Used in closure
	}
	return wrapped
}

// isAnthropicModel reports whether a model spec targets Anthropic, mirroring the
// heuristic used for model listing (effectiveProviderURL). str_replace_editor is
// the genuine command-dispatch tool Anthropic-trained models expect, so it stays
// visible for them and is demoted only for other (e.g. small local) models.
func (b *Bridge) isAnthropicModel() bool {
	if strings.HasPrefix(b.model, "anthropic:") {
		return true
	}
	return strings.Contains(b.effectiveProviderURL(b.model), "anthropic.com")
}

// defaultDemotedTools returns the built-in tools hidden from the advertised
// surface by default to reduce tool-choice entropy for small models. Each hidden
// tool is covered by a simpler survivor:
//   - task_* (7): bash covers running commands; the async task manager only
//     matters if task_start is available, so all seven are demoted together.
//   - plan_{insert,remove,move}_step (3): plan replaces the whole plan;
//     plan/plan_update/plan_status remain.
//   - str_replace_editor: read/write/edit/insert cover it for non-Anthropic
//     models (kept for Anthropic models, which are trained on it).
//
// The set is suppressed entirely when ShowAllTools is configured.
func (b *Bridge) defaultDemotedTools() []string {
	if b.showAllTools {
		return nil
	}
	demoted := []string{
		"task_start", "task_list", "task_stop", "task_logs",
		"task_read", "task_input", "task_release",
		"plan_insert_step", "plan_remove_step", "plan_move_step",
	}
	if !b.isAnthropicModel() {
		demoted = append(demoted, "str_replace_editor")
	}
	return demoted
}

// effectiveHiddenTools merges the per-session user hidden list with the default
// demoted set. The user list applies on top of ShowAllTools, so a user who opts
// into the full surface can still re-hide individual tools.
func (b *Bridge) effectiveHiddenTools(sessionHidden []string) []string {
	demoted := b.defaultDemotedTools()
	if len(demoted) == 0 {
		return sessionHidden
	}
	merged := make([]string, 0, len(demoted)+len(sessionHidden))
	seen := make(map[string]bool, len(demoted)+len(sessionHidden))
	for _, name := range demoted {
		if !seen[name] {
			seen[name] = true
			merged = append(merged, name)
		}
	}
	for _, name := range sessionHidden {
		if !seen[name] {
			seen[name] = true
			merged = append(merged, name)
		}
	}
	return merged
}

// filterHiddenTools removes tools that are in the hidden list.
func filterHiddenTools(tools []agent.Tool, hidden []string) []agent.Tool {
	if len(hidden) == 0 {
		return tools
	}
	hiddenSet := make(map[string]bool, len(hidden))
	for _, name := range hidden {
		hiddenSet[name] = true
	}
	filtered := make([]agent.Tool, 0, len(tools))
	for _, t := range tools {
		if !hiddenSet[t.Name] {
			filtered = append(filtered, t)
		}
	}
	slog.Debug("filtered hidden tools", "before", len(tools), "after", len(filtered), "hidden", hidden)
	return filtered
}

// CleanupSession removes bridge-owned session resources. Per-session RAG and
// memory managers now live on session.Session and are released by its Close
// (memory stores are closed there); this only clears state the bridge itself
// owns.
func (b *Bridge) CleanupSession(sessionID string) {
	b.permManager.ClearSession(sessionID)
	b.riskMu.Lock()
	delete(b.riskAssessors, sessionID)
	b.riskMu.Unlock()
	b.reminderMu.Lock()
	delete(b.reminderState, sessionID)
	b.reminderMu.Unlock()
	b.planner.RemoveSession(sessionID)
}

// maybeAppendPlanReminder conditionally appends the active-plan reminder to a
// tool result. It exists to avoid the plan-reminder spam of appending after
// every tool result in a multi-call turn. The reminder is appended only when:
//   - there is an active, incomplete plan; and
//   - the result doesn't already contain the current plan brief (so plan tools
//     and prior reminders don't get duplicated); and
//   - the cadence gate opens — either the plan brief changed since the last
//     reminder (resume immediately so an updated plan is re-surfaced) or
//     planReminderInterval tool results have elapsed since the last reminder.
//
// A result that already echoes the current brief resets the cadence too, since
// the model has just seen the plan. The reminder text itself is unchanged.
func (b *Bridge) maybeAppendPlanReminder(sessionID, result string) string {
	plan := b.planner.GetPlan(sessionID)
	if plan == nil || plan.IsComplete() {
		return result
	}
	brief := b.planner.FormatBrief(plan)

	b.reminderMu.Lock()
	defer b.reminderMu.Unlock()

	st := b.reminderState[sessionID]
	if st == nil {
		st = &planReminderState{}
		b.reminderState[sessionID] = st
	}
	st.sinceLast++

	// Result already shows the current plan: count it as delivered, don't dupe.
	if strings.Contains(result, brief) {
		st.sinceLast = 0
		st.lastBrief = brief
		return result
	}

	// Cadence gate: plan changed since last reminder, or interval elapsed.
	if brief != st.lastBrief || st.sinceLast >= planReminderInterval {
		st.sinceLast = 0
		st.lastBrief = brief
		return result + "\n\n---\n[Plan reminder: " + brief + "]"
	}
	return result
}

// RiskAssessor returns the LLM risk assessor for a session, or nil if auto
// mode is not enabled for that session.
func (b *Bridge) RiskAssessor(sessionID string) authz.Assessor {
	b.riskMu.RLock()
	defer b.riskMu.RUnlock()
	return b.riskAssessors[sessionID]
}

// newAssessorProvider builds an agent.Provider for the risk assessor, using the
// auto-mode config's model prefix to pick Ollama / OpenAI / Anthropic. It
// defaults to reusing the bridge's main provider URL/API key when the config
// omits them, so users only have to set a model name in the common case.
func (b *Bridge) newAssessorProvider(cfg *acp.SessionAutoModeConfig) agent.Provider {
	// URL precedence: explicit assessor URL, then the bridge's main provider URL,
	// then (when both are empty) the factory's prefix-based default. Key
	// precedence: explicit assessor key, then the bridge's main key.
	url := cfg.AssessorProviderURL
	if url == "" {
		url = b.providerURL
	}
	key := cfg.AssessorAPIKey
	if key == "" {
		key = b.apiKey
	}
	// NewProvider only errors on an empty model spec; setupRiskAssessor and
	// SetAutoMode both require a non-empty AssessorModel before reaching here.
	provider, _ := agent.NewProvider(cfg.AssessorModel, url, key)
	return provider
}

// setupRiskAssessor builds and stores an LLM risk assessor for the session if
// auto mode is enabled and an assessor model is configured. Otherwise no
// assessor is stored, which means auto mode is inactive for the session.
func (b *Bridge) setupRiskAssessor(sess *session.Session) {
	cfg := sess.AutoMode
	if cfg == nil || !cfg.Enabled || cfg.AssessorModel == "" {
		return
	}
	b.storeAssessor(sess.ID, cfg)
	slog.Info("auto mode enabled", "session", sess.ID, "assessor_model", cfg.AssessorModel)
}

// SetAutoMode enables or disables auto mode for a session at runtime (the
// /auto slash command). enable=true builds and stores an assessor from cfg
// (requires a configured AssessorModel); enable=false removes any stored
// assessor so the approval waterfall skips straight to the interactive dialog.
// The cfg argument is required so an enable can construct the assessor even
// if the session was created with auto mode off (config forwarded but
// disabled); pass the session's current sess.AutoMode.
func (b *Bridge) SetAutoMode(sessionID string, cfg *acp.SessionAutoModeConfig, enable bool) error {
	if enable {
		if cfg == nil || cfg.AssessorModel == "" {
			return fmt.Errorf("auto mode requires an assessorModel (set autoMode.assessorModel in config)")
		}
		b.storeAssessor(sessionID, cfg)
		slog.Info("auto mode enabled", "session", sessionID, "assessor_model", cfg.AssessorModel)
		return nil
	}
	b.riskMu.Lock()
	delete(b.riskAssessors, sessionID)
	b.riskMu.Unlock()
	slog.Info("auto mode disabled", "session", sessionID)
	return nil
}

// storeAssessor builds an assessor from cfg and stores it under sessionID.
// Caller must have validated cfg has an AssessorModel.
func (b *Bridge) storeAssessor(sessionID string, cfg *acp.SessionAutoModeConfig) {
	opts := []authz.AssessorOption{
		authz.WithTimeout(time.Duration(cfg.TimeoutMs) * time.Millisecond),
		authz.WithExtraDenyPatterns(cfg.DenyPatterns),
	}
	if cfg.AllowConfidenceThreshold > 0 {
		opts = append(opts, authz.WithAllowConfidenceThreshold(cfg.AllowConfidenceThreshold))
	}
	b.riskMu.Lock()
	b.riskAssessors[sessionID] = authz.NewLLMAssessor(
		b.newAssessorProvider(cfg),
		cfg.AssessorModel,
		opts...,
	)
	b.riskMu.Unlock()
}

// SetAutoRecall toggles auto memory recall for a session at runtime (the
// /memory autorecall slash command). enable=true activates per-turn memory
// injection; enable=false suspends it (the memory.recall tool still works for
// explicit lookups). Returns an error if memory is not configured for the
// session or the agent is unavailable.
func (b *Bridge) SetAutoRecall(sess *session.Session, a *agent.Agent, enable bool) error {
	memMgr := sess.MemoryManager()
	if memMgr == nil || !memMgr.Enabled() {
		return fmt.Errorf("memory is not configured for this session")
	}
	if a == nil {
		return fmt.Errorf("no active agent for this session")
	}
	a.SetAutoRecallEnabled(enable)
	slog.Info("auto-recall toggled", "session", sess.ID, "enabled", enable)
	return nil
}

// SendUpdate sends a session update notification to the client.
func (b *Bridge) SendUpdate(ctx context.Context, sessionID string, update acp.SessionUpdate) error {
	notification := &acp.SessionUpdateNotification{
		SessionID: sessionID,
		Update:    update,
	}
	return b.handler.Notify(ctx, acp.MethodSessionUpdate, notification)
}

// SendToolCallUpdate sends a tool call update to the client.
func (b *Bridge) SendToolCallUpdate(ctx context.Context, sessionID string, toolUpdate acp.ToolCallUpdate) error {
	// Initial pending status uses "tool_call", subsequent updates use "tool_call_update"
	updateType := acp.UpdateTypeToolCallUpdate
	if toolUpdate.Status == acp.ToolStatusPending {
		updateType = acp.UpdateTypeToolCall
	}
	slog.Debug("sending tool call update", "tool", toolUpdate.Title, "status", toolUpdate.Status, "updateType", updateType)

	update := acp.SessionUpdate{
		SessionUpdate: updateType,
		ToolCallID:    toolUpdate.ToolCallID,
		Title:         toolUpdate.Title,
		Kind:          toolUpdate.Kind,
		Status:        toolUpdate.Status,
		RawInput:      toolUpdate.RawInput,
		RawOutput:     toolUpdate.RawOutput,
	}
	if len(toolUpdate.Content) > 0 {
		update.Content = toolUpdate.Content
	}
	return b.SendUpdate(ctx, sessionID, update)
}

// SendMessageChunk sends a streaming message chunk to the client.
func (b *Bridge) SendMessageChunk(ctx context.Context, sessionID string, chunk string) error {
	return b.SendUpdate(ctx, sessionID, acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeAgentMessageChunk,
		Content: &acp.ContentBlock{
			Type: "text",
			Text: chunk,
		},
	})
}

// SendContextInfo sends context usage information to the client.
func (b *Bridge) SendContextInfo(ctx context.Context, sessionID string, estimatedTokens, maxTokens int) error {
	return b.SendUpdate(ctx, sessionID, acp.SessionUpdate{
		SessionUpdate:   acp.UpdateTypeContextInfo,
		EstimatedTokens: estimatedTokens,
		MaxTokens:       maxTokens,
	})
}

// SendCommandOutput sends slash command output to the client.
func (b *Bridge) SendCommandOutput(ctx context.Context, sessionID string, output string) error {
	return b.SendUpdate(ctx, sessionID, acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeCommandOutput,
		Content: &acp.ContentBlock{
			Type: "text",
			Text: output,
		},
	})
}

// ListPermissions returns the cached permission rules for a session as ACP
// display info.
func (b *Bridge) ListPermissions(sessionID string) []acp.PermissionRuleInfo {
	rules := b.permManager.ListRules(sessionID)
	out := make([]acp.PermissionRuleInfo, 0, len(rules))
	for _, r := range rules {
		out = append(out, acp.PermissionRuleInfo{
			Kind:      string(r.Kind),
			MatchType: string(r.MatchType),
			Pattern:   r.Pattern,
			Allowed:   r.Allowed,
		})
	}
	return out
}

// ClearPermissions removes the cached permission rules for a session and
// returns how many were removed.
func (b *Bridge) ClearPermissions(sessionID string) int {
	return b.permManager.ClearRules(sessionID)
}

// ApproveToolCall checks if a tool call should be allowed, requesting permission if needed.
// It returns (approved, reason, err). reason is non-empty only when the call is
// denied by a non-interactive path (e.g. a cached reject rule); the interactive
// dialog path returns an empty reason since the user made an explicit choice.
func (b *Bridge) ApproveToolCall(ctx context.Context, sessionID, toolCallID, toolName, toolArgs string) (bool, string, error) {
	toolCall := acp.ToolCallInfo{
		ToolCallID: toolCallID,
		Name:       toolName,
		Title:      toolName,
		Kind:       GetToolKindFromName(toolName),
		RawInput:   toolArgs,
	}
	allowed, err := b.permManager.CheckPermission(ctx, sessionID, toolCall)
	if err != nil {
		return false, "", err
	}
	if !allowed {
		// Distinguish a cached reject from a user "reject once" choice: a
		// cached blanket/command reject rule means "this session rejects this
		// category automatically", which warrants a reason string.
		if r := b.permManager.FindMatchingRejectRule(sessionID, toolCall); r != nil {
			return false, "A saved permission rule auto-rejects this operation.", nil
		}
	}
	return allowed, "", nil
}

// createRecallTool creates the built-in recall tool for RAG lookups.
func (b *Bridge) createRecallTool(ragMgr *rag.Manager) agent.Tool {
	return agent.Tool{
		Name:        "recall",
		Description: "Search the project knowledge base for relevant context, conventions, or documentation. Use this when you need guidance on how something works in this codebase, or to check project-specific patterns before making changes.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"query": {
					"type": "string",
					"description": "What you want to know about (e.g., 'how to add a slash command', 'project structure', 'testing conventions')"
				}
			},
			"required": ["query"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			query, ok := args["query"].(string)
			if !ok || query == "" {
				return "Error: query parameter is required", nil
			}

			results := ragMgr.Search(ctx, query, 3)
			if len(results) == 0 {
				return "No relevant knowledge found for: " + query, nil
			}

			var sb strings.Builder
			sb.WriteString(fmt.Sprintf("Knowledge results for %q:\n\n", query))
			for i, r := range results {
				sb.WriteString(fmt.Sprintf("%d. **%s** (relevance: %.0f%%)\n", i+1, r.Section, r.BoostedScore*100))
				sb.WriteString(fmt.Sprintf("   Source: %s\n", r.Source))
				sb.WriteString(fmt.Sprintf("   %s\n\n", r.Content))
			}
			return sb.String(), nil
		},
	}
}

// memoryRecallAdapter wraps a memory.Manager so it satisfies the agent's
// MemoryRecallFunc signature (returning formatted context text, empty if none).
func memoryRecallAdapter(m *memory.Manager) agent.MemoryRecallFunc {
	return func(ctx context.Context, prompt string, topK int) string {
		entries := m.Recall(ctx, prompt, topK)
		if len(entries) == 0 {
			return ""
		}
		return memory.FormatEntries(entries)
	}
}

// createMemoryRememberTool builds the memory.remember tool.
func (b *Bridge) createMemoryRememberTool(m *memory.Manager, sessionID string) agent.Tool {
	return agent.Tool{
		Name:        memory.ToolRemember,
		Description: memory.ToolDescriptions[memory.ToolRemember],
		Parameters:  json.RawMessage(memory.SchemaRemember),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			kindStr, _ := args["kind"].(string)
			content, _ := args["content"].(string)
			if content == "" {
				return "Error: content is required", nil
			}
			importance := float32(0.5)
			if v, ok := args["importance"].(float64); ok {
				importance = float32(v)
			}
			var tags []string
			if raw, ok := args["tags"].([]any); ok {
				for _, t := range raw {
					if s, ok := t.(string); ok && s != "" {
						tags = append(tags, s)
					}
				}
			}
			entry, created, err := m.Remember(ctx, memory.RememberArgs{
				Kind:       memory.Kind(kindStr),
				Content:    content,
				Importance: importance,
				Tags:       tags,
				Origin:     sessionID,
			})
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			if !created {
				return fmt.Sprintf("A similar memory already exists (id=%s, kind=%s). Use memory.update to revise it.\nExisting: %s", entry.ID, entry.Kind, entry.Content), nil
			}
			return fmt.Sprintf("Remembered (%s, id=%s):\n%s", entry.Kind, entry.ID, entry.Content), nil
		},
	}
}

// createMemoryRecallTool builds the memory.recall tool.
func (b *Bridge) createMemoryRecallTool(m *memory.Manager) agent.Tool {
	return agent.Tool{
		Name:        memory.ToolRecall,
		Description: memory.ToolDescriptions[memory.ToolRecall],
		Parameters:  json.RawMessage(memory.SchemaRecall),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			query, _ := args["query"].(string)
			if query == "" {
				return "Error: query parameter is required", nil
			}
			k := 0
			if v, ok := args["k"].(float64); ok {
				k = int(v)
			}
			entries := m.Recall(ctx, query, k)
			if len(entries) == 0 {
				return "No memories found for: " + query, nil
			}
			return fmt.Sprintf("Memories for %q:\n\n%s", query, memory.FormatEntries(entries)), nil
		},
	}
}

// createMemoryUpdateTool builds the memory.update tool.
func (b *Bridge) createMemoryUpdateTool(m *memory.Manager) agent.Tool {
	return agent.Tool{
		Name:        memory.ToolUpdate,
		Description: memory.ToolDescriptions[memory.ToolUpdate],
		Parameters:  json.RawMessage(memory.SchemaUpdate),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			id, _ := args["id"].(string)
			if id == "" {
				return "Error: id is required", nil
			}
			content, _ := args["content"].(string)
			var importance *float32
			if v, ok := args["importance"].(float64); ok {
				f := float32(v)
				importance = &f
			}
			entry, err := m.Update(ctx, id, content, importance)
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			return fmt.Sprintf("Updated (id=%s):\n%s", entry.ID, entry.Content), nil
		},
	}
}

// createMemoryForgetTool builds the memory.forget tool.
func (b *Bridge) createMemoryForgetTool(m *memory.Manager) agent.Tool {
	return agent.Tool{
		Name:        memory.ToolForget,
		Description: memory.ToolDescriptions[memory.ToolForget],
		Parameters:  json.RawMessage(memory.SchemaForget),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			id, _ := args["id"].(string)
			if id == "" {
				return "Error: id is required", nil
			}
			if err := m.Forget(ctx, id); err != nil {
				return "Error: " + err.Error(), nil
			}
			return fmt.Sprintf("Forgot memory %s", id), nil
		},
	}
}

// createBashTool creates the built-in bash tool that uses vterm via client terminal handlers.
func (b *Bridge) createBashTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "bash",
		Description: "Execute a shell command and return its output. The command runs in a bash shell with a virtual terminal for clean text output.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"command": {
					"type": "string",
					"description": "The shell command to execute"
				},
				"cwd": {
					"type": "string",
					"description": "Working directory for the command (optional)"
				},
				"timeout_ms": {
					"type": "integer",
					"description": "Timeout in milliseconds (optional, default 120000)"
				}
			},
			"required": ["command"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			command, _ := args["command"].(string)
			if command == "" {
				return "Error: command is required", nil
			}

			// Step 1: Create terminal with bash -c "command"
			createReq := &acp.TerminalCreateRequest{
				SessionID: sessionID,
				Command:   "bash",
				Args:      []string{"-c", command},
				Env: map[string]string{
					"GIT_PAGER": "cat",
				},
			}
			if cwd, ok := args["cwd"].(string); ok && cwd != "" {
				createReq.CWD = cwd
			}

			createResp, err := b.handler.Call(ctx, acp.MethodTerminalCreate, createReq)
			if err != nil {
				return "", fmt.Errorf("terminal/create: %w", err)
			}
			if createResp.Error != nil {
				return "Error: " + createResp.Error.Message, nil
			}

			var createResult acp.TerminalCreateResponse
			if err := createResp.UnmarshalResult(&createResult); err != nil {
				return "", err
			}
			terminalID := createResult.TerminalID

			// Ensure terminal is released even on error
			defer func() {
				releaseReq := &acp.TerminalReleaseRequest{
					SessionID:  sessionID,
					TerminalID: terminalID,
				}
				b.handler.Call(ctx, acp.MethodTerminalRelease, releaseReq)
			}()

			// Step 2: Wait for command to complete
			waitReq := &acp.TerminalWaitForExitRequest{
				SessionID:  sessionID,
				TerminalID: terminalID,
			}
			if timeout, ok := args["timeout_ms"].(float64); ok {
				timeoutInt := int(timeout)
				waitReq.TimeoutMS = &timeoutInt
			}

			waitResp, err := b.handler.Call(ctx, acp.MethodTerminalWaitForExit, waitReq)
			if err != nil {
				return "", fmt.Errorf("terminal/wait_for_exit: %w", err)
			}
			if waitResp.Error != nil {
				return "Error: " + waitResp.Error.Message, nil
			}

			var waitResult acp.TerminalWaitForExitResponse
			if err := waitResp.UnmarshalResult(&waitResult); err != nil {
				return "", err
			}

			// Return output with exit code
			output := waitResult.Output
			if waitResult.ExitCode != 0 {
				output += fmt.Sprintf("\n[Exit code: %d]", waitResult.ExitCode)
			}

			return output, nil
		},
	}
}

// createTaskStartTool creates the built-in task_start tool that delegates to the ACP client.
func (b *Bridge) createTaskStartTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "task_start",
		Description: "Start a long-running background task that runs asynchronously. Returns a task_id for tracking.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"command": {
					"type": "string",
					"description": "The shell command to execute"
				},
				"args": {
					"type": "array",
					"items": {"type": "string"},
					"description": "Arguments to pass to the command (optional)"
				},
				"cwd": {
					"type": "string",
					"description": "Working directory for the command (optional)"
				},
				"name": {
					"type": "string",
					"description": "Optional friendly name for the task"
				}
			},
			"required": ["command"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			command, _ := args["command"].(string)
			if command == "" {
				return "Error: command is required", nil
			}

			req := &acp.TaskStartRequest{
				SessionID: sessionID,
				Command:   command,
			}
			if argsArr, ok := args["args"].([]any); ok {
				for _, a := range argsArr {
					if s, ok := a.(string); ok {
						req.Args = append(req.Args, s)
					}
				}
			}
			if cwd, ok := args["cwd"].(string); ok && cwd != "" {
				req.CWD = cwd
			}
			if name, ok := args["name"].(string); ok && name != "" {
				req.Name = name
			}

			resp, err := b.handler.Call(ctx, acp.MethodTaskStart, req)
			if err != nil {
				return "", fmt.Errorf("task/start: %w", err)
			}
			if resp.Error != nil {
				return "Error: " + resp.Error.Message, nil
			}

			var result acp.TaskStartResponse
			if err := resp.UnmarshalResult(&result); err != nil {
				return "", err
			}
			return fmt.Sprintf("Task started: %s", result.TaskID), nil
		},
	}
}

// createTaskListTool creates the built-in task_list tool that delegates to the ACP client.
func (b *Bridge) createTaskListTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "task_list",
		Description: "List all running and completed background tasks.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {}
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			req := struct {
				SessionID string `json:"sessionId"`
			}{SessionID: sessionID}

			resp, err := b.handler.Call(ctx, acp.MethodTaskList, req)
			if err != nil {
				return "", fmt.Errorf("task/list: %w", err)
			}
			if resp.Error != nil {
				return "Error: " + resp.Error.Message, nil
			}

			var result acp.TaskListResponse
			if err := resp.UnmarshalResult(&result); err != nil {
				return "", err
			}

			if len(result.Tasks) == 0 {
				return "No tasks.", nil
			}

			var sb strings.Builder
			for _, t := range result.Tasks {
				status := "running"
				if !t.Running {
					status = "stopped"
					if t.ExitCode != nil {
						status = fmt.Sprintf("exited (%d)", *t.ExitCode)
					}
				}
				name := t.Name
				if name == "" {
					name = t.Command
				}
				sb.WriteString(fmt.Sprintf("- %s: %s [%s]\n", t.TaskID, name, status))
			}
			return strings.TrimSuffix(sb.String(), "\n"), nil
		},
	}
}

// createTaskStopTool creates the built-in task_stop tool that delegates to the ACP client.
func (b *Bridge) createTaskStopTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "task_stop",
		Description: "Stop a running background task by its task_id.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"task_id": {
					"type": "string",
					"description": "ID of the task to stop"
				}
			},
			"required": ["task_id"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			taskID, _ := args["task_id"].(string)
			if taskID == "" {
				return "Error: task_id is required", nil
			}

			req := &acp.TaskStopRequest{
				SessionID: sessionID,
				TaskID:    taskID,
			}

			resp, err := b.handler.Call(ctx, acp.MethodTaskStop, req)
			if err != nil {
				return "", fmt.Errorf("task/stop: %w", err)
			}
			if resp.Error != nil {
				return "Error: " + resp.Error.Message, nil
			}
			return fmt.Sprintf("Task %s stopped.", taskID), nil
		},
	}
}

// createTaskLogsTool creates the built-in task_logs tool that delegates to the ACP client.
func (b *Bridge) createTaskLogsTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "task_logs",
		Description: "Get the current output from a background task by its task_id.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"task_id": {
					"type": "string",
					"description": "ID of the task to get output from"
				}
			},
			"required": ["task_id"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			taskID, _ := args["task_id"].(string)
			if taskID == "" {
				return "Error: task_id is required", nil
			}

			req := &acp.TaskLogsRequest{
				SessionID: sessionID,
				TaskID:    taskID,
			}

			resp, err := b.handler.Call(ctx, acp.MethodTaskLogs, req)
			if err != nil {
				return "", fmt.Errorf("task/logs: %w", err)
			}
			if resp.Error != nil {
				return "Error: " + resp.Error.Message, nil
			}

			var result acp.TaskLogsResponse
			if err := resp.UnmarshalResult(&result); err != nil {
				return "", err
			}

			status := "running"
			if !result.Running {
				status = "stopped"
				if result.ExitCode != nil {
					status = fmt.Sprintf("exited (%d)", *result.ExitCode)
				}
			}

			if result.Output == "" {
				return fmt.Sprintf("[%s] (no output yet)", status), nil
			}
			return fmt.Sprintf("[%s]\n%s", status, result.Output), nil
		},
	}
}

// createTaskReadTool creates the built-in task_read tool that delegates to the ACP client.
func (b *Bridge) createTaskReadTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "task_read",
		Description: "Read only new output from a background task since the last read. More efficient than task_logs for polling.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"task_id": {
					"type": "string",
					"description": "ID of the task to read output from"
				}
			},
			"required": ["task_id"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			taskID, _ := args["task_id"].(string)
			if taskID == "" {
				return "Error: task_id is required", nil
			}

			req := &acp.TaskReadRequest{
				SessionID: sessionID,
				TaskID:    taskID,
			}

			resp, err := b.handler.Call(ctx, acp.MethodTaskRead, req)
			if err != nil {
				return "", fmt.Errorf("task/read: %w", err)
			}
			if resp.Error != nil {
				return "Error: " + resp.Error.Message, nil
			}

			var result acp.TaskReadResponse
			if err := resp.UnmarshalResult(&result); err != nil {
				return "", err
			}

			status := "running"
			if !result.Running {
				status = "stopped"
				if result.ExitCode != nil {
					status = fmt.Sprintf("exited (%d)", *result.ExitCode)
				}
			}

			return fmt.Sprintf("[%s]\n%s", status, result.Output), nil
		},
	}
}

// createTaskInputTool creates the built-in task_input tool that delegates to the ACP client.
func (b *Bridge) createTaskInputTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "task_input",
		Description: "Send input to a running background task's stdin. Use \\n for newline, \\x03 for Ctrl+C.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"task_id": {
					"type": "string",
					"description": "ID of the task to send input to"
				},
				"input": {
					"type": "string",
					"description": "The input to send (use \\n for newline, \\x03 for Ctrl+C)"
				}
			},
			"required": ["task_id", "input"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			taskID, _ := args["task_id"].(string)
			if taskID == "" {
				return "Error: task_id is required", nil
			}
			input, _ := args["input"].(string)

			req := &acp.TaskInputRequest{
				SessionID: sessionID,
				TaskID:    taskID,
				Input:     input,
			}

			resp, err := b.handler.Call(ctx, acp.MethodTaskInput, req)
			if err != nil {
				return "", fmt.Errorf("task/input: %w", err)
			}
			if resp.Error != nil {
				return "Error: " + resp.Error.Message, nil
			}

			return "Input sent.", nil
		},
	}
}

// createTaskReleaseTool creates the built-in task_release tool that delegates to the ACP client.
func (b *Bridge) createTaskReleaseTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "task_release",
		Description: "Release resources for a completed background task.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"task_id": {
					"type": "string",
					"description": "ID of the task to release"
				}
			},
			"required": ["task_id"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			taskID, _ := args["task_id"].(string)
			if taskID == "" {
				return "Error: task_id is required", nil
			}

			req := &acp.TaskReleaseRequest{
				SessionID: sessionID,
				TaskID:    taskID,
			}

			resp, err := b.handler.Call(ctx, acp.MethodTaskRelease, req)
			if err != nil {
				return "", fmt.Errorf("task/release: %w", err)
			}
			if resp.Error != nil {
				return "Error: " + resp.Error.Message, nil
			}
			return fmt.Sprintf("Task %s released.", taskID), nil
		},
	}
}

// createAskUserQuestionTool creates the built-in ask_user_question tool that presents
// a structured question dialog to the user and returns their answer.
func (b *Bridge) createAskUserQuestionTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "ask_user_question",
		Description: "Ask the user a clarifying question with structured multiple-choice options. Use when you need user input to decide how to proceed.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"questions": {
					"type": "array",
					"description": "Questions to ask the user (1-4 questions)",
					"items": {
						"type": "object",
						"properties": {
							"question": {
								"type": "string",
								"description": "The complete question to ask the user"
							},
							"header": {
								"type": "string",
								"description": "Short label displayed as a chip/tag (max 12 chars)"
							},
							"multiSelect": {
								"type": "boolean",
								"description": "Allow multiple selections (default false)"
							},
							"options": {
								"type": "array",
								"description": "Available choices (2-4 options)",
								"items": {
									"type": "object",
									"properties": {
										"label": {
											"type": "string",
											"description": "Display text for this option (1-5 words)"
										},
										"description": {
											"type": "string",
											"description": "Explanation of what this option means"
										}
									},
									"required": ["label", "description"]
								}
							}
						},
						"required": ["question", "header", "options"]
					}
				}
			},
			"required": ["questions"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			questionsRaw, ok := args["questions"]
			if !ok {
				return "Error: questions parameter is required", nil
			}

			// Re-marshal and unmarshal to get typed questions
			questionsJSON, err := json.Marshal(questionsRaw)
			if err != nil {
				return "Error: invalid questions format", nil
			}
			var questions []acp.UserQuestion
			if err := json.Unmarshal(questionsJSON, &questions); err != nil {
				return "Error: invalid questions format: " + err.Error(), nil
			}
			if len(questions) == 0 {
				return "Error: at least one question is required", nil
			}

			req := &acp.AskUserQuestionRequest{
				SessionID: sessionID,
				Questions: questions,
			}

			resp, err := b.handler.Call(ctx, acp.MethodSessionAskUserQuestion, req)
			if err != nil {
				return "", fmt.Errorf("session/ask_user_question: %w", err)
			}
			if resp.Error != nil {
				return "Error: " + resp.Error.Message, nil
			}

			var result acp.AskUserQuestionResponse
			if err := resp.UnmarshalResult(&result); err != nil {
				return "", err
			}

			if result.Cancelled {
				return "User cancelled the question.", nil
			}

			// Format answers
			var sb strings.Builder
			sb.WriteString("User's answers:\n")
			for question, answer := range result.Answers {
				sb.WriteString(fmt.Sprintf("- %s: %s\n", question, answer))
			}
			return strings.TrimSuffix(sb.String(), "\n"), nil
		},
	}
}

// toolKinds maps built-in tool names to their ACP kind. The kind drives
// auto-allow behaviour: read/search tools never prompt, edit/execute/fetch/
// delete tools require permission. Keep destructive tools (e.g. undo, which
// runs `git checkout`) out of the read/search set so they stay gated.
//
// To add a tool, add one entry here — there is no fall-through guessing beyond
// the safe default below.
var toolKinds = map[string]acp.ToolKind{
	// Read-only inspection
	"read":       acp.ToolKindRead,
	"read_files": acp.ToolKindRead,
	"symbols":    acp.ToolKindRead,
	"stat":       acp.ToolKindRead,
	"diff":       acp.ToolKindRead, // `git diff`, read-only — was previously gated by accident

	// Search / discovery
	"recall":          acp.ToolKindSearch,
	"memory.recall":   acp.ToolKindSearch, // read-only retrieval from memory store
	"memory.remember": acp.ToolKindSearch, // writes to local memory store only, no project impact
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
	"memory.forget":      acp.ToolKindEdit, // destructive delete — keep gated
	"memory.update":      acp.ToolKindEdit, // mutates stored content — gated for review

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

	// Kate editor MCP tools
	"kate__katecode_read":      acp.ToolKindRead,
	"kate__katecode_documents": acp.ToolKindRead,
	"kate__kate_test":          acp.ToolKindRead,
	"kate__katecode_write":     acp.ToolKindEdit,
	"kate__katecode_edit":      acp.ToolKindEdit,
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

// effectiveProviderURL returns the provider base URL the bridge would use for
// the given model spec: the configured URL, or the factory's prefix-based
// default when none is configured. Kept in sync with agent.NewProvider so error
// messages and model listing report the same endpoint the provider connects to.
func (b *Bridge) effectiveProviderURL(modelSpec string) string {
	if b.providerURL != "" {
		return b.providerURL
	}
	return agent.DefaultProviderURL(modelSpec)
}

// ListModels returns available models from the current provider.
// Detects whether to use Ollama, OpenAI, or Anthropic API based on model prefix and URL.
func (b *Bridge) ListModels() ([]string, error) {
	providerURL := b.effectiveProviderURL(b.model)

	// Detect provider type — Anthropic before OpenAI (OpenAI's /v1 check is broad)
	isAnthropic := strings.HasPrefix(b.model, "anthropic:") ||
		strings.Contains(providerURL, "anthropic.com")

	isOpenAI := strings.HasPrefix(b.model, "openai:") ||
		strings.HasPrefix(b.model, "mistral:") ||
		strings.Contains(providerURL, "openai.com") ||
		strings.Contains(providerURL, "mistral.ai") ||
		strings.Contains(providerURL, "/v1")

	if isAnthropic {
		return b.listAnthropicModels(providerURL)
	}
	if isOpenAI {
		return b.listOpenAIModels(providerURL)
	}
	return b.listOllamaModels(providerURL)
}

// listOllamaModels queries Ollama API for available models.
func (b *Bridge) listOllamaModels(baseURL string) ([]string, error) {
	url := strings.TrimSuffix(baseURL, "/") + "/api/tags"

	resp, err := http.Get(url)
	if err != nil {
		return nil, fmt.Errorf("connect to Ollama at %s: %w", baseURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("Ollama returned %d: %s", resp.StatusCode, string(body))
	}

	var result struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	var names []string
	for _, m := range result.Models {
		names = append(names, m.Name)
	}
	return names, nil
}

// listOpenAIModels queries OpenAI-compatible API for available models.
func (b *Bridge) listOpenAIModels(baseURL string) ([]string, error) {
	// Normalize URL - ensure it ends with /v1/models
	baseURL = strings.TrimSuffix(baseURL, "/")
	modelsURL := baseURL + "/v1/models"
	if strings.HasSuffix(baseURL, "/v1") {
		modelsURL = baseURL + "/models"
	}

	req, err := http.NewRequest("GET", modelsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	if b.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+b.apiKey)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("connect to OpenAI-compatible API at %s: %w", baseURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("API returned %d: %s", resp.StatusCode, string(body))
	}

	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	var names []string
	for _, m := range result.Data {
		names = append(names, m.ID)
	}
	return names, nil
}

// listAnthropicModels queries Anthropic API for available models.
func (b *Bridge) listAnthropicModels(baseURL string) ([]string, error) {
	baseURL = strings.TrimSuffix(baseURL, "/")
	modelsURL := baseURL + "/v1/models"

	req, err := http.NewRequest("GET", modelsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	if b.apiKey != "" {
		req.Header.Set("x-api-key", b.apiKey)
	}
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("connect to Anthropic API at %s: %w", baseURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("Anthropic API returned %d: %s", resp.StatusCode, string(body))
	}

	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	var names []string
	for _, m := range result.Data {
		names = append(names, m.ID)
	}
	return names, nil
}
