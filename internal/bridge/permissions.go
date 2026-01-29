// Package bridge connects ACP client capabilities to MCPHost as MCP tools.
package bridge

import (
	"context"
	"fmt"
	"sync"

	"github.com/aprilzxd/ollama-acp/internal/acp"
	"github.com/aprilzxd/ollama-acp/internal/transport"
)

// PermissionManager handles tool permission requests.
type PermissionManager struct {
	handler *transport.Handler

	// Cache for session-level permissions (tool -> allowed)
	cache   map[string]map[string]bool // sessionID -> toolName -> allowed
	cacheMu sync.RWMutex
}

// NewPermissionManager creates a new permission manager.
func NewPermissionManager(handler *transport.Handler) *PermissionManager {
	return &PermissionManager{
		handler: handler,
		cache:   make(map[string]map[string]bool),
	}
}

// Category-based permission rules.
var (
	// Auto-allowed tools (read-only operations)
	autoAllowedTools = map[string]bool{
		"fs_read_text_file":       true,
		"terminal_output":         true,
		"terminal_wait_for_exit":  true,
	}

	// Tools that require permission (write/execute operations)
	requirePermissionTools = map[string]bool{
		"fs_write_text_file": true,
		"bash":               true,
		"terminal_create":    true,
		"terminal_kill":      true,
		"terminal_release":   true,
	}
)

// CheckPermission checks if a tool is allowed, requesting permission if needed.
func (pm *PermissionManager) CheckPermission(ctx context.Context, sessionID string, toolCall acp.ToolCallInfo) (bool, error) {
	toolName := toolCall.Name

	// Auto-allow read-only tools
	if autoAllowedTools[toolName] {
		return true, nil
	}

	// Check if not a permission-required tool (unknown tools are auto-allowed for now)
	if !requirePermissionTools[toolName] {
		return true, nil
	}

	// Check cache
	pm.cacheMu.RLock()
	if sessionCache, ok := pm.cache[sessionID]; ok {
		if allowed, cached := sessionCache[toolName]; cached {
			pm.cacheMu.RUnlock()
			return allowed, nil
		}
	}
	pm.cacheMu.RUnlock()

	// Request permission from client
	return pm.requestPermission(ctx, sessionID, toolCall)
}

// requestPermission asks the client for permission.
func (pm *PermissionManager) requestPermission(ctx context.Context, sessionID string, toolCall acp.ToolCallInfo) (bool, error) {
	req := &acp.RequestPermissionRequest{
		SessionID: sessionID,
		ToolCall:  toolCall,
		Options: []acp.PermissionOption{
			{ID: acp.PermissionAllowOnce, Label: "Allow once", Description: "Allow this operation once"},
			{ID: acp.PermissionAllowAlways, Label: "Allow always", Description: "Allow this operation for the session"},
			{ID: acp.PermissionRejectOnce, Label: "Reject once", Description: "Reject this operation once"},
			{ID: acp.PermissionRejectAlways, Label: "Reject always", Description: "Reject this operation for the session"},
		},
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

	allowed := result.Outcome.OptionID == acp.PermissionAllowOnce ||
		result.Outcome.OptionID == acp.PermissionAllowAlways

	// Cache "always" decisions
	if result.Outcome.OptionID == acp.PermissionAllowAlways ||
		result.Outcome.OptionID == acp.PermissionRejectAlways {
		pm.cacheDecision(sessionID, toolCall.Name, allowed)
	}

	return allowed, nil
}

// cacheDecision stores a permission decision.
func (pm *PermissionManager) cacheDecision(sessionID, toolName string, allowed bool) {
	pm.cacheMu.Lock()
	defer pm.cacheMu.Unlock()

	if pm.cache[sessionID] == nil {
		pm.cache[sessionID] = make(map[string]bool)
	}
	pm.cache[sessionID][toolName] = allowed
}

// ClearSession removes cached permissions for a session.
func (pm *PermissionManager) ClearSession(sessionID string) {
	pm.cacheMu.Lock()
	defer pm.cacheMu.Unlock()
	delete(pm.cache, sessionID)
}
