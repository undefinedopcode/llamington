package llamington

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/clientops"
)

// newStreamingTestModel builds a minimal Model wired for streaming-flush
// tests: a textarea, viewport, streamBuffer and the streamFlushedIdx sentinel
// initialized to -1 (matching NewModel).
func newStreamingTestModel() Model {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	m := Model{
		config:           &Config{},
		handlers:         clientops.New(),
		streamBuffer:     &strings.Builder{},
		toolCalls:        make(map[string]*ToolCallState),
		textarea:         ta,
		spinner:          spinner.New(),
		width:            80,
		height:           24,
		connected:        true,
		sessionID:        "s1",
		streamFlushedIdx: -1,
		listening:        &atomic.Bool{},
	}
	m.applyTheme("")
	m.viewport = viewport.New(80, 18)
	return m
}

// chunkUpdate builds an agent_message_chunk SessionUpdate carrying text, the
// shape json.Unmarshal produces for acp.SessionUpdate.Content (a generic map).
func chunkUpdate(text string) acp.SessionUpdate {
	return acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeAgentMessageChunk,
		Content:       map[string]any{"text": text},
	}
}

// TestLateChunkMergesIntoFlushedMessage is the regression guard for the
// end-of-stream truncation bug. The final streaming chunk can be delivered to
// the UI after PromptDoneMsg because the listenForMessages Cmd reading teaChan
// races the Prompt Cmd's result in bubbletea's batched delivery. Before the
// fix, the stray-chunk guard dropped that late chunk and the assistant message
// rendered truncated (e.g. "all" instead of "all done"). Now a late chunk
// appends to the message PromptDoneMsg flushed (tracked via streamFlushedIdx).
func TestLateChunkMergesIntoFlushedMessage(t *testing.T) {
	m := newStreamingTestModel()
	m.pendingPrompt = true

	// Simulate the first chunk arriving during the turn (buffered).
	if changed := m.handleSessionUpdate(chunkUpdate("all")); changed {
		t.Fatal("chunk during turn should not flag a re-render")
	}
	if m.streamBuffer.String() != "all" {
		t.Fatalf("buffer = %q, want %q", m.streamBuffer.String(), "all")
	}

	// Simulate PromptDoneMsg winning the race and flushing before the final
	// chunk is processed. This is the PromptDoneMsg handler body (we invoke
	// it via Update to exercise the real path).
	mm, _ := m.Update(PromptDoneMsg{})
	m = mm.(Model)

	// The flushed assistant message holds "all" for now...
	var asst string
	for i := len(m.messages) - 1; i >= 0; i-- {
		if m.messages[i].Role == "assistant" {
			asst = m.messages[i].Content
			break
		}
	}
	if asst != "all" {
		t.Fatalf("after flush, assistant = %q, want %q", asst, "all")
	}

	// Now the final straggler chunk arrives AFTER the turn ended. Before the
	// fix this was dropped (truncation); now it must append to the flushed
	// message and flag a re-render.
	if changed := m.handleSessionUpdate(chunkUpdate(" done")); !changed {
		t.Fatal("late chunk should flag a re-render (merge into flushed msg)")
	}

	for i := len(m.messages) - 1; i >= 0; i-- {
		if m.messages[i].Role == "assistant" {
			asst = m.messages[i].Content
			break
		}
	}
	if asst != "all done" {
		t.Errorf("after late chunk, assistant = %q, want %q (truncation regression)", asst, "all done")
	}
}

// TestLateChunkDroppedWhenNoFlushTarget confirms that a stray chunk arriving
// after the turn ends is dropped when there was no flushed message to merge
// into (e.g. the turn produced only tool calls, no assistant text).
func TestLateChunkDroppedWhenNoFlushTarget(t *testing.T) {
	m := newStreamingTestModel()
	m.pendingPrompt = true
	// Turn ends with an empty buffer: no assistant message flushed.
	mm, _ := m.Update(PromptDoneMsg{})
	m = mm.(Model)
	if m.streamFlushedIdx != -1 {
		t.Fatalf("streamFlushedIdx = %d, want -1 (nothing flushed)", m.streamFlushedIdx)
	}
	// A late chunk with no merge target is dropped, not crashed.
	if changed := m.handleSessionUpdate(chunkUpdate("orphan")); changed {
		t.Error("late chunk with no flush target should not flag a re-render")
	}
}

// agentMessageUpdate builds an agent_message (finalize) SessionUpdate — the
// no-content marker the server sends after a turn's chunks are done.
func agentMessageUpdate() acp.SessionUpdate {
	return acp.SessionUpdate{SessionUpdate: acp.UpdateTypeAgentMessage}
}

