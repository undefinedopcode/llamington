package llamington

import (
	"fmt"
	"strings"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Drag selection over the chat.
//
// Mouse reporting is on for click-to-copy and tool toggling, which means the
// terminal hands every drag to the program instead of making a native
// selection. This is the program's side of that bargain: press anchors a
// selection, dragging extends it and inverts the covered cells, and release
// copies what was covered. A press and release without movement is still the
// old click.
//
// What gets copied is the content, not the picture. Rows of an assistant
// message carry the layout's row model (layout.go): a row's structural
// indent — the message gutter, quote bars, the code indent, a continuation
// indent — is dropped, and rows the layout soft-wrapped are joined back into
// one line, so a paragraph copies as a paragraph and a wrapped code line as
// the line it was. Rows of every other block (user messages, tool blocks, the
// streaming reply) copy as the visible text with the block's border stripped.

// selection is a drag over the chat in content coordinates: y counts lines
// of the chat content (screen row plus the viewport's scroll offset), x
// counts cells.
type selection struct {
	dragging bool // the left button has been held since a press in the chat
	active   bool // the pointer has moved since that press; the highlight is shown
	// dismiss marks a press that landed while an earlier highlight was
	// showing. Clicking to clear a selection is natural, and that click must
	// not also copy the message or toggle the tool under the pointer; the
	// release is swallowed unless the press turns into a new drag.
	dismiss bool
	ax, ay  int // anchor: where the press landed
	ex, ey  int // end: where the pointer is, or was on release
}

// bounds returns the selection's corners ordered top-left to bottom-right.
// The end cell is included, so a drag that stops on a character copies it.
func (s selection) bounds() (x0, y0, x1, y1 int) {
	x0, y0, x1, y1 = s.ax, s.ay, s.ex, s.ey
	if y1 < y0 || (y1 == y0 && x1 < x0) {
		x0, y0, x1, y1 = x1, y1, x0, y0
	}
	return x0, y0, x1, y1
}

// chatGutter is the width of the "⬢ " label and the matching continuation
// indent in front of every assistant row (see indentContinuations).
const chatGutter = 2

// setChatContent hands new content to the chat viewport and keeps a copy for
// selection. Every path that sets the viewport goes through here or through
// setChatContentFollow, which calls it.
func (m *Model) setChatContent(content string) {
	m.chatContent = content
	m.viewport.SetContent(content)
}

// selectionPress starts a potential drag at a screen position inside the
// chat. Any earlier highlight is dropped, and a press that does so is marked
// as a dismissal so its release is not treated as a click.
func (m *Model) selectionPress(x, y int) {
	dismiss := m.sel.active
	m.sel = selection{dragging: true, dismiss: dismiss, ax: x, ay: y + m.viewport.YOffset, ex: x, ey: y + m.viewport.YOffset}
}

// selectionMove extends the drag to a screen position and reports whether
// the highlight changed.
func (m *Model) selectionMove(x, y int) bool {
	if !m.sel.dragging {
		return false
	}
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	if maxY := m.height - chatViewportHeightOff - 1; y > maxY && maxY >= 0 {
		y = maxY
	}
	ex, ey := x, y+m.viewport.YOffset
	if ex == m.sel.ex && ey == m.sel.ey {
		return false
	}
	m.sel.ex, m.sel.ey = ex, ey
	m.sel.active = ex != m.sel.ax || ey != m.sel.ay
	return true
}

// selectionRelease ends the drag. consumed reports that the release belongs
// to the selection — it ended a drag, or it was the click that dismissed an
// earlier highlight — and must not be treated as a click on whatever is
// under the pointer. cmd copies the selected text when a drag ended. The
// highlight stays until the next press so what was copied remains visible.
func (m *Model) selectionRelease() (cmd tea.Cmd, consumed bool) {
	if !m.sel.dragging {
		return nil, false
	}
	m.sel.dragging = false
	if !m.sel.active {
		if m.sel.dismiss {
			m.sel = selection{}
			return nil, true
		}
		return nil, false
	}
	text := m.selectionText()
	if text == "" {
		m.sel = selection{}
		return nil, true
	}
	return func() tea.Msg {
		if err := clipboard.WriteAll(text); err != nil {
			return CopyFlashMsg{Text: "Copy failed: " + err.Error()}
		}
		return CopyFlashMsg{Text: fmt.Sprintf("✓ Copied selection (%d chars)", len([]rune(text)))}
	}, true
}

// clearSelection drops any highlight, e.g. when the user starts typing.
func (m *Model) clearSelection() bool {
	if !m.sel.active && !m.sel.dragging {
		return false
	}
	m.sel = selection{}
	return true
}

// selectionText resolves the current selection against the chat content and
// returns the text it covers, with structure dropped and soft breaks rejoined
// where the layout knows about them.
func (m Model) selectionText() string {
	if !m.sel.active {
		return ""
	}
	x0, y0, x1, y1 := m.sel.bounds()
	lines := strings.Split(m.chatContent, "\n")
	if y0 >= len(lines) {
		return ""
	}
	if y1 >= len(lines) {
		y1 = len(lines) - 1
	}

	var b strings.Builder
	for y := y0; y <= y1; y++ {
		from, to := 0, -1
		if y == y0 {
			from = x0
		}
		if y == y1 {
			to = x1 + 1
		}

		text := ""
		joiner := "\n"
		if row, ok := m.layoutRowAt(y); ok {
			// Columns of the row's own text start after the message gutter.
			rf, rt := from-chatGutter, to
			if rt >= 0 {
				rt -= chatGutter
			}
			if rf < row.indent {
				rf = row.indent
			}
			text = strings.TrimRight(sliceCells(row.plain, rf, rt), " ")
			if row.soft && y > y0 {
				joiner = row.joiner
			}
		} else {
			plain := ansi.Strip(lines[y])
			if border := blockBorderWidth(plain); from < border {
				from = border
			}
			text = strings.TrimRight(sliceCells(plain, from, to), " ")
		}

		if y > y0 {
			b.WriteString(joiner)
		}
		b.WriteString(text)
	}
	// Selections that end on blank rows pick up trailing newlines; trim them
	// rather than paste a ragged tail.
	return strings.TrimRight(b.String(), "\n ")
}

// layoutRowAt finds the laid-out row of an assistant message drawn at
// content line y, if there is one. Committed assistant messages carry their
// layout; the streaming block does not, and falls back to visible text.
func (m Model) layoutRowAt(y int) (mdRow, bool) {
	for i := len(m.messages) - 1; i >= 0; i-- {
		msg := &m.messages[i]
		if msg.Role != "assistant" || msg.layout == nil || msg.RenderHeight <= 0 {
			continue
		}
		if y < msg.RenderY || y >= msg.RenderY+msg.RenderHeight {
			continue
		}
		off := y - msg.RenderY
		if off >= len(msg.layout.rows) {
			return mdRow{}, false
		}
		return msg.layout.rows[off], true
	}
	return mdRow{}, false
}

// blockBorderWidth returns the cells taken by the left border that user,
// command and error blocks draw, so copying from one gives the text rather
// than a column of bars. Only a leading bar counts.
func blockBorderWidth(plain string) int {
	for _, bar := range []string{"┃ ", "│ ", "┃", "│"} {
		if strings.HasPrefix(plain, bar) {
			return ansi.StringWidth(bar)
		}
	}
	return 0
}

// overlaySelection inverts the selected cells of the rendered viewport. The
// viewport pads every row to the chat width, so slicing by cell is exact.
// Reverse video is re-asserted after every full reset inside the span,
// since styled content resets freely mid-row.
func (m Model) overlaySelection(view string) string {
	if !m.sel.active {
		return view
	}
	x0, y0, x1, y1 := m.sel.bounds()
	rows := strings.Split(view, "\n")
	for r := range rows {
		y := r + m.viewport.YOffset
		if y < y0 || y > y1 {
			continue
		}
		from, to := 0, m.chatWidth()
		if y == y0 {
			from = x0
		}
		if y == y1 {
			to = x1 + 1
		}
		if to <= from {
			continue
		}
		rows[r] = invertCells(rows[r], from, to)
	}
	return strings.Join(rows, "\n")
}

// invertCells applies reverse video to cells [from, to) of a styled row.
func invertCells(row string, from, to int) string {
	if w := ansi.StringWidth(row); w < to {
		row += strings.Repeat(" ", to-w)
	}
	left := ansi.Truncate(row, from, "")
	rest := ansi.TruncateLeft(row, from, "")
	mid := ansi.Truncate(rest, to-from, "")
	right := ansi.TruncateLeft(rest, to-from, "")

	const on, off = "\x1b[7m", "\x1b[27m"
	var b strings.Builder
	b.WriteString(left)
	b.WriteString(on)
	for i := 0; i < len(mid); {
		n, isReset := ansiSequenceAt(mid, i)
		if n == 0 {
			b.WriteByte(mid[i])
			i++
			continue
		}
		b.WriteString(mid[i : i+n])
		i += n
		if isReset {
			b.WriteString(on)
		}
	}
	b.WriteString(off)
	b.WriteString(right)
	return b.String()
}
