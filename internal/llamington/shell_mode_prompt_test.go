package llamington

import (
	"strings"
	"testing"
)

// TestShellModePromptBarRed guards the shell-mode input indicator: when the
// current input begins with "!", applyShellModePrompt recolors the textarea's
// left prompt bar (the thick "┃" strip the bubbles textarea draws as its
// Prompt) to the theme's error (red) style so the mode change is obvious at a
// glance, not just the subtle "Shell mode" status label. When the "!" is
// removed the bar reverts to the accent-colored input prompt.
//
// It exercises the re-focus dance: applyShellModePrompt re-focuses the
// textarea so bubbles' internal *Style pointer aims at this copy's
// FocusedStyle, otherwise the recolor would land on a struct nothing renders
// from. The Focus() call returns a blink Cmd that we deliberately drop (see
// the production docstring); the test, not driving a message loop, drops it
// too.
func TestShellModePromptBarRed(t *testing.T) {
	truecolor(t)

	m := newFrameTestModel("light", 60, 20)

	// ErrorStyle is fg(Red).Bold(true), so the bar renders as a bold red
	// sequence; InputPrompt is fg(Accent) with no bold. Rather than match the
	// whole escape (bold ordering varies), check the FG params that color the
	// bar glyph itself.
	redFg := fgParams(lightTheme().Red)       // "38;2;204;0;0"
	accentFg := fgParams(lightTheme().Accent) // "38;2;0;102;204"

	// Shell mode: input starts with "!". The bar glyph should be colored red.
	m.textarea.SetValue("!ls -la")
	m.applyShellModePrompt()
	view := m.textarea.View()
	if !strings.Contains(view, redFg+"m┃") {
		t.Errorf("shell-mode prompt bar is not red (%s): %q", redFg+"m┃", view)
	}

	// Normal mode: drop the "!" and the bar should revert to the accent.
	m.textarea.SetValue("hello")
	m.applyShellModePrompt()
	view = m.textarea.View()
	if !strings.Contains(view, accentFg+"m┃") {
		t.Errorf("normal-mode prompt bar is not the accent (%s): %q", accentFg+"m┃", view)
	}
}

// fgParams returns the SGR foreground parameters for a hex color as they
// appear in a truecolor escape (e.g. "38;2;204;0;0" for #CC0000), without the
// leading ESC or trailing "m".
func fgParams(hexColor string) string {
	const prefix = "\x1b[38;2;"
	s := hexToAnsiForeground(hexColor) // "\x1b[38;2;r;g;bm"
	s = strings.TrimPrefix(s, prefix)
	s = strings.TrimSuffix(s, "m")
	return "38;2;" + s
}