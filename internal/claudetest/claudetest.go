// Package claudetest is a research spike: a minimal Go client for Claude Code's
// stream-json NDJSON protocol (`claude -p --input-format stream-json
// --output-format stream-json --verbose`).
//
// It is intentionally standalone — no dependencies on the rest of the project —
// so it can serve as the seed of a future Provider/connection type that wraps
// the Claude Code CLI. The protocol is reverse-engineered (see
// https://udhaykumarbala.github.io/claude-code-parser/protocol/overview.html)
// and matches what geany's cli_probe.c does for its initialize probe.
//
// Wire format:
//
//	stdin  → NDJSON: one JSON object per line, each terminated with \n.
//	         user message: {"type":"user","message":{"role":"user","content":"..."}}
//	         control req:  {"type":"control_request","request_id":"...","request":{"subtype":"initialize"}}
//	stdout ← NDJSON: one JSON object per line.
//	         system/init   {"type":"system","subtype":"init","session_id":"...","model":"..."}
//	         assistant     {"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"..."},...]}}
//	         user          {"type":"user","message":{"role":"user","content":[{"type":"tool_result",...}]}}
//	         result        {"type":"result","subtype":"success","result":"\"...\"","total_cost_usd":...}
//	         control_resp  {"type":"control_response","request_id":"...","response":{...}}
//
// The result event's `result` field is double-encoded JSON (a JSON string
// containing the actual text); UnmarshalResultString unwraps it.
package claudetest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
)

// ClaudeBinary is the default name/path of the claude CLI.
const ClaudeBinary = "claude"

// Options configures a Session.
type Options struct {
	// Binary is the path to the claude executable. Defaults to "claude".
	Binary string
	// WorkingDir is the cwd for the claude process. Empty = current dir.
	WorkingDir string
	// Verbose enables --verbose (cumulative assistant snapshots). Defaults true.
	Verbose bool
	// IncludePartialMessages enables --include-partial-messages, which emits
	// stream_event entries carrying raw Anthropic API SSE deltas (text_delta,
	// thinking_delta, input_json_delta, …) for token-by-token streaming. When
	// false, only cumulative assistant snapshots arrive (one chunk per turn
	// update, not per token).
	IncludePartialMessages bool
	// ExtraArgs are appended to the claude invocation (e.g. "--model", "sonnet").
	ExtraArgs []string
}

// Session wraps a running `claude -p --input-format stream-json ...` subprocess
// and reads its NDJSON stdout one line at a time.
//
// Reading is pump-based: Start launches a single goroutine that continuously
// reads stdout, parses each NDJSON line into an Event, and pushes it into an
// unbuffered channel. Consumers call Next / NextWithTimeout / NextCtx, all of
// which just select on the channel. This has three properties the old direct
// reads couldn't offer:
//
//   - stdout is drained even when no turn is actively reading, so a background
//     task notification emitted between turns never fills the OS pipe. It is
//     buffered here, in order, ready to be consumed.
//   - a cancelled read leaves no orphaned goroutine or half-consumed line
//     behind: cancelling just abandons the select, and the event stays in the
//     channel for the next reader.
//   - reads can be bounded by time (NextWithTimeout) for quiescence probes
//     without any per-read goroutine races on a shared bufio.Reader.
type Session struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	closed bool
	mu     sync.Mutex

	// events carries parsed stdout events, in order. Unbuffered: the pump blocks
	// until a consumer takes the event, bounding memory to one line. The pump
	// closes it at EOF or on a fatal read error.
	events chan *Event
	// readErr carries the pump's terminal error (usually io.EOF) after events
	// closes; read with Next's io.EOF return instead when non-nil.
	pumpDone chan struct{}
	// pumpErr holds the terminal read error, set before pumpDone closes.
	pumpErr error
}

