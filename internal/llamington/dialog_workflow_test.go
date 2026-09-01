package llamington

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

// fakeWorkflowStore is a bridge.WorkflowStore over an in-memory instance map.
// Status hands back a copy so a test can mutate the stored instance (append a
// step, flip its status) and see the dialog pick the change up on refresh, the
// way a running engine would.
type fakeWorkflowStore struct {
	instances map[string]*workflows.Instance
	listErr   error
	cancelled []string
}

func newFakeWorkflowStore(insts ...*workflows.Instance) *fakeWorkflowStore {
	f := &fakeWorkflowStore{instances: map[string]*workflows.Instance{}}
	for _, i := range insts {
		f.instances[i.ID] = i
	}
	return f
}

func (f *fakeWorkflowStore) Open(context.Context, string) error { return nil }
func (f *fakeWorkflowStore) Enabled() bool                      { return true }
func (f *fakeWorkflowStore) Diagnostic() string                 { return "fake" }
func (f *fakeWorkflowStore) Start(context.Context, workflows.StartArgs) (*workflows.Instance, error) {
	return nil, fmt.Errorf("not implemented")
}
func (f *fakeWorkflowStore) Status(_ context.Context, id string) (*workflows.Instance, error) {
	inst, ok := f.instances[id]
	if !ok {
		return nil, fmt.Errorf("not found")
	}
	cp := *inst
	cp.History = append([]workflows.StepLog(nil), inst.History...)
	return &cp, nil
}
func (f *fakeWorkflowStore) List(context.Context) ([]workflows.Summary, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []workflows.Summary
	for _, i := range f.instances {
		out = append(out, workflows.Summary{
			ID: i.ID, Definition: i.Definition, Status: i.Status,
			CurrentState: i.CurrentState, CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt,
		})
	}
	return out, nil
}
func (f *fakeWorkflowStore) Cancel(_ context.Context, id string) error {
	f.cancelled = append(f.cancelled, id)
	if inst, ok := f.instances[id]; ok {
		inst.Status = workflows.StatusCancelled
	}
	return nil
}

// sampleInstance is a finished two-step workflow whose second step produced a
// long, multi-line result — the case the reader exists for.
func sampleInstance() *workflows.Instance {
	t0 := time.Now().Add(-time.Minute)
	long := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 40)
	return &workflows.Instance{
		ID:           "wf_sample0001",
		Definition:   "review-changes",
		Status:       workflows.StatusSucceeded,
		CurrentState: "done",
		Context:      map[string]any{"findings": []string{"a", "b"}},
		CreatedAt:    t0,
		UpdatedAt:    t0.Add(30 * time.Second),
		History: []workflows.StepLog{
			{State: "collect", NextState: "review", Started: t0, Ended: t0.Add(5 * time.Second), Captured: "short"},
			{State: "review", NextState: "done", Started: t0.Add(5 * time.Second), Ended: t0.Add(30 * time.Second),
				Captured: "# Findings\n\n" + long + "\n\n" + long},
		},
	}
}

// openWorkflowDetail opens the dialog and drills into the first instance.
func openWorkflowDetail(t *testing.T, m *Model) *WorkflowDialog {
	t.Helper()
	m.showWorkflowDialog()
	if m.workflowDialog == nil {
		t.Fatal("dialog did not open")
	}
	d := m.workflowDialog
	d.activate(*m)
	if d.DetailID == "" || d.Detail == nil {
		t.Fatal("detail did not open")
	}
	return d
}

func key(k tea.KeyType) tea.KeyMsg { return tea.KeyMsg{Type: k} }
func runeKey(r string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)}
}

