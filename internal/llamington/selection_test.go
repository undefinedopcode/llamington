package llamington

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// selectionTestModel is a chat with a wrapped assistant reply, a user
// message and a tool block, rendered at 80 columns.
func selectionTestModel() Model {
	m := newStreamingTestModel()
	m.updateMarkdownRenderer()
	m.messages = append(m.messages,
		ChatMessage{Role: "user", Timestamp: time.Now(), Content: "please explain the wrapping"},
		ChatMessage{Role: "assistant", Timestamp: time.Now(), Content: "Here is a paragraph of ordinary prose that goes on for quite a while so that it definitely has to wrap at least once across the terminal.\n\n- A bullet item that is also long enough to wrap around the end of the line and continue onto a second line of text\n\n```go\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n```"},
		ChatMessage{Role: "tool", Timestamp: time.Now(), ToolCall: &ToolCallState{ID: "t1", Title: "Read", Status: "completed"}},
	)
	m.setChatContent(m.renderChat())
	m.viewport.GotoTop()
	return m
}

func mouse(m Model, x, y int, action tea.MouseAction, button tea.MouseButton) Model {
	mm, _ := m.Update(tea.MouseMsg{X: x, Y: y, Action: action, Button: button})
	return mm.(Model)
}

// drag presses at (x0,y0), moves to (x1,y1) and returns the model before
// release, so the selection can be inspected.
func drag(m Model, x0, y0, x1, y1 int) Model {
	m = mouse(m, x0, y0, tea.MouseActionPress, tea.MouseButtonLeft)
	m = mouse(m, x1, y1, tea.MouseActionMotion, tea.MouseButtonLeft)
	return m
}

// contentLine finds the first content line whose plain text contains s.
func contentLine(t *testing.T, m Model, s string) int {
	t.Helper()
	for i, l := range strings.Split(m.chatContent, "\n") {
		if strings.Contains(ansi.Strip(l), s) {
			return i
		}
	}
	t.Fatalf("no content line contains %q", s)
	return -1
}

// TestDragSelectsWrappedParagraphAsOneLine checks a drag across a wrapped
// paragraph copies it rejoined, without the message gutter.
func TestDragSelectsWrappedParagraphAsOneLine(t *testing.T) {
	m := selectionTestModel()
	y0 := contentLine(t, m, "Here is a paragraph")
	y1 := contentLine(t, m, "across the terminal.")
	if y1 == y0 {
		t.Fatal("test setup: the paragraph did not wrap")
	}

	m = drag(m, 0, y0, 79, y1)
	if !m.sel.active {
		t.Fatal("drag did not activate a selection")
	}
	got := m.selectionText()
	want := "Here is a paragraph of ordinary prose that goes on for quite a while so that it definitely has to wrap at least once across the terminal."
	if got != want {
		t.Errorf("selection text =\n%q\nwant\n%q", got, want)
	}
}

// TestDragPartialRowsRespectColumns checks the first and last rows of a
// selection are cut at the pointer's columns, in content cells.
func TestDragPartialRowsRespectColumns(t *testing.T) {
	m := selectionTestModel()
	y := contentLine(t, m, "Here is a paragraph")
	// "⬢ Here is a paragraph": the text starts at cell 2.
	m = drag(m, 2+8, y, 2+8+len("a paragraph")-1, y)
	if got := m.selectionText(); got != "a paragraph" {
		t.Errorf("selection text = %q, want %q", got, "a paragraph")
	}
}

// TestDragOverBulletKeepsMarkerDropsHang checks a wrapped list item copies as
// one line with its bullet but without the continuation indent.
func TestDragOverBulletKeepsMarkerDropsHang(t *testing.T) {
	m := selectionTestModel()
	y0 := contentLine(t, m, "• A bullet item")
	y1 := contentLine(t, m, "second line of text")
	m = drag(m, 0, y0, 79, y1)
	got := m.selectionText()
	want := "• A bullet item that is also long enough to wrap around the end of the line and continue onto a second line of text"
	if got != want {
		t.Errorf("selection text =\n%q\nwant\n%q", got, want)
	}
}

// TestDragOverCodeDropsIndentKeepsTabsExpanded checks code rows copy without
// the block's frame indent and with the tab shown as the viewport shows it.
func TestDragOverCodeDropsIndentKeepsTabsExpanded(t *testing.T) {
	m := selectionTestModel()
	y0 := contentLine(t, m, "func main() {")
	y1 := contentLine(t, m, "}")
	if y1 <= y0 {
		y1 = y0 + 2
	}
	m = drag(m, 0, y0, 79, y1)
	got := m.selectionText()
	want := "func main() {\n    fmt.Println(\"hi\")\n}"
	if got != want {
		t.Errorf("selection text =\n%q\nwant\n%q", got, want)
	}
}

// TestDragOverUserMessageStripsBorder checks a non-markdown block copies its
// visible text without the left border.
func TestDragOverUserMessageStripsBorder(t *testing.T) {
	m := selectionTestModel()
	y := contentLine(t, m, "please explain")
	m = drag(m, 0, y, 79, y)
	if got := m.selectionText(); got != "please explain the wrapping" {
		t.Errorf("selection text = %q", got)
	}
}

