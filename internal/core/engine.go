// Package core is the transport-agnostic application layer for ollama-acp.
//
// It wires configuration, the session manager, the client-capability bridge,
// the transcript logger, and the ACP method handlers (including the slash
// command interpreter) into a single Engine. The Engine binds its method
// handlers onto a transport.Handler and drives all client callbacks
// (session/update notifications, permission requests, fs/terminal/task calls)
// through that same handler.
//
// The critical design property — the seam that ARCH-2 (in-process mode) relies
// on — is that the Engine never touches os.Stdin/os.Stdout. It is bound to a
// transport.Handler, which in turn wraps any io.Reader/io.Writer pair. The
// stdio entrypoint (cmd/ollama-acp) hands it a StdioTransport over the process
// stdio; an in-process host (llamington) can instead hand it a StdioTransport
// over an io.Pipe pair and speak JSON-RPC to it in-memory, with zero changes to
// this package.
package core

import (
	"context"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/notify"
	"github.com/undefinedopcode/ollama-acp/internal/rexterm"
	"github.com/undefinedopcode/ollama-acp/internal/session"
	"github.com/undefinedopcode/ollama-acp/internal/transcript"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
	"github.com/undefinedopcode/ollama-acp/internal/version"
)

const agentName = "Llamington"

var agentVersion = version.Version

// Engine is the transport-agnostic application core. Construct it with New,
// bind it onto a transport.Handler with Bind (or use the Serve convenience for
// the stdio case), and Close it when done.
type Engine struct {
	cfg        *config.Config
	logger     *transcript.Logger
	sessionMgr *session.Manager
	notifier   *notify.Notifier

	// subagentRunner, when set before Bind, is injected into the bridge so the
	// built-in `subagent` tool can spawn in-process child sessions. It is a
	// bridge.SubagentRunner (interface) so core never imports the concrete
	// mcpserver adapter — which would form a cycle (mcpserver → llamington →
	// core). The composition root (cmd/llamington, cmd/ollama-acp) constructs
	// the adapter and calls SetSubagentRunner before Bind/Serve.
	subagentRunner bridge.SubagentRunner

	// artifactStore, when set before Bind, is injected into the bridge so the
	// built-in artifact.* tools can create/read/list/update/delete self-
	// contained HTML documents served at /artifact/<uuid> by the web UI. It is
	// a bridge.ArtifactStore (interface) so core never imports the concrete
	// *artifacts.Manager — mirroring the subagentRunner seam. The composition
	// root constructs the shared manager and calls SetArtifactStore before
	// Bind/Serve. A single shared instance is meant to back both the HTTP
	// server and every engine so artifacts are visible process-wide.
	artifactStore bridge.ArtifactStore

	// cronScheduler, when set before Bind, is injected into the bridge so the
	// built-in cron.* tools can schedule one-off or recurring prompts that fire
	// as full agent turns. It is a bridge.CronScheduler (interface) so core
	// never imports the concrete *cron.Manager — mirroring the artifactStore
	// seam. The composition root constructs the shared manager, wires its fire
	// callback to this engine's EnqueueCronPrompt (which closes over the
	// session manager), and calls SetCronScheduler before Bind/Serve.
	cronScheduler bridge.CronScheduler

	// workflowStore, when set before Bind, is injected into the bridge so the
	// built-in workflow.* tools can start and manage stateful, resumable agent
	// workflows. It is a bridge.WorkflowStore (interface) so core never imports
	// the concrete *workflows.Engine — mirroring the artifactStore/cronScheduler
	// seam. The composition root constructs the shared engine and calls
	// SetWorkflowStore before Bind/Serve.
	workflowStore bridge.WorkflowStore

	// browserStore, when set before Bind, is injected into the bridge so the
	// built-in browser.* tools can drive a dedicated, plugin-owned Chrome
	// instance over CDP. It is a bridge.BrowserStore (interface) so core never
	// imports the concrete *browser.Manager — mirroring the other seams. The
	// composition root constructs the shared manager and calls SetBrowserStore
	// before Bind/Serve. The engine does not own the store; the caller is
	// responsible for its lifecycle (calling Close to kill the Chrome process).
	browserStore bridge.BrowserStore

	// extraToolProvider, when set before Bind, is injected into the bridge so
	// SetupSession can look up in-process tool closures registered by the
	// subagent runner (e.g. the workflow engine's submit_result validator) and
	// append them after the allowlist filter. It is a bridge.ExtraToolProvider
	// (func type) so core never imports mcpserver — mirroring the other seams.
	// The composition root constructs the provider (a thin wrapper around
	// mcpserver.LookupExtraTools) and calls SetExtraToolProvider before Bind.
	extraToolProvider bridge.ExtraToolProvider

	// bridge is created lazily in Bind because it needs the transport.Handler
	// for the client-callback direction. Only one Bind per Engine is expected.
	bridge *bridge.Bridge
}

