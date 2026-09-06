package llamington

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// SettingsDialog browses the curated setting registry in settings_schema.go.
//
// It has two levels: a list of sections, and the settings within one section.
// Values are displayed but not yet editable — the editors arrive next. The
// navigation, column layout, windowing and mouse hit-testing are all in place
// now, which is the part that has to agree with the shared list substrate.
type SettingsDialog struct {
	// Section is the section being viewed, or "" for the section list.
	Section string
	// Selected is the cursor within whichever list is on screen.
	Selected int
	// sectionCursor remembers the position in the section list while a
	// section is open, so going back returns to where you were rather than
	// to the top.
	sectionCursor int
}

// showSettingsDialog opens the settings browser at the section list.
func (m *Model) showSettingsDialog() {
	m.settingsDialog = &SettingsDialog{}
}

// inSection reports whether the dialog is showing a section's settings rather
// than the list of sections.
func (d *SettingsDialog) inSection() bool { return d.Section != "" }

// rowCount is the length of the list currently on screen.
func (d *SettingsDialog) rowCount() int {
	if d.inSection() {
		return len(settingsIn(d.Section))
	}
	return len(settingSections())
}

func (d *SettingsDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyUp:
		d.moveTo(d.Selected - 1)
	case tea.KeyDown:
		d.moveTo(d.Selected + 1)
	case tea.KeyHome:
		d.moveTo(0)
	case tea.KeyEnd:
		d.moveTo(d.rowCount() - 1)
	case tea.KeyEnter, tea.KeyRight:
		return d.activate(m)
	case tea.KeySpace:
		return d.cycle(m, +1)
	case tea.KeyLeft:
		// Left ascends but never closes: a dialog that vanished on a stray
		// left-arrow at the top level would be startling.
		d.back()
	case tea.KeyEsc:
		if d.inSection() {
			d.back()
		} else {
			m.settingsDialog = nil
		}
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case " ", "]":
			return d.cycle(m, +1)
		case "[":
			return d.cycle(m, -1)
		case "r":
			return d.reset(m)
		}
	}
	return m, m.listenForMessages()
}

// currentSetting returns the setting under the cursor, if a section is open.
func (d *SettingsDialog) currentSetting() (Setting, bool) {
	if !d.inSection() {
		return Setting{}, false
	}
	list := settingsIn(d.Section)
	if len(list) == 0 {
		return Setting{}, false
	}
	return list[clampIndex(d.Selected, len(list))], true
}

// cycle advances the value under the cursor: a bool flips, an enum steps to
// the next (or previous) member. Kinds with no in-place representation — the
// bounded int and free strings — are left to their inline editor, and secrets
// explain themselves rather than doing nothing.
func (d *SettingsDialog) cycle(m Model, delta int) (tea.Model, tea.Cmd) {
	s, ok := d.currentSetting()
	if !ok {
		return m, m.listenForMessages()
	}
	if !s.Editable() {
		clear := m.flash(secretNotEditableReason(s.Key))
		return m, tea.Batch(m.listenForMessages(), clear)
	}
	switch s.Kind {
	case KindBool:
		return d.commit(m, s, !s.Get(m.config).(bool))
	case KindEnum:
		return d.commit(m, s, cycleEnum(s, s.Get(m.config).(string), delta))
	}
	return m, m.listenForMessages()
}

// reset restores the value under the cursor to its default.
func (d *SettingsDialog) reset(m Model) (tea.Model, tea.Cmd) {
	s, ok := d.currentSetting()
	if !ok {
		return m, m.listenForMessages()
	}
	if !s.Editable() {
		clear := m.flash(secretNotEditableReason(s.Key))
		return m, tea.Batch(m.listenForMessages(), clear)
	}
	if s.IsDefault(m.config) {
		clear := m.flash(s.Key + " is already at its default")
		return m, tea.Batch(m.listenForMessages(), clear)
	}
	return d.commit(m, s, s.DefaultValue())
}

// cycleEnum steps through an enum's members, wrapping at both ends. An
// unrecognised current value (a hand-edited config) lands on the first member
// rather than getting stuck.
func cycleEnum(s Setting, cur string, delta int) string {
	if len(s.Enum) == 0 {
		return cur
	}
	idx := 0
	for i, opt := range s.Enum {
		if opt == cur {
			idx = i
			break
		}
	}
	next := (idx + delta) % len(s.Enum)
	if next < 0 {
		next += len(s.Enum)
	}
	return s.Enum[next]
}

