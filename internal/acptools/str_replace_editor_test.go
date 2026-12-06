package acptools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- str_replace_editor command dispatch (ERGO-2) ---

func TestStrReplaceEditorView(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\ngamma\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	res, err := handleStrReplaceEditor(context.Background(), mkReq(map[string]any{
		"command": "view",
		"path":    "f.txt",
	}))
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if res.IsError {
		t.Fatalf("view returned error: %q", resultText(t, res))
	}
	got := resultText(t, res)
	for _, want := range []string{"alpha", "beta", "gamma"} {
		if !strings.Contains(got, want) {
			t.Errorf("view output missing %q; got %q", want, got)
		}
	}
}

func TestStrReplaceEditorViewRange(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("l1\nl2\nl3\nl4\nl5\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	res, err := handleStrReplaceEditor(context.Background(), mkReq(map[string]any{
		"command":    "view",
		"path":       "f.txt",
		"view_range": []any{float64(2), float64(3)},
	}))
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if res.IsError {
		t.Fatalf("view range returned error: %q", resultText(t, res))
	}
	got := resultText(t, res)
	if !strings.Contains(got, "l2") || !strings.Contains(got, "l3") {
		t.Errorf("view_range [2,3] should include l2 and l3; got %q", got)
	}
	if strings.Contains(got, "l1") || strings.Contains(got, "l4") || strings.Contains(got, "l5") {
		t.Errorf("view_range [2,3] should exclude l1/l4/l5; got %q", got)
	}
}

func TestStrReplaceEditorViewRangeToEnd(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("l1\nl2\nl3\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	res, err := handleStrReplaceEditor(context.Background(), mkReq(map[string]any{
		"command":    "view",
		"path":       "f.txt",
		"view_range": []any{float64(2), float64(-1)},
	}))
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if res.IsError {
		t.Fatalf("view range returned error: %q", resultText(t, res))
	}
	got := resultText(t, res)
	if strings.Contains(got, "l1") {
		t.Errorf("view_range [2,-1] should exclude l1; got %q", got)
	}
	if !strings.Contains(got, "l2") || !strings.Contains(got, "l3") {
		t.Errorf("view_range [2,-1] should include l2 and l3; got %q", got)
	}
}

func TestStrReplaceEditorCreate(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)

	res, err := handleStrReplaceEditor(context.Background(), mkReq(map[string]any{
		"command":   "create",
		"path":      "new.txt",
		"file_text": "hello\nworld\n",
	}))
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if res.IsError {
		t.Fatalf("create returned error: %q", resultText(t, res))
	}
	if got := content(t, filepath.Join(dir, "new.txt")); got != "hello\nworld\n" {
		t.Errorf("created file = %q, want %q", got, "hello\nworld\n")
	}
}

func TestStrReplaceEditorStrReplace(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("the quick brown fox\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	res, err := handleStrReplaceEditor(context.Background(), mkReq(map[string]any{
		"command": "str_replace",
		"path":    "f.txt",
		"old_str": "quick brown",
		"new_str": "slow green",
	}))
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if res.IsError {
		t.Fatalf("str_replace returned error: %q", resultText(t, res))
	}
	if got := content(t, p); got != "the slow green fox\n" {
		t.Errorf("file = %q, want %q", got, "the slow green fox\n")
	}
}

