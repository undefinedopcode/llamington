package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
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

	"github.com/undefinedopcode/ollama-acp/internal/symbolextractor"
	"github.com/undefinedopcode/ollama-acp/pkg/web"
)

// Todo represents a task in the todo list.
type Todo struct {
	Content string
	Done    bool
}

// todoState stores the current todo list state.
var (
	todoTasks   []Todo
	todoIndex   int // index of current in-progress task (-1 if none)
)

func main() {
	s := server.NewMCPServer(
		"ollama-acp-tools",
		"1.0.0",
		server.WithToolCapabilities(true),
	)

	// Register tools
	s.AddTool(globTool(), handleGlob)
	s.AddTool(grepTool(), handleGrep)
	s.AddTool(readTool(), handleRead)
	s.AddTool(editTool(), handleEdit)
	s.AddTool(writeTool(), handleWrite)
	s.AddTool(insertTool(), handleInsert)
	s.AddTool(symbolsTool(), handleSymbols)
	s.AddTool(replaceLinesTool(), handleReplaceLines)
	s.AddTool(treeTool(), handleTree)
	s.AddTool(statTool(), handleStat)

	// Safety tools
	s.AddTool(diffTool(), handleDiff)
	s.AddTool(undoTool(), handleUndo)

	// Aliases for models trained on other tool-using systems
	s.AddTool(strReplaceEditorTool(), handleStrReplaceEditor)
	// Web tools
	s.AddTool(webFetchTool(), handleWebFetch)
	s.AddTool(webSearchTool(), handleWebSearch)
	// Todo tools disabled
	// Todo tools disabled - reasoning models have their own planning
	// s.AddTool(todoStartTool(), handleTodoStart)
	// s.AddTool(todoDoneTool(), handleTodoDone)
	// s.AddTool(todoSkipTool(), handleTodoSkip)
	// s.AddTool(todoListTool(), handleTodoList)

	// Run stdio server
	if err := server.ServeStdio(s); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}

