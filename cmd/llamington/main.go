// llamington is the single-binary coding agent: a TUI, one-shot runner, MCP
// server, web UI, and the in-process engine behind all of them.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/acptools"
	"github.com/undefinedopcode/ollama-acp/internal/artifacts"
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/browser"
	"github.com/undefinedopcode/ollama-acp/internal/ccperm"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/cron"
	"github.com/undefinedopcode/ollama-acp/internal/llamington"
	"github.com/undefinedopcode/ollama-acp/internal/mcpserver"
	"github.com/undefinedopcode/ollama-acp/internal/memory"
	"github.com/undefinedopcode/ollama-acp/internal/remote"
	"github.com/undefinedopcode/ollama-acp/internal/rexterm"
	"github.com/undefinedopcode/ollama-acp/internal/selfcmd"
	"github.com/undefinedopcode/ollama-acp/internal/transcript"
	"github.com/undefinedopcode/ollama-acp/internal/webui"
	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

// setupLogging routes slog away from stderr: anything written there paints
// over the Bubble Tea display (the in-process engine logs authz decisions,
// bridge activity, etc. through the default logger). Logs go to the file
// named by LLAMINGTON_DEBUG_LOG, or are discarded when it is unset.
func setupLogging() *os.File {
	path := os.Getenv("LLAMINGTON_DEBUG_LOG")
	if path == "" {
		slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
		return nil
	}
	logFile, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
		return nil
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(logFile, &slog.HandlerOptions{Level: slog.LevelDebug})))
	slog.Info("llamington starting")
	return logFile
}

