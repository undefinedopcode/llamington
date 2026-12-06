// Package rexterm holds the integrations with the Rex terminal (atlantis):
// the Program Status Protocol (OSC 7501), which tells the terminal what a
// program is doing, and the handling of the Program Resume Protocol's token
// (OSC7577_TOKEN), which must never reach the commands an agent runs.
//
// Specs: https://www.superlogical.com/rex/docs/build/program-status and
// https://www.superlogical.com/rex/docs/build/program-resume.
package rexterm

import (
	"encoding/base64"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// ResumeTokenEnv is the variable a terminal sets to the secret that signs
// OSC 7577 resume reports.
const ResumeTokenEnv = "OSC7577_TOKEN"

var (
	tokenMu     sync.Mutex
	resumeToken string
)

// TakeResumeToken removes OSC7577_TOKEN from this process's environment and
// keeps it for this package's own use. Call it first thing in main, before
// anything starts a child: whoever holds the token can register a command the
// terminal runs later with the user's rights, so it must not reach the shell
// commands, MCP servers or browsers the agent starts. The spec asks agents
// that run tools to strip it from their children; unsetting it here strips it
// from every child at once. Safe to call more than once.
func TakeResumeToken() {
	tokenMu.Lock()
	defer tokenMu.Unlock()
	if v, ok := os.LookupEnv(ResumeTokenEnv); ok {
		if resumeToken == "" {
			resumeToken = v
		}
		_ = os.Unsetenv(ResumeTokenEnv)
	}
}

// ResumeToken returns the token TakeResumeToken kept, or "".
func ResumeToken() string {
	tokenMu.Lock()
	defer tokenMu.Unlock()
	return resumeToken
}

// InRex reports whether this process is running in a Rex terminal. The Mac
// app identifies itself with TERM_PROGRAM=rex; the Linux atlantis server
// doesn't, so its terminals are told apart by REX_BLOCK, which it sets in
// every terminal it opens (along with REX_SESSION).
func InRex() bool {
	return os.Getenv("TERM_PROGRAM") == "rex" || os.Getenv("REX_BLOCK") != ""
}

// StatusEnv is set to "1" by a front end (the llamington TUI) when the
// terminal it runs in notifies the user itself: Rex, which watches the OSC
// 7501 reports the TUI always sends and notifies on turn end or when the
// agent needs an answer. The agent engine (in-process or a child
// ollama-acp) then skips its desktop notifications rather than sending a
// second one for the same event. Other terminals ignore 7501 rather than
// act on it, so it is not set for them.
const StatusEnv = "LLAMINGTON_PROGRAM_STATUS"

// MarkStatusReported sets StatusEnv for this process and its children.
func MarkStatusReported() { _ = os.Setenv(StatusEnv, "1") }

// StatusReported reports whether a front end is reporting OSC 7501 status.
func StatusReported() bool { return os.Getenv(StatusEnv) == "1" }

// Output wraps the terminal's *os.File so sequences written outside the
// Bubble Tea renderer never land in the middle of a frame. The renderer
// writes each frame with one Write call, and so does WriteSequence, so a
// mutex around Write keeps them whole. Embedding the *os.File keeps Fd, Read
// and Close, which Bubble Tea needs to detect the TTY and its size.
type Output struct {
	*os.File
	mu sync.Mutex
}

// NewOutput wraps f (normally os.Stdout).
func NewOutput(f *os.File) *Output { return &Output{File: f} }

func (o *Output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.File.Write(p)
}

// WriteSequence writes s in one call. A nil Output ignores it.
func (o *Output) WriteSequence(s string) {
	if o == nil || s == "" {
		return
	}
	_, _ = o.Write([]byte(s))
}

// State is an OSC 7501 record state.
type State string

const (
	StateIdle    State = "idle"
	StateWorking State = "working"
	StateDone    State = "done"
	StateBlocked State = "blocked"
	StateError   State = "error"
	StateClear   State = "clear"
)

// Kind says what a blocked program is waiting for.
type Kind string

const (
	KindNone       Kind = ""
	KindPermission Kind = "permission"
	KindQuestion   Kind = "question"
	KindAuth       Kind = "auth"
)

// Status is one OSC 7501 report. Each report replaces its record whole, so
// every field the record should keep is sent every time.
type Status struct {
	State State
	Kind  Kind   // blocked only
	ID    string // "" is the root record
	App   string
	Title string
	Msg   string
	// Progress is 0-100 with working or blocked; -1 (or anything outside
	// 0-100) means indeterminate.
	Progress int
}

// Limits from the spec, in decoded bytes, kept a little under the caps.
const (
	maxMsgBytes   = 2000
	maxTitleBytes = 180
)

// Sequence encodes s as an OSC 7501 report terminated by ST (ESC \).
func (s Status) Sequence() string {
	if s.State == "" {
		return ""
	}
	pairs := []string{"state=" + string(s.State)}
	if s.ID != "" {
		pairs = append(pairs, "id="+s.ID)
	}
	if s.State == StateBlocked && s.Kind != KindNone {
		pairs = append(pairs, "kind="+string(s.Kind))
	}
	if (s.State == StateWorking || s.State == StateBlocked) && s.Progress >= 0 && s.Progress <= 100 {
		pairs = append(pairs, "progress="+strconv.Itoa(s.Progress))
	}
	if s.State != StateClear {
		if s.App != "" {
			pairs = append(pairs, "app="+s.App)
		}
		if t := cleanLine(s.Title, maxTitleBytes); t != "" {
			pairs = append(pairs, "title="+base64.StdEncoding.EncodeToString([]byte(t)))
		}
		if m := cleanLine(s.Msg, maxMsgBytes); m != "" {
			pairs = append(pairs, "msg="+base64.StdEncoding.EncodeToString([]byte(m)))
		}
	}
	return "\x1b]7501;" + strings.Join(pairs, ":") + "\x1b\\"
}

// cleanLine makes text a legal single-line value: control characters
// (including newlines and tabs) become spaces, runs of spaces collapse, and
// the result is cut on a rune boundary to at most max bytes, with an
// ellipsis when it was cut.
func cleanLine(text string, max int) string {
	var b strings.Builder
	space := false
	for _, r := range text {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.IsSpace(r) {
			if !space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if len(out) <= max {
		return out
	}
	const ellipsis = "…"
	cut := max - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(out[cut]) {
		cut--
	}
	return strings.TrimSpace(out[:cut]) + ellipsis
}
