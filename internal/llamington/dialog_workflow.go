package llamington

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/reflow/wordwrap"
	"github.com/muesli/reflow/wrap"

	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

// WorkflowDialog is the /workflows popup: a list of workflow instances, a
// drill-down detail view of one instance's step history with a preview of
// the selected step's output, and a reader over that for a step's full
// output or the instance's inputs and context. Mirrors dialog_task.go's
// list-plus-subview structure, one level deeper.
type WorkflowDialog struct {
	Summaries []workflows.Summary // list view
	Selected  int

	// Detail view: a fetched instance snapshot and the selected step row,
	// whose output is previewed under the list. DetailID == "" means list
	// view. The snapshot is refreshed by the poll tick while the view is
	// open, so on a running instance it is at most a second or so stale.
	DetailID    string
	Detail      *workflows.Instance
	SelectedRow int // step row in the detail view; may be the in-flight row

	// Reader: a scrollable document over the detail view — one step's
	// captured output, or the instance's inputs and context bags. The
	// detail view can only afford a few lines per step, and a step's result
	// is routinely a page of prose or JSON — before this the only way to
	// read it was to have the agent call workflow_status, which truncates
	// it too. OutputOpen == false means the step list is showing.
	OutputOpen   bool
	readerKind   readerKind
	OutputRow    int      // history index the reader is showing (readerStep)
	OutputLines  []string // wrapped document, one terminal line per entry
	OutputText   string   // the document as plain text, for [y]
	OutputScroll int
	outputWidth  int // wrap width the lines were built at, for resize

	// ConfirmCancel is the id of the instance [x] was pressed on, awaiting a
	// [y]. Cancelling throws away a run that may be many minutes in, so it
	// takes two keys, like the task dialog's stop.
	ConfirmCancel string
}

// showWorkflowDialog opens the workflow dialog or posts a message if the store
// is disabled or no instances exist.
func (m *Model) showWorkflowDialog() tea.Cmd {
	if m.stores.Workflows == nil {
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   "Workflows are not enabled (running in external mode, or disabled in config).",
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return m.listenForMessages()
	}
	summaries, err := m.stores.Workflows.List(context.Background())
	if err != nil || len(summaries) == 0 {
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   "No workflow instances.",
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return m.listenForMessages()
	}
	sortWorkflowsRunningFirst(summaries)
	m.workflowDialog = &WorkflowDialog{Summaries: summaries, Selected: 0}
	m.workflowPollGen++
	return tea.Batch(m.listenForMessages(), m.scheduleWorkflowPoll())
}

// Poll cadence for the open dialog. Fast while an instance is running, so a
// step landing shows up about when it happens; slow otherwise, which is
// enough to notice an instance the agent has just started and to keep the
// age column honest. The in-process store answers List from memory, so even
// the fast cadence is a few map reads a second.
const (
	workflowPollRunning = time.Second
	workflowPollIdle    = 5 * time.Second
)

// scheduleWorkflowPoll returns the tick that drives the dialog's live refresh.
// The tick carries the current generation so a chain from a previous open
// dies when it fires.
func (m Model) scheduleWorkflowPoll() tea.Cmd {
	gen := m.workflowPollGen
	interval := workflowPollIdle
	if m.workflowDialog != nil && m.workflowDialog.anyRunning() {
		interval = workflowPollRunning
	}
	return tea.Tick(interval, func(time.Time) tea.Msg {
		return WorkflowPollMsg{Gen: gen}
	})
}

// anyRunning reports whether the dialog is looking at something that can
// still change: a running instance in the list, or an open detail view of
// one.
func (d *WorkflowDialog) anyRunning() bool {
	if d.Detail != nil && d.Detail.Status == workflows.StatusRunning {
		return true
	}
	for _, s := range d.Summaries {
		if s.Status == workflows.StatusRunning {
			return true
		}
	}
	return false
}

