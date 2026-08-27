package llamington

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Mouse input for the modal dialogs.
//
// The Dialog interface takes a tea.KeyMsg, so mouse events could not reach a
// dialog at all: you could not click "Allow" on a permission prompt or pick a
// command out of the palette. Worse, Update's tea.MouseMsg case had no dialog
// guard, so a click landing on a dialog fell straight through to the chat
// hit-test and copied whatever message sat underneath it.
//
// selectList is the opt-in. A dialog whose body is a scrolling list of
// selectable rows implements three small methods and gets hover-to-highlight,
// click-to-activate and wheel-scrolling for free, with the row geometry
// derived from the same windowFor/dialogListCapacity math its Render uses —
// so the hit-test cannot drift from what is on screen.

// listCursor describes a list dialog's list state. Render and the mouse
// hit-test both work from this, which is what keeps the row a click resolves
// to identical to the row the user sees under the pointer.
type listCursor struct {
	Total      int // entries in the list
	Selected   int // current cursor index
	HeaderRows int // body rows drawn above the first list row
	BodyRows   int // all non-list body rows, for dialogListCapacity
	// Capacity overrides the window height instead of deriving it from
	// BodyRows. The permission dialog needs this: its option list is short
	// and must always be shown whole, but it sits under a scrollable content
	// area tall enough that a height-derived capacity could window the
	// options themselves and hide the one the user is trying to pick.
	Capacity int
}

// selectList is a Dialog whose body is a selectable list. Implementing it
// grants the dialog mouse support.
type selectList interface {
	Dialog
	// listCursor reports the current list state. A Total of 0 means the
	// dialog is not showing a list right now (a sub-view is open), and the
	// mouse handler leaves it alone.
	listCursor() listCursor
	// moveTo places the cursor on the given index.
	moveTo(idx int)
	// activate performs the dialog's Enter action for the current cursor. It
	// is shared with the keyboard path so click and Enter can never diverge.
	activate(m Model) (tea.Model, tea.Cmd)
}

// dialogContentTop is how many rows of DialogBox chrome sit above the first
// row of body content: the rounded border's top edge, then Padding(1, 2)'s
// top row.
const dialogContentTop = 2

// listWindowOf resolves the visible window for a list dialog. Both Render and
// the hit-test call this rather than computing a window of their own.
func (m Model) listWindowOf(c listCursor) listWindow {
	capacity := c.Capacity
	if capacity == 0 {
		capacity = m.dialogListCapacity(c.BodyRows)
	}
	return windowFor(c.Total, c.Selected, capacity)
}

// frameHeight returns the number of rows View() composes, before paintFrame
// pads the result out to the terminal height. overlayDialog centres a dialog
// within this many rows, so the mouse hit-test has to agree with it exactly or
// clicks land on the wrong row. Kept as a computation (rather than measuring
// the composed frame) because the hit-test runs without one in hand;
// TestFrameHeightMatchesView pins the two together.
func (m Model) frameHeight() int {
	chatH := m.height - chatViewportHeightOff
	if chatH < 1 {
		chatH = 1
	}
	// viewport rows + the status row + the input box.
	return chatH + 1 + lipgloss.Height(m.textarea.View())
}

// dialogOriginFor is the placement rule for an overlaid dialog: the top-left
// cell of the box within a frame of frameW × frameH. Pure so overlayDialog and
// the mouse hit-test share one definition instead of two copies that can drift.
//
// chatRows is where the chat area ends — the bottom anchor pins to that rather
// than to the frame, whose last rows are the status line and the input box.
func dialogOriginFor(frameW, frameH, chatRows, dialogW, dialogH int, a dialogAnchor) (x, y int) {
	switch a {
	case anchorBottomLeft:
		x = 2 // a small left margin, so the box isn't flush against the edge
		y = chatRows - dialogH
	default:
		x = (frameW - dialogW) / 2
		y = (frameH - dialogH) / 2
	}
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	return x, y
}

// chatRows is the number of frame rows the chat area occupies, above the
// status line and input box.
func (m Model) chatRows() int {
	r := m.height - chatViewportHeightOff
	if r < 1 {
		r = 1
	}
	return r
}

