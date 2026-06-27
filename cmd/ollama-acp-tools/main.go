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
	"sync"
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
	s.AddTool(readFilesTool(), handleReadFiles)
	s.AddTool(editTool(), handleEdit)
	s.AddTool(writeTool(), handleWrite)
	s.AddTool(insertTool(), handleInsert)
	s.AddTool(symbolsTool(), handleSymbols)
	s.AddTool(replaceLinesTool(), handleReplaceLines)
	s.AddTool(treeTool(), handleTree)
	s.AddTool(statTool(), handleStat)

	// File management
	s.AddTool(moveTool(), handleMove)
	s.AddTool(copyTool(), handleCopy)
	s.AddTool(deleteTool(), handleDelete)

	// Safety tools
	s.AddTool(diffTool(), handleDiff)
	s.AddTool(undoTool(), handleUndo)
	s.AddTool(restoreLastEditTool(), handleRestoreLastEdit)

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
		Description: "Find files by name pattern. Returns list of matching file paths sorted by modification time (newest first). Use ** for recursive matching. Tip: Simple filenames like 'main.go' automatically search recursively ('**/main.go'). Respects .gitignore by default; set respect_gitignore=false to include ignored files.",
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
				"show_hidden": map[string]any{
					"type":        "boolean",
					"description": "Include dotfiles (names starting with '.') in results (optional, default true). Set false to exclude them.",
				},
				"respect_gitignore": map[string]any{
					"type":        "boolean",
					"description": "Exclude paths matched by .gitignore (optional, default true). Set false to include ignored files.",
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
			[]string{"path", "show_hidden", "respect_gitignore"},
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

	// show_hidden defaults to true (glob historically returned dotfiles).
	showHidden := true
	if sh, ok := args["show_hidden"].(bool); ok {
		showHidden = sh
	}

	// respect_gitignore defaults to true (aligns glob with grep/tree).
	respectGitignore := true
	if rg, ok := args["respect_gitignore"].(bool); ok {
		respectGitignore = rg
	}

	var gi *gitignore.GitIgnore
	if respectGitignore {
		gi = loadGitignore(absBase)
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

		name := filepath.Base(match)
		if !showHidden && isHidden(name) {
			continue
		}
		if gi != nil {
			relPath, _ := filepath.Rel(absBase, match)
			if ignoredBy(gi, relPath, info.IsDir()) {
				continue
			}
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
		Description: "Search inside files for text matching a regex pattern. Searches recursively, respects .gitignore. Default output shows matching lines with file:line:content format. Use context/before/after to show surrounding lines, and multiline=true to match across line boundaries.",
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
				"context": map[string]any{
					"type":        "integer",
					"description": "Number of context lines to show before AND after each match (optional, default: 0). Overrides before/after.",
				},
				"before": map[string]any{
					"type":        "integer",
					"description": "Number of context lines to show before each match (optional, default: 0). Ignored if context is set.",
				},
				"after": map[string]any{
					"type":        "integer",
					"description": "Number of context lines to show after each match (optional, default: 0). Ignored if context is set.",
				},
				"multiline": map[string]any{
					"type":        "boolean",
					"description": "Match pattern against the full file content (across line boundaries) instead of line-by-line (optional, default: false). Use 'context' to include surrounding lines. The regex must use (?s) or explicit \\n to span lines.",
				},
			},
			Required: []string{"pattern"},
		},
	}
}

