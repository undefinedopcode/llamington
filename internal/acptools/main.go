package acptools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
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
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/undefinedopcode/ollama-acp/internal/sessiontools"
	"github.com/undefinedopcode/ollama-acp/internal/symbolextractor"
	"github.com/undefinedopcode/ollama-acp/pkg/web"
)

// Run serves the tool surface over stdio. When ACP_TOOLS_SOCKET is set it
// proxies the owning llamington session's tools; otherwise it serves the
// standalone hardcoded tool set. It backs `llamington mcp-tools` and the
// deprecated cmd/ollama-acp-tools wrapper.
func Run() {
	// Bridge mode: when ACP_TOOLS_SOCKET is set, this process becomes a pure
	// proxy — it asks the llamington bridge (over the socket) which tools the
	// session has and forwards every call back. See internal/sessiontools.
	if sock := os.Getenv(sessiontools.SocketEnvVar); sock != "" {
		serveBridgeMode(sock)
		return
	}
	serveStandalone()
}

// serveStandalone runs the hardcoded tool set (the historical behavior when
// the binary is used outside a llamington session, or with ExposeACPTools).
func serveStandalone() {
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

	// Safety tools. undo_edit is the single revert tool: it restores the agent's
	// most recent edit from the in-process journal and falls back to git checkout
	// only when no snapshot exists. It supersedes the former `undo` (git-only) and
	// `restore_last_edit` (journal) tools, which were merged to shrink the surface.
	s.AddTool(diffTool(), handleDiff)
	s.AddTool(undoEditTool(), handleUndoEdit)

	// Aliases for models trained on other tool-using systems
	s.AddTool(strReplaceEditorTool(), handleStrReplaceEditor)
	// Web tools
	s.AddTool(webFetchTool(), handleWebFetch)
	s.AddTool(webSearchTool(), handleWebSearch)

	// Run stdio server
	if err := server.ServeStdio(s); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}

