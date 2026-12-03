package llamington

import (
	"errors"
	"os"
	"runtime"
	"sync"

	"github.com/atotto/clipboard"

	"github.com/undefinedopcode/ollama-acp/internal/rexterm"
)

// ClipboardEnv overrides how llamington copies: "osc52" (through the
// terminal), "system" (xclip/wl-copy/pbcopy) or "both". Unset or anything
// else picks automatically (see clipboardMode).
const ClipboardEnv = "LLAMINGTON_CLIPBOARD"

var (
	termOutMu sync.Mutex
	termOut   *rexterm.Output
)

// SetTerminalOutput gives the TUI the locked writer the Bubble Tea renderer
// writes through, so sequences sent outside a frame, such as an OSC 52
// clipboard write, never land in the middle of one. Without it, copying
// uses the system clipboard only.
func SetTerminalOutput(out *rexterm.Output) {
	termOutMu.Lock()
	termOut = out
	termOutMu.Unlock()
}

func terminalOutput() *rexterm.Output {
	termOutMu.Lock()
	defer termOutMu.Unlock()
	return termOut
}

type copyMode int

const (
	copySystem copyMode = iota // system clipboard, terminal as a fallback
	copyOSC52                  // terminal only
	copyBoth                   // both
)

// clipboardMode picks how to copy. The terminal (OSC 52) is right whenever
// the user's screen is on another machine: in Rex, whose apps run on a Mac
// or phone while llamington runs on the server; over SSH; and on a Linux
// box with no display, where xclip has nothing to copy to. Otherwise the
// system clipboard, which works in terminals that ignore OSC 52.
func clipboardMode() copyMode {
	switch os.Getenv(ClipboardEnv) {
	case "osc52":
		return copyOSC52
	case "system":
		return copySystem
	case "both":
		return copyBoth
	}
	if rexterm.InRex() || os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CONNECTION") != "" {
		return copyOSC52
	}
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return copyOSC52
	}
	return copySystem
}

var errNoClipboard = errors.New("no clipboard: the system one failed and there is no terminal to copy through")

// writeClipboard copies text the way clipboardMode says. It runs inside a
// tea.Cmd (off the update loop), so a slow xclip never stalls the UI.
func writeClipboard(text string) error {
	out := terminalOutput()
	osc52 := func() error {
		if out == nil {
			return errNoClipboard
		}
		out.WriteSequence(rexterm.ClipboardSequence(text))
		return nil
	}
	switch clipboardMode() {
	case copyOSC52:
		if err := osc52(); err == nil {
			return nil
		}
		return clipboard.WriteAll(text)
	case copyBoth:
		sysErr := clipboard.WriteAll(text)
		if err := osc52(); err != nil {
			return sysErr
		}
		return nil
	default:
		if err := clipboard.WriteAll(text); err != nil {
			if out == nil {
				return err
			}
			return osc52()
		}
		return nil
	}
}
