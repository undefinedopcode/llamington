package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/claudetest"
)

// This file implements the always-on stdout reader that fixes the
// background-task desync (see claudecode.go's doc comment for the failure it
// prevents).
//
// One goroutine — ccReader.readLoop — owns claude's stdout stream for the
// entire session lifetime. It never stops reading, so nothing claude emits can
// pile up unread in the pipe: a completed background Bash task's
// task-notification turn gets consumed the moment claude produces it, not
// replayed against the next user prompt.
//
// Turns are bucketed by terminal `result` events. The stream-json protocol has
// no correlation IDs, so bucketing is positional: each result event closes the
// turn that was in flight when it arrives. The reader tracks that in-flight
// state (bucketState) and resets it at every result.
//
// A Chat/ChatStream call hands its turn to the reader via reqCh and waits for
// the response. The reader first drains any stale COMPLETED buckets (surfacing
// them as unsolicited turns), then writes the user message and consumes events
// until the first result — which is the answer to this prompt:
//
//   - If claude was idle at send time, that result terminates the turn our
//     message started. Correct.
//   - If claude was mid-turn (a background-task turn was still running), our
//     message is absorbed into it and the first result covers both. Also
//     correct — the absorbed turn's earlier text already streamed live.
//   - In-flight events observed before the send (a bucket with no result yet)
//     keep streaming into the turn once it starts; the bucket is shared, so
//     text is never double-streamed.
//
// Results that arrive while no Chat call is waiting are UNSOLICITED turns:
// claude re-invoked itself. They are surfaced through the provider's
// IdleTurnHandler (SetIdleTurnHandler) so the host can display them like a
// cron-fired turn. With no handler set they are logged and dropped.
//
// Known small race (documented, accepted): if a background task completes in
// the milliseconds between writing our prompt to claude's stdin and claude
// dequeuing it, claude may run the notification turn first; its result is then
// attributed to our prompt. The next turn re-aligns (the misattributed turn's
// real answer surfaces as an unsolicited turn). Claude's queue is FIFO, so the
// window is tiny, and the failure mode is one turn of confusion rather than a
// growing backlog.
//
// Interactive permission dialogs during an unsolicited turn (rare — an
// auto-mode unresolved tool) block the reader until answered. That is
// correct, not a hang: claude itself is parked on the same decision, so the
// next queued prompt could not have run anyway; when the user answers, the
// unsolicited turn completes and the queued prompt proceeds.

// readerRequest is one Chat/ChatStream turn handed to the reader goroutine.
type readerRequest struct {
	// ctx bounds the whole turn. A cancelled ctx means the caller gave up: the
	// reader stops streaming and drops the response; the turn's eventual
	// result is surfaced as an unsolicited turn.
	ctx context.Context
	// text is the user message body; images, when non-empty, switch the send
	// to the content-block form.
	text   string
	images []ImageContent
	// stream receives this turn's live chunks; nil for non-streaming Chat.
	// The reader sends one final StreamChunk{Done: true} when the turn ends.
	stream StreamCallback
	// resp carries the terminal response (exactly one send).
	resp chan readerResponse
}

type readerResponse struct {
	resp *ChatResponse
	err  error
}

// bucketState tracks one in-flight claude turn. It is created lazily on the
// first turn-ish event, shared across idle/active phase changes (absorption),
// and handed out when the terminating result arrives.
type bucketState struct {
	// finalText is the latest assistant text snapshot (verbose snapshots are
	// cumulative per assistant message).
	finalText string
	// emitted tracks how much text has been streamed for the current message
	// (reset at message boundaries; see snapshotDelta).
	emitted int
	// toolUseByID pairs tool_use IDs with their ToolCall for result pairing.
	toolUseByID map[string]ToolCall
	// seenToolUse prevents re-firing OnToolCall for tool_use blocks that
	// verbose snapshots repeat.
	seenToolUse map[string]bool
}

// eventSink is where one event's output goes: the active request's callbacks
// while a turn is being served, or the idle handler's between turns.
type eventSink struct {
	// stream receives text chunks; nil = drop.
	stream StreamCallback
	// handler carries the tool-lifecycle callbacks (OnToolCall/OnToolResult)
	// and OnApproval for control_requests.
	handler ToolEventHandler
	// ctx is used for control_request approval routing.
	ctx context.Context
}

