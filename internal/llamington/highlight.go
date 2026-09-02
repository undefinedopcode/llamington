package llamington

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// lexerCache memoizes lexers.Match by base filename. Match walks every
// registered lexer and glob-matches each of its filename patterns, which
// profiles at ~1.5ms per call — and highlightLineWithBackground called it once
// per diff line, so a single expanded 40-line edit block cost ~130ms of pure
// lexer lookup on every transcript render. The registry itself is immutable
// after init, so caching the answer is exact. Keyed by the base name because
// that is all Match looks at.
var lexerCache sync.Map // base filename -> chroma.Lexer

// lexerFor returns the chroma lexer for filename, falling back to the plain
// text lexer when nothing matches.
func lexerFor(filename string) chroma.Lexer {
	key := filepath.Base(filename)
	if l, ok := lexerCache.Load(key); ok {
		return l.(chroma.Lexer)
	}
	l := lexers.Match(key)
	if l == nil {
		l = lexers.Fallback
	}
	lexerCache.Store(key, l)
	return l
}

// highlightDiffLine renders a diff line with line number and +/- prefix inside the colored background.
// The line number is colored with lineNumFg (e.g., light red for removals, light green for additions).
// The diffPrefix should be "-" or "+" to indicate removal or addition.
func highlightDiffLine(lineNum, lineNumWidth int, line, diffPrefix, filename, chromaStyle, bgColor, lineNumFg string, padWidth int) string {
	// Expand tabs in the line content
	line = expandTabs(line, 4)

	// Calculate line number area width (just the line number + space, NOT the diff prefix)
	lineNumAreaWidth := 0
	if lineNum > 0 {
		lineNumAreaWidth = lineNumWidth + 1 // line number digits + trailing space
	}

	// Calculate available width for code (after line number and diff prefix + space)
	codeWidth := padWidth - lineNumAreaWidth - 2 // -2 for diff prefix + space
	if codeWidth < 10 {
		codeWidth = 10
	}

	// Truncate line if needed
	if len(line) > codeWidth {
		line = line[:codeWidth-3] + "..."
	}

	// Get ANSI codes for colors
	bgAnsi := hexToAnsiBackground(bgColor)
	fgAnsi := hexToAnsiForeground(lineNumFg)

	// Build the code part for syntax highlighting (just the content, no diff prefix)
	// This will be padded to fill the remaining width after line number and diff prefix
	highlighted := highlightLineWithBackground(line, filename, chromaStyle, bgColor, padWidth-lineNumAreaWidth-2)

	var result strings.Builder

	// Start with background color
	result.WriteString(bgAnsi)

	// Write line number with its foreground color
	if lineNum > 0 && lineNumFg != "" {
		result.WriteString(fgAnsi)
		result.WriteString(fmt.Sprintf("%*d ", lineNumWidth, lineNum))
	}

	// Write diff prefix (+/-) with the same foreground color as line number
	if lineNumFg != "" {
		result.WriteString(fgAnsi)
	}
	result.WriteString(diffPrefix)
	result.WriteString(" ")

	// Now append the highlighted code (which already has background and is padded)
	// Strip the leading background since we already started with one
	highlightedCode := strings.TrimPrefix(highlighted, bgAnsi)
	result.WriteString(highlightedCode)

	return result.String()
}

// chromaFormatterName returns the chroma formatter to use for syntax
// highlighting. When the terminal supports truecolor we use terminal16m so
// token colors are emitted as 24-bit (matching the 24-bit diff backgrounds);
// otherwise we fall back to the 256-color formatter which lipgloss/termenv can
// degrade further if needed.
func chromaFormatterName() string {
	if lipgloss.ColorProfile() == termenv.TrueColor {
		return "terminal16m"
	}
	return "terminal256"
}

// hexToAnsiForeground converts a hex color like "#ff8888" to an ANSI foreground
// sequence rendered through the active terminal color profile (THEME-8), so it
// degrades from 24-bit to 256/16-color instead of emitting raw truecolor
// escapes on terminals that ignore them. Returns "" if the color cannot be
// parsed or the profile has no color.
func hexToAnsiForeground(hexColor string) string {
	return hexToAnsiSequence(hexColor, false)
}

// hexToAnsiSequence renders a hex color as an ANSI SGR sequence via
// lipgloss/termenv's active color profile. bg selects a background (48;..)
// rather than foreground (38;..) sequence. The reset-reinjection mechanism in
// injectBackgroundAfterResets is preserved — it is fed these profile-aware
// sequences so backgrounds both persist through chroma resets and degrade on
// non-truecolor terminals.
func hexToAnsiSequence(hexColor string, bg bool) string {
	if r, _, _ := parseHexColor(hexColor); r < 0 {
		return ""
	}
	c := lipgloss.ColorProfile().Color(hexColor)
	if c == nil {
		return ""
	}
	seq := c.Sequence(bg)
	if seq == "" {
		return ""
	}
	return "\x1b[" + seq + "m"
}