// Start spawns the claude subprocess in stream-json mode and returns a Session
// ready to send messages. The caller must call Close to release the process.
//
// The subprocess is started with context.Background(), NOT the caller's ctx:
// the claude stream-json process is long-lived and reused across multiple
// turns, so it must not be killed when a single turn's context is cancelled
// (as happens in session.Prompt, which cancels its per-turn promptCtx on
// return — exec.CommandContext would then SIGKILL claude, and the next turn
// would see EOF/broken pipe). The caller controls the process lifetime via
// Close, not via the context. The ctx parameter is kept for API compatibility
// and only gates the InitTimeout in the caller's Initialize handshake.
func Start(ctx context.Context, opts Options) (*Session, error) {
	_ = ctx // see doc comment: the subprocess outlives any single turn's ctx.
	bin := opts.Binary
	if bin == "" {
		bin = ClaudeBinary
	}
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
	}
	if opts.Verbose {
		args = append(args, "--verbose")
	}
	if opts.IncludePartialMessages {
		args = append(args, "--include-partial-messages")
	}
	args = append(args, opts.ExtraArgs...)

	cmd := exec.CommandContext(context.Background(), bin, args...)
	if opts.WorkingDir != "" {
		cmd.Dir = opts.WorkingDir
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	// Capture stderr for debugging; claude writes auth errors there.
	// We surface it via slog on close.
	cmd.Stderr = &stderrLogger{}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start claude: %w", err)
	}

	s := &Session{
		cmd:      cmd,
		stdin:    stdin,
		stdout:   bufio.NewReaderSize(stdout, 1024*1024),
		events:   make(chan *Event),
		pumpDone: make(chan struct{}),
	}
	// The pump reads stdout for the lifetime of the process, independent of any
	// turn's context. See the Session doc comment: this is what makes
	// between-turn output (e.g. a completed background task's notification
	// turn) get buffered instead of filling the pipe unread.
	go s.pump()
	return s, nil
}

// pump reads NDJSON lines from stdout forever, pushing each parsed Event into
// the events channel. On EOF or a fatal read error it records the error and
// closes events. It exits only when stdout ends (claude exited) or the reader
// is blocked forever on a consumer that never comes — Close unblocks it via
// process teardown, after which Read returns EOF.
func (s *Session) pump() {
	defer close(s.events)
	defer close(s.pumpDone)
	for {
		line, err := s.stdout.ReadBytes('\n')
		if err != nil {
			// EOF (claude exited) or a broken pipe. parseLine trims; a partial
			// final line (no trailing newline) is still worth parsing when it
			// holds JSON.
			if len(line) > 0 {
				if ev, perr := s.parseLine(line); perr == nil {
					s.events <- ev
				}
			}
			s.pumpErr = err
			return
		}
		ev, err := s.parseLine(line)
		if err != nil {
			// Unparseable line: skip it rather than kill the session. Claude
			// emits NDJSON; a bad line is a protocol surprise worth logging.
			slog.Debug("claude stdout: unparseable line skipped", "error", err)
			continue
		}
		s.events <- ev
	}
}

// Close stops the subprocess and closes stdin. Safe to call multiple times.
// After the process exits, the stdout pump drains and exits; this method waits
// briefly for it (consuming any remaining events it is blocked delivering) so
// the pump goroutine never outlives the session.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	if s.stdin != nil {
		s.stdin.Close()
	}
	if s.cmd != nil && s.cmd.Process != nil {
		// Ask politely, then escalate. SIGTERM is what `kill` sends; claude
		// handles it by aborting the in-progress turn and running SessionEnd
		// hooks (per the headless docs).
		s.cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan error, 1)
		go func() { done <- s.cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			s.cmd.Process.Kill()
			<-done
		}
	}
	s.mu.Unlock()

	// The pump may be blocked delivering an event to a consumer that is gone.
	// Drain until it terminates (EOF after process death closes the channel).
	// Bounded: after process death the pump has at most the pipe's remaining
	// bytes left to read.
	drainDeadline := time.After(5 * time.Second)
	for {
		select {
		case <-s.pumpDone:
			return nil
		case <-s.events:
			// Discard a trailing event.
		case <-drainDeadline:
			return nil
		}
	}
}