// New creates an Engine from the (already-resolved) configuration. Flag/env
// precedence is the caller's responsibility: cfg is used as-is. New creates the
// transcript logger up front so it can be shared with the JSON-RPC handler.
func New(cfg *config.Config) (*Engine, error) {
	logger, err := transcript.NewLogger(cfg.TranscriptDir)
	if err != nil {
		return nil, err
	}
	var n *notify.Notifier
	// Under a front end that reports OSC 7501 status (llamington in Rex), the
	// terminal does the notifying; a desktop notification would be a second
	// one for the same event, and on a headless Rex server it has nowhere to
	// go anyway.
	if cfg.Notifications != nil && !rexterm.StatusReported() {
		n = notify.New(cfg.Notifications.ToNotify())
	}
	return &Engine{
		cfg:        cfg,
		logger:     logger,
		sessionMgr: session.NewManager(),
		notifier:   n,
	}, nil
}

// Logger returns the transcript logger. The stdio entrypoint passes this to
// transport.NewHandler so incoming/outgoing JSON-RPC messages are logged; an
// in-process host may reuse it or pass nil to its own handler.
func (e *Engine) Logger() *transcript.Logger { return e.logger }

// Bridge returns the client-capability bridge. Only valid after Bind.
func (e *Engine) Bridge() *bridge.Bridge { return e.bridge }

// SessionManager returns the session manager.
func (e *Engine) SessionManager() *session.Manager { return e.sessionMgr }

// Notifier returns the desktop notifier. May be nil when notifications are
// disabled; the bridge treats a nil notifier as a no-op.
func (e *Engine) Notifier() *notify.Notifier { return e.notifier }

// SetSubagentRunner injects the in-process subagent runner into the engine so
// the bridge's built-in subagent tool can spawn child sessions. It must be
// called before Bind/Serve. Pass nil to disable the subagent tool. The engine
// does not own the runner; the caller is responsible for its lifecycle.
func (e *Engine) SetSubagentRunner(r bridge.SubagentRunner) { e.subagentRunner = r }

// SetArtifactStore injects the shared artifact store so the bridge's built-in
// artifact.* tools can publish and manage self-contained HTML documents. It
// must be called before Bind/Serve. Pass nil to disable the artifact tools.
// The engine does not own the store; the caller is responsible for its
// lifecycle (the same instance should be shared with the web UI's HTTP route).
func (e *Engine) SetArtifactStore(s bridge.ArtifactStore) { e.artifactStore = s }

// SetCronScheduler injects the shared cron/scheduled-prompt store so the
// bridge's built-in cron.* tools can schedule and manage prompts. It must be
// called before Bind/Serve. Pass nil to disable the cron tools. The engine
// does not own the scheduler; the caller is responsible for its lifecycle
// (including starting/stopping its ticker and wiring its fire callback, which
// should call this engine's EnqueueCronPrompt).
func (e *Engine) SetCronScheduler(s bridge.CronScheduler) { e.cronScheduler = s }

// CronScheduler returns the injected cron/scheduled-prompt store, or nil if
// none was set. The server uses it to back the /cron slash command.
func (e *Engine) CronScheduler() bridge.CronScheduler { return e.cronScheduler }

// SetWorkflowStore injects the shared workflow engine so the bridge's built-in
// workflow.* tools can start and manage stateful, resumable agent workflows.
// It must be called before Bind/Serve. Pass nil to disable the workflow tools.
// The engine does not own the store; the caller is responsible for its
// lifecycle. Step execution inside the workflow engine reuses the subagent
// runner, so SetSubagentRunner should also be called when prompt-action states
// are desired.
func (e *Engine) SetWorkflowStore(s bridge.WorkflowStore) { e.workflowStore = s }

// SetBrowserStore injects the shared browser-control manager so the bridge's
// built-in browser.* tools can drive a dedicated Chrome instance over CDP. It
// must be called before Bind/Serve. Pass nil to disable the browser tools (no
// Chrome process is launched). The engine does not own the store; the caller
// is responsible for its lifecycle (call Close to kill Chrome and remove the
// ephemeral profile dir).
func (e *Engine) SetBrowserStore(s bridge.BrowserStore) { e.browserStore = s }

