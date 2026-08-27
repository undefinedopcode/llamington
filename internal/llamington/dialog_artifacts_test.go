package llamington

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/undefinedopcode/ollama-acp/internal/artifacts"
)

// fakeArtifactStore is a bridge.ArtifactStore backed by an in-memory slice.
type fakeArtifactStore struct {
	items    []*artifacts.Artifact
	html     map[string]string
	enabled  bool
	opens    int
	listErr  error
	readErr  error
	openErr  error
	openedTo string
}

func (f *fakeArtifactStore) Open(_ context.Context, projectDir string) error {
	f.opens++
	f.openedTo = projectDir
	return f.openErr
}
func (f *fakeArtifactStore) Enabled() bool { return f.enabled }
func (f *fakeArtifactStore) Status() string {
	return "fake"
}
func (f *fakeArtifactStore) Create(context.Context, artifacts.CreateArgs) (*artifacts.Artifact, error) {
	return nil, fmt.Errorf("not implemented")
}
func (f *fakeArtifactStore) Read(_ context.Context, uuid string) (string, error) {
	if f.readErr != nil {
		return "", f.readErr
	}
	h, ok := f.html[uuid]
	if !ok {
		return "", fmt.Errorf("not found")
	}
	return h, nil
}
func (f *fakeArtifactStore) List(context.Context, artifacts.ListArgs) ([]*artifacts.Artifact, error) {
	return f.items, f.listErr
}
func (f *fakeArtifactStore) Update(context.Context, artifacts.UpdateArgs) (*artifacts.Artifact, error) {
	return nil, fmt.Errorf("not implemented")
}
func (f *fakeArtifactStore) Delete(context.Context, string) error { return nil }
func (f *fakeArtifactStore) Resolve(uuid string) (string, bool) {
	return "/tmp/" + uuid + ".html", true
}

// testModel builds a Model wired to the given stores, sized like a normal
// terminal so the dialog width and capacity math produces realistic numbers.
func testModel(t *testing.T, stores Stores) Model {
	t.Helper()
	m := NewModel(nil, nil, stores, nil, &Config{}, make(chan tea.Msg, 8), t.TempDir(), "")
	m.width, m.height = 120, 40
	return m
}

func sampleStore(cwd string) *fakeArtifactStore {
	now := time.Now()
	return &fakeArtifactStore{
		enabled: true,
		items: []*artifacts.Artifact{
			{UUID: "aaa", Title: "Here", Project: cwd, Scope: artifacts.ScopeLocal, CreatedAt: now, FilePath: "/tmp/aaa.html"},
			{UUID: "bbb", Title: "Elsewhere", Project: "/other/project", Scope: artifacts.ScopeLocal, CreatedAt: now.Add(-time.Hour), FilePath: "/tmp/bbb.html"},
		},
		html: map[string]string{
			"aaa": "<h1>Here</h1><p>body</p>",
			"bbb": "<h1>Elsewhere</h1>",
		},
	}
}

// TestShowArtifactDialogDisabled covers the two "nothing to show" paths: no
// store at all (external mode, or artifacts switched off) and a store that
// reports itself disabled. Both must explain themselves rather than opening an
// empty dialog.
func TestShowArtifactDialogDisabled(t *testing.T) {
	for name, stores := range map[string]Stores{
		"no store":       {},
		"store disabled": {Artifacts: &fakeArtifactStore{enabled: false}},
	} {
		t.Run(name, func(t *testing.T) {
			m := testModel(t, stores)
			m.showArtifactDialog()
			if m.artifactDialog != nil {
				t.Error("dialog opened with no usable store")
			}
			if len(m.messages) != 1 || !strings.Contains(m.messages[0].Content, "not enabled") {
				t.Errorf("expected an explanatory message, got %+v", m.messages)
			}
		})
	}
}

// TestShowArtifactDialogEmpty pins that an enabled store with nothing in it
// says so instead of opening an empty list.
func TestShowArtifactDialogEmpty(t *testing.T) {
	m := testModel(t, Stores{Artifacts: &fakeArtifactStore{enabled: true}})
	m.showArtifactDialog()
	if m.artifactDialog != nil {
		t.Error("dialog opened with no artifacts")
	}
	if len(m.messages) != 1 || !strings.Contains(m.messages[0].Content, "No artifacts") {
		t.Errorf("expected an empty-store message, got %+v", m.messages)
	}
}

