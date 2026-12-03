package bridge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/session"
)

func writeTestSkill(t *testing.T, dir, name, front, body string) {
	t.Helper()
	d := filepath.Join(dir, name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("---\n"+front+"\n---\n"+body+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func toolByName(tools []agent.Tool, name string) agent.Tool {
	for _, t := range tools {
		if t.Name == name {
			return t
		}
	}
	return agent.Tool{}
}

func TestSessionSkills(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("REX_BLOCK", "")
	writeTestSkill(t, filepath.Join(cwd, ".llamington", "skills"), "go-testing",
		"name: go-testing\ndescription: How this project writes and runs Go tests, with table tests and golden files.",
		"Use table tests. Run go test ./... before committing.")
	writeTestSkill(t, filepath.Join(home, ".claude", "skills"), "atlantis",
		"name: atlantis\ndescription: Drive terminals in Rex.\nwhen:\n  env: [REX_BLOCK]",
		"Use the atlantis command.")
	if err := os.WriteFile(filepath.Join(cwd, ".llamington", "skills", "go-testing", "golden.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	b := newTestBridge()
	sess := &session.Session{ID: "s1", CWD: cwd}
	tools := b.setupSessionSkills(sess)
	if len(tools) != 2 {
		t.Fatalf("tools = %d", len(tools))
	}
	a := agent.New(nil, agent.WithSystemPrompt("BASE"))
	b.attachSkillAgent(sess.ID, a, tools)
	a.RestoreHistory([]agent.Message{{Role: agent.RoleUser, Content: "hi"}})
	sys := func() string { return a.Messages()[0].Content }

	// The catalogue lists go-testing; atlantis's condition (REX_BLOCK) doesn't hold.
	if !strings.Contains(sys(), "## Skills") || !strings.Contains(sys(), "- go-testing: How this project") || strings.Contains(sys(), "atlantis") {
		t.Fatalf("catalogue:\n%s", sys())
	}

	// A relevant prompt gets a hint, once; small talk doesn't.
	hint := b.skillHintFunc(sess.ID)
	if h := hint(context.Background(), "the go tests fail, add a table test"); !strings.Contains(h, "- go-testing:") {
		t.Fatalf("hint = %q", h)
	}
	if h := hint(context.Background(), "the go tests still fail, add a table test"); h != "" {
		t.Fatalf("hinted again within the cooldown: %q", h)
	}
	if h := hint(context.Background(), "hello there, how is it going"); h != "" {
		t.Fatalf("small talk hint = %q", h)
	}

	load := toolByName(tools, "skill_load").Handler
	out, err := load(context.Background(), map[string]any{"name": "Go-Testing"})
	if err != nil || !strings.Contains(out, "Loaded skill go-testing") || !strings.Contains(out, "- golden.txt") {
		t.Fatalf("load: %q, %v", out, err)
	}
	if !strings.Contains(sys(), "### Skill: go-testing") || !strings.Contains(sys(), "Use table tests.") {
		t.Fatalf("loaded skill not in system prompt:\n%s", sys())
	}
	if out, _ := load(context.Background(), map[string]any{"name": "go-testing"}); !strings.Contains(out, "already loaded") {
		t.Fatalf("second load: %q", out)
	}
	if strings.Count(sys(), "### Skill: go-testing") != 1 {
		t.Fatal("skill duplicated")
	}
	// A skill whose conditions don't hold can still be loaded by name.
	if _, err := load(context.Background(), map[string]any{"name": "atlantis"}); err != nil {
		t.Fatal(err)
	}
	if _, err := load(context.Background(), map[string]any{"name": "nope"}); err == nil || !strings.Contains(err.Error(), "skills: atlantis, go-testing") {
		t.Fatalf("unknown skill err = %v", err)
	}

	unload := toolByName(tools, "skill_unload").Handler
	if out, err := unload(context.Background(), map[string]any{"name": "atlantis"}); err != nil || out != "Unloaded skill atlantis." {
		t.Fatalf("unload: %q, %v", out, err)
	}
	if strings.Contains(sys(), "### Skill: atlantis") {
		t.Fatal("unloaded skill still in the prompt")
	}

	b.CleanupSession(sess.ID)
	if b.sessionSkills(sess.ID) != nil {
		t.Fatal("skills not cleaned up")
	}
}

func TestNoSkillsNoTools(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	b := newTestBridge()
	if tools := b.setupSessionSkills(&session.Session{ID: "s", CWD: t.TempDir()}); tools != nil {
		t.Fatalf("tools without skills: %d", len(tools))
	}
}

func TestLoadedSkillsFromHistory(t *testing.T) {
	call := func(tool, name string) agent.ToolCall {
		args, _ := json.Marshal(map[string]string{"name": name})
		return agent.ToolCall{Name: tool, Args: args}
	}
	msgs := []agent.Message{
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{call("skill_load", "release"), call("read", "x")}},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{call("skill_load", "go-testing")}},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{call("skill_unload", "release")}},
		{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{call("skill_load", "Atlantis")}},
	}
	if got := strings.Join(LoadedSkillsFromHistory(msgs), ","); got != "go-testing,atlantis" {
		t.Fatalf("got %q", got)
	}
}
