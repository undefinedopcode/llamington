package llamington

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/modeldetect"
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

// --- step 4: the inline editor -----------------------------------------

// typeInto sends each rune of s to the open inline editor.
func typeInto(t *testing.T, m Model, s string) Model {
	t.Helper()
	for _, r := range s {
		if r == ' ' {
			m = sendSettingsKey(t, m, tea.KeySpace)
			continue
		}
		m = sendSettingsRune(t, m, string(r))
	}
	return m
}

// TestSettingsEditorOpensSeeded checks Enter on a typed value opens the editor
// pre-filled, so a small correction does not mean retyping the whole thing.
func TestSettingsEditorOpensSeeded(t *testing.T) {
	for _, key := range []string{"rag.maxFragments", "rag.embeddingModel"} {
		m := settingsTestModel(t)
		m = openAt(t, m, key)
		s, _ := settingByKey(key)

		m = sendSettingsKey(t, m, tea.KeyEnter)
		d := m.settingsDialog
		if d.editing != key {
			t.Fatalf("%s: Enter did not open the editor (editing=%q)", key, d.editing)
		}
		want := s.FormatValue(m.config)
		if s.Kind == KindString && want == "(auto)" {
			want = "" // FormatValue shows a placeholder; the buffer holds the real value
		}
		if d.buffer != want {
			t.Errorf("%s: editor seeded with %q, want %q", key, d.buffer, want)
		}
	}
}

// TestSettingsEditorCommitsInt checks a typed number is parsed, written and
// saved.
func TestSettingsEditorCommitsInt(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.maxFragments")
	s, _ := settingByKey("rag.maxFragments")

	m = sendSettingsKey(t, m, tea.KeyEnter)
	m = sendSettingsKey(t, m, tea.KeyCtrlU)
	m = typeInto(t, m, "11")
	m = sendSettingsKey(t, m, tea.KeyEnter)

	if m.settingsDialog.editing != "" {
		t.Error("editor stayed open after a valid commit")
	}
	if got := s.Get(m.config).(int); got != 11 {
		t.Errorf("value is %d, want 11", got)
	}
	reloaded, err := LoadConfig(m.config.ConfigPath())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := s.Get(reloaded).(int); got != 11 {
		t.Errorf("on disk %d, want 11", got)
	}
}

// TestSettingsEditorCommitsString checks free text, including spaces — which
// must reach the buffer rather than being swallowed as a toggle.
func TestSettingsEditorCommitsString(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "transcriptDir")
	s, _ := settingByKey("transcriptDir")

	m = sendSettingsKey(t, m, tea.KeyEnter)
	m = sendSettingsKey(t, m, tea.KeyCtrlU)
	m = typeInto(t, m, "/tmp/my logs")
	m = sendSettingsKey(t, m, tea.KeyEnter)

	if got := s.Get(m.config).(string); got != "/tmp/my logs" {
		t.Errorf("value is %q, want %q", got, "/tmp/my logs")
	}
}

// TestSettingsEditorRejectsBadInput checks a non-numeric or out-of-range entry
// keeps the editor open, explains itself, and changes nothing.
func TestSettingsEditorRejectsBadInput(t *testing.T) {
	s, _ := settingByKey("rag.maxFragments")

	cases := []struct{ typed, wantErr string }{
		{"abc", "not a number"},
		{strconv.Itoa(int(s.Max) + 1), "out of range"},
		{"", "not a number"},
	}
	for _, tc := range cases {
		m := settingsTestModel(t)
		m = openAt(t, m, "rag.maxFragments")
		before := s.Get(m.config).(int)

		m = sendSettingsKey(t, m, tea.KeyEnter)
		m = sendSettingsKey(t, m, tea.KeyCtrlU)
		m = typeInto(t, m, tc.typed)
		m = sendSettingsKey(t, m, tea.KeyEnter)

		d := m.settingsDialog
		if d.editing == "" {
			t.Errorf("%q: editor closed on a rejected value", tc.typed)
			continue
		}
		if !strings.Contains(d.editErr, tc.wantErr) {
			t.Errorf("%q: editErr is %q, want it to mention %q", tc.typed, d.editErr, tc.wantErr)
		}
		if d.buffer != tc.typed {
			t.Errorf("%q: buffer became %q; a rejected value must not be discarded", tc.typed, d.buffer)
		}
		if got := s.Get(m.config).(int); got != before {
			t.Errorf("%q: value changed to %d despite being rejected", tc.typed, got)
		}
		// The reason is shown where the user is looking.
		if !strings.Contains(ansi.Strip(d.Render(m)), "⚠") {
			t.Errorf("%q: the rejection is not shown in the dialog", tc.typed)
		}
	}
}

