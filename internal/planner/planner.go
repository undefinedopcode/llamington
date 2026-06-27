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

// InsertStep inserts a new step after the step with id afterID (or at the end
// when afterID is empty) and renumbers all step IDs to keep them sequential
// (step-1, step-2, ...). Returns the newly-assigned step id. Renumbering keeps
// plan_update calls stable even after inserts/removes shift positions.
func (p *Planner) InsertStep(sessionID, afterID, title, description string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	plan, ok := p.plans[sessionID]
	if !ok {
		return "", fmt.Errorf("no active plan for this session")
	}
	if title == "" {
		return "", fmt.Errorf("title is required")
	}

	newStep := &Step{
		ID:          "temp", // assigned during renumber
		Title:       title,
		Description: description,
		Status:      StepPending,
	}

	insertAt := len(plan.Steps) // default: append at end
	if afterID != "" {
		idx := -1
		for i, s := range plan.Steps {
			if s.ID == afterID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return "", fmt.Errorf("after step %q not found in plan", afterID)
		}
		insertAt = idx + 1
	}

	plan.Steps = append(plan.Steps, nil)
	copy(plan.Steps[insertAt+1:], plan.Steps[insertAt:])
	plan.Steps[insertAt] = newStep

	p.renumber(plan)
	return newStep.ID, nil
}

// RemoveStep removes the step with the given id and renumbers the remaining
// steps to keep them sequential.
func (p *Planner) RemoveStep(sessionID, stepID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	plan, ok := p.plans[sessionID]
	if !ok {
		return fmt.Errorf("no active plan for this session")
	}

	idx := -1
	for i, s := range plan.Steps {
		if s.ID == stepID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("step %q not found in plan", stepID)
	}
	plan.Steps = append(plan.Steps[:idx], plan.Steps[idx+1:]...)
	p.renumber(plan)
	return nil
}

// MoveStep moves the step with id stepID so it appears after the step with id
// afterID (or to the front of the plan when afterID is empty), then renumbers.
func (p *Planner) MoveStep(sessionID, stepID, afterID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	plan, ok := p.plans[sessionID]
	if !ok {
		return fmt.Errorf("no active plan for this session")
	}

	from := -1
	for i, s := range plan.Steps {
		if s.ID == stepID {
			from = i
			break
		}
	}
	if from < 0 {
		return fmt.Errorf("step %q not found in plan", stepID)
	}

	// Remove the step from its current position.
	step := plan.Steps[from]
	plan.Steps = append(plan.Steps[:from], plan.Steps[from+1:]...)

	// Determine the target index.
	target := 0 // front
	if afterID != "" {
		idx := -1
		for i, s := range plan.Steps {
			if s.ID == afterID {
				idx = i
				break
			}
		}
		if idx < 0 {
			// afterID was the moved step itself (already removed) or unknown.
			// If it matched the moved step's prior id, place at its old index.
			if afterID == stepID {
				target = from
			} else {
				// Re-insert at the original position and renumber.
				plan.Steps = append(plan.Steps[:from], append([]*Step{step}, plan.Steps[from:]...)...)
				return fmt.Errorf("after step %q not found in plan", afterID)
			}
		} else {
			target = idx + 1
		}
	}

	// Insert at target.
	plan.Steps = append(plan.Steps, nil)
	copy(plan.Steps[target+1:], plan.Steps[target:])
	plan.Steps[target] = step

	p.renumber(plan)
	return nil
}

// renumber assigns sequential ids step-1..step-N to a plan's steps in place.
// It must be called with p.mu held.
func (p *Planner) renumber(plan *Plan) {
	for i, s := range plan.Steps {
		s.ID = fmt.Sprintf("step-%d", i+1)
		_ = s
	}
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
