package core

import (
	"context"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/config"
)

// Built-in commands and names that aren't skills are not skill invocations,
// so they reach the slash interpreter as before.
func TestSkillInvocationPassesThrough(t *testing.T) {
	s := newDetectServer(t, config.DefaultConfig())
	for _, line := range []string{"/help", "/skills", "/compact now", "/not-a-skill do it", "/"} {
		if _, ok, err := s.skillInvocation(context.Background(), newTestSession(), line); ok || err != nil {
			t.Errorf("%q: ok=%v err=%v", line, ok, err)
		}
	}
}

func TestSlashSkillsWithoutSkills(t *testing.T) {
	s := newDetectServer(t, config.DefaultConfig())
	out, _ := s.slashResult(context.Background(), newTestSession(), "/skills")
	if !strings.HasPrefix(out, "No skills in this session.") {
		t.Fatalf("/skills = %q", out)
	}
	out, _ = s.slashResult(context.Background(), newTestSession(), "/skills load x")
	if !strings.Contains(out, "no skills in this session") {
		t.Fatalf("/skills load = %q", out)
	}
	out, _ = s.slashResult(context.Background(), newTestSession(), "/skills frob")
	if !strings.HasPrefix(out, "Usage: /skills") {
		t.Fatalf("/skills frob = %q", out)
	}
}
