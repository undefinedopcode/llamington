package bridge

import (
	"context"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

func TestCheckPermissionAutoAllowsReadTools(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	ctx := context.Background()
	sessionID := "test-session"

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
		rules: make(map[string][]PermissionRule),
	}

	ctx := context.Background()
	sessionID := "test-session"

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

func TestCacheRuleAndRetrieval(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	sessionID := "test-session"

	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchBlanket,
		Allowed:   true,
	})

	pm.rulesMu.RLock()
	rules, ok := pm.rules[sessionID]
	pm.rulesMu.RUnlock()

	if !ok {
		t.Fatal("expected session rules to exist")
	}
	if len(rules) != 1 {
		t.Fatalf("expected 1 rule, got %d", len(rules))
	}
	if !rules[0].Allowed {
		t.Error("expected rule to be allowed")
	}
}

func TestCacheRuleReject(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	sessionID := "test-session"

	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchBlanket,
		Allowed:   false,
	})

	pm.rulesMu.RLock()
	rules := pm.rules[sessionID]
	pm.rulesMu.RUnlock()

	if rules[0].Allowed {
		t.Error("expected rule to be rejected")
	}
}

func TestClearSession(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	sessionID := "test-session"

	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchBlanket,
		Allowed:   true,
	})
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindEdit,
		MatchType: MatchBlanket,
		Allowed:   false,
	})

	pm.ClearSession(sessionID)

	pm.rulesMu.RLock()
	_, exists := pm.rules[sessionID]
	pm.rulesMu.RUnlock()

	if exists {
		t.Error("expected session rules to be cleared")
	}
}

func TestClearSessionDoesNotAffectOtherSessions(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	session1 := "session-1"
	session2 := "session-2"

	pm.cacheRule(session1, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchBlanket,
		Allowed:   true,
	})
	pm.cacheRule(session2, PermissionRule{
		Kind:      acp.ToolKindEdit,
		MatchType: MatchBlanket,
		Allowed:   true,
	})

	pm.ClearSession(session1)

	pm.rulesMu.RLock()
	_, session1Exists := pm.rules[session1]
	_, session2Exists := pm.rules[session2]
	pm.rulesMu.RUnlock()

	if session1Exists {
		t.Error("expected session 1 rules to be cleared")
	}
	if !session2Exists {
		t.Error("expected session 2 rules to still exist")
	}
}

func TestCheckPermissionUsesBlanketRule(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	ctx := context.Background()
	sessionID := "test-session"

	// Pre-cache a blanket allow for edit kind
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindEdit,
		MatchType: MatchBlanket,
		Allowed:   true,
	})

	toolCall := acp.ToolCallInfo{
		Name: "acp-tools__write",
		Kind: acp.ToolKindEdit,
	}

	// Should use cached blanket rule instead of requesting permission
	allowed, err := pm.CheckPermission(ctx, sessionID, toolCall)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !allowed {
		t.Error("expected blanket allow to be used")
	}
}

func TestCheckPermissionBlanketReject(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	ctx := context.Background()
	sessionID := "test-session"

	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchBlanket,
		Allowed:   false,
	})

	toolCall := acp.ToolCallInfo{
		Name: "acp-tools__bash",
		Kind: acp.ToolKindExecute,
	}

	allowed, err := pm.CheckPermission(ctx, sessionID, toolCall)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if allowed {
		t.Error("expected blanket reject to be used")
	}
}

// --- findMatchingRule tests ---

func TestFindMatchingRuleCommandMatch(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	sessionID := "test-session"
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchCommand,
		Pattern:   "python3 -m game.main",
		Allowed:   true,
	})

	// Matching command
	pm.rulesMu.RLock()
	rule := pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindExecute,
		RawInput: `{"command":"python3 -m game.main"}`,
	})
	pm.rulesMu.RUnlock()

	if rule == nil {
		t.Fatal("expected matching rule for exact command")
	}
	if !rule.Allowed {
		t.Error("expected rule to be allowed")
	}

	// Non-matching command
	pm.rulesMu.RLock()
	rule = pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindExecute,
		RawInput: `{"command":"python3 -m game.test"}`,
	})
	pm.rulesMu.RUnlock()

	if rule != nil {
		t.Error("expected no match for different command")
	}
}

