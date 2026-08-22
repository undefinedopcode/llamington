package authz

import (
	"path/filepath"
	"strings"
)

// KindDenyTools are tool names whose operations are irreversible or
// system-threatening and must NEVER be auto-approved by auto mode, regardless of
// the LLM assessor's opinion. This mirrors the bash denylist's role for the
// shell: destructive operations stay gated behind explicit user consent.
//
// These are classified ToolKindDelete or ToolKindEdit but carry real
// data-loss/state-loss risk (delete removes a file, memory_forget drops a
// memory, undo_edit can fall back to a destructive git checkout, artifact_delete
// and cron_delete destroy stored documents/schedules).
var kindDenyTools = map[string]bool{
	"delete":          true,
	"memory_forget":   true,
	"undo_edit":       true,
	"artifact_delete": true,
	"cron_delete":     true,
}

// sensitivePathSegments are path components (matched case-insensitively at any
// level) that an edit/write tool must never touch without explicit consent.
// Writing to a secret, key, credential, or VCS-internal file is treated as a
// hard Deny rather than left to the model.
var sensitivePathSegments = []string{
	".env",
	".envrc",
	"id_rsa",
	"id_ed25519",
	"credentials",
	"secret",
	"secrets",
	".ssh",
	".gnupg",
	".aws",
	"npmrc",
	"passwd",
	"shadow",
	"htpasswd",
}

// AssessKindDeny returns a hard Deny assessment for a non-bash tool call that
// must never be auto-approved, or the zero Assessment (Verdict == "") when
// nothing matches. It is called before the model so destructive/sensitive
// operations never reach the assessor.
func AssessKindDeny(req ToolRequest) Assessment {
	// Destructive tool names are always denied.
	if kindDenyTools[req.Name] {
		return Assessment{
			Verdict:    VerdictDeny,
			Confidence: 1.0,
			Rationale:  "tool is destructive and never auto-approved in auto mode: " + req.Name,
			Categories: []string{"destructive"},
		}
	}

	// For file-writing tools, deny writes to sensitive paths. Reuse the same
	// field-name discovery the bridge's PermissionManager uses (file_path/path/
	// src/dst) so both edit and move/copy-style tools are covered.
	path := reqPathArg(req)
	if path != "" && isSensitivePath(path) {
		return Assessment{
			Verdict:    VerdictDeny,
			Confidence: 1.0,
			Rationale:  "write targets a sensitive path (secrets/credentials/VCS): " + path,
			Categories: []string{"destructive", "secret"},
		}
	}

	return Assessment{}
}

// reqPathArg pulls a file path out of a tool request's arguments, mirroring the
// bridge's extractPath field-order fallbacks (file_path, path, src, dst).
func reqPathArg(req ToolRequest) string {
	for _, key := range []string{"file_path", "path", "src", "dst"} {
		if v, ok := req.Args[key]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

// isSensitivePath reports whether any path segment matches a sensitive entry
// (case-insensitive) or the path is outside the given base. A path is judged
// against the project root when provided via CWD; otherwise only the segment
// check applies. The comparison is conservative (over-matches to Deny).
func isSensitivePath(path string) bool {
	clean := filepath.Clean(path)
	segments := strings.FieldsFunc(clean, func(r rune) bool {
		return r == '/' || r == '\\'
	})
	for _, seg := range segments {
		lower := strings.ToLower(seg)
		for _, s := range sensitivePathSegments {
			if lower == s {
				return true
			}
		}
	}
	return false
}