// send writes one NDJSON object to stdin.
func (s *Session) send(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.stdin.Write(data)
	return err
}

// Event is a parsed NDJSON line from claude's stdout. The raw payload is kept so
// callers can inspect fields the typed view doesn't surface.
type Event struct {
	Type    string          `json:"type"`
	Subtype string          `json:"subtype,omitempty"`
	Raw     json.RawMessage `json:"-"`
}

// Next reads and parses the next NDJSON event, blocking until one arrives.
// Returns io.EOF at stream end. Events arrive in order; the pump may have read
// them long before (see the Session doc comment).
func (s *Session) Next() (*Event, error) {
	ev, ok := <-s.events
	if !ok {
		return nil, s.pumpErr
	}
	return ev, nil
}

// Events exposes the raw event stream for callers that need to select over it
// alongside other channels (e.g. the always-on reader in the agent provider).
// The channel closes at stream end (claude exited). Receiving from it consumes
// the event; mixing raw receives with Next/NextCtx/NextWithTimeout on the same
// session is fine (they all read the same channel) but obviously changes which
// caller gets which event.
func (s *Session) Events() <-chan *Event { return s.events }

// NextWithTimeout is like Next but gives up after timeout. It returns
// (nil, ErrQuiet) when nothing arrived in the window — not an error condition,
// just "the stream is quiet". A real stream error (EOF) is returned as-is.
func (s *Session) NextWithTimeout(timeout time.Duration) (*Event, error) {
	select {
	case ev, ok := <-s.events:
		if !ok {
			return nil, s.pumpErr
		}
		return ev, nil
	case <-time.After(timeout):
		return nil, ErrQuiet
	}
}

// NextCtx is like Next but aborts the read when ctx is cancelled. It returns
// ctx.Err() when the context is cancelled while waiting; crucially, it does
// NOT close the subprocess or its stdout — the event (if one arrives later)
// stays in the channel for the next reader. Cancelling a turn mid-response
// therefore loses nothing: the pump keeps buffering, and the next turn's
// reader picks up exactly where this one stopped.
//
// This is the read primitive the ClaudeCodeProvider uses per turn: the per-turn
// prompt context is cancelled at the end of session.Prompt, and we must not let
// that kill the long-lived claude process (see Start's doc comment).
func (s *Session) NextCtx(ctx context.Context) (*Event, error) {
	select {
	case ev, ok := <-s.events:
		if !ok {
			return nil, s.pumpErr
		}
		return ev, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ErrQuiet is returned by NextWithTimeout when no event arrived within the
// window. Callers use it to probe for stream quiescence.
var ErrQuiet = errors.New("claudetest: stream quiet")

// parseLine trims and unmarshals one NDJSON line into an Event. Shared by all
// read paths.
func (s *Session) parseLine(line []byte) (*Event, error) {
	// Trim trailing whitespace (the \n and any \r).
	for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
		line = line[:len(line)-1]
	}
	if len(line) == 0 {
		return nil, io.EOF
	}
	var ev Event
	if err := json.Unmarshal(line, &ev); err != nil {
		return nil, fmt.Errorf("parse line: %w (line=%q)", err, string(line))
	}
	ev.Raw = line
	return &ev, nil
}

// --- Typed input messages --------------------------------------------------

type userMessage struct {
	Type    string      `json:"type"`
	Message messageBody `json:"message"`
}

// messageBody carries a user turn. Content is `any` so it can be a plain
// string ({"role":"user","content":"..."}) or an array of ContentBlock
// ({"role":"user","content":[{"type":"text",...},{"type":"image",...}]}).
type messageBody struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

// SendUser sends a user turn with plain-text content.
func (s *Session) SendUser(content string) error {
	return s.send(userMessage{Type: "user", Message: messageBody{Role: "user", Content: content}})
}

// SendUserBlocks sends a user turn whose content is an array of content blocks
// (text + images). Use this to attach base64 images, per the Anthropic
// Messages API ContentBlockParam shape.
func (s *Session) SendUserBlocks(blocks []ContentBlockInput) error {
	return s.send(userMessage{Type: "user", Message: messageBody{Role: "user", Content: blocks}})
}

// ContentBlockInput is a content block sent on stdin: a text block or a
// base64/URL image block, matching the Anthropic Messages API shape claude
// passes straight through to the model.
type ContentBlockInput struct {
	Type   string       `json:"type"` // "text" or "image"
	Text   string       `json:"text,omitempty"`
	Source *ImageSource `json:"source,omitempty"` // image only
}

// ImageSource is the source field of an image content block.
type ImageSource struct {
	Type      string `json:"type"`                 // "base64" or "url"
	MediaType string `json:"media_type,omitempty"` // base64 only
	Data      string `json:"data,omitempty"`       // base64 only
	URL       string `json:"url,omitempty"`        // url only
}

// ControlResponse is the host's answer to a control_request the CLI sent on
// stdout (e.g. a can_use_tool permission prompt). SendControlResponse writes
// the response envelope to stdin.
//
// allow=true: {"behavior":"allow","updatedInput":{}} (pass updatedInput to
// override the tool input; empty/nil keeps the original).
// allow=false: {"behavior":"deny","message":reason,"interrupt":false}
func (s *Session) SendControlResponse(requestID, subtype string, allow bool, reason string, updatedInput map[string]any) error {
	resp := map[string]any{
		"request_id": requestID,
		"subtype":    subtype,
	}
	if allow {
		inner := map[string]any{"behavior": "allow", "updatedInput": updatedInput}
		if updatedInput == nil {
			inner["updatedInput"] = map[string]any{}
		}
		resp["response"] = inner
	} else {
		inner := map[string]any{"behavior": "deny", "message": reason, "interrupt": false}
		resp["response"] = inner
	}
	return s.send(map[string]any{
		"type":     "control_response",
		"response": resp,
	})
}

// ControlRequestEvent is a typed view of a control_request the CLI sends on
// stdout (e.g. a can_use_tool permission prompt). The Raw field carries the
// full JSON line for fields this struct doesn't surface.
type ControlRequestEvent struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id"`
	Raw       json.RawMessage `json:"-"`
}

