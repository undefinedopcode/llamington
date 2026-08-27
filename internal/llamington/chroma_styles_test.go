package llamington

import (
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
)

// customChromaThemes are the themes whose syntax style this package registers
// rather than taking from chroma.
var customChromaThemes = []string{"shadesofpurple", "seoul256", "seoul256-light", "turbo", "gelato"}

// TestCustomChromaStylesResolve guards against a silent fallback.
// TestThemeChromaStylesRegistered can't catch this one: it checks that each
// theme's *resolved* style name is registered, and if a registration below ever
// stopped happening, chromaStyleName would quietly hand back "monokai" or
// "github" — both perfectly registered — leaving the theme with code fences
// from an unrelated palette while every test stayed green.
func TestCustomChromaStylesResolve(t *testing.T) {
	for _, name := range customChromaThemes {
		t.Run(name, func(t *testing.T) {
			want := themeFor(name).ChromaStyle
			if _, ok := chromastyles.Registry[want]; !ok {
				t.Fatalf("chroma style %q is not registered", want)
			}
			if got := GetTheme(name).ChromaStyle; got != want {
				t.Fatalf("resolved to chroma style %q, want %q — the custom style is not registered and the theme fell back", got, want)
			}
		})
	}
}

// TestCustomChromaStylesMatchPalette confirms registerSyntaxStyle really does
// take the surface, gutter and error colors from the theme. Those are what tie
// a fenced code block to the pane around it: a background even slightly off
// from the palette's Bg shows as a rectangle floating on the surface.
func TestCustomChromaStylesMatchPalette(t *testing.T) {
	for _, name := range customChromaThemes {
		t.Run(name, func(t *testing.T) {
			th := themeFor(name)
			style := chromastyles.Get(th.ChromaStyle)

			bg := style.Get(chroma.Background)
			if got := strings.ToLower(bg.Background.String()); got != th.Bg {
				t.Errorf("chroma background = %s, want the palette Bg %s", got, th.Bg)
			}
			if got := strings.ToLower(bg.Colour.String()); got != th.Fg {
				t.Errorf("chroma foreground = %s, want the palette Fg %s", got, th.Fg)
			}
			if got := strings.ToLower(style.Get(chroma.Error).Colour.String()); got != th.Red {
				t.Errorf("chroma error = %s, want the palette Red %s", got, th.Red)
			}
			if got := strings.ToLower(style.Get(chroma.LineNumbers).Colour.String()); got != th.Muted {
				t.Errorf("chroma line numbers = %s, want the palette Muted %s", got, th.Muted)
			}
		})
	}
}

// TestCustomChromaStylesAreLegible checks every syntax color actually stands
// out from the background it is painted on. A custom style is hand-written from
// a source theme's token list, and it is easy to carry over a color that worked
// against that theme's editor background but not against the one used here —
// turbo's palette in particular is only sixteen colors, several of which are
// near-invisible on its own blue.
func TestCustomChromaStylesAreLegible(t *testing.T) {
	tokens := []chroma.TokenType{
		chroma.Comment, chroma.Keyword, chroma.LiteralString, chroma.LiteralNumber,
		chroma.NameFunction, chroma.NameVariable, chroma.NameClass, chroma.Error,
	}
	for _, name := range customChromaThemes {
		t.Run(name, func(t *testing.T) {
			th := themeFor(name)
			style := chromastyles.Get(th.ChromaStyle)
			bgLum := relLuminance(th.Bg)

			for _, tok := range tokens {
				hex := strings.ToLower(style.Get(tok).Colour.String())
				d := relLuminance(hex) - bgLum
				if d < 0 {
					d = -d
				}
				// 0.2 is below every existing theme's dimmest accent; anything
				// under it is unreadable rather than merely low-contrast.
				if d < 0.2 {
					t.Errorf("%v is %s on background %s — luminance delta %.2f is too low to read", tok, hex, th.Bg, d)
				}
			}
		})
	}
}
