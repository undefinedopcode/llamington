package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.Model != "ollama:granite4:latest" {
		t.Errorf("expected model 'ollama:granite4:latest', got %q", cfg.Model)
	}

	if cfg.TranscriptDir != "~/.llamington/transcripts" {
		t.Errorf("expected TranscriptDir '~/.llamington/transcripts', got %q", cfg.TranscriptDir)
	}

	if cfg.RAG == nil {
		t.Fatal("expected RAG config to be set")
	}

	if !cfg.RAG.Enabled {
		t.Error("expected RAG.Enabled to be true")
	}

	if cfg.RAG.EmbeddingModel != "nomic-embed-text" {
		t.Errorf("expected EmbeddingModel 'nomic-embed-text', got %q", cfg.RAG.EmbeddingModel)
	}

	if cfg.RAG.EmbeddingURL != "" {
		t.Errorf("expected RAG.EmbeddingURL to be empty in DefaultConfig (resolved per-backend at runtime), got %q", cfg.RAG.EmbeddingURL)
	}

	if cfg.RAG.MaxFragments != 3 {
		t.Errorf("expected MaxFragments 3, got %d", cfg.RAG.MaxFragments)
	}

	if cfg.RAG.MinSimilarity != 0.4 {
		t.Errorf("expected MinSimilarity 0.4, got %f", cfg.RAG.MinSimilarity)
	}

	// TUI defaults: inline image previews on, with the default row cap.
	if cfg.TUI == nil {
		t.Fatal("expected TUI config to be set")
	}
	if !cfg.TUI.InlineImages {
		t.Error("expected TUI.InlineImages to be true")
	}
	if cfg.TUI.MaxImageRows != 18 {
		t.Errorf("expected TUI.MaxImageRows 18, got %d", cfg.TUI.MaxImageRows)
	}
}

func TestDefaultConfigPath(t *testing.T) {
	path := DefaultConfigPath()
	if path != "~/.ollama-acp/config.yaml" {
		t.Errorf("expected '~/.ollama-acp/config.yaml', got %q", path)
	}
}

func TestLoadNonExistentFile(t *testing.T) {
	cfg, err := Load("/nonexistent/path/config.yaml")
	if err != nil {
		t.Fatalf("expected no error for nonexistent file, got %v", err)
	}

	// Should return default config
	if cfg.Model != "ollama:granite4:latest" {
		t.Error("expected default config for nonexistent file")
	}
}

func TestLoadValidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	content := `
model: ollama:llama3:latest
providerUrl: http://example.com:11434
transcriptDir: /tmp/transcripts
`

	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.Model != "ollama:llama3:latest" {
		t.Errorf("expected model 'ollama:llama3:latest', got %q", cfg.Model)
	}

	if cfg.ProviderURL != "http://example.com:11434" {
		t.Errorf("expected providerUrl 'http://example.com:11434', got %q", cfg.ProviderURL)
	}

	if cfg.TranscriptDir != "/tmp/transcripts" {
		t.Errorf("expected transcriptDir '/tmp/transcripts', got %q", cfg.TranscriptDir)
	}
}

func TestLoadInvalidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	content := `
model: [invalid yaml
  this is broken
`

	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	_, err := Load(path)
	if err == nil {
		t.Error("expected error for invalid YAML")
	}
}

func TestLoadAppliesRAGDefaultsWhenNil(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	// Config without RAG section
	content := `
model: ollama:test:latest
`

	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// RAG should have defaults applied
	if cfg.RAG == nil {
		t.Fatal("expected RAG defaults to be applied")
	}

	if !cfg.RAG.Enabled {
		t.Error("expected RAG.Enabled default to be true")
	}

	if cfg.RAG.EmbeddingModel != "nomic-embed-text" {
		t.Errorf("expected default EmbeddingModel, got %q", cfg.RAG.EmbeddingModel)
	}
}

func TestLoadMergesPartialRAGConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	// Config with partial RAG section
	content := `
model: ollama:test:latest
rag:
  enabled: true
  embeddingModel: custom-embed
`

	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Custom value should be preserved
	if cfg.RAG.EmbeddingModel != "custom-embed" {
		t.Errorf("expected custom EmbeddingModel, got %q", cfg.RAG.EmbeddingModel)
	}

	// Missing values should get defaults
	if cfg.RAG.EmbeddingURL != "http://localhost:11434/api" {
		t.Errorf("expected default EmbeddingURL, got %q", cfg.RAG.EmbeddingURL)
	}

	if cfg.RAG.MaxFragments != 3 {
		t.Errorf("expected default MaxFragments 3, got %d", cfg.RAG.MaxFragments)
	}

	if cfg.RAG.MinSimilarity != 0.4 {
		t.Errorf("expected default MinSimilarity 0.4, got %f", cfg.RAG.MinSimilarity)
	}
}

func TestLoadFullRAGConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	content := `
model: ollama:test:latest
rag:
  enabled: false
  embeddingModel: mxbai-embed-large
  embeddingUrl: http://remote:11434/api
  maxFragments: 5
  minSimilarity: 0.6
`

	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.RAG.Enabled {
		t.Error("expected RAG.Enabled to be false")
	}

	if cfg.RAG.EmbeddingModel != "mxbai-embed-large" {
		t.Errorf("expected EmbeddingModel 'mxbai-embed-large', got %q", cfg.RAG.EmbeddingModel)
	}

	if cfg.RAG.EmbeddingURL != "http://remote:11434/api" {
		t.Errorf("expected EmbeddingURL 'http://remote:11434/api', got %q", cfg.RAG.EmbeddingURL)
	}

	if cfg.RAG.MaxFragments != 5 {
		t.Errorf("expected MaxFragments 5, got %d", cfg.RAG.MaxFragments)
	}

	if cfg.RAG.MinSimilarity != 0.6 {
		t.Errorf("expected MinSimilarity 0.6, got %f", cfg.RAG.MinSimilarity)
	}
}