// Request parses the inner `request` object of a control_request.
func (c ControlRequestEvent) Request() (subtype string, fields map[string]any) {
	var outer struct {
		Request map[string]any `json:"request"`
	}
	_ = json.Unmarshal(c.Raw, &outer)
	if s, ok := outer.Request["subtype"].(string); ok {
		subtype = s
	}
	return subtype, outer.Request
}

// --- Control protocol (initialize) -----------------------------------------

type controlRequest struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
}

// Initialize sends an `initialize` control_request and waits up to timeout for
// the matching control_response. Returns the inner response object.
func (s *Session) Initialize(ctx context.Context, timeout time.Duration) (json.RawMessage, error) {
	rid := uuid.NewString()
	req, _ := json.Marshal(map[string]string{"subtype": "initialize"})
	if err := s.send(controlRequest{Type: "control_request", RequestID: rid, Request: req}); err != nil {
		return nil, fmt.Errorf("send initialize: %w", err)
	}

	deadline := time.Now().Add(timeout)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("initialize: timed out after %s waiting for control_response %s", timeout, rid)
		}
		select {
		case ev, ok := <-s.events:
			if !ok {
				return nil, fmt.Errorf("initialize: read: %w", s.pumpErr)
			}
			if ev.Type == "control_response" {
				// The request_id is nested inside `response`, not at the top
				// level (verified against claude 2.1.224). Shape:
				//   {"type":"control_response","response":{"subtype":"success","request_id":"...","response":{...}}}
				var cr struct {
					Response struct {
						RequestID string          `json:"request_id"`
						Response  json.RawMessage `json:"response"`
					} `json:"response"`
				}
				if err := json.Unmarshal(ev.Raw, &cr); err != nil {
					return nil, fmt.Errorf("parse control_response: %w", err)
				}
				if cr.Response.RequestID != rid {
					// Not ours; keep reading. (A stray init/system may precede it.)
					continue
				}
				return cr.Response.Response, nil
			}
			// system/init may arrive first; log and keep waiting.
			slog.Debug("initialize: non-control_response event", "type", ev.Type, "subtype", ev.Subtype)
		case <-time.After(time.Until(deadline)):
			return nil, fmt.Errorf("initialize: timed out after %s", timeout)
		}
	}
}

