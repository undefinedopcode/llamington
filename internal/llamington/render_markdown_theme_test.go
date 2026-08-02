package llamington

import (
	"strings"
	"testing"
)

// TestMarkdownBodyFollowsTheme checks that plain paragraph text in an assistant
// message is the theme's foreground.
//
// glamour's stock dark and light styles hardcode a document color (252 and 234)
// that every paragraph, list item and table cell inherits, so before
// applyThemeToMarkdown overrode it the body of every assistant message — the
// bulk of the chat — rendered in glamour's gray regardless of the palette. It
// went unnoticed because 252 is `#d0d0d0`, near enough to most dark themes'
// foreground to pass for it; "turbo", whose text is meant to be yellow on blue,
// is where the mismatch became obvious. Assert across all themes so the next
// theme with a distinctive foreground doesn't have to rediscover it.
func TestMarkdownBodyFollowsTheme(t *testing.T) {
	truecolor(t)

	for _, name := range ThemeNames {
		t.Run(name, func(t *testing.T) {
			m := newFrameTestModel(name, 60, 20)
			want := hexToAnsiForeground(m.styles.Surface.Fg)
			if want == "" {
				t.Fatalf("theme %q produced no foreground sequence", name)
			}
			got := m.renderMarkdown("a plain paragraph of body text")
			if !strings.Contains(got, want) {
				t.Errorf("markdown body is not the theme foreground %s (%s): %q",
					m.styles.Surface.Fg, want, got)
			}
		})
	}
}