// refreshWorkflowDialog re-queries the store and updates the dialog state.
// Closes the list view if no instances remain; refreshes the detail snapshot
// when one is open so running instances update live.
//
// Both cursors survive the refresh. The list is re-sorted by recency, so a
// running instance that just logged a step can change rows; the cursor
// follows the instance it was on rather than the row number. In the detail
// view a cursor sitting on the newest step follows the tail as steps land —
// that is the "watch it run" position — while a cursor parked on an earlier
// step stays where the user put it.
func (m *Model) refreshWorkflowDialog() {
	d := m.workflowDialog
	if d == nil || m.stores.Workflows == nil {
		return
	}
	summaries, err := m.stores.Workflows.List(context.Background())
	if err != nil || len(summaries) == 0 {
		m.workflowDialog = nil
		return
	}
	sortWorkflowsRunningFirst(summaries)
	var selectedID string
	if d.Selected >= 0 && d.Selected < len(d.Summaries) {
		selectedID = d.Summaries[d.Selected].ID
	}
	d.Summaries = summaries
	d.Selected = clampIndex(d.Selected, len(summaries))
	for i, s := range summaries {
		if s.ID == selectedID {
			d.Selected = i
			break
		}
	}

	// Refresh the detail snapshot if one is open.
	if d.DetailID != "" {
		inst, err := m.stores.Workflows.Status(context.Background(), d.DetailID)
		if err == nil {
			atTail := d.Detail == nil || d.SelectedRow >= d.rowCount()-1
			d.Detail = inst
			if atTail {
				d.SelectedRow = d.rowCount() - 1
			}
			d.SelectedRow = clampIndex(d.SelectedRow, d.rowCount())
			if d.OutputOpen && d.readerKind == readerContext {
				// The context bag grows as steps land; keep an open pane
				// current rather than showing a stale snapshot.
				d.wrapOutput(*m)
			}
		}
	}
}

// sortWorkflowsRunningFirst sorts summaries with running instances first,
// then by most-recently-updated. Stable so equal-status keeps recency order.
func sortWorkflowsRunningFirst(s []workflows.Summary) {
	sort.SliceStable(s, func(i, j int) bool {
		ir := s[i].Status == "running"
		jr := s[j].Status == "running"
		if ir != jr {
			return ir // running before non-running
		}
		return s[i].UpdatedAt.After(s[j].UpdatedAt)
	})
}

// workflowStatusIcon maps a workflow.Status to a single-glyph icon.
func workflowStatusIcon(status workflows.Status) string {
	switch status {
	case workflows.StatusRunning:
		return "●"
	case workflows.StatusSucceeded:
		return "✓"
	case workflows.StatusFailed:
		return "✗"
	case workflows.StatusCancelled:
		return "⊘"
	case workflows.StatusPaused:
		return "⏸"
	default:
		return "?"
	}
}

// shortID trims a wf_… instance id to its first 10 chars for compact display.
func shortID(id string) string {
	if len(id) > 10 {
		return id[:10] + "…"
	}
	return id
}

// Update handles input in the workflow dialog.
func (d *WorkflowDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// A pending cancel owns the keyboard until it is answered.
	if d.ConfirmCancel != "" {
		return d.updateConfirmCancel(m, msg)
	}

	// Innermost view first: the output reader sits over the detail view,
	// which sits over the list. Esc peels one layer at a time.
	if d.OutputOpen {
		return d.updateOutput(m, msg)
	}
	if d.DetailID != "" {
		return d.updateDetail(m, msg)
	}

	// List view
	switch msg.Type {
	case tea.KeyUp:
		if d.Selected > 0 {
			d.Selected--
		}
	case tea.KeyDown:
		if d.Selected < len(d.Summaries)-1 {
			d.Selected++
		}
	case tea.KeyEnter:
		return d.activate(m)
	case tea.KeyEsc:
		m.workflowDialog = nil
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "r":
			// Refresh the list.
			m.refreshWorkflowDialog()
		case "x":
			d.askCancel()
		}
	}
	return m, m.listenForMessages()
}

// cancelTarget is the instance a cancel would apply to in the current view,
// and whether it is still in flight (a finished instance has nothing to
// cancel, so [x] on one does nothing).
func (d *WorkflowDialog) cancelTarget() (id, definition string, inFlight bool) {
	if d.DetailID != "" {
		if d.Detail == nil {
			return "", "", false
		}
		return d.Detail.ID, d.Detail.Definition, workflowInFlight(d.Detail.Status)
	}
	if len(d.Summaries) == 0 {
		return "", "", false
	}
	s := d.Summaries[clampIndex(d.Selected, len(d.Summaries))]
	return s.ID, s.Definition, workflowInFlight(s.Status)
}

