package bridge

import (
	"context"
	cryptorand "crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/artifacts"
	"github.com/undefinedopcode/ollama-acp/internal/authz"
	"github.com/undefinedopcode/ollama-acp/internal/browser"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/cron"
	"github.com/undefinedopcode/ollama-acp/internal/memory"
	"github.com/undefinedopcode/ollama-acp/internal/modeldetect"
	"github.com/undefinedopcode/ollama-acp/internal/notify"
	"github.com/undefinedopcode/ollama-acp/internal/planner"
	"github.com/undefinedopcode/ollama-acp/internal/rag"
	"github.com/undefinedopcode/ollama-acp/internal/session"
	"github.com/undefinedopcode/ollama-acp/internal/sessiontools"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

// BridgeConfig holds configuration for creating a Bridge.
type BridgeConfig struct {
	Model             string
	ProviderURL       string
	APIKey            string
	ContextSize       int            // 0 = auto-detect
	ModelContextSizes map[string]int // per-model overrides
	OllamaKeepAlive   string         // keep_alive for Ollama chat requests ("" = provider default)
	ShowAllTools      bool           // disable default demotion of rarely-needed tools
	Notifier          *notify.Notifier

	// Models is the full set of selectable models from the unified config
	// (config.Config.Models). The bridge exposes it via ListConfigModels so
	// the /models and /model slash commands can list and switch across every
	// configured provider, not just the one currently active. Empty means the
	// config only carried the legacy single Model field; callers fall back to
	// the provider query (ListModels).
	Models []config.ModelConfig

	// MaxSubagentDepth caps subagent nesting (0 disables the subagent tool
	// entirely; see config.Config.MaxSubagentDepth). The bridge reads it once at
	// construction and stamps it onto every subagent tool it builds.
	MaxSubagentDepth int

	// SubagentRunner drives in-process child agent sessions for the built-in
	// subagent tool. The composition root (cmd/llamington) constructs the
	// mcpserver-backed adapter and injects it here, breaking what would
	// otherwise be an import cycle (bridge → mcpserver → llamington → core →
	// bridge). Nil disables the subagent tool (it is hidden from the surface).
	SubagentRunner SubagentRunner

	// ArtifactStore, when non-nil, enables the built-in artifact.* tools that
	// publish self-contained HTML documents served at /artifact/<uuid> by the
	// web UI. The composition root constructs the shared *artifacts.Manager
	// and injects it here (and into the web UI server) so artifacts are
	// visible process-wide. Nil hides the artifact tools.
	ArtifactStore ArtifactStore

	// CronScheduler, when non-nil, enables the built-in cron.* tools that
	// schedule one-off or recurring prompts firing as full agent turns in the
	// owning session. The composition root constructs the shared *cron.Manager
	// and injects it here; the manager's fire callback is wired to enqueue
	// prompts via the engine's per-session prompt queue. Nil hides the cron
	// tools.
	CronScheduler CronScheduler

	// WorkflowStore, when non-nil, enables the built-in workflow.* tools that
	// start and manage stateful, resumable agent workflows. The composition
	// root constructs the shared *workflows.Engine and injects it here. Step
	// execution reuses the subagent runner; when SubagentRunner is nil the
	// workflow tools are still registered but prompt-action states fail at run
	// time (noop/router workflows still work). Nil hides the workflow tools.
	WorkflowStore WorkflowStore

	// BrowserStore, when non-nil, enables the built-in browser.* tools that
	// drive a dedicated, plugin-owned Chrome instance over CDP. The composition
	// root constructs the shared *browser.Manager and injects it here. Nil
	// hides the browser tools (no Chrome process is launched).
	BrowserStore BrowserStore

	// ExtraToolProvider, when non-nil, lets SetupSession look up in-process
	// tool closures (registered by the subagent runner under a UUID tag) and
	// append them after the allowlist filter. Used by the workflow engine to
	// inject the submit_result validation tool into step sessions. Nil
	// disables extra-tool injection (no submit_result in step sessions).
	ExtraToolProvider ExtraToolProvider

	// EnqueueFunc, when non-nil, lets the bridge build a per-session
	// workflows.Notifier that delivers completion/failure/cancel messages back
	// to the parent session as a full agent turn (reusing the cron-enqueue
	// path). The composition root sets this to core.Engine.EnqueueCronPrompt,
	// which closes over the session manager. The workflow_start tool calls it
	// with the parent session's ID. Nil disables workflow notifications (the
	// model must poll workflow_status). See createWorkflowStartTool.
	EnqueueFunc EnqueueFunc
}

// EnqueueFunc enqueues a prompt as a new agent turn in the named session,
// mirroring core.Engine.EnqueueCronPrompt. It is non-blocking: the policy
// decision is returned immediately and the turn runs asynchronously. The
// prompt streams to the UI exactly like a user turn. Defined here (in bridge)
// so the bridge can build a workflows.Notifier without importing core.
type EnqueueFunc func(ctx context.Context, sessionID, prompt, policy string) (string, error)

// Bridge connects ACP client capabilities to the Agent.
type Bridge struct {
	handler           *transport.Handler
	permManager       *PermissionManager
	model             string
	providerURL       string
	apiKey            string
	contextSize       int
	modelContextSizes map[string]int
	// contextCatalog is the last-resort source for a model's context window,
	// consulted only when the provider itself could not report one (notably
	// OpenAI, whose listing endpoint carries no window at all). It is built
	// lazily by contextCatalogOnce and caches to disk, so the network fetch
	// behind it happens at most once a day rather than per session.
	contextCatalog     *modeldetect.Catalog
	contextCatalogOnce sync.Once
	ollamaKeepAlive    string
	showAllTools       bool
	// models is the full selectable model list from the unified config, used
	// by ListConfigModels / SwitchModel to list and switch across providers.
	models       []config.ModelConfig
	ragConfig    *rag.Config
	memoryConfig *memory.Config

	// skillStates holds each session's skills (see skills.go).
	skillMu          sync.Mutex
	skillStates      map[string]*sessionSkills
	claudeCodeConfig *agent.ClaudeCodeOptions
	planner          *planner.Planner
	notifier         *notify.Notifier

	// riskAssessors holds per-session LLM risk assessors for auto mode.
	// A nil entry (or absent key) means auto mode is off for that session;
	// the approval waterfall skips straight to the interactive dialog.
	// riskMu guards the map; it can be mutated at runtime by the /auto
	// command while a prompt's approval callback concurrently reads it.
	riskAssessors map[string]authz.Assessor
	// autoModeKinds records, per session, the set of tool names eligible for
	// LLM auto-approval (empty/absent = bash only). It is written alongside
	// riskAssessors and read under the same riskMu.
	autoModeKinds map[string]map[string]bool
	riskMu        sync.RWMutex

	// visionCaptioners holds per-session image→text captioners for the vision
	// proxy. A nil entry (or absent key) means the proxy is off for that session;
	// image attachments pass through to the main model untouched. visionMu guards
	// the map; it can be mutated at runtime by the /vision command while a prompt
	// concurrently reads it. Mirrors riskAssessors/riskMu.
	visionCaptioners map[string]agent.VisionCaptioner
	visionMu         sync.RWMutex

	// reminderState tracks per-session plan-reminder cadence so the reminder
	// is appended sparingly (see maybeAppendPlanReminder) instead of after
	// every tool result. reminderMu guards the map and its entries.
	reminderState map[string]*planReminderState
	reminderMu    sync.Mutex

	// subagentRunner, when non-nil, lets the built-in `subagent` tool spawn and
	// drive in-process child agent sessions. It is an interface (not a concrete
	// *mcpserver.SessionRegistry) because the concrete implementation lives in
	// internal/mcpserver, which transitively imports this package (via
	// llamington→core→bridge); importing it here would form a cycle. The
	// composition root (cmd/llamington) constructs the adapter and injects it.
	// When nil (or maxSubagentDepth==0) the subagent tool is hidden.
	subagentRunner   SubagentRunner
	maxSubagentDepth int

	// subagentResults stores the completed results of background subagent
	// invocations, keyed by task id (sa_<hex>), so the parent model can fetch
	// the full SubagentResult via the subagent_result tool instead of being
	// limited to the truncated digest in the completion notification. Entries
	// are evicted FIFO once subagentResultsMax is reached so the map can't
	// grow unbounded for a long-lived session. subagentResMu guards the map.
	subagentResults    map[string]*subagentResultEntry
	subagentResMu      sync.Mutex
	subagentResultsMax int

	// artifactStore, when non-nil, backs the built-in artifact.* tools that
	// publish self-contained HTML documents served at /artifact/<uuid> by the
	// web UI. It is a shared instance (one per process) injected by the
	// composition root via BridgeConfig.ArtifactStore so artifacts created in
	// one session are visible to the HTTP route and to other sessions. Nil
	// hides the artifact tools.
	artifactStore ArtifactStore

	// cronScheduler, when non-nil, backs the built-in cron.* tools that schedule
	// one-off or recurring prompts firing as full agent turns. It is a shared
	// instance (one per process) injected by the composition root via
	// BridgeConfig.CronScheduler. The manager's fire callback is wired (by the
	// composition root) to enqueue prompts into the owning session. Nil hides
	// the cron tools.
	cronScheduler CronScheduler

	// workflowStore, when non-nil, backs the built-in workflow.* tools that
	// start and manage stateful, resumable agent workflows. It is a shared
	// instance (one per process) injected by the composition root via
	// BridgeConfig.WorkflowStore. Step execution reuses the subagent runner.
	// Nil hides the workflow tools.
	workflowStore WorkflowStore

	// browserStore, when non-nil, backs the built-in browser.* tools that
	// drive a dedicated, plugin-owned Chrome instance over CDP. It is a shared
	// instance (one per process) injected by the composition root via
	// BridgeConfig.BrowserStore. Nil hides the browser tools (and no Chrome
	// process is launched).
	browserStore BrowserStore

	// extraToolProvider, when non-nil, lets SetupSession look up in-process
	// tool closures by tag (registered by the subagent runner) and append them
	// after the allowlist filter. See ExtraToolProvider for details.
	extraToolProvider ExtraToolProvider

	// enqueueFunc, when non-nil, backs the per-session workflows.Notifier built
	// by createWorkflowStartTool to deliver workflow completion messages to the
	// parent session. Set from BridgeConfig.EnqueueFunc.
	enqueueFunc EnqueueFunc

	// idleHandlerBuilder, when non-nil, is called after a Claude Code provider
	// is attached to a session (SetupSession/SwitchModel) so core can install
	// the IdleTurnHandler that surfaces unsolicited claude turns. Set from
	// BridgeConfig.IdleTurnHandlerBuilder.
	idleHandlerBuilder func(sess *session.Session)
}

// SubagentRunner drives in-process child agent sessions on behalf of the
// built-in subagent tool. The bridge calls Run for each subagent invocation;
// the implementation owns engine construction, the prompt loop, recording, and
// teardown. The interface is defined here (in the bridge package) and
// implemented in internal/mcpserver so the bridge never imports mcpserver,
// which would create an import cycle (mcpserver → llamington → core → bridge).
type SubagentRunner interface {
	// Run creates a child session from req, runs the prompt to completion, and
	// returns the structured outcome. ctx governs cancellation/timeout of the
	// whole invocation. req.Progress, when non-nil, receives incremental events
	// (assistant chunks, tool-call starts/finishes) as the child runs.
	Run(ctx context.Context, req SubagentRequest) (*SubagentResult, error)
}

// ExtraToolProvider returns the in-process tool closures registered under the
// given tag, or nil if none are registered. The bridge calls it during
// SetupSession to look up extra tools (e.g. the workflow engine's
// submit_result validator) that were registered by the subagent runner before
// the session was created. The provider is typically a thin wrapper around
// mcpserver.LookupExtraTools; it is defined here (in the bridge) so SetupSession
// can call it without importing mcpserver.
type ExtraToolProvider func(tag string) []agent.Tool

// SubagentRequest is the bridge-side description of one subagent invocation.
type SubagentRequest struct {
	Prompt        string
	Model         string   // optional model override (name from config.Models)
	CWD           string   // working directory for the child session
	AllowedTools  []string // empty = all tools
	Skills        []string // skills loaded into the child before the prompt
	MCPServers    []acp.MCPServer
	MaxTurns      int
	SubagentDepth int // nesting depth of the child (parent depth + 1)

	// SystemPrompt, when non-empty, overrides the child's default system prompt.
	SystemPrompt string

	// Progress, when non-nil, is called with incremental SubagentEvents as the
	// child session runs (assistant chunks, tool-call starts/finishes).
	Progress func(SubagentEvent)

	// ExtraTools are in-process tool closures (agent.Tool with Handler funcs)
	// that can't cross the JSON-RPC boundary. The subagent runner registers
	// them under a UUID tag and passes the tag through NewSessionRequest;
	// bridge.SetupSession looks them up and appends them after the allowlist
	// filter. Used by the workflow engine to inject the submit_result
	// validation tool into step sessions. Nil or empty = no extra tools.
	ExtraTools []agent.Tool
}

// SubagentEvent is one incremental event from a running subagent.
type SubagentEvent struct {
	Type       string // "chunk" | "tool_call" | "tool_result"
	Text       string // for "chunk"
	ToolCallID string
	ToolName   string
	ToolKind   string
	Status     string
}

// SubagentResult is the structured outcome of a subagent invocation, mirroring
// mcpserver.PromptResult. The bridge JSON-marshals this as the tool result.
type SubagentResult struct {
	StopReason    string             `json:"stopReason"`
	AssistantText string             `json:"assistant_text"`
	ToolCalls     []SubagentToolCall `json:"tool_calls"`
	FileEdits     []SubagentFileEdit `json:"file_edits"`
	Summary       string             `json:"summary,omitempty"`
	Error         string             `json:"error,omitempty"`
}

// SubagentToolCall is one tool invocation recorded inside the child session.
type SubagentToolCall struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Args    string `json:"args"`
	Result  string `json:"result"`
	Summary string `json:"summary"`
	IsError bool   `json:"isError"`
	Status  string `json:"status"`
}