// TestWorkflowReaderOpensWrappedOutput covers the reader's lifecycle: Enter on
// a step opens it, the output is wrapped to the reader column rather than
// flattened to one line, scrolling clamps at both ends, and Esc returns to the
// detail view rather than closing the dialog.
func TestWorkflowReaderOpensWrappedOutput(t *testing.T) {
	m := testModel(t, Stores{Workflows: newFakeWorkflowStore(sampleInstance())})
	d := openWorkflowDetail(t, &m)

	if d.SelectedRow != 1 {
		t.Fatalf("detail should start on the latest step, got row %d", d.SelectedRow)
	}
	d.Update(m, key(tea.KeyEnter))
	if !d.OutputOpen {
		t.Fatal("Enter did not open the output reader")
	}
	if d.OutputRow != 1 {
		t.Errorf("reader shows row %d, want 1", d.OutputRow)
	}

	width := m.workflowReaderWidth()
	if len(d.OutputLines) < 10 {
		t.Fatalf("expected the long output to wrap into many lines, got %d", len(d.OutputLines))
	}
	for i, l := range d.OutputLines {
		if w := ansi.StringWidth(l); w > width {
			t.Errorf("line %d is %d wide, over the %d column", i, w, width)
		}
	}
	if !strings.HasPrefix(d.OutputLines[0], "# Findings") {
		t.Errorf("first line should be the output's first line, got %q", d.OutputLines[0])
	}

	// Scrolling clamps at the document's ends.
	page := m.workflowReaderPage()
	maxScroll := len(d.OutputLines) - page
	d.Update(m, key(tea.KeyUp))
	if d.OutputScroll != 0 {
		t.Errorf("scrolling above the top moved to %d", d.OutputScroll)
	}
	d.Update(m, key(tea.KeyEnd))
	if d.OutputScroll != maxScroll {
		t.Errorf("End went to %d, want %d", d.OutputScroll, maxScroll)
	}
	d.Update(m, key(tea.KeyPgDown))
	if d.OutputScroll != maxScroll {
		t.Errorf("PgDn past the end moved to %d", d.OutputScroll)
	}
	d.Update(m, runeKey("g"))
	if d.OutputScroll != 0 {
		t.Errorf("g went to %d, want 0", d.OutputScroll)
	}

	// The render shows the scrolled window and the "more" affordance.
	d.Update(m, key(tea.KeyDown))
	out := ansi.Strip(d.Render(m))
	if !strings.Contains(out, "↑ 1 more") {
		t.Errorf("render is missing the scrolled-above affordance:\n%s", out)
	}
	if !strings.Contains(out, "step 2 · review") {
		t.Errorf("render is missing the step title:\n%s", out)
	}

	// Esc peels back one layer only.
	d.Update(m, key(tea.KeyEsc))
	if d.OutputOpen {
		t.Error("Esc did not close the reader")
	}
	if d.DetailID == "" {
		t.Error("Esc from the reader closed the detail view too")
	}
}

// TestWorkflowReaderWheel pins the scrollable contract: the wheel scrolls the
// document only while the reader is open, and falls through otherwise so the
// list cursor still gets it.
func TestWorkflowReaderWheel(t *testing.T) {
	m := testModel(t, Stores{Workflows: newFakeWorkflowStore(sampleInstance())})
	d := openWorkflowDetail(t, &m)

	if d.scrollBy(m, 3) {
		t.Error("scrollBy handled the wheel with no reader open")
	}
	d.Update(m, key(tea.KeyEnter))
	if !d.scrollBy(m, 3) {
		t.Fatal("scrollBy ignored the wheel with the reader open")
	}
	if d.OutputScroll != 3 {
		t.Errorf("wheel scrolled to %d, want 3", d.OutputScroll)
	}
}

// TestWorkflowReaderShowsErrorFirst pins that a failed step's reason leads
// the reader and an output-less step still opens with a placeholder.
func TestWorkflowReaderShowsErrorFirst(t *testing.T) {
	inst := sampleInstance()
	inst.History[1].Error = "capture findings: expected a JSON object, got string"
	m := testModel(t, Stores{Workflows: newFakeWorkflowStore(inst)})
	d := openWorkflowDetail(t, &m)
	d.Update(m, key(tea.KeyEnter))
	if !strings.HasPrefix(ansi.Strip(d.OutputLines[0]), "Error: capture findings") {
		t.Errorf("error should lead the reader, got %q", d.OutputLines[0])
	}

	d.Update(m, key(tea.KeyEsc))
	d.Update(m, key(tea.KeyUp))
	inst.History[0].Captured = ""
	d.Detail.History[0].Captured = ""
	d.Update(m, key(tea.KeyEnter))
	if !d.OutputOpen || !strings.Contains(ansi.Strip(d.OutputLines[0]), "no output") {
		t.Errorf("empty step should open with a placeholder, got open=%v lines=%q", d.OutputOpen, d.OutputLines)
	}
}

