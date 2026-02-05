// Package bridge connects ACP client capabilities to MCPHost as MCP tools.
package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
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
}

// NewPermissionManager creates a new permission manager.
func NewPermissionManager(handler *transport.Handler) *PermissionManager {
	return &PermissionManager{
		handler: handler,
		rules:   make(map[string][]PermissionRule),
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
			if cmd == r.Pattern {
				return r
			}
		case MatchPath:
			p := extractPath(toolCall.RawInput)
			if p == r.Pattern {
				return r
			}
		case MatchFolder:
			p := extractPath(toolCall.RawInput)
			if p != "" && isUnderFolder(p, r.Pattern) {
				return r
			}
		}
	}
	return nil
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
func buildOptions(toolCall acp.ToolCallInfo) []acp.PermissionOption {
	switch toolCall.Kind {
	case acp.ToolKindExecute:
		cmd := extractCommand(toolCall.RawInput)
		opts := []acp.PermissionOption{
			{ID: acp.PermissionAllowOnce, Label: "Allow once", Description: "Allow this operation once"},
		}
		if cmd != "" {
			opts = append(opts, acp.PermissionOption{
				ID:          acp.PermissionAllowCommand,
				Label:       "Allow this command",
				Description: fmt.Sprintf("Allow %q for the session", cmd),
			})
		}
		opts = append(opts,
			acp.PermissionOption{ID: acp.PermissionAllowAlways, Label: "Allow all bash", Description: "Allow all bash commands for the session"},
			acp.PermissionOption{ID: acp.PermissionRejectOnce, Label: "Reject once", Description: "Reject this operation once"},
			acp.PermissionOption{ID: acp.PermissionRejectAlways, Label: "Reject always", Description: "Reject all bash commands for the session"},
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
// It looks for "file_path" or "path" fields in the JSON object.
func extractPath(rawInput string) string {
	if rawInput == "" {
		return ""
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawInput), &args); err != nil {
		return ""
	}
	// Try file_path first (used by edit, insert, replace_lines, write)
	if raw, ok := args["file_path"]; ok {
		var p string
		if err := json.Unmarshal(raw, &p); err == nil && p != "" {
			return p
		}
	}
	// Fallback to path (used by some tools)
	if raw, ok := args["path"]; ok {
		var p string
		if err := json.Unmarshal(raw, &p); err == nil && p != "" {
			return p
		}
	}
	return ""
}

// requestPermission asks the client for permission.
func (pm *PermissionManager) requestPermission(ctx context.Context, sessionID string, toolCall acp.ToolCallInfo) (bool, error) {
	req := &acp.RequestPermissionRequest{
		SessionID: sessionID,
		ToolCall:  toolCall,
		Options:   buildOptions(toolCall),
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
		if cmd != "" {
			pm.cacheRule(sessionID, PermissionRule{
				Kind:      toolCall.Kind,
				MatchType: MatchCommand,
				Pattern:   cmd,
				Allowed:   true,
			})
		}
	case acp.PermissionAllowPath:
		p := extractPath(toolCall.RawInput)
		if p != "" {
			pm.cacheRule(sessionID, PermissionRule{
				Kind:      toolCall.Kind,
				MatchType: MatchPath,
				Pattern:   p,
				Allowed:   true,
			})
		}
	case acp.PermissionAllowFolder:
		p := extractPath(toolCall.RawInput)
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

// ClearSession removes cached permissions for a session.
func (pm *PermissionManager) ClearSession(sessionID string) {
	pm.rulesMu.Lock()
	defer pm.rulesMu.Unlock()
	delete(pm.rules, sessionID)
}
