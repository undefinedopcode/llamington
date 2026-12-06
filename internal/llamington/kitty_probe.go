package llamington

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// KittySupport is the result of a Kitty graphics capability probe.
type KittySupport struct {
	// Known reports that the probe produced a definitive answer. When false,
	// callers should fall back to environment heuristics.
	Known bool
	// Graphics reports support for the Kitty graphics protocol.
	Graphics bool
	// UnicodePlaceholders reports support for U=1 virtual placements, the
	// feature the inline image previews and banner rely on.
	UnicodePlaceholders bool
}

var kittySupportState struct {
	sync.RWMutex
	set     bool
	support KittySupport
}

// SetKittySupport caches the result of the startup probe for image rendering.
// The zero value means "probe not run" only when set=false; use
// ResetKittySupport to return to environment heuristics.
func SetKittySupport(s KittySupport) {
	kittySupportState.Lock()
	kittySupportState.set = true
	kittySupportState.support = s
	kittySupportState.Unlock()
}

// ResetKittySupport clears the cached probe result, restoring the environment
// heuristics. It is primarily for tests.
func ResetKittySupport() {
	kittySupportState.Lock()
	kittySupportState.set = false
	kittySupportState.support = KittySupport{}
	kittySupportState.Unlock()
}

func currentKittySupport() (KittySupport, bool) {
	kittySupportState.RLock()
	defer kittySupportState.RUnlock()
	return kittySupportState.support, kittySupportState.set
}

// Kitty graphics capability queries. The device-attributes query is a
// sentinel: every VT-compatible terminal answers it, so its reply marks the
// end of the probe even when the graphics queries went unanswered.
const (
	kittyGraphicsQuery    = "\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\"
	kittyFeatureQuery     = "\x1b_Ga=q,i=32,e=T,U=1,s=1,v=1,c=1,r=1,f=24;AAAA\x1b\\"
	deviceAttributesQuery = "\x1b[c"
)

// kittyProbeSequence returns the queries to send for this environment. Inside
// tmux the graphics APCs are wrapped for passthrough when the terminal allows
// it; the DA query is left alone because tmux answers it itself.
func kittyProbeSequence() string {
	graphics, feature := kittyGraphicsQuery, kittyFeatureQuery
	if os.Getenv("TMUX") != "" {
		graphics = tmuxPassthrough(graphics)
		feature = tmuxPassthrough(feature)
	}
	return graphics + feature + deviceAttributesQuery
}

// tmuxPassthrough wraps an escape sequence so tmux forwards it to the outer
// terminal (requires allow-passthrough). ESCs inside the payload are doubled.
func tmuxPassthrough(seq string) string {
	return "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
}

// ProbeKittyGraphics asks the terminal which Kitty graphics features it
// supports. It must be called while stdin is still owned by the caller, before
// Bubble Tea starts. The terminal is put in raw mode only for the duration of
// the query and restored before returning.
//
// A zero result (Known false) means the probe could not run or was
// inconclusive; callers fall back to environment heuristics.
func ProbeKittyGraphics(in, out *os.File, timeout time.Duration) KittySupport {
	if in == nil || out == nil || timeout <= 0 {
		return KittySupport{}
	}
	inFD, outFD := int(in.Fd()), int(out.Fd())
	if !term.IsTerminal(inFD) || !term.IsTerminal(outFD) {
		slog.Debug("kitty probe skipped: not a terminal", "stdin", term.IsTerminal(inFD), "stdout", term.IsTerminal(outFD))
		return KittySupport{}
	}
	state, err := term.MakeRaw(inFD)
	if err != nil {
		slog.Debug("kitty probe: raw mode failed", "error", err)
		return KittySupport{}
	}
	defer func() { _ = term.Restore(inFD, state) }()

	if _, err := out.Write([]byte(kittyProbeSequence())); err != nil {
		slog.Debug("kitty probe: write failed", "error", err)
		return KittySupport{}
	}

	tmux := os.Getenv("TMUX") != ""
	buf := readKittyReplies(in, timeout)
	slog.Debug("kitty probe reply", "bytes", len(buf), "data", string(buf))
	return parseKittyProbe(buf, tmux)
}

