// Command ccperm is a deprecated compatibility wrapper around the ccperm
// helper role. The single llamington binary serves the same role as
// `llamington ccperm`; this wrapper stays buildable for old configs but is no
// longer part of the normal build.
//
// It exposes a single "permission_prompt" tool, used to bridge Claude Code's
// --permission-prompt-tool to an OnApproval callback hosted by the
// ClaudeCodeProvider over a Unix domain socket. See internal/ccperm.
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