// askCancel arms the confirmation for the current view's instance.
func (d *WorkflowDialog) askCancel() {
	if id, _, inFlight := d.cancelTarget(); inFlight {
		d.ConfirmCancel = id
	}
}

// updateConfirmCancel answers an armed cancel: [y] cancels through the store
// and refreshes so the new status shows at once; anything else that reads as
// "no" disarms it. A store error goes to the error toast, since the dialog
// has no status line of its own.
func (d *WorkflowDialog) updateConfirmCancel(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	id := d.ConfirmCancel
	switch {
	case msg.Type == tea.KeyRunes && string(msg.Runes) == "y":
		d.ConfirmCancel = ""
		err := m.stores.Workflows.Cancel(context.Background(), id)
		m.refreshWorkflowDialog()
		if err != nil {
			m.lastError = "cancel workflow: " + err.Error()
			return m, tea.Batch(m.listenForMessages(), m.scheduleErrorToastClear())
		}
	case msg.Type == tea.KeyEsc, msg.Type == tea.KeyRunes && string(msg.Runes) == "n":
		d.ConfirmCancel = ""
	}
	return m, m.listenForMessages()
}

// hints returns the key-hint row for a view, or the cancel prompt in its
// place while a cancel is armed — the prompt replaces the hints rather than
// adding a row so the dialog does not grow, which would move the list under
// the mouse hit-test.
func (d *WorkflowDialog) hints(m Model, normal string) string {
	if d.ConfirmCancel == "" {
		return normal
	}
	_, definition, _ := d.cancelTarget()
	return m.styles.ErrorStyle.Render(fmt.Sprintf("Cancel %s %s?", definition, shortID(d.ConfirmCancel))) +
		"  [y] Yes  [n] No"
}

// activate performs Enter for whichever list is showing: on the instance list
// it opens the detail view; on the step list it opens the reader. Shared with
// the mouse path so a click and Enter can never diverge.
func (d *WorkflowDialog) activate(m Model) (tea.Model, tea.Cmd) {
	if d.OutputOpen {
		return m, m.listenForMessages()
	}
	if d.DetailID != "" {
		if d.Detail != nil {
			d.openOutput(m)
		}
		return m, m.listenForMessages()
	}
	if len(d.Summaries) > 0 {
		id := d.Summaries[clampIndex(d.Selected, len(d.Summaries))].ID
		inst, err := m.stores.Workflows.Status(context.Background(), id)
		if err == nil {
			d.DetailID = id
			d.Detail = inst
			d.SelectedRow = d.rowCount() - 1 // the latest step, or the one in flight
			if d.SelectedRow < 0 {
				d.SelectedRow = 0
			}
		}
	}
	return m, m.listenForMessages()
}

// workflowDetailBodyRows is the detail view's non-list rows below the step
// list: the blank above the preview, the preview pane, the blank above the
// hints, the hint row, and both scroll affordances. The context line adds two
// more when the instance has any.
const workflowDetailBodyRows = 1 + (workflowPreviewLines + 2) + 2 + 2

// listCursor reports whichever list is showing. On the instance list the
// header is the title and a blank. On the step list the header also holds the
// instance error block when there is one, and the body rows are the preview
// pane and what sits under it — so the mouse hit-test and the window size
// both come from exactly what renderDetail draws. The reader is a document,
// not a list, so it reports Total 0 and the mouse handler leaves it alone
// (the wheel reaches it through scrollBy instead).
func (d *WorkflowDialog) listCursor() listCursor {
	if d.OutputOpen {
		return listCursor{}
	}
	if d.DetailID != "" {
		if d.Detail == nil {
			return listCursor{}
		}
		c := listCursor{
			Total:      d.rowCount(),
			Selected:   d.SelectedRow,
			HeaderRows: 2,
			BodyRows:   workflowDetailBodyRows,
		}
		if d.Detail.Error != "" {
			c.HeaderRows += 2
		}
		if len(d.Detail.Context) > 0 {
			c.BodyRows += 2
		}
		return c
	}
	return listCursor{
		Total:      len(d.Summaries),
		Selected:   d.Selected,
		HeaderRows: 2,
		BodyRows:   6,
	}
}

