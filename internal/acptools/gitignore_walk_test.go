package acptools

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

// runGrep runs handleGrep against dir with the given pattern and returns its
// text output.
func runGrep(t *testing.T, dir, pattern string) string {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{"pattern": pattern}
	t.Setenv("ACP_SESSION_CWD", dir)
	res, err := handleGrep(context.Background(), req)
	if err != nil {
		t.Fatalf("handleGrep: %v", err)
	}
	return res.Content[0].(mcp.TextContent).Text
}

// makeNestedGitignoreDir builds a monorepo-style tree exercising nested and
// scoped .gitignore semantics. The root .gitignore uses an unanchored file
// glob with a last-wins negation, an anchored dir-only pattern, and an
// unanchored dir-only pattern; a nested frontend/.gitignore scopes a pattern to
// its own subtree.
//
//	dir/
//	  .gitignore ->  *.log        (unanchored: any .log at any depth)
//	                 !keep.log    (last-wins re-include of keep.log)
//	                 /build/      (anchored dir-only: only the root build/)
//	                 temp/        (unanchored dir-only: any temp/ at any depth)
//	  app.go                 NEEDLE_APP       (visible)
//	  keep.log                                (visible: negation re-includes)
//	  drop.log                                (ignored by *.log)
//	  build/out.go           NEEDLE_BUILD     (pruned: /build/)
//	  dist/bundle.go         NEEDLE_ROOTDIST  (visible: dist/ not ignored at root)
//	  sub/build/keep.go      NEEDLE_SUBBUILD  (visible: /build/ is root-anchored)
//	  sub/temp/tmp.go        NEEDLE_TEMP      (pruned: temp/ floats to any depth)
//	  frontend/.gitignore -> dist/            (scoped to frontend/)
//	  frontend/dist/app.go   NEEDLE_FEDIST    (pruned: nested dist/)
//	  frontend/src/index.go  NEEDLE_FESRC     (visible)
//	  frontend/build.log                      (pruned by the ROOT *.log)
func makeNestedGitignoreDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustWrite(t, dir, ".gitignore", "*.log\n!keep.log\n/build/\ntemp/\n")
	mustWrite(t, dir, "app.go", "package main\n// NEEDLE_APP\n")
	mustWrite(t, dir, "keep.log", "keep me\n")
	mustWrite(t, dir, "drop.log", "drop me\n")
	mustWrite(t, dir, "build/out.go", "package build\n// NEEDLE_BUILD\n")
	mustWrite(t, dir, "dist/bundle.go", "package dist\n// NEEDLE_ROOTDIST\n")
	mustWrite(t, dir, "sub/build/keep.go", "package build\n// NEEDLE_SUBBUILD\n")
	mustWrite(t, dir, "sub/temp/tmp.go", "package temp\n// NEEDLE_TEMP\n")
	mustWrite(t, dir, "frontend/.gitignore", "dist/\n")
	mustWrite(t, dir, "frontend/dist/app.go", "package dist\n// NEEDLE_FEDIST\n")
	mustWrite(t, dir, "frontend/src/index.go", "package src\n// NEEDLE_FESRC\n")
	mustWrite(t, dir, "frontend/build.log", "logs\n")
	return dir
}

// TestGlobHonorsNestedGitignore verifies glob prunes a subtree ignored only by
// a nested frontend/.gitignore (frontend/dist) while the identically-named root
// dist/ - not ignored anywhere - stays visible.
func TestGlobHonorsNestedGitignore(t *testing.T) {
	dir := makeNestedGitignoreDir(t)
	out := runGlob(t, dir, map[string]any{"pattern": "**/*.go"})

	if strings.Contains(out, "frontend/dist") {
		t.Errorf("frontend/dist should be pruned by the nested frontend/.gitignore:\n%s", out)
	}
	if !strings.Contains(out, "dist/bundle.go") {
		t.Errorf("root dist/ is not ignored anywhere and should be visible:\n%s", out)
	}
	if !strings.Contains(out, "frontend/src/index.go") {
		t.Errorf("frontend/src should be visible:\n%s", out)
	}
}

