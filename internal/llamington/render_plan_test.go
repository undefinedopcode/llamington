package llamington

import (
	"strings"
	"testing"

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

	// An empty plan (cleared) must report false so the panel hides.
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

// TestRenderPlanPanelShape verifies the rendered panel contains the title, a
// progress bar, and each step with its status icon — the minimum a user can
// rely on seeing. It does not assert exact layout (the bordered box adds
// ANSI/border chars) so it stays robust to style tweaks.
func TestRenderPlanPanelShape(t *testing.T) {
	m := Model{
		styles:    GetTheme(""),
		planWidth: planPanelWidth,
		plan: &acp.PlanUpdate{
			Title: "Ship it",
			Steps: []acp.PlanUpdateStep{
				{ID: "step-1", Title: "Write the code", Status: "completed"},
				{ID: "step-2", Title: "Review", Status: "in_progress", Description: "with care"},
				{ID: "step-3", Title: "Merge", Status: "pending"},
			},
		},
	}
	got := m.renderPlanPanel()
	if got == "" {
		t.Fatal("renderPlanPanel returned empty for an active plan")
	}
	plain := stripANSI(got)
	for _, want := range []string{"Ship it", "✓", "→", "○", "with care", "1/3"} {
		if !strings.Contains(plain, want) {
			t.Errorf("panel missing %q\n--- panel ---\n%s", want, plain)
		}
	}
}

// TestRenderPlanPanelEmptyWhenNoPlan confirms the renderer returns "" when no
// plan is active, so View() skips the panel.
func TestRenderPlanPanelEmptyWhenNoPlan(t *testing.T) {
	m := Model{styles: GetTheme(""), planWidth: planPanelWidth}
	if got := m.renderPlanPanel(); got != "" {
		t.Errorf("renderPlanPanel = %q, want empty when no plan", got)
	}
	m.planCollapsed = true
	if got := m.renderPlanPanel(); got != "" {
		t.Errorf("renderPlanPanel = %q, want empty when no plan (collapsed)", got)
	}
}

// TestRenderPlanTabCollapsed confirms the collapsed state renders the tab (not
// the full panel) when a plan is active, and the tab carries the done/total
// count.
func TestRenderPlanTabCollapsed(t *testing.T) {
	m := Model{
		styles:       GetTheme(""),
		planWidth:    planPanelWidth,
		planCollapsed: true,
		plan: &acp.PlanUpdate{
			Title: "T",
			Steps: []acp.PlanUpdateStep{
				{ID: "1", Status: "completed"},
				{ID: "2", Status: "pending"},
			},
		},
	}
	got := m.renderPlanTab()
	if got == "" {
		t.Fatal("renderPlanTab returned empty for collapsed tab with active plan")
	}
	if strings.Contains(stripANSI(got), "─────") {
		t.Errorf("collapsed tab should not carry the bordered body separator:\n%s", got)
	}
	if !strings.Contains(stripANSI(got), "1/2") {
		t.Errorf("collapsed tab missing done/total count:\n%s", got)
	}
}

// TestPlanAllocationChatWidth verifies the side-by-side width model: with the
// panel expanded the chat narrows by the panel width + 1-col gutter (capped at
// half the terminal), and with the panel collapsed or absent the chat gets the
// full width. The collapsed tab is an overlay and must not claim layout width.
func TestPlanAllocationChatWidth(t *testing.T) {
	const termW = 100
	m := Model{width: termW, planWidth: planPanelWidth, planPanelEnabled: true}

	// No plan: chat gets full width.
	if got := m.chatWidth(); got != termW {
		t.Errorf("no plan: chatWidth = %d, want %d", got, termW)
	}

	// Collapsed tab: still full width (tab is an overlay, no layout claim).
	m.plan = &acp.PlanUpdate{Title: "T", Steps: []acp.PlanUpdateStep{{ID: "1"}}}
	m.planCollapsed = true
	if got := m.chatWidth(); got != termW {
		t.Errorf("collapsed: chatWidth = %d, want %d (tab overlays, no layout claim)", got, termW)
	}

	// Expanded: chat narrows by planWidth + gutter.
	m.planCollapsed = false
	want := termW - (planPanelWidth + 1)
	if got := m.chatWidth(); got != want {
		t.Errorf("expanded: chatWidth = %d, want %d", got, want)
	}
}

// TestPlanPanelDisabledByDefault confirms the feature flag gates the panel:
// with planPanelEnabled false (the default), an active+expanded plan does NOT
// narrow the chat, so a stray plan_update can never disrupt the layout while
// the feature is off.
func TestPlanPanelDisabledByDefault(t *testing.T) {
	const termW = 100
	m := Model{
		width:     termW,
		planWidth: planPanelWidth,
		plan:      &acp.PlanUpdate{Title: "T", Steps: []acp.PlanUpdateStep{{ID: "1"}}},
		// planPanelEnabled left at its zero value (false)
	}
	if m.planPanelVisible() {
		t.Error("planPanelVisible = true with feature disabled, want false")
	}
	if got := m.chatWidth(); got != termW {
		t.Errorf("disabled: chatWidth = %d, want full width %d", got, termW)
	}
}

// TestPlanAllocationCappedAtHalfWidth checks the panel never takes more than
// half the terminal, so the chat stays at least as wide as the panel on a
// narrow terminal.
func TestPlanAllocationCappedAtHalfWidth(t *testing.T) {
	const termW = 50
	m := Model{
		width:        termW,
		planWidth:    planPanelWidth, // 32, which is > half of 50
		plan:         &acp.PlanUpdate{Title: "T", Steps: []acp.PlanUpdateStep{{ID: "1"}}},
		planCollapsed: false,
	}
	alloc := m.planAllocation()
	if alloc > termW/2 {
		t.Errorf("planAllocation = %d, want <= %d (half terminal)", alloc, termW/2)
	}
}

// TestJoinSideBySideWidth checks the side-by-side join produces rows of exactly
// leftWidth + 1 (gutter) + rightWidth columns, and that both blocks' content
// appears in the right columns.
func TestJoinSideBySideWidth(t *testing.T) {
	m := Model{width: 80, planWidth: 30}
	left := "AAAA\nBBBB\nCCCC"
	right := "XX\nYY"
	got := m.joinSideBySide(left, right, 40, 30)
	rows := strings.Split(got, "\n")
	// Max(left=3, right=2) rows.
	if len(rows) != 3 {
		t.Fatalf("row count = %d, want 3", len(rows))
	}
	for i, row := range rows {
		if w := visibleWidth(row); w != 40+1+30 {
			t.Errorf("row %d width = %d, want %d", i, w, 40+1+30)
		}
	}
	// First row: left content on the left, right content after the gutter.
	if !strings.HasPrefix(stripANSI(rows[0]), "AAAA") {
		t.Errorf("row 0 left = %q, want AAAA prefix", rows[0])
	}
	// The right block's first row "XX" should sit after 40 cols + gutter.
	rightRegion := visibleCells(stripANSI(rows[0]), 41, 41+30)
	if !strings.HasPrefix(strings.TrimLeft(rightRegion, " "), "XX") {
		t.Errorf("row 0 right region = %q, want XX prefix", rightRegion)
	}
}

// TestPlanViewportScrollsTallContent checks that feeding a plan taller than the
// viewport into the plan viewport doesn't overflow: the viewport clips to its
// height and the content is scrollable (TotalLines > VisibleLineCount).
func TestPlanViewportScrollsTallContent(t *testing.T) {
	const termW, termH = 80, 24
	m := Model{
		width:     termW,
		height:    termH,
		planWidth: planPanelWidth,
		styles:    GetTheme(""),
		plan: &acp.PlanUpdate{
			Title: "Big plan",
			Steps: make([]acp.PlanUpdateStep, 40), // tall enough to overflow
		},
	}
	m.applyPlanPanelResize()
	m.refreshPlanViewport()
	// The plan viewport was sized to the chat height (24-6 = 18 rows).
	if m.planViewport.Height != termH-chatViewportHeightOff {
		t.Fatalf("plan viewport height = %d, want %d", m.planViewport.Height, termH-chatViewportHeightOff)
	}
	// Content should be taller than the viewport (40 steps + header >> 18 rows).
	if m.planViewport.TotalLineCount() <= m.planViewport.VisibleLineCount() {
		t.Errorf("plan content not scrollable: total %d <= visible %d",
			m.planViewport.TotalLineCount(), m.planViewport.VisibleLineCount())
	}
	// The visible view must not exceed the viewport height.
	view := m.planViewport.View()
	viewRows := strings.Count(view, "\n") + 1
	if viewRows > m.planViewport.Height {
		t.Errorf("plan view rows = %d, want <= viewport height %d", viewRows, m.planViewport.Height)
	}
}

// TestPlanUpdateResizesChatViewport is a regression test for the bug where a
// plan_update that brought the panel into view (nil -> plan) refreshed only the
// plan viewport and never rebuilt the chat viewport at the narrower chatWidth().
// The chat viewport kept its full terminal-width content, so the side-by-side
// join in View() overflowed the frame and pushed the panel off the right edge.
// handleSessionUpdate must rebuild the chat viewport on the visibility
// transition (mirroring the Ctrl+P toggle), but not on a mere step-status
// update while the panel is already visible (to preserve the user's scroll).
func TestPlanUpdateResizesChatViewport(t *testing.T) {
	const termW, termH = 100, 24
	m := &Model{
		width:            termW,
		height:           termH,
		planWidth:        planPanelWidth,
		planPanelEnabled: true, // feature is off by default; opt in for this test
		styles:           GetTheme(""),
	}
	// Seed a full-width chat viewport, as WindowSizeMsg would before any plan.
	m.applyPlanPanelResize() // no plan -> chat viewport at full width
	if m.viewport.Width != termW {
		t.Fatalf("seed chat viewport width = %d, want full terminal width %d", m.viewport.Width, termW)
	}

	// First plan_update: panel appears. The chat viewport must be rebuilt at
	// the narrower chatWidth() (terminal - planWidth - gutter).
	m.handleSessionUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypePlanUpdate,
		Content: map[string]any{
			"title": "T",
			"steps": []any{
				map[string]any{"id": "1", "title": "Step one", "status": "pending"},
			},
		},
	})
	if m.plan == nil {
		t.Fatal("plan_update: plan was not set")
	}
	wantChat := m.chatWidth() // termW - planPanelWidth - 1
	if m.viewport.Width != wantChat {
		t.Errorf("after plan appears: chat viewport width = %d, want %d (narrowed by panel allocation)",
			m.viewport.Width, wantChat)
	}
	// The plan viewport must carry the rendered plan.
	if m.planViewport.TotalLineCount() == 0 {
		t.Errorf("after plan appears: plan viewport has no content")
	}

	// A subsequent step-status plan_update (panel already visible) must NOT
	// rebuild the chat viewport — that would reset the user's scroll position
	// on every step completion. Record the current chat viewport width and
	// confirm it is unchanged after advancing a step to in_progress.
	chatWidthBefore := m.viewport.Width
	m.handleSessionUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypePlanUpdate,
		Content: map[string]any{
			"title": "T",
			"steps": []any{
				map[string]any{"id": "1", "title": "Step one", "status": "in_progress"},
			},
		},
	})
	if m.viewport.Width != chatWidthBefore {
		t.Errorf("step-status update rebuilt the chat viewport (width %d -> %d); want it preserved while panel stays visible",
			chatWidthBefore, m.viewport.Width)
	}

	// A cleared plan_update (empty title, no steps) must drop the panel and
	// restore the chat viewport to full width.
	m.handleSessionUpdate(acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypePlanUpdate,
		Content:       map[string]any{"title": "", "steps": []any{}},
	})
	if m.plan != nil {
		t.Error("cleared plan_update: plan should be nil")
	}
	if m.viewport.Width != termW {
		t.Errorf("after plan clears: chat viewport width = %d, want full terminal width %d", m.viewport.Width, termW)
	}
}