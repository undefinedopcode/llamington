package llamington

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/x/ansi"
)

// TestRunningToolBulletSpins checks an in-flight tool draws the spinner frame
// instead of the static bullet, so the transcript shows which block is the one
// currently doing something.
func TestRunningToolBulletSpins(t *testing.T) {
	m := newStreamingTestModel()
	glyph := m.spinnerGlyph()
	if glyph == "" {
		t.Fatal("test setup: spinner produced no glyph")
	}

	for _, status := range []string{"pending", "in_progress"} {
		tc := &ToolCallState{ID: "t1", Title: "Bash", Status: status}
		header := ansi.Strip(strings.Split(m.renderToolCall(tc), "\n")[0])
		if !strings.Contains(header, glyph) {
			t.Errorf("%s tool header %q does not carry the spinner glyph %q", status, header, glyph)
		}
	}
}

// TestFinishedToolBulletIsStatic checks the animation is confined to work in
// flight — a completed block must not appear to still be running.
func TestFinishedToolBulletIsStatic(t *testing.T) {
	m := newStreamingTestModel()
	glyph := m.spinnerGlyph()

	for _, status := range []string{"completed", "failed"} {
		tc := &ToolCallState{ID: "t1", Title: "Bash", Status: status}
		header := ansi.Strip(strings.Split(m.renderToolCall(tc), "\n")[0])
		if !strings.Contains(header, "•") {
			t.Errorf("%s tool header %q lost its static bullet", status, header)
		}
		if glyph != "" && strings.Contains(header, glyph) {
			t.Errorf("%s tool header %q is still spinning", status, header)
		}
	}
}

// TestSpinnerGlyphIsOneCell guards the header width budget: the bullet is
// counted as a single column, so a frame wider than one cell would push the
// row past the chat column.
func TestSpinnerGlyphIsOneCell(t *testing.T) {
	m := newStreamingTestModel()
	for i := 0; i < len(m.spinner.Spinner.Frames); i++ {
		if got := ansi.StringWidth(m.spinnerGlyph()); got != 1 {
			t.Fatalf("spinner glyph %q is %d cells wide, want 1", m.spinnerGlyph(), got)
		}
		mm, _ := m.Update(m.spinner.Tick())
		m = mm.(Model)
	}
}

// TestSpinnerTickRerendersOnlyWhenToolsRun is the cost guard: without it an
// idle session would rebuild the whole transcript four times a second.
func TestSpinnerTickRerendersOnlyWhenToolsRun(t *testing.T) {
	m := newStreamingTestModel()
	if m.hasRunningTools() {
		t.Fatal("test setup: no tools should be running")
	}

	m.toolCalls["a"] = &ToolCallState{ID: "a", Title: "Bash", Status: "completed"}
	if m.hasRunningTools() {
		t.Error("a completed tool counted as running")
	}

	m.toolCalls["b"] = &ToolCallState{ID: "b", Title: "Read", Status: "in_progress"}
	if !m.hasRunningTools() {
		t.Error("an in-progress tool did not count as running")
	}
}

// TestSpinnerTickAdvancesChatRender checks the tick actually reaches the chat
// while a tool is running — the animation is invisible otherwise.
func TestSpinnerTickAdvancesChatRender(t *testing.T) {
	m := newStreamingTestModel()
	m.toolCalls["b"] = &ToolCallState{ID: "b", Title: "Read", Status: "in_progress"}
	m.messages = append(m.messages, ChatMessage{Role: "tool", ToolCall: m.toolCalls["b"]})
	m.viewport.SetContent(m.renderChat())

	before := m.viewport.View()
	for i := 0; i < len(m.spinner.Spinner.Frames); i++ {
		mm, _ := m.Update(spinner.TickMsg{ID: m.spinner.ID()})
		m = mm.(Model)
		if m.viewport.View() != before {
			return // the frame advanced and reached the viewport
		}
	}
	t.Error("spinner ticks never changed the rendered chat while a tool was running")
}