// grepResult holds the search results for a single file.
//
// When context lines are requested, lines holds the full file content so the
// formatter can emit surrounding lines. When no context is requested, lines is
// left nil and only matches are reported (matching the original behaviour).
type grepResult struct {
	path    string
	lines   []string // full file lines (nil unless context > 0)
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
			[]string{"path", "glob", "output_mode", "context", "before", "after", "multiline"},
			`{"pattern": "func main", "glob": "*.go", "context": 3}`), nil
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

	// Parse context line counts. "context" sets both before and after; explicit
	// before/after are only used when context is absent.
	before, after := 0, 0
	if c, ok := parseNonNegInt(args["context"]); ok && c > 0 {
		before = c
		after = c
	} else {
		if b, ok := parseNonNegInt(args["before"]); ok {
			before = b
		}
		if a, ok := parseNonNegInt(args["after"]); ok {
			after = a
		}
	}
	wantContext := outputMode == "content" && (before > 0 || after > 0)

	// Multiline matching reads the whole file and runs the regex against the
	// full content, so patterns can span line boundaries (use (?s) or \n).
	multiline, _ := args["multiline"].(bool)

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
	gi := loadGitignore(absBase)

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

		// Search file contents. When context is requested the searcher returns
		// the full slice of file lines alongside the matches so the formatter
		// can print surrounding lines.
		matches, lines, err := searchFile(path, re, multiline, wantContext)
		if err != nil || len(matches) == 0 {
			return nil
		}

		results = append(results, grepResult{
			path:    path,
			lines:   lines,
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
		if wantContext {
			formatContentWithContext(&output, results, before, after)
		} else {
			for _, r := range results {
				for _, m := range r.matches {
					output.WriteString(fmt.Sprintf("%s:%d:%s\n", r.path, m.lineNum, m.line))
				}
			}
		}
	}

	return textResultWithTodoReminder(strings.TrimSuffix(output.String(), "\n")), nil
}

// formatContentWithContext prints matches with surrounding context lines.
// Overlapping context windows (and consecutive matches whose windows touch)
// are merged into a single block separated by "--" separators, so adjacent
// matches don't produce redundant repeated context.
func formatContentWithContext(out *strings.Builder, results []grepResult, before, after int) {
	for _, r := range results {
		lines := r.lines
		n := len(lines)
		// Build the set of line indices to print, merging adjacent ranges.
		type rng struct{ lo, hi int } // 1-based inclusive
		var ranges []rng
		for _, m := range r.matches {
			lo := max(1, m.lineNum-before)
			hi := min(n, m.lineNum+after)
			if len(ranges) > 0 && lo <= ranges[len(ranges)-1].hi+1 {
				// Overlaps or touches the previous range — merge.
				ranges[len(ranges)-1].hi = max(ranges[len(ranges)-1].hi, hi)
			} else {
				ranges = append(ranges, rng{lo, hi})
			}
		}
		first := true
		for _, rg := range ranges {
			if !first {
				out.WriteString("--\n")
			}
			first = false
			for i := rg.lo; i <= rg.hi; i++ {
				marker := " "
				if isMatchLine(r.matches, i) {
					marker = ">"
				}
				out.WriteString(fmt.Sprintf("%s %s:%d:%s\n", marker, r.path, i, lines[i-1]))
			}
		}
	}
}

// isMatchLine reports whether any match occurs on the given 1-based line.
func isMatchLine(matches []grepMatch, line int) bool {
	for _, m := range matches {
		if m.lineNum == line {
			return true
		}
	}
	return false
}

// parseNonNegInt extracts a non-negative integer from an any (float64 or int).
func parseNonNegInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	}
	return 0, false
}

// searchFile searches a file for matches of the given regex.
//
// When multiline is true the regex is run against the full file content and
// each match's line number is derived from its byte offset. When wantContext
// is true the file lines are also returned so the caller can print surrounding
// lines; for multiline matches that span multiple lines the first line is
// used as the match line number.
//
// Long lines are handled with a 1 MiB scanner buffer instead of the default
// 64 KiB. Lines that exceed even that are reported with a truncation marker.
func searchFile(path string, re *regexp.Regexp, multiline, wantContext bool) (matches []grepMatch, lines []string, err error) {
	if multiline || wantContext {
		// Read the whole file once; we need all lines either for context output
		// or for multiline matching against the full content.
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil, nil, rerr
		}
		content := string(data)
		lines = splitLinesKeep(content)

		if multiline {
			for _, loc := range re.FindAllStringIndex(content, -1) {
				lineNum := 1 + strings.Count(content[:loc[0]], "\n")
				// Extract the matched text, but collapse it to a single
				// representative line for the match record so the standard
				// content formatter stays readable.
				matched := content[loc[0]:loc[1]]
				if idx := strings.Index(matched, "\n"); idx >= 0 {
					matched = matched[:idx]
				}
				if len(matched) > maxLineLength {
					matched = matched[:maxLineLength] + " [line truncated]"
				}
				matches = append(matches, grepMatch{
					lineNum: lineNum,
					line:    matched,
				})
			}
		} else {
			for i, line := range lines {
				if re.MatchString(line) {
					shown := line
					if len(shown) > maxLineLength {
						shown = shown[:maxLineLength] + " [line truncated]"
					}
					matches = append(matches, grepMatch{
						lineNum: i + 1,
						line:    shown,
					})
				}
			}
		}
		return matches, lines, nil
	}

	// Fast path: line-by-line scan, no context needed. Use a large scanner
	// buffer so long lines aren't silently dropped.
	file, ferr := os.Open(path)
	if ferr != nil {
		return nil, nil, ferr
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20) // up to 1 MiB per line
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := scanner.Text()
		if re.MatchString(line) {
			shown := line
			if len(shown) > maxLineLength {
				shown = shown[:maxLineLength] + " [line truncated]"
			}
			matches = append(matches, grepMatch{
				lineNum: lineNum,
				line:    shown,
			})
		}
	}

	return matches, nil, scanner.Err()
}

