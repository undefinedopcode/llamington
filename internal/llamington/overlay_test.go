package llamington

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// TestOverlayDialogPreservesSides asserts that overlaying a narrow dialog on a
// chat output keeps the original content to the LEFT and RIGHT of the dialog
// intact. The old implementation replaced each overlaid row with
// strings.Repeat(" ", startX) + dialogLine, which blanked everything beyond
// the dialog's right edge (and anything left of startX was spaces). This is a
// regression guard for that bug.
func TestOverlayDialogPreservesSides(t *testing.T) {
	const termW, termH = 80, 24

	// Build an output grid where every row is its column markers, so we can
	// tell exactly which cells survived. Row r = "Rxx:" + the alphabet tiled to
	// fill termW columns.
	output := buildMarkerGrid(termW, termH)

	// A narrow dialog (20 wide, 3 tall) centered on the 80-wide terminal.
	dialog := strings.Repeat("X", 20) + "\n" +
		strings.Repeat("X", 20) + "\n" +
		strings.Repeat("X", 20)

	m := Model{width: termW, height: termH}
	got := m.overlayDialog(output, dialog, anchorCenter)
	rows := strings.Split(got, "\n")

	// The dialog is centered: startY = (24-3)/2 = 10 (rows 10,11,12).
	// startX = (80-20)/2 = 30.
	startY := (termH - 3) / 2
	startX := (termW - 20) / 2

	for i := startY; i < startY+3; i++ {
		row := rows[i]
		got := visibleWidth(row)
		if got != termW {
			t.Errorf("row %d visible width = %d, want %d (content was blanked on one side)", i, got, termW)
		}
		// Left edge must still be the original row marker, not spaces.
		leftPart := visibleCells(row, 0, startX)
		if strings.TrimLeft(leftPart, " ") == "" {
			t.Errorf("row %d left side blanked:\n%q", i, leftPart)
		}
		// Right edge must still be the original row marker, not spaces.
		rightPart := visibleCells(row, startX+20, termW)
		if strings.TrimLeft(rightPart, " ") == "" {
			t.Errorf("row %d right side blanked:\n%q", i, rightPart)
		}
		// Middle must be the dialog (all Xs).
		mid := visibleCells(row, startX, startX+20)
		if strings.Trim(mid, "X") != "" {
			t.Errorf("row %d dialog region = %q, want 20 Xs", i, mid)
		}
	}

	// Rows outside the dialog band must be untouched.
	for i := 0; i < startY; i++ {
		if rows[i] != strings.Split(output, "\n")[i] {
			t.Errorf("row %d above dialog was modified", i)
		}
	}
}

// TestOverlayDialogPreservesStyledContent ensures ANSI escape codes in the
// chat output are not corrupted by the overlay (the left/right slices must
// keep their styling, and the dialog region must be cleanly excised).
func TestOverlayDialogPreservesStyledContent(t *testing.T) {
	const termW, termH = 60, 10
	// A styled line: red foreground over the whole row, plain text content.
	styled := "\x1b[31m" + strings.Repeat("A", termW) + "\x1b[0m"
	output := strings.Repeat(styled+"\n", termH)
	// trim trailing newline to match overlayDialog's split expectations.
	output = strings.TrimRight(output, "\n")

	dialog := strings.Repeat("Z", 10) + "\n" + strings.Repeat("Z", 10)
	m := Model{width: termW, height: termH}
	got := m.overlayDialog(output, dialog, anchorCenter)
	rows := strings.Split(got, "\n")

	startY := (termH - 2) / 2
	startX := (termW - 10) / 2
	// Each overlaid row must still contain the red-color escape (left part
	// preserves styling) and the reset (somewhere after the dialog).
	for i := startY; i < startY+2; i++ {
		row := rows[i]
		if !strings.Contains(row, "\x1b[31m") {
			t.Errorf("row %d lost its foreground color escape after overlay", i)
		}
		if !strings.Contains(row, "\x1b[0m") {
			t.Errorf("row %d lost its reset escape after overlay", i)
		}
		// Visible width must still be termW (no content lost).
		if w := visibleWidth(row); w != termW {
			t.Errorf("row %d visible width = %d, want %d", i, w, termW)
		}
		// Dialog region should be Zs (escape codes from adjacent styled
		// content may wrap the slice, so compare visible width + content).
		mid := visibleCells(row, startX, startX+10)
		if visibleWidth(mid) != 10 {
			t.Errorf("row %d dialog region width = %d, want 10", i, visibleWidth(mid))
		}
		if stripANSI(mid) != "ZZZZZZZZZZ" {
			t.Errorf("row %d dialog region = %q, want 10 Zs", i, stripANSI(mid))
		}
	}
}

// --- helpers ---

