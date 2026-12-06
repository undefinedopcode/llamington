package llamington

import (
	"context"
	"io"
	"log/slog"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/core"
	"github.com/undefinedopcode/ollama-acp/internal/cron"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

// InProcessOption configures an in-process client built by NewInProcessClient.
type InProcessOption func(*core.Engine)

// WithSubagentRunner injects a subagent runner into the in-process engine so
// the bridge's built-in `subagent` tool is enabled. Pass nil (or omit the
// option) to leave the subagent tool disabled. The engine does not own the
// runner; the caller is responsible for its lifecycle.
func WithSubagentRunner(r bridge.SubagentRunner) InProcessOption {
	return func(e *core.Engine) { e.SetSubagentRunner(r) }
}

// WithArtifactStore injects a shared artifact store into the in-process engine
// so the bridge's built-in artifact.* tools are enabled. Pass nil (or omit the
// option) to leave the artifact tools disabled. The engine does not own the
// store; the caller is responsible for its lifecycle (the same instance should
// back the web UI's /artifact/<uuid> route when running in webui mode).
func WithArtifactStore(s bridge.ArtifactStore) InProcessOption {
	return func(e *core.Engine) { e.SetArtifactStore(s) }
}

// WithCronScheduler injects a shared cron/scheduled-prompt store into the
// in-process engine so the bridge's built-in cron.* tools are enabled. Pass nil
// (or omit the option) to leave the cron tools disabled. The engine does not
// own the scheduler; the caller is responsible for its lifecycle (including
// starting/stopping its ticker and wiring its fire callback to the engine's
// EnqueueCronPrompt).
func WithCronScheduler(s bridge.CronScheduler) InProcessOption {
	return func(e *core.Engine) { e.SetCronScheduler(s) }
}

// WithWorkflowStore injects a shared workflow engine into the in-process engine
// so the bridge's built-in workflow.* tools are enabled. Pass nil (or omit the
// option) to leave the workflow tools disabled. The engine does not own the
// store; the caller is responsible for its lifecycle. Step execution inside
// the workflow engine reuses the subagent runner, so WithSubagentRunner should
// also be applied when prompt-action states are desired.
func WithWorkflowStore(s bridge.WorkflowStore) InProcessOption {
	return func(e *core.Engine) { e.SetWorkflowStore(s) }
}

// WithWorkflowRescheduler wires a workflow engine's reschedule seam to this
// process's cron store, so a workflow whose Reschedules rules match at
// completion schedules its own future run via a one-shot cron entry. It must be
// applied alongside WithWorkflowStore and WithCronScheduler/WithCronManager
// (both stores are required; if either is absent the rescheduler is a no-op).
// Pass nil (or omit) to leave workflow self-rescheduling disabled.
func WithWorkflowRescheduler(we *workflows.Engine) InProcessOption {
	return func(e *core.Engine) {
		if we == nil {
			return
		}
		we.SetRescheduler(e.WorkflowRescheduler())
	}
}

// WithBrowserStore injects a shared browser-control manager into the
// in-process engine so the bridge's built-in browser.* tools are enabled
// (driving a dedicated Chrome instance over CDP). Pass nil (or omit the
// option) to leave the browser tools disabled. The engine does not own the
// store; the caller is responsible for its lifecycle (call Close to kill
// Chrome and remove the ephemeral profile dir).
func WithBrowserStore(s bridge.BrowserStore) InProcessOption {
	return func(e *core.Engine) { e.SetBrowserStore(s) }
}

// WithExtraToolProvider injects a lookup function for in-process extra tools
// (e.g. the workflow engine's submit_result validator) that the subagent runner
// registers under a tag. The bridge's SetupSession calls it to append extra
// tools after the allowlist filter. Pass nil (or omit) to disable extra-tool
// injection. The provider is typically mcpserver.LookupExtraTools.
func WithExtraToolProvider(p bridge.ExtraToolProvider) InProcessOption {
	return func(e *core.Engine) { e.SetExtraToolProvider(p) }
}

// WithCronManager injects a cron/scheduled-prompt manager into the in-process
// engine, wires its fire callback to the engine's EnqueueCronPrompt (so a
// fired schedule runs as a full agent turn in its owning session), and starts
// the manager's ticker. This is the one-stop option for the in-process path
// (TUI + one-shot). Pass nil (or omit) to leave the cron tools disabled.
//
// The fire callback captures the engine; EnqueueCronPrompt checks that the
// bridge is bound, so applying this option before Bind is safe (the ticker
// only fires asynchronously, well after Bind). The caller owns the manager's
// lifecycle via Close; the option starts the ticker with a background context
// derived from the engine's session lifetime.
func WithCronManager(m *cron.Manager) InProcessOption {
	return func(e *core.Engine) {
		if m == nil || !m.Enabled() {
			return
		}
		e.SetCronScheduler(m)
		m.SetFireFunc(func(sessionID, prompt, policy string) {
			// A cron fire is best-effort: if the session is gone or the engine
			// isn't bound yet, log and drop. The manager already logged the fire.
			decision, err := e.EnqueueCronPrompt(context.Background(), sessionID, prompt, policy)
			if err != nil {
				slog.Warn("cron fire delivery failed", "session", sessionID, "error", err)
				return
			}
			slog.Info("cron fire delivered", "session", sessionID, "decision", decision)
		})
		m.Start(context.Background())
	}
}

// NewInProcessClient constructs a Client backed by an in-process core.Engine.
// It follows the ARCH-1 in-process seam recipe: two io.Pipe pairs connect a
// server-side transport.Handler (onto which the engine binds its ACP methods)
// to the client's existing JSON-RPC logic, all in one process. No separate
// server binary is spawned and the API key never leaves this address space.
//
// The returned Client owns the engine; Close stops both dispatch loops and
// releases the engine. opts may inject a subagent runner (WithSubagentRunner)
// to enable the built-in subagent tool.
func NewInProcessClient(cfg *config.Config, teaChan chan tea.Msg, opts ...InProcessOption) (*Client, error) {
	engine, err := core.New(cfg)
	if err != nil {
		return nil, err
	}
	for _, opt := range opts {
		opt(engine)
	}

	// c2s: client -> server, s2c: server -> client.
	c2sReader, c2sWriter := io.Pipe()
	s2cReader, s2cWriter := io.Pipe()

	// Server side: bind the engine onto a handler over the pipe pair and run its
	// dispatch loop. The handler is transport-agnostic — here it reads the
	// client's writes and writes back to the client's reader.
	srvT := transport.NewStdioTransport(c2sReader, s2cWriter)
	srvH := transport.NewHandler(srvT, engine.Logger())
	engine.Bind(srvH)

	ctx, cancel := context.WithCancel(context.Background())
	go srvH.Run(ctx)

	// closeFn stops both loops and releases the engine. Closing the write ends of
	// both pipes makes each side's blocked Read observe EOF and return, so no
	// goroutine leaks; cancel covers the (rare) case where a loop is between
	// reads.
	closeFn := func() error {
		cancel()
		c2sWriter.Close() // server Run sees EOF
		s2cWriter.Close() // client Run sees EOF
		return engine.Close()
	}

	// Client side reuses the existing Client JSON-RPC logic over the raw pipe
	// reader/writer, preserving its notification-ordering guarantees.
	return newClient(s2cReader, c2sWriter, closeFn, teaChan), nil
}
