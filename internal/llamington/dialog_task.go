package llamington

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// TaskDialog state for the background tasks popup.
type TaskDialog struct {
	Tasks     []acp.TaskInfo
	Selected  int
	LogView   string // Non-empty when showing logs
	LogTaskID string
}

// showTaskDialog opens the task dialog or shows a message if no tasks exist.
func (m *Model) showTaskDialog() tea.Cmd {
	tasks := m.handlers.Tasks()
	if len(tasks) == 0 {
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   "No background tasks.",
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return m.listenForMessages()
	}
	// Sort by start time (oldest first)
	sort.Slice(tasks, func(i, j int) bool {
		return tasks[i].StartedAt < tasks[j].StartedAt
	})
	m.taskDialog = &TaskDialog{Tasks: tasks, Selected: 0}
	return m.listenForMessages()
}

// refreshTaskDialog refreshes the task list from handlers. Closes the dialog if empty.
func (m *Model) refreshTaskDialog() {
	tasks := m.handlers.Tasks()
	if len(tasks) == 0 {
		m.taskDialog = nil
		return
	}
	sort.Slice(tasks, func(i, j int) bool {
		return tasks[i].StartedAt < tasks[j].StartedAt
	})
	m.taskDialog.Tasks = tasks
	if m.taskDialog.Selected >= len(tasks) {
		m.taskDialog.Selected = len(tasks) - 1
	}
}

// Update handles input in the task dialog.
func (d *TaskDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// If in log sub-view, Esc goes back to list
	if d.LogView != "" {
		if msg.Type == tea.KeyEsc {
			d.LogView = ""
			d.LogTaskID = ""
		}
		return m, m.listenForMessages()
	}

	switch msg.Type {
	case tea.KeyUp:
		if d.Selected > 0 {
			d.Selected--
		}
	case tea.KeyDown:
		if d.Selected < len(d.Tasks)-1 {
			d.Selected++
		}
	case tea.KeyEnter:
		if len(d.Tasks) > 0 {
			t := d.Tasks[d.Selected]
			output, _, _, err := m.handlers.TaskLogs(t.TaskID)
			if err == nil {
				d.LogView = output
				d.LogTaskID = t.TaskID
			}
		}
	case tea.KeyEsc:
		m.taskDialog = nil
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "l":
			if len(d.Tasks) > 0 {
				t := d.Tasks[d.Selected]
				output, _, _, err := m.handlers.TaskLogs(t.TaskID)
				if err == nil {
					d.LogView = output
					d.LogTaskID = t.TaskID
				}
			}
		case "s":
			if len(d.Tasks) > 0 {
				t := d.Tasks[d.Selected]
				_ = m.handlers.StopTask(t.TaskID)
				m.refreshTaskDialog()
			}
		case "r":
			if len(d.Tasks) > 0 {
				t := d.Tasks[d.Selected]
				m.handlers.ReleaseTask(t.TaskID)
				m.refreshTaskDialog()
			}
		}
	}
	return m, m.listenForMessages()
}

// Render renders the task dialog popup.
func (d *TaskDialog) Render(m Model) string {
	var b strings.Builder

	// Log sub-view
	if d.LogView != "" {
		b.WriteString(m.styles.DialogTitle.Render(" Task Logs "))
		b.WriteString("\n\n")

		lines := strings.Split(d.LogView, "\n")
		maxLines := 15
		start := 0
		if len(lines) > maxLines {
			start = len(lines) - maxLines
		}
		for _, line := range lines[start:] {
			if len(line) > 70 {
				line = line[:67] + "..."
			}
			b.WriteString("  " + line + "\n")
		}
		if len(lines) > maxLines {
			b.WriteString(fmt.Sprintf("\n  ... showing last %d of %d lines", maxLines, len(lines)))
		}

		b.WriteString("\n\n[Esc] Back")
		return m.styles.DialogBox.Render(b.String())
	}

	// Task list view
	b.WriteString(m.styles.DialogTitle.Render(" Background Tasks "))
	b.WriteString("\n\n")

	// Body rows: title (1) + blank (1) + blank (1) + hints (1), plus a row
	// each for the scroll affordances. Replaces a fixed 10-row cap whose
	// window never scrolled, so tasks past the tenth were selectable but
	// never drawn.
	w := windowFor(len(d.Tasks), d.Selected, m.dialogListCapacity(6))
	b.WriteString(m.renderMoreAbove(w))

	for i := w.Start; i < w.End; i++ {
		t := d.Tasks[i]

		// Status icon
		icon := "●" // running
		if !t.Running {
			if t.ExitCode != nil && *t.ExitCode == 0 {
				icon = "✓"
			} else {
				icon = "✗"
			}
		}

		// Name or command
		name := t.Name
		if name == "" {
			name = t.Command
		}

		// Elapsed time
		elapsed := time.Since(time.UnixMilli(t.StartedAt)).Truncate(time.Second)
		line := fmt.Sprintf("%s %s  %s", icon, name, elapsed)

		// Truncate
		if len(line) > 60 {
			line = line[:57] + "..."
		}

		b.WriteString(m.renderListRow(line, i == d.Selected))
		b.WriteString("\n")
	}

	b.WriteString(m.renderMoreBelow(w))

	b.WriteString("\n[↑/↓] Select  [Enter/l] Logs  [s] Stop  [r] Release  [Esc] Close")

	return m.styles.DialogBox.Render(b.String())
}
