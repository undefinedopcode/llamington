package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/config"
)

// buildToolsBinary compiles cmd/ollama-acp-tools into a temp directory and
// prepends that directory to PATH so the in-process engine's acp-tools spawn
// (triggered by the terminal capability advertised in Initialize) finds it.
// It returns a cleanup func. The build is skipped (and the test skipped) if no
// Go toolchain is available.
func buildToolsBinary(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "ollama-acp-tools")
	cmd := exec.Command("go", "build", "-o", out, "./cmd/ollama-acp-tools")
	cmd.Dir = projectRoot(t)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build ollama-acp-tools: %v\n%s", err, out)
	}
	// Prepend dir to PATH so GetToolsBinaryPath's "ollama-acp-tools" fallback
	// resolves to our freshly built binary.
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// projectRoot returns the repository root by walking up from this file.
func projectRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if _, err := os.Stat(filepath.Join(wd, "go.mod")); err == nil {
			return wd
		}
		wd = filepath.Dir(wd)
	}
	t.Fatal("could not locate go.mod")
	return ""
}

// fakeOllamaServer streams a one-line assistant response with no tool calls.
// It answers /api/tags (connectivity check) and /api/chat (streaming chat).
func fakeOllamaServer(t *testing.T, reply string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"test-model"}]}`))
		case "/api/chat":
			w.Header().Set("Content-Type", "application/x-ndjson")
			// One content chunk, then a done terminator.
			chunk := map[string]any{
				"model": "test-model",
				"message": map[string]any{
					"role":    "assistant",
					"content": reply,
				},
				"done": false,
			}
			done := map[string]any{
				"model":      "test-model",
				"message":    map[string]any{"role": "assistant", "content": ""},
				"done":       true,
				"done_reason": "stop",
			}
			b1, _ := json.Marshal(chunk)
			b2, _ := json.Marshal(done)
			fmt.Fprintf(w, "%s\n%s\n", b1, b2)
		default:
			http.NotFound(w, r)
		}
	}))
}

// testConfig builds a minimal config pointing at the fake Ollama server, with
// RAG/memory off and no acp-tools spawn.
func testConfig(t *testing.T, providerURL string) *config.Config {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Model = "ollama:test-model"
	cfg.ProviderURL = providerURL
	cfg.RAG = nil
	cfg.Memory = nil
	cfg.TranscriptDir = t.TempDir()
	return cfg
}

// TestRegistryCreateAndPrompt exercises the registry end to end: it builds the
// in-process engine, creates a session via the registry, runs a prompt against
// the fake Ollama server, and asserts the recorder captured the streamed
// assistant text.
func TestRegistryCreateAndPrompt(t *testing.T) {
	srv := fakeOllamaServer(t, "Hello from the agent")
	defer srv.Close()
	buildToolsBinary(t)

	registry := NewSessionRegistry(testConfig(t, srv.URL))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ms, err := registry.Create(ctx, "sess-1", CreateSessionRequest{
		CWD: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = registry.Close("sess-1") })

	pr := ms.Prompt(ctx, "hi")
	if pr.Error != "" {
		t.Fatalf("prompt error: %s", pr.Error)
	}
	if !strings.Contains(pr.AssistantText, "Hello from the agent") {
		t.Fatalf("assistant text = %q, want it to contain the streamed reply", pr.AssistantText)
	}
	if pr.StopReason == "" {
		t.Fatalf("expected a non-empty stop reason")
	}
	if len(pr.ToolCalls) != 0 {
		t.Fatalf("expected no tool calls, got %d", len(pr.ToolCalls))
	}
	// The summary should mention the assistant text.
	if !strings.Contains(pr.Summary, "Hello from the agent") {
		t.Fatalf("summary = %q", pr.Summary)
	}
}

// TestRegistryGetSessionState verifies the lightweight state snapshot reflects
// recorded activity.
func TestRegistryGetSessionState(t *testing.T) {
	srv := fakeOllamaServer(t, "pong")
	defer srv.Close()
	buildToolsBinary(t)

	registry := NewSessionRegistry(testConfig(t, srv.URL))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ms, err := registry.Create(ctx, "sess-2", CreateSessionRequest{CWD: t.TempDir()})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = registry.Close("sess-2") })

	if _, ok := registry.Get("sess-2"); !ok {
		t.Fatal("Get returned false for existing session")
	}
	if _, ok := registry.Get("nope"); ok {
		t.Fatal("Get returned true for missing session")
	}

	if pr := ms.Prompt(ctx, "ping"); pr.Error != "" {
		t.Fatalf("prompt error: %s", pr.Error)
	}

	state := ms.recorder.State()
	if state.ToolCallCount != 0 {
		t.Fatalf("state tool call count = %d, want 0", state.ToolCallCount)
	}
	if state.Chunks == 0 {
		t.Fatalf("expected at least one chunk recorded, got %d", state.Chunks)
	}
}

// TestRegistrySnapshotSessionIDEchoesMCPID guards against the state/output tools
// stamping responses with the engine's internal ACP session id instead of the
// MCP-managed id the host passed to create_session. The host only ever sees the
// id it received from create_session; returning a different id (as happened
// when the recorder tracked the ACP id) makes the response look like it came
// from a different session.
func TestRegistrySnapshotSessionIDEchoesMCPID(t *testing.T) {
	srv := fakeOllamaServer(t, "ok")
	defer srv.Close()
	buildToolsBinary(t)

	registry := NewSessionRegistry(testConfig(t, srv.URL))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const mcpID = "sess-echo"
	ms, err := registry.Create(ctx, mcpID, CreateSessionRequest{CWD: t.TempDir()})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = registry.Close(mcpID) })

	if ms.acpID == "" {
		t.Fatal("expected a non-empty internal ACP session id")
	}
	if ms.acpID == mcpID {
		t.Fatal("test setup invariant: ACP id must differ from the MCP id for this test to be meaningful")
	}

	if got := ms.recorder.State().SessionID; got != mcpID {
		t.Fatalf("state session_id = %q, want the MCP-managed id %q", got, mcpID)
	}
	if got := ms.recorder.Snapshot(true).SessionID; got != mcpID {
		t.Fatalf("snapshot session_id = %q, want the MCP-managed id %q", got, mcpID)
	}
}

// TestRegistryCloseRemovesSession ensures Close removes the session and frees
// a per-session client.
func TestRegistryCloseRemovesSession(t *testing.T) {
	srv := fakeOllamaServer(t, "bye")
	defer srv.Close()
	buildToolsBinary(t)

	registry := NewSessionRegistry(testConfig(t, srv.URL))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if _, err := registry.Create(ctx, "sess-3", CreateSessionRequest{CWD: t.TempDir()}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := registry.Close("sess-3"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, ok := registry.Get("sess-3"); ok {
		t.Fatal("session still present after Close")
	}
	if err := registry.Close("sess-3"); err == nil {
		t.Fatal("double Close should error")
	}
}

// TestRegistryCloseAll drains every session.
func TestRegistryCloseAll(t *testing.T) {
	srv := fakeOllamaServer(t, "x")
	defer srv.Close()
	buildToolsBinary(t)

	registry := NewSessionRegistry(testConfig(t, srv.URL))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("s-%d", i)
		if _, err := registry.Create(ctx, id, CreateSessionRequest{CWD: t.TempDir()}); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}
	registry.CloseAll()
	for i := 0; i < 3; i++ {
		if _, ok := registry.Get(fmt.Sprintf("s-%d", i)); ok {
			t.Fatal("session present after CloseAll")
		}
	}
}

// modelRecordingServer is a fakeOllamaServer that records the model name the
// engine sends in its /api/chat request body, so a test can assert which model
// the in-process engine bound.
func modelRecordingServer(t *testing.T, reply string) (*httptest.Server, *string) {
	t.Helper()
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"active-model"},{"name":"legacy-model"}]}`))
		case "/api/chat":
			body, _ := io.ReadAll(r.Body)
			var req struct {
				Model string `json:"model"`
			}
			_ = json.Unmarshal(body, &req)
			gotModel = req.Model
			w.Header().Set("Content-Type", "application/x-ndjson")
			chunk := map[string]any{
				"model":   req.Model,
				"message": map[string]any{"role": "assistant", "content": reply},
				"done":    false,
			}
			done := map[string]any{
				"model":      req.Model,
				"message":    map[string]any{"role": "assistant", "content": ""},
				"done":       true,
				"done_reason": "stop",
			}
			b1, _ := json.Marshal(chunk)
			b2, _ := json.Marshal(done)
			fmt.Fprintf(w, "%s\n%s\n", b1, b2)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &gotModel
}