// TestSettingsEditorCancelDiscards checks Esc closes the editor and leaves the
// value alone.
func TestSettingsEditorCancelDiscards(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.maxFragments")
	s, _ := settingByKey("rag.maxFragments")
	before := s.Get(m.config).(int)

	m = sendSettingsKey(t, m, tea.KeyEnter)
	m = sendSettingsKey(t, m, tea.KeyCtrlU)
	m = typeInto(t, m, "42")
	m = sendSettingsKey(t, m, tea.KeyEsc)

	if m.settingsDialog.editing != "" {
		t.Error("Esc did not close the editor")
	}
	if got := s.Get(m.config).(int); got != before {
		t.Errorf("Esc committed the value anyway (%d, want %d)", got, before)
	}
	if m.settingsDialog.inSection() != true {
		t.Error("Esc from the editor left the section as well; it should close only the editor")
	}
}

// TestSettingsEditorOwnsItsKeys is the trap this guards: while the editor is
// open, Space and the bracket keys are text, not navigation. A key that both
// typed a character and cycled the row would corrupt a neighbouring setting.
func TestSettingsEditorOwnsItsKeys(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.embeddingModel")
	enabled, _ := settingByKey("rag.enabled")
	beforeEnabled := enabled.Get(m.config).(bool)
	beforeSelected := m.settingsDialog.Selected

	m = sendSettingsKey(t, m, tea.KeyEnter)
	m = sendSettingsKey(t, m, tea.KeyCtrlU)
	m = typeInto(t, m, "a b")
	m = sendSettingsRune(t, m, "]")
	m = sendSettingsRune(t, m, "r")

	d := m.settingsDialog
	if d.buffer != "a b]r" {
		t.Errorf("buffer is %q, want %q — editor keys leaked to navigation", d.buffer, "a b]r")
	}
	if d.Selected != beforeSelected {
		t.Errorf("cursor moved to %d while editing", d.Selected)
	}
	if got := enabled.Get(m.config).(bool); got != beforeEnabled {
		t.Error("a keystroke in the editor changed a different setting")
	}

	// Arrow keys must not move the cursor out from under the open editor.
	m = sendSettingsKey(t, m, tea.KeyDown)
	if m.settingsDialog.Selected != beforeSelected {
		t.Error("Down moved the cursor while the editor was open")
	}
}

// TestSettingsEditorHidesTheListFromTheMouse pins the selectList contract: a
// zero Total means "no list right now", so hovering cannot silently retarget
// the edit in progress. Render must still draw the list.
func TestSettingsEditorHidesTheListFromTheMouse(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.maxFragments")

	if got := m.settingsDialog.listCursor().Total; got == 0 {
		t.Fatal("list is hidden from the mouse before the editor is even open")
	}
	m = sendSettingsKey(t, m, tea.KeyEnter)
	d := m.settingsDialog

	if got := d.listCursor().Total; got != 0 {
		t.Errorf("listCursor reports %d rows while editing, want 0", got)
	}
	if got := d.listState().Total; got == 0 {
		t.Error("listState reports no rows while editing; Render needs them")
	}
	for y := 0; y < m.frameHeight(); y++ {
		if idx := m.listRowAt(d, y); idx >= 0 {
			t.Fatalf("screen row %d still maps to list index %d while editing", y, idx)
		}
	}
	// The list is still on screen.
	out := ansi.Strip(d.Render(m))
	if !strings.Contains(out, "Chunk size") {
		t.Errorf("the list is not drawn while editing:\n%s", out)
	}
}

