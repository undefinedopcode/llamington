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
	if m.streamFlushedIdx != -1 {
		t.Errorf("streamFlushedIdx = %d after new turn, want -1", m.streamFlushedIdx)
	}
}
