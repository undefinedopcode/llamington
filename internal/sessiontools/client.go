package sessiontools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"time"
)

// Client is used by the bridge-mode MCP subprocess (`llamington mcp-tools`)
// to talk to the llamington bridge over the session-tool socket. Each RPC opens a
// fresh connection — tool-call latency is dominated by the model round-trip,
// so connection reuse buys nothing and complicates cancellation.
type Client struct {
	SocketPath string
	SessionID  string
	// DialTimeout bounds connection setup. Zero defaults to 10s.
	DialTimeout time.Duration
}

// dial opens a fresh connection to the socket. ctx bounds the dial; the
// returned connection has no deadline (a tool call may run for minutes — e.g.
// ask_user_question waits on the human).
func (c *Client) dial(ctx context.Context) (net.Conn, error) {
	d := net.Dialer{Timeout: c.DialTimeout}
	if d.Timeout == 0 {
		d.Timeout = 10 * time.Second
	}
	return d.DialContext(ctx, "unix", c.SocketPath)
}

// rpc sends one request and reads one response line.
func (c *Client) rpc(ctx context.Context, req Request) (Response, error) {
	conn, err := c.dial(ctx)
	if err != nil {
		return Response{}, fmt.Errorf("dial %s: %w", c.SocketPath, err)
	}
	defer conn.Close()

	body, err := json.Marshal(req)
	if err != nil {
		return Response{}, fmt.Errorf("marshal request: %w", err)
	}
	if _, err := conn.Write(append(body, '\n')); err != nil {
		return Response{}, fmt.Errorf("write request: %w", err)
	}

	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && err != io.EOF {
		return Response{}, fmt.Errorf("read response: %w", err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return Response{}, fmt.Errorf("parse response: %w", err)
	}
	return resp, nil
}

// ListTools fetches the session's tool surface from the bridge.
func (c *Client) ListTools(ctx context.Context) ([]ToolSpec, error) {
	resp, err := c.rpc(ctx, Request{Type: TypeList, SessionID: c.SessionID})
	if err != nil {
		return nil, err
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("bridge: %s", resp.Error)
	}
	return resp.Tools, nil
}

// CallTool forwards one invocation to the bridge and returns the string result
// the tool handler produced.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (string, error) {
	resp, err := c.rpc(ctx, Request{
		Type:      TypeCall,
		SessionID: c.SessionID,
		Name:      name,
		Args:      args,
	})
	if err != nil {
		return "", err
	}
	if resp.Error != "" {
		return "", fmt.Errorf("%s", resp.Error)
	}
	return resp.Result, nil
}
