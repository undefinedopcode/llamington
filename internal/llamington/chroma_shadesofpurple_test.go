package llamington

import (
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
)

// TestShadesOfPurpleChromaStyleResolves guards against a silent fallback.
// TestThemeChromaStylesRegistered can't catch this one: it checks that the
// theme's *resolved* style name is registered, and if the registration below
// ever stopped happening, chromaStyleName would quietly hand back "monokai" —
// itself perfectly registered — leaving the theme with clashing green-and-pink
// code fences and every test still green. Assert the resolved name is the
// custom one.
func TestShadesOfPurpleChromaStyleResolves(t *testing.T) {
	if got := GetTheme("shadesofpurple").ChromaStyle; got != chromaShadesOfPurple {
		t.Fatalf("shadesofpurple resolved to chroma style %q, want %q — the custom style is not registered and the theme fell back", got, chromaShadesOfPurple)
	}
	if _, ok := chromastyles.Registry[chromaShadesOfPurple]; !ok {
		t.Fatalf("%q is not in the chroma registry", chromaShadesOfPurple)
	}
}

// TestShadesOfPurpleChromaMatchesPalette checks the syntax style and the UI
// palette agree where they overlap. They are declared in different files from
// the same source theme, so a hex edited in one and not the other would leave
// fenced code sitting on a background a shade off from the surface around it.
func TestShadesOfPurpleChromaMatchesPalette(t *testing.T) {
	th := shadesOfPurpleTheme()
	style := chromastyles.Get(chromaShadesOfPurple)

	bg := style.Get(chroma.Background)
	if got := strings.ToLower(bg.Background.String()); got != th.Bg {
		t.Errorf("chroma background = %s, want the palette Bg %s", got, th.Bg)
	}
	if got := strings.ToLower(bg.Colour.String()); got != th.Fg {
		t.Errorf("chroma foreground = %s, want the palette Fg %s", got, th.Fg)
	}

	// Slots the palette and the syntax style deliberately share.
	shared := []struct {
		name    string
		token   chroma.TokenType
		palette string
	}{
		{"comment/Purple", chroma.Comment, th.Purple},
		{"string/Green", chroma.LiteralString, th.Green},
		{"function/Warm", chroma.NameFunction, th.Warm},
		{"variable/Accent", chroma.NameVariable, th.Accent},
		{"error/Red", chroma.Error, th.Red},
		{"linenumber/Muted", chroma.LineNumbers, th.Muted},
	}
	for _, c := range shared {
		if got := strings.ToLower(style.Get(c.token).Colour.String()); got != c.palette {
			t.Errorf("%s: chroma has %s, palette has %s", c.name, got, c.palette)
		}
	}
}

// TestShadesOfPurpleIsDark pins the two properties the rest of the UI derives
// from: a dark surface (so glamour picks its dark markdown style and
// contrastText resolves badges the right way round) and a Bg/Fg pair with real
// contrast.
func TestShadesOfPurpleIsDark(t *testing.T) {
	if IsLightTheme("shadesofpurple") {
		t.Error("shadesofpurple reports as a light theme")
	}
	s := GetTheme("shadesofpurple").Surface
	if isLightHex(s.Bg) {
		t.Errorf("surface background %s reads as light", s.Bg)
	}
	if !isLightHex(s.Fg) {
		t.Errorf("surface foreground %s reads as dark on a dark background", s.Fg)
	}
}
