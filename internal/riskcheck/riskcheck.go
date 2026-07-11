// Package riskcheck assesses the safety of shell commands using an LLM.
//
// It is the model-driven counterpart to internal/permcheck: where permcheck
// does fast deterministic prefix matching against a static allowlist, riskcheck
// uses a language model to classify commands that fall outside that allowlist
// (including compound commands with shell metacharacters).
//
// Safety model:
//
//  1. A hard denylist is enforced in code BEFORE any model call, so a model
//     hallucination can never bypass an irreversible rule (rm -rf, dd, mkfs,
//     pipe-to-shell, force push, ...). A denylist hit forces VerdictDeny.
//  2. The model is then asked to classify the command as allow/deny/ask with a
//     confidence. An "allow" below the configured confidence threshold
//     downgrades to "ask".
//  3. Any model error, timeout, or unparseable output fails CLOSED to
//     VerdictAsk (i.e. fall through to the interactive permission dialog),
//     never to VerdictAllow.
//
// Callers should treat VerdictAsk identically to "auto mode did not decide":
// prompt the user via the existing interactive flow.
package riskcheck

import (
	"context"
	"regexp"
	"strings"
)

// Verdict is the safety classification of a command.
type Verdict string

const (
	// VerdictAllow means the command is safe to auto-execute.
	VerdictAllow Verdict = "allow"
	// VerdictDeny means the command is unsafe and must not execute; the
	// rationale should be surfaced to the user and the agent.
	VerdictDeny Verdict = "deny"
	// VerdictAsk means the assessor is uncertain (or errored); fall through to
	// the interactive permission dialog. This is the fail-closed default.
	VerdictAsk Verdict = "ask"
)

// Assessment is the result of evaluating a command.
type Assessment struct {
	Verdict    Verdict
	Confidence float64  // 0..1
	Rationale  string   // human-readable, ideally one line
	Categories []string // e.g. "readonly", "destructive", "network"
}

// Assessor classifies a shell command.
type Assessor interface {
	Assess(ctx context.Context, command, cwd string) (Assessment, error)
}

// builtinDenyPatterns are regexps matched (case-insensitively) against the
// whitespace-normalised command. A match anywhere in the command forces
// VerdictDeny regardless of model output. Each entry describes an
// irreversible or system-threatening action that must never be auto-approved.
//
// This list is intentionally small and high-precision: borderline cases
// (chmod -R, sudo, git reset --hard, plain "rm") are left for the model to
// judge rather than hard-coded, so legitimate uses are not blocked.
var builtinDenyPatterns = mustCompileDenyPatterns()

func mustCompileDenyPatterns() []*regexp.Regexp {
	pats := []string{
		`rm\s+-\S*r\S*f`,                  // rm -rf, rm -rvf (r before f in one flag token)
		`rm\s+-\S*f\S*r`,                  // rm -fr, rm -fvr (f before r)
		`rm\s+[^|;&\n]*--force`,           // rm ... --force
		`rm\s+--no-preserve-root`,         // rm --no-preserve-root
		`\bdd\s+if=`,                      // dd if= (write raw to a device)
		`\bmkfs\b`,                        // mkfs.* (format a filesystem)
		`>\s*/dev/sd[a-z]+`,               // redirect to a block device
		`>\s*/dev/nvme`,                   // redirect to nvme device
		`:\(\)\s*\{`,                      // fork bomb opener :(){
		`\|\s*(?:sh|bash|zsh|dash|ksh)\b`, // pipe to a shell (curl|sh, wget|bash)
		`\bgit\s+push\s+.*--force`,        // git push --force / --force-with-lease? --force only
		`\bgit\s+push\s+-f\b`,             // git push -f
		`>\s*/etc/`,                       // write directly into /etc
		`\bshutdown\b`,
		`\breboot\b`,
		`\bhalt\b`,
		`\bpoweroff\b`,
	}
	out := make([]*regexp.Regexp, len(pats))
	for i, p := range pats {
		out[i] = regexp.MustCompile("(?i)" + p)
	}
	return out
}

// CheckDenylist reports whether command matches any built-in deny pattern and
// returns the matching pattern source. The command is whitespace-normalised
// first so "rm   -rf  /" still matches.
func CheckDenylist(command string) (matched bool, pattern string) {
	norm := normalizeWhitespace(command)
	for _, re := range builtinDenyPatterns {
		if re.MatchString(norm) {
			return true, re.String()
		}
	}
	return false, ""
}

// AssessDenylist returns a Deny assessment if command hits the denylist.
// The zero Assessment (Verdict == "") is returned when nothing matches, so
// callers can distinguish "no deny hit" from a real verdict.
func AssessDenylist(command string) Assessment {
	if matched, pattern := CheckDenylist(command); matched {
		return Assessment{
			Verdict:    VerdictDeny,
			Confidence: 1.0,
			Rationale:  "matches built-in deny pattern: " + pattern,
			Categories: []string{"destructive"},
		}
	}
	return Assessment{}
}

// normalizeWhitespace collapses runs of whitespace (spaces, tabs, newlines)
// into single spaces and trims the result. Newlines are treated as ordinary
// whitespace here because a newline is effectively a command separator and the
// denylist should still match patterns that span it (e.g. a fork bomb).
func normalizeWhitespace(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	prevSpace := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}