// serveBridgeMode proxies the llamington session's tool surface: list from the
// bridge, register each as an MCP tool, forward calls back. Tool logic stays
// in the bridge process; this binary only converts wire formats.
func serveBridgeMode(sock string) {
	client := &sessiontools.Client{
		SocketPath: sock,
		SessionID:  os.Getenv(sessiontools.SessionEnvVar),
	}

	ctx := context.Background()
	specs, err := client.ListTools(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "session tools: cannot list from bridge (%v)\n", err)
		os.Exit(1)
	}

	s := server.NewMCPServer(
		"ollama-acp-tools",
		"1.0.0",
		server.WithToolCapabilities(true),
	)

	registered := 0
	for _, spec := range specs {
		mcpTool, err := spec.ToMCP()
		if err != nil {
			fmt.Fprintf(os.Stderr, "session tools: skipping %s: %v\n", spec.Name, err)
			continue
		}
		name := spec.Name // capture per-iteration
		s.AddTool(mcpTool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			result, err := client.CallTool(ctx, name, req.GetArguments())
			if err != nil {
				// Surface handler/dispatch errors as tool errors so the model
				// sees them rather than a dead MCP channel.
				return mcp.NewToolResultError(err.Error()), nil
			}
			return mcp.NewToolResultText(result), nil
		})
		registered++
	}
	fmt.Fprintf(os.Stderr, "session tools: bridge mode, %d tools from session %s\n", registered, client.SessionID)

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
		return paramError("pattern", nil,
			[]string{"pattern"},
			[]string{"path", "show_hidden", "respect_gitignore"},
			`{"pattern": "**/*.go"}`), nil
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

	// stack holds the .gitignore files active at the current point in the walk,
	// pushed on directory entry and popped on leave, so a .gitignore inside a
	// subdirectory (e.g. frontend/.gitignore) is honored with its patterns
	// scoped to that subdirectory, exactly as git does.
	var stack *ignoreStack
	if respectGitignore {
		stack = newIgnoreStack()
	}

	// Validate the pattern up front so a bad pattern is a clean error rather than
	// silently matching nothing during the walk.
	if !doublestar.ValidatePattern(pattern) {
		return errorResult(fmt.Sprintf("invalid glob pattern: %s", pattern)), nil
	}

	// Walk the tree and match each file against the pattern, pruning ignored
	// directories DURING traversal instead of globbing the whole tree and
	// filtering afterward. .git is always skipped, and with respect_gitignore any
	// directory matched by an active .gitignore (root or nested) is skipped with
	// SkipDir, so large ignored trees are never descended into. Directories
	// pruned here are never entered, so a nested negation cannot re-include a
	// path beneath a higher-level exclusion (git has the same limitation).
	var files []fileWithTime
	walkErr := filepath.WalkDir(absBase, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // skip entries we can't access
		}

		relPath, _ := filepath.Rel(absBase, path)

		if stack != nil {
			stack.popNonAncestors(path)
		}

		if d.IsDir() {
			if path == absBase {
				if stack != nil {
					stack.push(path)
				}
				return nil
			}
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			if stack != nil && stack.ignored(path, true) {
				return filepath.SkipDir
			}
			// Push this directory's own .gitignore (if any) for its descendants.
			// It is scoped to descendants, so it does not affect the dir itself.
			if stack != nil {
				stack.push(path)
			}
			return nil
		}

		// Match the file's path (relative to the base, slash-separated) against
		// the pattern. This mirrors the previous FilepathGlob semantics: '*' does
		// not cross '/', and a leading '**/' matches at any depth (including zero).
		matched, merr := doublestar.Match(pattern, filepath.ToSlash(relPath))
		if merr != nil || !matched {
			return nil
		}

		if !showHidden && isHidden(d.Name()) {
			return nil
		}
		if stack != nil && stack.ignored(path, false) {
			return nil
		}

		info, ierr := d.Info()
		if ierr != nil {
			return nil // file vanished mid-walk
		}
		files = append(files, fileWithTime{
			path:    path,
			modTime: info.ModTime(),
		})
		return nil
	})
	if walkErr != nil {
		return errorResult(fmt.Sprintf("error walking directory: %v", walkErr)), nil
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
		Description: "Search inside files for text matching a regex pattern. Searches recursively, respects .gitignore. Default output shows matching lines with file:line:content format. Use context/before/after to show surrounding lines, and multiline=true to match across line boundaries. The path argument may be a file (searches just that file) or a directory (searches recursively).",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Regex pattern to search for. Examples: 'func main', 'TODO', 'import.*fmt'",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "File or directory to search in (optional, defaults to session directory). When given a file, searches just that file; when given a directory, searches it recursively.",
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
		return paramError("pattern", nil,
			[]string{"pattern"},
			[]string{"path", "glob", "output_mode", "context", "before", "after", "multiline"},
			`{"pattern": "func main", "glob": "*.go", "context": 3}`), nil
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
	// results is populated either by searching a single file (when path points
	// at a regular file) or by walking a directory tree below.
	var results []grepResult

	if !info.IsDir() {
		// path is a regular file: search it directly. Many callers pass a file
		// path expecting per-file grep, so honor that instead of erroring.
		absPath, aerr := filepath.Abs(basePath)
		if aerr != nil {
			return errorResult(fmt.Sprintf("failed to resolve path: %v", aerr)), nil
		}
		// Skip binary files (like `grep -I`), matching the directory-walk path.
		if binary, berr := isBinaryFile(absPath); berr == nil && binary {
			return textResult("No matches found"), nil
		}
		matches, lines, serr := searchFile(absPath, re, multiline, wantContext)
		if serr != nil || len(matches) == 0 {
			return textResult("No matches found"), nil
		}
		results = append(results, grepResult{
			path:    absPath,
			lines:   lines,
			matches: matches,
		})
	} else {
		// Make base path absolute
		absBase, err := filepath.Abs(basePath)
		if err != nil {
			return errorResult(fmt.Sprintf("failed to resolve path: %v", err)), nil
		}

		// stack holds the .gitignore files active at the current point in the walk,
		// pushed on directory entry and popped on leave, so nested .gitignore files
		// (e.g. frontend/.gitignore) are honored with their patterns scoped to their
		// own subdirectory, exactly as git does.
		stack := newIgnoreStack()

		// Walk directory and search files
		err = filepath.WalkDir(absBase, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil // Skip files we can't access
			}

			// Get relative path for the glob filter below.
			relPath, _ := filepath.Rel(absBase, path)

			stack.popNonAncestors(path)

			// Prune ignored directories DURING traversal so large ignored trees
			// (e.g. node_modules) are never descended into. .git is always skipped;
			// directories matched by any active .gitignore (root or nested) are
			// skipped with SkipDir. Pruned directories are never entered, so a nested
			// negation cannot re-include a path beneath a higher-level exclusion (git
			// has the same limitation).
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				if path != absBase && stack.ignored(path, true) {
					return filepath.SkipDir
				}
				// Push this directory's own .gitignore (if any) for its descendants.
				stack.push(path)
				return nil
			}

			// Check gitignore for files
			if stack.ignored(path, false) {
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

			// Skip binary files (like `grep -I`): matching against them produces
			// noise, and their long/NUL-laden lines can trip the scanner.
			if binary, berr := isBinaryFile(path); berr == nil && binary {
				return nil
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
	}

	// Format output based on mode
	if len(results) == 0 {
		return textResult("No matches found"), nil
	}

	var output strings.Builder
	truncated := false
	byteTruncated := false

	// budgetLeft returns false when the formatted output has reached the
	// total byte cap. Callers check it in their write loops so a few very
	// long matched lines can't blow the budget even when the match count is
	// small.
	budgetLeft := func() bool {
		if output.Len() < maxGrepOutputBytes {
			return true
		}
		byteTruncated = true
		return false
	}

	switch outputMode {
	case "files_with_matches":
		for i, r := range results {
			if i >= maxGrepMatches {
				truncated = true
				break
			}
			if !budgetLeft() {
				break
			}
			output.WriteString(r.path)
			output.WriteString("\n")
		}

	case "count":
		for i, r := range results {
			if i >= maxGrepMatches {
				truncated = true
				break
			}
			if !budgetLeft() {
				break
			}
			output.WriteString(fmt.Sprintf("%s:%d\n", r.path, len(r.matches)))
		}

	default: // "content"
		// Cap the total number of match lines so a broad pattern can't flood the
		// model's context. Capping match count (rather than reformatting after the
		// fact) keeps the context-merging formatter unchanged.
		capped, cut := capGrepMatches(results, maxGrepMatches)
		truncated = cut
		if wantContext {
			formatContentWithContext(&output, capped, before, after, budgetLeft, &byteTruncated)
		} else {
			for _, r := range capped {
				for _, m := range r.matches {
					if !budgetLeft() {
						break
					}
					output.WriteString(fmt.Sprintf("%s:%d:%s\n", r.path, m.lineNum, m.line))
				}
				if !budgetLeft() {
					break
				}
			}
		}
	}

	out := strings.TrimSuffix(output.String(), "\n")
	if truncated {
		out += fmt.Sprintf("\n\n[Results truncated at %d matches. Narrow your search: "+
			"use a more specific pattern, add a glob filter, or switch to "+
			"output_mode=files_with_matches or output_mode=count.]", maxGrepMatches)
	}
	if byteTruncated && !truncated {
		out += fmt.Sprintf("\n\n[Output truncated at %d bytes: a few matched lines were very long. "+
			"Narrow your search with a more specific pattern or a glob filter, or switch to "+
			"output_mode=count.]", maxGrepOutputBytes)
	}
	return textResult(out), nil
}

// capGrepMatches limits the cumulative number of match lines across results to at
// most limit, returning the (possibly shortened) results and whether anything was
// dropped. It preserves whole-file grouping order and only trims the trailing files.
func capGrepMatches(results []grepResult, limit int) ([]grepResult, bool) {
	total := 0
	for _, r := range results {
		total += len(r.matches)
	}
	if total <= limit {
		return results, false
	}
	capped := make([]grepResult, 0, len(results))
	remaining := limit
	for _, r := range results {
		if remaining <= 0 {
			break
		}
		if len(r.matches) > remaining {
			r.matches = r.matches[:remaining]
		}
		capped = append(capped, r)
		remaining -= len(r.matches)
	}
	return capped, true
}

// formatContentWithContext prints matches with surrounding context lines.
// Overlapping context windows (and consecutive matches whose windows touch)
// are merged into a single block separated by "--" separators, so adjacent
// matches don't produce redundant repeated context. budgetLeft is checked
// before each write so a few very long lines can't exceed the output byte
// budget; *byteTruncated is set true when the budget is hit.
func formatContentWithContext(out *strings.Builder, results []grepResult, before, after int, budgetLeft func() bool, byteTruncated *bool) {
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
				if !budgetLeft() {
					return
				}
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
// Negative values are rejected (returns ok=false) so callers like grep's
// before/after context can't be fed a negative count (e.g. before=-2).
func parseNonNegInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if n < 0 {
			return 0, false
		}
		return int(n), true
	case int:
		if n < 0 {
			return 0, false
		}
		return n, true
	}
	return 0, false
}

