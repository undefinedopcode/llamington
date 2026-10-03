package llamington

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/reflow/wordwrap"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// QuestionDialog state for the ask-user-question dialog.
type QuestionDialog struct {
	RequestID *jsonrpc.RequestID
	Questions []acp.UserQuestion
	CurrentQ  int               // index of current question
	Selected  int               // cursor position in options list
	Toggled   map[int]bool      // for multiSelect: toggled option indices
	Answers   map[string]string // accumulated answers (question -> answer)
	OtherMode bool              // user is typing custom "Other" text
	OtherText string            // accumulated custom text
}

func (d *QuestionDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	q := d.Questions[d.CurrentQ]
	optCount := len(q.Options) + 1 // +1 for "Other" entry

	if d.OtherMode {
		// In "Other" text input mode
		switch msg.Type {
		case tea.KeyEsc:
			d.OtherMode = false
			d.OtherText = ""
		case tea.KeyEnter:
			if d.OtherText != "" {
				d.Answers[q.Question] = d.OtherText
				d.OtherMode = false
				d.OtherText = ""
				m.advanceQuestion()
			}
		case tea.KeyBackspace:
			if len(d.OtherText) > 0 {
				d.OtherText = d.OtherText[:len(d.OtherText)-1]
			}
		case tea.KeySpace:
			d.OtherText += " "
		case tea.KeyRunes:
			d.OtherText += string(msg.Runes)
		}
		return m, m.listenForMessages()
	}

	switch msg.Type {
	case tea.KeyUp:
		if d.Selected > 0 {
			d.Selected--
		}
	case tea.KeyDown:
		if d.Selected < optCount-1 {
			d.Selected++
		}
	case tea.KeySpace:
		if q.MultiSelect && d.Selected < len(q.Options) {
			idx := d.Selected
			d.Toggled[idx] = !d.Toggled[idx]
		}
	case tea.KeyEnter:
		if d.Selected == len(q.Options) {
			// "Other" entry selected
			d.OtherMode = true
			d.OtherText = ""
		} else if q.MultiSelect {
			// Collect toggled options
			var selected []string
			for i, opt := range q.Options {
				if d.Toggled[i] {
					selected = append(selected, opt.Label)
				}
			}
			if len(selected) == 0 {
				// If nothing toggled, use the cursor position
				selected = append(selected, q.Options[d.Selected].Label)
			}
			d.Answers[q.Question] = strings.Join(selected, ", ")
			m.advanceQuestion()
		} else {
			// Single select
			d.Answers[q.Question] = q.Options[d.Selected].Label
			m.advanceQuestion()
		}
	case tea.KeyEsc:
		// Cancel the entire dialog
		resp := &acp.AskUserQuestionResponse{Cancelled: true}
		m.client.RespondToRequest(d.RequestID, resp)
		m.questionDialog = nil
		m.remoteRequestClosed(d.RequestID, "cancelled")
	}
	return m, m.listenForMessages()
}

// advanceQuestion moves to the next question or finishes the dialog.
func (m *Model) advanceQuestion() {
	m.questionDialog.CurrentQ++
	if m.questionDialog.CurrentQ >= len(m.questionDialog.Questions) {
		// All questions answered, send response
		resp := &acp.AskUserQuestionResponse{Answers: m.questionDialog.Answers}
		id := m.questionDialog.RequestID
		m.client.RespondToRequest(id, resp)
		m.questionDialog = nil
		m.remoteRequestClosed(id, "tui")
	} else {
		// Reset selection state for next question
		m.questionDialog.Selected = 0
		m.questionDialog.Toggled = make(map[int]bool)
	}
}

func (d *QuestionDialog) Render(m Model) string {
	var b strings.Builder

	maxWidth := m.width - 12
	if maxWidth < 60 {
		maxWidth = 60
	}

	q := d.Questions[d.CurrentQ]

	// Header chip + progress
	header := q.Header
	if len(d.Questions) > 1 {
		header += fmt.Sprintf(" (%d/%d)", d.CurrentQ+1, len(d.Questions))
	}
	b.WriteString(m.styles.DialogTitle.Render(" " + header + " "))
	b.WriteString("\n\n")

	// Question text (word-wrapped)
	wrapWidth := maxWidth - 6
	if wrapWidth < 40 {
		wrapWidth = 40
	}
	wrapped := wordwrap.String(q.Question, wrapWidth)
	b.WriteString(wrapped)
	b.WriteString("\n\n")

	// Options list
	for i, opt := range q.Options {
		cursor := "  "
		if i == d.Selected {
			cursor = "> "
		}

		var line string
		if q.MultiSelect {
			check := "[ ]"
			if d.Toggled[i] {
				check = "[x]"
			}
			line = fmt.Sprintf("%s%s %s", cursor, check, opt.Label)
		} else {
			line = fmt.Sprintf("%s%s", cursor, opt.Label)
		}

		style := m.styles.OptionItem
		if i == d.Selected {
			style = m.styles.SelectedOpt
		}
		b.WriteString(style.Render(line))
		b.WriteString("\n")

		// Show description in muted style
		if opt.Description != "" {
			desc := wordwrap.String(opt.Description, wrapWidth-6)
			b.WriteString(m.styles.ToolSummary.Render("      " + desc))
			b.WriteString("\n")
		}
	}

	// "Other" entry
	otherCursor := "  "
	otherIdx := len(q.Options)
	if d.Selected == otherIdx {
		otherCursor = "> "
	}
	otherStyle := m.styles.OptionItem
	if d.Selected == otherIdx {
		otherStyle = m.styles.SelectedOpt
	}
	b.WriteString(otherStyle.Render(otherCursor + "Other..."))
	b.WriteString("\n")

	// "Other" text input area
	if d.OtherMode {
		b.WriteString("\n")
		inputLine := "  > " + d.OtherText + "_"
		b.WriteString(m.styles.SelectedOpt.Render(inputLine))
		b.WriteString("\n")
	}

	// Help text
	b.WriteString("\n")
	helpParts := []string{"[↑/↓] Select", "[Enter] Confirm", "[Esc] Cancel"}
	if q.MultiSelect {
		helpParts = []string{"[↑/↓] Select", "[Space] Toggle", "[Enter] Confirm", "[Esc] Cancel"}
	}
	if d.OtherMode {
		helpParts = []string{"[Type] Enter text", "[Enter] Confirm", "[Esc] Back"}
	}
	b.WriteString(m.styles.ToolSummary.Render(strings.Join(helpParts, "  ")))

	return m.styles.DialogBox.Width(maxWidth).Render(b.String())
}