// TestSettingsEditorRowShowsTheBuffer checks the row under edit displays what
// is being typed, with the tail visible for a value longer than the column.
func TestSettingsEditorRowShowsTheBuffer(t *testing.T) {
	m := settingsTestModel(t)
	m.width = 100
	m = openAt(t, m, "transcriptDir")
	m = sendSettingsKey(t, m, tea.KeyEnter)
	m = sendSettingsKey(t, m, tea.KeyCtrlU)
	m = typeInto(t, m, "/short")

	out := ansi.Strip(m.settingsDialog.Render(m))
	if !strings.Contains(out, "/short") {
		t.Errorf("editor row does not show the buffer:\n%s", out)
	}

	// A buffer longer than the field keeps its tail, not its head.
	s, _ := settingByKey("transcriptDir")
	inner := m.dialogContentWidthCapped(dialogReferenceCap) - 2
	long := "/very/long/path/that/will/not/fit/in/the/value/column/at/all/end"
	row := editRowText(s, long, inner)
	if !strings.Contains(row, "end") {
		t.Errorf("long buffer lost its tail: %q", row)
	}
	if lipgloss.Width(row) > inner {
		t.Errorf("edit row is %d cols, inner column is %d", lipgloss.Width(row), inner)
	}
}

// TestSettingsEditorRowsNeverWrap extends the layout guard to the edit row,
// which borrows the badge column and so has its own width arithmetic.
func TestSettingsEditorRowsNeverWrap(t *testing.T) {
	for _, width := range []int{40, 60, 80, 120, 200} {
		m := settingsTestModel(t)
		m.width = width
		inner := m.dialogContentWidthCapped(dialogReferenceCap) - 2

		for _, s := range settingsRegistry {
			if s.Kind != KindInt && s.Kind != KindFloat && s.Kind != KindString {
				continue
			}
			for _, buf := range []string{"", "12", strings.Repeat("x", 200)} {
				row := editRowText(s, buf, inner)
				if strings.Contains(row, "\n") {
					t.Errorf("width %d: %s edit row wrapped", width, s.Key)
				}
				if got := lipgloss.Width(row); got > inner {
					t.Errorf("width %d: %s edit row is %d cols, inner is %d", width, s.Key, got, inner)
				}
			}
		}
	}
}

// TestSettingsEditorHintAndRange checks the editor advertises its own keys and
// shows an int's permitted range, which is otherwise invisible until rejected.
func TestSettingsEditorHintAndRange(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.maxFragments")
	m = sendSettingsKey(t, m, tea.KeyEnter)

	hint := m.settingsDialog.hint()
	for _, want := range []string{"Save", "Cancel"} {
		if !strings.Contains(hint, want) {
			t.Errorf("editor hint %q does not offer %q", hint, want)
		}
	}
	s, _ := settingByKey("rag.maxFragments")
	footer := m.settingsDialog.footerLine(m)
	if !strings.Contains(footer, s.rangeText()) {
		t.Errorf("editor footer %q does not show the range %q", footer, s.rangeText())
	}
}

// TestSettingsEnterOnBoolAndEnumDoesNotOpenAnEditor checks Enter keeps doing
// the in-place thing for kinds that have one.
func TestSettingsEnterOnBoolAndEnumDoesNotOpenAnEditor(t *testing.T) {
	for _, key := range []string{"rag.enabled", "browser.headless"} {
		m := settingsTestModel(t)
		m = openAt(t, m, key)
		s, _ := settingByKey(key)
		before := s.Get(m.config)

		m = sendSettingsKey(t, m, tea.KeyEnter)

		if m.settingsDialog.editing != "" {
			t.Errorf("%s: Enter opened a text editor on a %s", key, s.Kind)
		}
		if got := s.Get(m.config); got == before {
			t.Errorf("%s: Enter did not change the value in place", key)
		}
	}
}

// --- step 5: mouse -----------------------------------------------------

// settingsRowY returns the screen row of a list index in the open dialog.
func settingsRowY(m Model, idx int) int {
	d := m.settingsDialog
	w := m.listWindowOf(d.listState())
	_, boxY := m.dialogOrigin(d, d.Render(m))
	first := boxY + dialogContentTop + d.listState().HeaderRows
	if w.Above > 0 {
		first++
	}
	return first + (idx - w.Start)
}

