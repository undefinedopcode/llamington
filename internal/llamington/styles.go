package llamington

import (
	"fmt"
	"strings"

	chromastyles "github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/lipgloss"
)

// Theme is a pure color palette. Every renderer (lipgloss, glamour, chroma and
// the diff ANSI gutters) derives its colors from these slots via BuildStyles,
// so a theme is described once here rather than as ~30 hand-copied lipgloss
// styles. Adding a theme means filling in this struct, not restyling the UI.
type Theme struct {
	Name        string // theme identifier (matches ThemeNames)
	IsLight     bool   // true for light-background terminals
	ChromaStyle string // chroma v2 syntax style name (see chromaStyleName)

	Bg        string // terminal background (contrast reference for badges)
	Fg        string // primary foreground text
	Muted     string // secondary text: system messages, tool summaries, info
	Subtle    string // faint gray: borders, gray tool accent, context gutters
	Accent    string // primary cool accent: user, reasoning, status, links
	Warm      string // warm accent: assistant label, emphasis, headings
	Green     string // additions, success
	Red       string // removals, errors
	Purple    string // dialog border / title accent
	Selection string // selected-option background
}

// ThemeNames returns all available theme names.
var ThemeNames = []string{"default", "light", "dracula", "solarized", "solarized-light", "monokai", "nord", "gruvbox", "tokyonight", "catppuccin", "onedark", "github", "shadesofpurple", "seoul256", "seoul256-light", "turbo", "gelato"}

// themeFor returns the palette for the given theme name, falling back to the
// default dark palette for unknown names.
func themeFor(name string) Theme {
	switch name {
	case "light":
		return lightTheme()
	case "dracula":
		return draculaTheme()
	case "solarized":
		return solarizedTheme()
	case "solarized-light":
		return solarizedLightTheme()
	case "monokai":
		return monokaiTheme()
	case "nord":
		return nordTheme()
	case "gruvbox":
		return gruvboxTheme()
	case "tokyonight":
		return tokyonightTheme()
	case "catppuccin":
		return catppuccinTheme()
	case "onedark":
		return onedarkTheme()
	case "github":
		return githubDarkTheme()
	case "shadesofpurple":
		return shadesOfPurpleTheme()
	case "seoul256":
		return seoul256Theme()
	case "seoul256-light":
		return seoul256LightTheme()
	case "turbo":
		return turboTheme()
	case "gelato":
		return gelatoTheme()
	default:
		return defaultTheme()
	}
}

// IsLightTheme reports whether the named theme has a light background.
func IsLightTheme(name string) bool {
	return themeFor(name).IsLight
}

// defaultThemeName resolves the theme to use at startup. An explicit config
// theme always wins (so terminal detection never fights a user's choice); with
// no configured theme it picks "default" on a dark terminal and "light" on a
// light one. hasDark is lipgloss.HasDarkBackground(), injected for testability.
func defaultThemeName(configTheme string, hasDark bool) string {
	if configTheme != "" {
		return configTheme
	}
	if hasDark {
		return "default"
	}
	return "light"
}

// detectDefaultTheme resolves the startup theme name. It only queries the
// terminal background (via lipgloss.HasDarkBackground) when the config leaves
// the theme unset, so an explicit configured theme is never overridden.
func detectDefaultTheme(configTheme string) string {
	if configTheme != "" {
		return configTheme
	}
	return defaultThemeName(configTheme, lipgloss.HasDarkBackground())
}

// GetTheme returns the derived style set for the given theme name.
func GetTheme(name string) Styles {
	return BuildStyles(themeFor(name))
}

// chromaStyleName validates a desired chroma style name against the chroma v2
// registry and falls back to a sensible default (github for light themes,
// monokai for dark) when the requested style is unavailable. This keeps syntax
// highlighting coherent even if a chroma release drops a style we reference.
func chromaStyleName(desired string, isLight bool) string {
	if desired != "" {
		if _, ok := chromastyles.Registry[desired]; ok {
			return desired
		}
	}
	if isLight {
		return "github"
	}
	return "monokai"
}

// --- palette definitions (one ~15-line declaration per theme) ---------------

