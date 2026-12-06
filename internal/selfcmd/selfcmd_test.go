package selfcmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCurrent(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	for _, sub := range []string{MCPTools, Ccperm} {
		cmd, err := Current(sub)
		if err != nil {
			t.Fatalf("Current(%q): %v", sub, err)
		}
		if cmd.Path != exe {
			t.Errorf("Current(%q).Path = %q, want %q", sub, cmd.Path, exe)
		}
		if !filepath.IsAbs(cmd.Path) {
			t.Errorf("Current(%q).Path is not absolute: %q", sub, cmd.Path)
		}
		if len(cmd.Args) != 1 || cmd.Args[0] != sub {
			t.Errorf("Current(%q).Args = %v, want [%q]", sub, cmd.Args, sub)
		}
	}
}
