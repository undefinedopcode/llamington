package llamington

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// settingsTestModel is a model with the settings dialog open at the section
// list and a defaulted config behind it.
//
// The config is bound to a temp file, not built with DefaultConfig: Config.Save
// falls back to the canonical ~/.llamington/config.json when configPath is
// empty, so a test that commits an edit would otherwise overwrite the
// developer's real config. tempConfig asserts the binding.
func settingsTestModel(t *testing.T) Model {
	t.Helper()
	m := newStreamingTestModel()
	m.height = 30
	m.config = tempConfig(t)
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
	m := settingsTestModel(t)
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
	m := settingsTestModel(t)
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
	m := settingsTestModel(t)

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
	m := settingsTestModel(t)
	m = sendSettingsKey(t, m, tea.KeyEsc)
	if m.settingsDialog != nil {
		t.Error("Esc at the section list did not close the dialog")
	}
}

// TestSettingsDialogCursorStaysInBounds checks the shared clampIndex path is
// actually used on every move, including Home/End.
func TestSettingsDialogCursorStaysInBounds(t *testing.T) {
	m := settingsTestModel(t)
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
	m := settingsTestModel(t)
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
	m := settingsTestModel(t)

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
		m := settingsTestModel(t)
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
			m := settingsTestModel(t)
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
			m := settingsTestModel(t)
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
			m := settingsTestModel(t)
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
		m := settingsTestModel(t)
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
	m := settingsTestModel(t)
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
	m := settingsTestModel(t)
	m.config = &Config{}

	for _, section := range append([]string{""}, settingSections()...) {
		m.settingsDialog.Section = section
		if out := m.settingsDialog.Render(m); out == "" {
			t.Errorf("section %q rendered empty against a bare config", section)
		}
	}
}

// --- step 3: bool and enum editing -------------------------------------

// runeKey sends a rune key (space, brackets, r) to the open dialog.
func sendSettingsRune(t *testing.T, m Model, r string) Model {
	t.Helper()
	d := m.activeDialog()
	if d == nil {
		t.Fatal("no dialog open")
	}
	mm, _ := d.Update(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)})
	return mm.(Model)
}

// openAt puts the dialog on a specific setting by key.
func openAt(t *testing.T, m Model, key string) Model {
	t.Helper()
	s, ok := settingByKey(key)
	if !ok {
		t.Fatalf("%s is not registered", key)
	}
	m.settingsDialog.Section = s.Section
	for i, in := range settingsIn(s.Section) {
		if in.Key == key {
			m.settingsDialog.Selected = i
			return m
		}
	}
	t.Fatalf("%s not found in section %q", key, s.Section)
	return m
}

// TestSettingsToggleBool checks Space flips a bool, in memory and on disk.
func TestSettingsToggleBool(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "memory.autoRecall")
	s, _ := settingByKey("memory.autoRecall")

	before := s.Get(m.config).(bool)
	m = sendSettingsKey(t, m, tea.KeySpace)

	if got := s.Get(m.config).(bool); got == before {
		t.Fatalf("Space did not toggle the value (still %v)", got)
	}
	reloaded, err := LoadConfig(m.config.ConfigPath())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := s.Get(reloaded).(bool); got == before {
		t.Errorf("toggle was not saved: on disk %v, want %v", got, !before)
	}
}

// TestSettingsCycleEnumBothWays checks ] and [ step through an enum and wrap.
func TestSettingsCycleEnumBothWays(t *testing.T) {
	s, _ := settingByKey("browser.headless")
	if len(s.Enum) < 3 {
		t.Fatalf("test assumes at least 3 enum members, have %d", len(s.Enum))
	}

	m := settingsTestModel(t)
	m = openAt(t, m, "browser.headless")

	// Forward through every member and back to the start.
	for i := 1; i <= len(s.Enum); i++ {
		m = sendSettingsRune(t, m, "]")
		want := s.Enum[i%len(s.Enum)]
		if got := s.Get(m.config).(string); got != want {
			t.Fatalf("after %d forward steps: %q, want %q", i, got, want)
		}
	}
	// And backwards, which must wrap to the last member.
	m = sendSettingsRune(t, m, "[")
	if got, want := s.Get(m.config).(string), s.Enum[len(s.Enum)-1]; got != want {
		t.Errorf("backward from the first member gave %q, want %q (wrap)", got, want)
	}
}

