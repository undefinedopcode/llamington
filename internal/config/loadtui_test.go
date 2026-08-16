package config

import (
	"os"
	"path/filepath"
	"testing"
)

// writeFile is a small helper that creates parent dirs and writes a file.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// isolateHome points ~ at a temp dir for the duration of the test so the legacy
// fallback chain reads only files this test created.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

// TestLoadTUINewFile loads the canonical ~/.llamington/config.json.
func TestLoadTUINewFile(t *testing.T) {
	home := isolateHome(t)
	writeFile(t, filepath.Join(home, ".llamington", "config.json"),
		`{"theme":"nord","models":[{"name":"a","model":"ollama:a"}]}`)

	cfg, err := LoadTUI("")
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}
	if cfg.Theme != "nord" {
		t.Errorf("theme: got %q, want nord", cfg.Theme)
	}
	if len(cfg.Models) != 1 || cfg.Models[0].Model != "ollama:a" {
		t.Errorf("models: got %+v", cfg.Models)
	}
}

// TestLoadTUILegacySettingsOnly falls back to the old TUI settings.json.
func TestLoadTUILegacySettingsOnly(t *testing.T) {
	home := isolateHome(t)
	writeFile(t, filepath.Join(home, ".llamington", "settings.json"),
		`{"theme":"dracula","allowedBashPrefixes":["git status"]}`)

	cfg, err := LoadTUI("")
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}
	if cfg.Theme != "dracula" {
		t.Errorf("theme: got %q, want dracula", cfg.Theme)
	}
	if len(cfg.AllowedBashPrefixes) != 1 || cfg.AllowedBashPrefixes[0] != "git status" {
		t.Errorf("prefixes: got %+v", cfg.AllowedBashPrefixes)
	}
	// Save target must be the canonical file so the first save migrates.
	if want := filepath.Join(home, ".llamington", "config.json"); cfg.configPath != want {
		t.Errorf("configPath: got %q, want %q", cfg.configPath, want)
	}
}

// TestLoadTUILegacyYAMLOnly falls back to the old server config.yaml.
func TestLoadTUILegacyYAMLOnly(t *testing.T) {
	home := isolateHome(t)
	writeFile(t, filepath.Join(home, ".ollama-acp", "config.yaml"),
		"model: ollama:legacy\ntranscriptDir: /tmp/x\n")

	cfg, err := LoadTUI("")
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}
	if cfg.Model != "ollama:legacy" {
		t.Errorf("model: got %q, want ollama:legacy", cfg.Model)
	}
	if cfg.TranscriptDir != "/tmp/x" {
		t.Errorf("transcriptDir: got %q", cfg.TranscriptDir)
	}
	// Legacy model migrates into Models for TUI selection.
	if len(cfg.Models) != 1 || cfg.Models[0].Model != "ollama:legacy" {
		t.Errorf("legacy model migration: got %+v", cfg.Models)
	}
}

// TestLoadTUIPrefersNewOverLegacy: when both exist, the new file wins.
func TestLoadTUIPrefersNewOverLegacy(t *testing.T) {
	home := isolateHome(t)
	writeFile(t, filepath.Join(home, ".llamington", "config.json"),
		`{"theme":"new-theme"}`)
	writeFile(t, filepath.Join(home, ".llamington", "settings.json"),
		`{"theme":"old-theme"}`)
	writeFile(t, filepath.Join(home, ".ollama-acp", "config.yaml"),
		"theme: yaml-theme\n")

	cfg, err := LoadTUI("")
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}
	if cfg.Theme != "new-theme" {
		t.Errorf("theme: got %q, want new-theme", cfg.Theme)
	}
}