// commit writes a new value, applies whatever live side effect it has, saves
// the config, and reports the outcome in a toast.
//
// Apply-and-save per edit, matching what /theme already does: the config on
// disk always agrees with what the dialog shows, and there is no dirty state
// to reconcile if the dialog is abandoned. Every individual edit is one field
// and is individually reversible with [r].
func (d *SettingsDialog) commit(m Model, s Setting, v any) (tea.Model, tea.Cmd) {
	if m.config == nil {
		clear := m.flash("no config loaded")
		return m, tea.Batch(m.listenForMessages(), clear)
	}
	if err := s.Set(m.config, v); err != nil {
		clear := m.flash("⚠ " + err.Error())
		return m, tea.Batch(m.listenForMessages(), clear)
	}

	// Live settings have to be pushed through the same entry points the slash
	// commands use, or the dialog and /theme drift apart.
	live := m.applyLiveSetting(s)

	note := ""
	switch s.Scope {
	case ApplyNextSession:
		note = " — applies to the next session"
	case ApplyRestart:
		note = " — applies after restart"
	}
	if err := m.config.Save(); err != nil {
		note = " — NOT SAVED: " + err.Error()
	}

	clear := m.flash(fmt.Sprintf("%s = %s%s", s.Key, s.FormatValue(m.config), note))
	return m, tea.Batch(m.listenForMessages(), clear, live)
}

// applyLiveSetting performs the in-process effect of an ApplyLive setting, so
// the change is visible on the next repaint rather than the next session.
//
// Anything not listed here is read by the bridge at session setup and has
// nothing to apply now — which is exactly what its scope badge tells the user.
func (m *Model) applyLiveSetting(s Setting) tea.Cmd {
	if s.Scope != ApplyLive {
		return nil
	}
	var cmd tea.Cmd
	switch s.Key {
	case "theme":
		// The one place theming is applied: styles, spinner, textarea,
		// markdown renderer and cache invalidation in a single call.
		cmd = m.applyTheme(m.config.Theme)
	case "tui.inlineImages", "tui.maxImageRows":
		// image.go reads these at render time, so the rendered transcript
		// just has to be rebuilt.
		m.streamStaticValid = false
		m.invalidateMarkdownCaches()
	}
	m.setChatContentFollow(m.renderChat())
	return cmd
}

// flash shows a transient notice in the toast slot and returns the command
// that clears it again.
//
// The notice is written straight onto the model rather than sent as a
// CopyFlashMsg for the main loop to apply. The dialog is already holding the
// model, so the round trip buys nothing — and a Cmd-delivered toast can only
// be observed by running the Cmd, which for a dialog means running the
// batched listenForMessages too, and that blocks. Same shape as the ErrorMsg
// path: set the field, schedule the clear.
func (m *Model) flash(text string) tea.Cmd {
	m.copyFlash = text
	return m.scheduleCopyFlashClear()
}

// back returns from a section to the section list, restoring the cursor to
// the section that was open.
func (d *SettingsDialog) back() {
	if !d.inSection() {
		return
	}
	d.Section = ""
	d.Selected = d.sectionCursor
}

// activate descends into the section under the cursor. Within a section it
// does nothing yet; the value editors are the next step.
func (d *SettingsDialog) activate(m Model) (tea.Model, tea.Cmd) {
	if d.inSection() {
		return m, m.listenForMessages()
	}
	sections := settingSections()
	if len(sections) == 0 {
		return m, m.listenForMessages()
	}
	idx := clampIndex(d.Selected, len(sections))
	d.sectionCursor = idx
	d.Section = sections[idx]
	d.Selected = 0
	return m, m.listenForMessages()
}

// listCursor reports the list state for whichever level is showing.
//
// Header rows are the title and the blank beneath it. Body rows are every
// other non-list row: the three trailing rows (blank, footer line, hint) plus
// both scroll affordances. Both levels are laid out with the same row budget,
// which keeps this a single number.
//
// The trailing chrome is kept to three rows on purpose. dialogListCapacity
// floors the visible window at three entries however short the terminal is,
// so every extra fixed row is one the dialog can overflow the frame by on a
// small screen; at four trailing rows this dialog overflowed at heights where
// the model picker still fit.
func (d *SettingsDialog) listCursor() listCursor {
	return listCursor{
		Total:      d.rowCount(),
		Selected:   d.Selected,
		HeaderRows: 2,
		BodyRows:   7,
	}
}

func (d *SettingsDialog) moveTo(idx int) {
	d.Selected = clampIndex(idx, d.rowCount())
}

// Column widths for a settings row. The badge is the widest apply scope
// ("next session"); the value column fits a theme name or a five-figure
// number.
const (
	settingsScopeCol    = 12
	settingsValueCol    = 16
	settingsMinLabelCol = 16
	settingsColGap      = 1
)

// settingsColumns divides the content column between label, value and badge.
//
// Under pressure it sheds the badge first and squeezes the value second,
// because a row whose name is truncated to "Embedding ba…" is useless while
// one missing its badge is merely less informative.
func settingsColumns(inner int) (labelW, valueW, scopeW int) {
	scopeW, valueW = settingsScopeCol, settingsValueCol
	room := func() int { return inner - scopeW - valueW - 2*settingsColGap }
	if room() < settingsMinLabelCol {
		scopeW = 0
	}
	if room() < settingsMinLabelCol {
		valueW = 8
	}
	labelW = room()
	if scopeW == 0 {
		labelW += settingsColGap // one gap fewer to pay for
	}
	if labelW < 4 {
		labelW = 4
	}
	return labelW, valueW, scopeW
}

