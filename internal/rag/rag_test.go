package rag

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseMarkdownString(t *testing.T) {
	input := `# Project Title

## First Section
This is the content of the first section.
It has multiple lines.

## Second Section
Content of second section.

## Third Section
Third section content.
`

	fragments := ParseMarkdownString(input, "test")

	if len(fragments) != 3 {
		t.Fatalf("expected 3 fragments, got %d", len(fragments))
	}

	// Check first fragment
	if fragments[0].Section != "First Section" {
		t.Errorf("expected section 'First Section', got %q", fragments[0].Section)
	}
	if fragments[0].Source != "test" {
		t.Errorf("expected source 'test', got %q", fragments[0].Source)
	}
	if fragments[0].ID != "test-0" {
		t.Errorf("expected ID 'test-0', got %q", fragments[0].ID)
	}

	// Check second fragment
	if fragments[1].Section != "Second Section" {
		t.Errorf("expected section 'Second Section', got %q", fragments[1].Section)
	}

	// Check third fragment
	if fragments[2].Section != "Third Section" {
		t.Errorf("expected section 'Third Section', got %q", fragments[2].Section)
	}
}

func TestParseMarkdownStringSkipsTopLevelHeading(t *testing.T) {
	input := `# This Should Be Skipped

Some content before any section (should be ignored).

## Actual Section
This content should be captured.
`

	fragments := ParseMarkdownString(input, "test")

	if len(fragments) != 1 {
		t.Fatalf("expected 1 fragment, got %d", len(fragments))
	}

	if fragments[0].Section != "Actual Section" {
		t.Errorf("expected 'Actual Section', got %q", fragments[0].Section)
	}
}

func TestParseMarkdownStringEmptySections(t *testing.T) {
	input := `## Empty Section

## Section With Content
Actual content here.

## Another Empty

`

	fragments := ParseMarkdownString(input, "test")

	// Only the section with content should be captured
	if len(fragments) != 1 {
		t.Fatalf("expected 1 fragment (only non-empty), got %d", len(fragments))
	}

	if fragments[0].Section != "Section With Content" {
		t.Errorf("expected 'Section With Content', got %q", fragments[0].Section)
	}
}

func TestLoadMarkdownFile(t *testing.T) {
	// Create temp file
	dir := t.TempDir()
	path := filepath.Join(dir, "TEST.md")

	content := `# Test File

## Build Command
Run make to build.

## Test Command
Run go test ./...
`

	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write temp file: %v", err)
	}

	fragments, err := LoadMarkdownFile(path)
	if err != nil {
		t.Fatalf("LoadMarkdownFile failed: %v", err)
	}

	if len(fragments) != 2 {
		t.Fatalf("expected 2 fragments, got %d", len(fragments))
	}

	// Check source paths
	if fragments[0].Source != path {
		t.Errorf("expected source %q, got %q", path, fragments[0].Source)
	}

	// Check IDs include filename
	if fragments[0].ID != "TEST.md-0" {
		t.Errorf("expected ID 'TEST.md-0', got %q", fragments[0].ID)
	}
}

func TestLoadMarkdownFileNotFound(t *testing.T) {
	_, err := LoadMarkdownFile("/nonexistent/path/file.md")
	if err == nil {
		t.Error("expected error for nonexistent file")
	}
}

func TestDefaultFragments(t *testing.T) {
	fragments := DefaultFragments()

	if len(fragments) == 0 {
		t.Error("expected default fragments, got none")
	}

	// All defaults should have source "builtin"
	for _, f := range fragments {
		if f.Source != "builtin" {
			t.Errorf("expected source 'builtin', got %q", f.Source)
		}
	}

	// Check that we have some expected sections
	sections := make(map[string]bool)
	for _, f := range fragments {
		sections[f.Section] = true
	}

	expectedSections := []string{
		"Check for unstaged or modified files",
		"Find files by name or pattern",
		"Read file contents",
	}

	for _, expected := range expectedSections {
		if !sections[expected] {
			t.Errorf("missing expected section %q", expected)
		}
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if !cfg.Enabled {
		t.Error("expected Enabled=true by default")
	}

	if cfg.EmbeddingModel != "nomic-embed-text" {
		t.Errorf("expected EmbeddingModel 'nomic-embed-text', got %q", cfg.EmbeddingModel)
	}

	if cfg.EmbeddingURL != "http://localhost:11434/api" {
		t.Errorf("expected EmbeddingURL 'http://localhost:11434/api', got %q", cfg.EmbeddingURL)
	}

	if cfg.MaxFragments != 3 {
		t.Errorf("expected MaxFragments 3, got %d", cfg.MaxFragments)
	}

	if cfg.MinSimilarity != 0.4 {
		t.Errorf("expected MinSimilarity 0.4, got %f", cfg.MinSimilarity)
	}
}

func TestNewManagerDefaults(t *testing.T) {
	cfg := Config{Enabled: true}
	mgr := NewManager(cfg)

	if mgr.config.EmbeddingURL != "http://localhost:11434/api" {
		t.Errorf("expected default EmbeddingURL, got %q", mgr.config.EmbeddingURL)
	}
}

func TestStatusFormatting(t *testing.T) {
	status := Status{
		Enabled:        true,
		Functional:     true,
		EmbeddingModel: "nomic-embed-text",
		EmbeddingURL:   "http://localhost:11434/api",
		FragmentCount:  5,
		MaxFragments:   3,
		MinSimilarity:  0.4,
	}

	formatted := status.FormatStatus()

	if formatted == "" {
		t.Error("expected non-empty formatted status")
	}

	// Check key info is present
	if !contains(formatted, "enabled") {
		t.Error("expected 'enabled' in status")
	}
	if !contains(formatted, "nomic-embed-text") {
		t.Error("expected model name in status")
	}
	if !contains(formatted, "5") {
		t.Error("expected fragment count in status")
	}
}

func TestStatusFormattingDisabled(t *testing.T) {
	status := Status{
		Enabled: false,
	}

	formatted := status.FormatStatus()

	if !contains(formatted, "disabled") {
		t.Error("expected 'disabled' in status when not enabled")
	}
}

func TestStatusFormattingNotFunctional(t *testing.T) {
	status := Status{
		Enabled:    true,
		Functional: false,
		Error:      "embedding model not found",
	}

	formatted := status.FormatStatus()

	if !contains(formatted, "not functional") {
		t.Error("expected 'not functional' in status")
	}
	if !contains(formatted, "embedding model not found") {
		t.Error("expected error message in status")
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsHelper(s, substr))
}

func containsHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
