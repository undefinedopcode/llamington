package llamington

import (
	chromastyles "github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/lipgloss"
)

// Styles holds all UI styles.
type Styles struct {
	// Chat area
	UserLabel      lipgloss.Style
	UserMessage    lipgloss.Style
	AssistantLabel lipgloss.Style
	AssistantMsg   lipgloss.Style
	SystemMessage  lipgloss.Style
	CommandOutput  lipgloss.Style

	// Dynamic reasoning RAG context (blue border)
	ReasoningBorder lipgloss.Style
	ReasoningLabel  lipgloss.Style
	ReasoningText   lipgloss.Style

	// Tool calls - horizontal accent line style
	ToolName               lipgloss.Style // Bright/bold tool name (all statuses)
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
	InputBox   lipgloss.Style
	StatusBar  lipgloss.Style
	ErrorStyle lipgloss.Style
	ErrorBox   lipgloss.Style // Error messages with left border

	// Status line (tool-header style)
	StatusAccent lipgloss.Style // Blue accent for hexagon, fill, gradient
	StatusLabel  lipgloss.Style // Bold white for connection label
	StatusInfo   lipgloss.Style // Dimmer for right-side info (model, branch, turns)

	// Spinner style (streaming activity indicator)
	Spinner lipgloss.Style

	// Startup banner (lamington logo + session info)
	BannerLogo    lipgloss.Style // ASCII art (chocolate cube)
	BannerTitle   lipgloss.Style // "Llamington" wordmark
	BannerVersion lipgloss.Style // version + muted labels
	BannerModel   lipgloss.Style // active model name
	BannerDir     lipgloss.Style // working directory
	BannerTip     lipgloss.Style // rotating tip line

	// ChromaStyle is the chroma syntax-highlighting style name for this theme
	// (used for both inline code fences via glamour and diff/code highlighting).
	// It must be a style registered in the chroma v2 styles registry; see
	// chromaStyleName for the validated fallback behaviour.
	ChromaStyle string
}

// ThemeNames returns all available theme names.
var ThemeNames = []string{"default", "light", "dracula", "solarized", "monokai", "nord", "gruvbox", "tokyonight", "catppuccin", "onedark", "github"}

// IsLightTheme returns true if the theme name is a light background theme.
// Note: "solarized" is Solarized *Dark* (base03 background), so it is a dark
// theme despite the name; only "light" is a light-background theme.
func IsLightTheme(name string) bool {
	return name == "light"
}

// GetTheme returns styles for the given theme name.
func GetTheme(name string) Styles {
	var s Styles
	switch name {
	case "light":
		s = lightTheme()
	case "dracula":
		s = draculaTheme()
	case "solarized":
		s = solarizedTheme()
	case "monokai":
		s = monokaiTheme()
	case "nord":
		s = nordTheme()
	case "gruvbox":
		s = gruvboxTheme()
	case "tokyonight":
		s = tokyonightTheme()
	case "catppuccin":
		s = catppuccinTheme()
	case "onedark":
		s = onedarkTheme()
	case "github":
		s = githubDarkTheme()
	default:
		s = DefaultStyles()
	}
	return withDerivedStyles(name, s)
}