// TestReleaseAfterDragCopiesInsteadOfClicking checks a release that ends a
// drag over a tool header copies the selection and does not toggle the tool.
func TestReleaseAfterDragCopiesInsteadOfClicking(t *testing.T) {
	m := selectionTestModel()
	tc := m.messages[len(m.messages)-1].ToolCall
	y := contentLine(t, m, "Here is a paragraph")

	m = drag(m, 0, y, 10, tc.RenderY)
	mm, cmd := m.Update(tea.MouseMsg{X: 10, Y: tc.RenderY, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	m = mm.(Model)

	if cmd == nil {
		t.Error("release after a drag returned no copy command")
	}
	if tc.Expanded {
		t.Error("release after a drag toggled the tool block under the pointer")
	}
	if m.sel.dragging {
		t.Error("release left the selection in the dragging state")
	}
	if !m.sel.active {
		t.Fatal("release dropped the highlight; it should stay until the next press")
	}

	// Clicking while the highlight shows dismisses it and does nothing else:
	// no message copy, no tool toggle, even with the pointer on the tool.
	m = mouse(m, 2, tc.RenderY, tea.MouseActionPress, tea.MouseButtonLeft)
	mm, cmd = m.Update(tea.MouseMsg{X: 2, Y: tc.RenderY, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	m = mm.(Model)
	if m.sel.active {
		t.Error("click did not dismiss the highlight")
	}
	if cmd != nil {
		t.Error("the dismissing click returned a command; it should copy nothing")
	}
	if tc.Expanded {
		t.Error("the dismissing click toggled the tool under the pointer")
	}

	// The next click, with nothing selected, is an ordinary click again.
	m = mouse(m, 2, tc.RenderY, tea.MouseActionPress, tea.MouseButtonLeft)
	m = mouse(m, 2, tc.RenderY, tea.MouseActionRelease, tea.MouseButtonLeft)
	if !tc.Expanded {
		t.Error("click after the dismissal did not toggle the tool")
	}
}

// TestPressReleaseWithoutMotionIsAClick checks the old click behaviour
// survives a press event arriving before the release.
func TestPressReleaseWithoutMotionIsAClick(t *testing.T) {
	m := selectionTestModel()
	tc := m.messages[len(m.messages)-1].ToolCall

	m = mouse(m, 2, tc.RenderY, tea.MouseActionPress, tea.MouseButtonLeft)
	m = mouse(m, 2, tc.RenderY, tea.MouseActionRelease, tea.MouseButtonLeft)

	if !m.messages[len(m.messages)-1].ToolCall.Expanded {
		t.Error("press and release on a tool header did not toggle it")
	}
	if m.sel.active {
		t.Error("a click left an active selection behind")
	}
}

// TestSelectionOverlayInvertsCells checks the highlight is drawn with reverse
// video on the selected rows only.
func TestSelectionOverlayInvertsCells(t *testing.T) {
	m := selectionTestModel()
	y := contentLine(t, m, "Here is a paragraph")
	m = drag(m, 2, y, 12, y)

	rows := strings.Split(m.overlaySelection(m.viewport.View()), "\n")
	if !strings.Contains(rows[y], "\x1b[7m") {
		t.Errorf("selected row has no reverse-video escape: %q", rows[y])
	}
	for i, r := range rows {
		if i != y && strings.Contains(r, "\x1b[7m") {
			t.Errorf("row %d outside the selection is inverted", i)
		}
	}
	if ansi.Strip(rows[y]) != ansi.Strip(strings.Split(m.viewport.View(), "\n")[y]) {
		t.Error("overlay changed the row's visible text")
	}
}

// TestKeyPressClearsSelection checks typing drops a lingering highlight.
func TestKeyPressClearsSelection(t *testing.T) {
	m := selectionTestModel()
	y := contentLine(t, m, "Here is a paragraph")
	m = drag(m, 2, y, 12, y)
	m = mouse(m, 12, y, tea.MouseActionRelease, tea.MouseButtonLeft)
	if !m.sel.active {
		t.Fatal("test setup: no active selection")
	}
	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	m = mm.(Model)
	if m.sel.active {
		t.Error("key press did not clear the selection")
	}
}

// TestChatContentFitsViewport checks nothing renderChat emits is wider than
// the chat, so the viewport's own wrap never fires and the hit-boxes hold.
func TestChatContentFitsViewport(t *testing.T) {
	m := selectionTestModel()
	for i, l := range strings.Split(m.chatContent, "\n") {
		if w := ansi.StringWidth(l); w > m.chatWidth() {
			t.Errorf("content line %d is %d cells wide, chat is %d: %q", i, w, m.chatWidth(), ansi.Strip(l))
		}
	}
	got := strings.Count(m.viewport.View(), "\n") + 1
	if got != m.viewport.Height {
		t.Errorf("viewport drew %d rows for a height of %d: a line was re-wrapped", got, m.viewport.Height)
	}
}
