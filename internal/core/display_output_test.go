package core

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestModelToolOutputStripsDisplayOnly verifies that display-only keys (the
// replace_lines side channel's old_content) are removed from a persisted tool
// RawOutput before it is replayed into model history on session restore, while
// the model-facing "text" is preserved.
func TestModelToolOutputStripsDisplayOnly(t *testing.T) {
	// Shape produced by OnToolResult for a replace_lines result: model prose in
	// "text", display-only removed lines in "old_content".
	rawOutput := `{"old_content":"b\n","text":"Replaced lines 2-2 (new lines 2-2)"}`

	got := modelToolOutput(rawOutput)

	if strings.Contains(got, "old_content") {
		t.Fatalf("restore leaked display-only old_content: %q", got)
	}
	var obj map[string]string
	if err := json.Unmarshal([]byte(got), &obj); err != nil {
		t.Fatalf("result not a JSON object: %v (%q)", err, got)
	}
	if obj["text"] != "Replaced lines 2-2 (new lines 2-2)" {
		t.Errorf("model-facing text = %q, want the prose message", obj["text"])
	}
	if _, ok := obj["old_content"]; ok {
		t.Errorf("old_content key still present")
	}
}

// TestModelToolOutputPassthrough verifies non-object outputs and outputs with no
// display-only keys are returned unchanged (byte-for-byte).
func TestModelToolOutputPassthrough(t *testing.T) {
	cases := []string{
		"",                              // empty
		"plain text output",             // not JSON
		`{"text":"just a normal read"}`, // normal wrapped tool result
		`{"exitCode":0,"stdout":"ok","stderr":""}`, // bash structured output
	}
	for _, in := range cases {
		if got := modelToolOutput(in); got != in {
			t.Errorf("modelToolOutput(%q) = %q, want unchanged", in, got)
		}
	}
}
