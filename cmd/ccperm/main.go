// Command ccperm is a stdio MCP server exposing a single "permission_prompt"
// tool, used to bridge Claude Code's --permission-prompt-tool to an
// OnApproval callback hosted by the ClaudeCodeProvider over a Unix domain
// socket. See internal/ccperm for the protocol.
package main

import (
	"fmt"
	"os"

	"github.com/undefinedopcode/ollama-acp/internal/ccperm"
)

func main() {
	s := ccperm.NewServer()
	if err := ccperm.ServeStdio(s); err != nil {
		fmt.Fprintf(os.Stderr, "ccperm: %v\n", err)
		os.Exit(1)
	}
}
