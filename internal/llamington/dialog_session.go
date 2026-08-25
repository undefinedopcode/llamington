package llamington

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/transcript"
)

// SessionDialog state for the session resume picker.
type SessionDialog struct {
	Sessions []SessionItem // Available sessions
	Selected int           // Currently selected index
}

// SessionItem represents a session in the resume picker.
type SessionItem struct {
	ID        string
	Path      string
	StartTime time.Time
	Preview   string
}

// SessionsLoadedMsg is sent when sessions are loaded.
type SessionsLoadedMsg struct {
	Sessions []SessionItem
	Err      error
}

// showSessionDialog loads sessions and shows the picker.
func (m *Model) showSessionDialog() tea.Cmd {
	currentSessionID := m.sessionID // Capture for closure
	cwd := m.cwd
	transcriptDir := m.config.TranscriptDir
	if transcriptDir == "" {
		transcriptDir = config.DefaultConfig().TranscriptDir
	}
	return func() tea.Msg {
		sessions, err := transcript.ListSessions(transcriptDir, cwd)
		if err != nil {
			return SessionsLoadedMsg{Err: err}
		}

		// Filter out current session
		var items []SessionItem
		for _, s := range sessions {
			if s.ID == currentSessionID {
				continue // Skip current session
			}
			items = append(items, SessionItem{
				ID:        s.ID,
				Path:      s.Path,
				StartTime: s.StartTime,
				Preview:   s.Preview,
			})
		}
		return SessionsLoadedMsg{Sessions: items}
	}
}

// Update handles input in the session picker.
func (d *SessionDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyUp:
		if d.Selected > 0 {
			d.Selected--
		}
	case tea.KeyDown:
		if d.Selected < len(d.Sessions)-1 {
			d.Selected++
		}
	case tea.KeyEnter:
		return d.activate(m)
	case tea.KeyEsc:
		m.sessionDialog = nil
	}
	return m, m.listenForMessages()
}

// activate resumes the selected session. Shared by Enter and by a mouse click
// on the row.
func (d *SessionDialog) activate(m Model) (tea.Model, tea.Cmd) {
	if len(d.Sessions) == 0 {
		m.sessionDialog = nil
		return m, m.listenForMessages()
	}
	selected := d.Sessions[clampIndex(d.Selected, len(d.Sessions))]
	m.sessionDialog = nil
	return m, m.loadSession(selected.Path)
}

// listCursor reports the picker's list state. Header rows: title, blank. Body
// rows add the trailing blank and hint row plus both scroll affordances.
func (d *SessionDialog) listCursor() listCursor {
	return listCursor{
		Total:      len(d.Sessions),
		Selected:   d.Selected,
		HeaderRows: 2,
		BodyRows:   6,
	}
}

func (d *SessionDialog) moveTo(idx int) {
	d.Selected = clampIndex(idx, len(d.Sessions))
}

// SessionLoadedMsg is sent when a session transcript is loaded.
type SessionLoadedMsg struct {
	Messages []transcript.ConversationMessage
	Err      error
}

// loadSession loads conversation from a transcript file.
func (m *Model) loadSession(path string) tea.Cmd {
	return func() tea.Msg {
		messages, err := transcript.LoadConversation(path)
		return SessionLoadedMsg{Messages: messages, Err: err}
	}
}

func (d *SessionDialog) Render(m Model) string {
	var b strings.Builder

	b.WriteString(m.styles.DialogTitle.Render(" Resume Session "))
	b.WriteString("\n\n")

	// Window the list around the cursor. The old render capped at a fixed 10
	// with a static "... and N more" footer, so sessions past the tenth could
	// be selected but never displayed — the cursor moved off the bottom of a
	// window that never scrolled. The window comes from listCursor so the
	// mouse hit-test resolves rows against exactly what is drawn here.
	w := m.listWindowOf(d.listCursor())
	b.WriteString(m.renderMoreAbove(w))

	for i := w.Start; i < w.End; i++ {
		sess := d.Sessions[i]

		// Format time
		timeStr := sess.StartTime.Format("Jan 02 15:04")

		// Build line
		preview := sess.Preview
		if preview == "" {
			preview = "(empty session)"
		}
		line := fmt.Sprintf("%s  %s", timeStr, preview)

		// Truncate if too long
		maxWidth := 60
		if len(line) > maxWidth {
			line = line[:maxWidth-3] + "..."
		}

		b.WriteString(m.renderListRow(line, i == d.Selected))
		b.WriteString("\n")
	}

	b.WriteString(m.renderMoreBelow(w))

	b.WriteString("\n[↑/↓] Select  [Enter] Resume  [Esc] Cancel")

	return m.styles.DialogBox.Render(b.String())
}
