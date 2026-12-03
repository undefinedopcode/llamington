package llamington

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/rexterm"
)

// programStatusApp is the OSC 7501 app id llamington reports under.
const programStatusApp = "llamington"

// programStatus derives the terminal's program status (OSC 7501) from the
// model. Deriving it after every update, instead of reporting at each place a
// turn starts, a dialog opens or an answer arrives from the phone, means a new
// path into one of those states can't forget to report it.
func (m Model) programStatus() rexterm.Status {
	st := rexterm.Status{App: programStatusApp, Progress: -1}
	switch {
	case m.permDialog != nil:
		st.State, st.Kind = rexterm.StateBlocked, rexterm.KindPermission
		title := m.permDialog.ToolCall.Title
		if title == "" {
			title = m.permDialog.ToolCall.Name
		}
		st.Msg = "Permission: " + title
	case m.questionDialog != nil:
		st.State, st.Kind = rexterm.StateBlocked, rexterm.KindQuestion
		st.Msg = "Question"
		if qs := m.questionDialog.Questions; len(qs) > 0 {
			st.Msg = qs[0].Question
		}
	case m.pendingPrompt:
		st.State = rexterm.StateWorking
		st.Msg = m.thinkingLabel()
	case m.lastTurnEnd == "error":
		st.State = rexterm.StateError
		st.Msg = m.lastTurnErr
	case m.lastTurnEnd == "" || m.lastTurnEnd == "cancelled":
		// Before the first turn, or the user stopped it: at rest.
		st.State = rexterm.StateIdle
	default:
		st.State = rexterm.StateDone
		st.Msg = m.lastReplyLine()
	}
	return st
}

// lastReplyLine is the first non-blank line of the latest assistant message,
// as a one-line summary of what the turn produced.
func (m Model) lastReplyLine() string {
	for i := len(m.messages) - 1; i >= 0; i-- {
		msg := m.messages[i]
		if msg.Role == "user" {
			break
		}
		if msg.Role != "assistant" {
			continue
		}
		for _, line := range strings.Split(msg.Content, "\n") {
			line = strings.TrimSpace(strings.TrimLeft(line, "#>*- "))
			if line != "" {
				return line
			}
		}
	}
	return "Finished"
}

// statusModel wraps the TUI model and reports its program status to the
// terminal whenever it changes.
type statusModel struct {
	inner Model
	out   *rexterm.Output
	last  rexterm.Status
}

// WithProgramStatus wraps m so it reports OSC 7501 program status on out.
// The wrapper forwards everything else unchanged.
func WithProgramStatus(m Model, out *rexterm.Output) tea.Model {
	return &statusModel{inner: m, out: out}
}

func (s *statusModel) Init() tea.Cmd { return s.inner.Init() }

func (s *statusModel) View() string { return s.inner.View() }

func (s *statusModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := s.inner.Update(msg)
	m, ok := next.(Model)
	if !ok {
		return next, cmd
	}
	s.inner = m
	if st := m.programStatus(); st != s.last {
		s.last = st
		s.out.WriteSequence(st.Sequence())
	}
	return s, cmd
}

// ClearProgramStatus removes llamington's record from the terminal. Call it
// once the program has quit on purpose, so the tab doesn't keep showing a
// finished turn for a program that is gone.
func ClearProgramStatus(out *rexterm.Output) {
	out.WriteSequence(rexterm.Status{State: rexterm.StateClear}.Sequence())
}
