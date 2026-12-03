package rexterm

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxResumeBytes is the spec's minimum a terminal must accept for a whole
// OSC 7577 sequence. Staying within it means any terminal can verify it.
const maxResumeBytes = 2048

// ResumeReport is one OSC 7577 program resume report: how the terminal can
// start this program again after it restarts. Exactly one of Argv and Clear
// is used.
type ResumeReport struct {
	PID  int
	Time int64 // seconds since the Unix epoch, from the same clock as the terminal
	// Argv is the command that brings the program back. Argv[0] is a bare
	// command name (looked up on PATH at resume time) or an absolute path.
	Argv []string
	// Cwd is the absolute directory to resume in; "" leaves it out.
	Cwd string
	// Clear removes the record instead of setting it.
	Clear bool
}

// ErrResumeUnreportable means the command can't be expressed as a report:
// an argument holds a control character, argv[0] is a relative path, or the
// report would be too long for every terminal to verify. The caller should
// send a Clear report instead, so an older command isn't resumed in its place.
var ErrResumeUnreportable = errors.New("resume command cannot be reported")

// Sequence encodes r as a complete OSC 7577 sequence, signed with token.
func (r ResumeReport) Sequence(token string) (string, error) {
	if token == "" || r.PID <= 0 || r.Time <= 0 {
		return "", ErrResumeUnreportable
	}
	pairs := []string{
		"pid=" + strconv.Itoa(r.PID),
		"time=" + strconv.FormatInt(r.Time, 10),
	}
	if r.Clear {
		pairs = append(pairs, "clear=1")
	} else {
		if len(r.Argv) == 0 || !validProgram(r.Argv[0]) {
			return "", ErrResumeUnreportable
		}
		enc := make([]string, len(r.Argv))
		for i, a := range r.Argv {
			if !validText(a) {
				return "", ErrResumeUnreportable
			}
			enc[i] = base64.StdEncoding.EncodeToString([]byte(a))
		}
		pairs = append(pairs, "argv="+strings.Join(enc, ","))
		if r.Cwd != "" {
			if !filepath.IsAbs(r.Cwd) || !validText(r.Cwd) {
				return "", ErrResumeUnreportable
			}
			pairs = append(pairs, "cwd="+base64.StdEncoding.EncodeToString([]byte(r.Cwd)))
		}
	}
	body := strings.Join(pairs, ":")
	sum := sha256.Sum256([]byte(body + ":" + token))
	seq := "\x1b]7577;" + body + ":mac=" + hex.EncodeToString(sum[:]) + "\x1b\\"
	if len(seq) > maxResumeBytes {
		return "", ErrResumeUnreportable
	}
	return seq, nil
}

// validProgram reports whether p is a legal argv[0]: an absolute path, or a
// bare command name that doesn't start with "-". Relative paths aren't
// allowed.
func validProgram(p string) bool {
	if p == "" || !validText(p) {
		return false
	}
	if filepath.IsAbs(p) {
		return true
	}
	return !strings.HasPrefix(p, "-") && !strings.ContainsRune(p, filepath.Separator)
}

// validText reports whether s is valid UTF-8 with no control characters.
func validText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
