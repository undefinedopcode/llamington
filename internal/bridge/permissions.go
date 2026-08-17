// Package bridge connects ACP client capabilities to MCPHost as MCP tools.
package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
)

// MatchType describes how a permission rule matches tool calls.
type MatchType string

const (
	MatchBlanket MatchType = "blanket" // all calls of this ToolKind
	MatchCommand MatchType = "command" // exact bash command match
	MatchPath    MatchType = "path"    // exact file path match
	MatchFolder  MatchType = "folder"  // folder prefix match
)

// PermissionRule is a cached permission decision with optional pattern matching.
type PermissionRule struct {
	Kind      acp.ToolKind // keyed by kind so edit rule covers edit/insert/replace_lines/write
	MatchType MatchType
	Pattern   string // command string, file path, or folder path
	Allowed   bool
}

// PermissionManager handles tool permission requests.
type PermissionManager struct {
	handler *transport.Handler

	// Rules-based cache: sessionID -> []PermissionRule
	// Rules are checked in order; first match wins.
	rules   map[string][]PermissionRule
	rulesMu sync.RWMutex

	// Session working directories: sessionID -> cwd
	// Used to normalize commands that prefix with "cd {cwd} && "
	sessionCWD   map[string]string
	sessionCWDMu sync.RWMutex

	// nonInteractive sessions (subagent depth > 0) never have an interactive
	// client to answer a permission dialog — the mcpserver pump auto-grants.
	// We skip the desktop notification for these sessions so the user isn't
	// spammed with toast popups for every tool call in a workflow step session.
	nonInteractive   map[string]bool
	nonInteractiveMu sync.RWMutex

	// onRequestPermission, if set, is invoked immediately before the blocking
	// client permission request. The Bridge wires it to fire a desktop
	// notification so a user who has switched away knows to come back. It is
	// only reached when no cached rule resolves the call, i.e. when the user
	// genuinely needs to act.
	onRequestPermission func(title string)
}

// NewPermissionManager creates a new permission manager.
func NewPermissionManager(handler *transport.Handler) *PermissionManager {
	return &PermissionManager{
		handler:        handler,
		rules:          make(map[string][]PermissionRule),
		sessionCWD:     make(map[string]string),
		nonInteractive: make(map[string]bool),
	}
}

// CheckPermission checks if a tool is allowed, requesting permission if needed.
func (pm *PermissionManager) CheckPermission(ctx context.Context, sessionID string, toolCall acp.ToolCallInfo) (bool, error) {
	// Auto-allow read-only tools based on kind
	if toolCall.Kind == acp.ToolKindRead || toolCall.Kind == acp.ToolKindSearch {
		return true, nil
	}

	// Check rules cache
	pm.rulesMu.RLock()
	rule := pm.findMatchingRule(sessionID, toolCall)
	pm.rulesMu.RUnlock()

	if rule != nil {
		return rule.Allowed, nil
	}

	// Request permission from client
	return pm.requestPermission(ctx, sessionID, toolCall)
}

// findMatchingRule walks rules in order and returns the first matching rule, or nil.
// Caller must hold rulesMu (at least RLock).
func (pm *PermissionManager) findMatchingRule(sessionID string, toolCall acp.ToolCallInfo) *PermissionRule {
	rules, ok := pm.rules[sessionID]
	if !ok {
		return nil
	}

	// Get session CWD for command normalization
	pm.sessionCWDMu.RLock()
	cwd := pm.sessionCWD[sessionID]
	pm.sessionCWDMu.RUnlock()

	for i := range rules {
		r := &rules[i]
		if r.Kind != toolCall.Kind {
			continue
		}

		switch r.MatchType {
		case MatchBlanket:
			return r
		case MatchCommand:
			cmd := extractCommand(toolCall.RawInput)
			normalized := normalizeCommand(cmd, cwd)
			if normalized == r.Pattern {
				return r
			}
		case MatchPath:
			p := normalizePath(extractPath(toolCall.RawInput), cwd)
			if p != "" && p == r.Pattern {
				return r
			}
		case MatchFolder:
			p := normalizePath(extractPath(toolCall.RawInput), cwd)
			if p != "" && isUnderFolder(p, r.Pattern) {
				return r
			}
		}
	}
	return nil
}

