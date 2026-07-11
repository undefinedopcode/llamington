package agent

import (
	"fmt"
	"regexp"
	"strings"
)

// Summary kinds classify how safe it is to replace a tool result with a summary.
//
//   - summaryKindReport: the output is a status/diagnostic report (git status/diff/
//     log, go test/build). The one-line summary captures what matters and the raw
//     text is rarely needed later, so callers may replace the result outright.
//   - summaryKindListing: the output enumerates items (grep matches, find/ls file
//     paths). The individual items usually ARE needed, so callers must preserve the
//     content (truncate) rather than replace it with a bare count.
const (
	summaryKindReport  = "report"
	summaryKindListing = "listing"
)

// ToolSummarizer extracts key information from tool outputs.
type ToolSummarizer struct {
	extractors []toolExtractor
}

type toolExtractor struct {
	name    string
	kind    string
	detect  func(toolName, output string) bool
	extract func(output string) string
}

// NewToolSummarizer creates a new tool summarizer with built-in extractors.
func NewToolSummarizer() *ToolSummarizer {
	ts := &ToolSummarizer{}
	// Order matters - more specific patterns first
	ts.extractors = []toolExtractor{
		{name: "git-status", kind: summaryKindReport, detect: detectGitStatus, extract: extractGitStatus},
		{name: "git-diff", kind: summaryKindReport, detect: detectGitDiff, extract: extractGitDiff},
		{name: "git-log", kind: summaryKindReport, detect: detectGitLog, extract: extractGitLog},
		{name: "go-test", kind: summaryKindReport, detect: detectGoTest, extract: extractGoTest},
		{name: "go-build", kind: summaryKindReport, detect: detectGoBuild, extract: extractGoBuild}, // Before grep - has similar pattern
		{name: "find", kind: summaryKindListing, detect: detectFind, extract: extractFileList},
		{name: "ls", kind: summaryKindListing, detect: detectLs, extract: extractFileList},
		{name: "grep", kind: summaryKindListing, detect: detectGrep, extract: extractGrep}, // Last - most generic pattern
	}
	return ts
}

// Summarize extracts key information from tool output. It returns the summary, its
// kind (summaryKindReport or summaryKindListing), and whether extraction succeeded.
func (ts *ToolSummarizer) Summarize(toolName, output string) (string, string, bool) {
	for _, ext := range ts.extractors {
		if ext.detect(toolName, output) {
			summary := ext.extract(output)
			if summary != "" {
				return summary, ext.kind, true
			}
		}
	}
	return "", "", false
}

// --- Git Status ---

func detectGitStatus(toolName, output string) bool {
	return strings.Contains(toolName, "bash") &&
		(strings.Contains(output, "On branch") ||
			strings.Contains(output, "Changes to be committed") ||
			strings.Contains(output, "Changes not staged"))
}

func extractGitStatus(output string) string {
	var parts []string

	// Extract branch
	if m := regexp.MustCompile(`On branch (\S+)`).FindStringSubmatch(output); len(m) > 1 {
		parts = append(parts, "Branch: "+m[1])
	}

	// Check if ahead/behind
	if m := regexp.MustCompile(`Your branch is (ahead|behind).*?(\d+) commit`).FindStringSubmatch(output); len(m) > 2 {
		parts = append(parts, m[1]+" by "+m[2]+" commits")
	}

	// Count staged files
	staged := countSection(output, "Changes to be committed:", "Changes not staged", "Untracked files")
	if staged > 0 {
		parts = append(parts, fmt.Sprintf("%d staged", staged))
	}

	// Count unstaged files
	unstaged := countSection(output, "Changes not staged for commit:", "Untracked files", "")
	if unstaged > 0 {
		parts = append(parts, fmt.Sprintf("%d unstaged", unstaged))
	}

	// Count untracked files
	untracked := countSection(output, "Untracked files:", "", "")
	if untracked > 0 {
		parts = append(parts, fmt.Sprintf("%d untracked", untracked))
	}

	// Check for clean state
	if strings.Contains(output, "nothing to commit") {
		parts = append(parts, "clean")
	}

	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ", ")
}

// --- Git Diff ---

func detectGitDiff(toolName, output string) bool {
	return strings.Contains(toolName, "bash") &&
		(strings.Contains(output, "diff --git") || strings.Contains(output, "@@"))
}