// splitLinesKeep splits content into lines, preserving the line structure that
// "1-based line N" refers to. It mirrors bufio.Scanner semantics: a trailing
// newline does not produce an extra empty line, but content that ends without
// a newline still yields its final line.
func splitLinesKeep(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	// strings.Split adds a trailing "" when content ends with "\n"; drop it so
	// line numbering matches the scanner-based path.
	if strings.HasSuffix(s, "\n") {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// loadGitignore reads and compiles a .gitignore file from dir if present.
// Returns nil when no .gitignore exists or it fails to compile (callers treat
// nil as "no filtering"). Shared by glob, grep, and tree so they apply the
// same ignore rules.
func loadGitignore(dir string) *gitignore.GitIgnore {
	gitignorePath := filepath.Join(dir, ".gitignore")
	if _, err := os.Stat(gitignorePath); err != nil {
		return nil
	}
	gi, err := gitignore.CompileIgnoreFile(gitignorePath)
	if err != nil {
		return nil
	}
	return gi
}

// isHidden reports whether name is a dotfile/dotdir (e.g. ".env", ".github").
func isHidden(name string) bool {
	return strings.HasPrefix(name, ".")
}

// ignoredBy reports whether relPath (relative to the gitignore root) is
// ignored. For directories, a pattern like "ignored/" only matches the dir
// itself (and its contents) but go-gitignore's MatchesPath may not flag the
// bare "ignored" path, so we also test the trailing-slash form. For files the
// plain form suffices.
func ignoredBy(gi *gitignore.GitIgnore, relPath string, isDir bool) bool {
	if gi == nil {
		return false
	}
	if gi.MatchesPath(relPath) {
		return true
	}
	if isDir {
		return gi.MatchesPath(relPath + "/")
	}
	return false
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

	result, err := readFileSection(filePath, offset, limit, showLineNumbers)
	if err != nil {
		return errorResult(err.Error()), nil
	}

	return textResultWithTodoReminder(result), nil
}

// readFileSection reads a slice of a file [offset, offset+limit) with optional
// line-number prefixes, truncating over-long lines and appending a truncation
// notice when the section is shorter than the file. Shared by read and
// read_files so both tools apply identical formatting.
func readFileSection(filePath string, offset, limit int, showLineNumbers bool) (string, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return "", fmt.Errorf("failed to open file: %v", err)
	}
	defer file.Close()

	var output strings.Builder
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20) // tolerate long lines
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
		return "", fmt.Errorf("error reading file: %v", err)
	}

	if linesRead == 0 {
		if offset > 1 {
			return fmt.Sprintf("No content at offset %d (file may be shorter)", offset), nil
		}
		return "(empty file)", nil
	}

	result := strings.TrimSuffix(output.String(), "\n")
	if truncated {
		lastLine := offset + linesRead - 1
		result += fmt.Sprintf("\n\n[WARNING: output truncated. Showing lines %d-%d of %d total. Use offset=%d to continue reading.]", offset, lastLine, totalLines, lastLine+1)
	}
	return result, nil
}

// --- Batch read tool ---

