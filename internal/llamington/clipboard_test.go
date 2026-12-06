package llamington

import (
	"os"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/rexterm"
)

// clearClipboardEnv blanks every variable clipboardMode reads, including the
// Rex markers: REX_BLOCK is set in every terminal the atlantis server opens.
func clearClipboardEnv(t *testing.T) {
	for _, k := range []string{ClipboardEnv, "TERM_PROGRAM", "REX_BLOCK", "SSH_TTY", "SSH_CONNECTION", "DISPLAY", "WAYLAND_DISPLAY"} {
		t.Setenv(k, "")
	}
}

func TestClipboardMode(t *testing.T) {
	clearClipboardEnv(t)
	t.Setenv("DISPLAY", ":0")
	if clipboardMode() != copySystem {
		t.Fatal("local desktop: want the system clipboard")
	}
	t.Setenv("TERM_PROGRAM", "rex")
	if clipboardMode() != copyOSC52 {
		t.Fatal("in Rex: want OSC 52")
	}
	t.Setenv("TERM_PROGRAM", "")
	t.Setenv("SSH_CONNECTION", "1.2.3.4 5 6.7.8.9 22")
	if clipboardMode() != copyOSC52 {
		t.Fatal("over SSH: want OSC 52")
	}
	t.Setenv(ClipboardEnv, "system")
	if clipboardMode() != copySystem {
		t.Fatal("override: want the system clipboard")
	}
	t.Setenv(ClipboardEnv, "both")
	if clipboardMode() != copyBoth {
		t.Fatal("override: want both")
	}
}

func TestWriteClipboardOSC52(t *testing.T) {
	clearClipboardEnv(t)
	t.Setenv(ClipboardEnv, "osc52")
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	SetTerminalOutput(rexterm.NewOutput(f))
	t.Cleanup(func() { SetTerminalOutput(nil) })

	if err := writeClipboard("copied text"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(f.Name())
	if want := rexterm.ClipboardSequence("copied text"); !strings.Contains(string(data), want) {
		t.Fatalf("output %q lacks %q", data, want)
	}
}