// ccReader is the single owner of claude's stdout stream for one provider
// session. Created in ensureStarted, stopped in teardown.
type ccReader struct {
	p    *ClaudeCodeProvider
	sess *claudetest.Session

	// reqCh carries turn requests from run() to the loop. The loop serves one
	// at a time.
	reqCh chan *readerRequest
	// stopCh closes to ask the loop to exit; stopped closes when it has.
	stopCh  chan struct{}
	stopped chan struct{}

	// cur is the in-flight turn's state, nil between turns. Owned by the
	// reader goroutine only.
	cur *bucketState
}

func newCCReader(p *ClaudeCodeProvider, sess *claudetest.Session) *ccReader {
	return &ccReader{
		p:       p,
		sess:    sess,
		reqCh:   make(chan *readerRequest, 1),
		stopCh:  make(chan struct{}),
		stopped: make(chan struct{}),
	}
}

// start launches the read loop.
func (r *ccReader) start() {
	go r.readLoop()
}

// stop asks the loop to exit and waits briefly for it. Safe to call multiple
// times. Callers should close the session (SIGTERM claude) first or alongside,
// so a loop blocked serving a turn wakes at stream EOF.
func (r *ccReader) stop() {
	select {
	case <-r.stopCh:
	default:
		close(r.stopCh)
	}
	select {
	case <-r.stopped:
	case <-time.After(3 * time.Second):
		slog.Warn("claude code: reader did not stop within 3s")
	}
}

// send executes one turn: hand the request to the reader and wait for its
// response. Returns ctx.Err() if the turn context dies while queued or
// in-flight, or an error if the reader loop is gone (session ended).
func (r *ccReader) send(ctx context.Context, req *readerRequest) (*ChatResponse, error) {
	req.ctx = ctx
	select {
	case r.reqCh <- req:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.stopped:
		return nil, fmt.Errorf("claude code: session reader stopped before the turn was served")
	}
	select {
	case rr := <-req.resp:
		return rr.resp, rr.err
	case <-ctx.Done():
		// The reader notices the cancellation while streaming and drops the
		// response; the turn's result later surfaces as an unsolicited turn.
		return nil, ctx.Err()
	case <-r.stopped:
		return nil, fmt.Errorf("claude code: session reader stopped mid-turn")
	}
}

// readLoop is the one-and-only consumer of claude's stdout. It runs until the
// stream ends (claude exited) or stop() is called.
func (r *ccReader) readLoop() {
	defer close(r.stopped)
	for {
		select {
		case <-r.stopCh:
			return
		case req := <-r.reqCh:
			r.serveTurn(req)
		case ev, ok := <-r.sess.Events():
			if !ok {
				// Stream ended (claude exited). Exit; ensureStarted lazily
				// respawns the session on the next Chat.
				return
			}
			res, b, done, err := r.handleEvent(ev, r.idleSink())
			if done {
				// An unsolicited turn completed between prompts. Surface it.
				r.maybeSurface(res, b, err)
			}
		}
	}
}

// idleSink builds the event sink used between turns: the provider's idle
// handler, with the per-turn handler's approval as a legacy fallback (the
// ccperm socket may still forward a permission request that raced the turn
// boundary, and the stale handler used to answer those before this reader
// existed).
func (r *ccReader) idleSink() eventSink {
	idle := r.p.idleHandlerSnapshot()
	ctx := context.Background()
	if idle.isZero() {
		// No idle handler at all: fall back to the turn handler so permission
		// requests during unsolicited turns still get answered (preserves the
		// pre-reader behavior where the stale per-turn handler did this).
		return eventSink{handler: r.p.handlerSnapshot(), ctx: ctx}
	}
	// Wrap OnChunk into the StreamCallback shape (nil when not set).
	var stream StreamCallback
	if idle.OnChunk != nil {
		cb := idle.OnChunk
		stream = func(c StreamChunk) {
			if c.Content != "" {
				cb(c.Content)
			}
		}
	}
	return eventSink{
		stream:  stream,
		handler: idle.toolEventHandler(),
		ctx:     ctx,
	}
}

