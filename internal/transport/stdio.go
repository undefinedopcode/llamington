// Package transport provides JSON-RPC transport over stdio.
package transport

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// StdioTransport handles JSON-RPC communication over stdin/stdout.
type StdioTransport struct {
	reader  *bufio.Reader
	writer  io.Writer
	writeMu sync.Mutex
}

// NewStdioTransport creates a new stdio transport.
func NewStdioTransport(in io.Reader, out io.Writer) *StdioTransport {
	return &StdioTransport{
		reader: bufio.NewReader(in),
		writer: out,
	}
}

// Read reads the next JSON-RPC message from stdin.
// Messages are newline-delimited JSON.
func (t *StdioTransport) Read() (*jsonrpc.Message, error) {
	line, err := t.reader.ReadBytes('\n')
	if err != nil {
		return nil, fmt.Errorf("read message: %w", err)
	}

	var msg jsonrpc.Message
	if err := json.Unmarshal(line, &msg); err != nil {
		return nil, fmt.Errorf("unmarshal message: %w", err)
	}

	return &msg, nil
}

// Write sends a JSON-RPC message to stdout.
// Thread-safe for concurrent writes.
func (t *StdioTransport) Write(msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal message: %w", err)
	}

	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	if _, err := t.writer.Write(data); err != nil {
		return fmt.Errorf("write message: %w", err)
	}
	if _, err := t.writer.Write([]byte("\n")); err != nil {
		return fmt.Errorf("write newline: %w", err)
	}

	return nil
}

// WriteRequest sends a JSON-RPC request.
func (t *StdioTransport) WriteRequest(req *jsonrpc.Request) error {
	return t.Write(req)
}

// WriteResponse sends a JSON-RPC response.
func (t *StdioTransport) WriteResponse(resp *jsonrpc.Response) error {
	return t.Write(resp)
}
