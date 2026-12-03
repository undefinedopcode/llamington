package llamington

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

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

// RemoteWorkflowPollMsg is one tick of the workflow poll that feeds the
// phone's workflow list. Gen matches the chain that scheduled it, so a stale
// chain ends quietly when a newer one has taken over.
type RemoteWorkflowPollMsg struct{ Gen int }

// Poll cadence for the phone's workflow list: brisk while something runs,
// relaxed otherwise. The poll only runs while a phone is attached.
const (
	remoteWorkflowPollBusy = 2 * time.Second
	remoteWorkflowPollIdle = 10 * time.Second
)

// SetRemote attaches the hub: phone input is routed onto teaChan, and the
// subscriber count feeds the status chip. The hub need not be running.
func (m *Model) SetRemote(hub *remote.Hub) {
	m.remote = hub
	if hub == nil {
		return
	}
	ch := m.teaChan
	// Workflow lookups answer from the store directly rather than through
	// the model: the store is an in-memory map behind its own mutex, and the
	// phone is waiting on the reply.
	stores := m.stores
	hub.SetCallbacks(remote.Callbacks{
		Prompt:  func(text string) { ch <- RemotePromptMsg{Text: text} },
		Cancel:  func() { ch <- RemoteCancelMsg{} },
		Respond: func(id, result json.RawMessage) { ch <- RemoteAnswerMsg{ID: id, Result: result} },
		WorkflowStatus: func(id string) (json.RawMessage, error) {
			if stores.Workflows == nil {
				return nil, errors.New("workflows are not available in this session")
			}
			inst, err := stores.Workflows.Status(context.Background(), id)
			if err != nil {
				return nil, err
			}
			return json.Marshal(inst)
		},
		WorkflowCancel: func(id string) error {
			if stores.Workflows == nil {
				return errors.New("workflows are not available in this session")
			}
			return stores.Workflows.Cancel(context.Background(), id)
		},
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

// turnStarted and turnEnded mark a turn's start and end for every screen
// that follows it: the phone remote and the terminal's program status.
func (m *Model) turnStarted() {
	m.lastTurnEnd = ""
	m.asyncTurn = false
	if m.remote != nil {
		m.remote.TurnStarted()
	}
}

func (m *Model) turnEnded(reason string) {
	m.lastTurnEnd = reason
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

// syncRemoteWorkflows hands the current workflow list to the hub, which
// tells the phones only if it changed. It reports whether any instance is
// still running or paused, which sets the next poll's cadence.
func (m *Model) syncRemoteWorkflows() (busy bool) {
	if m.remote == nil || m.stores.Workflows == nil {
		return false
	}
	summaries, err := m.stores.Workflows.List(context.Background())
	if err != nil {
		return false
	}
	list := make([]remote.WorkflowSummary, 0, len(summaries))
	for _, s := range summaries {
		status := string(s.Status)
		if status == "running" || status == "paused" {
			busy = true
		}
		list = append(list, remote.WorkflowSummary{
			ID: s.ID, Definition: s.Definition, Status: status, CurrentState: s.CurrentState,
			CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
		})
	}
	m.remote.SetWorkflows(list)
	return busy
}

// startRemoteWorkflowPoll begins (or restarts) the poll chain that keeps the
// phone's workflow list current. It runs only while a phone is attached and
// ends itself when the last one leaves.
func (m *Model) startRemoteWorkflowPoll() tea.Cmd {
	m.remoteWfPollGen++
	m.remoteWfPolling = true
	gen := m.remoteWfPollGen
	return func() tea.Msg { return RemoteWorkflowPollMsg{Gen: gen} }
}

func (m *Model) scheduleRemoteWorkflowPoll(busy bool) tea.Cmd {
	gen := m.remoteWfPollGen
	d := remoteWorkflowPollIdle
	if busy {
		d = remoteWorkflowPollBusy
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return RemoteWorkflowPollMsg{Gen: gen} })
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
