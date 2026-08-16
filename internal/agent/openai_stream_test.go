package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// sseServer returns an httptest server that replies to any request with the
// given SSE data lines (each wrapped as "data: <line>\n\n") followed by [DONE].
func sseServer(t *testing.T, events []string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range events {
			fmt.Fprintf(w, "data: %s\n\n", ev)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestChatStreamParallelToolCalls reproduces the xAI Grok failure mode: two
// parallel tool calls whose argument deltas interleave in one stream. Each
// delta carries its own tool-call index; keying accumulation by the choice
// index concatenated both calls' arguments into a single malformed call.
func TestChatStreamParallelToolCalls(t *testing.T) {
	events := []string{
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"search_docs","arguments":""}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"query\":"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"search_examples","arguments":""}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{\"query\":\"two\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"one\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	}
	srv := sseServer(t, events)

	p := NewOpenAIProvider(srv.URL, "test-key")
	resp, err := p.ChatStream(context.Background(), &ChatRequest{
		Model:    "grok-4",
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}

	if len(resp.ToolCalls) != 2 {
		t.Fatalf("got %d tool calls, want 2: %+v", len(resp.ToolCalls), resp.ToolCalls)
	}
	// Emission order preserved: call_a first, call_b second.
	a, b := resp.ToolCalls[0], resp.ToolCalls[1]
	if a.Name != "search_docs" || string(a.Args) != `{"query":"one"}` {
		t.Errorf("call 0 = %s %s, want search_docs {\"query\":\"one\"}", a.Name, a.Args)
	}
	if b.Name != "search_examples" || string(b.Args) != `{"query":"two"}` {
		t.Errorf("call 1 = %s %s, want search_examples {\"query\":\"two\"}", b.Name, b.Args)
	}
}

// TestChatStreamToolCallsNoIndex covers providers that stream tool calls
// without per-call index fields: a delta with an ID starts a new call, bare
// argument fragments continue the most recent one.
func TestChatStreamToolCallsNoIndex(t *testing.T) {
	events := []string{
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"call_a","type":"function","function":{"name":"read","arguments":"{\"file\":"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"function":{"arguments":"\"a.txt\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
	}
	srv := sseServer(t, events)

	p := NewOpenAIProvider(srv.URL, "test-key")
	resp, err := p.ChatStream(context.Background(), &ChatRequest{
		Model:    "gpt-test",
		Messages: []Message{{Role: RoleUser, Content: "hi"}},
	}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("got %d tool calls, want 1: %+v", len(resp.ToolCalls), resp.ToolCalls)
	}
	if resp.ToolCalls[0].Name != "read" || string(resp.ToolCalls[0].Args) != `{"file":"a.txt"}` {
		t.Errorf("got %s %s, want read {\"file\":\"a.txt\"}", resp.ToolCalls[0].Name, resp.ToolCalls[0].Args)
	}
}
