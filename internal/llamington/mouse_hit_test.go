package llamington

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// TestClickInChatColumnStillHits guards that a click in the chat column still
// reaches the chat hit-test. With the plan moved to a dialog (an overlay), the
// chat spans the full terminal width and never yields clicks to a side panel.
func TestClickInChatColumnStillHits(t *testing.T) {
	m := planPanelTestModel()
	tc := m.messages[len(m.messages)-1].ToolCall

	m = clickAt(m, 2, tc.RenderY)

	if !m.messages[len(m.messages)-1].ToolCall.Expanded {
		t.Error("click in the chat column did not toggle the tool block")
	}
}

// TestHoverUnderlinesToolHeader checks the hover affordance: moving the
// pointer over a tool block marks it hovered, and the rendered header swaps
// its status bullet for a disclosure chevron.
func TestHoverUnderlinesToolHeader(t *testing.T) {
	m := newStreamingTestModel()
	m.messages = append(m.messages, ChatMessage{
		Role:      "tool",
		Timestamp: time.Now(),
		ToolCall:  &ToolCallState{ID: "t1", Title: "Read", Status: "completed"},
	})
	m.viewport.SetContent(m.renderChat())
	tc := m.messages[len(m.messages)-1].ToolCall

	if strings.Contains(m.renderToolCall(tc), "▸") {
		t.Fatal("test setup: unhovered header already shows the hover chevron")
	}

	mm, _ := m.Update(tea.MouseMsg{X: 2, Y: tc.RenderY, Action: tea.MouseActionMotion})
	m = mm.(Model)

	if m.hoveredToolID != "t1" {
		t.Fatalf("hoveredToolID = %q after hovering the tool, want %q", m.hoveredToolID, "t1")
	}
	if !strings.Contains(m.renderToolCall(tc), "▸") {
		t.Error("hovered tool header did not show the disclosure chevron")
	}
}

// TestHoverClearsBelowChat checks the pointer moving below the chat area (onto
// the status row) drops the hover, rather than leaving the last header stuck
// underlined.
func TestHoverClearsBelowChat(t *testing.T) {
	m := planPanelTestModel()
	tc := m.messages[len(m.messages)-1].ToolCall

	mm, _ := m.Update(tea.MouseMsg{X: 2, Y: tc.RenderY, Action: tea.MouseActionMotion})
	m = mm.(Model)
	if m.hoveredToolID == "" {
		t.Fatal("test setup: pointer over the tool block did not set a hover")
	}

	// Move below the chat area, onto the status row.
	mm, _ = m.Update(tea.MouseMsg{X: 2, Y: m.height - chatViewportHeightOff, Action: tea.MouseActionMotion})
	m = mm.(Model)

	if m.hoveredToolID != "" {
		t.Errorf("hoveredToolID = %q with the pointer on the status row, want empty", m.hoveredToolID)
	}
}