func defaultTheme() Theme {
	return Theme{
		Name: "default", IsLight: false, ChromaStyle: "monokai",
		Bg: "#1e1e1e", Fg: "#FFFFFF", Muted: "#888888", Subtle: "#666666",
		Accent: "#87CEEB", Warm: "#FFB347", Green: "#32CD32", Red: "#FF6B6B",
		Purple: "#874BFD", Selection: "#555555",
	}
}

func lightTheme() Theme {
	return Theme{
		Name: "light", IsLight: true, ChromaStyle: "github",
		Bg: "#FFFFFF", Fg: "#333333", Muted: "#666666", Subtle: "#999999",
		Accent: "#0066CC", Warm: "#CC7A00", Green: "#228B22", Red: "#CC0000",
		Purple: "#6A5ACD", Selection: "#6A5ACD",
	}
}

func draculaTheme() Theme {
	return Theme{
		Name: "dracula", IsLight: false, ChromaStyle: "dracula",
		Bg: "#282a36", Fg: "#f8f8f2", Muted: "#6272a4", Subtle: "#6272a4",
		Accent: "#8be9fd", Warm: "#ffb86c", Green: "#50fa7b", Red: "#ff5555",
		Purple: "#bd93f9", Selection: "#ff79c6",
	}
}

func solarizedTheme() Theme {
	// Solarized Dark (base03 background) — a dark theme despite the name.
	return Theme{
		Name: "solarized", IsLight: false, ChromaStyle: "solarized-dark",
		Bg: "#002b36", Fg: "#839496", Muted: "#586e75", Subtle: "#586e75",
		Accent: "#268bd2", Warm: "#b58900", Green: "#859900", Red: "#dc322f",
		Purple: "#6c71c4", Selection: "#2aa198",
	}
}

// solarizedLightTheme is Ethan Schoonover's Solarized Light: the same scheme as
// solarizedTheme seen from the other side. Solarized is one palette with a
// symmetric mono ramp (base03<->base3, base02<->base2, base01<->base1,
// base00<->base0), so the light variant is the dark one with that ramp inverted
// and the accent hues left exactly as they are — they were picked to hold
// against either background, which is the scheme's whole premise.
//
//	Bg      base3  the cream page
//	Fg      base00 body text, mirroring dark's base0
//	Muted   base1  comments and secondary content, per Solarized's own
//	               light-mode guidance
//	Subtle  base1  as in the dark variant, structure shares the secondary tone
//	               rather than taking its own step: the next rung down (base2)
//	               is a background highlight and would leave borders invisible
//
// The accents are byte-identical to solarizedTheme. Muted lands near 2.5:1 on
// this background, which reads faint but is the scheme working as intended —
// the dark variant's base01-on-base03 sits at much the same ratio.
func solarizedLightTheme() Theme {
	return Theme{
		Name: "solarized-light", IsLight: true, ChromaStyle: "solarized-light",
		Bg: "#fdf6e3", Fg: "#657b83", Muted: "#93a1a1", Subtle: "#93a1a1",
		Accent: "#268bd2", Warm: "#b58900", Green: "#859900", Red: "#dc322f",
		Purple: "#6c71c4", Selection: "#2aa198",
	}
}

func monokaiTheme() Theme {
	return Theme{
		Name: "monokai", IsLight: false, ChromaStyle: "monokai",
		Bg: "#272822", Fg: "#f8f8f2", Muted: "#75715e", Subtle: "#75715e",
		Accent: "#66d9ef", Warm: "#fd971f", Green: "#a6e22e", Red: "#f92672",
		Purple: "#ae81ff", Selection: "#f92672",
	}
}

func nordTheme() Theme {
	return Theme{
		Name: "nord", IsLight: false, ChromaStyle: "nord",
		Bg: "#2e3440", Fg: "#eceff4", Muted: "#4c566a", Subtle: "#4c566a",
		Accent: "#88c0d0", Warm: "#ebcb8b", Green: "#a3be8c", Red: "#bf616a",
		Purple: "#5e81ac", Selection: "#88c0d0",
	}
}

func gruvboxTheme() Theme {
	return Theme{
		Name: "gruvbox", IsLight: false, ChromaStyle: "gruvbox",
		Bg: "#282828", Fg: "#ebdbb2", Muted: "#928374", Subtle: "#928374",
		Accent: "#83a598", Warm: "#fe8019", Green: "#b8bb26", Red: "#fb4934",
		Purple: "#8ec07c", Selection: "#fe8019",
	}
}

