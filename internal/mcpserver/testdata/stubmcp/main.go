// Command stubmcp is a minimal stdio MCP server used by mcpserver tests. It
// advertises exactly one tool, "stub_ping", so a test can confirm the agent
// connected to a config- or caller-supplied MCP server by checking that the
// tool appears in the session's tool surface.
//
// It is built into a temp binary by the test harness (see buildStubMCP) and
// spawned via the acp.MCPServer stdio transport, exactly the way a real
// third-party MCP server would be.
package main

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func main() {
	s := server.NewMCPServer("stubmcp", "test")
	s.AddTool(
		mcp.Tool{
			Name:        "stub_ping",
			Description: "A no-op tool whose presence proves the stub MCP server connected.",
			InputSchema: mcp.ToolInputSchema{Type: "object"},
		},
		func(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return mcp.NewToolResultText("pong"), nil
		},
	)
	_ = server.ServeStdio(s)
}