func TestFindMatchingRulePathMatch(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	sessionID := "test-session"
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindEdit,
		MatchType: MatchPath,
		Pattern:   "/src/main.py",
		Allowed:   true,
	})

	// Matching path (edit tool)
	pm.rulesMu.RLock()
	rule := pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindEdit,
		RawInput: `{"file_path":"/src/main.py"}`,
	})
	pm.rulesMu.RUnlock()

	if rule == nil {
		t.Fatal("expected matching rule for exact path")
	}

	// Non-matching path
	pm.rulesMu.RLock()
	rule = pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindEdit,
		RawInput: `{"file_path":"/src/other.py"}`,
	})
	pm.rulesMu.RUnlock()

	if rule != nil {
		t.Error("expected no match for different path")
	}
}

func TestFindMatchingRuleFolderMatch(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	sessionID := "test-session"
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindEdit,
		MatchType: MatchFolder,
		Pattern:   "/src",
		Allowed:   true,
	})

	// File under /src/
	pm.rulesMu.RLock()
	rule := pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindEdit,
		RawInput: `{"file_path":"/src/anything.py"}`,
	})
	pm.rulesMu.RUnlock()

	if rule == nil {
		t.Fatal("expected folder rule to match file under /src/")
	}

	// Nested file under /src/
	pm.rulesMu.RLock()
	rule = pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindEdit,
		RawInput: `{"file_path":"/src/sub/deep.py"}`,
	})
	pm.rulesMu.RUnlock()

	if rule == nil {
		t.Fatal("expected folder rule to match nested file under /src/")
	}

	// File NOT under /src/
	pm.rulesMu.RLock()
	rule = pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindEdit,
		RawInput: `{"file_path":"/other/file.py"}`,
	})
	pm.rulesMu.RUnlock()

	if rule != nil {
		t.Error("expected no match for file not under /src/")
	}
}

func TestFolderRuleCoversAllEditTools(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	ctx := context.Background()
	sessionID := "test-session"

	// Add a folder rule for edit kind
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindEdit,
		MatchType: MatchFolder,
		Pattern:   "/src",
		Allowed:   true,
	})

	// All edit-kind tools should match
	editTools := []string{"acp-tools__edit", "acp-tools__insert", "acp-tools__replace_lines", "acp-tools__write"}
	for _, toolName := range editTools {
		toolCall := acp.ToolCallInfo{
			Name:     toolName,
			Kind:     acp.ToolKindEdit,
			RawInput: `{"file_path":"/src/test.go"}`,
		}

		allowed, err := pm.CheckPermission(ctx, sessionID, toolCall)
		if err != nil {
			t.Fatalf("unexpected error for %s: %v", toolName, err)
		}
		if !allowed {
			t.Errorf("expected folder rule to allow %s for file under /src/", toolName)
		}
	}
}

func TestFindMatchingRuleFirstMatchWins(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	sessionID := "test-session"

	// Add a specific command allow rule first
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchCommand,
		Pattern:   "ls -la",
		Allowed:   true,
	})
	// Then add a blanket reject
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchBlanket,
		Allowed:   false,
	})

	// "ls -la" should match the first rule (allowed)
	pm.rulesMu.RLock()
	rule := pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindExecute,
		RawInput: `{"command":"ls -la"}`,
	})
	pm.rulesMu.RUnlock()

	if rule == nil {
		t.Fatal("expected a matching rule")
	}
	if !rule.Allowed {
		t.Error("expected first match (command allow) to win over blanket reject")
	}

	// "rm -rf /" should match the blanket reject
	pm.rulesMu.RLock()
	rule = pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindExecute,
		RawInput: `{"command":"rm -rf /"}`,
	})
	pm.rulesMu.RUnlock()

	if rule == nil {
		t.Fatal("expected blanket rule to match")
	}
	if rule.Allowed {
		t.Error("expected blanket reject for non-matching command")
	}
}

func TestFindMatchingRuleKindMismatch(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	sessionID := "test-session"

	// Add an execute blanket rule
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchBlanket,
		Allowed:   true,
	})

	// Edit kind should not match execute rule
	pm.rulesMu.RLock()
	rule := pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindEdit,
		RawInput: `{"file_path":"/src/test.go"}`,
	})
	pm.rulesMu.RUnlock()

	if rule != nil {
		t.Error("expected no match when kind differs")
	}
}

// --- buildOptions tests ---

