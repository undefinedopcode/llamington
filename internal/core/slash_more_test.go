package core

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
)

// TestSlashCache_NonAnthropic verifies /cache reports caching as unavailable for
// a non-Anthropic (Ollama) model without any network call.
func TestSlashCache_NonAnthropic(t *testing.T) {
	a := agent.New(fakeProvider{}, agent.WithModel("ollama:test"))
	sess := newTestSession()
	sess.SetAgent(a, nil)

	s := &server{}
	out, send := s.slashResult(context.Background(), sess, "/cache")
	if !send {
		t.Fatal("/cache should produce output")
	}
	if !strings.Contains(out, "Anthropic only") {
		t.Errorf("/cache for ollama model = %q, want Anthropic-only notice", out)
	}
}

func TestSlashCache_NoAgent(t *testing.T) {
	s := &server{}
	out, _ := s.slashResult(context.Background(), newTestSession(), "/cache")
	if out != "No active session." {
		t.Errorf("/cache with no agent = %q", out)
	}
}

// TestSlashModels_ErrorPath verifies /models surfaces a provider error (rather
// than panicking or hanging) when the provider endpoint is unreachable.
func TestSlashModels_ErrorPath(t *testing.T) {
	// A bridge pointed at a closed port; ListModels fails on connect.
	h := transport.NewHandler(transport.NewStdioTransport(strings.NewReader(""), io.Discard), nil)
	b := bridge.NewBridge(h, bridge.BridgeConfig{
		Model:       "ollama:test",
		ProviderURL: "http://127.0.0.1:1",
	})
	s := &server{bridge: b}

	out, send := s.slashResult(context.Background(), newTestSession(), "/models")
	if !send {
		t.Fatal("/models should produce output")
	}
	if !strings.HasPrefix(out, "Error listing models:") {
		t.Errorf("/models error path = %q, want 'Error listing models:' prefix", out)
	}
}

// TestSlashRAGStatus_NotConfigured verifies /rag on a session without a RAG
// manager reports it as unconfigured (no bridge or network needed).
func TestSlashRAGStatus_NotConfigured(t *testing.T) {
	s := &server{}
	out, send := s.slashResult(context.Background(), newTestSession(), "/rag")
	if !send {
		t.Fatal("/rag should produce output")
	}
	if !strings.Contains(out, "not configured") {
		t.Errorf("/rag status = %q, want 'not configured'", out)
	}
}

func TestSlashRAGReload_NotConfigured(t *testing.T) {
	s := &server{}
	out, _ := s.slashResult(context.Background(), newTestSession(), "/rag reload")
	if !strings.Contains(out, "not configured") {
		t.Errorf("/rag reload = %q, want 'not configured'", out)
	}
}

func TestSlashRAGUnknownSub(t *testing.T) {
	s := &server{}
	out, _ := s.slashResult(context.Background(), newTestSession(), "/rag bogus")
	if !strings.Contains(out, "Unknown rag subcommand") {
		t.Errorf("/rag bogus = %q, want unknown-subcommand notice", out)
	}
}

// TestSlashMemory_NotConfigured verifies the memory command family degrades
// gracefully when no memory manager is attached.
func TestSlashMemory_NotConfigured(t *testing.T) {
	s := &server{}
	for _, cmd := range []string{"/memory", "/memory list", "/memory search foo", "/memory decay"} {
		out, send := s.slashResult(context.Background(), newTestSession(), cmd)
		if !send {
			t.Fatalf("%q should produce output", cmd)
		}
		if !strings.Contains(out, "not configured") {
			t.Errorf("%q = %q, want 'not configured'", cmd, out)
		}
	}
}

func TestSlashMemoryUnknownSub(t *testing.T) {
	s := &server{}
	out, _ := s.slashResult(context.Background(), newTestSession(), "/memory bogus")
	if !strings.Contains(out, "Unknown memory subcommand") {
		t.Errorf("/memory bogus = %q, want unknown-subcommand notice", out)
	}
}

// TestSlashClear_NoAgent verifies /clear on a session with no agent reports
// there is nothing to clear.
func TestSlashClear_NoAgent(t *testing.T) {
	s := &server{}
	out, _ := s.slashResult(context.Background(), newTestSession(), "/clear")
	if out != "No active session to clear." {
		t.Errorf("/clear no agent = %q", out)
	}
}

func TestSlashClear_WithAgent(t *testing.T) {
	a := agent.New(fakeProvider{}, agent.WithModel("ollama:test"))
	a.RestoreHistory([]agent.Message{{Role: agent.RoleUser, Content: "x"}})
	sess := newTestSession()
	sess.SetAgent(a, nil)

	s := &server{}
	out, _ := s.slashResult(context.Background(), sess, "/clear")
	if out != "Conversation history cleared." {
		t.Errorf("/clear = %q", out)
	}
	if len(a.Messages()) != 0 {
		t.Errorf("history not cleared, %d messages remain", len(a.Messages()))
	}
}

// TestSlashEmpty verifies an empty command line yields no output to send.
func TestSlashEmpty(t *testing.T) {
	s := &server{}
	out, send := s.slashResult(context.Background(), newTestSession(), "   ")
	if send {
		t.Errorf("empty command should not send, got %q", out)
	}
}

// TestSlashModel_ShowCurrent verifies /model with no args reports the current
// model and does not require a provider.
func TestSlashModel_ShowCurrent(t *testing.T) {
	a := agent.New(fakeProvider{}, agent.WithModel("ollama:granite"))
	sess := newTestSession()
	sess.SetAgent(a, nil)

	s := &server{}
	out, _ := s.slashResult(context.Background(), sess, "/model")
	if !strings.Contains(out, "granite") {
		t.Errorf("/model = %q, want current model name", out)
	}
}

// TestSlashAuto_NoConfig verifies /auto reports OFF with guidance when no
// assessor model is configured.
func TestSlashAuto_NoConfig(t *testing.T) {
	// bridge with no assessor; RiskAssessor(sessID) returns nil.
	h := transport.NewHandler(transport.NewStdioTransport(strings.NewReader(""), io.Discard), nil)
	b := bridge.NewBridge(h, bridge.BridgeConfig{Model: "ollama:test"})
	s := &server{bridge: b}

	out, _ := s.slashResult(context.Background(), newTestSession(), "/auto")
	if !strings.Contains(out, "Auto mode: OFF") {
		t.Errorf("/auto = %q, want 'Auto mode: OFF'", out)
	}
}
