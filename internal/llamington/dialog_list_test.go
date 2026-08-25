package llamington

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestWindowForShortListShowsEverything(t *testing.T) {
	w := windowFor(4, 2, 10)
	if w.Start != 0 || w.End != 4 {
		t.Errorf("window = [%d,%d), want [0,4)", w.Start, w.End)
	}
	if w.Above != 0 || w.Below != 0 {
		t.Errorf("Above/Below = %d/%d, want 0/0 for a list that fits", w.Above, w.Below)
	}
}

func TestWindowForKeepsSelectionVisible(t *testing.T) {
	const total, maxVisible = 40, 7
	for selected := 0; selected < total; selected++ {
		w := windowFor(total, selected, maxVisible)
		if selected < w.Start || selected >= w.End {
			t.Fatalf("selected %d outside window [%d,%d)", selected, w.Start, w.End)
		}
		if got := w.End - w.Start; got != maxVisible {
			t.Fatalf("selected %d: window height %d, want %d", selected, got, maxVisible)
		}
		if w.Above != w.Start || w.Below != total-w.End {
			t.Fatalf("selected %d: Above/Below = %d/%d, want %d/%d",
				selected, w.Above, w.Below, w.Start, total-w.End)
		}
	}
}

func TestWindowForClampsToEnds(t *testing.T) {
	first := windowFor(40, 0, 7)
	if first.Start != 0 || first.Above != 0 {
		t.Errorf("first item: window starts at %d (above %d), want 0/0", first.Start, first.Above)
	}
	last := windowFor(40, 39, 7)
	if last.End != 40 || last.Below != 0 {
		t.Errorf("last item: window ends at %d (below %d), want 40/0", last.End, last.Below)
	}
}

func TestWindowForOutOfRangeSelection(t *testing.T) {
	// A stale cursor must not produce a window outside the list.
	for _, selected := range []int{-5, 99} {
		w := windowFor(20, selected, 5)
		if w.Start < 0 || w.End > 20 || w.End-w.Start != 5 {
			t.Errorf("selected %d: window [%d,%d) out of bounds for 20 items", selected, w.Start, w.End)
		}
	}
}

// TestSessionPickerReachesLateSessions is the regression guard for the
// unreachable-session bug. The picker rendered a fixed first-10 slice with a
// static "... and N more" footer, so moving the cursor to session 11+ selected
// an entry that was never drawn.
func TestSessionPickerReachesLateSessions(t *testing.T) {
	m := newStreamingTestModel()
	m.height = 40

	var sessions []SessionItem
	for i := 0; i < 25; i++ {
		sessions = append(sessions, SessionItem{
			Path:      fmt.Sprintf("/tmp/session-%d.jsonl", i),
			Preview:   fmt.Sprintf("session-preview-%d", i),
			StartTime: time.Now(),
		})
	}
	d := &SessionDialog{Sessions: sessions, Selected: 24}

	out := d.Render(m)

	if !strings.Contains(out, "session-preview-24") {
		t.Error("last session is not rendered when selected; window did not scroll")
	}
	if !strings.Contains(out, "↑") {
		t.Error("scrolled list did not show the 'more above' affordance")
	}
	// The hint row must survive — it was the thing that fell off the frame.
	if !strings.Contains(out, "[Esc] Cancel") {
		t.Error("key hints missing from a scrolled session picker")
	}
}
