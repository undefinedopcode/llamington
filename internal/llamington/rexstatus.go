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
	case m.pendingPrompt || m.asyncTurn:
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

// resumableSessionID is the session a restart should bring back: the
// current one once it holds a conversation, or "" for a fresh one, which a
// restart starts fresh again.
func (m Model) resumableSessionID() string {
	if m.sessionID == "" {
		return ""
	}
	for _, msg := range m.messages {
		if msg.Role == "user" || msg.Role == "assistant" {
			return m.sessionID
		}
	}
	return ""
}

// ResumeSpec says how a restarted terminal can start llamington again
// (OSC 7577). The resumed command is Argv, with "--resume <session id>"
// inserted right after the program once the session holds a conversation.
// It goes first because Rex trust rules match the start of the command
// ("llamington --resume <uuid>") and read the flags after it.
type ResumeSpec struct {
	Token string   // the terminal's OSC7577_TOKEN
	Argv  []string // program and the flags that recreate this run, without -resume
	Cwd   string   // absolute working directory
	PID   int
	Now   func() int64 // Unix seconds; reports carry a fresh time
}

// report builds the resume report for sessionID, or a clear report when the
// command can't be expressed, so an older command isn't resumed instead.
func (r *ResumeSpec) report(sessionID string) string {
	argv := append([]string(nil), r.Argv[:1]...)
	if sessionID != "" {
		argv = append(argv, "--resume", sessionID)
	}
	argv = append(argv, r.Argv[1:]...)
	rep := rexterm.ResumeReport{PID: r.PID, Time: r.Now(), Argv: argv, Cwd: r.Cwd}
	seq, err := rep.Sequence(r.Token)
	if err != nil {
		seq, _ = r.clear()
	}
	return seq
}

func (r *ResumeSpec) clear() (string, error) {
	return rexterm.ResumeReport{PID: r.PID, Time: r.Now(), Clear: true}.Sequence(r.Token)
}

// RexOptions selects the Rex integrations WithRex turns on.
type RexOptions struct {
	Status bool        // report program status (OSC 7501)
	Resume *ResumeSpec // report how to resume (OSC 7577); nil for off
}

// rexModel wraps the TUI model and tells the terminal, whenever they
// change, what the program is doing (OSC 7501) and how to start it again
// (OSC 7577).
type rexModel struct {
	inner Model
	out   *rexterm.Output
	opts  RexOptions

	last       rexterm.Status
	lastResume *string // nil until the first report
}

// WithRex wraps m so it reports to the terminal on out. The wrapper forwards
// everything else unchanged.
func WithRex(m Model, out *rexterm.Output, opts RexOptions) tea.Model {
	return &rexModel{inner: m, out: out, opts: opts}
}

func (s *rexModel) Init() tea.Cmd { return s.inner.Init() }

func (s *rexModel) View() string { return s.inner.View() }

func (s *rexModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := s.inner.Update(msg)
	m, ok := next.(Model)
	if !ok {
		return next, cmd
	}
	s.inner = m
	// Back from a suspend (Ctrl+Z): a program run meanwhile may have replaced
	// or removed our records, so send both again.
	_, resumed := msg.(tea.ResumeMsg)
	if s.opts.Status {
		if st := m.programStatus(); resumed || st != s.last {
			s.last = st
			s.out.WriteSequence(st.Sequence())
		}
	}
	if r := s.opts.Resume; r != nil {
		id := m.resumableSessionID()
		if resumed || s.lastResume == nil || *s.lastResume != id {
			s.lastResume = &id
			s.out.WriteSequence(r.report(id))
		}
	}
	return s, cmd
}

// ClearRex removes llamington's records from the terminal. Call it only when
// the user quit on purpose: the program status, so the tab doesn't keep
// showing a finished turn for a program that is gone, and the resume record,
// so a restart doesn't bring back a program the user ended. Never call it
// when the terminal is going away (SIGHUP, SIGTERM), which is exactly when
// the resume record is needed.
func ClearRex(out *rexterm.Output, opts RexOptions) {
	if opts.Status {
		out.WriteSequence(rexterm.Status{State: rexterm.StateClear}.Sequence())
	}
	if opts.Resume != nil {
		if seq, err := opts.Resume.clear(); err == nil {
			out.WriteSequence(seq)
		}
	}
}
