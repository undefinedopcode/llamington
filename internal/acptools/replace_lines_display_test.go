package acptools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// TestReplaceLinesDisplayOnlyAnnotation verifies the emission shape of the
// structured side channel: replace_lines returns the prose success message as a
// plain (model-facing) content item, and the removed lines as a second content
// item annotated Audience:["user"] so the host routes it to the TUI only.
func TestReplaceLinesDisplayOnlyAnnotation(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("a\nb\nc\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	res, err := handleReplaceLines(context.Background(), mkReq(map[string]any{
		"file_path":   "f.txt",
		"start_line":  float64(2),
		"end_line":    float64(2),
		"new_content": "B\n",
	}))
	if err != nil {
		t.Fatalf("handleReplaceLines err: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error: %q", resultText(t, res))
	}
	if len(res.Content) != 2 {
		t.Fatalf("expected 2 content items, got %d", len(res.Content))
	}

	// Item 0: model-facing prose, no user-only audience.
	model, ok := res.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("item 0 not text: %T", res.Content[0])
	}
	if model.Annotations != nil && len(model.Annotations.Audience) > 0 {
		t.Errorf("model item should not be display-only, got audience %v", model.Annotations.Audience)
	}
	if model.Text == "" {
		t.Errorf("model item text is empty")
	}

	// Item 1: display-only old_content, annotated Audience:["user"] and NOT
	// including "assistant".
	disp, ok := res.Content[1].(mcp.TextContent)
	if !ok {
		t.Fatalf("item 1 not text: %T", res.Content[1])
	}
	if disp.Annotations == nil {
		t.Fatalf("display item missing annotations")
	}
	seenUser := false
	for _, r := range disp.Annotations.Audience {
		if r == mcp.RoleAssistant {
			t.Errorf("display item must not target assistant audience")
		}
		if r == mcp.RoleUser {
			seenUser = true
		}
	}
	if !seenUser {
		t.Errorf("display item audience must include user, got %v", disp.Annotations.Audience)
	}

	// The display payload carries old_content as JSON.
	var side struct {
		OldContent string `json:"old_content"`
	}
	if err := json.Unmarshal([]byte(disp.Text), &side); err != nil {
		t.Fatalf("display item is not old_content JSON: %v (text=%q)", err, disp.Text)
	}
	// The removed line (line 2 of "a\nb\nc\n") rides in old_content.
	if !strings.Contains(side.OldContent, "b") {
		t.Errorf("old_content = %q, want it to contain the removed line %q", side.OldContent, "b")
	}
}
