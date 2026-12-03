package llamington

import (
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/rexterm"
	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

func TestProgramStatusStates(t *testing.T) {
	m := newStreamingTestModel()
	if st := m.programStatus(); st.State != rexterm.StateIdle {
		t.Fatalf("fresh model: %v", st.State)
	}

	m.pendingPrompt = true
	m.toolCalls = map[string]*ToolCallState{"1": {Title: "bash", Status: "in_progress"}}
	st := m.programStatus()
	if st.State != rexterm.StateWorking || !strings.Contains(st.Msg, "running") {
		t.Fatalf("running turn: %+v", st)
	}

	m.permDialog = &PermissionDialog{ToolCall: acp.ToolCallInfo{Name: "bash", Title: "go test ./..."}}
	st = m.programStatus()
	if st.State != rexterm.StateBlocked || st.Kind != rexterm.KindPermission || !strings.Contains(st.Msg, "go test") {
		t.Fatalf("permission: %+v", st)
	}
	m.permDialog = nil

	m.questionDialog = &QuestionDialog{Questions: []acp.UserQuestion{{Question: "Which DB?"}}}
	st = m.programStatus()
	if st.State != rexterm.StateBlocked || st.Kind != rexterm.KindQuestion || st.Msg != "Which DB?" {
		t.Fatalf("question: %+v", st)
	}
	m.questionDialog = nil

	m.pendingPrompt = false
	m.messages = []ChatMessage{{Role: "user", Content: "hi"}, {Role: "assistant", Content: "\n## Fixed the bug\nmore"}}
	m.turnEnded("end_turn")
	if st := m.programStatus(); st.State != rexterm.StateDone || st.Msg != "Fixed the bug" {
		t.Fatalf("done: %+v", st)
	}

	m.turnEnded("cancelled")
	if st := m.programStatus(); st.State != rexterm.StateIdle {
		t.Fatalf("cancelled: %+v", st)
	}

	m.turnStarted()
	m.pendingPrompt = true
	next, _ := m.Update(ErrorMsg{Err: errors.New("model went away")})
	m = next.(Model)
	if st := m.programStatus(); st.State != rexterm.StateError || st.Msg != "model went away" {
		t.Fatalf("error: %+v", st)
	}
}

func TestLastReplyLineStopsAtUserMessage(t *testing.T) {
	m := newStreamingTestModel()
	m.messages = []ChatMessage{{Role: "assistant", Content: "old reply"}, {Role: "user", Content: "next"}}
	if got := m.lastReplyLine(); got != "Finished" {
		t.Fatalf("got %q, want the fallback (no reply after the prompt)", got)
	}
}

// TestStatusModelReportsChangesOnly checks the wrapper writes a report when
// the status changes and stays quiet when it doesn't.
func TestStatusModelReportsChangesOnly(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := &rexModel{inner: newStreamingTestModel(), out: rexterm.NewOutput(f), opts: RexOptions{Status: true}}

	type noop struct{}
	s.Update(noop{})
	s.Update(noop{})
	s.inner.pendingPrompt = true
	s.Update(noop{})

	data, _ := os.ReadFile(f.Name())
	got := string(data)
	if n := strings.Count(got, "\x1b]7501;"); n != 2 {
		t.Fatalf("want 2 reports (idle, working), got %d: %q", n, got)
	}
	if !strings.Contains(got, "state=idle") || !strings.Contains(got, "state=working") {
		t.Fatalf("reports = %q", got)
	}
}

// TestRexModelResumeReports checks the resume command follows the session:
// a fresh session reports the bare command, a session with a conversation
// adds -resume <id>, and nothing is re-sent while it stays the same.
func TestRexModelResumeReports(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	spec := &ResumeSpec{
		Token: "abcdefghijklmnopqrstuvwxyz",
		Argv:  []string{"llamington", "-cwd", "/work"},
		Cwd:   "/work",
		PID:   42,
		Now:   func() int64 { return 1795543200 },
	}
	s := &rexModel{inner: newStreamingTestModel(), out: rexterm.NewOutput(f), opts: RexOptions{Resume: spec}}
	s.inner.sessionID = "sess-1"

	type noop struct{}
	s.Update(noop{})
	s.Update(noop{})
	s.inner.messages = append(s.inner.messages, ChatMessage{Role: "user", Content: "hi"})
	s.Update(noop{})
	s.Update(noop{})

	data, _ := os.ReadFile(f.Name())
	reports := strings.Split(strings.TrimSuffix(string(data), "\x1b\\"), "\x1b\\")
	if len(reports) != 2 {
		t.Fatalf("want 2 reports, got %d: %q", len(reports), data)
	}
	argvOf := func(rep string) []string {
		for _, p := range strings.Split(strings.TrimPrefix(rep, "\x1b]7577;"), ":") {
			if v, ok := strings.CutPrefix(p, "argv="); ok {
				var out []string
				for _, e := range strings.Split(v, ",") {
					out = append(out, decodeB64(t, e))
				}
				return out
			}
		}
		t.Fatalf("no argv in %q", rep)
		return nil
	}
	if got := strings.Join(argvOf(reports[0]), " "); got != "llamington -cwd /work" {
		t.Fatalf("fresh session argv = %q", got)
	}
	if got := strings.Join(argvOf(reports[1]), " "); got != "llamington --resume sess-1 -cwd /work" {
		t.Fatalf("conversation argv = %q", got)
	}
}

func decodeB64(t *testing.T, s string) string {
	t.Helper()
	d, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("bad base64 %q: %v", s, err)
	}
	return string(d)
}

