package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	gitignore "github.com/sabhiram/go-gitignore"
)

const defaultTimeout = 120 * time.Second

// Todo represents a task in the todo list.
type Todo struct {
	Content    string `json:"content"`
	ActiveForm string `json:"activeForm"`
	Status     string `json:"status"`
}

// currentTodos stores the current todo list in memory.
var currentTodos []Todo

func main() {
	s := server.NewMCPServer(
		"ollama-acp-tools",
		"1.0.0",
		server.WithToolCapabilities(true),
	)

	// Register tools
	s.AddTool(bashTool(), handleBash)
	s.AddTool(globTool(), handleGlob)
	s.AddTool(grepTool(), handleGrep)
	s.AddTool(readTool(), handleRead)
	s.AddTool(editTool(), handleEdit)
	s.AddTool(writeTool(), handleWrite)
	s.AddTool(todowriteTool(), handleTodowrite)

	// Run stdio server
	if err := server.ServeStdio(s); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}

func bashTool() mcp.Tool {
	return mcp.Tool{
		Name:        "bash",
		Description: "Execute a shell command and return its output. The command runs in a bash shell.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The shell command to execute",
				},
				"cwd": map[string]any{
					"type":        "string",
					"description": "Working directory for the command (optional)",
				},
				"timeout_ms": map[string]any{
					"type":        "integer",
					"description": "Timeout in milliseconds (optional, default 120000)",
				},
			},
			Required: []string{"command"},
		},
	}
}

func handleBash(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	command, _ := args["command"].(string)
	if command == "" {
		return errorResult("command is required"), nil
	}

	// Determine timeout
	timeout := defaultTimeout
	if timeoutMS, ok := args["timeout_ms"].(float64); ok && timeoutMS > 0 {
		timeout = time.Duration(timeoutMS) * time.Millisecond
	}

	// Create command with timeout
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "bash", "-c", command)

	// Set working directory (prefer explicit cwd, then session CWD)
	if cwd, ok := args["cwd"].(string); ok && cwd != "" {
		cmd.Dir = cwd
	} else if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
		cmd.Dir = sessionCWD
	}

	// Capture output
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	// Run command
	err := cmd.Run()

	// Check for timeout
	if ctx.Err() == context.DeadlineExceeded {
		return errorResult(fmt.Sprintf("command timed out after %v", timeout)), nil
	}

	// Determine exit code
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return errorResult(fmt.Sprintf("failed to execute: %v", err)), nil
		}
	}

	// Return structured result as JSON
	result := map[string]any{
		"exitCode": exitCode,
		"stdout":   stdout.String(),
		"stderr":   stderr.String(),
	}
	resultJSON, _ := json.Marshal(result)
	return textResult(string(resultJSON)), nil
}

func globTool() mcp.Tool {
	return mcp.Tool{
		Name:        "glob",
		Description: "Fast file pattern matching. Use ** for recursive search (e.g., **/foo.txt finds foo.txt anywhere). Returns file paths sorted by modification time (newest first).",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Glob pattern. Use **/ prefix for recursive search (e.g., **/*.js, **/config.yaml, src/**/*.ts)",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Directory to search in (defaults to current working directory)",
				},
			},
			Required: []string{"pattern"},
		},
	}
}

// fileWithTime holds a file path and its modification time for sorting.
type fileWithTime struct {
	path    string
	modTime time.Time
}

