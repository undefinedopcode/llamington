package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/undefinedopcode/ollama-acp/internal/selfcmd"
)

// MCPServer represents a connected MCP server.
type MCPServer struct {
	name      string
	builtin   bool
	client    *client.Client
	transport transport.Interface
	tools     []mcp.Tool
}

// MCPServerConfig configures an MCP server connection.
type MCPServerConfig struct {
	Name      string
	Transport string // "stdio", "sse"
	Command   string
	Args      []string
	Env       map[string]string
	URL       string // For SSE transport
	Builtin   bool   // If true, tools are not prefixed with server name
}

// MCPManager manages connections to MCP servers.
type MCPManager struct {
	servers []*MCPServer
}

// NewMCPManager creates a new MCP manager.
func NewMCPManager() *MCPManager {
	return &MCPManager{}
}

// Connect connects to an MCP server and discovers its tools.
func (m *MCPManager) Connect(ctx context.Context, config MCPServerConfig) error {
	if config.Transport == "sse" {
		// SSE transport not implemented yet
		return fmt.Errorf("SSE transport not yet implemented")
	}

	// Default to stdio transport. Do NOT inherit the parent's full environment:
	// for ollama-acp that includes cloud provider secrets (ANTHROPIC_API_KEY,
	// OPENAI_API_KEY, ...) which must not leak into every spawned MCP server,
	// including untrusted third-party ones (SEC-7).
	env := minimalMCPEnv(config.Env)

	// Create stdio transport
	stdio := transport.NewStdio(config.Command, env, config.Args...)

	// Start the transport
	if err := stdio.Start(ctx); err != nil {
		return fmt.Errorf("start MCP transport: %w", err)
	}

	// Create the client
	c := client.NewClient(stdio)

	// Initialize the connection
	initReq := mcp.InitializeRequest{}
	initReq.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initReq.Params.ClientInfo = mcp.Implementation{
		Name:    "ollama-acp-agent",
		Version: "1.0.0",
	}

	_, err := c.Initialize(ctx, initReq)
	if err != nil {
		stdio.Close()
		return fmt.Errorf("initialize MCP: %w", err)
	}

	// Discover tools
	toolsReq := mcp.ListToolsRequest{}
	toolsResp, err := c.ListTools(ctx, toolsReq)
	if err != nil {
		stdio.Close()
		return fmt.Errorf("list tools: %w", err)
	}

	server := &MCPServer{
		name:      config.Name,
		builtin:   config.Builtin,
		client:    c,
		transport: stdio,
		tools:     toolsResp.Tools,
	}

	m.servers = append(m.servers, server)
	return nil
}

// Tools returns all discovered tools as agent.Tool format.
// Tool names are prefixed with the server name (e.g., "server__toolname")
// unless the server is marked as builtin.
func (m *MCPManager) Tools() []Tool {
	var tools []Tool

	for _, server := range m.servers {
		for _, mcpTool := range server.tools {
			tools = append(tools, m.convertTool(server, mcpTool))
		}
	}

	return tools
}

// convertTool converts an MCP tool to our agent.Tool format.
func (m *MCPManager) convertTool(server *MCPServer, mcpTool mcp.Tool) Tool {
	// Prefix tool name with server name (skip for builtin servers)
	name := mcpTool.Name
	if !server.builtin {
		name = server.name + "__" + mcpTool.Name
	}

	// Ensure InputSchema is valid for Ollama (requires type=object and properties)
	if mcpTool.InputSchema.Type == "" {
		mcpTool.InputSchema.Type = "object"
	}
	if mcpTool.InputSchema.Properties == nil {
		mcpTool.InputSchema.Properties = map[string]any{}
	}
	params, _ := json.Marshal(mcpTool.InputSchema)
	if len(params) == 0 || string(params) == "null" {
		params = []byte(`{"type":"object","properties":{}}`)
	}

	// Capture for closure
	serverRef := server
	toolName := mcpTool.Name

	return Tool{
		Name:        name,
		Description: mcpTool.Description,
		Parameters:  params,
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			return m.callTool(ctx, serverRef, toolName, args)
		},
	}
}

