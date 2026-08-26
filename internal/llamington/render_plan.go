package llamington

import (
	"fmt"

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

// planStepDone reports whether a step counts toward the progress numerator.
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

// planChip returns the short status-line label for the plan chip (e.g. "p 2/5"),
// or "" when no plan is active. The "p" is the plan glyph; the count is
// done/total. When every step is done a checkmark prefixes the count.
func planChip(p *acp.PlanUpdate) string {
	if p == nil {
		return ""
	}
	done, total := planProgress(p)
	label := fmt.Sprintf("%d/%d", done, total)
	if total > 0 && done == total {
		label = "✓ " + label
	}
	return "p " + label
}

// truncateRunesEllipsis returns s truncated to at most n visible runes,
// appending an ellipsis when it is shortened. Used for plan titles so a long
// title never widens a rendered row past its column budget.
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