// normalizePath resolves p to a cleaned absolute path, using cwd as the base
// for relative paths. Models pass file paths inconsistently (sometimes relative
// to the project root, sometimes absolute); normalizing both the stored rule
// pattern and the candidate path ensures an "allow this file/folder" decision
// keeps matching regardless of which form a later call uses.
func normalizePath(p, cwd string) string {
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) && cwd != "" {
		p = filepath.Join(cwd, p)
	}
	return filepath.Clean(p)
}

// isUnderFolder checks if filePath is under folderPath.
func isUnderFolder(filePath, folderPath string) bool {
	// Clean both paths for consistent comparison
	cleanFile := filepath.Clean(filePath)
	cleanFolder := filepath.Clean(folderPath)

	// Use filepath.Rel to check if the file is under the folder
	rel, err := filepath.Rel(cleanFolder, cleanFile)
	if err != nil {
		return false
	}
	// If rel starts with ".." the file is not under the folder
	return len(rel) > 0 && rel[0] != '.'
}

// buildOptions generates context-aware permission options based on the tool kind and arguments.
// The cwd is used to normalize commands that may have a "cd {cwd} && " prefix.
func buildOptions(toolCall acp.ToolCallInfo, cwd string) []acp.PermissionOption {
	switch toolCall.Kind {
	case acp.ToolKindExecute:
		cmd := extractCommand(toolCall.RawInput)
		normalized := normalizeCommand(cmd, cwd)

		// Use tool-specific labels: "bash" for bash, generic for others
		toolLabel := toolCall.Name
		if toolLabel == "" {
			toolLabel = "execute"
		}
		alwaysLabel := fmt.Sprintf("Allow all %s", toolLabel)
		alwaysDesc := fmt.Sprintf("Allow all %s operations for the session", toolLabel)
		rejectDesc := fmt.Sprintf("Reject all %s operations for the session", toolLabel)

		opts := []acp.PermissionOption{
			{ID: acp.PermissionAllowOnce, Label: "Allow once", Description: "Allow this operation once"},
		}
		if normalized != "" {
			opts = append(opts, acp.PermissionOption{
				ID:          acp.PermissionAllowCommand,
				Label:       "Allow this command",
				Description: fmt.Sprintf("Allow %q for the session", normalized),
			})
		}
		opts = append(opts,
			acp.PermissionOption{ID: acp.PermissionAllowAlways, Label: alwaysLabel, Description: alwaysDesc},
			acp.PermissionOption{ID: acp.PermissionRejectOnce, Label: "Reject once", Description: "Reject this operation once"},
			acp.PermissionOption{ID: acp.PermissionRejectAlways, Label: "Reject always", Description: rejectDesc},
		)
		return opts

	case acp.ToolKindEdit:
		p := extractPath(toolCall.RawInput)
		opts := []acp.PermissionOption{
			{ID: acp.PermissionAllowOnce, Label: "Allow once", Description: "Allow this operation once"},
		}
		if p != "" {
			dir := filepath.Dir(p)
			opts = append(opts,
				acp.PermissionOption{
					ID:          acp.PermissionAllowPath,
					Label:       "Allow this file",
					Description: fmt.Sprintf("Allow edits to %s for the session", filepath.Base(p)),
				},
				acp.PermissionOption{
					ID:          acp.PermissionAllowFolder,
					Label:       "Allow this folder",
					Description: fmt.Sprintf("Allow edits in %s/ for the session", dir),
				},
			)
		}
		opts = append(opts,
			acp.PermissionOption{ID: acp.PermissionAllowAlways, Label: "Allow all edits", Description: "Allow all edit operations for the session"},
			acp.PermissionOption{ID: acp.PermissionRejectOnce, Label: "Reject once", Description: "Reject this operation once"},
			acp.PermissionOption{ID: acp.PermissionRejectAlways, Label: "Reject always", Description: "Reject all edit operations for the session"},
		)
		return opts

	default:
		// fetch, delete, other - unchanged behavior
		return []acp.PermissionOption{
			{ID: acp.PermissionAllowOnce, Label: "Allow once", Description: "Allow this operation once"},
			{ID: acp.PermissionAllowAlways, Label: "Allow always", Description: "Allow this operation for the session"},
			{ID: acp.PermissionRejectOnce, Label: "Reject once", Description: "Reject this operation once"},
			{ID: acp.PermissionRejectAlways, Label: "Reject always", Description: "Reject this operation for the session"},
		}
	}
}

