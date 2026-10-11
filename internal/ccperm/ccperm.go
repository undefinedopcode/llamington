// Package ccperm implements the Claude Code --permission-prompt-tool bridge.
//
// Claude Code's headless (-p) mode does NOT emit can_use_tool control_request
// events on stdout (it auto-approves built-in tools). The only working
// permission mechanism is --permission-prompt-tool, which calls an MCP server
// tool with {tool_use_id, tool_name, input} and expects
// {behavior: "allow"|"deny", updatedInput?, message?} back.
//
// This package provides the pieces to bridge that to an OnApproval callback:
//
//   - Server: a stdio MCP server exposing a single "permission_prompt" tool.
//     It reads the socket path from the CLAUDE_PERM_SOCKET env var, connects
//     to the provider's Unix domain socket, and forwards each permission
//     request as a line-delimited JSON Request, then reads one JSON Response.
//
//   - The provider (in internal/agent/claudecode.go) hosts the socket: it
//     accepts connections, reads Request lines, routes them to OnApproval,
//     and writes Response lines back.
//
// Wire protocol over the Unix socket: newline-delimited JSON. One Request per
// line; one Response per line. A connection handles exactly one request
// (claude invokes the MCP tool once per permission decision, and the MCP server
// process is long-lived across many decisions but each tool call is separate;
// to keep it simple we open a fresh connection per request).
package ccperm

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// SocketEnvVar is the env var the MCP server reads to find the provider's
// Unix domain socket. The provider sets it in the claude subprocess's
// mcp-config env block.
const SocketEnvVar = "CLAUDE_PERM_SOCKET"

// Request is a permission prompt forwarded from claude code via the MCP tool.
type Request struct {
	ToolUseID string         `json:"tool_use_id"`
	ToolName  string         `json:"tool_name"`
	Input     map[string]any `json:"input"`
}

// Response is the decision the provider returns. Behavior is "allow" or "deny".
type Response struct {
	Behavior     string         `json:"behavior"`
	UpdatedInput map[string]any `json:"updatedInput,omitempty"`
	Message      string         `json:"message,omitempty"`
}

// Ask forwards a permission request to the provider's socket and returns the
// decision. The socket path comes from the CLAUDE_PERM_SOCKET env var. A
// fresh connection is opened per call.
func Ask(req Request) (Response, error) {
	sock := os.Getenv(SocketEnvVar)
	if sock == "" {
		return Response{Behavior: "deny", Message: "permission socket not configured"}, fmt.Errorf("ccperm: %s not set", SocketEnvVar)
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return Response{Behavior: "deny", Message: fmt.Sprintf("cannot reach permission socket: %v", err)}, err
	}
	defer conn.Close()

	body, err := json.Marshal(req)
	if err != nil {
		return Response{Behavior: "deny", Message: err.Error()}, err
	}
	body = append(body, '\n')
	if _, err := conn.Write(body); err != nil {
		return Response{Behavior: "deny", Message: fmt.Sprintf("write socket: %v", err)}, err
	}

	rd := bufio.NewReader(conn)
	line, err := rd.ReadBytes('\n')
	if err != nil && err != io.EOF {
		return Response{Behavior: "deny", Message: fmt.Sprintf("read socket: %v", err)}, err
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return Response{Behavior: "deny", Message: fmt.Sprintf("parse socket response: %v", err)}, err
	}
	return resp, nil
}

// permissionToolName is the single MCP tool name exposed by the server.
const permissionToolName = "permission_prompt"

// ToolName returns the fully-qualified MCP tool name claude expects via
// --permission-prompt-tool: mcp__<server>__permission_prompt.
func ToolName(serverName string) string {
	return "mcp__" + serverName + "__" + permissionToolName
}

