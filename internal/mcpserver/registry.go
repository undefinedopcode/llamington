package mcpserver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/llamington"
)

// managedSession is one MCP-level session backed by an ACP session.
type managedSession struct {
	id        string // MCP-assigned session id (returned to the host)
	acpID     string // ACP session id from client.NewSession
	client    *llamington.Client
	teaChan   chan tea.Msg
	recorder  *SessionRecorder
	pumpCtx   context.Context
	pumpCancel context.CancelFunc
	ownsClient bool // true when the client was built per-session (model override)
	handlers  *llamington.Handlers

	// promptMu serializes prompt calls against a single session.
	promptMu sync.Mutex

	// progressMu guards onProgress. Set by prompt_stream to forward events as
	// MCP notifications; nil for the blocking prompt tool.
	progressMu  sync.Mutex
	onProgress  func(ev ProgressEvent)
}

// CreateSessionRequest carries the host's create_session arguments into the
// registry. Zero values fall back to the server defaults.
type CreateSessionRequest struct {
	CWD                 string
	Model               string   // optional model override (name from config.Models)
	AllowedTools        []string // empty = all tools
	MaxTurns            int
	MCPServers          []acp.MCPServer
	AllowedBashPrefixes []string
	AutoMode            *acp.SessionAutoModeConfig
	VisionProxy         *acp.SessionVisionProxyConfig
	SubagentDepth       int    // nesting depth of this session as a subagent (0 = top level)

	// ExtraToolsTag is an opaque key for looking up in-process tool closures
	// (agent.Tool with Handler funcs) that can't cross the JSON-RPC boundary.
	// The subagent runner registers them before creating the session;
	// bridge.SetupSession looks them up and appends them after the allowlist
	// filter. Empty = no extra tools.
	ExtraToolsTag string

	// Skills are loaded into the session before its first prompt.
	Skills []string
}

// PromptResult is the structured outcome of a prompt turn.
type PromptResult struct {
	StopReason   string           `json:"stopReason"`
	AssistantText string           `json:"assistant_text"`
	ToolCalls    []ToolCallRecord `json:"tool_calls"`
	FileEdits    []FileEdit       `json:"file_edits"`
	Summary      string           `json:"summary,omitempty"`
	Error        string           `json:"error,omitempty"`
}

// SessionRegistry owns the set of managed sessions. It is safe for concurrent
// use. A shared default client is built lazily for sessions that do not specify
// a model override; per-session-model sessions get their own in-process client.
type SessionRegistry struct {
	mu          sync.Mutex
	sessions    map[string]*managedSession
	defaultCfg  *config.Config
	defaultClient *defaultClient

	// subagentRunner, when set, is injected into every child in-process engine so
	// the built-in subagent tool is available inside subagents (enabling real
	// nesting up to MaxSubagentDepth). It is set via SetSubagentRunner after the
	// registry and its adapter are constructed, breaking the construction-cycle
	// that would arise if the registry built its own adapter eagerly.
	subagentRunner bridge.SubagentRunner

	// browserStore, when set, is injected into every child in-process engine so
	// subagent/workflow step sessions also get the browser.* tools (sharing the
	// same dedicated Chrome instance as the parent). Set via SetBrowserStore
	// after NewSessionRegistry; the registry does not own the store's lifecycle.
	browserStore bridge.BrowserStore
}

type defaultClient struct {
	once      sync.Once
	client    *llamington.Client
	handlers  *llamington.Handlers
	teaChan   chan tea.Msg
	err       error
}

// NewSessionRegistry creates a registry. defaultCfg is the base config used to
// build the shared default client and to resolve per-session model overrides
// (via ForModel).
func NewSessionRegistry(defaultCfg *config.Config) *SessionRegistry {
	return &SessionRegistry{
		sessions:   make(map[string]*managedSession),
		defaultCfg: defaultCfg,
		defaultClient: &defaultClient{
			teaChan: make(chan tea.Msg, 256),
		},
	}
}

// SetSubagentRunner injects a subagent runner into the registry so child
// in-process engines built for subagent sessions also advertise the subagent
// tool, enabling real nesting up to the configured MaxSubagentDepth. It must be
// called after NewSessionRegistry and before any subagent session is created.
// The runner typically wraps this same registry (via NewSubagentRunner), which
// is safe because the runner is only invoked at prompt time, not construction.
func (r *SessionRegistry) SetSubagentRunner(runner bridge.SubagentRunner) {
	r.subagentRunner = runner
}

