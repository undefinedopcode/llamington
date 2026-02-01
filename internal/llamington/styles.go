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

// DefaultStyles returns the default style set.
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
