// Package permcheck provides conservative matching of shell commands against an
// allowlist of command prefixes. It is the single source of truth for deciding
// whether a bash command may be auto-approved without prompting the user.
package permcheck

import "strings"

// shellMetaChars are characters that enable command chaining, backgrounding,
// piping, redirection, subshells, or command substitution. A command that
// contains any of them is never eligible for prefix-based auto-approval,
// because an allowed prefix cannot bound what the rest of the command does
// (e.g. allowing "ls" must not auto-approve "ls; rm -rf ~" or "ls | sh").
const shellMetaChars = ";|&<>`()\n\r"

// IsCommandAllowed reports whether command may be auto-approved given the list
// of allowed command prefixes. Matching is deliberately strict:
//
//   - A command containing any shell metacharacter (; | & < > ` ( ) newline)
//     is never auto-approved — the prefix can't constrain a chained/piped/
//     substituted command, so it must be confirmed interactively.
//   - A prefix matches only at a token boundary: prefix "cat" matches "cat" or
//     "cat file.txt" but NOT "catastrophe". This prevents a short allowlist
//     entry from silently covering an unrelated, longer command name.
func IsCommandAllowed(command string, prefixes []string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}
	// Refuse anything that could chain or redirect into another command.
	if strings.ContainsAny(command, shellMetaChars) {
		return false
	}
	for _, prefix := range prefixes {
		prefix = strings.TrimSpace(prefix)
		if prefix == "" {
			continue
		}
		if command == prefix {
			return true
		}
		if rest, ok := strings.CutPrefix(command, prefix); ok {
			// Require whitespace immediately after the prefix so "cat" does
			// not match "catastrophe".
			if rest != "" && (rest[0] == ' ' || rest[0] == '\t') {
				return true
			}
		}
	}
	return false
}
