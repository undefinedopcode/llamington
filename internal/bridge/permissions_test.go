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
		Name: "read",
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
		Name: "grep",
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
		Name: "write",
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
		Name: "bash",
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

// TestFindMatchingRulePathMatchMove verifies that a per-file "allow this file"
// rule matches a move call, whose operand is named src/dst rather than
// file_path/path. Without extractPath's src fallback the rule would never fire
// and the user would be re-prompted for every move of the approved file.
func TestFindMatchingRulePathMatchMove(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}

	sessionID := "test-session"
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindEdit,
		MatchType: MatchPath,
		Pattern:   "/src/old.py",
		Allowed:   true,
	})

	// A move whose src is the approved file should match.
	pm.rulesMu.RLock()
	rule := pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Name:     "move",
		Kind:     acp.ToolKindEdit,
		RawInput: `{"src":"/src/old.py","dst":"/src/new.py"}`,
	})
	pm.rulesMu.RUnlock()

	if rule == nil {
		t.Fatal("expected per-file rule to match move call by src")
	}
	if !rule.Allowed {
		t.Error("expected matched rule to be allowed")
	}

	// A move of a different source file should NOT match.
	pm.rulesMu.RLock()
	rule = pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Name:     "move",
		Kind:     acp.ToolKindEdit,
		RawInput: `{"src":"/src/other.py","dst":"/src/new.py"}`,
	})
	pm.rulesMu.RUnlock()

	if rule != nil {
		t.Error("expected no match for move of a different source file")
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
	editTools := []string{"edit", "insert", "replace_lines", "write"}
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

	opts := buildOptions(toolCall, "")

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

	opts := buildOptions(toolCall, "")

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

	opts := buildOptions(toolCall, "")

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

	opts := buildOptions(toolCall, "")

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

	opts := buildOptions(toolCall, "")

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
		{"src field (move/copy)", `{"src":"/src/old.py","dst":"/src/new.py"}`, "/src/old.py"},
		{"dst fallback when no src", `{"dst":"/src/new.py"}`, "/src/new.py"},
		{"file_path preferred over src", `{"file_path":"/a.py","src":"/b.py"}`, "/a.py"},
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

// --- normalizeCommand tests ---

func TestNormalizeCommand(t *testing.T) {
	tests := []struct {
		name     string
		cmd      string
		cwd      string
		expected string
	}{
		{"exact match unquoted", "cd /project && ls", "/project", "ls"},
		{"exact match single quoted", "cd '/project' && ls", "/project", "ls"},
		{"exact match double quoted", "cd \"/project\" && ls", "/project", "ls"},
		{"different dir unquoted", "cd /other && ls", "/project", "cd /other && ls"},
		{"different dir quoted", "cd '/other' && ls", "/project", "cd '/other' && ls"},
		{"no cd prefix", "ls -la", "/project", "ls -la"},
		{"empty cwd", "cd /project && ls", "", "cd /project && ls"},
		{"empty cmd", "", "/project", ""},
		{"cwd with spaces single quoted", "cd '/path/with spaces' && ls", "/path/with spaces", "ls"},
		{"cwd with spaces double quoted", "cd \"/path/with spaces\" && ls", "/path/with spaces", "ls"},
		{"trailing slash in cwd", "cd /project && ls", "/project/", "ls"},
		{"trailing slash in cmd", "cd /project/ && ls", "/project", "ls"},
		{"subdir cd should not match", "cd /project/subdir && ls", "/project", "cd /project/subdir && ls"},
		{"complex command after cd", "cd /project && npm run build -- --watch", "/project", "npm run build -- --watch"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := normalizeCommand(tt.cmd, tt.cwd)
			if result != tt.expected {
				t.Errorf("normalizeCommand(%q, %q) = %q, want %q", tt.cmd, tt.cwd, result, tt.expected)
			}
		})
	}
}

func TestNormalizeCommandCleansPaths(t *testing.T) {
	// Test that path cleaning works for cwd (handles . suffix)
	tests := []struct {
		cmd      string
		cwd      string
		expected string
	}{
		{"cd /project && ls", "/project/.", "ls"}, // . should be cleaned in cwd
		{"cd /home/user/project && ls", "/home/user/project", "ls"},
	}

	for _, tt := range tests {
		result := normalizeCommand(tt.cmd, tt.cwd)
		if result != tt.expected {
			t.Errorf("normalizeCommand(%q, %q) = %q, want %q", tt.cmd, tt.cwd, result, tt.expected)
		}
	}
}

// --- command matching with normalization tests ---

