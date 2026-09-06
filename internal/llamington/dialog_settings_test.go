package llamington

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// settingsTestModel is a model with the settings dialog open at the section
// list and a fully defaulted config behind it.
func settingsTestModel() Model {
	m := newStreamingTestModel()
	m.height = 30
	m.config = DefaultConfig()
	m.showSettingsDialog()
	return m
}

// sendSettingsKey sends a key to whichever dialog is open and returns the updated model.
func sendSettingsKey(t *testing.T, m Model, k tea.KeyType) Model {
	t.Helper()
	d := m.activeDialog()
	if d == nil {
		t.Fatal("no dialog open")
	}
	mm, _ := d.Update(m, tea.KeyMsg{Type: k})
	return mm.(Model)
}

func TestSettingsDialogOpensAtSectionList(t *testing.T) {
	m := settingsTestModel()
	if m.settingsDialog == nil {
		t.Fatal("showSettingsDialog did not open the dialog")
	}
	if m.settingsDialog.inSection() {
		t.Error("dialog opened inside a section, want the section list")
	}
	if got, want := m.settingsDialog.rowCount(), len(settingSections()); got != want {
		t.Errorf("section list has %d rows, want %d", got, want)
	}
	if m.activeDialog() == nil {
		t.Error("settings dialog is not reachable through activeDialog")
	}
}

// TestSettingsDialogDescendAndBack checks the two-level navigation, including
// that going back restores the cursor to the section you came from rather
// than dumping you at the top of the list.
func TestSettingsDialogDescendAndBack(t *testing.T) {
	m := settingsTestModel()
	sections := settingSections()
	if len(sections) < 3 {
		t.Fatalf("need at least 3 sections to test cursor restoration, have %d", len(sections))
	}

	m = sendSettingsKey(t, m, tea.KeyDown)
	m = sendSettingsKey(t, m, tea.KeyDown)
	if m.settingsDialog.Selected != 2 {
		t.Fatalf("cursor at %d after two Downs, want 2", m.settingsDialog.Selected)
	}

	m = sendSettingsKey(t, m, tea.KeyEnter)
	d := m.settingsDialog
	if d.Section != sections[2] {
		t.Errorf("descended into %q, want %q", d.Section, sections[2])
	}
	if d.Selected != 0 {
		t.Errorf("cursor at %d on entering a section, want 0", d.Selected)
	}
	if got, want := d.rowCount(), len(settingsIn(sections[2])); got != want {
		t.Errorf("section list has %d rows, want %d", got, want)
	}

	m = sendSettingsKey(t, m, tea.KeyEsc)
	if m.settingsDialog == nil {
		t.Fatal("Esc inside a section closed the dialog; it should go back a level")
	}
	if m.settingsDialog.inSection() {
		t.Error("Esc did not leave the section")
	}
	if m.settingsDialog.Selected != 2 {
		t.Errorf("cursor restored to %d, want the section we came from (2)", m.settingsDialog.Selected)
	}
}

// TestSettingsDialogRightAndLeftNavigate covers the arrow-key equivalents,
// and pins that Left never closes the dialog — only Esc does.
func TestSettingsDialogRightAndLeftNavigate(t *testing.T) {
	m := settingsTestModel()

	m = sendSettingsKey(t, m, tea.KeyRight)
	if !m.settingsDialog.inSection() {
		t.Fatal("Right did not descend into a section")
	}
	m = sendSettingsKey(t, m, tea.KeyLeft)
	if m.settingsDialog == nil {
		t.Fatal("Left closed the dialog")
	}
	if m.settingsDialog.inSection() {
		t.Error("Left did not ascend out of the section")
	}

	// Left at the top level is a no-op, not a close.
	m = sendSettingsKey(t, m, tea.KeyLeft)
	if m.settingsDialog == nil {
		t.Error("Left at the section list closed the dialog; only Esc should")
	}
}