// TestGrepHonorsNestedGitignore verifies grep also honors a nested .gitignore:
// the frontend/dist marker is not reported while the root dist and frontend/src
// markers are.
func TestGrepHonorsNestedGitignore(t *testing.T) {
	dir := makeNestedGitignoreDir(t)
	out := runGrep(t, dir, "NEEDLE_")

	for _, want := range []string{"NEEDLE_APP", "NEEDLE_ROOTDIST", "NEEDLE_FESRC"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %s in grep output:\n%s", want, out)
		}
	}
	if strings.Contains(out, "NEEDLE_FEDIST") {
		t.Errorf("grep descended into frontend/dist ignored by nested .gitignore:\n%s", out)
	}
}

// TestGlobAnchoredVsUnanchored verifies pattern anchoring: an anchored /build/
// prunes only the root build dir (sub/build survives), while an unanchored
// temp/ prunes matching directories at any depth.
func TestGlobAnchoredVsUnanchored(t *testing.T) {
	dir := makeNestedGitignoreDir(t)
	out := runGlob(t, dir, map[string]any{"pattern": "**/*.go"})

	if strings.Contains(out, "build/out.go") {
		t.Errorf("anchored /build/ should prune the root build dir:\n%s", out)
	}
	if !strings.Contains(out, "sub/build/keep.go") {
		t.Errorf("anchored /build/ must NOT prune sub/build (not root-level):\n%s", out)
	}
	if strings.Contains(out, "temp") {
		t.Errorf("unanchored temp/ should prune matching dirs at any depth:\n%s", out)
	}
}

// TestGlobLastWinsNegation verifies that within a single .gitignore file the
// last matching pattern wins: *.log ignores logs, but a following !keep.log
// re-includes keep.log while drop.log stays ignored.
func TestGlobLastWinsNegation(t *testing.T) {
	dir := makeNestedGitignoreDir(t)
	out := runGlob(t, dir, map[string]any{"pattern": "**/*.log"})

	if !strings.Contains(out, "keep.log") {
		t.Errorf("!keep.log should re-include keep.log (last-wins):\n%s", out)
	}
	if strings.Contains(out, "drop.log") {
		t.Errorf("drop.log should remain ignored by *.log:\n%s", out)
	}
	if strings.Contains(out, "build.log") {
		t.Errorf("frontend/build.log should be ignored by the root *.log:\n%s", out)
	}
}

// TestTreeHonorsNestedGitignore verifies tree (which uses its own recursive
// walk, not WalkDir) also honors a nested .gitignore: frontend/dist is hidden
// while the root dist/ and frontend/src stay visible.
func TestTreeHonorsNestedGitignore(t *testing.T) {
	dir := makeNestedGitignoreDir(t)
	out := runTree(t, dir, map[string]any{"depth": 5})

	if !strings.Contains(out, "src") {
		t.Errorf("frontend/src should be visible in tree:\n%s", out)
	}
	// The frontend subtree has a dist/ dir (ignored by frontend/.gitignore) and
	// the root has a dist/ dir (not ignored). Exactly one "dist" should appear.
	if got := strings.Count(out, "dist"); got != 1 {
		t.Errorf("expected exactly one dist/ (root visible, frontend/dist pruned), got %d:\n%s", got, out)
	}
	if strings.Contains(out, "NEEDLE") {
		t.Fatalf("tree unexpectedly printed file contents") // guard against accidental grep-like output
	}
}

// TestGlobDirOnlyPattern verifies a trailing-slash pattern matches directories
// only: an unanchored "target/" prunes the target directory (a/target) but a
// regular file also named target (b/target) is left visible.
func TestGlobDirOnlyPattern(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, dir, ".gitignore", "target/\n")
	mustWrite(t, dir, "a/target/x.go", "package a\n")
	mustWrite(t, dir, "b/target", "not a dir\n")

	goOut := runGlob(t, dir, map[string]any{"pattern": "**/*.go"})
	if strings.Contains(goOut, "a/target") {
		t.Errorf("dir-only target/ should prune the a/target directory:\n%s", goOut)
	}

	fileOut := runGlob(t, dir, map[string]any{"pattern": "**/target"})
	if !strings.Contains(fileOut, "b/target") {
		t.Errorf("dir-only target/ must NOT match the regular file b/target:\n%s", fileOut)
	}
	if strings.Contains(fileOut, "a/target") {
		t.Errorf("the a/target directory is pruned; nothing under it should appear:\n%s", fileOut)
	}
}
