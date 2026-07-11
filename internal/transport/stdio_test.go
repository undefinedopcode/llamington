package transport

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// TestStdioTransport_ReadFraming verifies line-delimited framing: successive
// Read calls return successive newline-separated JSON objects, and the reader
// tolerates messages of differing shapes on adjacent lines.
func TestStdioTransport_ReadFraming(t *testing.T) {
	input := `{"jsonrpc":"2.0","id":1,"method":"a","params":{"x":1}}` + "\n" +
		`{"jsonrpc":"2.0","method":"note"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"result":{"ok":true}}` + "\n"

	tr := NewStdioTransport(strings.NewReader(input), &bytes.Buffer{})

	m1, err := tr.Read()
	if err != nil {
		t.Fatalf("read 1: %v", err)
	}
	if !m1.IsRequest() || m1.Method != "a" {
		t.Errorf("msg1 = %+v, want request method a", m1)
	}

	m2, err := tr.Read()
	if err != nil {
		t.Fatalf("read 2: %v", err)
	}
	if !m2.IsRequest() || m2.Method != "note" || m2.ID != nil {
		t.Errorf("msg2 = %+v, want notification note", m2)
	}

	m3, err := tr.Read()
	if err != nil {
		t.Fatalf("read 3: %v", err)
	}
	if !m3.IsResponse() {
		t.Errorf("msg3 = %+v, want response", m3)
	}

	// Fourth read hits EOF.
	if _, err := tr.Read(); err == nil {
		t.Error("expected EOF error after last message")
	}
}

// TestStdioTransport_ReadMalformed verifies malformed JSON surfaces as an error
// rather than a partial message.
func TestStdioTransport_ReadMalformed(t *testing.T) {
	tr := NewStdioTransport(strings.NewReader("{not json}\n"), &bytes.Buffer{})
	if _, err := tr.Read(); err == nil {
		t.Fatal("expected unmarshal error for malformed JSON line")
	}
}

// TestStdioTransport_ReadNoTrailingNewline verifies a final line without a
// trailing newline is not delivered (ReadBytes requires the delimiter). This
// documents the framing contract.
func TestStdioTransport_ReadNoTrailingNewline(t *testing.T) {
	tr := NewStdioTransport(strings.NewReader(`{"jsonrpc":"2.0","method":"x"}`), &bytes.Buffer{})
	if _, err := tr.Read(); err == nil {
		t.Error("expected error: line without trailing newline should not frame")
	}
}

// TestStdioTransport_WriteAppendsNewline verifies each written message is
// serialized as compact JSON followed by exactly one newline.
func TestStdioTransport_WriteAppendsNewline(t *testing.T) {
	var buf bytes.Buffer
	tr := NewStdioTransport(strings.NewReader(""), &buf)

	rid := jsonrpc.NewNumberID(1)
	resp := &jsonrpc.Response{JSONRPC: jsonrpc.Version, ID: &rid, Result: json.RawMessage(`{"ok":true}`)}
	if err := tr.WriteResponse(resp); err != nil {
		t.Fatalf("write: %v", err)
	}

	req := &jsonrpc.Request{JSONRPC: jsonrpc.Version, Method: "ping"}
	if err := tr.WriteRequest(req); err != nil {
		t.Fatalf("write: %v", err)
	}

	out := buf.String()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 newline-delimited lines, got %d: %q", len(lines), out)
	}
	if !strings.HasSuffix(out, "\n") {
		t.Error("output must end with a newline")
	}
	// Each line must be independently valid JSON (round-trips through Message).
	for i, line := range lines {
		var m jsonrpc.Message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Errorf("line %d not valid JSON: %v", i, err)
		}
	}
}

// TestStdioTransport_WriteRoundTrip confirms a written message can be read back
// through a second transport over the same bytes.
func TestStdioTransport_WriteRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	w := NewStdioTransport(strings.NewReader(""), &buf)

	rid := jsonrpc.NewStringID("abc")
	orig := &jsonrpc.Request{
		JSONRPC: jsonrpc.Version,
		ID:      &rid,
		Method:  "session/prompt",
		Params:  json.RawMessage(`{"sessionId":"s1"}`),
	}
	if err := w.WriteRequest(orig); err != nil {
		t.Fatalf("write: %v", err)
	}

	r := NewStdioTransport(bytes.NewReader(buf.Bytes()), &bytes.Buffer{})
	msg, err := r.Read()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	got := msg.AsRequest()
	if got.Method != orig.Method || got.ID.String() != "abc" {
		t.Errorf("round-trip = %+v, want method %q id abc", got, orig.Method)
	}
}
