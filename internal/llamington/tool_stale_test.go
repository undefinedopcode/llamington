package llamington

import (
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// toolUpdate builds a tool_call SessionUpdate with the given id/title/status.
func toolUpdate(id, title string, status acp.ToolStatus) acp.SessionUpdate {
	return acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeToolCall,
		ToolCallID:    id,
		Title:         title,
		Status:        status,
	}
}

// TestStaleToolCallsSweptAtTurnEnd is the regression guard for the status
// line's "running Edit, Edit, Edit..." accumulation: a tool call whose
// terminal update never arrives (e.g. the server minted a second ToolCallID
// for the same call, so the Pending entry's ID was never completed) must be
// swept from the tracking map when the turn ends, so it cannot reappear in
// thinkingLabel on every later turn.
func TestStaleToolCallsSweptAtTurnEnd(t *testing.T) {
	m := newStreamingTestModel()
	m.pendingPrompt = true

	// A pending Edit whose completion never arrives (the zombie), and a Bash
	// that completes normally.
	m.handleSessionUpdate(toolUpdate("t1", "Edit", acp.ToolStatusPending))
	m.handleSessionUpdate(toolUpdate("t2", "bash", acp.ToolStatusInProgress))
	m.handleSessionUpdate(toolUpdate("t2", "bash", acp.ToolStatusCompleted))

	if got := m.thinkingLabel(); got == "thinking..." {
		t.Fatalf("test setup: pending tool should appear in thinkingLabel, got %q", got)
	}

	// Turn ends.
	mm, _ := m.Update(PromptDoneMsg{})
	m = mm.(Model)

	if _, ok := m.toolCalls["t1"]; ok {
		t.Error("pending tool call survived the turn-end sweep")
	}
	if _, ok := m.toolCalls["t2"]; !ok {
		t.Error("completed tool call was swept; terminal entries must stay")
	}

	// Next turn: the zombie must not resurface in the label.
	m.pendingPrompt = true
	if got := m.thinkingLabel(); got != "thinking..." {
		t.Errorf("thinkingLabel = %q on a fresh turn, want %q (stale tool leaked)", got, "thinking...")
	}
}

// TestStaleToolCallsSweptOnAsyncFinalize covers async turns (cron fires,
// workflow notifications), which end with the agent_message finalize marker
// rather than PromptDoneMsg.
func TestStaleToolCallsSweptOnAsyncFinalize(t *testing.T) {
	m := newStreamingTestModel()

	// Async turn: chunks accumulate without pendingPrompt; a tool sticks in
	// in_progress.
	m.handleSessionUpdate(chunkUpdate("working on it"))
	m.handleSessionUpdate(toolUpdate("t1", "Edit", acp.ToolStatusInProgress))

	// The finalize marker ends the async turn.
	m.handleSessionUpdate(acp.SessionUpdate{SessionUpdate: acp.UpdateTypeAgentMessage})

	if _, ok := m.toolCalls["t1"]; ok {
		t.Error("in_progress tool call survived the async finalize sweep")
	}
}
