package llamington

import (
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

func TestLoadCommands_EmptyDirs(t *testing.T) {
	commands := LoadCommands("/nonexistent/global", "/nonexistent/project")
	if len(commands) != 0 {
		t.Errorf("expected 0 commands from nonexistent dirs, got %d", len(commands))
	}
}

func TestLoadCommands_SingleDir(t *testing.T) {
	dir := t.TempDir()
	content := "# Review changes\n\nCheck all pending changes.\n"
	if err := os.WriteFile(filepath.Join(dir, "review.md"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	commands := LoadCommands(dir, "/nonexistent")
	if len(commands) != 1 {
		t.Fatalf("expected 1 command, got %d", len(commands))
	}
	if commands[0].Name != "review" {
		t.Errorf("expected name 'review', got %q", commands[0].Name)
	}
	if commands[0].Description != "Review changes" {
		t.Errorf("expected description 'Review changes', got %q", commands[0].Description)
	}
	if commands[0].Content != content {
		t.Errorf("expected full content, got %q", commands[0].Content)
	}
}

func TestLoadCommands_ProjectOverridesGlobal(t *testing.T) {
	globalDir := t.TempDir()
	projectDir := t.TempDir()

	globalContent := "# Global version\n\nGlobal instructions.\n"
	projectContent := "# Project version\n\nProject-specific instructions.\n"

	if err := os.WriteFile(filepath.Join(globalDir, "deploy.md"), []byte(globalContent), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "deploy.md"), []byte(projectContent), 0644); err != nil {
		t.Fatal(err)
	}

	commands := LoadCommands(globalDir, projectDir)
	if len(commands) != 1 {
		t.Fatalf("expected 1 command (project overrides global), got %d", len(commands))
	}
	if commands[0].Description != "Project version" {
		t.Errorf("expected project override, got description %q", commands[0].Description)
	}
	if commands[0].Content != projectContent {
		t.Errorf("expected project content, got %q", commands[0].Content)
	}
}

func TestLoadCommands_MergesGlobalAndProject(t *testing.T) {
	globalDir := t.TempDir()
	projectDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(globalDir, "global-cmd.md"), []byte("# Global command\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "project-cmd.md"), []byte("# Project command\n"), 0644); err != nil {
		t.Fatal(err)
	}

	commands := LoadCommands(globalDir, projectDir)
	if len(commands) != 2 {
		t.Fatalf("expected 2 commands, got %d", len(commands))
	}

	sort.Slice(commands, func(i, j int) bool { return commands[i].Name < commands[j].Name })
	if commands[0].Name != "global-cmd" {
		t.Errorf("expected 'global-cmd', got %q", commands[0].Name)
	}
	if commands[1].Name != "project-cmd" {
		t.Errorf("expected 'project-cmd', got %q", commands[1].Name)
	}
}

func TestLoadCommands_IgnoresNonMD(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not a command"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmd.md"), []byte("# A command\n"), 0644); err != nil {
		t.Fatal(err)
	}

	commands := LoadCommands(dir, "/nonexistent")
	if len(commands) != 1 {
		t.Fatalf("expected 1 command (ignoring .txt), got %d", len(commands))
	}
	if commands[0].Name != "cmd" {
		t.Errorf("expected 'cmd', got %q", commands[0].Name)
	}
}

func TestParseCommandMeta(t *testing.T) {
	tests := []struct {
		name        string
		content     string
		wantArgs    string
		wantContent string
	}{
		{
			"no args line",
			"# My Command\n\nDo something.\n",
			"",
			"# My Command\n\nDo something.\n",
		},
		{
			"args line after heading",
			"# Plan changes\nargs: [description]\n\nPlan: {{args}}\n",
			"[description]",
			"# Plan changes\n\nPlan: {{args}}\n",
		},
		{
			"args line with blank line between",
			"# Plan changes\n\nargs: <task>\n\nDo {{args}}.\n",
			"<task>",
			"# Plan changes\n\n\nDo {{args}}.\n",
		},
		{
			"args line case insensitive",
			"# Cmd\nArgs: [thing]\n\nBody.\n",
			"[thing]",
			"# Cmd\n\nBody.\n",
		},
		{
			"non-args line after heading",
			"# Cmd\nThis is body text.\n",
			"",
			"# Cmd\nThis is body text.\n",
		},
		{
			"no heading at all",
			"Just some text.\nargs: foo\n",
			"",
			"Just some text.\nargs: foo\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotArgs, gotContent := parseCommandMeta(tt.content)
			if gotArgs != tt.wantArgs {
				t.Errorf("args = %q, want %q", gotArgs, tt.wantArgs)
			}
			if gotContent != tt.wantContent {
				t.Errorf("content = %q, want %q", gotContent, tt.wantContent)
			}
		})
	}
}

