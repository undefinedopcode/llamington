package llamington

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/reflow/wordwrap"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// planStepIcon is the glyph shown beside each step, keyed by status. It mirrors
// the webui PlanPanel's STATUS_ICON map so the TUI and the web UI show the same
// marks for completed (✓), in-progress (→), pending (○) and skipped (–).
var planStepIcon = map[string]string{
	"completed":   "✓",
	"in_progress": "→",
	"pending":     "○",
	"skipped":     "–",
}

// planDone reports whether a step counts toward the progress numerator.
// Completed and skipped steps are both "done" (matching planner.IsComplete
// and the webui's progress()).
func planStepDone(status string) bool {
	return status == "completed" || status == "skipped"
}

// planProgress returns (done, total) for the plan, where done counts completed
// and skipped steps. Mirrors webui PlanPanel's progress().
func planProgress(p *acp.PlanUpdate) (done, total int) {
	total = len(p.Steps)
	for _, s := range p.Steps {
		if planStepDone(s.Status) {
			done++
		}
	}
	return done, total
}

// renderPlanPanel renders the plan panel body — title, progress bar, and the
// numbered step list — wrapped in a bordered box fixed to planWidth columns.
// The box is the visible frame; vertical scrolling is handled by the
// planViewport that owns this content (see refreshPlanViewport), so this
// function does not pad or clip to a height. When the step list is taller than
// the available rows the viewport shows the bottom of the list and the user
// scrolls (the panel auto-follows the latest step on update).
//
// The layout matches the webui PlanPanel: a title header, a single-line
// progress bar with a done/total label, then the numbered step list with
// status icons. Step titles wrap within the body; descriptions (if present)
// render indented under the title in the muted dim color.
func (m Model) renderPlanPanel() string {
	p := m.plan
	if p == nil {
		return ""
	}
	done, total := planProgress(p)
	allDone := total > 0 && done == total

	// Inner content width: panel width minus the 2-column left/right border
	// padding that PlanBox's rounded border contributes.
	inner := m.planWidth - 2
	if inner < 10 {
		inner = 10
	}

	var b strings.Builder
	// Title, truncated to the inner width so a long plan title doesn't push
	// the panel wider than planWidth.
	b.WriteString(m.styles.PlanTitle.Render(truncateRunesEllipsis(p.Title, inner)))
	b.WriteString("\n")

	// Progress bar: a 10-cell meter plus a "done/total" label, fitted to the
	// inner width. Reuses the same block characters as the context bar so the
	// two meters read as the same visual language.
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
	// Lay out bar + label left-aligned on the inner width.
	progressLine := bar + " " + label
	b.WriteString(m.styles.PlanProgress.Render(progressLine))
	b.WriteString("\n")

	// Thin separator between the header and the step list.
	b.WriteString(strings.Repeat("─", inner))
	b.WriteString("\n")

	// Step list. Each entry is "ICON N. Title" with an optional wrapped
	// description line beneath, indented to align under the title.
	for i, step := range p.Steps {
		icon := planStepIcon[step.Status]
		if icon == "" {
			icon = " "
		}
		title := step.Title
		// "ICON N. " prefix width — icon + space + number + ". ".
		prefix := fmt.Sprintf("%s %d. ", icon, i+1)
		prefixW := lipgloss.Width(prefix)
		// Wrap the title to the inner width minus the prefix, then re-indent
		// continuation lines so they align under the title text.
		titleWrap := inner - prefixW
		if titleWrap < 8 {
			titleWrap = 8
		}
		wrapped := wordwrap.String(title, titleWrap)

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
				b.WriteString(style.Render(prefix + line))
			} else {
				b.WriteString(style.Render(strings.Repeat(" ", prefixW) + line))
			}
			b.WriteString("\n")
		}

		if step.Description != "" {
			descWrap := inner - prefixW - 1
			if descWrap < 8 {
				descWrap = 8
			}
			descLines := strings.Split(wordwrap.String(step.Description, descWrap), "\n")
			for _, line := range descLines {
				b.WriteString(m.styles.PlanDesc.Render(strings.Repeat(" ", prefixW+1) + line))
				b.WriteString("\n")
			}
		}
	}

	// Wrap the body in the bordered PlanBox, fixed to planWidth so the panel
	// is a stable column regardless of content length. The viewport handles
	// vertical overflow/scroll, so we do not constrain the height here.
	boxed := m.styles.PlanBox.Width(m.planWidth).Render(strings.TrimRight(b.String(), "\n"))
	return boxed
}