// serveTurn runs one requested turn end to end: drain stale completed buckets,
// write the user message, stream events until the first result, respond.
func (r *ccReader) serveTurn(req *readerRequest) {
	// If the caller gave up while the request was queued, do NOT write the
	// message — claude would run a turn nobody collects, shifting bucket
	// alignment for the next prompt.
	select {
	case <-req.ctx.Done():
		req.resp <- readerResponse{nil, req.ctx.Err()}
		return
	default:
	}

	// Drain events buffered since the last turn until the stream is quiet.
	// Completed buckets surface as unsolicited turns; an in-flight bucket
	// stays live and continues into this turn (absorption).
	r.drainIdle()

	// Mark the provider as serving so routePermission targets the turn
	// handler (not the idle handler), then write the user message.
	r.p.setServing(true)
	defer r.p.setServing(false)

	var err error
	if len(req.images) > 0 {
		blocks := []claudetest.ContentBlockInput{{Type: "text", Text: req.text}}
		for _, img := range req.images {
			media := img.MediaType
			if media == "" {
				media = "image/png"
			}
			blocks = append(blocks, claudetest.ContentBlockInput{
				Type:   "image",
				Source: &claudetest.ImageSource{Type: "base64", MediaType: media, Data: img.Data},
			})
		}
		err = r.sess.SendUserBlocks(blocks)
	} else {
		err = r.sess.SendUser(req.text)
	}
	if err != nil {
		req.resp <- readerResponse{nil, fmt.Errorf("claude code: send user: %w", err)}
		return
	}

	// Stream this turn's events until its terminal result.
	sink := eventSink{
		stream:  req.stream,
		handler: r.p.handlerSnapshot(),
		ctx:     req.ctx,
	}
	for {
		select {
		case <-r.stopCh:
			// Teardown: the caller is gone with the session; nobody will read
			// the response. Do not block on the channel.
			return
		case <-req.ctx.Done():
			// Abandoned. Stop streaming; the turn's events stay buffered for
			// the idle phase to consume and surface.
			return
		case ev, ok := <-r.sess.Events():
			if !ok {
				// Stream ended before the result event.
				req.resp <- readerResponse{nil, fmt.Errorf("claude code: stream ended before the turn's result event")}
				return
			}
			res, b, done, herr := r.handleEvent(ev, sink)
			if !done {
				continue
			}
			// The first result after our send is this turn's answer.
			if herr != nil {
				req.resp <- readerResponse{nil, herr}
				return
			}
			if req.stream != nil {
				req.stream(StreamChunk{Done: true})
			}
			out := res.UnwrapResult()
			if out == "" {
				out = b.finalText
			}
			req.resp <- readerResponse{&ChatResponse{
				Content:      out,
				FinishReason: "stop",
				Usage:        claudeUsageFromResult(*res),
			}, nil}
			return
		}
	}
}

// drainIdle consumes events buffered between turns until the stream is quiet
// (a short probe window), dispatching each through the idle sink. A completed
// bucket surfacing here — claude finishing a self-scheduled turn before our
// prompt goes out — is an unsolicited turn: surface it to the idle handler.
// An in-flight bucket (events seen, no result yet) is left live: if the stream
// goes quiet mid-turn, its remaining events continue into the served turn
// (absorption; the first result after send is the answer).
func (r *ccReader) drainIdle() {
	const probeWindow = 150 * time.Millisecond
	for {
		ev, err := r.sess.NextWithTimeout(probeWindow)
		if err != nil {
			// ErrQuiet: drained. EOF: stream over; the caller's send will
			// surface the error. Either way, done draining.
			return
		}
		res, b, done, herr := r.handleEvent(ev, r.idleSink())
		if done {
			r.maybeSurface(res, b, herr)
		}
	}
}

