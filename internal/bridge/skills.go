package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/session"
	"github.com/undefinedopcode/ollama-acp/internal/skills"
)

// Skills in a session.
//
// The system prompt ends with a suffix (agent.SetSystemPromptSuffix) holding
// a catalogue of the skills that apply here, and the full instructions of
// each skill the agent has loaded with skill_load. Keeping loaded skills in
// the system message rather than the conversation is what lets them survive
// compaction and truncation; the cost is that loading one changes the system
// prompt, which invalidates the provider's prompt cache once.
//
// Each prompt is also matched against the catalogue by shared words (no
// embedding model needed), and skills that look relevant are named in a
// short hint in front of it, since small models tend to overlook the
// catalogue.

const (
	skillCatalogMaxChars = 4000  // the catalogue's share of the system prompt
	skillBodyMaxChars    = 24000 // one skill's instructions
	skillActiveMaxChars  = 48000 // all loaded skills together
	skillHintMax         = 2     // skills named in one hint
	skillHintCooldown    = 6     // prompts before a hinted skill is hinted again
	skillFilesMax        = 40    // files listed by skill_load
)

// sessionSkills is one session's skills.
type sessionSkills struct {
	mu      sync.Mutex
	cwd     string
	all     []skills.Skill // every skill found; skill_load accepts any
	offered []skills.Skill // those whose conditions hold: the catalogue
	matcher *skills.Matcher
	loaded  []loadedSkill
	agent   *agent.Agent
	// noCatalog leaves the catalogue and hints out: the session can't load
	// skills itself (skill_load was filtered out), only start with some.
	noCatalog bool

	prompts    int            // prompts seen, for the hint cooldown
	lastHinted map[string]int // skill -> prompt it was last hinted on
}

type loadedSkill struct {
	skill skills.Skill
	body  string
}

// discoverSkills finds the skills for a session in cwd.
func discoverSkills(cwd string) *sessionSkills {
	home, _ := os.UserHomeDir()
	all, errs := skills.Discover(skills.Dirs(cwd, home))
	for _, err := range errs {
		slog.Warn("skipping skill", "error", err)
	}
	offered := skills.Applicable(all, cwd, os.Getenv)
	return &sessionSkills{
		cwd:        cwd,
		all:        all,
		offered:    offered,
		matcher:    skills.NewMatcher(offered),
		lastHinted: map[string]int{},
	}
}

// setupSessionSkills discovers a session's skills and returns its skill
// tools, or nil when there are no skills.
func (b *Bridge) setupSessionSkills(sess *session.Session) []agent.Tool {
	ss := discoverSkills(sess.CWD)
	if len(ss.all) == 0 {
		return nil
	}
	b.skillMu.Lock()
	if b.skillStates == nil {
		b.skillStates = map[string]*sessionSkills{}
	}
	b.skillStates[sess.ID] = ss
	b.skillMu.Unlock()
	slog.Debug("skills found", "session", sess.ID, "all", len(ss.all), "offered", len(ss.offered))
	return []agent.Tool{b.createSkillLoadTool(sess.ID), b.createSkillUnloadTool(sess.ID)}
}

func (b *Bridge) sessionSkills(sessionID string) *sessionSkills {
	b.skillMu.Lock()
	defer b.skillMu.Unlock()
	return b.skillStates[sessionID]
}

// attachSkillAgent gives a session's skills its agent, once the agent
// exists, loads the skills it starts with (preload, for subagents and
// workflow steps) and writes the catalogue into its system prompt. When
// skill_load didn't survive tool filtering (an allowlist without it), there
// is no catalogue: the session keeps only its preloaded skills, or none.
func (b *Bridge) attachSkillAgent(sessionID string, a *agent.Agent, tools []agent.Tool, preload []string) error {
	ss := b.sessionSkills(sessionID)
	if ss == nil {
		if len(preload) > 0 {
			return fmt.Errorf("no skill named %q: no skills were found for this session", preload[0])
		}
		return nil
	}
	usable := false
	for _, t := range tools {
		if t.Name == "skill_load" {
			usable = true
			break
		}
	}
	if !usable && len(preload) == 0 {
		b.skillMu.Lock()
		delete(b.skillStates, sessionID)
		b.skillMu.Unlock()
		return nil
	}
	ss.mu.Lock()
	ss.agent = a
	ss.noCatalog = !usable
	ss.mu.Unlock()
	for _, name := range preload {
		if _, _, err := ss.load(name); err != nil {
			return err
		}
	}
	ss.syncPrompt()
	return nil
}

func (b *Bridge) cleanupSessionSkills(sessionID string) {
	b.skillMu.Lock()
	delete(b.skillStates, sessionID)
	b.skillMu.Unlock()
}