func tokyonightTheme() Theme {
	return Theme{
		Name: "tokyonight", IsLight: false, ChromaStyle: "tokyonight-night",
		Bg: "#1a1b26", Fg: "#c0caf5", Muted: "#565f89", Subtle: "#565f89",
		Accent: "#7dcfff", Warm: "#ff9e64", Green: "#9ece6a", Red: "#f7768e",
		Purple: "#7aa2f7", Selection: "#bb9af7",
	}
}

func catppuccinTheme() Theme {
	// Catppuccin Mocha.
	return Theme{
		Name: "catppuccin", IsLight: false, ChromaStyle: "catppuccin-mocha",
		Bg: "#1e1e2e", Fg: "#cdd6f4", Muted: "#a6adc8", Subtle: "#45475a",
		Accent: "#89b4fa", Warm: "#fab387", Green: "#a6e3a1", Red: "#f38ba8",
		Purple: "#cba6f7", Selection: "#94e2d5",
	}
}

func onedarkTheme() Theme {
	return Theme{
		Name: "onedark", IsLight: false, ChromaStyle: "onedark",
		Bg: "#282c34", Fg: "#abb2bf", Muted: "#5c6370", Subtle: "#5c6370",
		Accent: "#61afef", Warm: "#d19a66", Green: "#98c379", Red: "#e06c75",
		Purple: "#c678dd", Selection: "#56b6c2",
	}
}

func githubDarkTheme() Theme {
	return Theme{
		Name: "github", IsLight: false, ChromaStyle: "github-dark",
		Bg: "#0d1117", Fg: "#c9d1d9", Muted: "#8b949e", Subtle: "#8b949e",
		Accent: "#58a6ff", Warm: "#d29922", Green: "#3fb950", Red: "#f85149",
		Purple: "#58a6ff", Selection: "#a371f7",
	}
}

// shadesOfPurpleTheme is Ahmad Awais' Shades of Purple (VS Code), a deep indigo
// background with high-saturation accents. The palette slots map to the
// theme's own workbench and token colors:
//
//	Bg      editor.background
//	Fg      editor.foreground
//	Muted   editorLineNumber.foreground — the theme's secondary-text lavender
//	Accent  the variable/parameter cyan
//	Warm    the signature gold, used for functions and the cursor
//	Green   strings
//	Red     invalid/error
//	Purple  comments — vivid enough to carry dialog borders and titles
//
// Selection reuses the gold: Shades of Purple highlights with it (cursor,
// badges), and contrastText resolves dark-on-gold for selected options.
//
// Unlike most themes, this one has no stock chroma style to point at, so
// chroma_styles.go registers one built from this palette.
func shadesOfPurpleTheme() Theme {
	return Theme{
		Name: "shadesofpurple", IsLight: false, ChromaStyle: chromaShadesOfPurple,
		Bg: "#2d2b55", Fg: "#ffffff", Muted: "#a599e9", Subtle: "#a599e9",
		Accent: "#9effff", Warm: "#fad000", Green: "#a5ff90", Red: "#ec3a37",
		Purple: "#b362ff", Selection: "#fad000",
	}
}

// seoul256Theme is junegunn's seoul256 (vim) at its default dark background.
// seoul256 is a 256-color scheme, so its palette is a set of xterm indices
// rather than free hex values; each slot below notes the index it resolves
// from. The scheme's character is low contrast and slightly desaturated —
// deliberately so — which is why Muted and Subtle sit closer to the foreground
// here than in the higher-contrast themes.
//
//	Bg 237  Fg 252  Muted 246  Subtle 242
//	Accent 110 (blue)   Warm 179 (gold)     Green 107
//	Red 168 (the signature pink-red)        Purple 176
//
// Selection is 109, the scheme's cyan; contrastText resolves dark-on-cyan.
func seoul256Theme() Theme {
	return Theme{
		Name: "seoul256", IsLight: false, ChromaStyle: chromaSeoul256,
		Bg: "#3a3a3a", Fg: "#d0d0d0", Muted: "#949494", Subtle: "#6c6c6c",
		Accent: "#87afd7", Warm: "#d7af5f", Green: "#87af5f", Red: "#d75f87",
		Purple: "#d787d7", Selection: "#87afaf",
	}
}