func globTool() mcp.Tool {
	return mcp.Tool{
		Name:        "glob",
		Description: "Find files by name pattern. Returns list of matching file paths sorted by modification time (newest first). Use ** for recursive matching. Tip: Simple filenames like 'main.go' automatically search recursively ('**/main.go').",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Glob pattern. Examples: '**/*.go' (all Go files), 'src/**/*.ts' (TypeScript in src), '*.json' (JSON in current dir)",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Base directory to search in (optional, defaults to session directory)",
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
		return paramError("pattern", args,
			[]string{"pattern"},
			[]string{"path"},
			`{"pattern": "**/*.go"}`), nil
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

	return textResultWithTodoReminder(strings.TrimSuffix(result.String(), "\n")), nil
}

func grepTool() mcp.Tool {
	return mcp.Tool{
		Name:        "grep",
		Description: "Search inside files for text matching a regex pattern. Searches recursively, respects .gitignore. Default output shows matching lines with file:line:content format.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Regex pattern to search for. Examples: 'func main', 'TODO', 'import.*fmt'",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Directory to search in (optional, defaults to session directory)",
				},
				"glob": map[string]any{
					"type":        "string",
					"description": "Only search files matching this glob pattern (optional). Examples: '*.go', '*.ts', '*.py'",
				},
				"output_mode": map[string]any{
					"type":        "string",
					"enum":        []string{"content", "files_with_matches", "count"},
					"description": "Output format (optional, default: 'content'). 'content' = shows matching lines (best for most uses), 'files_with_matches' = just file paths (when you only need to know WHICH files match), 'count' = count per file (for statistics)",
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
		return paramError("pattern", args,
			[]string{"pattern"},
			[]string{"path", "glob", "output_mode"},
			`{"pattern": "func main", "glob": "*.go"}`), nil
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

	return textResultWithTodoReminder(strings.TrimSuffix(output.String(), "\n")), nil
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
		Description: "Read file contents with line numbers (format: '     1\\tline text'). Use offset/limit to read specific sections of large files. Examples: offset=100, limit=50 to read lines 100-150.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "File path to read",
				},
				"offset": map[string]any{
					"type":        "integer",
					"description": "Start from this line number (default: 1)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum lines to return (default: 2000)",
				},
				"line_numbers": map[string]any{
					"type":        "boolean",
					"description": "Prefix each line with line number (default: true)",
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
		return paramError("file_path", args,
			[]string{"file_path"},
			[]string{"offset", "limit", "line_numbers"},
			`{"file_path": "src/main.go"}`), nil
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

	// Get line_numbers option (default: true)
	showLineNumbers := true
	if ln, ok := args["line_numbers"].(bool); ok {
		showLineNumbers = ln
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

		// Format output (optionally with line numbers)
		if showLineNumbers {
			output.WriteString(fmt.Sprintf("%6d\t%s\n", lineNum, line))
		} else {
			output.WriteString(line)
			output.WriteString("\n")
		}
		linesRead++
	}

	// Count remaining lines to detect truncation
	truncated := false
	totalLines := lineNum
	if linesRead >= limit {
		for scanner.Scan() {
			totalLines++
		}
		if totalLines > lineNum {
			truncated = true
		}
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

	result := strings.TrimSuffix(output.String(), "\n")
	if truncated {
		lastLine := offset + linesRead - 1
		result += fmt.Sprintf("\n\n[WARNING: output truncated. Showing lines %d-%d of %d total. Use offset=%d to continue reading.]", offset, lastLine, totalLines, lastLine+1)
	}

	return textResultWithTodoReminder(result), nil
}

func editTool() mcp.Tool {
	return mcp.Tool{
		Name:        "edit",
		Description: "Modify an EXISTING file by replacing text. Use when you know the exact text to replace. MUST read the file first. old_string must match file content exactly (including whitespace). For new files, use write instead. For line-based edits, use replace_lines.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to the existing file to modify",
				},
				"old_string": map[string]any{
					"type":        "string",
					"description": "Exact text to find and replace (must match file content exactly, including whitespace)",
				},
				"new_string": map[string]any{
					"type":        "string",
					"description": "Text to replace old_string with (can be empty to delete)",
				},
				"replace_all": map[string]any{
					"type":        "boolean",
					"description": "Replace all occurrences (default: false, fails if multiple matches)",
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

	editRequired := []string{"file_path", "old_string", "new_string"}
	editOptional := []string{"replace_all"}
	editExample := `{"file_path": "main.go", "old_string": "old text", "new_string": "new text"}`

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return paramError("file_path", args, editRequired, editOptional, editExample), nil
	}

	oldString, _ := args["old_string"].(string)
	if oldString == "" {
		return paramError("old_string", args, editRequired, editOptional, editExample), nil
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

	// Try exact match first
	count := strings.Count(contentStr, oldString)
	usedFuzzy := false

	// If exact match fails, try whitespace-normalized matching
	if count == 0 {
		match, found := findFuzzyWhitespaceMatch(contentStr, oldString)
		if found {
			oldString = match
			count = 1
			usedFuzzy = true
		}
	}

	if count == 0 {
		hint := findNearbyContentHint(contentStr, oldString)
		errMsg := "old_string not found in file (tried exact and whitespace-tolerant matching)."
		if hint != "" {
			errMsg += "\n\n" + hint
		} else {
			errMsg += " Use read to verify the content."
		}
		errMsg += "\n\nTip: For inserting new code, use insert with a unique marker instead."
		return errorResult(errMsg), nil
	}

	if count > 1 && !replaceAll {
		return errorResult(fmt.Sprintf("old_string appears %d times in file. Use replace_all=true or provide more surrounding context to make it unique.", count)), nil
	}

	// Find the line number of the match before replacing
	matchLine := 0
	if idx := strings.Index(contentStr, oldString); idx >= 0 {
		matchLine = strings.Count(contentStr[:idx], "\n") + 1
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

	// Run syntax validation
	var successMsg string
	lineInfo := ""
	if matchLine > 0 {
		endLine := matchLine + strings.Count(newString, "\n")
		lineInfo = fmt.Sprintf(" (lines %d-%d)", matchLine, endLine)
	}
	if replaceAll && count > 1 {
		successMsg = fmt.Sprintf("Replaced %d occurrences", count)
	} else if usedFuzzy {
		successMsg = "Edit applied successfully" + lineInfo + " (used whitespace-tolerant matching)"
	} else {
		successMsg = "Edit applied successfully" + lineInfo
	}

	// Check for syntax errors
	if validationErr, err := validateFile(filePath); err == nil && validationErr != "" {
		return textResultWithTodoReminder(fmt.Sprintf("%s\n\n%s", successMsg, formatValidationError(filePath, validationErr))), nil
	}

	return textResultWithTodoReminder(successMsg), nil
}

// normalizeWhitespace normalizes whitespace in a string for fuzzy matching:
// - Collapses runs of spaces/tabs to a single space
// - Trims trailing whitespace from each line
// - Preserves line structure
func normalizeWhitespace(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		// Collapse runs of horizontal whitespace to single space
		var result strings.Builder
		inWhitespace := false
		for _, r := range line {
			if r == ' ' || r == '\t' {
				if !inWhitespace {
					result.WriteRune(' ')
					inWhitespace = true
				}
			} else {
				result.WriteRune(r)
				inWhitespace = false
			}
		}
		lines[i] = strings.TrimRight(result.String(), " ")
	}
	return strings.Join(lines, "\n")
}

// findFuzzyWhitespaceMatch tries to find a match using whitespace-tolerant comparison.
// Returns the actual string from content that matches, and whether a match was found.
func findFuzzyWhitespaceMatch(content, target string) (string, bool) {
	normalizedTarget := normalizeWhitespace(target)
	targetLines := strings.Split(normalizedTarget, "\n")
	contentLines := strings.Split(content, "\n")

	if len(targetLines) > len(contentLines) {
		return "", false
	}

	// Slide window over content lines looking for normalized match
	for i := 0; i <= len(contentLines)-len(targetLines); i++ {
		// Check if this window matches when normalized
		match := true
		for j := 0; j < len(targetLines); j++ {
			if normalizeWhitespace(contentLines[i+j]) != targetLines[j] {
				match = false
				break
			}
		}
		if match {
			// Found a match - return the actual content (preserving original whitespace)
			matchedLines := contentLines[i : i+len(targetLines)]
			return strings.Join(matchedLines, "\n"), true
		}
	}
	return "", false
}

// findNearbyContentHint searches for content similar to the target and returns
// a helpful hint showing what's actually in the file near where they might have meant.
func findNearbyContentHint(content, target string) string {
	contentLines := strings.Split(content, "\n")
	targetLines := strings.Split(target, "\n")

	if len(targetLines) == 0 {
		return ""
	}

	// Get first non-empty line of target for searching
	var searchLine string
	for _, line := range targetLines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			searchLine = trimmed
			break
		}
	}
	if searchLine == "" {
		return ""
	}

	// Extract key identifiers from the search line (function names, variable names, etc.)
	// Look for words that might be unique identifiers
	words := regexp.MustCompile(`\w+`).FindAllString(searchLine, -1)

	// Find lines containing any of the key words
	type match struct {
		lineNum int
		line    string
		score   int
	}
	var matches []match

	for i, line := range contentLines {
		score := 0
		lineLower := strings.ToLower(line)
		for _, word := range words {
			if len(word) >= 3 { // Only match words of 3+ chars
				if strings.Contains(lineLower, strings.ToLower(word)) {
					score++
				}
			}
		}
		if score > 0 {
			matches = append(matches, match{lineNum: i + 1, line: line, score: score})
		}
	}

	if len(matches) == 0 {
		return ""
	}

	// Sort by score descending, take best matches
	for i := 0; i < len(matches)-1; i++ {
		for j := i + 1; j < len(matches); j++ {
			if matches[j].score > matches[i].score {
				matches[i], matches[j] = matches[j], matches[i]
			}
		}
	}

	// Show top 3 matches with context
	var hints []string
	seen := make(map[int]bool)

	for _, m := range matches {
		if len(hints) >= 3 {
			break
		}
		if seen[m.lineNum] {
			continue
		}
		seen[m.lineNum] = true

		// Show the matching line with a couple lines of context
		startLine := m.lineNum - 2
		if startLine < 1 {
			startLine = 1
		}
		endLine := m.lineNum + 2
		if endLine > len(contentLines) {
			endLine = len(contentLines)
		}

		var contextLines []string
		for i := startLine; i <= endLine; i++ {
			marker := "  "
			if i == m.lineNum {
				marker = "> "
			}
			contextLines = append(contextLines, fmt.Sprintf("%s%4d: %s", marker, i, contentLines[i-1]))
		}
		hints = append(hints, strings.Join(contextLines, "\n"))
	}

	if len(hints) == 0 {
		return ""
	}

	return fmt.Sprintf("Similar content found at these locations:\n\n%s\n\nUse read with offset/limit to see more context.", strings.Join(hints, "\n\n---\n\n"))
}

func writeTool() mcp.Tool {
	return mcp.Tool{
		Name:        "write",
		Description: "Create a NEW file or completely overwrite an existing file. Use ONLY for new files. To modify existing files, use edit instead (it preserves unchanged content).",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path for the new file",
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

	writeRequired := []string{"file_path", "content"}
	writeExample := `{"file_path": "new_file.go", "content": "package main\n..."}`

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return paramError("file_path", args, writeRequired, nil, writeExample), nil
	}

	content, ok := args["content"].(string)
	if !ok {
		return paramError("content", args, writeRequired, nil, writeExample), nil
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

	var successMsg string
	if isNew {
		successMsg = fmt.Sprintf("Created %s", filePath)
	} else {
		successMsg = fmt.Sprintf("Wrote %s", filePath)
	}

	// Check for syntax errors
	if validationErr, err := validateFile(filePath); err == nil && validationErr != "" {
		return textResultWithTodoReminder(fmt.Sprintf("%s\n\n%s", successMsg, formatValidationError(filePath, validationErr))), nil
	}

	return textResultWithTodoReminder(successMsg), nil
}

func insertTool() mcp.Tool {
	return mcp.Tool{
		Name:        "insert",
		Description: "Insert new content into an EXISTING file. Use EITHER 'line' (number) OR 'marker' (text) + 'position' (before/after). Use symbols tool first to find line numbers. Examples: Insert before line 42, or insert after '// --- Section Name'.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to the file to modify",
				},
				"line": map[string]any{
					"type":        "integer",
					"description": "Line number to insert before (1-based). Alternative to marker — provide either line or marker, not both. Use the symbols tool to find line numbers.",
				},
				"marker": map[string]any{
					"type":        "string",
					"description": "Unique line or text to find (must appear exactly once). Tip: use comment markers like '// --- Section Name'",
				},
				"position": map[string]any{
					"type":        "string",
					"enum":        []string{"before", "after"},
					"description": "Insert 'before' or 'after' the marker line. IMPORTANT: 'after' a line that opens a block (func, if, for, switch, struct, etc.) inserts INSIDE that block's body. To add code between blocks, use 'before' with the next block's opening line as marker.",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Content to insert (will be placed on its own line(s))",
				},
			},
			Required: []string{"file_path", "content"},
		},
	}
}

