package llamington

import (
	"encoding/json"
	"strconv"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/remote"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// The TUI side of Llamington Remote.
//
// The phone is a second keyboard and screen for this model, not a second
// client of the agent. Phone input arrives here as ordinary tea messages,
// pushed onto teaChan by the hub's callbacks, so it is handled in order with
// everything else; the model tells the hub the few things ACP does not carry
// (turn state, who typed, who answered a request) through the nil-safe
// helpers below. Session updates and the two human-facing request types
// reach the hub through a tee in the client (see Client.SetTee), before this
// model ever sees them.

// RemotePromptMsg is a prompt typed on a phone.
type RemotePromptMsg struct{ Text string }

// RemoteCancelMsg cancels the running turn from a phone.
type RemoteCancelMsg struct{}

// RemoteAnswerMsg answers the open permission or question request from a
// phone. ID is the JSON-RPC id as it appeared on the wire; Result is the
// response body in ACP's shape.
type RemoteAnswerMsg struct {
	ID     json.RawMessage
	Result json.RawMessage
}

// RemoteClientsMsg reports the number of connected phones, for the status
// chip.
type RemoteClientsMsg struct{ N int }

// RemoteRoleMsg says this process started or stopped leading or following
// the machine's remote; the view re-renders so /remote and the chip agree.
type RemoteRoleMsg struct{ Role remote.Role }

// SetRemote attaches the hub: phone input is routed onto teaChan, and the
// subscriber count feeds the status chip. The hub need not be running.
func (m *Model) SetRemote(hub *remote.Hub) {
	m.remote = hub
	if hub == nil {
		return
	}
	ch := m.teaChan
	hub.SetCallbacks(remote.Callbacks{
		Prompt:  func(text string) { ch <- RemotePromptMsg{Text: text} },
		Cancel:  func() { ch <- RemoteCancelMsg{} },
		Respond: func(id, result json.RawMessage) { ch <- RemoteAnswerMsg{ID: id, Result: result} },
	})
	hub.OnClientsChanged = func(n int) { ch <- RemoteClientsMsg{N: n} }
	hub.OnRoleChanged = func(r remote.Role) { ch <- RemoteRoleMsg{Role: r} }
}

// remoteSession tells the hub which session the phone is looking at.
func (m *Model) remoteSession() {
	if m.remote == nil {
		return
	}
	m.remote.SetSession(m.sessionID, m.displayModelName(), m.cwd, m.gitBranch)
}

func (m *Model) remoteTurnStarted() {
	if m.remote != nil {
		m.remote.TurnStarted()
	}
}

func (m *Model) remoteTurnEnded(reason string) {
	if m.remote != nil {
		m.remote.TurnEnded(reason)
	}
}

func (m *Model) remoteUserPrompt(text, origin string) {
	if m.remote != nil {
		m.remote.UserPrompt(text, origin)
	}
}

// remoteRequestClosed tells the phones a permission or question request is
// no longer open and who closed it: "tui", "remote" or "cancelled".
func (m *Model) remoteRequestClosed(id *jsonrpc.RequestID, by string) {
	if m.remote == nil || id == nil {
		return
	}
	raw, err := json.Marshal(id)
	if err != nil {
		return
	}
	m.remote.RequestClosed(raw, by)
}

// handleRemoteAnswer applies a phone's answer to the open dialog, if it is
// still the dialog the answer was meant for. The model is the arbiter: the
// terminal may have answered first, in which case the dialog is already gone
// and the phone's answer is dropped — the phone learned that from the
// request.closed the terminal's answer produced.
func (m *Model) handleRemoteAnswer(msg RemoteAnswerMsg) {
	var id jsonrpc.RequestID
	if err := json.Unmarshal(msg.ID, &id); err != nil {
		return
	}
	switch {
	case m.permDialog != nil && sameRequestID(m.permDialog.RequestID, &id):
		var resp acp.RequestPermissionResponse
		if err := json.Unmarshal(msg.Result, &resp); err != nil || resp.Outcome.Type == "" {
			return
		}
		m.client.RespondToRequest(m.permDialog.RequestID, &resp)
		m.permDialog = nil
		m.remoteRequestClosed(&id, "remote")
	case m.questionDialog != nil && sameRequestID(m.questionDialog.RequestID, &id):
		var resp acp.AskUserQuestionResponse
		if err := json.Unmarshal(msg.Result, &resp); err != nil {
			return
		}
		if !resp.Cancelled && len(resp.Answers) == 0 {
			return
		}
		m.client.RespondToRequest(m.questionDialog.RequestID, &resp)
		m.questionDialog = nil
		by := "remote"
		if resp.Cancelled {
			by = "cancelled"
		}
		m.remoteRequestClosed(&id, by)
	}
}

func sameRequestID(a, b *jsonrpc.RequestID) bool {
	if a == nil || b == nil {
		return false
	}
	return a.String() == b.String()
}

// handleRemotePrompt sends a phone's prompt as if it had been typed here.
// The hub already refused prompts during a turn and command prefixes; this
// guards the same once more against the race of a turn starting meanwhile.
func (m Model) handleRemotePrompt(msg RemotePromptMsg) (tea.Model, tea.Cmd) {
	if m.pendingPrompt || !m.connected || msg.Text == "" {
		return m, m.listenForMessages()
	}
	mm, cmd := m.submitPrompt(msg.Text, "remote")
	return mm, tea.Batch(cmd, m.listenForMessages())
}

// remoteStatusChip is the status row label while phones are attached.
func (m Model) remoteStatusChip() string {
	if m.remoteClients <= 0 {
		return ""
	}
	chip := "📱 1 phone"
	if m.remoteClients != 1 {
		chip = "📱 " + strconv.Itoa(m.remoteClients) + " phones"
	}
	if m.remote != nil && m.remote.Role() == remote.RoleFollower {
		// The phones are attached to another terminal's hub; this one is
		// one of the sessions it shows.
		chip += " via leader"
	}
	return chip
}
