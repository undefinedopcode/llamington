package llamington

import (
	"os"
	"reflect"
	"strings"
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

// TestLightThemeCoherence checks that every theme's IsLight flag agrees with
// the luminance of its own background (THEME-5). The flag is what glamour,
// chroma and the diff backgrounds branch on, so a theme that mislabels itself
// gets the wrong side of all three — the failure "solarized" was originally
// guarded against, being Solarized *Dark* despite the name.
//
// The expectation is derived from the palette rather than from a list of names
// so that adding a theme can't quietly opt out of the check.
func TestLightThemeCoherence(t *testing.T) {
	for _, name := range ThemeNames {
		want := isLightHex(themeFor(name).Bg)
		if got := IsLightTheme(name); got != want {
			t.Errorf("theme %q reports IsLight=%v but its background %s reads as %s",
				name, got, themeFor(name).Bg,
				map[bool]string{true: "light", false: "dark"}[want])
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
	if got := GetTheme("solarized-light").ChromaStyle; got != "solarized-light" {
		t.Errorf("solarized-light theme ChromaStyle = %q, want solarized-light", got)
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

// TestEveryThemeDerivesNonEmptyFields verifies BuildStyles produces non-empty
// foreground colors for the semantic style roles and non-empty derived diff
// gutter/background hex strings for every theme — so no palette leaves a
// consumer reading a zero-value style (THEME-1).
func TestEveryThemeDerivesNonEmptyFields(t *testing.T) {
	for _, name := range ThemeNames {
		s := GetTheme(name)
		checks := map[string]string{
			"UserLabel":        fgHexString(s.UserLabel),
			"AssistantLabel":   fgHexString(s.AssistantLabel),
			"ToolDiffAdd":      fgHexString(s.ToolDiffAdd),
			"ToolDiffRemove":   fgHexString(s.ToolDiffRemove),
			"StatusAccent":     fgHexString(s.StatusAccent),
			"InputPrompt":      fgHexString(s.InputPrompt),
			"InputText":        fgHexString(s.InputText),
			"InputPlaceholder": fgHexString(s.InputPlaceholder),
			"InputCursor":      fgHexString(s.InputCursor),
		}
		for role, hex := range checks {
			if hex == "" {
				t.Errorf("theme %q derives an empty %s foreground", name, role)
			}
		}
			diffStrings := map[string]string{
				"ToolDiffAddBg":          s.ToolDiffAddBg,
				"ToolDiffRemoveBg":       s.ToolDiffRemoveBg,
				"ToolDiffAddLineNum":     s.ToolDiffAddLineNum,
				"ToolDiffRemoveLineNum":  s.ToolDiffRemoveLineNum,
				"ToolDiffContextLineNum": s.ToolDiffContextLineNum,
			}
			for role, hex := range diffStrings {
				if len(hex) != 7 || hex[0] != '#' {
					t.Errorf("theme %q derives invalid %s = %q (want #rrggbb)", name, role, hex)
				}
			}
			// THEME-7: every theme derives a surface from its palette Bg/Fg, so
			// a light theme actually paints a light pane and unstyled text on
			// it stays legible instead of falling back to the terminal default.
			if want := (Surface{Fg: themeFor(name).Fg, Bg: themeFor(name).Bg}); s.Surface != want {
				t.Errorf("theme %q Surface = %+v, want %+v", name, s.Surface, want)
			}
			if s.Surface.Fg == "" || s.Surface.Bg == "" {
				t.Errorf("theme %q derives an incomplete Surface %+v", name, s.Surface)
			}
			if s.ChromaStyle == "" {
				t.Errorf("theme %q derives an empty ChromaStyle", name)
			}
	}
}

// TestBuildStylesDeterministic verifies BuildStyles is a pure function of its
// palette: identical input yields deeply-equal Styles across repeated calls, so
// applyTheme can be re-run on every /theme switch without hidden state.
func TestBuildStylesDeterministic(t *testing.T) {
	for _, name := range ThemeNames {
		th := themeFor(name)
		a := BuildStyles(th)
		b := BuildStyles(th)
		if !reflect.DeepEqual(a, b) {
			t.Errorf("BuildStyles(%q) is not deterministic", name)
		}
	}
}

// TestBlend checks the blend helper's endpoints, midpoint, clamping and
// graceful handling of unparseable input.
func TestBlend(t *testing.T) {
	cases := []struct {
		a, b string
		t    float64
		want string
	}{
		{"#000000", "#ffffff", 0, "#ffffff"}, // all b
		{"#000000", "#ffffff", 1, "#000000"}, // all a
		{"#000000", "#ffffff", 0.5, "#808080"},
		{"#20cd20", "#000000", 1, "#20cd20"},
		{"#ffffff", "#000000", 2, "#ffffff"},  // t clamps to 1
		{"#ffffff", "#000000", -1, "#000000"}, // t clamps to 0
		{"bad", "#123456", 0.5, "#123456"},    // a unparseable -> b
		{"#123456", "bad", 0.5, "#123456"},    // b unparseable -> a
	}
	for _, c := range cases {
		if got := blend(c.a, c.b, c.t); got != c.want {
			t.Errorf("blend(%q,%q,%v) = %q, want %q", c.a, c.b, c.t, got, c.want)
		}
	}
}

// TestDefaultThemeNameFallback verifies THEME-7: the terminal-background
// fallback only applies when the config theme is empty, and never overrides an
// explicit configured theme.
func TestDefaultThemeNameFallback(t *testing.T) {
	cases := []struct {
		configTheme string
		hasDark     bool
		want        string
	}{
		{"", true, "default"},
		{"", false, "light"},
		{"dracula", false, "dracula"}, // config wins over light terminal
		{"dracula", true, "dracula"},
		{"light", true, "light"}, // explicit light on dark terminal is honored
	}
	for _, c := range cases {
		if got := defaultThemeName(c.configTheme, c.hasDark); got != c.want {
			t.Errorf("defaultThemeName(%q, %v) = %q, want %q", c.configTheme, c.hasDark, got, c.want)
		}
	}
}

// TestLightThemeSurfaceIsLight confirms the "light" theme paints a bright
// surface with dark default text (and the default theme the reverse), which is
// what actually makes /theme light visually light rather than just swapping the
// foregrounds of the text that happens to be styled.
func TestLightThemeSurfaceIsLight(t *testing.T) {
	cases := map[string]Surface{
		"light":   {Fg: "#333333", Bg: "#FFFFFF"},
		"default": {Fg: "#FFFFFF", Bg: "#1e1e1e"},
	}
	for name, want := range cases {
		if got := GetTheme(name).Surface; got != want {
			t.Errorf("%q theme Surface = %+v, want %+v", name, got, want)
		}
	}
	for name := range cases {
		s := GetTheme(name).Surface
		if isLightHex(s.Fg) == isLightHex(s.Bg) {
			t.Errorf("%q theme surface has no contrast: fg %q and bg %q are both %v",
				name, s.Fg, s.Bg, map[bool]string{true: "light", false: "dark"}[isLightHex(s.Bg)])
		}
	}
}

// TestNoRawStyleConstructionOutsideStyles enforces THEME-1: lipgloss color and
// style construction (lipgloss.NewStyle( / lipgloss.Color(") must live in
// styles.go only, so every color the UI renders is a derived palette role. Any
// new offender must be fixed by adding a style role, not allowlisted here.
func TestNoRawStyleConstructionOutsideStyles(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	forbidden := []string{"lipgloss.NewStyle(", "lipgloss.Color(\""}
	// styles.go is the single sanctioned home for palette->style construction.
	allow := map[string]bool{"styles.go": true}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if allow[name] {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(data)
		for _, f := range forbidden {
			if strings.Contains(src, f) {
				t.Errorf("%s contains %q outside styles.go; add a style role instead", name, f)
			}
		}
	}
}
