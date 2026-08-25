package llamington

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

func TestFormatToolDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, ""},                      // no timing (restored from a transcript)
		{3 * time.Millisecond, ""},   // too fast to be worth saying
		{499 * time.Millisecond, ""}, // just under the floor
		{500 * time.Millisecond, "0.5s"},
		{1200 * time.Millisecond, "1.2s"},
		{59 * time.Second, "59.0s"},
		{90 * time.Second, "1m30s"},
	}
	for _, tt := range cases {
		if got := formatToolDuration(tt.d); got != tt.want {
			t.Errorf("formatToolDuration(%s) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

// TestToolDurationCarriesAcrossUpdates is the guard for the rebuilt-struct
// trap: every tool update constructs a fresh ToolCallState, so a start time
// set at construction would reset on each one and the duration would only ever
// measure the final transition.
func TestToolDurationCarriesAcrossUpdates(t *testing.T) {
	m := newStreamingTestModel()
	m.pendingPrompt = true

	m.handleSessionUpdate(toolUpdate("t1", "Bash", acp.ToolStatusPending))
	first := m.toolCalls["t1"]
	if first == nil || first.StartedAt.IsZero() {
		t.Fatal("pending tool did not start its clock")
	}
	started := first.StartedAt

	m.handleSessionUpdate(toolUpdate("t1", "Bash", acp.ToolStatusInProgress))
	if got := m.toolCalls["t1"].StartedAt; !got.Equal(started) {
		t.Errorf("StartedAt moved on the in-progress update (%v -> %v)", started, got)
	}

	m.handleSessionUpdate(toolUpdate("t1", "Bash", acp.ToolStatusCompleted))
	tc := m.toolCalls["t1"]
	if tc.Duration <= 0 {
		t.Error("completed tool has no recorded duration")
	}
	if !tc.StartedAt.Equal(started) {
		t.Error("StartedAt moved on the completing update")
	}
}

// TestToolDurationFreezes checks the badge stops counting once the tool ends,
// rather than growing for the rest of the session.
func TestToolDurationFreezes(t *testing.T) {
	m := newStreamingTestModel()
	m.pendingPrompt = true
	m.handleSessionUpdate(toolUpdate("t1", "Bash", acp.ToolStatusPending))
	m.handleSessionUpdate(toolUpdate("t1", "Bash", acp.ToolStatusCompleted))

	d := m.toolCalls["t1"].Duration
	time.Sleep(20 * time.Millisecond)
	if m.toolCalls["t1"].Duration != d {
		t.Error("a finished tool's duration is still advancing")
	}
}

// TestSlowToolShowsBadge checks the badge reaches the rendered header.
func TestSlowToolShowsBadge(t *testing.T) {
	m := newStreamingTestModel()
	m.width = 120

	slow := &ToolCallState{ID: "t1", Title: "Bash", Status: "completed", Duration: 4200 * time.Millisecond}
	header := ansi.Strip(strings.Split(m.renderToolCall(slow), "\n")[0])
	if !strings.Contains(header, "4.2s") {
		t.Errorf("slow tool header %q carries no duration badge", header)
	}

	fast := &ToolCallState{ID: "t2", Title: "Read", Status: "completed", Duration: 8 * time.Millisecond}
	header = ansi.Strip(strings.Split(m.renderToolCall(fast), "\n")[0])
	if strings.Contains(header, "0.0s") || strings.Contains(header, "ms") {
		t.Errorf("fast tool header %q carries a badge it should have suppressed", header)
	}
}

// TestToolHeaderWithBadgeFitsWidth extends the header width budget to the new
// segment: a miscount here pushes the row past the chat column.
func TestToolHeaderWithBadgeFitsWidth(t *testing.T) {
	withTrueColor(t)
	for _, width := range []int{20, 30, 40, 80, 120} {
		m := newStreamingTestModel()
		m.width = width

		tc := &ToolCallState{
			ID: "t1", Title: "Bash", Status: "completed",
			RawInput: `{"command":"go test ./... -run TestSomethingWithAVeryLongName"}`,
			Duration: 3725 * time.Second,
		}
		header := strings.Split(m.renderToolCall(tc), "\n")[0]
		if got := ansi.StringWidth(header); got > m.chatWidth() {
			t.Errorf("width %d: header with badge is %d cells, chat column is %d",
				width, got, m.chatWidth())
		}
	}
}
