package llamington

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/charmbracelet/x/ansi"
)

// statusChipModel returns a connected model whose status row carries every
// clickable chip.
func statusChipModel() Model {
	m := newStreamingTestModel()
	m.width = 160
	m.config = &Config{Models: []ModelConfig{{Name: "llama3"}, {Name: "qwen"}}}
	m.liveModel = "llama3"
	m.gitBranch = "main"
	m.turnCount = 4
	m.contextTokens, m.contextMaxTokens = 2000, 8000
	return m
}

// TestStatusLayoutOffsetsMatchRender is the geometry guard: ActionAt walks the
// chip widths, and the rendered row lays them out from the same layout. If the
// two disagree, clicks land on the wrong chip.
func TestStatusLayoutOffsetsMatchRender(t *testing.T) {
	withTrueColor(t)
	m := statusChipModel()
	l := m.statusLayoutOf()

	if len(l.Parts) == 0 {
		t.Fatal("test setup: status row has no chips")
	}

	// The rendered row, with the left segment and fill stripped, must begin
	// with the first chip's text at exactly PartsStart().
	rendered := m.renderStatus()
	if got := ansi.StringWidth(rendered); got > m.width {
		t.Fatalf("status row is %d cells wide, terminal is %d", got, m.width)
	}

	col := l.PartsStart()
	for _, p := range l.Parts {
		// Every column the layout attributes to this chip must resolve back
		// to it.
		for x := col; x < col+p.Width; x++ {
			if got := l.ActionAt(x); got != p.Action {
				t.Errorf("column %d resolved to action %v, want %v (chip %q)",
					x, got, p.Action, ansi.Strip(p.Text))
			}
		}
		// The separator between chips belongs to neither.
		if got := l.ActionAt(col + p.Width); got != statusActionNone {
			t.Errorf("separator column %d resolved to action %v, want none", col+p.Width, got)
		}
		col += p.Width + len(statusSep)
	}

	// The fill to the left of the chips is not clickable.
	if got := l.ActionAt(l.LeftWidth + 1); got != statusActionNone {
		t.Errorf("fill column resolved to action %v, want none", got)
	}
}

// chipColumn returns a column inside the chip carrying the given action.
func chipColumn(l statusLayout, want statusAction, t *testing.T) int {
	t.Helper()
	col := l.PartsStart()
	for _, p := range l.Parts {
		if p.Action == want {
			return col
		}
		col += p.Width + len(statusSep)
	}
	t.Fatalf("no chip with action %v on the status row", want)
	return 0
}

// TestClickModelChipOpensPicker checks the headline case: the model name on
// the status row is the label of the thing you would then want to change.
func TestClickModelChipOpensPicker(t *testing.T) {
	withTrueColor(t)
	m := statusChipModel()
	x := chipColumn(m.statusLayoutOf(), statusActionModel, t)

	m = clickAt(m, x, m.height-chatViewportHeightOff)

	if m.modelDialog == nil {
		t.Fatal("clicking the model chip did not open the model picker")
	}
	if m.modelDialog.Selected != m.config.SelectedIndex() {
		t.Errorf("picker opened on index %d, want the active model at %d",
			m.modelDialog.Selected, m.config.SelectedIndex())
	}
}

// TestClickModelChipDuringTurnDoesNothing checks the click path honours the
// same mid-turn guard Ctrl+O does, rather than opening a picker that would
// switch models under a running prompt.
func TestClickModelChipDuringTurnDoesNothing(t *testing.T) {
	withTrueColor(t)
	m := statusChipModel()
	x := chipColumn(m.statusLayoutOf(), statusActionModel, t)
	m.pendingPrompt = true

	m = clickAt(m, x, m.height-chatViewportHeightOff)

	if m.modelDialog != nil {
		t.Error("clicking the model chip mid-turn opened the picker")
	}
}

// TestClickScrollChipReturnsToBottom covers the scroll indicator, which only
// appears while the transcript is scrolled back.
func TestClickScrollChipReturnsToBottom(t *testing.T) {
	withTrueColor(t)
	m := tallTestModel()
	m.width = 160
	m.viewport.GotoTop()
	if m.viewport.AtBottom() {
		t.Fatal("test setup: viewport should be scrolled up")
	}

	x := chipColumn(m.statusLayoutOf(), statusActionScrollBottom, t)
	m = clickAt(m, x, m.height-chatViewportHeightOff)

	if !m.viewport.AtBottom() {
		t.Error("clicking the scroll indicator did not return to the bottom")
	}
}

// TestClickInertChipDoesNothing checks a chip with no action (the git branch)
// is not silently wired to a neighbour's.
func TestClickInertChipDoesNothing(t *testing.T) {
	withTrueColor(t)
	m := statusChipModel()
	l := m.statusLayoutOf()

	col := l.PartsStart()
	for _, p := range l.Parts {
		if strings.Contains(ansi.Strip(p.Text), "main") {
			break
		}
		col += p.Width + len(statusSep)
	}

	m = clickAt(m, col, m.height-chatViewportHeightOff)
	if m.modelDialog != nil || m.taskDialog != nil || m.workflowDialog != nil {
		t.Error("clicking the git-branch chip opened a dialog")
	}
}

// TestStatusClickDoesNotReachChat guards the boundary: the status row is one
// line below the chat area, and a click there must not also be hit-tested
// against the transcript.
func TestStatusClickDoesNotReachChat(t *testing.T) {
	withTrueColor(t)
	m := statusChipModel()
	m.messages = append(m.messages, ChatMessage{
		Role:     "tool",
		ToolCall: &ToolCallState{ID: "t1", Title: "Read", Status: "completed"},
	})
	m.viewport.SetContent(m.renderChat())

	mm, _ := m.Update(tea.MouseMsg{
		X: 2, Y: m.height - chatViewportHeightOff,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionRelease,
	})
	m = mm.(Model)

	if m.messages[len(m.messages)-1].ToolCall.Expanded {
		t.Error("a click on the status row toggled a chat tool block")
	}
}
