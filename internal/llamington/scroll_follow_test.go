package llamington

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"strings"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// commandOutputUpdate builds a command_output SessionUpdate carrying text, in
// the generic-map shape json.Unmarshal produces for SessionUpdate.Content.
// Command output flips handleSessionUpdate's "transcript changed" result to
// true, exercising the full re-render path without needing a client.
func commandOutputUpdate(text string) acp.SessionUpdate {
	return acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeCommandOutput,
		Content:       map[string]any{"text": text},
	}
}

// tallTestModel returns a streaming-test model whose transcript is taller
// than the viewport, so scroll position is meaningful.
func tallTestModel() Model {
	m := newStreamingTestModel()
	for i := 0; i < 30; i++ {
		m.messages = append(m.messages, ChatMessage{
			Role:      "system",
			Content:   fmt.Sprintf("line %d", i),
			Timestamp: time.Now(),
		})
	}
	m.viewport.SetContent(m.renderChat())
	m.viewport.GotoBottom()
	return m
}

// TestScrollPreservedDuringSessionUpdate is the regression guard for the
// scroll-yank bug: while the user has scrolled up to read earlier messages,
// an agent-driven transcript change (here a command-output update) must not
// snap the viewport back to the bottom.
func TestScrollPreservedDuringSessionUpdate(t *testing.T) {
	m := tallTestModel()
	m.viewport.GotoTop()
	if m.viewport.AtBottom() {
		t.Fatal("test setup: viewport should not be at bottom after GotoTop")
	}

	mm, _ := m.Update(SessionUpdateMsg{Update: commandOutputUpdate("new output")})
	m = mm.(Model)

	if m.viewport.YOffset != 0 {
		t.Errorf("YOffset = %d after agent update while scrolled up, want 0 (position preserved)", m.viewport.YOffset)
	}
	if m.viewport.AtBottom() {
		t.Error("viewport was yanked to the bottom by an agent-driven update")
	}
}

// TestScrollPreservedDuringStreamTick asserts the throttled streaming render
// also preserves the user's scrollback position mid-turn.
func TestScrollPreservedDuringStreamTick(t *testing.T) {
	m := tallTestModel()
	m.pendingPrompt = true
	m.streamBuffer.WriteString("streaming text that keeps growing")
	m.viewport.GotoTop()

	mm, _ := m.Update(StreamTickMsg{})
	m = mm.(Model)

	if m.viewport.YOffset != 0 {
		t.Errorf("YOffset = %d after stream tick while scrolled up, want 0", m.viewport.YOffset)
	}
}

// TestScrollPreservedOnPromptDone asserts that a turn finishing while the
// user reads scrollback does not snap them to the bottom.
func TestScrollPreservedOnPromptDone(t *testing.T) {
	m := tallTestModel()
	m.pendingPrompt = true
	m.streamBuffer.WriteString("final answer")
	m.viewport.GotoTop()

	mm, _ := m.Update(PromptDoneMsg{})
	m = mm.(Model)

	if m.viewport.YOffset != 0 {
		t.Errorf("YOffset = %d after PromptDoneMsg while scrolled up, want 0", m.viewport.YOffset)
	}
	// The flush itself must still have happened.
	found := false
	for _, msg := range m.messages {
		if msg.Role == "assistant" && strings.Contains(msg.Content, "final answer") {
			found = true
		}
	}
	if !found {
		t.Error("assistant message was not flushed on PromptDoneMsg")
	}
}

// TestFollowModeResumesAtBottom asserts the flip side: when the user is at
// the bottom (the resting position), new content still auto-scrolls so the
// live transcript is followed.
func TestFollowModeResumesAtBottom(t *testing.T) {
	m := tallTestModel()
	if !m.viewport.AtBottom() {
		t.Fatal("test setup: viewport should start at bottom")
	}

	mm, _ := m.Update(SessionUpdateMsg{Update: commandOutputUpdate("appended while following")})
	m = mm.(Model)

	if !m.viewport.AtBottom() {
		t.Error("viewport did not follow new content while at the bottom")
	}
}

// TestResizeKeepsScrollPosition is the regression guard for resumed
// transcripts opening at the top: a resize (which a restored Rex pane gets
// right after its transcript loads) used to replace the viewport and reset
// it to the top. A view at the bottom must stay there; one scrolled to the
// top must not be yanked to the bottom.
func TestResizeKeepsScrollPosition(t *testing.T) {
	m := tallTestModel()
	mm, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	m = mm.(Model)
	m.viewport.GotoBottom()
	mm, _ = m.Update(tea.WindowSizeMsg{Width: 90, Height: 16})
	m = mm.(Model)
	if !m.viewport.AtBottom() {
		t.Fatalf("at bottom before the resize, YOffset %d after", m.viewport.YOffset)
	}

	m.viewport.GotoTop()
	mm, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = mm.(Model)
	if m.viewport.YOffset != 0 {
		t.Fatalf("at the top before the resize, YOffset %d after", m.viewport.YOffset)
	}
}
