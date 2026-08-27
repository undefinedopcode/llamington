package llamington

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Painting the theme background is done in exactly one place: paintFrame, called
// on the fully composed frame at the end of View(). Everything the TUI draws —
// chat blocks, tool blocks, the inter-message blank lines, the status row, the
// input box, toasts and dialogs — flows through that one string, so painting it
// once is what makes the surface even.
//
// The earlier per-component approach (paint the chat block here, the status row
// there, hand the viewport/textarea a background style) left holes wherever a
// component was missed or rendered narrower than the terminal: tool blocks were
// skipped outright, block separators were bare, and every line stopped painting
// at its own text width, so a light theme showed dark ragged edges down the
// right-hand side and behind every tool call.
//
// Two rules make a line fully painted:
//
//  1. Pad it to the terminal width first, so the background reaches the right
//     edge instead of stopping at the last glyph.
//  2. Prepend the surface colors and re-assert them after every ANSI reset.
//     lipgloss, glamour and chroma all emit mid-line resets; without
//     re-assertion each reset punches a hole back to the terminal's own colors.
//     Whatever the content sets for itself afterwards — diff tints, badges,
//     selected options, every styled foreground — simply overrides the surface
//     until its own reset hands the line back.
//
// Both halves of the surface matter. The background is the visible one, but a
// theme that only paints backgrounds leaves unstyled text (dialog key hints,
// the command picker's filter line) rendering in the terminal's default
// foreground — near-white on a dark terminal, invisible on a light theme.

// paintFrame paints a fully composed frame with the theme surface background,
// padding every line out to width so the background reaches the right edge and
// padding the frame out to height so it reaches the bottom of the screen.
// Returns the frame unchanged when the theme has no usable surface color (an
// unparseable hex, or a terminal profile with no color).
//
// The height padding matters because the layout is deliberately shorter than
// the terminal: the viewport takes height-6 rows and the status row and input
// box account for four more, so the last two rows are never drawn by any
// component. Unpainted, they showed as a band of raw terminal background under
// the input box. Padding here fills them without moving the layout — how many
// rows the viewport gets is a separate question from whether the theme covers
// the screen.
func paintFrame(frame string, s Surface, width, height int) string {
	sgr := s.sgr()
	if sgr == "" {
		return frame
	}

	lines := strings.Split(frame, "\n")

	var b strings.Builder
	b.Grow(len(frame) + len(lines)*2*len(sgr))
	for i := 0; i < len(lines) || i < height; i++ {
		if i > 0 {
			b.WriteByte('\n')
		}
		var line string
		if i < len(lines) {
			line = lines[i]
		}
		writePaintedLine(&b, line, sgr, width)
	}
	return b.String()
}

// sgr is the surface's escape sequences, background then foreground. Empty
// when neither color is usable — an unparseable hex, or a terminal profile
// with no color — which callers take as "don't paint".
func (s Surface) sgr() string {
	return hexToAnsiBackground(s.Bg) + hexToAnsiForeground(s.Fg)
}

// paintLine paints a single already-rendered line onto a surface: the surface
// colors first, re-asserted after every ANSI reset, and a closing reset so the
// line never leaves a color open for whatever the terminal draws next. The line
// is right-padded to width first (width <= 0 pads nothing) so the background
// reaches the far edge rather than stopping at the last glyph.
//
// This is what content nested on a non-default background uses: the frame
// painter only knows the app surface, so a dialog's tinted content has to
// assert its own or every reset inside it falls back through to the app.
func paintLine(line string, s Surface, width int) string {
	sgr := s.sgr()
	if sgr == "" {
		return line
	}
	var b strings.Builder
	writePaintedLine(&b, line, sgr, width)
	return b.String()
}

// writePaintedLine appends the painted form of line to b, right-padding it to
// width first (width <= 0 pads nothing). sgr is the surface's escape sequences,
// already assembled. It writes into a caller-owned builder so a whole frame is
// assembled in one buffer rather than one string per line.
func writePaintedLine(b *strings.Builder, line, sgr string, width int) {
	const reset = "\x1b[0m"

	pad := 0
	if width > 0 {
		if w := ansi.StringWidth(line); w < width {
			pad = width - w
		}
	}
	// Each escape sequence in the line may be a reset that costs another copy
	// of the surface. Sizing for that up front matters because glamour and
	// chroma emit a reset per styled token, so a code-heavy line can carry
	// hundreds of them and a growing builder would repeatedly realloc.
	b.Grow(len(line) + pad + (strings.Count(line, "\x1b[")+2)*len(sgr) + len(reset))

	b.WriteString(sgr)
	for i := 0; i < len(line); {
		seq, isReset := ansiSequenceAt(line, i)
		if seq == 0 {
			b.WriteByte(line[i])
			i++
			continue
		}
		b.WriteString(line[i : i+seq])
		i += seq
		if isReset {
			b.WriteString(sgr)
		}
	}
	for ; pad > 0; pad-- {
		b.WriteByte(' ')
	}
	b.WriteString(reset)
}

// ansiSequenceAt reports the byte length of the CSI sequence starting at i, and
// whether it is a full SGR reset (\x1b[m, \x1b[0m, \x1b[0;0m — every parameter
// empty or zero). It returns 0 when i is not the start of a CSI sequence.
//
// Only full resets get the background re-asserted. A partial reset such as
// \x1b[49m (default background) is deliberately left alone: content that turns
// its background off is asking for the surface it is sitting on, which is what
// the enclosing background already provides.
func ansiSequenceAt(s string, i int) (length int, isReset bool) {
	if i+1 >= len(s) || s[i] != '\x1b' || s[i+1] != '[' {
		return 0, false
	}
	j := i + 2
	for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f { // parameter + intermediate bytes
		j++
	}
	if j >= len(s) {
		return len(s) - i, false // unterminated; consume the remainder
	}
	final := s[j]
	j++ // include the final byte
	if final != 'm' {
		return j - i, false
	}
	for _, c := range s[i+2 : j-1] {
		if c != '0' && c != ';' {
			return j - i, false
		}
	}
	return j - i, true
}