// truncateBytes returns the longest prefix of s that is at most maxBytes bytes
// long without splitting a UTF-8 rune. This keeps line-truncation markers from
// emitting a mangled partial rune (which would render as a replacement char).
func truncateBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	// Back up to the start of the rune that straddles the cut point.
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// scannerLineErr turns a bufio.Scanner error into an actionable message. The
// common failure is bufio.ErrTooLong — a single line exceeding the scan buffer,
// which almost always means the file is minified or binary rather than
// line-oriented text.
func scannerLineErr(err error) string {
	if errors.Is(err, bufio.ErrTooLong) {
		return "file contains a line too long to read (over 1MB) — this usually means it is minified or binary. Run `stat` to check its size and encoding, or use a tool suited to binary data."
	}
	return fmt.Sprintf("error reading file: %v", err)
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
					matched = truncateBytes(matched, maxLineLength) + " [line truncated]"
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
						shown = truncateBytes(shown, maxLineLength) + " [line truncated]"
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
				shown = truncateBytes(shown, maxLineLength) + " [line truncated]"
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

// isHidden reports whether name is a dotfile/dotdir (e.g. ".env", ".github").
func isHidden(name string) bool {
	return strings.HasPrefix(name, ".")
}

// --- Nested .gitignore support -------------------------------------------
//
// git resolves ignore rules from a stack of .gitignore files, one per
// directory level from the repository root down to the file being checked.
// Patterns in a .gitignore are interpreted relative to that file's own
// directory, and a deeper file's patterns override a shallower file's.
// The helpers below implement that model dependency-free (built on the
// already-present doublestar glob matcher, which is a glob library, not a
// gitignore library):
//
//   - gitPattern      one compiled line from a .gitignore.
//   - gitIgnoreFile   all patterns from a single .gitignore, tagged with the
//                     absolute directory they are scoped to.
//   - ignoreStack     the stack of gitIgnoreFile active for the directory the
//                     walk is currently inside.
//
// The walk pushes a directory's .gitignore on entry and pops it on leave, so
// the stack always reflects exactly the files git would consult.

// gitPattern is one compiled .gitignore line.
type gitPattern struct {
	glob     string // pattern body, leading '/' and trailing '/' stripped
	negate   bool   // leading '!' -> re-include
	dirOnly  bool   // trailing '/' -> matches directories only
	anchored bool   // had a '/' at start or middle -> matched from the .gitignore dir
}

// matches reports whether rel (slash-separated, relative to the pattern's
// .gitignore directory) is matched by this pattern. An anchored pattern is
// matched against the full relative path; an unanchored pattern matches the
// path's basename at any depth (git semantics: a slash-free pattern applies at
// every level below the .gitignore).
func (p gitPattern) matches(rel string, isDir bool) bool {
	if p.dirOnly && !isDir {
		return false
	}
	target := rel
	if !p.anchored {
		if i := strings.LastIndex(rel, "/"); i >= 0 {
			target = rel[i+1:]
		}
	}
	ok, err := doublestar.Match(p.glob, target)
	return err == nil && ok
}

// compileGitPattern parses a single .gitignore line. It returns ok=false for
// blank lines and comments.
func compileGitPattern(line string) (gitPattern, bool) {
	// Strip a trailing CR (Windows line endings) and unescaped trailing spaces.
	line = strings.TrimRight(line, "\r")
	line = strings.TrimRight(line, " ")
	if line == "" {
		return gitPattern{}, false
	}
	// A leading '\' escapes an otherwise-special first char ('#' or '!').
	if strings.HasPrefix(line, "\\#") || strings.HasPrefix(line, "\\!") {
		line = line[1:]
		return gitPattern{glob: line, anchored: strings.Contains(line, "/")}, true
	}
	if strings.HasPrefix(line, "#") {
		return gitPattern{}, false
	}

	var p gitPattern
	if strings.HasPrefix(line, "!") {
		p.negate = true
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") {
		p.dirOnly = true
		line = strings.TrimSuffix(line, "/")
	}
	// A separator at the start or middle anchors the pattern to the .gitignore
	// directory; a slash-free pattern floats to any depth. Detect before
	// stripping the leading slash so a leading '/' still counts as anchored.
	p.anchored = strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	if line == "" {
		return gitPattern{}, false
	}
	p.glob = line
	return p, true
}

// gitIgnoreFile holds the compiled patterns of one .gitignore, scoped to dir.
type gitIgnoreFile struct {
	dir      string
	patterns []gitPattern
}

// evaluate applies the file's patterns to rel (relative to the file's dir) in
// order. git's rule is "last matching pattern wins", so a later negation can
// re-include a path an earlier pattern ignored. matched reports whether any
// pattern applied; ignore is the resulting state when it did.
func (f *gitIgnoreFile) evaluate(rel string, isDir bool) (ignore, matched bool) {
	for _, p := range f.patterns {
		if p.matches(rel, isDir) {
			ignore = !p.negate
			matched = true
		}
	}
	return ignore, matched
}

// loadGitignoreFile reads and compiles the .gitignore in dir, if any. Returns
// nil when no .gitignore exists or it has no usable patterns.
func loadGitignoreFile(dir string) *gitIgnoreFile {
	path := filepath.Join(dir, ".gitignore")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	f := &gitIgnoreFile{dir: dir}
	for _, line := range strings.Split(string(data), "\n") {
		if p, ok := compileGitPattern(line); ok {
			f.patterns = append(f.patterns, p)
		}
	}
	if len(f.patterns) == 0 {
		return nil
	}
	return f
}

// ignoreStack is the set of .gitignore files active for the directory the walk
// is currently inside, ordered shallow (repo root) to deep.
type ignoreStack struct {
	files []*gitIgnoreFile
}

func newIgnoreStack() *ignoreStack { return &ignoreStack{} }

// push loads dir's .gitignore (if present) onto the stack and reports whether
// one was pushed. Callers that pair push with popOne (e.g. the recursive tree
// builder) use the return value to keep the stack balanced.
func (s *ignoreStack) push(dir string) bool {
	if f := loadGitignoreFile(dir); f != nil {
		s.files = append(s.files, f)
		return true
	}
	return false
}

// popOne removes the most recently pushed .gitignore.
func (s *ignoreStack) popOne() {
	if n := len(s.files); n > 0 {
		s.files = s.files[:n-1]
	}
}

// popNonAncestors drops any .gitignore whose directory is no longer an ancestor
// of path. WalkDir has no leave callback, so this is called on entry to each
// path to shed matchers for sibling subtrees already fully traversed. Because
// the stack is strictly nested (each entry's dir is a descendant of the one
// below), popping from the top until an ancestor is found is sufficient.
func (s *ignoreStack) popNonAncestors(path string) {
	for len(s.files) > 0 {
		dir := s.files[len(s.files)-1].dir
		if path == dir || strings.HasPrefix(path, dir+string(filepath.Separator)) {
			return
		}
		s.popOne()
	}
}

// ignored reports whether path (absolute) is ignored by the active stack.
// Files are evaluated shallow-to-deep so a deeper .gitignore overrides a
// shallower one, matching git's precedence.
func (s *ignoreStack) ignored(path string, isDir bool) bool {
	ignored := false
	for _, f := range s.files {
		rel, err := filepath.Rel(f.dir, path)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if rel == "." || strings.HasPrefix(rel, "../") {
			continue
		}
		if state, matched := f.evaluate(rel, isDir); matched {
			ignored = state
		}
	}
	return ignored
}

const (
	defaultReadLimit = 2000
	maxLineLength    = 2000
	// maxGrepMatches caps how many match lines (content mode) or files
	// (files_with_matches/count) a single grep returns, so a broad pattern
	// can't flood the model's context. The response notes when it applies.
	maxGrepMatches = 200
	// maxGrepOutputBytes caps the total formatted output a single grep can
	// return across all modes. A match-count cap alone doesn't bound size: a
	// handful of very long matched lines (e.g. minified JS) can each hit the
	// per-line limit and still produce tens of KB. This byte budget is the
	// backstop; the response notes when it applies.
	maxGrepOutputBytes = 32 * 1024
	// maxReadOutputBytes caps the total output of a single read (and each file
	// in read_files). The line limit alone doesn't bound size: a file of many
	// short lines slips a 40KB+ payload into the model's context in one call.
	// The truncation notice tells the model how to continue with offset.
	maxReadOutputBytes = 32 * 1024
	// maxReadFilesOutputBytes caps the combined output of one read_files call;
	// remaining files are listed as skipped rather than read.
	maxReadFilesOutputBytes = 64 * 1024
)

func readTool() mcp.Tool {
	return mcp.Tool{
		Name:        "read",
		Description: "Read file contents with line numbers (format: '     1\\tline text'). Use offset/limit to read specific sections of large files. Examples: offset=100, limit=50 to read lines 100-150. Output is capped at 32KB per call; prefer grep or targeted offset/limit over reading whole large files.",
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

	filePath := filePathArg(args)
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

	// Short-circuit binary files: reading them as text produces garbage and
	// floods the model's context. Point at stat for metadata instead.
	if binary, berr := isBinaryFile(filePath); berr == nil && binary {
		return errorResult(fmt.Sprintf("file appears to be binary: %s — reading it as text would produce garbage. Use `stat` for its size/type, or a tool suited to binary data.", filePath)), nil
	}

	result, err := readFileSection(filePath, offset, limit, showLineNumbers)
	if err != nil {
		return errorResult(err.Error()), nil
	}

	return textResult(result), nil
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
	byteTruncated := false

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
			line = truncateBytes(line, maxLineLength) + "..."
		}

		// Format output (optionally with line numbers)
		var formatted string
		if showLineNumbers {
			formatted = fmt.Sprintf("%6d\t%s\n", lineNum, line)
		} else {
			formatted = line + "\n"
		}

		// Byte budget: the line limit alone doesn't bound output size, so stop
		// before this line would push the section past the cap. Always emit at
		// least one line so a read never returns empty-with-warning.
		if linesRead > 0 && output.Len()+len(formatted) > maxReadOutputBytes {
			byteTruncated = true
			break
		}
		output.WriteString(formatted)
		linesRead++
	}

	// Count remaining lines to detect truncation
	truncated := byteTruncated
	totalLines := lineNum
	if linesRead >= limit || byteTruncated {
		// The loop consumed a line it didn't emit (the limit/budget break), so
		// remaining lines resume from the scanner's current position.
		for scanner.Scan() {
			totalLines++
		}
		if totalLines > lineNum {
			truncated = true
		}
	}

	if err := scanner.Err(); err != nil {
		return "", errors.New(scannerLineErr(err))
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
		if byteTruncated {
			result += fmt.Sprintf("\n\n[WARNING: output truncated at %dKB. Showing lines %d-%d of %d total. Use offset=%d to continue reading, but prefer grep or a targeted offset/limit over reading the whole file.]", maxReadOutputBytes/1024, offset, lastLine, totalLines, lastLine+1)
		} else {
			result += fmt.Sprintf("\n\n[WARNING: output truncated. Showing lines %d-%d of %d total. Use offset=%d to continue reading.]", offset, lastLine, totalLines, lastLine+1)
		}
	}
	return result, nil
}