// TestWrapPlain covers the two wrapping passes: words break at spaces, and a
// token wider than the column is hard-wrapped rather than left to be clipped.
func TestWrapPlain(t *testing.T) {
	lines := wrapPlain("alpha beta gamma delta", 11)
	if want := []string{"alpha beta", "gamma delta"}; strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Errorf("word wrap: got %q, want %q", lines, want)
	}
	lines = wrapPlain("https://example.com/a/very/long/path/that/does/not/break", 20)
	for i, l := range lines {
		if len(l) > 20 {
			t.Errorf("line %d not hard-wrapped: %q", i, l)
		}
	}
	if len(lines) < 3 {
		t.Errorf("expected the long token to split across lines, got %q", lines)
	}
	lines = wrapPlain("a\r\nb\tc", 40)
	if want := "a|b    c"; strings.Join(lines, "|") != want {
		t.Errorf("normalisation: got %q, want %q", strings.Join(lines, "|"), want)
	}
}

// TestWorkflowDetailPreview pins the preview pane: the selected step's output
// appears as its own wrapped lines rather than flattened into one, is capped
// at workflowPreviewLines with a count of the rest, and moving to a short step
// drops the overflow hint while keeping the pane the same height.
func TestWorkflowDetailPreview(t *testing.T) {
	m := testModel(t, Stores{Workflows: newFakeWorkflowStore(sampleInstance())})
	d := openWorkflowDetail(t, &m)

	out := ansi.Strip(d.Render(m))
	lines := strings.Split(out, "\n")
	rule := -1
	for i, l := range lines {
		if strings.Contains(l, "── step 2 · review") {
			rule = i
			break
		}
	}
	if rule < 0 {
		t.Fatalf("preview rule for the selected step is missing:\n%s", out)
	}
	if !strings.Contains(strings.TrimSpace(lines[rule+1]), "# Findings") {
		t.Errorf("first preview line should be the output's first line, got %q", lines[rule+1])
	}
	more := -1
	for i := rule + 1; i < len(lines) && i <= rule+workflowPreviewLines+1; i++ {
		if strings.Contains(lines[i], "more lines · Enter to open") {
			more = i
			break
		}
	}
	if more < 0 {
		t.Fatalf("overflow hint missing within %d rows of the rule:\n%s", workflowPreviewLines+1, out)
	}
	if got := more - rule - 1; got != workflowPreviewLines {
		t.Errorf("preview showed %d lines, want %d", got, workflowPreviewLines)
	}
	tallLong := len(lines)

	d.Update(m, key(tea.KeyUp))
	out = ansi.Strip(d.Render(m))
	if !strings.Contains(out, "── step 1 · collect") || !strings.Contains(out, "short") {
		t.Errorf("preview did not follow the cursor to step 1:\n%s", out)
	}
	if strings.Contains(out, "more lines") {
		t.Errorf("short output should not show an overflow hint:\n%s", out)
	}
	if got := len(strings.Split(out, "\n")); got != tallLong {
		t.Errorf("dialog height changed between steps: %d vs %d rows", got, tallLong)
	}
}

// runningInstance is a workflow mid-flight: one step logged, a second in
// progress.
func runningInstance() *workflows.Instance {
	t0 := time.Now().Add(-time.Minute)
	return &workflows.Instance{
		ID:           "wf_running001",
		Definition:   "triage",
		Status:       workflows.StatusRunning,
		CurrentState: "review",
		CreatedAt:    t0,
		UpdatedAt:    t0.Add(5 * time.Second),
		History: []workflows.StepLog{
			{State: "collect", NextState: "review", Started: t0, Ended: t0.Add(5 * time.Second), Captured: "collected 3 files"},
		},
	}
}

