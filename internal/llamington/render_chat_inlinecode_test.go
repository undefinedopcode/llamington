package llamington

import (
	"strings"
	"testing"

	refansi "github.com/muesli/reflow/ansi"
)

// TestInlineCodeNoWrapOverflow is a regression test for a wrap-width bug:
// glamour's stock inline-code style pads each span with a " " prefix and
// suffix emitted *inside* the span's ANSI colour escapes. muesli/reflow's
// wordwrap can't use ANSI-trapped spaces as break points, so adjacent code
// spans merged into one unbreakable token and overflowed the wrap limit by
// ~1 column per run. updateMarkdownRenderer now clears Code.Prefix/Suffix
// to keep the background while letting wordwrap see real word boundaries.
//
// We render a paragraph packed with adjacent inline-code spans through the
// real renderMarkdown path and assert no output line's visible width
// exceeds the configured wrap width.
func TestInlineCodeNoWrapOverflow(t *testing.T) {
	const termWidth = 80
	// updateMarkdownRenderer uses m.width - 2 - 2 as the wrap width
	// (label indent + right gutter; the chat viewport adds no padding).
	wantWrap := termWidth - 2 - 2

	m := Model{width: termWidth, styles: GetTheme("dark")}
	m.updateMarkdownRenderer()

	// Many adjacent short code spans: the pathological case for trapped
	// prefix/suffix spaces merging into one wide unbreakable token.
	md := "`a` `b` `c` `d` `e` `f` `g` `h` `i` `j` `k` `l` `m` `n` `o` `p` `q` `r` `s` `t` `u`"
	out := m.renderMarkdown(md)

	for i, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		w := refansi.PrintableRuneWidth(line)
		if w > wantWrap {
			t.Errorf("line %d visible width %d exceeds wrap width %d: %q", i, w, wantWrap, line)
		}
	}
}