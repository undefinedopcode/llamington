package llamington

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// SearchDialog is a transcript search overlay. Typing filters the committed
// messages; Enter jumps the viewport to the next match (wrapping past the
// bottom); Esc closes. It reuses each message's RenderY/RenderHeight hit-box
// (the same bookkeeping click-to-copy uses) to scroll the viewport so the
// matched message lands at the top of the visible area.
type SearchDialog struct {
	Input     textinput.Model
	Matches   []int // indices into m.messages that contain the query (case-insensitive)
	Cursor    int   // which match is current
	LastQuery string
}

func newSearchDialog() *SearchDialog {
	ti := textinput.New()
	ti.Placeholder = "search transcript…"
	ti.CharLimit = 0 // no cap; transcript text can be long
	ti.Focus()
	ti.Width = 40
	return &SearchDialog{Input: ti}
}

// runSearch collects indices of messages whose plain text contains the query
// (case-insensitive). Tool blocks and the banner are skipped: tool blocks own
// their own hit-boxes and the banner carries no user content.
func (m Model) runSearch(query string) []int {
	if query == "" {
		return nil
	}
	q := strings.ToLower(query)
	var hits []int
	for i := range m.messages {
		msg := &m.messages[i]
		if msg.Role == "tool" || msg.Role == "banner" {
			continue
		}
		if strings.Contains(strings.ToLower(messagePlainText(msg)), q) {
			hits = append(hits, i)
		}
	}
	return hits
}

// jumpToMatch scrolls the viewport so the current match is visible, landing
// the matched message's first line near the top of the viewport (clamped to
// the viewport's valid scroll range by SetYOffset). Returns true if the
// viewport was repositioned.
func (m *Model) jumpToMatch(matchIdx int) bool {
	if matchIdx < 0 || matchIdx >= len(m.messages) {
		return false
	}
	msg := &m.messages[matchIdx]
	if msg.RenderHeight <= 0 {
		return false
	}
	m.viewport.SetYOffset(msg.RenderY)
	return true
}

// Update handles search input. The textinput owns printable keys; the dialog
// intercepts Enter (next/first match), Esc (close), and Ctrl+S not applicable.
func (d *SearchDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.searchDialog = nil
		return m, m.listenForMessages()
	case tea.KeyEnter, tea.KeyDown:
		return d.step(m, +1)
	case tea.KeyUp:
		// Walking back through matches. Without this, overshooting the one you
		// wanted meant cycling forward through every remaining hit to get back
		// to it.
		return d.step(m, -1)
	case tea.KeyCtrlC:
		// Clear the input rather than cancel the prompt (search is its own mode).
		d.Input.SetValue("")
		d.Matches = nil
		d.Cursor = 0
		d.LastQuery = ""
		return m, m.listenForMessages()
	}
	// Printable keys and navigation: let the textinput handle them.
	var cmd tea.Cmd
	d.Input, cmd = d.Input.Update(msg)
	// Invalidate the match list when the query changes so Enter re-searches.
	if d.Input.Value() != d.LastQuery {
		d.Matches = nil
		d.Cursor = 0
	}
	return m, tea.Batch(cmd, m.listenForMessages())
}

// anchor pins the find bar to the bottom-left of the chat area. Centred — as
// every dialog was — it sat directly over the region jumpToMatch had just
// scrolled to, hiding the match it had found.
func (d *SearchDialog) anchor() dialogAnchor {
	return anchorBottomLeft
}

// step moves to the next (+1) or previous (-1) match, re-running the search
// first if the query has changed, and scrolls the transcript to it. The cursor
// wraps at both ends.
func (d *SearchDialog) step(m Model, delta int) (tea.Model, tea.Cmd) {
	query := d.Input.Value()
	if query != d.LastQuery {
		d.Matches = m.runSearch(query)
		d.Cursor = 0
		d.LastQuery = query
	} else if len(d.Matches) > 0 {
		d.Cursor = (d.Cursor + delta + len(d.Matches)) % len(d.Matches)
	}
	if len(d.Matches) == 0 {
		return m, m.listenForMessages()
	}
	m.jumpToMatch(d.Matches[d.Cursor])
	return m, m.listenForMessages()
}

func (d *SearchDialog) Render(m Model) string {
	var b strings.Builder
	b.WriteString(m.styles.DialogTitle.Render(" Search Transcript "))
	b.WriteString("\n\n")
	b.WriteString(d.Input.View())
	b.WriteString("\n\n")

	switch {
	case d.Input.Value() == "":
		b.WriteString(m.styles.OptionItem.Render("Type to search, ↑/↓ to walk matches, Esc to close"))
	case len(d.Matches) == 0:
		b.WriteString(m.styles.OptionItem.Render("No matches"))
	default:
		which := d.Cursor + 1
		b.WriteString(m.styles.OptionItem.Render(
			fmt.Sprintf("%d/%d matches — ↑/↓ to walk, Esc to close", which, len(d.Matches))))
	}

	return m.styles.DialogBox.Render(b.String())
}