func extractGitDiff(output string) string {
	// Count files changed
	files := regexp.MustCompile(`diff --git a/(\S+)`).FindAllStringSubmatch(output, -1)

	// Count additions/deletions
	additions := len(regexp.MustCompile(`(?m)^\+[^+]`).FindAllString(output, -1))
	deletions := len(regexp.MustCompile(`(?m)^-[^-]`).FindAllString(output, -1))

	var parts []string
	if len(files) > 0 {
		if len(files) <= 3 {
			names := make([]string, len(files))
			for i, f := range files {
				names[i] = f[1]
			}
			parts = append(parts, strings.Join(names, ", "))
		} else {
			parts = append(parts, fmt.Sprintf("%d files", len(files)))
		}
	}

	if additions > 0 || deletions > 0 {
		parts = append(parts, fmt.Sprintf("+%d/-%d lines", additions, deletions))
	}

	if len(parts) == 0 {
		return ""
	}
	return "Diff: " + strings.Join(parts, ", ")
}

// --- Git Log ---

func detectGitLog(toolName, output string) bool {
	return strings.Contains(toolName, "bash") &&
		strings.Contains(output, "commit ") &&
		(strings.Contains(output, "Author:") || strings.Contains(output, "Date:"))
}

func extractGitLog(output string) string {
	// Extract commit summaries
	commits := regexp.MustCompile(`commit ([a-f0-9]{7,})`).FindAllStringSubmatch(output, -1)
	subjects := regexp.MustCompile(`(?m)^    (.+)$`).FindAllStringSubmatch(output, 5) // First 5 commit messages

	var parts []string
	parts = append(parts, fmt.Sprintf("%d commits", len(commits)))

	if len(subjects) > 0 {
		var msgs []string
		for i, s := range subjects {
			if i >= 3 {
				break
			}
			msg := strings.TrimSpace(s[1])
			if len(msg) > 50 {
				msg = msg[:47] + "..."
			}
			msgs = append(msgs, msg)
		}
		parts = append(parts, "Recent: "+strings.Join(msgs, "; "))
	}

	return strings.Join(parts, ". ")
}

// --- Find / Ls (File Lists) ---

func detectFind(toolName, output string) bool {
	// Explicit find/glob/tree tools are always treated as file listings.
	if strings.Contains(toolName, "find") ||
		strings.Contains(toolName, "glob") ||
		strings.Contains(toolName, "tree") {
		return true
	}
	// For generic bash output we must be strict: the old heuristic fired on ANY
	// output whose first character was '/' or './', so e.g. `cat /etc/hosts`,
	// `which cat`, or `pwd` were misdetected as file listings and destroyed.
	// Require a strong, uniform signal instead: several lines that all look like
	// relative file paths ("./…" with no embedded whitespace).
	if !strings.Contains(toolName, "bash") {
		return false
	}
	return looksLikeFileListing(output)
}

// looksLikeFileListing reports whether output is a uniform list of "./"-prefixed
// file paths (the shape produced by `find .`). A single stray non-path line
// disqualifies the whole output, so arbitrary command output is not misdetected.
func looksLikeFileListing(output string) bool {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	paths := 0
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "./") || strings.ContainsAny(line, " \t") {
			return false
		}
		paths++
	}
	return paths >= 3
}

func detectLs(toolName, output string) bool {
	return strings.Contains(toolName, "bash") &&
		(strings.Contains(output, "total ") || // ls -l output
			regexp.MustCompile(`^[d-][rwx-]{9}`).MatchString(output))
}

func extractFileList(output string) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")

	// Filter to actual file paths
	var files []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "total ") {
			continue
		}
		// For ls -l, extract filename from end
		if parts := strings.Fields(line); len(parts) >= 9 {
			line = parts[len(parts)-1]
		}
		files = append(files, line)
	}

	if len(files) == 0 {
		return ""
	}

	// Group by extension or directory
	extCount := make(map[string]int)
	dirCount := make(map[string]int)
	for _, f := range files {
		if idx := strings.LastIndex(f, "."); idx > 0 {
			ext := f[idx:]
			extCount[ext]++
		}
		if idx := strings.LastIndex(f, "/"); idx > 0 {
			dir := f[:idx]
			// Get top-level dir
			if parts := strings.SplitN(dir, "/", 3); len(parts) >= 2 {
				dirCount[parts[1]]++
			}
		}
	}

	var parts []string
	parts = append(parts, fmt.Sprintf("%d files", len(files)))

	// Top extensions
	if len(extCount) > 0 {
		var exts []string
		for ext, count := range extCount {
			if count >= 2 || len(extCount) <= 3 {
				exts = append(exts, fmt.Sprintf("%s(%d)", ext, count))
			}
		}
		if len(exts) > 0 {
			if len(exts) > 4 {
				exts = exts[:4]
			}
			parts = append(parts, strings.Join(exts, " "))
		}
	}

	return strings.Join(parts, ": ")
}

