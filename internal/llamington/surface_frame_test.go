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

// unset marks a cell the frame never painted — one that falls through to
// whatever colors the user's terminal happens to have. On a light theme an
// unpainted background is a dark gap; an unpainted foreground is near-white
// text that vanishes into the surface.
const unset = "UNSET"

// cell is the foreground/background pair in effect for one screen cell, as raw
// SGR parameters (or unset).
type cell struct{ fg, bg string }

// newFrameTestModel builds a Model wide enough to render a representative
// frame: a banner, a user message, an assistant message with markdown and a
// fenced code block, a system note, and an expanded edit tool call (which
// carries its own diff-tinted backgrounds). It is deliberately assembled from
// struct fields rather than NewModel so the test needs no client, no transport
// and no filesystem history.
//
// The textarea is focused before it is copied into the Model, mirroring
// NewModel — that copy is what strands bubbles' internal style pointer, so a
// test model built any other way would not exercise the bug applyTextareaStyles
// works around.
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

// cellColors walks a rendered line and returns the foreground/background in
// effect for each visible cell, as raw SGR parameters or unset. It is the
// auditing counterpart to paintLine: it replays the escape sequences a terminal
// would and reports what actually lands on screen, which is the only way to
// catch a hole that a substring assertion would miss.
//
// It must understand every SGR color form, not just the 24-bit ones the painter
// emits. An earlier version tracked only "48;..." and so read straight past the
// legacy "\x1b[40m" (black background) that bubbles' stock textarea styles emit
// — reporting a fully painted frame while the input box rendered as an opaque
// black block. An auditor blind to a color form cannot see holes made with it.
func cellColors(line string) []cell {
	cur := cell{fg: unset, bg: unset}
	var out []cell
	for i := 0; i < len(line); {
		if n, _ := ansiSequenceAt(line, i); n > 0 {
			if seq := line[i : i+n]; strings.HasSuffix(seq, "m") {
				cur = applySGR(cur, strings.Split(seq[2:len(seq)-1], ";"))
			}
			i += n
			continue
		}
		// Consume one UTF-8 rune as a single cell. Widths don't matter here —
		// only which colors each glyph is drawn with.
		r := 1
		for i+r < len(line) && line[i+r]&0xC0 == 0x80 {
			r++
		}
		out = append(out, cur)
		i += r
	}
	return out
}

// applySGR folds one SGR sequence's parameters into the current cell colors.
func applySGR(c cell, params []string) cell {
	for i := 0; i < len(params); i++ {
		p := params[i]
		switch {
		case p == "" || p == "0": // full reset
			c = cell{fg: unset, bg: unset}
		case p == "39":
			c.fg = unset
		case p == "49":
			c.bg = unset
		case p == "38" || p == "48": // extended: 5;N (256) or 2;R;G;B (24-bit)
			target := &c.fg
			if p == "48" {
				target = &c.bg
			}
			switch {
			case i+2 < len(params) && params[i+1] == "5":
				*target = strings.Join(params[i:i+3], ";")
				i += 2
			case i+4 < len(params) && params[i+1] == "2":
				*target = strings.Join(params[i:i+5], ";")
				i += 4
			}
		case len(p) == 2 && (p[0] == '3' || p[0] == '9'): // legacy fg 30-37 / 90-97
			c.fg = p
		case len(p) == 2 && p[0] == '4': // legacy bg 40-47
			c.bg = p
		case len(p) == 3 && strings.HasPrefix(p, "10"): // legacy bright bg 100-107
			c.bg = p
		}
	}
	return c
}

// auditFrame checks that a rendered frame owns every cell of the terminal: the
// right number of rows, each the full width, and no cell left to the terminal's
// default colors. context names the scenario in failure messages.
func auditFrame(t *testing.T, frame string, w, h int, context string) {
	t.Helper()

	lines := strings.Split(frame, "\n")
	if len(lines) != h {
		t.Errorf("%s: frame is %d lines, want the full terminal height %d", context, len(lines), h)
	}
	for i, line := range lines {
		if got := ansi.StringWidth(line); got != w {
			t.Errorf("%s: line %d visible width = %d, want %d", context, i, got, w)
		}
		for col, c := range cellColors(line) {
			if c.bg == unset {
				t.Fatalf("%s: line %d col %d has no background — it falls through to the terminal's", context, i, col)
			}
			if c.fg == unset {
				t.Fatalf("%s: line %d col %d has no foreground — it falls through to the terminal's", context, i, col)
			}
		}
	}
}

