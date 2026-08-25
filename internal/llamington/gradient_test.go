package llamington

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/charmbracelet/x/ansi"
)

// withTrueColor forces the truecolor profile for the duration of a test.
// lipgloss picks its profile from the environment, and under `go test` the
// output is a pipe, so the default is Ascii — which is a real code path
// (gradientRun degrades to a plain run) but not the one being measured here.
func withTrueColor(t *testing.T) {
	t.Helper()
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
}

func TestGradientRunVisibleWidth(t *testing.T) {
	withTrueColor(t)
	for _, n := range []int{1, 2, 7, 60} {
		run := gradientRun("┄", n, "#87CEEB", "#1e1e1e")
		if got := ansi.StringWidth(run); got != n {
			t.Errorf("n=%d: visible width %d, want %d", n, got, n)
		}
	}
	if got := gradientRun("┄", 0, "#87CEEB", "#1e1e1e"); got != "" {
		t.Errorf("n=0 produced %q, want empty", got)
	}
}

// TestGradientRunEndpoints checks the run actually starts at `from` and lands
// on `to` — a gradient that never reaches either end is just a tint.
func TestGradientRunEndpoints(t *testing.T) {
	withTrueColor(t)
	const from, to = "#ff0000", "#0000ff"
	run := gradientRun("┄", 12, from, to)

	if want := hexToAnsiForeground(from); !strings.HasPrefix(run, want) {
		t.Errorf("run does not open with the `from` color %q", from)
	}
	if want := hexToAnsiForeground(to); !strings.Contains(run, want) {
		t.Errorf("run never reaches the `to` color %q", to)
	}
}

// TestGradientRunClosesItsColor guards against the rule leaking its color into
// whatever follows it on the row (the summary text, the ░▒▓█ terminator).
func TestGradientRunClosesItsColor(t *testing.T) {
	withTrueColor(t)
	run := gradientRun("┄", 8, "#87CEEB", "#1e1e1e")
	if !strings.HasSuffix(run, "\x1b[0m") {
		t.Error("gradient run does not end with a reset")
	}
}

// TestGradientRunCollapsesDuplicateSequences is what keeps the run cheap on
// low-color terminals: neighbouring steps quantise to the same palette entry
// and must not each re-emit it. On a 16-color profile a 40-cell run of one
// accent should collapse to a handful of escapes, not 40.
func TestGradientRunCollapsesDuplicateSequences(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	run := gradientRun("┄", 40, "#87CEEB", "#1e1e1e")
	// One trailing reset is expected; the rest are color changes.
	if n := strings.Count(run, "\x1b["); n > 12 {
		t.Errorf("16-color run emitted %d escapes for 40 cells; duplicates are not being collapsed", n)
	}
}

// TestGradientRunWithoutColorProfile covers the degradation path: with no
// color available the rule still occupies the right number of cells, just
// unstyled.
func TestGradientRunWithoutColorProfile(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	run := gradientRun("┄", 10, "#87CEEB", "#1e1e1e")
	if run != strings.Repeat("┄", 10) {
		t.Errorf("colorless run = %q, want a plain 10-cell rule", run)
	}
}

// TestStatusRowFitsTerminalWidth guards the row-width budget through the
// gradient change: the fill is now a run of escapes rather than a styled
// string, and a miscount would push the status row past the terminal edge,
// which paintFrame then pads and wraps.
func TestStatusRowFitsTerminalWidth(t *testing.T) {
	withTrueColor(t)
	for _, width := range []int{40, 80, 120, 200} {
		m := newStreamingTestModel()
		m.width = width
		m.gitBranch = "main"
		m.turnCount = 3
		m.contextTokens, m.contextMaxTokens = 4000, 8000

		if got := ansi.StringWidth(m.renderStatus()); got > width {
			t.Errorf("width %d: status row is %d cells wide", width, got)
		}
	}
}

// TestToolHeaderFitsChatWidth is the same budget check for the tool header,
// whose rule shares the gradient helper.
func TestToolHeaderFitsChatWidth(t *testing.T) {
	withTrueColor(t)

	cases := []struct {
		name string
		tc   *ToolCallState
	}{
		{"bare", &ToolCallState{ID: "t1", Title: "Read", Status: "completed"}},
		{"with summary", &ToolCallState{
			ID: "t2", Title: "Bash", Status: "failed",
			RawInput: `{"command":"go test ./... -run TestSomethingWithAVeryLongName"}`,
		}},
		{"long name", &ToolCallState{
			ID: "t3", Title: "mcp__some_server__a_rather_long_tool_name", Status: "in_progress",
		}},
	}

	// Narrow widths exercise the branches that drop the summary and then the
	// gradient; the budget has to stay exact through both.
	for _, width := range []int{20, 30, 40, 80, 120, 200} {
		for _, tt := range cases {
			m := newStreamingTestModel()
			m.width = width

			header := strings.Split(m.renderToolCall(tt.tc), "\n")[0]
			if got := ansi.StringWidth(header); got > m.chatWidth() {
				t.Errorf("width %d, %s: tool header is %d cells wide, chat column is %d",
					width, tt.name, got, m.chatWidth())
			}
		}
	}
}

// TestToolHeaderFitsBesidePlanPanel checks the header budget against the
// narrowed chat column rather than the terminal, so a header can never run
// under the plan panel.
func TestToolHeaderFitsBesidePlanPanel(t *testing.T) {
	withTrueColor(t)
	m := planPanelTestModel()
	if !m.planPanelVisible() {
		t.Fatal("test setup: plan panel should be visible")
	}

	tc := &ToolCallState{ID: "t1", Title: "Read", Status: "completed"}
	header := strings.Split(m.renderToolCall(tc), "\n")[0]

	if got := ansi.StringWidth(header); got > m.chatWidth() {
		t.Errorf("tool header is %d cells wide, chat column is %d", got, m.chatWidth())
	}
}
