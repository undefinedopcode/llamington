package llamington

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// TestFrameHeightMatchesView pins frameHeight() to the frame View() actually
// composes. The dialog mouse hit-test centres a box against frameHeight()
// while overlayDialog centres it against the real composed frame; if the two
// disagree by even one row, every click lands on the wrong option.
func TestFrameHeightMatchesView(t *testing.T) {
	for _, height := range []int{12, 24, 40, 60} {
		m := newStreamingTestModel()
		m.height = height
		m.viewport.Height = height - chatViewportHeightOff

		// View() ends with paintFrame, which pads out to the terminal height.
		// Rebuild the pre-paint composition the same way View() does.
		frame := m.viewport.View() + "\n" + m.renderStatus() + "\n" + m.textarea.View()
		want := len(strings.Split(frame, "\n"))

		if got := m.frameHeight(); got != want {
			t.Errorf("height %d: frameHeight() = %d, composed frame has %d rows", height, got, want)
		}
	}
}

func TestDialogOriginForCentres(t *testing.T) {
	x, y := dialogOriginFor(80, 20, 18, 40, 10, anchorCenter)
	if x != 20 || y != 5 {
		t.Errorf("origin = (%d,%d), want (20,5)", x, y)
	}
	// Oversized dialogs clamp to the top-left rather than going negative.
	x, y = dialogOriginFor(40, 10, 8, 80, 20, anchorCenter)
	if x != 0 || y != 0 {
		t.Errorf("oversized dialog origin = (%d,%d), want (0,0)", x, y)
	}
}

// TestDialogOriginBottomLeft checks the find bar's anchor pins to the bottom
// of the CHAT area, not the frame — the frame's last rows are the status line
// and the input box, and anchoring there would paint over them.
func TestDialogOriginBottomLeft(t *testing.T) {
	const frameH, chatRows, dialogH = 22, 18, 6
	x, y := dialogOriginFor(80, frameH, chatRows, 40, dialogH, anchorBottomLeft)
	if y != chatRows-dialogH {
		t.Errorf("y = %d, want %d (bottom of the chat area)", y, chatRows-dialogH)
	}
	if y+dialogH > chatRows {
		t.Errorf("dialog bottom at %d runs past the chat area at %d", y+dialogH, chatRows)
	}
	if x != 2 {
		t.Errorf("x = %d, want a small left margin", x)
	}

	// A dialog taller than the chat area clamps to the top rather than going
	// negative.
	if _, y := dialogOriginFor(80, frameH, 4, 40, 20, anchorBottomLeft); y != 0 {
		t.Errorf("oversized bottom-anchored dialog y = %d, want 0", y)
	}
}

// permissionTestModel returns a model showing a permission prompt with three
// options and a short preview.
func permissionTestModel() Model {
	m := newStreamingTestModel()
	m.height = 40
	m.permDialog = &PermissionDialog{
		ToolCall: acp.ToolCallInfo{Name: "bash"},
		Options: []acp.PermissionOption{
			{ID: "allow_once", Label: "Allow once"},
			{ID: "allow_always", Label: "Allow always"},
			{ID: "reject_once", Label: "Deny"},
		},
		ContentLines: []string{"Command:", "  ls -la"},
		MaxVisible:   10,
	}
	return m
}

// TestPermissionDialogClickSelectsOption walks every option row on screen and
// checks the click resolves to that option — the geometry the whole feature
// rests on.
func TestPermissionDialogClickSelectsOption(t *testing.T) {
	m := permissionTestModel()
	d := m.permDialog

	_, boxY := m.dialogOrigin(d, d.Render(m))
	c := d.listCursor()
	firstRow := boxY + dialogContentTop + c.HeaderRows

	for i := range d.Options {
		if got := m.listRowAt(d, firstRow+i); got != i {
			t.Errorf("row %d resolved to option %d, want %d", firstRow+i, got, i)
		}
	}
	// The row above the first option and below the last are not list rows.
	if got := m.listRowAt(d, firstRow-1); got != -1 {
		t.Errorf("row above the options resolved to %d, want -1", got)
	}
	if got := m.listRowAt(d, firstRow+len(d.Options)); got != -1 {
		t.Errorf("row below the options resolved to %d, want -1", got)
	}
}

// TestPermissionDialogHoverMovesCursor checks that pointer motion over an
// option highlights it, the behaviour that makes the dialog feel like a menu.
func TestPermissionDialogHoverMovesCursor(t *testing.T) {
	m := permissionTestModel()
	d := m.permDialog

	_, boxY := m.dialogOrigin(d, d.Render(m))
	firstRow := boxY + dialogContentTop + d.listCursor().HeaderRows

	mm, _ := m.Update(tea.MouseMsg{
		X: m.width / 2, Y: firstRow + 2,
		Action: tea.MouseActionMotion,
	})
	m = mm.(Model)

	if m.permDialog == nil {
		t.Fatal("hover closed the dialog")
	}
	if m.permDialog.Selected != 2 {
		t.Errorf("Selected = %d after hovering the third option, want 2", m.permDialog.Selected)
	}
}

// TestDialogSwallowsMouseEvents is the regression guard for the fall-through
// bug: Update's mouse case had no dialog check, so a click on an open dialog
// also reached the transcript hit-test underneath and copied a chat message
// (or toggled a tool block).
func TestDialogSwallowsMouseEvents(t *testing.T) {
	m := permissionTestModel()
	m.messages = append(m.messages, ChatMessage{
		Role:      "tool",
		Timestamp: time.Now(),
		ToolCall:  &ToolCallState{ID: "t1", Title: "Read", Status: "completed"},
	})
	m.viewport.SetContent(m.renderChat())
	tc := m.messages[len(m.messages)-1].ToolCall

	// Click directly on the tool block's row, with the dialog open.
	m = clickAt(m, 2, tc.RenderY)

	if m.messages[len(m.messages)-1].ToolCall.Expanded {
		t.Error("a click with a dialog open fell through and toggled a chat tool block")
	}
}

// TestCommandPickerClickRuns checks the click path reaches activate() — the
// same code Enter runs — rather than a parallel implementation.
func TestCommandPickerClickRuns(t *testing.T) {
	m := newStreamingTestModel()
	m.height = 40
	m.showCommandDialog()
	m.cmdDialog.Commands = []acp.SlashCommand{
		{Name: "alpha", Description: "first"},
		{Name: "beta", Description: "second", Args: "<arg>"},
	}
	m.cmdDialog.Filtered = m.cmdDialog.Commands
	d := m.cmdDialog

	_, boxY := m.dialogOrigin(d, d.Render(m))
	firstRow := boxY + dialogContentTop + d.listCursor().HeaderRows

	// Click "beta", which takes a required argument: activate() inserts it
	// into the input for completion rather than sending it.
	mm, _ := m.Update(tea.MouseMsg{
		X: m.width / 2, Y: firstRow + 1,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionRelease,
	})
	m = mm.(Model)

	if m.cmdDialog != nil {
		t.Fatal("clicking a command did not close the picker")
	}
	if got := m.textarea.Value(); got != "/beta " {
		t.Errorf("textarea = %q after clicking /beta, want %q", got, "/beta ")
	}
}