// withDerivedStyles fills in the spinner and banner styles that are not written
// out per-theme, deriving their colors from the theme's existing semantic
// styles so a single palette drives every renderer. It also normalizes the
// ChromaStyle to a name that is actually registered in the chroma v2 registry.
func withDerivedStyles(name string, s Styles) Styles {
	s.ChromaStyle = chromaStyleName(s.ChromaStyle, IsLightTheme(name))

	// Spinner tracks the status accent (blue-ish in most palettes).
	s.Spinner = lipgloss.NewStyle().Foreground(s.StatusAccent.GetForeground())

	// Banner elements map onto existing palette slots:
	//   logo  -> assistant accent (warm brand color)
	//   title -> user accent (brand), bold
	//   info  -> muted summary color
	//   model -> reasoning/info accent
	//   dir   -> green
	//   tip   -> emphasis/highlight
	s.BannerLogo = lipgloss.NewStyle().Foreground(s.AssistantLabel.GetForeground())
	s.BannerTitle = lipgloss.NewStyle().Bold(true).Foreground(s.UserLabel.GetForeground())
	s.BannerVersion = lipgloss.NewStyle().Foreground(s.ToolSummary.GetForeground())
	s.BannerModel = lipgloss.NewStyle().Foreground(s.ReasoningText.GetForeground())
	s.BannerDir = lipgloss.NewStyle().Foreground(s.ToolAccentGreen.GetForeground())
	s.BannerTip = lipgloss.NewStyle().Foreground(s.ToolEmphasis.GetForeground())
	return s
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

// DefaultStyles returns the default dark theme.
func DefaultStyles() Styles {
	return Styles{
		ChromaStyle: "monokai",
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#87CEEB")).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFFFFF")),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFB347")).
			Bold(true),
		AssistantMsg: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#E0E0E0")),
		SystemMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#888888")).
			Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#555555")).
			PaddingLeft(1).
			Foreground(lipgloss.Color("#AAAAAA")),

		// Dynamic reasoning RAG context
		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#4169E1")). // Royal Blue
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color("#4169E1")).
			Foreground(lipgloss.Color("#FFFFFF")).
			Padding(0, 1),
		ReasoningText: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#87CEEB")), // Sky Blue

		// Tool calls with horizontal accent line
		ToolName: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFFFFF")).
			Bold(true),
		ToolAccentGray: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#666666")),
		ToolAccentGreen: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#32CD32")),
		ToolAccentRed: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF6B6B")),
		ToolEmphasis: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#AAAAAA")),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#888888")),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#888888")),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#32CD32")),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF6B6B")),
		ToolDiffAddBg:          "#2d4a2d",
		ToolDiffRemoveBg:       "#4a2d2d",
		ToolDiffAddLineNum:     "#7acc7a", // Light green for added line numbers
		ToolDiffRemoveLineNum:  "#cc7a7a", // Light red for removed line numbers
		ToolDiffContextLineNum: "#666666",
		ToolStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF6B6B")),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#874BFD")).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color("#874BFD")).
			Foreground(lipgloss.Color("#FFFFFF")).
			Padding(0, 1).
			Bold(true),
		OptionItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#CCCCCC")),
		SelectedOpt: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#555555")),

		InputBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color("#555555")),
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color("#333333")).
			Foreground(lipgloss.Color("#AAAAAA")).
			Padding(0, 1),
		ErrorStyle: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF6B6B")).
			Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#FF6B6B")).
			PaddingLeft(1),

		StatusAccent: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#4169E1")),
		StatusLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFFFFF")).
			Bold(true),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#888888")),
	}
}

// lightTheme returns a light background theme.
func lightTheme() Styles {
	return Styles{
		ChromaStyle: "github",
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#0066CC")).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#333333")),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#CC7A00")).
			Bold(true),
		AssistantMsg: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#444444")),
		SystemMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#666666")).
			Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#AAAAAA")).
			PaddingLeft(1).
			Foreground(lipgloss.Color("#555555")),

		// Dynamic reasoning RAG context
		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#0066CC")).
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color("#0066CC")).
			Foreground(lipgloss.Color("#FFFFFF")).
			Padding(0, 1),
		ReasoningText: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#0066CC")),

		ToolName: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#333333")).
			Bold(true),
		ToolAccentGray: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#999999")),
		ToolAccentGreen: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#228B22")),
		ToolAccentRed: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#CC0000")),
		ToolEmphasis: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#555555")),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#666666")),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#666666")),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#228B22")),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#CC0000")),
		ToolDiffAddBg:          "#e6ffec",
		ToolDiffRemoveBg:       "#ffebe9",
		ToolDiffAddLineNum:     "#1a6b1a", // Darker green for light theme
		ToolDiffRemoveLineNum:  "#8b1a1a", // Darker red for light theme
		ToolDiffContextLineNum: "#999999",
		ToolStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#CC0000")),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#6A5ACD")).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color("#6A5ACD")).
			Foreground(lipgloss.Color("#FFFFFF")).
			Padding(0, 1).
			Bold(true),
		OptionItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#444444")),
		SelectedOpt: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#6A5ACD")),

		InputBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color("#AAAAAA")),
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color("#E0E0E0")).
			Foreground(lipgloss.Color("#444444")).
			Padding(0, 1),
		ErrorStyle: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#CC0000")).
			Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#CC0000")).
			PaddingLeft(1),

		StatusAccent: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#0066CC")),
		StatusLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#333333")).
			Bold(true),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#666666")),
	}
}

