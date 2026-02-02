package bridge

import (
	"context"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

func TestCheckPermissionAutoAllowsReadTools(t *testing.T) {
	pm := &PermissionManager{
		cache: make(map[string]map[string]bool),
	}

	ctx := context.Background()
	sessionID := "test-session"

	// Read tools should be auto-allowed
	toolCall := acp.ToolCallInfo{
		Name: "acp-tools__read",
		Kind: acp.ToolKindRead,
	}

	allowed, err := pm.CheckPermission(ctx, sessionID, toolCall)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !allowed {
		t.Error("expected read tool to be auto-allowed")
	}
}

func TestCheckPermissionAutoAllowsSearchTools(t *testing.T) {
	pm := &PermissionManager{
		cache: make(map[string]map[string]bool),
	}

	ctx := context.Background()
	sessionID := "test-session"

	// Search tools should be auto-allowed
	toolCall := acp.ToolCallInfo{
		Name: "acp-tools__grep",
		Kind: acp.ToolKindSearch,
	}

	allowed, err := pm.CheckPermission(ctx, sessionID, toolCall)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !allowed {
		t.Error("expected search tool to be auto-allowed")
	}
}

func TestCacheDecisionAndRetrieval(t *testing.T) {
	pm := &PermissionManager{
		cache: make(map[string]map[string]bool),
	}

	sessionID := "test-session"
	toolName := "acp-tools__bash"

	// Cache an "allowed" decision
	pm.cacheDecision(sessionID, toolName, true)

	// Verify it's cached
	pm.cacheMu.RLock()
	sessionCache, ok := pm.cache[sessionID]
	pm.cacheMu.RUnlock()

	if !ok {
		t.Fatal("expected session cache to exist")
	}

	allowed, cached := sessionCache[toolName]
	if !cached {
		t.Fatal("expected tool decision to be cached")
	}
	if !allowed {
		t.Error("expected cached decision to be 'allowed'")
	}
}

func TestCacheDecisionReject(t *testing.T) {
	pm := &PermissionManager{
		cache: make(map[string]map[string]bool),
	}

	sessionID := "test-session"
	toolName := "dangerous-tool"

	// Cache a "rejected" decision
	pm.cacheDecision(sessionID, toolName, false)

	pm.cacheMu.RLock()
	allowed := pm.cache[sessionID][toolName]
	pm.cacheMu.RUnlock()

	if allowed {
		t.Error("expected cached decision to be 'rejected'")
	}
}

func TestClearSession(t *testing.T) {
	pm := &PermissionManager{
		cache: make(map[string]map[string]bool),
	}

	sessionID := "test-session"

	// Add some cached decisions
	pm.cacheDecision(sessionID, "tool1", true)
	pm.cacheDecision(sessionID, "tool2", false)

	// Clear the session
	pm.ClearSession(sessionID)

	// Verify cache is cleared
	pm.cacheMu.RLock()
	_, exists := pm.cache[sessionID]
	pm.cacheMu.RUnlock()

	if exists {
		t.Error("expected session cache to be cleared")
	}
}

func TestClearSessionDoesNotAffectOtherSessions(t *testing.T) {
	pm := &PermissionManager{
		cache: make(map[string]map[string]bool),
	}

	session1 := "session-1"
	session2 := "session-2"

	// Add decisions for both sessions
	pm.cacheDecision(session1, "tool1", true)
	pm.cacheDecision(session2, "tool2", true)

	// Clear only session 1
	pm.ClearSession(session1)

	// Session 2 should still have its cache
	pm.cacheMu.RLock()
	_, session1Exists := pm.cache[session1]
	_, session2Exists := pm.cache[session2]
	pm.cacheMu.RUnlock()

	if session1Exists {
		t.Error("expected session 1 cache to be cleared")
	}
	if !session2Exists {
		t.Error("expected session 2 cache to still exist")
	}
}

func TestCheckPermissionUsesCachedDecision(t *testing.T) {
	pm := &PermissionManager{
		cache: make(map[string]map[string]bool),
	}

	ctx := context.Background()
	sessionID := "test-session"
	toolName := "acp-tools__write"

	// Pre-cache a decision for an "edit" tool (would normally require permission)
	pm.cacheDecision(sessionID, toolName, true)

	toolCall := acp.ToolCallInfo{
		Name: toolName,
		Kind: acp.ToolKindEdit, // Edit tools normally require permission
	}

	// Should use cached decision instead of requesting permission
	// (If it tried to request permission, it would fail since handler is nil)
	allowed, err := pm.CheckPermission(ctx, sessionID, toolCall)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !allowed {
		t.Error("expected cached 'allowed' decision to be used")
	}
}

func TestCheckPermissionCachedRejection(t *testing.T) {
	pm := &PermissionManager{
		cache: make(map[string]map[string]bool),
	}

	ctx := context.Background()
	sessionID := "test-session"
	toolName := "acp-tools__bash"

	// Pre-cache a rejection
	pm.cacheDecision(sessionID, toolName, false)

	toolCall := acp.ToolCallInfo{
		Name: toolName,
		Kind: acp.ToolKindExecute,
	}

	allowed, err := pm.CheckPermission(ctx, sessionID, toolCall)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if allowed {
		t.Error("expected cached 'rejected' decision to be used")
	}
}

func TestMultipleToolsPerSession(t *testing.T) {
	pm := &PermissionManager{
		cache: make(map[string]map[string]bool),
	}

	sessionID := "test-session"

	// Cache different decisions for different tools
	pm.cacheDecision(sessionID, "tool-allowed", true)
	pm.cacheDecision(sessionID, "tool-rejected", false)

	pm.cacheMu.RLock()
	cache := pm.cache[sessionID]
	pm.cacheMu.RUnlock()

	if !cache["tool-allowed"] {
		t.Error("expected tool-allowed to be true")
	}
	if cache["tool-rejected"] {
		t.Error("expected tool-rejected to be false")
	}
}
