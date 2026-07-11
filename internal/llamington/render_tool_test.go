package llamington

import "testing"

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
