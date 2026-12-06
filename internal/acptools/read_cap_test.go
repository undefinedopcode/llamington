package acptools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// writeBigFile writes a file of short numbered lines totalling well over the
// read byte cap and returns its line count.
func writeBigFile(t *testing.T, path string, bytes int) int {
	t.Helper()
	var b strings.Builder
	lines := 0
	for b.Len() < bytes {
		lines++
		fmt.Fprintf(&b, "line-%06d some padding words\n", lines)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return lines
}

func TestReadByteCap(t *testing.T) {
	dir := t.TempDir()
	withCWD2(t, dir)
	totalLines := writeBigFile(t, filepath.Join(dir, "big.md"), 3*maxReadOutputBytes)

	res, err := handleRead(context.Background(), mkReq2(map[string]any{
		"file_path": "big.md",
	}))
	if err != nil || res.IsError {
		t.Fatalf("read: %v %+v", err, res)
	}
	text := res.Content[0].(mcp.TextContent).Text

	// Output stays within the cap plus the warning's own size.
	if len(text) > maxReadOutputBytes+512 {
		t.Errorf("output %d bytes exceeds cap %d", len(text), maxReadOutputBytes)
	}
	if !strings.Contains(text, "[WARNING: output truncated at 32KB") {
		t.Errorf("expected byte-cap warning:\n...%s", text[len(text)-300:])
	}
	if !strings.Contains(text, fmt.Sprintf("of %d total", totalLines)) {
		t.Errorf("warning should report total line count %d:\n...%s", totalLines, text[len(text)-300:])
	}

	// The warning's continuation offset resumes exactly after the last shown line.
	lastShown := 0
	for _, ln := range strings.Split(text, "\n") {
		var n int
		if _, err := fmt.Sscanf(ln, "%d\tline-", &n); err == nil {
			lastShown = n
		}
	}
	if lastShown == 0 || lastShown >= totalLines {
		t.Fatalf("unexpected last shown line %d (total %d)", lastShown, totalLines)
	}
	if !strings.Contains(text, fmt.Sprintf("Use offset=%d to continue", lastShown+1)) {
		t.Errorf("expected continuation offset %d in warning:\n...%s", lastShown+1, text[len(text)-300:])
	}
}

func TestReadSmallFileNotAffectedByCap(t *testing.T) {
	dir := t.TempDir()
	withCWD2(t, dir)
	os.WriteFile(filepath.Join(dir, "small.txt"), []byte("one\ntwo\nthree\n"), 0o644)

	res, err := handleRead(context.Background(), mkReq2(map[string]any{
		"file_path": "small.txt",
	}))
	if err != nil || res.IsError {
		t.Fatalf("read: %v %+v", err, res)
	}
	text := res.Content[0].(mcp.TextContent).Text
	if strings.Contains(text, "WARNING") {
		t.Errorf("small file should not be truncated:\n%s", text)
	}
	if !strings.Contains(text, "three") {
		t.Errorf("expected full content:\n%s", text)
	}
}

func TestReadFilesBatchByteCap(t *testing.T) {
	dir := t.TempDir()
	withCWD2(t, dir)
	// Three files that each hit the per-file cap; the batch cap admits two
	// before the third is skipped.
	for _, name := range []string{"a.md", "b.md", "c.md"} {
		writeBigFile(t, filepath.Join(dir, name), 2*maxReadOutputBytes)
	}

	res, err := handleReadFiles(context.Background(), mkReq2(map[string]any{
		"file_paths": []any{"a.md", "b.md", "c.md"},
	}))
	if err != nil || res.IsError {
		t.Fatalf("read_files: %v %+v", err, res)
	}
	text := res.Content[0].(mcp.TextContent).Text

	if len(text) > maxReadFilesOutputBytes+maxReadOutputBytes+1024 {
		t.Errorf("batch output %d bytes far exceeds cap %d", len(text), maxReadFilesOutputBytes)
	}
	if !strings.Contains(text, "══════ "+filepath.Join(dir, "a.md")) {
		t.Errorf("expected first file to be read:\n%s", text[:200])
	}
	if strings.Contains(text, "══════ "+filepath.Join(dir, "c.md")) {
		t.Errorf("third file should have been skipped, not read")
	}
	if !strings.Contains(text, "batch cap") || !strings.Contains(text, "c.md") {
		t.Errorf("expected skip warning naming c.md:\n...%s", text[len(text)-400:])
	}
}