// measureBlock returns the widest visible line width and the line count of a
// rendered block.
func measureBlock(s string) (width, height int) {
	lines := strings.Split(s, "\n")
	for _, l := range lines {
		if w := lipgloss.Width(l); w > width {
			width = w
		}
	}
	return width, len(lines)
}

// dialogOrigin returns where the given rendered dialog's box sits in the
// composed frame.
func (m Model) dialogOrigin(d Dialog, rendered string) (x, y int) {
	w, h := measureBlock(rendered)
	return dialogOriginFor(m.width, m.frameHeight(), m.chatRows(), w, h, dialogAnchorOf(d))
}

// listRowAt maps a screen row to a list index for the given dialog, or -1 when
// the row is not one of the visible list rows.
func (m Model) listRowAt(d selectList, screenY int) int {
	c := d.listCursor()
	if c.Total == 0 {
		return -1
	}
	w := m.listWindowOf(c)
	_, boxY := m.dialogOrigin(d, d.Render(m))

	first := boxY + dialogContentTop + c.HeaderRows
	if w.Above > 0 {
		first++ // the "↑ N more" affordance occupies a row of its own
	}
	idx := w.Start + (screenY - first)
	if idx < w.Start || idx >= w.End {
		return -1
	}
	return idx
}

// dialogMouse routes a mouse event to an open list dialog: motion moves the
// cursor to the row under the pointer (so the highlight tracks the mouse the
// way a menu should), a left release activates the row clicked, and the wheel
// scrolls the selection.
//
// Events that hit no list row are swallowed rather than passed on. A dialog is
// modal, so a stray click on its border or on the chat behind it must not reach
// the transcript's own hit-testing.
func (m Model) dialogMouse(d selectList, msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	c := d.listCursor()
	if c.Total == 0 {
		return m, m.listenForMessages()
	}

	switch msg.Button {
	case tea.MouseButtonWheelUp:
		d.moveTo(c.Selected - 1)
		return m, m.listenForMessages()
	case tea.MouseButtonWheelDown:
		d.moveTo(c.Selected + 1)
		return m, m.listenForMessages()
	}

	if idx := m.listRowAt(d, msg.Y); idx >= 0 {
		switch msg.Action {
		case tea.MouseActionMotion:
			// Hover: track the pointer without committing to anything.
			d.moveTo(idx)
		case tea.MouseActionRelease:
			if msg.Button == tea.MouseButtonLeft {
				d.moveTo(idx)
				return d.activate(m)
			}
		}
	}
	return m, m.listenForMessages()
}

// clampIndex keeps a cursor move inside a list of n entries. Shared by every
// moveTo so no dialog can be left pointing past the end of its own list.
func clampIndex(idx, n int) int {
	if n == 0 {
		return 0
	}
	if idx < 0 {
		return 0
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

// scrollable is a Dialog whose body is a scrolling document rather than a
// selectable list — the artifact reader, the plan, the cheatsheet. A dialog is
// modal and owns the pointer while it is open, so before this the wheel simply
// did nothing over any of them: the event was swallowed by the "some other
// dialog" branch rather than reaching the chat behind it, which was right, but
// nothing scrolled the document either.
type scrollable interface {
	Dialog
	// scrollBy moves the view by delta rows, clamping at both ends. It
	// reports whether it handled the event: a dialog that is both a list and
	// a document (the artifact browser) returns false while its list view is
	// showing, so the wheel falls through to moving the list cursor.
	scrollBy(m Model, delta int) bool
}

// wheelRows is how far one wheel notch scrolls a document. Three lines is the
// common terminal default and matches the chat viewport's own step.
const wheelRows = 3

// wheelDelta reports the scroll distance for a wheel event, and whether the
// event was a wheel event at all.
func wheelDelta(msg tea.MouseMsg) (int, bool) {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		return -wheelRows, true
	case tea.MouseButtonWheelDown:
		return wheelRows, true
	}
	return 0, false
}

// dialogWheel routes a wheel event to a scrolling dialog, reporting whether it
// was consumed.
func (m Model) dialogWheel(d Dialog, msg tea.MouseMsg) bool {
	sc, ok := d.(scrollable)
	if !ok {
		return false
	}
	delta, isWheel := wheelDelta(msg)
	if !isWheel {
		return false
	}
	return sc.scrollBy(m, delta)
}