// TestProgramStatusAsyncTurn checks a turn the server starts on its own (a
// background subagent finishing, a cron fire) shows as working while it
// streams and done once its finalize marker arrives.
func TestProgramStatusAsyncTurn(t *testing.T) {
	m := newStreamingTestModel()
	m.handleSessionUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeAgentMessageChunk,
		Content:       map[string]any{"type": "text", "text": "Background task finished: all green"},
	})
	if st := m.programStatus(); st.State != rexterm.StateWorking {
		t.Fatalf("streaming async turn: %+v", st)
	}
	m.handleSessionUpdate(acp.SessionUpdate{SessionUpdate: acp.UpdateTypeAgentMessage})
	st := m.programStatus()
	if st.State != rexterm.StateDone || st.Msg != "Background task finished: all green" {
		t.Fatalf("after the marker: %+v", st)
	}
}

// TestRexModelWorkflowRecords checks workflow instances get wf/<id>
// records: one already finished when the TUI opened is left alone, a
// running one is reported working, then done when it succeeds, and nothing
// is re-sent while it stays the same.
func TestRexModelWorkflowRecords(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	store := &remoteWfStore{summaries: []workflows.Summary{
		{ID: "wf_old", Definition: "lint", Status: workflows.StatusSucceeded},
		{ID: "wf_new", Definition: "deploy", Status: workflows.StatusRunning, CurrentState: "build"},
	}}
	m := newStreamingTestModel()
	m.stores.Workflows = store
	s := &rexModel{inner: m, out: rexterm.NewOutput(f), opts: RexOptions{Status: true}, started: time.Now()}

	s.pollWorkflows()
	s.pollWorkflows()
	store.summaries[1].Status = workflows.StatusSucceeded
	// Started and finished between two polls, after the TUI opened.
	store.summaries = append(store.summaries, workflows.Summary{
		ID: "wf_quick", Definition: "noop", Status: workflows.StatusSucceeded, CreatedAt: s.started.Add(time.Second)})
	s.pollWorkflows()

	data, _ := os.ReadFile(f.Name())
	got := string(data)
	if strings.Contains(got, "wf_old") {
		t.Fatalf("an instance finished before the TUI opened got a record: %q", got)
	}
	if n := strings.Count(got, "id=wf/wf_new"); n != 2 {
		t.Fatalf("want 2 reports for wf_new (working, done), got %d: %q", n, got)
	}
	if !strings.Contains(got, "state=done:id=wf/wf_quick") {
		t.Fatalf("an instance that ran between polls got no record: %q", got)
	}
	if !strings.Contains(got, "state=working:id=wf/wf_new") || !strings.Contains(got, "state=done:id=wf/wf_new") {
		t.Fatalf("reports = %q", got)
	}
}