// TestSettingsMouseHoverMovesCursor checks the highlight tracks the pointer,
// which is what makes the list feel like a menu rather than a static panel.
func TestSettingsMouseHoverMovesCursor(t *testing.T) {
	m := settingsTestModel(t)
	m.settingsDialog.Section = "RAG"

	mm, _ := m.Update(tea.MouseMsg{
		X: m.width / 2, Y: settingsRowY(m, 3),
		Action: tea.MouseActionMotion,
	})
	m = mm.(Model)

	if m.settingsDialog == nil {
		t.Fatal("hover closed the dialog")
	}
	if m.settingsDialog.Selected != 3 {
		t.Errorf("Selected = %d after hovering the fourth row, want 3", m.settingsDialog.Selected)
	}
}

// TestSettingsMouseClickDescendsIntoSection checks a click at the top level
// opens the section clicked, not the one under the keyboard cursor.
func TestSettingsMouseClickDescendsIntoSection(t *testing.T) {
	m := settingsTestModel(t)
	sections := settingSections()

	mm, _ := m.Update(tea.MouseMsg{
		X: m.width / 2, Y: settingsRowY(m, 2),
		Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft,
	})
	m = mm.(Model)

	if m.settingsDialog == nil {
		t.Fatal("click closed the dialog")
	}
	if got := m.settingsDialog.Section; got != sections[2] {
		t.Errorf("clicking row 2 opened %q, want %q", got, sections[2])
	}
}

// TestSettingsMouseClickTogglesBool checks click and Enter share one path, so
// clicking a bool row toggles it exactly as Enter would.
func TestSettingsMouseClickTogglesBool(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.enabled")
	s, _ := settingByKey("rag.enabled")
	before := s.Get(m.config).(bool)

	idx := m.settingsDialog.Selected
	mm, _ := m.Update(tea.MouseMsg{
		X: m.width / 2, Y: settingsRowY(m, idx),
		Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft,
	})
	m = mm.(Model)

	if got := s.Get(m.config).(bool); got == before {
		t.Error("clicking a bool row did not toggle it")
	}
}

// TestSettingsMouseClickOpensEditor checks clicking a typed value opens its
// inline editor, matching Enter.
func TestSettingsMouseClickOpensEditor(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.maxFragments")

	idx := m.settingsDialog.Selected
	mm, _ := m.Update(tea.MouseMsg{
		X: m.width / 2, Y: settingsRowY(m, idx),
		Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft,
	})
	m = mm.(Model)

	if m.settingsDialog.editing != "rag.maxFragments" {
		t.Errorf("clicking an int row left editing=%q, want the editor open", m.settingsDialog.editing)
	}
}

// TestSettingsMouseWheelMovesCursor checks the wheel scrolls the selection,
// the shared behaviour for list dialogs.
func TestSettingsMouseWheelMovesCursor(t *testing.T) {
	m := settingsTestModel(t)
	m.settingsDialog.Section = "RAG"

	mm, _ := m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown})
	m = mm.(Model)
	if m.settingsDialog.Selected != 1 {
		t.Errorf("wheel down put the cursor at %d, want 1", m.settingsDialog.Selected)
	}
	mm, _ = m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp})
	m = mm.(Model)
	if m.settingsDialog.Selected != 0 {
		t.Errorf("wheel up put the cursor at %d, want 0", m.settingsDialog.Selected)
	}
}

// TestSettingsMouseIgnoredWhileEditing is the counterpart to the listCursor
// contract: with the editor open, neither hover nor click may disturb it.
func TestSettingsMouseIgnoredWhileEditing(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.maxFragments")
	idx := m.settingsDialog.Selected
	y := settingsRowY(m, idx+1) // a different row

	m = sendSettingsKey(t, m, tea.KeyEnter)
	m = sendSettingsKey(t, m, tea.KeyCtrlU)
	m = typeInto(t, m, "7")

	for _, act := range []tea.MouseMsg{
		{X: m.width / 2, Y: y, Action: tea.MouseActionMotion},
		{X: m.width / 2, Y: y, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft},
	} {
		mm, _ := m.Update(act)
		m = mm.(Model)
	}

	d := m.settingsDialog
	if d.editing != "rag.maxFragments" {
		t.Errorf("the mouse closed or retargeted the editor (editing=%q)", d.editing)
	}
	if d.Selected != idx {
		t.Errorf("the mouse moved the cursor to %d while editing, want %d", d.Selected, idx)
	}
	if d.buffer != "7" {
		t.Errorf("buffer is %q, want %q", d.buffer, "7")
	}
}