func handleInsert(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	insertRequired := []string{"file_path", "content"}
	insertOptional := []string{"line", "marker", "position"}
	insertExample := `{"file_path": "main.go", "line": 45, "content": "func newFunc() {}\n"}`

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return paramError("file_path", args, insertRequired, insertOptional, insertExample), nil
	}

	content, _ := args["content"].(string)
	if content == "" {
		return paramError("content", args, insertRequired, insertOptional, insertExample), nil
	}

	// Extract optional parameters
	lineNum := 0
	if line, hasLine := args["line"].(float64); hasLine && line > 0 {
		lineNum = int(line)
	}
	marker, _ := args["marker"].(string)
	position, _ := args["position"].(string)

	// Validate: must provide either line OR (marker + position), not both
	if lineNum > 0 && marker != "" {
		return errorResult("provide either 'line' or 'marker'+'position', not both"), nil
	}
	if lineNum <= 0 && marker == "" {
		return errorResult("provide either 'line' (insert before line number) or 'marker'+'position' (insert relative to marker)"), nil
	}
	if marker != "" && position != "before" && position != "after" {
		return paramError("position", args, insertRequired, insertOptional,
			`{"file_path": "main.go", "marker": "// --- Section", "position": "before", "content": "func newFunc() {}\n"}`), nil
	}

	// Handle relative paths using session CWD
	if !filepath.IsAbs(filePath) {
		if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
			filePath = filepath.Join(sessionCWD, filePath)
		}
	}

	// Read file contents
	fileContent, err := os.ReadFile(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to read file: %v", err)), nil
	}

	lines := strings.Split(string(fileContent), "\n")

	// Line mode: insert before a specific line number
	if lineNum > 0 {
		if lineNum > len(lines)+1 {
			return errorResult(fmt.Sprintf("line %d is beyond end of file (%d lines)", lineNum, len(lines))), nil
		}
		idx := lineNum - 1 // Convert to 0-based
		var newLines []string
		newLines = append(newLines, lines[:idx]...)
		newLines = append(newLines, strings.Split(content, "\n")...)
		newLines = append(newLines, lines[idx:]...)

		newContent := strings.Join(newLines, "\n")

		// Write back to file (preserve original permissions)
		info, err := os.Stat(filePath)
		if err != nil {
			return errorResult(fmt.Sprintf("failed to stat file: %v", err)), nil
		}

		if err := os.WriteFile(filePath, []byte(newContent), info.Mode()); err != nil {
			return errorResult(fmt.Sprintf("failed to write file: %v", err)), nil
		}

		successMsg := fmt.Sprintf("Inserted at line %d", lineNum)

		// Check for syntax errors
		if validationErr, err := validateFile(filePath); err == nil && validationErr != "" {
			return textResultWithTodoReminder(fmt.Sprintf("%s\n\n%s", successMsg, formatValidationError(filePath, validationErr))), nil
		}

		return textResultWithTodoReminder(successMsg), nil
	}

	// Marker mode: insert before/after a unique marker line
	var markerIndices []int
	for i, line := range lines {
		if strings.Contains(line, marker) {
			markerIndices = append(markerIndices, i)
		}
	}

	if len(markerIndices) == 0 {
		hint := findNearbyContentHint(string(fileContent), marker)
		errMsg := fmt.Sprintf("marker %q not found in file.", marker)
		if hint != "" {
			errMsg += "\n\n" + hint
		}
		return errorResult(errMsg), nil
	}

	if len(markerIndices) > 1 {
		// Show where the marker appears
		var locations []string
		for _, idx := range markerIndices {
			ln := idx + 1
			preview := lines[idx]
			if len(preview) > 60 {
				preview = preview[:60] + "..."
			}
			locations = append(locations, fmt.Sprintf("  Line %d: %s", ln, preview))
		}
		return errorResult(fmt.Sprintf("marker %q found %d times (must be unique):\n%s\n\nUse a more specific marker.",
			marker, len(markerIndices), strings.Join(locations, "\n"))), nil
	}

	// Insert content
	markerIdx := markerIndices[0]
	var newLines []string

	if position == "before" {
		newLines = append(newLines, lines[:markerIdx]...)
		newLines = append(newLines, strings.Split(content, "\n")...)
		newLines = append(newLines, lines[markerIdx:]...)
	} else { // after
		newLines = append(newLines, lines[:markerIdx+1]...)
		newLines = append(newLines, strings.Split(content, "\n")...)
		newLines = append(newLines, lines[markerIdx+1:]...)
	}

	newContent := strings.Join(newLines, "\n")

	// Write back to file (preserve original permissions)
	info, err := os.Stat(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to stat file: %v", err)), nil
	}

	if err := os.WriteFile(filePath, []byte(newContent), info.Mode()); err != nil {
		return errorResult(fmt.Sprintf("failed to write file: %v", err)), nil
	}

	successMsg := fmt.Sprintf("Inserted %s %q at line %d", position, marker, markerIndices[0]+1)

	// Check for syntax errors
	if validationErr, err := validateFile(filePath); err == nil && validationErr != "" {
		return textResultWithTodoReminder(fmt.Sprintf("%s\n\n%s", successMsg, formatValidationError(filePath, validationErr))), nil
	}

	return textResultWithTodoReminder(successMsg), nil
}

