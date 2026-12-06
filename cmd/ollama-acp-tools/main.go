// Command ollama-acp-tools is a deprecated compatibility wrapper.
//
// The tool server now lives in internal/acptools and ships inside the single
// llamington binary as `llamington mcp-tools`. This wrapper remains buildable
// for older configs/scripts that name the standalone binary, but `make` no
// longer builds it.
package main

import "github.com/undefinedopcode/ollama-acp/internal/acptools"

func main() {
	acptools.Run()
}
