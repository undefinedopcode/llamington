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

	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/memory"
	"github.com/undefinedopcode/ollama-acp/internal/rag"
	"github.com/undefinedopcode/ollama-acp/internal/session"
	"github.com/undefinedopcode/ollama-acp/internal/transcript"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
)

const (
	agentName    = "ollama-acp"
	agentVersion = "0.1.1"
)

// Engine is the transport-agnostic application core. Construct it with New,
// bind it onto a transport.Handler with Bind (or use the Serve convenience for
// the stdio case), and Close it when done.
type Engine struct {
	cfg        *config.Config
	logger     *transcript.Logger
	sessionMgr *session.Manager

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
	return &Engine{
		cfg:        cfg,
		logger:     logger,
		sessionMgr: session.NewManager(),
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

// Bind constructs the bridge over the given handler and registers all ACP
// method handlers onto it. The handler may be backed by ANY transport — the
// process stdio or an in-memory io.Pipe pair — which is the seam ARCH-2 uses
// for in-process mode. Bind does not start the dispatch loop; call
// handler.Run(ctx) (directly or via Serve) for that.
func (e *Engine) Bind(handler *transport.Handler) {
	brg := bridge.NewBridge(handler, bridge.BridgeConfig{
		Model:             e.cfg.Model,
		ProviderURL:       e.cfg.ProviderURL,
		APIKey:            e.cfg.APIKey,
		ContextSize:       e.cfg.ContextSize,
		ModelContextSizes: e.cfg.ModelContextSizes,
	})

	// Configure RAG if enabled.
	if e.cfg.RAG != nil {
		brg.SetRAGConfig(&rag.Config{
			Enabled:        e.cfg.RAG.Enabled,
			EmbeddingModel: e.cfg.RAG.EmbeddingModel,
			EmbeddingURL:   e.cfg.RAG.EmbeddingURL,
			MaxFragments:   e.cfg.RAG.MaxFragments,
			MinSimilarity:  e.cfg.RAG.MinSimilarity,
			ChunkSize:      e.cfg.RAG.ChunkSize,
		})
	}

	// Configure persistent memory if present.
	if e.cfg.Memory != nil {
		brg.SetMemoryConfig(&memory.Config{
			Enabled:          e.cfg.Memory.Enabled,
			EmbeddingModel:   e.cfg.Memory.EmbeddingModel,
			EmbeddingURL:     e.cfg.Memory.EmbeddingURL,
			AutoRecall:       e.cfg.Memory.AutoRecall,
			MaxResults:       e.cfg.Memory.MaxResults,
			MinSimilarity:    e.cfg.Memory.MinSimilarity,
			HalfLifeDays:     e.cfg.Memory.HalfLifeDays,
			TaskHalfLifeDays: e.cfg.Memory.TaskHalfLifeDays,
			DedupSimilarity:  e.cfg.Memory.DedupSimilarity,
			MaxEntries:       e.cfg.Memory.MaxEntries,
		})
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