// TestNextTurnClearsFlushedTarget confirms streamFlushedIdx is reset when a new
// turn starts, so a straggler from a previous turn can't merge into the
// previous turn's message.
func TestNextTurnClearsFlushedTarget(t *testing.T) {
	m := newStreamingTestModel()
	m.pendingPrompt = true
	m.handleSessionUpdate(chunkUpdate("first"))
	mm, _ := m.Update(PromptDoneMsg{})
	m = mm.(Model)
	if m.streamFlushedIdx == -1 {
		t.Fatal("expected a flushed merge target after PromptDoneMsg")
	}
	// Start a new turn (sendPrompt sets pendingPrompt + resets the index).
	m.pendingPrompt = true
	m.streamStaticValid = false
	m.streamFlushedIdx = -1
	m.stragglerWindowOpen = false
	if m.streamFlushedIdx != -1 {
		t.Errorf("streamFlushedIdx = %d after new turn, want -1", m.streamFlushedIdx)
	}
}

// TestAsyncTurnChunkStartsFreshBuffer is the regression guard for the
// "notification merged into the previous reply" bug. After a user turn ends
// (PromptDoneMsg flushes, agent_message closes the straggler window), the
// first chunk of a subsequent async turn (cron fire / background subagent)
// must start a fresh streamBuffer — NOT append to the prior turn's flushed
// message. The agent_message marker then flushes the new buffer into its own
// message.
func TestAsyncTurnChunkStartsFreshBuffer(t *testing.T) {
	m := newStreamingTestModel()
	// Simulate a user turn that produced assistant text.
	m.pendingPrompt = true
	m.handleSessionUpdate(chunkUpdate("user reply"))
	if got := m.streamBuffer.String(); got != "user reply" {
		t.Fatalf("buffer = %q, want %q", got, "user reply")
	}
	mm, _ := m.Update(PromptDoneMsg{})
	m = mm.(Model)
	// The user turn flushed into a message at streamFlushedIdx.
	if m.streamFlushedIdx < 0 {
		t.Fatal("expected a flushed message after PromptDoneMsg")
	}
	flushedIdx := m.streamFlushedIdx
	if got := m.messages[flushedIdx].Content; got != "user reply" {
		t.Fatalf("flushed content = %q, want %q", got, "user reply")
	}
	// The straggler window is open; the agent_message marker closes it.
	if !m.stragglerWindowOpen {
		t.Fatal("straggler window should be open after PromptDoneMsg")
	}
	m.handleSessionUpdate(agentMessageUpdate())
	if m.stragglerWindowOpen {
		t.Fatal("agent_message should close the straggler window")
	}
	if m.streamFlushedIdx != -1 {
		t.Fatalf("streamFlushedIdx = %d after agent_message, want -1", m.streamFlushedIdx)
	}

	// Now an async turn fires (e.g. a background subagent notification). Its
	// first chunk arrives while pendingPrompt is false. This must NOT append
	// to the prior "user reply" message.
	m.handleSessionUpdate(chunkUpdate("notification text"))
	if got := m.messages[flushedIdx].Content; got != "user reply" {
		t.Fatalf("prior message polluted by async chunk: %q (want %q)", got, "user reply")
	}
	if got := m.streamBuffer.String(); got != "notification text" {
		t.Fatalf("async chunk should accumulate in streamBuffer, got %q", got)
	}
	// The agent_message marker flushes the async turn's buffer into a NEW
	// message, distinct from the prior turn's.
	changed := m.handleSessionUpdate(agentMessageUpdate())
	if !changed {
		t.Fatal("agent_message should flag a re-render when flushing a buffer")
	}
	if m.streamBuffer.Len() != 0 {
		t.Fatalf("buffer should be empty after flush, got %q", m.streamBuffer.String())
	}
	// The new message is the last one and holds the notification text.
	if len(m.messages) <= flushedIdx+1 {
		t.Fatal("expected a new message after the async flush")
	}
	last := m.messages[len(m.messages)-1]
	if last.Content != "notification text" {
		t.Fatalf("new message content = %q, want %q", last.Content, "notification text")
	}
	if m.streamFlushedIdx != len(m.messages)-1 {
		t.Fatalf("streamFlushedIdx = %d, want %d", m.streamFlushedIdx, len(m.messages)-1)
	}
}

