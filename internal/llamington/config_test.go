package llamington

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsBashCommandAllowed(t *testing.T) {
	cfg := &Config{
		AllowedBashPrefixes: []string{
			"git status",
			"git log",
			"git diff",
			"ls",
			"go test",
		},
	}

	tests := []struct {
		command string
		allowed bool
	}{
		// Exact matches
		{"git status", true},
		{"ls", true},

		// Prefix matches
		{"git status --short", true},
		{"git log --oneline -10", true},
		{"git diff HEAD", true},
		{"ls -la", true},
		{"go test ./...", true},

		// Not allowed
		{"rm -rf /", false},
		{"git push", false},   // git push not in list
		{"git commit", false}, // git commit not in list
		{"cat /etc/passwd", false},
		{"", false},

		// Partial matches shouldn't work
		{"listing", false}, // starts with "ls" but not as prefix
	}

	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			result := cfg.IsBashCommandAllowed(tt.command)
			if result != tt.allowed {
				t.Errorf("IsBashCommandAllowed(%q) = %v, want %v", tt.command, result, tt.allowed)
			}
		})
	}
}

func TestIsBashCommandAllowedEmptyPrefixes(t *testing.T) {
	cfg := &Config{
		AllowedBashPrefixes: []string{},
	}

	if cfg.IsBashCommandAllowed("git status") {
		t.Error("expected no commands allowed with empty prefix list")
	}
}

func TestIsBashCommandAllowedTrimsWhitespace(t *testing.T) {
	cfg := &Config{
		AllowedBashPrefixes: []string{"git status"},
	}

	// Commands with leading/trailing whitespace should still match
	if !cfg.IsBashCommandAllowed("  git status  ") {
		t.Error("expected whitespace-padded command to be allowed")
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.Model != "ollama:granite4:latest" {
		t.Errorf("expected default model 'ollama:granite4:latest', got %q", cfg.Model)
	}

	if cfg.RAG == nil {
		t.Fatal("expected RAG config to be set")
	}

	if !cfg.RAG.Enabled {
		t.Error("expected RAG to be enabled by default")
	}

	if cfg.RAG.EmbeddingModel != "nomic-embed-text" {
		t.Errorf("expected embedding model 'nomic-embed-text', got %q", cfg.RAG.EmbeddingModel)
	}

	if cfg.RAG.MinSimilarity != 0.4 {
		t.Errorf("expected MinSimilarity 0.4, got %f", cfg.RAG.MinSimilarity)
	}
}

func TestLoadConfigNonExistent(t *testing.T) {
	cfg, err := LoadConfig("/nonexistent/path/config.json")
	if err != nil {
		t.Fatalf("expected no error for nonexistent file, got %v", err)
	}

	// Should return default config
	if cfg.Model != "ollama:granite4:latest" {
		t.Error("expected default config for nonexistent file")
	}
}

func TestLoadConfigFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")

	content := `{
		"model": "ollama:llama3:latest",
		"theme": "dracula",
		"allowedBashPrefixes": ["git status", "make"]
	}`

	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if cfg.Model != "ollama:llama3:latest" {
		t.Errorf("expected model 'ollama:llama3:latest', got %q", cfg.Model)
	}

	if cfg.Theme != "dracula" {
		t.Errorf("expected theme 'dracula', got %q", cfg.Theme)
	}

	if len(cfg.AllowedBashPrefixes) != 2 {
		t.Errorf("expected 2 bash prefixes, got %d", len(cfg.AllowedBashPrefixes))
	}
}

func TestActiveModel(t *testing.T) {
	cfg := &Config{
		Models: []ModelConfig{
			{Name: "model1", Model: "ollama:model1"},
			{Name: "model2", Model: "ollama:model2"},
		},
	}

	// Default should be first model
	active := cfg.ActiveModel()
	if active.Name != "model1" {
		t.Errorf("expected 'model1', got %q", active.Name)
	}

	// Set to second model
	cfg.SetActiveModel(1)
	active = cfg.ActiveModel()
	if active.Name != "model2" {
		t.Errorf("expected 'model2', got %q", active.Name)
	}
}

func TestActiveModelFallbackToLegacy(t *testing.T) {
	cfg := &Config{
		Model:       "ollama:legacy:latest",
		ProviderURL: "http://example.com",
	}

	active := cfg.ActiveModel()
	if active.Model != "ollama:legacy:latest" {
		t.Errorf("expected legacy model, got %q", active.Model)
	}
	if active.ProviderURL != "http://example.com" {
		t.Errorf("expected legacy provider URL, got %q", active.ProviderURL)
	}
}

func TestSetActiveModelBounds(t *testing.T) {
	cfg := &Config{
		Models: []ModelConfig{
			{Name: "model1"},
			{Name: "model2"},
		},
	}

	// Out of bounds should be ignored
	cfg.SetActiveModel(99)
	if cfg.SelectedIndex() != 0 {
		t.Error("expected out-of-bounds set to be ignored")
	}

	cfg.SetActiveModel(-1)
	if cfg.SelectedIndex() != 0 {
		t.Error("expected negative index to be ignored")
	}
}

func TestHistoryAddAndNavigate(t *testing.T) {
	h := NewHistory(100)

	h.Add("first command")
	h.Add("second command")
	h.Add("third command")

	// Navigate up (older)
	text, changed := h.Up("current input")
	if !changed || text != "third command" {
		t.Errorf("expected 'third command', got %q", text)
	}

	text, _ = h.Up("")
	if text != "second command" {
		t.Errorf("expected 'second command', got %q", text)
	}

	// Navigate down (newer)
	text, _ = h.Down("")
	if text != "third command" {
		t.Errorf("expected 'third command', got %q", text)
	}
}

func TestHistoryDeduplicates(t *testing.T) {
	h := NewHistory(100)

	h.Add("same command")
	h.Add("same command") // Should not add duplicate

	// Should only have one entry
	text, changed := h.Up("")
	if !changed || text != "same command" {
		t.Errorf("expected 'same command', got %q", text)
	}

	// Going up again should stay at oldest
	text, changed = h.Up("")
	if changed {
		t.Error("expected no change when at oldest entry")
	}
}

func TestHistoryReset(t *testing.T) {
	h := NewHistory(100)
	h.Add("command")

	// Navigate
	h.Up("")

	// Reset
	h.Reset()

	// Down should return current input (not navigating)
	text, changed := h.Down("current")
	if changed {
		t.Error("expected no change after reset")
	}
	if text != "current" {
		t.Errorf("expected 'current', got %q", text)
	}
}
