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
}

// ThemeNames returns all available theme names.
var ThemeNames = []string{"default", "light", "dracula", "solarized", "monokai"}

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
	}
}
