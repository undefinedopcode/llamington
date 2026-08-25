package llamington

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// ModelDialog state for the model selection dialog.
type ModelDialog struct {
	Models   []ModelConfig
	Selected int
}

func (d *ModelDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyUp:
		if d.Selected > 0 {
			d.Selected--
		}
	case tea.KeyDown:
		if d.Selected < len(d.Models)-1 {
			d.Selected++
		}
	case tea.KeyEnter:
		selectedIndex := d.Selected
		m.modelDialog = nil
		// Only switch if different from current
		if selectedIndex != m.config.SelectedIndex() {
			return m, m.switchModel(selectedIndex)
		}
	case tea.KeyEsc:
		m.modelDialog = nil
	}
	return m, m.listenForMessages()
}

func (d *ModelDialog) Render(m Model) string {
	var b strings.Builder

	b.WriteString(m.styles.DialogTitle.Render(" Select Model "))
	b.WriteString("\n\n")

	currentIndex := m.config.SelectedIndex()

	// Body rows: title (1) + blank (1) + blank (1) + hints (1), plus a row
	// each for the scroll affordances. Without a window a long model list
	// (every Ollama model a user has pulled) overflowed the frame and
	// overlayDialog dropped the rows past the bottom, hints included.
	w := windowFor(len(d.Models), d.Selected, m.dialogListCapacity(6))
	b.WriteString(m.renderMoreAbove(w))

	for i := w.Start; i < w.End; i++ {
		model := d.Models[i]

		label := model.Name
		if model.Model != "" && model.Model != model.Name {
			label = fmt.Sprintf("%s (%s)", model.Name, model.Model)
		}

		// Mark current model
		if i == currentIndex {
			label += " ●"
		}

		b.WriteString(m.renderListRow(label, i == d.Selected))
		b.WriteString("\n")
	}

	b.WriteString(m.renderMoreBelow(w))

	b.WriteString("\n[Up/Down] Select  [Enter] Switch  [Esc] Cancel")

	return m.styles.DialogBox.Render(b.String())
}
