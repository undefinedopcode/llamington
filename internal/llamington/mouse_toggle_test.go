package llamington

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestMouseToggleFlipsState checks /mouse toggles both ways and reports which
// way it went — the state is otherwise invisible.
func TestMouseToggleFlipsState(t *testing.T) {
	m := newStreamingTestModel()
	m.mouseEnabled = true

	handled, m, cmd := m.handleClientCommand("/mouse")
	if !handled {
		t.Fatal("/mouse was not handled")
	}
	if m.mouseEnabled {
		t.Error("/mouse did not turn reporting off")
	}
	if cmd == nil {
		t.Fatal("/mouse issued no command to the terminal")
	}
	last := m.messages[len(m.messages)-1]
	if !strings.Contains(last.Content, "off") {
		t.Errorf("note %q does not say reporting is off", last.Content)
	}
	if !strings.Contains(last.Content, "select") {
		t.Errorf("note %q does not explain what turning it off is for", last.Content)
	}

	handled, m, _ = m.handleClientCommand("/mouse")
	if !handled || !m.mouseEnabled {
		t.Error("/mouse did not turn reporting back on")
	}
	last = m.messages[len(m.messages)-1]
	if !strings.Contains(last.Content, "on") {
		t.Errorf("note %q does not say reporting is on", last.Content)
	}
}

// TestMouseStartsEnabled pins the default to what main actually starts the
// program with, so the first /mouse turns reporting off rather than issuing a
// redundant enable.
func TestMouseStartsEnabled(t *testing.T) {
	m := NewModel(nil, nil, Stores{}, nil, &Config{}, make(chan tea.Msg, 1), t.TempDir(), "")
	if !m.mouseEnabled {
		t.Error("a fresh model reports mouse off; main starts with WithMouseCellMotion")
	}
}