func readFilesTool() mcp.Tool {
	return mcp.Tool{
		Name:        "read_files",
		Description: "Read multiple files in a single call. Returns each file's contents under a path header. Args: file_paths (array, required), plus shared offset/limit/line_numbers applied to every file. Faster than N separate read calls for 'read all files matching X' workflows. Missing files or directories are reported inline per file rather than failing the whole call.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_paths": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Array of file paths to read",
				},
				"offset": map[string]any{
					"type":        "integer",
					"description": "Start from this line number for every file (default: 1)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum lines per file (default: 2000)",
				},
				"line_numbers": map[string]any{
					"type":        "boolean",
					"description": "Prefix each line with its line number (default: true)",
				},
			},
			Required: []string{"file_paths"},
		},
	}
}

func handleReadFiles(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	pathsRaw, ok := args["file_paths"].([]any)
	if !ok || len(pathsRaw) == 0 {
		return paramError("file_paths", args,
			[]string{"file_paths"},
			[]string{"offset", "limit", "line_numbers"},
			`{"file_paths": ["a.go", "b.go"]}`), nil
	}

	offset := 1
	if o, ok := args["offset"].(float64); ok && o > 0 {
		offset = int(o)
	}
	limit := defaultReadLimit
	if l, ok := args["limit"].(float64); ok && l > 0 {
		limit = int(l)
	}
	showLineNumbers := true
	if ln, ok := args["line_numbers"].(bool); ok {
		showLineNumbers = ln
	}

	sessionCWD := os.Getenv("ACP_SESSION_CWD")

	var out strings.Builder
	for _, p := range pathsRaw {
		filePath, _ := p.(string)
		if filePath == "" {
			continue
		}
		if !filepath.IsAbs(filePath) && sessionCWD != "" {
			filePath = filepath.Join(sessionCWD, filePath)
		}

		// File header.
		out.WriteString("══════ " + filePath + " ══════\n")

		info, err := os.Stat(filePath)
		if err != nil {
			out.WriteString("[ERROR] file does not exist\n\n")
			continue
		}
		if info.IsDir() {
			out.WriteString("[ERROR] path is a directory\n\n")
			continue
		}

		content, err := readFileSection(filePath, offset, limit, showLineNumbers)
		if err != nil {
			out.WriteString("[ERROR] " + err.Error() + "\n\n")
			continue
		}
		out.WriteString(content)
		out.WriteString("\n\n")
	}

	return textResult(strings.TrimRight(out.String(), "\n")), nil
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

	snapshotBeforeEdit(filePath)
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
	// Always snapshot: for an existing file this captures the prior content;
	// for a new file snapshotBeforeEdit records an empty sentinel so a
	// restore_last_edit can delete the freshly-created file.
	snapshotBeforeEdit(filePath)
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
// --- File management tools (move/copy/delete) ---

func moveTool() mcp.Tool {
	return mcp.Tool{
		Name:        "move",
		Description: "Move or rename a file or directory. The source is removed after copying. Parent directories of the destination are created if needed. Fails if the destination already exists (use delete first).",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"src": map[string]any{
					"type":        "string",
					"description": "Path to the file or directory to move",
				},
				"dst": map[string]any{
					"type":        "string",
					"description": "Destination path",
				},
			},
			Required: []string{"src", "dst"},
		},
	}
}

func copyTool() mcp.Tool {
	return mcp.Tool{
		Name:        "copy",
		Description: "Copy a file or directory (recursively). The source is preserved. Parent directories of the destination are created if needed. Fails if the destination already exists (use delete first).",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"src": map[string]any{
					"type":        "string",
					"description": "Path to the file or directory to copy",
				},
				"dst": map[string]any{
					"type":        "string",
					"description": "Destination path",
				},
			},
			Required: []string{"src", "dst"},
		},
	}
}

func deleteTool() mcp.Tool {
	return mcp.Tool{
		Name:        "delete",
		Description: "Delete a file or directory. For directories, set recursive=true to remove the directory and all its contents. WARNING: this is permanent (not a trash operation) and cannot be undone by undo/restore.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to the file or directory to delete",
				},
				"recursive": map[string]any{
					"type":        "boolean",
					"description": "When deleting a directory, remove it and all its contents (optional, default false). Required for non-empty directories.",
				},
			},
			Required: []string{"file_path"},
		},
	}
}

// resolvePath joins a relative path with the session CWD, leaving absolute paths
// unchanged. Used by the file-management tools so they honour the session CWD
// the same way edit/write do.
func resolvePath(p string) string {
	if !filepath.IsAbs(p) {
		if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
			p = filepath.Join(sessionCWD, p)
		}
	}
	return p
}