// --- Batch read tool ---

func readFilesTool() mcp.Tool {
	return mcp.Tool{
		Name:        "read_files",
		Description: "Read multiple files in a single call. Returns each file's contents under a path header. Args: file_paths (array, required), plus shared offset/limit/line_numbers applied to every file. Faster than N separate read calls for 'read all files matching X' workflows. Missing files or directories are reported inline per file rather than failing the whole call. Output is capped at 32KB per file and 64KB per call; files past the cap are listed as skipped.",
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
	var skipped []string
	for _, p := range pathsRaw {
		filePath, _ := p.(string)
		if filePath == "" {
			continue
		}
		if !filepath.IsAbs(filePath) && sessionCWD != "" {
			filePath = filepath.Join(sessionCWD, filePath)
		}

		// Batch byte budget: once the combined output is over the cap, list the
		// remaining files as skipped instead of reading them.
		if out.Len() >= maxReadFilesOutputBytes {
			skipped = append(skipped, filePath)
			continue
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

	if len(skipped) > 0 {
		out.WriteString(fmt.Sprintf("[WARNING: combined output reached the %dKB batch cap; %d file(s) not read: %s. Read them individually, or use grep to target what you need.]\n",
			maxReadFilesOutputBytes/1024, len(skipped), strings.Join(skipped, ", ")))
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

	filePath := filePathArg(args)
	if filePath == "" {
		return paramError("file_path", args, editRequired, editOptional, editExample), nil
	}

	oldString, _ := args["old_string"].(string)
	if oldString == "" {
		return paramError("old_string", args, editRequired, editOptional, editExample), nil
	}

	// new_string may be explicitly empty (a deletion), but the key must be
	// present. A small model that forgets the param must not silently wipe the
	// matched text — distinguish key-absent (paramError) from explicitly "".
	newString, hasNewString := args["new_string"].(string)
	if !hasNewString {
		return paramError("new_string", args, editRequired, editOptional, editExample), nil
	}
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

	// If exact match fails, try whitespace-normalized matching. Use the true
	// count of matching windows so the multiple-occurrence guard below fires on
	// ambiguous fuzzy matches instead of silently editing the first one.
	if count == 0 {
		match, fuzzyCount := findFuzzyWhitespaceMatch(contentStr, oldString)
		if fuzzyCount > 0 {
			oldString = match
			count = fuzzyCount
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
		return textResult(fmt.Sprintf("%s\n\n%s", successMsg, formatValidationError(filePath, validationErr))), nil
	}

	return textResult(successMsg), nil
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

// findFuzzyWhitespaceMatch tries to find a match using whitespace-tolerant
// comparison. It returns the actual (original-whitespace) string from content
// for the FIRST matching window, plus the number of distinct windows that match.
// The count lets callers apply the same multiple-occurrence guard the exact-match
// path uses: an empty target or no match yields count 0; an ambiguous target
// yields count > 1 (matched windows are non-overlapping, mirroring strings.Count).
func findFuzzyWhitespaceMatch(content, target string) (string, int) {
	normalizedTarget := normalizeWhitespace(target)
	// An empty (or whitespace-only) target must not match every window.
	if normalizedTarget == "" {
		return "", 0
	}
	targetLines := strings.Split(normalizedTarget, "\n")
	contentLines := strings.Split(content, "\n")

	if len(targetLines) > len(contentLines) {
		return "", 0
	}

	// Slide window over content lines looking for normalized matches. Count all
	// matching windows so callers can detect ambiguity; skip past a matched
	// window so counting stays non-overlapping like the exact-match path.
	firstMatch := ""
	count := 0
	for i := 0; i <= len(contentLines)-len(targetLines); {
		match := true
		for j := 0; j < len(targetLines); j++ {
			if normalizeWhitespace(contentLines[i+j]) != targetLines[j] {
				match = false
				break
			}
		}
		if match {
			if count == 0 {
				// Preserve the original whitespace of the first matched window.
				matchedLines := contentLines[i : i+len(targetLines)]
				firstMatch = strings.Join(matchedLines, "\n")
			}
			count++
			i += len(targetLines)
			continue
		}
		i++
	}
	return firstMatch, count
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

	filePath := filePathArg(args)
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
	// undo_edit can delete the freshly-created file.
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
		return textResult(fmt.Sprintf("%s\n\n%s", successMsg, formatValidationError(filePath, validationErr))), nil
	}

	return textResult(successMsg), nil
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

// filePathArg returns the file-path argument, accepting BOTH the documented
// "file_path" name and the shorter "path" alias. Each file tool keeps a single
// primary name in its schema (so docs/tests don't churn); this adds handler-side
// tolerance so a model that emits the other reasonable spelling still succeeds
// instead of tripping a "missing required parameter" dead end.
func filePathArg(args map[string]any) string {
	if p, ok := args["file_path"].(string); ok && p != "" {
		return p
	}
	if p, ok := args["path"].(string); ok && p != "" {
		return p
	}
	return ""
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

	filePath := filePathArg(args)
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
// modified in a session, keyed by absolute path. This lets undo_edit
// revert just the agent's most recent edit to that file — without discarding
// other uncommitted changes the way `undo` (git checkout HEAD -- <file>) does.
//
// Only one snapshot per file is kept at a time; the snapshot is cleared once
// restored (and also when `undo` git-reverts the file, so a later restore can't
// resurrect stale pre-edit content over the git-restored version). A file that
// did not exist before the edit is recorded with existed=false so a restore
// deletes the freshly-created file. A file that existed but couldn't be read
// (permissions, or larger than journalMaxEntryBytes) is recorded with
// unreadable=true — crucially NOT as "did not exist" — so a restore falls back
// to git-based undo instead of DELETING a real file.
//
// The journal is process-local (in-memory) and lives for the lifetime of the
// ollama-acp-tools process. It is best-effort: if the process restarts the
// journal is lost and the agent falls back to git-based undo.
//
// Size is bounded to keep the journal from holding full prior contents for
// every file touched, forever: at most journalMaxEntries files are tracked
// (LRU eviction of the least-recently-snapshotted), and any single file larger
// than journalMaxEntryBytes is recorded as unreadable rather than copied into
// memory.

const (
	journalMaxEntries    = 128
	journalMaxEntryBytes = 5 << 20 // 5 MiB
)

// journalEntry captures the pre-edit state of a file.
type journalEntry struct {
	content    string // prior file content (valid only when existed && !unreadable)
	existed    bool   // whether the file existed before the edit
	unreadable bool   // prior content couldn't be captured; restore must use git
}

var editJournal = struct {
	sync.Mutex
	m     map[string]*journalEntry
	order []string // absPaths, least-recently-snapshotted first (LRU)
}{m: make(map[string]*journalEntry)}

// journalSetLocked inserts an entry and evicts the oldest entries beyond the
// cap. Caller must hold editJournal.Mutex.
func journalSetLocked(path string, e *journalEntry) {
	if _, exists := editJournal.m[path]; !exists {
		editJournal.order = append(editJournal.order, path)
	}
	editJournal.m[path] = e
	for len(editJournal.order) > journalMaxEntries {
		oldest := editJournal.order[0]
		editJournal.order = editJournal.order[1:]
		delete(editJournal.m, oldest)
	}
}

// journalDeleteLocked removes an entry from the map and the LRU order slice.
// Caller must hold editJournal.Mutex.
func journalDeleteLocked(path string) {
	if _, ok := editJournal.m[path]; !ok {
		return
	}
	delete(editJournal.m, path)
	for i, p := range editJournal.order {
		if p == path {
			editJournal.order = append(editJournal.order[:i], editJournal.order[i+1:]...)
			break
		}
	}
}

// snapshotBeforeEdit records the current state of filePath in the journal, but
// only when there isn't already a snapshot for that path. This means the
// journal always reflects the state before the FIRST edit in a chain, so
// repeated edits to the same file are all revertable to the pre-edit baseline
// in one restore.
func snapshotBeforeEdit(filePath string) {
	editJournal.Lock()
	defer editJournal.Unlock()
	if _, has := editJournal.m[filePath]; has {
		return // keep the earliest snapshot
	}

	data, err := os.ReadFile(filePath)
	switch {
	case err == nil:
		if len(data) > journalMaxEntryBytes {
			// Too large to hold in memory — record existence but no content so
			// a restore falls back to git rather than truncating.
			journalSetLocked(filePath, &journalEntry{existed: true, unreadable: true})
			return
		}
		journalSetLocked(filePath, &journalEntry{content: string(data), existed: true})
	case os.IsNotExist(err):
		// Genuinely new file — a restore should delete it again.
		journalSetLocked(filePath, &journalEntry{existed: false})
	default:
		// Existing-but-unreadable (e.g. permission denied). Must NOT be recorded
		// as "did not exist" or a later restore would DELETE a real file.
		journalSetLocked(filePath, &journalEntry{existed: true, unreadable: true})
	}
}

// popSnapshot removes and returns the journal snapshot for filePath, if any.
func popSnapshot(filePath string) (*journalEntry, bool) {
	editJournal.Lock()
	defer editJournal.Unlock()
	e, ok := editJournal.m[filePath]
	if ok {
		journalDeleteLocked(filePath)
	}
	return e, ok
}

// clearSnapshot drops any journal snapshot for filePath. Used after a git-based
// undo so a subsequent undo_edit can't resurrect stale pre-edit content
// over the version git just restored.
func clearSnapshot(filePath string) {
	editJournal.Lock()
	defer editJournal.Unlock()
	journalDeleteLocked(filePath)
}

func undoEditTool() mcp.Tool {
	return mcp.Tool{
		Name:        "undo_edit",
		Description: "Revert the agent's most recent edit to a file. Restores the content captured in the in-process edit journal before the first edit of the current session — reverting ONLY that edit, without touching other uncommitted changes. If no journal snapshot exists (e.g. the edit predates this process), falls back to git checkout, which discards ALL uncommitted changes to the file. Use right after an edit goes wrong.",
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

// handleUndoEdit implements the merged undo_edit tool: journal-first, git
// fallback. Named handleRestoreLastEdit historically; the journal + TOOL-4 edge
// cases it relies on are documented above the edit-journal section.
func handleUndoEdit(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	filePath := filePathArg(args)
	if filePath == "" {
		return paramError("file_path", args, []string{"file_path"}, nil, `{"file_path": "main.go"}`), nil
	}

	absPath := resolvePath(filePath)

	entry, has := popSnapshot(absPath)
	if !has {
		// No journal entry — fall back to git-based undo so the tool remains
		// useful across process restarts / edits made before this session.
		return handleUndo(ctx, req)
	}

	// The file did not exist before the edit — delete the freshly-created file.
	if !entry.existed {
		if err := os.Remove(absPath); err != nil && !os.IsNotExist(err) {
			return errorResult(fmt.Sprintf("failed to remove freshly-created file: %v", err)), nil
		}
		return textResult(fmt.Sprintf("Restored %s (removed — file was created this session)", absPath)), nil
	}

	// The prior content couldn't be captured (unreadable or too large). Deleting
	// or writing "" here would be data loss, so fall back to git-based undo.
	if entry.unreadable {
		return handleUndo(ctx, req)
	}

	// Preserve current file mode if the file exists; otherwise default to 0644.
	mode := os.FileMode(0644)
	if info, err := os.Stat(absPath); err == nil {
		mode = info.Mode()
	}
	if err := os.WriteFile(absPath, []byte(entry.content), mode); err != nil {
		// Re-insert the snapshot so a retry can work.
		editJournal.Lock()
		journalSetLocked(absPath, entry)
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

	filePath := filePathArg(args)
	if filePath == "" {
		return paramError("file_path", args, insertRequired, nil, insertExample), nil
	}

	// content may be explicitly empty (inserting a blank line), but the key must
	// be present. Distinguish key-absent (paramError) from "" — mirroring the
	// new_string handling in handleEdit — so a deliberate empty insert isn't
	// rejected with a misleading "missing required parameter".
	content, hasContent := args["content"].(string)
	if !hasContent {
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

	// Split into logical lines without the phantom trailing "" that
	// strings.Split produces for files ending in "\n"; len(lines) is then the
	// true line count. Remember the trailing-newline state so we can restore it
	// on write instead of gaining or losing a final blank line.
	fileStr := string(fileContent)
	hadTrailingNL := strings.HasSuffix(fileStr, "\n")
	lines := splitLinesKeep(fileStr)

	// Validate line number
	if lineNum > len(lines)+1 {
		return errorResult(fmt.Sprintf("line %d is beyond end of file (%d lines)", lineNum, len(lines))), nil
	}

	// Insert before the specified line. Split the inserted content the same way
	// so content ending in "\n" (as the schema example shows) does not add an
	// extra blank line.
	idx := lineNum - 1 // Convert to 0-based
	insertLines := splitLinesKeep(content)
	// Explicit empty content means "insert a blank line": splitLinesKeep("")
	// yields no lines, so materialize a single empty line rather than a no-op.
	if len(insertLines) == 0 {
		insertLines = []string{""}
	}
	var newLines []string
	newLines = append(newLines, lines[:idx]...)
	newLines = append(newLines, insertLines...)
	newLines = append(newLines, lines[idx:]...)

	newContent := strings.Join(newLines, "\n")
	if hadTrailingNL {
		newContent += "\n"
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

	successMsg := fmt.Sprintf("Inserted at line %d", lineNum)

	// Check for syntax errors
	if validationErr, err := validateFile(filePath); err == nil && validationErr != "" {
		return textResult(fmt.Sprintf("%s\n\n%s", successMsg, formatValidationError(filePath, validationErr))), nil
	}

	return textResult(successMsg), nil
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

	filePath := filePathArg(args)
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

	// Split without the phantom trailing "" from files ending in "\n"; len(lines)
	// is then the true line count so end_line can't address a nonexistent blank
	// line past EOF. Preserve the trailing-newline state for the write below.
	fileStr := string(fileContent)
	hadTrailingNL := strings.HasSuffix(fileStr, "\n")
	lines := splitLinesKeep(fileStr)

	if endLine > len(lines) {
		return errorResult(fmt.Sprintf("end_line %d is beyond end of file (%d lines)", endLine, len(lines))), nil
	}

	// Capture old content before replacement (for diff display in UI)
	oldLines := lines[startLine-1 : endLine]
	oldContent := strings.Join(oldLines, "\n")

	// Build new content: lines before + replacement + lines after. Split the
	// replacement the same way so content ending in "\n" doesn't add a blank
	// line; empty new_content deletes the range.
	oldCount := endLine - startLine + 1
	replacementLines := splitLinesKeep(newContent)

	var newLines []string
	newLines = append(newLines, lines[:startLine-1]...)
	newLines = append(newLines, replacementLines...)
	newLines = append(newLines, lines[endLine:]...)

	result := strings.Join(newLines, "\n")
	if hadTrailingNL {
		result += "\n"
	}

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

	// Check for syntax errors
	if validationErr, err := validateFile(filePath); err == nil && validationErr != "" {
		successMsg = fmt.Sprintf("%s\n\n%s", successMsg, formatValidationError(filePath, validationErr))
	}

	// Model-facing text is the plain success message; old_content travels in a
	// separate content item for the TUI diff (see replaceLinesResult).
	return replaceLinesResult(successMsg, oldContent), nil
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

	filePath := filePathArg(args)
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
	if p := filePathArg(args); p != "" {
		filePath = p
	}

	// Resolve absolute path
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to resolve path: %v", err)), nil
	}

	// Get file info. Use Lstat (not Stat) so a symlink reports as a symlink
	// instead of being transparently resolved to its target — otherwise the
	// symlink branch below is dead and `stat` lies about the path's real type.
	info, err := os.Lstat(absPath)
	if err != nil {
		return errorResult(fmt.Sprintf("path does not exist: %s", filePath)), nil
	}

	isSymlink := info.Mode()&os.ModeSymlink != 0

	// Build result
	var result strings.Builder
	result.WriteString(fmt.Sprintf("Path: %s\n", absPath))
	result.WriteString(fmt.Sprintf("Type: %s\n", fileTypeString(info)))
	result.WriteString(fmt.Sprintf("Size: %s (%d bytes)\n", humanReadableSize(info.Size()), info.Size()))
	result.WriteString(fmt.Sprintf("Modified: %s\n", info.ModTime().Format(time.RFC3339)))

	// For a symlink, print the target and whether it resolves.
	if isSymlink {
		if target, lerr := os.Readlink(absPath); lerr == nil {
			result.WriteString(fmt.Sprintf("Target: %s", target))
			if _, serr := os.Stat(absPath); serr != nil {
				result.WriteString(" (broken)")
			}
			result.WriteString("\n")
		}
	}

	// If it's a regular file (not a symlink or dir), count lines.
	if !info.IsDir() && !isSymlink {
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
	filePath := filePathArg(args)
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

// handleUndo performs a git-based revert (git checkout HEAD -- <file>). It is no
// longer a standalone tool; it is the fallback path for undo_edit when the edit
// journal has no snapshot for the file. WARNING: discards ALL uncommitted
// changes to the file.
func handleUndo(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	filePath := filePathArg(args)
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

	// Drop any journal snapshot for this path: the file now matches HEAD, so a
	// later undo_edit must not resurrect stale pre-edit content on top.
	clearSnapshot(filePath)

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
					"type":        "integer",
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
		Description: "Command-dispatched file editor compatible with the Anthropic str_replace_editor tool. Set 'command' to one of: view (read a file, optionally a line range), create (write a new file), str_replace (replace exact text), insert (insert text after a line). Internally routed to this toolset's read/write/edit/insert so edits share the same validation and undo journal.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"command": map[string]any{
					"type":        "string",
					"enum":        []string{"view", "create", "str_replace", "insert"},
					"description": "Operation to perform: 'view', 'create', 'str_replace', or 'insert'.",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Path to the file (absolute or relative to the session directory).",
				},
				"file_text": map[string]any{
					"type":        "string",
					"description": "For command=create: the full content of the new file.",
				},
				"old_str": map[string]any{
					"type":        "string",
					"description": "For command=str_replace: the exact text to find (must match the file exactly, including whitespace).",
				},
				"new_str": map[string]any{
					"type":        "string",
					"description": "For command=str_replace: the replacement text (omit or empty to delete old_str). For command=insert: the text to insert.",
				},
				"insert_line": map[string]any{
					"type":        "integer",
					"description": "For command=insert: insert new_str AFTER this 1-based line number. Use 0 to insert at the very beginning of the file.",
				},
				"view_range": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "integer"},
					"description": "For command=view: optional [start_line, end_line] (1-based, inclusive). Use -1 as end_line to read to end of file.",
				},
			},
			Required: []string{"command", "path"},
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

	// stack holds the .gitignore files active for the directory currently being
	// listed. Each recursion pushes the directory's own .gitignore on entry and
	// pops it on return, so nested .gitignore files are honored with patterns
	// scoped to their own subdirectory, exactly as git does.
	var stack *ignoreStack
	if respectGitignore {
		stack = newIgnoreStack()
	}

	// Build the tree
	var result strings.Builder
	result.WriteString(filepath.Base(absPath) + "/\n")

	var builder func(currentPath string, prefix string, currentDepth int) error
	builder = func(currentPath string, prefix string, currentDepth int) error {
		if currentDepth > depth {
			return nil
		}

		// Push this directory's .gitignore (if any); its patterns are scoped to
		// this directory's descendants, which is exactly the set listed here.
		if stack != nil && stack.push(currentPath) {
			defer stack.popOne()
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
			// Apply gitignore. Patterns are matched against the absolute path,
			// scoped per .gitignore on the stack. Pruned directories are never
			// recursed into, so a nested negation cannot re-include a path
			// beneath a higher-level exclusion (git has the same limitation).
			if stack != nil {
				full := filepath.Join(currentPath, name)
				if stack.ignored(full, entry.IsDir()) {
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

// handleStrReplaceEditor implements the command-dispatched Anthropic
// str_replace_editor tool. It maps each command onto an existing handler so
// edits flow through the same validation and edit-journal path:
//
//	view        -> read   (view_range -> offset/limit)
//	create      -> write  (file_text -> content)
//	str_replace -> edit   (old_str/new_str -> old_string/new_string)
//	insert      -> insert (insert_line semantics: insert AFTER that line, 0 = start)
//
// A model trained on the real Anthropic tool sends command="view" and now gets a
// file read back instead of a confusing "missing required parameter: old_string".
func handleStrReplaceEditor(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	// path is accepted under either "path" (Anthropic) or "file_path".
	path := filePathArg(args)

	command, _ := args["command"].(string)

	// Backward compatibility: earlier this tool was a bare edit alias with no
	// command. If no command is given but replacement text is present, treat it
	// as a str_replace so existing callers keep working.
	if command == "" {
		if _, hasOld := args["old_str"]; hasOld {
			command = "str_replace"
		} else if _, hasOld := args["old_string"]; hasOld {
			command = "str_replace"
		}
	}

	if command == "" {
		return errorResult("Missing required parameter: command\n\n" +
			"str_replace_editor is command-dispatched. Set command to one of: view, create, str_replace, insert.\n\n" +
			`Example: {"command": "view", "path": "src/main.go"}`), nil
	}

	if path == "" {
		return errorResult(fmt.Sprintf("Missing required parameter: path\n\n"+
			"command %q needs a file path.\n\nExample: {\"command\": %q, \"path\": \"src/main.go\"}", command, command)), nil
	}

	// firstString returns the first present string value among the given keys.
	firstString := func(keys ...string) (string, bool) {
		for _, k := range keys {
			if v, ok := args[k].(string); ok {
				return v, true
			}
		}
		return "", false
	}

	switch command {
	case "view":
		sub := map[string]any{"file_path": path}
		// view_range is [start_line, end_line] (1-based, inclusive); end_line -1
		// means "to end of file". Map onto read's offset/limit.
		if vr, ok := args["view_range"].([]any); ok && len(vr) >= 1 {
			start := 1
			if s, ok := vr[0].(float64); ok && s > 0 {
				start = int(s)
			}
			sub["offset"] = float64(start)
			if len(vr) >= 2 {
				if e, ok := vr[1].(float64); ok && e >= float64(start) {
					sub["limit"] = float64(int(e) - start + 1)
				}
				// end_line -1 (or any negative) -> read to end: leave limit unset
				// so read uses its default upper bound.
			}
		}
		req.Params.Arguments = sub
		return handleRead(ctx, req)

	case "create":
		fileText, hasFileText := firstString("file_text", "content")
		if !hasFileText {
			return errorResult("Missing required parameter: file_text\n\n" +
				"command=create writes a new file and needs file_text.\n\n" +
				`Example: {"command": "create", "path": "new.go", "file_text": "package main\n"}`), nil
		}
		sub := map[string]any{"file_path": path, "content": fileText}
		req.Params.Arguments = sub
		return handleWrite(ctx, req)

	case "str_replace":
		oldStr, hasOld := firstString("old_str", "old_string")
		if !hasOld || oldStr == "" {
			return errorResult("Missing required parameter: old_str\n\n" +
				"command=str_replace needs old_str (the exact text to replace).\n\n" +
				`Example: {"command": "str_replace", "path": "main.go", "old_str": "foo", "new_str": "bar"}`), nil
		}
		// new_str may be absent (a deletion) — default to empty string.
		newStr, _ := firstString("new_str", "new_string")
		sub := map[string]any{"file_path": path, "old_string": oldStr, "new_string": newStr}
		req.Params.Arguments = sub
		return handleEdit(ctx, req)

	case "insert":
		// Anthropic insert_line: insert AFTER this 1-based line, 0 = beginning.
		// handleInsert inserts BEFORE a 1-based line, so line = insert_line + 1.
		insertLine, hasLine := args["insert_line"].(float64)
		if !hasLine {
			return errorResult("Missing required parameter: insert_line\n\n" +
				"command=insert needs insert_line (insert after this line; 0 = beginning).\n\n" +
				`Example: {"command": "insert", "path": "main.go", "insert_line": 10, "new_str": "// note"}`), nil
		}
		if insertLine < 0 {
			return errorResult(fmt.Sprintf("insert_line must be >= 0 (got %d); 0 inserts at the beginning of the file", int(insertLine))), nil
		}
		// insert text comes from new_str; may be explicitly empty to add a blank line.
		newStr, _ := firstString("new_str", "new_string")
		sub := map[string]any{
			"file_path": path,
			"line":      insertLine + 1,
			"content":   newStr,
		}
		req.Params.Arguments = sub
		return handleInsert(ctx, req)

	default:
		return errorResult(fmt.Sprintf("Unknown command: %q\n\n"+
			"Valid commands are: view, create, str_replace, insert.", command)), nil
	}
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
				"offset": map[string]any{
					"type":        "integer",
					"description": "Line offset to start from (1-based, default: 1)",
				},
				"limit": map[string]any{
					"type":        "integer",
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
			[]string{"offset", "limit"},
			`{"url": "https://example.com"}`), nil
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
					"type":        "integer",
					"description": "Starting result offset (0-indexed, default: 0)",
				},
				"limit": map[string]any{
					"type":        "integer",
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

// replaceLinesResult returns the replace_lines outcome as two content items: the
// model-facing text is the plain prose success message (matching every other edit
// tool), while the removed ("old") lines ride in a second JSON content item so the
// TUI can still render the red side of the replace_lines diff (it reads
// old_content out of the tool output — see internal/llamington/render_tool.go).
//
// The old_content item carries Audience:["user"] (MCP content annotations).
// internal/agent/mcp.go honours that annotation: the item is routed to the TUI
// display side channel only and kept OUT of the joined model-facing text, so
// old_content never enters the model's context. Content items without a
// user-only audience stay model-facing as before. This is the real structured
// side channel that the earlier prose/sidecar split could only approximate from
// inside this binary.
func replaceLinesResult(message, oldContent string) *mcp.CallToolResult {
	sidecar, _ := json.Marshal(map[string]string{"old_content": oldContent})
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.TextContent{Type: "text", Text: message},
			mcp.TextContent{
				Annotated: mcp.Annotated{
					Annotations: &mcp.Annotations{
						Audience: []mcp.Role{mcp.RoleUser},
					},
				},
				Type: "text",
				Text: string(sidecar),
			},
		},
	}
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
