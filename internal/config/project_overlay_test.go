package config

import (
	"path/filepath"
	"testing"
)

// TestActiveModelDefaultModelPinned checks that a DefaultModel by Name resolves
// to the matching Models entry instead of Models[0].
func TestActiveModelDefaultModelPinned(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Models = []ModelConfig{
		{Name: "first", Model: "ollama:first:latest"},
		{Name: "second", Model: "openai:second"},
		{Name: "third", Model: "ollama:third:latest"},
	}

	// No default → first entry wins.
	if got := cfg.ActiveModel().Model; got != "ollama:first:latest" {
		t.Fatalf("no default: got %q, want first", got)
	}

	// Default by Name.
	cfg.DefaultModel = "third"
	if got := cfg.ActiveModel().Model; got != "ollama:third:latest" {
		t.Fatalf("default by name: got %q, want third", got)
	}

	// Default by full Model id.
	cfg.DefaultModel = "openai:second"
	if got := cfg.ActiveModel().Model; got != "openai:second" {
		t.Fatalf("default by model id: got %q, want second", got)
	}

	// Unmatched default falls back to first.
	cfg.DefaultModel = "nope"
	if got := cfg.ActiveModel().Model; got != "ollama:first:latest" {
		t.Fatalf("unmatched default: got %q, want first", got)
	}
}

// TestApplyProjectOverridesApplies checks that a project .llamington/config.json
// overlays DefaultModel and Theme onto the global config.
func TestApplyProjectOverridesApplies(t *testing.T) {
	home := isolateHome(t)

	// Global config with a Models list and a default theme.
	writeFile(t, filepath.Join(home, ".llamington", "config.json"), `{
  "theme": "global-theme",
  "models": [
    {"name": "a", "model": "ollama:a:latest"},
    {"name": "b", "model": "openai:b"}
  ]
}`)
	cfg, err := LoadTUI("")
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}

	project := t.TempDir()
	writeFile(t, filepath.Join(project, ".llamington", "config.json"), `{
  "defaultModel": "openai:b",
  "theme": "nord"
}`)

	if err := cfg.ApplyProjectOverrides(project); err != nil {
		t.Fatalf("ApplyProjectOverrides: %v", err)
	}
	if cfg.DefaultModel != "openai:b" {
		t.Errorf("DefaultModel: got %q, want openai:b", cfg.DefaultModel)
	}
	if cfg.Theme != "nord" {
		t.Errorf("Theme: got %q, want nord", cfg.Theme)
	}
	if got := cfg.ActiveModel().Model; got != "openai:b" {
		t.Errorf("ActiveModel: got %q, want openai:b", got)
	}
}

// TestApplyProjectOverridesPreservesGlobal checks that an overlay only touches
// the model/theme fields and leaves the rest of the global config intact.
func TestApplyProjectOverridesPreservesGlobal(t *testing.T) {
	home := isolateHome(t)

	writeFile(t, filepath.Join(home, ".llamington", "config.json"), `{
  "model": "ollama:base:latest",
  "theme": "dracula",
  "maxTurns": 42,
  "rag": {"enabled": true, "maxFragments": 7},
  "models": [
    {"name": "a", "model": "ollama:a:latest"},
    {"name": "b", "model": "openai:b"}
  ]
}`)
	cfg, err := LoadTUI("")
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}

	// Project file only sets the default model; its sparse schema must not zero
	// out the global's maxTurns / RAG / models.
	project := t.TempDir()
	writeFile(t, filepath.Join(project, ".llamington", "config.json"), `{
  "defaultModel": "openai:b"
}`)

	if err := cfg.ApplyProjectOverrides(project); err != nil {
		t.Fatalf("ApplyProjectOverrides: %v", err)
	}

	if cfg.MaxTurns != 42 {
		t.Errorf("MaxTurns clobbered: got %d, want 42", cfg.MaxTurns)
	}
	if cfg.RAG == nil || cfg.RAG.MaxFragments != 7 {
		t.Errorf("RAG clobbered: got %+v", cfg.RAG)
	}
	if len(cfg.Models) != 2 {
		t.Errorf("Models clobbered: got %d entries, want 2", len(cfg.Models))
	}
	if got := cfg.ActiveModel().Model; got != "openai:b" {
		t.Errorf("ActiveModel: got %q, want openai:b", got)
	}
}

// TestApplyProjectOverridesNoFile checks that a project dir without an overlay
// is a no-op.
func TestApplyProjectOverridesNoFile(t *testing.T) {
	home := isolateHome(t)
	writeFile(t, filepath.Join(home, ".llamington", "config.json"), `{
  "theme": "solarized",
  "models": [{"name": "a", "model": "ollama:a:latest"}]
}`)
	cfg, err := LoadTUI("")
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}

	empty := t.TempDir() // no .llamington/config.json
	if err := cfg.ApplyProjectOverrides(empty); err != nil {
		t.Fatalf("ApplyProjectOverrides: %v", err)
	}
	if cfg.Theme != "solarized" {
		t.Errorf("Theme changed without overlay: %q", cfg.Theme)
	}
	if cfg.DefaultModel != "" {
		t.Errorf("DefaultModel set without overlay: %q", cfg.DefaultModel)
	}
}

// TestApplyProjectOverridesEmptyDir checks that an empty projectDir is a no-op.
func TestApplyProjectOverridesEmptyDir(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.ApplyProjectOverrides(""); err != nil {
		t.Fatalf("ApplyProjectOverrides(\"\"): %v", err)
	}
	if cfg.DefaultModel != "" || cfg.Theme != "" {
		t.Fatalf("empty dir should be a no-op, got defaultModel=%q theme=%q",
			cfg.DefaultModel, cfg.Theme)
	}
}

// TestApplyProjectOverridesBadFile checks that a malformed overlay surfaces the
// parse error rather than being silently ignored.
func TestApplyProjectOverridesBadFile(t *testing.T) {
	home := isolateHome(t)
	writeFile(t, filepath.Join(home, ".llamington", "config.json"),
		`{"models":[{"name":"a","model":"ollama:a:latest"}]}`)
	cfg, err := LoadTUI("")
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}

	project := t.TempDir()
	writeFile(t, filepath.Join(project, ".llamington", "config.json"), `{not valid json`)
	if err := cfg.ApplyProjectOverrides(project); err == nil {
		t.Fatal("ApplyProjectOverrides should fail on malformed JSON")
	}
}