func handleMove(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	src, _ := args["src"].(string)
	dst, _ := args["dst"].(string)
	if src == "" {
		return paramError("src", args, []string{"src", "dst"}, nil, `{"src": "old.go", "dst": "new.go"}`), nil
	}
	if dst == "" {
		return paramError("dst", args, []string{"src", "dst"}, nil, `{"src": "old.go", "dst": "new.go"}`), nil
	}

	src = resolvePath(src)
	dst = resolvePath(dst)

	// Source must exist.
	srcInfo, err := os.Stat(src)
	if err != nil {
		return errorResult(fmt.Sprintf("source does not exist: %s", src)), nil
	}
	// Destination must NOT exist (avoid clobbering; the agent should delete first).
	if _, err := os.Stat(dst); err == nil {
		return errorResult(fmt.Sprintf("destination already exists: %s (delete it first if you intend to overwrite)", dst)), nil
	}

	// Ensure the destination's parent directory exists.
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return errorResult(fmt.Sprintf("failed to create destination directory: %v", err)), nil
	}

	// Try a fast rename first; it works within the same filesystem.
	if err := os.Rename(src, dst); err == nil {
		return textResult(fmt.Sprintf("Moved %s -> %s", src, dst)), nil
	}
	// Fall back to copy + remove for cross-filesystem moves.
	if srcInfo.IsDir() {
		if err := copyDir(src, dst); err != nil {
			return errorResult(fmt.Sprintf("move (copy phase) failed: %v", err)), nil
		}
	} else {
		if err := copyFileContents(src, dst, srcInfo.Mode()); err != nil {
			return errorResult(fmt.Sprintf("move (copy phase) failed: %v", err)), nil
		}
	}
	if err := os.RemoveAll(src); err != nil {
		// Source removal failed — best-effort cleanup of the partial copy.
		_ = os.RemoveAll(dst)
		return errorResult(fmt.Sprintf("move (remove phase) failed: %v", err)), nil
	}
	return textResult(fmt.Sprintf("Moved %s -> %s", src, dst)), nil
}

func handleCopy(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	src, _ := args["src"].(string)
	dst, _ := args["dst"].(string)
	if src == "" {
		return paramError("src", args, []string{"src", "dst"}, nil, `{"src": "orig.go", "dst": "copy.go"}`), nil
	}
	if dst == "" {
		return paramError("dst", args, []string{"src", "dst"}, nil, `{"src": "orig.go", "dst": "copy.go"}`), nil
	}

	src = resolvePath(src)
	dst = resolvePath(dst)

	srcInfo, err := os.Stat(src)
	if err != nil {
		return errorResult(fmt.Sprintf("source does not exist: %s", src)), nil
	}
	if _, err := os.Stat(dst); err == nil {
		return errorResult(fmt.Sprintf("destination already exists: %s (delete it first if you intend to overwrite)", dst)), nil
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return errorResult(fmt.Sprintf("failed to create destination directory: %v", err)), nil
	}

	if srcInfo.IsDir() {
		if err := copyDir(src, dst); err != nil {
			return errorResult(fmt.Sprintf("copy failed: %v", err)), nil
		}
	} else {
		if err := copyFileContents(src, dst, srcInfo.Mode()); err != nil {
			return errorResult(fmt.Sprintf("copy failed: %v", err)), nil
		}
	}
	return textResult(fmt.Sprintf("Copied %s -> %s", src, dst)), nil
}

func handleDelete(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return paramError("file_path", args, []string{"file_path"}, []string{"recursive"}, `{"file_path": "old.go"}`), nil
	}

	recursive, _ := args["recursive"].(bool)
	filePath = resolvePath(filePath)

	info, err := os.Stat(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("path does not exist: %s", filePath)), nil
	}

	if info.IsDir() && !recursive {
		// Non-recursive delete of a directory: only succeed if empty.
		if err := os.Remove(filePath); err != nil {
			return errorResult(fmt.Sprintf("cannot remove non-empty directory without recursive=true: %v", err)), nil
		}
	} else {
		if err := os.RemoveAll(filePath); err != nil {
			return errorResult(fmt.Sprintf("delete failed: %v", err)), nil
		}
	}
	return textResult(fmt.Sprintf("Deleted %s", filePath)), nil
}