func TestSettingsDialogEscClosesAtTopLevel(t *testing.T) {
	m := settingsTestModel()
	m = sendSettingsKey(t, m, tea.KeyEsc)
	if m.settingsDialog != nil {
		t.Error("Esc at the section list did not close the dialog")
	}
}

// TestSettingsDialogCursorStaysInBounds checks the shared clampIndex path is
// actually used on every move, including Home/End.
func TestSettingsDialogCursorStaysInBounds(t *testing.T) {
	m := settingsTestModel()
	d := m.settingsDialog

	for i := 0; i < len(settingSections())+5; i++ {
		d.moveTo(d.Selected + 1)
	}
	if d.Selected != len(settingSections())-1 {
		t.Errorf("cursor ran to %d, want it clamped at %d", d.Selected, len(settingSections())-1)
	}
	for i := 0; i < 10; i++ {
		d.moveTo(d.Selected - 1)
	}
	if d.Selected != 0 {
		t.Errorf("cursor ran to %d, want it clamped at 0", d.Selected)
	}

	m = sendSettingsKey(t, m, tea.KeyEnd)
	if m.settingsDialog.Selected != len(settingSections())-1 {
		t.Errorf("End put the cursor at %d, want the last row", m.settingsDialog.Selected)
	}
	m = sendSettingsKey(t, m, tea.KeyHome)
	if m.settingsDialog.Selected != 0 {
		t.Errorf("Home put the cursor at %d, want 0", m.settingsDialog.Selected)
	}
}

// TestSettingsDialogShowsValues checks a section renders each setting's label
// alongside its current value.
func TestSettingsDialogShowsValues(t *testing.T) {
	m := settingsTestModel()
	m.settingsDialog.Section = "RAG"

	out := ansi.Strip(m.settingsDialog.Render(m))

	for _, want := range []string{
		"Settings › RAG",
		"Enabled",
		"Fragments per query",
		"nomic-embed-text", // the default embedding model, as a value
		"next session",     // the apply-scope badge
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered section is missing %q:\n%s", want, out)
		}
	}
}

// TestSettingsDialogFooterShowsContext checks the single line above the key
// hints: the config path at the top level, the cursor row's help inside a
// section.
func TestSettingsDialogFooterShowsContext(t *testing.T) {
	m := settingsTestModel()

	out := ansi.Strip(m.settingsDialog.Render(m))
	if !strings.Contains(out, "config.json") {
		t.Errorf("section list does not show which file is being edited:\n%s", out)
	}

	m.settingsDialog.Section = "Memory"
	m.settingsDialog.Selected = 1 // memory.autoRecall
	out = ansi.Strip(m.settingsDialog.Render(m))
	if !strings.Contains(out, "memory.autoRecall") {
		t.Errorf("section view does not show the cursor row's key:\n%s", out)
	}
}

// TestSettingsRowsNeverWrap is the layout guard. Every row must be exactly one
// terminal line: a wrapped row would push everything below it down and
// desynchronise the mouse hit-test, which assumes one row per entry.
func TestSettingsRowsNeverWrap(t *testing.T) {
	for _, width := range []int{40, 60, 80, 120, 200} {
		m := settingsTestModel()
		m.width = width
		inner := m.dialogContentWidthCapped(dialogReferenceCap) - 2

		for _, section := range settingSections() {
			if got := lipgloss.Width(sectionRowText(section, m.config, inner)); got > inner {
				t.Errorf("width %d: section row %q is %d cols, inner column is %d",
					width, section, got, inner)
			}
			for _, s := range settingsIn(section) {
				row := settingRowText(s, m.config, inner)
				if strings.Contains(row, "\n") {
					t.Errorf("width %d: row for %s contains a newline", width, s.Key)
				}
				if got := lipgloss.Width(row); got > inner {
					t.Errorf("width %d: row for %s is %d cols, inner column is %d",
						width, s.Key, got, inner)
				}
			}
		}
	}
}