// draculaTheme returns Dracula color scheme.
func draculaTheme() Styles {
	// Dracula colors
	bg := "#282a36"
	fg := "#f8f8f2"
	cyan := "#8be9fd"
	green := "#50fa7b"
	orange := "#ffb86c"
	pink := "#ff79c6"
	purple := "#bd93f9"
	red := "#ff5555"
	yellow := "#f1fa8c"
	comment := "#6272a4"
	_ = yellow // defined for palette completeness

	return Styles{
		ChromaStyle: "dracula",
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(cyan)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)).
			Bold(true),
		AssistantMsg: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SystemMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)).
			Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(comment)).
			PaddingLeft(1).
			Foreground(lipgloss.Color(fg)),

		// Dynamic reasoning RAG context
		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(cyan)).
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color(cyan)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ReasoningText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(cyan)),

		ToolName: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		ToolAccentGray: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolAccentGreen: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolAccentRed: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolEmphasis: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolDiffAddBg:          "#2d4a3d",
		ToolDiffRemoveBg:       "#4a2d3d",
		ToolDiffAddLineNum:     "#7acc7a",
		ToolDiffRemoveLineNum:  "#cc7a7a",
		ToolDiffContextLineNum: "#666666",
		ToolStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(purple)).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color(purple)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1).
			Bold(true),
		OptionItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SelectedOpt: lipgloss.NewStyle().
			Foreground(lipgloss.Color(bg)).
			Background(lipgloss.Color(pink)),

		InputBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color(comment)),
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color(comment)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ErrorStyle: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)).
			Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),

		StatusAccent: lipgloss.NewStyle().
			Foreground(lipgloss.Color(purple)),
		StatusLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
	}
}

// solarizedTheme returns Solarized Dark color scheme.
func solarizedTheme() Styles {
	// Solarized colors
	base03 := "#002b36"
	base01 := "#586e75"
	base0 := "#839496"
	base1 := "#93a1a1"
	yellow := "#b58900"
	orange := "#cb4b16"
	red := "#dc322f"
	magenta := "#d33682"
	violet := "#6c71c4"
	blue := "#268bd2"
	cyan := "#2aa198"
	green := "#859900"
	_, _, _ = orange, magenta, yellow // defined for palette completeness

	return Styles{
		ChromaStyle: "solarized-dark",
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base0)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(yellow)).
			Bold(true),
		AssistantMsg: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base0)),
		SystemMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base01)).
			Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(base01)).
			PaddingLeft(1).
			Foreground(lipgloss.Color(base1)),

		// Dynamic reasoning RAG context
		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(blue)).
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color(blue)).
			Foreground(lipgloss.Color(base03)).
			Padding(0, 1),
		ReasoningText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),

		ToolName: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base1)).
			Bold(true),
		ToolAccentGray: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base01)),
		ToolAccentGreen: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolAccentRed: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolEmphasis: lipgloss.NewStyle().
			Foreground(lipgloss.Color(yellow)),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base01)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base01)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		// Solarized is a DARK theme (base03 background): diff backgrounds are
		// dark tints derived from base02 (#073642), not light pastels.
		ToolDiffAddBg:          "#0a3d2a", // base02 nudged green
		ToolDiffRemoveBg:       "#3d1e28", // base02 nudged red
		ToolDiffAddLineNum:     "#7acc7a",
		ToolDiffRemoveLineNum:  "#cc7a7a",
		ToolDiffContextLineNum: "#666666",
		ToolStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(violet)).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color(violet)).
			Foreground(lipgloss.Color(base1)).
			Padding(0, 1).
			Bold(true),
		OptionItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base0)),
		SelectedOpt: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base03)).
			Background(lipgloss.Color(cyan)),

		InputBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color(base01)),
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color(base01)).
			Foreground(lipgloss.Color(base1)).
			Padding(0, 1),
		ErrorStyle: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)).
			Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),

		StatusAccent: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),
		StatusLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base1)).
			Bold(true),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base01)),
	}
}