// extractCommand extracts the command string from a tool call's RawInput JSON.
// It looks for a "command" field in the JSON object.
func extractCommand(rawInput string) string {
	if rawInput == "" {
		return ""
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawInput), &args); err != nil {
		return ""
	}
	cmdRaw, ok := args["command"]
	if !ok {
		return ""
	}
	var cmd string
	if err := json.Unmarshal(cmdRaw, &cmd); err != nil {
		return ""
	}
	return cmd
}

// extractPath extracts the file path from a tool call's RawInput JSON.
// It looks for "file_path", "path", "src", or "dst" fields in the JSON object.
// The src/dst fallbacks let per-file permission rules match the move/copy tools,
// which name their operand src/dst rather than file_path/path — without them an
// "allow this file/folder" decision could never apply to a move or copy call.
func extractPath(rawInput string) string {
	if rawInput == "" {
		return ""
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawInput), &args); err != nil {
		return ""
	}
	// Try keys in priority order. file_path/path are the common file-tool names;
	// src (the source operand) then dst cover move/copy. src is preferred over dst
	// because it names the file actually being read/removed by the operation.
	for _, key := range []string{"file_path", "path", "src", "dst"} {
		if raw, ok := args[key]; ok {
			var p string
			if err := json.Unmarshal(raw, &p); err == nil && p != "" {
				return p
			}
		}
	}
	return ""
}

// normalizeCommand strips a redundant "cd {cwd} && " prefix from a command.
// Models sometimes prefix commands with "cd {projectRoot} && {command}", but if
// the cd is to the project root (cwd), this is equivalent to just "{command}".
func normalizeCommand(cmd, cwd string) string {
	if cmd == "" || cwd == "" {
		return cmd
	}

	// Clean the cwd to ensure consistent comparison
	cleanCWD := filepath.Clean(cwd)

	// Try unquoted form: "cd /path && rest"
	prefix := "cd " + cleanCWD + " && "
	if rest, ok := strings.CutPrefix(cmd, prefix); ok {
		return rest
	}

	// Try single-quoted form: "cd '/path' && rest" (for paths with spaces)
	prefix = "cd '" + cleanCWD + "' && "
	if rest, ok := strings.CutPrefix(cmd, prefix); ok {
		return rest
	}

	// Try double-quoted form: "cd \"/path\" && rest" (for paths with spaces)
	prefix = "cd \"" + cleanCWD + "\" && "
	if rest, ok := strings.CutPrefix(cmd, prefix); ok {
		return rest
	}

	// Try with trailing slash variants
	if strings.HasSuffix(cleanCWD, "/") {
		// Already has trailing slash, try without
		cwdNoSlash := strings.TrimSuffix(cleanCWD, "/")
		prefix = "cd " + cwdNoSlash + " && "
		if rest, ok := strings.CutPrefix(cmd, prefix); ok {
			return rest
		}
		prefix = "cd '" + cwdNoSlash + "' && "
		if rest, ok := strings.CutPrefix(cmd, prefix); ok {
			return rest
		}
		prefix = "cd \"" + cwdNoSlash + "\" && "
		if rest, ok := strings.CutPrefix(cmd, prefix); ok {
			return rest
		}
	} else {
		// No trailing slash, try with one
		cwdWithSlash := cleanCWD + "/"
		prefix = "cd " + cwdWithSlash + " && "
		if rest, ok := strings.CutPrefix(cmd, prefix); ok {
			return rest
		}
		prefix = "cd '" + cwdWithSlash + "' && "
		if rest, ok := strings.CutPrefix(cmd, prefix); ok {
			return rest
		}
		prefix = "cd \"" + cwdWithSlash + "\" && "
		if rest, ok := strings.CutPrefix(cmd, prefix); ok {
			return rest
		}
	}

	// No matching cd prefix found
	return cmd
}