// padOrTrunc fits s to exactly w columns, ellipsising rather than wrapping so
// a row can never become two and desynchronise the mouse hit-test.
func padOrTrunc(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if lipgloss.Width(s) > w {
		return ansi.Truncate(s, w, "…")
	}
	return s + strings.Repeat(" ", w-lipgloss.Width(s))
}

// settingRowText builds the plain-text row for one setting. It is kept free of
// styling so renderListRow can paint the whole row in one style — nesting a
// dim value inside a selected row's background produces a ragged highlight.
func settingRowText(s Setting, c *Config, inner int) string {
	labelW, valueW, scopeW := settingsColumns(inner)
	row := padOrTrunc(s.Label, labelW) + strings.Repeat(" ", settingsColGap) + padOrTrunc(s.FormatValue(c), valueW)
	if scopeW > 0 {
		row += strings.Repeat(" ", settingsColGap) + padOrTrunc(s.Scope.String(), scopeW)
	}
	return row
}

// sectionRowText builds the plain-text row for one section: its name, and how
// many settings it holds and how many of those differ from the default.
func sectionRowText(section string, c *Config, inner int) string {
	n := len(settingsIn(section))
	meta := fmt.Sprintf("%d settings", n)
	if changed := changedInSection(c, section); changed > 0 {
		meta = fmt.Sprintf("%d settings · %d changed", n, changed)
	}
	labelW := inner - lipgloss.Width(meta) - settingsColGap
	if labelW < 4 {
		labelW = 4
	}
	return padOrTrunc(section, labelW) + strings.Repeat(" ", settingsColGap) + meta
}

func (d *SettingsDialog) Render(m Model) string {
	// The reference cap, not the picker cap: this is a multi-column layout
	// like the cheatsheet, and at 76 columns the value and badge crowd the
	// setting names out.
	boxW := m.dialogBoxWidthCapped(dialogReferenceCap)
	cw := m.dialogContentWidthCapped(dialogReferenceCap)
	inner := cw - 2 // the cursor gutter renderListRow prepends

	var b strings.Builder

	title := " Settings "
	if d.inSection() {
		title = " Settings › " + d.Section + " "
	}
	b.WriteString(m.styles.DialogTitle.Render(title))
	b.WriteString("\n\n")

	w := m.listWindowOf(d.listCursor())
	b.WriteString(m.renderMoreAbove(w))

	if d.inSection() {
		list := settingsIn(d.Section)
		for i := w.Start; i < w.End && i < len(list); i++ {
			b.WriteString(m.renderListRow(settingRowText(list[i], m.config, inner), i == d.Selected, cw))
			b.WriteString("\n")
		}
	} else {
		sections := settingSections()
		for i := w.Start; i < w.End && i < len(sections); i++ {
			b.WriteString(m.renderListRow(sectionRowText(sections[i], m.config, inner), i == d.Selected, cw))
			b.WriteString("\n")
		}
	}

	b.WriteString(m.renderMoreBelow(w))

	// Three trailing rows in both levels, matching listCursor's BodyRows: a
	// blank, one line of context, and the key hints.
	b.WriteString("\n")
	b.WriteString(m.styles.ToolSummary.Render(padOrTrunc(d.footerLine(m), cw)))
	b.WriteString("\n")
	// Truncated like every other row: at a narrow width the longer hint wraps
	// onto a second line, which pushes the dialog a row past the frame.
	b.WriteString(padOrTrunc(d.hint(), cw))

	return m.styles.DialogBox.Width(boxW).Render(b.String())
}

// hint is the key-hint line. It is written against the row under the cursor
// rather than the level, because most of these keys only apply to some kinds:
// advertising [Space] Toggle on a text field would be a lie, and the line is
// too narrow to list every key unconditionally.
func (d *SettingsDialog) hint() string {
	if !d.inSection() {
		return "[↑↓] Move  [Enter] Open  [Esc] Close"
	}
	s, ok := d.currentSetting()
	if !ok {
		return "[←/Esc] Back"
	}
	switch s.Kind {
	case KindBool:
		return "[Space] Toggle  [r] Reset  [←/Esc] Back"
	case KindEnum:
		return "[Space/[/]] Cycle  [r] Reset  [←/Esc] Back"
	case KindSecret:
		return "[←/Esc] Back  (not editable here)"
	default:
		return "[r] Reset  [←/Esc] Back"
	}
}

// footerLine is the single line of context above the key hints: the help text
// for the setting under the cursor, or — on the section list — which file is
// being browsed, which is what you want to know before you change anything.
func (d *SettingsDialog) footerLine(m Model) string {
	if !d.inSection() {
		if m.config == nil {
			return ""
		}
		return m.config.ConfigPath()
	}
	list := settingsIn(d.Section)
	if len(list) == 0 {
		return ""
	}
	s := list[clampIndex(d.Selected, len(list))]
	return s.Key + " — " + s.Help
}
