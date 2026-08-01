package llamington

import (
	"os"
	"reflect"
	"strings"
	"testing"

	chromastyles "github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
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
			// THEME-7: every theme derives a surface background matching its
			// palette Bg, and a Surface style that paints that background — so a
			// light theme actually paints a light pane.
			if s.SurfaceBg == "" {
				t.Errorf("theme %q derives an empty SurfaceBg", name)
			} else if s.SurfaceBg != themeFor(name).Bg {
				t.Errorf("theme %q SurfaceBg = %q, want palette Bg %q", name, s.SurfaceBg, themeFor(name).Bg)
			}
			if bgHexString(s.Surface) != s.SurfaceBg {
				t.Errorf("theme %q Surface style background = %q, want SurfaceBg %q", name, bgHexString(s.Surface), s.SurfaceBg)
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

// TestPaintBackground verifies the surface painter prepends a background,
// re-asserts it after every reset (so styled lines stay backgrounded), and
// leaves no trailing open background. It is the core of THEME-7: making a light
// theme paint a light pane even across mid-line ANSI resets.
func TestPaintBackground(t *testing.T) {
	// Force a truecolor profile so hexToAnsiBackground emits 24-bit escapes
	// (the CI/test environment defaults to ASCII and would strip them).
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(termenv.Ascii)

	cases := []struct {
		name     string
		bg       string
		text     string
		wantSub  []string // substrings that must appear
		notWant  []string // substrings that must not appear
		trimSuff bool     // whether a trailing background is trimmed
	}{
		{
			name:    "plain text prefixed",
			bg:      "#ffffff",
			text:    "hello",
			wantSub: []string{"\x1b[48;2;255;255;255mhello"},
		},
		{
			name:    "styled text reasserts after reset",
			bg:      "#ffffff",
			text:    "\x1b[38;2;51;51;51mx\x1b[0my",
			wantSub: []string{"\x1b[48;2;255;255;255m", "\x1b[38;2;51;51;51mx\x1b[0m\x1b[48;2;255;255;255my"},
		},
		{
			name:     "empty bg returns unchanged",
			bg:       "",
			text:     "hello",
			trimSuff: true,
		},
		{
			name:     "empty text returns unchanged",
			bg:       "#ffffff",
			text:     "",
			trimSuff: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := paintBackground(c.bg, c.text)
			for _, sub := range c.wantSub {
				if !strings.Contains(got, sub) {
					t.Errorf("paintBackground(%q, %q) missing %q; got %q", c.bg, c.text, sub, got)
				}
			}
			for _, sub := range c.notWant {
				if strings.Contains(got, sub) {
					t.Errorf("paintBackground(%q, %q) unexpectedly contains %q; got %q", c.bg, c.text, sub, got)
				}
			}
			if c.trimSuff {
				if got != c.text {
					t.Errorf("paintBackground(%q, %q) = %q, want unchanged %q", c.bg, c.text, got, c.text)
				}
			}
		})
	}

	// The output must never end with an open background escape — the last thing
	// emitted should be a clean reset so the next frame starts fresh.
	for _, text := range []string{"plain", "\x1b[38;2;51;51;51mx\x1b[0m"} {
		got := paintBackground("#ffffff", text)
		if strings.HasSuffix(got, "\x1b[48;2;255;255;255m") {
			t.Errorf("paintBackground left a trailing open background: %q", got)
		}
	}
}

// TestLightThemeSurfaceIsLight confirms the "light" theme paints a bright
// surface (and the default a dark one), which is what actually makes /theme
// light visually light rather than just swapping foregrounds.
func TestLightThemeSurfaceIsLight(t *testing.T) {
	if got := GetTheme("light").SurfaceBg; got != "#FFFFFF" {
		t.Errorf("light theme SurfaceBg = %q, want #FFFFFF", got)
	}
	if got := GetTheme("default").SurfaceBg; got != "#1e1e1e" {
		t.Errorf("default theme SurfaceBg = %q, want #1e1e1e", got)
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
