package llamington

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// CommandDialog state for the command picker popup.
type CommandDialog struct {
	Filter   string             // Current filter text (without leading /)
	Commands []acp.SlashCommand // All available commands
	Filtered []acp.SlashCommand // Filtered commands based on input
	Selected int                // Currently selected index in filtered list
}

// showCommandDialog opens the command picker popup.
func (m *Model) showCommandDialog() {
	m.cmdDialog = &CommandDialog{
		Filter:   "",
		Commands: m.commands,
		Filtered: m.commands,
		Selected: 0,
	}
}

// Update handles input in the command picker.
func (d *CommandDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyUp:
		if d.Selected > 0 {
			d.Selected--
		}
	case tea.KeyDown:
		if d.Selected < len(d.Filtered)-1 {
			d.Selected++
		}
	case tea.KeyEnter:
		return d.activate(m)
	case tea.KeyTab:
		// Tab inserts command into textarea for arg entry (useful for optional-arg commands)
		if len(d.Filtered) > 0 {
			selected := d.Filtered[d.Selected]
			cmd := "/" + selected.Name + " "
			m.textarea.SetValue(cmd)
			m.textarea.CursorEnd()
			m.cmdDialog = nil
			return m, m.listenForMessages()
		}
	case tea.KeyEsc:
		m.cmdDialog = nil
	case tea.KeyBackspace:
		if len(d.Filter) > 0 {
			d.Filter = d.Filter[:len(d.Filter)-1]
			m.filterCommands()
		} else {
			// Backspace on empty filter closes dialog
			m.cmdDialog = nil
		}
	case tea.KeyRunes:
		// Add typed characters to filter
		d.Filter += string(msg.Runes)
		m.filterCommands()
	}
	return m, m.listenForMessages()
}

// activate runs the selected command: one that takes required arguments is
// inserted into the input for the user to complete, anything else is sent
// straight away. Shared by Enter and by a mouse click on the row.
func (d *CommandDialog) activate(m Model) (tea.Model, tea.Cmd) {
	if len(d.Filtered) == 0 {
		m.cmdDialog = nil
		return m, m.listenForMessages()
	}
	selected := d.Filtered[clampIndex(d.Selected, len(d.Filtered))]
	cmd := "/" + selected.Name
	if selected.Args != "" && !strings.HasPrefix(selected.Args, "[") {
		// Command requires arguments - insert and let user type
		cmd += " "
		m.textarea.SetValue(cmd)
		m.textarea.CursorEnd()
		m.cmdDialog = nil
		return m, m.listenForMessages()
	}
	// No arguments or optional arguments - execute immediately
	m.textarea.SetValue(cmd)
	m.cmdDialog = nil
	return m.sendPrompt()
}

// listCursor reports the picker's list state for rendering and hit-testing.
// Header rows: title, blank, filter line, blank. Body rows add the trailing
// blank and hint row plus both scroll affordances.
func (d *CommandDialog) listCursor() listCursor {
	return listCursor{
		Total:      len(d.Filtered),
		Selected:   d.Selected,
		HeaderRows: 4,
		BodyRows:   8,
	}
}

func (d *CommandDialog) moveTo(idx int) {
	d.Selected = clampIndex(idx, len(d.Filtered))
}

// filterCommands updates the filtered command list based on current filter.
func (m *Model) filterCommands() {
	if m.cmdDialog == nil {
		return
	}
	filter := strings.ToLower(m.cmdDialog.Filter)
	m.cmdDialog.Filtered = nil
	for _, cmd := range m.cmdDialog.Commands {
		if strings.HasPrefix(strings.ToLower(cmd.Name), filter) {
			m.cmdDialog.Filtered = append(m.cmdDialog.Filtered, cmd)
		}
	}
	// Reset selection if out of bounds
	if m.cmdDialog.Selected >= len(m.cmdDialog.Filtered) {
		m.cmdDialog.Selected = 0
	}
}

func (d *CommandDialog) Render(m Model) string {
	var b strings.Builder
	// Each row is a command paired with a sentence describing it, so this
	// picker is sized as a reference dialog rather than as a bare list.
	cw := m.dialogContentWidthCapped(dialogReferenceCap)

	b.WriteString(m.styles.DialogTitle.Render(" Commands "))
	b.WriteString("\n\n")

	// Show filter input
	filterDisplay := "/" + d.Filter
	if d.Filter == "" {
		filterDisplay = "/..."
	}
	b.WriteString(fmt.Sprintf("  %s\n\n", filterDisplay))

	// Show filtered commands
	if len(d.Filtered) == 0 {
		b.WriteString(m.styles.SystemMessage.Render("  No matching commands"))
		b.WriteString("\n")
	} else {
		// First pass: find max command+args width for alignment.
		//
		// Bounded, because the column is shared: one verbose entry (an agent
		// command with a long argument spec) used to set the indent for all of
		// them, so every description started far to the right and was
		// ellipsised by renderListRow. Past the bound the name simply runs
		// into its own description rather than taxing the other rows.
		const maxNameCol = 28
		maxWidth := 0
		for _, cmd := range d.Filtered {
			w := lipgloss.Width("/" + cmd.Name)
			if cmd.Args != "" {
				w += 1 + lipgloss.Width(cmd.Args)
			}
			if w > maxWidth {
				maxWidth = w
			}
		}
		if maxWidth > maxNameCol {
			maxWidth = maxNameCol
		}
		padTo := maxWidth + 2 // gap before "- "

		// The full command set (agent + custom + client-side) runs to a few
		// dozen entries, which without a window overflowed the frame — and
		// overlayDialog drops what runs past the bottom, so the [Esc] hint
		// went with it. The window comes from listCursor so the mouse
		// hit-test resolves rows against exactly what is drawn here.
		w := m.listWindowOf(d.listCursor())
		b.WriteString(m.renderMoreAbove(w))

		for i := w.Start; i < w.End; i++ {
			cmd := d.Filtered[i]

			label := "/" + cmd.Name
			if cmd.Args != "" {
				label += " " + cmd.Args
			}
			if cmd.Description != "" {
				for lipgloss.Width(label) < padTo {
					label += " "
				}
				label += "- " + cmd.Description
			}

			b.WriteString(m.renderListRow(label, i == d.Selected, cw))
			b.WriteString("\n")
		}

		b.WriteString(m.renderMoreBelow(w))
	}

	b.WriteString("\n[↑/↓] Select  [Enter] Run  [Tab] Insert  [Esc] Cancel")

	return m.styles.DialogBox.Width(m.dialogBoxWidthCapped(dialogReferenceCap)).Render(b.String())
}
