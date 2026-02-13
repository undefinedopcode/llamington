package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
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

	// Default to stdio transport
	env := os.Environ()
	for k, v := range config.Env {
		env = append(env, k+"="+v)
	}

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
func (m *MCPManager) callTool(ctx context.Context, server *MCPServer, toolName string, args map[string]any) (string, error) {
	req := mcp.CallToolRequest{}
	req.Params.Name = toolName
	req.Params.Arguments = args

	result, err := server.client.CallTool(ctx, req)
	if err != nil {
		return "", fmt.Errorf("call tool: %w", err)
	}

	// Extract text content from result
	var texts []string
	for _, content := range result.Content {
		if textContent, ok := content.(mcp.TextContent); ok {
			texts = append(texts, textContent.Text)
		}
	}

	if result.IsError {
		return strings.Join(texts, "\n"), fmt.Errorf("tool error: %s", strings.Join(texts, "\n"))
	}

	return strings.Join(texts, "\n"), nil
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

// GetToolsBinaryPath returns the path to the ollama-acp-tools companion binary.
func GetToolsBinaryPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "ollama-acp-tools"
	}
	dir := filepath.Dir(exe)
	toolsPath := filepath.Join(dir, "ollama-acp-tools")
	if _, err := os.Stat(toolsPath); err == nil {
		return toolsPath
	}
	return "ollama-acp-tools"
}