func TestBuildOptionsForBash(t *testing.T) {
	toolCall := acp.ToolCallInfo{
		Kind:     acp.ToolKindExecute,
		RawInput: `{"command":"python3 -m game.main"}`,
	}

	opts := buildOptions(toolCall)

	if len(opts) != 5 {
		t.Fatalf("expected 5 options for bash, got %d", len(opts))
	}

	expectedIDs := []string{
		acp.PermissionAllowOnce,
		acp.PermissionAllowCommand,
		acp.PermissionAllowAlways,
		acp.PermissionRejectOnce,
		acp.PermissionRejectAlways,
	}
	for i, expectedID := range expectedIDs {
		if opts[i].ID != expectedID {
			t.Errorf("option %d: expected ID %q, got %q", i, expectedID, opts[i].ID)
		}
	}

	// Allow command description should contain the command
	if !strings.Contains(opts[1].Description, "python3 -m game.main") {
		t.Errorf("expected command in description, got %q", opts[1].Description)
	}
}

func TestBuildOptionsForBashNoCommand(t *testing.T) {
	toolCall := acp.ToolCallInfo{
		Kind:     acp.ToolKindExecute,
		RawInput: `{}`,
	}

	opts := buildOptions(toolCall)

	// Without a command, should skip "allow this command"
	if len(opts) != 4 {
		t.Fatalf("expected 4 options for bash without command, got %d", len(opts))
	}

	expectedIDs := []string{
		acp.PermissionAllowOnce,
		acp.PermissionAllowAlways,
		acp.PermissionRejectOnce,
		acp.PermissionRejectAlways,
	}
	for i, expectedID := range expectedIDs {
		if opts[i].ID != expectedID {
			t.Errorf("option %d: expected ID %q, got %q", i, expectedID, opts[i].ID)
		}
	}
}

func TestBuildOptionsForEdit(t *testing.T) {
	toolCall := acp.ToolCallInfo{
		Kind:     acp.ToolKindEdit,
		RawInput: `{"file_path":"/src/main.py"}`,
	}

	opts := buildOptions(toolCall)

	if len(opts) != 6 {
		t.Fatalf("expected 6 options for edit, got %d", len(opts))
	}

	expectedIDs := []string{
		acp.PermissionAllowOnce,
		acp.PermissionAllowPath,
		acp.PermissionAllowFolder,
		acp.PermissionAllowAlways,
		acp.PermissionRejectOnce,
		acp.PermissionRejectAlways,
	}
	for i, expectedID := range expectedIDs {
		if opts[i].ID != expectedID {
			t.Errorf("option %d: expected ID %q, got %q", i, expectedID, opts[i].ID)
		}
	}

	// Path description should contain filename
	if !strings.Contains(opts[1].Description, "main.py") {
		t.Errorf("expected filename in path description, got %q", opts[1].Description)
	}

	// Folder description should contain directory
	if !strings.Contains(opts[2].Description, "/src") {
		t.Errorf("expected folder in folder description, got %q", opts[2].Description)
	}
}

func TestBuildOptionsForEditNoPath(t *testing.T) {
	toolCall := acp.ToolCallInfo{
		Kind:     acp.ToolKindEdit,
		RawInput: `{}`,
	}

	opts := buildOptions(toolCall)

	// Without a path, should skip file and folder options
	if len(opts) != 4 {
		t.Fatalf("expected 4 options for edit without path, got %d", len(opts))
	}

	expectedIDs := []string{
		acp.PermissionAllowOnce,
		acp.PermissionAllowAlways,
		acp.PermissionRejectOnce,
		acp.PermissionRejectAlways,
	}
	for i, expectedID := range expectedIDs {
		if opts[i].ID != expectedID {
			t.Errorf("option %d: expected ID %q, got %q", i, expectedID, opts[i].ID)
		}
	}
}

func TestBuildOptionsForOtherTools(t *testing.T) {
	toolCall := acp.ToolCallInfo{
		Kind: acp.ToolKindFetch,
	}

	opts := buildOptions(toolCall)

	if len(opts) != 4 {
		t.Fatalf("expected 4 options for fetch, got %d", len(opts))
	}

	expectedIDs := []string{
		acp.PermissionAllowOnce,
		acp.PermissionAllowAlways,
		acp.PermissionRejectOnce,
		acp.PermissionRejectAlways,
	}
	for i, expectedID := range expectedIDs {
		if opts[i].ID != expectedID {
			t.Errorf("option %d: expected ID %q, got %q", i, expectedID, opts[i].ID)
		}
	}
}

// --- extractCommand / extractPath tests ---

