package bridge

import (
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

// contains reports whether name is present in the tool slice.
func toolPresent(tools []agent.Tool, name string) bool {
	for _, t := range tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func hasName(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

// TestDefaultDemotedToolsOllama verifies a small (non-Anthropic) local model
// demotes the task_* terminal tools, the plan_*_step surgery tools, and
// str_replace_editor by default.
func TestDefaultDemotedToolsOllama(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{Model: "ollama:llama3.1"})
	demoted := b.defaultDemotedTools()

	wantHidden := []string{
		"task_start", "task_list", "task_stop", "task_logs",
		"task_read", "task_input", "task_release",
		"plan_insert_step", "plan_remove_step", "plan_move_step",
		"str_replace_editor",
	}
	for _, name := range wantHidden {
		if !hasName(demoted, name) {
			t.Errorf("expected %q to be demoted by default for an ollama model", name)
		}
	}

	// Survivors must NOT be demoted.
	for _, name := range []string{"bash", "plan", "plan_update", "plan_status", "edit", "write", "undo_edit"} {
		if hasName(demoted, name) {
			t.Errorf("%q must not be demoted", name)
		}
	}
}

// TestDefaultDemotedToolsAnthropicKeepsStrReplace verifies str_replace_editor —
// the genuine command-dispatch tool Anthropic models are trained on — stays
// visible for anthropic-prefixed models while task/plan-step tools still demote.
func TestDefaultDemotedToolsAnthropicKeepsStrReplace(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{Model: "anthropic:claude-sonnet-4"})
	demoted := b.defaultDemotedTools()

	if hasName(demoted, "str_replace_editor") {
		t.Error("str_replace_editor should remain visible for anthropic models")
	}
	if !hasName(demoted, "task_start") || !hasName(demoted, "plan_insert_step") {
		t.Error("task_* and plan_*_step tools should still be demoted for anthropic models")
	}
}

// TestShowAllToolsDisablesDemotion verifies the ShowAllTools opt-in suppresses
// the default demotion entirely.
func TestShowAllToolsDisablesDemotion(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{Model: "ollama:llama3.1", ShowAllTools: true})
	if demoted := b.defaultDemotedTools(); len(demoted) != 0 {
		t.Errorf("ShowAllTools should suppress demotion, got %v", demoted)
	}
}

// TestEffectiveHiddenToolsMergesUserList verifies the user's HiddenTools compose
// with the default demoted set (deduplicated), and still apply under ShowAllTools.
func TestEffectiveHiddenToolsMergesUserList(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{Model: "ollama:llama3.1"})
	hidden := b.effectiveHiddenTools([]string{"web_search", "task_start"})

	if !hasName(hidden, "web_search") {
		t.Error("user-hidden web_search should be present")
	}
	if !hasName(hidden, "plan_move_step") {
		t.Error("default-demoted plan_move_step should be present")
	}
	// task_start appears in both lists; it must not be duplicated.
	count := 0
	for _, n := range hidden {
		if n == "task_start" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("task_start duplicated in merged hidden list: count=%d", count)
	}

	// Under ShowAllTools, only the user's list remains.
	b2 := NewBridge(nil, BridgeConfig{Model: "ollama:llama3.1", ShowAllTools: true})
	hidden2 := b2.effectiveHiddenTools([]string{"web_search"})
	if len(hidden2) != 1 || hidden2[0] != "web_search" {
		t.Errorf("ShowAllTools should leave only the user list, got %v", hidden2)
	}
}

// TestFilterHiddenToolsAppliesDemotion is an end-to-end check that filtering the
// full advertised tool list with the effective hidden set removes the demoted
// tools while keeping their survivors.
func TestFilterHiddenToolsAppliesDemotion(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{Model: "ollama:llama3.1"})
	all := []agent.Tool{
		{Name: "bash"}, {Name: "edit"}, {Name: "write"}, {Name: "str_replace_editor"},
		{Name: "task_start"}, {Name: "task_list"}, {Name: "plan"}, {Name: "plan_update"},
		{Name: "plan_status"}, {Name: "plan_insert_step"}, {Name: "plan_move_step"},
		{Name: "undo_edit"},
	}
	filtered := filterHiddenTools(all, b.effectiveHiddenTools(nil))

	for _, gone := range []string{"str_replace_editor", "task_start", "task_list", "plan_insert_step", "plan_move_step"} {
		if toolPresent(filtered, gone) {
			t.Errorf("%q should have been filtered out", gone)
		}
	}
	for _, kept := range []string{"bash", "edit", "write", "plan", "plan_update", "plan_status", "undo_edit"} {
		if !toolPresent(filtered, kept) {
			t.Errorf("%q should remain in the advertised list", kept)
		}
	}
}

// TestBuildSystemPromptOmitsDemotedTools verifies the system prompt tool listing
// is built from the same hidden set, so demoted tools are not described to the
// model (avoiding a schema/prompt mismatch).
func TestBuildSystemPromptOmitsDemotedTools(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{Model: "ollama:llama3.1"})
	prompt := buildSystemPrompt("/tmp", []agent.Tool{
		{Name: "plan", Description: "Plan things."},
		{Name: "undo_edit", Description: "Undo edits."},
		{Name: "task_start", Description: "Start tasks."},
		{Name: "plan_insert_step", Description: "Insert plan steps."},
	}, b.effectiveHiddenTools(nil))

	if strings.Contains(prompt, "- task_start:") {
		t.Error("demoted task_start should not be described in the system prompt")
	}
	if strings.Contains(prompt, "- plan_insert_step:") {
		t.Error("demoted plan_insert_step should not be described in the system prompt")
	}
	if !strings.Contains(prompt, "- plan:") {
		t.Error("plan should remain described in the system prompt")
	}
	if !strings.Contains(prompt, "- undo_edit:") {
		t.Error("undo_edit should be described in the system prompt")
	}
}