func replaceLinesTool() mcp.Tool {
	return mcp.Tool{
		Name:        "replace_lines",
		Description: "Replace a range of lines in a file. Use when you know the line range (e.g., from symbols tool) and want to replace entire functions/blocks. For text-based replacement, use edit instead. Use the symbols tool to find line ranges.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to the file to modify",
				},
				"start_line": map[string]any{
					"type":        "integer",
					"description": "First line to replace (1-based, inclusive)",
				},
				"end_line": map[string]any{
					"type":        "integer",
					"description": "Last line to replace (1-based, inclusive)",
				},
				"new_content": map[string]any{
					"type":        "string",
					"description": "Replacement content (empty string to delete lines)",
				},
			},
			Required: []string{"file_path", "start_line", "end_line", "new_content"},
		},
	}
}

func handleReplaceLines(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	rlRequired := []string{"file_path", "start_line", "end_line", "new_content"}
	rlExample := `{"file_path": "main.go", "start_line": 50, "end_line": 80, "new_content": "func rewritten() {\n}\n"}`

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return paramError("file_path", args, rlRequired, nil, rlExample), nil
	}

	startLine := 0
	if sl, ok := args["start_line"].(float64); ok {
		startLine = int(sl)
	}
	if startLine < 1 {
		return paramError("start_line", args, rlRequired, nil, rlExample), nil
	}

	endLine := 0
	if el, ok := args["end_line"].(float64); ok {
		endLine = int(el)
	}
	if endLine < 1 {
		return paramError("end_line", args, rlRequired, nil, rlExample), nil
	}

	newContent, hasContent := args["new_content"].(string)
	if !hasContent {
		return paramError("new_content", args, rlRequired, nil, rlExample), nil
	}

	// Validate line range
	if endLine < startLine {
		return errorResult(fmt.Sprintf("end_line (%d) must be >= start_line (%d)", endLine, startLine)), nil
	}

	// Handle relative paths using session CWD
	if !filepath.IsAbs(filePath) {
		if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
			filePath = filepath.Join(sessionCWD, filePath)
		}
	}

	// Read file contents
	fileContent, err := os.ReadFile(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to read file: %v", err)), nil
	}

	lines := strings.Split(string(fileContent), "\n")

	if endLine > len(lines) {
		return errorResult(fmt.Sprintf("end_line %d is beyond end of file (%d lines)", endLine, len(lines))), nil
	}

	// Capture old content before replacement (for diff display in UI)
	oldLines := lines[startLine-1 : endLine]
	oldContent := strings.Join(oldLines, "\n")

	// Build new content: lines before + replacement + lines after
	oldCount := endLine - startLine + 1
	var replacementLines []string
	if newContent != "" {
		replacementLines = strings.Split(newContent, "\n")
	}

	var newLines []string
	newLines = append(newLines, lines[:startLine-1]...)
	newLines = append(newLines, replacementLines...)
	newLines = append(newLines, lines[endLine:]...)

	result := strings.Join(newLines, "\n")

	// Write back to file (preserve original permissions)
	info, err := os.Stat(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to stat file: %v", err)), nil
	}

	if err := os.WriteFile(filePath, []byte(result), info.Mode()); err != nil {
		return errorResult(fmt.Sprintf("failed to write file: %v", err)), nil
	}

	successMsg := fmt.Sprintf("Replaced lines %d-%d (%d lines → %d lines)", startLine, endLine, oldCount, len(replacementLines))

	// Build JSON output with old content for diff display
	outputData := map[string]string{
		"message":     successMsg,
		"old_content": oldContent,
	}

	// Check for syntax errors
	if validationErr, err := validateFile(filePath); err == nil && validationErr != "" {
		outputData["message"] = fmt.Sprintf("%s\n\n%s", successMsg, formatValidationError(filePath, validationErr))
	}

	outputJSON, _ := json.Marshal(outputData)
	return textResultWithTodoReminder(string(outputJSON)), nil
}

