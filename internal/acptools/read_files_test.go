package acptools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func mkReq2(args map[string]any) mcp.CallToolRequest {
	var req mcp.CallToolRequest
	req.Params.Arguments = args
	return req
}

func withCWD2(t *testing.T, dir string) { t.Helper(); t.Setenv("ACP_SESSION_CWD", dir) }

func TestReadFilesBatch(t *testing.T) {
	dir := t.TempDir()
	withCWD2(t, dir)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a1\na2\n"), 0644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b1\nb2\n"), 0644)

	res, err := handleReadFiles(context.Background(), mkReq2(map[string]any{
		"file_paths": []any{"a.txt", "b.txt"},
	}))
	if err != nil || res.IsError {
		t.Fatalf("read_files: %v %+v", err, res)
	}
	text := res.Content[0].(mcp.TextContent).Text
	if !strings.Contains(text, "══════") || !strings.Contains(text, "a.txt") || !strings.Contains(text, "b.txt") {
		t.Errorf("expected headers for both files:\n%s", text)
	}
	if !strings.Contains(text, "a1") || !strings.Contains(text, "b2") {
		t.Errorf("expected content from both files:\n%s", text)
	}
}

func TestReadFilesPerFileErrors(t *testing.T) {
	dir := t.TempDir()
	withCWD2(t, dir)
	os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("hi\n"), 0644)

	res, err := handleReadFiles(context.Background(), mkReq2(map[string]any{
		"file_paths": []any{"ok.txt", "missing.txt"},
	}))
	if err != nil || res.IsError {
		t.Fatalf("read_files should not fail wholesale: %v %+v", err, res)
	}
	text := res.Content[0].(mcp.TextContent).Text
	if !strings.Contains(text, "hi") {
		t.Errorf("expected ok.txt content:\n%s", text)
	}
	if !strings.Contains(text, "[ERROR] file does not exist") {
		t.Errorf("expected inline error for missing file:\n%s", text)
	}
}

func TestReadFilesDirectoryReportedInline(t *testing.T) {
	dir := t.TempDir()
	withCWD2(t, dir)
	os.Mkdir(filepath.Join(dir, "sub"), 0755)

	res, _ := handleReadFiles(context.Background(), mkReq2(map[string]any{
		"file_paths": []any{"sub"},
	}))
	text := res.Content[0].(mcp.TextContent).Text
	if !strings.Contains(text, "[ERROR] path is a directory") {
		t.Errorf("expected directory error inline:\n%s", text)
	}
}

func TestReadFilesMissingParam(t *testing.T) {
	dir := t.TempDir()
	withCWD2(t, dir)
	res, _ := handleReadFiles(context.Background(), mkReq2(map[string]any{}))
	if !res.IsError {
		t.Errorf("expected error for missing file_paths")
	}
}

func TestReadFilesSharedOffsetLimit(t *testing.T) {
	dir := t.TempDir()
	withCWD2(t, dir)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1\n2\n3\n4\n5\n"), 0644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("1\n2\n3\n4\n5\n"), 0644)

	res, err := handleReadFiles(context.Background(), mkReq2(map[string]any{
		"file_paths": []any{"a.txt", "b.txt"},
		"offset":     float64(2),
		"limit":      float64(2),
	}))
	if err != nil || res.IsError {
		t.Fatalf("read_files: %v %+v", err, res)
	}
	text := res.Content[0].(mcp.TextContent).Text
	// Both files should show lines 2-3 only.
	if !strings.Contains(text, "     2\t2") || !strings.Contains(text, "     3\t3") {
		t.Errorf("expected offset=2/limit=2 output:\n%s", text)
	}
	if strings.Contains(text, "     1\t1") || strings.Contains(text, "     4\t4") {
		t.Errorf("did not expect lines outside [2,3]:\n%s", text)
	}
}
