package llamington

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

// WorkflowDialog is the /workflows popup: a list of workflow instances with a
// drill-down detail view showing each step's state transition, timing, and raw
// captured output (StepLog.Captured). Mirrors dialog_task.go's structure.
type WorkflowDialog struct {
	Summaries []workflows.Summary // list view
	Selected  int

	// Detail view: a fetched instance snapshot + the selected step row whose
	// raw captured output is expanded inline. DetailID == "" means list view.
	DetailID    string
	Detail      *workflows.Instance
	SelectedRow int // step row in the detail view
}

// showWorkflowDialog opens the workflow dialog or posts a message if the store
// is disabled or no instances exist.
func (m *Model) showWorkflowDialog() tea.Cmd {
	if m.stores.Workflows == nil {
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   "Workflows are not enabled (running in external mode, or disabled in config).",
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return m.listenForMessages()
	}
	summaries, err := m.stores.Workflows.List(context.Background())
	if err != nil || len(summaries) == 0 {
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   "No workflow instances.",
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return m.listenForMessages()
	}
	sortWorkflowsRunningFirst(summaries)
	m.workflowDialog = &WorkflowDialog{Summaries: summaries, Selected: 0}
	return m.listenForMessages()
}

// refreshWorkflowDialog re-queries the store and updates the dialog state.
// Closes the list view if no instances remain; refreshes the detail snapshot
// when one is open so running instances update live.
func (m *Model) refreshWorkflowDialog() {
	if m.workflowDialog == nil || m.stores.Workflows == nil {
		return
	}
	summaries, err := m.stores.Workflows.List(context.Background())
	if err != nil || len(summaries) == 0 {
		m.workflowDialog = nil
		return
	}
	sortWorkflowsRunningFirst(summaries)
	m.workflowDialog.Summaries = summaries
	if m.workflowDialog.Selected >= len(summaries) {
		m.workflowDialog.Selected = len(summaries) - 1
	}
	// Refresh the detail snapshot if one is open.
	if m.workflowDialog.DetailID != "" {
		inst, err := m.stores.Workflows.Status(context.Background(), m.workflowDialog.DetailID)
		if err == nil {
			m.workflowDialog.Detail = inst
			if m.workflowDialog.SelectedRow >= len(inst.History) {
				m.workflowDialog.SelectedRow = len(inst.History) - 1
			}
		}
	}
}

// sortWorkflowsRunningFirst sorts summaries with running instances first,
// then by most-recently-updated. Stable so equal-status keeps recency order.
func sortWorkflowsRunningFirst(s []workflows.Summary) {
	sort.SliceStable(s, func(i, j int) bool {
		ir := s[i].Status == "running"
		jr := s[j].Status == "running"
		if ir != jr {
			return ir // running before non-running
		}
		return s[i].UpdatedAt.After(s[j].UpdatedAt)
	})
}

// workflowStatusIcon maps a workflow.Status to a single-glyph icon.
func workflowStatusIcon(status workflows.Status) string {
	switch status {
	case workflows.StatusRunning:
		return "●"
	case workflows.StatusSucceeded:
		return "✓"
	case workflows.StatusFailed:
		return "✗"
	case workflows.StatusCancelled:
		return "⊘"
	case workflows.StatusPaused:
		return "⏸"
	default:
		return "?"
	}
}

// shortID trims a wf_… instance id to its first 10 chars for compact display.
func shortID(id string) string {
	if len(id) > 10 {
		return id[:10] + "…"
	}
	return id
}

// Update handles input in the workflow dialog.
func (d *WorkflowDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Detail view: Esc returns to the list (unless a step row is expanded,
	// in which case Esc collapses the row first).
	if d.DetailID != "" {
		return d.updateDetail(m, msg)
	}

	// List view
	switch msg.Type {
	case tea.KeyUp:
		if d.Selected > 0 {
			d.Selected--
		}
	case tea.KeyDown:
		if d.Selected < len(d.Summaries)-1 {
			d.Selected++
		}
	case tea.KeyEnter:
		return d.activate(m)
	case tea.KeyEsc:
		m.workflowDialog = nil
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "r":
			// Refresh the list.
			m.refreshWorkflowDialog()
		}
	}
	return m, m.listenForMessages()
}

// activate opens the selected instance's step-history detail view. Shared by
// Enter and by a mouse click on the row.
func (d *WorkflowDialog) activate(m Model) (tea.Model, tea.Cmd) {
	if len(d.Summaries) > 0 {
		id := d.Summaries[clampIndex(d.Selected, len(d.Summaries))].ID
		inst, err := m.stores.Workflows.Status(context.Background(), id)
		if err == nil {
			d.DetailID = id
			d.Detail = inst
			d.SelectedRow = len(inst.History) - 1 // start at the latest step
			if d.SelectedRow < 0 {
				d.SelectedRow = 0
			}
		}
	}
	return m, m.listenForMessages()
}

// listCursor reports the instance list's state. Header rows: title, blank.
// Body rows add the trailing blank and hint row plus both scroll affordances.
// The detail view has its own row cursor rather than this list, so it reports
// Total 0 and the mouse handler leaves the dialog alone.
func (d *WorkflowDialog) listCursor() listCursor {
	if d.DetailID != "" {
		return listCursor{}
	}
	return listCursor{
		Total:      len(d.Summaries),
		Selected:   d.Selected,
		HeaderRows: 2,
		BodyRows:   6,
	}
}