// TestNewServerFoldsActiveModel guards against the MCP server ignoring the
// Models list and always binding the stale top-level Model field. The config
// below has a Models list whose first (active) entry is "active-model" while
// the legacy top-level Model field is "legacy-model". The default in-process
// client built by the registry must use the active model.
func TestNewServerFoldsActiveModel(t *testing.T) {
	srv, gotModel := modelRecordingServer(t, "ok")
	buildToolsBinary(t)

	cfg := config.DefaultConfig()
	// Legacy top-level field — the value that used to win in the MCP path.
	cfg.Model = "ollama:legacy-model"
	cfg.ProviderURL = srv.URL
	cfg.RAG = nil
	cfg.Memory = nil
	cfg.TranscriptDir = t.TempDir()
	// Models list takes precedence; the first entry is the active model.
	cfg.Models = []config.ModelConfig{
		{Name: "active-model", Model: "ollama:active-model"},
		{Name: "legacy-model", Model: "ollama:legacy-model"},
	}

	server := NewServer(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ms, err := server.registry.Create(ctx, "sess-fold", CreateSessionRequest{CWD: t.TempDir()})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = server.registry.Close("sess-fold") })

	if pr := ms.Prompt(ctx, "hi"); pr.Error != "" {
		t.Fatalf("prompt error: %s", pr.Error)
	}

	if gotModel == nil || *gotModel == "" {
		t.Fatal("no /api/chat request was recorded; the engine never called the provider")
	}
	if *gotModel != "active-model" {
		t.Fatalf("engine bound model %q, want the active (first) model %q", *gotModel, "active-model")
	}
}