func (d *WorkflowDialog) moveTo(idx int) {
	if d.DetailID != "" {
		if d.Detail != nil {
			d.SelectedRow = clampIndex(idx, d.rowCount())
		}
		return
	}
	d.Selected = clampIndex(idx, len(d.Summaries))
}

// updateDetail handles keys in the detail (step-history) view.
func (d *WorkflowDialog) updateDetail(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if d.Detail == nil {
		// Snapshot was lost (instance evicted); fall back to list.
		d.DetailID = ""
		return m, m.listenForMessages()
	}
	switch msg.Type {
	case tea.KeyUp:
		if d.SelectedRow > 0 {
			d.SelectedRow--
		}
	case tea.KeyDown:
		if d.SelectedRow < d.rowCount()-1 {
			d.SelectedRow++
		}
	case tea.KeyEnter:
		d.openOutput(m)
	case tea.KeyEsc:
		d.DetailID = ""
		d.Detail = nil
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "r":
			m.refreshWorkflowDialog()
		case "x":
			d.askCancel()
		case "c":
			d.openContext(m)
		}
	}
	return m, m.listenForMessages()
}

// Render renders the workflow dialog.
func (d *WorkflowDialog) Render(m Model) string {
	if d.OutputOpen && d.Detail != nil {
		return d.renderOutput(m)
	}
	if d.DetailID != "" && d.Detail != nil {
		return d.renderDetail(m)
	}
	return d.renderList(m)
}

// renderList renders the instance list view.
func (d *WorkflowDialog) renderList(m Model) string {
	var b strings.Builder
	cw := m.dialogContentWidth()
	b.WriteString(m.styles.DialogTitle.Render(" Workflows "))
	b.WriteString("\n\n")

	// Replaces a fixed 10-row cap whose window never scrolled, so instances
	// past the tenth were selectable but never drawn. The window comes from
	// listCursor so the mouse hit-test resolves rows against exactly what is
	// drawn here.
	w := m.listWindowOf(d.listCursor())
	b.WriteString(m.renderMoreAbove(w))

	for i := w.Start; i < w.End; i++ {
		b.WriteString(m.renderListRow(workflowSummaryLabel(d.Summaries[i]), i == d.Selected, cw))
		b.WriteString("\n")
	}

	b.WriteString(m.renderMoreBelow(w))

	b.WriteString("\n" + d.hints(m, "[↑/↓] Select  [Enter] Detail  [x] Cancel  [r] Refresh  [Esc] Close"))
	return m.styles.DialogBox.Width(m.dialogBoxWidth()).Render(b.String())
}

// workflowPreviewLines is how many lines of the selected step's output the
// detail view shows under the step list. Enough to recognise what a step
// returned — a heading and the opening of a result — without opening the
// reader; few enough that the step list keeps most of the dialog.
const workflowPreviewLines = 5

// workflowDetailWidth is the text column of the detail view. It uses the same
// reference ceiling as the reader so the preview wraps at the width the full
// document will, and the box does not change size when you press Enter.
func (m Model) workflowDetailWidth() int {
	w := m.dialogContentWidthCapped(dialogReferenceCap)
	if w < 20 {
		w = 20
	}
	return w
}

