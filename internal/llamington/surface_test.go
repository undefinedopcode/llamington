package llamington

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// testSurface is a maximally distinguishable surface: white background, black
// foreground. sgrWhite is the escape pair paintFrame derives from it.
var testSurface = Surface{Fg: "#000000", Bg: "#ffffff"}

const (
	sgrWhite = "\x1b[48;2;255;255;255m\x1b[38;2;0;0;0m" // paint of testSurface
	reset    = "\x1b[0m"
)

// truecolor forces a truecolor profile for the duration of a test so
// hexToAnsiBackground emits 24-bit escapes (the test environment defaults to
// ASCII, which strips color entirely).
func truecolor(t *testing.T) {
	t.Helper()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(termenv.Ascii) })
}

// TestPaintLine covers the two properties that make a line fully painted: the
// surface colors are asserted before any content, and re-asserted after every
// full ANSI reset so mid-line resets don't punch holes back to the terminal's
// own colors. The line must also end with a clean reset.
func TestPaintLine(t *testing.T) {
	truecolor(t)
	cases := []struct {
		name string
		line string
		want string
	}{
		{
			name: "plain text is prefixed and closed",
			line: "hello",
			want: sgrWhite + "hello" + reset,
		},
		{
			name: "background reasserted after a mid-line reset",
			line: "\x1b[38;2;51;51;51mx\x1b[0my",
			want: sgrWhite + "\x1b[38;2;51;51;51mx" + reset + sgrWhite + "y" + reset,
		},
		{
			name: "parameterless reset counts as a reset",
			line: "a\x1b[mb",
			want: sgrWhite + "a\x1b[m" + sgrWhite + "b" + reset,
		},
		{
			name: "all-zero reset counts as a reset",
			line: "a\x1b[0;0mb",
			want: sgrWhite + "a\x1b[0;0m" + sgrWhite + "b" + reset,
		},
		{
			name: "non-reset SGR is left alone",
			line: "\x1b[1mbold\x1b[22m",
			want: sgrWhite + "\x1b[1mbold\x1b[22m" + reset,
		},
		{
			name: "default-background is left alone",
			line: "a\x1b[49mb",
			want: sgrWhite + "a\x1b[49mb" + reset,
		},
		{
			name: "content background survives until its own reset",
			line: "\x1b[48;2;1;2;3mtint\x1b[0mafter",
			want: sgrWhite + "\x1b[48;2;1;2;3mtint" + reset + sgrWhite + "after" + reset,
		},
		{
			name: "content foreground overrides the surface foreground",
			line: "\x1b[38;5;9mred\x1b[0mplain",
			want: sgrWhite + "\x1b[38;5;9mred" + reset + sgrWhite + "plain" + reset,
		},
		{
			name: "empty line still paints",
			line: "",
			want: sgrWhite + reset,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := paintLine(c.line, testSurface, 0); got != c.want {
				t.Errorf("paintLine(%q) = %q, want %q", c.line, got, c.want)
			}
		})
	}
}

// TestPaintFrameFillsEveryLineToWidth is the regression test for the uneven
// surface: every row of the frame — short lines, blank separator lines, and
// lines that carry their own styling — must be painted out to the full terminal
// width, so a light theme leaves no dark ragged edge on the right.
func TestPaintFrameFillsEveryLineToWidth(t *testing.T) {
	truecolor(t)

	const width = 20
	frame := strings.Join([]string{
		"short",
		"",
		"\x1b[38;2;51;51;51mstyled\x1b[0m tail",
		strings.Repeat("x", width), // already exactly full width
	}, "\n")

	got := paintFrame(frame, testSurface, width, 4)
	lines := strings.Split(got, "\n")
	if len(lines) != 4 {
		t.Fatalf("paintFrame changed the line count: got %d, want 4", len(lines))
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w != width {
			t.Errorf("line %d visible width = %d, want %d (%q)", i, w, width, line)
		}
		if !strings.HasPrefix(line, sgrWhite) {
			t.Errorf("line %d does not open with the surface colors: %q", i, line)
		}
		if !strings.HasSuffix(line, reset) {
			t.Errorf("line %d does not close with a reset: %q", i, line)
		}
	}
}

// TestPaintFrameNoOpWithoutColor verifies the painter is inert when the theme
// has no usable surface color, so a monochrome terminal profile (or a malformed
// palette hex) gets untouched output rather than stray escapes or padding.
func TestPaintFrameNoOpWithoutColor(t *testing.T) {
	frame := "a\nbb"
	for _, s := range []Surface{{}, {Fg: "not-a-hex", Bg: "not-a-hex"}} {
		if got := paintFrame(frame, s, 20, 10); got != frame {
			t.Errorf("paintFrame(%+v) = %q, want unchanged %q", s, got, frame)
		}
	}

	// Ascii profile: the color helpers yield no sequence even for valid hex.
	lipgloss.SetColorProfile(termenv.Ascii)
	if got := paintFrame(frame, testSurface, 20, 10); got != frame {
		t.Errorf("paintFrame on an Ascii profile = %q, want unchanged %q", got, frame)
	}
}

// TestPaintFrameFillsToHeight covers the rows below the input box: the layout
// is two rows shorter than the terminal, and those trailing rows showed as a
// band of raw terminal background until the painter started filling them.
func TestPaintFrameFillsToHeight(t *testing.T) {
	truecolor(t)

	got := paintFrame("one\ntwo", testSurface, 5, 4)
	lines := strings.Split(got, "\n")
	if len(lines) != 4 {
		t.Fatalf("paintFrame padded to %d lines, want 4", len(lines))
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w != 5 {
			t.Errorf("padded line %d visible width = %d, want 5", i, w)
		}
	}

	// A frame already taller than the terminal is never truncated — clipping
	// is the renderer's job, and silently dropping rows would hide layout bugs.
	if n := len(strings.Split(paintFrame("a\nb\nc", testSurface, 5, 2), "\n")); n != 3 {
		t.Errorf("paintFrame truncated an over-tall frame to %d lines, want 3", n)
	}
}

// TestAnsiSequenceAt pins the CSI scanner's classification, including the
// unterminated-escape case that must consume the remainder rather than loop.
func TestAnsiSequenceAt(t *testing.T) {
	cases := []struct {
		s          string
		i          int
		wantLen    int
		wantIsRset bool
	}{
		{"\x1b[0m", 0, 4, true},
		{"\x1b[m", 0, 3, true},
		{"\x1b[0;0m", 0, 6, true},
		{"\x1b[38;2;1;2;3m", 0, 13, false},
		{"\x1b[49m", 0, 5, false},
		{"\x1b[2J", 0, 4, false}, // CSI, but not SGR
		{"\x1b[38;2;1", 0, 8, false},
		{"plain", 0, 0, false},
		{"\x1b", 0, 0, false},
		{"a\x1b[0m", 1, 4, true},
	}
	for _, c := range cases {
		gotLen, gotReset := ansiSequenceAt(c.s, c.i)
		if gotLen != c.wantLen || gotReset != c.wantIsRset {
			t.Errorf("ansiSequenceAt(%q, %d) = (%d, %v), want (%d, %v)",
				c.s, c.i, gotLen, gotReset, c.wantLen, c.wantIsRset)
		}
	}
}