// TestCycleEnumHandlesUnknownValue checks a hand-edited config holding a value
// outside the enum still cycles rather than sticking.
func TestCycleEnumHandlesUnknownValue(t *testing.T) {
	s, _ := settingByKey("browser.headless")
	if got, want := cycleEnum(s, "nonsense", +1), s.Enum[1]; got != want {
		t.Errorf("cycling from an unknown value gave %q, want %q", got, want)
	}
}

// TestSettingsThemeAppliesLive is the ApplyLive path: a theme change has to go
// through applyTheme so the styles actually change, not merely be recorded.
func TestSettingsThemeAppliesLive(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "theme")
	s, _ := settingByKey("theme")

	// Commit a specific, visibly different palette rather than whichever
	// theme happens to be next in the cycle: two adjacent themes may share a
	// given style's color, which would make the assertion below vacuous.
	const want = "dracula"
	mm, _ := m.settingsDialog.commit(m, s, want)
	m = mm.(Model)

	if m.config.Theme != want {
		t.Fatalf("config theme is %q, want %q", m.config.Theme, want)
	}
	if m.themeName != want {
		t.Errorf("applied theme is %q, want %q — applyTheme was not called", m.themeName, want)
	}
	// The whole style set must be the new palette, not merely the name.
	if got, exp := m.styles.DialogTitle.Render("x"), GetTheme(want).DialogTitle.Render("x"); got != exp {
		t.Errorf("styles were not rebuilt to the %s palette", want)
	}

	// And cycling must move the theme too, through the same path.
	m = sendSettingsRune(t, m, "]")
	if m.themeName == want {
		t.Error("cycling did not change the theme")
	}
	if m.themeName != m.config.Theme {
		t.Errorf("applied theme %q but config says %q", m.themeName, m.config.Theme)
	}
}

// TestSettingsResetRestoresDefault checks [r] undoes an edit.
func TestSettingsResetRestoresDefault(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.enabled")
	s, _ := settingByKey("rag.enabled")

	m = sendSettingsKey(t, m, tea.KeySpace)
	if s.IsDefault(m.config) {
		t.Fatal("toggle left the setting at its default")
	}
	m = sendSettingsRune(t, m, "r")
	if !s.IsDefault(m.config) {
		t.Errorf("[r] did not restore the default (got %v)", s.Get(m.config))
	}

	reloaded, err := LoadConfig(m.config.ConfigPath())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !s.IsDefault(reloaded) {
		t.Error("the reset was not saved")
	}
}

// TestSettingsSecretsRefuseEditing checks an API key row cannot be changed by
// any of the editing keys, and says why rather than silently ignoring them.
func TestSettingsSecretsRefuseEditing(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.embeddingApiKey")
	s, _ := settingByKey("rag.embeddingApiKey")
	before := s.Get(m.config).(string)

	for _, k := range []string{" ", "]", "[", "r"} {
		m = sendSettingsRune(t, m, k)
		if got := s.Get(m.config).(string); got != before {
			t.Fatalf("key %q changed a secret from %q to %q", k, before, got)
		}
	}

	// The refusal is reported, not swallowed.
	m = sendSettingsKey(t, m, tea.KeySpace)
	if !strings.Contains(m.copyFlash, "not editable here") {
		t.Errorf("editing a secret produced no explanatory toast (got %q)", m.copyFlash)
	}
}

// TestSettingsNonCyclableKindsAreInert checks int and string rows ignore the
// cycle keys rather than corrupting their value, since their editor is not
// built yet.
func TestSettingsNonCyclableKindsAreInert(t *testing.T) {
	for _, key := range []string{"rag.maxFragments", "rag.embeddingModel"} {
		m := settingsTestModel(t)
		m = openAt(t, m, key)
		s, _ := settingByKey(key)
		before := s.Get(m.config)

		for _, k := range []string{" ", "]", "["} {
			m = sendSettingsRune(t, m, k)
		}
		if got := s.Get(m.config); got != before {
			t.Errorf("%s: cycle keys changed %v to %v", key, before, got)
		}
	}
}

