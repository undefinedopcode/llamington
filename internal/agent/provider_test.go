package agent

import (
	"testing"
)

// providerBaseURL extracts the (unexported) baseURL from a constructed provider
// so the factory's URL normalization can be asserted.
func providerBaseURL(t *testing.T, p Provider) string {
	t.Helper()
	switch v := p.(type) {
	case *OllamaProvider:
		return v.baseURL
	case *OpenAIProvider:
		return v.baseURL
	case *AnthropicProvider:
		return v.baseURL
	default:
		t.Fatalf("unknown provider type %T", p)
		return ""
	}
}

func TestNewProvider(t *testing.T) {
	tests := []struct {
		name        string
		modelSpec   string
		providerURL string
		wantType    string // "ollama" | "openai" | "anthropic"
		wantURL     string
	}{
		// Bare model, no URL -> Ollama at localhost.
		{"bare ollama default", "llama3", "", "ollama", "http://localhost:11434"},
		{"ollama prefix default", "ollama:llama3", "", "ollama", "http://localhost:11434"},

		// Cloud prefixes drive the default URL when none is given.
		{"anthropic prefix default", "anthropic:claude-3-5-sonnet", "", "anthropic", "https://api.anthropic.com"},
		{"mistral prefix default", "mistral:large", "", "openai", "https://api.mistral.ai/v1"},
		// openai: has no special default URL, so it falls back to localhost and
		// then the OpenAI provider appends /v1.
		{"openai prefix default", "openai:gpt-4o", "", "openai", "http://localhost:11434/v1"},
		// xai: defaults to the xAI API (OpenAI-compatible endpoint).
		{"xai prefix default", "xai:grok-4.6", "", "openai", "https://api.x.ai/v1"},

		// URL heuristics select the provider when there's no known prefix.
		{"url anthropic.com", "some-model", "https://api.anthropic.com", "anthropic", "https://api.anthropic.com"},
		{"url openai.com", "some-model", "https://api.openai.com", "openai", "https://api.openai.com/v1"},
		{"url mistral.ai", "some-model", "https://api.mistral.ai", "openai", "https://api.mistral.ai/v1"},
		{"url api.x.ai", "some-model", "https://api.x.ai", "openai", "https://api.x.ai/v1"},
		{"url /v1 broad match", "some-model", "http://box:8080/v1", "openai", "http://box:8080/v1"},

		// Anthropic is checked before OpenAI: an anthropic.com URL must not be
		// captured by the broad /v1 OpenAI heuristic.
		{"anthropic url with v1", "some-model", "https://api.anthropic.com/v1", "anthropic", "https://api.anthropic.com/v1"},

		// Ollama URL normalization strips a trailing slash. (A URL ending in
		// /v1 is intentionally routed to the OpenAI-compatible provider by the
		// broad /v1 heuristic, so it is not an Ollama case.)
		{"ollama trailing slash", "llama3", "http://localhost:11434/", "ollama", "http://localhost:11434"},

		// Explicit URL overrides the prefix-based default.
		{"anthropic prefix explicit url", "anthropic:claude", "https://proxy.example/anthropic", "anthropic", "https://proxy.example/anthropic"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := NewProvider(tc.modelSpec, tc.providerURL, "test-key")
			if err != nil {
				t.Fatalf("NewProvider(%q, %q) error: %v", tc.modelSpec, tc.providerURL, err)
			}

			var gotType string
			switch p.(type) {
			case *OllamaProvider:
				gotType = "ollama"
			case *OpenAIProvider:
				gotType = "openai"
			case *AnthropicProvider:
				gotType = "anthropic"
			default:
				t.Fatalf("unexpected provider type %T", p)
			}
			if gotType != tc.wantType {
				t.Errorf("provider type = %q, want %q", gotType, tc.wantType)
			}
			if got := providerBaseURL(t, p); got != tc.wantURL {
				t.Errorf("baseURL = %q, want %q", got, tc.wantURL)
			}
		})
	}
}

func TestNewProviderEmptyModelSpec(t *testing.T) {
	if _, err := NewProvider("", "http://localhost:11434", ""); err == nil {
		t.Fatal("expected error for empty model spec, got nil")
	}
}

func TestDefaultProviderURL(t *testing.T) {
	tests := []struct {
		modelSpec string
		want      string
	}{
		{"mistral:large", "https://api.mistral.ai"},
		{"anthropic:claude", "https://api.anthropic.com"},
		{"xai:grok-4.6", "https://api.x.ai"},
		{"openai:gpt-4o", "http://localhost:11434"},
		{"llama3", "http://localhost:11434"},
		{"ollama:llama3", "http://localhost:11434"},
	}
	for _, tc := range tests {
		if got := DefaultProviderURL(tc.modelSpec); got != tc.want {
			t.Errorf("DefaultProviderURL(%q) = %q, want %q", tc.modelSpec, got, tc.want)
		}
	}
}

// TestContextSizerAssertion verifies that only the Ollama provider satisfies the
// optional ContextSizer interface, so bridge's interface assertion selects it
// and falls through for the others.
func TestContextSizerAssertion(t *testing.T) {
	ollama, err := NewProvider("llama3", "", "")
	if err != nil {
		t.Fatalf("NewProvider ollama: %v", err)
	}
	if _, ok := ollama.(ContextSizer); !ok {
		t.Error("OllamaProvider should satisfy ContextSizer")
	}

	openai, err := NewProvider("openai:gpt-4o", "https://api.openai.com", "")
	if err != nil {
		t.Fatalf("NewProvider openai: %v", err)
	}
	if _, ok := openai.(ContextSizer); ok {
		t.Error("OpenAIProvider should not satisfy ContextSizer")
	}

	anthropic, err := NewProvider("anthropic:claude", "", "")
	if err != nil {
		t.Fatalf("NewProvider anthropic: %v", err)
	}
	if _, ok := anthropic.(ContextSizer); ok {
		t.Error("AnthropicProvider should not satisfy ContextSizer")
	}
}

// compile-time guarantee that *OllamaProvider implements ContextSizer.
var _ ContextSizer = (*OllamaProvider)(nil)

// TestNewProvider_ClaudeCodePrefix verifies that "claude:" and "claude-code:"
// model specs route to the ClaudeCodeProvider (regardless of providerURL/apiKey,
// which the CLI provider ignores — it reads ANTHROPIC_API_KEY from the env).
func TestNewProvider_ClaudeCodePrefix(t *testing.T) {
	for _, spec := range []string{"claude:sonnet", "claude-code:opus", "claude:"} {
		p, err := NewProvider(spec, "https://api.anthropic.com", "key")
		if err != nil {
			t.Fatalf("NewProvider(%q): %v", spec, err)
		}
		if _, ok := p.(*ClaudeCodeProvider); !ok {
			t.Fatalf("NewProvider(%q) = %T, want *ClaudeCodeProvider", spec, p)
		}
	}
}
