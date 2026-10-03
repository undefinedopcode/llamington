package llamington

import (
	"encoding/json"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// PermissionDialog state for the permission prompt.
type PermissionDialog struct {
	RequestID    *jsonrpc.RequestID
	ToolCall     acp.ToolCallInfo
	Options      []acp.PermissionOption
	Selected     int
	ContentLines []string // Pre-rendered content lines for scrolling
	ScrollOffset int      // Current scroll position
	MaxVisible   int      // Max visible lines in content area
}

func (d *PermissionDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	maxScroll := len(d.ContentLines) - d.MaxVisible
	if maxScroll < 0 {
		maxScroll = 0
	}

	switch msg.Type {
	case tea.KeyUp:
		if d.Selected > 0 {
			d.Selected--
		}
	case tea.KeyDown:
		if d.Selected < len(d.Options)-1 {
			d.Selected++
		}
	case tea.KeyEnter:
		return d.activate(m)
	case tea.KeyEsc:
		resp := &acp.RequestPermissionResponse{
			Outcome: acp.PermissionOutcome{
				Type: "cancelled",
			},
		}
		m.client.RespondToRequest(d.RequestID, resp)
		m.permDialog = nil
		m.remoteRequestClosed(d.RequestID, "cancelled")
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "j": // Scroll content down
			if d.ScrollOffset < maxScroll {
				d.ScrollOffset++
			}
		case "k": // Scroll content up
			if d.ScrollOffset > 0 {
				d.ScrollOffset--
			}
		}
	case tea.KeyPgDown:
		d.ScrollOffset += d.MaxVisible
		if d.ScrollOffset > maxScroll {
			d.ScrollOffset = maxScroll
		}
	case tea.KeyPgUp:
		d.ScrollOffset -= d.MaxVisible
		if d.ScrollOffset < 0 {
			d.ScrollOffset = 0
		}
	}
	return m, m.listenForMessages()
}

// activate answers the permission request with the selected option. Shared by
// Enter and by a mouse click on the option row — clicking "Allow" is the whole
// point of giving this dialog a pointer.
func (d *PermissionDialog) activate(m Model) (tea.Model, tea.Cmd) {
	if len(d.Options) == 0 {
		return m, m.listenForMessages()
	}
	selected := d.Options[clampIndex(d.Selected, len(d.Options))]
	resp := &acp.RequestPermissionResponse{
		Outcome: acp.PermissionOutcome{
			Type:     "selected",
			OptionID: selected.ID,
		},
	}
	m.client.RespondToRequest(d.RequestID, resp)
	m.permDialog = nil
	m.remoteRequestClosed(d.RequestID, "tui")
	return m, m.listenForMessages()
}

// visibleContent is the slice of the scrollable preview area currently drawn.
// Render and headerRows both work from it so the option rows' screen offset
// tracks however far the preview has been scrolled.
func (d *PermissionDialog) visibleContent() (start, end int) {
	start = d.ScrollOffset
	end = start + d.MaxVisible
	if end > len(d.ContentLines) {
		end = len(d.ContentLines)
	}
	if start > end {
		start = end
	}
	return start, end
}

// listCursor reports the option list's state. Unlike the other list dialogs
// the header is not a fixed height: the diff/command preview above the options
// varies with the tool and scrolls independently, so the options' offset has
// to be counted rather than hard-coded.
func (d *PermissionDialog) listCursor() listCursor {
	rows := 3 // title, blank, "Tool: ..."
	if len(d.ContentLines) > 0 {
		rows++ // blank line opening the content area
		start, end := d.visibleContent()
		if start > 0 {
			rows++ // "↑ more above"
		}
		rows += end - start
		if end < len(d.ContentLines) {
			rows++ // "↓ N more lines"
		}
	}
	rows++ // blank line between the content area and the options

	return listCursor{
		Total:      len(d.Options),
		Selected:   d.Selected,
		HeaderRows: rows,
		// Always show every option; never window them.
		Capacity: len(d.Options),
	}
}

func (d *PermissionDialog) moveTo(idx int) {
	d.Selected = clampIndex(idx, len(d.Options))
}

func (d *PermissionDialog) Render(m Model) string {
	var b strings.Builder

	// Use most of window width, with some padding
	maxWidth := m.width - 12
	if maxWidth < 60 {
		maxWidth = 60
	}

	b.WriteString(m.styles.DialogTitle.Render(" Permission Required "))
	b.WriteString("\n\n")

	// Tool name
	toolName := shortenToolName(d.ToolCall.Name)
	b.WriteString(fmt.Sprintf("Tool: %s\n", toolName))

	// Scrollable content area
	if len(d.ContentLines) > 0 {
		b.WriteString("\n")

		// Calculate visible range. Shared with listCursor so the mouse
		// hit-test counts the same number of header rows that are drawn.
		start, end := d.visibleContent()

		// Show scroll indicator if needed
		if start > 0 {
			b.WriteString(m.styles.ToolSummary.Render("  ↑ more above"))
			b.WriteString("\n")
		}

		// Render visible lines (already styled, don't truncate - let dialog box handle it)
		for i := start; i < end; i++ {
			b.WriteString(d.ContentLines[i])
			b.WriteString("\n")
		}

		// Show scroll indicator if needed
		if end < len(d.ContentLines) {
			b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("  ↓ %d more lines", len(d.ContentLines)-end)))
			b.WriteString("\n")
		}
	}

	b.WriteString("\n")

	// Options
	for i, opt := range d.Options {
		b.WriteString(m.renderListRow(opt.Label, i == d.Selected, maxWidth-2*dialogPadX))
		b.WriteString("\n")
	}

	// Help text
	helpText := "[↑/↓] Select  [Enter] Confirm  [Esc] Cancel"
	if len(d.ContentLines) > d.MaxVisible {
		helpText = "[j/k] Scroll  [↑/↓] Select  [Enter] Confirm  [Esc] Cancel"
	}
	b.WriteString("\n" + m.styles.ToolSummary.Render(helpText))

	return m.styles.DialogBox.Width(maxWidth).Render(b.String())
}

