package llamington

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestClickPlanTabExpands checks the collapsed tab behaves like the button it
// looks like. Before this, Ctrl+P was the only way to bring the panel back.
func TestClickPlanTabExpands(t *testing.T) {
	m := planPanelTestModel()
	m.planCollapsed = true
	m.applyPlanPanelResize()

	x0, y0, _, _, ok := m.planTabRect()
	if !ok {
		t.Fatal("no plan tab rectangle while collapsed with an active plan")
	}

	m = clickAt(m, x0, y0)

	if m.planCollapsed {
		t.Error("clicking the plan tab did not expand the panel")
	}
}

// TestClickPlanTitleCollapses covers the other half of the toggle.
func TestClickPlanTitleCollapses(t *testing.T) {
	m := planPanelTestModel()
	if !m.planPanelVisible() {
		t.Fatal("test setup: panel should be expanded")
	}

	y, ok := m.planTitleRow()
	if !ok {
		t.Fatal("expanded panel reports no title row")
	}

	m = clickAt(m, m.chatWidth()+2, y)

	if !m.planCollapsed {
		t.Error("clicking the panel title did not collapse it")
	}
}

// TestPlanTabRectMatchesOverlay is the geometry guard: planTabRect duplicates
// overlayPanelRight's placement, and a tab drawn somewhere other than where
// the hit-test looks for it is unclickable.
func TestPlanTabRectMatchesOverlay(t *testing.T) {
	m := planPanelTestModel()
	m.planCollapsed = true
	m.applyPlanPanelResize()

	x0, y0, x1, y1, ok := m.planTabRect()
	if !ok {
		t.Fatal("no tab rectangle")
	}

	tab := m.renderPlanTab()
	w, h := measureBlock(tab)

	if x1-x0 != w {
		t.Errorf("rect width %d, tab is %d cells wide", x1-x0, w)
	}
	if y1-y0 != h {
		t.Errorf("rect height %d, tab is %d rows tall", y1-y0, h)
	}
	if x1 != m.width {
		t.Errorf("rect right edge %d, want the terminal edge %d", x1, m.width)
	}
	if y1 != m.chatRows() {
		t.Errorf("rect bottom %d, want the chat area's last row %d", y1, m.chatRows())
	}
}

// TestNoPlanTabRectWithoutAPlan checks the hit-test is inert when nothing is
// drawn, so a click there falls through to the transcript as before.
func TestNoPlanTabRectWithoutAPlan(t *testing.T) {
	m := newStreamingTestModel()
	if _, _, _, _, ok := m.planTabRect(); ok {
		t.Error("reported a plan tab rectangle with no plan")
	}

	m2 := planPanelTestModel() // expanded, so no tab
	if _, _, _, _, ok := m2.planTabRect(); ok {
		t.Error("reported a tab rectangle while the panel is expanded")
	}
}

// TestPlanClickDoesNotStealChatClicks guards the boundary: a click in the chat
// column must still reach the transcript.
func TestPlanClickDoesNotStealChatClicks(t *testing.T) {
	m := planPanelTestModel()
	tc := m.messages[len(m.messages)-1].ToolCall

	mm, _ := m.Update(tea.MouseMsg{
		X: 2, Y: tc.RenderY,
		Button: tea.MouseButtonLeft,
		Action: tea.MouseActionRelease,
	})
	m = mm.(Model)

	if !m.messages[len(m.messages)-1].ToolCall.Expanded {
		t.Error("the plan hit-test swallowed a click meant for the chat")
	}
}