// TestLoadTUIMigrationSavesNewFileLeavingLegacyIntact verifies migration is
// lossless: Save writes the canonical file and never touches the legacy file.
func TestLoadTUIMigrationSavesNewFileLeavingLegacyIntact(t *testing.T) {
	home := isolateHome(t)
	legacy := filepath.Join(home, ".llamington", "settings.json")
	legacyContent := `{"theme":"dracula","model":"ollama:foo"}`
	writeFile(t, legacy, legacyContent)

	cfg, err := LoadTUI("")
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}

	if err := cfg.SetTheme("gruvbox"); err != nil {
		t.Fatalf("SetTheme: %v", err)
	}

	// New canonical file exists with the updated theme.
	newFile := filepath.Join(home, ".llamington", "config.json")
	if _, err := os.Stat(newFile); err != nil {
		t.Fatalf("canonical file not written: %v", err)
	}
	saved, err := LoadTUI("")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if saved.Theme != "gruvbox" {
		t.Errorf("reloaded theme: got %q, want gruvbox", saved.Theme)
	}

	// Legacy file is untouched.
	got, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatalf("read legacy: %v", err)
	}
	if string(got) != legacyContent {
		t.Errorf("legacy file was rewritten:\n got %q\nwant %q", string(got), legacyContent)
	}
}

// TestLoadTUIExplicitPathNoLegacyFallback: a custom -config path is loaded in
// isolation; a missing custom path must not pull in the user's legacy files.
func TestLoadTUIExplicitPathNoLegacyFallback(t *testing.T) {
	home := isolateHome(t)
	// A legacy file that must be ignored for a custom path.
	writeFile(t, filepath.Join(home, ".llamington", "settings.json"),
		`{"theme":"should-not-load"}`)

	cfg, err := LoadTUI(filepath.Join(home, "custom", "does-not-exist.json"))
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}
	if cfg.Theme == "should-not-load" {
		t.Error("custom path incorrectly fell back to legacy settings.json")
	}
	// Defaults returned.
	if cfg.Model != "ollama:granite4:latest" {
		t.Errorf("model: got %q, want default", cfg.Model)
	}
}

// TestModelConfigResolveAPIKeyDelegates verifies ModelConfig.ResolveAPIKey uses
// the shared resolver (including the anthropic branch the old copy lacked).
func TestModelConfigResolveAPIKeyDelegates(t *testing.T) {
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "MISTRAL_API_KEY", "XAI_API_KEY", APIKeyEnvVar} {
		t.Setenv(k, "")
	}
	t.Setenv("ANTHROPIC_API_KEY", "ak")

	m := ModelConfig{Model: "anthropic:claude"}
	if got := m.ResolveAPIKey(); got != "ak" {
		t.Errorf("ModelConfig.ResolveAPIKey: got %q, want ak", got)
	}

	// Explicit key wins.
	m2 := ModelConfig{Model: "anthropic:claude", APIKey: "explicit"}
	if got := m2.ResolveAPIKey(); got != "explicit" {
		t.Errorf("explicit key: got %q, want explicit", got)
	}
}

// TestForModelFoldsActiveModel checks ForModel folds a ModelConfig onto the
// top-level agent fields while preserving other sections, applying the /v1
// strip and key resolution.
func TestForModelFoldsActiveModel(t *testing.T) {
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "MISTRAL_API_KEY", "XAI_API_KEY", APIKeyEnvVar} {
		t.Setenv(k, "")
	}
	t.Setenv("OPENAI_API_KEY", "ok")

	base := DefaultConfig()
	base.TranscriptDir = "/keep/me"
	m := ModelConfig{Model: "openai:gpt-4", ProviderURL: "http://host/v1", ContextSize: 4096}

	got := base.ForModel(m)
	if got.Model != "openai:gpt-4" {
		t.Errorf("model: got %q", got.Model)
	}
	if got.ProviderURL != "http://host" {
		t.Errorf("providerURL /v1 strip: got %q", got.ProviderURL)
	}
	if got.APIKey != "ok" {
		t.Errorf("apiKey resolution: got %q", got.APIKey)
	}
	if got.ContextSize != 4096 {
		t.Errorf("contextSize: got %d", got.ContextSize)
	}
	// Other sections preserved.
	if got.TranscriptDir != "/keep/me" {
		t.Errorf("transcriptDir not preserved: got %q", got.TranscriptDir)
	}
	// Original untouched (ForModel copies).
	if base.Model == "openai:gpt-4" {
		t.Error("ForModel mutated the receiver")
	}
}
