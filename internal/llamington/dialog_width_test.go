package llamington

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// The cheatsheet and the command picker are both two-column reference lists: a
// key or command on the left, a sentence explaining it on the right. Both used
// to size that sentence against dialogPickerCap and then cut whatever did not
// fit, which removed exactly the part the reader opened the dialog for
// ("Insert a newl", "Copy just the"). These tests pin the description column as
// load-bearing.

// squash flattens a rendered block to one whitespace-normalized string, so a
// description that wrapped onto a continuation line still reads as itself.
func squash(s string) string {
	return strings.Join(strings.Fields(ansi.Strip(s)), " ")
}

// TestHelpDescriptionsSurviveInFull is the regression guard: every description
// on the sheet must appear whole, wrapped if necessary but never clipped.
func TestHelpDescriptionsSurviveInFull(t *testing.T) {
	for _, width := range []int{80, 120, 200} {
		m := helpTestModel()
		m.width = width
		m.showHelpDialog()

		sheet := squash(strings.Join(m.helpDialog.lines(m, m.dialogContentWidthCapped(dialogReferenceCap)), "\n"))

		for _, sec := range helpSections {
			for _, e := range sec.Entries {
				if !strings.Contains(sheet, squash(e.What)) {
					t.Errorf("width %d: %q description is clipped; want %q",
						width, e.Keys, e.What)
				}
			}
		}
	}
}

// TestHelpWrapsWithinItsBox checks the descriptions wrap rather than spilling:
// no row may exceed the content column it was laid out for.
func TestHelpWrapsWithinItsBox(t *testing.T) {
	for _, width := range []int{50, 80, 120, 200} {
		m := helpTestModel()
		m.width = width
		m.showHelpDialog()

		cw := m.dialogContentWidthCapped(dialogReferenceCap)
		for _, l := range m.helpDialog.lines(m, cw) {
			if got := lipgloss.Width(ansi.Strip(l)); got > cw {
				t.Errorf("width %d: row %q is %d cols, content column is %d",
					width, ansi.Strip(l), got, cw)
			}
		}
	}
}

// TestHelpKeyColumnIsPerSection pins the fix for the Commands section setting
// the indent for every other section. The gesture rows must not be indented to
// clear a slash command they sit nowhere near.
func TestHelpKeyColumnIsPerSection(t *testing.T) {
	m := helpTestModel()
	m.width = 120
	// A command far longer than any gesture label, of the kind an agent
	// advertises.
	m.commands = append(m.commands, acp.SlashCommand{
		Name: "reindex-project-knowledge-base", Args: "<path> [--force]",
		Description: "Rebuild the RAG index",
	})
	m.showHelpDialog()

	var enterRow string
	for _, l := range m.helpDialog.lines(m, m.dialogContentWidthCapped(dialogReferenceCap)) {
		if s := ansi.Strip(l); strings.HasPrefix(s, "  Enter ") {
			enterRow = s
			break
		}
	}
	if enterRow == "" {
		t.Fatal("no Enter row on the sheet")
	}
	// "  Enter" padded to the Writing section's widest key ("Alt+Enter", 9)
	// plus a two-column gap: the description starts at column 13, nowhere near
	// the width of the long command above.
	if idx := strings.Index(enterRow, "Send the message"); idx > 20 {
		t.Errorf("Enter's description starts at column %d; the Commands section is still setting the key column:\n%q", idx, enterRow)
	}
}

// TestHelpMultiByteKeysDoNotOverPad pins the byte-vs-cell measurement. The
// arrow rows are the only multi-byte keys on the sheet, and measuring them with
// len() reserved four columns nothing was drawn into.
func TestHelpMultiByteKeysDoNotOverPad(t *testing.T) {
	m := helpTestModel()
	m.width = 120
	m.showHelpDialog()

	// "Ctrl+↑ / Ctrl+↓" is 19 bytes but 15 cells, and is the widest key in the
	// "Reading the transcript" section. Every description in that section
	// should therefore start at 2 + 15 + 2 = 19.
	const want = 19
	for _, l := range m.helpDialog.lines(m, m.dialogContentWidthCapped(dialogReferenceCap)) {
		s := ansi.Strip(l)
		if !strings.HasPrefix(s, "  Home / End") {
			continue
		}
		if got := strings.Index(s, "Jump to the top"); got != want {
			t.Errorf("description starts at cell %d, want %d (key column measured in bytes?):\n%q", got, want, s)
		}
		return
	}
	t.Fatal("no Home / End row on the sheet")
}

// TestHelpScrollsToTheEndWhenWrapped guards the scroll arithmetic. Update sizes
// maxScroll from lines(); wrapping makes that width-dependent, so measuring it
// at a different width than Render leaves the last rows unreachable.
func TestHelpScrollsToTheEndWhenWrapped(t *testing.T) {
	withTrueColor(t)
	m := helpTestModel()
	// Narrow and short: descriptions wrap, and the sheet needs scrolling.
	m.width = 60
	m.height = 16
	m.showHelpDialog()

	for i := 0; i < 500; i++ {
		mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
		m = mm.(Model)
	}
	out := ansi.Strip(m.helpDialog.Render(m))

	if strings.Contains(out, "↓ ") {
		t.Error("cheatsheet still reports rows below after scrolling to the end")
	}
	// showHelpDialog appends the live slash commands as a final section, so the
	// bottom of the sheet is the last command rather than the last gesture.
	want := "/" + m.commands[len(m.commands)-1].Name
	if !strings.Contains(out, want) {
		t.Errorf("scrolled to the end but %q is not on screen:\n%s", want, out)
	}
}

// TestCommandPickerKeepsDescriptions is the /commands half of the same
// complaint.
func TestCommandPickerKeepsDescriptions(t *testing.T) {
	withTrueColor(t)
	m := helpTestModel()
	m.width = 120
	m.commands = []acp.SlashCommand{
		{Name: "mouse", Description: "Turn mouse reporting off so the terminal handles selection"},
		{Name: "theme", Args: "<name>", Description: "Change the UI theme"},
	}
	m.showCommandDialog()

	out := squash(m.cmdDialog.Render(m))
	for _, want := range []string{
		"Turn mouse reporting off so the terminal handles selection",
		"Change the UI theme",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("command picker clipped a description; want %q in:\n%s", want, out)
		}
	}
}

// TestCommandNameColumnIsBounded checks one verbose entry cannot push every
// other row's description off the right edge.
func TestCommandNameColumnIsBounded(t *testing.T) {
	withTrueColor(t)
	m := helpTestModel()
	m.width = 120
	m.commands = []acp.SlashCommand{
		{Name: "mouse", Description: "Toggle mouse reporting"},
		{
			Name:        "reindex-project-knowledge-base",
			Args:        "<path> [--force] [--embedding-model=<id>]",
			Description: "Rebuild the RAG index",
		},
	}
	m.showCommandDialog()

	for _, l := range strings.Split(ansi.Strip(m.cmdDialog.Render(m)), "\n") {
		if !strings.Contains(l, "/mouse") {
			continue
		}
		if !strings.Contains(l, "Toggle mouse reporting") {
			t.Errorf("/mouse lost its description to the long entry's column:\n%q", l)
		}
		return
	}
	t.Fatal("/mouse row not rendered")
}