// monokaiTheme returns Monokai color scheme.
func monokaiTheme() Styles {
	// Monokai colors
	bg := "#272822"
	fg := "#f8f8f2"
	comment := "#75715e"
	red := "#f92672"
	orange := "#fd971f"
	yellow := "#e6db74"
	green := "#a6e22e"
	cyan := "#66d9ef"
	purple := "#ae81ff"
	_ = yellow // defined for palette completeness

	return Styles{
		ChromaStyle: "monokai",
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(cyan)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)).
			Bold(true),
		AssistantMsg: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SystemMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)).
			Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(comment)).
			PaddingLeft(1).
			Foreground(lipgloss.Color(fg)),

		// Dynamic reasoning RAG context
		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(cyan)).
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color(cyan)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ReasoningText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(cyan)),

		ToolName: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		ToolAccentGray: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolAccentGreen: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolAccentRed: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolEmphasis: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolDiffAddBg:          "#3d5a3d",
		ToolDiffRemoveBg:       "#5a3d3d",
		ToolDiffAddLineNum:     "#7acc7a",
		ToolDiffRemoveLineNum:  "#cc7a7a",
		ToolDiffContextLineNum: "#666666",
		ToolStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(purple)).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color(purple)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1).
			Bold(true),
		OptionItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SelectedOpt: lipgloss.NewStyle().
			Foreground(lipgloss.Color(bg)).
			Background(lipgloss.Color(red)),

		InputBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color(comment)),
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color(comment)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ErrorStyle: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)).
			Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),

		StatusAccent: lipgloss.NewStyle().
			Foreground(lipgloss.Color(cyan)),
		StatusLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
	}
}

// nordTheme returns Nord color scheme.
func nordTheme() Styles {
	// Nord colors - arctic, north-bluish palette
	polar0 := "#2e3440"  // dark bg
	polar3 := "#4c566a"  // lighter bg/comments
	snow0 := "#d8dee9"   // main text
	snow2 := "#eceff4"   // bright text
	frost0 := "#8fbcbb"  // teal
	frost1 := "#88c0d0"  // light blue
	frost3 := "#5e81ac"  // dark blue
	aurora0 := "#bf616a" // red
	aurora2 := "#ebcb8b" // yellow
	aurora3 := "#a3be8c" // green

	return Styles{
		ChromaStyle: "nord",
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(frost1)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(snow2)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(aurora2)).
			Bold(true),
		AssistantMsg: lipgloss.NewStyle().
			Foreground(lipgloss.Color(snow0)),
		SystemMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(polar3)).
			Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(polar3)).
			PaddingLeft(1).
			Foreground(lipgloss.Color(snow0)),

		// Dynamic reasoning RAG context
		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(frost1)).
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color(frost1)).
			Foreground(lipgloss.Color(polar0)).
			Padding(0, 1),
		ReasoningText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(frost1)),

		ToolName: lipgloss.NewStyle().
			Foreground(lipgloss.Color(snow2)).
			Bold(true),
		ToolAccentGray: lipgloss.NewStyle().
			Foreground(lipgloss.Color(polar3)),
		ToolAccentGreen: lipgloss.NewStyle().
			Foreground(lipgloss.Color(aurora3)),
		ToolAccentRed: lipgloss.NewStyle().
			Foreground(lipgloss.Color(aurora0)),
		ToolEmphasis: lipgloss.NewStyle().
			Foreground(lipgloss.Color(frost0)),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(polar3)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(polar3)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(aurora3)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(aurora0)),
		ToolDiffAddBg:          "#3d5a4a",
		ToolDiffRemoveBg:       "#5a3d4a",
		ToolDiffAddLineNum:     "#7acc7a",
		ToolDiffRemoveLineNum:  "#cc7a7a",
		ToolDiffContextLineNum: "#666666",
		ToolStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color(aurora0)),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(frost3)).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color(frost3)).
			Foreground(lipgloss.Color(snow2)).
			Padding(0, 1).
			Bold(true),
		OptionItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color(snow0)),
		SelectedOpt: lipgloss.NewStyle().
			Foreground(lipgloss.Color(polar0)).
			Background(lipgloss.Color(frost1)),

		InputBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color(polar3)),
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color(polar3)).
			Foreground(lipgloss.Color(snow0)).
			Padding(0, 1),
		ErrorStyle: lipgloss.NewStyle().
			Foreground(lipgloss.Color(aurora0)).
			Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(aurora0)).
			PaddingLeft(1),

		StatusAccent: lipgloss.NewStyle().
			Foreground(lipgloss.Color(frost1)),
		StatusLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(snow2)).
			Bold(true),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color(polar3)),
	}
}

