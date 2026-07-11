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
	got := m.overlayDialog(output, dialog)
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
	got := m.overlayDialog(output, dialog)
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