// skillHintFunc returns the per-prompt hint function for a session.
func (b *Bridge) skillHintFunc(sessionID string) agent.PromptHintFunc {
	return func(_ context.Context, prompt string) string {
		ss := b.sessionSkills(sessionID)
		if ss == nil {
			return ""
		}
		return ss.hint(prompt)
	}
}

// suffix renders the system prompt suffix: the catalogue, then each loaded
// skill's instructions. Called with ss.mu held.
func (ss *sessionSkills) suffix() string {
	var b strings.Builder
	if cat := skills.Catalog(ss.offered, skillCatalogMaxChars); cat != "" && !ss.noCatalog {
		b.WriteString("## Skills\n")
		b.WriteString("Skills are instructions for particular tasks, kept out of the prompt until needed. ")
		b.WriteString("When a task matches a skill's description, load it with `skill_load` before starting, and follow it. ")
		b.WriteString("A loaded skill stays loaded for the rest of the session.\n\n")
		b.WriteString(cat)
	}
	if len(ss.loaded) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## Active skills\n")
		b.WriteString("You loaded these skills earlier in this session. Their instructions still apply.\n")
		for _, l := range ss.loaded {
			fmt.Fprintf(&b, "\n### Skill: %s\n(from %s)\n\n%s\n", l.skill.Name, l.skill.Dir, l.body)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// syncPrompt writes the suffix into the agent's system prompt.
func (ss *sessionSkills) syncPrompt() {
	ss.mu.Lock()
	a, suffix := ss.agent, ss.suffix()
	ss.mu.Unlock()
	if a != nil {
		a.SetSystemPromptSuffix(suffix)
	}
}

// find looks a skill up by name, ignoring case.
func (ss *sessionSkills) find(name string) (skills.Skill, bool) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "/")
	for _, s := range ss.all {
		if strings.EqualFold(s.Name, name) {
			return s, true
		}
	}
	return skills.Skill{}, false
}

func (ss *sessionSkills) isLoaded(name string) bool {
	for _, l := range ss.loaded {
		if l.skill.Name == name {
			return true
		}
	}
	return false
}

func (ss *sessionSkills) names(list []skills.Skill) string {
	var n []string
	for _, s := range list {
		n = append(n, s.Name)
	}
	return strings.Join(n, ", ")
}

// load loads a skill into the system prompt. already reports a skill that
// was loaded before.
func (ss *sessionSkills) load(name string) (s skills.Skill, already bool, err error) {
	ss.mu.Lock()
	s, ok := ss.find(name)
	if !ok {
		avail := ss.names(ss.all)
		ss.mu.Unlock()
		return s, false, fmt.Errorf("no skill named %q (skills: %s)", name, avail)
	}
	if ss.isLoaded(s.Name) {
		ss.mu.Unlock()
		return s, true, nil
	}
	ss.mu.Unlock()

	body, err := s.Body()
	if err != nil {
		return s, false, fmt.Errorf("reading skill %s: %w", s.Name, err)
	}
	if len(body) > skillBodyMaxChars {
		body = body[:skillBodyMaxChars] + fmt.Sprintf("\n\n[Skill truncated at %d characters; read the rest from %s]", skillBodyMaxChars, s.Path)
	}

	ss.mu.Lock()
	total := len(body)
	for _, l := range ss.loaded {
		total += len(l.body)
	}
	if total > skillActiveMaxChars {
		loaded := make([]skills.Skill, 0, len(ss.loaded))
		for _, l := range ss.loaded {
			loaded = append(loaded, l.skill)
		}
		ss.mu.Unlock()
		return s, false, fmt.Errorf("loading %s would put %d characters of skills in the prompt (limit %d); unload one first with skill_unload (loaded: %s)",
			s.Name, total, skillActiveMaxChars, ss.names(loaded))
	}
	if !ss.isLoaded(s.Name) {
		ss.loaded = append(ss.loaded, loadedSkill{skill: s, body: body})
	}
	ss.mu.Unlock()
	ss.syncPrompt()
	return s, false, nil
}

// unload drops a loaded skill from the system prompt.
func (ss *sessionSkills) unload(name string) (bool, error) {
	ss.mu.Lock()
	s, ok := ss.find(name)
	if !ok {
		ss.mu.Unlock()
		return false, fmt.Errorf("no skill named %q", name)
	}
	removed := false
	for i, l := range ss.loaded {
		if l.skill.Name == s.Name {
			ss.loaded = append(ss.loaded[:i], ss.loaded[i+1:]...)
			removed = true
			break
		}
	}
	ss.mu.Unlock()
	if removed {
		ss.syncPrompt()
	}
	return removed, nil
}

