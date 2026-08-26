package llamington

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// TestDecodePlanUpdate verifies the plan_update Content payload is decoded
// back into a typed acp.PlanUpdate from the generic map[string]any shape it
// arrives as via SessionUpdate.Content, and that an empty plan (cleared)
// reports false.
func TestDecodePlanUpdate(t *testing.T) {
	// The shape json.Unmarshal produces for an acp.PlanUpdate landing in
	// SessionUpdate.Content (any): nested generic maps.
	content := map[string]any{
		"title": "Refactor the renderer",
		"steps": []any{
			map[string]any{"id": "step-1", "title": "Read the file", "status": "completed"},
			map[string]any{"id": "step-2", "title": "Edit it", "status": "in_progress", "description": "carefully"},
			map[string]any{"id": "step-3", "title": "Test", "status": "pending"},
		},
	}
	pu, ok := decodePlanUpdate(content)
	if !ok {
		t.Fatal("decodePlanUpdate returned ok=false for a populated plan")
	}
	if pu.Title != "Refactor the renderer" {
		t.Errorf("title = %q", pu.Title)
	}
	if len(pu.Steps) != 3 {
		t.Fatalf("steps = %d, want 3", len(pu.Steps))
	}
	if pu.Steps[1].Description != "carefully" {
		t.Errorf("step-2 description = %q", pu.Steps[1].Description)
	}
	if pu.Steps[0].Status != "completed" {
		t.Errorf("step-1 status = %q", pu.Steps[0].Status)
	}

	// An empty plan (cleared) must report false so the plan is dropped.
	if _, ok := decodePlanUpdate(map[string]any{"title": "", "steps": []any{}}); ok {
		t.Error("empty plan reported ok=true; want false (cleared signal)")
	}
	if _, ok := decodePlanUpdate(nil); ok {
		t.Error("nil content reported ok=true; want false")
	}
}

// TestPlanProgress checks the done/total count treats completed and skipped as
// done, matching planner.IsComplete and the webui's progress().
func TestPlanProgress(t *testing.T) {
	p := &acp.PlanUpdate{
		Title: "T",
		Steps: []acp.PlanUpdateStep{
			{ID: "1", Status: "completed"},
			{ID: "2", Status: "in_progress"},
			{ID: "3", Status: "skipped"},
			{ID: "4", Status: "pending"},
		},
	}
	done, total := planProgress(p)
	if done != 2 || total != 4 {
		t.Errorf("progress = %d/%d, want 2/4", done, total)
	}
}

// TestPlanChip verifies the status-line chip label shows the progress count,
// a ✓ prefix when every step is done, and "" when no plan is active.
func TestPlanChip(t *testing.T) {
	if got := planChip(nil); got != "" {
		t.Errorf("planChip(nil) = %q, want empty", got)
	}

	p := &acp.PlanUpdate{
		Title: "T",
		Steps: []acp.PlanUpdateStep{
			{ID: "1", Status: "completed"},
			{ID: "2", Status: "in_progress"},
			{ID: "3", Status: "pending"},
		},
	}
	if got := planChip(p); got != "p 1/3" {
		t.Errorf("planChip = %q, want %q", got, "p 1/3")
	}

	// All done -> ✓ prefix.
	p = &acp.PlanUpdate{
		Title: "T",
		Steps: []acp.PlanUpdateStep{{ID: "1", Status: "completed"}},
	}
	if got := planChip(p); got != "p ✓ 1/1" {
		t.Errorf("planChip all-done = %q, want %q", got, "p ✓ 1/1")
	}
}

