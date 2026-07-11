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
	for i, model := range d.Models {
		cursor := "  "
		style := m.styles.OptionItem
		if i == d.Selected {
			cursor = "> "
			style = m.styles.SelectedOpt
		}

		label := model.Name
		if model.Model != "" && model.Model != model.Name {
			label = fmt.Sprintf("%s (%s)", model.Name, model.Model)
		}

		// Mark current model
		if i == currentIndex {
			label += " ●"
		}

		b.WriteString(style.Render(fmt.Sprintf("%s%s", cursor, label)))
		b.WriteString("\n")
	}

	b.WriteString("\n[Up/Down] Select  [Enter] Switch  [Esc] Cancel")

	return m.styles.DialogBox.Render(b.String())
}