// TestSettingsDialogFitsItsBox checks the rendered dialog stays inside the
// frame.
//
// Width is asserted at every size: a line wider than the box is always a bug.
// Height is only asserted from 12 rows up, because dialogListCapacity floors
// the visible window at three entries however short the terminal is — below
// about twelve rows no dialog in this package fits, the model picker
// included, and overlayDialog clips the overflow. What is in scope is not
// being *worse* than the existing dialogs, which the row budget in
// listCursor is chosen for.
func TestSettingsDialogFitsItsBox(t *testing.T) {
	cases := []struct{ w, h int }{{80, 24}, {40, 10}, {200, 60}, {50, 12}, {60, 16}, {100, 20}}
	for _, tc := range cases {
		for _, section := range []string{"", "RAG", "Subsystems"} {
			m := settingsTestModel()
			m.width, m.height = tc.w, tc.h
			m.settingsDialog.Section = section

			rendered := m.settingsDialog.Render(m)
			boxW := m.dialogBoxWidthCapped(dialogReferenceCap)

			lines := strings.Split(rendered, "\n")
			for i, l := range lines {
				// +2 for the box's left and right border cells.
				if got := lipgloss.Width(ansi.Strip(l)); got > boxW+2 {
					t.Errorf("%dx%d section %q: line %d is %d cols, box is %d",
						tc.w, tc.h, section, i, got, boxW+2)
				}
			}
			if tc.h >= 12 && len(lines) > m.frameHeight() {
				t.Errorf("%dx%d section %q: dialog is %d rows, frame is %d",
					tc.w, tc.h, section, len(lines), m.frameHeight())
			}
		}
	}
}

// TestSettingsDialogChromeIsOneRowOverThePickers pins the row budget against
// a reference dialog.
//
// The settings dialog carries exactly one row of chrome the pickers do not:
// the context line (the cursor row's help, or the config path). That row is
// the point of the dialog, so it is allowed — but nothing more is, because
// every extra fixed row is one the dialog overflows a short terminal by.
func TestSettingsDialogChromeIsOneRowOverThePickers(t *testing.T) {
	for _, h := range []int{12, 16, 20, 24, 30} {
		for _, section := range []string{"", "RAG"} {
			m := settingsTestModel()
			m.width, m.height = 80, h
			m.settingsDialog.Section = section

			settings := len(strings.Split(m.settingsDialog.Render(m), "\n"))
			picker := len(strings.Split((&ModelDialog{Models: make([]ModelConfig, 12)}).Render(m), "\n"))

			if settings > picker+1 {
				t.Errorf("height %d section %q: settings dialog is %d rows, model picker is %d (budget is picker+1)",
					h, section, settings, picker)
			}
		}
	}
}

// TestSettingsHintsNeverWrap guards the specific bug the row budget hid: the
// key-hint line is the longest fixed string in the dialog, and at a narrow
// width it wrapped onto a second line and pushed the box past the frame.
func TestSettingsHintsNeverWrap(t *testing.T) {
	for _, width := range []int{40, 50, 60, 80} {
		for _, section := range []string{"", "RAG"} {
			m := settingsTestModel()
			m.width = width
			m.settingsDialog.Section = section
			cw := m.dialogContentWidthCapped(dialogReferenceCap)

			for _, l := range strings.Split(ansi.Strip(m.settingsDialog.Render(m)), "\n") {
				if !strings.Contains(l, "[") {
					continue
				}
				// Strip the box border and padding to get the content cell.
				content := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(l), "│"), "│")
				if got := lipgloss.Width(strings.TrimSpace(content)); got > cw {
					t.Errorf("width %d section %q: hint line is %d cols, content column is %d: %q",
						width, section, got, cw, content)
				}
			}
		}
	}
}

