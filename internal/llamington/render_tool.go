package llamington

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func (m Model) renderToolCall(tc *ToolCallState) string {
	// Select accent style by status. The raw hex is tracked alongside the
	// style because the header rule is a per-cell gradient, which needs a
	// color to interpolate rather than a style to wrap a string in.
	var accentStyle lipgloss.Style
	var accentHex string
	switch tc.Status {
	case "completed":
		accentStyle, accentHex = m.styles.ToolAccentGreen, m.styles.Palette.Green
	case "failed":
		accentStyle, accentHex = m.styles.ToolAccentRed, m.styles.Palette.Red
	default: // pending, in_progress
		accentStyle, accentHex = m.styles.ToolAccentGray, m.styles.Palette.Subtle
	}

	// Override accent for non-zero exit codes (handles both JSON and text formats)
	if tc.RawOutput != "" {
		if ec := extractExitCode(tc.RawOutput); ec != "" && ec != "0" {
			accentStyle, accentHex = m.styles.ToolAccentRed, m.styles.Palette.Red
		}
	}

	shortName := shortenToolName(tc.Title)
	summary := getToolSummary(tc)

	// Build header: • Name ┄┄┄fill┄┄┄ summary ░▒▓█
	// The whole block is indented two columns so tool cards sit nested under
	// the assistant turn that produced them, rather than flush at the left edge.
	blockIndent := "  "

	// Under the mouse pointer the header advertises that it is clickable: the
	// name is underlined and the status bullet becomes a disclosure chevron
	// pointing the way a click will move it. The bullet keeps its status color
	// either way — the glyph says "clickable", the color still says "how did
	// this tool end up".
	hovered := tc.ID != "" && tc.ID == m.hoveredToolID
	nameStyle := m.styles.ToolName

	// A running tool spins its bullet. Before this a queued, running and
	// finished-gray tool were the same static "•", so the transcript gave no
	// sign of which block was the one currently doing something.
	bullet := "•"
	if tc.Status == "pending" || tc.Status == "in_progress" {
		if g := m.spinnerGlyph(); g != "" {
			bullet = g
		}
	}
	// Hover wins over the spinner: the pointer is deliberate, and the bullet's
	// color still carries the status either way.
	if hovered {
		nameStyle = m.styles.ToolNameHover
		bullet = "▸"
		if tc.Expanded {
			bullet = "▾"
		}
	}

	nameStr := nameStyle.Render(shortName)
	nameWidth := lipgloss.Width(nameStr)
	gradient := "░▒▓█"

	// A tool name can be longer than the whole chat column on a narrow
	// terminal — an MCP tool's fully-qualified name easily runs past 20
	// columns. Dropping the summary and the gradient does not help there,
	// because the name alone is the overflow, so truncate it. ansi.Truncate is
	// ANSI-aware, so this keeps the name's styling intact.
	if maxName := m.chatWidth() - len(blockIndent) - 2; nameWidth > maxName && maxName > 1 {
		nameStr = ansi.Truncate(nameStr, maxName, "…")
		nameWidth = lipgloss.Width(nameStr)
	}

	summaryStr := ""
	summaryWidth := 0
	if summary != "" {
		summaryStr = m.styles.ToolSummary.Render(summary)
		summaryWidth = lipgloss.Width(summaryStr)
	}

	// How long the tool took, for the ones slow enough that it is worth
	// knowing. Every read and glob carrying a "3ms" would be noise; a badge
	// that only appears past the threshold turns the header into a scan for
	// what actually cost time.
	durStr := ""
	durWidth := 0
	if d := formatToolDuration(tc.Duration); d != "" {
		durStr = m.styles.ToolSummary.Render(d)
		durWidth = lipgloss.Width(durStr)
	}

	// Calculate fill: •(1) + space(1) + name + space(1) + fill + space(1) + summary + space(1) + gradient(4)
	// The header spans the chat column (chatWidth()), which is the full terminal
	// width (the plan lives in a dialog and never narrows the chat). The block's
	// 2-col indent is part of the header
	// width, so the fill line still runs to the right edge of the chat column.
	//
	// The segments actually emitted are
	//   indent + bullet + " " + name [+ " " + fill] [+ " " + summary] [+ " " + gradient]
	// so the space that PRECEDES the fill has to be reserved alongside the
	// segments themselves. Leaving it out made every tool header render one
	// column wider than the chat column. renderStatus already reserves it for
	// exactly this reason; this is the same budget, counted the same way.
	headerWidth := m.chatWidth()
	usedFor := func(summaryW, durW, gradientW int) int {
		used := len(blockIndent) + 2 + nameWidth // indent + "• " + name
		used++                                   // the space that precedes the fill
		if summaryW > 0 {
			used += 1 + summaryW // " " + summary
		}
		if durW > 0 {
			used += 1 + durW // " " + duration
		}
		if gradientW > 0 {
			used += 1 + gradientW // " " + gradient
		}
		return used
	}

	const gradientWidth = 4 // "░▒▓█"
	fillCount := headerWidth - usedFor(summaryWidth, durWidth, gradientWidth)
	// Narrow terminal: drop summary if fill < 3
	if fillCount < 3 && summaryWidth > 0 {
		summaryStr = ""
		summaryWidth = 0
		fillCount = headerWidth - usedFor(0, durWidth, gradientWidth)
	}
	// Narrower still: drop the duration badge before the gradient, which is
	// the row's terminator and reads as broken when it goes missing.
	if fillCount < 3 && durWidth > 0 {
		durStr = ""
		durWidth = 0
		fillCount = headerWidth - usedFor(summaryWidth, 0, gradientWidth)
	}
	// Still too narrow: drop gradient
	if fillCount < 3 {
		gradient = ""
		fillCount = headerWidth - usedFor(summaryWidth, durWidth, 0)
	}
	if fillCount < 0 {
		fillCount = 0
	}

	var header strings.Builder
	header.WriteString(blockIndent)
	header.WriteString(accentStyle.Render(bullet))
	header.WriteString(" ")
	header.WriteString(nameStr)
	if fillCount > 0 {
		header.WriteString(" ")
		header.WriteString(m.styles.fillRun(fillCount, accentHex))
	}
	if summaryStr != "" {
		header.WriteString(" ")
		header.WriteString(summaryStr)
	}
	if durStr != "" {
		header.WriteString(" ")
		header.WriteString(durStr)
	}
	if gradient != "" {
		header.WriteString(" ")
		header.WriteString(accentStyle.Render(gradient))
	}

	var content strings.Builder
	content.WriteString(header.String())

	// Expanded content (no border wrapper)
	if tc.Expanded && (tc.Status == "completed" || tc.Status == "failed") {
		content.WriteString("\n")
		content.WriteString(m.renderToolDetailsCached(tc))
	}

	return content.String()
}

