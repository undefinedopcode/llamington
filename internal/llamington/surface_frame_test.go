package llamington

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/clientops"
)

// defaultBg is the marker cellBackgrounds uses for a cell the frame never
// painted — i.e. one that falls through to whatever background the user's
// terminal happens to have. On a light theme those cells are exactly the dark
// gaps the surface is meant to eliminate.
const defaultBg = "DEFAULT"

// newFrameTestModel builds a Model wide enough to render a representative
// frame: a banner, a user message, an assistant message with markdown and a
// fenced code block, a system note, and an expanded edit tool call (which
// carries its own diff-tinted backgrounds). It is deliberately assembled from
// struct fields rather than NewModel so the test needs no client, no transport
// and no filesystem history.
func newFrameTestModel(theme string, w, h int) Model {
	ta := textarea.New()
	ta.Placeholder = "Type a message..."
	ta.Focus()
	ta.SetHeight(3)
	ta.ShowLineNumbers = false
	ta.SetWidth(w - 2)

	m := Model{
		config:       &Config{},
		handlers:     clientops.New(),
		streamBuffer: &strings.Builder{},
		toolCalls:    make(map[string]*ToolCallState),
		textarea:     ta,
		spinner:      spinner.New(),
		width:        w,
		height:       h,
		connected:    true,
		cwd:          "/tmp/project",
		gitBranch:    "main",
		commands:     []acp.SlashCommand{{Name: "theme", Description: "change theme"}},
	}
	m.applyTheme(theme)
	m.viewport = viewport.New(w, h-6)

	now := time.Now()
	m.messages = []ChatMessage{
		m.bannerMessage(),
		{Role: "user", Content: "please commit this", Timestamp: now},
		{Role: "assistant", Timestamp: now, Content: "Committed to `main`:\n\n" +
			"```go\nfunc main() { println(\"hi\") }\n```\n\n" +
			"- a bullet with **bold** and `inline code`\n- another bullet\n\n" +
			"> a blockquote\n"},
		{Role: "system", Content: "a system note", Timestamp: now},
		{Role: "tool", Timestamp: now, ToolCall: &ToolCallState{
			ID: "1", Title: "edit", Status: "completed", Expanded: true,
			RawInput: `{"file_path":"main.go","old_string":"old line","new_string":"new line"}`,
		}},
	}
	m.viewport.SetContent(m.renderChat())
	m.viewport.GotoBottom()
	return m
}

// cellBackgrounds walks a rendered line and returns the background SGR
// parameters in effect for each visible cell, or defaultBg for a cell with no
// background set. It is the auditing counterpart to paintLine: it replays the
// same escape sequences a terminal would and reports what actually lands on
// screen, which is the only way to catch a hole that a substring assertion
// would miss.
func cellBackgrounds(line string) []string {
	cur := defaultBg
	var out []string
	for i := 0; i < len(line); {
		if n, isReset := ansiSequenceAt(line, i); n > 0 {
			seq := line[i : i+n]
			if strings.HasSuffix(seq, "m") {
				params := seq[2 : len(seq)-1]
				switch {
				case isReset, params == "49":
					cur = defaultBg
				case strings.HasPrefix(params, "48;"):
					cur = params
				}
			}
			i += n
			continue
		}
		// Consume one UTF-8 rune as a single cell. Widths don't matter here —
		// only whether each glyph sits on a painted background.
		r := 1
		for i+r < len(line) && line[i+r]&0xC0 == 0x80 {
			r++
		}
		out = append(out, cur)
		i += r
	}
	return out
}

// TestViewPaintsEveryCell is the regression guard for the uneven surface. The
// previous implementation painted a few components individually (chat blocks,
// the status row, viewport/textarea container styles) and missed the rest, so a
// light theme showed dark holes behind tool calls, in the blank lines between
// messages, and down the right-hand margin of every short line. Auditing the
// composed frame cell by cell is what makes those holes detectable: it asserts
// coverage of what the terminal actually draws, not of the components we
// remembered to paint.
func TestViewPaintsEveryCell(t *testing.T) {
	truecolor(t)

	for _, theme := range ThemeNames {
		t.Run(theme, func(t *testing.T) {
			const w, h = 100, 30
			m := newFrameTestModel(theme, w, h)
			surface := hexToAnsiBackground(m.styles.SurfaceBg)
			if surface == "" {
				t.Fatalf("theme %q produced no surface background sequence", theme)
			}
			// Strip "\x1b[" and "m" to compare against cellBackgrounds' params.
			surfaceParams := surface[2 : len(surface)-1]

			frame := strings.Split(m.View(), "\n")
			if len(frame) != h {
				t.Errorf("frame is %d lines, want the full terminal height %d", len(frame), h)
			}
			for i, line := range frame {
				if got := ansi.StringWidth(line); got != w {
					t.Errorf("line %d visible width = %d, want %d", i, got, w)
				}
				for col, bg := range cellBackgrounds(line) {
					if bg == defaultBg {
						t.Fatalf("line %d col %d is unpainted (falls through to the terminal background)", i, col)
					}
				}
			}

			// Sanity: the bulk of the frame is the theme surface, not some
			// content background that happens to cover everything.
			var surfaceCells, totalCells int
			for _, line := range strings.Split(m.View(), "\n") {
				for _, bg := range cellBackgrounds(line) {
					totalCells++
					if bg == surfaceParams {
						surfaceCells++
					}
				}
			}
			if surfaceCells*2 < totalCells {
				t.Errorf("only %d/%d cells carry the theme surface", surfaceCells, totalCells)
			}
		})
	}
}