// TestWorkflowDetailRefreshFollowsTail pins the live-view cursor rule: [r] in
// the detail view re-fetches the instance, a cursor on the newest step follows
// the tail as steps land, and a cursor parked earlier stays put.
func TestWorkflowDetailRefreshFollowsTail(t *testing.T) {
	inst := runningInstance()
	store := newFakeWorkflowStore(inst)
	m := testModel(t, Stores{Workflows: store})
	d := openWorkflowDetail(t, &m)
	if d.SelectedRow != 1 {
		t.Fatalf("cursor should start on the in-flight row, got %d", d.SelectedRow)
	}

	inst.History = append(inst.History, workflows.StepLog{
		State: "review", NextState: "done", Started: inst.UpdatedAt, Ended: time.Now(), Captured: "reviewed",
	})
	inst.Status = workflows.StatusSucceeded
	inst.CurrentState = "done"

	d.Update(m, runeKey("r"))
	if len(d.Detail.History) != 2 {
		t.Fatalf("refresh did not pick up the new step: %d steps", len(d.Detail.History))
	}
	if d.SelectedRow != 1 {
		t.Errorf("cursor on the tail should follow it, got row %d", d.SelectedRow)
	}
	if d.Detail.Status != workflows.StatusSucceeded {
		t.Errorf("refresh did not pick up the new status: %s", d.Detail.Status)
	}

	// Parked earlier: stays.
	d.Update(m, key(tea.KeyUp))
	inst.History = append(inst.History, workflows.StepLog{State: "done", Started: time.Now(), Ended: time.Now()})
	d.Update(m, runeKey("r"))
	if d.SelectedRow != 0 {
		t.Errorf("parked cursor moved to %d on refresh", d.SelectedRow)
	}
}

// TestWorkflowListRefreshKeepsSelectionByID pins that a refresh which
// re-sorts the list keeps the cursor on the same instance, not the same row.
func TestWorkflowListRefreshKeepsSelectionByID(t *testing.T) {
	a, b := sampleInstance(), runningInstance()
	store := newFakeWorkflowStore(a, b)
	m := testModel(t, Stores{Workflows: store})
	m.showWorkflowDialog()
	d := m.workflowDialog
	if d == nil {
		t.Fatal("dialog did not open")
	}
	// Running first: b is row 0, a is row 1. Select a.
	d.Update(m, key(tea.KeyDown))
	if got := d.Summaries[d.Selected].ID; got != a.ID {
		t.Fatalf("expected %s selected, got %s", a.ID, got)
	}
	// b finishes and a becomes the most recent: a moves to row 0.
	b.Status = workflows.StatusSucceeded
	a.UpdatedAt = time.Now()
	d.Update(m, runeKey("r"))
	if got := d.Summaries[d.Selected].ID; got != a.ID {
		t.Errorf("cursor lost its instance across refresh: on %s, want %s", got, a.ID)
	}
	if d.Selected != 0 {
		t.Errorf("expected the re-sorted instance at row 0, cursor at %d", d.Selected)
	}
}

