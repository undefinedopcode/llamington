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
func (f *fakeWorkflowStore) Enabled() bool                       { return true }
func (f *fakeWorkflowStore) Diagnostic() string                  { return "fake" }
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
