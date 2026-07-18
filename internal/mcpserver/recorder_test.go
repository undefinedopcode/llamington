package mcpserver

import (
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

func TestRecorderChunkAccumulation(t *testing.T) {
	r := NewSessionRecorder("s1")
	r.RecordUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeAgentMessageChunk,
		Content:       &acp.ContentBlock{Type: "text", Text: "Hello "},
	})
	r.RecordUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeAgentMessageChunk,
		Content:       &acp.ContentBlock{Type: "text", Text: "world"},
	})

	snap := r.Snapshot(false)
	if snap.AssistantText != "Hello world" {
		t.Fatalf("assistant text = %q, want %q", snap.AssistantText, "Hello world")
	}
	if snap.Chunks != 2 {
		t.Fatalf("chunks = %d, want 2", snap.Chunks)
	}
}

func TestRecorderChunkMapContent(t *testing.T) {
	// The JSON-RPC path may deliver Content as map[string]any.
	r := NewSessionRecorder("s1")
	r.RecordUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeAgentMessageChunk,
		Content: map[string]any{
			"type": "text",
			"text": "from map",
		},
	})
	if got := r.Snapshot(false).AssistantText; got != "from map" {
		t.Fatalf("assistant text = %q, want %q", got, "from map")
	}
}

func TestRecorderToolCallUpsert(t *testing.T) {
	r := NewSessionRecorder("s1")

	// Pending tool call: title "Edit internal/foo.go".
	r.RecordUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeToolCall,
		ToolCallID:    "tc1",
		Title:         "Edit internal/foo.go",
		Kind:          acp.ToolKindEdit,
		Status:        acp.ToolStatusPending,
		RawInput:      jsonRaw(`{"file_path":"internal/foo.go","old_string":"a","new_string":"b"}`),
	})

	// Completed: result arrives.
	r.RecordUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeToolCallUpdate,
		ToolCallID:    "tc1",
		Status:        acp.ToolStatusCompleted,
		RawOutput:     jsonRaw(`"ok"`),
	})

	snap := r.Snapshot(true)
	if len(snap.ToolCalls) != 1 {
		t.Fatalf("tool calls = %d, want 1", len(snap.ToolCalls))
	}
	tc := snap.ToolCalls[0]
	if tc.ID != "tc1" {
		t.Fatalf("id = %q", tc.ID)
	}
	if tc.Status != string(acp.ToolStatusCompleted) {
		t.Fatalf("status = %q, want completed", tc.Status)
	}
	if tc.Name != "edit" {
		t.Fatalf("name = %q, want edit", tc.Name)
	}
	if tc.Kind != string(acp.ToolKindEdit) {
		t.Fatalf("kind = %q, want edit", tc.Kind)
	}

	if len(snap.FileEdits) != 1 {
		t.Fatalf("file edits = %d, want 1", len(snap.FileEdits))
	}
	fe := snap.FileEdits[0]
	if fe.Path != "internal/foo.go" {
		t.Fatalf("edit path = %q, want internal/foo.go", fe.Path)
	}
	if fe.Op != "edit" {
		t.Fatalf("edit op = %q, want edit", fe.Op)
	}
}

func TestRecorderToolCallFailed(t *testing.T) {
	r := NewSessionRecorder("s1")
	r.RecordUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeToolCall,
		ToolCallID:    "tc2",
		Title:         "Bash go test",
		Kind:          acp.ToolKindExecute,
		Status:        acp.ToolStatusFailed,
		RawOutput:     jsonRaw(`"exit 1"`),
	})
	snap := r.Snapshot(true)
	if !snap.ToolCalls[0].IsError {
		t.Fatalf("expected IsError true for failed status")
	}
}

func TestRecorderToolCallErrorPrefix(t *testing.T) {
	r := NewSessionRecorder("s1")
	r.RecordUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeToolCall,
		ToolCallID:    "tc3",
		Title:         "Read main.go",
		Kind:          acp.ToolKindRead,
		Status:        acp.ToolStatusCompleted,
		RawOutput:     jsonRaw(`"Error: file not found"`),
	})
	snap := r.Snapshot(true)
	if !snap.ToolCalls[0].IsError {
		t.Fatalf("expected IsError true for Error: prefix")
	}
}