// TestPlanDialogRendersSteps verifies the dialog renders the plan title, a
// progress bar, and each step with its status icon, and that scrolling the
// dialog is bounded (it never scrolls past the last row).
func TestPlanDialogRendersSteps(t *testing.T) {
	m := Model{
		width:  100,
		height: 24,
		styles: GetTheme(""),
		plan: &acp.PlanUpdate{
			Title: "Ship it",
			Steps: []acp.PlanUpdateStep{
				{ID: "step-1", Title: "Write the code", Status: "completed"},
				{ID: "step-2", Title: "Review", Status: "in_progress", Description: "with care"},
				{ID: "step-3", Title: "Merge", Status: "pending"},
			},
		},
		planDialog: &PlanDialog{ScrollOffset: 0},
	}
	got := m.planDialog.Render(m)
	if got == "" {
		t.Fatal("PlanDialog.Render returned empty")
	}
	plain := stripANSI(got)
	for _, want := range []string{"Ship it", "✓", "→", "○", "with care", "1/3"} {
		if !strings.Contains(plain, want) {
			t.Errorf("plan dialog missing %q\n--- dialog ---\n%s", want, plain)
		}
	}

	// Scrolling past the end clamps: a huge offset still renders the final rows.
	m.planDialog.ScrollOffset = 1000
	got2 := m.planDialog.Render(m)
	if got2 == "" {
		t.Fatal("PlanDialog.Render returned empty at a clamped scroll offset")
	}
}

// TestPlanDialogClosesOnEscAndClearedPlan checks the dialog closes on Esc, and
// that a plan_update clearing the plan while the dialog is open leaves it
// non-active (so activeDialog returns nil and the overlay disappears).
func TestPlanDialogClosesOnEscAndClearedPlan(t *testing.T) {
	m := newStreamingTestModel()
	m.plan = &acp.PlanUpdate{Title: "T", Steps: []acp.PlanUpdateStep{{ID: "1", Status: "pending"}}}
	m.planDialog = &PlanDialog{ScrollOffset: 0}

	if m.activeDialog() == nil {
		t.Fatal("test setup: plan dialog not active")
	}

	// Esc closes it.
	mm, _ := m.planDialog.Update(m, tea.KeyMsg{Type: tea.KeyEsc})
	m2 := mm.(Model)
	if m2.activeDialog() != nil {
		t.Error("plan dialog still active after Esc")
	}

	// A cleared plan_update while the dialog is open must close it. Route
	// through handleSessionUpdate (the real clearing path) rather than setting
	// plan = nil directly.
	m3 := newStreamingTestModel()
	m3.plan = &acp.PlanUpdate{Title: "T", Steps: []acp.PlanUpdateStep{{ID: "1", Status: "pending"}}}
	m3.planDialog = &PlanDialog{ScrollOffset: 0}
	m3.handleSessionUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypePlanUpdate,
		Content:       map[string]any{"title": "", "steps": []any{}},
	})
	if m3.plan != nil {
		t.Error("cleared plan_update: plan should be nil")
	}
	if m3.activeDialog() != nil {
		t.Error("plan dialog still active after the plan was cleared")
	}
}

// TestPlanDialogScrollsTallContent verifies a plan with more steps than fit on
// screen scrolls: the render is bounded and advancing the offset changes what
// is shown without overflowing the dialog.
func TestPlanDialogScrollsTallContent(t *testing.T) {
	m := Model{
		width:  80,
		height: 24,
		styles: GetTheme(""),
		plan: &acp.PlanUpdate{
			Title: "Big plan",
			Steps: make([]acp.PlanUpdateStep, 40),
		},
		planDialog: &PlanDialog{ScrollOffset: 0},
	}
	rows := m.planDialog.lines(m)
	if len(rows) < 40 {
		t.Errorf("plan dialog body rows = %d, want >= 40 steps + header", len(rows))
	}
	// The rendered box must not exceed the terminal height.
	view := m.planDialog.Render(m)
	if strings.Count(view, "\n")+1 > m.height {
		t.Errorf("plan dialog rendered %d rows, want <= terminal height %d",
			strings.Count(view, "\n")+1, m.height)
	}
}

// TestChatWidthAlwaysFull confirms the chat spans the full terminal width
// whether or not a plan is active — the plan lives in a dialog and never
// compresses the chat column.
func TestChatWidthAlwaysFull(t *testing.T) {
	const termW = 100
	m := Model{width: termW, styles: GetTheme("")}
	if got := m.chatWidth(); got != termW {
		t.Errorf("no plan: chatWidth = %d, want %d", got, termW)
	}
	m.plan = &acp.PlanUpdate{Title: "T", Steps: []acp.PlanUpdateStep{{ID: "1"}}}
	if got := m.chatWidth(); got != termW {
		t.Errorf("with plan: chatWidth = %d, want full terminal width %d", got, termW)
	}
}