// TestWorkflowPollMsg covers the live-refresh tick: a current-generation tick
// refreshes the open dialog and reschedules, a stale one is ignored, and a
// tick with no dialog open does nothing.
func TestWorkflowPollMsg(t *testing.T) {
	inst := runningInstance()
	store := newFakeWorkflowStore(inst)
	m := testModel(t, Stores{Workflows: store})
	if cmd := m.showWorkflowDialog(); cmd == nil {
		t.Fatal("opening the dialog should schedule a poll")
	}
	openWorkflowDetail(t, &m) // reopens, so read the generation after it
	gen := m.workflowPollGen

	inst.History = append(inst.History, workflows.StepLog{State: "review", NextState: "done"})

	// Stale generation: ignored.
	mm, _ := m.Update(WorkflowPollMsg{Gen: gen - 1})
	m = mm.(Model)
	if len(m.workflowDialog.Detail.History) != 1 {
		t.Error("a stale poll tick refreshed the dialog")
	}

	// Current generation: refreshes and reschedules.
	mm, cmd := m.Update(WorkflowPollMsg{Gen: gen})
	m = mm.(Model)
	if len(m.workflowDialog.Detail.History) != 2 {
		t.Error("a current poll tick did not refresh the dialog")
	}
	if cmd == nil {
		t.Error("a current poll tick did not reschedule")
	}

	// Closed dialog: the tick is inert and does not reopen anything.
	m.workflowDialog = nil
	mm, _ = m.Update(WorkflowPollMsg{Gen: gen})
	if mm.(Model).workflowDialog != nil {
		t.Error("a poll tick reopened a closed dialog")
	}
}

// TestWorkflowPollCadence pins that the poll runs fast while something is
// running and slow otherwise.
func TestWorkflowPollCadence(t *testing.T) {
	m := testModel(t, Stores{Workflows: newFakeWorkflowStore(runningInstance())})
	m.showWorkflowDialog()
	if !m.workflowDialog.anyRunning() {
		t.Error("a running instance should be detected")
	}
	m2 := testModel(t, Stores{Workflows: newFakeWorkflowStore(sampleInstance())})
	m2.showWorkflowDialog()
	if m2.workflowDialog.anyRunning() {
		t.Error("a finished instance should not count as running")
	}
}

// longHistoryInstance is a finished workflow with n logged steps, the shape a
// foreach or retry loop produces.
func longHistoryInstance(n int) *workflows.Instance {
	t0 := time.Now().Add(-time.Hour)
	inst := &workflows.Instance{
		ID: "wf_long000001", Definition: "loop", Status: workflows.StatusSucceeded,
		CurrentState: "done", CreatedAt: t0, UpdatedAt: time.Now(),
	}
	for i := 0; i < n; i++ {
		inst.History = append(inst.History, workflows.StepLog{
			State: fmt.Sprintf("s%d", i+1), NextState: fmt.Sprintf("s%d", i+2),
			Started: t0.Add(time.Duration(i) * time.Second), Ended: t0.Add(time.Duration(i+1) * time.Second),
			Captured: fmt.Sprintf("result of step %d", i+1),
		})
	}
	return inst
}