// requestPermission asks the client for permission.
func (pm *PermissionManager) requestPermission(ctx context.Context, sessionID string, toolCall acp.ToolCallInfo) (bool, error) {
	// Get session CWD for command normalization
	pm.sessionCWDMu.RLock()
	cwd := pm.sessionCWD[sessionID]
	pm.sessionCWDMu.RUnlock()

	// Notify the user (if wired) that an interactive decision is pending. The
	// agent blocks on the Call below until the user responds, so this is the
	// moment a desktop toast is most useful. Skip it for non-interactive
	// sessions (subagent depth > 0) — those auto-grant via the mcpserver pump
	// and have no user to act on the toast, which would just spam the desktop.
	if pm.onRequestPermission != nil && !pm.isNonInteractive(sessionID) {
		title := toolCall.Title
		if title == "" {
			title = toolCall.Name
		}
		pm.onRequestPermission(title)
	}

	req := &acp.RequestPermissionRequest{
		SessionID: sessionID,
		ToolCall:  toolCall,
		Options:   buildOptions(toolCall, cwd),
	}

	resp, err := pm.handler.Call(ctx, acp.MethodSessionRequestPermission, req)
	if err != nil {
		return false, fmt.Errorf("request permission: %w", err)
	}

	if resp.Error != nil {
		return false, fmt.Errorf("permission request error: %s", resp.Error.Message)
	}

	var result acp.RequestPermissionResponse
	if err := resp.UnmarshalResult(&result); err != nil {
		return false, fmt.Errorf("unmarshal permission response: %w", err)
	}

	if result.Outcome.Type == "cancelled" {
		return false, nil
	}

	optionID := result.Outcome.OptionID

	// Determine allowed/denied
	allowed := optionID == acp.PermissionAllowOnce ||
		optionID == acp.PermissionAllowAlways ||
		optionID == acp.PermissionAllowCommand ||
		optionID == acp.PermissionAllowPath ||
		optionID == acp.PermissionAllowFolder

	// Cache rules for session-level decisions (not "once" decisions)
	switch optionID {
	case acp.PermissionAllowAlways:
		pm.cacheRule(sessionID, PermissionRule{
			Kind:      toolCall.Kind,
			MatchType: MatchBlanket,
			Allowed:   true,
		})
	case acp.PermissionRejectAlways:
		pm.cacheRule(sessionID, PermissionRule{
			Kind:      toolCall.Kind,
			MatchType: MatchBlanket,
			Allowed:   false,
		})
	case acp.PermissionAllowCommand:
		cmd := extractCommand(toolCall.RawInput)
		normalized := normalizeCommand(cmd, cwd)
		if normalized != "" {
			pm.cacheRule(sessionID, PermissionRule{
				Kind:      toolCall.Kind,
				MatchType: MatchCommand,
				Pattern:   normalized,
				Allowed:   true,
			})
		}
	case acp.PermissionAllowPath:
		p := normalizePath(extractPath(toolCall.RawInput), cwd)
		if p != "" {
			pm.cacheRule(sessionID, PermissionRule{
				Kind:      toolCall.Kind,
				MatchType: MatchPath,
				Pattern:   p,
				Allowed:   true,
			})
		}
	case acp.PermissionAllowFolder:
		p := normalizePath(extractPath(toolCall.RawInput), cwd)
		if p != "" {
			pm.cacheRule(sessionID, PermissionRule{
				Kind:      toolCall.Kind,
				MatchType: MatchFolder,
				Pattern:   filepath.Dir(p),
				Allowed:   true,
			})
		}
	}

	return allowed, nil
}

