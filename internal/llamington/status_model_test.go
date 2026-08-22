package llamington

import (
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/config"
)

// contextInfoUpdate builds a context_info SessionUpdate carrying the reported
// model spec, mirroring what the server sends after a /model switch.
func contextInfoUpdate(model string) acp.SessionUpdate {
	return acp.SessionUpdate{
		SessionUpdate:    acp.UpdateTypeContextInfo,
		EstimatedTokens:  100,
		MaxTokens:        8192,
		Model:            model,
	}
}

// TestStatusModelUpdatesAfterServerModelSwitch is the regression guard for the
// stale-model-label bug: a server-side /model switch swaps the agent in place
// and reports the new model via context_info, but never touches m.config, so
// the status line must read the live label from the update rather than from
// config.ActiveModel().
func TestStatusModelUpdatesAfterServerModelSwitch(t *testing.T) {
	m := newStreamingTestModel()
	m.config = &Config{
		Models: []config.ModelConfig{
			{Name: "granite", Model: "ollama:granite4:latest"},
			{Name: "kimi", Model: "openai:kimi-k2.7:latest"},
		},
	}

	// Before any context_info arrives, the label falls back to the configured
	// active model (first entry).
	if got := m.renderStatus(); !strings.Contains(got, "granite") {
		t.Fatalf("expected fallback label 'granite' in status line, got: %q", got)
	}

	// A context_info update reporting a different (server-switched) model must
	// update the status line to the friendly name.
	m.handleSessionUpdate(contextInfoUpdate("openai:kimi-k2.7:latest"))
	got := m.renderStatus()
	if !strings.Contains(got, "kimi") {
		t.Fatalf("status line did not reflect server-side model switch; got: %q", got)
	}
	if strings.Contains(got, "granite") {
		t.Fatalf("status line still shows stale model 'granite'; got: %q", got)
	}
}

// TestDisplayModelNameFallback verifies the label resolver: live model spec is
// mapped back to the friendly config Name, and falls back to config when no
// live spec has been reported.
func TestDisplayModelNameFallback(t *testing.T) {
	m := newStreamingTestModel()
	m.config = &Config{
		Models: []config.ModelConfig{
			{Name: "granite", Model: "ollama:granite4:latest"},
		},
	}

	if got := m.displayModelName(); got != "granite" {
		t.Fatalf("before report: expected 'granite', got %q", got)
	}

	// An unmapped live spec is shown raw.
	m.liveModel = "ollama:qwen3:latest"
	if got := m.displayModelName(); got != "ollama:qwen3:latest" {
		t.Fatalf("unmapped spec: expected raw spec, got %q", got)
	}

	// A mapped spec is resolved to its friendly Name.
	m.liveModel = "ollama:granite4:latest"
	if got := m.displayModelName(); got != "granite" {
		t.Fatalf("mapped spec: expected 'granite', got %q", got)
	}
}