func main() {
	// Helper roles must be dispatched before flag parsing, config loading, or
	// any TUI/logging setup: the caller may be another llamington process
	// speaking MCP over stdio, and nothing may corrupt that stream.
	if runHelperMode() {
		return
	}

	// Keep the Rex resume token (OSC7577_TOKEN) away from every command the
	// agent runs, before anything can start a child: whoever holds it can
	// register a command the terminal later runs with the user's rights.
	rexterm.TakeResumeToken()

	configPath := flag.String("config", llamington.DefaultConfigPath(), "config file path")
	cwd := flag.String("cwd", "", "working directory")
	prompt := flag.String("p", "", "single prompt to run in non-interactive mode")
	allowedTools := flag.String("allowed-tools", "", "comma-separated list of tools the model may use (one-shot mode only)")
	maxTurns := flag.Int("max-turns", 0, "maximum agent turns for one-shot mode (0 = use config default)")
	mcpMode := flag.Bool("mcp", false, "run as a stdio MCP server exposing agent session tools instead of the TUI")
	webuiMode := flag.Bool("webui", false, "run as a web UI server instead of the TUI")
	webuiAddr := flag.String("webui-addr", "127.0.0.1:0", "address for the web UI server (default: random port on localhost)")
	webuiDev := flag.String("webui-dev", "", "serve web UI frontend from this directory instead of embedded (for development)")
	continueFlag := flag.Bool("continue", false, "resume the most recent main-session transcript for this project on startup")
	resumeFlag := flag.String("resume", "", "resume a session on startup, by session id or transcript path (overrides -continue)")
	detect := flag.Bool("detect", false, "probe for available providers and models, then offer to add them to the config")
	detectYes := flag.Bool("y", false, "answer yes to prompts (with -detect: save without confirming)")
	migrate := flag.Bool("migrate", false, "move legacy ~/.ollama-acp transcripts and env into ~/.llamington, then exit")
	migrateDryRun := flag.Bool("migrate-dry-run", false, "show what -migrate would do without changing anything")
	flag.Parse()

	if logFile := setupLogging(); logFile != nil {
		defer logFile.Close()
	}

	// Load .env files for API keys and other env vars. The legacy file is read
	// first so canonical ~/.llamington/.env values win when both exist.
	_ = config.LoadEnvFile("~/.ollama-acp/.env")
	_ = config.LoadEnvFile("~/.llamington/.env")

	// Load config
	cfg, err := llamington.LoadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load config: %v\n", err)
		os.Exit(1)
	}

	// -detect is a standalone mode: probe, report, offer to save, exit. It runs
	// before any of the serving modes so it works regardless of how the rest of
	// the flags are set.
	if *detect {
		os.Exit(runDetect(cfg, *detectYes))
	}

	// -migrate is a standalone mode: move legacy data into ~/.llamington and
	// exit. It runs before project overlays and engine construction so no
	// transcript logger or other long-lived resource is open during the move.
	if *migrate || *migrateDryRun {
		err := config.MigrateLegacyData(cfg, config.MigrateOptions{
			DryRun: *migrateDryRun,
			Out:    os.Stdout,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "Migration failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// An existing config may still name the legacy default. If there is no
	// legacy data, normalize it silently; otherwise leave it alone so sessions
	// keep working and point the user at -migrate.
	prepareTranscriptDir(cfg)

	// Determine working directory
	workDir := *cwd
	if workDir == "" {
		workDir, _ = os.Getwd()
	}

	// Apply project-level overrides (default model, theme) from
	// .llamington/config.json in the working directory, if present.
	if err := cfg.ApplyProjectOverrides(workDir); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to apply project config: %v\n", err)
		os.Exit(1)
	}

	activeModel := cfg.ActiveModel()

	if *mcpMode {
		os.Exit(mcpserver.Serve(cfg))
	}

	if *webuiMode {
		os.Exit(runWebUI(cfg, *webuiAddr, *webuiDev))
	}

	if *prompt != "" {
		os.Exit(runOneShot(*prompt, *allowedTools, *maxTurns, cfg, workDir))
	}

	// First run: a config with no models is unusable, so offer detection before
	// the TUI takes the terminal. Reached only on the interactive path — the
	// one-shot, MCP and web-UI modes above have already exited.
	maybeFirstRunSetup(cfg, *configPath)
	activeModel = cfg.ActiveModel()

	// Ask the terminal which Kitty graphics features it supports before Bubble
	// Tea takes ownership of stdin. This is what lets images work in any
	// kitty-compliant terminal, not just the ones named in our environment
	// heuristics. A failed/inconclusive probe leaves the env fallback active.
	kittySupport := llamington.ProbeKittyGraphics(os.Stdin, os.Stdout, 250*time.Millisecond)
	llamington.SetKittySupport(kittySupport)
	slog.Debug("kitty graphics probe",
		"known", kittySupport.Known,
		"graphics", kittySupport.Graphics,
		"placeholders", kittySupport.UnicodePlaceholders)

	// Interactive TUI path.
	//
	// Terminal integrations. The TUI always reports its state to the terminal
	// (OSC 7501): the sequence is generic, terminals that don't know it
	// ignore it, and ones that do — Rex, or another terminal behind tmux —
	// show a working, blocked or finished agent in their tab. In Rex only,
	// marking it before buildClient lets the in-process engine leave the
	// turn-end notifying to the terminal: Rex is the one known to notify on
	// status changes itself. Where the terminal gave
	// us a resume token (Rex), also tell it how to start this session again
	// after a restart (OSC 7577).
	var rexOpts llamington.RexOptions
	rexOpts.Status = true
	if rexterm.InRex() {
		rexterm.MarkStatusReported()
	}
	if token := rexterm.ResumeToken(); token != "" {
		rexOpts.Resume = resumeSpec(token, workDir)
	}
	// Everything written to the terminal goes through one locked writer: the
	// renderer's frames, the Rex reports and OSC 52 clipboard writes, so none
	// lands in the middle of another.
	termOut := rexterm.NewOutput(os.Stdout)
	llamington.SetTerminalOutput(termOut)

	teaChan := make(chan tea.Msg, 100)
	client, cleanup, stores, inProcOpts, err := buildClient(cfg, activeModel, teaChan)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
	defer cleanup()
	defer client.Close()

	// Create handlers and register them
	handlers := llamington.NewHandlers()
	llamington.RegisterHandlers(handlers, client)

	// Create model. stores carries the subsystem handles the TUI reads
	// directly; each may be nil when the subsystem is disabled, and every view
	// guards on that.
	model := llamington.NewModel(client, handlers, stores, inProcOpts, cfg, teaChan, workDir)

	// Llamington Remote. The hub exists whether or not it listens, so /remote
	// can start it later; the client tees session traffic to it and phone
	// input comes back through the model's message channel.
	if hub := buildRemoteHub(cfg); hub != nil {
		// Push notifications follow the desktop notifier's switches, so one
		// setting says which events are worth a buzz on any screen.
		hub.SetPushPolicy(remote.PushPolicy{
			TurnEnd:           cfg.Notifications.TurnEndOn(),
			AskQuestion:       cfg.Notifications.AskQuestionOn(),
			PermissionRequest: cfg.Notifications.PermissionRequestOn(),
		})
		model.SetRemote(hub)
		client.SetTee(hub.Tee)
		if cfg.Remote != nil && cfg.Remote.Enabled {
			if _, err := hub.Start(); err != nil {
				fmt.Fprintf(os.Stderr, "llamington: remote not started: %v\n", err)
			}
		}
		defer hub.Stop()
	}

	// -resume: resume the named session (an id, or a transcript path).
	// -continue: resume the most recent main-session transcript for this
	// project. Subagent transcripts live in a subagents/ subfolder and are
	// excluded by transcript.ListSessions, so only top-level sessions are
	// considered. If there is nothing to resume, warn on stderr and start
	// fresh: a resume from a terminal restart must still open the TUI.
	switch {
	case *resumeFlag != "":
		if resumePath, err := resolveSessionPath(cfg, *resumeFlag); err == nil {
			model.SetResumePath(resumePath)
		} else {
			fmt.Fprintf(os.Stderr, "llamington: -resume: %v; starting fresh.\n", err)
		}
	case *continueFlag:
		if resumePath, ok := latestMainSessionPath(cfg, workDir); ok {
			model.SetResumePath(resumePath)
		} else {
			fmt.Fprintln(os.Stderr, "llamington: -continue set but no prior main-session transcript found for this project; starting fresh.")
		}
	}

	// Start client read loop
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		if err := client.Run(ctx); err != nil && !client.IsClosing() {
			teaChan <- llamington.DisconnectedMsg{Err: err}
		}
	}()

	// SIGTERM means the terminal or system is going away, not that the user
	// quit: the resume record must survive it, so note it and don't clear.
	var terminated atomic.Bool
	termCh := make(chan os.Signal, 1)
	signal.Notify(termCh, syscall.SIGTERM)
	go func() {
		for range termCh {
			terminated.Store(true)
		}
	}()

	// Run bubbletea with mouse support
	opts := []tea.ProgramOption{tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithOutput(termOut)}
	var program tea.Model = model
	rexOn := rexOpts.Status || rexOpts.Resume != nil
	if rexOn {
		program = llamington.WithRex(model, termOut, rexOpts)
	}
	p := tea.NewProgram(program, opts...)
	_, err = p.Run()
	llamington.DeleteKittyImages()
	if rexOn && err == nil && !terminated.Load() {
		llamington.ClearRex(termOut, rexOpts)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// runHelperMode dispatches the internal subprocess roles the single binary
// serves. It runs before flag.Parse and before logging/config/TUI setup because
// both helpers speak a protocol over stdio: any stray output would corrupt it.
// Returns true when the process was a helper and should exit after Run.
func runHelperMode() bool {
	if len(os.Args) < 2 {
		return false
	}
	switch os.Args[1] {
	case selfcmd.MCPTools:
		acptools.Run()
		return true
	case selfcmd.Ccperm:
		if err := ccperm.ServeStdio(ccperm.NewServer()); err != nil {
			fmt.Fprintf(os.Stderr, "llamington ccperm: %v\n", err)
			os.Exit(1)
		}
		return true
	}
	return false
}

// prepareTranscriptDir normalizes an old-default transcriptDir when there is
// no legacy data to move. When the old directory exists, it leaves the config
// untouched so sessions keep working and prints the explicit migration path.
func prepareTranscriptDir(cfg *llamington.Config) {
	if !config.IsLegacyTranscriptDir(cfg.TranscriptDir) {
		return
	}
	if config.LegacyTranscriptsExist() {
		fmt.Fprintln(os.Stderr, "llamington: transcripts still use ~/.ollama-acp/transcripts; run `llamington -migrate` to move them to ~/.llamington/transcripts")
		return
	}
	cfg.TranscriptDir = config.DefaultTranscriptDir
	if err := cfg.Save(); err != nil {
		slog.Warn("failed to persist transcript directory migration", "error", err)
	}
}

// resumeSpec describes how a restarted terminal starts this run again: this
// program, the config flag that shapes the run, and the project directory. The
// TUI adds "--resume <id>" once a session has a conversation.
func resumeSpec(token, workDir string) *llamington.ResumeSpec {
	argv := []string{resumeProgram()}
	flag.Visit(func(f *flag.Flag) {
		if f.Name != "config" {
			return
		}
		if v := f.Value.String(); v != "" {
			if abs, err := filepath.Abs(v); err == nil {
				v = abs
			}
			argv = append(argv, "--config", v)
		}
	})
	cwd, err := filepath.Abs(workDir)
	if err != nil {
		cwd = ""
	}
	if cwd != "" {
		argv = append(argv, "--cwd", cwd)
	}
	return &llamington.ResumeSpec{
		Token: token,
		Argv:  argv,
		Cwd:   cwd,
		PID:   os.Getpid(),
		Now:   func() int64 { return time.Now().Unix() },
	}
}

// resumeProgram is argv[0] for the resume command: the bare name when it
// finds this same binary on PATH, otherwise our absolute path. A bare name
// survives an upgrade that moves the binary, and it is what a Rex trust rule
// names: a rule for "llamington" never matches a path.
func resumeProgram() string {
	exe, err := os.Executable()
	if err != nil {
		exe, _ = filepath.Abs(os.Args[0])
	}
	name := filepath.Base(os.Args[0])
	if found, err := exec.LookPath(name); err == nil && sameFile(found, exe) {
		return name
	}
	return exe
}

// sameFile reports whether two paths name the same file.
func sameFile(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(sa, sb)
}

// resolveSessionPath turns a -resume value into a transcript path: an
// existing file is used as is, anything else is looked up as a session id.
func resolveSessionPath(cfg *llamington.Config, v string) (string, error) {
	if st, err := os.Stat(v); err == nil && !st.IsDir() {
		return v, nil
	}
	transcriptDir := cfg.TranscriptDir
	if transcriptDir == "" {
		transcriptDir = config.DefaultConfig().TranscriptDir
	}
	return transcript.FindSession(transcriptDir, v)
}

// buildRemoteHub creates the remote hub from config, loading (or creating)
// the pairing secret. Returns nil, with a note on stderr, when the secret
// cannot be read or written: the TUI runs without a remote rather than with
// one it cannot secure.
func buildRemoteHub(cfg *llamington.Config) *remote.Hub {
	var rc remote.Config
	if cfg.Remote != nil {
		rc = *cfg.Remote
	}
	path := remote.DefaultSecretsPath()
	secrets, err := remote.LoadOrCreateSecrets(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "llamington: remote disabled: %v\n", err)
		return nil
	}
	return remote.New(rc, secrets, path, webui.DistFS())
}

// latestMainSessionPath resolves the transcript path of the most recent
// main session for the given project, for use by the -continue flag. It uses
// transcript.ListSessions, which scans only top-level *.jsonl in the project
// folder and so naturally excludes subagent transcripts (kept in a
// subagents/ subfolder). ListSessions sorts newest-first, so the first entry
// is the latest. Returns ok=false when there are no prior main sessions or
// the transcript directory cannot be read.
func latestMainSessionPath(cfg *llamington.Config, workDir string) (string, bool) {
	transcriptDir := cfg.TranscriptDir
	if transcriptDir == "" {
		transcriptDir = config.DefaultConfig().TranscriptDir
	}
	sessions, err := transcript.ListSessions(transcriptDir, workDir)
	if err != nil || len(sessions) == 0 {
		return "", false
	}
	return sessions[0].Path, true
}

// buildArtifactStore constructs a shared artifact store from the server config
// when artifacts are enabled. The returned manager is opened against the
// current working directory (project-local scoping) so the TUI path has a
// usable store; in webui mode the same helper is called and the store is
// additionally injected into the HTTP server. Returns nil when artifacts are
// disabled or unconfigured.
func buildArtifactStore(cfg *config.Config) *artifacts.Manager {
	if cfg.Artifacts == nil || !cfg.Artifacts.Enabled {
		return nil
	}
	store := artifacts.NewManager(cfg.Artifacts.ToArtifacts())
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	if err := store.Open(context.Background(), cwd); err != nil {
		slog.Warn("artifacts store open failed", "error", err)
		return nil
	}
	return store
}

// buildCronManager constructs a shared cron/scheduled-prompt manager from the
// server config when cron is enabled. The returned manager is opened against
// the current working directory (project-local scoping). The fire callback and
// ticker are wired by the caller (WithCronManager for the in-process path).
// Returns nil when cron is disabled or unconfigured.
func buildCronManager(cfg *config.Config) *cron.Manager {
	if cfg.Cron == nil || !cfg.Cron.Enabled {
		return nil
	}
	m := cron.NewManager(cfg.Cron.ToCron())
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	if err := m.Open(context.Background(), cwd); err != nil {
		slog.Warn("cron manager open failed", "error", err)
		return nil
	}
	return m
}

// buildWorkflowStore constructs a shared workflow engine from the server config
// when workflows are enabled. The returned engine is opened against the
// current working directory (project-local definition scoping). When runner is
// non-nil, it is wrapped as a StepRunner so prompt-action states can spawn
// in-process child sessions. Returns nil when workflows are disabled or
// unconfigured.
func buildWorkflowStore(cfg *config.Config, runner bridge.SubagentRunner) *workflows.Engine {
	if cfg.Workflows == nil || !cfg.Workflows.Enabled {
		return nil
	}
	var stepRunner workflows.StepRunner
	if runner != nil {
		stepRunner = bridge.NewWorkflowStepRunner(runner, 1)
	}
	e := workflows.NewEngine(cfg.Workflows.ToWorkflows(), stepRunner)
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	if err := e.Open(context.Background(), cwd); err != nil {
		slog.Warn("workflow engine open failed", "error", err)
		return nil
	}
	return e
}

// sharedSubagentRunner constructs a dedicated subagent runner (a SessionRegistry
// over the server config, wrapped in the mcpserver adapter) for use by the
// workflow engine in the web UI path. The web UI creates per-connection runners
// for each tab's subagent tool; the workflow engine is process-wide and needs
// its own runner so prompt-action states can spawn child sessions independent of
// any particular tab. The shared browser manager (when non-nil) is injected so
// workflow-step child sessions get the browser.* tools too, sharing the same
// dedicated Chrome instance. Returns nil when MaxSubagentDepth is 0.
func sharedSubagentRunner(cfg *config.Config, browserStore bridge.BrowserStore) bridge.SubagentRunner {
	if cfg.MaxSubagentDepth <= 0 {
		return nil
	}
	registry := mcpserver.NewSessionRegistry(cfg)
	runner := mcpserver.NewSubagentRunner(registry)
	registry.SetSubagentRunner(runner)
	if browserStore != nil {
		registry.SetBrowserStore(browserStore)
	}
	return runner
}

// buildBrowserStore constructs a shared browser-control manager from the
// server config when the browser subsystem is enabled. The returned manager
// launches its own dedicated, headless Chrome instance on Open (called lazily
// by the bridge per session; Open is idempotent). The caller is responsible for
// calling Close to kill Chrome and remove the ephemeral profile dir. Returns
// nil when the browser subsystem is disabled or unconfigured.
func buildBrowserStore(cfg *config.Config) *browser.Manager {
	if cfg.Browser == nil || !cfg.Browser.Enabled {
		return nil
	}
	m := browser.NewManager(cfg.Browser.ToBrowser())
	return m
}

// buildClient constructs the in-process ACP client for the active model. It
// returns the client, a cleanup func to release long-lived resources built here
// (e.g. the cron manager's ticker), the shared stores the TUI reads directly,
// the options needed to rebuild an equivalent engine on a model switch, and any
// construction error. The cleanup func is safe to call from the caller's
// deferred teardown; it must NOT be deferred inside buildClient itself, since
// this function returns immediately and would tear those resources down before
// the caller ever uses the client.
func buildClient(cfg *llamington.Config, activeModel llamington.ModelConfig, teaChan chan tea.Msg) (*llamington.Client, func(), llamington.Stores, []llamington.InProcessOption, error) {
	cleanup := func() {}

	// Fold the active model onto the unified config in-memory (the API key stays
	// in this address space) and link the engine directly. All other sections
	// (RAG, memory, transcripts, bash prefixes, auto-mode) come from the same
	// file.
	serverCfg := cfg.ForModel(activeModel)

	// Build a shared browser-control manager when the browser subsystem is
	// enabled. It is injected into the parent engine (below) AND into the
	// subagent/workflow-step registries so child sessions share the same
	// dedicated Chrome instance. The manager launches Chrome lazily on the first
	// browser_* invocation (Open is idempotent); Close kills Chrome and removes
	// the ephemeral profile dir, so wire it into cleanup.
	var browserMgr *browser.Manager
	if bm := buildBrowserStore(serverCfg); bm != nil {
		browserMgr = bm
		prev := cleanup
		cleanup = func() { bm.Close(); prev() }
	}

	// Build the subagent runner: a SessionRegistry over the server config,
	// wrapped in the mcpserver adapter. Self-injecting the adapter lets child
	// sessions nest (capped by config.MaxSubagentDepth). The shared browser
	// manager is injected so subagent/workflow-step sessions also get the
	// browser.* tools. Disabled entirely when MaxSubagentDepth is 0.
	var subagentOpts []llamington.InProcessOption
	var runner bridge.SubagentRunner
	if serverCfg.MaxSubagentDepth > 0 {
		registry := mcpserver.NewSessionRegistry(serverCfg)
		runner = mcpserver.NewSubagentRunner(registry)
		registry.SetSubagentRunner(runner)
		if browserMgr != nil {
			registry.SetBrowserStore(browserMgr)
		}
		subagentOpts = append(subagentOpts, llamington.WithSubagentRunner(runner))
	}

	// Build a shared artifact store when artifacts are enabled. In the TUI
	// path there is no HTTP server, so the store is only used by the agent's
	// artifact.* tools (create returns a file path + relative URL). In webui
	// mode the store is also injected into the HTTP server.
	// The same instance goes to the TUI's /artifacts browser, so an artifact
	// the agent creates mid-turn is listed immediately. Assigned only when
	// non-nil: a typed-nil *artifacts.Manager in the interface field would
	// read as present and panic on first use.
	var stores llamington.Stores
	if store := buildArtifactStore(serverCfg); store != nil {
		subagentOpts = append(subagentOpts, llamington.WithArtifactStore(store))
		stores.Artifacts = store
	}

	// Build a shared cron/scheduled-prompt manager when cron is enabled. The
	// option wires the fire callback (so a fired schedule runs as a full agent
	// turn in its owning session) and starts the ticker. Session-scoped: a
	// fired prompt enqueues into the session's prompt queue with the entry's
	// collision policy.
	if cm := buildCronManager(serverCfg); cm != nil {
		subagentOpts = append(subagentOpts, llamington.WithCronManager(cm))
		prev := cleanup
		cleanup = func() { cm.Close(); prev() }
	}

	// Build a shared workflow engine when workflows are enabled. Step
	// execution reuses the subagent runner, so prompt-action states run as
	// in-process child sessions. The engine is injected as a WorkflowStore
	// (the bridge interface) so core never imports internal/workflows.
	if we := buildWorkflowStore(serverCfg, runner); we != nil {
		subagentOpts = append(subagentOpts, llamington.WithWorkflowStore(we))
		// Wire the engine's reschedule seam to the shared cron store so a
		// workflow whose Reschedules rules match at completion schedules its own
		// future run. No-op when the cron store isn't configured.
		subagentOpts = append(subagentOpts, llamington.WithWorkflowRescheduler(we))
		stores.Workflows = we
	}

	// Inject the shared browser manager into the parent engine so its agent
	// gets the browser.* tools too.
	if browserMgr != nil {
		subagentOpts = append(subagentOpts, llamington.WithBrowserStore(browserMgr))
	}

	client, err := llamington.NewInProcessClient(serverCfg, teaChan, subagentOpts...)
	if err != nil {
		return nil, nil, llamington.Stores{}, nil, fmt.Errorf("failed to start in-process engine: %w", err)
	}
	return client, cleanup, stores, subagentOpts, nil
}

// runOneShot executes a single prompt in non-interactive mode and returns an
// exit code. Assistant message chunks are streamed to stdout; errors go to
// stderr.
func runOneShot(prompt, allowedToolsRaw string, maxTurns int, cfg *llamington.Config, workDir string) int {
	activeModel := cfg.ActiveModel()
	teaChan := make(chan tea.Msg, 100)

	client, cleanup, _, _, err := buildClient(cfg, activeModel, teaChan)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	defer cleanup()
	defer client.Close()

	// Register fs/terminal/task handlers so tools that need them work.
	handlers := llamington.NewHandlers()
	llamington.RegisterHandlers(handlers, client)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		if err := client.Run(ctx); err != nil && !client.IsClosing() {
			teaChan <- llamington.DisconnectedMsg{Err: err}
		}
	}()

	if err := client.Initialize(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to initialize: %v\n", err)
		return 1
	}

	allowedTools := parseToolList(allowedToolsRaw)
	if maxTurns <= 0 {
		maxTurns = cfg.MaxTurns
	}
	if maxTurns <= 0 {
		maxTurns = 10
	}

	ragCfg := cfg.RAG.ToSession()
	sessionID, err := client.NewSession(
		ctx,
		workDir,
		cfg.MCPServers,
		cfg.HiddenTools,
		allowedTools,
		maxTurns,
		ragCfg,
		cfg.AllowedBashPrefixes,
		cfg.AutoMode.ToSessionConfig(),
		cfg.VisionProxy.ToSessionConfig(),
		0,
		"",
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create session: %v\n", err)
		return 1
	}

	// Run the prompt in a goroutine so the main goroutine can consume
	// notifications (streaming chunks, permission requests, etc.) concurrently.
	type promptResult struct {
		stopReason string
		err        error
	}
	promptResCh := make(chan promptResult, 1)
	go func() {
		sr, err := client.Prompt(ctx, sessionID, prompt, nil)
		promptResCh <- promptResult{stopReason: sr, err: err}
	}()

	var disconnectedErr error
	var promptRes promptResult
	gotPromptRes := false
	loopDone := false

	process := func(msg tea.Msg) {
		switch m := msg.(type) {
		case llamington.SessionUpdateMsg:
			if m.Update.SessionUpdate == acp.UpdateTypeAgentMessageChunk {
				if cb, ok := m.Update.Content.(map[string]any); ok {
					if text, ok := cb["text"].(string); ok {
						os.Stdout.WriteString(text)
					}
				}
			}

		case llamington.PermissionRequestMsg:
			// In one-shot mode there is no interactive user. Grant each permission
			// once so the agent can make progress.
			_ = client.RespondToRequest(m.RequestID, &acp.RequestPermissionResponse{
				Outcome: acp.PermissionOutcome{
					Type:     "selected",
					OptionID: acp.PermissionAllowOnce,
				},
			})

		case llamington.AskUserQuestionMsg:
			// No interactive user available; cancel the question.
			_ = client.RespondToRequest(m.RequestID, &acp.AskUserQuestionResponse{Cancelled: true})

		case llamington.DisconnectedMsg:
			disconnectedErr = m.Err
			loopDone = true
		}
	}

	for !loopDone {
		select {
		case msg := <-teaChan:
			process(msg)
		case promptRes = <-promptResCh:
			gotPromptRes = true
			loopDone = true
		}
	}

	// Drain any notifications that were queued before the prompt response
	// completed (streaming chunks, final permission requests, etc.).
	for {
		select {
		case msg := <-teaChan:
			process(msg)
		default:
			goto drained
		}
	}
drained:

	// Wait for the Prompt call to finish so any prompt error is captured.
	if !gotPromptRes {
		promptRes = <-promptResCh
	}
	if disconnectedErr != nil {
		fmt.Fprintf(os.Stderr, "Connection lost: %v\n", disconnectedErr)
		return 1
	}
	if promptRes.err != nil {
		fmt.Fprintf(os.Stderr, "Prompt failed: %v\n", promptRes.err)
		return 1
	}
	// A trailing newline keeps shell pipelines tidy. Only unexpected stop reasons
	// are reported on stderr so the stdout stream stays clean.
	if promptRes.stopReason != "" &&
		promptRes.stopReason != string(acp.StopReasonEndTurn) &&
		promptRes.stopReason != "stop" {
		fmt.Fprintf(os.Stderr, "\n[stop reason: %s]\n", promptRes.stopReason)
	}
	os.Stdout.WriteString("\n")
	return 0
}