// seoul256LightTheme is seoul256's light background (bg 253). The accents are
// the same hues as the dark variant taken several steps darker down the xterm
// cube, so they hold up against a light surface.
//
//	Bg 253  Fg 239  Muted 243  Subtle 245
//	Accent 24 (blue)    Warm 130 (burnt orange)   Green 65
//	Red 125             Purple 96                 Selection 66
func seoul256LightTheme() Theme {
	return Theme{
		Name: "seoul256-light", IsLight: true, ChromaStyle: chromaSeoul256Light,
		Bg: "#dadada", Fg: "#4e4e4e", Muted: "#767676", Subtle: "#8a8a8a",
		Accent: "#005f87", Warm: "#af5f00", Green: "#5f875f", Red: "#af005f",
		Purple: "#875f87", Selection: "#5f8787",
	}
}

// turboTheme is the Borland Turbo Pascal / Turbo C++ IDE: yellow on blue, drawn
// entirely from the EGA/CGA 16-color palette those DOS IDEs were limited to.
// Nothing here is a modern approximation — every slot is one of the sixteen.
//
//	Bg      blue (1)          the editor's field of blue
//	Fg      yellow (14)       Turbo Pascal's editor text, the thing everyone
//	                          pictures when they think of this IDE
//	Muted   light gray (7)    comments, and the color the IDE drew its own
//	                          chrome in
//	Subtle  light blue (9)    structural lines, which on a blue field read as
//	                          dim rather than gray
//	Accent  light cyan (11)   menu hotkeys and highlights
//	Warm    white (15)        reserved words, the IDE's emphasis
//
// Purple carries dialog borders and titles, so it is light gray: a light-gray
// frame with blue text is the Borland dialog. Selection is dark cyan (3), the
// menu highlight bar, which contrastText resolves to yellow-on-cyan.
func turboTheme() Theme {
	return Theme{
		Name: "turbo", IsLight: false, ChromaStyle: chromaTurbo,
		Bg: "#0000aa", Fg: "#ffff55", Muted: "#aaaaaa", Subtle: "#5555ff",
		Accent: "#55ffff", Warm: "#ffffff", Green: "#55ff55", Red: "#ff5555",
		Purple: "#aaaaaa", Selection: "#00aaaa",
	}
}

// gelatoTheme is Sudeep Batra's Gelato Pastello (VS Code), a warm off-white
// background with pastel accents — the only light theme here that isn't a
// neutral gray. The slots map to the theme's workbench and token colors:
//
//	Bg      editor.background, warmed toward peach: the VS Code original
//	        (#fff9f5) is only a few percent off white, and a terminal cell
//	        painted with it reads as plain white next to the surrounding
//	        chrome, so the tint is deepened until the warmth is visible
//	Fg      editor.foreground
//	Muted   the comment brown, also roughly sideBar.foreground
//	Subtle  editorLineNumber.foreground — the palest thing the theme still
//	        draws structure with, so borders and gutters stay faint
//	Accent  the function blue
//	Warm    strings/terminal.ansiYellow, the signature gelato orange
//	Green   entity.name.type, a mint that doubles as terminal.ansiGreen
//	Red     the raspberry the theme leans on for keywords and errors
//	Purple  constant.numeric — carries dialog borders and titles, and tints
//	        the dialog background to lavender against the cream surface
//
// Selection reuses the raspberry: activityBarBadge is exactly that fill with
// white text, so it is the theme's own idea of "selected", and contrastText
// resolves cream-on-raspberry to match.
//
// Being pastel on cream, no stock chroma style comes close — a light style
// with a white background would show every code fence as a rectangle floating
// on the surface — so chroma_styles.go registers one built from this palette.
func gelatoTheme() Theme {
	return Theme{
		Name: "gelato", IsLight: true, ChromaStyle: chromaGelato,
		Bg: "#ffefe3", Fg: "#2b2b2b", Muted: "#9d8b81", Subtle: "#c8b8af",
		Accent: "#5370d9", Warm: "#e8834a", Green: "#3fbf99", Red: "#d94f70",
		Purple: "#ad6fcf", Selection: "#d94f70",
	}
}

// --- style derivation -------------------------------------------------------