// TestSettingsMouseSwallowedByDialog checks a click on the dialog never falls
// through to the transcript behind it.
func TestSettingsMouseSwallowedByDialog(t *testing.T) {
	m := settingsTestModel(t)
	before := m.copyFlash

	mm, _ := m.Update(tea.MouseMsg{
		X: 0, Y: 0,
		Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft,
	})
	m = mm.(Model)

	if m.settingsDialog == nil {
		t.Fatal("a click outside the list closed the dialog")
	}
	if m.copyFlash != before {
		t.Errorf("the click reached the transcript behind the dialog (copyFlash=%q)", m.copyFlash)
	}
}

// --- step 6: discovery -------------------------------------------------

// TestSettingsKeyBindingsOpenTheDialog checks the two global bindings.
func TestSettingsKeyBindingsOpenTheDialog(t *testing.T) {
	for _, k := range []tea.KeyType{tea.KeyF2, tea.KeyCtrlG} {
		m := newStreamingTestModel()
		m.config = tempConfig(t)
		m.textarea.Focus()

		mm, _ := m.Update(tea.KeyMsg{Type: k})
		m = mm.(Model)

		if m.settingsDialog == nil {
			t.Errorf("%v did not open the settings dialog", k)
		}
	}
}

// TestSettingsSlashCommandOpensTheDialog checks /settings and its alias are
// dispatched client-side rather than being sent to the server, which has no
// case for them and would answer "Unknown command".
func TestSettingsSlashCommandOpensTheDialog(t *testing.T) {
	for _, cmd := range []string{"/settings", "/config"} {
		m := newStreamingTestModel()
		m.config = tempConfig(t)

		handled, got, _ := m.handleClientCommand(cmd)
		if !handled {
			t.Errorf("%s was not handled client-side", cmd)
			continue
		}
		if got.settingsDialog == nil {
			t.Errorf("%s did not open the settings dialog", cmd)
		}
	}
}

// TestSettingsCommandIsKnown checks the name is recognised, so it is not
// treated as unknown by anything that consults the command list.
func TestSettingsCommandIsKnown(t *testing.T) {
	m := newStreamingTestModel()
	for _, name := range []string{"settings", "config"} {
		if !m.knownCommand(name) {
			t.Errorf("%q is not a known command", name)
		}
	}
}

// TestSettingsAppearsInTheCheatsheet checks the binding is discoverable; an
// unadvertised key binding may as well not exist.
func TestSettingsAppearsInTheCheatsheet(t *testing.T) {
	m := helpTestModel()
	m.showHelpDialog()

	sheet := squash(strings.Join(m.helpDialog.lines(m, m.dialogContentWidthCapped(dialogReferenceCap)), "\n"))
	for _, want := range []string{"F2", "Ctrl+G", "settings"} {
		if !strings.Contains(sheet, want) {
			t.Errorf("cheatsheet does not mention %q", want)
		}
	}
}

// TestSettingsEditorCommitsFloat checks the inline editor parses a decimal,
// writes it, and saves it — including through the float32 storage several of
// these settings use.
func TestSettingsEditorCommitsFloat(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "rag.minSimilarity")
	s, _ := settingByKey("rag.minSimilarity")

	m = sendSettingsKey(t, m, tea.KeyEnter)
	if m.settingsDialog.buffer != "0.4" {
		t.Fatalf("editor seeded with %q, want the plain default %q", m.settingsDialog.buffer, "0.4")
	}
	m = sendSettingsKey(t, m, tea.KeyCtrlU)
	m = typeInto(t, m, "0.72")
	m = sendSettingsKey(t, m, tea.KeyEnter)

	if got := s.Get(m.config).(float64); got != 0.72 {
		t.Errorf("value is %v, want 0.72", got)
	}
	reloaded, err := LoadConfig(m.config.ConfigPath())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := s.Get(reloaded).(float64); got != 0.72 {
		t.Errorf("on disk %v, want 0.72 — float32 storage leaked its rounding", got)
	}
}

