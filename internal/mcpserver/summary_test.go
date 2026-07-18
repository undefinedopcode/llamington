package mcpserver

import (
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

func TestSummaryNoToolCalls(t *testing.T) {
	s := SessionSnapshot{AssistantText: "hi"}
	got := buildSessionSummary(s)
	if !strings.Contains(got, "No tool calls.") {
		t.Fatalf("summary = %q", got)
	}
}

func TestSummaryToolCountsByKind(t *testing.T) {
	s := SessionSnapshot{
		ToolCalls: []ToolCallRecord{
			{Kind: "edit"},
			{Kind: "edit"},
			{Kind: "search"},
			{Kind: "execute"},
		},
	}
	got := buildSessionSummary(s)
	if !strings.Contains(got, "Ran 4 tools") {
		t.Fatalf("summary = %q", got)
	}
	if !strings.Contains(got, "2 edits") {
		t.Fatalf("summary missing 2 edits: %q", got)
	}
	if !strings.Contains(got, "1 search") {
		t.Fatalf("summary missing 1 search: %q", got)
	}
	if !strings.Contains(got, "1 execute") {
		t.Fatalf("summary missing 1 execute: %q", got)
	}
}

func TestSummaryFileEdits(t *testing.T) {
	s := SessionSnapshot{
		ToolCalls: []ToolCallRecord{{Kind: "edit"}},
		FileEdits: []FileEdit{
			{Path: "a.go", Op: "edit"},
			{Path: "b.go", Op: "create"},
		},
	}
	got := buildSessionSummary(s)
	if !strings.Contains(got, "a.go (edit)") {
		t.Fatalf("summary = %q", got)
	}
	if !strings.Contains(got, "b.go (create)") {
		t.Fatalf("summary = %q", got)
	}
}

func TestSummaryMoveEditFormat(t *testing.T) {
	s := SessionSnapshot{
		ToolCalls: []ToolCallRecord{{Kind: "edit"}},
		FileEdits: []FileEdit{{Path: "a.go", DestPath: "b.go", Op: "move"}},
	}
	got := buildSessionSummary(s)
	if !strings.Contains(got, "a.go (move → b.go)") {
		t.Fatalf("summary = %q", got)
	}
}

func TestSummaryAssistantExcerptTruncated(t *testing.T) {
	long := strings.Repeat("x", 300)
	s := SessionSnapshot{AssistantText: long}
	got := buildSessionSummary(s)
	if !strings.HasSuffix(got, "…") {
		// The ellipsis is the last rune of the Assistant line; the summary also
		// has no trailing newline. Check it appears at all.
		if !strings.Contains(got, "…") {
			t.Fatalf("summary should truncate with ellipsis: %q", got)
		}
	}
}

func TestSummaryStopReasonAndError(t *testing.T) {
	s := SessionSnapshot{
		StopReason: string(acp.StopReasonMaxTurnRequests),
		Error:      "connection lost",
	}
	got := buildSessionSummary(s)
	if !strings.Contains(got, "Stop reason: max_turn_requests") {
		t.Fatalf("summary = %q", got)
	}
	if !strings.Contains(got, "Error: connection lost") {
		t.Fatalf("summary = %q", got)
	}
}

func TestSummaryCollapsesNewlines(t *testing.T) {
	s := SessionSnapshot{AssistantText: "line one\nline two"}
	got := buildSessionSummary(s)
	// The assistant excerpt should not contain a raw newline.
	if strings.Contains(got, "line one\nline two") {
		t.Fatalf("summary should collapse newlines: %q", got)
	}
}