// renderDetail renders the step-history view for the selected instance.
func (d *WorkflowDialog) renderDetail(m Model) string {
	var b strings.Builder
	inst := d.Detail
	width := m.workflowDetailWidth()
	title := fmt.Sprintf(" %s · %s · %s ", inst.Definition, shortID(inst.ID), inst.Status)
	if workflowInFlight(inst.Status) {
		title = fmt.Sprintf(" %s · %s · %s @ %s ", inst.Definition, shortID(inst.ID), inst.Status, inst.CurrentState)
	}
	b.WriteString(m.styles.DialogTitle.Render(truncateRunesEllipsis(title, width)))
	b.WriteString("\n\n")

	if inst.Error != "" {
		b.WriteString(m.styles.ErrorStyle.Render("  Error: " + truncateStr(inst.Error, 70)))
		b.WriteString("\n\n")
	}

	if d.rowCount() == 0 {
		b.WriteString("  (no steps yet)\n")
	} else {
		// Windowed like every other list dialog. A foreach or retry loop
		// logs a step per iteration, and drawing them all overflowed the
		// frame — the overlay dropped the rows past the bottom, and the
		// preview and key hints with them.
		w := m.listWindowOf(d.listCursor())
		b.WriteString(m.renderMoreAbove(w))
		for i := w.Start; i < w.End; i++ {
			b.WriteString(m.renderListRow(d.rowLabel(i), i == d.SelectedRow, width))
			b.WriteString("\n")
		}
		b.WriteString(m.renderMoreBelow(w))
	}

	// Preview pane: the opening lines of the selected step's output, in
	// their own block under the list rather than inline. Inline, the pane
	// pushed every later row down by its own height, so the list jumped as
	// the cursor moved and no screen row mapped to a fixed step. Padded to a
	// fixed height for the same reason: the hints and context line below it
	// stay put as you move between short and long outputs.
	b.WriteString("\n")
	d.renderPreview(&b, m, width)

	// Context summary (compact): keys + truncated values.
	if len(inst.Context) > 0 {
		b.WriteString("\n  Context: ")
		keys := make([]string, 0, len(inst.Context))
		for k := range inst.Context {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%v", k, truncateStr(fmt.Sprintf("%v", inst.Context[k]), 30)))
		}
		ctxLine := strings.Join(parts, " ")
		if len(ctxLine) > 80 {
			ctxLine = ctxLine[:77] + "..."
		}
		b.WriteString(ctxLine + "\n")
	}

	b.WriteString("\n" + d.hints(m, "[↑/↓] Step  [Enter] Output  [c] Context  [x] Cancel  [r] Refresh  [Esc] Back"))
	return m.styles.DialogBox.Width(m.dialogBoxWidthCapped(dialogReferenceCap)).Render(b.String())
}

// workflowStepLabel formats one step row: index, the state transition, the
// step's duration, and an error marker. The row painter truncates it to the
// column rune-safely, which the previous byte slice did not — the arrow glyph
// is three bytes, and a cut through it left a broken rune on screen.
func workflowStepLabel(i int, step workflows.StepLog) string {
	dur := step.Ended.Sub(step.Started).Truncate(time.Millisecond)
	arrow := step.State
	if step.NextState != "" {
		arrow = step.State + " → " + step.NextState
	}
	line := fmt.Sprintf("%2d. %-28s %8s", i+1, arrow, dur)
	if step.Error != "" {
		line += "  [error]"
	}
	return line
}

// workflowInFlight reports whether an instance can still log steps.
func workflowInFlight(s workflows.Status) bool {
	return s == workflows.StatusRunning || s == workflows.StatusPaused
}

// rowCount is the number of rows the step list shows: every logged step, plus
// one synthetic row for the step in flight while the instance is running.
// Steps reach History only when they finish, so without that row a running
// instance's detail view could not say what it was doing right now.
func (d *WorkflowDialog) rowCount() int {
	if d.Detail == nil {
		return 0
	}
	n := len(d.Detail.History)
	if workflowInFlight(d.Detail.Status) {
		n++
	}
	return n
}

// workflowElapsed is how long the in-flight step has been running: since the
// previous step ended, or since the instance started when none has.
func workflowElapsed(inst *workflows.Instance) time.Duration {
	since := inst.CreatedAt
	if n := len(inst.History); n > 0 {
		since = inst.History[n-1].Ended
	}
	return time.Since(since)
}

// rowLabel formats row i of the step list: a logged step, or the in-flight
// row, which shows the current state, how long it has been there, and the
// instance status in place of the transition it has not made yet.
func (d *WorkflowDialog) rowLabel(i int) string {
	hist := d.Detail.History
	if i < len(hist) {
		return workflowStepLabel(i, hist[i])
	}
	elapsed := workflowElapsed(d.Detail).Truncate(time.Second)
	return fmt.Sprintf("%2d. %-28s %8s  [%s]", i+1, d.Detail.CurrentState+" …", elapsed, d.Detail.Status)
}