// renderToolDetailsCached returns the expanded body for a tool call, reusing
// the cached render when none of its inputs (chat width, theme, title, status,
// raw input/output) have changed. It mirrors renderMarkdownCached for assistant
// messages: a long transcript re-renders on every spinner tick during tool
// activity and on every hover transition while scrolling, and rebuilding every
// expanded diff each time was what made those renders take seconds.
func (m Model) renderToolDetailsCached(tc *ToolCallState) string {
	key := toolDetailsKey{
		width:     m.chatWidth(),
		theme:     m.themeName,
		title:     tc.Title,
		status:    tc.Status,
		rawInput:  tc.RawInput,
		rawOutput: tc.RawOutput,
	}
	if tc.detailsValid && tc.detailsKey == key {
		return tc.detailsRendered
	}
	tc.detailsRendered = m.renderToolDetails(tc)
	tc.detailsKey = key
	tc.detailsValid = true
	return tc.detailsRendered
}

// toolDurationFloor is how long a tool has to take before its header carries a
// duration badge. Below it the number is noise — a read or a glob finishing in
// single-digit milliseconds tells you nothing you wanted to know — and above
// it the badge is exactly the thing you are scanning the transcript for.
const toolDurationFloor = 500 * time.Millisecond

// formatToolDuration renders a tool's elapsed time for its header badge, or ""
// when the tool was fast enough not to warrant one (or was restored from a
// transcript and has no timing at all).
func formatToolDuration(d time.Duration) string {
	if d < toolDurationFloor {
		return ""
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return formatElapsed(d)
}

// toolExpandDefault classifies how a tool call should be expanded by default
// when it first appears, before the user has touched it. Tools that mutate
// state or carry narrative weight (edits, plans, subagents, todos) expand so
// the user can follow what's happening; read-only exploratory tools (read,
// glob, grep, stat, tree) stay collapsed to keep the transcript scannable.
// Bash and write default to collapsed too — bash output is often long and the
// summary line usually says enough.
type expandDefault int

const (
	expandCollapsed expandDefault = iota // hide details, show summary only
	expandAlways                         // show details inline
)

func toolExpandDefault(title string) expandDefault {
	name := strings.ToLower(title)
	switch {
	// State-changing / narrative tools: keep visible so the user can follow
	// what the agent is doing to the codebase.
	case strings.Contains(name, "edit"),
		strings.Contains(name, "replace_lines"),
		strings.HasPrefix(name, "plan"),
		strings.Contains(name, "subagent"),
		strings.Contains(name, "todo_"):
		return expandAlways
	// Everything else (read, glob, grep, stat, tree, bash, write, ...): the
	// summary line is enough; collapse to keep the transcript scannable.
	default:
		return expandCollapsed
	}
}

// shortenToolName converts full tool names to short display names.
func shortenToolName(title string) string {
	// Common patterns: "bash" -> "Bash"
	name := strings.ToLower(title)

	switch {
	case strings.Contains(name, "bash"):
		return "Bash"
	case strings.Contains(name, "edit"):
		return "Edit"
	case strings.Contains(name, "todo_start"), strings.Contains(name, "todo_done"),
		strings.Contains(name, "todo_skip"), strings.Contains(name, "todo_list"):
		return "Todo"
	case strings.Contains(name, "write"), strings.Contains(name, "fs_write"):
		return "Write"
	case strings.Contains(name, "read"), strings.Contains(name, "fs_read"):
		return "Read"
	case strings.Contains(name, "glob"):
		return "Glob"
	case strings.Contains(name, "grep"):
		return "Grep"
	case strings.Contains(name, "replace_lines"):
		return "ReplaceLines"
	case strings.Contains(name, "insert"):
		return "Insert"
	case strings.Contains(name, "symbols"):
		return "Symbols"
	case strings.Contains(name, "recall"):
		return "Recall"
	case strings.HasPrefix(name, "plan"):
		return "Plan"
	case strings.Contains(name, "web_fetch"):
		return "WebFetch"
	case strings.Contains(name, "web_search"):
		return "WebSearch"
	case strings.Contains(name, "ask_user_question"):
		return "Question"
	case strings.Contains(name, "tree"):
		return "Tree"
	case strings.Contains(name, "stat"):
		return "Stat"
	case strings.Contains(name, "diff"):
		return "Diff"
	case strings.Contains(name, "subagent"):
		return "Subagent"
	case strings.Contains(name, "task_"):
		return "Task"
	default:
		// Try to extract last part after __ or /
		if idx := strings.LastIndex(title, "__"); idx >= 0 {
			return strings.Title(title[idx+2:])
		}
		if idx := strings.LastIndex(title, "/"); idx >= 0 {
			return strings.Title(title[idx+1:])
		}
		return title
	}
}

// getToolSummary returns a brief description based on tool type and input.
func getToolSummary(tc *ToolCallState) string {
	name := strings.ToLower(tc.Title)
	input := tc.RawInput

	switch {
	case strings.Contains(name, "bash"):
		// Extract command from input JSON
		if cmd := extractJSONField(input, "command"); cmd != "" {
			if len(cmd) > 60 {
				cmd = cmd[:57] + "..."
			}
			return cmd
		}
	case strings.Contains(name, "edit"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "todo_start"), strings.Contains(name, "todo_done"),
		strings.Contains(name, "todo_skip"), strings.Contains(name, "todo_list"):
		// Count todos by status from output
		output := extractMCPText(tc.RawOutput)
		if output == "" {
			output = tc.RawOutput
		}
		pending := strings.Count(output, "[ ]")
		inProgress := strings.Count(output, "[>]")
		completed := strings.Count(output, "[x]")
		total := pending + inProgress + completed
		if total > 0 {
			return fmt.Sprintf("%d tasks", total)
		}
	case strings.Contains(name, "write"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "read"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
		if path := extractJSONField(input, "path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "glob"):
		if pattern := extractJSONField(input, "pattern"); pattern != "" {
			return pattern
		}
	case strings.Contains(name, "grep"):
		if pattern := extractJSONField(input, "pattern"); pattern != "" {
			if len(pattern) > 40 {
				pattern = pattern[:37] + "..."
			}
			return pattern
		}
	case strings.Contains(name, "replace_lines"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "insert"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "symbols"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "recall"):
		if query := extractJSONField(input, "query"); query != "" {
			if len(query) > 50 {
				query = query[:47] + "..."
			}
			return fmt.Sprintf("%q", query)
		}
	case name == "plan":
		if title := extractJSONField(input, "title"); title != "" {
			if len(title) > 50 {
				title = title[:47] + "..."
			}
			output := extractMCPText(tc.RawOutput)
			if output == "" {
				output = tc.RawOutput
			}
			if idx := strings.Index(output, "Progress: "); idx >= 0 {
				end := strings.Index(output[idx:], "\n")
				if end < 0 {
					end = len(output) - idx
				}
				return fmt.Sprintf("%s (%s)", title, output[idx+len("Progress: "):idx+end])
			}
			return title
		}
	case strings.HasPrefix(name, "plan_update"):
		stepID := extractJSONField(input, "step_id")
		status := extractJSONField(input, "status")
		if stepID != "" && status != "" {
			return fmt.Sprintf("%s → %s", stepID, status)
		}
	case strings.HasPrefix(name, "plan_status"):
		output := extractMCPText(tc.RawOutput)
		if output == "" {
			output = tc.RawOutput
		}
		if idx := strings.Index(output, "Progress: "); idx >= 0 {
			end := strings.Index(output[idx:], "\n")
			if end < 0 {
				end = len(output) - idx
			}
			return output[idx : idx+end]
		}
		return "Checking progress"
	case strings.Contains(name, "ask_user_question"):
		// Show first question's header as summary
		if header := extractJSONField(input, "header"); header != "" {
			return header
		}
		if question := extractJSONField(input, "question"); question != "" {
			if len(question) > 50 {
				question = question[:47] + "..."
			}
			return question
		}
	case strings.Contains(name, "web_fetch"):
		if url := extractJSONField(input, "url"); url != "" {
			return shortPath(url)
		}
	case strings.Contains(name, "web_search"):
		if query := extractJSONField(input, "query"); query != "" {
			if len(query) > 50 {
				query = query[:47] + "..."
			}
			return query
		}
	case strings.Contains(name, "tree"):
		if path := extractJSONField(input, "path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "stat"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "diff"):
		// Summarize by counting changed files in the diff output.
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			if files := strings.Count(content, "diff --git"); files > 0 {
				if files == 1 {
					return "1 file"
				}
				return fmt.Sprintf("%d files", files)
			}
		}
	case strings.Contains(name, "subagent"):
		// Show the subagent's prompt as the summary (truncated), so the card
		// tells the user what the child is working on.
		if p := extractJSONField(input, "prompt"); p != "" {
			if len(p) > 60 {
				p = p[:57] + "..."
			}
			return p
		}
	}
	return ""
}

// mcpContent is one text-bearing content block of a tool result wrapper. Tool
// RawOutput reaches the TUI in a few shapes (see extractMCPText); this captures
// the single field we care about across all of them.
type mcpContent struct {
	Text string `json:"text"`
}

// extractJSONField returns the string value of a top-level field in a JSON
// object, or "" when the input is not a JSON object, the field is absent, or
// its value is not a string. It replaces the former hand-rolled quote scanner
// with encoding/json.
func extractJSONField(jsonStr, field string) string {
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(jsonStr), &obj) != nil {
		return ""
	}
	raw, ok := obj[field]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "" // present but not a JSON string
	}
	return s
}

// extractJSONNumber returns the value of a top-level integer field as its
// decimal string, or "" when the input is not a JSON object, the field is
// absent, or its value is not an integer.
func extractJSONNumber(jsonStr, field string) string {
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(jsonStr), &obj) != nil {
		return ""
	}
	raw, ok := obj[field]
	if !ok {
		return ""
	}
	var n int
	if json.Unmarshal(raw, &n) != nil {
		return ""
	}
	return strconv.Itoa(n)
}