// Surface is the app-wide default foreground/background pair, as raw hex
// colors. It is kept as hex rather than a lipgloss style because the painter
// hand-assembles ANSI to survive the mid-line resets lipgloss, glamour and
// chroma all emit — a lipgloss style can only wrap a string, it can't reassert
// itself after a reset that appears inside one.
//
// Fg matters as much as Bg: text written without a style (dialog key hints, the
// command picker's filter line) carries no foreground of its own and falls back
// to the terminal's default, which on a dark terminal is near-white and so
// vanishes against a light theme's painted background.
type Surface struct {
	Fg string
	Bg string
}

// Styles holds all UI styles derived from a Theme. Its exported shape is stable
// so consumers across the package can read named roles without knowing the
// palette. Every field is produced by BuildStyles.
type Styles struct {
	// Palette is the theme this style set was derived from. Renderers that
	// need raw hex rather than a lipgloss.Style — the gradient fills, the
	// context meter — read it from here instead of calling themeFor again,
	// which could hand back a different theme than the styles came from.
	Palette Theme

	// App-wide default colors. View() paints them over every line of the
	// composed frame (see surface.go), so a theme's Bg/Fg are what the terminal
	// actually shows wherever content doesn't set its own — which is what makes
	// a light theme render light instead of only swapping the foregrounds of
	// the text that happens to be styled.
	Surface Surface

	// DialogSurface is the same pair for content drawn inside a dialog box,
	// whose background is tinted toward the dialog border rather than left at
	// the app surface. DialogBox carries it as a lipgloss background, which is
	// enough for content that sets no colors of its own — but a lipgloss style
	// can only wrap a string, so content that emits its own resets (the
	// artifact reader's glamour output) punches back to the app surface
	// mid-box. Such a renderer paints with this instead (see paintLine).
	DialogSurface Surface

	// Chat area
	UserLabel      lipgloss.Style
	UserMessage    lipgloss.Style
	AssistantLabel lipgloss.Style
	SystemMessage  lipgloss.Style
	CommandOutput  lipgloss.Style

	// Dynamic reasoning RAG context (accent border)
	ReasoningBorder lipgloss.Style
	ReasoningLabel  lipgloss.Style
	ReasoningText   lipgloss.Style

	// Tool calls - horizontal accent line style
	ToolName               lipgloss.Style // Bright/bold tool name (all statuses)
	ToolNameHover          lipgloss.Style // Tool name under the mouse pointer
	ToolAccentGray         lipgloss.Style // Gray accent for pending/running
	ToolAccentGreen        lipgloss.Style // Green accent for completed
	ToolAccentRed          lipgloss.Style // Red accent for failed
	ToolEmphasis           lipgloss.Style // Highlight for plan/todo in-progress items
	ToolSummary            lipgloss.Style
	ToolDetailText         lipgloss.Style
	ToolDiffAdd            lipgloss.Style
	ToolDiffRemove         lipgloss.Style
	ToolDiffAddBg          string // Hex color for diff add background (for syntax highlighting)
	ToolDiffRemoveBg       string // Hex color for diff remove background (for syntax highlighting)
	ToolDiffAddLineNum     string // Hex color for diff add line number foreground
	ToolDiffRemoveLineNum  string // Hex color for diff remove line number foreground
	ToolDiffContextLineNum string // Hex color for diff context (equal) line number foreground
	ToolStderr             lipgloss.Style

	// Permission dialog
	DialogBox   lipgloss.Style
	DialogTitle lipgloss.Style
	OptionItem  lipgloss.Style
	SelectedOpt lipgloss.Style

	// Input area
	ErrorStyle lipgloss.Style
	ErrorBox   lipgloss.Style // Error messages with left border

	// Status line (tool-header style)
	StatusAccent lipgloss.Style // Accent for hexagon, fill, gradient
	StatusLabel  lipgloss.Style // Bold text for connection label
	StatusInfo   lipgloss.Style // Dimmer for right-side info (model, branch, turns)

	// Textarea (input) styles derived from the palette (THEME-8)
	InputPrompt      lipgloss.Style // prompt gutter
	InputText        lipgloss.Style // typed text
	InputPlaceholder lipgloss.Style // placeholder text
	InputCursor      lipgloss.Style // block cursor

	// Spinner style (streaming activity indicator)
	Spinner lipgloss.Style

	// Startup banner (lamington logo + session info)
	BannerLogo    lipgloss.Style // ASCII art (chocolate cube)
	BannerTitle   lipgloss.Style // "Llamington" wordmark
	BannerVersion lipgloss.Style // version + muted labels
	BannerModel   lipgloss.Style // active model name
	BannerDir     lipgloss.Style // working directory
	BannerTip     lipgloss.Style // rotating tip line
	BannerBox     lipgloss.Style // layout box around the banner

	// Mascot is the derived style table the banner mascot's half-block
	// renderer indexes: one fg+bg pair per (top, bottom) sub-pixel class
	// pair, in the class order of mascot.go (none, coat, fleck, eye, mouth,
	// cheek). It is built once per BuildStyles so renderBanner never
	// constructs a raw style at render time. The class colors are fixed
	// brand hexes (see mascot.go) — the mascot does not restyle with
	// /theme; only transparency resolves to the theme surface.
	Mascot [6][6]lipgloss.Style

	// ChromaStyle is the chroma syntax-highlighting style name for this theme
	// (used for both inline code fences via glamour and diff/code highlighting).
	// It is always a name registered in the chroma v2 styles registry; see
	// chromaStyleName for the validated fallback behaviour.
	ChromaStyle string

	// Plan styling (the plan dialog mirrors the webui's PlanPanel). Step-status
	// icons reuse the same semantic colors as the tool blocks so the transcript
	// and the plan agree.
	PlanTitle       lipgloss.Style // plan title line
	PlanProgress    lipgloss.Style // progress bar fill + "done/total" label
	PlanStepDone    lipgloss.Style // completed/skipped step title (muted)
	PlanStepActive  lipgloss.Style // in-progress step title (warm, bold)
	PlanStepPending lipgloss.Style // pending step title (foreground)
	PlanDesc        lipgloss.Style // step description (muted, dim)
}

