package llamington

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// TestMeterBarWidthIsConstant is the budget guard: the status row reserves the
// meter's width, so a bar that came out short or long at some fill level would
// push the row off its column.
func TestMeterBarWidthIsConstant(t *testing.T) {
	for _, n := range []int{1, 4, 8, 20} {
		for i := 0; i <= 1000; i++ {
			pct := float64(i) / 1000
			if got := ansi.StringWidth(meterBar(pct, n)); got != n {
				t.Fatalf("n=%d pct=%.3f: bar is %d cells, want %d", n, pct, got, n)
			}
		}
	}
}

func TestMeterBarEndpoints(t *testing.T) {
	if got := meterBar(0, 8); got != strings.Repeat("░", 8) {
		t.Errorf("empty bar = %q, want all shade", got)
	}
	if got := meterBar(1, 8); got != strings.Repeat("█", 8) {
		t.Errorf("full bar = %q, want all blocks", got)
	}
	// Out-of-range input clamps rather than producing a malformed bar.
	if got := meterBar(-0.5, 8); got != strings.Repeat("░", 8) {
		t.Errorf("negative fill = %q, want an empty bar", got)
	}
	if got := meterBar(2, 8); got != strings.Repeat("█", 8) {
		t.Errorf("over-full fill = %q, want a full bar", got)
	}
}

// TestMeterBarMovesWithinACell is the point of the change: at whole-cell
// granularity an 8-cell meter has 8 positions and sits motionless through most
// of a turn. Eighths give it 64, so a small change in usage is visible.
func TestMeterBarMovesWithinACell(t *testing.T) {
	// Three fills inside the same whole cell (between 2/8 and 3/8 of the bar)
	// must render differently.
	a := meterBar(0.26, 8)
	b := meterBar(0.30, 8)
	c := meterBar(0.34, 8)
	if a == b && b == c {
		t.Errorf("meter did not move within a cell: %q / %q / %q", a, b, c)
	}
}

func TestMeterBarMonotonic(t *testing.T) {
	// Filled weight must never decrease as usage rises.
	weight := func(s string) int {
		w := 0
		for _, r := range s {
			switch {
			case r == '█':
				w += 8
			case r == '░':
			default:
				for i, g := range eighthBlocks {
					if i > 0 && string(r) == g {
						w += i
					}
				}
			}
		}
		return w
	}
	prev := -1
	for i := 0; i <= 800; i++ {
		w := weight(meterBar(float64(i)/800, 8))
		if w < prev {
			t.Fatalf("fill went backwards at pct=%.4f", float64(i)/800)
		}
		prev = w
	}
}

// TestContextBarRendersAtEveryBand walks the color bands to check none of them
// produce a malformed bar.
func TestContextBarRendersAtEveryBand(t *testing.T) {
	withTrueColor(t)
	m := newStreamingTestModel()
	m.contextMaxTokens = 1000

	for _, used := range []int{1, 300, 590, 610, 840, 860, 999, 1000} {
		m.contextTokens = used
		out := ansi.Strip(m.renderContextBar())
		if !strings.HasPrefix(out, "ctx ") {
			t.Errorf("used=%d: bar %q lost its label", used, out)
		}
		if got := ansi.StringWidth(out); got != len("ctx ")+8 {
			t.Errorf("used=%d: bar %q is %d cells wide", used, out, got)
		}
	}
}