// workflowSummaryLabel formats one instance row. An instance still in flight
// shows the state it is in — the one thing you want to know about a workflow
// that has not finished — and every row shows a humanised age rather than a
// raw duration like 1h23m45s.
func workflowSummaryLabel(s workflows.Summary) string {
	at := ""
	if workflowInFlight(s.Status) {
		at = "@ " + s.CurrentState
	}
	return fmt.Sprintf("%s %-16s %s  %-9s %-16s %s",
		workflowStatusIcon(s.Status), s.Definition, shortID(s.ID), s.Status, at, humaneAge(s.UpdatedAt))
}

// renderPreview writes the preview pane for the selected step: a rule naming
// the step, up to workflowPreviewLines of its wrapped output, and a count of
// what the reader holds beyond that. Always exactly workflowPreviewLines+2
// rows so the layout under it is stable.
func (d *WorkflowDialog) renderPreview(b *strings.Builder, m Model, width int) {
	hist := d.Detail.History
	rows := 0
	if n := d.rowCount(); n > 0 {
		row := clampIndex(d.SelectedRow, n)
		var label string
		var lines []string
		if row < len(hist) {
			label = fmt.Sprintf("── step %d · %s ", row+1, hist[row].State)
			lines = stepOutputLines(m, hist[row], width)
		} else {
			label = fmt.Sprintf("── step %d · %s · %s ", row+1, d.Detail.CurrentState, d.Detail.Status)
			lines = []string{m.styles.ToolSummary.Render(fmt.Sprintf(
				"(in progress · %s elapsed · output appears when the step finishes)",
				workflowElapsed(d.Detail).Truncate(time.Second)))}
		}
		if pad := width - ansi.StringWidth(label); pad > 0 {
			label += strings.Repeat("─", pad)
		}
		b.WriteString(m.styles.ToolSummary.Render(ansi.Truncate(label, width, "")))
		b.WriteString("\n")
		rows++

		shown := len(lines)
		if shown > workflowPreviewLines {
			shown = workflowPreviewLines
		}
		for _, l := range lines[:shown] {
			b.WriteString(ansi.Truncate(l, width, "…"))
			b.WriteString("\n")
			rows++
		}
		if rest := len(lines) - shown; rest > 0 {
			b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("  … %d more lines · Enter to open", rest)))
			b.WriteString("\n")
			rows++
		}
	}
	for ; rows < workflowPreviewLines+2; rows++ {
		b.WriteString("\n")
	}
}

// ---------------------------------------------------------------------------
// Output reader
// ---------------------------------------------------------------------------

// workflowReaderBodyRows counts the reader's non-document rows: the title, the
// blank under it, the blank above the hints, the hint line, and the two scroll
// affordances. Same shape as the artifact reader.
const workflowReaderBodyRows = 6

// workflowReaderWidth is the text column the reader wraps into. Step output is
// a document rather than a list of labels, so it gets the wider reference
// ceiling the artifact reader and cheatsheet use.
func (m Model) workflowReaderWidth() int {
	w := m.dialogContentWidthCapped(dialogReferenceCap)
	if w < 20 {
		w = 20
	}
	return w
}

// workflowReaderPage is how many document lines fit on screen at once.
func (m Model) workflowReaderPage() int {
	return m.dialogListCapacity(workflowReaderBodyRows)
}

// openOutput opens the reader on the selected step. A step with nothing to
// show still opens, with a placeholder, so Enter never silently does nothing.
func (d *WorkflowDialog) openOutput(m Model) {
	hist := d.Detail.History
	if len(hist) == 0 || d.SelectedRow >= len(hist) {
		// Nothing logged yet, or the cursor is on the in-flight row: there
		// is no output to read until the step finishes.
		return
	}
	d.OutputRow = clampIndex(d.SelectedRow, len(hist))
	d.readerKind = readerStep
	d.OutputOpen = true
	d.OutputScroll = 0
	d.wrapOutput(m)
}

// readerKind is what the reader is showing.
type readerKind int

const (
	readerStep    readerKind = iota // one step's error and captured output
	readerContext                   // the instance's inputs and context bags
)

// what names the document for the copy confirmation.
func (k readerKind) what() string {
	if k == readerContext {
		return "workflow context"
	}
	return "step output"
}

// openContext opens the reader on the instance's inputs and context bags.
func (d *WorkflowDialog) openContext(m Model) {
	if d.Detail == nil {
		return
	}
	d.readerKind = readerContext
	d.OutputOpen = true
	d.OutputScroll = 0
	d.wrapOutput(m)
}