// callTool executes a tool on an MCP server.
//
// TextContent items annotated with a user-only audience (Audience contains
// "user" and not "assistant") are display-only: they are routed to the TUI via
// the display side channel (setToolDisplayOutput) and excluded from the joined
// model-facing text. This lets a tool hand the TUI a richer payload (e.g.
// replace_lines' removed lines for the red diff side) without spending model
// context on it. All other items are joined as the model-facing result exactly
// as before.
func (m *MCPManager) callTool(ctx context.Context, server *MCPServer, toolName string, args map[string]any) (string, error) {
	req := mcp.CallToolRequest{}
	req.Params.Name = toolName
	req.Params.Arguments = args

	result, err := server.client.CallTool(ctx, req)
	if err != nil {
		return "", fmt.Errorf("call tool: %w", err)
	}

	// Split content into model-facing text and display-only payload.
	modelText, display := splitMCPContent(result)

	if display != "" {
		setToolDisplayOutput(ctx, display)
	}

	if result.IsError {
		// Surface the server's error text exactly once, flagged as an error.
		// Returning it wrapped in ToolResultError makes the agent loop emit the
		// text verbatim instead of re-wrapping it as "Error: tool error: ...",
		// which previously triple-prefixed MCP errors (TOOL-8).
		return "", &ToolResultError{Text: modelText}
	}

	return modelText, nil
}

// splitMCPContent partitions a tool result's TextContent items into the
// model-facing text (joined by newlines, as before) and the display-only
// payload. Items annotated with a user-only audience (see isDisplayOnly) go to
// the display side; everything else is model-facing. Non-text content is
// ignored.
func splitMCPContent(result *mcp.CallToolResult) (modelText, display string) {
	var texts []string
	var displays []string
	for _, content := range result.Content {
		textContent, ok := content.(mcp.TextContent)
		if !ok {
			continue
		}
		if isDisplayOnly(textContent) {
			displays = append(displays, textContent.Text)
		} else {
			texts = append(texts, textContent.Text)
		}
	}
	return strings.Join(texts, "\n"), strings.Join(displays, "\n")
}

// isDisplayOnly reports whether an MCP content item is intended for the user
// (TUI) only and must be kept out of the model's context. A content item is
// display-only when it carries an audience annotation that includes "user" but
// not "assistant". Items with no annotation, or whose audience includes
// "assistant", remain model-facing.
func isDisplayOnly(tc mcp.TextContent) bool {
	if tc.Annotations == nil || len(tc.Annotations.Audience) == 0 {
		return false
	}
	for _, role := range tc.Annotations.Audience {
		if role == mcp.RoleAssistant {
			return false
		}
	}
	return true
}

// mcpEnvAllowlist is the set of parent environment variables passed through to
// spawned MCP server processes. It is deliberately minimal — process-hygiene
// variables only, never secrets. Everything else a server needs must be provided
// explicitly via its per-server config env (SEC-7).
//
// The bundled ollama-acp-tools server was audited: the only environment variable
// it reads is ACP_SESSION_CWD, which the bridge already sets explicitly through
// config.Env, so no server-specific allowlist entries are required here.
var mcpEnvAllowlist = []string{"PATH", "HOME", "LANG", "TERM"}

// minimalMCPEnv builds the environment for a spawned MCP server: the allowlisted
// parent variables plus the explicit per-server config env. Config entries take
// precedence over inherited ones and may introduce variables outside the
// allowlist (that is the intended, audited escape hatch).
func minimalMCPEnv(configEnv map[string]string) []string {
	env := make([]string, 0, len(mcpEnvAllowlist)+len(configEnv))
	seen := make(map[string]bool, len(configEnv))

	// Explicit per-server config first; these win over inherited values.
	for k, v := range configEnv {
		env = append(env, k+"="+v)
		seen[k] = true
	}

	for _, k := range mcpEnvAllowlist {
		if seen[k] {
			continue
		}
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}

	return env
}

// Close closes all MCP server connections.
func (m *MCPManager) Close() error {
	var errs []error
	for _, server := range m.servers {
		if err := server.transport.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	m.servers = nil
	if len(errs) > 0 {
		return fmt.Errorf("close errors: %v", errs)
	}
	return nil
}

// ToolsBinaryEnv optionally overrides the executable used for the MCP tool
// server. It exists for tests and for users migrating a custom standalone
// ollama-acp-tools binary; normal operation re-executes llamington itself.
const ToolsBinaryEnv = "LLAMINGTON_TOOLS_BINARY"

// ToolsCommand returns the command and leading args for the MCP tool server.
// The default is this binary re-executed as `llamington mcp-tools`, so no
// sibling ollama-acp-tools binary is required. A legacy explicit binary may be
// supplied through ToolsBinaryEnv (or ClaudeCodeOptions.ACPToolsBinary).
func ToolsCommand() (string, []string) {
	if bin := os.Getenv(ToolsBinaryEnv); bin != "" {
		return bin, nil
	}
	if cmd, err := selfcmd.Current(selfcmd.MCPTools); err == nil {
		return cmd.Path, cmd.Args
	}
	return "llamington", []string{selfcmd.MCPTools}
}