// SetBrowserStore injects a shared browser-control manager into the registry so
// child in-process engines built for subagent/workflow-step sessions also
// advertise the browser.* tools, sharing the same dedicated Chrome instance as
// the parent. It must be called after NewSessionRegistry and before any
// subagent session is created. The registry does not own the store; the caller
// is responsible for its lifecycle (Close kills Chrome).
func (r *SessionRegistry) SetBrowserStore(store bridge.BrowserStore) {
	r.browserStore = store
}

// subagentOpts returns the InProcessOption slice to pass when building a child
// in-process engine, injecting the subagent runner and shared browser store when
// configured. It keeps the NewInProcessClient call sites free of nil checks.
// The extra-tool provider is always wired so workflow step sessions can look up
// submit_result and other injected tools registered under a tag.
func (r *SessionRegistry) subagentOpts() []llamington.InProcessOption {
	opts := []llamington.InProcessOption{llamington.WithExtraToolProvider(LookupExtraTools)}
	if r.subagentRunner != nil {
		opts = append(opts, llamington.WithSubagentRunner(r.subagentRunner))
	}
	if r.browserStore != nil {
		opts = append(opts, llamington.WithBrowserStore(r.browserStore))
	}
	return opts
}

// DefaultTeaChan returns the tea channel for the shared default client, so a
// pump can be started for it before any session exists. Notifications for
// sessions using the default client are demuxed here.
func (r *SessionRegistry) DefaultTeaChan() chan tea.Msg {
	return r.defaultClient.teaChan
}

// ensureDefaultClient lazily builds and initializes the shared in-process
// client. It is safe to call concurrently; the first caller wins.
func (r *SessionRegistry) ensureDefaultClient() (*llamington.Client, *llamington.Handlers, error) {
	dc := r.defaultClient
	dc.once.Do(func() {
		client, err := llamington.NewInProcessClient(r.defaultCfg, dc.teaChan, r.subagentOpts()...)
		if err != nil {
			dc.err = fmt.Errorf("failed to start in-process engine: %w", err)
			return
		}
		handlers := llamington.NewHandlers()
		llamington.RegisterHandlers(handlers, client)
		// Start the read loop BEFORE Initialize: Initialize sends a request and
		// blocks on its response, which is only delivered when Run is draining the
		// pipe. Starting Run first avoids a deadlock.
		ctx := context.Background()
		go func() {
			if err := client.Run(ctx); err != nil && !client.IsClosing() {
				dc.teaChan <- llamington.DisconnectedMsg{Err: err}
			}
		}()
		if err := client.Initialize(ctx); err != nil {
			client.Close()
			dc.err = fmt.Errorf("failed to initialize: %w", err)
			return
		}
		dc.client = client
		dc.handlers = handlers
	})
	return dc.client, dc.handlers, dc.err
}

// resolveModel finds a ModelConfig by name from the default config's Models
// list. Returns ok=false when no match exists (the caller falls back to the
// default client).
func (r *SessionRegistry) resolveModel(name string) (config.ModelConfig, bool) {
	if name == "" {
		return config.ModelConfig{}, false
	}
	for _, m := range r.defaultCfg.Models {
		if m.Name == name || m.Model == name {
			return m, true
		}
	}
	return config.ModelConfig{}, false
}