// wrapOutput (re)builds the reader's lines for whatever it is showing at the
// current width, recording the width so renderOutput can tell when a resize
// has made the cache stale. A resize doesn't route through the dialog's
// Update, so the render is the only place that can notice.
func (d *WorkflowDialog) wrapOutput(m Model) {
	width := m.workflowReaderWidth()
	switch d.readerKind {
	case readerContext:
		d.OutputLines, d.OutputText = contextLines(m, d.Detail, width)
	default:
		step := d.Detail.History[d.OutputRow]
		d.OutputLines = stepOutputLines(m, step, width)
		d.OutputText = step.Captured
	}
	d.outputWidth = width
}

// contextLines renders an instance's inputs and context bags as a document:
// a section per bag, each key in sorted order with its value pretty-printed
// (strings as themselves, everything else as indented JSON) and wrapped to
// the column. Captured step results land in the context bag, so this is where
// a workflow's actual products are read — the one-line summary under the
// step list only ever showed the first thirty characters of each. The plain
// text alongside is what [y] copies.
func contextLines(m Model, inst *workflows.Instance, width int) (lines []string, text string) {
	var plain strings.Builder
	section := func(name string, bag map[string]any) {
		if len(bag) == 0 {
			return
		}
		if len(lines) > 0 {
			lines = append(lines, "")
			plain.WriteString("\n")
		}
		header := fmt.Sprintf("%s (%d)", name, len(bag))
		lines = append(lines, m.styles.ToolEmphasis.Render(header))
		plain.WriteString(header + "\n")

		keys := make([]string, 0, len(bag))
		for k := range bag {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := formatContextValue(bag[k])
			plain.WriteString(k + ": " + v + "\n")
			key := m.styles.ToolName.Render(k + ":")
			vl := wrapPlain(v, width-2)
			// A short scalar sits on the key's line; anything longer goes
			// underneath, indented, so a JSON block keeps its shape.
			if len(vl) == 1 && ansi.StringWidth(k)+2+ansi.StringWidth(vl[0]) <= width {
				lines = append(lines, key+" "+vl[0])
				continue
			}
			lines = append(lines, key)
			for _, l := range vl {
				lines = append(lines, "  "+l)
			}
		}
	}
	section("Inputs", inst.Inputs)
	section("Context", inst.Context)
	if len(lines) == 0 {
		lines = []string{m.styles.ToolSummary.Render("(no inputs or context yet)")}
	}
	return lines, plain.String()
}

// formatContextValue renders one bag value: a string as itself (it is
// usually a step's prose or a document, which JSON-quoting would mangle),
// anything else as indented JSON.
func formatContextValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return "null"
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

// stepOutputLines renders one step's error and captured output as wrapped
// terminal lines. The error goes first: when a step failed, the reason is
// what you opened the reader to find, and the output below it is context.
func stepOutputLines(m Model, step workflows.StepLog, width int) []string {
	var lines []string
	if step.Error != "" {
		for _, l := range wrapPlain("Error: "+step.Error, width) {
			lines = append(lines, m.styles.ErrorStyle.Render(l))
		}
		if step.Captured != "" {
			lines = append(lines, "")
		}
	}
	if step.Captured != "" {
		lines = append(lines, wrapPlain(step.Captured, width)...)
	}
	if len(lines) == 0 {
		lines = []string{m.styles.ToolSummary.Render("(this step produced no output)")}
	}
	return lines
}

// wrapPlain wraps plain text to width, one terminal line per entry. Words wrap
// at spaces first; anything still wider than the column — a URL, a JSON blob,
// a long path — is then hard-wrapped, because the reader clips overlong lines
// and a clipped line is worse than a broken one.
func wrapPlain(s string, width int) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\t", "    ")
	if width < 1 {
		width = 1
	}
	s = wordwrap.String(s, width)
	s = wrap.String(s, width)
	return strings.Split(s, "\n")
}