// extractExitCode extracts an exit code from tool output in either format:
//   - Structured object: {"exitCode":127,...} (bash)
//   - Text suffix inside the {"text":...} wrapper (or plain): [Exit code: 127]
func extractExitCode(rawOutput string) string {
	if ec := extractJSONNumber(rawOutput, "exitCode"); ec != "" {
		return ec
	}
	text := extractMCPText(rawOutput)
	if text == "" {
		text = rawOutput
	}
	if idx := strings.Index(text, "[Exit code: "); idx >= 0 {
		rest := text[idx+len("[Exit code: "):]
		if end := strings.IndexByte(rest, ']'); end > 0 {
			return rest[:end]
		}
	}
	return ""
}

// extractMCPText unwraps a tool RawOutput back to its display text. The core
// handler wraps results as {"text":"..."}; MCP-style paths may wrap them as
// {"content":[{"type":"text","text":"..."}]} or [{"type":"text","text":"..."}].
// It returns "" when the input is a JSON object/array with no text field, and
// the input unchanged when it is not JSON at all.
func extractMCPText(jsonStr string) string {
	var obj struct {
		Text    string       `json:"text"`
		Content []mcpContent `json:"content"`
	}
	if json.Unmarshal([]byte(jsonStr), &obj) == nil {
		if obj.Text != "" {
			return obj.Text
		}
		for _, c := range obj.Content {
			if c.Text != "" {
				return c.Text
			}
		}
	}
	var arr []mcpContent
	if json.Unmarshal([]byte(jsonStr), &arr) == nil {
		for _, c := range arr {
			if c.Text != "" {
				return c.Text
			}
		}
	}
	if trimmed := strings.TrimSpace(jsonStr); !strings.HasPrefix(trimmed, "[") && !strings.HasPrefix(trimmed, "{") {
		return jsonStr
	}
	return ""
}

