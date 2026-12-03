package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/session"
)

// skillInvocation handles a "/name request" prompt where name is a skill: it
// loads the skill and returns the prompt to run in its place. ok is false
// when the line isn't a skill invocation (a built-in command, or no skill of
// that name); err when it names a skill that can't be run.
func (s *server) skillInvocation(ctx context.Context, sess *session.Session, text string) (prompt string, ok bool, err error) {
	line := strings.TrimPrefix(strings.TrimSpace(text), "/")
	name, rest, _ := strings.Cut(line, " ")
	if nl := strings.IndexByte(name, '\n'); nl >= 0 {
		name, rest = name[:nl], name[nl+1:]+" "+rest
	}
	rest = strings.TrimSpace(rest)
	if name == "" || isBuiltinCommand(name) {
		return "", false, nil
	}
	if _, found, err := s.bridge.UserSkill(sess.ID, name); !found {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	sk, _, err := s.bridge.LoadSkill(sess.ID, name)
	if err != nil {
		return "", false, err
	}
	s.recordSkillCall(ctx, sess.ID, "skill_load", sk.Name, fmt.Sprintf("Loaded skill %s (run by the user as /%s).", sk.Name, sk.Name))

	note := fmt.Sprintf("[I ran /%s, so the %s skill is loaded: its instructions are in your system prompt under \"Active skills\".", sk.Name, sk.Name)
	if rest == "" {
		return note + " Follow them now.]", true, nil
	}
	return note + " Follow them for this request.]\n\n" + rest, true, nil
}

// skillsCommand runs /skills [load <name>|unload <name>|reload].
func (s *server) skillsCommand(ctx context.Context, sess *session.Session, args []string) string {
	if len(args) == 0 {
		return s.bridge.SkillsReport(sess.ID)
	}
	sub := args[0]
	name := strings.Join(args[1:], " ")
	switch sub {
	case "load":
		if name == "" {
			return "Usage: /skills load <name>"
		}
		sk, already, err := s.bridge.LoadSkill(sess.ID, name)
		if err != nil {
			return err.Error()
		}
		if already {
			return fmt.Sprintf("Skill %s is already loaded.", sk.Name)
		}
		s.recordSkillCall(ctx, sess.ID, "skill_load", sk.Name, fmt.Sprintf("Loaded skill %s (by the user with /skills load).", sk.Name))
		return fmt.Sprintf("Loaded skill %s. Its instructions are in the system prompt from the next message on.", sk.Name)
	case "unload":
		if name == "" {
			return "Usage: /skills unload <name>"
		}
		removed, err := s.bridge.UnloadSkill(sess.ID, name)
		if err != nil {
			return err.Error()
		}
		if !removed {
			return fmt.Sprintf("Skill %s was not loaded.", name)
		}
		s.recordSkillCall(ctx, sess.ID, "skill_unload", name, fmt.Sprintf("Unloaded skill %s (by the user with /skills unload).", name))
		return fmt.Sprintf("Unloaded skill %s.", name)
	case "reload":
		msg, err := s.bridge.ReloadSkills(sess.ID)
		if err != nil {
			return err.Error()
		}
		return msg
	}
	return "Usage: /skills [load <name>|unload <name>|reload]"
}

// recordSkillCall reports a skill load or unload the user made as a
// completed tool call. The client shows it like the agent's own skill_load,
// and the transcript keeps it, so resuming the session replays it.
func (s *server) recordSkillCall(ctx context.Context, sessionID, tool, name, output string) {
	input, _ := json.Marshal(map[string]string{"name": name})
	out, _ := json.Marshal(map[string]string{"text": output})
	s.bridge.SendToolCallUpdate(ctx, sessionID, acp.ToolCallUpdate{
		ToolCallID: fmt.Sprintf("user_%s_%d", tool, time.Now().UnixNano()),
		Title:      tool,
		Kind:       agent.GetToolKindFromName(tool),
		Status:     acp.ToolStatusCompleted,
		RawInput:   input,
		RawOutput:  out,
		Content: []acp.ToolCallContent{{
			Type:    "content",
			Content: &acp.ContentBlock{Type: "text", Text: output},
		}},
	})
}