// highlightLineWithBackground applies chroma syntax highlighting with a forced background color.
// The background color should be a hex color like "#2d4a2d". This post-processes the chroma
// output to inject the background after every ANSI reset, ensuring the background persists
// through syntax highlighting segments. If padWidth > 0, the line is right-padded with spaces
// so the background extends to the given visible width.
func highlightLineWithBackground(code, filename, chromaStyle, bgColor string, padWidth int) string {
	// Expand tabs to spaces so visible width matches byte length for
	// consistent truncation and right-margin padding.
	code = expandTabs(code, 4)

	lexer := lexerFor(filename)

	styleName := chromaStyle
	if styleName == "" {
		styleName = "monokai"
	}
	style := styles.Get(styleName)

	formatter := formatters.Get(chromaFormatterName())

	iter, err := lexer.Tokenise(nil, code)
	if err != nil {
		return code
	}

	var buf bytes.Buffer
	if err := formatter.Format(&buf, style, iter); err != nil {
		return code
	}

	result := strings.TrimRight(buf.String(), "\n")

	// If no background color specified, return as-is
	if bgColor == "" {
		return result
	}

	// Convert hex color to ANSI 256 background code
	bgAnsi := hexToAnsiBackground(bgColor)
	if bgAnsi == "" {
		return result
	}

	// Post-process: inject background after every reset and at the start
	result = injectBackgroundAfterResets(result, bgAnsi)

	// Pad with spaces so background extends to the right margin
	if padWidth > 0 {
		visLen := ansiVisibleLen(result)
		if visLen < padWidth {
			result += strings.Repeat(" ", padWidth-visLen)
		}
	}

	// Ensure background is terminated with a reset
	return result + "\x1b[0m"
}

// hexToAnsiBackground converts a hex color like "#2d4a2d" to an ANSI background
// sequence rendered through the active terminal color profile (THEME-8), so
// diff gutters degrade on non-truecolor terminals instead of emitting raw
// 24-bit escapes. Returns "" if the color cannot be parsed or the profile has
// no color.
func hexToAnsiBackground(hexColor string) string {
	return hexToAnsiSequence(hexColor, true)
}

// parseHexColor parses a hex color string like "#2d4a2d" into RGB values.
func parseHexColor(hexColor string) (r, g, b int) {
	if len(hexColor) != 7 || hexColor[0] != '#' {
		return -1, -1, -1
	}

	hexToInt := func(h string) int {
		var v int
		for _, c := range h {
			v <<= 4
			switch {
			case c >= '0' && c <= '9':
				v += int(c - '0')
			case c >= 'a' && c <= 'f':
				v += int(c-'a') + 10
			case c >= 'A' && c <= 'F':
				v += int(c-'A') + 10
			default:
				return -1
			}
		}
		return v
	}

	r = hexToInt(hexColor[1:3])
	g = hexToInt(hexColor[3:5])
	b = hexToInt(hexColor[5:7])

	if r < 0 || g < 0 || b < 0 {
		return -1, -1, -1
	}

	return r, g, b
}

// injectBackgroundAfterResets processes ANSI-escaped text to inject a background color
// after every reset sequence and at the start of the string.
func injectBackgroundAfterResets(text, bgAnsi string) string {
	if bgAnsi == "" || text == "" {
		return text
	}

	// Reset sequence
	reset := "\x1b[0m"

	var result strings.Builder

	// Check if text starts with ANSI escape
	startsWithEscape := strings.HasPrefix(text, "\x1b[")

	// If text doesn't start with an escape, prepend the background
	if !startsWithEscape {
		result.WriteString(bgAnsi)
	}

	// Replace all resets with reset + background
	idx := 0
	for {
		resetPos := strings.Index(text[idx:], reset)
		if resetPos < 0 {
			// No more resets, append the rest
			result.WriteString(text[idx:])
			break
		}

		// Write up to and including the reset
		result.WriteString(text[idx : idx+resetPos+len(reset)])
		// Inject background color
		result.WriteString(bgAnsi)
		idx += resetPos + len(reset)
	}

	return result.String()
}

// expandTabs replaces tab characters with spaces aligned to tabStop boundaries.
func expandTabs(s string, tabStop int) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			spaces := tabStop - (col % tabStop)
			b.WriteString(strings.Repeat(" ", spaces))
			col += spaces
		} else {
			b.WriteRune(r)
			col++
		}
	}
	return b.String()
}

// ansiVisibleLen returns the visible length of a string, ignoring ANSI escape sequences.
func ansiVisibleLen(s string) int {
	n := 0
	inEscape := false
	for _, r := range s {
		if inEscape {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
				inEscape = false
			}
			continue
		}
		if r == '\x1b' {
			inEscape = true
			continue
		}
		n++
	}
	return n
}