// extractStartLine extracts the start line number from "(lines N-M)" in edit tool output.
// Returns the start line number, or 0 if not found.
func extractStartLine(output string) int {
	re := regexp.MustCompile(`\(lines (\d+)-\d+\)`)
	if m := re.FindStringSubmatch(output); len(m) > 1 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	return 0
}

// shortPath returns a shortened file path.
func shortPath(path string) string {
	// Show just filename or last 2 components
	parts := strings.Split(path, "/")
	if len(parts) <= 2 {
		return path
	}
	return ".../" + strings.Join(parts[len(parts)-2:], "/")
}

// renderToolDetails renders expanded tool output.
func (m Model) renderToolDetails(tc *ToolCallState) string {
	name := strings.ToLower(tc.Title)
	indent := "  "

	// Width for wrapped content (account for indent). Based on the chat
	// column, not the full terminal, so expanded tool output stops at the plan
	// panel's left margin when the panel is visible.
	wrapWidth := m.chatWidth() - 4
	if wrapWidth < 20 {
		wrapWidth = 20
	}

	var b strings.Builder
	detailStyle := m.styles.ToolDetailText

	switch {
	case strings.Contains(name, "bash"):
		// Show command output — bash tool returns plain text with [Exit code: N] suffix
		if tc.RawOutput != "" {
			output := extractMCPText(tc.RawOutput)
			if output == "" {
				output = tc.RawOutput
			}
			// Don't show raw JSON wrapper as output
			if output == "" || output == tc.RawOutput && strings.HasPrefix(strings.TrimSpace(output), "{") {
				break
			}
			lines := strings.Split(output, "\n")
			maxLines := 10
			if len(lines) > maxLines {
				lines = append(lines[:maxLines], fmt.Sprintf("... (%d more lines)", len(lines)-maxLines))
			}
			for _, line := range lines {
				if len(line) > wrapWidth {
					line = line[:wrapWidth-3] + "..."
				}
				b.WriteString(indent)
				// Style exit code lines as errors
				if strings.HasPrefix(line, "[Exit code: ") {
					b.WriteString(m.styles.ToolStderr.Render(line))
				} else {
					b.WriteString(detailStyle.Render(line))
				}
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "edit"):
		// Show diff-like output with syntax highlighting and background
		filePath := extractJSONField(tc.RawInput, "file_path")
		oldStr := extractJSONField(tc.RawInput, "old_string")
		newStr := extractJSONField(tc.RawInput, "new_string")
		// Extract start line number from tool output (e.g. "(lines 42-45)")
		startLine := 0
		if tc.RawOutput != "" {
			outputText := extractMCPText(tc.RawOutput)
			startLine = extractStartLine(outputText)
		}
		diffWidth := wrapWidth - len(indent)
		if oldStr != "" || newStr != "" {
			m.renderDiffBlock(&b, oldStr, newStr, filePath, indent, startLine, diffWidth)
		}

	case strings.Contains(name, "read"):
		// Show file preview
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			lines := strings.Split(content, "\n")
			maxLines := 8
			if len(lines) > maxLines {
				lines = append(lines[:maxLines], fmt.Sprintf("... (%d more lines)", len(lines)-maxLines))
			}
			for _, line := range lines {
				if len(line) > wrapWidth {
					line = line[:wrapWidth-3] + "..."
				}
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(line))
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "glob"), strings.Contains(name, "grep"):
		// Show matched files
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			lines := strings.Split(content, "\n")
			maxLines := 8
			if len(lines) > maxLines {
				lines = append(lines[:maxLines], fmt.Sprintf("... (%d more)", len(lines)-maxLines))
			}
			for _, line := range lines {
				if line != "" {
					b.WriteString(indent)
					b.WriteString(detailStyle.Render(shortPath(line)))
					b.WriteString("\n")
				}
			}
		}

	case strings.Contains(name, "todo_start"), strings.Contains(name, "todo_done"),
		strings.Contains(name, "todo_skip"), strings.Contains(name, "todo_list"):
		// Show todo list with styled status icons
		if tc.RawOutput != "" {
			// Extract text from MCP format
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			lines := strings.Split(content, "\n")
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				b.WriteString(indent)
				switch {
				case strings.HasPrefix(line, "[ ]"):
					// Pending - dim
					b.WriteString(detailStyle.Render(line))
				case strings.HasPrefix(line, "[>]"):
					// In progress - yellow/highlight
					b.WriteString(m.styles.ToolEmphasis.Render(line))
				case strings.HasPrefix(line, "[x]"):
					// Completed - green
					b.WriteString(m.styles.ToolDiffAdd.Render(line))
				case strings.HasPrefix(line, "→"):
					// Prompt - cyan
					b.WriteString(m.styles.ToolEmphasis.Render(line))
				case strings.HasPrefix(line, "All tasks"):
					// All done - green
					b.WriteString(m.styles.ToolDiffAdd.Render(line))
				default:
					b.WriteString(detailStyle.Render(line))
				}
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "replace_lines"):
		// Show diff-like output with syntax highlighting (similar to edit)
		filePath := extractJSONField(tc.RawInput, "file_path")
		newStr := extractJSONField(tc.RawInput, "new_content")
		// Old content is a display-only field the tool routes through the agent
		// side channel; core/handlers.go merges it into RawOutput as a top-level
		// "old_content" key (a sibling of "text"), so read it directly rather
		// than from the unwrapped text.
		oldStr := extractJSONField(tc.RawOutput, "old_content")
		// Get start line from input args
		rlStartLine := 0
		if s := extractJSONNumber(tc.RawInput, "start_line"); s != "" {
			rlStartLine, _ = strconv.Atoi(s)
		}
		diffWidth := wrapWidth - len(indent)
		if oldStr != "" || newStr != "" {
			m.renderDiffBlock(&b, oldStr, newStr, filePath, indent, rlStartLine, diffWidth)
		}

	case name == "plan" || strings.HasPrefix(name, "plan_update") || strings.HasPrefix(name, "plan_status"):
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			for _, line := range strings.Split(content, "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					b.WriteString("\n")
					continue
				}
				b.WriteString(indent)
				switch {
				case strings.HasPrefix(trimmed, "✓"):
					b.WriteString(m.styles.ToolDiffAdd.Render(trimmed))
				case strings.HasPrefix(trimmed, "→"):
					b.WriteString(m.styles.ToolEmphasis.Render(trimmed))
				case strings.HasPrefix(trimmed, "○"):
					b.WriteString(detailStyle.Render(trimmed))
				case strings.HasPrefix(trimmed, "–"):
					b.WriteString(detailStyle.Render(trimmed))
				case strings.HasPrefix(trimmed, "## Plan:"):
					b.WriteString(m.styles.ToolName.Render(trimmed))
				case strings.HasPrefix(trimmed, "Progress:"):
					b.WriteString(m.styles.ToolSummary.Render(trimmed))
				case strings.HasPrefix(trimmed, "Plan created"):
					b.WriteString(m.styles.ToolSummary.Render(trimmed))
				case strings.HasPrefix(trimmed, "Next step:"):
					b.WriteString(m.styles.ToolEmphasis.Render(trimmed))
				default:
					b.WriteString(detailStyle.Render(trimmed))
				}
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "web_search"):
		// Format search results as a summary
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			// Parse and display search results in a concise format
			lines := strings.Split(content, "\n")
			resultCount := 0
			for _, line := range lines {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				// Count result lines (those starting with ### or containing URLs)
				if strings.HasPrefix(trimmed, "###") || strings.Contains(trimmed, "- URL:") {
					resultCount++
				}
			}
			// Show a summary line
			if resultCount > 0 {
				b.WriteString(indent)
				b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("%d results", resultCount)))
				b.WriteString("\n")
			}
			// Show first few result titles
			titleCount := 0
			for _, line := range lines {
				if titleCount >= 5 {
					break
				}
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "### ") {
					title := strings.TrimPrefix(trimmed, "### ")
					if len(title) > wrapWidth-len(indent)-3 {
						title = title[:wrapWidth-len(indent)-6] + "..."
					}
					b.WriteString(indent)
					b.WriteString(m.styles.ToolName.Render("▸ " + title))
					b.WriteString("\n")
					titleCount++
				}
			}
			if titleCount > 0 && titleCount < resultCount {
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(fmt.Sprintf("... and %d more", resultCount-titleCount)))
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "web_fetch"):
		// Format web fetch as a summary
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			lines := strings.Split(content, "\n")
			// Count non-empty lines
			lineCount := 0
			for _, line := range lines {
				if strings.TrimSpace(line) != "" {
					lineCount++
				}
			}
			b.WriteString(indent)
			b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("%d lines fetched", lineCount)))
			b.WriteString("\n")
			// Show first few lines of content
			previewCount := 0
			for _, line := range lines {
				if previewCount >= 3 {
					break
				}
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				if len(trimmed) > wrapWidth-len(indent)-3 {
					trimmed = trimmed[:wrapWidth-len(indent)-6] + "..."
				}
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(trimmed))
				b.WriteString("\n")
				previewCount++
			}
			if lineCount > previewCount {
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(fmt.Sprintf("... (%d more lines)", lineCount-previewCount)))
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "ask_user_question"):
		// Show questions and answers
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			for _, line := range strings.Split(content, "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				b.WriteString(indent)
				if strings.HasPrefix(trimmed, "- ") {
					// Answer line "- question: answer" — highlight the answer
					if idx := strings.Index(trimmed[2:], ": "); idx >= 0 {
						q := trimmed[:2+idx+2]
						a := trimmed[2+idx+2:]
						b.WriteString(detailStyle.Render(q))
						b.WriteString(m.styles.ToolName.Render(a))
					} else {
						b.WriteString(detailStyle.Render(trimmed))
					}
				} else if strings.HasPrefix(trimmed, "User") {
					b.WriteString(m.styles.ToolSummary.Render(trimmed))
				} else {
					b.WriteString(detailStyle.Render(trimmed))
				}
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "recall"):
		// Format RAG recall results
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			// Count result entries (lines starting with digits like "1. **")
			lines := strings.Split(content, "\n")
			resultCount := 0
			for _, line := range lines {
				trimmed := strings.TrimSpace(line)
				// Count lines like "1. **Section Name**"
				if matched, _ := regexp.MatchString(`^\d+\.\s+\*\*`, trimmed); matched {
					resultCount++
				}
			}
			// Show result count
			if resultCount > 0 {
				b.WriteString(indent)
				b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("%d results", resultCount)))
				b.WriteString("\n")
			}
			// Show section titles and sources
			for _, line := range lines {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				// Match "1. **Section Name** (relevance: X%)"
				if matched, _ := regexp.MatchString(`^\d+\.\s+\*\*`, trimmed); matched {
					// Extract just the section name without the number and formatting
					title := regexp.MustCompile(`^\d+\.\s+\*\*`).ReplaceAllString(trimmed, "")
					title = strings.TrimSuffix(title, "**")
					// Remove relevance part if present
					if idx := strings.Index(title, "** (relevance:"); idx >= 0 {
						title = title[:idx]
					}
					if len(title) > wrapWidth-len(indent)-3 {
						title = title[:wrapWidth-len(indent)-6] + "..."
					}
					b.WriteString(indent)
					b.WriteString(m.styles.ToolName.Render("▸ " + title))
					b.WriteString("\n")
				} else if strings.HasPrefix(trimmed, "Source:") {
					// Show source info
					source := strings.TrimPrefix(trimmed, "Source:")
					source = strings.TrimSpace(source)
					if len(source) > wrapWidth-len(indent)-3 {
						source = source[:wrapWidth-len(indent)-6] + "..."
					}
					b.WriteString(indent)
					b.WriteString(detailStyle.Render("   " + source))
					b.WriteString("\n")
				}
			}
		}

	case strings.Contains(name, "diff"):
		// The `diff` tool runs `git diff` and returns the unified diff as
		// text. There's no dedicated case above, so without this it fell
		// through to the default branch whose `len(RawOutput) < 500` guard
		// suppresses any real diff (almost always > 500 chars) — leaving the
		// expanded tool body blank. Render the diff with add/remove/context
		// coloring, capping by line count rather than byte length.
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			lines := strings.Split(content, "\n")
			maxLines := 200 // keep huge diffs from blowing up the viewport
			truncated := false
			if len(lines) > maxLines {
				lines = lines[:maxLines]
				truncated = true
			}
			for _, line := range lines {
				if len(line) > wrapWidth {
					line = line[:wrapWidth-3] + "..."
				}
				b.WriteString(indent)
				switch {
				case strings.HasPrefix(line, "diff --git") || strings.HasPrefix(line, "diff --cc"):
					b.WriteString(m.styles.ToolName.Render(line))
				case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
					b.WriteString(m.styles.ToolEmphasis.Render(line))
				case strings.HasPrefix(line, "@@"):
					b.WriteString(m.styles.ToolSummary.Render(line))
				case strings.HasPrefix(line, "+"):
					b.WriteString(m.styles.ToolDiffAdd.Render(line))
				case strings.HasPrefix(line, "-"):
					b.WriteString(m.styles.ToolDiffRemove.Render(line))
				default:
					b.WriteString(detailStyle.Render(line))
				}
				b.WriteString("\n")
			}
			if truncated {
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(fmt.Sprintf("... (%d more lines)", len(strings.Split(content, "\n"))-maxLines)))
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "subagent"):
		b.WriteString(m.renderSubagentDetails(tc, indent, wrapWidth))

	default:
		// Generic output
		if tc.RawOutput != "" && len(tc.RawOutput) < 500 {
			b.WriteString(indent)
			b.WriteString(detailStyle.Render(truncateLines(tc.RawOutput, 5)))
			b.WriteString("\n")
		}
	}

	return b.String()
}

