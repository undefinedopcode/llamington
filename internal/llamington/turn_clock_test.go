package llamington

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/charmbracelet/x/ansi"
)

func TestFormatElapsed(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{900 * time.Millisecond, "0s"},
		{12 * time.Second, "12s"},
		{59 * time.Second, "59s"},
		{60 * time.Second, "1m00s"},
		{64 * time.Second, "1m04s"},
		{3725 * time.Second, "62m05s"},
	}
	for _, tt := range cases {
		if got := formatElapsed(tt.d); got != tt.want {
			t.Errorf("formatElapsed(%s) = %q, want %q", tt.d, got, tt.want)
		}
	}
}

// TestTurnClockStartsAndStops checks syncTurnClock derives the clock from
// pendingPrompt, which is what lets every turn-starting and turn-ending path
// share it without each having to wind or stop it.
func TestTurnClockStartsAndStops(t *testing.T) {
	m := newStreamingTestModel()
	if !m.turnStart.IsZero() {
		t.Fatal("test setup: clock should start unwound")
	}

	m.pendingPrompt = true
	m.syncTurnClock()
	started := m.turnStart
	if started.IsZero() {
		t.Fatal("clock did not start when a turn began")
	}

	// A second sync mid-turn must not restart it, or the elapsed time would
	// reset to zero on every message the model processes.
	m.syncTurnClock()
	if !m.turnStart.Equal(started) {
		t.Error("clock restarted mid-turn")
	}

	m.pendingPrompt = false
	m.syncTurnClock()
	if !m.turnStart.IsZero() {
		t.Error("clock kept running after the turn ended")
	}
}

func TestTurnProgressShowsElapsed(t *testing.T) {
	m := newStreamingTestModel()
	m.pendingPrompt = true
	m.turnStart = time.Now().Add(-12 * time.Second)

	if got := m.turnProgress(); !strings.HasPrefix(got, "12s") {
		t.Errorf("turnProgress() = %q, want it to open with the elapsed time", got)
	}

	// No turn running: nothing to report.
	m.turnStart = time.Time{}
	if got := m.turnProgress(); got != "" {
		t.Errorf("turnProgress() = %q with no turn running, want empty", got)
	}
}

// TestTurnProgressRateNeedsASample checks the rate is withheld until there is
// enough elapsed time for it to mean anything.
func TestTurnProgressRateNeedsASample(t *testing.T) {
	m := newStreamingTestModel()
	m.pendingPrompt = true
	m.streamBuffer.WriteString(strings.Repeat("x", 400))

	m.turnStart = time.Now().Add(-500 * time.Millisecond)
	if got := m.turnProgress(); strings.Contains(got, "tok/s") {
		t.Errorf("turnProgress() = %q, want no rate under the sampling threshold", got)
	}

	m.turnStart = time.Now().Add(-10 * time.Second)
	if got := m.turnProgress(); !strings.Contains(got, "tok/s") {
		t.Errorf("turnProgress() = %q, want a rate once a sample exists", got)
	}
}

// TestStatusRowWithTurnProgressFitsWidth guards the row budget with the new
// segment present — the left side is measured into the fill calculation, so a
// longer label must not push the row past the terminal edge.
func TestStatusRowWithTurnProgressFitsWidth(t *testing.T) {
	withTrueColor(t)
	for _, width := range []int{40, 80, 120} {
		m := newStreamingTestModel()
		m.width = width
		m.pendingPrompt = true
		m.turnStart = time.Now().Add(-3725 * time.Second)
		m.streamBuffer.WriteString(strings.Repeat("x", 100000))
		m.toolCalls["a"] = &ToolCallState{Title: "Bash", Status: "in_progress"}
		m.toolCalls["b"] = &ToolCallState{Title: "Read", Status: "pending"}

		if got := ansi.StringWidth(m.renderStatus()); got > width {
			t.Errorf("width %d: status row is %d cells wide", width, got)
		}
	}
}

// TestTurnClockRunsThroughUpdate checks the clock is wound by the real Update
// path, not only by a direct syncTurnClock call.
func TestTurnClockRunsThroughUpdate(t *testing.T) {
	m := newStreamingTestModel()
	m.pendingPrompt = true

	mm, _ := m.Update(spinnerTickForTest())
	m = mm.(Model)

	if m.turnStart.IsZero() {
		t.Error("Update did not start the turn clock for an in-flight turn")
	}
}

// spinnerTickForTest returns a message that Update will process without
// needing a client or a live connection.
func spinnerTickForTest() tea.Msg {
	return CopyFlashClearMsg{}
}