// prepareContent generates the content lines for the permission dialog
// with syntax highlighting for edit (diff) and write (code) operations.
func (d *PermissionDialog) prepareContent(m Model) []string {
	name := strings.ToLower(d.ToolCall.Name)
	input := d.ToolCall.RawInput
	var lines []string

	switch {
	case strings.Contains(name, "edit"):
		// Show diff view
		filePath := extractJSONField(input, "file_path")
		oldStr := extractJSONField(input, "old_string")
		newStr := extractJSONField(input, "new_string")

		if filePath != "" {
			lines = append(lines, m.styles.ToolSummary.Render("File: "+shortPath(filePath)))
			lines = append(lines, "")
		}

		if oldStr != "" || newStr != "" {
			ops := diffLines(strings.Split(oldStr, "\n"), strings.Split(newStr, "\n"))
			for _, op := range ops {
				// Render the diff preview as plain text wrapped in a single
				// lipgloss foreground rather than chroma-highlighted content:
				// chroma emits its own foregrounds and resets, so wrapping it
				// in ToolDiffAdd/Remove leaked the base color after the first
				// reset (only the +/- prefix stayed colored). Plain text keeps
				// each diff line a coherent solid green/red (THEME-8).
				content := expandTabs(op.Content, 4)
				switch op.Kind {
				case DiffEqual:
					lines = append(lines, m.styles.ToolDetailText.Render("  "+content))
				case DiffDelete:
					lines = append(lines, m.styles.ToolDiffRemove.Render("- "+content))
				case DiffInsert:
					lines = append(lines, m.styles.ToolDiffAdd.Render("+ "+content))
				}
			}
		}

	case strings.Contains(name, "write"):
		// Show code content
		filePath := extractJSONField(input, "file_path")
		content := extractJSONField(input, "content")

		if filePath != "" {
			lines = append(lines, m.styles.ToolSummary.Render("File: "+shortPath(filePath)))
			lines = append(lines, "")
		}

		if content != "" {
			for _, line := range strings.Split(content, "\n") {
				lines = append(lines, m.styles.ToolDetailText.Render(line))
			}
		}

	case strings.Contains(name, "bash"):
		// Show command
		command := extractJSONField(input, "command")
		if command != "" {
			lines = append(lines, m.styles.ToolSummary.Render("Command:"))
			for _, line := range strings.Split(command, "\n") {
				lines = append(lines, "  "+line)
			}
		}

	case strings.Contains(name, "replace_lines"):
		// Show file, line range, and new content
		filePath := extractJSONField(input, "file_path")
		startLine := extractJSONField(input, "start_line")
		endLine := extractJSONField(input, "end_line")
		newContent := extractJSONField(input, "new_content")

		if filePath != "" {
			lines = append(lines, m.styles.ToolSummary.Render("File: "+shortPath(filePath)))
		}
		if startLine != "" && endLine != "" {
			lines = append(lines, m.styles.ToolSummary.Render(fmt.Sprintf("Lines: %s-%s", startLine, endLine)))
		}
		lines = append(lines, "")

		if newContent != "" {
			lines = append(lines, m.styles.ToolSummary.Render("New content:"))
			for _, line := range strings.Split(newContent, "\n") {
				// Plain text keeps each added line a coherent solid green;
				// see the edit-diff branch above for why chroma highlighting is
				// dropped in the permission preview (THEME-8).
				lines = append(lines, m.styles.ToolDiffAdd.Render("+ "+expandTabs(line, 4)))
			}
		}

	default:
		// Generic JSON display
		if input != "" {
			lines = append(lines, m.styles.ToolSummary.Render("Input:"))
			// Pretty print JSON if possible
			var prettyJSON map[string]any
			if err := json.Unmarshal([]byte(input), &prettyJSON); err == nil {
				for k, v := range prettyJSON {
					vStr := fmt.Sprintf("%v", v)
					if len(vStr) > 50 {
						vStr = vStr[:47] + "..."
					}
					lines = append(lines, fmt.Sprintf("  %s: %s", k, vStr))
				}
			} else {
				lines = append(lines, "  "+input)
			}
		}
	}

	return lines
}