// renderSubagentDetails renders the structured outcome of a `subagent` tool
// call as a compact, readable card instead of a raw JSON blob. It parses the
// tool's RawInput (the request args) and RawOutput (the SubagentResult JSON)
// and lays out: the request summary line, the child's assistant reply, its
// tool calls (one line each, with status), and any file edits. Unknown/error
// results fall back to a small, honest "no structured output" note.
func (m Model) renderSubagentDetails(tc *ToolCallState, indent string, wrapWidth int) string {
	var b strings.Builder
	detailStyle := m.styles.ToolDetailText

	// --- Request summary (model, prompt, depth) from RawInput ---
	var req struct {
		Prompt       string   `json:"prompt"`
		Model        string   `json:"model"`
		CWD          string   `json:"cwd"`
		AllowedTools []string `json:"allowed_tools"`
		MaxTurns     int      `json:"max_turns"`
	}
	if tc.RawInput != "" {
		_ = json.Unmarshal([]byte(tc.RawInput), &req)
	}

	// Header: the prompt (the user-visible "what was the child asked").
	if req.Prompt != "" {
		promptLine := req.Prompt
		if len(promptLine) > wrapWidth-len(indent) {
			promptLine = truncateRunes(promptLine, wrapWidth-len(indent)-3) + "..."
		}
		b.WriteString(indent)
		b.WriteString(m.styles.ToolEmphasis.Render("▸ " + promptLine))
		b.WriteString("\n")
	}

	// Meta line: model + scope + depth, when present.
	var meta []string
	if req.Model != "" {
		meta = append(meta, "model: "+req.Model)
	}
	if len(req.AllowedTools) > 0 {
		meta = append(meta, "tools: "+strings.Join(req.AllowedTools, ","))
	} else {
		meta = append(meta, "tools: all")
	}
	if req.MaxTurns > 0 {
		meta = append(meta, fmt.Sprintf("max turns: %d", req.MaxTurns))
	}
	if len(meta) > 0 {
		b.WriteString(indent)
		b.WriteString(m.styles.ToolSummary.Render(strings.Join(meta, "  ·  ")))
		b.WriteString("\n")
	}

	// --- Structured result from RawOutput ---
	var res struct {
		StopReason    string `json:"stopReason"`
		AssistantText string `json:"assistant_text"`
		ToolCalls     []struct {
			Name    string `json:"name"`
			Status  string `json:"status"`
			IsError bool   `json:"isError"`
			Summary string `json:"summary"`
			Title   string `json:"title"`
		} `json:"tool_calls"`
		FileEdits []struct {
			Tool string `json:"tool"`
			Path string `json:"path"`
			Op   string `json:"op"`
		} `json:"file_edits"`
		Summary string `json:"summary"`
		Error   string `json:"error"`
	}
	parsed := false
	if tc.RawOutput != "" {
		parsed = json.Unmarshal([]byte(tc.RawOutput), &res) == nil
	}

	if res.Error != "" {
		b.WriteString(indent)
		b.WriteString(m.styles.ToolStderr.Render("error: " + res.Error))
		b.WriteString("\n")
	}

	// Child's tool calls: one compact line each, with a status glyph.
	if len(res.ToolCalls) > 0 {
		b.WriteString(indent)
		b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("child ran %d tool call(s):", len(res.ToolCalls))))
		b.WriteString("\n")
		for _, c := range res.ToolCalls {
			glyph := "✓"
			glyphStyle := m.styles.ToolDiffAdd
			if c.IsError {
				glyph = "✕"
				glyphStyle = m.styles.ToolStderr
			} else if c.Status != "completed" && c.Status != "" {
				glyph = "·"
				glyphStyle = m.styles.ToolSummary
			}
			label := c.Name
			if label == "" {
				label = strings.ToLower(c.Title)
			}
			line := glyphStyle.Render(glyph) + " " + detailStyle.Render(label)
			if c.Summary != "" {
				s := c.Summary
				if len(s) > wrapWidth-len(indent)-len(label)-4 {
					s = truncateRunes(s, wrapWidth-len(indent)-len(label)-7) + "..."
				}
				line += m.styles.ToolSummary.Render(" — " + s)
			}
			b.WriteString(indent)
			b.WriteString("  ")
			b.WriteString(line)
			b.WriteString("\n")
		}
	}

	// File edits the child made.
	if len(res.FileEdits) > 0 {
		b.WriteString(indent)
		b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("file edits (%d):", len(res.FileEdits))))
		b.WriteString("\n")
		for _, fe := range res.FileEdits {
			op := fe.Op
			if op == "" {
				op = fe.Tool
			}
			b.WriteString(indent)
			b.WriteString("  ")
			b.WriteString(m.styles.ToolEmphasis.Render(op))
			b.WriteString(" ")
			b.WriteString(detailStyle.Render(shortPath(fe.Path)))
			b.WriteString("\n")
		}
	}

	// The child's final assistant reply, wrapped. This is the payload the
	// parent model actually consumes, so show it in full (capped by lines).
	if res.AssistantText != "" {
		b.WriteString(indent)
		b.WriteString(m.styles.ToolSummary.Render("reply:"))
		b.WriteString("\n")
		text := strings.TrimSpace(res.AssistantText)
		lines := strings.Split(text, "\n")
		maxLines := 12
		if len(lines) > maxLines {
			lines = append(lines[:maxLines], fmt.Sprintf("... (%d more lines)", len(lines)-maxLines))
		}
		for _, line := range lines {
			if len(line) > wrapWidth-len(indent) {
				line = truncateRunes(line, wrapWidth-len(indent)-3) + "..."
			}
			b.WriteString(indent)
			b.WriteString("  ")
			b.WriteString(detailStyle.Render(line))
			b.WriteString("\n")
		}
	}

	// Fallback when nothing parsed: don't pretend it was structured.
	if !parsed && tc.RawOutput != "" && res.AssistantText == "" && len(res.ToolCalls) == 0 {
		b.WriteString(indent)
		b.WriteString(detailStyle.Render(truncateLines(tc.RawOutput, 5)))
		b.WriteString("\n")
	}

	return b.String()
}

// truncateRunes clamps s to at most n runes.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// truncateLines limits text to n lines.
func truncateLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[:n], "\n") + fmt.Sprintf("\n... (%d more lines)", len(lines)-n)
}
