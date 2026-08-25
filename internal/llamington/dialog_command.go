package llamington

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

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
		if len(d.Filtered) > 0 {
			selected := d.Filtered[d.Selected]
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
		m.cmdDialog = nil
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
		// First pass: find max command+args width for alignment
		maxWidth := 0
		for _, cmd := range d.Filtered {
			w := len(cmd.Name) + 1 // "/" prefix
			if cmd.Args != "" {
				w += 1 + len(cmd.Args)
			}
			if w > maxWidth {
				maxWidth = w
			}
		}
		padTo := maxWidth + 2 // gap before "- "

		// Body rows: title (1) + blank (1) + filter (1) + blank (1) +
		// blank (1) + hints (1), plus a row each for the scroll affordances.
		// The full command set (agent + custom + client-side) runs to a few
		// dozen entries, which without a window overflowed the frame — and
		// overlayDialog drops what runs past the bottom, so the [Esc] hint
		// went with it.
		w := windowFor(len(d.Filtered), d.Selected, m.dialogListCapacity(8))
		b.WriteString(m.renderMoreAbove(w))

		for i := w.Start; i < w.End; i++ {
			cmd := d.Filtered[i]

			label := "/" + cmd.Name
			if cmd.Args != "" {
				label += " " + cmd.Args
			}
			if cmd.Description != "" {
				for len(label) < padTo {
					label += " "
				}
				label += "- " + cmd.Description
			}

			b.WriteString(m.renderListRow(label, i == d.Selected))
			b.WriteString("\n")
		}

		b.WriteString(m.renderMoreBelow(w))
	}

	b.WriteString("\n[↑/↓] Select  [Enter] Run  [Tab] Insert  [Esc] Cancel")

	return m.styles.DialogBox.Render(b.String())
}