func TestFindMatchingRuleCommandWithCDPrefix(t *testing.T) {
	pm := &PermissionManager{
		rules:      make(map[string][]PermissionRule),
		sessionCWD: make(map[string]string),
	}

	sessionID := "test-session"
	pm.SetSessionCWD(sessionID, "/home/user/project")

	// Cache a rule for "ls -la" (without cd prefix)
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchCommand,
		Pattern:   "ls -la",
		Allowed:   true,
	})

	// Should match when command has "cd {cwd} && " prefix
	pm.rulesMu.RLock()
	rule := pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindExecute,
		RawInput: `{"command":"cd /home/user/project && ls -la"}`,
	})
	pm.rulesMu.RUnlock()

	if rule == nil {
		t.Fatal("expected matching rule for command with cd prefix")
	}
	if !rule.Allowed {
		t.Error("expected rule to be allowed")
	}
}

func TestFindMatchingRuleCommandWithQuotedCDPrefix(t *testing.T) {
	pm := &PermissionManager{
		rules:      make(map[string][]PermissionRule),
		sessionCWD: make(map[string]string),
	}

	sessionID := "test-session"
	pm.SetSessionCWD(sessionID, "/home/user/my project") // path with space

	// Cache a rule for "ls -la" (without cd prefix)
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchCommand,
		Pattern:   "ls -la",
		Allowed:   true,
	})

	// Should match when command has quoted cd prefix
	pm.rulesMu.RLock()
	rule := pm.findMatchingRule(sessionID, acp.ToolCallInfo{
		Kind:     acp.ToolKindExecute,
		RawInput: `{"command":"cd '/home/user/my project' && ls -la"}`,
	})
	pm.rulesMu.RUnlock()

	if rule == nil {
		t.Fatal("expected matching rule for command with quoted cd prefix")
	}
	if !rule.Allowed {
		t.Error("expected rule to be allowed")
	}
}

func TestBuildOptionsNormalizesCommand(t *testing.T) {
	toolCall := acp.ToolCallInfo{
		Kind:     acp.ToolKindExecute,
		RawInput: `{"command":"cd /project && npm test"}`,
	}

	opts := buildOptions(toolCall, "/project")

	if len(opts) != 5 {
		t.Fatalf("expected 5 options, got %d", len(opts))
	}

	// The "Allow this command" option should show the normalized command
	if !strings.Contains(opts[1].Description, "npm test") {
		t.Errorf("expected normalized command 'npm test' in description, got %q", opts[1].Description)
	}
	// Should NOT contain the cd prefix
	if strings.Contains(opts[1].Description, "cd /project") {
		t.Errorf("description should not contain cd prefix, got %q", opts[1].Description)
	}
}

// --- Existing bridge tests ---

func TestFilterHiddenToolsEmptyList(t *testing.T) {
	tools := []agent.Tool{
		{Name: "read"},
		{Name: "edit"},
		{Name: "write"},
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
		{Name: "read"},
		{Name: "edit"},
		{Name: "write"},
		{Name: "bash"},
	}

	hidden := []string{"edit", "write"}
	filtered := filterHiddenTools(tools, hidden)

	if len(filtered) != 2 {
		t.Errorf("expected 2 tools after filtering, got %d", len(filtered))
	}

	foundRead := false
	foundBash := false
	for _, tool := range filtered {
		if tool.Name == "read" {
			foundRead = true
		}
		if tool.Name == "bash" {
			foundBash = true
		}
		if tool.Name == "edit" || tool.Name == "write" {
			t.Errorf("hidden tool %q should not be in filtered list", tool.Name)
		}
	}

	if !foundRead {
		t.Error("expected read to remain")
	}
	if !foundBash {
		t.Error("expected bash to remain")
	}
}

func TestFilterHiddenToolsNonExistentTool(t *testing.T) {
	tools := []agent.Tool{
		{Name: "read"},
		{Name: "edit"},
	}

	hidden := []string{"nonexistent"}
	filtered := filterHiddenTools(tools, hidden)

	if len(filtered) != 2 {
		t.Errorf("expected 2 tools, got %d", len(filtered))
	}
}

func TestBuildSystemPromptFiltersHiddenTools(t *testing.T) {
	allTools := []agent.Tool{
		{Name: "edit", Description: "Edit files."},
		{Name: "read", Description: "Read files."},
		{Name: "insert", Description: "Insert lines."},
	}

	// Use "- edit:" to match the tool listing line format (avoids false matches from descriptions)
	prompt := buildSystemPrompt("/tmp", allTools, nil)
	if !strings.Contains(prompt, "- edit:") {
		t.Error("expected system prompt to include edit tool when not hidden")
	}

	prompt = buildSystemPrompt("/tmp", allTools, []string{"edit"})
	if strings.Contains(prompt, "- edit:") {
		t.Error("expected system prompt to NOT include edit tool when hidden")
	}

	if !strings.Contains(prompt, "- read:") {
		t.Error("expected system prompt to include read tool")
	}
	if !strings.Contains(prompt, "- insert:") {
		t.Error("expected system prompt to include insert tool")
	}
}

