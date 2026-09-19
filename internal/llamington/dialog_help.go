package llamington

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/reflow/wordwrap"
)

// The keyboard and mouse cheatsheet.
//
// Most of what the TUI can do was undiscoverable. /help listed the slash
// commands and nothing else, so Ctrl+U/Ctrl+D, Ctrl+F, Ctrl+P, Alt+Enter, the
// "!" shell prefix and every mouse interaction existed only in the rotating
// startup tip — which shows one of them, once, at random. This is the place
// that lists them all.

// helpEntry is one row of the cheatsheet: a key or gesture and what it does.
type helpEntry struct {
	Keys string
	What string
}

// helpSection groups entries under a heading.
type helpSection struct {
	Title   string
	Entries []helpEntry
}

// helpSections is the cheatsheet's content, grouped the way someone looking
// for a binding would think about it rather than by which file implements it.
var helpSections = []helpSection{
	{"Writing", []helpEntry{
		{"Enter", "Send the message"},
		{"Alt+Enter", "Insert a newline (Shift+Enter is unreliable across terminals)"},
		{"↑ / ↓", "Walk back through what you have sent"},
		{"/", "Open the command picker (on an empty prompt)"},
		{"!command", "Run a shell command locally; its output is sent on as context"},
		{"Ctrl+V", "Paste an image from the clipboard"},
	}},
	{"Reading the transcript", []helpEntry{
		{"PgUp / PgDn", "Scroll a page"},
		{"Ctrl+U / Ctrl+D", "Scroll half a page"},
		{"Ctrl+↑ / Ctrl+↓", "Jump to the previous or next message"},
		{"Home / End", "Jump to the top or bottom"},
		{"Ctrl+F", "Search the transcript; ↑/↓ walk the matches"},
		{"Tab", "Expand or collapse the last tool block"},
		{"Shift+Tab", "Expand or collapse every tool block"},
	}},
	{"Mouse", []helpEntry{
		{"Click a tool header", "Expand or collapse it"},
		{"Click a code block", "Copy just the code"},
		{"Click a message", "Copy the whole message"},
		{"Drag across the chat", "Copy the selected text (wrapped lines rejoin)"},
		{"Click the model name", "Switch model"},
		{"Click the plan count", "Open the plan dialog"},
		{"Click a task or wf count", "Open that list"},
		{"Wheel", "Scroll the chat"},
		{"/mouse", "Turn reporting off to select text natively (Shift+drag also works)"},
	}},
	{"Session", []helpEntry{
		{"Ctrl+O", "Switch model"},
		{"F2  /  Ctrl+G", "Open settings (/settings does the same)"},
		{"Ctrl+P", "Open or close the plan dialog"},
		{"Ctrl+C", "Cancel the response in flight (it does not quit)"},
		{"Esc", "Close a dialog"},
		{"?  /  F1", "This help"},
	}},
}

// HelpDialog is the scrollable cheatsheet overlay.
type HelpDialog struct {
	ScrollOffset int
	// Commands is the live slash-command list, appended as a final section so
	// the cheatsheet covers what /help used to print.
	Commands []helpEntry
}

// showHelpDialog opens the cheatsheet, capturing the currently available slash
// commands (which vary with the connection and the agent) as a final section.
func (m *Model) showHelpDialog() {
	var cmds []helpEntry
	for _, c := range m.commands {
		name := "/" + c.Name
		if c.Args != "" {
			name += " " + c.Args
		}
		cmds = append(cmds, helpEntry{Keys: name, What: c.Description})
	}
	m.helpDialog = &HelpDialog{Commands: cmds}
}

// lines assembles the full cheatsheet as plain rows, before any windowing.
// Building it as a flat list keeps the scroll arithmetic to one dimension.
func (d *HelpDialog) lines(m Model, width int) []string {
	sections := helpSections
	if len(d.Commands) > 0 {
		sections = append(append([]helpSection{}, sections...),
			helpSection{"Commands", d.Commands})
	}

	// The key column is measured per section rather than once across the whole
	// sheet. Sharing one column sounds tidier, but the Commands section's
	// entries ("/add-tool <name>") are far longer than any gesture label, so a
	// single column let them dictate the indent for "Enter" and "Tab" too and
	// pushed every description on the sheet toward the right edge.
	//
	// Widths are display columns, not bytes: "Ctrl+↑ / Ctrl+↓" is 19 bytes but
	// occupies 15 cells, and measuring it with len() used to reserve four
	// columns that nothing was ever drawn into.
	var out []string
	for i, sec := range sections {
		if i > 0 {
			out = append(out, "")
		}
		out = append(out, m.styles.ToolName.Render(sec.Title))

		keyWidth := 0
		for _, e := range sec.Entries {
			if w := lipgloss.Width(e.Keys); w > keyWidth {
				keyWidth = w
			}
		}

		for _, e := range sec.Entries {
			for _, l := range helpRows(m, e, keyWidth, width) {
				out = append(out, m.styles.ToolSummary.Render(l))
			}
		}
	}
	return out
}