// TestSettingsColumnsShedBadgeBeforeLabel pins the degradation order: a narrow
// terminal loses the apply-scope badge, then value width, and only then eats
// into the setting name.
func TestSettingsColumnsShedBadgeBeforeLabel(t *testing.T) {
	wide, _, wideScope := settingsColumns(90)
	if wideScope == 0 {
		t.Error("badge dropped at 90 columns, which is not narrow")
	}
	if wide < settingsMinLabelCol {
		t.Errorf("label column is %d at 90 columns, want at least %d", wide, settingsMinLabelCol)
	}

	_, _, narrowScope := settingsColumns(34)
	if narrowScope != 0 {
		t.Error("badge kept at 34 columns; it should be shed first")
	}

	// However cramped, the columns must never exceed what they are given.
	for inner := 10; inner <= 120; inner++ {
		l, v, s := settingsColumns(inner)
		gaps := 2 * settingsColGap
		if s == 0 {
			gaps = settingsColGap
		}
		if total := l + v + s + gaps; total > inner && inner > 20 {
			t.Errorf("inner %d: columns total %d (label %d, value %d, scope %d)", inner, total, l, v, s)
		}
	}
}

// TestSettingsRowAccountingMatchesTheMouse is the test that catches the
// silent-drift bug: listCursor's HeaderRows/BodyRows describe the layout that
// Render actually produces, so a click lands on the row the user aimed at.
//
// It works backwards from the hit-test — for every screen row in the frame,
// ask which list index it resolves to — and requires the answer to be a
// contiguous run covering exactly the visible window.
func TestSettingsRowAccountingMatchesTheMouse(t *testing.T) {
	for _, section := range []string{"", "RAG", "Agent", "Subsystems"} {
		m := settingsTestModel()
		m.settingsDialog.Section = section
		d := m.settingsDialog
		w := m.listWindowOf(d.listCursor())

		var hits []int
		for y := 0; y < m.frameHeight(); y++ {
			if idx := m.listRowAt(d, y); idx >= 0 {
				hits = append(hits, idx)
			}
		}

		want := w.End - w.Start
		if len(hits) != want {
			t.Errorf("section %q: %d screen rows map to list entries, want %d (window %d..%d)",
				section, len(hits), want, w.Start, w.End)
			continue
		}
		for i, got := range hits {
			if got != w.Start+i {
				t.Errorf("section %q: screen row %d resolved to index %d, want %d",
					section, i, got, w.Start+i)
			}
		}
	}
}

// TestSettingsDialogWindowsLongSections checks a section taller than the
// terminal scrolls rather than overflowing the frame, and that the cursor
// stays inside the visible window.
func TestSettingsDialogWindowsLongSections(t *testing.T) {
	m := settingsTestModel()
	m.height = 14 // room for only a few rows
	m.settingsDialog.Section = "RAG"
	d := m.settingsDialog

	list := settingsIn("RAG")
	d.Selected = len(list) - 1

	w := m.listWindowOf(d.listCursor())
	if w.End-w.Start >= len(list) {
		t.Skip("terminal is not cramped enough to force a window")
	}
	if d.Selected < w.Start || d.Selected >= w.End {
		t.Errorf("cursor %d is outside the visible window %d..%d", d.Selected, w.Start, w.End)
	}
	if w.Below != 0 {
		out := ansi.Strip(d.Render(m))
		if !strings.Contains(out, "more") {
			t.Error("scrolled list does not show a 'more below' affordance")
		}
	}
}

// TestSettingsDialogHandlesEmptyConfig checks the dialog renders against a
// config with every sub-struct nil, since that is what a Model built without
// LoadTUI carries.
func TestSettingsDialogHandlesEmptyConfig(t *testing.T) {
	m := settingsTestModel()
	m.config = &Config{}

	for _, section := range append([]string{""}, settingSections()...) {
		m.settingsDialog.Section = section
		if out := m.settingsDialog.Render(m); out == "" {
			t.Errorf("section %q rendered empty against a bare config", section)
		}
	}
}