// --- Grep ---

func detectGrep(toolName, output string) bool {
	// Grep output typically has filename:line:content or filename:content
	return strings.Contains(toolName, "grep") ||
		(strings.Contains(toolName, "bash") &&
			regexp.MustCompile(`^[^:]+:\d+:`).MatchString(output))
}

func extractGrep(output string) string {
	lines := strings.Split(strings.TrimSpace(output), "\n")

	// Count matches per file
	fileMatches := make(map[string]int)
	for _, line := range lines {
		if idx := strings.Index(line, ":"); idx > 0 {
			file := line[:idx]
			fileMatches[file]++
		}
	}

	if len(fileMatches) == 0 {
		return fmt.Sprintf("%d matches", len(lines))
	}

	var parts []string
	parts = append(parts, fmt.Sprintf("%d matches in %d files", len(lines), len(fileMatches)))

	// List top files
	var topFiles []string
	for file, count := range fileMatches {
		if count >= 2 || len(fileMatches) <= 3 {
			// Shorten path
			if len(file) > 30 {
				file = "..." + file[len(file)-27:]
			}
			topFiles = append(topFiles, fmt.Sprintf("%s(%d)", file, count))
		}
		if len(topFiles) >= 3 {
			break
		}
	}
	if len(topFiles) > 0 {
		parts = append(parts, strings.Join(topFiles, ", "))
	}

	return strings.Join(parts, ": ")
}

// --- Go Build ---

func detectGoBuild(toolName, output string) bool {
	if !strings.Contains(toolName, "bash") {
		return false
	}
	// Go build errors start with "# package/path" followed by .go:line:col: error
	if strings.HasPrefix(strings.TrimSpace(output), "#") && strings.Contains(output, ".go:") {
		return true
	}
	// Explicit go build command
	if strings.Contains(output, "go build") {
		return true
	}
	return false
}

func extractGoBuild(output string) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return "Build succeeded"
	}

	// Count errors
	errors := regexp.MustCompile(`\.go:\d+:\d+:`).FindAllString(output, -1)
	if len(errors) > 0 {
		return fmt.Sprintf("Build failed: %d errors", len(errors))
	}

	return "Build output: " + truncateString(output, 100)
}

// --- Go Test ---

func detectGoTest(toolName, output string) bool {
	return strings.Contains(toolName, "bash") &&
		(strings.Contains(output, "--- PASS") ||
			strings.Contains(output, "--- FAIL") ||
			strings.Contains(output, "=== RUN"))
}

func extractGoTest(output string) string {
	passed := len(regexp.MustCompile(`--- PASS`).FindAllString(output, -1))
	failed := len(regexp.MustCompile(`--- FAIL`).FindAllString(output, -1))
	skipped := len(regexp.MustCompile(`--- SKIP`).FindAllString(output, -1))

	var parts []string
	if passed > 0 {
		parts = append(parts, fmt.Sprintf("%d passed", passed))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", skipped))
	}

	// Check for overall result
	if strings.Contains(output, "PASS") && failed == 0 {
		parts = append(parts, "OK")
	} else if strings.Contains(output, "FAIL") || failed > 0 {
		parts = append(parts, "FAILED")
	}

	if len(parts) == 0 {
		return ""
	}
	return "Tests: " + strings.Join(parts, ", ")
}

// --- Helpers ---

func countSection(text, startMarker, endMarker1, endMarker2 string) int {
	start := strings.Index(text, startMarker)
	if start < 0 {
		return 0
	}
	start += len(startMarker)

	end := len(text)
	if endMarker1 != "" {
		if idx := strings.Index(text[start:], endMarker1); idx >= 0 {
			end = start + idx
		}
	}
	if endMarker2 != "" {
		if idx := strings.Index(text[start:], endMarker2); idx >= 0 && start+idx < end {
			end = start + idx
		}
	}

	section := text[start:end]
	// Count indented lines (file entries)
	count := 0
	for _, line := range strings.Split(section, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "(") {
			count++
		}
	}
	return count
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}