// NewServer builds a stdio MCP server with a single permission_prompt tool
// that forwards calls to the provider's socket via Ask. The tool accepts
// {tool_use_id, tool_name, input} and returns the Response as JSON text.
func NewServer() *server.MCPServer {
	s := server.NewMCPServer("ccperm", "1.0.0",
		server.WithToolCapabilities(true),
	)
	s.AddTool(
		mcp.NewTool(permissionToolName,
			mcp.WithDescription("Handle permission requests from the Claude Code CLI"),
			mcp.WithString("tool_use_id", mcp.Description("Unique id for the tool invocation"), mcp.Required()),
			mcp.WithString("tool_name", mcp.Description("Name of the tool requesting permission"), mcp.Required()),
			mcp.WithObject("input", mcp.Description("The tool input parameters"), mcp.Required()),
		),
		handlePermissionPrompt,
	)
	return s
}

// handlePermissionPrompt is the MCP tool handler. It decodes the call,
// forwards it to the provider socket, and returns the decision as JSON text
// (the shape claude code expects: {behavior, updatedInput?, message?}).
func handlePermissionPrompt(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	toolUseID, _ := args["tool_use_id"].(string)
	toolName, _ := args["tool_name"].(string)
	input, _ := args["input"].(map[string]any)

	resp, err := Ask(Request{
		ToolUseID: toolUseID,
		ToolName:  toolName,
		Input:     input,
	})
	if err != nil {
		// On transport errors we still return a deny so claude doesn't run the
		// tool unchecked.
		resp = Response{Behavior: "deny", Message: fmt.Sprintf("permission bridge error: %v", err)}
	}
	body, _ := json.Marshal(resp)
	return mcp.NewToolResultText(string(body)), nil
}

// ServeStdio runs the MCP server over stdio until the context is cancelled or
// stdin closes.
func ServeStdio(s *server.MCPServer) error {
	return server.ServeStdio(s)
}

// Listener is the provider-side half: it accepts connections on a Unix domain
// socket, reads Request lines, and calls the handler to produce a Response.
// The provider constructs one per claude session and closes it when the
// session ends.
type Listener struct {
	listener net.Listener
	handler  func(Request) Response
	wg       sync.WaitGroup
	// mu guards cancel: Serve assigns it on its goroutine while Close reads
	// it from the caller's — a data race the race detector caught once
	// teardown overlapped Serve startup.
	mu     sync.Mutex
	cancel context.CancelFunc
}

// Listen creates a Listener on a fresh Unix domain socket in a temp dir. The
// handler is called for each permission request. Returns the socket path.
func Listen(handler func(Request) Response) (*Listener, string, error) {
	dir, err := os.MkdirTemp("", "ccperm-*")
	if err != nil {
		return nil, "", fmt.Errorf("create temp dir: %w", err)
	}
	sock := dir + "/perm.sock"
	ln, err := net.Listen("unix", sock)
	if err != nil {
		os.RemoveAll(dir)
		return nil, "", fmt.Errorf("listen unix: %w", err)
	}
	l := &Listener{listener: ln, handler: handler}
	return l, sock, nil
}

// Serve accepts connections until Close is called. Each connection handles one
// request (read Request, call handler, write Response, close).
func (l *Listener) Serve(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	l.mu.Lock()
	l.cancel = cancel
	l.mu.Unlock()
	for {
		conn, err := l.listener.Accept()
		if err != nil {
			return
		}
		l.wg.Add(1)
		go l.handle(ctx, conn)
	}
}

func (l *Listener) handle(ctx context.Context, conn net.Conn) {
	defer l.wg.Done()
	defer conn.Close()
	rd := bufio.NewReader(conn)
	line, err := rd.ReadBytes('\n')
	if err != nil && err != io.EOF {
		return
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		resp := Response{Behavior: "deny", Message: fmt.Sprintf("parse request: %v", err)}
		b, _ := json.Marshal(resp)
		conn.Write(append(b, '\n'))
		return
	}
	resp := l.handler(req)
	b, _ := json.Marshal(resp)
	conn.Write(append(b, '\n'))
}

// Close stops the listener and waits for in-flight requests to finish.
func (l *Listener) Close() error {
	l.mu.Lock()
	cancel := l.cancel
	l.cancel = nil
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	err := l.listener.Close()
	l.wg.Wait()
	if sock := l.listener.Addr().String(); sock != "" {
		_ = os.RemoveAll(sock)
	}
	if dir := filepath.Dir(l.listener.Addr().String()); dir != "" && dir != "." {
		_ = os.RemoveAll(dir)
	}
	return err
}
