package llamington

import (
	"context"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
)

// PromptDialog state for the system prompt editor.
type PromptDialog struct {
	Editor textarea.Model
}

// PromptLoadedMsg is sent when the system prompt is fetched.
type PromptLoadedMsg struct {
	Prompt string
	Err    error
}

// showPromptEditor fetches the current prompt and opens the editor.
func (m *Model) showPromptEditor() tea.Cmd {
	return func() tea.Msg {
		prompt, err := m.client.GetSystemPrompt(context.Background(), m.sessionID)
		return PromptLoadedMsg{Prompt: prompt, Err: err}
	}
}

// Update handles input in the prompt editor.
func (d *PromptDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.promptDialog = nil
		return m, m.listenForMessages()
	case tea.KeyCtrlS:
		// Save and close
		newPrompt := d.Editor.Value()
		m.promptDialog = nil
		return m, m.saveSystemPrompt(newPrompt)
	}

	// Let the textarea handle other keys
	var cmd tea.Cmd
	d.Editor, cmd = d.Editor.Update(msg)
	return m, tea.Batch(cmd, m.listenForMessages())
}

// saveSystemPrompt sends the new prompt to the server.
func (m *Model) saveSystemPrompt(prompt string) tea.Cmd {
	return func() tea.Msg {
		err := m.client.SetSystemPrompt(context.Background(), m.sessionID, prompt)
		if err != nil {
			return ErrorMsg{Err: err}
		}
		return PromptSavedMsg{}
	}
}

// PromptSavedMsg indicates the prompt was saved successfully.
type PromptSavedMsg struct{}

func (d *PromptDialog) Render(m Model) string {
	var b strings.Builder

	b.WriteString(m.styles.DialogTitle.Render(" System Prompt "))
	b.WriteString("\n\n")

	b.WriteString(d.Editor.View())
	b.WriteString("\n\n")

	b.WriteString("[Ctrl+S] Save  [Esc] Cancel")

	return m.styles.DialogBox.Render(b.String())
}
