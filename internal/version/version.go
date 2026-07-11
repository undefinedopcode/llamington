// Package version holds the single source of truth for the release version
// shared by the llamington TUI and the ollama-acp server. Override at build
// time with:
//
//	go build -ldflags "-X github.com/undefinedopcode/ollama-acp/internal/version.Version=v1.2.3"
package version

// Version is the release version reported by both binaries.
var Version = "0.1.1"
