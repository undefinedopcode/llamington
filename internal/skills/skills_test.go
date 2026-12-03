package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, dir, name, content string) {
	t.Helper()
	d := filepath.Join(dir, name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, FileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverPrecedenceAndParsing(t *testing.T) {
	project := filepath.Join(t.TempDir(), "skills")
	user := filepath.Join(t.TempDir(), "skills")
	writeSkill(t, project, "deploy", "---\nname: deploy\ndescription: Project deploy steps.\n---\n# Deploy\nRun make deploy.\n")
	writeSkill(t, user, "deploy", "---\nname: deploy\ndescription: User deploy steps.\n---\nbody\n")
	writeSkill(t, user, "atlantis", "---\nname: atlantis\ndescription: >\n  Drive terminals\n  in Rex.\nwhen:\n  env: [REX_BLOCK]\nkeywords: [tmux, split]\nuser-invocable: false\n---\nUse atlantis.\n")
	writeSkill(t, user, "broken", "no front matter here\n")
	writeSkill(t, user, "nodesc", "---\nname: nodesc\n---\nbody\n")
	if err := os.MkdirAll(filepath.Join(user, "synced", "x"), 0o755); err != nil { // not a skill dir
		t.Fatal(err)
	}

	list, errs := Discover([]string{project, user, filepath.Join(t.TempDir(), "missing")})
	if len(errs) != 2 {
		t.Fatalf("want 2 errors (broken, nodesc), got %v", errs)
	}
	if len(list) != 2 || list[0].Name != "atlantis" || list[1].Name != "deploy" {
		t.Fatalf("skills = %+v", list)
	}
	if list[1].Description != "Project deploy steps." {
		t.Fatalf("project skill should win, got %q", list[1].Description)
	}
	a := list[0]
	if a.Description != "Drive terminals in Rex." || a.UserInvocable || len(a.Keywords) != 2 || a.When.Env[0] != "REX_BLOCK" {
		t.Fatalf("atlantis = %+v", a)
	}
	body, err := a.Body()
	if err != nil || body != "Use atlantis." {
		t.Fatalf("body = %q, %v", body, err)
	}
}

func TestApplies(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "go.mod"), []byte("module x"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"REX_BLOCK": "block:1"}
	getenv := func(k string) string { return env[k] }

	cases := []struct {
		when Conditions
		want bool
	}{
		{Conditions{}, true},
		{Conditions{Env: []string{"REX_BLOCK"}}, true},
		{Conditions{Env: []string{"KITTY_WINDOW_ID"}}, false},
		{Conditions{Files: []string{"go.mod"}}, true},
		{Conditions{Files: []string{"package.json"}}, false},
		{Conditions{Env: []string{"NOPE"}, Files: []string{"*.mod"}}, true},
	}
	for i, c := range cases {
		if got := (Skill{When: c.when}).Applies(cwd, getenv); got != c.want {
			t.Errorf("case %d: Applies = %v, want %v", i, got, c.want)
		}
	}
}

func TestCatalogFitsBudget(t *testing.T) {
	mk := func(n int) []Skill {
		var list []Skill
		for i := 0; i < n; i++ {
			list = append(list, Skill{Name: fmt.Sprintf("skill%03d", i), Description: strings.Repeat("words ", 60)})
		}
		return list
	}
	// 40 long descriptions fit once shortened: every skill listed.
	cat := Catalog(mk(40), 3000)
	if len(cat) > 3000 || strings.Count(cat, "\n") != 40 || strings.Contains(cat, "not listed") {
		t.Fatalf("40 skills: %d chars, %d lines", len(cat), strings.Count(cat, "\n"))
	}
	// 120 don't fit even shortened: some listed, then a note.
	cat = Catalog(mk(120), 3000)
	if len(cat) > 3000+100 || !strings.Contains(cat, "more skills not listed") {
		t.Fatalf("120 skills: %d chars, note missing:\n%s", len(cat), cat)
	}
	if Catalog(nil, 3000) != "" {
		t.Fatal("empty list should give an empty catalog")
	}
}

func TestMatch(t *testing.T) {
	list := []Skill{
		{Name: "atlantis", Description: "Use the atlantis command line to work with terminals: open splits, run dev servers, read another terminal's output.", Keywords: []string{"tmux"}},
		{Name: "go-testing", Description: "How this project writes and runs Go tests, including table tests and golden files."},
		{Name: "release", Description: "Cut a release: bump the version, tag, write the changelog."},
	}
	m := NewMatcher(list)
	names := func(ss []Skill) string {
		var n []string
		for _, s := range ss {
			n = append(n, s.Name)
		}
		return strings.Join(n, ",")
	}
	if got := names(m.Match("start the dev server in a split terminal and watch its output", 3, nil)); got != "atlantis" {
		t.Errorf("dev server prompt: got %q", got)
	}
	if got := names(m.Match("the tests are failing, add a table test for the parser", 3, nil)); got != "go-testing" {
		t.Errorf("testing prompt: got %q", got)
	}
	if got := names(m.Match("hello, how are you?", 3, nil)); got != "" {
		t.Errorf("small talk: got %q", got)
	}
	if got := names(m.Match("use atlantis to open a split", 3, func(n string) bool { return n == "atlantis" })); got != "" {
		t.Errorf("loaded skill should be skipped: got %q", got)
	}
}
