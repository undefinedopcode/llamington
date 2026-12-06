// Package selfcmd identifies the helper roles the single llamington binary
// can re-execute itself in. Callers that must spawn a subprocess (for example
// an MCP server named in Claude Code's --mcp-config) use Current to build the
// command instead of relying on a sibling binary.
package selfcmd

import (
	"fmt"
	"os"
)

const (
	// MCPTools is the subcommand that serves the MCP tool surface. With
	// ACP_TOOLS_SOCKET set it proxies the owning session's tools; otherwise it
	// serves the standalone hardcoded tool set.
	MCPTools = "mcp-tools"
	// Ccperm is the subcommand that serves Claude Code's permission-prompt MCP
	// server.
	Ccperm = "ccperm"
)

// Command is a resolved executable and its leading arguments.
type Command struct {
	Path string
	Args []string
}

// Current returns a command that re-executes this binary in the given helper
// role. The path is absolute (from os.Executable) so callers that resolve
// relative commands against another cwd still find the same binary.
func Current(subcommand string) (Command, error) {
	exe, err := os.Executable()
	if err != nil {
		return Command{}, fmt.Errorf("locate llamington executable: %w", err)
	}
	return Command{Path: exe, Args: []string{subcommand}}, nil
}
