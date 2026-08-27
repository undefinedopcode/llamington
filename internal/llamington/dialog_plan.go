package llamington

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/reflow/wordwrap"
)

// PlanDialog is the plan detail overlay. It shows the full step list with
// status icons and descriptions, scrolling when the list is taller than the
// terminal. It is summoned by Ctrl+P, /plan, or a click on the plan chip in
// the status row — the plan itself never compresses the chat, which is why it
// is a dialog rather than a side panel.
type PlanDialog struct {
	// ScrollOffset is the first step-row shown. The dialog scrolls because a
	// long plan can outgrow the terminal; the user reads it on demand.
	ScrollOffset int
}

// Update handles scrolling and closing.
func (d *PlanDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// If the plan was cleared while the dialog was open, just close.
	if m.plan == nil {
		m.planDialog = nil
		return m, m.listenForMessages()
	}
	rows := d.lines(m)
	page := m.dialogListCapacity(6)
	maxScroll := len(rows) - page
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
	case tea.KeyEsc, tea.KeyEnter, tea.KeyCtrlP:
		m.planDialog = nil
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
		case "q":
			m.planDialog = nil
		}
	}
	return m, m.listenForMessages()
}

// lines assembles the plan body as plain rows (title, progress, then one row
// per step with wrapped descriptions), before any windowing. Building it as a
// flat list keeps the scroll arithmetic to one dimension, like HelpDialog.
func (d *PlanDialog) lines(m Model) []string {
	p := m.plan
	if p == nil {
		return nil
	}
	cw := m.dialogContentWidth()
	inner := cw - 2 // room for a "  " step indent
	if inner < 10 {
		inner = 10
	}

	var out []string
	// Title row.
	out = append(out, m.styles.PlanTitle.Render(truncateRunesEllipsis(p.Title, inner)))

	// Progress row: bar + done/total, reusing the planProgress helper.
	done, total := planProgress(p)
	allDone := total > 0 && done == total
	barCells := 10
	if barCells > inner-12 {
		barCells = inner - 12
	}
	if barCells < 4 {
		barCells = 4
	}
	frac := 0.0
	if total > 0 {
		frac = float64(done) / float64(total)
	}
	filled := int(frac * float64(barCells))
	if filled > barCells {
		filled = barCells
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", barCells-filled)
	label := fmt.Sprintf("%d/%d", done, total)
	if allDone {
		label = "✓ " + label
	}
	out = append(out, m.styles.PlanProgress.Render(bar+" "+label))

	// One row per step, icon + number + title, with descriptions wrapped under.
	for i, step := range p.Steps {
		icon := planStepIcon[step.Status]
		if icon == "" {
			icon = " "
		}
		prefix := fmt.Sprintf("%s %d. ", icon, i+1)
		prefixW := lipgloss.Width(prefix)
		titleWrap := inner - prefixW
		if titleWrap < 8 {
			titleWrap = 8
		}
		wrapped := wordwrap.String(step.Title, titleWrap)

		style := m.styles.PlanStepPending
		switch step.Status {
		case "completed", "skipped":
			style = m.styles.PlanStepDone
		case "in_progress":
			style = m.styles.PlanStepActive
		}

		lines := strings.Split(wrapped, "\n")
		for j, line := range lines {
			if j == 0 {
				out = append(out, style.Render("  "+prefix+line))
			} else {
				out = append(out, style.Render(strings.Repeat(" ", 2+prefixW)+line))
			}
		}
		if step.Description != "" {
			descWrap := inner - prefixW - 1
			if descWrap < 8 {
				descWrap = 8
			}
			for _, line := range strings.Split(wordwrap.String(step.Description, descWrap), "\n") {
				out = append(out, m.styles.PlanDesc.Render(strings.Repeat(" ", 2+prefixW+1)+line))
			}
		}
	}
	return out
}

// Render draws the dialog, windowing the body rows to fit the terminal.
func (d *PlanDialog) Render(m Model) string {
	rows := d.lines(m)
	page := m.dialogListCapacity(6)
	start := d.ScrollOffset
	if start > len(rows)-page {
		start = len(rows) - page
	}
	if start < 0 {
		start = 0
	}
	end := start + page
	if end > len(rows) {
		end = len(rows)
	}

	var b strings.Builder
	b.WriteString(m.styles.DialogTitle.Render(" Plan "))
	b.WriteString("\n\n")

	if start > 0 {
		b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("  ↑ %d more", start)))
		b.WriteString("\n")
	}
	for _, l := range rows[start:end] {
		b.WriteString(l)
		b.WriteString("\n")
	}
	if end < len(rows) {
		b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("  ↓ %d more", len(rows)-end)))
		b.WriteString("\n")
	}

	b.WriteString("\n" + m.styles.ToolSummary.Render("[↑/↓] Scroll  [Esc] Close"))
	return m.styles.DialogBox.Width(m.dialogBoxWidthCapped(dialogReferenceCap)).Render(b.String())
}

// scrollBy implements scrollable: the wheel scrolls the plan the same rows
// the arrow keys do.
func (d *PlanDialog) scrollBy(m Model, delta int) bool {
	maxScroll := len(d.lines(m)) - m.dialogListCapacity(6)
	if maxScroll < 0 {
		maxScroll = 0
	}
	d.ScrollOffset = clampScroll(d.ScrollOffset+delta, maxScroll)
	return true
}
