package llamington

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRexOpener(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "rex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REX_BIN_DIR", dir)

	// REX_BLOCK is set in every terminal the atlantis server opens, so clear
	// it to test the outside-Rex path (TERM_PROGRAM alone is not enough).
	t.Setenv("REX_BLOCK", "")
	t.Setenv("TERM_PROGRAM", "xterm")
	if got := rexOpener(); got != "" {
		t.Fatalf("outside Rex: got %q, want the platform opener", got)
	}
	t.Setenv("TERM_PROGRAM", "rex")
	if got := rexOpener(); got != bin {
		t.Fatalf("in Rex: got %q, want %q", got, bin)
	}
}
