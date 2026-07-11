package llamington

import (
	"testing"

	chromastyles "github.com/alecthomas/chroma/v2/styles"
)

// TestThemeChromaStylesRegistered verifies that every theme resolves to a
// chroma style name that actually exists in the chroma v2 registry. This is the
// seam that guards THEME-2: a typo or a chroma release dropping a style would
// otherwise silently degrade syntax highlighting to the fallback style.
func TestThemeChromaStylesRegistered(t *testing.T) {
	for _, name := range ThemeNames {
		s := GetTheme(name)
		if s.ChromaStyle == "" {
			t.Errorf("theme %q has an empty ChromaStyle", name)
			continue
		}
		if _, ok := chromastyles.Registry[s.ChromaStyle]; !ok {
			t.Errorf("theme %q references chroma style %q which is not registered", name, s.ChromaStyle)
		}
	}
}

// TestChromaStyleNameFallback verifies the validated fallback behaviour of
// chromaStyleName: unknown or empty names degrade to github (light) / monokai
// (dark), while known names pass through unchanged.
func TestChromaStyleNameFallback(t *testing.T) {
	cases := []struct {
		desired string
		isLight bool
		want    string
	}{
		{"dracula", false, "dracula"},
		{"github", true, "github"},
		{"does-not-exist", false, "monokai"},
		{"does-not-exist", true, "github"},
		{"", false, "monokai"},
		{"", true, "github"},
	}
	for _, c := range cases {
		if got := chromaStyleName(c.desired, c.isLight); got != c.want {
			t.Errorf("chromaStyleName(%q, %v) = %q, want %q", c.desired, c.isLight, got, c.want)
		}
	}
}

// TestLightThemeCoherence checks that IsLightTheme agrees with the actual
// palette: only "light" is a light-background theme. In particular "solarized"
// is Solarized Dark and must not be reported as light (THEME-5) — otherwise
// glamour, chroma and the diff backgrounds all pick the wrong side.
func TestLightThemeCoherence(t *testing.T) {
	for _, name := range ThemeNames {
		light := IsLightTheme(name)
		if name == "light" {
			if !light {
				t.Errorf("theme %q should be light", name)
			}
		} else if light {
			t.Errorf("theme %q should not be light", name)
		}
	}

	// A light theme should use a light chroma style; dark themes a dark one.
	// We assert the two known-light/dark anchors here.
	if got := GetTheme("light").ChromaStyle; got != "github" {
		t.Errorf("light theme ChromaStyle = %q, want github", got)
	}
	if got := GetTheme("solarized").ChromaStyle; got != "solarized-dark" {
		t.Errorf("solarized theme ChromaStyle = %q, want solarized-dark", got)
	}
}

// TestDerivedStylesPopulated verifies that GetTheme fills in the spinner and
// banner styles derived from the palette for every theme (THEME-4/THEME-6), so
// no consumer reads a zero-value style.
func TestDerivedStylesPopulated(t *testing.T) {
	for _, name := range ThemeNames {
		s := GetTheme(name)
		if fgHexString(s.Spinner) == "" {
			t.Errorf("theme %q has an unset Spinner foreground", name)
		}
		if fgHexString(s.BannerTitle) == "" {
			t.Errorf("theme %q has an unset BannerTitle foreground", name)
		}
		if fgHexString(s.BannerTip) == "" {
			t.Errorf("theme %q has an unset BannerTip foreground", name)
		}
	}
}