func TestRecorderSnapshotOmitsRawWhenRequested(t *testing.T) {
	r := NewSessionRecorder("s1")
	r.RecordUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeToolCall,
		ToolCallID:    "tc1",
		Title:         "Read main.go",
		Kind:          acp.ToolKindRead,
		Status:        acp.ToolStatusCompleted,
		RawInput:      jsonRaw(`{"path":"main.go"}`),
		RawOutput:     jsonRaw(`"contents"`),
	})

	withoutRaw := r.Snapshot(false)
	if withoutRaw.ToolCalls[0].Args != "" || withoutRaw.ToolCalls[0].Result != "" {
		t.Fatalf("expected raw fields cleared, got args=%q result=%q",
			withoutRaw.ToolCalls[0].Args, withoutRaw.ToolCalls[0].Result)
	}
	withRaw := r.Snapshot(true)
	if withRaw.ToolCalls[0].Args == "" || withRaw.ToolCalls[0].Result == "" {
		t.Fatalf("expected raw fields populated")
	}
}

func TestRecorderStateIsLightweight(t *testing.T) {
	r := NewSessionRecorder("s1")
	r.RecordUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeToolCall,
		ToolCallID:    "tc1",
		Title:         "Read main.go",
		Kind:          acp.ToolKindRead,
		Status:        acp.ToolStatusCompleted,
		RawOutput:     jsonRaw(`"contents"`),
	})
	r.SetStopReason(string(acp.StopReasonEndTurn))

	state := r.State()
	if state.ToolCallCount != 1 {
		t.Fatalf("tool call count = %d, want 1", state.ToolCallCount)
	}
	if state.StopReason != string(acp.StopReasonEndTurn) {
		t.Fatalf("stop reason = %q", state.StopReason)
	}
	// State must not carry raw results.
	if state.ToolCalls[0].Result != "" {
		t.Fatalf("state should omit raw results, got %q", state.ToolCalls[0].Result)
	}
}

func TestRecorderSetError(t *testing.T) {
	r := NewSessionRecorder("s1")
	r.SetActive(true)
	r.SetError(errFoo)
	snap := r.Snapshot(false)
	if snap.Active {
		t.Fatalf("session should be inactive after error")
	}
	if snap.Error != "boom" {
		t.Fatalf("error = %q, want boom", snap.Error)
	}
}

func TestRecorderSummaryMentionsEditsAndTools(t *testing.T) {
	r := NewSessionRecorder("s1")
	r.RecordUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeToolCall,
		ToolCallID:    "tc1",
		Title:         "Edit internal/foo.go",
		Kind:          acp.ToolKindEdit,
		Status:        acp.ToolStatusCompleted,
		RawInput:      jsonRaw(`{"file_path":"internal/foo.go","old_string":"a","new_string":"b"}`),
		RawOutput:     jsonRaw(`"ok"`),
	})
	r.RecordUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeAgentMessageChunk,
		Content:       &acp.ContentBlock{Type: "text", Text: "Done editing."},
	})
	r.SetStopReason(string(acp.StopReasonEndTurn))

	snap := r.Snapshot(false)
	sum := snap.Summary
	if !contains(sum, "1 edit") {
		t.Fatalf("summary missing edit count: %q", sum)
	}
	if !contains(sum, "internal/foo.go") {
		t.Fatalf("summary missing edit path: %q", sum)
	}
	if !contains(sum, "Done editing.") {
		t.Fatalf("summary missing assistant excerpt: %q", sum)
	}
	if !contains(sum, "Stop reason: end_turn") {
		t.Fatalf("summary missing stop reason: %q", sum)
	}
}

// --- helpers ---

var errFoo = errFooErr("boom")

type errFooErr string

func (e errFooErr) Error() string { return string(e) }

func jsonRaw(s string) []byte { return []byte(s) }

func contains(haystack, needle string) bool {
	return indexOf(haystack, needle) >= 0
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}