func symbolsTool() mcp.Tool {
	return mcp.Tool{
		Name:        "symbols",
		Description: "Parse a source file and return a structural outline showing functions, classes, structs, and other top-level symbols with their line ranges. Use this BEFORE editing to find exact line numbers for insert or replace_lines tools. Useful for understanding file structure.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to the source file to analyze",
				},
				"output_format": map[string]any{
					"type":        "string",
					"enum":        []string{"outline", "json"},
					"description": "Output format (optional, default: 'outline'). 'outline' = compact indented text, 'json' = full symbol tree as JSON",
				},
			},
			Required: []string{"file_path"},
		},
	}
}

func handleSymbols(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return paramError("file_path", args,
			[]string{"file_path"},
			[]string{"output_format"},
			`{"file_path": "src/main.go"}`), nil
	}

	outputFormat := "outline"
	if fmt, ok := args["output_format"].(string); ok && fmt != "" {
		outputFormat = fmt
	}

	// Handle relative paths using session CWD
	if !filepath.IsAbs(filePath) {
		if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
			filePath = filepath.Join(sessionCWD, filePath)
		}
	}

	// Read file content
	content, err := os.ReadFile(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to read file: %v", err)), nil
	}

	// Map file extension to language ID
	langID := extToLanguageID(filePath)
	if langID == symbolextractor.LangUnknown {
		return errorResult(fmt.Sprintf("unsupported file type: %s", filepath.Ext(filePath))), nil
	}

	// Build symbol tree
	tree, err := symbolextractor.BuildSymbolTree([]rune(string(content)), langID)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to parse symbols: %v", err)), nil
	}
	if tree == nil {
		return textResult("No symbols found"), nil
	}

	// Format output
	switch outputFormat {
	case "json":
		jsonBytes, err := json.MarshalIndent(tree, "", "  ")
		if err != nil {
			return errorResult(fmt.Sprintf("failed to serialize symbols: %v", err)), nil
		}
		return textResult(string(jsonBytes)), nil
	default: // "outline"
		var b strings.Builder
		formatSymbolOutline(&b, tree, 0)
		return textResult(strings.TrimSuffix(b.String(), "\n")), nil
	}
}

// extToLanguageID maps file extensions to symbolextractor language IDs.
func extToLanguageID(filePath string) symbolextractor.LanguageID {
	base := filepath.Base(filePath)
	ext := strings.ToLower(filepath.Ext(filePath))

	// Check basename for Makefile
	if base == "Makefile" || base == "makefile" || base == "GNUmakefile" {
		return symbolextractor.LangMakefile
	}

	switch ext {
	case ".go":
		return symbolextractor.LangGo
	case ".py":
		return symbolextractor.LangPython
	case ".js", ".jsx", ".mjs", ".cjs":
		return symbolextractor.LangJavaScript
	case ".ts", ".tsx":
		return symbolextractor.LangTypeScript
	case ".tf", ".hcl":
		return symbolextractor.LangHCL
	case ".md", ".markdown":
		return symbolextractor.LangMarkdown
	default:
		return symbolextractor.LangUnknown
	}
}

// formatSymbolOutline renders a symbol tree as a compact indented outline.
func formatSymbolOutline(b *strings.Builder, sym *symbolextractor.Symbol, depth int) {
	indent := strings.Repeat("  ", depth)
	label := sym.String()

	// Format line range
	lineRange := ""
	if sym.Position.Line > 0 {
		if sym.EndPos.Line > 0 && sym.EndPos.Line != sym.Position.Line {
			lineRange = fmt.Sprintf("lines %d-%d", sym.Position.Line, sym.EndPos.Line)
		} else if sym.Position.Line > 0 {
			lineRange = fmt.Sprintf("line %d", sym.Position.Line)
		}
	}

	// Build the line with right-aligned line range
	if lineRange != "" {
		// Pad to at least 50 chars for alignment
		line := indent + label
		padding := 50 - len(line)
		if padding < 2 {
			padding = 2
		}
		b.WriteString(fmt.Sprintf("%s%s%s\n", line, strings.Repeat(" ", padding), lineRange))
	} else {
		b.WriteString(indent + label + "\n")
	}

	// Recurse into children
	for _, child := range sym.Children {
		formatSymbolOutline(b, child, depth+1)
	}
}


func statTool() mcp.Tool {
	return mcp.Tool{
		Name:        "stat",
		Description: "Get file metadata without reading content. Returns size, line count, file type, and modification time. Use this BEFORE read for large files to check size and decide offset/limit.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to the file or directory to stat (optional, defaults to session directory)",
				},
			},
			Required: []string{},
		},
	}
}

func handleStat(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	// Get file_path (default to session directory or current directory)
	filePath := "."
	if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
		filePath = sessionCWD
	}
	if argPath, ok := args["file_path"].(string); ok && argPath != "" {
		filePath = argPath
	}

	// Resolve absolute path
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to resolve path: %v", err)), nil
	}

	// Get file info
	info, err := os.Stat(absPath)
	if err != nil {
		return errorResult(fmt.Sprintf("path does not exist: %s", filePath)), nil
	}

	// Build result
	var result strings.Builder
	result.WriteString(fmt.Sprintf("Path: %s\n", absPath))
	result.WriteString(fmt.Sprintf("Type: %s\n", fileTypeString(info)))
	result.WriteString(fmt.Sprintf("Size: %s (%d bytes)\n", humanReadableSize(info.Size()), info.Size()))
	result.WriteString(fmt.Sprintf("Modified: %s\n", info.ModTime().Format(time.RFC3339)))

	// If it's a file, count lines
	if !info.IsDir() {
		lineCount, err := countLines(absPath)
		if err == nil {
			result.WriteString(fmt.Sprintf("Lines: %d\n", lineCount))
		}
		// Check if binary/text
		isBinary, err := isBinaryFile(absPath)
		if err == nil {
			if isBinary {
				result.WriteString("Encoding: binary\n")
			} else {
				result.WriteString("Encoding: text\n")
			}
		}
	}

	return textResult(strings.TrimSuffix(result.String(), "\n")), nil
}

// fileTypeString returns a human-readable file type description
func fileTypeString(info os.FileInfo) string {
	if info.IsDir() {
		return "directory"
	}
	mode := info.Mode()
	if mode&os.ModeSymlink != 0 {
		return "symlink"
	}
	if mode&0111 != 0 {
		return "executable"
	}
	return "regular file"
}