// helpRows lays one entry out as a key column and a description, wrapping the
// description onto continuation lines indented under itself.
//
// The description used to be hard-truncated to the box width, which is what
// made the sheet close to useless: "Insert a newline (Shift+Enter is
// unreliable across terminals)" is the entire reason that binding needs
// explaining, and it was cut to "Insert a newl". Worse, the cut was a byte
// slice over a string containing multi-byte runes, so a description trimmed
// mid-rune rendered as a replacement character.
func helpRows(m Model, e helpEntry, keyWidth, width int) []string {
	const gutter = 2 // leading indent, matching the section headings
	const gap = 2    // between the key column and the description

	pad := func(s string, to int) string {
		if n := to - lipgloss.Width(s); n > 0 {
			return s + strings.Repeat(" ", n)
		}
		return s
	}

	indent := strings.Repeat(" ", gutter)
	key := indent + pad(e.Keys, keyWidth) + strings.Repeat(" ", gap)

	descWidth := width - lipgloss.Width(key)
	// A terminal narrow enough to leave no usable description column falls
	// back to a single truncated line; wrapping into two or three cells would
	// be less readable than an ellipsis.
	if width <= 0 || descWidth < 12 {
		row := key + e.What
		if width > 0 && lipgloss.Width(row) > width {
			row = ansi.Truncate(row, width, "…")
		}
		return []string{row}
	}

	var rows []string
	hang := strings.Repeat(" ", lipgloss.Width(key))
	for i, l := range strings.Split(wordwrap.String(e.What, descWidth), "\n") {
		if i == 0 {
			rows = append(rows, key+l)
			continue
		}
		rows = append(rows, hang+l)
	}
	return rows
}

// Update handles scrolling and closing.
func (d *HelpDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// The window height the render will use, so a page step matches a screen.
	// The width has to match Render's too: descriptions wrap, so a different
	// width yields a different line count and the end of the sheet would sit
	// past the scroll limit, unreachable.
	page := m.dialogListCapacity(6)
	maxScroll := len(d.lines(m, m.dialogContentWidthCapped(dialogReferenceCap))) - page
	if maxScroll < 0 {
		maxScroll = 0
	}

	clamp := func(v int) int {
		if v < 0 {
			return 0
		}
		if v > maxScroll {
			return maxScroll
		}
		return v
	}

	switch msg.Type {
	case tea.KeyEsc, tea.KeyEnter:
		m.helpDialog = nil
	case tea.KeyUp:
		d.ScrollOffset = clamp(d.ScrollOffset - 1)
	case tea.KeyDown:
		d.ScrollOffset = clamp(d.ScrollOffset + 1)
	case tea.KeyPgUp:
		d.ScrollOffset = clamp(d.ScrollOffset - page)
	case tea.KeyPgDown:
		d.ScrollOffset = clamp(d.ScrollOffset + page)
	case tea.KeyHome:
		d.ScrollOffset = 0
	case tea.KeyEnd:
		d.ScrollOffset = maxScroll
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "k":
			d.ScrollOffset = clamp(d.ScrollOffset - 1)
		case "j":
			d.ScrollOffset = clamp(d.ScrollOffset + 1)
		case "q", "?":
			m.helpDialog = nil
		}
	}
	return m, m.listenForMessages()
}

func (d *HelpDialog) Render(m Model) string {
	cw := m.dialogContentWidthCapped(dialogReferenceCap)
	all := d.lines(m, cw)

	// Body rows: title, blank, blank, hints, plus a row each for the scroll
	// affordances.
	page := m.dialogListCapacity(6)
	start := d.ScrollOffset
	if start > len(all)-page {
		start = len(all) - page
	}
	if start < 0 {
		start = 0
	}
	end := start + page
	if end > len(all) {
		end = len(all)
	}

	var b strings.Builder
	b.WriteString(m.styles.DialogTitle.Render(" Keys & Gestures "))
	b.WriteString("\n\n")

	if start > 0 {
		b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("  ↑ %d more", start)))
		b.WriteString("\n")
	}
	for _, l := range all[start:end] {
		b.WriteString(l)
		b.WriteString("\n")
	}
	if end < len(all) {
		b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("  ↓ %d more", len(all)-end)))
		b.WriteString("\n")
	}

	b.WriteString("\n" + m.styles.ToolSummary.Render("[↑/↓] Scroll  [Esc] Close"))
	return m.styles.DialogBox.Width(m.dialogBoxWidthCapped(dialogReferenceCap)).Render(b.String())
}

// scrollBy implements scrollable: the wheel scrolls the cheatsheet.
func (d *HelpDialog) scrollBy(m Model, delta int) bool {
	rows := len(d.lines(m, m.dialogContentWidthCapped(dialogReferenceCap)))
	maxScroll := rows - m.dialogListCapacity(6)
	if maxScroll < 0 {
		maxScroll = 0
	}
	d.ScrollOffset = clampScroll(d.ScrollOffset+delta, maxScroll)
	return true
}
