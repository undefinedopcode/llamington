package llamington

import (
	"strings"
	"testing"
)

func TestExtractJSONNumber(t *testing.T) {
	tests := []struct {
		name    string
		jsonStr string
		field   string
		want    string
	}{
		{"plain int", `{"start_line":42,"end_line":45}`, "start_line", "42"},
		{"int with space", `{"start_line": 42}`, "start_line", "42"},
		{"exit code zero", `{"exitCode":0,"stdout":"hi"}`, "exitCode", "0"},
		{"field absent", `{"start_line":1}`, "missing", ""},
		{"string value not a number", `{"start_line":"42"}`, "start_line", ""},
		{"not an object", `[1,2,3]`, "start_line", ""},
		{"malformed", `{"start_line":`, "start_line", ""},
		{"empty", ``, "start_line", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractJSONNumber(tt.jsonStr, tt.field); got != tt.want {
				t.Errorf("extractJSONNumber(%q,%q) = %q, want %q", tt.jsonStr, tt.field, got, tt.want)
			}
		})
	}
}

func TestExtractMCPText(t *testing.T) {
	tests := []struct {
		name    string
		jsonStr string
		want    string
	}{
		{"text wrapper", `{"text":"hello world"}`, "hello world"},
		{"text wrapper with escapes", `{"text":"line1\nline2"}`, "line1\nline2"},
		{"content array wrapper", `{"content":[{"type":"text","text":"body"}]}`, "body"},
		{"bare mcp array", `[{"type":"text","text":"arr body"}]`, "arr body"},
		{"bash structured object has no text", `{"exitCode":0,"stdout":"out"}`, ""},
		{"empty text field", `{"text":""}`, ""},
		{"plain non-json passthrough", `just some plain text`, "just some plain text"},
		{"json object without text", `{"foo":"bar"}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractMCPText(tt.jsonStr); got != tt.want {
				t.Errorf("extractMCPText(%q) = %q, want %q", tt.jsonStr, got, tt.want)
			}
		})
	}
}

func TestExtractExitCode(t *testing.T) {
	tests := []struct {
		name      string
		rawOutput string
		want      string
	}{
		{"structured bash object", `{"exitCode":127,"stdout":"","stderr":"boom"}`, "127"},
		{"structured zero", `{"exitCode":0,"stdout":"ok"}`, "0"},
		{"text suffix in wrapper", `{"text":"some output\n[Exit code: 2]"}`, "2"},
		{"plain text suffix", `command failed [Exit code: 3]`, "3"},
		{"no exit code", `{"text":"all good"}`, ""},
		{"empty", ``, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractExitCode(tt.rawOutput); got != tt.want {
				t.Errorf("extractExitCode(%q) = %q, want %q", tt.rawOutput, got, tt.want)
			}
		})
	}
}

// newTestModel returns a minimal Model with default styles populated, enough
// for renderToolDetails / renderSubagentDetails tests that only touch m.styles.
func newTestModel(t *testing.T) Model {
	t.Helper()
	return Model{styles: GetTheme("")}
}

// TestRenderSubagentDetails verifies the subagent tool renderer parses the
// structured SubagentResult JSON and surfaces the prompt, the child's tool
// calls (with status glyphs), file edits, and the child's reply — rather than
// dumping the raw JSON blob.
func TestRenderSubagentDetails(t *testing.T) {
	m := newTestModel(t)
	tc := &ToolCallState{
		Title:    "subagent",
		Status:   "completed",
		RawInput: `{"prompt":"explore the registry","model":"kimi-k2.7-code","allowed_tools":["read","grep"],"max_turns":3}`,
		RawOutput: `{
		  "stopReason": "end_turn",
		  "assistant_text": "The registry has 3 sessions.",
		  "tool_calls": [
		    {"name":"read","status":"completed","isError":false,"summary":"registry.go"},
		    {"name":"grep","status":"completed","isError":false,"summary":"3 matches"}
		  ],
		  "file_edits": [{"tool":"write","path":"src/foo.go","op":"create"}]
		}`,
	}
	got := m.renderSubagentDetails(tc, "  ", 80)

	checks := map[string]bool{
		"prompt rendered":     strings.Contains(got, "explore the registry"),
		"model meta rendered": strings.Contains(got, "model: kimi-k2.7-code"),
		"tools meta rendered": strings.Contains(got, "tools: read,grep"),
		"tool call count":     strings.Contains(got, "child ran 2 tool call(s)"),
		"read call shown":      strings.Contains(got, "read"),
		"file edit shown":     strings.Contains(got, "foo.go"),
		"reply shown":         strings.Contains(got, "The registry has 3 sessions."),
		"no raw json leak":    !strings.Contains(got, `"stopReason"`),
	}
	for name, ok := range checks {
		if !ok {
			t.Errorf("renderSubagentDetails missing %q; got:\n%s", name, got)
		}
	}
}

// TestRenderSubagentDetailsError verifies an errored child result surfaces the
// error line and a failed-tool glyph.
func TestRenderSubagentDetailsError(t *testing.T) {
	m := newTestModel(t)
	tc := &ToolCallState{
		Title:    "subagent",
		Status:   "completed",
		RawInput: `{"prompt":"do a thing"}`,
		RawOutput: `{"error":"context deadline exceeded","tool_calls":[{"name":"bash","status":"failed","isError":true}]}`,
	}
	got := m.renderSubagentDetails(tc, "  ", 80)
	if !strings.Contains(got, "error: context deadline exceeded") {
		t.Errorf("expected error line, got:\n%s", got)
	}
	if !strings.Contains(got, "✕") {
		t.Errorf("expected a failed-tool glyph, got:\n%s", got)
	}
}

// TestRenderSubagentDetailsMalformed asserts a non-JSON RawOutput does not
// crash and falls back to showing the raw output trimmed.
func TestRenderSubagentDetailsMalformed(t *testing.T) {
	m := newTestModel(t)
	tc := &ToolCallState{
		Title:    "subagent",
		Status:   "completed",
		RawInput: `{"prompt":"x"}`,
		RawOutput: `not json at all, just a blob of text`,
	}
	got := m.renderSubagentDetails(tc, "  ", 80)
	if !strings.Contains(got, "not json at all") {
		t.Errorf("expected raw fallback text, got:\n%s", got)
	}
}
