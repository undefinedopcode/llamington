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
	if err := b.attachSkillAgent(sess.ID, a, tools, nil); err != nil {
		t.Fatal(err)
	}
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

func TestUserSkillOperations(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("REX_BLOCK", "")
	dir := filepath.Join(cwd, ".llamington", "skills")
	writeTestSkill(t, dir, "release", "name: release\ndescription: Cut a release.", "Tag it.")
	writeTestSkill(t, dir, "internal-only", "name: internal-only\ndescription: Agent only.\nuser-invocable: false", "x")
	writeTestSkill(t, dir, "rexy", "name: rexy\ndescription: Rex things.\nwhen:\n  env: [REX_BLOCK]", "y")

	b := newTestBridge()
	sess := &session.Session{ID: "s1", CWD: cwd}
	tools := b.setupSessionSkills(sess)
	a := agent.New(nil, agent.WithSystemPrompt("BASE"))
	if err := b.attachSkillAgent(sess.ID, a, tools, nil); err != nil {
		t.Fatal(err)
	}
	a.RestoreHistory([]agent.Message{{Role: agent.RoleUser, Content: "hi"}})

	// Only user-invocable skills that apply here become commands.
	cmds := b.SkillCommands(sess.ID)
	if len(cmds) != 1 || cmds[0].Name != "release" || !strings.HasPrefix(cmds[0].Description, "Skill: ") {
		t.Fatalf("commands = %+v", cmds)
	}
	if _, found, err := b.UserSkill(sess.ID, "internal-only"); !found || err == nil {
		t.Fatalf("internal-only: found=%v err=%v", found, err)
	}
	if _, found, _ := b.UserSkill(sess.ID, "nope"); found {
		t.Fatal("nope found")
	}
	if _, _, err := b.LoadSkill(sess.ID, "release"); err != nil {
		t.Fatal(err)
	}
	report := b.SkillsReport(sess.ID)
	for _, want := range []string{"release  [loaded; /release]", "rexy  [not offered here: needs $REX_BLOCK set; /rexy]", "internal-only\n"} {
		if !strings.Contains(report, want) {
			t.Errorf("report missing %q:\n%s", want, report)
		}
	}

	// Reload picks up a new skill, rereads loaded ones and drops vanished ones.
	writeTestSkill(t, dir, "release", "name: release\ndescription: Cut a release.", "Tag it, then push.")
	writeTestSkill(t, dir, "fresh", "name: fresh\ndescription: New one.", "z")
	msg, err := b.ReloadSkills(sess.ID)
	if err != nil || !strings.Contains(msg, "4 found (was 3)") {
		t.Fatalf("reload: %q, %v", msg, err)
	}
	if sys := a.Messages()[0].Content; !strings.Contains(sys, "Tag it, then push.") || !strings.Contains(sys, "- fresh: New one.") {
		t.Fatalf("after reload:\n%s", sys)
	}
	if err := os.RemoveAll(filepath.Join(dir, "release")); err != nil {
		t.Fatal(err)
	}
	if msg, _ := b.ReloadSkills(sess.ID); !strings.Contains(msg, "No longer loaded: release.") {
		t.Fatalf("reload after removal: %q", msg)
	}
	if strings.Contains(a.Messages()[0].Content, "### Skill: release") {
		t.Fatal("removed skill still loaded")
	}

	if _, _, err := b.LoadSkill("no-such-session", "x"); err != ErrNoSkills {
		t.Fatalf("err = %v", err)
	}
}

func TestPreloadedSkills(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(cwd, ".llamington", "skills")
	writeTestSkill(t, dir, "release", "name: release\ndescription: Cut a release.", "Tag it.")
	writeTestSkill(t, dir, "review", "name: review\ndescription: Review a diff.", "Look for bugs.")

	// A child whose allowlist keeps skill_load: catalogue plus the preload.
	b := newTestBridge()
	tools := b.setupSessionSkills(&session.Session{ID: "c1", CWD: cwd})
	a := agent.New(nil, agent.WithSystemPrompt("BASE"))
	if err := b.attachSkillAgent("c1", a, tools, []string{"release"}); err != nil {
		t.Fatal(err)
	}
	a.RestoreHistory([]agent.Message{{Role: agent.RoleUser, Content: "go"}})
	if sys := a.Messages()[0].Content; !strings.Contains(sys, "## Skills") || !strings.Contains(sys, "### Skill: release") {
		t.Fatalf("c1 prompt:\n%s", sys)
	}

	// An allowlist without skill_load: just the preloaded skill, no
	// catalogue (nothing to load more with) and no hints.
	b.setupSessionSkills(&session.Session{ID: "c2", CWD: cwd})
	a2 := agent.New(nil, agent.WithSystemPrompt("BASE"))
	if err := b.attachSkillAgent("c2", a2, []agent.Tool{{Name: "read"}}, []string{"review"}); err != nil {
		t.Fatal(err)
	}
	a2.RestoreHistory([]agent.Message{{Role: agent.RoleUser, Content: "go"}})
	if sys := a2.Messages()[0].Content; strings.Contains(sys, "## Skills") || !strings.Contains(sys, "### Skill: review") {
		t.Fatalf("c2 prompt:\n%s", sys)
	}
	if h := b.skillHintFunc("c2")(context.Background(), "cut a release with a tag please"); h != "" {
		t.Fatalf("c2 hint = %q", h)
	}

	// Same allowlist, nothing preloaded: skills dropped for the session.
	b.setupSessionSkills(&session.Session{ID: "c3", CWD: cwd})
	if err := b.attachSkillAgent("c3", agent.New(nil), []agent.Tool{{Name: "read"}}, nil); err != nil || b.sessionSkills("c3") != nil {
		t.Fatalf("c3: err=%v kept=%v", err, b.sessionSkills("c3") != nil)
	}

	// An unknown skill fails the setup, naming what exists.
	tools = b.setupSessionSkills(&session.Session{ID: "c4", CWD: cwd})
	if err := b.attachSkillAgent("c4", agent.New(nil), tools, []string{"nope"}); err == nil || !strings.Contains(err.Error(), "skills: release, review") {
		t.Fatalf("c4 err = %v", err)
	}
	// And so does asking for one where there are no skills at all.
	empty := t.TempDir()
	b.setupSessionSkills(&session.Session{ID: "c5", CWD: empty})
	t.Setenv("HOME", t.TempDir())
	if err := b.attachSkillAgent("c5", agent.New(nil), nil, []string{"release"}); err == nil {
		t.Fatal("c5: want an error")
	}
}
