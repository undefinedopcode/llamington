package llamington

import "github.com/charmbracelet/lipgloss"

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

	// Tool calls - left border style
	ToolBorderPending   lipgloss.Style
	ToolBorderRunning   lipgloss.Style
	ToolBorderCompleted lipgloss.Style
	ToolBorderFailed    lipgloss.Style
	ToolNamePending     lipgloss.Style
	ToolNameRunning     lipgloss.Style
	ToolNameCompleted   lipgloss.Style
	ToolNameFailed      lipgloss.Style
	ToolSummary         lipgloss.Style
	ToolDetailText      lipgloss.Style
	ToolDiffAdd         lipgloss.Style
	ToolDiffRemove      lipgloss.Style
	ToolStderr          lipgloss.Style

	// Permission dialog
	DialogBox   lipgloss.Style
	DialogTitle lipgloss.Style
	OptionItem  lipgloss.Style
	SelectedOpt lipgloss.Style

	// Input area
	InputBox    lipgloss.Style
	StatusBar   lipgloss.Style
	ErrorStyle  lipgloss.Style
	ErrorBox    lipgloss.Style // Error messages with left border
}

// ThemeNames returns all available theme names.
var ThemeNames = []string{"default", "light", "dracula", "solarized", "monokai", "nord", "gruvbox", "tokyonight", "catppuccin", "onedark", "github"}

// IsLightTheme returns true if the theme name is a light background theme.
func IsLightTheme(name string) bool {
	return name == "light" || name == "solarized"
}

// GetTheme returns styles for the given theme name.
func GetTheme(name string) Styles {
	switch name {
	case "light":
		return lightTheme()
	case "dracula":
		return draculaTheme()
	case "solarized":
		return solarizedTheme()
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
	default:
		return DefaultStyles()
	}
}

// DefaultStyles returns the default dark theme.
func DefaultStyles() Styles {
	return Styles{
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#87CEEB")).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFFFFF")),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#98FB98")).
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

		// Tool calls with left border
		ToolBorderPending: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#666666")).
			PaddingLeft(1),
		ToolBorderRunning: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#666666")).
			PaddingLeft(1),
		ToolBorderCompleted: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#32CD32")).
			PaddingLeft(1),
		ToolBorderFailed: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#FF6B6B")).
			PaddingLeft(1),
		ToolNamePending: lipgloss.NewStyle().
			Background(lipgloss.Color("#666666")).
			Foreground(lipgloss.Color("#FFFFFF")).
			Padding(0, 1),
		ToolNameRunning: lipgloss.NewStyle().
			Background(lipgloss.Color("#666666")).
			Foreground(lipgloss.Color("#FFFFFF")).
			Padding(0, 1),
		ToolNameCompleted: lipgloss.NewStyle().
			Background(lipgloss.Color("#32CD32")).
			Foreground(lipgloss.Color("#000000")).
			Padding(0, 1),
		ToolNameFailed: lipgloss.NewStyle().
			Background(lipgloss.Color("#FF6B6B")).
			Foreground(lipgloss.Color("#FFFFFF")).
			Padding(0, 1),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#888888")),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#888888")),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#32CD32")),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF6B6B")),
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
	}
}

