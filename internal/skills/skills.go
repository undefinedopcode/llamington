// Package skills finds and describes agent skills: directories holding a
// SKILL.md whose YAML front matter names the skill and says when it applies,
// and whose body holds the instructions. It is the Agent Skills format other
// agents use (Claude Code's ~/.claude/skills, Codex's ~/.agents/skills), so
// skills installed for them work here too.
//
// Skills are disclosed progressively. The system prompt carries a catalogue
// of names and descriptions; a prompt that looks relevant to a skill gets a
// short hint naming it; and the agent loads a skill's full body only when it
// decides to (the skill_load tool), after which the body stays in the system
// prompt so compaction and truncation can't drop it.
package skills

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// FileName is the file that makes a directory a skill.
const FileName = "SKILL.md"

// Skill is one skill found on disk. Its body is read on demand (Body).
type Skill struct {
	Name        string
	Description string
	Dir         string // the skill's directory
	Path        string // its SKILL.md
	Source      string // the skills directory it came from, for display

	// Keywords add words the relevance hints match on, beyond the name and
	// description.
	Keywords []string
	// When limits where the skill is advertised. Empty means everywhere.
	When Conditions
	// UserInvocable says the user may run it as /name. Defaults to true.
	UserInvocable bool
}

// Conditions say where a skill applies. A skill with conditions is offered
// when any one of them holds; a skill without any is always offered.
type Conditions struct {
	// Env names environment variables; one being set (non-empty) is a match.
	// For example REX_BLOCK, set in every Rex terminal.
	Env []string `yaml:"env"`
	// Files are glob patterns relative to the working directory (such as
	// "go.mod" or "*.tf"); one matching an existing file is a match.
	Files []string `yaml:"files"`
}

// IsZero reports whether no conditions are set.
func (c Conditions) IsZero() bool { return len(c.Env) == 0 && len(c.Files) == 0 }

// frontMatter is the YAML header of a SKILL.md. name and description are the
// Agent Skills fields; when, keywords and user-invocable are llamington's,
// and other agents ignore them.
type frontMatter struct {
	Name          string     `yaml:"name"`
	Description   string     `yaml:"description"`
	When          Conditions `yaml:"when"`
	Keywords      []string   `yaml:"keywords"`
	UserInvocable *bool      `yaml:"user-invocable"`
}

// Dirs returns the directories searched for skills, most specific first:
// the project's own, then the user's, and for each llamington's directory
// before the ones shared with other agents. A skill name found in an
// earlier directory hides the same name in a later one.
func Dirs(cwd, home string) []string {
	var dirs []string
	if cwd != "" {
		dirs = append(dirs,
			filepath.Join(cwd, ".llamington", "skills"),
			filepath.Join(cwd, ".agents", "skills"),
			filepath.Join(cwd, ".claude", "skills"),
		)
	}
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".llamington", "skills"),
			filepath.Join(home, ".agents", "skills"),
			filepath.Join(home, ".claude", "skills"),
		)
	}
	return dirs
}

// Discover finds the skills in dirs: each <dir>/<name>/SKILL.md with a valid
// header. Unreadable directories and malformed skills are skipped (their
// errors are returned alongside, for logging). The result is sorted by name.
func Discover(dirs []string) ([]Skill, []error) {
	seen := map[string]bool{}
	var out []Skill
	var errs []error
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() && e.Type()&os.ModeSymlink == 0 {
				continue
			}
			skillDir := filepath.Join(dir, e.Name())
			path := filepath.Join(skillDir, FileName)
			if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
				continue
			}
			s, err := parseFile(path)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if seen[s.Name] {
				continue
			}
			seen[s.Name] = true
			s.Dir, s.Path, s.Source = skillDir, path, dir
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, errs
}

