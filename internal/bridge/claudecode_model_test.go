package bridge

import (
	"context"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/session"
)

// stubLLMProvider satisfies agent.Provider so agent.New has something to hold
// before the switch swaps in the claude provider. Its Chat is never called.
type stubLLMProvider struct{}

func (stubLLMProvider) Chat(ctx context.Context, req *agent.ChatRequest) (*agent.ChatResponse, error) {
	return &agent.ChatResponse{Content: "stub", FinishReason: "stop"}, nil
}

func (stubLLMProvider) ChatStream(ctx context.Context, req *agent.ChatRequest, cb agent.StreamCallback) (*agent.ChatResponse, error) {
	return &agent.ChatResponse{Content: "stub", FinishReason: "stop"}, nil
}

// TestSwitchModel_ClaudeCodeModelThreading is a regression test: SwitchModel's
// claude-code branch builds ClaudeCodeOptions from b.claudeCodeConfig, which
// historically never received the model name from the resolved spec — so
// claude ran its CLI default model regardless of which "claude:<model>" entry
// was selected. The spec after the "claude:"/"claude-code:" prefix must reach
// the provider (and thus claude's --model flag).
func TestSwitchModel_ClaudeCodeModelThreading(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{
		Model: "ollama:granite4:latest",
		Models: []config.ModelConfig{
			{Name: "granite", Model: "ollama:granite4:latest"},
			{Name: "fable", Model: "claude:claude-opus-4-5"},
		},
	})
	// Configure claude-code options like engine.go does (no Model field there).
	b.SetClaudeCodeConfig(&agent.ClaudeCodeOptions{PartialMessages: true})

	// A real session with an agent to swap onto, so the provider is observable.
	sess := session.NewSession("test-sess", t.TempDir(), nil, nil, nil, 0, nil, nil, nil, 0)
	a := agent.New(&stubLLMProvider{}, agent.WithModel("ollama:granite4:latest"))
	sess.SetAgent(a, nil)

	if _, err := b.SwitchModel(sess, "fable"); err != nil {
		t.Fatalf("SwitchModel(fable): %v", err)
	}
	ccp, ok := a.Provider().(*agent.ClaudeCodeProvider)
	if !ok {
		t.Fatalf("after switch, agent provider is %T, want *agent.ClaudeCodeProvider", a.Provider())
	}
	if got := ccp.Model(); got != "claude-opus-4-5" {
		t.Errorf("claude provider Model = %q, want claude-opus-4-5 (regression: model not threaded through)", got)
	}
}

// TestSwitchModel_ClaudeCodeBareSpecUsesConfigDefault verifies a bare
// "claude:" spec (empty after prefix stripping) keeps any explicitly
// configured opts.Model rather than clobbering it with an empty string.
func TestSwitchModel_ClaudeCodeBareSpecUsesConfigDefault(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{
		Model: "ollama:granite4:latest",
		Models: []config.ModelConfig{
			{Name: "granite", Model: "ollama:granite4:latest"},
			{Name: "claude", Model: "claude:"},
		},
	})
	b.SetClaudeCodeConfig(&agent.ClaudeCodeOptions{Model: "claude-sonnet-4-5"})

	sess := session.NewSession("test-sess", t.TempDir(), nil, nil, nil, 0, nil, nil, nil, 0)
	a := agent.New(&stubLLMProvider{}, agent.WithModel("ollama:granite4:latest"))
	sess.SetAgent(a, nil)

	if _, err := b.SwitchModel(sess, "claude"); err != nil {
		t.Fatalf("SwitchModel(claude): %v", err)
	}
	ccp, ok := a.Provider().(*agent.ClaudeCodeProvider)
	if !ok {
		t.Fatalf("after switch, agent provider is %T, want *agent.ClaudeCodeProvider", a.Provider())
	}
	if got := ccp.Model(); got != "claude-sonnet-4-5" {
		t.Errorf("claude provider Model = %q, want the configured claude-sonnet-4-5", got)
	}
}

// TestSetupSession_ClaudeCodeModelThreading is the SetupSession regression
// test: the active model spec ("claude:<name>") must reach the spawned claude
// CLI's --model flag, not silently fall back to claude's CLI default. Uses a
// bare session (no terminal caps, no MCP servers) so SetupSession succeeds
// without spawning anything beyond the lazy provider.
func TestSetupSession_ClaudeCodeModelThreading(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{
		Model: "claude:claude-opus-4-5",
	})
	b.SetClaudeCodeConfig(&agent.ClaudeCodeOptions{PartialMessages: true})

	sess := session.NewSession("test-sess", t.TempDir(), nil, nil, nil, 0, nil, nil, nil, 0)
	if err := b.SetupSession(context.Background(), sess, nil); err != nil {
		t.Fatalf("SetupSession: %v", err)
	}

	a := sess.Agent()
	if a == nil {
		t.Fatal("no agent after SetupSession")
	}
	ccp, ok := a.Provider().(*agent.ClaudeCodeProvider)
	if !ok {
		t.Fatalf("agent provider is %T, want *agent.ClaudeCodeProvider", a.Provider())
	}
	if got := ccp.Model(); got != "claude-opus-4-5" {
		t.Errorf("claude provider Model = %q, want claude-opus-4-5 (regression: model not threaded through)", got)
	}
}