// TestSettingsToastNamesTheApplyScope is the honesty check: a change the user
// will not see until later has to say so.
func TestSettingsToastNamesTheApplyScope(t *testing.T) {
	cases := []struct{ key, want string }{
		{"memory.autoRecall", "applies to the next session"},
		{"transcriptDir", "applies after restart"},
	}
	for _, tc := range cases {
		m := settingsTestModel(t)
		m = openAt(t, m, tc.key)
		s, _ := settingByKey(tc.key)

		// transcriptDir is a string, so drive commit directly for it.
		if s.Kind == KindBool {
			m = sendSettingsKey(t, m, tea.KeySpace)
		} else {
			mm, _ := m.settingsDialog.commit(m, s, "/tmp/elsewhere")
			m = mm.(Model)
		}
		if !strings.Contains(m.copyFlash, tc.want) {
			t.Errorf("%s: toast %q does not mention %q", tc.key, m.copyFlash, tc.want)
		}
	}

	// A live setting makes no such claim.
	m := settingsTestModel(t)
	m = openAt(t, m, "tui.inlineImages")
	m = sendSettingsKey(t, m, tea.KeySpace)
	if strings.Contains(m.copyFlash, "applies") {
		t.Errorf("a live setting claimed to be deferred: %q", m.copyFlash)
	}
}

// TestSettingsReportsSaveFailure checks a config that cannot be written says
// so, rather than reporting a change that only exists in memory.
func TestSettingsReportsSaveFailure(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "memory.autoRecall")

	// Make the config unwritable. Save() runs MkdirAll on the parent first, so
	// the parent is replaced with a regular file, which makes MkdirAll fail
	// with ENOTDIR. Blocking by permission instead would not hold when the
	// tests run as root; ENOTDIR does.
	//
	// The swap happens after the load, because LoadConfig would fail on the
	// blocked path too and that is not what is under test here.
	dir := filepath.Join(t.TempDir(), "sub")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cfg, err := LoadConfig(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatalf("remove dir: %v", err)
	}
	if err := os.WriteFile(dir, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	m.config = cfg

	m = sendSettingsKey(t, m, tea.KeySpace)
	if !strings.Contains(m.copyFlash, "NOT SAVED") {
		t.Errorf("a failed save was reported as success: %q", m.copyFlash)
	}
}

// TestSettingsHintMatchesTheRowKind checks the hint line advertises only keys
// that actually do something on the row under the cursor.
func TestSettingsHintMatchesTheRowKind(t *testing.T) {
	cases := []struct{ key, want, notWant string }{
		{"rag.enabled", "Toggle", "Cycle"},
		{"browser.headless", "Cycle", "Toggle"},
		{"rag.maxFragments", "Reset", "Toggle"},
		{"rag.embeddingApiKey", "not editable", "Toggle"},
	}
	for _, tc := range cases {
		m := settingsTestModel(t)
		m = openAt(t, m, tc.key)
		hint := m.settingsDialog.hint()
		if !strings.Contains(hint, tc.want) {
			t.Errorf("%s: hint %q does not offer %q", tc.key, hint, tc.want)
		}
		if strings.Contains(hint, tc.notWant) {
			t.Errorf("%s: hint %q wrongly offers %q", tc.key, hint, tc.notWant)
		}
	}
}

// TestSettingsEditsShowInTheRow checks a committed change is reflected in the
// rendered value column and in the section's "changed" count.
func TestSettingsEditsShowInTheRow(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.enabled")

	if got := changedInSection(m.config, "RAG"); got != 0 {
		t.Fatalf("section starts with %d changed settings, want 0", got)
	}
	m = sendSettingsKey(t, m, tea.KeySpace)

	if got := changedInSection(m.config, "RAG"); got != 1 {
		t.Errorf("section reports %d changed settings, want 1", got)
	}
	inner := m.dialogContentWidthCapped(dialogReferenceCap) - 2
	s, _ := settingByKey("rag.enabled")
	if row := settingRowText(s, m.config, inner); !strings.Contains(row, "off") {
		t.Errorf("row does not show the new value: %q", row)
	}
}
