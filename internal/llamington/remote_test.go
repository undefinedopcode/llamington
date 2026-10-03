package llamington

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// remoteTestModel is a connected model whose client writes to a buffer, so a
// test can read the JSON-RPC the model sends to the agent.
func remoteTestModel() (Model, *bytes.Buffer) {
	m := newStreamingTestModel()
	buf := &bytes.Buffer{}
	m.client = &Client{writer: buf, pending: map[string]chan *jsonrpc.Response{}}
	m.updateMarkdownRenderer()
	return m, buf
}

func numID(n int64) *jsonrpc.RequestID {
	id := jsonrpc.NewNumberID(n)
	return &id
}

func update(m Model, msg tea.Msg) Model {
	mm, _ := m.Update(msg)
	return mm.(Model)
}

func TestRemoteAnswerClosesOpenPermissionDialog(t *testing.T) {
	m, buf := remoteTestModel()
	m.permDialog = &PermissionDialog{
		RequestID: numID(17),
		Options:   []acp.PermissionOption{{ID: "allow_once", Label: "Allow"}},
	}

	m = update(m, RemoteAnswerMsg{
		ID:     json.RawMessage(`17`),
		Result: json.RawMessage(`{"outcome":{"type":"selected","optionId":"allow_once"}}`),
	})

	if m.permDialog != nil {
		t.Error("permission dialog still open after the phone answered")
	}
	out := buf.String()
	if !strings.Contains(out, `"id":17`) || !strings.Contains(out, `"allow_once"`) {
		t.Errorf("agent did not receive the phone's answer: %q", out)
	}
}

func TestRemoteAnswerForClosedRequestIsDropped(t *testing.T) {
	m, buf := remoteTestModel()
	// The terminal answered first: no dialog is open.
	m = update(m, RemoteAnswerMsg{
		ID:     json.RawMessage(`17`),
		Result: json.RawMessage(`{"outcome":{"type":"selected","optionId":"allow_once"}}`),
	})
	if buf.Len() != 0 {
		t.Errorf("a stale phone answer reached the agent: %q", buf.String())
	}

	// A different request is open: the stale answer must not touch it.
	m.permDialog = &PermissionDialog{RequestID: numID(18), Options: []acp.PermissionOption{{ID: "allow_once"}}}
	m = update(m, RemoteAnswerMsg{ID: json.RawMessage(`17`), Result: json.RawMessage(`{"outcome":{"type":"selected","optionId":"allow_once"}}`)})
	if m.permDialog == nil || buf.Len() != 0 {
		t.Error("an answer for request 17 closed the dialog for request 18")
	}
}

func TestRemoteAnswerClosesQuestionDialog(t *testing.T) {
	m, buf := remoteTestModel()
	m.questionDialog = &QuestionDialog{
		RequestID: numID(21),
		Questions: []acp.UserQuestion{{Question: "Which?", Header: "Pick", Options: []acp.UserQuestionOption{{Label: "A"}, {Label: "B"}}}},
		Toggled:   map[int]bool{},
		Answers:   map[string]string{},
	}
	m = update(m, RemoteAnswerMsg{ID: json.RawMessage(`21`), Result: json.RawMessage(`{"answers":{"Which?":"B"}}`)})
	if m.questionDialog != nil {
		t.Error("question dialog still open after the phone answered")
	}
	if out := buf.String(); !strings.Contains(out, `"id":21`) || !strings.Contains(out, `"Which?":"B"`) {
		t.Errorf("agent did not receive the answer: %q", out)
	}
}

func TestRemotePromptStartsTurnAndIsRefusedMidTurn(t *testing.T) {
	m, _ := remoteTestModel()
	m.sessionID = "s1"

	m = update(m, RemotePromptMsg{Text: "run the tests"})
	if !m.pendingPrompt {
		t.Fatal("a phone prompt did not start a turn")
	}
	last := m.messages[len(m.messages)-1]
	if last.Role != "user" || last.Content != "run the tests" {
		t.Errorf("last message = %+v, want the phone's prompt as a user message", last)
	}

	n := len(m.messages)
	m = update(m, RemotePromptMsg{Text: "and again"})
	if len(m.messages) != n {
		t.Error("a phone prompt during a running turn was accepted")
	}
}

func TestRemoteCancelEndsTurn(t *testing.T) {
	m, buf := remoteTestModel()
	m.sessionID = "s1"
	m.pendingPrompt = true

	m = update(m, RemoteCancelMsg{})
	if m.pendingPrompt {
		t.Error("turn still pending after a phone cancel")
	}
	if !strings.Contains(buf.String(), "session/cancel") {
		t.Errorf("agent did not receive session/cancel: %q", buf.String())
	}
	if last := m.messages[len(m.messages)-1]; last.Content != "Cancelled." {
		t.Errorf("last message = %q, want the cancellation note", last.Content)
	}
}

func TestRemoteClientsChipAndDialog(t *testing.T) {
	m, _ := remoteTestModel()
	m = update(m, RemoteClientsMsg{N: 2})
	found := false
	for _, p := range m.statusLayoutOf().Parts {
		if strings.Contains(p.Text, "2 phones") {
			found = true
		}
	}
	if !found {
		t.Error("status row shows no phone chip with two phones attached")
	}

	// /remote opens the dialog even with no hub: it explains itself.
	handled, mm, _ := m.handleClientCommand("/remote")
	if !handled || mm.remoteDialog == nil {
		t.Fatal("/remote did not open the dialog")
	}
	if out := mm.remoteDialog.Render(mm); !strings.Contains(out, "not available") {
		t.Errorf("dialog without a hub = %q", out)
	}
}