// SetExtraToolProvider injects a lookup function for in-process extra tools
// registered by the subagent runner. The bridge calls it during SetupSession
// to append workflow-injected tools (e.g. submit_result) after the allowlist
// filter. Call before Bind/Serve.
func (e *Engine) SetExtraToolProvider(p bridge.ExtraToolProvider) { e.extraToolProvider = p }

// Bind constructs the bridge over the given handler and registers all ACP
// method handlers onto it. The handler may be backed by ANY transport — the
// process stdio or an in-memory io.Pipe pair — which is the seam ARCH-2 uses
// for in-process mode. Bind does not start the dispatch loop; call
// handler.Run(ctx) (directly or via Serve) for that.
func (e *Engine) Bind(handler *transport.Handler) {
	cfg := bridge.BridgeConfig{
		Model:             e.cfg.Model,
		ProviderURL:       e.cfg.ProviderURL,
		APIKey:            e.cfg.APIKey,
		ContextSize:       e.cfg.ContextSize,
		ModelContextSizes: e.cfg.ModelContextSizes,
		OllamaKeepAlive:   e.cfg.OllamaKeepAlive,
		ShowAllTools:      e.cfg.ShowAllTools,
		Models:            e.cfg.Models,
		Notifier:          e.notifier,
		MaxSubagentDepth:  e.cfg.MaxSubagentDepth,
		SubagentRunner:    e.subagentRunner,
		ArtifactStore:     e.artifactStore,
		CronScheduler:     e.cronScheduler,
		WorkflowStore:     e.workflowStore,
		BrowserStore:      e.browserStore,
		ExtraToolProvider: e.extraToolProvider,
		// EnqueueFunc lets the bridge build a per-session workflows.Notifier
		// that delivers workflow completion/failure/cancel messages back to
		// the parent session as a full agent turn, reusing the cron-enqueue
		// path (which closes over the session manager). Nil when the engine
		// has no session manager (never); the bridge treats nil as
		// "notifications disabled".
		EnqueueFunc: e.EnqueueCronPrompt,
	}
	brg := bridge.NewBridge(handler, cfg)

	// IdleTurnHandlerBuilder lets the bridge ask core to install the
	// agent.IdleTurnHandler that surfaces unsolicited claude turns (completed
	// background tasks re-invoking the CLI) to the client — same streaming/
	// permission plumbing as user turns. Called from SetupSession/SwitchModel
	// when the provider is a Claude Code provider. Set post-construction since
	// the closure needs brg itself.
	brg.SetIdleTurnHandlerBuilder(func(sess *session.Session) {
		srv := &server{engine: e, bridge: brg}
		srv.wireIdleTurnHandler(sess)
	})

	// Configure RAG if enabled.
	if e.cfg.RAG != nil {
		ragCfg := e.cfg.RAG.ToRAG()
		brg.SetRAGConfig(&ragCfg)
	}

	// Configure persistent memory if present.
	if e.cfg.Memory != nil {
		memCfg := e.cfg.Memory.ToMemory()
		brg.SetMemoryConfig(&memCfg)
	}

	// Configure the Claude Code CLI provider if present. Applied when the
	// active model is a "claude:" / "claude-code:" spec.
	if e.cfg.ClaudeCode != nil {
		opts := agent.ClaudeCodeOptions{
			PartialMessages:   e.cfg.ClaudeCode.PartialMessages,
			ExposeACPTools:    e.cfg.ClaudeCode.ExposeACPTools,
			ExposeToolSurface: e.cfg.ClaudeCode.ExposeToolSurface,
			CcpermBinary:      e.cfg.ClaudeCode.CcpermBinary,
			ACPToolsBinary:    e.cfg.ClaudeCode.ACPToolsBinary,
			Binary:            e.cfg.ClaudeCode.Binary,
		}
		brg.SetClaudeCodeConfig(&opts)
	}

	e.bridge = brg

	srv := &server{engine: e, bridge: brg}
	srv.register(handler)
}

// Serve binds the Engine onto a fresh handler over t (logging through the
// Engine's transcript logger) and runs the JSON-RPC dispatch loop until ctx is
// cancelled or the transport reports EOF. This is the convenience path for the
// stdio entrypoint; in-process hosts construct their own handler and call Bind
// directly.
func (e *Engine) Serve(ctx context.Context, t *transport.StdioTransport) error {
	handler := transport.NewHandler(t, e.logger)
	e.Bind(handler)
	return handler.Run(ctx)
}

// Close releases Engine resources: it closes all sessions and the transcript
// logger. Safe to call once after New even if Bind/Serve were never called.
func (e *Engine) Close() error {
	e.sessionMgr.CloseAll()
	return e.logger.Close()
}