func (d *WorkflowDialog) moveTo(idx int) {
	d.Selected = clampIndex(idx, len(d.Summaries))
}

// updateDetail handles keys in the detail (step-history) view.
func (d *WorkflowDialog) updateDetail(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if d.Detail == nil {
		// Snapshot was lost (instance evicted); fall back to list.
		d.DetailID = ""
		return m, m.listenForMessages()
	}
	hist := d.Detail.History
	switch msg.Type {
	case tea.KeyUp:
		if d.SelectedRow > 0 {
			d.SelectedRow--
		}
	case tea.KeyDown:
		if d.SelectedRow < len(hist)-1 {
			d.SelectedRow++
		}
	case tea.KeyEnter:
		// Toggle expansion of the selected step's raw captured output is
		// implicit — the selected row always shows its output inline. Enter
		// on a step with a nextState navigates to that state's step (if
		// findable) for convenience.
		if d.SelectedRow >= 0 && d.SelectedRow < len(hist) {
			target := hist[d.SelectedRow].NextState
			if target != "" {
				for i, h := range hist {
					if h.State == target {
						d.SelectedRow = i
						break
					}
				}
			}
		}
	case tea.KeyEsc:
		d.DetailID = ""
		d.Detail = nil
	}
	return m, m.listenForMessages()
}

// Render renders the workflow dialog.
func (d *WorkflowDialog) Render(m Model) string {
	if d.DetailID != "" && d.Detail != nil {
		return d.renderDetail(m)
	}
	return d.renderList(m)
}

// renderList renders the instance list view.
func (d *WorkflowDialog) renderList(m Model) string {
	var b strings.Builder
	cw := m.dialogContentWidth()
	b.WriteString(m.styles.DialogTitle.Render(" Workflows "))
	b.WriteString("\n\n")

	// Replaces a fixed 10-row cap whose window never scrolled, so instances
	// past the tenth were selectable but never drawn. The window comes from
	// listCursor so the mouse hit-test resolves rows against exactly what is
	// drawn here.
	w := m.listWindowOf(d.listCursor())
	b.WriteString(m.renderMoreAbove(w))

	for i := w.Start; i < w.End; i++ {
		s := d.Summaries[i]
		icon := workflowStatusIcon(s.Status)
		age := time.Since(s.UpdatedAt).Truncate(time.Second)
		line := fmt.Sprintf("%s %-16s %s  %-10s %s",
			icon, s.Definition, shortID(s.ID), s.Status, age)
		b.WriteString(m.renderListRow(line, i == d.Selected, cw))
		b.WriteString("\n")
	}

	b.WriteString(m.renderMoreBelow(w))

	b.WriteString("\n[↑/↓] Select  [Enter] Detail  [r] Refresh  [Esc] Close")
	return m.styles.DialogBox.Width(m.dialogBoxWidth()).Render(b.String())
}

// renderDetail renders the step-history view for the selected instance.
func (d *WorkflowDialog) renderDetail(m Model) string {
	var b strings.Builder
	inst := d.Detail
	title := fmt.Sprintf(" %s · %s · %s ", inst.Definition, shortID(inst.ID), inst.Status)
	b.WriteString(m.styles.DialogTitle.Render(title))
	b.WriteString("\n\n")

	if inst.Error != "" {
		b.WriteString(m.styles.ErrorStyle.Render("  Error: "+truncateStr(inst.Error, 70)))
		b.WriteString("\n\n")
	}

	hist := inst.History
	if len(hist) == 0 {
		b.WriteString("  (no steps yet)\n")
	} else {
		for i, step := range hist {
			dur := step.Ended.Sub(step.Started).Truncate(time.Millisecond)
			arrow := step.State
			if step.NextState != "" {
				arrow = step.State + " → " + step.NextState
			}
			line := fmt.Sprintf("%d. %-26s %s", i+1, arrow, dur)
			if step.Error != "" {
				line += "  [error]"
			}
			if len(line) > 64 {
				line = line[:61] + "..."
			}
			if i == d.SelectedRow {
				b.WriteString(m.styles.SelectedOpt.Render("> " + line))
			} else {
				b.WriteString("  " + line)
			}
			b.WriteString("\n")

			// Show the raw captured output for the selected row inline.
			if i == d.SelectedRow && step.Captured != "" {
				out := strings.ReplaceAll(step.Captured, "\n", " ")
				out = truncateStr(out, 120)
				b.WriteString("     output: " + out + "\n")
			}
			// Show error text for the selected row.
			if i == d.SelectedRow && step.Error != "" {
				b.WriteString(m.styles.ErrorStyle.Render("     error: " + truncateStr(step.Error, 120)))
				b.WriteString("\n")
			}
		}
	}

	// Context summary (compact): keys + truncated values.
	if len(inst.Context) > 0 {
		b.WriteString("\n  Context: ")
		keys := make([]string, 0, len(inst.Context))
		for k := range inst.Context {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%v", k, truncateStr(fmt.Sprintf("%v", inst.Context[k]), 30)))
		}
		ctxLine := strings.Join(parts, " ")
		if len(ctxLine) > 80 {
			ctxLine = ctxLine[:77] + "..."
		}
		b.WriteString(ctxLine + "\n")
	}

	b.WriteString("\n\n[↑/↓] Step  [Enter] Jump to next  [Esc] Back")
	return m.styles.DialogBox.Render(b.String())
}

// truncateStr caps s to n visible characters, appending "..." when truncated.
func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}