// fg is a small constructor for a foreground-only style. It lives in styles.go
// so BuildStyles is the single place that touches lipgloss color primitives.
func fg(hex string) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(lipgloss.Color(hex))
}

// mascotPairStyles builds the mascot's per-cell style table: for each
// (top, bottom) sub-pixel class pair it returns the half-block cell style —
// foreground = the upper sub-pixel's color, background = the lower one's.
// Class colors are the fixed brand hexes from mascot.go (chocolate coat,
// cream coconut, dark face, rosy cheeks) so the mascot looks like a
// lamington on every theme; only transparency falls back to the surface
// background so cut-outs show the chat surface. Kept next to the other
// constructors in styles.go so the raw lipgloss construction stays inside
// the sanctioned file.
func mascotPairStyles(s Surface) [6][6]lipgloss.Style {
	colorHex := func(c mascotClass) string {
		switch c {
		case mascotCoat:
			return mascotCoatHex
		case mascotFleck:
			return mascotFleckHex
		case mascotEye, mascotMouth:
			return mascotFaceHex
		case mascotCheek:
			return mascotCheekHex
		default:
			return s.Bg
		}
	}
	var table [6][6]lipgloss.Style
	for top := range 6 {
		for bottom := range 6 {
			table[top][bottom] = lipgloss.NewStyle().
				Foreground(lipgloss.Color(colorHex(mascotClass(top)))).
				Background(lipgloss.Color(colorHex(mascotClass(bottom))))
		}
	}
	return table
}