// TestLoadEmbeddingBackendConfig verifies the embedding-backend fields parse
// from config for both RAG and memory.
func TestLoadEmbeddingBackendConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := `
model: ollama:test:latest
rag:
  enabled: true
  embeddingModel: voyage-3-large
  embeddingBackend: voyage
  embeddingApiKey: rag-voyage-key
memory:
  enabled: true
  embeddingBackend: voyage
  embeddingApiKey: mem-voyage-key
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.RAG.EmbeddingBackend != "voyage" {
		t.Errorf("RAG.EmbeddingBackend = %q, want voyage", cfg.RAG.EmbeddingBackend)
	}
	if cfg.RAG.EmbeddingAPIKey != "rag-voyage-key" {
		t.Errorf("RAG.EmbeddingAPIKey = %q, want rag-voyage-key", cfg.RAG.EmbeddingAPIKey)
	}
	if cfg.Memory.EmbeddingBackend != "voyage" {
		t.Errorf("Memory.EmbeddingBackend = %q, want voyage", cfg.Memory.EmbeddingBackend)
	}
	if cfg.Memory.EmbeddingAPIKey != "mem-voyage-key" {
		t.Errorf("Memory.EmbeddingAPIKey = %q, want mem-voyage-key", cfg.Memory.EmbeddingAPIKey)
	}
}

// TestLoadCloudBackendDoesNotDefaultOllamaURL is a regression test: a cloud
// embedding backend (voyage, openai-compat) that omits embeddingUrl must NOT
// have the default localhost Ollama endpoint populated in its place, or
// embedding requests route to Ollama instead of the cloud provider.
func TestLoadCloudBackendDoesNotDefaultOllamaURL(t *testing.T) {
	for _, backend := range []string{"voyage", "openai-compat"} {
		t.Run(backend, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yaml")
			content := "model: ollama:test:latest\nrag:\n  enabled: true\n  embeddingModel: embed-model\n  embeddingBackend: " + backend + "\n  embeddingApiKey: cloud-key\n"
			if err := os.WriteFile(path, []byte(content), 0644); err != nil {
				t.Fatalf("write: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.RAG.EmbeddingURL != "" {
				t.Errorf("RAG.EmbeddingURL = %q, want empty for %s backend (must not default to Ollama)", cfg.RAG.EmbeddingURL, backend)
			}
		})
	}

	// The Ollama backend (or unset) still defaults to the local endpoint.
	t.Run("ollama-defaults-url", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(path, []byte("model: ollama:test:latest\nrag:\n  enabled: true\n  embeddingModel: nomic-embed-text\n"), 0644); err != nil {
			t.Fatalf("write: %v", err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.RAG.EmbeddingURL == "" {
			t.Error("RAG.EmbeddingURL should default to the local Ollama endpoint for the Ollama backend")
		}
	})
}

func TestLoadExpandsTildePath(t *testing.T) {
	// This test verifies ~ expansion works, though we can't easily test
	// the actual home directory expansion without mocking

	// Loading from ~/ path that doesn't exist should return defaults
	cfg, err := Load("~/nonexistent-ollama-acp-test-config.yaml")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	// Should return defaults since file doesn't exist
	if cfg.Model != "ollama:granite4:latest" {
		t.Error("expected default config")
	}
}

func TestResolveAPIKey(t *testing.T) {
	// Isolate provider-specific and fallback env vars for this test.
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "MISTRAL_API_KEY", "XAI_API_KEY", APIKeyEnvVar} {
		t.Setenv(k, "")
	}

	// Explicit key always wins.
	if got := ResolveAPIKey("openai:gpt-4", "explicit"); got != "explicit" {
		t.Errorf("explicit key: got %q, want %q", got, "explicit")
	}

	// Provider-specific env var is used when no explicit key is given.
	t.Setenv("OPENAI_API_KEY", "openai-key")
	if got := ResolveAPIKey("openai:gpt-4", ""); got != "openai-key" {
		t.Errorf("openai env: got %q, want %q", got, "openai-key")
	}

	// Anthropic uses its own env var (regression: the old llamington copy of
	// this resolver omitted the anthropic + fallback branches).
	t.Setenv("ANTHROPIC_API_KEY", "anthropic-key")
	if got := ResolveAPIKey("anthropic:claude", ""); got != "anthropic-key" {
		t.Errorf("anthropic env: got %q, want %q", got, "anthropic-key")
	}

	// xAI uses XAI_API_KEY (matches the xAI docs convention).
	t.Setenv("XAI_API_KEY", "xai-key")
	if got := ResolveAPIKey("xai:grok-4.6", ""); got != "xai-key" {
		t.Errorf("xai env: got %q, want %q", got, "xai-key")
	}

	// Dedicated fallback var is used for providers without a specific var
	// (e.g. the TUI spawn path passing OLLAMA_ACP_API_KEY for an ollama model).
	t.Setenv(APIKeyEnvVar, "fallback-key")
	if got := ResolveAPIKey("ollama:llama3", ""); got != "fallback-key" {
		t.Errorf("fallback env: got %q, want %q", got, "fallback-key")
	}

	// Fallback also applies when the provider-specific var is empty.
	t.Setenv("OPENAI_API_KEY", "")
	if got := ResolveAPIKey("openai:gpt-4", ""); got != "fallback-key" {
		t.Errorf("fallback for openai without OPENAI_API_KEY: got %q, want %q", got, "fallback-key")
	}
}

func TestLoadPreservesProviderURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	content := `
model: openai:gpt-4
providerUrl: https://api.openai.com/v1
`

	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.ProviderURL != "https://api.openai.com/v1" {
		t.Errorf("expected ProviderURL preserved, got %q", cfg.ProviderURL)
	}
}
