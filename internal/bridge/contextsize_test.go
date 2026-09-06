package bridge

import (
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/modeldetect"
)

// sizerProvider is an agent.Provider that reports a context size, standing in
// for Ollama (the only provider that can introspect its own models).
type sizerProvider struct {
	agent.Provider
	size int
}

func (p sizerProvider) GetModelContextSize(string) int { return p.size }

// plainProvider implements no ContextSizer, standing in for OpenAI — which
// reports no window anywhere in its API and is the reason the catalog tier
// exists.
type plainProvider struct{ agent.Provider }

// offlineCatalog answers nothing, so tests exercising the lower tiers do not
// reach the network.
func offlineCatalog() *modeldetect.Catalog {
	c := modeldetect.NewCatalog(nil, false)
	c.CachePath = ""
	return c
}

func newSizeBridge(t *testing.T) *Bridge {
	t.Helper()
	b := NewBridge(nil, BridgeConfig{Model: "ollama:test"})
	// Pre-seed the lazily-built catalog so no test touches the network.
	b.contextCatalogOnce.Do(func() { b.contextCatalog = offlineCatalog() })
	return b
}

// TestResolveContextSizeTierOrder walks the resolution chain from most to least
// authoritative, checking each tier wins over the ones below it.
func TestResolveContextSizeTierOrder(t *testing.T) {
	t.Run("explicit config beats everything", func(t *testing.T) {
		b := newSizeBridge(t)
		b.modelContextSizes = map[string]int{"m": 111}
		if got := b.resolveContextSize("m", sizerProvider{size: 222}, 999); got != 999 {
			t.Errorf("got %d, want the explicit 999", got)
		}
	})

	t.Run("per-model override beats provider detection", func(t *testing.T) {
		b := newSizeBridge(t)
		b.modelContextSizes = map[string]int{"m": 111}
		if got := b.resolveContextSize("m", sizerProvider{size: 222}, 0); got != 111 {
			t.Errorf("got %d, want the override 111", got)
		}
	})

	t.Run("provider detection beats the default", func(t *testing.T) {
		b := newSizeBridge(t)
		if got := b.resolveContextSize("m", sizerProvider{size: 222}, 0); got != 222 {
			t.Errorf("got %d, want the detected 222", got)
		}
	})

	t.Run("falls back to the default when nothing answers", func(t *testing.T) {
		b := newSizeBridge(t)
		got := b.resolveContextSize("openai:unknown-model", plainProvider{}, 0)
		if got != modeldetect.DefaultContextSize {
			t.Errorf("got %d, want the %d default", got, modeldetect.DefaultContextSize)
		}
	})
}

// TestResolveContextSizeUsesCatalog covers decision 2: a provider that cannot
// report its own window falls through to the catalog rather than straight to
// the blanket default. The "claude:" aliases are the offline half of that tier,
// so this holds without any network access.
func TestResolveContextSizeUsesCatalog(t *testing.T) {
	b := newSizeBridge(t)

	got := b.resolveContextSize("claude:opus", plainProvider{}, 0)
	if got == modeldetect.DefaultContextSize {
		t.Fatalf("catalog tier was skipped: got the %d default", got)
	}
	if got != 200000 {
		t.Errorf("got %d, want 200000 from the static table", got)
	}
}

// TestResolveContextSizeProviderBeatsCatalog checks the catalog cannot override
// a first-party answer — a derived number must never outrank a measured one.
func TestResolveContextSizeProviderBeatsCatalog(t *testing.T) {
	b := newSizeBridge(t)
	if got := b.resolveContextSize("claude:opus", sizerProvider{size: 4096}, 0); got != 4096 {
		t.Errorf("got %d, want the provider-reported 4096", got)
	}
}

// TestSetConfigModels checks the seam /detect save uses to make newly written
// models switchable without a restart.
func TestSetConfigModels(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{Model: "ollama:test"})
	if len(b.ListConfigModels()) != 0 {
		t.Fatal("expected an empty starting model list")
	}

	b.SetConfigModels([]config.ModelConfig{{Name: "opus", Model: "claude:opus"}})
	got := b.ListConfigModels()
	if len(got) != 1 || got[0].Name != "opus" {
		t.Errorf("ListConfigModels = %+v, want the newly set entry", got)
	}
}