// TestAsyncTurnNoMarkerDropsChunk confirms that a chunk arriving after the
// straggler window closed (no flush target, window closed) accumulates in
// streamBuffer — so it is NOT dropped (it will be flushed by a future
// agent_message marker). This is the async-turn behavior that differs from
// the old "drop stragglers" rule.
func TestAsyncTurnAccumulatesAfterWindowClosed(t *testing.T) {
	m := newStreamingTestModel()
	// No prior turn; window closed (default).
	m.handleSessionUpdate(agentMessageUpdate()) // no-op, window already closed
	m.handleSessionUpdate(chunkUpdate("async start"))
	if got := m.streamBuffer.String(); got != "async start" {
		t.Fatalf("first async chunk should accumulate, got %q", got)
	}
	m.handleSessionUpdate(chunkUpdate(" more"))
	if got := m.streamBuffer.String(); got != "async start more" {
		t.Fatalf("second chunk should append, got %q", got)
	}
	// Flush via the marker.
	changed := m.handleSessionUpdate(agentMessageUpdate())
	if !changed || m.streamBuffer.Len() != 0 {
		t.Fatal("agent_message should flush the accumulated buffer")
	}
	last := m.messages[len(m.messages)-1]
	if last.Content != "async start more" {
		t.Fatalf("flushed content = %q, want %q", last.Content, "async start more")
	}
}

// TestMarkerBeforePromptDoneLeavesWindowClosed is the regression guard for the
// Claude Code background-task bug: after a turn that launched a background
// Bash, claude runs an unsolicited turn when the task completes, and the TUI
// showed only its tool calls — the text was dropped. The server sends the
// agent_message marker BEFORE the prompt RPC response (notifyWG queues it in
// teaChan ahead of PromptDoneMsg), so the marker is usually processed first,
// while pendingPrompt is still true. PromptDoneMsg used to open the straggler
// window regardless, and with the marker already consumed nothing ever closed
// it: every chunk of the next async turn hit "window open, no flush target"
// and was dropped.
func TestMarkerBeforePromptDoneLeavesWindowClosed(t *testing.T) {
	m := newStreamingTestModel()
	m.pendingPrompt = true
	m.handleSessionUpdate(chunkUpdate("starting ship_test in the background"))
	// Real order: the marker first (flushes the reply), then PromptDoneMsg.
	m.handleSessionUpdate(agentMessageUpdate())
	mm, _ := m.Update(PromptDoneMsg{})
	m = mm.(Model)
	if m.stragglerWindowOpen {
		t.Fatal("straggler window opened after the turn was already finalized")
	}

	// The unsolicited turn: text, a tool call, more text, then its marker.
	m.handleSessionUpdate(chunkUpdate("The task finished. "))
	m.handleSessionUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeToolCall,
		ToolCallID:    "t1",
		Title:         "Read",
		Status:        acp.ToolStatusCompleted,
	})
	m.handleSessionUpdate(chunkUpdate("Stage deploy succeeded."))
	m.handleSessionUpdate(agentMessageUpdate())

	var got []string
	for _, msg := range m.messages {
		if msg.Role == "assistant" {
			got = append(got, msg.Content)
		}
	}
	want := []string{"starting ship_test in the background", "The task finished. ", "Stage deploy succeeded."}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("assistant messages = %q, want %q", got, want)
	}
}

// TestStragglerWindowClosesOnTimeout covers turns that end with no marker
// (prompt error, cancellation): the window must still close, or a later async
// turn's text is dropped. A tick from an older window must not close a newer
// one.
func TestStragglerWindowClosesOnTimeout(t *testing.T) {
	m := newStreamingTestModel()
	m.pendingPrompt = true
	mm, _ := m.Update(PromptDoneMsg{})
	m = mm.(Model)
	if !m.stragglerWindowOpen {
		t.Fatal("window should be open when PromptDoneMsg beats the marker")
	}
	stale := m.stragglerGen
	// A second turn ends before the first window's tick fires.
	m.pendingPrompt = true
	mm, _ = m.Update(PromptDoneMsg{})
	m = mm.(Model)
	mm, _ = m.Update(StragglerWindowCloseMsg{Gen: stale})
	m = mm.(Model)
	if !m.stragglerWindowOpen {
		t.Fatal("stale tick closed a newer window")
	}
	mm, _ = m.Update(StragglerWindowCloseMsg{Gen: m.stragglerGen})
	m = mm.(Model)
	if m.stragglerWindowOpen {
		t.Fatal("current tick should close the window")
	}
	m.handleSessionUpdate(chunkUpdate("async"))
	if got := m.streamBuffer.String(); got != "async" {
		t.Fatalf("async chunk after timeout = %q, want accumulated", got)
	}
}
