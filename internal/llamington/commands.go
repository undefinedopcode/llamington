package llamington

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// CustomCommand represents a user-defined slash command loaded from a markdown file.
type CustomCommand struct {
	Name        string // Command name (filename without .md extension)
	Description string // First # heading line (stripped of # prefix)
	Args        string // Optional argument hint from "args:" metadata line
	Content     string // Full markdown file content (with heading and args: line stripped)
}

// LoadCommands scans globalDir and projectDir for .md files and returns custom commands.
// Project-local commands override global ones with the same name.
func LoadCommands(globalDir, projectDir string) []CustomCommand {
	commands := make(map[string]CustomCommand)

	// Load global commands first
	loadCommandsFromDir(globalDir, commands)

	// Load project commands (overrides global)
	loadCommandsFromDir(projectDir, commands)

	result := make([]CustomCommand, 0, len(commands))
	for _, cmd := range commands {
		result = append(result, cmd)
	}
	return result
}

// loadCommandsFromDir scans a directory for .md files and adds them to the commands map.
func loadCommandsFromDir(dir string, commands map[string]CustomCommand) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return // Directory doesn't exist or isn't readable — skip silently
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}

		path := filepath.Join(dir, entry.Name())
		content, err := os.ReadFile(path)
		if err != nil {
			continue
		}

		name := strings.TrimSuffix(entry.Name(), ".md")
		description := extractHeading(string(content))
		args, cleanContent := parseCommandMeta(string(content))

		commands[name] = CustomCommand{
			Name:        name,
			Description: description,
			Args:        args,
			Content:     cleanContent,
		}
	}
}

// parseCommandMeta extracts optional "args:" metadata from command file content.
// The args: line must appear immediately after the first # heading (ignoring blank lines).
// Returns the args value and the content with the args: line removed.
func parseCommandMeta(content string) (args string, cleanContent string) {
	lines := strings.Split(content, "\n")
	argsLineIdx := -1
	foundHeading := false

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !foundHeading {
			if strings.HasPrefix(trimmed, "# ") {
				foundHeading = true
			}
			continue
		}
		// After heading, skip blank lines
		if trimmed == "" {
			continue
		}
		// Check if the first non-empty line after heading is args:
		if strings.HasPrefix(strings.ToLower(trimmed), "args:") {
			args = strings.TrimSpace(trimmed[len("args:"):])
			argsLineIdx = i
		}
		break
	}

	if argsLineIdx < 0 {
		return "", content
	}

	// Remove the args: line
	remaining := make([]string, 0, len(lines)-1)
	remaining = append(remaining, lines[:argsLineIdx]...)
	remaining = append(remaining, lines[argsLineIdx+1:]...)
	return args, strings.Join(remaining, "\n")
}

// extractHeading returns the text of the first # heading in the markdown content.
func extractHeading(content string) string {
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "# ") {
			heading := strings.TrimPrefix(line, "# ")
			// Strip leading / if present (e.g., "# /review" → "review")
			heading = strings.TrimPrefix(heading, "/")
			return heading
		}
	}
	return ""
}