// --- Typed output event helpers --------------------------------------------

// AssistantEvent is a typed view of an `assistant` event's message.content
// array. With --verbose each assistant event carries the full cumulative
// snapshot of content blocks.
type AssistantEvent struct {
	Message struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	StopReason string `json:"stop_reason,omitempty"`
}

// StreamEvent is a typed view of a `stream_event` entry, emitted only with
// --include-partial-messages. It wraps a raw Anthropic API SSE delta. The
// interesting delta types: text_delta (assistant text), thinking_delta
// (extended thinking), input_json_delta (tool-call argument JSON).
type StreamEvent struct {
	Event struct {
		Type         string          `json:"type"` // content_block_start/delta/stop, message_start/delta/stop
		Index        int             `json:"index,omitempty"`
		ContentBlock json.RawMessage `json:"content_block,omitempty"`
		Delta        json.RawMessage `json:"delta,omitempty"`
	} `json:"event"`
}

// StreamDelta is the inner delta of a content_block_delta stream_event.
type StreamDelta struct {
	Type string `json:"type"` // text_delta, thinking_delta, input_json_delta, signature_delta
	Text string `json:"text,omitempty"`
}

// ContentBlock is one element of an assistant message content array.
type ContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	ID        string          `json:"id,omitempty"`   // tool_use
	Name      string          `json:"name,omitempty"` // tool_use
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"` // tool_result
	Content   json.RawMessage `json:"content,omitempty"`     // tool_result (string or array)
	IsError   bool            `json:"is_error,omitempty"`
}

// Blocks decodes the assistant content array.
func (a AssistantEvent) Blocks() []ContentBlock {
	var blocks []ContentBlock
	// content is an array of blocks (or occasionally a string).
	raw := a.Message.Content
	if len(raw) > 0 && raw[0] == '"' {
		// string content — wrap as a single text block
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return []ContentBlock{{Type: "text", Text: s}}
		}
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil
	}
	return blocks
}

// TextBlocks concatenates all text blocks' text.
func (a AssistantEvent) TextBlocks() string {
	var out string
	for _, b := range a.Blocks() {
		if b.Type == "text" {
			out += b.Text
		}
	}
	return out
}

// ResultEvent is a typed view of the terminal `result` event.
type ResultEvent struct {
	Subtype      string  `json:"subtype"`
	SessionID    string  `json:"session_id"`
	Result       string  `json:"result"` // double-encoded JSON string
	IsError      bool    `json:"is_error"`
	TotalCostUSD float64 `json:"total_cost_usd"`
	DurationMS   int64   `json:"duration_ms"`
	NumTurns     int     `json:"num_turns"`

	// Raw holds the full JSON line the typed fields were decoded from, so
	// callers can reach fields this struct doesn't surface (notably `usage`
	// and `modelUsage`). Not populated by json.Unmarshal; the caller sets it.
	Raw json.RawMessage `json:"-"`
}

// UnwrapResult parses the double-encoded result string.
func (r ResultEvent) UnwrapResult() string {
	if r.Result == "" {
		return ""
	}
	var s string
	if err := json.Unmarshal([]byte(r.Result), &s); err != nil {
		return r.Result
	}
	return s
}

// stderrLogger collects claude's stderr lines and logs them at debug level so
// auth/config failures are visible in test output without spamming stdout.
type stderrLogger struct{}

func (l *stderrLogger) Write(p []byte) (int, error) {
	slog.Debug("claude stderr", "msg", string(p))
	return len(p), nil
}
