package browser

import (
	"encoding/base64"
	"runtime"
	"syscall"
	"time"
)

// termSignal returns the OS-appropriate termination signal for the Chrome
// child process.
func termSignal() syscall.Signal {
	if runtime.GOOS == "windows" {
		return syscall.SIGKILL // windows has no SIGTERM
	}
	return syscall.SIGTERM
}

// decodeBase64 decodes a CDP base64 string payload (standard base64).
func decodeBase64(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}

// keyCodeFor returns the USB key code string CDP expects in Input events for
// common keys. For printable characters it returns the character itself.
func keyCodeFor(key string) string {
	switch key {
	case "Enter":
		return "Enter"
	case "Tab":
		return "Tab"
	case "Backspace":
		return "Backspace"
	case "Escape":
		return "Escape"
	case "ArrowUp":
		return "ArrowUp"
	case "ArrowDown":
		return "ArrowDown"
	case "ArrowLeft":
		return "ArrowLeft"
	case "ArrowRight":
		return "ArrowRight"
	case "Control", "Ctrl":
		return "ControlLeft"
	case "Shift":
		return "ShiftLeft"
	case "Alt":
		return "AltLeft"
	case "Meta", "Command":
		return "MetaLeft"
	case "Delete":
		return "Delete"
	case "Home":
		return "Home"
	case "End":
		return "End"
	case "PageUp":
		return "PageUp"
	case "PageDown":
		return "PageDown"
	case " ":
		return "Space"
	}
	// Single rune -> use as-is (e.g. "a", "1").
	if len([]rune(key)) == 1 {
		return key
	}
	return key
}

// vkeyFor returns a best-effort Windows virtual key code for common keys.
// Many keys share codes; this is a small map sufficient for shortcuts.
func vkeyFor(key string) int {
	switch key {
	case "Enter":
		return 13
	case "Tab":
		return 9
	case "Backspace":
		return 8
	case "Escape":
		return 27
	case "Delete":
		return 46
	case "Home":
		return 36
	case "End":
		return 35
	case "PageUp":
		return 33
	case "PageDown":
		return 34
	case "ArrowUp":
		return 38
	case "ArrowDown":
		return 40
	case "ArrowLeft":
		return 37
	case "ArrowRight":
		return 39
	case "Control", "Ctrl":
		return 17
	case "Shift":
		return 16
	case "Alt":
		return 18
	case " ", "Space":
		return 32
	case "Meta", "Command":
		return 91
	}
	// Letters: 'A'..'Z' = 65..90; digits '0'..'9' = 48..57.
	r := []rune(key)
	if len(r) == 1 {
		c := r[0]
		switch {
		case c >= 'a' && c <= 'z':
			return int(c) - 32
		case c >= 'A' && c <= 'Z':
			return int(c)
		case c >= '0' && c <= '9':
			return int(c)
		}
	}
	return 0
}

// --- lifecycle event wiring ----------------------------------------------
//
// CDP sends Page.lifecycleEvent events per session. For navigation waiting we
// temporarily wrap the tab's session event handler (registered in attach) so
// lifecycle events are also forwarded to a channel, then restore the original
// handler. The tab already has a handler set by attach; we chain onto it via a
// per-tab lifecycle overlay rather than replacing it, so console/network
// capture keeps working during navigation.

// lifecycleOverlay is a per-tab channel+done pair installed during waits.
type lifecycleOverlay struct {
	ch   chan string
	done chan struct{}
}

func wrapLifecycle(tab *Tab, ch chan string) {
	tab.olMu.Lock()
	defer tab.olMu.Unlock()
	tab.overlay = &lifecycleOverlay{ch: ch, done: make(chan struct{})}
}

func unwrapLifecycle(tab *Tab) {
	tab.olMu.Lock()
	ol := tab.overlay
	tab.overlay = nil
	tab.olMu.Unlock()
	if ol != nil {
		close(ol.done)
	}
}

// forwardLifecycle is called from the tab event handler chain (installed in
// attach via setSessionHandler) to push lifecycle event names to any active
// overlay. It is invoked from the read goroutine.
func forwardLifecycle(tab *Tab, method string, params []byte) {
	if method != "Page.lifecycleEvent" {
		return
	}
	tab.olMu.Lock()
	ol := tab.overlay
	tab.olMu.Unlock()
	if ol == nil {
		return
	}
	// Extract the "name" field (load, DOMContentLoaded, ...).
	name := extractJSONString(params, "name")
	if name == "" {
		return
	}
	select {
	case ol.ch <- name:
	case <-ol.done:
	}
}

func waitForLifecycle(ctx interface{ Done() <-chan struct{} }, ch chan string, target string) bool {
	// Poll the channel with a short tick so we honor ctx cancellation.
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case name := <-ch:
			if name == target {
				return true
			}
		case <-ctx.Done():
			return false
		case <-ticker.C:
			// re-loop to re-check ctx
		}
	}
}

// extractJSONString reads a top-level string field from a JSON object without
// a full unmarshal (used for lifecycle event "name").
func extractJSONString(data []byte, field string) string {
	// Tiny scanner: find "<field>":"<value>".
	needle := []byte(`"` + field + `":"`)
	idx := bytesIndex(data, needle)
	if idx < 0 {
		return ""
	}
	rest := data[idx+len(needle):]
	end := bytesIndex(rest, []byte(`"`))
	if end < 0 {
		return ""
	}
	return string(rest[:end])
}

func bytesIndex(s, sep []byte) int {
	n := len(sep)
	if n == 0 {
		return 0
	}
	if len(s) < n {
		return -1
	}
	for i := 0; i <= len(s)-n; i++ {
		match := true
		for j := 0; j < n; j++ {
			if s[i+j] != sep[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}