// copyFileContents copies a single file's bytes and mode from src to dst.
func copyFileContents(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

// copyDir recursively copies a directory tree, preserving file modes. It does
// not follow symlinks: symlink entries are copied as symlinks.
func copyDir(src, dst string) error {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, srcInfo.Mode()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		s := filepath.Join(src, entry.Name())
		d := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			if err := copyDir(s, d); err != nil {
				return err
			}
		} else if entry.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(s)
			if err != nil {
				return err
			}
			if err := os.Symlink(target, d); err != nil {
				return err
			}
		} else {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if err := copyFileContents(s, d, info.Mode()); err != nil {
				return err
			}
		}
	}
	return nil
}
// --- Edit journal (non-destructive undo) ---
//
// The edit journal captures the *prior* content of a file the first time it is
// modified in a session, keyed by absolute path. This lets restore_last_edit
// revert just the agent's most recent edit to that file — without discarding
// other uncommitted changes the way `undo` (git checkout HEAD -- <file>) does.
//
// Only one snapshot per file is kept at a time; the snapshot is cleared once
// restored. New files (no prior content) get an empty-content sentinel so a
// restore deletes the file again.
//
// The journal is process-local (in-memory) and lives for the lifetime of the
// ollama-acp-tools process. It is best-effort: if the process restarts the
// journal is lost and the agent falls back to git-based undo.

var editJournal = struct {
	sync.Mutex
	m map[string]string // absPath -> prior content ("" means file did not exist)
}{m: make(map[string]string)}

// snapshotBeforeEdit records the current content of filePath (or "" if it
// doesn't exist yet) in the journal, but only when there isn't already a
// snapshot for that path. This means the journal always reflects the state
// before the FIRST edit in a chain, so repeated edits to the same file are all
// revertable to the pre-edit baseline in one restore.
func snapshotBeforeEdit(filePath string) {
	editJournal.Lock()
	defer editJournal.Unlock()
	if _, has := editJournal.m[filePath]; has {
		return // keep the earliest snapshot
	}
	if data, err := os.ReadFile(filePath); err == nil {
		editJournal.m[filePath] = string(data)
	} else {
		// File doesn't exist or is unreadable — record empty sentinel so a
		// restore can delete a freshly-created file.
		editJournal.m[filePath] = ""
	}
}

// popSnapshot removes and returns the journal snapshot for filePath, if any.
func popSnapshot(filePath string) (string, bool) {
	editJournal.Lock()
	defer editJournal.Unlock()
	content, ok := editJournal.m[filePath]
	if ok {
		delete(editJournal.m, filePath)
	}
	return content, ok
}

func restoreLastEditTool() mcp.Tool {
	return mcp.Tool{
		Name:        "restore_last_edit",
		Description: "Revert the agent's most recent edit to a file using the in-process edit journal, without touching git. Unlike undo (which discards ALL uncommitted changes via git checkout), this restores only the content captured before the first edit in the current session. Falls back to git-based undo if no journal snapshot exists for the file.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to the file to restore",
				},
			},
			Required: []string{"file_path"},
		},
	}
}

func handleRestoreLastEdit(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return paramError("file_path", args, []string{"file_path"}, nil, `{"file_path": "main.go"}`), nil
	}

	absPath := resolvePath(filePath)

	content, has := popSnapshot(absPath)
	if !has {
		// No journal entry — fall back to git-based undo so the tool remains
		// useful across process restarts / edits made before this session.
		return handleUndo(ctx, req)
	}

	// If the snapshot is empty (""), the file did not exist before the edit —
	// delete the freshly-created file.
	if content == "" {
		if err := os.Remove(absPath); err != nil && !os.IsNotExist(err) {
			return errorResult(fmt.Sprintf("failed to remove freshly-created file: %v", err)), nil
		}
		return textResult(fmt.Sprintf("Restored %s (removed — file was created this session)", absPath)), nil
	}

	// Preserve current file mode if the file exists; otherwise default to 0644.
	mode := os.FileMode(0644)
	if info, err := os.Stat(absPath); err == nil {
		mode = info.Mode()
	}
	if err := os.WriteFile(absPath, []byte(content), mode); err != nil {
		// Re-insert the snapshot so a retry can work.
		editJournal.Lock()
		editJournal.m[absPath] = content
		editJournal.Unlock()
		return errorResult(fmt.Sprintf("failed to write restored content: %v", err)), nil
	}
	return textResult(fmt.Sprintf("Restored %s to pre-edit content (journal snapshot)", absPath)), nil
}

