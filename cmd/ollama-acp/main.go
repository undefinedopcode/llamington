// ollama-acp exposes Ollama via the Agent Client Protocol (ACP).
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/undefinedopcode/ollama-acp/internal/artifacts"
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/browser"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/core"
	"github.com/undefinedopcode/ollama-acp/internal/cron"
	"github.com/undefinedopcode/ollama-acp/internal/mcpserver"
	"github.com/undefinedopcode/ollama-acp/internal/rexterm"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

func main() {
	// Keep the Rex resume token (OSC7577_TOKEN) away from every command the
	// agent runs: whoever holds it can register a command the terminal later
	// runs with the user's rights. See rexterm.TakeResumeToken.
	rexterm.TakeResumeToken()

	// Set up debug logging to file
	logFile, err := os.OpenFile("/tmp/ollama-acp-debug.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err == nil {
		slog.SetDefault(slog.New(slog.NewTextHandler(logFile, &slog.HandlerOptions{Level: slog.LevelDebug})))
		defer logFile.Close()
		slog.Info("ollama-acp starting")
	}

	// Parse flags
	configPath := flag.String("config", config.DefaultConfigPath(), "Configuration file path")
	model := flag.String("model", "", "Model override (e.g., ollama:llama3.1 or openai:model-name)")
	providerURL := flag.String("provider-url", "", "Provider API URL (for OpenAI-compatible endpoints like LM Studio)")
	apiKey := flag.String("api-key", "", "API key for authenticated providers (Mistral, OpenAI)")
	contextSize := flag.Int("context-size", 0, "Context window size in tokens (0 = auto-detect)")
	flag.Parse()

	// Load .env file for API keys and other environment variables
	if err := config.LoadEnvFile("~/.ollama-acp/.env"); err != nil {
		slog.Warn("failed to load .env file", "error", err)
	}

	// Load configuration
	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	// Apply overrides
	if *model != "" {
		cfg.Model = *model
		// Re-resolve API key if model was overridden and no explicit API key was provided
		if *apiKey == "" && cfg.APIKey == "" {
			cfg.APIKey = config.ResolveAPIKey(cfg.Model, "")
		}
	}
	if *providerURL != "" {
		cfg.ProviderURL = *providerURL
	}
	if *apiKey != "" {
		cfg.APIKey = *apiKey
	}
	if *contextSize > 0 {
		cfg.ContextSize = *contextSize
	}

	// Apply project-level overrides (default model, theme) from
	// .llamington/config.json in the current working directory, if present.
	if cwd, err := os.Getwd(); err == nil {
		if err := cfg.ApplyProjectOverrides(cwd); err != nil {
			slog.Error("failed to apply project config", "error", err)
		}
	}

	// Create the engine (config, session manager, transcript logger, bridge,
	// and ACP method handlers). The engine is transport-agnostic; here we bind
	// it to the process stdio.
	engine, err := core.New(cfg)
	if err != nil {
		slog.Error("failed to create engine", "error", err)
		os.Exit(1)
	}
	defer engine.Close()

	// Enable the built-in browser.* tools by building a shared browser-control
	// manager when the browser subsystem is enabled, BEFORE the registry below so
	// it can be injected into subagent/workflow-step child sessions too. The
	// manager launches a dedicated, headless Chrome instance LAZILY on the first
	// browser_* tool invocation (via EnsureOpen), not here at startup — so merely
	// registering the tools never spawns a process or grabs the display. Close
	// (deferred below) kills Chrome (if it was ever launched) and removes the
	// ephemeral profile dir.
	var browserMgr *browser.Manager
	if cfg.Browser != nil && cfg.Browser.Enabled {
		browserMgr = browser.NewManager(cfg.Browser.ToBrowser())
	}
	if browserMgr != nil {
		defer browserMgr.Close()
	}

	// Enable the built-in subagent tool by injecting an in-process runner,
	// unless the config disables it (MaxSubagentDepth == 0). The runner wraps a
	// SessionRegistry over the same config; self-injection lets subagents nest
	// up to the configured depth. The shared browser manager is injected so
	// subagent/workflow-step child sessions also get the browser.* tools.
	var runner bridge.SubagentRunner
	if cfg.MaxSubagentDepth > 0 {
		registry := mcpserver.NewSessionRegistry(cfg)
		runner = mcpserver.NewSubagentRunner(registry)
		registry.SetSubagentRunner(runner)
		if browserMgr != nil {
			registry.SetBrowserStore(browserMgr)
		}
		engine.SetSubagentRunner(runner)
	}
	// Wire the extra-tool provider so workflow step sessions can look up
	// submit_result and other injected tools registered under a tag.
	engine.SetExtraToolProvider(mcpserver.LookupExtraTools)

	// Enable the built-in artifact tools by injecting a shared artifact store,
	// unless the config disables it. The stdio path has no HTTP server, so
	// artifact_create returns a file path + relative URL; an external host can
	// serve the files if desired. Open against the current working directory
	// for project-local scoping.
	if cfg.Artifacts != nil && cfg.Artifacts.Enabled {
		store := artifacts.NewManager(cfg.Artifacts.ToArtifacts())
		cwd, err := os.Getwd()
		if err != nil {
			cwd = ""
		}
		if err := store.Open(context.Background(), cwd); err != nil {
			slog.Warn("artifacts store open failed", "error", err)
		} else {
			engine.SetArtifactStore(store)
		}
	}

	// Enable the built-in cron.* tools by injecting a shared cron manager,
	// unless the config disables it. The fire callback is wired to the
	// engine's EnqueueCronPrompt so a fired schedule runs as a full agent turn
	// in its owning session (session-scoped). The ticker is started (below)
	// with the run context so it stops on shutdown.
	var cronMgr *cron.Manager
	if cfg.Cron != nil && cfg.Cron.Enabled {
		cronMgr = cron.NewManager(cfg.Cron.ToCron())
		cwd, err := os.Getwd()
		if err != nil {
			cwd = ""
		}
		if err := cronMgr.Open(context.Background(), cwd); err != nil {
			slog.Warn("cron manager open failed", "error", err)
			cronMgr = nil
		} else {
			engine.SetCronScheduler(cronMgr)
			cronMgr.SetFireFunc(func(sessionID, prompt, policy string) {
				decision, err := engine.EnqueueCronPrompt(context.Background(), sessionID, prompt, policy)
				if err != nil {
					slog.Warn("cron fire delivery failed", "session", sessionID, "error", err)
					return
				}
				slog.Info("cron fire delivered", "session", sessionID, "decision", decision)
			})
		}
	}
	if cronMgr != nil {
		defer cronMgr.Close()
	}

	// Enable the built-in workflow.* tools by injecting a shared workflow
	// engine, unless the config disables it. Step execution reuses the
	// subagent runner (constructed above), so workflow prompt-action states
	// run as in-process child sessions. When the subagent runner is nil
	// (MaxSubagentDepth == 0), the workflow tools are still registered but
	// prompt-action states fail at run time; noop/router workflows work.
	if cfg.Workflows != nil && cfg.Workflows.Enabled {
		wfEngine := workflows.NewEngine(cfg.Workflows.ToWorkflows(), nil)
		cwd, err := os.Getwd()
		if err != nil {
			cwd = ""
		}
		if err := wfEngine.Open(context.Background(), cwd); err != nil {
			slog.Warn("workflow engine open failed", "error", err)
		} else {
			// Wire the step runner adapter so prompt-action states can spawn
			// subagents via the already-constructed SubagentRunner.
			if runner != nil {
				wfEngine.SetStepRunner(bridge.NewWorkflowStepRunner(runner, 1))
			}
			// Wire the reschedule seam to the shared cron store so a workflow
			// whose Reschedules rules match at completion schedules its own
			// future run. No-op when the cron store isn't configured.
			wfEngine.SetRescheduler(engine.WorkflowRescheduler())
			engine.SetWorkflowStore(wfEngine)
		}
	}

	// Inject the shared browser manager (built above, before the registry) into
	// the parent engine so its agent gets the browser.* tools too.
	if browserMgr != nil {
		engine.SetBrowserStore(browserMgr)
	}

	// Setup context with cancellation
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start the cron ticker with the run context so it stops on shutdown.
	if cronMgr != nil {
		cronMgr.Start(ctx)
	}

	// Handle shutdown signals
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		slog.Info("shutting down")
		cancel()
	}()

	// Run the JSON-RPC dispatch loop over stdio.
	if err := engine.Serve(ctx, transport.NewStdioTransport(os.Stdin, os.Stdout)); err != nil && ctx.Err() == nil {
		slog.Error("handler error", "error", err)
		os.Exit(1)
	}
}
