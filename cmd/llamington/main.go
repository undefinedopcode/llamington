// llamington is a TUI chat client for ollama-acp.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/llamington"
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
	configPath := flag.String("config", llamington.DefaultConfigPath(), "config file path")
	cwd := flag.String("cwd", "", "working directory")
	acpPath := flag.String("acp", "", "path to an external ollama-acp binary (implies -external)")
	external := flag.Bool("external", false, "run the ACP server as a separate ollama-acp process instead of in-process")
	flag.Parse()

	if logFile := setupLogging(); logFile != nil {
		defer logFile.Close()
	}

	// Load .env file for API keys and other env vars
	config.LoadEnvFile("~/.llamington/.env")

	// Load config
	cfg, err := llamington.LoadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load config: %v\n", err)
		os.Exit(1)
	}

	// Determine working directory
	workDir := *cwd
	if workDir == "" {
		workDir, _ = os.Getwd()
	}

	// Create message channel
	teaChan := make(chan tea.Msg, 100)

	// Mode selection: in-process by default; the external spawn path is used
	// when -external is set or an explicit -acp binary path is given.
	externalMode := *external || *acpPath != ""

	activeModel := cfg.ActiveModel()

	var client *llamington.Client
	var acpBinary string // non-empty only in external mode; also flags in-process to switchModel

	if externalMode {
		acpBinary = findACPBinary(*acpPath)
		if acpBinary == "" {
			fmt.Fprintln(os.Stderr, "Could not find ollama-acp binary. Use -acp flag to specify path.")
			os.Exit(1)
		}
		clientOpts := llamington.ClientOptions{
			Model:       activeModel.Model,
			ProviderURL: activeModel.ProviderURL,
			APIKey:      activeModel.ResolveAPIKey(),
			ContextSize: activeModel.ContextSize,
		}
		client, err = llamington.NewClient(acpBinary, clientOpts, teaChan)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Failed to start ollama-acp: %v\n", err)
			os.Exit(1)
		}
	} else {
		// In-process: fold the active model onto the unified config in-memory
		// (the API key stays in this address space — never on a child argv or
		// environment) and link the engine directly. All other sections (RAG,
		// memory, transcripts, bash prefixes, auto-mode) come from the same file.
		serverCfg := cfg.ForModel(activeModel)
		client, err = llamington.NewInProcessClient(serverCfg, teaChan)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Failed to start in-process engine: %v\n", err)
			os.Exit(1)
		}
	}
	defer client.Close()

	// Create handlers and register them
	handlers := llamington.NewHandlers()
	handlers.RegisterHandlers(client)

	// Create model. acpBinary is "" in in-process mode, which switchModel uses
	// to decide whether to rebuild the in-process engine or respawn a process.
	model := llamington.NewModel(client, handlers, cfg, teaChan, workDir, acpBinary)

	// Start client read loop
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		if err := client.Run(ctx); err != nil && !client.IsClosing() {
			teaChan <- llamington.DisconnectedMsg{Err: err}
		}
	}()

	// Run bubbletea with mouse support
	p := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// findACPBinary locates the external ollama-acp binary. An explicit path is
// returned as-is; otherwise it looks next to the llamington executable and then
// on PATH.
func findACPBinary(explicit string) string {
	if explicit != "" {
		return explicit
	}
	// Try same directory as llamington
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "ollama-acp")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	// Try PATH
	if p, err := exec.LookPath("ollama-acp"); err == nil {
		return p
	}
	return ""
}
