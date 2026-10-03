package remote

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"sync"
	"time"
)

// A Session is one llamington process as the phone sees it: its identity,
// its turn and pending-request state, and a sequenced ring of the frames it
// has produced. Every process has exactly one, whether it leads or follows.
//
// Frames leave through a sink: the leader's intake when this process holds
// the port, or the unix-socket link to whichever process does. The ring
// stays here either way, so a leader handoff replays from each process's
// own memory rather than from anything the old leader held.

// WorkflowSummary is one workflow instance as the phone lists it. It mirrors
// workflows.Summary field for field; the TUI converts so this package stays
// free of the engine.
type WorkflowSummary struct {
	ID           string    `json:"id"`
	Definition   string    `json:"definition"`
	Status       string    `json:"status"`
	CurrentState string    `json:"currentState"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// SessionState is what the phone is told about a session.
type SessionState struct {
	ID         string            `json:"id"`
	Host       string            `json:"host"`
	Cwd        string            `json:"cwd"`
	Name       string            `json:"name"` // folder name, the label a phone shows
	Model      string            `json:"model"`
	Branch     string            `json:"branch,omitempty"`
	ACPSession string            `json:"acpSessionId"`
	Turn       Turn              `json:"turn"`
	Pending    json.RawMessage   `json:"pending,omitempty"` // the open request, as its JSON-RPC request frame
	Plan       json.RawMessage   `json:"plan,omitempty"`
	Workflows  []WorkflowSummary `json:"workflows,omitempty"` // this process's workflow instances, newest poll
	Seq        uint64            `json:"seq"`                 // newest sequence number
	StartedAt  time.Time         `json:"startedAt"`
}

// Turn mirrors the TUI's turn clock.
type Turn struct {
	Active     bool      `json:"active"`
	StartedAt  time.Time `json:"startedAt,omitempty"`
	StopReason string    `json:"stopReason,omitempty"`
}

type ringEntry struct {
	seq  uint64
	data []byte
}

// sessionFrame is one sequenced frame leaving a session, with the session's
// state as it stands after the frame so a mirror never has to derive it.
type sessionFrame struct {
	Seq   uint64
	Data  []byte
	State SessionState
}

// Callbacks is how phone input reaches the TUI model. Each is invoked off
// the model's goroutine and must return quickly; the TUI side pushes a
// message onto its own channel.
type Callbacks struct {
	// Prompt sends text as a new user prompt.
	Prompt func(text string)
	// Cancel cancels the running turn.
	Cancel func()
	// Respond answers the open permission or question request. id is the
	// JSON-RPC id as it appeared on the wire; result is the response body in
	// ACP's shape (RequestPermissionResponse or AskUserQuestionResponse).
	Respond func(id, result json.RawMessage)
	// WorkflowStatus returns one workflow instance, as workflows.Instance
	// marshals, for the phone's detail view. Called off the model's
	// goroutine; the store's lookup is an in-memory read.
	WorkflowStatus func(id string) (json.RawMessage, error)
	// WorkflowCancel cancels a running or paused workflow instance.
	WorkflowCancel func(id string) error
}

type Session struct {
	mu     sync.Mutex
	state  SessionState
	ring   []ringEntry
	cb     Callbacks
	sink   func(sessionFrame)
	wfJSON string // last workflow list as sent, to emit only on change
}

func newSession(host string) *Session {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return &Session{state: SessionState{ID: hex.EncodeToString(b), Host: host, StartedAt: time.Now()}}
}

// ID is the session's stable identifier for the life of the process.
func (s *Session) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.ID
}

// State returns a copy of the current state.
func (s *Session) State() SessionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *Session) setSink(fn func(sessionFrame)) {
	s.mu.Lock()
	s.sink = fn
	s.mu.Unlock()
}

func (s *Session) setCallbacks(cb Callbacks) {
	s.mu.Lock()
	s.cb = cb
	s.mu.Unlock()
}

func (s *Session) callbacks() Callbacks {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cb
}

// ringCopy returns the ring for a register message.
func (s *Session) ringCopy() []ringEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ringEntry(nil), s.ring...)
}

// event stamps a frame with the session id and the next sequence number,
// remembers it, and hands it to the sink.
func (s *Session) event(typ string, fields map[string]any) {
	s.mu.Lock()
	s.state.Seq++
	seq := s.state.Seq
	withSession := make(map[string]any, len(fields)+1)
	for k, v := range fields {
		withSession[k] = v
	}
	withSession["session"] = s.state.ID
	data := frame(typ, seq, withSession)
	s.ring = append(s.ring, ringEntry{seq: seq, data: data})
	if len(s.ring) > ringDepth {
		s.ring = s.ring[len(s.ring)-ringDepth:]
	}
	f := sessionFrame{Seq: seq, Data: data, State: s.state}
	sink := s.sink
	s.mu.Unlock()
	if sink != nil {
		sink(f)
	}
}

// ---- mutations the TUI drives ---------------------------------------------

func (s *Session) setIdentity(acpSessionID, model, cwd, branch string) {
	s.mu.Lock()
	s.state.ACPSession, s.state.Model, s.state.Cwd, s.state.Branch = acpSessionID, model, cwd, branch
	s.state.Name = filepath.Base(cwd)
	if s.state.Name == "." || s.state.Name == "/" || s.state.Name == "" {
		s.state.Name = cwd
	}
	s.mu.Unlock()
	s.event("session", map[string]any{"acpSessionId": acpSessionID, "model": model, "cwd": cwd, "branch": branch, "name": s.State().Name})
}

func (s *Session) setPlan(plan json.RawMessage) {
	s.mu.Lock()
	s.state.Plan = plan
	s.mu.Unlock()
}

// tee receives one JSON-RPC message the client read from the agent and
// forwards it inside an acp frame; a request becomes the pending request.
func (s *Session) tee(raw json.RawMessage) {
	var probe struct {
		Method string          `json:"method"`
		ID     json.RawMessage `json:"id"`
		Params struct {
			Update json.RawMessage `json:"update"`
		} `json:"params"`
	}
	_ = json.Unmarshal(raw, &probe)

	s.mu.Lock()
	if len(probe.ID) > 0 && (probe.Method == "session/request_permission" || probe.Method == "session/ask_user_question") {
		s.state.Pending = append(json.RawMessage(nil), raw...)
	}
	if probe.Method == "session/update" {
		var upd struct {
			Kind    string          `json:"sessionUpdate"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(probe.Params.Update, &upd) == nil && upd.Kind == "plan_update" {
			s.state.Plan = upd.Content
		}
	}
	s.mu.Unlock()
	s.event("acp", map[string]any{"msg": raw})
}