// gruvboxTheme returns Gruvbox Dark color scheme.
func gruvboxTheme() Styles {
	// Gruvbox dark colors
	bg := "#282828"
	fg := "#ebdbb2"
	gray := "#928374"
	red := "#fb4934"
	green := "#b8bb26"
	aqua := "#8ec07c"
	orange := "#fe8019"
	blue := "#83a598"

	return Styles{
		ChromaStyle: "gruvbox",
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)).
			Bold(true),
		AssistantMsg: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SystemMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(gray)).
			Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(gray)).
			PaddingLeft(1).
			Foreground(lipgloss.Color(fg)),

		// Dynamic reasoning RAG context
		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(blue)).
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color(blue)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ReasoningText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),

		ToolName: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		ToolAccentGray: lipgloss.NewStyle().
			Foreground(lipgloss.Color(gray)),
		ToolAccentGreen: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolAccentRed: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolEmphasis: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(gray)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(gray)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolDiffAddBg:          "#4a5a2d",
		ToolDiffRemoveBg:       "#5a2d2d",
		ToolDiffAddLineNum:     "#7acc7a",
		ToolDiffRemoveLineNum:  "#cc7a7a",
		ToolDiffContextLineNum: "#666666",
		ToolStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(aqua)).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color(aqua)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1).
			Bold(true),
		OptionItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SelectedOpt: lipgloss.NewStyle().
			Foreground(lipgloss.Color(bg)).
			Background(lipgloss.Color(orange)),

		InputBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color(gray)),
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color(gray)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ErrorStyle: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)).
			Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),

		StatusAccent: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),
		StatusLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color(gray)),
	}
}

// tokyonightTheme returns Tokyo Night color scheme.
func tokyonightTheme() Styles {
	// Tokyo Night colors
	bg := "#1a1b26"
	fg := "#c0caf5"
	comment := "#565f89"
	red := "#f7768e"
	orange := "#ff9e64"
	green := "#9ece6a"
	cyan := "#7dcfff"
	blue := "#7aa2f7"
	purple := "#bb9af7"

	return Styles{
		ChromaStyle: "tokyonight-night",
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(cyan)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)).
			Bold(true),
		AssistantMsg: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SystemMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)).
			Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(comment)).
			PaddingLeft(1).
			Foreground(lipgloss.Color(fg)),

		// Dynamic reasoning RAG context
		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(blue)).
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color(blue)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ReasoningText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),

		ToolName: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		ToolAccentGray: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolAccentGreen: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolAccentRed: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolEmphasis: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolDiffAddBg:          "#2d4a3d",
		ToolDiffRemoveBg:       "#4a2d3d",
		ToolDiffAddLineNum:     "#7acc7a",
		ToolDiffRemoveLineNum:  "#cc7a7a",
		ToolDiffContextLineNum: "#666666",
		ToolStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(blue)).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color(blue)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1).
			Bold(true),
		OptionItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SelectedOpt: lipgloss.NewStyle().
			Foreground(lipgloss.Color(bg)).
			Background(lipgloss.Color(purple)),

		InputBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color(comment)),
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color(comment)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ErrorStyle: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)).
			Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),

		StatusAccent: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),
		StatusLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
	}
}

// catppuccinTheme returns Catppuccin Mocha color scheme.
func catppuccinTheme() Styles {
	// Catppuccin Mocha colors
	base := "#1e1e2e"
	surface0 := "#313244"
	surface1 := "#45475a"
	text := "#cdd6f4"
	subtext0 := "#a6adc8"
	red := "#f38ba8"
	peach := "#fab387"
	green := "#a6e3a1"
	teal := "#94e2d5"
	blue := "#89b4fa"
	mauve := "#cba6f7"

	return Styles{
		ChromaStyle: "catppuccin-mocha",
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(text)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(peach)).
			Bold(true),
		AssistantMsg: lipgloss.NewStyle().
			Foreground(lipgloss.Color(text)),
		SystemMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(subtext0)).
			Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(surface1)).
			PaddingLeft(1).
			Foreground(lipgloss.Color(text)),

		// Dynamic reasoning RAG context
		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(blue)).
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color(blue)).
			Foreground(lipgloss.Color(base)).
			Padding(0, 1),
		ReasoningText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),

		ToolName: lipgloss.NewStyle().
			Foreground(lipgloss.Color(text)).
			Bold(true),
		ToolAccentGray: lipgloss.NewStyle().
			Foreground(lipgloss.Color(surface1)),
		ToolAccentGreen: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolAccentRed: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolEmphasis: lipgloss.NewStyle().
			Foreground(lipgloss.Color(peach)),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(subtext0)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(subtext0)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolDiffAddBg:          "#3d4a3d",
		ToolDiffRemoveBg:       "#4a3d3d",
		ToolDiffAddLineNum:     "#7acc7a",
		ToolDiffRemoveLineNum:  "#cc7a7a",
		ToolDiffContextLineNum: "#666666",
		ToolStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(mauve)).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color(mauve)).
			Foreground(lipgloss.Color(base)).
			Padding(0, 1).
			Bold(true),
		OptionItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color(text)),
		SelectedOpt: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base)).
			Background(lipgloss.Color(teal)),

		InputBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color(surface0)),
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color(surface0)).
			Foreground(lipgloss.Color(text)).
			Padding(0, 1),
		ErrorStyle: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)).
			Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),

		StatusAccent: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),
		StatusLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(text)).
			Bold(true),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color(subtext0)),
	}
}