// TestArtifactDialogProjectFilter covers the default scope and the [p] toggle.
// The manifest is global, so an unfiltered browser lists every project on the
// machine; but a filter that would show nothing must not be the default.
func TestArtifactDialogProjectFilter(t *testing.T) {
	m := testModel(t, Stores{Artifacts: sampleStore("")})
	store := sampleStore(m.cwd)
	m.stores.Artifacts = store

	m.showArtifactDialog()
	if m.artifactDialog == nil {
		t.Fatal("dialog did not open")
	}
	d := m.artifactDialog
	if !d.ProjectOnly {
		t.Error("expected the project filter on by default when this project has artifacts")
	}
	if got := len(d.visible(m)); got != 1 {
		t.Errorf("filtered list = %d rows, want 1", got)
	}

	// [p] widens to every project.
	d.Update(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	if got := len(d.visible(m)); got != 2 {
		t.Errorf("unfiltered list = %d rows, want 2", got)
	}
}

// TestArtifactDialogDefaultsToAllWhenProjectEmpty pins that opening in a
// project with no artifacts of its own shows the other projects' rather than
// an empty list.
func TestArtifactDialogDefaultsToAllWhenProjectEmpty(t *testing.T) {
	m := testModel(t, Stores{Artifacts: sampleStore("/somewhere/else")})
	m.showArtifactDialog()
	if m.artifactDialog == nil {
		t.Fatal("dialog did not open")
	}
	if m.artifactDialog.ProjectOnly {
		t.Error("project filter should stay off when this project has no artifacts")
	}
	if got := len(m.artifactDialog.visible(m)); got != 2 {
		t.Errorf("list = %d rows, want 2", got)
	}
}

// TestArtifactRowsReopenOnlyWhenOwned pins the data-race guard: Manager.Open
// rewrites the index without holding its mutex, so the browser may only
// re-Open a store the TUI owns, never the one the agent is also using.
func TestArtifactRowsReopenOnlyWhenOwned(t *testing.T) {
	shared := sampleStore("")
	m := testModel(t, Stores{Artifacts: shared})
	if _, err := m.artifactRows(); err != nil {
		t.Fatalf("artifactRows: %v", err)
	}
	if shared.opens != 0 {
		t.Errorf("shared store re-Opened %d times; must never be", shared.opens)
	}

	owned := sampleStore("")
	m2 := testModel(t, Stores{Artifacts: owned, ArtifactsOwned: true})
	if _, err := m2.artifactRows(); err != nil {
		t.Fatalf("artifactRows: %v", err)
	}
	if owned.opens != 1 {
		t.Errorf("owned store Opened %d times, want 1", owned.opens)
	}
	if owned.openedTo != m2.cwd {
		t.Errorf("owned store opened against %q, want cwd %q", owned.openedTo, m2.cwd)
	}
}

// TestArtifactReaderScrollClamps pins that the reader cannot scroll past
// either end of the document.
func TestArtifactReaderScrollClamps(t *testing.T) {
	m := testModel(t, Stores{Artifacts: sampleStore("")})
	d := &ArtifactDialog{DetailUUID: "aaa"}
	d.Lines = make([]string, 500)

	page := m.readerPage()
	maxScroll := len(d.Lines) - page

	d.Update(m, tea.KeyMsg{Type: tea.KeyUp}) // already at the top
	if d.ScrollOffset != 0 {
		t.Errorf("scrolled above the top: %d", d.ScrollOffset)
	}

	d.Update(m, tea.KeyMsg{Type: tea.KeyEnd})
	if d.ScrollOffset != maxScroll {
		t.Errorf("End = %d, want %d", d.ScrollOffset, maxScroll)
	}
	d.Update(m, tea.KeyMsg{Type: tea.KeyDown}) // already at the bottom
	if d.ScrollOffset != maxScroll {
		t.Errorf("scrolled past the bottom: %d, want %d", d.ScrollOffset, maxScroll)
	}

	// The wheel obeys the same bounds.
	d.scrollBy(m, -1000)
	if d.ScrollOffset != 0 {
		t.Errorf("wheel scrolled above the top: %d", d.ScrollOffset)
	}
	d.scrollBy(m, 100000)
	if d.ScrollOffset != maxScroll {
		t.Errorf("wheel scrolled past the bottom: %d, want %d", d.ScrollOffset, maxScroll)
	}
}

// TestArtifactReaderShorterThanPage pins that a document that fits on screen
// does not scroll at all — maxScroll would be negative without the clamp.
func TestArtifactReaderShorterThanPage(t *testing.T) {
	m := testModel(t, Stores{Artifacts: sampleStore("")})
	d := &ArtifactDialog{DetailUUID: "aaa", Lines: make([]string, 3)}

	d.Update(m, tea.KeyMsg{Type: tea.KeyEnd})
	if d.ScrollOffset != 0 {
		t.Errorf("short document scrolled to %d, want 0", d.ScrollOffset)
	}
	d.scrollBy(m, 10)
	if d.ScrollOffset != 0 {
		t.Errorf("short document wheel-scrolled to %d, want 0", d.ScrollOffset)
	}
}

// TestArtifactDialogWheelInListView pins the two-mode wheel contract: the
// reader consumes the wheel, but the list view declines it so the shared
// mouse handler can move the cursor instead.
func TestArtifactDialogWheelInListView(t *testing.T) {
	m := testModel(t, Stores{Artifacts: sampleStore("")})
	d := &ArtifactDialog{}
	if d.scrollBy(m, 3) {
		t.Error("list view consumed a wheel event; it must fall through to the cursor")
	}
	d.DetailUUID = "aaa"
	d.Lines = make([]string, 100)
	if !d.scrollBy(m, 3) {
		t.Error("reader declined a wheel event")
	}
}

// TestArtifactReaderEscReturnsToList pins the navigation contract: Esc in the
// reader closes the document, not the whole browser.
func TestArtifactReaderEscReturnsToList(t *testing.T) {
	m := testModel(t, Stores{Artifacts: sampleStore(t.TempDir())})
	m.artifactDialog = &ArtifactDialog{
		Rows:       []artifactRow{{UUID: "aaa", Title: "Here"}},
		DetailUUID: "aaa",
		Lines:      []string{"body"},
	}
	d := m.artifactDialog

	d.Update(m, tea.KeyMsg{Type: tea.KeyEsc})
	if d.DetailUUID != "" {
		t.Error("Esc in the reader did not return to the list")
	}
	if m.artifactDialog == nil {
		t.Error("Esc in the reader closed the whole dialog")
	}

	// A second Esc, now in the list view, closes the browser.
	m2, _ := d.Update(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m2.(Model).artifactDialog != nil {
		t.Error("Esc in the list view did not close the browser")
	}
}

// TestArtifactActivateRendersDocument covers the happy path from the list to a
// rendered document.
func TestArtifactActivateRendersDocument(t *testing.T) {
	store := sampleStore("")
	m := testModel(t, Stores{Artifacts: store})
	m.showArtifactDialog()
	if m.artifactDialog == nil {
		t.Fatal("dialog did not open")
	}
	d := m.artifactDialog
	d.activate(m)

	if d.DetailUUID == "" {
		t.Fatal("no document opened")
	}
	if len(d.Lines) == 0 {
		t.Fatalf("document rendered to nothing (err=%q)", d.LoadErr)
	}
	if d.renderWidth != m.artifactReaderWidth() {
		t.Errorf("render cache width = %d, want %d", d.renderWidth, m.artifactReaderWidth())
	}
	if !strings.Contains(strings.Join(d.Lines, "\n"), "Here") {
		t.Errorf("rendered document is missing its heading:\n%s", strings.Join(d.Lines, "\n"))
	}
}

// TestArtifactReaderPaintsDialogTint pins that the document sits on the dialog
// box's tinted background rather than on the app surface. glamour resets after
// every styled token, and the frame painter re-asserts the app surface at each
// one, so an unpainted reader shows as an untinted rectangle inside a tinted
// box. Asserting per cell rather than on a substring is what catches a hole
// that only opens after a mid-line reset.
func TestArtifactReaderPaintsDialogTint(t *testing.T) {
	truecolor(t)

	m := testModel(t, Stores{Artifacts: sampleStore("")})
	m.showArtifactDialog()
	d := m.artifactDialog
	if d == nil {
		t.Fatal("dialog did not open")
	}
	d.activate(m)
	if len(d.Lines) == 0 {
		t.Fatalf("document rendered to nothing (err=%q)", d.LoadErr)
	}

	tint := sgrParams(hexToAnsiBackground(m.styles.DialogSurface.Bg))
	frame := paintFrame(d.Render(m), m.styles.Surface, m.width, m.height)

	// "body" is the sample document's prose, so the line carrying it is one
	// glamour rendered. Only the box interior is tinted — the rounded border
	// itself is drawn on the app surface — so the check runs between the two
	// border glyphs, which line up with the cell indices because cellColors
	// reports one cell per rune.
	var checked int
	for _, line := range strings.Split(frame, "\n") {
		plain := []rune(ansi.Strip(line))
		if !strings.Contains(string(plain), "body") {
			continue
		}
		left, right := runeIndex(plain, '│'), lastRuneIndex(plain, '│')
		if left < 0 || right <= left {
			t.Fatalf("document line has no box borders to bound the interior: %q", string(plain))
		}
		checked++
		for i, c := range cellColors(line) {
			if i <= left || i >= right {
				continue
			}
			if c.bg != tint {
				t.Fatalf("cell %d of the document line has background %q, want the dialog tint %q\nline: %q",
					i, c.bg, tint, line)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no document line found in the frame")
	}
}

func runeIndex(rs []rune, want rune) int {
	for i, r := range rs {
		if r == want {
			return i
		}
	}
	return -1
}

func lastRuneIndex(rs []rune, want rune) int {
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i] == want {
			return i
		}
	}
	return -1
}

// TestArtifactActivateReadError pins that a document that cannot be read
// reports the failure in the reader rather than opening a blank pane or
// dropping the keypress.
func TestArtifactActivateReadError(t *testing.T) {
	store := sampleStore("")
	store.readErr = fmt.Errorf("disk gone")
	m := testModel(t, Stores{Artifacts: store})
	m.showArtifactDialog()
	d := m.artifactDialog
	if d == nil {
		t.Fatal("dialog did not open")
	}
	d.activate(m)

	if d.LoadErr == "" {
		t.Error("read failure was not surfaced")
	}
	if d.DetailUUID == "" {
		t.Error("expected the reader to open and show the error")
	}
}

// TestArtifactRowLabelFitsWidth pins that a row never exceeds the content
// column: a wrapped row would desynchronise the mouse hit-test, which assumes
// one screen row per entry.
func TestArtifactRowLabelFitsWidth(t *testing.T) {
	row := artifactRow{
		Title:   strings.Repeat("very long title ", 20),
		Tags:    []string{"alpha", "beta", "gamma", "delta", "epsilon"},
		Created: time.Now().Add(-3 * time.Hour),
	}
	for _, width := range []int{40, 60, 76, 100} {
		label := artifactRowLabel(row, width)
		if len(strings.Split(label, "\n")) != 1 {
			t.Errorf("width %d: label wrapped to multiple lines", width)
		}
		if got := len([]rune(label)); got > width {
			t.Errorf("width %d: label is %d runes, want <= %d: %q", width, got, width, label)
		}
	}
}

// TestArtifactListCursorMatchesFilter pins that the mouse hit-test resolves
// against the filtered rows Render drew, not the unfiltered set — otherwise a
// click lands on the wrong artifact whenever the filter is on.
func TestArtifactListCursorMatchesFilter(t *testing.T) {
	m := testModel(t, Stores{})
	m.stores.Artifacts = sampleStore(m.cwd)
	m.showArtifactDialog()
	d := m.artifactDialog
	if d == nil {
		t.Fatal("dialog did not open")
	}

	d.Render(m) // Render records the filtered rows for the cursor
	if got, want := d.listCursor().Total, len(d.visible(m)); got != want {
		t.Errorf("listCursor Total = %d, want %d (the filtered rows)", got, want)
	}

	// A reader that is open reports no list, so the wheel routes to scrolling.
	d.DetailUUID = "aaa"
	if got := d.listCursor().Total; got != 0 {
		t.Errorf("listCursor Total = %d while the reader is open, want 0", got)
	}
}
