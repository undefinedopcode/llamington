package llamington

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// planPanelTestModel returns a model with an active plan and a single tool
// block at the top of the transcript. With the plan moved to a dialog, the
// chat still spans the full width; the plan is reached via the status chip or
// Ctrl+P.
func planPanelTestModel() Model {
	m := newStreamingTestModel()
	m.plan = &acp.PlanUpdate{
		Title: "Test plan",
		Steps: []acp.PlanUpdateStep{
			{ID: "1", Title: "First step", Status: "in_progress"},
			{ID: "2", Title: "Second step", Status: "pending"},
		},
	}
	m.messages = append(m.messages, ChatMessage{
		Role:      "tool",
		Timestamp: time.Now(),
		ToolCall: &ToolCallState{
			ID:     "t1",
			Title:  "Read",
			Status: "completed",
		},
	})
	m.viewport.SetContent(m.renderChat())
	return m
}

// clickAt drives a left-button release at the given cell through Update.
func clickAt(m Model, x, y int) Model {
	mm, _ := m.Update(tea.MouseMsg{
		X:      x,
		Y:      y,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionRelease,
	})
	return mm.(Model)
}

// TestClickPlanChipOpensDialog checks the plan chip in the status row opens the
// plan dialog on click. The status row sits one line below the chat area.
func TestClickPlanChipOpensDialog(t *testing.T) {
	m := planPanelTestModel()
	if m.planDialog != nil {
		t.Fatal("test setup: plan dialog should start closed")
	}
	// Find the chip's column from the resolved status layout.
	layout := m.statusLayoutOf()
	chipCol := -1
	col := layout.PartsStart()
	for _, p := range layout.Parts {
		if p.Action == statusActionPlan {
			chipCol = col
			break
		}
		col += p.Width + len(statusSep)
	}
	if chipCol < 0 {
		t.Fatal("no plan chip in the status row")
	}
	m = clickAt(m, chipCol, m.height-chatViewportHeightOff)
	if m.planDialog == nil {
		t.Error("clicking the plan chip did not open the plan dialog")
	}
}

// TestClickPlanChipRequiresAPlan checks the plan action is inert when no plan
// exists, so a stray click there never opens an empty dialog.
func TestClickPlanChipRequiresAPlan(t *testing.T) {
	m := newStreamingTestModel()
	if m.planDialog != nil {
		t.Fatal("test setup: plan dialog should start closed")
	}
	mm, handled := m.runStatusAction(statusActionPlan)
	if !handled {
		t.Fatal("statusActionPlan not handled")
	}
	if m.planDialog != nil {
		t.Error("statusActionPlan opened a dialog with no plan")
	}
	_ = mm // a listener cmd is expected
}

// TestCtrlPTogglesPlanDialog checks Ctrl+P opens the dialog when a plan is
// active and closes it when already open.
func TestCtrlPTogglesPlanDialog(t *testing.T) {
	m := planPanelTestModel()
	if m.planDialog != nil {
		t.Fatal("test setup: plan dialog should start closed")
	}

	// First Ctrl+P opens it.
	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	m = mm.(Model)
	if m.planDialog == nil {
		t.Fatal("Ctrl+P did not open the plan dialog with an active plan")
	}

	// Second Ctrl+P closes it.
	mm, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	m = mm.(Model)
	if m.planDialog != nil {
		t.Error("Ctrl+P did not close the plan dialog")
	}
}

// TestCtrlPNoopWithoutPlan checks Ctrl+P is a no-op when no plan is active.
func TestCtrlPNoopWithoutPlan(t *testing.T) {
	m := newStreamingTestModel()
	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	m = mm.(Model)
	if m.planDialog != nil {
		t.Error("Ctrl+P opened a plan dialog with no plan")
	}
}
