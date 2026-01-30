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

	// Tool calls
	ToolPending   lipgloss.Style
	ToolRunning   lipgloss.Style
	ToolCompleted lipgloss.Style
	ToolFailed    lipgloss.Style
	ToolBox       lipgloss.Style
	ToolBoxFailed lipgloss.Style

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

		ToolPending: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFD700")),
		ToolRunning: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#00BFFF")),
		ToolCompleted: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#32CD32")),
		ToolFailed: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF6B6B")),
		ToolBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#555555")).
			Padding(0, 1),
		ToolBoxFailed: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#FF6B6B")).
			Padding(0, 1),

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
