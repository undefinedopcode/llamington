package agent

import (
	"fmt"

	"github.com/undefinedopcode/ollama-acp/internal/sessiontools"
)

// ToolsToSpecs converts an assembled tool set into its declarative form for
// the session-tool bridge (Schema + name + description; handlers stay in the
// bridge process). Duplicate names are a hard error: callers decide between
// built-ins and user-provided MCP tools by name, and shadowing either way
// would be silent and confusing.
func ToolsToSpecs(tools []Tool) ([]sessiontools.ToolSpec, error) {
	seen := make(map[string]bool, len(tools))
	specs := make([]sessiontools.ToolSpec, 0, len(tools))
	for _, t := range tools {
		if seen[t.Name] {
			return nil, fmt.Errorf("duplicate tool name %q in session surface", t.Name)
		}
		seen[t.Name] = true
		specs = append(specs, sessiontools.ToolSpec{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.Parameters,
		})
	}
	return specs, nil
}
