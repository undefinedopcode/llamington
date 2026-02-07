package planner

import (
	"fmt"
	"strings"
	"sync"
)

// Planner manages per-session task plans.
type Planner struct {
	plans map[string]*Plan
	mu    sync.RWMutex
}

// NewPlanner creates a new Planner instance.
func NewPlanner() *Planner {
	return &Planner{
		plans: make(map[string]*Plan),
	}
}

// SetPlan creates or replaces the plan for the given session.
func (p *Planner) SetPlan(sessionID string, plan *Plan) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.plans[sessionID] = plan
}

// GetPlan returns the current plan for the session, or nil if none exists.
func (p *Planner) GetPlan(sessionID string) *Plan {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.plans[sessionID]
}

// UpdateStep updates the status of a step in the session's plan.
// Returns an error string if the session has no plan or the step is not found.
func (p *Planner) UpdateStep(sessionID, stepID, status string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	plan, ok := p.plans[sessionID]
	if !ok {
		return fmt.Errorf("no active plan for this session")
	}

	// Validate status.
	st := StepStatus(status)
	switch st {
	case StepInProgress, StepCompleted, StepSkipped:
		// valid
	default:
		return fmt.Errorf("invalid status %q: must be one of in_progress, completed, skipped", status)
	}

	for _, step := range plan.Steps {
		if step.ID == stepID {
			step.Status = st
			return nil
		}
	}

	return fmt.Errorf("step %q not found in plan", stepID)
}

// RemoveSession removes the plan for the given session.
func (p *Planner) RemoveSession(sessionID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.plans, sessionID)
}

// FormatBrief returns a one-line summary of plan progress.
// Example: "2/5 steps done. Next: step-3 (Write unit tests)"
func (p *Planner) FormatBrief(plan *Plan) string {
	if plan == nil {
		return "No active plan."
	}

	completed := 0
	var nextStep *Step
	for _, step := range plan.Steps {
		if step.Status == StepCompleted || step.Status == StepSkipped {
			completed++
		} else if nextStep == nil {
			nextStep = step
		}
	}

	total := len(plan.Steps)
	brief := fmt.Sprintf("%d/%d steps done", completed, total)
	if nextStep != nil {
		brief += fmt.Sprintf(". Next: %s (%s)", nextStep.ID, nextStep.Title)
	}
	return brief
}

// FormatPlan renders a plan as human-readable text with status indicators.
func (p *Planner) FormatPlan(plan *Plan) string {
	if plan == nil {
		return "No active plan."
	}

	var b strings.Builder
	fmt.Fprintf(&b, "## Plan: %s\n\n", plan.Title)

	completed := 0
	for _, step := range plan.Steps {
		var icon string
		switch step.Status {
		case StepCompleted:
			icon = "✓"
			completed++
		case StepInProgress:
			icon = "→"
		case StepSkipped:
			icon = "–"
		default:
			icon = "○"
		}

		suffix := ""
		if step.Status == StepInProgress {
			suffix = " (in progress)"
		} else if step.Status == StepSkipped {
			suffix = " (skipped)"
		}

		fmt.Fprintf(&b, "  %s %s: %s%s\n", icon, step.ID, step.Title, suffix)

		if step.Description != "" {
			fmt.Fprintf(&b, "      %s\n", step.Description)
		}
	}

	fmt.Fprintf(&b, "\nProgress: %d/%d completed\n", completed, len(plan.Steps))

	return b.String()
}