// readKittyReplies reads terminal replies until the DA sentinel, the timeout,
// or EOF. Real ttys don't support SetReadDeadline (os.File reports "file type
// does not support deadline"), so poll the fd and read only when it is ready.
func readKittyReplies(in *os.File, timeout time.Duration) []byte {
	fd := int(in.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		slog.Debug("kitty probe: set nonblock failed", "error", err)
		return nil
	}
	defer func() { _ = unix.SetNonblock(fd, false) }()

	deadline := time.Now().Add(timeout)
	var buf []byte
	tmp := make([]byte, 512)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		ms := int(remaining/time.Millisecond) + 1
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, ms)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			slog.Debug("kitty probe: poll failed", "error", err)
			break
		}
		if n == 0 {
			break
		}
		nr, err := in.Read(tmp)
		if nr > 0 {
			buf = append(buf, tmp[:nr]...)
			if hasDeviceAttributesReply(buf) {
				break
			}
		}
		if err != nil {
			break
		}
	}
	return buf
}

// parseKittyProbe decodes the replies to the graphics, feature, and
// device-attributes queries. It is split out for testing with synthetic
// terminal replies.
func parseKittyProbe(buf []byte, tmux bool) KittySupport {
	var graphics, featureSeen, placeholders bool
	for _, payload := range apcPayloads(buf) {
		switch {
		case hasKey(payload, "i=31") && hasKey(payload, "OK"):
			graphics = true
		case hasKey(payload, "i=32"):
			featureSeen = true
			// A terminal may answer a successful feature query with OK
			// (Rex), or echo the supported keys it found (kitty). Both
			// mean the U=1 virtual-placement action was accepted.
			if hasKey(payload, "OK") || (hasKey(payload, "e=T") && hasKey(payload, "U=1")) {
				placeholders = true
			}
		}
	}
	da := hasDeviceAttributesReply(buf)

	// A terminal that predates feature queries cannot answer e=T, but if it
	// speaks the graphics protocol it predates our fallback support for
	// placeholders too. Trust it optimistically; modern terminals answer the
	// feature query explicitly.
	if graphics && !featureSeen {
		placeholders = true
	}

	known := da || graphics || featureSeen
	// In tmux the DA reply may come from tmux itself, not the outer terminal.
	// Without a positive graphics reply, leave the result unknown so the
	// environment fallback can still help.
	if tmux && !graphics && !featureSeen {
		known = false
	}
	return KittySupport{
		Known:               known,
		Graphics:            graphics,
		UnicodePlaceholders: graphics && placeholders,
	}
}

// apcPayloads returns the contents of Kitty APC sequences (ESC _ ... ESC \).
func apcPayloads(buf []byte) []string {
	var out []string
	for {
		start := bytes.Index(buf, []byte("\x1b_"))
		if start < 0 {
			return out
		}
		buf = buf[start+2:]
		end := bytes.Index(buf, []byte("\x1b\\"))
		if end < 0 {
			return out
		}
		out = append(out, strings.TrimPrefix(string(buf[:end]), "G"))
		buf = buf[end+2:]
	}
}

// hasKey reports whether a comma/semicolon-separated graphics reply contains
// an exact key/value token.
func hasKey(s, key string) bool {
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' }) {
		if part == key {
			return true
		}
	}
	return false
}

// hasDeviceAttributesReply reports whether buf contains a primary device
// attributes response (CSI ? ... c).
func hasDeviceAttributesReply(buf []byte) bool {
	for i := 0; i+3 < len(buf); i++ {
		if buf[i] != 0x1b || buf[i+1] != '[' || buf[i+2] != '?' {
			continue
		}
		for j := i + 3; j < len(buf); j++ {
			switch {
			case buf[j] >= '0' && buf[j] <= '9', buf[j] == ';':
			case buf[j] == 'c':
				return true
			default:
				j = len(buf)
			}
		}
	}
	return false
}
