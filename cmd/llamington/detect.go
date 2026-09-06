package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/modeldetect"
)

// detectTimeout bounds a whole detection run. Individual probers have their own
// tighter deadlines; this is the backstop so a hung endpoint cannot wedge
// startup.
const detectTimeout = 30 * time.Second

// runDetect implements the -detect flag: probe, print what was found, and offer
// to write it. It returns a process exit code.
//
// Detection never writes without consent. -y skips the prompt for scripted use,
// which is also what makes the flag usable from a non-interactive shell.
func runDetect(cfg *config.Config, autoYes bool) int {
	ctx, cancel := context.WithTimeout(context.Background(), detectTimeout)
	defer cancel()

	fmt.Println("Probing for available providers and models…")
	fmt.Println()

	report := modeldetect.DetectAll(ctx, true)
	proposal := modeldetect.Propose(report)

	fmt.Print(modeldetect.FormatReport(report))
	fmt.Println()
	fmt.Print(modeldetect.FormatProposal(proposal))

	if proposal.Empty() {
		fmt.Println()
		fmt.Println("Nothing to configure. Install Ollama, log in with `claude auth login`,")
		fmt.Println("or set a provider API key (ANTHROPIC_API_KEY, OPENAI_API_KEY, …) and retry.")
		return 1
	}

	if !autoYes && !confirm(fmt.Sprintf("\nAdd these to %s?", cfg.ConfigPath())) {
		fmt.Println("Not saved.")
		return 0
	}

	added := proposal.Apply(cfg)
	if added == 0 {
		fmt.Println("All detected models were already configured; nothing to add.")
		return 0
	}
	if err := cfg.Save(); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to save config: %v\n", err)
		return 1
	}
	fmt.Printf("Added %d model(s) to %s.\n", added, cfg.ConfigPath())
	return 0
}

// maybeFirstRunSetup offers detection to a user whose config has no models at
// all. It runs before the TUI takes over the terminal, so it can use plain
// stdin/stdout rather than needing a Bubble Tea view.
//
// The trigger is the absence of a config file on disk, not an empty models
// list: loading a config with no models[] synthesizes a placeholder entry from
// the built-in default spec, so an in-memory config is never actually empty.
// Anyone who has saved a config once — even an unusable one — is left alone.
// It also stays silent when stdin is not a terminal, so piped and scripted
// invocations are unaffected.
func maybeFirstRunSetup(cfg *config.Config, configPath string) {
	if configExists(configPath) {
		return
	}
	if !stdinIsTerminal() {
		return
	}

	fmt.Println("Welcome to Llamington.")
	fmt.Println()
	fmt.Println("No models are configured yet. Llamington can look for providers on this")
	fmt.Println("machine — a running Ollama daemon, a logged-in Claude Code CLI, and any")
	fmt.Println("provider API keys in your environment — and propose a config.")
	fmt.Println()
	fmt.Println("Nothing is sent anywhere except to the providers you already have set up.")
	fmt.Println()

	if !confirm("Look for available models now?") {
		fmt.Printf("Skipping. Run `llamington -detect` or /detect any time.\n\n")
		return
	}
	fmt.Println()

	if code := runDetect(cfg, false); code != 0 {
		fmt.Println()
	}
	fmt.Println()
}

// configExists reports whether a config file is already present at the path the
// TUI would load, resolving the same default as LoadConfig.
func configExists(path string) bool {
	p := path
	if p == "" {
		p = config.TUIConfigPath()
	}
	_, err := os.Stat(config.ExpandPath(p))
	return err == nil
}

// stdinIsTerminal reports whether stdin is an interactive terminal, so the
// wizard never blocks a piped or scripted run waiting for input.
func stdinIsTerminal() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// confirm asks a yes/no question on stdin, defaulting to no. Anything other
// than an explicit yes declines, because the safe answer is to write nothing.
func confirm(prompt string) bool {
	fmt.Printf("%s [y/N] ", prompt)
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	default:
		return false
	}
}