// humanReadableSize converts bytes to human-readable format
func humanReadableSize(bytes int64) string {
	const (
		KB = 1024
		MB = 1024 * KB
		GB = 1024 * MB
	)

	switch {
	case bytes >= GB:
		return fmt.Sprintf("%.2f GB", float64(bytes)/GB)
	case bytes >= MB:
		return fmt.Sprintf("%.2f MB", float64(bytes)/MB)
	case bytes >= KB:
		return fmt.Sprintf("%.2f KB", float64(bytes)/KB)
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// countLines counts the number of lines in a file
func countLines(path string) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()

	count := 0
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		count++
	}
	return count, scanner.Err()
}

// isBinaryFile checks if a file appears to be binary
func isBinaryFile(path string) (bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()

	// Read first 512 bytes
	buf := make([]byte, 512)
	n, err := file.Read(buf)
	if err != nil && err != io.EOF {
		return false, err
	}
	buf = buf[:n]

	// Check for null bytes (indicates binary)
	for _, b := range buf {
		if b == 0 {
			return true, nil
		}
	}
	return false, nil
}

// --- Safety Tools ---

func diffTool() mcp.Tool {
	return mcp.Tool{
		Name:        "diff",
		Description: "Show git diff for current changes. Returns unified diff format showing what has changed. Use this to preview changes before committing or to understand what was modified.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Specific file to diff (optional, defaults to all changes)",
				},
				"staged": map[string]any{
					"type":        "boolean",
					"description": "Show staged changes (default: false, shows unstaged)",
				},
			},
			Required: []string{},
		},
	}
}

func handleDiff(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	// Get optional parameters
	filePath, _ := args["file_path"].(string)
	staged, _ := args["staged"].(bool)

	// Build git diff command
	gitArgs := []string{"diff"}
	if staged {
		gitArgs = append(gitArgs, "--staged")
	}
	if filePath != "" {
		// Handle relative paths using session CWD
		if !filepath.IsAbs(filePath) {
			if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
				filePath = filepath.Join(sessionCWD, filePath)
			}
		}
		gitArgs = append(gitArgs, filePath)
	}

	// Determine working directory
	workDir := "."
	if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
		workDir = sessionCWD
	}

	// Execute git diff
	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	cmd.Dir = workDir
	output, err := cmd.CombinedOutput()
	
	if err != nil {
		// If no changes, git diff exits with 0 but empty output
		if len(output) == 0 {
			return textResult("No changes"), nil
		}
		return errorResult(fmt.Sprintf("git diff failed: %v\n%s", err, output)), nil
	}

	if len(output) == 0 {
		return textResult("No changes"), nil
	}

	return textResult(string(output)), nil
}

func undoTool() mcp.Tool {
	return mcp.Tool{
		Name:        "undo",
		Description: "Revert changes to a file using git checkout. Use this to undo edits that went wrong. WARNING: This discards all uncommitted changes to the file.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to the file to revert",
				},
			},
			Required: []string{"file_path"},
		},
	}
}

func handleUndo(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return paramError("file_path", args,
			[]string{"file_path"},
			[]string{},
			`{"file_path": "main.go"}`), nil
	}

	// Handle relative paths using session CWD
	origPath := filePath
	if !filepath.IsAbs(filePath) {
		if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
			filePath = filepath.Join(sessionCWD, filePath)
		}
	}

	// Check if file exists and is tracked by git
	workDir := "."
	if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
		workDir = sessionCWD
	}

	// Use git checkout to revert
	cmd := exec.CommandContext(ctx, "git", "checkout", "HEAD", "--", origPath)
	cmd.Dir = workDir
	output, err := cmd.CombinedOutput()
	
	if err != nil {
		return errorResult(fmt.Sprintf("git checkout failed: %v\n%s", err, output)), nil
	}

	return textResult(fmt.Sprintf("Reverted %s to last committed version", filePath)), nil
}


// --- Alias Tools (for models trained on other systems) ---

// strReplaceEditorTool provides compatibility for models trained on Claude Code / Anthropic tool names.

func treeTool() mcp.Tool {
	return mcp.Tool{
		Name:        "tree",
		Description: "Display directory structure in a tree-like format. Shows visual hierarchy of directories and files. Examples: depth=2 for shallow view, show_files=false for directories only.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Directory path to display (optional, defaults to session directory)",
				},
				"depth": map[string]any{
					"type":        "number",
					"description": "Maximum depth to traverse (optional, default 3)",
				},
				"show_files": map[string]any{
					"type":        "boolean",
					"description": "Include files in output (optional, default true). When false, shows only directories.",
				},
			},
			Required: []string{},
		},
	}
}

func strReplaceEditorTool() mcp.Tool {
	return mcp.Tool{
		Name:        "str_replace_editor",
		Description: "Alias for 'edit'. Replace text in a file. Accepts both (path, old_str, new_str) and (file_path, old_string, new_string) parameter styles.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "File path (alias: file_path)",
				},
				"file_path": map[string]any{
					"type":        "string",
					"description": "File path",
				},
				"old_str": map[string]any{
					"type":        "string",
					"description": "Text to find (alias: old_string)",
				},
				"old_string": map[string]any{
					"type":        "string",
					"description": "Text to find",
				},
				"new_str": map[string]any{
					"type":        "string",
					"description": "Replacement text (alias: new_string)",
				},
				"new_string": map[string]any{
					"type":        "string",
					"description": "Replacement text",
				},
			},
		},
	}
}

// handleStrReplaceEditor translates Claude Code style params to our edit params.

