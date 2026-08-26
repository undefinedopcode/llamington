package llamington

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/charmbracelet/x/ansi"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

func helpTestModel() Model {
	m := newStreamingTestModel()
	m.height = 30
	// The real model focuses its input at construction; the shared test helper
	// does not, and an unfocused textarea swallows runes.
	m.textarea.Focus()
	m.commands = []acp.SlashCommand{
		{Name: "resume", Description: "Resume a previous session"},
		{Name: "theme", Description: "Change UI theme", Args: "<name>"},
	}
	return m
}

// TestQuestionMarkOpensHelp checks the discoverable entry point.
func TestQuestionMarkOpensHelp(t *testing.T) {
	m := helpTestModel()
	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	m = mm.(Model)

	if m.helpDialog == nil {
		t.Fatal("? on an empty prompt did not open the cheatsheet")
	}
}

// TestQuestionMarkTypesIntoNonEmptyInput is the guard on that binding: a
// message that merely contains a question mark must still type normally.
func TestQuestionMarkTypesIntoNonEmptyInput(t *testing.T) {
	m := helpTestModel()
	m.textarea.SetValue("what about this")

	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	m = mm.(Model)

	if m.helpDialog != nil {
		t.Fatal("? mid-message opened the cheatsheet instead of typing")
	}
	if got := m.textarea.Value(); !strings.HasSuffix(got, "?") {
		t.Errorf("textarea = %q, want the ? appended", got)
	}
}

func TestF1OpensHelp(t *testing.T) {
	m := helpTestModel()
	m.textarea.SetValue("mid-message")

	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyF1})
	m = mm.(Model)

	if m.helpDialog == nil {
		t.Fatal("F1 did not open the cheatsheet")
	}
}

// TestHelpListsBindingsAndCommands checks the sheet covers what was previously
// only findable in the source or the random startup tip, plus the slash
// commands /help used to print.
func TestHelpListsBindingsAndCommands(t *testing.T) {
	m := helpTestModel()
	m.showHelpDialog()

	// Read the whole sheet, not just the first screen.
	var all []string
	for _, l := range m.helpDialog.lines(m, 0) {
		all = append(all, ansi.Strip(l))
	}
	sheet := strings.Join(all, "\n")

	for _, want := range []string{
		"Ctrl+U", "Ctrl+F", "Ctrl+P", "Alt+Enter", "!command",
		"Click a code block", "Wheel",
		"/resume", "/theme <name>",
	} {
		if !strings.Contains(sheet, want) {
			t.Errorf("cheatsheet does not mention %q", want)
		}
	}
}

// TestHelpFitsTheFrame is the guard that made /help worth replacing: the sheet
// is longer than a short terminal, and a dialog that overflows loses its
// bottom rows — the hint row included — to overlayDialog.
func TestHelpFitsTheFrame(t *testing.T) {
	withTrueColor(t)
	for _, height := range []int{12, 20, 30, 60} {
		m := helpTestModel()
		m.height = height
		m.showHelpDialog()

		out := m.helpDialog.Render(m)
		_, boxH := measureBlock(out)
		if boxH > m.frameHeight() {
			t.Errorf("height %d: cheatsheet is %d rows, frame is %d",
				height, boxH, m.frameHeight())
		}
		if !strings.Contains(ansi.Strip(out), "[Esc] Close") {
			t.Errorf("height %d: cheatsheet lost its hint row", height)
		}
	}
}

// TestHelpScrolls checks the whole sheet is reachable on a short terminal.
func TestHelpScrolls(t *testing.T) {
	m := helpTestModel()
	m.height = 14
	m.showHelpDialog()
	d := m.helpDialog

	first := d.Render(m)
	for i := 0; i < 200; i++ {
		mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
		m = mm.(Model)
	}
	last := m.helpDialog.Render(m)

	if first == last {
		t.Fatal("cheatsheet did not scroll")
	}
	if !strings.Contains(ansi.Strip(last), "more") {
		t.Error("scrolled cheatsheet shows no 'more above' affordance")
	}
	// Scrolling must stop at the end rather than running off into blank rows.
	// The hint row carries its own arrows, so match the affordance text.
	if strings.Contains(ansi.Strip(last), "↓ ") {
		t.Error("cheatsheet scrolled past its own end")
	}
}

func TestHelpClosesOnEsc(t *testing.T) {
	m := helpTestModel()
	m.showHelpDialog()

	mm, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = mm.(Model)

	if m.helpDialog != nil {
		t.Error("Esc did not close the cheatsheet")
	}
}

// TestSlashHelpOpensDialog checks /help routes to the sheet rather than
// dumping a command list into the transcript.
func TestSlashHelpOpensDialog(t *testing.T) {
	m := helpTestModel()
	before := len(m.messages)

	handled, m, _ := m.handleClientCommand("/help")
	if !handled {
		t.Fatal("/help was not handled")
	}

	if m.helpDialog == nil {
		t.Error("/help did not open the cheatsheet")
	}
	if len(m.messages) != before {
		t.Error("/help still wrote into the transcript")
	}
}
