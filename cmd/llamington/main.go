// llamington is a TUI chat client for ollama-acp.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/llamington"
)

func main() {
	configPath := flag.String("config", llamington.DefaultConfigPath(), "config file path")
	cwd := flag.String("cwd", "", "working directory")
	acpPath := flag.String("acp", "", "path to ollama-acp binary")
	flag.Parse()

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

	// Find ollama-acp binary
	acpBinary := *acpPath
	if acpBinary == "" {
		// Try same directory as llamington
		exe, err := os.Executable()
		if err == nil {
			dir := filepath.Dir(exe)
			candidate := filepath.Join(dir, "ollama-acp")
			if _, err := os.Stat(candidate); err == nil {
				acpBinary = candidate
			}
		}
	}
	if acpBinary == "" {
		// Try PATH
		if p, err := exec.LookPath("ollama-acp"); err == nil {
			acpBinary = p
		}
	}
	if acpBinary == "" {
		fmt.Fprintln(os.Stderr, "Could not find ollama-acp binary. Use -acp flag to specify path.")
		os.Exit(1)
	}

	// Create message channel
	teaChan := make(chan tea.Msg, 100)

	// Create ACP client
	activeModel := cfg.ActiveModel()
	clientOpts := llamington.ClientOptions{
		Model:       activeModel.Model,
		ProviderURL: activeModel.ProviderURL,
		APIKey:      activeModel.ResolveAPIKey(),
		ContextSize: activeModel.ContextSize,
	}
	client, err := llamington.NewClient(acpBinary, clientOpts, teaChan)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to start ollama-acp: %v\n", err)
		os.Exit(1)
	}
	defer client.Close()

	// Create handlers and register them
	handlers := llamington.NewHandlers()
	handlers.RegisterHandlers(client)

	// Create model
	model := llamington.NewModel(client, handlers, cfg, teaChan, workDir, acpBinary)

	// Start client read loop
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		if err := client.Run(ctx); err != nil {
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