// TestGetToolKindStrReplaceEditorIsEdit verifies the str_replace_editor alias is
// gated as an edit (not falling through to the execute default), so it is covered
// by "Allow all edits" rather than "Allow all bash". Regression test for SEC-3.
func TestGetToolKindStrReplaceEditorIsEdit(t *testing.T) {
	if kind := GetToolKindFromName("str_replace_editor"); kind != acp.ToolKindEdit {
		t.Errorf("expected str_replace_editor to map to edit, got %q", kind)
	}
}

// TestGetToolKindUndoIsDelete verifies undo (which runs `git checkout` and discards
// all uncommitted changes) is gated as a destructive delete, keeping it out of both
// the execute and edit blanket rules. Regression test for SEC-3.
func TestGetToolKindUndoIsDelete(t *testing.T) {
	if kind := GetToolKindFromName("undo"); kind != acp.ToolKindDelete {
		t.Errorf("expected undo to map to delete, got %q", kind)
	}
}

// TestGetToolKindUnknownDefaultsToOther verifies unknown tools default to "other",
// so they still require permission but are never silently approved by a blanket
// execute rule. Part of the SEC-3 hardening.
func TestGetToolKindUnknownDefaultsToOther(t *testing.T) {
	if kind := GetToolKindFromName("some_unregistered_tool"); kind != acp.ToolKindOther {
		t.Errorf("expected unknown tool to default to other, got %q", kind)
	}
}

// TestBlanketExecuteDoesNotApproveEditTools verifies that a blanket "Allow all bash"
// (execute) rule does NOT auto-approve str_replace_editor (edit) or undo (delete).
// This is the core SEC-3 vulnerability: previously both fell through to execute and
// were silently approved by an unrelated blanket-execute rule.
func TestBlanketExecuteDoesNotApproveEditTools(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}
	sessionID := "test-session"

	// User has approved "Allow all bash" for the session.
	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindExecute,
		MatchType: MatchBlanket,
		Allowed:   true,
	})

	cases := []struct {
		name string
		kind acp.ToolKind
	}{
		{"str_replace_editor", GetToolKindFromName("str_replace_editor")},
		{"undo", GetToolKindFromName("undo")},
	}

	for _, tc := range cases {
		toolCall := acp.ToolCallInfo{
			Name:     tc.name,
			Kind:     tc.kind,
			RawInput: `{"file_path":"/src/test.go"}`,
		}
		pm.rulesMu.RLock()
		rule := pm.findMatchingRule(sessionID, toolCall)
		pm.rulesMu.RUnlock()
		if rule != nil {
			t.Errorf("blanket execute rule must not match %s (kind %q), but it did", tc.name, tc.kind)
		}
	}
}

// TestBlanketEditApprovesStrReplaceEditorNotUndo verifies that a blanket "Allow all
// edits" rule covers the str_replace_editor alias, but does NOT cover undo — undo is
// delete-grade (git checkout discards uncommitted work) and must stay gated.
func TestBlanketEditApprovesStrReplaceEditorNotUndo(t *testing.T) {
	pm := &PermissionManager{
		rules: make(map[string][]PermissionRule),
	}
	sessionID := "test-session"

	pm.cacheRule(sessionID, PermissionRule{
		Kind:      acp.ToolKindEdit,
		MatchType: MatchBlanket,
		Allowed:   true,
	})

	edit := acp.ToolCallInfo{Name: "str_replace_editor", Kind: GetToolKindFromName("str_replace_editor")}
	pm.rulesMu.RLock()
	editRule := pm.findMatchingRule(sessionID, edit)
	pm.rulesMu.RUnlock()
	if editRule == nil || !editRule.Allowed {
		t.Error("expected blanket edit rule to approve str_replace_editor")
	}

	undo := acp.ToolCallInfo{Name: "undo", Kind: GetToolKindFromName("undo")}
	pm.rulesMu.RLock()
	undoRule := pm.findMatchingRule(sessionID, undo)
	pm.rulesMu.RUnlock()
	if undoRule != nil {
		t.Error("blanket edit rule must not approve undo (delete-grade), but it did")
	}
}
