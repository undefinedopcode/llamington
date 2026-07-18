package mcpserver

import (
	"fmt"
	"strings"
)

// buildSessionSummary produces a compact, human-readable digest of a session
// snapshot: tool counts by kind, the list of file edits, and a trimmed excerpt
// of the assistant's final text. It reuses the per-tool summaries already
// stored on each ToolCallRecord.
func buildSessionSummary(s SessionSnapshot) string {
	var b strings.Builder

	toolCount := len(s.ToolCalls)
	if toolCount > 0 {
		byKind := make(map[string]int)
		for _, tc := range s.ToolCalls {
			k := tc.Kind
			if k == "" {
				k = "other"
			}
			byKind[k]++
		}
		// Stable order for readability.
		order := []string{"edit", "delete", "search", "read", "execute", "fetch", "other"}
		var parts []string
		for _, k := range order {
			if n := byKind[k]; n > 0 {
				parts = append(parts, fmt.Sprintf("%d %s%s", n, k, plural(n)))
			}
		}
		fmt.Fprintf(&b, "Ran %d tools (%s).\n", toolCount, strings.Join(parts, ", "))
	} else {
		b.WriteString("No tool calls.\n")
	}

	if len(s.FileEdits) > 0 {
		var edits []string
		for _, fe := range s.FileEdits {
			edits = append(edits, formatFileEdit(fe))
		}
		fmt.Fprintf(&b, "Edits: %s.\n", strings.Join(edits, ", "))
	}

	if text := strings.TrimSpace(s.AssistantText); text != "" {
		const maxExcerpt = 160
		excerpt := text
		if len([]rune(excerpt)) > maxExcerpt {
			excerpt = string([]rune(excerpt)[:maxExcerpt]) + "…"
		}
		// Collapse internal newlines so the summary stays on few lines.
		excerpt = strings.ReplaceAll(excerpt, "\n", " ")
		fmt.Fprintf(&b, "Assistant: %q\n", excerpt)
	}

	if s.StopReason != "" {
		fmt.Fprintf(&b, "Stop reason: %s\n", s.StopReason)
	}
	if s.Error != "" {
		fmt.Fprintf(&b, "Error: %s\n", s.Error)
	}

	return strings.TrimSuffix(b.String(), "\n")
}

func formatFileEdit(fe FileEdit) string {
	if fe.DestPath != "" {
		return fmt.Sprintf("%s (%s → %s)", fe.Path, fe.Op, fe.DestPath)
	}
	return fmt.Sprintf("%s (%s)", fe.Path, fe.Op)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}