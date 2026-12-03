package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestSystemPromptSuffix(t *testing.T) {
	a := New(&mockProvider{}, WithSystemPrompt("BASE"))
	a.SetSystemPromptSuffix("SKILLS") // no history yet: applied on the first Run
	if _, err := a.Run(context.Background(), "hi", nil, nil); err != nil {
		t.Fatal(err)
	}
	sys := func() string {
		m := a.Messages()
		if len(m) == 0 || m[0].Role != RoleSystem {
			t.Fatalf("no system message: %+v", m)
		}
		return m[0].Content
	}
	if got := sys(); got != "BASE\n\nSKILLS" {
		t.Fatalf("system = %q", got)
	}
	a.SetSystemPromptSuffix("SKILLS2")
	if got := sys(); got != "BASE\n\nSKILLS2" {
		t.Fatalf("after suffix change: %q", got)
	}
	// Replacing the base prompt (subagents, session/set_prompt) keeps the suffix.
	a.SetSystemPrompt("NEW")
	if got := sys(); got != "NEW\n\nSKILLS2" {
		t.Fatalf("after SetSystemPrompt: %q", got)
	}
	if a.SystemPrompt() != "NEW" {
		t.Fatalf("SystemPrompt() = %q, want the base", a.SystemPrompt())
	}
	a.RestoreHistory([]Message{{Role: RoleUser, Content: "restored"}})
	if got := sys(); got != "NEW\n\nSKILLS2" {
		t.Fatalf("after RestoreHistory: %q", got)
	}
}

// TestSystemPromptSuffixSurvivesCompaction: what compaction summarizes away
// is the conversation; the suffix (loaded skills) is kept verbatim.
func TestSystemPromptSuffixSurvivesCompaction(t *testing.T) {
	a := New(&mockProvider{responses: []ChatResponse{{Content: "summary of the old part"}}},
		WithSystemPrompt("BASE"), WithNumCtx(8192))
	a.SetSystemPromptSuffix("### Skill: release\nTag, then write the changelog.")
	var hist []Message
	for i := 0; i < 20; i++ {
		hist = append(hist, Message{Role: RoleUser, Content: fmt.Sprintf("question %d ", i) + strings.Repeat("words ", 200)},
			Message{Role: RoleAssistant, Content: fmt.Sprintf("answer %d", i)})
	}
	a.RestoreHistory(hist)
	summary, err := a.CompactWithLLM(context.Background())
	if err != nil || summary == "" {
		t.Fatalf("compaction: %q, %v", summary, err)
	}
	m := a.Messages()
	if !strings.Contains(m[0].Content, "### Skill: release") {
		t.Fatalf("system message lost the skill: %q", m[0].Content)
	}
	if len(m) >= 41 {
		t.Fatalf("nothing was compacted (%d messages)", len(m))
	}
}

func TestPromptHints(t *testing.T) {
	a := New(&mockProvider{}, WithPromptHints(func(_ context.Context, p string) string {
		if strings.Contains(p, "release") {
			return "<skill_hints>\n- release\n</skill_hints>"
		}
		return ""
	}))
	if _, err := a.Run(context.Background(), "cut a release please", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(context.Background(), "thanks", nil, nil); err != nil {
		t.Fatal(err)
	}
	var users []string
	for _, m := range a.Messages() {
		if m.Role == RoleUser {
			users = append(users, m.Content)
		}
	}
	if len(users) != 2 || !strings.HasPrefix(users[0], "<skill_hints>") || !strings.HasSuffix(users[0], "cut a release please") || users[1] != "thanks" {
		t.Fatalf("user messages = %q", users)
	}
}
