package llamington

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// searchTestModel returns a model with a transcript containing three messages
// that match "needle" and some that don't.
func searchTestModel() Model {
	m := newStreamingTestModel()
	m.height = 24
	for i, text := range []string{
		"first needle here", "no match", "second needle", "still nothing", "third needle",
	} {
		role := "assistant"
		if i%2 == 1 {
			role = "user"
		}
		m.messages = append(m.messages, ChatMessage{Role: role, Content: text, Timestamp: time.Now()})
	}
	m.viewport.SetContent(m.renderChat())
	m.searchDialog = newSearchDialog()
	return m
}

// typeQuery feeds a query into the open search dialog.
func typeQuery(m Model, q string) Model {
	for _, r := range q {
		mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = mm.(Model)
	}
	return m
}

// TestSearchWalksMatchesBothWays is the guard for the missing previous-match
// binding: overshooting the hit you wanted used to mean cycling forward
// through every remaining match to come back to it.
func TestSearchWalksMatchesBothWays(t *testing.T) {
	m := searchTestModel()
	m = typeQuery(m, "needle")

	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mm.(Model)
	d := m.searchDialog
	if len(d.Matches) != 3 {
		t.Fatalf("found %d matches, want 3", len(d.Matches))
	}
	if d.Cursor != 0 {
		t.Fatalf("first Enter landed on match %d, want 0", d.Cursor)
	}

	mm, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = mm.(Model)
	if m.searchDialog.Cursor != 1 {
		t.Errorf("Down moved to match %d, want 1", m.searchDialog.Cursor)
	}

	mm, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = mm.(Model)
	if m.searchDialog.Cursor != 0 {
		t.Errorf("Up moved to match %d, want 0", m.searchDialog.Cursor)
	}

	// Both directions wrap.
	mm, _ = m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = mm.(Model)
	if m.searchDialog.Cursor != 2 {
		t.Errorf("Up from the first match landed on %d, want 2 (wrap)", m.searchDialog.Cursor)
	}
	mm, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = mm.(Model)
	if m.searchDialog.Cursor != 0 {
		t.Errorf("Down from the last match landed on %d, want 0 (wrap)", m.searchDialog.Cursor)
	}
}

// TestSearchBarSitsBelowTheMatch is the regression guard for the find bar
// covering its own result: it was centred, and jumpToMatch scrolls the match
// toward the top, so the box landed squarely over the region just revealed.
func TestSearchBarSitsBelowTheMatch(t *testing.T) {
	m := searchTestModel()
	d := m.searchDialog

	if got := dialogAnchorOf(d); got != anchorBottomLeft {
		t.Fatalf("search dialog anchor = %v, want anchorBottomLeft", got)
	}

	_, boxY := m.dialogOrigin(d, d.Render(m))
	_, boxH := measureBlock(d.Render(m))

	// jumpToMatch lands the match at the top of the viewport, so the bar must
	// begin well below the top of the chat area.
	if boxY <= 0 {
		t.Errorf("find bar starts at row %d, i.e. over the top of the transcript", boxY)
	}
	if boxY+boxH > m.chatRows() {
		t.Errorf("find bar bottom at %d runs past the chat area at %d", boxY+boxH, m.chatRows())
	}
}

// TestSearchRetainsCentredDialogs checks the anchor is opt-in and the other
// dialogs are unaffected.
func TestSearchRetainsCentredDialogs(t *testing.T) {
	m := permissionTestModel()
	if got := dialogAnchorOf(m.permDialog); got != anchorCenter {
		t.Errorf("permission dialog anchor = %v, want anchorCenter", got)
	}
}

func TestSearchHintMentionsBothDirections(t *testing.T) {
	m := searchTestModel()
	m = typeQuery(m, "needle")
	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mm.(Model)

	out := m.searchDialog.Render(m)
	if !strings.Contains(out, "↑/↓") {
		t.Error("search hints do not mention walking matches in both directions")
	}
	if !strings.Contains(out, "1/3") {
		t.Error("search dialog does not report the match position")
	}
}
