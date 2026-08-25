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
		return d.activate(m)
	case tea.KeyEsc:
		m.modelDialog = nil
	}
	return m, m.listenForMessages()
}

// activate switches to the selected model, or just closes the dialog when the
// selection is already the active one. Shared by Enter and by a mouse click.
func (d *ModelDialog) activate(m Model) (tea.Model, tea.Cmd) {
	selectedIndex := clampIndex(d.Selected, len(d.Models))
	m.modelDialog = nil
	if len(d.Models) > 0 && selectedIndex != m.config.SelectedIndex() {
		return m, m.switchModel(selectedIndex)
	}
	return m, m.listenForMessages()
}

// listCursor reports the picker's list state. Header rows: title, blank. Body
// rows add the trailing blank and hint row plus both scroll affordances.
func (d *ModelDialog) listCursor() listCursor {
	return listCursor{
		Total:      len(d.Models),
		Selected:   d.Selected,
		HeaderRows: 2,
		BodyRows:   6,
	}
}

func (d *ModelDialog) moveTo(idx int) {
	d.Selected = clampIndex(idx, len(d.Models))
}

func (d *ModelDialog) Render(m Model) string {
	var b strings.Builder
	cw := m.dialogContentWidth()

	b.WriteString(m.styles.DialogTitle.Render(" Select Model "))
	b.WriteString("\n\n")

	currentIndex := m.config.SelectedIndex()

	// Without a window a long model list (every Ollama model a user has
	// pulled) overflowed the frame and overlayDialog dropped the rows past
	// the bottom, hints included. The window comes from listCursor so the
	// mouse hit-test resolves rows against exactly what is drawn here.
	w := m.listWindowOf(d.listCursor())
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

		b.WriteString(m.renderListRow(label, i == d.Selected, cw))
		b.WriteString("\n")
	}

	b.WriteString(m.renderMoreBelow(w))

	b.WriteString("\n[Up/Down] Select  [Enter] Switch  [Esc] Cancel")

	return m.styles.DialogBox.Width(m.dialogBoxWidth()).Render(b.String())
}