// BuildStyles derives the full style set from a palette. This is the single
// place where UI roles map to palette slots: change a role's color here, not in
// eleven theme copies. Diff backgrounds and line-number gutters are blended
// from the semantic colors rather than hand-tuned per theme, killing the
// copy-paste drift the old per-theme constants suffered from.
func BuildStyles(t Theme) Styles {
	chroma := chromaStyleName(t.ChromaStyle, t.IsLight)
	dialogBg := blend(t.Purple, t.Bg, dialogTintWeight)

	s := Styles{
		ChromaStyle: chroma,
		Palette:     t,

		// The whole app paints these so a light theme is actually light
		// (THEME-7). Styled roles on top keep their own palette colors; this is
		// only what shows through where they don't.
		Surface:       Surface{Fg: t.Fg, Bg: t.Bg},
		DialogSurface: Surface{Fg: t.Fg, Bg: dialogBg},

		UserLabel: fg(t.Accent).Bold(true),
		// User messages get a solid left border (like the input box's thick
		// "┃" strip) in the accent color, plus a subtle accent-tinted
		// background so they read as a distinct block. The tint is the same
		// 0.25 blend toward the theme background that the diff tints use.
		UserMessage: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(t.Accent)).
			Background(lipgloss.Color(blend(t.Accent, t.Bg, 0.25))).
			PaddingLeft(1).
			Foreground(lipgloss.Color(t.Fg)),
		AssistantLabel: fg(t.Warm).Bold(true),
		SystemMessage:  fg(t.Muted).Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(t.Subtle)).
			PaddingLeft(1).
			Foreground(lipgloss.Color(t.Muted)),

		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(t.Accent)).
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color(t.Accent)).
			Foreground(lipgloss.Color(contrastText(t.Accent, t))).
			Padding(0, 1),
		ReasoningText: fg(t.Accent),

		ToolName: fg(t.Fg).Bold(true),
		// Hovering a tool header underlines its name. Nothing else in the
		// transcript signalled that these headers are clickable, so the
		// click-to-expand affordance was invisible unless you already knew
		// about it. Underline rather than a color change: the header's colors
		// already carry the tool's status and must keep meaning that.
		ToolNameHover:   fg(t.Fg).Bold(true).Underline(true),
		ToolAccentGray:  fg(t.Subtle),
		ToolAccentGreen: fg(t.Green),
		ToolAccentRed:   fg(t.Red),
		ToolEmphasis:    fg(t.Warm),
		ToolSummary:     fg(t.Muted),
		ToolDetailText:  fg(t.Muted),
		ToolDiffAdd:     fg(t.Green),
		ToolDiffRemove:  fg(t.Red),
		// Diff backgrounds are dark/light tints of the semantic color blended
		// toward the theme background; gutters are the semantic color lightened
		// toward the foreground for legibility on the tinted background.
		ToolDiffAddBg:          blend(t.Green, t.Bg, 0.25),
		ToolDiffRemoveBg:       blend(t.Red, t.Bg, 0.25),
		ToolDiffAddLineNum:     blend(t.Green, t.Fg, 0.65),
		ToolDiffRemoveLineNum:  blend(t.Red, t.Fg, 0.65),
		ToolDiffContextLineNum: t.Subtle,
		ToolStderr:             fg(t.Red),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(t.Purple)).
			Background(lipgloss.Color(dialogBg)).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color(t.Purple)).
			Foreground(lipgloss.Color(contrastText(t.Purple, t))).
			Padding(0, 1).
			Bold(true),
		OptionItem: fg(t.Fg),
		SelectedOpt: lipgloss.NewStyle().
			Background(lipgloss.Color(t.Selection)).
			Foreground(lipgloss.Color(contrastText(t.Selection, t))),

		ErrorStyle: fg(t.Red).Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(t.Red)).
			PaddingLeft(1),

		StatusAccent: fg(t.Accent),
		StatusLabel:  fg(t.Fg).Bold(true),
		StatusInfo:   fg(t.Muted),

		// Textarea styles (THEME-8b).
		InputPrompt:      fg(t.Accent),
		InputText:        fg(t.Fg),
		InputPlaceholder: fg(t.Muted),
		InputCursor:      fg(t.Accent),

		// Spinner tracks the primary accent.
		Spinner: fg(t.Accent),

		// Banner slots map onto palette colors.
		BannerLogo:    fg(t.Warm),
		BannerTitle:   fg(t.Accent).Bold(true),
		BannerVersion: fg(t.Muted),
		BannerModel:   fg(t.Accent),
		BannerDir:     fg(t.Green),
		BannerTip:     fg(t.Warm),
		BannerBox:     lipgloss.NewStyle().Padding(0, 1),

		Mascot: mascotPairStyles(Surface{Fg: t.Fg, Bg: t.Bg}),

		// Plan dialog. Step titles reuse the semantic tool colors: done steps
		// fade to muted, the active step takes the warm accent + bold (matching
		// ToolEmphasis), and pending steps stay foreground so they read as "to
		// do".
		PlanTitle:       fg(t.Fg).Bold(true),
		PlanProgress:    fg(t.Accent),
		PlanStepDone:    fg(t.Muted),
		PlanStepActive:  fg(t.Warm).Bold(true),
		PlanStepPending: fg(t.Fg),
		PlanDesc:        fg(t.Subtle),
	}
	return s
}

// --- gradient fills ---------------------------------------------------------

