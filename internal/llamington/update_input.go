package llamington

import (
	"context"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

func (m Model) sendPrompt() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.textarea.Value())
	if text == "" {
		return m, nil
	}

	// Add to history before reset
	m.history.Add(text)
	m.textarea.Reset()

	// Shell mode: a leading "!" runs the rest of the line in the shell. The
	// command executes locally (not via the agent) and its captured output is
	// fed to the model afterward as a record of something that already ran.
	if strings.HasPrefix(text, "!") {
		return m.runShellCommand(strings.TrimSpace(text[1:]))
	}

	// Handle client-side commands
	if handled, newModel, cmd := m.handleClientCommand(text); handled {
		return newModel, cmd
	}

	return m.submitPrompt(text, "tui")
}

// submitPrompt starts a turn with text as the user's prompt. origin says
// where it was typed ("tui" or "remote") so every screen can show it.
func (m Model) submitPrompt(text, origin string) (tea.Model, tea.Cmd) {
	m.pendingPrompt = true
	// New turn: the previous turn's cached streaming prefix is stale, and any
	// late-chunk merge target from the prior turn no longer applies.
	m.streamStaticValid = false
	m.streamFlushedIdx = -1
	m.stragglerWindowOpen = false
	m.turnFinalized = false

	// Build user message content with image badges if present.
	userContent := text
	if len(m.pendingImages) > 0 {
		for _, img := range m.pendingImages {
			userContent += "\n" + imageBadge(img)
		}
	}
	m.messages = append(m.messages, ChatMessage{
		Role:      "user",
		Content:   userContent,
		Timestamp: time.Now(),
	})
	m.setChatContent(m.renderChat())
	m.viewport.GotoBottom()
	m.remoteUserPrompt(text, origin)
	m.remoteTurnStarted()

	// Convert pending images to ACP image sources.
	acpImages := make([]acp.ImageSource, len(m.pendingImages))
	for i, img := range m.pendingImages {
		acpImages[i] = acp.ImageSource{
			Type:      "base64",
			MediaType: img.MediaType,
			Data:      img.Data,
		}
	}
	// Clear pending images now that they're being sent.
	m.pendingImages = nil

	// Deliver PromptDoneMsg directly as the Cmd result (not via teaChan) so it
	// is processed promptly when the turn ends, instead of being queued behind
	// any backlog of streaming chunk messages still draining from teaChan.
	// Clearing pendingPrompt promptly lets the stray-chunk guard in
	// handleSessionUpdate drop the leftovers.
	return m, func() tea.Msg {
		stopReason, err := m.client.Prompt(context.Background(), m.sessionID, text, acpImages)
		if err != nil {
			return ErrorMsg{Err: err}
		}
		return PromptDoneMsg{StopReason: stopReason}
	}
}

// runShellCommand launches a shell command typed via the "!command" prompt
// prefix. It executes `bash -c <command>` in the session's working directory,
// capturing combined stdout+stderr so nothing is lost. The command runs in a
// background tea.Cmd (a goroutine) so the TUI never blocks; on completion it
// emits ShellCommandDoneMsg, which Update turns into a local output line and a
// framing user message for the model.
//
// An empty command (just "!") is a no-op.
func (m Model) runShellCommand(command string) (tea.Model, tea.Cmd) {
	if command == "" {
		return m, nil
	}
	// Echo what we're about to run so the user sees the local action.
	m.messages = append(m.messages, ChatMessage{
		Role:      "command",
		Content:   "$ " + command,
		Timestamp: time.Now(),
	})
	m.setChatContent(m.renderChat())
	m.viewport.GotoBottom()

	cwd := m.cwd
	return m, func() tea.Msg {
		cmd := exec.Command("bash", "-c", command)
		if cwd != "" {
			cmd.Dir = cwd
		}
		out, err := cmd.CombinedOutput()
		return ShellCommandDoneMsg{
			Command: command,
			Output:  string(out),
			Err:     err,
		}
	}
}
