package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// writeTestFile writes content to a file in a temp dir and returns the path.
func writeTestFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

func TestSearchFileContextLines(t *testing.T) {
	dir := t.TempDir()
	content := "line1\nline2\nMATCH\nline4\nline5\nMATCH2\nline7\n"
	p := writeTestFile(t, dir, "f.txt", content)

	re := regexp.MustCompile(`MATCH`)
	matches, lines, err := searchFile(p, re, false, true)
	if err != nil {
		t.Fatalf("searchFile: %v", err)
	}
	if len(matches) != 2 {
		t.Fatalf("want 2 matches, got %d", len(matches))
	}
	if matches[0].lineNum != 3 || matches[1].lineNum != 6 {
		t.Errorf("line numbers = %d, %d; want 3, 6", matches[0].lineNum, matches[1].lineNum)
	}
	if len(lines) != 7 {
		t.Errorf("want 7 lines, got %d", len(lines))
	}
	if lines[2] != "MATCH" || lines[5] != "MATCH2" {
		t.Errorf("lines wrong: %q, %q", lines[2], lines[5])
	}
}

func TestSearchFileNoContextSkipsLines(t *testing.T) {
	dir := t.TempDir()
	p := writeTestFile(t, dir, "f.txt", "a\nb\nc\n")

	re := regexp.MustCompile(`b`)
	matches, lines, err := searchFile(p, re, false, false)
	if err != nil {
		t.Fatalf("searchFile: %v", err)
	}
	if len(matches) != 1 || matches[0].lineNum != 2 {
		t.Errorf("unexpected matches: %+v", matches)
	}
	if lines != nil {
		t.Errorf("want nil lines when context not requested, got %d", len(lines))
	}
}

func TestSearchFileMultiline(t *testing.T) {
	dir := t.TempDir()
	// A pattern that spans two lines.
	content := "func foo() {\n\treturn 1\n}\nfunc bar() {\n\treturn 2\n}\n"
	p := writeTestFile(t, dir, "f.go", content)

	// (?s) so . matches newlines; match from "func foo" through the closing brace.
	re := regexp.MustCompile(`(?s)func foo\(\).*?\n\}`)
	matches, _, err := searchFile(p, re, true, false)
	if err != nil {
		t.Fatalf("searchFile: %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("want 1 multiline match, got %d", len(matches))
	}
	if matches[0].lineNum != 1 {
		t.Errorf("multiline match line = %d, want 1", matches[0].lineNum)
	}
}

func TestSearchFileLongLineTruncation(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("x", maxLineLength+500) // exceeds maxLineLength
	content := "short\n" + long + "\nend\n"
	p := writeTestFile(t, dir, "f.txt", content)

	re := regexp.MustCompile(`x`)
	matches, _, err := searchFile(p, re, false, false)
	if err != nil {
		t.Fatalf("searchFile: %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("want 1 match, got %d", len(matches))
	}
	if !strings.Contains(matches[0].line, "[line truncated]") {
		t.Errorf("expected truncation marker, got: %q", matches[0].line)
	}
}

func TestHandleGrepContextOutput(t *testing.T) {
	dir := t.TempDir()
	content := "alpha\nbeta\nGAMMA\ndelta\nepsilon\nGAMMA\nzeta\n"
	writeTestFile(t, dir, "f.txt", content)

	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"pattern": "GAMMA",
		"path":   dir,
		"context": 1,
	}

	// Set session CWD to the temp dir so relative paths resolve.
	t.Setenv("ACP_SESSION_CWD", dir)

	result, err := handleGrep(context.Background(), req)
	if err != nil {
		t.Fatalf("handleGrep: %v", err)
	}
	if result.IsError {
		t.Fatalf("unexpected error result: %+v", result)
	}
	text := result.Content[0].(mcp.TextContent).Text

	// Both GAMMA matches (lines 3 and 6) with 1 line of context each.
	// Window 1: lines 2-4; Window 2: lines 5-7. They touch at line 4/5? No: 4 and 5
	// are adjacent (hi=4, lo=5) so they merge into one block lines 2-7.
	if !strings.Contains(text, "--") || strings.Count(text, "--") != 0 {
		// They merge, so there should be NO "--" separator.
		if strings.Contains(text, "--") {
			t.Errorf("expected merged block (no separator), but got --:\n%s", text)
		}
	}
	// Should include line markers.
	if !strings.Contains(text, "> ") {
		t.Errorf("expected '>' match markers, got:\n%s", text)
	}
	// Should include context line "beta" and "zeta".
	if !strings.Contains(text, "beta") || !strings.Contains(text, "zeta") {
		t.Errorf("expected context lines beta and zeta, got:\n%s", text)
	}
}

func TestHandleGrepSeparatedContextBlocks(t *testing.T) {
	dir := t.TempDir()
	// Matches far apart so context windows don't merge.
	content := "A\nM\nB\nB\nB\nB\nB\nB\nM\nC\n"
	writeTestFile(t, dir, "f.txt", content)

	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"pattern": "M",
		"path":   dir,
		"context": 1,
	}
	t.Setenv("ACP_SESSION_CWD", dir)

	result, err := handleGrep(context.Background(), req)
	if err != nil {
		t.Fatalf("handleGrep: %v", err)
	}
	text := result.Content[0].(mcp.TextContent).Text

	// Windows: lines 1-3 and 8-10, separated by "--".
	if !strings.Contains(text, "--") {
		t.Errorf("expected '--' separator between blocks, got:\n%s", text)
	}
	if strings.Count(text, "--") != 1 {
		t.Errorf("expected exactly 1 separator, got %d:\n%s", strings.Count(text, "--"), text)
	}
}

func TestHandleGrepCountMode(t *testing.T) {
	dir := t.TempDir()
	content := "x\nx\ny\nx\n"
	writeTestFile(t, dir, "f.txt", content)

	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"pattern": "x",
		"path":   dir,
		"output_mode": "count",
	}
	t.Setenv("ACP_SESSION_CWD", dir)

	result, err := handleGrep(context.Background(), req)
	if err != nil {
		t.Fatalf("handleGrep: %v", err)
	}
	text := result.Content[0].(mcp.TextContent).Text
	// 3 matches of "x".
	if !strings.Contains(text, ":3") {
		t.Errorf("expected count of 3, got: %s", text)
	}
}