// TestSettingsEditorRejectsBadFloat checks a non-numeric or out-of-range
// decimal is refused the same way a bad integer is.
func TestSettingsEditorRejectsBadFloat(t *testing.T) {
	for _, tc := range []struct{ typed, wantErr string }{
		{"nope", "not a number"},
		{"1.5", "out of range"},
		{"-0.2", "out of range"},
	} {
		m := settingsTestModel(t)
		m = openAt(t, m, "rag.minSimilarity")
		s, _ := settingByKey("rag.minSimilarity")
		before := s.Get(m.config).(float64)

		m = sendSettingsKey(t, m, tea.KeyEnter)
		m = sendSettingsKey(t, m, tea.KeyCtrlU)
		m = typeInto(t, m, tc.typed)
		m = sendSettingsKey(t, m, tea.KeyEnter)

		d := m.settingsDialog
		if d.editing == "" {
			t.Errorf("%q: editor closed on a rejected value", tc.typed)
			continue
		}
		if !strings.Contains(d.editErr, tc.wantErr) {
			t.Errorf("%q: editErr is %q, want it to mention %q", tc.typed, d.editErr, tc.wantErr)
		}
		if got := s.Get(m.config).(float64); got != before {
			t.Errorf("%q: value changed to %v despite being rejected", tc.typed, got)
		}
	}
}

// --- step 7: provider detection ----------------------------------------

// TestSettingsModelsSectionLeadsWithDetect checks the Models section exists,
// is first, and shows how many models are configured.
func TestSettingsModelsSectionLeadsWithDetect(t *testing.T) {
	sections := settingSections()
	if len(sections) == 0 || sections[0] != "Models" {
		t.Fatalf("first section is %v, want Models", sections)
	}
	s, ok := settingByKey("models.detect")
	if !ok {
		t.Fatal("models.detect is not registered")
	}
	if s.Kind != KindAction {
		t.Errorf("models.detect is a %s, want an action", s.Kind)
	}

	m := settingsTestModel(t)
	m.config.Models = []ModelConfig{{Name: "a"}, {Name: "b"}}
	if got := s.FormatValue(m.config); got != "2 configured" {
		t.Errorf("status is %q, want %q", got, "2 configured")
	}
	m.config.Models = []ModelConfig{{Name: "a"}}
	if got := s.FormatValue(m.config); got != "1 configured" {
		t.Errorf("status is %q, want %q", got, "1 configured")
	}
}

// TestActionRowIsNotAValue checks an action is excluded from the value-editing
// paths: it cannot be set, cycled or reset, and it never counts as "changed".
func TestActionRowIsNotAValue(t *testing.T) {
	s, _ := settingByKey("models.detect")
	if s.Editable() {
		t.Error("an action reports itself editable")
	}
	if err := s.Set(FinalizedDefaults(), "anything"); err == nil {
		t.Error("an action accepted a written value")
	}

	// The section summary must not call itself changed just because models
	// happen to be configured.
	cfg := FinalizedDefaults()
	cfg.Models = []ModelConfig{{Name: "x"}, {Name: "y"}}
	if !s.IsDefault(cfg) {
		t.Error("an action reports itself as changed from default")
	}
	if n := changedInSection(cfg, "Models"); n != 0 {
		t.Errorf("Models section reports %d changed settings, want 0", n)
	}
}

