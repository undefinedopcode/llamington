package llamington

import (
	tea "github.com/charmbracelet/bubbletea"
)

// Dialog is a modal overlay (permission prompt, question, model picker, command
// palette, prompt editor, session picker, task picker). The seven dialogs share
// the same structurally-identical shape: transient state in a per-dialog struct
// plus an update/render pair. Each dialog owns its state; Update handles a key
// event (returning the updated model and any command, and setting its own model
// field to nil to close), and Render draws the dialog body from the current
// model's styles and dimensions.
//
// Only one dialog is active at a time; activeDialog resolves it from the model.
// The setup/helper methods (showCommandDialog, advanceQuestion, ...) remain
// Model methods because they either construct a dialog or drive model-level
// side effects (client RPCs, background loads) and so are not part of this
// interface.
type Dialog interface {
	Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd)
	Render(m Model) string
}

// activeDialog returns the single currently-open dialog, or nil when none is
// showing. The precedence order matches the historical dispatch order in
// Update and View so behaviour is unchanged.
func (m Model) activeDialog() Dialog {
	switch {
	case m.permDialog != nil:
		return m.permDialog
	case m.modelDialog != nil:
		return m.modelDialog
	case m.cmdDialog != nil:
		return m.cmdDialog
	case m.promptDialog != nil:
		return m.promptDialog
	case m.sessionDialog != nil:
		return m.sessionDialog
	case m.taskDialog != nil:
		return m.taskDialog
	case m.workflowDialog != nil:
		return m.workflowDialog
	case m.questionDialog != nil:
		return m.questionDialog
	case m.searchDialog != nil:
		return m.searchDialog
	}
	return nil
}