func TestStrReplaceEditorStrReplaceDeletion(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("keepDROP\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	// new_str omitted entirely => deletion of old_str.
	res, err := handleStrReplaceEditor(context.Background(), mkReq(map[string]any{
		"command": "str_replace",
		"path":    "f.txt",
		"old_str": "DROP",
	}))
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if res.IsError {
		t.Fatalf("str_replace deletion returned error: %q", resultText(t, res))
	}
	if got := content(t, p); got != "keep\n" {
		t.Errorf("file = %q, want %q", got, "keep\n")
	}
}

func TestStrReplaceEditorInsert(t *testing.T) {
	tests := []struct {
		name       string
		file       string
		insertLine float64
		newStr     string
		want       string
	}{
		{
			name:       "insert after line 1",
			file:       "a\nb\nc\n",
			insertLine: 1,
			newStr:     "X",
			want:       "a\nX\nb\nc\n",
		},
		{
			name:       "insert_line 0 inserts at beginning",
			file:       "a\nb\nc\n",
			insertLine: 0,
			newStr:     "TOP",
			want:       "TOP\na\nb\nc\n",
		},
		{
			name:       "insert after last line appends",
			file:       "a\nb\nc\n",
			insertLine: 3,
			newStr:     "END",
			want:       "a\nb\nc\nEND\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			withCWD(t, dir)
			p := filepath.Join(dir, "f.txt")
			if err := os.WriteFile(p, []byte(tt.file), 0644); err != nil {
				t.Fatalf("write: %v", err)
			}
			res, err := handleStrReplaceEditor(context.Background(), mkReq(map[string]any{
				"command":     "insert",
				"path":        "f.txt",
				"insert_line": tt.insertLine,
				"new_str":     tt.newStr,
			}))
			if err != nil {
				t.Fatalf("handler err: %v", err)
			}
			if res.IsError {
				t.Fatalf("insert returned error: %q", resultText(t, res))
			}
			if got := content(t, p); got != tt.want {
				t.Errorf("file = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStrReplaceEditorUnknownCommand(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)

	res, err := handleStrReplaceEditor(context.Background(), mkReq(map[string]any{
		"command": "frobnicate",
		"path":    "f.txt",
	}))
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected error for unknown command, got success")
	}
	if got := resultText(t, res); !strings.Contains(got, "Unknown command") {
		t.Errorf("error = %q, want to mention 'Unknown command'", got)
	}
}

func TestStrReplaceEditorMissingCommand(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)

	res, err := handleStrReplaceEditor(context.Background(), mkReq(map[string]any{
		"path": "f.txt",
	}))
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected error for missing command, got success")
	}
	if got := resultText(t, res); !strings.Contains(got, "command") {
		t.Errorf("error = %q, want to mention missing command", got)
	}
}

// Backward compatibility: the old bare-edit alias (no command, old_str/new_str)
// should still perform a str_replace.
func TestStrReplaceEditorBackwardCompatNoCommand(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("one two three\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	res, err := handleStrReplaceEditor(context.Background(), mkReq(map[string]any{
		"path":    "f.txt",
		"old_str": "two",
		"new_str": "TWO",
	}))
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if res.IsError {
		t.Fatalf("backward-compat str_replace returned error: %q", resultText(t, res))
	}
	if got := content(t, p); got != "one TWO three\n" {
		t.Errorf("file = %q, want %q", got, "one TWO three\n")
	}
}

// --- path alias acceptance (ERGO-3.1) ---

func TestPathAliasAcceptedByHandlers(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("hello\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	// read via "path" instead of "file_path"
	res, err := handleRead(context.Background(), mkReq(map[string]any{"path": "f.txt"}))
	if err != nil {
		t.Fatalf("read err: %v", err)
	}
	if res.IsError {
		t.Fatalf("read via path alias errored: %q", resultText(t, res))
	}
	if !strings.Contains(resultText(t, res), "hello") {
		t.Errorf("read via path alias missing content: %q", resultText(t, res))
	}

	// edit via "path" instead of "file_path"
	res, err = handleEdit(context.Background(), mkReq(map[string]any{
		"path":       "f.txt",
		"old_string": "hello",
		"new_string": "goodbye",
	}))
	if err != nil {
		t.Fatalf("edit err: %v", err)
	}
	if res.IsError {
		t.Fatalf("edit via path alias errored: %q", resultText(t, res))
	}
	if got := content(t, p); got != "goodbye\n" {
		t.Errorf("edit via path alias: file = %q, want %q", got, "goodbye\n")
	}
}

// --- empty-content insert (ERGO-3.5) ---

func TestHandleInsertEmptyContentInsertsBlankLine(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("a\nb\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	// content explicitly present but empty => insert a blank line.
	res, err := handleInsert(context.Background(), mkReq(map[string]any{
		"file_path": "f.txt",
		"line":      float64(2),
		"content":   "",
	}))
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if res.IsError {
		t.Fatalf("empty-content insert errored: %q", resultText(t, res))
	}
	if got := content(t, p); got != "a\n\nb\n" {
		t.Errorf("file = %q, want %q", got, "a\n\nb\n")
	}
}

func TestHandleInsertAbsentContentStillErrors(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("a\nb\n"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	// content key absent entirely => still a paramError.
	res, err := handleInsert(context.Background(), mkReq(map[string]any{
		"file_path": "f.txt",
		"line":      float64(2),
	}))
	if err != nil {
		t.Fatalf("handler err: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected paramError when content absent, got success")
	}
	if got := resultText(t, res); !strings.Contains(got, "content") {
		t.Errorf("error = %q, want to mention content", got)
	}
	// File must be unchanged.
	if got := content(t, p); got != "a\nb\n" {
		t.Errorf("file changed on error: %q", got)
	}
}