// parseFile reads a SKILL.md's header.
func parseFile(path string) (Skill, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Skill{}, err
	}
	header, _, ok := splitFrontMatter(data)
	if !ok {
		return Skill{}, fmt.Errorf("%s: no front matter (a --- block with name and description)", path)
	}
	var fm frontMatter
	if err := yaml.Unmarshal(header, &fm); err != nil {
		return Skill{}, fmt.Errorf("%s: front matter: %w", path, err)
	}
	fm.Name = strings.TrimSpace(fm.Name)
	fm.Description = strings.Join(strings.Fields(fm.Description), " ")
	if fm.Name == "" {
		fm.Name = filepath.Base(filepath.Dir(path))
	}
	if !validName(fm.Name) {
		return Skill{}, fmt.Errorf("%s: skill name %q must be letters, digits, '-', '_' or ':'", path, fm.Name)
	}
	if fm.Description == "" {
		return Skill{}, fmt.Errorf("%s: description is required", path)
	}
	s := Skill{
		Name:          fm.Name,
		Description:   fm.Description,
		Keywords:      fm.Keywords,
		When:          fm.When,
		UserInvocable: fm.UserInvocable == nil || *fm.UserInvocable,
	}
	return s, nil
}

func validName(n string) bool {
	if n == "" || len(n) > 64 {
		return false
	}
	for _, r := range n {
		if !(r == '-' || r == '_' || r == ':' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// splitFrontMatter splits a SKILL.md into its YAML header and body.
func splitFrontMatter(data []byte) (header, body []byte, ok bool) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), len(data)+1)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "---" {
		return nil, nil, false
	}
	offset := len(sc.Bytes()) + 1
	var h bytes.Buffer
	for sc.Scan() {
		line := sc.Bytes()
		offset += len(line) + 1
		if strings.TrimSpace(string(line)) == "---" {
			if offset > len(data) {
				offset = len(data)
			}
			return h.Bytes(), data[offset:], true
		}
		h.Write(line)
		h.WriteByte('\n')
	}
	return nil, nil, false
}

// Body reads the skill's instructions: SKILL.md without its header.
func (s Skill) Body() (string, error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return "", err
	}
	_, body, ok := splitFrontMatter(data)
	if !ok {
		return "", fmt.Errorf("%s: no front matter", s.Path)
	}
	return strings.TrimSpace(string(body)), nil
}

// Files lists the other files in the skill's directory (scripts, templates,
// references the body mentions), relative to it, up to max entries.
func (s Skill) Files(max int) []string {
	var out []string
	_ = filepath.WalkDir(s.Dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || len(out) >= max {
			return filepath.SkipDir
		}
		if d.IsDir() {
			if p != s.Dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if p == s.Path || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if rel, err := filepath.Rel(s.Dir, p); err == nil {
			out = append(out, rel)
		}
		return nil
	})
	return out
}

// Applies reports whether s's conditions hold in cwd with the environment
// lookup getenv.
func (s Skill) Applies(cwd string, getenv func(string) string) bool {
	if s.When.IsZero() {
		return true
	}
	for _, name := range s.When.Env {
		if getenv(name) != "" {
			return true
		}
	}
	if cwd != "" {
		for _, pat := range s.When.Files {
			if matches, err := filepath.Glob(filepath.Join(cwd, pat)); err == nil && len(matches) > 0 {
				return true
			}
		}
	}
	return false
}

// Applicable filters skills to those whose conditions hold.
func Applicable(all []Skill, cwd string, getenv func(string) string) []Skill {
	var out []Skill
	for _, s := range all {
		if s.Applies(cwd, getenv) {
			out = append(out, s)
		}
	}
	return out
}

// Catalog renders the system prompt's list of skills, one line each, within
// maxChars (descriptions are shortened first, then skills left out, with a
// note saying how many). Empty when there are none.
func Catalog(list []Skill, maxChars int) string {
	if len(list) == 0 {
		return ""
	}
	descMax := 240
	for {
		var b strings.Builder
		shown := 0
		for _, s := range list {
			line := "- " + s.Name + ": " + shorten(s.Description, descMax) + "\n"
			if maxChars > 0 && b.Len()+len(line) > maxChars {
				break
			}
			b.WriteString(line)
			shown++
		}
		if shown == len(list) || descMax <= 80 {
			if shown < len(list) {
				fmt.Fprintf(&b, "- (%d more skills not listed; skill_load takes any skill name)\n", len(list)-shown)
			}
			return b.String()
		}
		descMax -= 60
	}
}

func shorten(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max - 1
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return strings.TrimSpace(s[:cut]) + "…"
}