func (s *Session) turnStarted() {
	s.mu.Lock()
	s.state.Turn = Turn{Active: true, StartedAt: time.Now()}
	s.mu.Unlock()
	s.event("turn", map[string]any{"state": "started"})
}

func (s *Session) turnEnded(stopReason string) {
	s.mu.Lock()
	started := s.state.Turn.StartedAt
	s.state.Turn = Turn{Active: false, StopReason: stopReason}
	s.state.Pending = nil
	s.mu.Unlock()
	var elapsed time.Duration
	if !started.IsZero() {
		elapsed = time.Since(started)
	}
	s.event("turn", map[string]any{"state": "ended", "stopReason": stopReason, "elapsed": elapsed.Seconds()})
}

func (s *Session) userPrompt(text, origin string) {
	s.event("user", map[string]any{"text": text, "origin": origin})
}

// setWorkflows records the latest poll of this process's workflow
// instances and tells the phones only when something changed, so a quiet
// poll adds nothing to the ring.
func (s *Session) setWorkflows(list []WorkflowSummary) {
	if list == nil {
		list = []WorkflowSummary{}
	}
	enc, err := json.Marshal(list)
	if err != nil {
		return
	}
	s.mu.Lock()
	if string(enc) == s.wfJSON {
		s.mu.Unlock()
		return
	}
	s.wfJSON = string(enc)
	s.state.Workflows = list
	s.mu.Unlock()
	s.event("workflows", map[string]any{"workflows": list})
}

func (s *Session) requestClosed(id json.RawMessage, by string) {
	s.mu.Lock()
	s.state.Pending = nil
	s.mu.Unlock()
	s.event("request.closed", map[string]any{"id": id, "by": by})
}

// frame marshals {"type":..., "seq":..., ...fields}. seq 0 is omitted.
func frame(typ string, seq uint64, fields map[string]any) []byte {
	m := make(map[string]any, len(fields)+2)
	for k, v := range fields {
		m[k] = v
	}
	m["type"] = typ
	if seq > 0 {
		m["seq"] = seq
	}
	data, err := json.Marshal(m)
	if err != nil {
		data, _ = json.Marshal(map[string]any{"type": "error", "message": "unmarshalable frame"})
	}
	return data
}
