package llamington

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// TestMascotDump renders every mood in both mono and colored form and dumps
// them to test output. It is the eyeball harness for the banner art: run
//   go test -run TestMascotDump -v ./internal/llamington/
// and read the moods off the output. It asserts basic geometry only
// (5 rows, width mascotWidth, no escapes on Ascii, escapes on TrueColor),
// so it stays green while the art is iterated on.
func TestMascotDump(t *testing.T) {
	styles := BuildStyles(defaultTheme())

	var b strings.Builder
	b.WriteString("=== MONO (Ascii profile) ===\n")
	lipgloss.SetColorProfile(termenv.Ascii)
	for mood := range mascotMoods {
		rows := MascotArt(mood, styles, termenv.Ascii)
		if len(rows) != 5 {
			t.Fatalf("mood %q: %d rows, want 5", mascotMoods[mood].name, len(rows))
		}
		b.WriteString(fmt.Sprintf("mood %q:\n", mascotMoods[mood].name))
		for _, r := range rows {
			if got := ansi.StringWidth(r); got != mascotWidth {
				t.Errorf("mood %q: row width %d, want %d", mascotMoods[mood].name, got, mascotWidth)
			}
			if strings.Contains(r, "\x1b[") {
				t.Errorf("mood %q: mono row carries escape sequences", mascotMoods[mood].name)
			}
			b.WriteString("  " + r + "\n")
		}
		b.WriteString("\n")
	}

	b.WriteString("=== COLORED (TrueColor profile) ===\n")
	for mood := range mascotMoods {
		rows := MascotArt(mood, styles, termenv.TrueColor)
		b.WriteString(fmt.Sprintf("mood %q:\n", mascotMoods[mood].name))
		for _, r := range rows {
			if got := ansi.StringWidth(r); got != mascotWidth {
				t.Errorf("mood %q: colored row width %d, want %d", mascotMoods[mood].name, got, mascotWidth)
			}
			b.WriteString("  " + r + "\n")
		}
		b.WriteString("\n")
	}
	t.Log("\n" + b.String())
}

// TestMascotColoredCellsPainted asserts every colored cell carries explicit
// fg+bg SGR — the mascot must not rely on the surrounding surface to paint
// its cells, because a cell that falls through reads as the previous span's
// background (surface_frame_test.go's audit would flag it, but a tight
// mascot-only check pinpoints the offender).
func TestMascotColoredCellsPainted(t *testing.T) {
	truecolor(t)
	styles := BuildStyles(defaultTheme())

	for mood := range mascotMoods {
		for _, row := range MascotArt(mood, styles, termenv.TrueColor) {
			cells := cellColors(row)
			if len(cells) != mascotWidth {
				t.Fatalf("mood %d: %d cells, want %d", mood, len(cells), mascotWidth)
			}
			for col, c := range cells {
				if c.bg == unset {
					t.Errorf("mood %q cell %d has no background", mascotMoods[mood].name, col)
				}
				if c.fg == unset {
					t.Errorf("mood %q cell %d has no foreground", mascotMoods[mood].name, col)
				}
			}
		}
	}
}

// TestMascotMonoEmitsNoEscapes asserts the Ascii-profile mascot emits pure
// glyphs — no escapes at all. This mirrors TestViewUnpaintedWithoutColorProfile:
// a mono terminal must not receive background paints from the banner.
func TestMascotMonoEmitsNoEscapes(t *testing.T) {
	lipgloss.SetColorProfile(termenv.Ascii)
	styles := BuildStyles(defaultTheme())
	for mood := range mascotMoods {
		for _, row := range MascotArt(mood, styles, termenv.Ascii) {
			if strings.Contains(row, "\x1b") {
				t.Errorf("mood %q: mono row %q carries escapes", mascotMoods[mood].name, row)
			}
		}
	}
}

// TestMascotBannerBoxFits checks the mascot's rows fit the banner layout
// exactly: five rows that pair with the five text lines beside them, each
// exactly mascotWidth columns, so the banner box geometry stays unchanged.
func TestMascotBannerBoxFits(t *testing.T) {
	truecolor(t)
	styles := BuildStyles(defaultTheme())
	for mood := range mascotMoods {
		rows := MascotArt(mood, styles, termenv.TrueColor)
		if len(rows) != 5 {
			t.Fatalf("mood %d: %d rows, want 5", mood, len(rows))
		}
		for i, r := range rows {
			if got := ansi.StringWidth(r); got != mascotWidth {
				t.Errorf("mood %d row %d: width %d, want %d", mood, i, got, mascotWidth)
			}
		}
	}
}
