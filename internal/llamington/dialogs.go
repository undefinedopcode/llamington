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

// dialogAnchor is where a dialog wants to sit in the frame.
type dialogAnchor int

const (
	// anchorCenter is the default: centred in the frame.
	anchorCenter dialogAnchor = iota
	// anchorBottomLeft pins the dialog to the bottom-left of the chat area,
	// the way a find bar sits in less, vim or a browser. A dialog that scrolls
	// the transcript to what it finds must not be centred over the result.
	anchorBottomLeft
)

// anchoredDialog is implemented by dialogs that want somewhere other than the
// middle of the screen. Dialogs that don't implement it are centred.
type anchoredDialog interface {
	Dialog
	anchor() dialogAnchor
}

// dialogAnchorOf reports where a dialog wants to be placed.
func dialogAnchorOf(d Dialog) dialogAnchor {
	if a, ok := d.(anchoredDialog); ok {
		return a.anchor()
	}
	return anchorCenter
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
	case m.artifactDialog != nil:
		return m.artifactDialog
	case m.planDialog != nil:
		return m.planDialog
	case m.questionDialog != nil:
		return m.questionDialog
	case m.searchDialog != nil:
		return m.searchDialog
	case m.remoteDialog != nil:
		return m.remoteDialog
	case m.helpDialog != nil:
		return m.helpDialog
	case m.settingsDialog != nil:
		return m.settingsDialog
	}
	return nil
}
