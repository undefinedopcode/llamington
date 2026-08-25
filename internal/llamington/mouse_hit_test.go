package llamington

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// planPanelTestModel returns a model with an active, expanded plan panel and a
// single tool block at the top of the transcript, so a click's X coordinate
// decides whether it lands in the chat column or on the panel.
func planPanelTestModel() Model {
	m := newStreamingTestModel()
	m.planPanelEnabled = true
	m.planWidth = planPanelWidth
	m.plan = &acp.PlanUpdate{
		Title: "Test plan",
		Steps: []acp.PlanUpdateStep{
			{ID: "1", Title: "First step", Status: "in_progress"},
			{ID: "2", Title: "Second step", Status: "pending"},
		},
	}
	m.applyPlanPanelResize()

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

// TestClickInPlanPanelDoesNotHitChat is the regression guard for the missing X
// bound on the click hit-test. The handler only checked msg.Y, so while the
// plan panel was laid out side by side a click on a plan step fell through to
// the chat hit-test and toggled (or copied) whatever occupied that row.
func TestClickInPlanPanelDoesNotHitChat(t *testing.T) {
	m := planPanelTestModel()
	if !m.planPanelVisible() {
		t.Fatal("test setup: plan panel should be visible")
	}
	tc := m.messages[len(m.messages)-1].ToolCall
	if tc.Expanded {
		t.Fatal("test setup: tool should start collapsed")
	}

	// A click on the tool's row, but out in the panel column.
	panelX := m.chatWidth() + 2
	if panelX >= m.width {
		t.Fatalf("test setup: panel column %d is off screen (width %d)", panelX, m.width)
	}
	m = clickAt(m, panelX, tc.RenderY)

	if m.messages[len(m.messages)-1].ToolCall.Expanded {
		t.Error("click in the plan panel column toggled a chat tool block")
	}
}

// TestClickInChatColumnStillHits guards the other side of the bound: a click
// left of the panel must still reach the chat hit-test.
func TestClickInChatColumnStillHits(t *testing.T) {
	m := planPanelTestModel()
	tc := m.messages[len(m.messages)-1].ToolCall

	m = clickAt(m, 2, tc.RenderY)

	if !m.messages[len(m.messages)-1].ToolCall.Expanded {
		t.Error("click in the chat column did not toggle the tool block")
	}
}