// TestWorkflowDetailWindowsLongHistory pins that a long step list scrolls
// inside the frame instead of overflowing it: the render fits the terminal,
// the cursor row is always drawn, and the preview and hints survive.
func TestWorkflowDetailWindowsLongHistory(t *testing.T) {
	m := testModel(t, Stores{Workflows: newFakeWorkflowStore(longHistoryInstance(60))})
	m.height = 30
	d := openWorkflowDetail(t, &m)

	out := ansi.Strip(d.Render(m))
	if rows := len(strings.Split(out, "\n")); rows > m.height {
		t.Errorf("detail view is %d rows tall in a %d-row terminal", rows, m.height)
	}
	for _, want := range []string{"↑ ", "60. s60", "── step 60 · s60", "[Enter] Output"} {
		if !strings.Contains(out, want) {
			t.Errorf("render at the tail is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, " 1. s1 ") {
		t.Errorf("first step should be scrolled off at the tail:\n%s", out)
	}

	for i := 0; i < 70; i++ {
		d.Update(m, key(tea.KeyUp))
	}
	out = ansi.Strip(d.Render(m))
	for _, want := range []string{"↓ ", " 1. s1 ", "── step 1 · s1", "result of step 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("render at the top is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "↑ ") {
		t.Errorf("nothing should be above the window at the top:\n%s", out)
	}
}

// TestWorkflowDetailMouseRows pins the detail view's mouse contract: the step
// list is reported through listCursor, each screen row hit-tests to the step
// actually drawn there (with and without the error header and context line
// that shift the layout), hover moves the cursor, and a click opens the
// reader — which then reports no list so the wheel reaches scrollBy.
func TestWorkflowDetailMouseRows(t *testing.T) {
	withExtras := longHistoryInstance(40)
	withExtras.Error = "step s40: no transition matched"
	withExtras.Context = map[string]any{"k": "v"}
	for name, inst := range map[string]*workflows.Instance{
		"plain":             longHistoryInstance(40),
		"error and context": withExtras,
	} {
		t.Run(name, func(t *testing.T) {
			m := testModel(t, Stores{Workflows: newFakeWorkflowStore(inst)})
			m.height = 30
			d := openWorkflowDetail(t, &m)

			c := d.listCursor()
			if c.Total != len(inst.History) {
				t.Fatalf("listCursor reports %d rows, want %d", c.Total, len(inst.History))
			}
			w := m.listWindowOf(c)
			box := d.Render(m)
			_, boxY := m.dialogOrigin(d, box)
			first := boxY + dialogContentTop + c.HeaderRows
			if w.Above > 0 {
				first++
			}
			for k := 0; k < w.End-w.Start; k++ {
				if got := m.listRowAt(d, first+k); got != w.Start+k {
					t.Errorf("screen row %d hit-tests to step %d, want %d", first+k, got, w.Start+k)
				}
			}
			if got := m.listRowAt(d, first-1); got != -1 {
				t.Errorf("row above the list hit-tests to step %d", got)
			}
			// The row the hit-test resolves to must be the one drawn there.
			boxLines := strings.Split(ansi.Strip(box), "\n")
			if row := first - boxY; !strings.Contains(boxLines[row], fmt.Sprintf("%2d. s%d", w.Start+1, w.Start+1)) {
				t.Errorf("first list row is drawn at the wrong offset: %q", boxLines[row])
			}

			d.moveTo(w.Start)
			if d.SelectedRow != w.Start {
				t.Errorf("hover moved the cursor to %d, want %d", d.SelectedRow, w.Start)
			}
			d.activate(m)
			if !d.OutputOpen || d.OutputRow != w.Start {
				t.Errorf("click did not open the reader on step %d: open=%v row=%d", w.Start, d.OutputOpen, d.OutputRow)
			}
			if d.listCursor().Total != 0 {
				t.Error("the reader should report no list")
			}
		})
	}
}

// TestWorkflowListShowsCurrentState pins the list row: an in-flight instance
// names the state it is in, a finished one does not, and the age column is
// humanised.
func TestWorkflowListShowsCurrentState(t *testing.T) {
	m := testModel(t, Stores{Workflows: newFakeWorkflowStore(runningInstance(), sampleInstance())})
	m.showWorkflowDialog()
	if m.workflowDialog == nil {
		t.Fatal("dialog did not open")
	}
	out := ansi.Strip(m.workflowDialog.Render(m))
	if !strings.Contains(out, "@ review") {
		t.Errorf("running row should show its current state:\n%s", out)
	}
	if strings.Contains(out, "@ done") {
		t.Errorf("finished row should not show a state:\n%s", out)
	}
	if !(strings.Contains(out, "just now") || strings.Contains(out, "ago")) || strings.Contains(out, "m0s") {
		t.Errorf("age column should be humanised:\n%s", out)
	}
}

// TestWorkflowDetailInFlightRow covers the synthetic row for the step in
// progress: it is drawn and selectable, names the current state, has no
// output to open, follows the tail as steps land, and disappears when the
// instance finishes.
func TestWorkflowDetailInFlightRow(t *testing.T) {
	inst := runningInstance()
	m := testModel(t, Stores{Workflows: newFakeWorkflowStore(inst)})
	d := openWorkflowDetail(t, &m)

	if d.rowCount() != 2 {
		t.Fatalf("expected one logged step plus the in-flight row, got %d rows", d.rowCount())
	}
	out := ansi.Strip(d.Render(m))
	for _, want := range []string{"running @ review", " 2. review …", "[running]", "in progress"} {
		if !strings.Contains(out, want) {
			t.Errorf("render is missing %q:\n%s", want, out)
		}
	}

	d.Update(m, key(tea.KeyEnter))
	if d.OutputOpen {
		t.Error("the in-flight row has no output to open")
	}
	d.Update(m, key(tea.KeyDown))
	if d.SelectedRow != 1 {
		t.Errorf("Down moved past the in-flight row to %d", d.SelectedRow)
	}

	// A step lands and the instance moves on: the cursor follows to the new
	// in-flight row.
	inst.History = append(inst.History, workflows.StepLog{
		State: "review", NextState: "summarise", Started: inst.UpdatedAt, Ended: time.Now(), Captured: "reviewed",
	})
	inst.CurrentState = "summarise"
	d.Update(m, runeKey("r"))
	if d.rowCount() != 3 || d.SelectedRow != 2 {
		t.Errorf("after a step landed: rows=%d cursor=%d, want 3 and 2", d.rowCount(), d.SelectedRow)
	}
	if out := ansi.Strip(d.Render(m)); !strings.Contains(out, " 3. summarise …") {
		t.Errorf("in-flight row did not move to the new state:\n%s", out)
	}

	// Finished: the row goes away and the cursor lands on the last step.
	inst.Status = workflows.StatusSucceeded
	inst.CurrentState = "done"
	d.Update(m, runeKey("r"))
	if d.rowCount() != 2 || d.SelectedRow != 1 {
		t.Errorf("after finishing: rows=%d cursor=%d, want 2 and 1", d.rowCount(), d.SelectedRow)
	}
	if out := ansi.Strip(d.Render(m)); strings.Contains(out, "[running]") || strings.Contains(out, "@ done") {
		t.Errorf("finished instance still shows in-flight chrome:\n%s", out)
	}
}

// TestWorkflowCancel covers the two-key cancel: [x] arms it only for an
// in-flight instance, the prompt replaces the hints, [n] or Esc disarms
// without touching the store, [y] cancels and refreshes, and the same works
// from the detail view.
func TestWorkflowCancel(t *testing.T) {
	running, finished := runningInstance(), sampleInstance()
	store := newFakeWorkflowStore(running, finished)
	m := testModel(t, Stores{Workflows: store})
	m.showWorkflowDialog()
	d := m.workflowDialog
	if d == nil {
		t.Fatal("dialog did not open")
	}

	// Finished instance: [x] does nothing.
	d.Update(m, key(tea.KeyDown))
	if d.Summaries[d.Selected].Status != workflows.StatusSucceeded {
		t.Fatal("expected the finished instance selected")
	}
	d.Update(m, runeKey("x"))
	if d.ConfirmCancel != "" {
		t.Error("[x] armed a cancel on a finished instance")
	}

	// Running instance: arm, then decline.
	d.Update(m, key(tea.KeyUp))
	d.Update(m, runeKey("x"))
	if d.ConfirmCancel != running.ID {
		t.Fatalf("[x] did not arm a cancel for %s, got %q", running.ID, d.ConfirmCancel)
	}
	out := ansi.Strip(d.Render(m))
	if !strings.Contains(out, "Cancel triage") || !strings.Contains(out, "[y] Yes") {
		t.Errorf("armed cancel should show its prompt:\n%s", out)
	}
	if strings.Contains(out, "[Enter] Detail") {
		t.Errorf("the prompt should replace the hints, not join them:\n%s", out)
	}
	d.Update(m, key(tea.KeyDown)) // swallowed while armed
	if d.Selected != 0 {
		t.Error("the cursor moved while a cancel was armed")
	}
	d.Update(m, runeKey("n"))
	if d.ConfirmCancel != "" || len(store.cancelled) != 0 {
		t.Errorf("[n] should disarm without cancelling: armed=%q cancelled=%v", d.ConfirmCancel, store.cancelled)
	}
	d.Update(m, runeKey("x"))
	d.Update(m, key(tea.KeyEsc))
	if d.ConfirmCancel != "" || m.workflowDialog == nil {
		t.Error("Esc should disarm the cancel, not close the dialog")
	}

	// Confirm from the detail view.
	d.activate(m)
	if d.DetailID != running.ID {
		t.Fatalf("detail opened on %s, want %s", d.DetailID, running.ID)
	}
	d.Update(m, runeKey("x"))
	d.Update(m, runeKey("y"))
	if len(store.cancelled) != 1 || store.cancelled[0] != running.ID {
		t.Fatalf("[y] did not cancel %s: %v", running.ID, store.cancelled)
	}
	if d.Detail.Status != workflows.StatusCancelled {
		t.Errorf("detail did not refresh after cancel: %s", d.Detail.Status)
	}
	if d.rowCount() != 1 {
		t.Errorf("cancelled instance still shows an in-flight row: %d rows", d.rowCount())
	}
}

// TestWorkflowContextPane covers the inputs/context reader: [c] opens it
// with both bags pretty-printed and sorted, strings shown as themselves and
// structures as indented JSON; [y] has the plain text; a refresh while it is
// open picks up a new context key; Esc returns to the step list.
func TestWorkflowContextPane(t *testing.T) {
	inst := sampleInstance()
	inst.Inputs = map[string]any{"target": "main"}
	inst.Context = map[string]any{
		"findings": []string{"a", "b"},
		"note":     "short",
		"count":    2,
	}
	store := newFakeWorkflowStore(inst)
	m := testModel(t, Stores{Workflows: store})
	d := openWorkflowDetail(t, &m)

	d.Update(m, runeKey("c"))
	if !d.OutputOpen || d.readerKind != readerContext {
		t.Fatalf("[c] did not open the context pane: open=%v kind=%v", d.OutputOpen, d.readerKind)
	}
	doc := ansi.Strip(strings.Join(d.OutputLines, "\n"))
	for _, want := range []string{"Inputs (1)", "target: main", "Context (3)", "count: 2", "findings:", `  "a",`, "note: short"} {
		if !strings.Contains(doc, want) {
			t.Errorf("context pane is missing %q:\n%s", want, doc)
		}
	}
	if strings.Index(doc, "count:") > strings.Index(doc, "findings:") || strings.Index(doc, "findings:") > strings.Index(doc, "note:") {
		t.Errorf("keys should be sorted:\n%s", doc)
	}
	if !strings.Contains(d.OutputText, "target: main") || strings.Contains(d.OutputText, "\x1b[") {
		t.Errorf("copy text should be plain: %q", d.OutputText)
	}
	if out := ansi.Strip(d.Render(m)); !strings.Contains(out, "review-changes · wf_sample0… · context") {
		t.Errorf("reader title should name the pane:\n%s", out)
	}
	if d.listCursor().Total != 0 || !d.scrollBy(m, 1) {
		t.Error("the context pane should scroll like a document, not a list")
	}

	inst.Context["summary"] = "all good"
	d.Update(m, runeKey("r"))
	if doc := ansi.Strip(strings.Join(d.OutputLines, "\n")); !strings.Contains(doc, "summary: all good") {
		t.Errorf("refresh did not update the open pane:\n%s", doc)
	}

	d.Update(m, key(tea.KeyEsc))
	if d.OutputOpen || d.DetailID == "" {
		t.Error("Esc should return to the step list")
	}

	// Nothing in either bag: a placeholder rather than an empty document.
	inst.Inputs, inst.Context = nil, nil
	d.Update(m, runeKey("r"))
	d.Update(m, runeKey("c"))
	if doc := ansi.Strip(strings.Join(d.OutputLines, "\n")); !strings.Contains(doc, "no inputs or context") {
		t.Errorf("empty bags should show a placeholder:\n%s", doc)
	}
}

// TestFormatContextValue pins the value rendering rules.
func TestFormatContextValue(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want string
	}{
		{"plain text", "plain text"},
		{nil, "null"},
		{3, "3"},
		{true, "true"},
		{map[string]any{"k": 1}, "{\n  \"k\": 1\n}"},
	} {
		if got := formatContextValue(tc.in); got != tc.want {
			t.Errorf("formatContextValue(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
