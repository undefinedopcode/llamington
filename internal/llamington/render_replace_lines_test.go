package llamington

import (
	"strings"
	"testing"
)

// TestRenderReplaceLinesDiffFromRawOutput verifies the TUI still renders the
// replace_lines red/green diff after old_content moved to the structured side
// channel: core/handlers.go merges old_content as a top-level key in RawOutput
// (a sibling of "text"), and render_tool.go reads it directly from RawOutput.
func TestRenderReplaceLinesDiffFromRawOutput(t *testing.T) {
	m := Model{width: 80, styles: GetTheme("dark")}

	tc := &ToolCallState{
		Title:    "replace_lines",
		Status:   "completed",
		Expanded: true,
		RawInput: `{"file_path":"f.txt","start_line":2,"end_line":2,"new_content":"BETA\n"}`,
		// New RawOutput shape: display-only old_content top-level next to text.
		RawOutput: `{"old_content":"ALPHA\n","text":"Replaced lines 2-2 (new lines 2-2)"}`,
	}

	out := m.renderToolDetails(tc)

	if !strings.Contains(out, "ALPHA") {
		t.Errorf("expected removed (red) content %q in diff, got:\n%s", "ALPHA", out)
	}
	if !strings.Contains(out, "BETA") {
		t.Errorf("expected added (green) content %q in diff, got:\n%s", "BETA", out)
	}
}

// TestExtractOldContentTopLevel is a focused check that old_content is read from
// the RawOutput object directly (not from an unwrapped "text" payload).
func TestExtractOldContentTopLevel(t *testing.T) {
	rawOutput := `{"old_content":"gone\n","text":"prose"}`
	if got := extractJSONField(rawOutput, "old_content"); got != "gone\n" {
		t.Errorf("old_content = %q, want %q", got, "gone\n")
	}
}
