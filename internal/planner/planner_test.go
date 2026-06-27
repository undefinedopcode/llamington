package planner

import (
	"context"
	"strings"
	"testing"
)

func TestNewPlanner(t *testing.T) {
	p := NewPlanner()
	if p == nil {
		t.Fatal("NewPlanner returned nil")
	}
	if p.plans == nil {
		t.Fatal("plans map is nil")
	}
}

func TestSetPlanAndGetPlan(t *testing.T) {
	p := NewPlanner()
	plan := &Plan{
		Title: "Test plan",
		Steps: []*Step{
			{Title: "Step one"},
			{Title: "Step two"},
		},
	}

	p.SetPlan("session-1", plan)
	got := p.GetPlan("session-1")
	if got == nil {
		t.Fatal("GetPlan returned nil after SetPlan")
	}
	if got.Title != "Test plan" {
		t.Errorf("got title %q, want %q", got.Title, "Test plan")
	}
	if len(got.Steps) != 2 {
		t.Errorf("got %d steps, want 2", len(got.Steps))
	}
}

func TestGetPlanNonexistentSession(t *testing.T) {
	p := NewPlanner()
	got := p.GetPlan("nonexistent")
	if got != nil {
		t.Error("GetPlan for nonexistent session should return nil")
	}
}

func TestUpdateStep(t *testing.T) {
	p := NewPlanner()
	plan := &Plan{
		Title: "Update test",
		Steps: []*Step{
			{ID: "step-1", Title: "First", Status: StepPending},
			{ID: "step-2", Title: "Second", Status: StepPending},
		},
	}
	p.SetPlan("s1", plan)

	if err := p.UpdateStep("s1", "step-1", "in_progress"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan.Steps[0].Status != StepInProgress {
		t.Errorf("step-1 status = %q, want %q", plan.Steps[0].Status, StepInProgress)
	}

	if err := p.UpdateStep("s1", "step-1", "completed"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan.Steps[0].Status != StepCompleted {
		t.Errorf("step-1 status = %q, want %q", plan.Steps[0].Status, StepCompleted)
	}

	if err := p.UpdateStep("s1", "step-2", "skipped"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan.Steps[1].Status != StepSkipped {
		t.Errorf("step-2 status = %q, want %q", plan.Steps[1].Status, StepSkipped)
	}
}

func TestUpdateStepNonexistentStep(t *testing.T) {
	p := NewPlanner()
	plan := &Plan{
		Title: "Test",
		Steps: []*Step{
			{ID: "step-1", Title: "First", Status: StepPending},
		},
	}
	p.SetPlan("s1", plan)

	err := p.UpdateStep("s1", "step-99", "completed")
	if err == nil {
		t.Fatal("expected error for nonexistent step, got nil")
	}
	if !strings.Contains(err.Error(), "step-99") {
		t.Errorf("error should mention step ID, got: %v", err)
	}
}

func TestUpdateStepNoPlan(t *testing.T) {
	p := NewPlanner()
	err := p.UpdateStep("no-session", "step-1", "completed")
	if err == nil {
		t.Fatal("expected error for session with no plan, got nil")
	}
	if !strings.Contains(err.Error(), "no active plan") {
		t.Errorf("error should mention no active plan, got: %v", err)
	}
}

func TestUpdateStepInvalidStatus(t *testing.T) {
	p := NewPlanner()
	plan := &Plan{
		Title: "Test",
		Steps: []*Step{
			{ID: "step-1", Title: "First", Status: StepPending},
		},
	}
	p.SetPlan("s1", plan)

	err := p.UpdateStep("s1", "step-1", "invalid_status")
	if err == nil {
		t.Fatal("expected error for invalid status, got nil")
	}
	if !strings.Contains(err.Error(), "invalid status") {
		t.Errorf("error should mention invalid status, got: %v", err)
	}
}

func TestRemoveSession(t *testing.T) {
	p := NewPlanner()
	plan := &Plan{
		Title: "Cleanup test",
		Steps: []*Step{
			{ID: "step-1", Title: "Only step", Status: StepPending},
		},
	}
	p.SetPlan("s1", plan)

	p.RemoveSession("s1")
	got := p.GetPlan("s1")
	if got != nil {
		t.Error("GetPlan should return nil after RemoveSession")
	}
}

func TestRemoveSessionNonexistent(t *testing.T) {
	p := NewPlanner()
	// Should not panic.
	p.RemoveSession("nonexistent")
}

func TestReplacePlan(t *testing.T) {
	p := NewPlanner()
	plan1 := &Plan{
		Title: "Plan 1",
		Steps: []*Step{
			{ID: "step-1", Title: "Original", Status: StepPending},
		},
	}
	p.SetPlan("s1", plan1)

	plan2 := &Plan{
		Title: "Plan 2",
		Steps: []*Step{
			{ID: "step-1", Title: "Replaced A", Status: StepPending},
			{ID: "step-2", Title: "Replaced B", Status: StepPending},
		},
	}
	p.SetPlan("s1", plan2)

	got := p.GetPlan("s1")
	if got.Title != "Plan 2" {
		t.Errorf("got title %q, want %q", got.Title, "Plan 2")
	}
	if len(got.Steps) != 2 {
		t.Errorf("got %d steps, want 2", len(got.Steps))
	}
}

func TestFormatPlan(t *testing.T) {
	p := NewPlanner()
	plan := &Plan{
		Title: "Format test",
		Steps: []*Step{
			{ID: "step-1", Title: "Completed step", Status: StepCompleted},
			{ID: "step-2", Title: "In progress step", Status: StepInProgress},
			{ID: "step-3", Title: "Pending step", Description: "Has a description", Status: StepPending},
			{ID: "step-4", Title: "Skipped step", Status: StepSkipped},
		},
	}

	output := p.FormatPlan(plan)

	// Check title.
	if !strings.Contains(output, "## Plan: Format test") {
		t.Error("output should contain plan title")
	}

	// Check status indicators.
	if !strings.Contains(output, "✓ step-1: Completed step") {
		t.Error("completed step should have ✓ indicator")
	}
	if !strings.Contains(output, "→ step-2: In progress step (in progress)") {
		t.Error("in-progress step should have → indicator and suffix")
	}
	if !strings.Contains(output, "○ step-3: Pending step") {
		t.Error("pending step should have ○ indicator")
	}
	if !strings.Contains(output, "– step-4: Skipped step (skipped)") {
		t.Error("skipped step should have – indicator and suffix")
	}

	// Check description.
	if !strings.Contains(output, "Has a description") {
		t.Error("output should contain step description")
	}

	// Check progress.
	if !strings.Contains(output, "Progress: 1/4 completed") {
		t.Error("output should contain progress line")
	}
}

func TestFormatPlanNil(t *testing.T) {
	p := NewPlanner()
	output := p.FormatPlan(nil)
	if output != "No active plan." {
		t.Errorf("FormatPlan(nil) = %q, want %q", output, "No active plan.")
	}
}

func TestToolsCount(t *testing.T) {
	p := NewPlanner()
	tools := p.Tools("session-1")
	if len(tools) != 6 {
		t.Fatalf("got %d tools, want 6", len(tools))
	}
}

func TestToolsNames(t *testing.T) {
	p := NewPlanner()
	tools := p.Tools("session-1")

	names := make(map[string]bool)
	for _, tool := range tools {
		names[tool.Name] = true
	}

	expected := []string{"plan", "plan_update", "plan_status", "plan_insert_step", "plan_remove_step", "plan_move_step"}
	for _, name := range expected {
		if !names[name] {
			t.Errorf("missing tool %q", name)
		}
	}
}

func TestPlanToolHandler(t *testing.T) {
	p := NewPlanner()
	tools := p.Tools("s1")

	var planTool func(ctx context.Context, args map[string]any) (string, error)
	for _, tool := range tools {
		if tool.Name == "plan" {
			planTool = tool.Handler
			break
		}
	}
	if planTool == nil {
		t.Fatal("plan tool not found")
	}

	args := map[string]any{
		"title": "Build a feature",
		"steps": []any{
			map[string]any{"title": "Research", "description": "Look into the problem"},
			map[string]any{"title": "Implement"},
			map[string]any{"title": "Test"},
		},
	}

	result, err := planTool(context.Background(), args)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(result, "Plan created with 3 steps") {
		t.Errorf("result should mention 3 steps, got: %s", result)
	}
	if !strings.Contains(result, "step-1") {
		t.Error("result should mention step-1")
	}

	// Verify plan was stored.
	plan := p.GetPlan("s1")
	if plan == nil {
		t.Fatal("plan should be stored")
	}
	if plan.Steps[0].ID != "step-1" {
		t.Errorf("first step ID = %q, want %q", plan.Steps[0].ID, "step-1")
	}
	if plan.Steps[2].ID != "step-3" {
		t.Errorf("third step ID = %q, want %q", plan.Steps[2].ID, "step-3")
	}
	if plan.Steps[0].Description != "Look into the problem" {
		t.Errorf("first step description = %q, want %q", plan.Steps[0].Description, "Look into the problem")
	}
	for _, step := range plan.Steps {
		if step.Status != StepPending {
			t.Errorf("step %s status = %q, want %q", step.ID, step.Status, StepPending)
		}
	}
}

func TestPlanToolHandlerMissingTitle(t *testing.T) {
	p := NewPlanner()
	tools := p.Tools("s1")
	var handler func(ctx context.Context, args map[string]any) (string, error)
	for _, tool := range tools {
		if tool.Name == "plan" {
			handler = tool.Handler
			break
		}
	}

	result, err := handler(context.Background(), map[string]any{
		"steps": []any{
			map[string]any{"title": "A"},
			map[string]any{"title": "B"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected Go error: %v", err)
	}
	if !strings.Contains(result, "Error") {
		t.Errorf("expected error message, got: %s", result)
	}
}

func TestPlanToolHandlerTooFewSteps(t *testing.T) {
	p := NewPlanner()
	tools := p.Tools("s1")
	var handler func(ctx context.Context, args map[string]any) (string, error)
	for _, tool := range tools {
		if tool.Name == "plan" {
			handler = tool.Handler
			break
		}
	}

	result, err := handler(context.Background(), map[string]any{
		"title": "Short plan",
		"steps": []any{
			map[string]any{"title": "Only one"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected Go error: %v", err)
	}
	if !strings.Contains(result, "at least 2 steps") {
		t.Errorf("expected error about minimum steps, got: %s", result)
	}
}

func TestPlanUpdateToolHandler(t *testing.T) {
	p := NewPlanner()
	tools := p.Tools("s1")

	// Create a plan first.
	var planHandler, updateHandler func(ctx context.Context, args map[string]any) (string, error)
	for _, tool := range tools {
		switch tool.Name {
		case "plan":
			planHandler = tool.Handler
		case "plan_update":
			updateHandler = tool.Handler
		}
	}

	_, _ = planHandler(context.Background(), map[string]any{
		"title": "Test",
		"steps": []any{
			map[string]any{"title": "First"},
			map[string]any{"title": "Second"},
			map[string]any{"title": "Third"},
		},
	})

	// Update step-1 to in_progress.
	result, err := updateHandler(context.Background(), map[string]any{
		"step_id": "step-1",
		"status":  "in_progress",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "→ step-1") {
		t.Error("result should show step-1 as in progress")
	}

	// Complete step-1.
	result, err = updateHandler(context.Background(), map[string]any{
		"step_id": "step-1",
		"status":  "completed",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "✓ step-1") {
		t.Error("result should show step-1 as completed")
	}
	// Should show next step hint.
	if !strings.Contains(result, "Next step: step-2") {
		t.Error("result should include next step hint")
	}
}

func TestPlanUpdateToolHandlerInvalidStep(t *testing.T) {
	p := NewPlanner()
	tools := p.Tools("s1")

	var planHandler, updateHandler func(ctx context.Context, args map[string]any) (string, error)
	for _, tool := range tools {
		switch tool.Name {
		case "plan":
			planHandler = tool.Handler
		case "plan_update":
			updateHandler = tool.Handler
		}
	}

	_, _ = planHandler(context.Background(), map[string]any{
		"title": "Test",
		"steps": []any{
			map[string]any{"title": "First"},
			map[string]any{"title": "Second"},
		},
	})

	result, err := updateHandler(context.Background(), map[string]any{
		"step_id": "step-99",
		"status":  "completed",
	})
	if err != nil {
		t.Fatalf("unexpected Go error: %v", err)
	}
	if !strings.Contains(result, "Error") {
		t.Errorf("expected error message for nonexistent step, got: %s", result)
	}
}

func TestPlanStatusToolHandler(t *testing.T) {
	p := NewPlanner()
	tools := p.Tools("s1")

	var planHandler, statusHandler func(ctx context.Context, args map[string]any) (string, error)
	for _, tool := range tools {
		switch tool.Name {
		case "plan":
			planHandler = tool.Handler
		case "plan_status":
			statusHandler = tool.Handler
		}
	}

	// No plan yet.
	result, err := statusHandler(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "No active plan." {
		t.Errorf("expected 'No active plan.', got: %s", result)
	}

	// Create a plan, then check status.
	_, _ = planHandler(context.Background(), map[string]any{
		"title": "Status test",
		"steps": []any{
			map[string]any{"title": "Alpha"},
			map[string]any{"title": "Beta"},
		},
	})

	result, err = statusHandler(context.Background(), map[string]any{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "## Plan: Status test") {
		t.Error("status should include plan title")
	}
	if !strings.Contains(result, "Progress: 0/2 completed") {
		t.Error("status should show 0/2 progress")
	}
}

func TestPlanUpdateToolMissingArgs(t *testing.T) {
	p := NewPlanner()
	tools := p.Tools("s1")

	var updateHandler func(ctx context.Context, args map[string]any) (string, error)
	for _, tool := range tools {
		if tool.Name == "plan_update" {
			updateHandler = tool.Handler
			break
		}
	}

	// Missing step_id.
	result, err := updateHandler(context.Background(), map[string]any{
		"status": "completed",
	})
	if err != nil {
		t.Fatalf("unexpected Go error: %v", err)
	}
	if !strings.Contains(result, "Error") {
		t.Errorf("expected error for missing step_id, got: %s", result)
	}

	// Missing status.
	result, err = updateHandler(context.Background(), map[string]any{
		"step_id": "step-1",
	})
	if err != nil {
		t.Fatalf("unexpected Go error: %v", err)
	}
	if !strings.Contains(result, "Error") {
		t.Errorf("expected error for missing status, got: %s", result)
	}
}
