package agent

import (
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