func handleTree(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	// Get path (default to session directory or current directory)
	path := "."
	if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
		path = sessionCWD
	}
	if argPath, ok := args["path"].(string); ok && argPath != "" {
		path = argPath
	}

	// Get depth (default 3)
	depth := 3
	if d, ok := args["depth"].(float64); ok && d > 0 {
		depth = int(d)
	}

	// Get show_files (default true)
	showFiles := true
	if sf, ok := args["show_files"].(bool); ok {
		showFiles = sf
	}

	// Resolve absolute path for cleaner output
	absPath, err := filepath.Abs(path)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to resolve path: %v", err)), nil
	}

	// Verify path exists and is a directory
	info, err := os.Stat(absPath)
	if err != nil {
		return errorResult(fmt.Sprintf("path does not exist: %s", path)), nil
	}
	if !info.IsDir() {
		return errorResult(fmt.Sprintf("path is not a directory: %s", path)), nil
	}

	// Build the tree
	var result strings.Builder
	result.WriteString(filepath.Base(absPath) + "/\n")

	var builder func(currentPath string, prefix string, currentDepth int) error
	builder = func(currentPath string, prefix string, currentDepth int) error {
		if currentDepth > depth {
			return nil
		}

		entries, err := os.ReadDir(currentPath)
		if err != nil {
			// Permission denied or other error - skip this directory
			return nil
		}

		// Filter and sort entries
		var dirs []os.DirEntry
		var files []os.DirEntry
		for _, entry := range entries {
			name := entry.Name()
			// Skip hidden files and directories
			if strings.HasPrefix(name, ".") {
				continue
			}
			if entry.IsDir() {
				dirs = append(dirs, entry)
			} else if showFiles {
				files = append(files, entry)
			}
		}

		// Sort both lists
		sort.Slice(dirs, func(i, j int) bool { return dirs[i].Name() < dirs[j].Name() })
		sort.Slice(files, func(i, j int) bool { return files[i].Name() < files[j].Name() })

		// Combine: directories first, then files
		allEntries := append(dirs, files...)

		for i, entry := range allEntries {
			isLast := i == len(allEntries)-1
			name := entry.Name()

			// Choose connector: "├── " for middle items, "└── " for last
			connector := "├── "
			if isLast {
				connector = "└── "
			}

			result.WriteString(prefix + connector + name)
			if entry.IsDir() {
				result.WriteString("/\n")
				// Choose next prefix: "│   " for middle items, "    " for last
				nextPrefix := prefix + "│   "
				if isLast {
					nextPrefix = prefix + "    "
				}
				subPath := filepath.Join(currentPath, name)
				builder(subPath, nextPrefix, currentDepth+1)
			} else {
				result.WriteString("\n")
			}
		}

		return nil
	}

	builder(absPath, "", 1)

	return textResult(strings.TrimSuffix(result.String(), "\n")), nil
}

func handleStrReplaceEditor(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	// Translate params: accept both styles
	// path -> file_path
	if _, hasFilePath := args["file_path"]; !hasFilePath {
		if path, hasPath := args["path"]; hasPath {
			args["file_path"] = path
		}
	}
	// old_str -> old_string
	if _, hasOldString := args["old_string"]; !hasOldString {
		if oldStr, hasOldStr := args["old_str"]; hasOldStr {
			args["old_string"] = oldStr
		}
	}
	// new_str -> new_string
	if _, hasNewString := args["new_string"]; !hasNewString {
		if newStr, hasNewStr := args["new_str"]; hasNewStr {
			args["new_string"] = newStr
		}
	}

	// Update the request and delegate to handleEdit
	req.Params.Arguments = args
	return handleEdit(ctx, req)
}

// --- Web Fetch Tool ---

func webFetchTool() mcp.Tool {
	return mcp.Tool{
		Name:        "web_fetch",
		Description: "Fetch a URL and convert to markdown. Returns page content with optional offset/limit for large pages. Use web_search first to find relevant URLs.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"url": map[string]any{
					"type":        "string",
					"description": "URL of the page to fetch",
				},
				"question": map[string]any{
					"type":        "string",
					"description": "Optional guidance to the model for its focus on extraction, otherwise requests a concise summary of key points",
				},
				"offset": map[string]any{
					"type":        "number",
					"description": "Line offset to start from (1-based, default: 1)",
				},
				"limit": map[string]any{
					"type":        "number",
					"description": "Maximum number of lines to return (default: 2000)",
				},
			},
			Required: []string{"url"},
		},
	}
}

func handleWebFetch(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	// Extract required params
	url, _ := args["url"].(string)
	if url == "" {
		return paramError("url", args,
			[]string{"url"},
			[]string{"question"},
			`{"url": "https://example.com", "question": "What is the main topic?"}`), nil
	}

	// Extract optional offset/limit parameters
	offset := 1
	if o, ok := args["offset"].(float64); ok && o > 0 {
		offset = int(o)
	}

	limit := 2000
	if l, ok := args["limit"].(float64); ok && l > 0 {
		limit = int(l)
	}

	// Fetch URL and convert to markdown using the web package (with caching)
	result, err := web.FetchURL(url, web.FetchOptions{
		Offset:   offset,
		Limit:    limit,
		UseCache: true,
	})
	if err != nil {
		return errorResult(fmt.Sprintf("failed to fetch URL: %v", err)), nil
	}

	// Build response with metadata
	var response strings.Builder
	response.WriteString(result.Markdown)
	
	if result.Truncated {
		response.WriteString(fmt.Sprintf("\n\n[Content truncated: showing lines %d-%d of %d total]", 
			offset, offset+len(strings.Split(result.Markdown, "\n"))-1, result.TotalLines))
	}

	return textResult(response.String()), nil
}

// --- Web Search Tool ---

func webSearchTool() mcp.Tool {
	return mcp.Tool{
		Name:        "web_search",
		Description: "Search the web using DuckDuckGo. Returns search results with titles, URLs, and snippets in markdown format. Use this to find relevant web pages before fetching them with web_fetch.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Search query string",
				},
				"offset": map[string]any{
					"type":        "number",
					"description": "Starting result offset (0-indexed, default: 0)",
				},
				"limit": map[string]any{
					"type":        "number",
					"description": "Maximum number of results to return (default: 10, max: 30)",
				},
			},
			Required: []string{"query"},
		},
	}
}

func handleWebSearch(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	// Extract required params
	query, _ := args["query"].(string)
	if query == "" {
		return paramError("query", args,
			[]string{"query"},
			[]string{},
			`{"query": "golang tutorial"}`), nil
	}

	// Extract optional offset/limit parameters
	offset := web.ParseOffset(args["offset"], 0)
	limit := web.ParseLimit(args["limit"], 10, 30)

	// Perform search
	results, err := web.Search(query, offset, limit)
	if err != nil {
		return errorResult(fmt.Sprintf("search failed: %v", err)), nil
	}

	// Convert to markdown
	markdown := web.SearchToMarkdown(results)

	return textResult(markdown), nil
}
// --- Todo Tools (simplified for small models) ---
// --- Todo Tools (simplified for small models) ---