// onedarkTheme returns One Dark color scheme (Atom).
func onedarkTheme() Styles {
	// One Dark colors
	bg := "#282c34"
	fg := "#abb2bf"
	comment := "#5c6370"
	red := "#e06c75"
	green := "#98c379"
	blue := "#61afef"
	purple := "#c678dd"
	cyan := "#56b6c2"
	orange := "#d19a66"

	return Styles{
		ChromaStyle: "onedark",
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)).
			Bold(true),
		AssistantMsg: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SystemMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)).
			Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(comment)).
			PaddingLeft(1).
			Foreground(lipgloss.Color(fg)),

		// Dynamic reasoning RAG context
		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(blue)).
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color(blue)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ReasoningText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),

		ToolName: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		ToolAccentGray: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolAccentGreen: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolAccentRed: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolEmphasis: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolDiffAddBg:          "#3d4a3d",
		ToolDiffRemoveBg:       "#4a3d3d",
		ToolDiffAddLineNum:     "#7acc7a",
		ToolDiffRemoveLineNum:  "#cc7a7a",
		ToolDiffContextLineNum: "#666666",
		ToolStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(purple)).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color(purple)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1).
			Bold(true),
		OptionItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SelectedOpt: lipgloss.NewStyle().
			Foreground(lipgloss.Color(bg)).
			Background(lipgloss.Color(cyan)),

		InputBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color(comment)),
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color(comment)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ErrorStyle: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)).
			Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),

		StatusAccent: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),
		StatusLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
	}
}

// githubDarkTheme returns GitHub Dark color scheme.
func githubDarkTheme() Styles {
	// GitHub Dark colors
	bg := "#0d1117"
	fg := "#c9d1d9"
	muted := "#8b949e"
	red := "#f85149"
	orange := "#d29922"
	green := "#3fb950"
	blue := "#58a6ff"
	purple := "#a371f7"

	return Styles{
		ChromaStyle: "github-dark",
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)).
			Bold(true),
		AssistantMsg: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SystemMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(muted)).
			Italic(true),
		CommandOutput: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(muted)).
			PaddingLeft(1).
			Foreground(lipgloss.Color(fg)),

		// Dynamic reasoning RAG context
		ReasoningBorder: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(blue)).
			PaddingLeft(1),
		ReasoningLabel: lipgloss.NewStyle().
			Background(lipgloss.Color(blue)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ReasoningText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),

		ToolName: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		ToolAccentGray: lipgloss.NewStyle().
			Foreground(lipgloss.Color(muted)),
		ToolAccentGreen: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolAccentRed: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolEmphasis: lipgloss.NewStyle().
			Foreground(lipgloss.Color(orange)),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(muted)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(muted)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
		ToolDiffAddBg:          "#2d4a2d",
		ToolDiffRemoveBg:       "#4a2d2d",
		ToolDiffAddLineNum:     "#7acc7a",
		ToolDiffRemoveLineNum:  "#cc7a7a",
		ToolDiffContextLineNum: "#666666",
		ToolStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),

		DialogBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(blue)).
			Padding(1, 2),
		DialogTitle: lipgloss.NewStyle().
			Background(lipgloss.Color(blue)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1).
			Bold(true),
		OptionItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		SelectedOpt: lipgloss.NewStyle().
			Foreground(lipgloss.Color(bg)).
			Background(lipgloss.Color(purple)),

		InputBox: lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color(muted)),
		StatusBar: lipgloss.NewStyle().
			Background(lipgloss.Color(muted)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ErrorStyle: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)).
			Bold(true),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),

		StatusAccent: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)),
		StatusLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)).
			Bold(true),
		StatusInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color(muted)),
	}
}
