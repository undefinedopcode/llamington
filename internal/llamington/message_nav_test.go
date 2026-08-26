package llamington

import (
	"fmt"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// navTestModel returns a transcript of alternating replies and tool blocks,
// tall enough that message boundaries are spread across several screens.
func navTestModel() Model {
	m := newStreamingTestModel()
	for i := 0; i < 12; i++ {
		m.messages = append(m.messages, ChatMessage{
			Role:      "user",
			Content:   fmt.Sprintf("question %d", i),
			Timestamp: time.Now(),
		})
		m.messages = append(m.messages, ChatMessage{
			Role:      "tool",
			Timestamp: time.Now(),
			ToolCall:  &ToolCallState{ID: fmt.Sprintf("t%d", i), Title: "Read", Status: "completed"},
		})
		m.messages = append(m.messages, ChatMessage{
			Role:      "assistant",
			Content:   fmt.Sprintf("answer %d\n\nwith a second paragraph", i),
			Timestamp: time.Now(),
		})
	}
	m.viewport.SetContent(m.renderChat())
	m.viewport.GotoTop()
	return m
}

func TestMessageStartsAreOrderedAndCoverBothKinds(t *testing.T) {
	m := navTestModel()
	starts := m.messageStarts()

	if len(starts) < 30 {
		t.Fatalf("collected %d block starts for 36 blocks", len(starts))
	}
	for i := 1; i < len(starts); i++ {
		if starts[i] < starts[i-1] {
			t.Fatalf("block starts are not ordered: %d after %d", starts[i], starts[i-1])
		}
	}
}

// TestCtrlDownWalksMessageBoundaries checks each press lands on an actual
// block start rather than an arbitrary line.
func TestCtrlDownWalksMessageBoundaries(t *testing.T) {
	m := navTestModel()
	starts := m.messageStarts()
	inStarts := func(y int) bool {
		for _, s := range starts {
			if s == y {
				return true
			}
		}
		return false
	}

	prev := m.viewport.YOffset
	for i := 0; i < 8; i++ {
		mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlDown})
		m = mm.(Model)
		y := m.viewport.YOffset

		if y == prev {
			// Reached the bottom; nothing more to check.
			break
		}
		if y < prev {
			t.Fatalf("Ctrl+Down moved backwards: %d -> %d", prev, y)
		}
		if !inStarts(y) && !m.viewport.AtBottom() {
			t.Errorf("Ctrl+Down landed on line %d, which is not a block start", y)
		}
		prev = y
	}
}

func TestCtrlUpWalksBackwards(t *testing.T) {
	m := navTestModel()
	m.viewport.GotoBottom()
	start := m.viewport.YOffset

	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlUp})
	m = mm.(Model)

	if m.viewport.YOffset >= start {
		t.Errorf("Ctrl+Up did not move up from %d (now %d)", start, m.viewport.YOffset)
	}
}

// TestMessageNavStopsAtTheEnds checks it clamps rather than wrapping —
// wrapping from the top of a long transcript to the bottom is disorienting
// when the gesture was "go up one more".
func TestMessageNavStopsAtTheEnds(t *testing.T) {
	m := navTestModel()
	m.viewport.GotoTop()
	for i := 0; i < 5; i++ {
		mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlUp})
		m = mm.(Model)
	}
	if m.viewport.YOffset != 0 {
		t.Errorf("Ctrl+Up at the top moved to %d, want 0", m.viewport.YOffset)
	}

	m.viewport.GotoBottom()
	bottom := m.viewport.YOffset
	for i := 0; i < 60; i++ {
		mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlDown})
		m = mm.(Model)
	}
	if m.viewport.YOffset != bottom {
		t.Errorf("Ctrl+Down at the bottom moved to %d, want %d", m.viewport.YOffset, bottom)
	}
}

// TestMessageNavOnEmptyTranscript guards the no-blocks case.
func TestMessageNavOnEmptyTranscript(t *testing.T) {
	m := newStreamingTestModel()
	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlUp})
	m = mm.(Model)
	mm, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlDown})
	m = mm.(Model)
	if m.viewport.YOffset != 0 {
		t.Errorf("navigating an empty transcript moved to %d", m.viewport.YOffset)
	}
}
