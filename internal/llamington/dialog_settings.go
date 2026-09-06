package llamington

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// SettingsDialog browses and edits the curated setting registry in
// settings_schema.go.
//
// It has three levels: a list of sections, the settings within one section,
// and — for a value that has to be typed rather than toggled — an inline
// editor on the row itself. Bools and enums never reach the third level; they
// change in place.
//
// Every edit is written, applied and saved immediately, the way /theme
// already behaves, so what the dialog shows and what is on disk never
// disagree.
type SettingsDialog struct {
	// Section is the section being viewed, or "" for the section list.
	Section string
	// Selected is the cursor within whichever list is on screen.
	Selected int
	// sectionCursor remembers the position in the section list while a
	// section is open, so going back returns to where you were rather than
	// to the top.
	sectionCursor int

	// editing is the key of the setting whose inline editor is open, or ""
	// when none is. Keyed rather than a bool so the editor can never end up
	// applied to a different row than the one it was opened on.
	editing string
	// buffer is the text typed so far in the inline editor.
	buffer string
	// editErr is the rejection message from the last attempt to commit the
	// buffer. It replaces the help line while it is set, so the reason a
	// value was refused is shown where the user is already looking.
	editErr string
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
	// The inline editor owns every key while it is open, including Space and
	// the bracket keys — a path or a model name may well contain them, and a
	// keystroke that edited the value *and* cycled the row would be a trap.
	if d.editing != "" {
		return d.updateEditor(m, msg)
	}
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

// beginEdit opens the inline editor on a setting, seeded with its current
// value so the common case is a small correction rather than a retype.
func (d *SettingsDialog) beginEdit(s Setting, c *Config) {
	d.editing = s.Key
	d.editErr = ""
	switch s.Kind {
	case KindInt:
		d.buffer = strconv.Itoa(s.Get(c).(int))
	case KindFloat:
		d.buffer = formatFloat(s.Get(c).(float64))
	default:
		d.buffer = s.Get(c).(string)
	}
}

// cancelEdit closes the editor without writing anything.
func (d *SettingsDialog) cancelEdit() {
	d.editing, d.buffer, d.editErr = "", "", ""
}

// updateEditor handles a key while the inline editor is open.
func (d *SettingsDialog) updateEditor(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		d.cancelEdit()
	case tea.KeyEnter:
		return d.commitEdit(m)
	case tea.KeyBackspace:
		if r := []rune(d.buffer); len(r) > 0 {
			d.buffer = string(r[:len(r)-1])
			d.editErr = ""
		}
	case tea.KeyCtrlU:
		d.buffer, d.editErr = "", ""
	case tea.KeySpace:
		d.buffer += " "
		d.editErr = ""
	case tea.KeyRunes:
		d.buffer += string(msg.Runes)
		d.editErr = ""
	}
	return m, m.listenForMessages()
}

// commitEdit parses the buffer and writes it, or leaves the editor open with
// the reason it was refused.
//
// A rejected value keeps the editor open rather than discarding what was
// typed: the user is one keystroke from fixing a typo, and closing on error
// would throw away the attempt along with the explanation.
func (d *SettingsDialog) commitEdit(m Model) (tea.Model, tea.Cmd) {
	s, ok := settingByKey(d.editing)
	if !ok {
		d.cancelEdit()
		return m, m.listenForMessages()
	}

	var v any = d.buffer
	switch s.Kind {
	case KindInt:
		n, err := strconv.Atoi(strings.TrimSpace(d.buffer))
		if err != nil {
			d.editErr = fmt.Sprintf("%q is not a number", d.buffer)
			return m, m.listenForMessages()
		}
		v = n
	case KindFloat:
		f, err := strconv.ParseFloat(strings.TrimSpace(d.buffer), 64)
		if err != nil {
			d.editErr = fmt.Sprintf("%q is not a number", d.buffer)
			return m, m.listenForMessages()
		}
		v = f
	}

	// Validate before closing, so a range failure lands in the editor rather
	// than as a toast over a dialog that has already moved on.
	if err := s.Set(FinalizedDefaults(), v); err != nil {
		d.editErr = err.Error()
		return m, m.listenForMessages()
	}

	d.cancelEdit()
	return d.commit(m, s, v)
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

// activate is Enter: it descends into a section from the top level, and does
// the obvious thing to the row under the cursor inside one — toggling a bool,
// stepping an enum, and opening the inline editor for a value that has to be
// typed.
func (d *SettingsDialog) activate(m Model) (tea.Model, tea.Cmd) {
	if d.inSection() {
		s, ok := d.currentSetting()
		if !ok {
			return m, m.listenForMessages()
		}
		switch s.Kind {
		case KindInt, KindFloat, KindString:
			d.beginEdit(s, m.config)
			return m, m.listenForMessages()
		default:
			return d.cycle(m, +1)
		}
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

// listState is the real list state: what Render draws and what the cursor
// moves through.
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
func (d *SettingsDialog) listState() listCursor {
	return listCursor{
		Total:      d.rowCount(),
		Selected:   d.Selected,
		HeaderRows: 2,
		BodyRows:   7,
	}
}

// listCursor is the mouse's view of the list, and is deliberately not the same
// as listState.
//
// While the inline editor is open it reports no list at all, which is what
// selectList documents a zero Total to mean. Without that, hovering the mouse
// would move a cursor the user cannot see — silently retargeting the edit in
// progress at whichever row the pointer happened to be over. Render keeps
// using listState, so the list is still drawn while editing.
func (d *SettingsDialog) listCursor() listCursor {
	if d.editing != "" {
		return listCursor{}
	}
	return d.listState()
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

	w := m.listWindowOf(d.listState())
	b.WriteString(m.renderMoreAbove(w))

	if d.inSection() {
		list := settingsIn(d.Section)
		for i := w.Start; i < w.End && i < len(list); i++ {
			text := settingRowText(list[i], m.config, inner)
			if d.editing != "" && d.editing == list[i].Key {
				text = editRowText(list[i], d.buffer, inner)
			}
			b.WriteString(m.renderListRow(text, i == d.Selected, cw))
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
	if d.editing != "" {
		return "[Enter] Save  [Esc] Cancel  [Ctrl+U] Clear"
	}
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
	if d.editing == s.Key && d.editErr != "" {
		return "⚠ " + d.editErr
	}
	if d.editing == s.Key && s.rangeText() != "" {
		return s.Key + " — " + s.rangeText()
	}
	return s.Key + " — " + s.Help
}

// editRowText renders a row whose value column is the inline editor: the
// label, then the buffer with a block cursor after it.
//
// The buffer is truncated from the left rather than the right, so what is
// visible is the end of what is being typed. A long path truncated the usual
// way would hide the characters the user is actually entering.
func editRowText(s Setting, buffer string, inner int) string {
	labelW, valueW, scopeW := settingsColumns(inner)
	// The editor borrows the badge column: the scope is on every other row in
	// the section anyway, and the extra width is worth more here.
	field := valueW + scopeW
	if scopeW > 0 {
		field += settingsColGap
	}

	shown := buffer + "▏"
	if field > 1 && lipgloss.Width(shown) > field {
		r := []rune(shown)
		shown = "…" + string(r[len(r)-field+1:])
	}
	return padOrTrunc(s.Label, labelW) + strings.Repeat(" ", settingsColGap) + padOrTrunc(shown, field)
}
