package llamington

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/config"
)

// TestInProcessClaudeMultiTurnStream is the end-to-end regression test for the
// claude code provider dropping the connection between turns. It runs two
// streaming prompts through the full in-process stack (engine + bridge + agent
// + ClaudeCodeProvider), which is what surfaces the bug: session.Prompt cancels
// its per-turn promptCtx via defer cancel() at the end of turn 1, and — before
// the fix — exec.CommandContext(turn1Ctx) killed the claude subprocess, so turn
// 2 read EOF and surfaced "jsonrpc error -32603: prompt failed: chat: claude
// code: read event: EOF". The direct provider unit tests missed this because
// they reuse one long-lived context across turns.
//
// Skipped unless ANTHROPIC_API_KEY is set, claude is on PATH, and
// CLAUDETEST_SKIP is unset.
func TestInProcessClaudeMultiTurnStream(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude not found: %v", err)
	}
	// Put the repo root (where `make` builds ollama-acp-tools + ccperm) on PATH
	// so session/new can spawn the acp-tools companion binary.
	if dir, err := os.Getwd(); err == nil {
		for i := 0; i < 6; i++ {
			if _, err := os.Stat(filepath.Join(dir, "ollama-acp-tools")); err == nil {
				_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
				break
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}

	cfg := config.DefaultConfig()
	cfg.Model = "claude:"
	cfg.RAG = nil
	cfg.Memory = nil
	cfg.TranscriptDir = t.TempDir()
	cfg.ClaudeCode = &config.ClaudeCodeConfig{PartialMessages: true}

	teaChan := make(chan tea.Msg, 256)
	go func() {
		for range teaChan {
		}
	}()

	client, err := NewInProcessClient(cfg, teaChan)
	if err != nil {
		t.Fatalf("NewInProcessClient: %v", err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	go client.Run(ctx)
	if err := client.Initialize(ctx); err != nil {
		t.Fatalf("initialize: %v", err)
	}

	sessionID, err := client.NewSession(ctx, t.TempDir(), nil, nil, nil, 0, nil, nil, nil, nil, 0, "")
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}

	// Turn 1 establishes a secret word; the in-process session.Prompt cancels
	// its per-turn context on return — the trigger for the bug.
	if _, err := client.Prompt(ctx, sessionID, "Remember the secret word ZEPHYR. Reply only with OK.", nil); err != nil {
		t.Fatalf("turn 1: %v", err)
	}

	// Turn 2 must succeed: before the fix this failed with a JSON-RPC -32603
	// "read event: EOF" because turn 1's context cancellation had killed claude.
	if _, err := client.Prompt(ctx, sessionID, "What was the secret word I just told you? Reply with only that word.", nil); err != nil {
		t.Fatalf("turn 2: %v", err)
	}
}