// hint names the skills that look relevant to prompt and aren't loaded or
// recently hinted. Empty when there are none.
func (ss *sessionSkills) hint(prompt string) string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	ss.prompts++
	if ss.noCatalog || len(strings.TrimSpace(prompt)) < 12 {
		return ""
	}
	skip := func(name string) bool {
		if ss.isLoaded(name) {
			return true
		}
		last, ok := ss.lastHinted[name]
		return ok && ss.prompts-last < skillHintCooldown
	}
	matched := ss.matcher.Match(prompt, skillHintMax, skip)
	if len(matched) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<skill_hints>\nThese skills look relevant to this request. If one fits, load it with skill_load before starting:\n")
	for _, s := range matched {
		ss.lastHinted[s.Name] = ss.prompts
		fmt.Fprintf(&b, "- %s: %s\n", s.Name, shortDesc(s.Description, 200))
	}
	b.WriteString("</skill_hints>")
	return b.String()
}

// RestoreSkills reloads skills a resumed session had loaded, by name, in
// order. Skills that no longer exist or don't fit are skipped.
func (b *Bridge) RestoreSkills(sessionID string, names []string) {
	ss := b.sessionSkills(sessionID)
	if ss == nil {
		return
	}
	for _, name := range names {
		if _, _, err := ss.load(name); err != nil {
			slog.Warn("could not restore skill", "session", sessionID, "skill", name, "error", err)
		}
	}
}

// LoadedSkillsFromHistory replays the skill_load and skill_unload calls in a
// restored conversation and returns the skills left loaded, in load order.
func LoadedSkillsFromHistory(msgs []agent.Message) []string {
	var order []string
	for _, m := range msgs {
		for _, tc := range m.ToolCalls {
			if tc.Name != "skill_load" && tc.Name != "skill_unload" {
				continue
			}
			var args struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(tc.Args, &args) != nil || args.Name == "" {
				continue
			}
			name := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(args.Name), "/"))
			kept := order[:0]
			for _, n := range order {
				if n != name {
					kept = append(kept, n)
				}
			}
			order = kept
			if tc.Name == "skill_load" {
				order = append(order, name)
			}
		}
	}
	return order
}

func (b *Bridge) createSkillLoadTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "skill_load",
		Description: "Load a skill (listed under Skills in the system prompt) to get its full instructions. Load one when a task matches its description, before starting the task. It stays loaded for the rest of the session.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"name": {"type": "string", "description": "The skill's name, as listed under Skills"}
			},
			"required": ["name"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			name, _ := args["name"].(string)
			ss := b.sessionSkills(sessionID)
			if ss == nil {
				return "", fmt.Errorf("no skills are available in this session")
			}
			s, already, err := ss.load(name)
			if err != nil {
				return "", err
			}
			var out strings.Builder
			if already {
				fmt.Fprintf(&out, "Skill %s is already loaded: its instructions are in your system prompt under \"Active skills\".\n", s.Name)
			} else {
				fmt.Fprintf(&out, "Loaded skill %s. Its instructions are now in your system prompt under \"Active skills\" (\"### Skill: %s\") and stay there for the rest of the session. Read them now and follow them for this task.\n", s.Name, s.Name)
			}
			fmt.Fprintf(&out, "\nSkill directory: %s\n", s.Dir)
			if files := s.Files(skillFilesMax); len(files) > 0 {
				out.WriteString("Files in it (paths relative to the skill directory; read them when the instructions refer to them):\n")
				for _, f := range files {
					fmt.Fprintf(&out, "- %s\n", f)
				}
			}
			return out.String(), nil
		},
	}
}

func (b *Bridge) createSkillUnloadTool(sessionID string) agent.Tool {
	return agent.Tool{
		Name:        "skill_unload",
		Description: "Unload a skill loaded earlier with skill_load, removing its instructions from the system prompt. Use it when the skill no longer applies or to make room for another.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"name": {"type": "string", "description": "The skill's name"}
			},
			"required": ["name"]
		}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			name, _ := args["name"].(string)
			ss := b.sessionSkills(sessionID)
			if ss == nil {
				return "", fmt.Errorf("no skills are available in this session")
			}
			removed, err := ss.unload(name)
			if err != nil {
				return "", err
			}
			if !removed {
				return fmt.Sprintf("Skill %s was not loaded.", name), nil
			}
			return fmt.Sprintf("Unloaded skill %s.", name), nil
		},
	}
}

// ErrNoSkills is returned for skill operations in a session without skills.
var ErrNoSkills = fmt.Errorf("no skills in this session (put SKILL.md directories in .llamington/skills, .agents/skills or .claude/skills, then start a new session)")

