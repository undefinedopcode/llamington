package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

func TestBuildSystemPromptUsesEmbeddedTemplate(t *testing.T) {
	prompt := buildSystemPrompt("/tmp", []agent.Tool{
		{Name: "edit", Description: "Edit files."},
	}, nil)

	for _, want := range []string{
		"Current directory: /tmp",
		"## Communication",
		"## General tool rules",
		"## Planning",
		"- edit: Edit files.",
		"## Context management",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("expected prompt to contain %q", want)
		}
	}
}

func TestBuildSystemPromptProjectOverrideWins(t *testing.T) {
	dir := t.TempDir()
	override := filepath.Join(dir, ".llamington", "system.md")
	if err := os.MkdirAll(filepath.Dir(override), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(override, []byte("PROJECT OVERRIDE: {{.CWD}} tools={{.Tools}}"), 0644); err != nil {
		t.Fatal(err)
	}

	prompt := buildSystemPrompt(dir, []agent.Tool{
		{Name: "read", Description: "Read files."},
	}, nil)

	if !strings.HasPrefix(prompt, "PROJECT OVERRIDE:") {
		t.Errorf("expected project override to win, got: %s", prompt)
	}
	if !strings.Contains(prompt, "- read: Read files.") {
		t.Errorf("expected prompt to list visible tool, got: %s", prompt)
	}
}

func TestBuildSystemPromptUserOverrideUsedWhenNoProject(t *testing.T) {
	home := t.TempDir()
	override := filepath.Join(home, ".llamington", "system.md")
	if err := os.MkdirAll(filepath.Dir(override), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(override, []byte("USER OVERRIDE: {{.CWD}}"), 0644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)

	prompt := buildSystemPrompt("/tmp", nil, nil)
	if !strings.HasPrefix(prompt, "USER OVERRIDE:") {
		t.Errorf("expected user override to be used, got: %s", prompt)
	}
}

func TestBuildSystemPromptMalformedOverrideFallsBack(t *testing.T) {
	dir := t.TempDir()
	override := filepath.Join(dir, ".llamington", "system.md")
	if err := os.MkdirAll(filepath.Dir(override), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(override, []byte("bad {{.Unknown"), 0644); err != nil {
		t.Fatal(err)
	}

	prompt := buildSystemPrompt(dir, nil, nil)
	if !strings.Contains(prompt, "## Communication") {
		t.Errorf("expected embedded fallback to be rendered, got: %s", prompt)
	}
}