func insertTool() mcp.Tool {
	return mcp.Tool{
		Name:        "insert",
		Description: "Insert new content into an EXISTING file at a specific line number. Use symbols tool first to find line numbers. Content will be inserted BEFORE the specified line.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"file_path": map[string]any{
					"type":        "string",
					"description": "Path to the file to modify",
				},
				"line": map[string]any{
					"type":        "integer",
					"description": "Line number to insert before (1-based). Use symbols tool to find line numbers. Example: line=42 inserts before line 42.",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Content to insert (will be placed on its own line(s))",
				},
			},
			Required: []string{"file_path", "line", "content"},
		},
	}
}

func handleInsert(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	insertRequired := []string{"file_path", "line", "content"}
	insertExample := `{"file_path": "main.go", "line": 45, "content": "func newFunc() {}\n"}`

	filePath, _ := args["file_path"].(string)
	if filePath == "" {
		return paramError("file_path", args, insertRequired, nil, insertExample), nil
	}

	content, _ := args["content"].(string)
	if content == "" {
		return paramError("content", args, insertRequired, nil, insertExample), nil
	}

	// Extract line number (now required)
	lineNum := 0
	if line, hasLine := args["line"].(float64); hasLine && line > 0 {
		lineNum = int(line)
	}
	if lineNum <= 0 {
		return paramError("line", args, insertRequired, nil, insertExample), nil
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

	// Validate line number
	if lineNum > len(lines)+1 {
		return errorResult(fmt.Sprintf("line %d is beyond end of file (%d lines)", lineNum, len(lines))), nil
	}

	// Insert before the specified line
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

	snapshotBeforeEdit(filePath)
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

	snapshotBeforeEdit(filePath)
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
	case ".rs":
		return symbolextractor.LangRust
	case ".java":
		return symbolextractor.LangJava
	case ".c", ".h":
		return symbolextractor.LangC
	case ".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx":
		return symbolextractor.LangCPP
	case ".rb":
		return symbolextractor.LangRuby
	case ".css", ".scss", ".sass", ".less":
		return symbolextractor.LangCSS
	case ".json":
		return symbolextractor.LangJSON
	case ".yaml", ".yml":
		return symbolextractor.LangYAML
	case ".html", ".htm":
		return symbolextractor.LangHTML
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
		Description: "Display directory structure in a tree-like format. Shows visual hierarchy of directories and files. Examples: depth=2 for shallow view, show_files=false for directories only. Dotfiles and git-ignored paths are hidden by default; set show_hidden=true or respect_gitignore=false to override.",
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
				"show_hidden": map[string]any{
					"type":        "boolean",
					"description": "Include dotfiles/dotdirs (names starting with '.') in output (optional, default false). Note: .git is always skipped regardless of this flag.",
				},
				"respect_gitignore": map[string]any{
					"type":        "boolean",
					"description": "Skip paths matched by .gitignore (optional, default true). Set false to show ignored files.",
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

	// Get show_hidden (default false)
	showHidden := false
	if sh, ok := args["show_hidden"].(bool); ok {
		showHidden = sh
	}

	// Get respect_gitignore (default true)
	respectGitignore := true
	if rg, ok := args["respect_gitignore"].(bool); ok {
		respectGitignore = rg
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

	// Load .gitignore (absPath is the tree root, used as the base for
	// computing relative paths that gitignore patterns match against).
	var gi *gitignore.GitIgnore
	if respectGitignore {
		gi = loadGitignore(absPath)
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
			// .git is always skipped, even with show_hidden=true.
			if name == ".git" {
				continue
			}
			// Skip hidden files and directories unless show_hidden.
			if !showHidden && isHidden(name) {
				continue
			}
			// Apply gitignore (relative to the tree root).
			if gi != nil {
				relPath, _ := filepath.Rel(absPath, filepath.Join(currentPath, name))
				if ignoredBy(gi, relPath, entry.IsDir()) {
					continue
				}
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
