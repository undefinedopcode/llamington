package authz

import "strings"

// DefaultEnabledKinds is the set of tool names auto mode covers when the user
// configures none. It is just bash, preserving the historical behavior where
// auto mode only assessed shell commands.
var DefaultEnabledKinds = []string{"bash"}

// NormalizeEnabledKinds returns a deduplicated set of tool names eligible for
// LLM auto-approval. An empty input yields the default (["bash"]). Destructive
// tool names are never eligible and are stripped out, so an operator cannot
// accidentally auto-approve a delete by listing it here — those tools are
// hard-gated regardless (see AssessKindDeny).
func NormalizeEnabledKinds(kinds []string) map[string]bool {
	out := make(map[string]bool)
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		// Never auto-approve destructive tools.
		if kindDenyTools[name] {
			return
		}
		out[name] = true
	}
	if len(kinds) == 0 {
		for _, k := range DefaultEnabledKinds {
			add(k)
		}
		return out
	}
	for _, k := range kinds {
		add(k)
	}
	// Always ensure bash is covered (it is the historical default and the only
	// kind with a prefix-allowlist stage).
	if len(out) == 0 {
		out["bash"] = true
	}
	return out
}