// updateOutput handles keys while the reader is open. Same key map as the
// artifact reader so scrolling feels the same everywhere in the TUI.
func (d *WorkflowDialog) updateOutput(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	page := m.workflowReaderPage()
	maxScroll := len(d.OutputLines) - page
	if maxScroll < 0 {
		maxScroll = 0
	}

	switch msg.Type {
	case tea.KeyEsc:
		// Back to the step list, not out of the dialog.
		d.OutputOpen = false
		d.OutputLines = nil
	case tea.KeyUp:
		d.OutputScroll = clampScroll(d.OutputScroll-1, maxScroll)
	case tea.KeyDown:
		d.OutputScroll = clampScroll(d.OutputScroll+1, maxScroll)
	case tea.KeyPgUp:
		d.OutputScroll = clampScroll(d.OutputScroll-page, maxScroll)
	case tea.KeyPgDown, tea.KeySpace:
		d.OutputScroll = clampScroll(d.OutputScroll+page, maxScroll)
	case tea.KeyHome:
		d.OutputScroll = 0
	case tea.KeyEnd:
		d.OutputScroll = maxScroll
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "k":
			d.OutputScroll = clampScroll(d.OutputScroll-1, maxScroll)
		case "j":
			d.OutputScroll = clampScroll(d.OutputScroll+1, maxScroll)
		case "g":
			d.OutputScroll = 0
		case "G":
			d.OutputScroll = maxScroll
		case "y":
			return m, tea.Batch(copyToClipboard(d.OutputText, d.readerKind.what()), m.listenForMessages())
		case "r":
			// A logged step is immutable, so the open document cannot
			// change; but the refresh keeps the instance status and the
			// list behind the reader current for when Esc returns to them.
			m.refreshWorkflowDialog()
		case "q":
			m.workflowDialog = nil
		}
	}
	return m, m.listenForMessages()
}

// scrollBy moves the reader for the mouse wheel. Implements the scrollable
// interface; reports false while the list or detail view is showing so the
// wheel falls through to the list cursor there.
func (d *WorkflowDialog) scrollBy(m Model, delta int) bool {
	if !d.OutputOpen {
		return false
	}
	maxScroll := len(d.OutputLines) - m.workflowReaderPage()
	if maxScroll < 0 {
		maxScroll = 0
	}
	d.OutputScroll = clampScroll(d.OutputScroll+delta, maxScroll)
	return true
}

// renderOutput draws the reader, windowed by OutputScroll.
func (d *WorkflowDialog) renderOutput(m Model) string {
	if d.readerKind == readerStep && d.OutputRow >= len(d.Detail.History) {
		// The snapshot shrank under us (instance evicted and re-fetched).
		d.OutputOpen = false
		return d.renderDetail(m)
	}
	width := m.workflowReaderWidth()
	if d.outputWidth != width {
		d.wrapOutput(m)
	}

	var b strings.Builder
	var title string
	if d.readerKind == readerContext {
		title = fmt.Sprintf(" %s · %s · context ", d.Detail.Definition, shortID(d.Detail.ID))
	} else {
		step := d.Detail.History[d.OutputRow]
		title = fmt.Sprintf(" %s · step %d · %s ", d.Detail.Definition, d.OutputRow+1, step.State)
	}
	b.WriteString(m.styles.DialogTitle.Render(truncateRunesEllipsis(title, width)))
	b.WriteString("\n\n")

	page := m.workflowReaderPage()
	start := clampIndex(d.OutputScroll, len(d.OutputLines))
	if len(d.OutputLines) == 0 {
		start = 0
	}
	end := start + page
	if end > len(d.OutputLines) {
		end = len(d.OutputLines)
	}

	if start > 0 {
		b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("  ↑ %d more", start)))
		b.WriteString("\n")
	}
	for _, line := range d.OutputLines[start:end] {
		b.WriteString(ansi.Truncate(line, width, "…"))
		b.WriteString("\n")
	}
	if below := len(d.OutputLines) - end; below > 0 {
		b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("  ↓ %d more", below)))
		b.WriteString("\n")
	}

	b.WriteString("\n[↑/↓ PgUp/PgDn] Scroll  [y] Copy  [Esc] Back  [q] Close")
	return m.styles.DialogBox.Width(m.dialogBoxWidthCapped(dialogReferenceCap)).Render(b.String())
}

// truncateStr caps s to n visible characters, appending "..." when truncated.
func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}
