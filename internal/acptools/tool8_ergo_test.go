package acptools

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestParseNonNegIntRejectsNegatives is the TOOL-8 fix: negatives must be
// rejected (e.g. before=-2 in grep) rather than passed through.
func TestParseNonNegIntRejectsNegatives(t *testing.T) {
	tests := []struct {
		name   string
		in     any
		wantN  int
		wantOk bool
	}{
		{"positive float", float64(3), 3, true},
		{"zero float", float64(0), 0, true},
		{"negative float", float64(-2), 0, false},
		{"positive int", 5, 5, true},
		{"negative int", -1, 0, false},
		{"non-number", "x", 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, ok := parseNonNegInt(tt.in)
			if n != tt.wantN || ok != tt.wantOk {
				t.Errorf("parseNonNegInt(%v) = (%d, %v), want (%d, %v)", tt.in, n, ok, tt.wantN, tt.wantOk)
			}
		})
	}
}

// TestTruncateBytesRuneSafe verifies truncation never splits a multi-byte rune.
func TestTruncateBytesRuneSafe(t *testing.T) {
	// "é" is 2 bytes (0xC3 0xA9). Cutting at an odd byte inside it must back up.
	s := "aé" // bytes: 'a'(1) + 0xC3 0xA9
	// maxBytes=2 lands in the middle of "é"; result should be just "a".
	got := truncateBytes(s, 2)
	if got != "a" {
		t.Errorf("truncateBytes(%q, 2) = %q, want %q", s, got, "a")
	}
	if !utf8.ValidString(got) {
		t.Errorf("result %q is not valid UTF-8", got)
	}

	// A cut on a rune boundary keeps the whole rune.
	if got := truncateBytes(s, 3); got != "aé" {
		t.Errorf("truncateBytes(%q, 3) = %q, want %q", s, got, "aé")
	}

	// A long multibyte string truncated mid-rune stays valid UTF-8.
	long := strings.Repeat("界", 100) // 3 bytes each
	out := truncateBytes(long, 100)  // 100 is not a multiple of 3
	if !utf8.ValidString(out) {
		t.Errorf("truncated multibyte string is invalid UTF-8")
	}
	if len(out) > 100 {
		t.Errorf("truncated length %d exceeds max 100", len(out))
	}
}

// TestScannerLineErrActionable verifies bufio.ErrTooLong becomes an actionable
// message pointing at stat/binary (ERGO-4).
func TestScannerLineErrActionable(t *testing.T) {
	msg := scannerLineErr(bufio.ErrTooLong)
	if !strings.Contains(msg, "stat") {
		t.Errorf("message should suggest stat, got: %q", msg)
	}
	if !strings.Contains(strings.ToLower(msg), "binary") {
		t.Errorf("message should mention binary, got: %q", msg)
	}
	// Non-ErrTooLong errors keep the generic form.
	other := scannerLineErr(errors.New("boom"))
	if !strings.Contains(other, "boom") {
		t.Errorf("generic error not propagated: %q", other)
	}
}

// TestStatSymlinkReportsTarget is the TOOL-8 fix: stat uses Lstat so a symlink
// reports as a symlink and prints its target.
func TestStatSymlinkReportsTarget(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	target := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(target, []byte("hello\n"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	res, err := handleStat(context.Background(), mkReq(map[string]any{"file_path": link}))
	if err != nil {
		t.Fatalf("stat err: %v", err)
	}
	out := resultText(t, res)
	if !strings.Contains(out, "Type: symlink") {
		t.Errorf("expected Type: symlink, got:\n%s", out)
	}
	if !strings.Contains(out, "Target: "+target) {
		t.Errorf("expected Target: %s, got:\n%s", target, out)
	}
}

// TestReadShortCircuitsBinary is the ERGO-4 fix: reading a binary file returns
// a clear message instead of garbage.
func TestReadShortCircuitsBinary(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(p, []byte("PK\x03\x04\x00\x00binary\x00data"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := handleRead(context.Background(), mkReq(map[string]any{"file_path": "blob.bin"}))
	if err != nil {
		t.Fatalf("read err: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected error for binary file, got: %q", resultText(t, res))
	}
	if !strings.Contains(resultText(t, res), "binary") {
		t.Errorf("error should mention binary, got: %q", resultText(t, res))
	}
}

// TestGrepSkipsBinary verifies grep does not match inside binary files (ERGO-4).
func TestGrepSkipsBinary(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "text.txt"), []byte("needle here\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), []byte("needle\x00in binary\n"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := handleGrep(context.Background(), mkReq(map[string]any{"pattern": "needle"}))
	if err != nil {
		t.Fatalf("grep err: %v", err)
	}
	out := resultText(t, res)
	if !strings.Contains(out, "text.txt") {
		t.Errorf("expected text.txt match, got:\n%s", out)
	}
	if strings.Contains(out, "blob.bin") {
		t.Errorf("binary file should have been skipped, got:\n%s", out)
	}
}

// TestGrepInvalidArgsUsesParamError verifies the malformed-args path yields a
// paramError-style message (ERGO-4).
func TestGrepInvalidArgsUsesParamError(t *testing.T) {
	// Arguments that are not a map[string]any trigger the malformed-args path.
	var req = mkReq(nil)
	req.Params.Arguments = "not a map"
	res, err := handleGrep(context.Background(), req)
	if err != nil {
		t.Fatalf("grep err: %v", err)
	}
	if !res.IsError {
		t.Fatal("expected error")
	}
	out := resultText(t, res)
	if !strings.Contains(out, "Missing required parameter") || !strings.Contains(out, "pattern") {
		t.Errorf("expected paramError-style message, got: %q", out)
	}
}