// gradientRun renders n cells of ch fading from one hex color to another.
//
// The status row and every tool header draw a rule between their label and
// their right-hand info, and a flat single-color run of it reads as filler.
// Fading the rule out as it travels away from the label makes it read as
// deliberate instead, and lets it hand off cleanly to the "░▒▓█" block that
// terminates the row.
//
// The run is emitted as raw SGR sequences with a single trailing reset rather
// than as n lipgloss styles. A per-cell lipgloss style would close with a
// reset after every character, and paintFrame re-asserts the whole surface
// after each full reset — so a 60-cell rule would carry 60 copies of the
// surface escape. Consecutive identical sequences are collapsed, which is what
// makes this degrade sensibly on a 16- or 256-color terminal: neighbouring
// steps quantise to the same color and emit nothing extra.
//
// Returns an unstyled run when the terminal profile has no color to give.
func gradientRun(ch string, n int, from, to string) string {
	if n <= 0 {
		return ""
	}
	if hexToAnsiForeground(from) == "" {
		return strings.Repeat(ch, n)
	}

	var b strings.Builder
	prev := ""
	for i := 0; i < n; i++ {
		t := 0.0
		if n > 1 {
			t = float64(i) / float64(n-1)
		}
		// blend(a, b, t) is a*t + b*(1-t), so this walks from `from` at i=0
		// to `to` at i=n-1.
		seq := hexToAnsiForeground(blend(to, from, t))
		if seq != prev {
			b.WriteString(seq)
			prev = seq
		}
		b.WriteString(ch)
	}
	b.WriteString("\x1b[0m")
	return b.String()
}

// fillFadeWeight is how much of the source color survives at the far end of a
// gradient rule: the run fades to a 30/70 mix of the accent and the theme
// background. Fading the whole way to the background would make the rule
// vanish mid-row and read as a rendering fault rather than as a taper.
const fillFadeWeight = 0.30

// fillRun draws a header rule of n cells in the given accent, fading away from
// the label it follows.
func (s Styles) fillRun(n int, accent string) string {
	return gradientRun("┄", n, accent, blend(accent, s.Palette.Bg, fillFadeWeight))
}

// --- color math helpers -----------------------------------------------------

// dialogTintWeight is how strongly the dialog box background is tinted toward
// the theme's dialog border (Purple) color. Kept small so the background reads
// as a subtle tint rather than a solid fill, while still echoing the border.
const dialogTintWeight = 0.12

// blend linearly mixes color a into color b by weight t (0..1): the result is
// a*t + b*(1-t). Used to derive diff tints and gutters from palette slots so a
// theme never hand-writes them. On unparseable input it returns whichever
// operand parsed, or a if neither did.
func blend(a, b string, t float64) string {
	ar, ag, ab := parseHexColor(a)
	br, bg, bb := parseHexColor(b)
	switch {
	case ar < 0 && br < 0:
		return a
	case ar < 0:
		return b
	case br < 0:
		return a
	}
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	mix := func(x, y int) int {
		v := float64(x)*t + float64(y)*(1-t)
		n := int(v + 0.5)
		if n < 0 {
			n = 0
		} else if n > 255 {
			n = 255
		}
		return n
	}
	return fmt.Sprintf("#%02x%02x%02x", mix(ar, br), mix(ag, bg), mix(ab, bb))
}

// relLuminance returns a perceptual luminance in 0..1 for a hex color, or 0 if
// it cannot be parsed.
func relLuminance(hex string) float64 {
	r, g, b := parseHexColor(hex)
	if r < 0 {
		return 0
	}
	return (0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)) / 255
}

// isLightHex reports whether a color reads as light (luminance above the mid).
func isLightHex(hex string) bool {
	return relLuminance(hex) > 0.5
}

// contrastText picks the palette color (Bg or Fg) that best contrasts with a
// badge background, so themed badges (reasoning label, dialog title, selected
// option) stay legible whether the fill is a light pastel or a dark slate.
func contrastText(bg string, t Theme) string {
	if isLightHex(bg) {
		// Light fill: use the darker of Bg/Fg.
		if relLuminance(t.Bg) <= relLuminance(t.Fg) {
			return t.Bg
		}
		return t.Fg
	}
	// Dark fill: use the lighter of Bg/Fg.
	if relLuminance(t.Bg) >= relLuminance(t.Fg) {
		return t.Bg
	}
	return t.Fg
}
