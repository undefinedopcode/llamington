package acptools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// makeTreeDir creates a temp dir with a known layout for tree tests.
//
//	dir/
//	  visible.go
//	  .hidden.go
//	  sub/
//	    a.go
//	    ignored.go
//	  ignored/
//	    deep.go
func makeTreeDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustWrite(t, dir, "visible.go", "package x")
	mustWrite(t, dir, ".hidden.go", "package x")
	mustMkdir(t, dir, "sub")
	mustWrite(t, dir, "sub/a.go", "package x")
	mustWrite(t, dir, "sub/ignored.go", "package x")
	mustMkdir(t, dir, "ignored")
	mustWrite(t, dir, "ignored/deep.go", "package x")
	// .gitignore excludes "ignored/" dir and "sub/ignored.go".
	mustWrite(t, dir, ".gitignore", "ignored/\nsub/ignored.go\n")
	return dir
}

func mustWrite(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatalf("mkdir for %s: %v", name, err)
	}
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func mustMkdir(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, name), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", name, err)
	}
}

func runTree(t *testing.T, dir string, args map[string]any) string {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = args
	t.Setenv("ACP_SESSION_CWD", dir)
	result, err := handleTree(context.Background(), req)
	if err != nil {
		t.Fatalf("handleTree: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error result: %+v", result)
	}
	return result.Content[0].(mcp.TextContent).Text
}

func TestTreeDefaultsHideDotfilesAndGitignored(t *testing.T) {
	dir := makeTreeDir(t)
	out := runTree(t, dir, map[string]any{})

	if strings.Contains(out, ".hidden.go") {
		t.Errorf("dotfile should be hidden by default:\n%s", out)
	}
	if strings.Contains(out, "ignored") {
		t.Errorf("gitignored paths should be hidden by default:\n%s", out)
	}
	if !strings.Contains(out, "visible.go") {
		t.Errorf("visible file missing:\n%s", out)
	}
	if !strings.Contains(out, "sub/") {
		t.Errorf("sub/ should appear:\n%s", out)
	}
	if !strings.Contains(out, "a.go") {
		t.Errorf("sub/a.go should appear:\n%s", out)
	}
}

func TestTreeShowHidden(t *testing.T) {
	dir := makeTreeDir(t)
	out := runTree(t, dir, map[string]any{"show_hidden": true})

	if !strings.Contains(out, ".hidden.go") {
		t.Errorf("dotfile should appear with show_hidden=true:\n%s", out)
	}
	// .git is never shown even with show_hidden.
	if strings.Contains(out, ".git/") {
		t.Errorf(".git should never be shown:\n%s", out)
	}
	// gitignore still applies.
	if strings.Contains(out, "ignored/") {
		t.Errorf("gitignored dir should still be hidden:\n%s", out)
	}
}

func TestTreeRespectGitignoreFalse(t *testing.T) {
	dir := makeTreeDir(t)
	out := runTree(t, dir, map[string]any{"respect_gitignore": false, "show_hidden": false})

	if !strings.Contains(out, "ignored/") {
		t.Errorf("ignored/ should appear with respect_gitignore=false:\n%s", out)
	}
	if !strings.Contains(out, "deep.go") {
		t.Errorf("ignored/deep.go should appear:\n%s", out)
	}
}

func TestTreeShowFilesFalse(t *testing.T) {
	dir := makeTreeDir(t)
	out := runTree(t, dir, map[string]any{"show_files": false})

	if strings.Contains(out, "visible.go") {
		t.Errorf("files should be hidden with show_files=false:\n%s", out)
	}
	if !strings.Contains(out, "sub/") {
		t.Errorf("dirs should still appear:\n%s", out)
	}
}

// --- glob tests ---

func runGlob(t *testing.T, dir string, args map[string]any) string {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = args
	t.Setenv("ACP_SESSION_CWD", dir)
	result, err := handleGlob(context.Background(), req)
	if err != nil {
		t.Fatalf("handleGlob: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error result: %+v", result)
	}
	return result.Content[0].(mcp.TextContent).Text
}

func TestGlobDefaultsRespectGitignore(t *testing.T) {
	dir := makeTreeDir(t)
	out := runGlob(t, dir, map[string]any{"pattern": "**/*.go"})

	if strings.Contains(out, "ignored.go") || strings.Contains(out, "deep.go") {
		t.Errorf("gitignored files should be excluded by default:\n%s", out)
	}
	if !strings.Contains(out, "visible.go") {
		t.Errorf("visible.go should appear:\n%s", out)
	}
	if !strings.Contains(out, "a.go") {
		t.Errorf("sub/a.go should appear:\n%s", out)
	}
}

func TestGlobRespectGitignoreFalse(t *testing.T) {
	dir := makeTreeDir(t)
	out := runGlob(t, dir, map[string]any{"pattern": "**/*.go", "respect_gitignore": false})

	if !strings.Contains(out, "deep.go") {
		t.Errorf("ignored/deep.go should appear with respect_gitignore=false:\n%s", out)
	}
	if !strings.Contains(out, "ignored.go") {
		t.Errorf("sub/ignored.go should appear:\n%s", out)
	}
}

func TestGlobShowHiddenFalse(t *testing.T) {
	dir := makeTreeDir(t)
	out := runGlob(t, dir, map[string]any{"pattern": "**/*.go", "show_hidden": false})

	if strings.Contains(out, ".hidden.go") {
		t.Errorf("dotfiles should be excluded with show_hidden=false:\n%s", out)
	}
}

func TestGlobShowHiddenDefaultTrue(t *testing.T) {
	dir := makeTreeDir(t)
	// With respect_gitignore=false so the only filter is show_hidden (default true).
	out := runGlob(t, dir, map[string]any{"pattern": "**/.hidden.go", "respect_gitignore": false})

	if !strings.Contains(out, ".hidden.go") {
		t.Errorf("dotfile should appear by default (show_hidden defaults true):\n%s", out)
	}
}

func TestGlobParamErrorMentionsNewParams(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ACP_SESSION_CWD", dir)
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{}
	result, err := handleGlob(context.Background(), req)
	if err != nil {
		t.Fatalf("handleGlob: %v", err)
	}
	if !result.IsError {
		t.Fatalf("expected error result for missing pattern")
	}
	text := result.Content[0].(mcp.TextContent).Text
	if !strings.Contains(text, "show_hidden") || !strings.Contains(text, "respect_gitignore") {
		t.Errorf("param error should mention new optional params, got:\n%s", text)
	}
}
