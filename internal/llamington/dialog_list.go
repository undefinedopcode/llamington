package llamington

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Scrolling for the selectable list dialogs (command picker, model picker,
// session/task/workflow pickers).
//
// Every one of these dialogs renders a list of options with a moving cursor,
// and before this each solved the "list is taller than the terminal" problem
// differently — or not at all. The command and model pickers rendered every
// entry, so a long list overflowed the frame and overlayDialog silently
// dropped the rows past the bottom, including the [Esc] hint. The session
// picker capped at a hard-coded 10 with a "... and N more" footer and a
// window that never moved, which made session 11 and beyond genuinely
// unreachable: the cursor could travel there, but the render always showed
// the first ten.
//
// listWindow is the shared fix. It is deliberately pure — no model, no
// styles, no terminal height — so the scrolling rule is testable on its own
// and every dialog gets identical behaviour.

// listWindow is the visible slice of a longer list, chosen so the selected
// index stays on screen. Start/End are a half-open range into the list;
// Above/Below are how many entries fall outside it, for the "↑ N more"
// affordances.
type listWindow struct {
	Start int
	End   int
	Above int
	Below int
}

// windowFor picks the visible range of a list of total items with the cursor
// at selected, given room for maxVisible rows.
//
// The window scrolls only as far as it must: it holds still while the cursor
// moves inside it, and shifts by the overshoot when the cursor steps past an
// edge. That keeps the list from jumping under the user on every keypress,
// which a recentre-on-selection rule would do.
func windowFor(total, selected, maxVisible int) listWindow {
	if maxVisible < 1 {
		maxVisible = 1
	}
	if total <= maxVisible {
		return listWindow{Start: 0, End: total}
	}
	if selected < 0 {
		selected = 0
	}
	if selected >= total {
		selected = total - 1
	}

	// Centre the cursor, then clamp to the ends of the list so the window is
	// always exactly maxVisible rows and never runs off either edge.
	start := selected - maxVisible/2
	if start < 0 {
		start = 0
	}
	if start > total-maxVisible {
		start = total - maxVisible
	}
	end := start + maxVisible

	return listWindow{Start: start, End: end, Above: start, Below: total - end}
}

// dialogChromeRows is the vertical space DialogBox itself consumes: a rounded
// border top and bottom (2) plus Padding(1, 2)'s top and bottom rows (2).
const dialogChromeRows = 4

// dialogPadX is DialogBox's horizontal padding on each side, from
// Padding(1, 2).
const dialogPadX = 2

// dialogBoxWidth is the width every list dialog's box is rendered at,
// including its horizontal padding but not its border.
//
// Fixing it does two things. It stops the pickers being five different widths
// that jump as you move between them — each was previously sized by whatever
// its longest row happened to be. And it gives renderListRow a column to
// stretch the selection highlight across, which is what turns the cursor row
// from a ragged stub ending at the last character of the label into a bar.
//
// Capped so a wide terminal does not produce an absurdly wide picker, and
// floored so a narrow one still has a usable text column.
func (m Model) dialogBoxWidth() int {
	return m.dialogBoxWidthCapped(dialogPickerCap)
}

// dialogPickerCap is the width ceiling for the pickers you move between
// (model, command, session, task, workflow). They hold a single column of
// short labels, so extra width only spreads them thin.
const dialogPickerCap = 76

// dialogReferenceCap is the ceiling for two-column reference dialogs — the
// cheatsheet, and anything else pairing a key with a sentence explaining it.
// The gesture labels alone run to ~24 columns, so at dialogPickerCap the
// description column is left with under half the box and every sentence is
// cut off mid-word. This fits the longest description without wrapping while
// still leaving a wide terminal some margin.
const dialogReferenceCap = 100

// dialogBoxWidthCapped is dialogBoxWidth with an explicit ceiling, for dialogs
// whose content genuinely needs a wider column than the pickers.
func (m Model) dialogBoxWidthCapped(cap int) int {
	w := m.width - 8
	if w > cap {
		w = cap
	}
	if w < 40 {
		w = 40
	}
	return w
}

// dialogContentWidth is the usable text column inside a list dialog's box.
func (m Model) dialogContentWidth() int {
	return m.dialogBoxWidth() - 2*dialogPadX
}

// dialogContentWidthCapped is dialogContentWidth for a dialog using a
// non-default width ceiling.
func (m Model) dialogContentWidthCapped(cap int) int {
	return m.dialogBoxWidthCapped(cap) - 2*dialogPadX
}

// dialogListCapacity returns how many list rows a dialog may render, given the
// rows its own body content (title, filter line, blank spacers, key hints)
// takes. A 2-row margin keeps the box off the very top and bottom of the
// frame, and the result never drops below 3 so a cramped terminal still shows
// a usable window rather than a single row.
func (m Model) dialogListCapacity(bodyRows int) int {
	avail := m.height - dialogChromeRows - bodyRows - 2
	if avail < 3 {
		avail = 3
	}
	return avail
}

// renderMoreAbove returns the "N more above" affordance for a scrolled list,
// or "" when the window is already at the top. Styled as a tool summary so it
// reads as chrome rather than as another selectable row.
func (m Model) renderMoreAbove(w listWindow) string {
	if w.Above == 0 {
		return ""
	}
	return m.styles.ToolSummary.Render(fmt.Sprintf("  ↑ %d more", w.Above)) + "\n"
}

// renderMoreBelow is renderMoreAbove's counterpart for the bottom edge.
func (m Model) renderMoreBelow(w listWindow) string {
	if w.Below == 0 {
		return ""
	}
	return m.styles.ToolSummary.Render(fmt.Sprintf("  ↓ %d more", w.Below)) + "\n"
}

// renderListRow draws one option row: a cursor gutter plus the label, painted
// with SelectedOpt when it is the cursor row and OptionItem otherwise. Having
// the list dialogs share this means the cursor glyph and the selected styling
// can't drift apart between them.
//
// The row is stretched to width so the selection highlight runs the full
// content column. SelectedOpt is a background color, and rendering it over
// "> label" alone painted only as far as the label reached — the cursor row
// came out as a ragged stub of highlight rather than a bar, which is the
// single most "unfinished"-looking thing about the modal UI. Over-long labels
// are truncated so a row can never wrap and desynchronise the mouse hit-test's
// one-row-per-entry assumption.
func (m Model) renderListRow(label string, selected bool, width int) string {
	const gutter = 2 // "> " or "  "

	if avail := width - gutter; avail > 1 && lipgloss.Width(label) > avail {
		label = ansi.Truncate(label, avail, "…")
	}

	row := "  " + label
	style := m.styles.OptionItem
	if selected {
		row = "> " + label
		style = m.styles.SelectedOpt
	}
	if pad := width - lipgloss.Width(row); pad > 0 {
		row += strings.Repeat(" ", pad)
	}
	return style.Render(row)
}

// clampScroll keeps a scroll offset within [0, max]. Shared by every dialog
// that scrolls a document, so none of them can drift into its own off-by-one.
func clampScroll(v, max int) int {
	if v < 0 {
		return 0
	}
	if v > max {
		return max
	}
	return v
}