// TestSettingsDetectRunsOffThread checks Enter on the action starts detection
// as a Cmd rather than probing inside Update, which would freeze the TUI for
// as long as the network took.
func TestSettingsDetectRunsOffThread(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "models.detect")

	mm, cmd := m.settingsDialog.Update(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = mm.(Model)

	if !m.settingsDialog.detecting {
		t.Error("the dialog does not report detection in flight")
	}
	if cmd == nil {
		t.Fatal("Enter on the action returned no command to run")
	}
	if !strings.Contains(m.copyFlash, "probing") {
		t.Errorf("no progress toast (copyFlash=%q)", m.copyFlash)
	}

	// The row says so too, rather than still showing the model count.
	out := ansi.Strip(m.settingsDialog.Render(m))
	if !strings.Contains(out, "probing") {
		t.Errorf("the row does not show detection running:\n%s", out)
	}

	// A second Enter must not start a concurrent probe.
	mm, _ = m.settingsDialog.Update(m, tea.KeyMsg{Type: tea.KeyEnter})
	m = mm.(Model)
	if !strings.Contains(m.copyFlash, "already running") {
		t.Errorf("a second Enter did not refuse (copyFlash=%q)", m.copyFlash)
	}
}

// TestApplyDetectionMergesAndSaves drives the completion path with a
// synthesised proposal, so the merge is tested without touching the network.
func TestApplyDetectionMergesAndSaves(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "models.detect")
	m.settingsDialog.detecting = true

	// A config that has never been written is not empty: LoadTUI synthesises
	// one models[] entry from the default model spec. Apply drops that
	// placeholder rather than leaving it to shadow a real detected entry, so
	// the count afterwards is the proposal's, not the proposal's plus one.
	if len(m.config.Models) != 1 || m.config.Models[0].Model != config.DefaultModel {
		t.Fatalf("expected a single synthesised placeholder, got %+v", m.config.Models)
	}

	p := modeldetect.Proposal{Models: []ModelConfig{
		{Name: "probed-a", Model: "ollama:probed-a"},
		{Name: "probed-b", Model: "ollama:probed-b"},
	}}
	note := m.applyDetection(p)

	if m.settingsDialog.detecting {
		t.Error("detection still reports as in flight after completing")
	}
	if !strings.Contains(note, "added 2") {
		t.Errorf("note is %q, want it to report 2 added", note)
	}
	if got := len(m.config.Models); got != 2 {
		t.Errorf("config has %d models, want the 2 detected ones", got)
	}
	for _, mc := range m.config.Models {
		if mc.Model == config.DefaultModel {
			t.Error("the placeholder entry survived and now shadows a detected model")
		}
	}

	reloaded, err := LoadConfig(m.config.ConfigPath())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := len(reloaded.Models); got != 2 {
		t.Errorf("on disk %d models, want 2", got)
	}

	// Re-applying the same proposal adds nothing: existing entries are never
	// clobbered, so this is safe to run repeatedly on a tuned config.
	if note := m.applyDetection(p); !strings.Contains(note, "already configured") {
		t.Errorf("re-running detection reported %q, want it to be a no-op", note)
	}
	if got := len(m.config.Models); got != 2 {
		t.Errorf("re-running detection changed the model count to %d", got)
	}
}

// TestApplyDetectionHandlesNothingFound checks an empty proposal is reported
// rather than silently doing nothing.
func TestApplyDetectionHandlesNothingFound(t *testing.T) {
	m := settingsTestModel(t)
	m.settingsDialog.detecting = true

	note := m.applyDetection(modeldetect.Proposal{})
	if !strings.Contains(note, "no providers found") {
		t.Errorf("note is %q, want it to say nothing was found", note)
	}
	if m.settingsDialog.detecting {
		t.Error("an empty result left detection reporting as in flight")
	}
}

// TestSettingsDetectMsgIsHandled checks the completion message is wired into
// the update loop; without that the probe would run and its result vanish.
func TestSettingsDetectMsgIsHandled(t *testing.T) {
	m := settingsTestModel(t)
	m = openAt(t, m, "models.detect")
	m.settingsDialog.detecting = true

	mm, _ := m.Update(settingsDetectMsg{proposal: modeldetect.Proposal{
		Models: []ModelConfig{{Name: "probed", Model: "ollama:probed"}},
	}})
	m = mm.(Model)

	if m.settingsDialog.detecting {
		t.Error("the update loop did not clear the in-flight flag")
	}
	if !strings.Contains(m.copyFlash, "added 1") {
		t.Errorf("the result was not reported (copyFlash=%q)", m.copyFlash)
	}
}