// handleEvent applies one event to the in-flight bucket state and routes its
// output through the given sink. It returns done=true when the event was a
// terminal result: res holds the parsed result, b the completed bucket state
// (for fallback text), and err a terminal failure for the turn (result
// parse error, or an error result). On done the in-flight state is reset.
func (r *ccReader) handleEvent(ev *claudetest.Event, sink eventSink) (res *claudetest.ResultEvent, b *bucketState, done bool, err error) {
	switch ev.Type {
	case "system":
		// system/init etc. — informational.
		return nil, nil, false, nil

	case "stream_event":
		// Only emitted with --include-partial-messages: token-by-token text
		// deltas. The cumulative assistant snapshot still arrives separately
		// and is used for tool_use tracking and finalText.
		if sink.stream == nil {
			return nil, nil, false, nil
		}
		var se claudetest.StreamEvent
		if json.Unmarshal(ev.Raw, &se) != nil || se.Event.Type != "content_block_delta" {
			return nil, nil, false, nil
		}
		var d claudetest.StreamDelta
		if json.Unmarshal(se.Event.Delta, &d) != nil {
			return nil, nil, false, nil
		}
		if d.Type == "text_delta" && d.Text != "" {
			sink.stream(StreamChunk{Content: d.Text})
			r.bucket().emitted += len(d.Text)
		}
		return nil, nil, false, nil

	case "control_request":
		// can_use_tool etc. Route through the provider's approval plumbing
		// with this sink's handler (turn handler while active, idle approval
		// otherwise).
		r.p.handleControlRequest(sink.ctx, ev, r.sess, sink.handler)
		return nil, nil, false, nil

	case "assistant":
		var a claudetest.AssistantEvent
		if json.Unmarshal(ev.Raw, &a) != nil {
			return nil, nil, false, nil
		}
		bk := r.bucket()
		text := a.TextBlocks()
		delta, isNewMsg := snapshotDelta(bk.finalText, text, bk.emitted, r.p.opts.PartialMessages)
		if isNewMsg {
			bk.emitted = 0
		}
		bk.finalText = text
		// Stream the delta beyond what this message has already emitted (via
		// snapshot deltas or partial-message deltas). With partial messages
		// active the snapshot path never re-streams (delta is empty).
		if sink.stream != nil && delta != "" {
			sink.stream(StreamChunk{Content: delta})
		}
		if len(text) > bk.emitted {
			bk.emitted = len(text)
		}
		// Forward any tool_use blocks (once each — verbose snapshots repeat).
		if sink.handler.OnToolCall != nil {
			for _, blk := range a.Blocks() {
				if blk.Type != "tool_use" || bk.seenToolUse[blk.ID] {
					continue
				}
				bk.seenToolUse[blk.ID] = true
				tc := ToolCall{ID: blk.ID, Name: blk.Name, Args: json.RawMessage(blk.Input)}
				bk.toolUseByID[blk.ID] = tc
				sink.handler.OnToolCall(tc)
			}
		}
		return nil, nil, false, nil

	case "user":
		// tool_result echo — pair with the originating call.
		if sink.handler.OnToolResult != nil {
			r.p.forwardToolResult(ev, r.bucket().toolUseByID, sink.handler)
		}
		return nil, nil, false, nil

	case "result":
		var res claudetest.ResultEvent
		if uerr := json.Unmarshal(ev.Raw, &res); uerr != nil {
			r.cur = nil
			return nil, &bucketState{}, true, fmt.Errorf("claude code: parse result: %w", uerr)
		}
		res.Raw = ev.Raw
		b := r.cur
		if b == nil {
			b = &bucketState{}
		}
		r.cur = nil
		if res.IsError {
			return &res, b, true, fmt.Errorf("claude code: turn failed: %s", res.UnwrapResult())
		}
		return &res, b, true, nil

	default:
		return nil, nil, false, nil
	}
}

// bucket returns the in-flight turn state, creating it on first use.
func (r *ccReader) bucket() *bucketState {
	if r.cur == nil {
		r.cur = &bucketState{
			toolUseByID: make(map[string]ToolCall),
			seenToolUse: make(map[string]bool),
		}
	}
	return r.cur
}

// maybeSurface delivers a completed unsolicited turn to the idle handler.
// Called by readLoop/drainIdle via handleEvent's done return when no request
// is active. err non-nil with res nil means the result event itself failed to
// parse — logged, never surfaced.
func (r *ccReader) maybeSurface(res *claudetest.ResultEvent, b *bucketState, err error) {
	if res == nil {
		slog.Warn("claude code: unsolicited turn's result event failed to parse", "error", err)
		return
	}
	idle := r.p.idleHandlerSnapshot()
	if idle.OnUnsolicitedTurn == nil {
		slog.Info("claude code: dropping unsolicited turn (no idle handler set)",
			"subtype", res.Subtype, "is_error", res.IsError)
		return
	}
	if err != nil {
		slog.Warn("claude code: unsolicited turn ended with an error", "error", err)
	}
	// Without partial messages, stream any final text the snapshots haven't
	// delivered yet so the client's stream buffer holds the full turn; with
	// partial messages the text was already streamed token-by-token.
	text := res.UnwrapResult()
	if !r.p.opts.PartialMessages && idle.OnChunk != nil && text != "" {
		if b.finalText != "" && len(text) > b.emitted {
			idle.OnChunk(text[b.emitted:])
		} else if b.finalText == "" {
			// No assistant snapshots were seen (e.g. an immediate result);
			// stream the whole text.
			idle.OnChunk(text)
		}
	}
	idle.OnUnsolicitedTurn(text)
}
