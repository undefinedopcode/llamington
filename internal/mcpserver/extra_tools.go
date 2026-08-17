package mcpserver

import (
	"sync"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

// extraToolsRegistry is a process-local map from an opaque tag string to a
// slice of in-process tool closures (agent.Tool with Handler funcs). It exists
// because agent.Tool handlers are Go closures that can't cross the JSON-RPC
// boundary (the in-process client marshals NewSessionRequest as JSON over an
// io.Pipe). The subagent runner registers extra tools under a UUID tag before
// creating the session; the tag travels through the JSON-RPC path as a plain
// string, and bridge.SetupSession looks the tools up by tag and appends them
// after the allowlist filter.
//
// The registry is safe for concurrent use (sync.Map). Entries are short-lived:
// the subagent runner registers before session creation and unregisters after
// the session is torn down, so the map does not grow unbounded.
var extraToolsRegistry sync.Map // tag (string) → []agent.Tool

// RegisterExtraTools stores extra in-process tools under tag. Overwrites any
// existing entry for the same tag.
func RegisterExtraTools(tag string, tools []agent.Tool) {
	extraToolsRegistry.Store(tag, tools)
}

// LookupExtraTools returns the extra tools registered under tag, or nil if
// none are registered. The entry remains in the map; call UnregisterExtraTools
// to remove it.
func LookupExtraTools(tag string) []agent.Tool {
	if v, ok := extraToolsRegistry.Load(tag); ok {
		if tools, ok := v.([]agent.Tool); ok {
			return tools
		}
	}
	return nil
}

// UnregisterExtraTools removes the entry for tag, if any. Safe to call with an
// unknown/already-removed tag.
func UnregisterExtraTools(tag string) {
	extraToolsRegistry.Delete(tag)
}