func handleGlob(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	pattern, _ := args["pattern"].(string)
	if pattern == "" {
		return errorResult("pattern is required"), nil
	}

	// Auto-prepend **/ for simple filenames without path symbols
	if !strings.ContainsAny(pattern, "/*?[") {
		pattern = "**/" + pattern
	}

	// Determine base path (prefer explicit path, then session CWD, then current dir)
	basePath := "."
	if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
		basePath = sessionCWD
	}
	if path, ok := args["path"].(string); ok && path != "" {
		basePath = path
	}

	// Ensure base path exists
	info, err := os.Stat(basePath)
	if err != nil {
		return errorResult(fmt.Sprintf("path does not exist: %s", basePath)), nil
	}
	if !info.IsDir() {
		return errorResult(fmt.Sprintf("path is not a directory: %s", basePath)), nil
	}

	// Make base path absolute for cleaner output
	absBase, err := filepath.Abs(basePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to resolve path: %v", err)), nil
	}

	// Combine base path and pattern
	fullPattern := filepath.Join(absBase, pattern)

	// Use doublestar for ** support
	matches, err := doublestar.FilepathGlob(fullPattern)
	if err != nil {
		return errorResult(fmt.Sprintf("invalid glob pattern: %v", err)), nil
	}

	// Get file info for sorting by modification time
	var files []fileWithTime
	for _, match := range matches {
		info, err := os.Stat(match)
		if err != nil {
			continue // Skip files we can't stat
		}
		// Skip directories - only return files
		if info.IsDir() {
			continue
		}
		files = append(files, fileWithTime{
			path:    match,
			modTime: info.ModTime(),
		})
	}

	// Sort by modification time (newest first)
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.After(files[j].modTime)
	})

	// Build output
	if len(files) == 0 {
		return textResult("No files matched"), nil
	}

	var result strings.Builder
	for _, f := range files {
		result.WriteString(f.path)
		result.WriteString("\n")
	}

	return textResult(strings.TrimSuffix(result.String(), "\n")), nil
}

func grepTool() mcp.Tool {
	return mcp.Tool{
		Name:        "grep",
		Description: "Search file contents with regex. Respects .gitignore. Returns results as path:line_num:content by default. Use output_mode to change format.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Regex pattern to search for",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Directory to search (defaults to project root)",
				},
				"output_mode": map[string]any{
					"type":        "string",
					"enum":        []string{"content", "files_with_matches", "count"},
					"description": "Output format. 'content' (default): shows path:line_num:matching_line. 'files_with_matches': shows only file paths. 'count': shows path:match_count.",
				},
				"glob": map[string]any{
					"type":        "string",
					"description": "Filter files by glob pattern (e.g., *.go, **/*.ts)",
				},
			},
			Required: []string{"pattern"},
		},
	}
}

// grepResult holds the search results for a single file.
type grepResult struct {
	path    string
	matches []grepMatch
}

// grepMatch holds a single match within a file.
type grepMatch struct {
	lineNum int
	line    string
}

func handleGrep(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	pattern, _ := args["pattern"].(string)
	if pattern == "" {
		return errorResult("pattern is required"), nil
	}

	// Compile regex
	re, err := regexp.Compile(pattern)
	if err != nil {
		return errorResult(fmt.Sprintf("invalid regex pattern: %v", err)), nil
	}

	// Get output mode (default: content)
	outputMode := "content"
	if mode, ok := args["output_mode"].(string); ok && mode != "" {
		outputMode = mode
	}

	// Get glob filter (optional)
	globPattern, _ := args["glob"].(string)

	// Determine base path
	basePath := "."
	if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
		basePath = sessionCWD
	}
	if path, ok := args["path"].(string); ok && path != "" {
		basePath = path
	}

	// Ensure base path exists
	info, err := os.Stat(basePath)
	if err != nil {
		return errorResult(fmt.Sprintf("path does not exist: %s", basePath)), nil
	}
	if !info.IsDir() {
		return errorResult(fmt.Sprintf("path is not a directory: %s", basePath)), nil
	}

	// Make base path absolute
	absBase, err := filepath.Abs(basePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to resolve path: %v", err)), nil
	}

	// Load .gitignore if it exists
	var gi *gitignore.GitIgnore
	gitignorePath := filepath.Join(absBase, ".gitignore")
	if _, err := os.Stat(gitignorePath); err == nil {
		gi, _ = gitignore.CompileIgnoreFile(gitignorePath)
	}

	// Walk directory and search files
	var results []grepResult

	err = filepath.WalkDir(absBase, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // Skip files we can't access
		}

		// Get relative path for gitignore matching
		relPath, _ := filepath.Rel(absBase, path)

		// Skip .git directory
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}

		// Skip directories
		if d.IsDir() {
			return nil
		}

		// Check gitignore
		if gi != nil && gi.MatchesPath(relPath) {
			return nil
		}

		// Apply glob filter if specified
		if globPattern != "" {
			matched, err := doublestar.PathMatch(globPattern, relPath)
			if err != nil || !matched {
				// Also try matching just the filename for simple patterns
				matched, _ = doublestar.PathMatch(globPattern, d.Name())
				if !matched {
					return nil
				}
			}
		}

		// Search file contents
		matches, err := searchFile(path, re)
		if err != nil || len(matches) == 0 {
			return nil
		}

		results = append(results, grepResult{
			path:    path,
			matches: matches,
		})

		return nil
	})

	if err != nil {
		return errorResult(fmt.Sprintf("error walking directory: %v", err)), nil
	}

	// Format output based on mode
	if len(results) == 0 {
		return textResult("No matches found"), nil
	}

	var output strings.Builder

	switch outputMode {
	case "files_with_matches":
		for _, r := range results {
			output.WriteString(r.path)
			output.WriteString("\n")
		}

	case "count":
		for _, r := range results {
			output.WriteString(fmt.Sprintf("%s:%d\n", r.path, len(r.matches)))
		}

	default: // "content"
		for _, r := range results {
			for _, m := range r.matches {
				output.WriteString(fmt.Sprintf("%s:%d:%s\n", r.path, m.lineNum, m.line))
			}
		}
	}

	return textResult(strings.TrimSuffix(output.String(), "\n")), nil
}

