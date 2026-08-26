package llamington

import (
	"strings"
	"testing"
	"time"
)

// TestMessageHitBoxCoversEveryLine is the regression guard for the off-by-one
// in the message hit-box. RenderHeight was a newline count, which is one fewer
// than the number of lines a block occupies — so a one-line message got height
// 0 and could not be clicked at all, and every other message lost its last
// line.
func TestMessageHitBoxCoversEveryLine(t *testing.T) {
	cases := []struct {
		name    string
		role    string
		content string
	}{
		{"one-line user", "user", "hello"},
		{"one-line system", "system", "Cancelled."},
		{"one-line assistant", "assistant", "sure"},
		{"multi-line assistant", "assistant", "first para\n\nsecond para"},
		{"command output", "command", "$ ls"},
		{"error", "error", "something broke"},
	}

	for _, tt := range cases {
		m := newStreamingTestModel()
		m.messages = append(m.messages, ChatMessage{
			Role: tt.role, Content: tt.content, Timestamp: time.Now(),
		})
		content := m.renderChat()
		msg := &m.messages[len(m.messages)-1]

		if msg.RenderHeight <= 0 {
			t.Errorf("%s: RenderHeight = %d, so the message has no hit-box at all",
				tt.name, msg.RenderHeight)
			continue
		}

		// Every line the block occupies must resolve back to it.
		lines := strings.Split(content, "\n")
		for y := msg.RenderY; y < msg.RenderY+msg.RenderHeight; y++ {
			if y >= len(lines) {
				t.Errorf("%s: hit-box runs to line %d, past the %d rendered lines",
					tt.name, y, len(lines))
				break
			}
			if cmd := m.handleMessageClick(y - m.viewport.YOffset); cmd == nil {
				t.Errorf("%s: line %d is inside the block but resolves to no message", tt.name, y)
			}
		}
	}
}

// TestOneLineMessageIsClickable is the narrow case the bug made impossible.
func TestOneLineMessageIsClickable(t *testing.T) {
	m := newStreamingTestModel()
	m.messages = append(m.messages, ChatMessage{
		Role: "user", Content: "copy me", Timestamp: time.Now(),
	})
	m.viewport.SetContent(m.renderChat())
	msg := &m.messages[len(m.messages)-1]

	if cmd := m.handleMessageClick(msg.RenderY); cmd == nil {
		t.Fatal("a one-line message cannot be clicked")
	}
}

// TestHitBoxStopsBeforeTheSeparator checks the fix did not over-claim: the
// blank rows between blocks must not belong to the message above them.
func TestHitBoxStopsBeforeTheSeparator(t *testing.T) {
	m := newStreamingTestModel()
	for _, c := range []string{"first", "second"} {
		m.messages = append(m.messages, ChatMessage{
			Role: "user", Content: c, Timestamp: time.Now(),
		})
	}
	m.viewport.SetContent(m.renderChat())

	first := &m.messages[0]
	second := &m.messages[1]

	firstEnd := first.RenderY + first.RenderHeight
	if firstEnd > second.RenderY {
		t.Errorf("first block runs to %d, overlapping the second at %d", firstEnd, second.RenderY)
	}
}