// cacheRule appends a permission rule for a session.
func (pm *PermissionManager) cacheRule(sessionID string, rule PermissionRule) {
	pm.rulesMu.Lock()
	defer pm.rulesMu.Unlock()
	pm.rules[sessionID] = append(pm.rules[sessionID], rule)
}

// SetSessionCWD sets the working directory for a session.
// This is used to normalize commands that prefix with "cd {cwd} && ".
func (pm *PermissionManager) SetSessionCWD(sessionID, cwd string) {
	pm.sessionCWDMu.Lock()
	defer pm.sessionCWDMu.Unlock()
	pm.sessionCWD[sessionID] = cwd
}

// SetSessionNonInteractive marks a session as non-interactive (subagent depth >
// 0). Non-interactive sessions have no user to answer a permission dialog — the
// mcpserver pump auto-grants — so the desktop notification is skipped to avoid
// spamming the user with toast popups for every tool call in a workflow step.
func (pm *PermissionManager) SetSessionNonInteractive(sessionID string) {
	pm.nonInteractiveMu.Lock()
	defer pm.nonInteractiveMu.Unlock()
	pm.nonInteractive[sessionID] = true
}

// isNonInteractive reports whether the session was marked non-interactive.
func (pm *PermissionManager) isNonInteractive(sessionID string) bool {
	pm.nonInteractiveMu.RLock()
	defer pm.nonInteractiveMu.RUnlock()
	return pm.nonInteractive[sessionID]
}

// getSessionCWD returns the working directory for a session.
// Caller must hold sessionCWDMu (at least RLock).
func (pm *PermissionManager) getSessionCWD(sessionID string) string {
	return pm.sessionCWD[sessionID]
}

// SessionCWD returns the working directory recorded for a session, or "" if
// none is set. Safe for concurrent use; used by the subagent tool to default
// the child's CWD to the parent's.
func (pm *PermissionManager) SessionCWD(sessionID string) string {
	pm.sessionCWDMu.RLock()
	defer pm.sessionCWDMu.RUnlock()
	return pm.sessionCWD[sessionID]
}

// FindMatchingRejectRule returns the first cached rule that matches the tool
// call AND denies it, or nil if none. It's a read-only probe used to attach a
// reason to non-interactive denials (so the agent gets told *why* a saved rule
// blocked it, not just that it was denied).
func (pm *PermissionManager) FindMatchingRejectRule(sessionID string, toolCall acp.ToolCallInfo) *PermissionRule {
	pm.rulesMu.RLock()
	defer pm.rulesMu.RUnlock()
	r := pm.findMatchingRule(sessionID, toolCall)
	if r == nil || r.Allowed {
		return nil
	}
	return r
}

// ListRules returns a copy of the cached permission rules for a session.
func (pm *PermissionManager) ListRules(sessionID string) []PermissionRule {
	pm.rulesMu.RLock()
	defer pm.rulesMu.RUnlock()
	rules := pm.rules[sessionID]
	out := make([]PermissionRule, len(rules))
	copy(out, rules)
	return out
}

// ClearRules removes cached permission rules for a session and returns how many
// were removed. Unlike ClearSession it preserves the session's CWD, so the
// session keeps working — the user just goes back to being prompted.
func (pm *PermissionManager) ClearRules(sessionID string) int {
	pm.rulesMu.Lock()
	defer pm.rulesMu.Unlock()
	n := len(pm.rules[sessionID])
	delete(pm.rules, sessionID)
	return n
}

// ClearSession removes cached permissions for a session.
func (pm *PermissionManager) ClearSession(sessionID string) {
	pm.rulesMu.Lock()
	defer pm.rulesMu.Unlock()
	delete(pm.rules, sessionID)

	pm.sessionCWDMu.Lock()
	defer pm.sessionCWDMu.Unlock()
	delete(pm.sessionCWD, sessionID)
}