// parseToolList splits a comma-separated tool list, trimming whitespace and
// dropping empty entries.
func parseToolList(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// runWebUI starts the web UI server and blocks until interrupted.
func runWebUI(cfg *llamington.Config, addr, devDir string) int {
	// Build the server config from the active model.
	activeModel := cfg.ActiveModel()
	serverCfg := cfg.ForModel(activeModel)

	srv := webui.New(serverCfg, addr, devDir)

	// Build the shared browser-control manager first (one dedicated Chrome
	// instance per process) so it can be injected into BOTH the HTTP server
	// (every per-connection engine) AND the shared workflow subagent runner
	// (workflow-step child sessions). The server closes the store on Close to
	// kill Chrome.
	var sharedBrowser bridge.BrowserStore
	if bm := buildBrowserStore(serverCfg); bm != nil {
		sharedBrowser = bm
		srv.SetBrowserStore(bm)
	}

	// Build the shared artifact store and inject it into the HTTP server so
	// /artifact/<uuid> is served. The same instance is injected into each
	// per-connection engine inside the webui server's handleWebSocket.
	if store := buildArtifactStore(serverCfg); store != nil {
		srv.SetArtifactStore(store)
	}

	// Build the shared workflow engine and inject it into the HTTP server so
	// every per-connection engine gets the workflow.* tools. The workflow
	// engine gets its own dedicated subagent runner (a SessionRegistry over
	// the server config) so prompt-action states can spawn child sessions
	// independent of any particular tab's runner; the shared browser manager is
	// injected so workflow-step sessions also get the browser.* tools.
	if we := buildWorkflowStore(serverCfg, sharedSubagentRunner(serverCfg, sharedBrowser)); we != nil {
		srv.SetWorkflowStore(we)
	}

	// Share the memory store for the server's working directory with the
	// browser, so the RPG shrine can list memories without a prompt in flight.
	// Sessions default their cwd to this directory (see handleSessionNew), and
	// the config is resolved the same way the bridge does, so OpenShared hands
	// back the very same manager the per-connection engines use.
	if serverCfg.Memory != nil && serverCfg.Memory.Enabled {
		if wd, err := os.Getwd(); err == nil {
			memCfg := serverCfg.Memory.ToMemory()
			if serverCfg.RAG != nil {
				r := serverCfg.RAG.ToRAG()
				memCfg = memCfg.InheritEmbedding(r.EmbeddingURL, r.EmbeddingModel, r.EmbeddingBackend, r.EmbeddingAPIKey)
			}
			srv.SetMemoryStore(memory.OpenShared(context.Background(), memCfg, wd))
		}
	}

	actualAddr, err := srv.Listen()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to start web UI server: %v\n", err)
		return 1
	}

	fmt.Printf("Web UI server listening on http://%s\n", actualAddr)
	if devDir != "" {
		fmt.Printf("Serving frontend from: %s\n", devDir)
	}

	// Block until interrupted.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	slog.Info("shutting down web UI server")
	srv.Close()
	return 0
}
