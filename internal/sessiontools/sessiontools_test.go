package sessiontools

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// startTestListener spins up a Listener with canned callbacks and returns a
// ready-to-use Client pointing at it.
func startTestListener(t *testing.T, onList func(string) ([]ToolSpec, error), onCall func(string, string, map[string]any) (string, error)) (*Listener, *Client) {
	t.Helper()
	ln, sock, err := Listen(onList, onCall)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go ln.Serve(ctx)
	return ln, &Client{SocketPath: sock, SessionID: "sess-1"}
}

func TestSpecMCPRoundTrip(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","required":["title"],"properties":{"title":{"type":"string","description":"A title"}}}`)
	spec := ToolSpec{Name: "plan", Description: "Create a plan", Parameters: schema}

	mcpTool, err := spec.ToMCP()
	if err != nil {
		t.Fatalf("ToMCP: %v", err)
	}
	if mcpTool.Name != "plan" {
		t.Errorf("name: got %q", mcpTool.Name)
	}
	if len(mcpTool.InputSchema.Required) != 1 || mcpTool.InputSchema.Required[0] != "title" {
		t.Errorf("required: got %v", mcpTool.InputSchema.Required)
	}
	prop, ok := mcpTool.InputSchema.Properties["title"].(map[string]any)
	if !ok {
		t.Fatalf("properties.title missing or wrong type: %#v", mcpTool.InputSchema.Properties)
	}
	if prop["type"] != "string" {
		t.Errorf("title.type: got %v", prop["type"])
	}

	back, err := SpecFromMCP(mcpTool)
	if err != nil {
		t.Fatalf("SpecFromMCP: %v", err)
	}
	if back.Name != spec.Name || back.Description != spec.Description {
		t.Errorf("round-trip drift: %+v", back)
	}
	mcpTool2, err := back.ToMCP()
	if err != nil {
		t.Fatalf("second ToMCP: %v", err)
	}
	if len(mcpTool2.InputSchema.Required) != 1 {
		t.Errorf("second round-trip lost required: %v", mcpTool2.InputSchema.Required)
	}
}

func TestToMCPEmptyParams(t *testing.T) {
	spec := ToolSpec{Name: "plan_status", Description: "Show the plan"}
	mcpTool, err := spec.ToMCP()
	if err != nil {
		t.Fatalf("ToMCP: %v", err)
	}
	if mcpTool.InputSchema.Type != "object" {
		t.Errorf("default schema type: got %q", mcpTool.InputSchema.Type)
	}
}

func TestClientServerRoundTrip(t *testing.T) {
	tools := []ToolSpec{
		{Name: "ping", Description: "Ping the bridge", Parameters: json.RawMessage(`{"type":"object"}`)},
		{Name: "plan", Description: "Make a plan"},
	}
	_, client := startTestListener(t,
		func(sessionID string) ([]ToolSpec, error) {
			if sessionID != "sess-1" {
				t.Errorf("list: unexpected session %q", sessionID)
			}
			return tools, nil
		},
		func(sessionID, name string, args map[string]any) (string, error) {
			if name == "ping" {
				return "pong", nil
			}
			return "", &testError{"unknown tool " + name}
		},
	)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	got, err := client.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(got) != 2 || got[0].Name != "ping" {
		t.Errorf("ListTools: got %+v", got)
	}

	res, err := client.CallTool(ctx, "ping", map[string]any{"x": 1})
	if err != nil {
		t.Fatalf("CallTool ping: %v", err)
	}
	if res != "pong" {
		t.Errorf("CallTool result: got %q", res)
	}

	_, err = client.CallTool(ctx, "nope", nil)
	if err == nil {
		t.Fatal("CallTool unknown: expected error, got nil")
	}
}

func TestCallUnknownSession(t *testing.T) {
	_, client := startTestListener(t,
		func(sessionID string) ([]ToolSpec, error) { return nil, &testError{"no session " + sessionID} },
		func(string, string, map[string]any) (string, error) { return "", nil },
	)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := client.ListTools(ctx)
	if err == nil {
		t.Fatal("expected error for unknown session")
	}
}

func TestBadRequests(t *testing.T) {
	ln, sock, err := Listen(
		func(string) ([]ToolSpec, error) { return nil, nil },
		func(string, string, map[string]any) (string, error) { return "", nil },
	)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ln.Serve(ctx)

	// Garbage line → error response, connection closes.
	c := &Client{SocketPath: sock, SessionID: "s"}
	conn, err := c.dial(ctx)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	conn.Write([]byte("not json\n"))
	buf := make([]byte, 1024)
	n, _ := conn.Read(buf)
	conn.Close()
	var resp Response
	if err := json.Unmarshal(buf[:n], &resp); err != nil {
		t.Fatalf("bad-garbage reply unparseable: %v", err)
	}
	if resp.Error == "" {
		t.Error("expected error for garbage request")
	}

	// Unknown type.
	_, err = c.rpc(ctx, Request{Type: "frobnicate", SessionID: "s"})
	if err == nil {
		// rpc itself succeeded; the Error field carries it.
		// (rpc returns the parsed Response; check via a raw call)
	}
	resp2, _ := c.rpc(ctx, Request{Type: "frobnicate", SessionID: "s"})
	if resp2.Error == "" {
		t.Error("expected error for unknown type")
	}
}

type testError struct{ msg string }

func (e *testError) Error() string { return e.msg }