// SkillCommands returns a slash command for each user-invocable skill that
// applies in the session, for clients to offer alongside the built-in ones.
func (b *Bridge) SkillCommands(sessionID string) []acp.SlashCommand {
	ss := b.sessionSkills(sessionID)
	if ss == nil {
		return nil
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	var out []acp.SlashCommand
	for _, s := range ss.offered {
		if !s.UserInvocable {
			continue
		}
		out = append(out, acp.SlashCommand{
			Name:        s.Name,
			Description: "Skill: " + shortDesc(s.Description, 100),
			Args:        "[request]",
		})
	}
	return out
}

// UserSkill looks up a skill the user may run as /name. found reports
// whether a skill has that name at all; err says why it can't be run.
func (b *Bridge) UserSkill(sessionID, name string) (s skills.Skill, found bool, err error) {
	ss := b.sessionSkills(sessionID)
	if ss == nil {
		return s, false, nil
	}
	ss.mu.Lock()
	s, found = ss.find(name)
	ss.mu.Unlock()
	if found && !s.UserInvocable {
		return s, true, fmt.Errorf("skill %s is marked user-invocable: false; only the agent loads it", s.Name)
	}
	return s, found, nil
}

// LoadSkill loads a skill at the user's request (/name, /skills load).
func (b *Bridge) LoadSkill(sessionID, name string) (s skills.Skill, already bool, err error) {
	ss := b.sessionSkills(sessionID)
	if ss == nil {
		return s, false, ErrNoSkills
	}
	return ss.load(name)
}

// UnloadSkill unloads a skill at the user's request (/skills unload).
func (b *Bridge) UnloadSkill(sessionID, name string) (bool, error) {
	ss := b.sessionSkills(sessionID)
	if ss == nil {
		return false, ErrNoSkills
	}
	return ss.unload(name)
}

// ReloadSkills finds the session's skills again, picking up added, changed
// and removed ones. Loaded skills are read again, and dropped if they are
// gone.
func (b *Bridge) ReloadSkills(sessionID string) (string, error) {
	ss := b.sessionSkills(sessionID)
	if ss == nil {
		return "", ErrNoSkills
	}
	fresh := discoverSkills(ss.cwd)
	ss.mu.Lock()
	before := len(ss.all)
	ss.all, ss.offered, ss.matcher = fresh.all, fresh.offered, fresh.matcher
	var names []string
	for _, l := range ss.loaded {
		names = append(names, l.skill.Name)
	}
	ss.loaded = nil
	ss.mu.Unlock()
	var dropped []string
	for _, n := range names {
		if _, _, err := ss.load(n); err != nil {
			dropped = append(dropped, n)
		}
	}
	ss.syncPrompt()
	msg := fmt.Sprintf("Skills reloaded: %d found (was %d), %d offered here.", len(fresh.all), before, len(fresh.offered))
	if len(dropped) > 0 {
		msg += " No longer loaded: " + strings.Join(dropped, ", ") + "."
	}
	return msg, nil
}

// SkillsReport describes the session's skills for /skills.
func (b *Bridge) SkillsReport(sessionID string) string {
	ss := b.sessionSkills(sessionID)
	if ss == nil {
		return "No skills in this session.\nSkills are directories with a SKILL.md, in .llamington/skills, .agents/skills or .claude/skills (in the project or your home directory)."
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	offered := map[string]bool{}
	for _, s := range ss.offered {
		offered[s.Name] = true
	}
	var b2 strings.Builder
	fmt.Fprintf(&b2, "Skills (%d):\n", len(ss.all))
	for _, s := range ss.all {
		var tags []string
		if ss.isLoaded(s.Name) {
			tags = append(tags, "loaded")
		}
		if !offered[s.Name] {
			tags = append(tags, "not offered here: "+conditionText(s.When))
		}
		if s.UserInvocable {
			tags = append(tags, "/"+s.Name)
		}
		fmt.Fprintf(&b2, "  %s", s.Name)
		if len(tags) > 0 {
			fmt.Fprintf(&b2, "  [%s]", strings.Join(tags, "; "))
		}
		fmt.Fprintf(&b2, "\n    %s\n    %s\n", shortDesc(s.Description, 160), s.Path)
	}
	b2.WriteString("\n/skills load <name> · /skills unload <name> · /skills reload")
	return b2.String()
}

func conditionText(c skills.Conditions) string {
	var parts []string
	for _, e := range c.Env {
		parts = append(parts, "$"+e+" set")
	}
	for _, f := range c.Files {
		parts = append(parts, f+" present")
	}
	return "needs " + strings.Join(parts, " or ")
}

func shortDesc(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return strings.TrimSpace(string(r[:max-1])) + "…"
}
