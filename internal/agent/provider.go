package agent

import (
	"fmt"
	"strings"
)

// ContextSizer is an optional interface a Provider may implement to report the
// context-window size of a model. Providers that cannot introspect model
// metadata simply do not implement it; callers use a type assertion and fall
// back to a default when the assertion fails.
//
// A return value of 0 means "unknown" (the model was not found or the endpoint
// did not report a context length).
type ContextSizer interface {
	GetModelContextSize(model string) int
}

// DefaultProviderURL returns the default provider base URL for a model spec
// when no explicit URL is configured. The choice is driven by the "provider:"
// prefix on the spec; anything without a known cloud prefix defaults to a local
// Ollama endpoint.
func DefaultProviderURL(modelSpec string) string {
	switch {
	case strings.HasPrefix(modelSpec, "mistral:"):
		return "https://api.mistral.ai"
	case strings.HasPrefix(modelSpec, "anthropic:"):
		return "https://api.anthropic.com"
	default:
		return "http://localhost:11434"
	}
}

// NewProvider is the single factory for constructing an LLM Provider from a
// model spec, a provider base URL, and an API key. It is the one place that
// parses the "provider:" prefix (ollama: / openai: / anthropic: / mistral:) and
// reconciles it with URL-based heuristics.
//
// Selection rules (order matters — Anthropic is checked before OpenAI because
// the OpenAI "/v1" URL heuristic is broad and would otherwise swallow Anthropic
// endpoints):
//
//   - anthropic: prefix, or a URL containing "anthropic.com"      -> Anthropic
//   - openai:/mistral: prefix, or a URL containing "openai.com",
//     "mistral.ai", or "/v1"                                      -> OpenAI-compatible
//   - otherwise                                                   -> Ollama
//
// If providerURL is empty, it is defaulted from the model spec via
// DefaultProviderURL. The API key is used as-is; key resolution from the
// environment is the caller's responsibility (see internal/config.ResolveAPIKey).
func NewProvider(modelSpec, providerURL, apiKey string) (Provider, error) {
	if modelSpec == "" {
		return nil, fmt.Errorf("model spec is required")
	}

	if providerURL == "" {
		providerURL = DefaultProviderURL(modelSpec)
	}

	switch {
	case strings.HasPrefix(modelSpec, "anthropic:") ||
		strings.Contains(providerURL, "anthropic.com"):
		return NewAnthropicProvider(providerURL, apiKey), nil
	case strings.HasPrefix(modelSpec, "openai:") ||
		strings.HasPrefix(modelSpec, "mistral:") ||
		strings.Contains(providerURL, "openai.com") ||
		strings.Contains(providerURL, "mistral.ai") ||
		strings.Contains(providerURL, "/v1"):
		return NewOpenAIProvider(providerURL, apiKey), nil
	default:
		return NewOllamaProvider(providerURL), nil
	}
}
