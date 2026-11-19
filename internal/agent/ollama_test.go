package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestOllamaKeepAlive verifies that chat requests carry a keep_alive so the
// server keeps the model — and its prompt prefix cache — resident between
// turns, and that SetKeepAlive overrides / resets it.
func TestOllamaKeepAlive(t *testing.T) {
	p := NewOllamaProvider("")

	req := p.buildRequest(&ChatRequest{Model: "ollama:llama3"}, false)
	if req.KeepAlive != defaultKeepAlive {
		t.Errorf("default keep_alive = %q, want %q", req.KeepAlive, defaultKeepAlive)
	}

	p.SetKeepAlive("-1m")
	req = p.buildRequest(&ChatRequest{Model: "ollama:llama3"}, false)
	if req.KeepAlive != "-1m" {
		t.Errorf("keep_alive after SetKeepAlive(\"-1m\") = %q, want %q", req.KeepAlive, "-1m")
	}

	// Empty resets to the default rather than dropping the field.
	p.SetKeepAlive("")
	req = p.buildRequest(&ChatRequest{Model: "ollama:llama3"}, false)
	if req.KeepAlive != defaultKeepAlive {
		t.Errorf("keep_alive after SetKeepAlive(\"\") = %q, want %q", req.KeepAlive, defaultKeepAlive)
	}
}

// TestOllamaRequestPrefixStability verifies the parts of the request that must
// stay byte-identical across turns for Ollama's strictly prefix-based prompt
// cache to hit: the same messages and tools must serialize identically.
func TestOllamaRequestPrefixStability(t *testing.T) {
	p := NewOllamaProvider("")
	chatReq := &ChatRequest{
		Model: "ollama:llama3",
		Messages: []Message{
			{Role: RoleSystem, Content: "system prompt"},
			{Role: RoleUser, Content: "hello"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{
				{ID: "call_1", Name: "read", Args: []byte(`{"path":"a.txt","limit":5}`)},
			}},
			{Role: RoleTool, Content: "result", ToolCallID: "call_1"},
		},
		Tools: []Tool{
			{Name: "read", Description: "read a file", Parameters: []byte(`{"type":"object","properties":{"path":{"type":"string"}}}`)},
		},
	}

	a, err := marshalJSON(p.buildRequest(chatReq, true))
	if err != nil {
		t.Fatal(err)
	}
	b, err := marshalJSON(p.buildRequest(chatReq, true))
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Errorf("request serialization is not deterministic:\n%s\nvs\n%s", a, b)
	}
}

// TestOllamaCacheUsage verifies prompt_eval_cached_count is surfaced as cache
// reads (with the uncached remainder as cache writes) on both the streaming
// and non-streaming paths, and that the agent reports cache stats for Ollama.
func TestOllamaCacheUsage(t *testing.T) {
	const final = `{"model":"m","message":{"role":"assistant","content":"hi"},"done":true,"done_reason":"stop","prompt_eval_count":14296,"prompt_eval_cached_count":14080,"eval_count":3}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, final)
	}))
	defer srv.Close()
	p := NewOllamaProvider(srv.URL)
	req := &ChatRequest{Model: "ollama:m", Messages: []Message{{Role: RoleUser, Content: "hi"}}}

	check := func(name string, resp *ChatResponse, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		u := resp.Usage
		if u == nil {
			t.Fatalf("%s: nil usage", name)
		}
		if u.PromptTokens != 14296 || u.CacheReadTokens != 14080 || u.CacheWriteTokens != 216 {
			t.Errorf("%s: usage = %+v, want prompt 14296, cache read 14080, cache write 216", name, *u)
		}
	}
	resp, err := p.Chat(context.Background(), req)
	check("Chat", resp, err)
	resp, err = p.ChatStream(context.Background(), req, nil)
	check("ChatStream", resp, err)

	if !New(p).CacheStats().ProviderSupported {
		t.Error("CacheStats().ProviderSupported = false for Ollama provider")
	}
}

// TestOllamaCacheUsageNoCachedField verifies an older server that omits
// prompt_eval_cached_count reports the whole prompt as uncached.
func TestOllamaCacheUsageNoCachedField(t *testing.T) {
	u := (&ollamaResponse{PromptEvalCount: 100, EvalCount: 5}).usage()
	if u.CacheReadTokens != 0 || u.CacheWriteTokens != 100 {
		t.Errorf("usage = %+v, want cache read 0, cache write 100", *u)
	}
}