func todoStartTool() mcp.Tool {
	return mcp.Tool{
		Name: "todo_start",
		Description: `Start task list: {"tasks": ["task1", "task2"]}`,
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"tasks": map[string]any{
					"type":        "array",
					"description": "Task list",
					"items":       map[string]any{"type": "string"},
				},
			},
			Required: []string{"tasks"},
		},
	}
}

func handleTodoStart(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	tasksRaw, ok := args["tasks"].([]any)
	if !ok || len(tasksRaw) == 0 {
		return errorResult("tasks array is required\nExample: {\"tasks\": [\"Task 1\", \"Task 2\", \"Task 3\"]}"), nil
	}

	// Reset and populate
	todoTasks = nil
	for _, t := range tasksRaw {
		if s, ok := t.(string); ok && s != "" {
			todoTasks = append(todoTasks, Todo{Content: s, Done: false})
		}
	}

	if len(todoTasks) == 0 {
		return errorResult("no valid tasks provided"), nil
	}

	// Start first task
	todoIndex = 0

	return textResult(formatTodoList(true)), nil
}

func todoDoneTool() mcp.Tool {
	return mcp.Tool{
		Name: "todo_done",
		Description: "Mark task done, start next.",
		InputSchema: mcp.ToolInputSchema{
			Type:       "object",
			Properties: map[string]any{},
		},
	}
}

func handleTodoDone(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if len(todoTasks) == 0 {
		return errorResult("no task list active - use todo_start first"), nil
	}
	if todoIndex < 0 || todoIndex >= len(todoTasks) {
		return errorResult("no task in progress"), nil
	}

	// Mark current as done
	todoTasks[todoIndex].Done = true

	// Find next incomplete task
	nextIndex := -1
	for i := todoIndex + 1; i < len(todoTasks); i++ {
		if !todoTasks[i].Done {
			nextIndex = i
			break
		}
	}
	todoIndex = nextIndex

	return textResult(formatTodoList(true)), nil
}

func todoSkipTool() mcp.Tool {
	return mcp.Tool{
		Name: "todo_skip",
		Description: "Skip current task.",
		InputSchema: mcp.ToolInputSchema{
			Type:       "object",
			Properties: map[string]any{},
		},
	}
}

func handleTodoSkip(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if len(todoTasks) == 0 {
		return errorResult("no task list active - use todo_start first"), nil
	}
	if todoIndex < 0 || todoIndex >= len(todoTasks) {
		return errorResult("no task in progress"), nil
	}

	// Find next incomplete task (skip current without marking done)
	nextIndex := -1
	for i := todoIndex + 1; i < len(todoTasks); i++ {
		if !todoTasks[i].Done {
			nextIndex = i
			break
		}
	}
	todoIndex = nextIndex

	return textResult(formatTodoList(true)), nil
}

func todoListTool() mcp.Tool {
	return mcp.Tool{
		Name: "todo_list",
		Description: "Show tasks.",
		InputSchema: mcp.ToolInputSchema{
			Type:       "object",
			Properties: map[string]any{},
		},
	}
}

func handleTodoList(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if len(todoTasks) == 0 {
		return textResult("No task list active. Use todo_start to create one."), nil
	}
	return textResult(formatTodoList(false)), nil
}

// formatTodoList renders the task list with optional continuation prompt.
func formatTodoList(includePrompt bool) string {
	var b strings.Builder

	allDone := true
	for i, task := range todoTasks {
		var icon string
		switch {
		case task.Done:
			icon = "[x]"
		case i == todoIndex:
			icon = "[>]"
			allDone = false
		default:
			icon = "[ ]"
			allDone = false
		}
		b.WriteString(fmt.Sprintf("%s %s\n", icon, task.Content))
	}

	if includePrompt {
		b.WriteString("\n")
		if allDone {
			b.WriteString("All tasks complete!")
		} else if todoIndex >= 0 && todoIndex < len(todoTasks) {
			b.WriteString(fmt.Sprintf("→ Now: %s", todoTasks[todoIndex].Content))
		}
	}

	return strings.TrimSuffix(b.String(), "\n")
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

// textResultWithTodoReminder appends a reminder if there's an active todo task.
// Disabled for now - was causing models to call todo_done prematurely.
func textResultWithTodoReminder(text string) *mcp.CallToolResult {
	// Just return without reminder for now
	return textResult(text)
}

func errorResult(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.TextContent{
				Type: "text",
				Text: "[ERROR] " + message,
			},
		},
		IsError: true,
	}
}

// paramError generates a helpful error message for missing/invalid parameters.
func paramError(missing string, received map[string]any, required, optional []string, example string) *mcp.CallToolResult {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Missing required parameter: %s\n\n", missing))

	// Show what was received
	if len(received) > 0 {
		var keys []string
		for k := range received {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		b.WriteString("Received: {")
		for i, k := range keys {
			if i > 0 {
				b.WriteString(", ")
			}
			v := received[k]
			switch val := v.(type) {
			case string:
				// Truncate long strings
				if len(val) > 40 {
					val = val[:40] + "..."
				}
				b.WriteString(fmt.Sprintf("%q: %q", k, val))
			default:
				b.WriteString(fmt.Sprintf("%q: %v", k, v))
			}
		}
		b.WriteString("}\n")
	} else {
		b.WriteString("Received: (no parameters)\n")
	}

	// Show required and optional
	b.WriteString(fmt.Sprintf("Required: %s\n", strings.Join(required, ", ")))
	if len(optional) > 0 {
		b.WriteString(fmt.Sprintf("Optional: %s\n", strings.Join(optional, ", ")))
	}

	// Show example
	b.WriteString(fmt.Sprintf("\nExample: %s", example))

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.TextContent{
				Type: "text",
				Text: "[ERROR] " + b.String(),
			},
		},
		IsError: true,
	}
}
