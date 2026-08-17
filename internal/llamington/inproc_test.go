package llamington

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/config"
)

// TestInProcessRoundTrip exercises the ARCH-2 in-process seam end to end with no
// external process and no LLM call: it builds the in-process client, runs the
// JSON-RPC read loop, and performs initialize -> session/new ->
// session/get_system_prompt.
//
// session/new validates provider connectivity via the Ollama /api/tags endpoint
// and (when the client advertises terminal capability) spawns the acp-tools
// binary. To keep the test hermetic we point the provider at an httptest server
// that answers /api/tags and advertise no fs/terminal capabilities in
// initialize, so no external binary is required.
func TestInProcessRoundTrip(t *testing.T) {
	// Fake Ollama endpoint so bridge.SetupSession's connectivity check passes.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"test-model"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	// Minimal server config: reachable fake provider, RAG/memory off (no
	// embedding calls), transcripts to a temp dir.
	cfg := config.DefaultConfig()
	cfg.Model = "ollama:test-model"
	cfg.ProviderURL = srv.URL
	cfg.RAG = nil
	cfg.Memory = nil
	cfg.TranscriptDir = t.TempDir()

	// Drain the tea message channel so the client never blocks sending updates.
	teaChan := make(chan tea.Msg, 64)
	go func() {
		for range teaChan {
		}
	}()

	client, err := NewInProcessClient(cfg, teaChan)
	if err != nil {
		t.Fatalf("NewInProcessClient: %v", err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	go client.Run(ctx)

	// initialize: advertise no fs/terminal capability so session/new does not
	// try to launch the acp-tools binary. We call the raw RPC directly rather
	// than client.Initialize (which hard-codes terminal:true).
	initReq := &acp.InitializeRequest{
		ProtocolVersion:    acp.FlexibleVersion(acp.ProtocolVersion),
		ClientCapabilities: &acp.ClientCapabilities{},
		ClientInfo:         &acp.Implementation{Name: "llamington-test", Version: "test"},
	}
	resp, err := client.Call(ctx, "initialize", initReq)
	if err != nil {
		t.Fatalf("initialize call: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("initialize error: %v", resp.Error)
	}

	// session/new: no MCP servers, no RAG override; provider connectivity is the
	// only network dependency and it hits the fake server.
	sessionID, err := client.NewSession(ctx, t.TempDir(), nil, nil, nil, 0, nil, nil, nil, nil, 0, "")
	if err != nil {
		t.Fatalf("session/new: %v", err)
	}
	if sessionID == "" {
		t.Fatal("session/new returned empty session id")
	}

	// session/get_system_prompt: a real round-trip through the engine that needs
	// no LLM call.
	prompt, err := client.GetSystemPrompt(ctx, sessionID)
	if err != nil {
		t.Fatalf("session/get_system_prompt: %v", err)
	}
	if prompt == "" {
		t.Fatal("expected a non-empty system prompt")
	}
}
