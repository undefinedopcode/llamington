package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// fakeOllama returns an httptest server that answers /api/tags so the bridge
// connectivity check in session/new passes without a live Ollama.
func fakeOllama(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"test-model"},{"name":"other-model"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// harness runs an Engine bound to one end of an in-memory io.Pipe pair and
// gives the test the other end as a client transport.Handler. This mirrors the
// ARCH-2 in-process seam (see inproc.go) but stays entirely inside the core
// package: no external binary, no live LLM.
type harness struct {
	client *transport.Handler
}

func newHarness(t *testing.T, cfg *config.Config) *harness {
	t.Helper()

	engine, err := New(cfg)
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}

	c2sR, c2sW := io.Pipe() // client -> server
	s2cR, s2cW := io.Pipe() // server -> client

	srvH := transport.NewHandler(transport.NewStdioTransport(c2sR, s2cW), nil)
	engine.Bind(srvH)

	cliH := transport.NewHandler(transport.NewStdioTransport(s2cR, c2sW), nil)

	ctx, cancel := context.WithCancel(context.Background())
	go srvH.Run(ctx)
	go cliH.Run(ctx)

	t.Cleanup(func() {
		cancel()
		c2sW.Close()
		s2cW.Close()
		engine.Close()
	})

	return &harness{client: cliH}
}

// call issues a JSON-RPC request against the engine and fails the test on a
// transport error. The JSON-RPC-level error (resp.Error) is left for the caller
// to inspect.
func (h *harness) call(t *testing.T, method string, params any) *jsonrpc.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := h.client.Call(ctx, method, params)
	if err != nil {
		t.Fatalf("%s transport error: %v", method, err)
	}
	return resp
}

// testConfig returns a hermetic server config: reachable fake provider, RAG and
// memory disabled (no embedding calls), transcripts to a temp dir.
func testConfig(t *testing.T, providerURL string) *config.Config {
	cfg := config.DefaultConfig()
	cfg.Model = "ollama:test-model"
	cfg.ProviderURL = providerURL
	cfg.RAG = nil
	cfg.Memory = nil
	cfg.TranscriptDir = t.TempDir()
	return cfg
}

// newSession runs initialize (advertising no fs/terminal capability so
// session/new does not spawn the acp-tools binary) then session/new, returning
// the new session id.
func (h *harness) newSession(t *testing.T, cwd string) string {
	t.Helper()

	initResp := h.call(t, acp.MethodInitialize, &acp.InitializeRequest{
		ProtocolVersion:    acp.FlexibleVersion(acp.ProtocolVersion),
		ClientCapabilities: &acp.ClientCapabilities{}, // no terminal
	})
	if initResp.Error != nil {
		t.Fatalf("initialize error: %v", initResp.Error)
	}

	resp := h.call(t, acp.MethodSessionNew, &acp.NewSessionRequest{CWD: cwd})
	if resp.Error != nil {
		t.Fatalf("session/new error: %v", resp.Error)
	}
	var out acp.NewSessionResponse
	if err := resp.UnmarshalResult(&out); err != nil {
		t.Fatalf("session/new result: %v", err)
	}
	if out.SessionID == "" {
		t.Fatal("session/new returned empty session id")
	}
	return out.SessionID
}

