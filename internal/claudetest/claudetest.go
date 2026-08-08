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
	// Bare enables --bare (skip hooks/skills/CLAUDE.md auto-discovery). Recommended
	// for scripted use; requires ANTHROPIC_API_KEY (no subscription OAuth).
	Bare bool
	// ExtraArgs are appended to the claude invocation (e.g. "--model", "sonnet").
	ExtraArgs []string
}

// Session wraps a running `claude -p --input-format stream-json ...` subprocess
// and reads its NDJSON stdout one line at a time.
type Session struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	closed bool
	mu     sync.Mutex
	// readMu serializes stdout reads so a cancelled NextCtx goroutine (still
	// blocked on ReadBytes) drains before the next read starts, preventing two
	// goroutines from racing on the same bufio.Reader. Held for the duration of
	// a single line read.
	readMu sync.Mutex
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
	if opts.Bare {
		args = append(args, "--bare")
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
		cmd:    cmd,
		stdin:  stdin,
		stdout: bufio.NewReaderSize(stdout, 1024*1024),
	}
	return s, nil
}

// Close stops the subprocess and closes stdin. Safe to call multiple times.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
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
	return nil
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

// Next reads and parses the next NDJSON event. Returns io.EOF at stream end.
func (s *Session) Next() (*Event, error) {
	line, err := s.stdout.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	return s.parseLine(line)
}

// NextCtx is like Next but aborts the read when ctx is cancelled. It returns
// ctx.Err() when the context is cancelled mid-read; crucially, it does NOT
// close the subprocess or its stdout — the read goroutine is abandoned but the
// process keeps running, so the next turn can resume reading. (The partial line
// read into the bufio.Reader's buffer is lost on cancellation, but claude emits
// complete NDJSON lines and a cancelled turn means we no longer care about the
// in-flight response anyway.)
//
// This is the read primitive the ClaudeCodeProvider uses per turn: the per-turn
// prompt context is cancelled at the end of session.Prompt, and we must not let
// that kill the long-lived claude process (see Start's doc comment).
//
// Reads are serialized by readMu so a previously-cancelled NextCtx (whose
// goroutine is still blocked on ReadBytes) finishes its read before the next
// call starts one. This prevents two goroutines from racing on the shared
// bufio.Reader: the next call blocks on readMu until the stale read completes,
// then issues its own read. The stale line is discarded by the caller (it
// belongs to the cancelled turn's response, which we no longer want).
func (s *Session) NextCtx(ctx context.Context) (*Event, error) {
	type result struct {
		ev  *Event
		err error
	}
	// Acquire the read lock BEFORE checking ctx so a stale read goroutine from a
	// previously-cancelled call gets to drain: the next caller waits here until
	// that read finishes, then proceeds. Without this, two reads could race on
	// s.stdout.
	ch := make(chan result, 1)
	go func() {
		s.readMu.Lock()
		defer s.readMu.Unlock()
		line, err := s.stdout.ReadBytes('\n')
		if err != nil {
			ch <- result{nil, err}
			return
		}
		ev, err := s.parseLine(line)
		ch <- result{ev, err}
	}()
	select {
	case r := <-ch:
		return r.ev, r.err
	case <-ctx.Done():
		// Leave the goroutine running; it will release readMu when its ReadBytes
		// returns (claude emits a line or closes stdout eventually). The next
		// NextCtx call waits on readMu for that to happen.
		return nil, ctx.Err()
	}
}

// parseLine trims and unmarshals one NDJSON line into an Event. Shared by Next
// and NextCtx.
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
	Message messageBody  `json:"message"`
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
	Type   string         `json:"type"`   // "text" or "image"
	Text   string         `json:"text,omitempty"`
	Source *ImageSource    `json:"source,omitempty"` // image only
}

// ImageSource is the source field of an image content block.
type ImageSource struct {
	Type      string `json:"type"`       // "base64" or "url"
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
		"subtype":   subtype,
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
		// Set a read deadline via a goroutine; bufio.Reader has no deadline, so
		// we rely on the context killing the process if we over-run.
		evCh := make(chan *Event, 1)
		errCh := make(chan error, 1)
		go func() {
			ev, err := s.Next()
			if err != nil {
				errCh <- err
				return
			}
			evCh <- ev
		}()
		select {
		case ev := <-evCh:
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
		case err := <-errCh:
			return nil, fmt.Errorf("initialize: read: %w", err)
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