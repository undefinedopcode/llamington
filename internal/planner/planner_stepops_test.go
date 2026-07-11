package planner

import (
	"context"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

func TestInsertStepAtEnd(t *testing.T) {
	p := NewPlanner()
	p.SetPlan("s", &Plan{Title: "T", Steps: []*Step{
		{ID: "step-1", Title: "A"},
		{ID: "step-2", Title: "B"},
	}})
	id, err := p.InsertStep("s", "", "C", "")
	if err != nil {
		t.Fatalf("InsertStep: %v", err)
	}
	plan := p.GetPlan("s")
	if len(plan.Steps) != 3 {
		t.Fatalf("steps = %d, want 3", len(plan.Steps))
	}
	if plan.Steps[2].Title != "C" {
		t.Errorf("appended step title = %q, want C", plan.Steps[2].Title)
	}
	if id != "step-3" {
		t.Errorf("returned id = %q, want step-3", id)
	}
}

func TestInsertStepAfterSpecific(t *testing.T) {
	p := NewPlanner()
	p.SetPlan("s", &Plan{Title: "T", Steps: []*Step{
		{ID: "step-1", Title: "A"},
		{ID: "step-2", Title: "B"},
		{ID: "step-3", Title: "C"},
	}})
	id, err := p.InsertStep("s", "step-1", "X", "")
	if err != nil {
		t.Fatalf("InsertStep: %v", err)
	}
	plan := p.GetPlan("s")
	// Renumbered: A, X, B, C -> step-1..step-4.
	wantTitles := []string{"A", "X", "B", "C"}
	if len(plan.Steps) != len(wantTitles) {
		t.Fatalf("steps = %v, want %v", titles(plan), wantTitles)
	}
	for i, w := range wantTitles {
		if plan.Steps[i].Title != w {
			t.Errorf("step %d = %q, want %q", i, plan.Steps[i].Title, w)
		}
	}
	if id != "step-2" {
		t.Errorf("inserted id = %q, want step-2 (after renumber)", id)
	}
}

func TestInsertStepNoPlan(t *testing.T) {
	p := NewPlanner()
	if _, err := p.InsertStep("s", "", "X", ""); err == nil {
		t.Error("expected error when no plan exists")
	}
}

func TestInsertStepBadAfterID(t *testing.T) {
	p := NewPlanner()
	p.SetPlan("s", &Plan{Title: "T", Steps: []*Step{{ID: "step-1", Title: "A"}}})
	if _, err := p.InsertStep("s", "nope", "X", ""); err == nil {
		t.Error("expected error for unknown after_step_id")
	}
}

func TestRemoveStep(t *testing.T) {
	p := NewPlanner()
	p.SetPlan("s", &Plan{Title: "T", Steps: []*Step{
		{ID: "step-1", Title: "A"},
		{ID: "step-2", Title: "B"},
		{ID: "step-3", Title: "C"},
	}})
	if err := p.RemoveStep("s", "step-2"); err != nil {
		t.Fatalf("RemoveStep: %v", err)
	}
	plan := p.GetPlan("s")
	wantTitles := []string{"A", "C"}
	if len(plan.Steps) != len(wantTitles) {
		t.Fatalf("steps = %v, want %v", titles(plan), wantTitles)
	}
	// Renumbered.
	if plan.Steps[0].ID != "step-1" || plan.Steps[1].ID != "step-2" {
		t.Errorf("renumbered ids = %q, %q", plan.Steps[0].ID, plan.Steps[1].ID)
	}
}

func TestRemoveStepNotFound(t *testing.T) {
	p := NewPlanner()
	p.SetPlan("s", &Plan{Title: "T", Steps: []*Step{{ID: "step-1", Title: "A"}}})
	if err := p.RemoveStep("s", "step-9"); err == nil {
		t.Error("expected error for unknown step")
	}
}

func TestMoveStepToFront(t *testing.T) {
	p := NewPlanner()
	p.SetPlan("s", &Plan{Title: "T", Steps: []*Step{
		{ID: "step-1", Title: "A"},
		{ID: "step-2", Title: "B"},
		{ID: "step-3", Title: "C"},
	}})
	if err := p.MoveStep("s", "step-3", ""); err != nil {
		t.Fatalf("MoveStep: %v", err)
	}
	plan := p.GetPlan("s")
	wantTitles := []string{"C", "A", "B"}
	if len(plan.Steps) != len(wantTitles) {
		t.Fatalf("steps = %v, want %v", titles(plan), wantTitles)
	}
	for i, w := range wantTitles {
		if plan.Steps[i].Title != w {
			t.Errorf("step %d = %q, want %q", i, plan.Steps[i].Title, w)
		}
	}
}

func TestMoveStepAfter(t *testing.T) {
	p := NewPlanner()
	p.SetPlan("s", &Plan{Title: "T", Steps: []*Step{
		{ID: "step-1", Title: "A"},
		{ID: "step-2", Title: "B"},
		{ID: "step-3", Title: "C"},
	}})
	// Move A (step-1) to after C (step-3) -> B, C, A.
	if err := p.MoveStep("s", "step-1", "step-3"); err != nil {
		t.Fatalf("MoveStep: %v", err)
	}
	plan := p.GetPlan("s")
	wantTitles := []string{"B", "C", "A"}
	if len(plan.Steps) != len(wantTitles) {
		t.Fatalf("steps = %v, want %v", titles(plan), wantTitles)
	}
	for i, w := range wantTitles {
		if plan.Steps[i].Title != w {
			t.Errorf("step %d = %q, want %q", i, plan.Steps[i].Title, w)
		}
	}
}

func TestMoveStepNotFound(t *testing.T) {
	p := NewPlanner()
	p.SetPlan("s", &Plan{Title: "T", Steps: []*Step{{ID: "step-1", Title: "A"}}})
	if err := p.MoveStep("s", "step-9", ""); err == nil {
		t.Error("expected error for unknown step")
	}
}

func TestPlanInsertStepToolRenumbers(t *testing.T) {
	p := NewPlanner()
	tools := p.Tools("s")
	var insert agent.Tool
	for _, tool := range tools {
		if tool.Name == "plan_insert_step" {
			insert = tool
			break
		}
	}
	if insert.Handler == nil {
		t.Fatal("plan_insert_step tool not found")
	}
	// Seed a plan via the plan tool.
	p.SetPlan("s", &Plan{Title: "T", Steps: []*Step{
		{ID: "step-1", Title: "A"},
		{ID: "step-2", Title: "B"},
	}})
	out, err := insert.Handler(context.Background(), map[string]any{"title": "M", "after_step_id": "step-1"})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	if !strings.Contains(out, "M") {
		t.Errorf("expected output to mention new step M: %s", out)
	}
	plan := p.GetPlan("s")
	if len(plan.Steps) != 3 || plan.Steps[1].Title != "M" {
		t.Errorf("plan after insert = %v", titles(plan))
	}
}

func titles(plan *Plan) []string {
	var out []string
	for _, s := range plan.Steps {
		out = append(out, s.Title)
	}
	return out
}