// searchFile searches a file for matches of the given regex.
func searchFile(path string, re *regexp.Regexp) ([]grepMatch, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var matches []grepMatch
	scanner := bufio.NewScanner(file)
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := scanner.Text()
		if re.MatchString(line) {
			matches = append(matches, grepMatch{
				lineNum: lineNum,
				line:    line,
			})
		}
	}

	return matches, scanner.Err()
}

const (
	defaultReadLimit   = 2000
	maxLineLength      = 2000
)

func readTool() mcp.Tool {
	return mcp.Tool{
		Name:        "read",
		Description: "Read file contents with line numbers (cat -n format). Use offset and limit for large files.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Absolute path to the file to read",
				},
				"offset": map[string]any{
					"type":        "integer",
					"description": "Line number to start reading from (1-based, default: 1)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Number of lines to read (default: 2000)",
				},
			},
			Required: []string{"file_path"},
		},
	}
}

func handleRead(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return errorResult("file_path is required"), nil
	}

	// Handle relative paths using session CWD
	if !filepath.IsAbs(filePath) {
		if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
			filePath = filepath.Join(sessionCWD, filePath)
		}
	}

	// Get offset (1-based, default 1)
	offset := 1
	if o, ok := args["offset"].(float64); ok && o > 0 {
		offset = int(o)
	}

	// Get limit (default 2000)
	limit := defaultReadLimit
	if l, ok := args["limit"].(float64); ok && l > 0 {
		limit = int(l)
	}

	// Check file exists
	info, err := os.Stat(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("file does not exist: %s", filePath)), nil
	}
	if info.IsDir() {
		return errorResult(fmt.Sprintf("path is a directory: %s", filePath)), nil
	}

	// Read file
	file, err := os.Open(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to open file: %v", err)), nil
	}
	defer file.Close()

	var output strings.Builder
	scanner := bufio.NewScanner(file)
	lineNum := 0
	linesRead := 0

	for scanner.Scan() {
		lineNum++

		// Skip lines before offset
		if lineNum < offset {
			continue
		}

		// Stop if we've read enough lines
		if linesRead >= limit {
			break
		}

		line := scanner.Text()

		// Truncate long lines
		if len(line) > maxLineLength {
			line = line[:maxLineLength] + "..."
		}

		// Format with line number (cat -n style: right-aligned number, tab, content)
		output.WriteString(fmt.Sprintf("%6d\t%s\n", lineNum, line))
		linesRead++
	}

	if err := scanner.Err(); err != nil {
		return errorResult(fmt.Sprintf("error reading file: %v", err)), nil
	}

	if linesRead == 0 {
		if offset > 1 {
			return textResult(fmt.Sprintf("No content at offset %d (file may be shorter)", offset)), nil
		}
		return textResult("(empty file)"), nil
	}

	return textResult(strings.TrimSuffix(output.String(), "\n")), nil
}