// SubagentFileEdit is a normalized file mutation from the child session.
type SubagentFileEdit struct {
	Tool     string `json:"tool"`
	Path     string `json:"path"`
	DestPath string `json:"destPath,omitempty"`
	Op       string `json:"op"`
	IsError  bool   `json:"isError,omitempty"`
}

// subagentResultEntry is a completed background subagent's result held in the
// bridge registry for retrieval via the subagent_result tool. It stores the
// full SubagentResult (not the truncated notification digest) plus the prompt
// and completion time. The registry is bounded (subagentResultsMax) and evicts
// FIFO so a long-lived session can't leak. orderedIDs preserves insertion
// order for eviction.
type subagentResultEntry struct {
	result    *SubagentResult
	prompt    string
	completed time.Time
	runErr    error // non-nil when the child session itself failed to run
}

// storeSubagentResult records a completed background subagent's result in the
// bridge registry under the given task id, so the parent model can retrieve
// the full output via the subagent_result tool. It evicts the oldest entry
// when the registry is at capacity (FIFO, via orderedIDs). Safe for concurrent
// use by multiple background goroutines.
func (b *Bridge) storeSubagentResult(taskID, prompt string, res *SubagentResult, runErr error) {
	b.subagentResMu.Lock()
	defer b.subagentResMu.Unlock()
	if b.subagentResults == nil {
		b.subagentResults = make(map[string]*subagentResultEntry)
	}
	// Evict FIFO when at capacity. The first-inserted key is the oldest; map
	// iteration order is not deterministic, so track an order slice.
	if len(b.subagentResults) >= b.subagentResultsMax && b.subagentResultsMax > 0 {
		var oldest string
		var oldestTime time.Time
		for id, e := range b.subagentResults {
			if oldest == "" || e.completed.Before(oldestTime) {
				oldest = id
				oldestTime = e.completed
			}
		}
		if oldest != "" {
			delete(b.subagentResults, oldest)
		}
	}
	b.subagentResults[taskID] = &subagentResultEntry{
		result:    res,
		prompt:    prompt,
		completed: time.Now(),
		runErr:    runErr,
	}
}

// getSubagentResult returns the registry entry for a background subagent task
// id, or nil if no result has been recorded (the task is still running, or the
// id is unknown / was evicted).
func (b *Bridge) getSubagentResult(taskID string) *subagentResultEntry {
	b.subagentResMu.Lock()
	defer b.subagentResMu.Unlock()
	return b.subagentResults[taskID]
}

// ArtifactStore is the bridge-side interface for the artifact store. It is
// satisfied by *artifacts.Manager; the interface lives here (in the bridge
// package) so the core engine can hold and inject it without importing
// internal/artifacts — mirroring the SubagentRunner seam. The bridge uses it
// to build the artifact.* tools; the web UI uses the concrete manager
// directly to serve /artifact/<uuid>.
type ArtifactStore interface {
	// Open initializes the store against a project directory. Called once
	// per session with the session's CWD (project-local scoping). A shared
	// store opened by the composition root may already be open; Open must be
	// idempotent (a no-op when already open for an equivalent dir).
	Open(ctx context.Context, projectDir string) error
	// Enabled reports whether the store is usable.
	Enabled() bool
	// Status returns a short diagnostic string.
	Status() string
	// CRUD + resolve, mirroring *artifacts.Manager.
	Create(ctx context.Context, args artifacts.CreateArgs) (*artifacts.Artifact, error)
	Read(ctx context.Context, uuid string) (string, error)
	List(ctx context.Context, args artifacts.ListArgs) ([]*artifacts.Artifact, error)
	Update(ctx context.Context, args artifacts.UpdateArgs) (*artifacts.Artifact, error)
	Delete(ctx context.Context, uuid string) error
	Resolve(uuid string) (filePath string, ok bool)
}

// CronScheduler is the bridge-side interface for the scheduled-prompt store. It
// is satisfied by *cron.Manager; the interface lives here (in the bridge
// package) so the core engine can hold and inject it without importing
// internal/cron — mirroring the ArtifactStore seam. The bridge uses it to
// build the cron.* tools; the composition root wires the manager's fire
// callback to the engine's prompt-enqueue path.
type CronScheduler interface {
	// Open initializes the store against a project directory. Called once
	// per session with the session's CWD (project-local scoping). A shared
	// store opened by the composition root may already be open; Open must be
	// idempotent.
	Open(ctx context.Context, projectDir string) error
	// Enabled reports whether the store is usable.
	Enabled() bool
	// Status returns a short diagnostic string.
	Status() string
	// CRUD + pause/resume, mirroring *cron.Manager.
	Create(ctx context.Context, args cron.CreateArgs) (*cron.Entry, error)
	Update(ctx context.Context, args cron.UpdateArgs) (*cron.Entry, error)
	List(ctx context.Context, args cron.ListArgs) ([]*cron.Entry, error)
	Delete(ctx context.Context, id string) error
	Pause(ctx context.Context, id string) error
	Resume(ctx context.Context, id string) error
}

// WorkflowStore is the bridge-side interface for the workflow engine. It is
// satisfied by *workflows.Engine; the interface lives here (in the bridge
// package) so the core engine can hold and inject it without importing
// internal/workflows — mirroring the ArtifactStore / CronScheduler seams. The
// bridge uses it to build the workflow.* tools.
type WorkflowStore interface {
	// Open initializes the store against a project directory. Called once per
	// session with the session's CWD (for project-local definition loading).
	// Idempotent when already open for an equivalent dir.
	Open(ctx context.Context, projectDir string) error
	// Enabled reports whether the store is usable.
	Enabled() bool
	// Diagnostic returns a short status string (named to avoid clashing with
	// the Status instance-lookup method on *workflows.Engine).
	Diagnostic() string
	// Start begins a new instance of the named workflow with the given inputs.
	Start(ctx context.Context, args workflows.StartArgs) (*workflows.Instance, error)
	// Status returns a snapshot of an instance by id.
	Status(ctx context.Context, id string) (*workflows.Instance, error)
	// List returns a summary of all known instances.
	List(ctx context.Context) ([]workflows.Summary, error)
	// Cancel marks a running instance cancelled.
	Cancel(ctx context.Context, id string) error
}