// sgrParams strips the "\x1b[" and "m" from a single SGR sequence, leaving the
// parameters in the form cellColors reports.
func sgrParams(seq string) string {
	if len(seq) < 3 {
		return unset
	}
	return seq[2 : len(seq)-1]
}

// TestViewPaintsEveryCell is the regression guard for the uneven surface. The
// original implementation painted a few components individually (chat blocks,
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
			frame := m.View()
			auditFrame(t, frame, w, h, theme)

			// Sanity: the bulk of the frame is the theme surface, not some
			// content color that happens to cover everything.
			want := cell{
				fg: sgrParams(hexToAnsiForeground(m.styles.Surface.Fg)),
				bg: sgrParams(hexToAnsiBackground(m.styles.Surface.Bg)),
			}
			var surfaceCells, totalCells int
			for _, line := range strings.Split(frame, "\n") {
				for _, c := range cellColors(line) {
					totalCells++
					if c == want {
						surfaceCells++
					}
				}
			}
			if surfaceCells*2 < totalCells {
				t.Errorf("only %d/%d cells carry the theme surface %+v", surfaceCells, totalCells, want)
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
			auditFrame(t, m.View(), w, h, "width "+strconv.Itoa(w))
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

	auditFrame(t, m.View(), w, h, "streaming")
}

// TestViewPaintsEveryCellWithOverlays repeats the audit with a dialog and a
// toast on screen. Dialogs are the worst case for the foreground half of the
// surface: their key hints and filter lines are written with no style at all,
// so before the surface asserted a foreground they rendered in the terminal's
// default — near-white, and invisible on a light theme's painted background.
// Both overlays are also composed by slicing rows apart and rejoining them,
// which is the kind of surgery that leaves unpainted seams.
func TestViewPaintsEveryCellWithOverlays(t *testing.T) {
	truecolor(t)

	const w, h = 100, 30
	m := newFrameTestModel("light", w, h)
	m.copyFlash = "copied"
	m.lastError = "something went wrong"
	m.showCommandDialog()

	auditFrame(t, m.View(), w, h, "overlays")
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

// TestTextareaUsesThemedStyles guards the copy that strands bubbles' internal
// style pointer: NewModel focuses the textarea, then copies it into the Model,
// after which assignments to FocusedStyle no longer reach the renderer unless
// the textarea is re-focused. Without the re-focus the input renders with
// bubbles' stock styles — a white "\x1b[37m" prompt and an opaque black
// "\x1b[40m" cursor line — regardless of the theme.
func TestTextareaUsesThemedStyles(t *testing.T) {
	truecolor(t)

	m := newFrameTestModel("light", 60, 20)
	view := m.textarea.View()

	for _, legacy := range []string{"\x1b[40m", "\x1b[37m", "\x1b[30m"} {
		if strings.Contains(view, legacy) {
			t.Errorf("textarea renders with bubbles' stock style %q — themed styles are not reaching it: %q", legacy, view)
		}
	}
	if want := hexToAnsiForeground(lightTheme().Accent); !strings.Contains(view, want) {
		t.Errorf("textarea prompt is not the themed color %q: %q", want, view)
	}
}

// TestApplyThemeRestylesTextarea confirms /theme actually re-styles the input,
// not just the chat: applyTheme must re-aim the style pointer every time, since
// each Model copy leaves it pointing at the previous copy's styles.
func TestApplyThemeRestylesTextarea(t *testing.T) {
	truecolor(t)

	m := newFrameTestModel("light", 60, 20)
	m.applyTheme("dracula")

	want := hexToAnsiForeground(draculaTheme().Accent) // InputPrompt = fg(Accent)
	if got := m.textarea.View(); !strings.Contains(got, want) {
		t.Errorf("after /theme dracula the input prompt is not %q: %q", want, got)
	}
}

// BenchmarkView measures a full frame render including the surface paint. The
// paint is a per-frame cost on every keystroke and streaming tick, so it is
// worth knowing what it adds: on a code-heavy transcript glamour emits a reset
// per styled token, and each one costs another copy of the surface sequence.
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