func TestInitializeResponseShape(t *testing.T) {
	srv := fakeOllama(t)
	h := newHarness(t, testConfig(t, srv.URL))

	resp := h.call(t, acp.MethodInitialize, &acp.InitializeRequest{
		ProtocolVersion:    acp.FlexibleVersion(acp.ProtocolVersion),
		ClientCapabilities: &acp.ClientCapabilities{},
	})
	if resp.Error != nil {
		t.Fatalf("initialize error: %v", resp.Error)
	}

	var out acp.InitializeResponse
	if err := resp.UnmarshalResult(&out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.ProtocolVersion != acp.ProtocolVersion {
		t.Errorf("protocolVersion = %q, want %q", out.ProtocolVersion, acp.ProtocolVersion)
	}
	if out.AgentInfo == nil || out.AgentInfo.Name != "Llamington" {
		t.Errorf("agentInfo = %+v, want name %q", out.AgentInfo, "Llamington")
	}
	if out.AgentCapabilities == nil || out.AgentCapabilities.PromptCapabilities == nil ||
		!out.AgentCapabilities.PromptCapabilities.Text {
		t.Error("expected text prompt capability advertised")
	}
	// AuthMethods must be present (empty slice, not null) — clients iterate it.
	if out.AuthMethods == nil {
		t.Error("AuthMethods should be a non-nil (possibly empty) slice")
	}
	// A few slash commands must be advertised.
	names := map[string]bool{}
	for _, c := range out.AgentCapabilities.Commands {
		names[c.Name] = true
	}
	for _, want := range []string{"help", "model", "rag", "memory", "auto"} {
		if !names[want] {
			t.Errorf("initialize commands missing %q", want)
		}
	}
}

func TestSessionNew_BadProviderURL(t *testing.T) {
	// Point at a closed port so the bridge connectivity check fails; session/new
	// must surface an error response, not a session id.
	h := newHarness(t, testConfig(t, "http://127.0.0.1:1"))

	// initialize first (empty caps).
	if resp := h.call(t, acp.MethodInitialize, &acp.InitializeRequest{
		ProtocolVersion:    acp.FlexibleVersion(acp.ProtocolVersion),
		ClientCapabilities: &acp.ClientCapabilities{},
	}); resp.Error != nil {
		t.Fatalf("initialize error: %v", resp.Error)
	}

	resp := h.call(t, acp.MethodSessionNew, &acp.NewSessionRequest{CWD: t.TempDir()})
	if resp.Error == nil {
		t.Fatal("expected error from session/new with unreachable provider")
	}
	if !strings.Contains(strings.ToLower(resp.Error.Message)+string(resp.Error.Data), "setup") &&
		!strings.Contains(string(resp.Error.Data), "connect") {
		t.Logf("session/new error message=%q data=%s", resp.Error.Message, resp.Error.Data)
	}
}

func TestSystemPromptRoundTrip(t *testing.T) {
	srv := fakeOllama(t)
	h := newHarness(t, testConfig(t, srv.URL))
	sid := h.newSession(t, t.TempDir())

	// The fresh session has a non-empty default system prompt.
	getResp := h.call(t, acp.MethodSessionGetPrompt, map[string]string{"sessionId": sid})
	if getResp.Error != nil {
		t.Fatalf("get_system_prompt error: %v", getResp.Error)
	}
	var got struct {
		Prompt string `json:"prompt"`
	}
	if err := getResp.UnmarshalResult(&got); err != nil {
		t.Fatalf("get result: %v", err)
	}
	if got.Prompt == "" {
		t.Error("expected non-empty default system prompt")
	}

	// Set a new prompt, then read it back.
	const custom = "You are a terse test assistant."
	setResp := h.call(t, acp.MethodSessionSetPrompt, map[string]string{
		"sessionId": sid,
		"prompt":    custom,
	})
	if setResp.Error != nil {
		t.Fatalf("set_system_prompt error: %v", setResp.Error)
	}

	getResp2 := h.call(t, acp.MethodSessionGetPrompt, map[string]string{"sessionId": sid})
	if getResp2.Error != nil {
		t.Fatalf("get_system_prompt(2) error: %v", getResp2.Error)
	}
	var got2 struct {
		Prompt string `json:"prompt"`
	}
	if err := getResp2.UnmarshalResult(&got2); err != nil {
		t.Fatalf("get(2) result: %v", err)
	}
	if got2.Prompt != custom {
		t.Errorf("prompt round-trip = %q, want %q", got2.Prompt, custom)
	}
}

func TestGetSystemPrompt_UnknownSession(t *testing.T) {
	srv := fakeOllama(t)
	h := newHarness(t, testConfig(t, srv.URL))

	resp := h.call(t, acp.MethodSessionGetPrompt, map[string]string{"sessionId": "nope"})
	if resp.Error == nil {
		t.Fatal("expected error for get_system_prompt on unknown session")
	}
}

func TestListAndClearPermissions(t *testing.T) {
	srv := fakeOllama(t)
	h := newHarness(t, testConfig(t, srv.URL))
	sid := h.newSession(t, t.TempDir())

	listResp := h.call(t, acp.MethodSessionListPermissions, map[string]string{"sessionId": sid})
	if listResp.Error != nil {
		t.Fatalf("list_permissions error: %v", listResp.Error)
	}
	var list acp.ListPermissionsResponse
	if err := listResp.UnmarshalResult(&list); err != nil {
		t.Fatalf("list result: %v", err)
	}
	if len(list.Rules) != 0 {
		t.Errorf("fresh session should have no permission rules, got %d", len(list.Rules))
	}

	clearResp := h.call(t, acp.MethodSessionClearPermissions, map[string]string{"sessionId": sid})
	if clearResp.Error != nil {
		t.Fatalf("clear_permissions error: %v", clearResp.Error)
	}
	var cleared acp.ClearPermissionsResponse
	if err := clearResp.UnmarshalResult(&cleared); err != nil {
		t.Fatalf("clear result: %v", err)
	}
	if cleared.Cleared != 0 {
		t.Errorf("nothing to clear on a fresh session, got %d", cleared.Cleared)
	}
}

func TestSessionCancel_NoSession(t *testing.T) {
	srv := fakeOllama(t)
	h := newHarness(t, testConfig(t, srv.URL))

	// session/cancel is a notification in production, but sent here as a request
	// with an id it must resolve cleanly (null result, no error) even when the
	// session is unknown.
	resp := h.call(t, acp.MethodSessionCancel, map[string]string{"sessionId": "ghost"})
	if resp.Error != nil {
		t.Errorf("cancel on unknown session should not error, got %v", resp.Error)
	}
}

func TestSessionPrompt_UnknownSession(t *testing.T) {
	srv := fakeOllama(t)
	h := newHarness(t, testConfig(t, srv.URL))

	resp := h.call(t, acp.MethodSessionPrompt, &acp.PromptRequest{
		SessionID: "missing",
		Prompt:    []acp.ContentBlock{{Type: "text", Text: "hello"}},
	})
	if resp.Error == nil {
		t.Fatal("expected error prompting an unknown session")
	}
}

// TestSlashCommandViaPrompt exercises the slash-command path through the full
// session/prompt handler: a "/help" prompt returns end_turn without touching the
// LLM, and the command output is delivered to the client as a session/update
// notification.
func TestSlashCommandViaPrompt(t *testing.T) {
	srv := fakeOllama(t)
	h := newHarness(t, testConfig(t, srv.URL))
	sid := h.newSession(t, t.TempDir())

	// Capture the command-output session/update the server pushes back.
	gotOutput := make(chan string, 1)
	h.client.Register(acp.MethodSessionUpdate, func(_ context.Context, params json.RawMessage) (any, error) {
		var note acp.SessionUpdateNotification
		if err := json.Unmarshal(params, &note); err != nil {
			return nil, nil
		}
		if note.Update.SessionUpdate == acp.UpdateTypeCommandOutput {
			if cb, ok := note.Update.Content.(map[string]any); ok {
				if txt, ok := cb["text"].(string); ok {
					select {
					case gotOutput <- txt:
					default:
					}
				}
			}
		}
		return nil, nil
	})

	resp := h.call(t, acp.MethodSessionPrompt, &acp.PromptRequest{
		SessionID: sid,
		Prompt:    []acp.ContentBlock{{Type: "text", Text: "/help"}},
	})
	if resp.Error != nil {
		t.Fatalf("prompt /help error: %v", resp.Error)
	}
	var pr acp.PromptResponse
	if err := resp.UnmarshalResult(&pr); err != nil {
		t.Fatalf("prompt result: %v", err)
	}
	if pr.StopReason != acp.StopReasonEndTurn {
		t.Errorf("stop reason = %q, want end_turn", pr.StopReason)
	}

	select {
	case txt := <-gotOutput:
		if !strings.Contains(txt, "Available commands") {
			t.Errorf("command output missing help header: %q", txt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no command-output session/update received for /help")
	}
}

// failingChatOllama answers the connectivity check (/api/tags) but returns an
// HTTP 500 for /api/chat, simulating a model that is down or failing to load
// while the provider endpoint is still reachable. This isolates the prompt
// path from the session-creation connectivity check.
func failingChatOllama(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"name":"test-model"}]}`))
		case "/api/chat":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"model not loaded"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestSessionPrompt_PropagatesEngineError ensures a failing LLM backend is
// surfaced as a JSON-RPC error rather than silently mapped to a "refusal" stop
// reason. Previously session.Prompt collapsed any provider error into
// StopReasonRefusal and handleSessionPrompt swallowed it, so a headless client
// saw {stopReason:"refusal", chunks:0} with no indication the engine was
// broken. The handler must now return the error so callers can distinguish a
// dead backend from a genuine model refusal.
func TestSessionPrompt_PropagatesEngineError(t *testing.T) {
	srv := failingChatOllama(t)
	h := newHarness(t, testConfig(t, srv.URL))
	sid := h.newSession(t, t.TempDir())

	resp := h.call(t, acp.MethodSessionPrompt, &acp.PromptRequest{
		SessionID: sid,
		Prompt:   []acp.ContentBlock{{Type: "text", Text: "Say hello."}},
	})
	if resp.Error == nil {
		t.Fatalf("expected a JSON-RPC error for a failing chat endpoint, got result: %s", mustMarshalResult(t, resp))
	}
	// The transport wraps non-jsonrpc errors as "Internal error" (code -32603)
	// with the real message in Error.Data; the error must carry the engine
	// failure detail so a headless client can diagnose a dead backend.
	combined := strings.ToLower(resp.Error.Message) + " " + strings.ToLower(string(resp.Error.Data))
	if !strings.Contains(combined, "prompt failed") &&
		!strings.Contains(combined, "ollama error") &&
		!strings.Contains(combined, "model not loaded") {
		t.Errorf("error does not mention the engine failure, got message=%q data=%s", resp.Error.Message, string(resp.Error.Data))
	}
}

// mustMarshalResult stringifies a response's result for an assertion failure
// message; it fails the test if the result cannot be marshaled.
func mustMarshalResult(t *testing.T, resp *jsonrpc.Response) string {
	t.Helper()
	if resp == nil || resp.Result == nil {
		return "<nil>"
	}
	b, err := json.Marshal(resp.Result)
	if err != nil {
		return fmt.Sprintf("<marshal error: %v>", err)
	}
	return string(b)
}