func editTool() mcp.Tool {
	return mcp.Tool{
		Name:        "edit",
		Description: "Perform exact string replacement in a file. The old_string must be unique unless replace_all is true. Always read the file first with the read tool.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Absolute path to the file to edit",
				},
				"old_string": map[string]any{
					"type":        "string",
					"description": "Exact text to replace (must exist in file)",
				},
				"new_string": map[string]any{
					"type":        "string",
					"description": "Replacement text (must differ from old_string)",
				},
				"replace_all": map[string]any{
					"type":        "boolean",
					"description": "Replace all occurrences (default: false)",
				},
			},
			Required: []string{"file_path", "old_string", "new_string"},
		},
	}
}

func handleEdit(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return errorResult("file_path is required"), nil
	}

	oldString, _ := args["old_string"].(string)
	if oldString == "" {
		return errorResult("old_string is required"), nil
	}

	newString, _ := args["new_string"].(string)
	// new_string can be empty (for deletions), but must differ from old_string
	if oldString == newString {
		return errorResult("new_string must differ from old_string"), nil
	}

	replaceAll, _ := args["replace_all"].(bool)

	// Handle relative paths using session CWD
	if !filepath.IsAbs(filePath) {
		if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
			filePath = filepath.Join(sessionCWD, filePath)
		}
	}

	// Read file contents
	content, err := os.ReadFile(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to read file: %v", err)), nil
	}

	contentStr := string(content)

	// Count occurrences
	count := strings.Count(contentStr, oldString)

	if count == 0 {
		return errorResult("old_string not found in file"), nil
	}

	if count > 1 && !replaceAll {
		return errorResult(fmt.Sprintf("old_string appears %d times in file; use replace_all=true or provide more context to make it unique", count)), nil
	}

	// Perform replacement
	var newContent string
	if replaceAll {
		newContent = strings.ReplaceAll(contentStr, oldString, newString)
	} else {
		newContent = strings.Replace(contentStr, oldString, newString, 1)
	}

	// Write back to file (preserve original permissions)
	info, err := os.Stat(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to stat file: %v", err)), nil
	}

	if err := os.WriteFile(filePath, []byte(newContent), info.Mode()); err != nil {
		return errorResult(fmt.Sprintf("failed to write file: %v", err)), nil
	}

	if replaceAll && count > 1 {
		return textResult(fmt.Sprintf("Replaced %d occurrences", count)), nil
	}
	return textResult("Edit applied successfully"), nil
}

func writeTool() mcp.Tool {
	return mcp.Tool{
		Name:        "write",
		Description: "Write content to a file, creating it if needed or overwriting if it exists. For existing files, prefer using the edit tool instead. Always read existing files first before overwriting.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Absolute path to the file to write",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Complete file content to write",
				},
			},
			Required: []string{"file_path", "content"},
		},
	}
}

func handleWrite(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return errorResult("file_path is required"), nil
	}

	content, ok := args["content"].(string)
	if !ok {
		return errorResult("content is required"), nil
	}

	// Handle relative paths using session CWD
	if !filepath.IsAbs(filePath) {
		if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
			filePath = filepath.Join(sessionCWD, filePath)
		}
	}

	// Check if file exists to determine if creating or overwriting
	isNew := false
	var mode os.FileMode = 0644
	if info, err := os.Stat(filePath); err == nil {
		mode = info.Mode()
	} else if os.IsNotExist(err) {
		isNew = true
		// Ensure parent directory exists
		dir := filepath.Dir(filePath)
		if err := os.MkdirAll(dir, 0755); err != nil {
			return errorResult(fmt.Sprintf("failed to create directory: %v", err)), nil
		}
	}

	// Write file
	if err := os.WriteFile(filePath, []byte(content), mode); err != nil {
		return errorResult(fmt.Sprintf("failed to write file: %v", err)), nil
	}

	if isNew {
		return textResult(fmt.Sprintf("Created %s", filePath)), nil
	}
	return textResult(fmt.Sprintf("Wrote %s", filePath)), nil
}

