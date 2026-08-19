package bridge

import (
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/config"
)

// TestListConfigModels verifies the bridge surfaces the config.Models list it
// was constructed with (so /models can list across providers).
func TestListConfigModels(t *testing.T) {
	models := []config.ModelConfig{
		{Name: "granite", Model: "ollama:granite4:latest"},
		{Name: "claude", Model: "anthropic:claude-sonnet-4"},
	}
	b := NewBridge(nil, BridgeConfig{
		Model:  "ollama:granite4:latest",
		Models: models,
	})

	got := b.ListConfigModels()
	if len(got) != 2 {
		t.Fatalf("ListConfigModels returned %d entries, want 2", len(got))
	}
	if got[0].Name != "granite" || got[1].Name != "claude" {
		t.Errorf("ListConfigModels = %+v, want granite then claude", got)
	}
}

// TestListConfigModels_Empty verifies the bridge returns nil/empty when no
// config models were supplied (the legacy single-model case), so callers fall
// back to the live provider query.
func TestListConfigModels_Empty(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{Model: "ollama:test"})
	if got := b.ListConfigModels(); len(got) != 0 {
		t.Errorf("ListConfigModels = %d entries, want 0", len(got))
	}
}

// TestResolveConfigModel verifies resolution by Name, by full Model spec, and
// case-insensitivity on the Name.
func TestResolveConfigModel(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{
		Model: "ollama:granite4:latest",
		Models: []config.ModelConfig{
			{Name: "granite", Model: "ollama:granite4:latest"},
			{Name: "Claude", Model: "anthropic:claude-sonnet-4"},
		},
	})

	cases := []struct {
		query string
		want  string
	}{
		{"granite", "ollama:granite4:latest"}, // by Name
		{"GRANITE", "ollama:granite4:latest"}, // case-insensitive Name
		{"Claude", "anthropic:claude-sonnet-4"},
		{"anthropic:claude-sonnet-4", "anthropic:claude-sonnet-4"}, // by spec
	}
	for _, c := range cases {
		m, ok := b.resolveConfigModel(c.query)
		if !ok {
			t.Errorf("resolveConfigModel(%q) not found", c.query)
			continue
		}
		if m.Model != c.want {
			t.Errorf("resolveConfigModel(%q) = %q, want %q", c.query, m.Model, c.want)
		}
	}

	if _, ok := b.resolveConfigModel("nope"); ok {
		t.Error("resolveConfigModel(nope) should not match")
	}
}

// TestSwitchModel_UpdatesBridgeFields verifies SwitchModel resolves the named
// config model and updates the bridge's active model/provider/key fields so
// subsequent ListModels / sessions target the new provider. It passes a nil
// session (no agent to swap), exercising the bridge-only update path.
func TestSwitchModel_UpdatesBridgeFields(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{
		Model:       "ollama:granite4:latest",
		ProviderURL: "http://localhost:11434",
		Models: []config.ModelConfig{
			{Name: "granite", Model: "ollama:granite4:latest"},
			{Name: "gpt", Model: "openai:gpt-4o", ProviderURL: "https://api.openai.com", APIKey: "sk-test"},
		},
	})

	resolved, err := b.SwitchModel(nil, "gpt")
	if err != nil {
		t.Fatalf("SwitchModel failed: %v", err)
	}
	if resolved != "openai:gpt-4o" {
		t.Errorf("SwitchModel resolved %q, want openai:gpt-4o", resolved)
	}
	if b.model != "openai:gpt-4o" {
		t.Errorf("b.model = %q, want openai:gpt-4o", b.model)
	}
	if b.apiKey != "sk-test" {
		t.Errorf("b.apiKey = %q, want sk-test", b.apiKey)
	}
}

// TestSwitchModel_Unknown verifies SwitchModel errors on an unknown model name
// and leaves the bridge's active model unchanged.
func TestSwitchModel_Unknown(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{
		Model: "ollama:granite4:latest",
		Models: []config.ModelConfig{
			{Name: "granite", Model: "ollama:granite4:latest"},
		},
	})

	if _, err := b.SwitchModel(nil, "nope"); err == nil {
		t.Fatal("SwitchModel(unknown) should error")
	}
	if b.model != "ollama:granite4:latest" {
		t.Errorf("b.model changed to %q after failed switch", b.model)
	}
}