func TestExtractCommand(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"valid command", `{"command":"ls -la"}`, "ls -la"},
		{"empty input", "", ""},
		{"no command field", `{"foo":"bar"}`, ""},
		{"invalid JSON", `not json`, ""},
		{"command is not string", `{"command":123}`, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := extractCommand(tt.input)
			if result != tt.expected {
				t.Errorf("extractCommand(%q) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}

func TestExtractPath(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"file_path field", `{"file_path":"/src/main.py"}`, "/src/main.py"},
		{"path field", `{"path":"/src/main.py"}`, "/src/main.py"},
		{"file_path preferred", `{"file_path":"/a.py","path":"/b.py"}`, "/a.py"},
		{"empty input", "", ""},
		{"no path field", `{"foo":"bar"}`, ""},
		{"invalid JSON", `not json`, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := extractPath(tt.input)
			if result != tt.expected {
				t.Errorf("extractPath(%q) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}

// --- isUnderFolder tests ---

func TestIsUnderFolder(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		folder   string
		expected bool
	}{
		{"direct child", "/src/main.py", "/src", true},
		{"nested child", "/src/sub/deep.py", "/src", true},
		{"not under folder", "/other/file.py", "/src", false},
		{"same path", "/src", "/src", false},
		{"sibling folder", "/src2/file.py", "/src", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isUnderFolder(tt.file, tt.folder)
			if result != tt.expected {
				t.Errorf("isUnderFolder(%q, %q) = %v, want %v", tt.file, tt.folder, result, tt.expected)
			}
		})
	}
}

// --- Existing bridge tests ---

func TestFilterHiddenToolsEmptyList(t *testing.T) {
	tools := []agent.Tool{
		{Name: "acp-tools__read"},
		{Name: "acp-tools__edit"},
		{Name: "acp-tools__write"},
	}

	filtered := filterHiddenTools(tools, nil)
	if len(filtered) != 3 {
		t.Errorf("expected 3 tools, got %d", len(filtered))
	}

	filtered = filterHiddenTools(tools, []string{})
	if len(filtered) != 3 {
		t.Errorf("expected 3 tools with empty slice, got %d", len(filtered))
	}
}

func TestFilterHiddenToolsRemovesSpecifiedTools(t *testing.T) {
	tools := []agent.Tool{
		{Name: "acp-tools__read"},
		{Name: "acp-tools__edit"},
		{Name: "acp-tools__write"},
		{Name: "acp-tools__bash"},
	}

	hidden := []string{"acp-tools__edit", "acp-tools__write"}
	filtered := filterHiddenTools(tools, hidden)

	if len(filtered) != 2 {
		t.Errorf("expected 2 tools after filtering, got %d", len(filtered))
	}

	foundRead := false
	foundBash := false
	for _, tool := range filtered {
		if tool.Name == "acp-tools__read" {
			foundRead = true
		}
		if tool.Name == "acp-tools__bash" {
			foundBash = true
		}
		if tool.Name == "acp-tools__edit" || tool.Name == "acp-tools__write" {
			t.Errorf("hidden tool %q should not be in filtered list", tool.Name)
		}
	}

	if !foundRead {
		t.Error("expected acp-tools__read to remain")
	}
	if !foundBash {
		t.Error("expected acp-tools__bash to remain")
	}
}

func TestFilterHiddenToolsNonExistentTool(t *testing.T) {
	tools := []agent.Tool{
		{Name: "acp-tools__read"},
		{Name: "acp-tools__edit"},
	}

	hidden := []string{"acp-tools__nonexistent"}
	filtered := filterHiddenTools(tools, hidden)

	if len(filtered) != 2 {
		t.Errorf("expected 2 tools, got %d", len(filtered))
	}
}

func TestBuildSystemPromptFiltersHiddenTools(t *testing.T) {
	prompt := buildSystemPrompt("/tmp", nil)
	if !strings.Contains(prompt, "acp-tools__edit") {
		t.Error("expected system prompt to include edit tool when not hidden")
	}

	prompt = buildSystemPrompt("/tmp", []string{"acp-tools__edit"})
	if strings.Contains(prompt, "acp-tools__edit") {
		t.Error("expected system prompt to NOT include edit tool when hidden")
	}

	if !strings.Contains(prompt, "acp-tools__read") {
		t.Error("expected system prompt to include read tool")
	}
	if !strings.Contains(prompt, "acp-tools__insert") {
		t.Error("expected system prompt to include insert tool")
	}
}