// BrowserStore is the bridge-side interface for the agentic browser-control
// subsystem. It is satisfied by *browser.Manager; the interface lives here (in
// the bridge package) so the core engine can hold and inject it without
// importing internal/browser — mirroring the ArtifactStore/CronScheduler/
// WorkflowStore seams. The bridge uses it to build the browser_* tools.
//
// The methods mirror *browser.Manager one-for-one; see internal/browser for the
// behavioural contract (notably that the tab registry is the trust boundary:
// only plugin-created tabs are addressable).
type BrowserStore interface {
	// Open launches the dedicated Chrome instance and connects the CDP
	// client. Idempotent; a successful Open is a no-op on repeat calls.
	Open(ctx context.Context, projectDir string) error
	// EnsureOpen launches Chrome on first use and is a no-op thereafter. The
	// browser_* tool handlers call this before doing real work so Chrome
	// starts lazily (only when an agent actually uses a browser tool), not at
	// process/session startup. Usually delegates to Open.
	EnsureOpen(ctx context.Context, projectDir string) error
	// BinaryPresent reports whether a Chrome/Chromium executable can be
	// located WITHOUT launching it. Used at session setup to decide whether to
	// register the browser_* tools cheaply (no Chrome process spun up yet).
	BinaryPresent() bool
	// Enabled reports whether the store is usable (Open has succeeded).
	Enabled() bool
	// Status returns a short diagnostic string.
	Status() string
	// Close stops the CDP client, kills the Chrome process, and removes the
	// ephemeral profile dir.
	Close() error

	CreateTab(ctx context.Context, url string) (*browser.Tab, error)
	ListTabs() []*browser.Tab
	CloseTab(ctx context.Context, tabID string) error
	Navigate(ctx context.Context, tabID, url, waitUntil string) (*browser.NavResult, error)
	Click(ctx context.Context, tabID, selector string, x, y float64) error
	Type(ctx context.Context, tabID, selector, text string, clear bool) error
	PressKey(ctx context.Context, tabID, key string) error
	Evaluate(ctx context.Context, tabID, expression string, awaitPromise bool) (string, error)
	WaitFor(ctx context.Context, tabID string, cond browser.WaitForCondition, timeoutMs int) error
	Console(tabID, level string, clear bool, limit int) ([]browser.ConsoleEntry, int, error)
	Network(tabID, filter string, failedOnly bool, limit int) ([]browser.NetworkEntry, int, error)
	Screenshot(ctx context.Context, tabID string, fullPage bool, selector, format string, quality int) (string, error)
	TabsState() []browser.TabState

	// --- persistent named profiles (T2) ---------------------------------
	// OpenWithProfile launches (or relaunches) Chrome against a named persistent
	// profile's --user-data-dir. Switching profiles closes the current Chrome
	// (tabs are lost; the profile's login survives on disk). The profile must
	// already exist (CreateProfile). profile is a validated name.
	OpenWithProfile(ctx context.Context, projectDir, profile string) error
	// CurrentProfile returns the running profile name, or "" for default.
	CurrentProfile() string
	// ListProfiles returns the persistent named profiles known to the store,
	// pruning any whose directory is missing. projectDir scopes the store root.
	ListProfiles(projectDir string) []browser.ProfileInfo
	// CreateProfile creates a named persistent profile under the project's
	// .llamington/browser/profiles/ and returns its --user-data-dir path.
	// Does NOT launch Chrome. url is an optional suggested login page.
	CreateProfile(projectDir, name, url string) (string, error)
	// Restart forcibly tears down the current Chrome (killing its tabs) and
	// relaunches against the same profile. Recovery entry point for the
	// browser_restart tool when the agent suspects the browser is wedged.
	Restart(ctx context.Context, projectDir string) error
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

// init wires per-manager callbacks that need bridge state. It is split out of
// NewBridge so the callback closures can reference the fully-constructed
// Bridge (and its notifier) rather than a half-built one.
func (b *Bridge) init() {
	b.permManager.onRequestPermission = b.NotifyPermissionRequest
}

// NewBridge creates a new bridge.
func NewBridge(handler *transport.Handler, cfg BridgeConfig) *Bridge {
	b := &Bridge{
		handler:            handler,
		permManager:        NewPermissionManager(handler),
		model:              cfg.Model,
		providerURL:        cfg.ProviderURL,
		apiKey:             cfg.APIKey,
		contextSize:        cfg.ContextSize,
		modelContextSizes:  cfg.ModelContextSizes,
		ollamaKeepAlive:    cfg.OllamaKeepAlive,
		showAllTools:       cfg.ShowAllTools,
		models:             cfg.Models,
		notifier:           cfg.Notifier,
		riskAssessors:      make(map[string]authz.Assessor),
		autoModeKinds:      make(map[string]map[string]bool),
		visionCaptioners:   make(map[string]agent.VisionCaptioner),
		reminderState:      make(map[string]*planReminderState),
		planner:            planner.NewPlanner(),
		subagentRunner:     cfg.SubagentRunner,
		maxSubagentDepth:   cfg.MaxSubagentDepth,
		subagentResults:    make(map[string]*subagentResultEntry),
		subagentResultsMax: 64,
		artifactStore:      cfg.ArtifactStore,
		cronScheduler:      cfg.CronScheduler,
		workflowStore:      cfg.WorkflowStore,
		browserStore:       cfg.BrowserStore,
		extraToolProvider:  cfg.ExtraToolProvider,
		enqueueFunc:        cfg.EnqueueFunc,
	}
	b.init()
	return b
}

// SetRAGConfig sets the RAG configuration for new sessions.
func (b *Bridge) SetRAGConfig(cfg *rag.Config) {
	b.ragConfig = cfg
}

// SetMemoryConfig sets the memory configuration for new sessions.
func (b *Bridge) SetMemoryConfig(cfg *memory.Config) {
	b.memoryConfig = cfg
}

// SetClaudeCodeConfig sets the Claude Code CLI provider options, applied when
// the active model is a "claude:" / "claude-code:" spec. nil = defaults.
func (b *Bridge) SetClaudeCodeConfig(cfg *agent.ClaudeCodeOptions) {
	b.claudeCodeConfig = cfg
}

// SetIdleTurnHandlerBuilder installs the core hook that builds the per-
// session IdleTurnHandler for Claude Code providers. Called after Bind
// constructs the bridge (core needs the bridge instance to close over, which
// is why this is a setter rather than a BridgeConfig field). Nil disables
// surfacing unsolicited turns: they are still consumed in order (the stream
// never desyncs) but are logged and dropped.
func (b *Bridge) SetIdleTurnHandlerBuilder(builder func(sess *session.Session)) {
	b.idleHandlerBuilder = builder
}

// isClaudeCodeModel reports whether the model spec routes to the Claude Code
// CLI provider (matches the prefix check in agent.NewProvider).
func isClaudeCodeModel(modelSpec string) bool {
	return strings.HasPrefix(modelSpec, "claude:") || strings.HasPrefix(modelSpec, "claude-code:")
}

// Notifier returns the desktop notifier wired into the bridge. May be nil when
// notifications are disabled; callers should treat a nil Notifier as a no-op
// (its methods are nil-safe).
func (b *Bridge) Notifier() *notify.Notifier { return b.notifier }

// NotifyTurnEnd fires a desktop notification for the end of an agent turn.
// err is non-nil only on the error path; a nil err with a refusal stop reason
// still notifies (a refusal is a "the agent stopped, come back" signal). The
// caller must NOT invoke this for a user-cancelled turn.
func (b *Bridge) NotifyTurnEnd(stopReason acp.StopReason, err error) {
	if b.notifier == nil {
		return
	}
	var detail string
	switch {
	case err != nil:
		detail = "Turn ended with an error: " + err.Error()
	case stopReason == acp.StopReasonRefusal:
		detail = "The agent refused the request."
	case stopReason == acp.StopReasonMaxTurnRequests:
		detail = "The agent hit its turn limit."
	case stopReason == acp.StopReasonMaxTokens:
		detail = "The agent hit the token limit."
	default:
		detail = "The agent finished its response."
	}
	b.notifier.Notify(notify.EventTurnEnd, detail)
}

// NotifyAskQuestion fires a desktop notification when the agent asks the user
// a structured question via the ask_user_question tool.
func (b *Bridge) NotifyAskQuestion() {
	if b.notifier == nil {
		return
	}
	b.notifier.Notify(notify.EventAskQuestion, "")
}

// NotifyPermissionRequest fires a desktop notification when the agent needs an
// interactive permission decision. title identifies the pending call (e.g.
// the tool name) so the user knows what to act on.
func (b *Bridge) NotifyPermissionRequest(title string) {
	if b.notifier == nil {
		return
	}
	b.notifier.Notify(notify.EventPermissionRequest, title)
}

// defaultSystemPromptTemplate is the embedded fallback system prompt.
//
//go:embed system.md.tmpl
var defaultSystemPromptTemplate string

// systemPromptOverridePaths are checked in order: project-local first, then the
// user's global override. The first existing file wins and replaces the embedded
// default template entirely.
var systemPromptOverridePaths = []string{
	".llamington/system.md",
	"~/.llamington/system.md",
}

// buildSystemPrompt creates the system prompt for a session.
//
// The prompt is rendered from a template. The embedded default is used unless a
// project-local `.llamington/system.md` or a user `~/.llamington/system.md`
// override exists, in which case that file is read and used as the template.
// The tools list is generated dynamically from the supplied tools and is
// filtered so hidden tools are never described to the model.
func buildSystemPrompt(cwd string, tools []agent.Tool, hiddenTools []string) string {
	if cwd == "" {
		cwd = "unknown"
	}

	// Determine the template source.
	templateText := defaultSystemPromptTemplate
	for _, raw := range systemPromptOverridePaths {
		path := config.ExpandPath(raw)
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		if data, err := os.ReadFile(path); err == nil {
			templateText = string(data)
			slog.Debug("using system prompt override", "path", path)
			break
		}
	}

	// Build the hidden set.
	hiddenSet := make(map[string]bool, len(hiddenTools))
	for _, name := range hiddenTools {
		hiddenSet[name] = true
	}

	// Build a stable, deduplicated tool list ordered by name.
	visible := make([]agent.Tool, 0, len(tools))
	seen := make(map[string]bool, len(tools))
	for _, t := range tools {
		if hiddenSet[t.Name] || seen[t.Name] {
			continue
		}
		seen[t.Name] = true
		visible = append(visible, t)
	}
	sort.Slice(visible, func(i, j int) bool { return visible[i].Name < visible[j].Name })

	var toolsSection strings.Builder
	for _, t := range visible {
		desc := strings.TrimSpace(t.Description)
		if desc == "" {
			desc = "No description available."
		}
		toolsSection.WriteString(fmt.Sprintf("- %s: %s\n", t.Name, desc))
	}

	tmpl, err := template.New("system").Parse(templateText)
	if err != nil {
		// Fall back to the embedded template if the override is malformed.
		slog.Warn("failed to parse system prompt template", "error", err)
		tmpl, _ = template.New("system").Parse(defaultSystemPromptTemplate)
	}

	var buf strings.Builder
	if err := tmpl.Execute(&buf, map[string]any{
		"CWD":   cwd,
		"Tools": toolsSection.String(),
	}); err != nil {
		// Last-ditch fallback: render a minimal prompt with the tools list.
		slog.Error("failed to execute system prompt template", "error", err)
		return fmt.Sprintf("You are a coding assistant. Current directory: %s\n\n## Available tools\n%s", cwd, toolsSection.String())
	}
	return buf.String()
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

	// Mark non-interactive sessions (subagent depth > 0) so the permission
	// manager skips desktop notifications — those sessions auto-grant via
	// the mcpserver pump and have no user to act on a toast popup.
	if sess.SubagentDepth > 0 {
		b.permManager.SetSessionNonInteractive(sess.ID)
	}

	// Configure the LLM risk assessor for auto mode (no-op if disabled).
	b.setupRiskAssessor(sess)

	// Configure the vision-proxy captioner for this session (no-op if disabled).
	b.setupVisionProxy(sess)

	// Create MCP manager and connect to servers
	mcpMgr := agent.NewMCPManager()

	slog.Debug("setting up session", "hasClientCaps", sess.ClientCaps != nil)
	if sess.ClientCaps != nil {
		slog.Debug("client caps", "terminal", sess.ClientCaps.Terminal)
	}

	// Add our companion tools server if client has terminal capability. The
	// server is the same llamington binary re-executed as `mcp-tools`.
	if sess.ClientCaps != nil && sess.ClientCaps.Terminal {
		toolsPath, toolsArgs := agent.ToolsCommand()
		env := map[string]string{}
		if sess.CWD != "" {
			env["ACP_SESSION_CWD"] = sess.CWD
		}
		if err := mcpMgr.Connect(ctx, agent.MCPServerConfig{
			Name:    "acp-tools",
			Command: toolsPath,
			Args:    toolsArgs,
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
	// model spec). For the Claude Code CLI provider, build it with the bridge's
	// configured options instead of the bare factory (which has no way to pass
	// them); the factory's prefix routing still applies.
	var provider agent.Provider
	if isClaudeCodeModel(b.model) {
		opts := agent.ClaudeCodeOptions{}
		if b.claudeCodeConfig != nil {
			opts = *b.claudeCodeConfig
		}
		// The model spec's "claude:"/"claude-code:" prefix routes to this
		// provider; the remainder is the model name claude should run. The
		// factory (agent.NewProvider) does this via ClaudeModelSpec, but the
		// bridge bypasses it to inject the configured options — so thread the
		// model through here too, or claude silently runs its CLI default. The
		// active model spec wins over any configured opts.Model; a bare
		// "claude:" spec (empty after stripping) falls back to the config
		// default, if any, else claude's CLI default.
		if m := agent.ClaudeModelSpec(b.model); m != "" {
			opts.Model = m
		}
		if opts.WorkingDir == "" {
			opts.WorkingDir = sess.CWD
		}
		// Forward the session's external MCP servers (e.g. kandoo) into the
		// claude subprocess's --mcp-config so claude can call them as
		// mcp__<server>__<tool>. Merge onto any caller-supplied MCPConfig so a
		// configured entry with the same name wins. This is the channel that
		// actually makes external MCP tools reachable from a claude: model —
		// without it the claude subprocess only ever sees ccperm + acp-tools.
		opts.MCPConfig = mergeMCPConfigs(opts.MCPConfig, claudeMCPConfig(sess.MCPServers))
		provider = agent.NewClaudeCodeProvider(opts)
	} else {
		var err error
		provider, err = agent.NewProvider(b.model, b.providerURL, b.apiKey)
		if err != nil {
			return fmt.Errorf("create provider: %w", err)
		}
		b.applyOllamaKeepAlive(provider)
	}

	// Validate connectivity to model endpoint. The Claude Code provider wraps
	// the CLI (no HTTP endpoint to probe); skip the check — spawn errors
	// surface lazily from the first Chat call.
	if !isClaudeCodeModel(b.model) {
		if _, err := b.ListModels(); err != nil {
			return fmt.Errorf("cannot connect to model provider at %s: %w", b.effectiveProviderURL(b.model), err)
		}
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

	// Add skill_load/skill_unload when the session has skills (SKILL.md
	// directories in .llamington/skills, .agents/skills, .claude/skills).
	skillTools := b.setupSessionSkills(sess)
	tools = append(tools, skillTools...)

	// Add the subagent tool only when enabled (runner present and depth cap > 0).
	// It is appended before the hidden/allowed filtering below so a session's
	// HiddenTools or AllowedTools can still restrict it.
	if b.subagentRunner != nil && b.maxSubagentDepth > 0 {
		tools = append(tools, b.createSubagentTool(sess.ID))
		// subagent_result retrieves the full result of a background subagent
		// by task id. Only useful when subagents are enabled; same gating.
		tools = append(tools, b.createSubagentResultTool(sess.ID))
	}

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
		// Forward the embedding engine settings with the same guarded-merge
		// treatment, or a client configured for a cloud backend (voyage,
		// openai-compat) silently falls back to the server's Ollama defaults —
		// and memory, which inherits from effectiveRAG, follows it.
		if clientRAG.EmbeddingBackend != "" {
			merged.EmbeddingBackend = clientRAG.EmbeddingBackend
		}
		if clientRAG.EmbeddingURL != "" {
			merged.EmbeddingURL = clientRAG.EmbeddingURL
		}
		if clientRAG.EmbeddingAPIKey != "" {
			merged.EmbeddingAPIKey = clientRAG.EmbeddingAPIKey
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
		// Inherit embedding endpoint, model, backend and API key from the RAG
		// config when unspecified, so a single Ollama instance (or cloud
		// backend) serves both unless explicitly overridden.
		if effectiveRAG != nil {
			memCfg = memCfg.InheritEmbedding(effectiveRAG.EmbeddingURL, effectiveRAG.EmbeddingModel, effectiveRAG.EmbeddingBackend, effectiveRAG.EmbeddingAPIKey)
		}
		// Shared per-directory: concurrent sessions in the same project must
		// use one Manager, or their whole-file index rewrites clobber each
		// other (last-write-wins).
		memMgr := memory.OpenShared(ctx, memCfg, sess.CWD)
		// Always store so /memory can show status.
		sess.SetMemoryManager(memMgr)
		// Register the tools unconditionally, WITHOUT consulting Enabled():
		// OpenShared opens the store in the background so session creation
		// never blocks on a re-embed, which means Enabled() is still false
		// here for a manager that becomes fully functional a moment later.
		// Gating registration on it would drop the tools for the whole
		// session. Every memory operation re-checks readiness on each call and
		// reports "memory not enabled" until the open completes (or
		// permanently, if it failed), so the gate lives at call time.
		slog.Debug("memory configured for session", "session", sess.ID, "dir", sess.CWD)
		tools = append(tools, b.createMemoryRememberTool(memMgr, sess.ID))
		tools = append(tools, b.createMemoryRecallTool(memMgr))
		tools = append(tools, b.createMemoryUpdateTool(memMgr))
		tools = append(tools, b.createMemoryForgetTool(memMgr))
		tools = append(tools, b.createMemoryListTool(memMgr))
		// Opt-in auto-recall: inject top memories before each chat call.
		// Recall is a no-op until the open completes.
		if memCfg.AutoRecall {
			memOpts = append(memOpts, agent.WithMemory(memoryRecallAdapter(memMgr), memCfg.MaxResults))
		}
	}

	// Initialize artifacts (self-contained HTML document store) if a shared
	// store was injected. The store is shared process-wide (one manager per
	// process), so Open is idempotent; we call it per session to ensure the
	// project-local directory for this session's CWD is seeded. The HTTP
	// route in the web UI resolves UUIDs through the same instance.
	if b.artifactStore != nil && b.artifactStore.Enabled() {
		if err := b.artifactStore.Open(ctx, sess.CWD); err != nil {
			slog.Warn("artifacts initialization failed", "error", err)
		}
		if b.artifactStore.Enabled() {
			slog.Debug("artifacts enabled for session", "session", sess.ID, "status", b.artifactStore.Status())
			tools = append(tools,
				b.createArtifactCreateTool(b.artifactStore, sess.CWD),
				b.createArtifactReadTool(b.artifactStore),
				b.createArtifactListTool(b.artifactStore),
				b.createArtifactUpdateTool(b.artifactStore),
				b.createArtifactDeleteTool(b.artifactStore),
			)
		}
	}

	// Initialize the cron/scheduled-prompt store if a shared scheduler was
	// injected. The store is shared process-wide (one manager per process), so
	// Open is idempotent; we call it per session to seed the project-local
	// directory for this session's CWD. The fire callback is wired by the
	// composition root (it closes over the session manager + prompt enqueue
	// path), so the bridge only needs to expose the tools here.
	if b.cronScheduler != nil && b.cronScheduler.Enabled() {
		if err := b.cronScheduler.Open(ctx, sess.CWD); err != nil {
			slog.Warn("cron initialization failed", "error", err)
		}
		if b.cronScheduler.Enabled() {
			slog.Debug("cron enabled for session", "session", sess.ID, "status", b.cronScheduler.Status())
			tools = append(tools,
				b.createCronScheduleTool(b.cronScheduler, sess.ID, sess.CWD),
				b.createCronUpdateTool(b.cronScheduler),
				b.createCronListTool(b.cronScheduler, sess.ID),
				b.createCronPauseTool(b.cronScheduler),
				b.createCronResumeTool(b.cronScheduler),
				b.createCronDeleteTool(b.cronScheduler),
			)
		}
	}

	// Initialize the workflow store if a shared engine was injected. The store
	// is shared process-wide (one engine per process), so Open is idempotent;
	// we call it per session to load project-local workflow definitions for
	// this session's CWD. Step execution reuses the subagent runner, so the
	// workflow tools are registered when the store is present even if the
	// runner is nil (prompt-action states fail at run time; noop/router
	// workflows still work).
	if b.workflowStore != nil && b.workflowStore.Enabled() {
		if err := b.workflowStore.Open(ctx, sess.CWD); err != nil {
			slog.Warn("workflow initialization failed", "error", err)
		}
		if b.workflowStore.Enabled() {
			slog.Debug("workflows enabled for session", "session", sess.ID, "status", b.workflowStore.Diagnostic())
			tools = append(tools,
				b.createWorkflowStartTool(b.workflowStore, sess.CWD, sess.ID),
				b.createWorkflowStatusTool(b.workflowStore),
				b.createWorkflowListTool(b.workflowStore),
				b.createWorkflowCancelTool(b.workflowStore),
			)
		}
	}

	// Register the agentic browser-control tools if a shared store was
	// injected and a Chrome/Chromium binary is locatable. Chrome is launched
	// LAZILY — on the first browser_* tool invocation — not here at session
	// setup, so simply having browser tools available never spawns a process
	// or grabs the display. BinaryPresent() is a cheap probe (no launch); the
	// tool handlers call EnsureOpen() before doing real work.
	if b.browserStore != nil && b.browserStore.BinaryPresent() {
		slog.Debug("browser tools registered (lazy) for session", "session", sess.ID, "status", b.browserStore.Status())
		tools = append(tools,
			b.ensureBrowser(b.browserStore, b.createBrowserCreateTabTool(b.browserStore, sess.ID, sess.CWD)),
			b.ensureBrowser(b.browserStore, b.createBrowserListTabsTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserCloseTabTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserNavigateTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserClickTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserTypeTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserPressKeyTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserEvaluateTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserWaitForTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserConsoleTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserNetworkTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserScreenshotTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserTabsStateTool(b.browserStore)),
			b.ensureBrowser(b.browserStore, b.createBrowserRestartTool(b.browserStore, sess.CWD)),
		)
		// Profile tools are NOT wrapped in ensureBrowser: they never need
		// Chrome running (list reads the manifest, create only makes a dir).
		tools = append(tools,
			b.createBrowserProfileListTool(b.browserStore, sess.CWD),
			b.createBrowserProfileCreateTool(b.browserStore, sess.CWD),
		)
	}

	// Register describe_image when a vision-proxy captioner is configured for
	// this session. It routes any image file on disk (e.g. a browser_screenshot
	// output) through the captioner so a non-vision main model can "see" it.
	// The captioner is resolved at call time, so a /vision toggle after setup
	// is honored; we only gate registration on the initial config to avoid
	// advertising a tool that has no captioner to call.
	if b.VisionCaptioner(sess.ID) != nil {
		tools = append(tools, b.createDescribeImageTool(sess.ID, sess.CWD))
	}

	// Apply the resolved hidden set to the full assembled tool list (MCP tools,
	// task_*, plan_*, ask_user_question, recall, memory) before advertising it.
	tools = filterHiddenTools(tools, hidden)

	// If the session requests an explicit allowlist, restrict the advertised tool
	// surface to only those names. Entries may be exact names ("read") or glob
	// patterns ("kandoo__*") matched with filepath.Match, so an MCP server's
	// entire tool surface can be admitted without enumerating every tool.
	if len(sess.AllowedTools) > 0 {
		filtered := make([]agent.Tool, 0, len(tools))
		for _, t := range tools {
			if toolAllowed(t.Name, sess.AllowedTools) {
				filtered = append(filtered, t)
			}
		}
		tools = filtered
	}

	// Append extra in-process tools registered by the subagent runner (e.g. the
	// workflow engine's submit_result validator). These bypass the allowlist
	// filter by design — they are injected by the orchestrator, not requested
	// by the model — so they are appended after filtering. The tag is carried
	// through the JSON-RPC session creation path as a plain string; the actual
	// agent.Tool closures (with Handler funcs) travel out-of-band via the
	// process-local extra-tools registry.
	if sess.ExtraToolsTag != "" && b.extraToolProvider != nil {
		if extra := b.extraToolProvider(sess.ExtraToolsTag); len(extra) > 0 {
			tools = append(tools, extra...)
			slog.Debug("injected extra tools", "tag", sess.ExtraToolsTag, "count", len(extra), "session", sess.ID)
		}
	}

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
		// The subagent tool returns a self-contained structured digest; appending
		// the parent's plan reminder to it would only confuse the parent model.
		// subagent_result likewise returns a self-contained result payload.
		"subagent":        true,
		"subagent_result": true,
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

	ctxSize := b.resolveContextSize(b.model, provider, b.contextSize)

	opts := []agent.Option{
		agent.WithModel(b.model),
		agent.WithSystemPrompt(buildSystemPrompt(sess.CWD, tools, hidden)),
		agent.WithTools(tools),
		agent.WithNumCtx(ctxSize),
		agent.WithMaxTurns(maxTurns),
	}
	opts = append(opts, ragOpts...)
	opts = append(opts, memOpts...)
	if cap := b.VisionCaptioner(sess.ID); cap != nil {
		opts = append(opts, agent.WithVisionCaptioner(cap))
	}
	if len(skillTools) > 0 {
		opts = append(opts, agent.WithPromptHints(b.skillHintFunc(sess.ID)))
	}
	a := agent.New(provider, opts...)
	if err := b.attachSkillAgent(sess.ID, a, tools, sess.Skills); err != nil {
		b.cleanupSessionSkills(sess.ID)
		return fmt.Errorf("skills: %w", err)
	}

	sess.SetAgent(a, mcpMgr)

	// Claude Code full-surface mode: host the session-tool listener and point
	// the provider at it. Must happen after the tool list above is final
	// (wrapped, filtered), and before the first Chat — ensureStarted is lazy,
	// so setting the socket path here lands in the initial spawn's MCP config.
	if ccp, ok := provider.(*agent.ClaudeCodeProvider); ok && b.claudeCodeConfig != nil && b.claudeCodeConfig.ExposeToolSurface {
		if err := exposeSessionTools(sess, ccp, tools); err != nil {
			return fmt.Errorf("expose session tools: %w", err)
		}
	}
	// Claude Code provider (full-surface mode or not): install the idle-turn
	// handler so unsolicited turns (completed background tasks re-invoking
	// claude) stream to the client instead of buffering unread.
	if _, ok := provider.(*agent.ClaudeCodeProvider); ok && b.idleHandlerBuilder != nil {
		b.idleHandlerBuilder(sess)
	}
	return nil
}

// claudeMCPConfig converts the session's external MCP servers into the
// map[string]agent.MCPEntry form the Claude Code provider merges into claude's
// --mcp-config. Only stdio servers (command + args, no URL) are mappable — an
// SSE/HTTP server can't be expressed in claude's mcpServers config. Servers
// named "ccperm" or "acp-tools" are reserved by the provider and skipped.
func claudeMCPConfig(servers []acp.MCPServer) map[string]agent.MCPEntry {
	if len(servers) == 0 {
		return nil
	}
	out := make(map[string]agent.MCPEntry, len(servers))
	for _, srv := range servers {
		name := srv.Name
		if name == "" {
			name = "server"
		}
		if name == "ccperm" || name == "acp-tools" {
			continue // reserved by the claude provider
		}
		full := srv.FullCommand()
		if len(full) == 0 {
			// No stdio command; claude can't launch it. Skip rather than emit a
			// broken entry that would abort the whole --mcp-config parse.
			continue
		}
		entry := agent.MCPEntry{Command: full[0], Args: full[1:]}
		if len(srv.Env) > 0 {
			e := make(map[string]any, len(srv.Env))
			for k, v := range srv.Env {
				e[k] = v
			}
			entry.Env = e
		}
		out[name] = entry
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// mergeMCPConfigs overlays b onto a and returns the result. A non-nil result
// is always returned so the caller can assign it back; nil+non-nil yields the
// non-nil map. When both are nil it returns nil.
func mergeMCPConfigs(a, b map[string]agent.MCPEntry) map[string]agent.MCPEntry {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make(map[string]agent.MCPEntry, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		if _, exists := out[k]; exists {
			continue // caller-supplied wins
		}
		out[k] = v
	}
	return out
}

// exposeSessionTools hosts the session-tool bridge listener for a Claude Code
// session and hands the socket path to the provider. The listener's onCall
// dispatches into the session's final (wrapped) tool slice, so handler
// semantics — including plan reminders and planner notifications — match the
// native agent loop. Approval prompts come from ccperm at the claude level.
func exposeSessionTools(sess *session.Session, ccp *agent.ClaudeCodeProvider, tools []agent.Tool) error {
	surf, err := agent.ToolsToSpecs(tools)
	if err != nil {
		return err
	}
	byName := make(map[string]*agent.Tool, len(tools))
	for i := range tools {
		byName[tools[i].Name] = &tools[i]
	}
	ln, sock, err := sessiontools.Listen(
		func(sessionID string) ([]sessiontools.ToolSpec, error) {
			if sessionID != sess.ID {
				return nil, fmt.Errorf("unknown session %q", sessionID)
			}
			return surf, nil
		},
		func(sessionID, name string, args map[string]any) (string, error) {
			if sessionID != sess.ID {
				return "", fmt.Errorf("unknown session %q", sessionID)
			}
			t := byName[name]
			if t == nil {
				return "", fmt.Errorf("unknown tool %q", name)
			}
			return t.Handler(sess.Context(), args)
		},
	)
	if err != nil {
		return err
	}
	sess.TrackCloser(ln)
	go ln.Serve(sess.Context())
	ccp.SetSessionToolBridge(sock, sess.ID)
	slog.Info("session tools exposed to claude code", "session", sess.ID, "socket", sock, "tools", len(surf))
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

// toolAllowed reports whether a tool name matches any entry in the allowlist.
// An entry may be an exact name ("read") or a glob pattern matched with
// filepath.Match ("kandoo__*"). An empty allowlist admits everything.
func toolAllowed(name string, allowed []string) bool {
	for _, pat := range allowed {
		if pat == name {
			return true
		}
		if strings.ContainsAny(pat, "*?[") {
			if ok, err := filepath.Match(pat, name); err == nil && ok {
				return true
			}
		}
	}
	return false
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
	b.cleanupSessionSkills(sessionID)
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

// AutoModeEnabledFor reports whether auto mode is active for the session AND
// the given tool name is in the session's enabled-kinds set. When no assessor
// is configured the session is off entirely; when the kinds set is empty it
// defaults to bash-only. This is the gate the OnToolApproval callback consults
// to decide whether a non-bash tool call is a candidate for LLM auto-approval.
func (b *Bridge) AutoModeEnabledFor(sessionID, toolName string) bool {
	b.riskMu.RLock()
	defer b.riskMu.RUnlock()
	if b.riskAssessors[sessionID] == nil {
		return false
	}
	kinds := b.autoModeKinds[sessionID]
	if len(kinds) == 0 {
		return toolName == "bash"
	}
	return kinds[toolName]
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
	b.applyOllamaKeepAlive(provider)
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
	delete(b.autoModeKinds, sessionID)
	b.riskMu.Unlock()
	slog.Info("auto mode disabled", "session", sessionID)
	return nil
}

// storeAssessor builds an assessor from cfg and stores it under sessionID,
// along with the normalized enabled-kinds set for the session.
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
	b.autoModeKinds[sessionID] = authz.NormalizeEnabledKinds(cfg.EnabledKinds)
	b.riskMu.Unlock()
}

// newCaptionerProvider builds an agent.Provider for the vision-proxy captioning
// model, with the same URL/key precedence as the assessor: explicit caption URL,
// then the bridge's main provider URL, then the factory default (via
// agent.NewProvider). Key precedence: explicit caption key, then the bridge's
// main key. NewProvider only errors on an empty model spec; setupVisionProxy
// and SetVisionProxy both require a non-empty CaptionModel before reaching here.
func (b *Bridge) newCaptionerProvider(cfg *acp.SessionVisionProxyConfig) agent.Provider {
	url := cfg.CaptionProviderURL
	if url == "" {
		url = b.providerURL
	}
	key := cfg.CaptionAPIKey
	if key == "" {
		key = b.apiKey
	}
	provider, _ := agent.NewProvider(cfg.CaptionModel, url, key)
	b.applyOllamaKeepAlive(provider)
	return provider
}

// setupVisionProxy builds and stores a captioner for the session if vision
// proxy is enabled and a caption model is configured. No-op otherwise, which
// means images pass through to the main model untouched.
func (b *Bridge) setupVisionProxy(sess *session.Session) {
	cfg := sess.VisionProxy
	if cfg == nil || !cfg.Enabled || cfg.CaptionModel == "" {
		return
	}
	b.storeCaptioner(sess.ID, cfg)
	slog.Info("vision proxy enabled", "session", sess.ID, "caption_model", cfg.CaptionModel)
}

// storeCaptioner builds a captioner from cfg and stores it under sessionID.
// Caller must have validated cfg has a CaptionModel.
func (b *Bridge) storeCaptioner(sessionID string, cfg *acp.SessionVisionProxyConfig) {
	c := &llmCaptioner{
		provider:  b.newCaptionerProvider(cfg),
		model:     cfg.CaptionModel,
		prompt:    cfg.Prompt,
		maxImages: cfg.MaxImages,
	}
	b.visionMu.Lock()
	b.visionCaptioners[sessionID] = c
	b.visionMu.Unlock()
}

// SetVisionProxy enables or disables the proxy at runtime (the /vision slash
// command). enable=true builds and stores a captioner from cfg (requires a
// configured CaptionModel); enable=false removes any stored captioner so images
// pass through to the main model untouched. The cfg argument is required so an
// enable can construct the captioner even if the session was created with the
// proxy off (config forwarded but disabled); pass the session's current
// sess.VisionProxy.
func (b *Bridge) SetVisionProxy(sessionID string, cfg *acp.SessionVisionProxyConfig, enable bool) error {
	if enable {
		if cfg == nil || cfg.CaptionModel == "" {
			return fmt.Errorf("vision proxy requires a captionModel (set visionProxy.captionModel in config)")
		}
		b.storeCaptioner(sessionID, cfg)
		slog.Info("vision proxy enabled", "session", sessionID, "caption_model", cfg.CaptionModel)
		return nil
	}
	b.visionMu.Lock()
	delete(b.visionCaptioners, sessionID)
	b.visionMu.Unlock()
	slog.Info("vision proxy disabled", "session", sessionID)
	return nil
}

// VisionCaptioner returns the captioner for a session, or nil if none is
// configured (the /vision status command and agent construction use this).
func (b *Bridge) VisionCaptioner(sessionID string) agent.VisionCaptioner {
	b.visionMu.RLock()
	defer b.visionMu.RUnlock()
	return b.visionCaptioners[sessionID]
}

// SetAutoRecall toggles auto memory recall for a session at runtime (the
// /memory autorecall slash command). enable=true activates per-turn memory
// injection; enable=false suspends it (the memory_recall tool still works for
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

// SendPlanUpdate emits a plan_update notification carrying the current plan
// for the session. A nil plan signals that the plan was cleared (the client
// should hide its plan panel). It is called after any planner tool mutates
// the plan so a UI can render the live plan state without parsing tool text.
func (b *Bridge) SendPlanUpdate(ctx context.Context, sessionID string, plan *planner.Plan) error {
	pu := acp.PlanUpdate{}
	if plan != nil {
		pu.Title = plan.Title
		pu.Steps = make([]acp.PlanUpdateStep, 0, len(plan.Steps))
		for _, s := range plan.Steps {
			pu.Steps = append(pu.Steps, acp.PlanUpdateStep{
				ID:          s.ID,
				Title:       s.Title,
				Description: s.Description,
				Status:      string(s.Status),
			})
		}
	}
	return b.SendUpdate(ctx, sessionID, acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypePlanUpdate,
		Content:       pu,
	})
}

// IsPlannerTool reports whether name is one of the built-in planner tools
// whose result mutates the session's plan. The caller (core/handlers) uses
// this to decide whether to emit a follow-up plan_update notification so a
// UI can render the live plan state.
func (b *Bridge) IsPlannerTool(name string) bool {
	switch name {
	case "plan", "plan_update", "plan_status", "plan_insert_step", "plan_remove_step", "plan_move_step":
		return true
	}
	return false
}

// Plan returns the current plan for the session, or nil if there is none.
// Used by core/handlers to emit plan_update notifications after planner
// tool calls.
func (b *Bridge) Plan(sessionID string) *planner.Plan {
	return b.planner.GetPlan(sessionID)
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

// SendMessage signals the end of a streaming agent message, telling the client
// to finalize the accumulated chunks into a permanent message.
func (b *Bridge) SendMessage(ctx context.Context, sessionID string) error {
	return b.SendUpdate(ctx, sessionID, acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeAgentMessage,
	})
}

// SendContextInfo sends context usage information to the client. model is the
// active model name (may be empty); it lets a UI show which model produced the
// turn and reflect mid-session /model switches.
func (b *Bridge) SendContextInfo(ctx context.Context, sessionID string, estimatedTokens, maxTokens int, model string) error {
	return b.SendUpdate(ctx, sessionID, acp.SessionUpdate{
		SessionUpdate:   acp.UpdateTypeContextInfo,
		EstimatedTokens: estimatedTokens,
		MaxTokens:       maxTokens,
		Model:           model,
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

			// Deliberately no source paths here: an agentic model given a file
			// path tends to re-read the whole source file "to verify", flooding
			// its context with what chunking was meant to bound. The section
			// name is enough attribution for the model's purposes.
			var sb strings.Builder
			sb.WriteString(fmt.Sprintf("Knowledge results for %q:\n\n", query))
			for i, r := range results {
				sb.WriteString(fmt.Sprintf("%d. **%s** (relevance: %.0f%%)\n", i+1, r.Section, r.BoostedScore*100))
				sb.WriteString(fmt.Sprintf("   %s\n\n", r.Content))
			}
			sb.WriteString("Answer from these results when they cover the question; only read project files if they are insufficient.")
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
		return memory.FormatEntries(entries) +
			"\n(If anything you learn this turn contradicts a memory above, correct it with memory_update using its id.)"
	}
}

// createMemoryRememberTool builds the memory_remember tool.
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
			force := false
			if v, ok := args["force"].(bool); ok {
				force = v
			}
			entry, created, err := m.Remember(ctx, memory.RememberArgs{
				Kind:       memory.Kind(kindStr),
				Content:    content,
				Importance: importance,
				Tags:       tags,
				Origin:     sessionID,
				Force:      force,
			})
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			if !created {
				return fmt.Sprintf("A similar memory already exists (id=%s, kind=%s, similarity=%.2f). Its tags/importance already reflect this attempt. Use memory_update on that id to revise it, or re-call memory_remember with force=true if this content genuinely differs in substance.\nExisting: %s",
					entry.ID, entry.Kind, entry.Similarity, entry.Content), nil
			}
			return fmt.Sprintf("Remembered (%s, id=%s):\n%s", entry.Kind, entry.ID, entry.Content), nil
		},
	}
}

// createMemoryRecallTool builds the memory_recall tool.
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
			entries := m.RecallFiltered(ctx, query, k, memoryFilterFromArgs(args))
			if len(entries) == 0 {
				return "No memories found for: " + query, nil
			}
			return fmt.Sprintf("Memories for %q:\n\n%s", query, memory.FormatEntries(entries)), nil
		},
	}
}

// memoryFilterFromArgs extracts the optional kind/tags filter shared by the
// memory_recall and memory_list schemas.
func memoryFilterFromArgs(args map[string]any) memory.Filter {
	var f memory.Filter
	if s, ok := args["kind"].(string); ok {
		f.Kind = memory.Kind(s)
	}
	if raw, ok := args["tags"].([]any); ok {
		for _, t := range raw {
			if s, ok := t.(string); ok && s != "" {
				f.Tags = append(f.Tags, s)
			}
		}
	}
	return f
}

// createMemoryListTool builds the memory_list tool.
func (b *Bridge) createMemoryListTool(m *memory.Manager) agent.Tool {
	return agent.Tool{
		Name:        memory.ToolList,
		Description: memory.ToolDescriptions[memory.ToolList],
		Parameters:  json.RawMessage(memory.SchemaList),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			limit := 20
			if v, ok := args["limit"].(float64); ok && v > 0 {
				limit = int(v)
			}
			entries := m.ListFiltered(memoryFilterFromArgs(args), limit)
			if len(entries) == 0 {
				return "No memories stored.", nil
			}
			return memory.FormatEntriesVerbose(entries), nil
		},
	}
}

// createMemoryUpdateTool builds the memory_update tool.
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
			var upd memory.UpdateArgs
			if content, ok := args["content"].(string); ok && strings.TrimSpace(content) != "" {
				upd.Content = &content
			}
			if v, ok := args["importance"].(float64); ok {
				f := float32(v)
				upd.Importance = &f
			}
			if k, ok := args["kind"].(string); ok && k != "" {
				kk := memory.Kind(k)
				upd.Kind = &kk
			}
			if raw, ok := args["tags"].([]any); ok {
				tags := make([]string, 0, len(raw))
				for _, t := range raw {
					if s, ok := t.(string); ok && strings.TrimSpace(s) != "" {
						tags = append(tags, strings.TrimSpace(s))
					}
				}
				upd.Tags = &tags
			}
			entry, err := m.Update(ctx, id, upd)
			if err != nil {
				return "Error: " + err.Error(), nil
			}
			return fmt.Sprintf("Updated (id=%s, kind=%s):\n%s", entry.ID, entry.Kind, entry.Content), nil
		},
	}
}