func TestLoadCommands_WithArgs(t *testing.T) {
	dir := t.TempDir()
	content := "# Plan changes\nargs: [description of change]\n\nPlan the following: {{args}}\n"
	if err := os.WriteFile(filepath.Join(dir, "plan.md"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	commands := LoadCommands(dir, "/nonexistent")
	if len(commands) != 1 {
		t.Fatalf("expected 1 command, got %d", len(commands))
	}
	if commands[0].Args != "[description of change]" {
		t.Errorf("expected args '[description of change]', got %q", commands[0].Args)
	}
	if commands[0].Description != "Plan changes" {
		t.Errorf("expected description 'Plan changes', got %q", commands[0].Description)
	}
	// Content should have the args: line stripped
	expectedContent := "# Plan changes\n\nPlan the following: {{args}}\n"
	if commands[0].Content != expectedContent {
		t.Errorf("expected content %q, got %q", expectedContent, commands[0].Content)
	}
}

func TestExtractHeading(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"standard heading", "# My Command\n\nSome body text.", "My Command"},
		{"heading with slash", "# /deploy-all\n\nDeploy everything.", "deploy-all"},
		{"no heading", "Just some text\nwithout a heading.", ""},
		{"heading not first line", "Some preamble\n# Actual Heading\nMore text.", "Actual Heading"},
		{"multiple headings", "# First\n## Second\n# Third", "First"},
		{"h2 not matched", "## Not h1\n# Actual h1", "Actual h1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractHeading(tt.content)
			if got != tt.want {
				t.Errorf("extractHeading() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractJSONField(t *testing.T) {
	tests := []struct {
		name    string
		jsonStr string
		field   string
		want    string
	}{
		{
			name:    "simple string",
			jsonStr: `{"file_path": "main.go", "old_string": "hello", "new_string": "world"}`,
			field:   "file_path",
			want:    "main.go",
		},
		{
			name:    "string with escaped quotes",
			jsonStr: `{"old_string": "some \"quoted\" text", "new_string": "other text"}`,
			field:   "old_string",
			want:    `some "quoted" text`,
		},
		{
			name:    "new_string with escaped quotes",
			jsonStr: `{"old_string": "old", "new_string": "some \"quoted\" text"}`,
			field:   "new_string",
			want:    `some "quoted" text`,
		},
		{
			name:    "multiline string with newlines",
			jsonStr: `{"old_string": "line1\nline2\nline3", "new_string": "single"}`,
			field:   "old_string",
			want:    "line1\nline2\nline3",
		},
		{
			name:    "string with backslashes",
			jsonStr: `{"old_string": "path\\to\\file", "new_string": "other"}`,
			field:   "old_string",
			want:    `path\to\file`,
		},
		{
			name:    "complex edit with code containing quotes",
			jsonStr: `{"file_path": "test.go", "old_string": "fmt.Println(\"hello\")", "new_string": "fmt.Println(\"world\")"}`,
			field:   "old_string",
			want:    `fmt.Println("hello")`,
		},
		{
			name:    "complex edit new_string with quotes",
			jsonStr: `{"file_path": "test.go", "old_string": "old", "new_string": "fmt.Println(\"world\")"}`,
			field:   "new_string",
			want:    `fmt.Println("world")`,
		},
		{
			name:    "field with space after colon",
			jsonStr: `{"file_path": "main.go", "old_string": "hello"}`,
			field:   "file_path",
			want:    "main.go",
		},
		{
			name:    "field without space after colon",
			jsonStr: `{"file_path":"main.go","old_string":"hello"}`,
			field:   "old_string",
			want:    "hello",
		},
		{
			name:    "empty string value",
			jsonStr: `{"old_string": "", "new_string": "something"}`,
			field:   "old_string",
			want:    "",
		},
		{
			name:    "field not present",
			jsonStr: `{"file_path": "main.go"}`,
			field:   "missing",
			want:    "",
		},
		{
			name:    "string with tabs",
			jsonStr: `{"old_string": "col1\tcol2", "new_string": "other"}`,
			field:   "old_string",
			want:    "col1\tcol2",
		},
		{
			name:    "string with mixed escapes",
			jsonStr: `{"old_string": "line1\n\t\"quoted\"\nline3", "new_string": "simple"}`,
			field:   "old_string",
			want:    "line1\n\t\"quoted\"\nline3",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractJSONField(tt.jsonStr, tt.field)
			if got != tt.want {
				t.Errorf("extractJSONField() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestHandleClientCommand_PlainTextPassesThrough pins the regression that
// forced the revert of 8c8432b: handleClientCommand runs on every submitted
// line, so ordinary chat text must fall straight through to the model. It
// previously reached the unknown-command rejection and was swallowed, which
// broke chat input entirely ("Hi" answered with "Unknown command").
func TestHandleClientCommand_PlainTextPassesThrough(t *testing.T) {
	cases := []string{
		"Hi",
		"what does this function do?",
		"",          // empty submit
		"tasks",     // a client command's name, unprefixed
		"deploy me", // a custom command's name, unprefixed
	}
	for _, text := range cases {
		m := &Model{
			commands:       []acp.SlashCommand{{Name: "clear"}, {Name: "model"}},
			customCommands: []CustomCommand{{Name: "deploy", Content: "# deploy"}},
		}
		handled, _, _ := m.handleClientCommand(text)
		if handled {
			t.Errorf("handleClientCommand(%q) = handled, want pass-through to the model", text)
		}
	}
}

// TestKnownCommand covers the three sources a command name can come from, plus
// the rejection case that the pass-through guard protects.
func TestKnownCommand(t *testing.T) {
	m := &Model{
		commands:       []acp.SlashCommand{{Name: "clear"}},
		customCommands: []CustomCommand{{Name: "deploy"}},
	}
	for _, name := range []string{"help", "theme", "workflows", "plan", "clear", "deploy"} {
		if !m.knownCommand(name) {
			t.Errorf("knownCommand(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"nope", "Hi", ""} {
		if m.knownCommand(name) {
			t.Errorf("knownCommand(%q) = true, want false", name)
		}
	}
}

// TestKnownCommand_CoversAdvertisedClientCommands guards against drift between
// the names the picker advertises after connecting and the client-side list in
// knownCommand: a name advertised but not known would be rejected locally.
func TestKnownCommand_CoversAdvertisedClientCommands(t *testing.T) {
	m := &Model{}
	for _, name := range []string{"prompt", "resume", "tasks", "workflows", "permissions"} {
		if !m.knownCommand(name) {
			t.Errorf("client command %q advertised in ConnectedMsg but not known", name)
		}
	}
}

// TestClientCommandsAreAdvertised guards the other direction, the one that has
// actually bitten: a command dispatched by handleClientCommand and accepted by
// knownCommand still has to appear in the picker's list, or it only works when
// typed out in full. Aliases are deliberately not advertised — one name per
// behaviour in the picker.
func TestClientCommandsAreAdvertised(t *testing.T) {
	aliases := map[string]bool{
		"quit":     true, // exit
		"config":   true, // settings
		"sessions": true, // resume
		"image":    true, // attaches a file; not a picker entry
	}
	advertised := map[string]bool{}
	for _, c := range append(offlineClientCommands(), connectedClientCommands()...) {
		advertised[c.Name] = true
	}
	// The names knownCommand's client-side switch accepts.
	for _, name := range []string{
		"exit", "quit", "help", "mouse", "theme", "image", "tasks", "workflows",
		"artifacts", "settings", "config", "resume", "sessions", "permissions",
		"prompt", "plan",
	} {
		if aliases[name] {
			continue
		}
		if !advertised[name] {
			t.Errorf("client command %q is dispatched but missing from the command picker", name)
		}
	}
}

// TestOfflineClientCommandsSurviveModelSwitch pins the reason
// offlineClientCommands exists: ModelSwitchedMsg reassigns m.commands from the
// new client, so the offline half must be re-added there too. The two lists
// are also disjoint — a name in both would show up twice in the picker.
func TestOfflineClientCommandsSurviveModelSwitch(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range offlineClientCommands() {
		seen[c.Name] = true
	}
	for _, c := range connectedClientCommands() {
		if seen[c.Name] {
			t.Errorf("command %q is in both the offline and connected lists", c.Name)
		}
	}
	for _, name := range []string{"theme", "exit", "plan", "help", "mouse", "settings"} {
		if !seen[name] {
			t.Errorf("offlineClientCommands is missing %q", name)
		}
	}
}