func todowriteTool() mcp.Tool {
	return mcp.Tool{
		Name: "todowrite",
		Description: `Create or update a structured task list.

WHEN TO USE:
- Complex tasks with 3+ steps
- User provides multiple tasks or a numbered list
- User explicitly asks for a todo list
- Starting a task: set it to "in_progress" BEFORE beginning work
- Finishing a task: set it to "completed" IMMEDIATELY after

RULES:
- Each task status MUST be "pending", "in_progress", or "completed"
- Unless ALL tasks are "completed", exactly ONE must be "in_progress"
- Only mark "completed" when FULLY done (tests pass, no errors)
- Keep "in_progress" if blocked, failing, or incomplete
- Delete irrelevant tasks (don't keep stale items)

DO NOT USE for single trivial tasks.`,
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"todos": map[string]any{
					"type":        "array",
					"description": "Complete list of todos (replaces existing list)",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"content": map[string]any{
								"type":        "string",
								"description": "Task description in imperative form (e.g., 'Run tests')",
							},
							"activeForm": map[string]any{
								"type":        "string",
								"description": "Present continuous form for display (e.g., 'Running tests')",
							},
							"status": map[string]any{
								"type":        "string",
								"enum":        []string{"pending", "in_progress", "completed"},
								"description": "Task status",
							},
						},
						"required": []string{"content", "activeForm", "status"},
					},
				},
			},
			Required: []string{"todos"},
		},
	}
}

const todowriteExample = `Example:
{"todos": [
  {"content": "Implement feature", "activeForm": "Implementing feature", "status": "completed"},
  {"content": "Write tests", "activeForm": "Writing tests", "status": "in_progress"},
  {"content": "Update docs", "activeForm": "Updating docs", "status": "pending"}
]}`

func todowriteError(msg string) *mcp.CallToolResult {
	return errorResult(msg + "\n\n" + todowriteExample)
}

func handleTodowrite(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return todowriteError("invalid arguments"), nil
	}

	todosRaw, ok := args["todos"].([]any)
	if !ok {
		return todowriteError("todos array is required"), nil
	}

	// Parse and validate todos
	var newTodos []Todo
	inProgressCount := 0

	for i, item := range todosRaw {
		todoMap, ok := item.(map[string]any)
		if !ok {
			return todowriteError(fmt.Sprintf("todo[%d]: invalid format", i)), nil
		}

		content, _ := todoMap["content"].(string)
		if content == "" {
			return todowriteError(fmt.Sprintf("todo[%d]: content is required", i)), nil
		}

		activeForm, _ := todoMap["activeForm"].(string)
		if activeForm == "" {
			return todowriteError(fmt.Sprintf("todo[%d]: activeForm is required", i)), nil
		}

		status, _ := todoMap["status"].(string)
		if status == "" {
			return todowriteError(fmt.Sprintf("todo[%d]: status is required", i)), nil
		}

		// Validate status enum
		if status != "pending" && status != "in_progress" && status != "completed" {
			return todowriteError(fmt.Sprintf("todo[%d]: status must be pending, in_progress, or completed", i)), nil
		}

		if status == "in_progress" {
			inProgressCount++
		}

		newTodos = append(newTodos, Todo{
			Content:    content,
			ActiveForm: activeForm,
			Status:     status,
		})
	}

	// Store the new list
	currentTodos = newTodos

	// Build response summary
	var output strings.Builder
	output.WriteString("Todo list updated:\n")

	if len(currentTodos) == 0 {
		output.WriteString("  (empty)\n")
	} else {
		for _, todo := range currentTodos {
			var statusIcon string
			switch todo.Status {
			case "pending":
				statusIcon = "[ ]"
			case "in_progress":
				statusIcon = "[*]"
			case "completed":
				statusIcon = "[x]"
			}
			output.WriteString(fmt.Sprintf("  %s %s\n", statusIcon, todo.Content))
		}
	}

	// Warn if not exactly one in_progress
	if len(currentTodos) > 0 && inProgressCount != 1 {
		output.WriteString(fmt.Sprintf("\nWarning: %d tasks in_progress (should be exactly 1)\n", inProgressCount))
	}

	return textResult(strings.TrimSuffix(output.String(), "\n")), nil
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.TextContent{
				Type: "text",
				Text: text,
			},
		},
	}
}

func errorResult(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.TextContent{
				Type: "text",
				Text: message,
			},
		},
		IsError: true,
	}
}