// buildMarkerGrid returns termH rows of termW-visible-width content, each row
// prefixed with its index so rows are distinguishable.
func buildMarkerGrid(termW, termH int) string {
	alpha := "abcdefghijklmnopqrstuvwxyz"
	var b strings.Builder
	for r := 0; r < termH; r++ {
		label := []byte{'R', byte('0' + r/10), byte('0' + r%10), ':'}
		b.Write(label)
		// Fill the rest of the width with a repeating alphabet.
		rest := termW - len(label)
		for i := 0; i < rest; i++ {
			b.WriteByte(alpha[i%len(alpha)])
		}
		if r < termH-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// visibleWidth returns the printable width of an ANSI-styled string.
func visibleWidth(s string) int {
	return lipgloss.Width(s)
}

// visibleCells returns the visible substring of s spanning [start, end) cells,
// stripping ANSI codes for comparison. Uses x/ansi truncation semantics.
func visibleCells(s string, start, end int) string {
	rest := ansi.TruncateLeft(s, start, "")
	return ansi.Truncate(rest, end-start, "")
}

// stripANSI removes ANSI escape sequences from s, leaving visible text.
func stripANSI(s string) string {
	var b strings.Builder
	in := false
	for i := 0; i < len(s); i++ {
		if in {
			if s[i] == 'm' || (s[i] >= 'A' && s[i] <= 'Z') {
				in = false
			}
			continue
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			in = true
			i++
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// TestOverlayToastPlacesAtBottom verifies the toast is spliced into the
// viewport rows immediately above the status line, preserving content to the
// right of the toast on each spliced row and leaving the status/input lines
// untouched. This guards the layout fix that stopped the notice from stacking
// an extra line and pushing the textarea down.
func TestOverlayToastPlacesAtBottom(t *testing.T) {
	const termW = 40
	// Build a View()-shaped output: 8 viewport rows + status + input.
	viewportRows := []string{
		"row0 content line padded to full width xxxxxxxxxx",
		"row1 content line padded to full width xxxxxxxxxx",
		"row2 content line padded to full width xxxxxxxxxx",
		"row3 content line padded to full width xxxxxxxxxx",
		"row4 content line padded to full width xxxxxxxxxx",
		"row5 content line padded to full width xxxxxxxxxx",
		"row6 content line padded to full width xxxxxxxxxx",
		"row7 content line padded to full width xxxxxxxxxx",
	}
	status := "⬢ Connected  ┄┄┄  model | ctx ████░░░░"
	input := "> _"
	output := strings.Join(viewportRows, "\n") + "\n" + status + "\n" + input

	toast := " ✓ Copied 42 chars "
	m := Model{width: termW, height: 12}
	got := m.overlayToast(output, toast)
	rows := strings.Split(got, "\n")

	// Layout: 8 viewport rows (0-7), status (8), input (9).
	if len(rows) != 10 {
		t.Fatalf("row count = %d, want 10", len(rows))
	}
	// Status and input must be untouched.
	if rows[8] != status {
		t.Errorf("status line changed: got %q want %q", rows[8], status)
	}
	if rows[9] != input {
		t.Errorf("input line changed: got %q want %q", rows[9], input)
	}
	// The single toast line splices into row 7 (the last viewport row).
	toastW := lipgloss.Width(toast)
	leftPart := visibleCells(rows[7], 0, toastW)
	if stripANSI(leftPart) != stripANSI(toast) {
		t.Errorf("toast not at row 7 left: got %q want %q", stripANSI(leftPart), stripANSI(toast))
	}
	// Content to the right of the toast on row 7 must survive.
	rightPart := visibleCells(rows[7], toastW, lipgloss.Width(rows[7]))
	if strings.TrimSpace(rightPart) == "" {
		t.Errorf("row 7 right side blanked after toast: %q", rightPart)
	}
	// Rows above the toast must be untouched.
	for i := 0; i < 7; i++ {
		if rows[i] != viewportRows[i] {
			t.Errorf("row %d above toast was modified: got %q want %q", i, rows[i], viewportRows[i])
		}
	}
}

// TestOverlayToastMultiLine verifies a two-line toast (copy flash + error) lands
// in the two viewport rows above the status line, both visible.
func TestOverlayToastMultiLine(t *testing.T) {
	const termW = 40
	viewportRows := []string{"a", "b", "c", "d", "e", "f"}
	status := "STATUS"
	input := "INPUT"
	output := strings.Join(viewportRows, "\n") + "\n" + status + "\n" + input

	toast := " ✓ Copied 1 char \n ⚠ boom "
	m := Model{width: termW, height: 10}
	got := m.overlayToast(output, toast)
	rows := strings.Split(got, "\n")

	// 6 viewport rows + status + input = 8.
	if len(rows) != 8 {
		t.Fatalf("row count = %d, want 8", len(rows))
	}
	// Toast occupies rows 4 and 5 (the two above status at index 6).
	if !strings.Contains(stripANSI(rows[4]), "Copied") {
		t.Errorf("row 4 missing first toast line: %q", stripANSI(rows[4]))
	}
	if !strings.Contains(stripANSI(rows[5]), "boom") {
		t.Errorf("row 5 missing second toast line: %q", stripANSI(rows[5]))
	}
	if rows[6] != status {
		t.Errorf("status changed: %q", rows[6])
	}
	if rows[7] != input {
		t.Errorf("input changed: %q", rows[7])
	}
}

// TestOverlayPanelRightPreservesLeft asserts that overlaying a right-hand
// panel keeps the original chat content to its LEFT intact, that the panel
// content occupies the right edge for its full width, and that rows outside
// the panel are untouched. The panel is bottom-aligned within the CHAT AREA
// (the first height-chatViewportHeightOff rows), not the whole frame, so it
// never paints over the status line or the input box. Regression guard for
// the same class of bug TestOverlayDialogPreservesSides covers, but on the
// right edge.
func TestOverlayPanelRightPreservesLeft(t *testing.T) {
	const termW, termH = 80, 24

	// Every row is its column markers so we can tell which cells survived.
	output := buildMarkerGrid(termW, termH)

	// A 20-wide panel, 5 tall. Bottom-aligned within the chat area: the chat
	// area spans rows 0 .. chatRows-1, so the panel occupies rows
	// chatRows-5 .. chatRows-1, leaving the status/input rows below untouched.
	const panelW = 20
	const panelH = 5
	panel := strings.Repeat("P", panelW) + "\n" +
		strings.Repeat("P", panelW) + "\n" +
		strings.Repeat("P", panelW) + "\n" +
		strings.Repeat("P", panelW) + "\n" +
		strings.Repeat("P", panelW)

	m := Model{width: termW, height: termH}
	got := m.overlayPanelRight(output, panel)
	rows := strings.Split(got, "\n")

	if len(rows) != termH {
		t.Fatalf("row count = %d, want %d", len(rows), termH)
	}
	chatRows := termH - chatViewportHeightOff
	startY := chatRows - panelH
	startX := termW - panelW

	// Rows above the panel: untouched.
	for i := 0; i < startY; i++ {
		if rows[i] != strings.Split(output, "\n")[i] {
			t.Errorf("row %d above panel was modified", i)
		}
	}

	// Rows below the chat area (status line + input box): untouched — the
	// panel must never encroach on the input area.
	for i := chatRows; i < termH; i++ {
		if rows[i] != strings.Split(output, "\n")[i] {
			t.Errorf("row %d below chat area was modified (panel overlapped status/input)", i)
		}
	}

	// Panel rows: left side preserved, panel content at the right edge.
	for i := startY; i < chatRows; i++ {
		row := rows[i]
		if got := visibleWidth(row); got != termW {
			t.Errorf("row %d visible width = %d, want %d", i, got, termW)
		}
		// Left portion must still be the original markers, not blanked.
		leftPart := visibleCells(row, 0, startX)
		if strings.TrimLeft(leftPart, " ") == "" {
			t.Errorf("row %d left side blanked", i)
		}
		// Right panel region must be the panel (all P's).
		mid := visibleCells(row, startX, startX+panelW)
		if strings.Trim(mid, "P") != "" {
			t.Errorf("row %d panel region = %q, want %d P's", i, mid, panelW)
		}
	}
}

// TestOverlayPanelRightNarrowerThanFrame checks that when the panel is narrower
// than the terminal, original content beyond the panel's right edge also
// survives (the overlay must not blank the far-right columns). With a panel
// narrower than termW this is the normal case, but assert it explicitly.
func TestOverlayPanelRightNarrowerThanFrame(t *testing.T) {
	const termW = 40
	// 3-row panel, 10 wide, bottom-aligned.
	output := buildMarkerGrid(termW, 3)
	const panelW = 10
	panel := strings.Repeat("X", panelW) + "\n" + strings.Repeat("X", panelW) + "\n" + strings.Repeat("X", panelW)

	m := Model{width: termW, height: 3}
	got := m.overlayPanelRight(output, panel)
	rows := strings.Split(got, "\n")
	startX := termW - panelW
	for i, row := range rows {
		// Content to the right of the panel (startX+panelW .. termW) survives.
		// Since the panel ends exactly at termW here, the right portion is
		// empty; instead verify the left portion up to startX is intact.
		left := visibleCells(row, 0, startX)
		if strings.TrimLeft(left, " ") == "" {
			t.Errorf("row %d left blanked", i)
		}
	}
}
