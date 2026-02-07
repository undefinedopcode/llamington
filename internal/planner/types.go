// Package planner provides a planning tool for LLM agents to break complex
// tasks into steps and track progress.
package planner

// Plan represents a multi-step task plan.
type Plan struct {
	Title string  `json:"title"`
	Steps []*Step `json:"steps"`
}

// Step represents a single actionable step within a plan.
type Step struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Status      StepStatus `json:"status"`
}

// StepStatus represents the current state of a plan step.
type StepStatus string

const (
	StepPending    StepStatus = "pending"
	StepInProgress StepStatus = "in_progress"
	StepCompleted  StepStatus = "completed"
	StepSkipped    StepStatus = "skipped"
)

// IsComplete returns true if all steps in the plan are completed or skipped.
func (p *Plan) IsComplete() bool {
	if len(p.Steps) == 0 {
		return true
	}
	for _, step := range p.Steps {
		if step.Status != StepCompleted && step.Status != StepSkipped {
			return false
		}
	}
	return true
}