// lightTheme returns a light background theme.
func lightTheme() Styles {
	return Styles{
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#0066CC")).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#333333")),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#228B22")).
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

		ToolBorderPending: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#999999")).
			PaddingLeft(1),
		ToolBorderRunning: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#999999")).
			PaddingLeft(1),
		ToolBorderCompleted: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#228B22")).
			PaddingLeft(1),
		ToolBorderFailed: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color("#CC0000")).
			PaddingLeft(1),
		ToolNamePending: lipgloss.NewStyle().
			Background(lipgloss.Color("#999999")).
			Foreground(lipgloss.Color("#FFFFFF")).
			Padding(0, 1),
		ToolNameRunning: lipgloss.NewStyle().
			Background(lipgloss.Color("#999999")).
			Foreground(lipgloss.Color("#FFFFFF")).
			Padding(0, 1),
		ToolNameCompleted: lipgloss.NewStyle().
			Background(lipgloss.Color("#228B22")).
			Foreground(lipgloss.Color("#FFFFFF")).
			Padding(0, 1),
		ToolNameFailed: lipgloss.NewStyle().
			Background(lipgloss.Color("#CC0000")).
			Foreground(lipgloss.Color("#FFFFFF")).
			Padding(0, 1),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#666666")),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#666666")),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#228B22")),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#CC0000")),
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
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(cyan)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)).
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

		ToolBorderPending: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(comment)).
			PaddingLeft(1),
		ToolBorderRunning: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(orange)).
			PaddingLeft(1),
		ToolBorderCompleted: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(green)).
			PaddingLeft(1),
		ToolBorderFailed: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),
		ToolNamePending: lipgloss.NewStyle().
			Background(lipgloss.Color(comment)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ToolNameRunning: lipgloss.NewStyle().
			Background(lipgloss.Color(orange)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameCompleted: lipgloss.NewStyle().
			Background(lipgloss.Color(green)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameFailed: lipgloss.NewStyle().
			Background(lipgloss.Color(red)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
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
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base0)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)).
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

		ToolBorderPending: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(base01)).
			PaddingLeft(1),
		ToolBorderRunning: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(yellow)).
			PaddingLeft(1),
		ToolBorderCompleted: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(green)).
			PaddingLeft(1),
		ToolBorderFailed: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),
		ToolNamePending: lipgloss.NewStyle().
			Background(lipgloss.Color(base01)).
			Foreground(lipgloss.Color(base1)).
			Padding(0, 1),
		ToolNameRunning: lipgloss.NewStyle().
			Background(lipgloss.Color(yellow)).
			Foreground(lipgloss.Color(base03)).
			Padding(0, 1),
		ToolNameCompleted: lipgloss.NewStyle().
			Background(lipgloss.Color(green)).
			Foreground(lipgloss.Color(base03)).
			Padding(0, 1),
		ToolNameFailed: lipgloss.NewStyle().
			Background(lipgloss.Color(red)).
			Foreground(lipgloss.Color(base1)).
			Padding(0, 1),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base01)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(base01)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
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
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(cyan)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)).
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

		ToolBorderPending: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(comment)).
			PaddingLeft(1),
		ToolBorderRunning: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(orange)).
			PaddingLeft(1),
		ToolBorderCompleted: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(green)).
			PaddingLeft(1),
		ToolBorderFailed: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),
		ToolNamePending: lipgloss.NewStyle().
			Background(lipgloss.Color(comment)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ToolNameRunning: lipgloss.NewStyle().
			Background(lipgloss.Color(orange)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameCompleted: lipgloss.NewStyle().
			Background(lipgloss.Color(green)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameFailed: lipgloss.NewStyle().
			Background(lipgloss.Color(red)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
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
	aurora3 := "#a3be8c" // green

	return Styles{
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(frost1)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(snow2)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(aurora3)).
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

		ToolBorderPending: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(polar3)).
			PaddingLeft(1),
		ToolBorderRunning: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(frost0)).
			PaddingLeft(1),
		ToolBorderCompleted: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(aurora3)).
			PaddingLeft(1),
		ToolBorderFailed: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(aurora0)).
			PaddingLeft(1),
		ToolNamePending: lipgloss.NewStyle().
			Background(lipgloss.Color(polar3)).
			Foreground(lipgloss.Color(snow0)).
			Padding(0, 1),
		ToolNameRunning: lipgloss.NewStyle().
			Background(lipgloss.Color(frost0)).
			Foreground(lipgloss.Color(polar0)).
			Padding(0, 1),
		ToolNameCompleted: lipgloss.NewStyle().
			Background(lipgloss.Color(aurora3)).
			Foreground(lipgloss.Color(polar0)).
			Padding(0, 1),
		ToolNameFailed: lipgloss.NewStyle().
			Background(lipgloss.Color(aurora0)).
			Foreground(lipgloss.Color(snow2)).
			Padding(0, 1),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(polar3)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(polar3)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(aurora3)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(aurora0)),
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
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)).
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

		ToolBorderPending: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(gray)).
			PaddingLeft(1),
		ToolBorderRunning: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(orange)).
			PaddingLeft(1),
		ToolBorderCompleted: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(green)).
			PaddingLeft(1),
		ToolBorderFailed: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),
		ToolNamePending: lipgloss.NewStyle().
			Background(lipgloss.Color(gray)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ToolNameRunning: lipgloss.NewStyle().
			Background(lipgloss.Color(orange)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameCompleted: lipgloss.NewStyle().
			Background(lipgloss.Color(green)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameFailed: lipgloss.NewStyle().
			Background(lipgloss.Color(red)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(gray)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(gray)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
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
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(cyan)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)).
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

		ToolBorderPending: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(comment)).
			PaddingLeft(1),
		ToolBorderRunning: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(orange)).
			PaddingLeft(1),
		ToolBorderCompleted: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(green)).
			PaddingLeft(1),
		ToolBorderFailed: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),
		ToolNamePending: lipgloss.NewStyle().
			Background(lipgloss.Color(comment)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ToolNameRunning: lipgloss.NewStyle().
			Background(lipgloss.Color(orange)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameCompleted: lipgloss.NewStyle().
			Background(lipgloss.Color(green)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameFailed: lipgloss.NewStyle().
			Background(lipgloss.Color(red)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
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
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(text)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)).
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

		ToolBorderPending: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(surface1)).
			PaddingLeft(1),
		ToolBorderRunning: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(peach)).
			PaddingLeft(1),
		ToolBorderCompleted: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(green)).
			PaddingLeft(1),
		ToolBorderFailed: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),
		ToolNamePending: lipgloss.NewStyle().
			Background(lipgloss.Color(surface1)).
			Foreground(lipgloss.Color(text)).
			Padding(0, 1),
		ToolNameRunning: lipgloss.NewStyle().
			Background(lipgloss.Color(peach)).
			Foreground(lipgloss.Color(base)).
			Padding(0, 1),
		ToolNameCompleted: lipgloss.NewStyle().
			Background(lipgloss.Color(green)).
			Foreground(lipgloss.Color(base)).
			Padding(0, 1),
		ToolNameFailed: lipgloss.NewStyle().
			Background(lipgloss.Color(red)).
			Foreground(lipgloss.Color(base)).
			Padding(0, 1),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(subtext0)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(subtext0)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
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
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)).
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

		ToolBorderPending: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(comment)).
			PaddingLeft(1),
		ToolBorderRunning: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(orange)).
			PaddingLeft(1),
		ToolBorderCompleted: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(green)).
			PaddingLeft(1),
		ToolBorderFailed: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),
		ToolNamePending: lipgloss.NewStyle().
			Background(lipgloss.Color(comment)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ToolNameRunning: lipgloss.NewStyle().
			Background(lipgloss.Color(orange)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameCompleted: lipgloss.NewStyle().
			Background(lipgloss.Color(green)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameFailed: lipgloss.NewStyle().
			Background(lipgloss.Color(red)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(comment)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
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
		UserLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(blue)).
			Bold(true),
		UserMessage: lipgloss.NewStyle().
			Foreground(lipgloss.Color(fg)),
		AssistantLabel: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)).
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

		ToolBorderPending: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(muted)).
			PaddingLeft(1),
		ToolBorderRunning: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(orange)).
			PaddingLeft(1),
		ToolBorderCompleted: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(green)).
			PaddingLeft(1),
		ToolBorderFailed: lipgloss.NewStyle().
			Border(lipgloss.ThickBorder(), false, false, false, true).
			BorderForeground(lipgloss.Color(red)).
			PaddingLeft(1),
		ToolNamePending: lipgloss.NewStyle().
			Background(lipgloss.Color(muted)).
			Foreground(lipgloss.Color(fg)).
			Padding(0, 1),
		ToolNameRunning: lipgloss.NewStyle().
			Background(lipgloss.Color(orange)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameCompleted: lipgloss.NewStyle().
			Background(lipgloss.Color(green)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolNameFailed: lipgloss.NewStyle().
			Background(lipgloss.Color(red)).
			Foreground(lipgloss.Color(bg)).
			Padding(0, 1),
		ToolSummary: lipgloss.NewStyle().
			Foreground(lipgloss.Color(muted)),
		ToolDetailText: lipgloss.NewStyle().
			Foreground(lipgloss.Color(muted)),
		ToolDiffAdd: lipgloss.NewStyle().
			Foreground(lipgloss.Color(green)),
		ToolDiffRemove: lipgloss.NewStyle().
			Foreground(lipgloss.Color(red)),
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
	}
}