// TestViewPaintsEveryCellAcrossWidths sweeps terminal widths. Width is where
// the surface is most fragile: every component computes its own budget, and a
// component that overshoots by even one column wraps the row and tears the
// background. The status row in particular sheds segments as the terminal
// narrows, so each of its layout branches gets exercised here.
func TestViewPaintsEveryCellAcrossWidths(t *testing.T) {
	truecolor(t)

	const h = 30
	for _, w := range []int{40, 60, 80, 100, 120, 200} {
		t.Run(strconv.Itoa(w), func(t *testing.T) {
			m := newFrameTestModel("light", w, h)
			frame := strings.Split(m.View(), "\n")
			if len(frame) != h {
				t.Errorf("frame is %d lines, want the full terminal height %d", len(frame), h)
			}
			for i, line := range frame {
				if got := ansi.StringWidth(line); got != w {
					t.Errorf("line %d visible width = %d, want %d", i, got, w)
				}
				for col, bg := range cellBackgrounds(line) {
					if bg == defaultBg {
						t.Fatalf("line %d col %d is unpainted at width %d", i, col, w)
					}
				}
			}
		})
	}
}

// TestViewPaintsEveryCellWhileStreaming audits the live-streaming frame, which
// composes the cached transcript prefix with a freshly rendered partial block
// rather than going through renderChat.
func TestViewPaintsEveryCellWhileStreaming(t *testing.T) {
	truecolor(t)

	const w, h = 100, 30
	m := newFrameTestModel("light", w, h)
	m.pendingPrompt = true
	m.streamBuffer.WriteString("partial **answer** still arriving")
	m.viewport.SetContent(m.renderChat() + m.renderStreamingBlock())
	m.viewport.GotoBottom()

	frame := strings.Split(m.View(), "\n")
	if len(frame) != h {
		t.Errorf("frame is %d lines, want the full terminal height %d", len(frame), h)
	}
	for i, line := range frame {
		if got := ansi.StringWidth(line); got != w {
			t.Errorf("line %d visible width = %d, want %d", i, got, w)
		}
		for col, bg := range cellBackgrounds(line) {
			if bg == defaultBg {
				t.Fatalf("line %d col %d is unpainted while streaming", i, col)
			}
		}
	}
}

// TestViewPaintsEveryCellWithOverlays repeats the audit with a dialog and a
// toast on screen. Both are composed by slicing rows apart and rejoining them
// (overlayDialog / overlayToast), which is exactly the kind of surgery that
// used to leave unpainted seams when painting happened before the overlays.
func TestViewPaintsEveryCellWithOverlays(t *testing.T) {
	truecolor(t)

	const w, h = 100, 30
	m := newFrameTestModel("light", w, h)
	m.copyFlash = "copied"
	m.lastError = "something went wrong"
	m.showCommandDialog()

	frame := strings.Split(m.View(), "\n")
	if len(frame) != h {
		t.Errorf("frame is %d lines, want the full terminal height %d", len(frame), h)
	}
	for i, line := range frame {
		if got := ansi.StringWidth(line); got != w {
			t.Errorf("line %d visible width = %d, want %d", i, got, w)
		}
		for col, bg := range cellBackgrounds(line) {
			if bg == defaultBg {
				t.Fatalf("line %d col %d is unpainted with overlays on screen", i, col)
			}
		}
	}
}

// TestViewPreservesContentBackgrounds checks the painter fills around content
// rather than flattening it: a diff's add/remove tints must still reach the
// screen. Re-asserting the surface only after a full reset is what allows a
// content background to hold the line until it releases it.
func TestViewPreservesContentBackgrounds(t *testing.T) {
	truecolor(t)

	m := newFrameTestModel("light", 100, 30)
	addBg := hexToAnsiBackground(m.styles.ToolDiffAddBg)
	removeBg := hexToAnsiBackground(m.styles.ToolDiffRemoveBg)
	if addBg == "" || removeBg == "" {
		t.Fatal("diff tints produced no background sequences")
	}

	frame := m.View()
	for name, seq := range map[string]string{"add": addBg, "remove": removeBg} {
		if !strings.Contains(frame, seq) {
			t.Errorf("diff %s tint %q was flattened out of the frame", name, seq)
		}
	}
}

// TestViewUnpaintedWithoutColorProfile verifies the frame degrades to plain
// output on a terminal with no color: no surface escapes, and no padding of
// every line out to the terminal width.
func TestViewUnpaintedWithoutColorProfile(t *testing.T) {
	lipgloss.SetColorProfile(termenv.Ascii)

	m := newFrameTestModel("light", 100, 30)
	if strings.Contains(m.View(), "\x1b[48") {
		t.Error("frame emits background escapes on an Ascii color profile")
	}
}

// BenchmarkView measures a full frame render including the surface paint. The
// paint is a per-frame cost on every keystroke and streaming tick, so it is
// worth knowing what it adds: on a code-heavy transcript glamour emits a reset
// per styled token, and each one costs another copy of the background sequence.
func BenchmarkView(b *testing.B) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(termenv.Ascii)

	m := newFrameTestModel("light", 120, 40)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}
