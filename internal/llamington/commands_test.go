package llamington

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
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
		name         string
		content      string
		wantArgs     string
		wantContent  string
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