// Create builds (or reuses) a client, creates an ACP session, and starts a
// per-session pump goroutine. The returned id is the handle the MCP host uses
// for subsequent calls.
func (r *SessionRegistry) Create(ctx context.Context, id string, req CreateSessionRequest) (*managedSession, error) {
	var client *llamington.Client
	var handlers *llamington.Handlers
	var teaChan chan tea.Msg
	var ownsClient bool

	if m, ok := r.resolveModel(req.Model); ok {
		// Per-session model: build a dedicated in-process client.
		serverCfg := r.defaultCfg.ForModel(m)
		ch := make(chan tea.Msg, 256)
		c, err := llamington.NewInProcessClient(serverCfg, ch, r.subagentOpts()...)
		if err != nil {
			return nil, fmt.Errorf("failed to start in-process engine for model %q: %w", req.Model, err)
		}
		h := llamington.NewHandlers()
		llamington.RegisterHandlers(h, c)
		// Start Run before Initialize to avoid the response-read deadlock.
		go func() {
			if err := c.Run(context.Background()); err != nil && !c.IsClosing() {
				ch <- llamington.DisconnectedMsg{Err: err}
			}
		}()
		if err := c.Initialize(ctx); err != nil {
			c.Close()
			return nil, fmt.Errorf("failed to initialize: %w", err)
		}
		client, handlers, teaChan, ownsClient = c, h, ch, true
	} else {
		// Default shared client.
		c, h, err := r.ensureDefaultClient()
		if err != nil {
			return nil, err
		}
		client, handlers, teaChan, ownsClient = c, h, r.defaultClient.teaChan, false
	}
	_ = handlers // handlers are registered on the client already; retained to avoid GC of per-session instance.

	// Forward RAG config from defaults.
	ragCfg := r.defaultCfg.RAG.ToSession()

	maxTurns := req.MaxTurns
	if maxTurns <= 0 {
		maxTurns = r.defaultCfg.MaxTurns
	}
	if maxTurns <= 0 {
		maxTurns = 10
	}

	cwd := req.CWD
	if cwd == "" {
		// A subagent with no explicit cwd should land in the user's home dir,
		// not the (literal, unexpanded) transcriptDir default — which would
		// root the child's memory store under a bogus "~/" directory. The
		// parent's CWD is preferred and supplied by the subagent tool; this
		// is the last-resort fallback for other callers.
		if home, err := os.UserHomeDir(); err == nil {
			cwd = home
		} else {
			cwd = filepath.Clean(".")
		}
	}

	bashPrefixes := req.AllowedBashPrefixes
	if bashPrefixes == nil {
		bashPrefixes = r.defaultCfg.AllowedBashPrefixes
	}
	autoMode := req.AutoMode
	if autoMode == nil {
		autoMode = r.defaultCfg.AutoMode.ToSessionConfig()
	}
	visionProxy := req.VisionProxy
	if visionProxy == nil {
		visionProxy = r.defaultCfg.VisionProxy.ToSessionConfig()
	}

	// MCP servers: caller-supplied (non-nil, possibly empty) wins; nil means
	// "not specified" so the config default applies. An explicit empty array
	// suppresses the config servers for this session. The caller's servers
	// replace — never merge with — the config's, keeping the semantics simple
	// and predictable for a host that wants to pin a session's tool surface.
	mcpServers := req.MCPServers
	if mcpServers == nil {
		mcpServers = r.defaultCfg.MCPServers
	}

	acpID, err := client.CreateSession(ctx, &acp.NewSessionRequest{
		CWD:                 cwd,
		MCPServers:          mcpServers,
		HiddenTools:         r.defaultCfg.HiddenTools,
		AllowedTools:        req.AllowedTools,
		MaxTurns:            maxTurns,
		RAG:                 ragCfg,
		AllowedBashPrefixes: bashPrefixes,
		AutoMode:            autoMode,
		VisionProxy:         visionProxy,
		SubagentDepth:       req.SubagentDepth,
		ExtraToolsTag:       req.ExtraToolsTag,
		Skills:              req.Skills,
	})
	if err != nil {
		if ownsClient {
			client.Close()
		}
		return nil, fmt.Errorf("failed to create session: %w", err)
	}

	pumpCtx, pumpCancel := context.WithCancel(context.Background())
	ms := &managedSession{
		id:         id,
		acpID:      acpID,
		client:     client,
		teaChan:    teaChan,
		recorder:   NewSessionRecorder(id),
		pumpCtx:    pumpCtx,
		pumpCancel: pumpCancel,
		ownsClient: ownsClient,
		handlers:   handlers,
	}
	// The recorder echoes the MCP-managed session id back to the host: the id
	// the host passed to create_session (ms.id), not the internal ACP id, so
	// get_session_state/get_session_output responses are stamped with the id the
	// host expects. The internal ACP id (acpID) is an implementation detail of the
	// in-process engine and is never seen by the MCP host.
	ms.recorder.sessionID = id

	// Per-session-model sessions have their own channel and pump. The default
	// client shares one channel; its pump is started by the server and demuxes
	// by matching updates to sessions — but since SessionUpdateMsg does not
	// carry a session id, the default-client pump routes ALL updates to the
	// single active prompt's recorder (see pumpDefault below). To keep things
	// simple and correct for the common single-session case, we always start a
	// pump that consumes teaChan; for the default client, concurrent sessions
	// share one channel, so we serialize on a single active recorder via
	// defaultActiveMu.
	if ownsClient {
		go ms.pump()
	}

	r.mu.Lock()
	r.sessions[id] = ms
	r.mu.Unlock()

	return ms, nil
}

// defaultActiveMu serializes prompt/recording for sessions sharing the default
// client's single teaChan. Only one such session may have an active prompt at a
// time; its recorder receives all default-client notifications during that
// window. Per-session-model sessions are unaffected (each has its own channel).
var defaultActiveMu sync.Mutex

// Get retrieves a managed session by id.
func (r *SessionRegistry) Get(id string) (*managedSession, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ms, ok := r.sessions[id]
	return ms, ok
}

