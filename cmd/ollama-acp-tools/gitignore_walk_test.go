package main

import (
	"context"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// makeNodeModulesDir builds a tree with a gitignored node_modules/ (with nested
// content) and a .git/ directory, plus a visible source file. Used to verify the
// walk prunes ignored/.git directories during traversal.
//
//	dir/
//	  src/app.go            (unique marker: NEEDLE_SRC)
//	  node_modules/         (gitignored)
//	    left-pad/index.go   (unique marker: NEEDLE_NM)
//	  .git/
//	    hooks/pre-commit.go (unique marker: NEEDLE_GIT)
//	  .gitignore -> node_modules/
func makeNodeModulesDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustWrite(t, dir, "src/app.go", "package src\n// NEEDLE_SRC\n")
	mustWrite(t, dir, "node_modules/left-pad/index.go", "package leftpad\n// NEEDLE_NM\n")
	mustWrite(t, dir, ".git/hooks/pre-commit.go", "package hooks\n// NEEDLE_GIT\n")
	mustWrite(t, dir, ".gitignore", "node_modules/\n")
	return dir
}

// TestGlobSkipsNodeModulesAndGit verifies glob excludes files under a gitignored
// node_modules directory (pruned during traversal) and under .git (always
// skipped), while still returning ordinary source files.
func TestGlobSkipsNodeModulesAndGit(t *testing.T) {
	dir := makeNodeModulesDir(t)
	out := runGlob(t, dir, map[string]any{"pattern": "**/*.go"})

	if !strings.Contains(out, "src/app.go") {
		t.Errorf("expected src/app.go in results:\n%s", out)
	}
	if strings.Contains(out, "node_modules") {
		t.Errorf("gitignored node_modules/ should be pruned during the walk:\n%s", out)
	}
	if strings.Contains(out, ".git/") {
		t.Errorf(".git should always be skipped:\n%s", out)
	}
}

// TestGrepSkipsNodeModulesAndGit verifies grep does not descend into a gitignored
// node_modules directory or .git; the marker inside node_modules/.git must not be
// reported, while the source marker is.
func TestGrepSkipsNodeModulesAndGit(t *testing.T) {
	dir := makeNodeModulesDir(t)

	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{"pattern": "NEEDLE_"}
	t.Setenv("ACP_SESSION_CWD", dir)
	res, err := handleGrep(context.Background(), req)
	if err != nil {
		t.Fatalf("handleGrep: %v", err)
	}
	out := res.Content[0].(mcp.TextContent).Text

	if !strings.Contains(out, "NEEDLE_SRC") {
		t.Errorf("expected src marker in grep output:\n%s", out)
	}
	if strings.Contains(out, "NEEDLE_NM") {
		t.Errorf("grep descended into gitignored node_modules/:\n%s", out)
	}
	if strings.Contains(out, "NEEDLE_GIT") {
		t.Errorf("grep descended into .git/:\n%s", out)
	}
}