// createMemoryForgetTool builds the memory_forget tool.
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

			// Return output with exit code. Cap the total output so a runaway
			// command (e.g. `cat huge.log`, `find /`) can't dump tens of KB into
			// the model's context before the agent-loop compress step runs.
			// Mirrors the read tool's truncation pattern: keep a bounded slice
			// plus a hint to narrow the command.
			output := capBashOutput(waitResult.Output)
			if waitResult.ExitCode != 0 {
				output += fmt.Sprintf("\n[Exit code: %d]", waitResult.ExitCode)
			}

			return output, nil
		},
	}
}

// maxBashOutputBytes caps the total stdout/stderr the bash tool returns before
// the agent loop's token-based compression runs. It is large enough for normal
// command output (builds, test runs, file listings) but small enough that a
// single runaway command can't dominate the context window. 32 KiB ≈ ~8k
// tokens, comfortably under the 4096-token per-result compress budget.
const maxBashOutputBytes = 32 * 1024

// capBashOutput truncates output to maxBashOutputBytes, cutting on a line
// boundary when possible so partial lines aren't left dangling. A truncation
// marker is appended with an actionable hint.
func capBashOutput(output string) string {
	if len(output) <= maxBashOutputBytes {
		return output
	}
	// Try to cut on the last newline within the budget so we don't split a
	// line in half. Fall back to a hard byte cut if the budget contains no
	// newline at all (e.g. one giant minified line).
	cut := maxBashOutputBytes
	if idx := strings.LastIndex(output[:maxBashOutputBytes], "\n"); idx > 0 {
		cut = idx
	}
	return output[:cut] + fmt.Sprintf(
		"\n[WARNING: output truncated at %d bytes. Narrow the command (e.g. `| head`, `| tail`, `grep`, or run with a more specific path) to see the rest.]",
		maxBashOutputBytes)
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

			// The agent is about to block waiting for the user's answer —
			// this is exactly when a desktop notification is most useful, so
			// the user is pulled back to the window even if they've switched
			// away. Fire before the blocking Call.
			b.NotifyAskQuestion()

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

// createSubagentTool creates the built-in `subagent` tool that spawns an
// in-process child agent session and runs a single prompt to completion,
// returning the child's structured outcome (assistant text, tool calls, file
// edits, summary, stop reason). It is the in-process analogue of the stdio MCP
// `prompt` tool, driven from within a parent session.
//
// The child session is a full Llamington session: its own engine, conversation
// history, scoped tool surface, CWD, and model. Permissions inside the child are
// auto-granted (matching the MCP-mode prompt tool); interactive questions are
// cancelled. Nesting depth is enforced via the parent tool-call context (see
// agent.SubagentDepth): a parent at depth d may spawn a child at depth d+1 only
// when d+1 <= b.maxSubagentDepth.
//
// The tool is hidden unless b.subagentRunner is non-nil AND b.maxSubagentDepth >
// 0; SetupSession skips appending it in that case.
func (b *Bridge) createSubagentTool(sessionID string) agent.Tool {
	const toolName = "subagent"
	return agent.Tool{
		Name: toolName,
		Description: "Spawn a child Llamington agent session to work on a focused sub-task. " +
			"The child has its own conversation history, scoped tool surface, CWD, and optional model — isolated from the parent. " +
			"Returns the child's final assistant text plus a structured digest of its tool calls and file edits. " +
			"Use this to delegate self-contained sub-tasks (explore a directory, implement one function, run a build) " +
			"so the parent's context stays clean. Nesting is capped by the server's maxSubagentDepth. " +
			"Set background=true to run the child asynchronously: the tool returns immediately with a task id, " +
			"and a new turn is delivered to this session when the child completes (or fails) carrying the full digest. " +
			"Background mode requires the server to support notifications; if unavailable, the tool returns an error.",
		Parameters: []byte(`{
  "type": "object",
  "properties": {
    "prompt": {
      "type": "string",
      "description": "The task prompt to send to the subagent. Be specific and self-contained — the child sees only this prompt plus its system prompt, not the parent's history."
    },
    "model": {
      "type": "string",
      "description": "Optional model name (from the server config's models list) for the child. Omit to use the parent's model. Use a cheaper/smaller model for narrow mechanical sub-tasks."
    },
    "cwd": {
      "type": "string",
      "description": "Working directory for the child session. Defaults to the parent session's CWD."
    },
    "allowed_tools": {
      "type": "array",
      "items": {"type": "string"},
      "description": "Tools the child may use. If non-empty, only these are advertised; empty = all tools. Restrict to the minimum the sub-task needs (e.g. [\"read\",\"grep\",\"bash\"] for exploration) to keep the child focused."
    },
    "max_turns": {
      "type": "integer",
      "description": "Maximum agent turns for the child (0 = use config default). Cap this for bounded sub-tasks."
    },
    "skills": {
      "type": "array",
      "items": {"type": "string"},
      "description": "Skills (by name, from the Skills list) to load into the child before it starts, so it follows their instructions. Pass the skills the sub-task needs, such as those you have loaded yourself."
    },
    "background": {
      "type": "boolean",
      "description": "If true, run the child asynchronously and return immediately with a task id. A new turn is delivered to this session when the child completes or fails, carrying the full digest (assistant text, tool calls, file edits). Use this for long sub-tasks so the parent can continue other work. Requires notifications to be configured; the tool returns an error otherwise. Default false (blocking)."
    }
  },
  "required": ["prompt"]
}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			prompt := stringField(args, "prompt")
			if prompt == "" {
				return "", &agent.ToolResultError{Text: "subagent requires a non-empty 'prompt' argument"}
			}

			// Enforce nesting depth. The parent's depth is carried on ctx by
			// session.Prompt (injected via agent.WithSubagentDepth). The child
			// runs at parent+1; refuse when that exceeds the configured cap.
			parentDepth := agent.SubagentDepth(ctx)
			childDepth := parentDepth + 1
			if b.maxSubagentDepth <= 0 || childDepth > b.maxSubagentDepth {
				return "", &agent.ToolResultError{Text: fmt.Sprintf(
					"subagent nesting depth %d exceeds the configured maximum (%d); the parent session (depth %d) cannot spawn another subagent.",
					childDepth, b.maxSubagentDepth, parentDepth)}
			}

			// Default the child's CWD to the parent session's CWD so the
			// subagent operates in the same project. Without this the registry
			// falls back to config.TranscriptDir — a literal "~/.ollama-acp/"
			// string that is neither expanded nor a real working directory,
			// which silently rooted the child's memory store under a bogus
			// "~" directory. An explicit cwd from the model still wins.
			childCWD := stringField(args, "cwd")
			if childCWD == "" {
				childCWD = b.permManager.SessionCWD(sessionID)
			}

			req := SubagentRequest{
				Prompt:        prompt,
				Model:         stringField(args, "model"),
				CWD:           childCWD,
				AllowedTools:  stringSliceField(args, "allowed_tools"),
				Skills:        stringSliceField(args, "skills"),
				MaxTurns:      intField(args, "max_turns"),
				SubagentDepth: childDepth,
			}

			// Forward child progress to the parent's display-only side channel so
			// the TUI/webui can show the child's chunks and tool calls live, inside
			// the parent's subagent tool-call card, without consuming parent model
			// context. setToolDisplayOutput is a no-op when no sink is installed.
			req.Progress = func(ev SubagentEvent) {
				switch ev.Type {
				case "chunk":
					if ev.Text != "" {
						agent.SetToolDisplayOutput(ctx, ev.Text)
					}
				case "tool_call":
					agent.SetToolDisplayOutput(ctx, fmt.Sprintf("[subagent → %s: %s]\n", ev.ToolName, ev.Status))
				case "tool_result":
					agent.SetToolDisplayOutput(ctx, fmt.Sprintf("[subagent %s done: %s]\n", ev.ToolName, ev.Status))
				}
			}

			// Background mode: launch the child asynchronously and return
			// immediately with a task id. A new turn is delivered to this
			// session when the child completes or fails, carrying the full
			// digest, so the parent model can continue other work meanwhile.
			// Requires b.enqueueFunc (set by core.Engine.Bind to
			// EnqueueCronPrompt) + a non-empty sessionID to route the
			// notification. The child runs with a fresh timeout that does NOT
			// inherit the parent tool-call ctx (which dies when this handler
			// returns); only the server's process lifetime bounds it.
			if boolField(args, "background") {
				if b.enqueueFunc == nil || sessionID == "" {
					return "", &agent.ToolResultError{Text: "background subagent requires notifications to be configured on the server; " +
						"set background=false to run the child synchronously instead"}
				}
				taskID := newSubagentTaskID()
				ef := b.enqueueFunc
				sid := sessionID
				runner := b.subagentRunner
				runReq := req
				// Fresh timeout, detached from the parent tool-call ctx so the
				// child survives this handler returning. The goroutine owns it.
				runCtx, cancel := context.WithTimeout(context.Background(), subagentDefaultTimeout)
				go func() {
					defer cancel()
					res, err := runner.Run(runCtx, runReq)
					// Store the full result so the parent can retrieve it via
					// the subagent_result tool (the notification only carries a
					// truncated digest). Best-effort: storage errors are
					// ignored, the notification still fires.
					b.storeSubagentResult(taskID, runReq.Prompt, res, err)
					notifySubagentComplete(ef, sid, taskID, runReq.Prompt, res, err)
				}()
				ack, _ := json.Marshal(map[string]any{
					"background": true,
					"task_id":    taskID,
					"status":     "running",
					"message":    "Subagent launched in the background. A new turn will be delivered here when it completes or fails.",
				})
				return string(ack), nil
			}

			// The child session can outlive the parent's per-call tool deadline
			// (subagent is timeout-exempt in the agent loop, see
			// defaultTimeoutExempt). Give it a fresh, generous deadline instead of
			// inheriting the parent's remaining budget — which would starve nested
			// subagents. Cancellation still propagates: if the parent session is
			// cancelled, runCtx is cancelled too.
			runCtx := detachedDeadlineCtx(ctx, subagentDefaultTimeout)
			res, err := b.subagentRunner.Run(runCtx, req)
			if err != nil {
				return "", fmt.Errorf("subagent: %w", err)
			}
			out, mErr := json.Marshal(res)
			if mErr != nil {
				return "", fmt.Errorf("subagent: marshal result: %w", mErr)
			}
			return string(out), nil
		},
	}
}

// createSubagentResultTool creates the built-in `subagent_result` tool that
// retrieves the full result of a background subagent by its task id. The
// completion notification carries only a truncated digest (assistant text
// clamped to 1500 chars); this tool returns the complete SubagentResult —
// full assistant text, every tool call with args/result, every file edit —
// so the parent model can read a long writeup without parsing transcript
// files. Mirrors task_logs for background shell tasks. Classified as read
// (no permission gate): the child session already enforced its own
// permissions; this only reads a cached result.
func (b *Bridge) createSubagentResultTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "subagent_result",
		Description: "Retrieve the full result of a background subagent task by its task_id (returned from the subagent tool with background=true). Use this to read the complete assistant text and tool-call history after the completion notification arrives — the notification itself is truncated.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"task_id": {
					"type": "string",
					"description": "The task_id (sa_<hex>) returned by the subagent tool when background=true"
				}
			},
			"required": ["task_id"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			taskID, _ := args["task_id"].(string)
			if taskID = strings.TrimSpace(taskID); taskID == "" {
				return "Error: task_id is required", nil
			}
			entry := b.getSubagentResult(taskID)
			if entry == nil {
				// Not registered: either still running, unknown id, or evicted.
				return fmt.Sprintf("[running or unknown] No completed result for task %s. If the task was just launched it may still be running; the completion notification will arrive as a new turn. If the id is wrong or the result was evicted (registry cap %d), it is unavailable.", taskID, b.subagentResultsMax), nil
			}
			// Build a status-prefixed JSON payload with the full result.
			out := map[string]any{
				"task_id":   taskID,
				"status":    "completed",
				"prompt":    entry.prompt,
				"completed": entry.completed.Format(time.RFC3339),
			}
			if entry.runErr != nil {
				out["status"] = "failed"
				out["error"] = entry.runErr.Error()
			} else if entry.result != nil {
				out["stop_reason"] = entry.result.StopReason
				out["assistant_text"] = entry.result.AssistantText
				out["tool_calls"] = entry.result.ToolCalls
				out["file_edits"] = entry.result.FileEdits
				out["summary"] = entry.result.Summary
				if entry.result.Error != "" {
					out["error"] = entry.result.Error
				}
			}
			raw, err := json.MarshalIndent(out, "", "  ")
			if err != nil {
				return "", fmt.Errorf("subagent_result: marshal: %w", err)
			}
			return string(raw), nil
		},
	}
}

// stringField returns the string value of args[key], or "" when absent/not a
// string. A small local helper so createSubagentTool does not depend on the
// mcpserver arg helpers.
func stringField(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// stringSliceField returns args[key] as a []string, trimming and dropping
// empties. Returns nil when the key is absent or not a JSON array.
func stringSliceField(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		if s, ok := e.(string); ok {
			s = strings.TrimSpace(s)
			if s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// intField returns args[key] as an int, handling the JSON float64 shape. 0 when
// absent.
func intField(args map[string]any, key string) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// boolField returns args[key] as a bool. JSON booleans decode to bool under
// encoding/json, so this is a simple type assertion. false when absent.
func boolField(args map[string]any, key string) bool {
	if v, ok := args[key].(bool); ok {
		return v
	}
	return false
}

// subagentDefaultTimeout is the deadline applied to each subagent invocation
// when the parent context carries no deadline (or one that is too tight for a
// nested child to make progress). It is intentionally generous: the child's
// own max_turns is the primary bound on work, and the tool is timeout-exempt
// in the agent loop, so this is only a safety net against a hung child.
const subagentDefaultTimeout = 10 * time.Minute

// detachedDeadlineCtx returns a context that inherits cancellation from parent
// but replaces parent's deadline with a fresh timeout of d. This lets a
// (possibly nested) subagent run with its own budget instead of the parent's
// remaining time, while still being cancelled when the parent session is. If
// parent has no deadline, the fresh timeout is still applied.
func detachedDeadlineCtx(parent context.Context, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	go func() {
		select {
		case <-parent.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx
}

// newSubagentTaskID generates a short unique id for a background subagent task.
// It mirrors the workflow engine's id scheme (short hex) so background
// subagent tasks are identifiable in notifications and logs.
func newSubagentTaskID() string {
	b := make([]byte, 6)
	if _, err := cryptorand.Read(b); err != nil {
		// Fallback to a timestamp-derived id; cryptorand.Read essentially never
		// fails, but a graceful fallback keeps the tool from erroring out.
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return "sa_" + hex.EncodeToString(b)
}

// notifySubagentComplete delivers a best-effort completion notification to the
// parent session for a background subagent. It marshals the result (or error)
// into a self-contained prompt and enqueues it via the provided EnqueueFunc,
// mirroring the workflow engine's notify path. Errors are logged and dropped —
// the goroutine has no caller to return them to.
func notifySubagentComplete(ef EnqueueFunc, sessionID, taskID, prompt string, res *SubagentResult, runErr error) {
	var sb strings.Builder
	sb.WriteString("[Subagent notification] Background subagent task ")
	sb.WriteString(taskID)
	if runErr != nil {
		sb.WriteString(" failed: ")
		sb.WriteString(runErr.Error())
		sb.WriteString("\n\nThe child session could not run. You may want to retry the task synchronously (background=false).")
	} else if res != nil {
		sb.WriteString(" completed.\n\n")
		sb.WriteString("Prompt (truncated): ")
		sb.WriteString(truncateForNotify(prompt, 200))
		sb.WriteString("\n\nStop reason: ")
		sb.WriteString(res.StopReason)
		if res.Error != "" {
			sb.WriteString("\nError: ")
			sb.WriteString(res.Error)
		}
		if res.AssistantText != "" {
			sb.WriteString("\n\nAssistant text (truncated to first 1500 chars):\n")
			sb.WriteString(truncateForNotify(res.AssistantText, 1500))
		}
		if len(res.ToolCalls) > 0 {
			sb.WriteString(fmt.Sprintf("\n\nTool calls: %d", len(res.ToolCalls)))
		}
		if len(res.FileEdits) > 0 {
			sb.WriteString(fmt.Sprintf("\nFile edits: %d", len(res.FileEdits)))
		}
		// Point the model at the retrieval tool so it can read the full,
		// untruncated result (assistant text, every tool call with args +
		// results, every file edit) instead of parsing transcript files.
		sb.WriteString("\n\nThe text above is truncated. Call the subagent_result tool with task_id \"")
		sb.WriteString(taskID)
		sb.WriteString("\" to retrieve the complete result.")
	} else {
		sb.WriteString(" completed with no result.")
	}
	notif := sb.String()
	if _, err := ef(context.Background(), sessionID, notif, "queue"); err != nil {
		slog.Warn("subagent notify failed", "task", taskID, "session", sessionID, "error", err)
	}
}

// truncateForNotify clamps a string to n bytes with an ellipsis, for inclusion
// in a notification prompt that must stay within a reasonable turn size.
func truncateForNotify(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…[truncated]"
}

// GetToolKindFromName delegates to agent.GetToolKindFromName. The tool-kind
// table now lives in the agent package so the mcpserver recorder (and the
// subagent tool) can classify tools without importing the bridge — which would
// create an import cycle now that the bridge imports mcpserver to build the
// in-process subagent tool. This thin wrapper keeps the existing
// bridge.GetToolKindFromName call sites (core/handlers.go, bridge tests) stable.
func GetToolKindFromName(name string) acp.ToolKind {
	return agent.GetToolKindFromName(name)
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
		strings.HasPrefix(b.model, "xai:") ||
		strings.Contains(providerURL, "openai.com") ||
		strings.Contains(providerURL, "mistral.ai") ||
		strings.Contains(providerURL, "api.x.ai") ||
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

// applyOllamaKeepAlive forwards the configured Ollama keep_alive override to
// the provider, if it is one. A longer keep_alive keeps the model — and with
// it the server-side prompt prefix cache — resident across idle pauses, so
// follow-up turns don't re-evaluate the whole conversation. No-op for other
// provider types or when no override is configured (the provider's own
// default applies).
func (b *Bridge) applyOllamaKeepAlive(p agent.Provider) {
	if op, ok := p.(*agent.OllamaProvider); ok && b.ollamaKeepAlive != "" {
		op.SetKeepAlive(b.ollamaKeepAlive)
	}
}

// unloadOllamaModel unloads an Ollama model from memory to free VRAM. The
// model spec may carry an "ollama:" prefix, which is stripped. The endpoint
// is Ollama-specific; callers should only invoke this for ollama: models.
func unloadOllamaModel(model string) error {
	model = strings.TrimPrefix(model, "ollama:")

	reqBody := map[string]any{
		"model":      model,
		"keep_alive": 0, // Unload immediately
	}
	body, _ := json.Marshal(reqBody)

	resp, err := http.Post("http://localhost:11434/api/generate", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Drain response body (Ollama streams even empty responses).
	io.Copy(io.Discard, resp.Body)
	return nil
}

// ListConfigModels returns the full set of selectable models from the unified
// config (config.Config.Models). The slice is the bridge's own copy of the
// config list; callers may read it freely. Returns nil when the config only
// carried the legacy single Model field — callers should fall back to
// ListModels (a live provider query) in that case.
func (b *Bridge) ListConfigModels() []config.ModelConfig {
	return b.models
}

// SetConfigModels replaces the selectable model list. It exists so provider
// detection can make newly written config entries switchable with /model
// without requiring a restart.
func (b *Bridge) SetConfigModels(models []config.ModelConfig) {
	b.models = models
}

// catalogContextTimeout bounds the catalog lookup during session setup. The
// result is cached to disk for a day, so this cost is paid once and only by a
// model whose window nothing else could report.
const catalogContextTimeout = 5 * time.Second

// resolveContextSize determines the context window to give an agent, in
// descending order of authority:
//
//  1. an explicit size from config (the per-model contextSize, or the global
//     one for the session's default model);
//  2. a modelContextSizes[] override;
//  3. the provider itself, when it implements agent.ContextSizer — exact, and
//     free, for Ollama;
//  4. the model catalog, which covers providers that report no window at all
//     (OpenAI) and the "claude:" aliases, for which no listing API exists;
//  5. the blanket 32768 default.
//
// Tier 4 is why a detected config and a hand-written one behave the same: the
// user need not have run detection for an OpenAI model to get a sane window.
func (b *Bridge) resolveContextSize(model string, provider agent.Provider, explicit int) int {
	if explicit > 0 {
		return explicit
	}
	if n, ok := b.modelContextSizes[model]; ok && n > 0 {
		slog.Info("using per-model context size override", "model", model, "context_size", n)
		return n
	}
	if sizer, ok := provider.(agent.ContextSizer); ok {
		if detected := sizer.GetModelContextSize(model); detected > 0 {
			slog.Info("auto-detected context size", "model", model, "context_size", detected)
			return detected
		}
	}
	if n, conf := b.catalogContextSize(model); n > 0 {
		slog.Info("context size from model catalog", "model", model, "context_size", n, "confidence", conf.String())
		return n
	}
	slog.Info("context size unknown, using default", "model", model, "context_size", modeldetect.DefaultContextSize)
	return modeldetect.DefaultContextSize
}

// catalogContextSize consults the shared model catalog, building it on first
// use. Failures are silent by design: this is the tier before "give up".
func (b *Bridge) catalogContextSize(model string) (int, modeldetect.Confidence) {
	b.contextCatalogOnce.Do(func() {
		b.contextCatalog = modeldetect.NewCatalog(nil, true)
	})
	if b.contextCatalog == nil {
		return 0, modeldetect.ConfUnknown
	}
	ctx, cancel := context.WithTimeout(context.Background(), catalogContextTimeout)
	defer cancel()
	n, conf, _ := b.contextCatalog.ContextSize(ctx, model)
	return n, conf
}

// SwitchModel re-points the session's agent at a different model from the
// config list. It resolves the matching config.ModelConfig (by Name or full
// Model spec), rebuilds the provider (agent.NewProvider, or the Claude Code
// CLI provider for "claude:"/"claude-code:" specs), and swaps it onto the
// existing agent via agent.SetProvider — preserving conversation history and
// tools. The bridge's active model/provider/key fields are updated so
// subsequent ListModels / context-size resolution target the new provider. It
// returns the resolved model spec (m.Model) on success.
//
// sess may be nil (no active session); in that case only the bridge's default
// fields are updated, which affects future SetupSession calls.
func (b *Bridge) SwitchModel(sess *session.Session, modelSpec string) (string, error) {
	m, ok := b.resolveConfigModel(modelSpec)
	if !ok {
		return "", fmt.Errorf("model %q not found in config; use /models to list configured models", modelSpec)
	}

	// Build the new provider. For Claude Code specs, mirror SetupSession's
	// construction so the CLI provider gets its configured options — including
	// the model name from the spec (so --model is passed, not the CLI default).
	var provider agent.Provider
	if isClaudeCodeModel(m.Model) {
		opts := agent.ClaudeCodeOptions{}
		if b.claudeCodeConfig != nil {
			opts = *b.claudeCodeConfig
		}
		// Model: the spec after the "claude:"/"claude-code:" prefix, so claude
		// gets --model. The spec wins over any configured opts.Model; a bare
		// "claude:" spec falls back to the config default, else CLI default.
		if cm := agent.ClaudeModelSpec(m.Model); cm != "" {
			opts.Model = cm
		}
		if opts.WorkingDir == "" && sess != nil {
			opts.WorkingDir = sess.CWD
		}
		provider = agent.NewClaudeCodeProvider(opts)
	} else {
		url := m.ProviderURL
		if url == "" {
			url = b.providerURL
		}
		key := m.ResolveAPIKey()
		if key == "" {
			key = b.apiKey
		}
		var err error
		provider, err = agent.NewProvider(m.Model, url, key)
		if err != nil {
			return "", fmt.Errorf("create provider for %s: %w", m.Model, err)
		}
		b.applyOllamaKeepAlive(provider)
	}

	// Update the bridge's default fields so future sessions and ListModels
	// target the new model/provider.
	oldModel := b.model
	b.model = m.Model
	if m.ProviderURL != "" {
		b.providerURL = strings.TrimSuffix(m.ProviderURL, "/v1")
	}
	if key := m.ResolveAPIKey(); key != "" {
		b.apiKey = key
	}
	if m.ContextSize > 0 {
		b.contextSize = m.ContextSize
	}

	// Swap the provider onto the existing agent, preserving history/tools.
	if sess != nil {
		if a := sess.Agent(); a != nil {
			ctxSize := b.resolveContextSize(m.Model, provider, m.ContextSize)
			a.SetModel(m.Model)
			a.SetProvider(provider)
			// Reset the context window to the new model's size.
			a.SetNumCtx(ctxSize)

			// Switching onto Claude Code with full-surface mode: the agent
			// already holds the wrapped tool list from SetupSession, so just
			// point the new provider at a fresh listener.
			if ccp, ok := provider.(*agent.ClaudeCodeProvider); ok &&
				b.claudeCodeConfig != nil && b.claudeCodeConfig.ExposeToolSurface {
				if err := exposeSessionTools(sess, ccp, a.Tools()); err != nil {
					return "", fmt.Errorf("expose session tools: %w", err)
				}
			}
			// Claude Code provider: (re)install the idle-turn handler on the
			// fresh provider — the handler closes over the session.
			if _, ok := provider.(*agent.ClaudeCodeProvider); ok && b.idleHandlerBuilder != nil {
				b.idleHandlerBuilder(sess)
			}
		}
	}

	// Unload the old Ollama model to free VRAM, but only if it was an Ollama
	// model (the unload endpoint is Ollama-specific and would error for other
	// providers). The new model loads lazily on first chat call.
	if strings.HasPrefix(oldModel, "ollama:") {
		if err := unloadOllamaModel(oldModel); err != nil {
			slog.Warn("failed to unload old ollama model", "model", oldModel, "error", err)
		}
	}

	return m.Model, nil
}

// resolveConfigModel finds a config model by Name (case-insensitive) or full
// Model spec. Returns ok=false when there is no match.
func (b *Bridge) resolveConfigModel(spec string) (config.ModelConfig, bool) {
	if spec == "" {
		return config.ModelConfig{}, false
	}
	lower := strings.ToLower(spec)
	for _, m := range b.models {
		if m.Model == spec || strings.EqualFold(m.Name, spec) || strings.EqualFold(m.Name, lower) {
			return m, true
		}
	}
	// Also accept a match on the model spec itself (case-insensitive), so a
	// user can type a partial spec without the provider prefix.
	for _, m := range b.models {
		if strings.EqualFold(m.Model, spec) {
			return m, true
		}
	}
	return config.ModelConfig{}, false
}