// Prompt runs a prompt against the session and returns a structured result. It
// blocks until the agent turn completes. While the prompt runs, the session's
// pump records notifications into the recorder. Permissions are auto-granted.
func (ms *managedSession) Prompt(ctx context.Context, text string) PromptResult {
	ms.promptMu.Lock()
	defer ms.promptMu.Unlock()

	ms.recorder.SetActive(true)
	defer ms.recorder.SetActive(false)

	// For sessions sharing the default client, hold the shared-channel lock so
	// notifications during this prompt route to this recorder.
	if !ms.ownsClient {
		defaultActiveMu.Lock()
		defer defaultActiveMu.Unlock()
		// Start a transient pump for the default client's channel scoped to this
		// prompt; it stops when the prompt completes.
		done := make(chan struct{})
		go ms.pumpUntil(done)
		defer close(done)
	}

	type promptOutcome struct {
		stopReason string
		err        error
	}
	resCh := make(chan promptOutcome, 1)
	go func() {
		sr, err := ms.client.Prompt(ctx, ms.acpID, text, nil)
		resCh <- promptOutcome{stopReason: sr, err: err}
	}()

	// Wait for the prompt to finish. The pump records concurrently.
	outcome := <-resCh

	// Drain any notifications that arrived before the response.
	ms.drainTeaChan()

	ms.recorder.SetStopReason(outcome.stopReason)

	snap := ms.recorder.Snapshot(true)
	pr := PromptResult{
		StopReason:   snap.StopReason,
		AssistantText: snap.AssistantText,
		ToolCalls:    snap.ToolCalls,
		FileEdits:    snap.FileEdits,
		Summary:      snap.Summary,
	}
	if outcome.err != nil {
		pr.Error = outcome.err.Error()
	}
	if snap.Error != "" {
		pr.Error = snap.Error
	}
	return pr
}

// drainTeaChan non-blockingly processes any notifications still queued. It is
// only meaningful for per-session channels; for the default client the
// pumpUntil goroutine handles draining while the prompt runs.
func (ms *managedSession) drainTeaChan() {
	for {
		select {
		case msg := <-ms.teaChan:
			ms.processMsg(msg)
		default:
			return
		}
	}
}

// Cancel aborts the current prompt, if any.
func (ms *managedSession) Cancel(ctx context.Context) error {
	return ms.client.Cancel(ctx, ms.acpID)
}

// Close tears down the session: cancels the pump, closes an owned client, and
// removes the session from the registry.
func (r *SessionRegistry) Close(id string) error {
	r.mu.Lock()
	ms, ok := r.sessions[id]
	if ok {
		delete(r.sessions, id)
	}
	r.mu.Unlock()
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}
	ms.pumpCancel()
	if ms.ownsClient {
		return ms.client.Close()
	}
	return nil
}

// CloseAll closes every managed session.
func (r *SessionRegistry) CloseAll() {
	r.mu.Lock()
	ids := make([]string, 0, len(r.sessions))
	for id := range r.sessions {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, id := range ids {
		_ = r.Close(id)
	}
}

// --- pump goroutines ---

// pump runs for the lifetime of a per-session-model session, demuxing that
// session's private teaChan into the recorder.
func (ms *managedSession) pump() {
	for {
		select {
		case <-ms.pumpCtx.Done():
			return
		case msg := <-ms.teaChan:
			ms.processMsg(msg)
		}
	}
}

// pumpUntil drains the (shared default) teaChan into the recorder until done
// is closed. Used to scope notification recording to a single active prompt on
// the default client.
func (ms *managedSession) pumpUntil(done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case msg := <-ms.teaChan:
			ms.processMsg(msg)
		case <-time.After(50 * time.Millisecond):
			// Idle spin while the prompt runs; the prompt goroutine will close
			// done and we exit. Keeps this from blocking forever on an empty
			// channel after the prompt completes.
			select {
			case <-done:
				return
			default:
			}
		}
	}
}

// processMsg handles one tea.Msg, recording updates and auto-granting
// permissions.
func (ms *managedSession) processMsg(msg tea.Msg) {
	switch m := msg.(type) {
	case llamington.SessionUpdateMsg:
		ms.recorder.RecordUpdate(m.Update)
		if ev, ok := progressEventFromUpdate(m.Update); ok {
			ms.emitProgress(ev)
		}
	case llamington.PermissionRequestMsg:
		// auto mode: grant once
		_ = ms.client.RespondToRequest(m.RequestID, &acp.RequestPermissionResponse{
			Outcome: acp.PermissionOutcome{
				Type:     "selected",
				OptionID: acp.PermissionAllowOnce,
			},
		})
	case llamington.AskUserQuestionMsg:
		// No interactive user; cancel the question.
		_ = ms.client.RespondToRequest(m.RequestID, &acp.AskUserQuestionResponse{Cancelled: true})
	case llamington.DisconnectedMsg:
		ms.recorder.SetError(m.Err)
	}
}