// refreshPlanViewport feeds the rendered plan panel body into the plan
// viewport and pins the view to the latest step. Called on plan_update and
// after panel resizes (applyPlanPanelResize) so the panel always reflects the
// current plan. The viewport was sized in WindowSizeMsg; if it hasn't been
// initialized yet (width 0) this is a no-op.
func (m *Model) refreshPlanViewport() {
	if m.planViewport.Width == 0 {
		return
	}
	// Auto-follow the latest content only when the user is already at the
	// bottom (the resting position): as steps complete the interesting row is
	// the active one near the bottom, but if the user has wheel-scrolled up to
	// read earlier steps, a plan update must not yank them back down. A fresh
	// (empty) viewport reports AtBottom, so the first fill still lands pinned
	// to the latest step.
	follow := m.planViewport.AtBottom()
	m.planViewport.SetContent(m.renderPlanPanel())
	if follow {
		m.planViewport.GotoBottom()
	}
}

// renderPlanTab renders the collapsed tab: a thin vertical strip on the right
// edge showing the plan icon and done/total count, so the panel is still
// reachable when hidden. Mirrors the webui's .plan-tab. Returns "" when there
// is no plan.
func (m Model) renderPlanTab() string {
	p := m.plan
	if p == nil {
		return ""
	}
	done, total := planProgress(p)
	// Stack icon, label and count vertically so the tab reads top-to-bottom
	// along the right edge, like the webui's vertical-rl tab.
	return strings.Join([]string{
		"📋",
		m.styles.PlanTabLabel.Render("Plan"),
		m.styles.PlanProgress.Render(fmt.Sprintf("%d/%d", done, total)),
	}, "\n")
}

// planTabRect returns the screen rectangle the collapsed tab occupies, or
// ok == false when no tab is drawn. The geometry mirrors overlayPanelRight
// exactly — bottom-aligned within the chat area, flush to the right edge —
// because a tab you can see but not click is worse than no tab at all.
func (m Model) planTabRect() (x0, y0, x1, y1 int, ok bool) {
	if !m.planPanelEnabled || m.plan == nil || !m.planCollapsed {
		return 0, 0, 0, 0, false
	}
	tab := m.renderPlanTab()
	if tab == "" {
		return 0, 0, 0, 0, false
	}
	w, h := measureBlock(tab)
	if w <= 0 || w >= m.width {
		return 0, 0, 0, 0, false
	}

	chatRows := m.chatRows()
	y0 = chatRows - h
	if y0 < 0 {
		y0 = 0
	}
	x0 = m.width - w
	if x0 < 0 {
		x0 = 0
	}
	return x0, y0, m.width, y0 + h, true
}

// planTitleRow returns the screen row of the expanded panel's title line, or
// ok == false when the panel is not showing one. Clicking it collapses the
// panel — the same toggle Ctrl+P performs, put where the pointer already is.
func (m Model) planTitleRow() (y int, ok bool) {
	if !m.planPanelVisible() {
		return 0, false
	}
	// The panel is laid out side by side from the top of the chat area, and
	// its first content row is the title (renderPlanPanel writes it first).
	// planViewport scrolls, so the title is only on screen when unscrolled.
	if m.planViewport.YOffset != 0 {
		return 0, false
	}
	return 0, true
}

// handlePlanClick routes a click at (x, y) to the plan panel, reporting
// whether it was consumed. Collapsed, the tab expands the panel; expanded,
// the title row collapses it. Both are the toggle Ctrl+P performs — the
// keybinding was previously the only way to reach it, and the tab in
// particular looks like a button.
func (m *Model) handlePlanClick(x, y int) bool {
	if x0, y0, x1, y1, ok := m.planTabRect(); ok {
		if x >= x0 && x < x1 && y >= y0 && y < y1 {
			m.planCollapsed = false
			m.applyPlanPanelResize()
			return true
		}
	}
	if titleY, ok := m.planTitleRow(); ok {
		if y == titleY && x >= m.chatWidth()+1 {
			m.planCollapsed = true
			m.applyPlanPanelResize()
			return true
		}
	}
	return false
}

// truncateRunesEllipsis returns s truncated to at most n visible runes,
// appending an ellipsis when it is shortened. Used for plan titles so a long
// title never widens the panel past planWidth. (The package already has a
// truncateRunes helper without an ellipsis; this is the panel-specific
// variant.)
func truncateRunesEllipsis(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}
