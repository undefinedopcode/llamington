package llamington

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/artifacts"
	"github.com/undefinedopcode/ollama-acp/internal/rexterm"
)

// ArtifactDialog is the /artifacts browser: a list of stored artifacts with a
// drill-down reader that shows one as Markdown. It mirrors dialog_workflow.go's
// list-plus-detail structure; the difference is that the detail is a document
// rather than a record, so it scrolls like PlanDialog instead of selecting rows.
//
// Artifacts are self-contained HTML. The reader converts to Markdown and hands
// the result to glamour (see artifact_md.go), which loses the presentational
// layer — colour, columns, inline SVG. "Open in browser" is the escape hatch
// when the terminal isn't enough, so the two views are complementary rather
// than the terminal being a poor copy.
type ArtifactDialog struct {
	Rows     []artifactRow // list view, newest first
	Selected int

	// ProjectOnly filters the list to artifacts created in this working
	// directory. The artifact manifest is global — one index shared by every
	// project on the machine — so without a filter a browser opened in one
	// repo lists documents from all of them.
	ProjectOnly bool

	// Reader view. DetailUUID == "" means the list is showing.
	DetailUUID   string
	DetailTitle  string
	DetailPath   string
	Lines        []string // rendered document, one terminal line per entry
	ScrollOffset int
	LoadErr      string

	// rowsForCursor is the filtered row slice as of the last render.
	// listCursor and moveTo have no Model to filter with, and the mouse
	// hit-test must resolve against exactly the rows Render drew — so Render
	// records them here rather than either side re-deriving the filter.
	rowsForCursor []artifactRow

	// Render cache inputs. glamour costs ~25ms on a typical artifact, so the
	// render is kept until something that changes its output moves: the wrap
	// width (a terminal resize) or the theme (a /theme switch). The source
	// HTML is held so a re-render doesn't have to hit the disk again.
	html        string
	renderWidth int
	renderTheme string
}

// artifactRow is a snapshot of one artifact's listing metadata.
//
// It is a copy rather than the *artifacts.Artifact the store hands back: with
// the in-process store the agent and the TUI share one manager, and
// Manager.Update mutates an existing record in place under its own lock.
// Holding the pointer would mean reading those fields unsynchronised while a
// turn is running. Copying at fetch time sidesteps that entirely.
type artifactRow struct {
	UUID     string
	Title    string
	Tags     []string
	Scope    string
	Project  string
	FilePath string
	Created  time.Time
}

// showArtifactDialog opens the browser, or posts a message explaining why
// there is nothing to open.
func (m *Model) showArtifactDialog() tea.Cmd {
	note := func(text string) tea.Cmd {
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   text,
			Timestamp: time.Now(),
		})
		m.setChatContent(m.renderChat())
		m.viewport.GotoBottom()
		return m.listenForMessages()
	}

	if m.stores.Artifacts == nil || !m.stores.Artifacts.Enabled() {
		return note("Artifacts are not enabled (disabled in config, or the store failed to open).")
	}

	rows, err := m.artifactRows()
	if err != nil {
		return note(fmt.Sprintf("Could not list artifacts: %v", err))
	}
	if len(rows) == 0 {
		return note("No artifacts yet. The agent creates them with the artifact_create tool.")
	}

	d := &ArtifactDialog{Rows: rows}
	// Default to this project's artifacts when there are any, so the common
	// case is focused — but never open on an empty list, which is what a
	// blanket project filter would do when every artifact is from elsewhere.
	d.ProjectOnly = m.countProjectArtifacts(rows) > 0
	m.artifactDialog = d
	return m.listenForMessages()
}

// artifactRows fetches and snapshots the artifact listing, newest first.
func (m Model) artifactRows() ([]artifactRow, error) {
	store := m.stores.Artifacts
	if store == nil {
		return nil, nil
	}

	// Re-Open only a store the TUI owns. Open replaces the manager's index
	// without holding its mutex, so re-Opening the instance the agent is also
	// using would race a concurrent artifact_create. A shared store needs no
	// refresh: the agent's own writes land in the very index listed here.
	if m.stores.ArtifactsOwned {
		if err := store.Open(context.Background(), m.cwd); err != nil {
			return nil, err
		}
	}

	list, err := store.List(context.Background(), artifacts.ListArgs{})
	if err != nil {
		return nil, err
	}
	rows := make([]artifactRow, 0, len(list))
	for _, a := range list {
		if a == nil {
			continue
		}
		rows = append(rows, artifactRow{
			UUID:     a.UUID,
			Title:    a.Title,
			Tags:     append([]string(nil), a.Tags...),
			Scope:    string(a.Scope),
			Project:  a.Project,
			FilePath: a.FilePath,
			Created:  a.CreatedAt,
		})
	}
	return rows, nil
}

// countProjectArtifacts reports how many rows were created in this cwd.
func (m Model) countProjectArtifacts(rows []artifactRow) int {
	n := 0
	for _, r := range rows {
		if r.Project == m.cwd {
			n++
		}
	}
	return n
}

// visible returns the rows the current filter shows.
func (d *ArtifactDialog) visible(m Model) []artifactRow {
	if !d.ProjectOnly {
		return d.Rows
	}
	out := make([]artifactRow, 0, len(d.Rows))
	for _, r := range d.Rows {
		if r.Project == m.cwd {
			out = append(out, r)
		}
	}
	return out
}

// refreshArtifactDialog re-queries the store, keeping the dialog open. Closes
// it if every artifact has since been deleted.
func (m *Model) refreshArtifactDialog() {
	if m.artifactDialog == nil {
		return
	}
	rows, err := m.artifactRows()
	if err != nil || len(rows) == 0 {
		m.artifactDialog = nil
		return
	}
	m.artifactDialog.Rows = rows
	if n := len(m.artifactDialog.visible(*m)); m.artifactDialog.Selected >= n {
		m.artifactDialog.Selected = n - 1
	}
	if m.artifactDialog.Selected < 0 {
		m.artifactDialog.Selected = 0
	}
}

// Update handles input in the artifact browser.
func (d *ArtifactDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if d.DetailUUID != "" {
		return d.updateReader(m, msg)
	}

	rows := d.visible(m)
	switch msg.Type {
	case tea.KeyUp:
		if d.Selected > 0 {
			d.Selected--
		}
	case tea.KeyDown:
		if d.Selected < len(rows)-1 {
			d.Selected++
		}
	case tea.KeyHome:
		d.Selected = 0
	case tea.KeyEnd:
		d.Selected = len(rows) - 1
	case tea.KeyEnter:
		return d.activate(m)
	case tea.KeyEsc:
		m.artifactDialog = nil
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "j":
			if d.Selected < len(rows)-1 {
				d.Selected++
			}
		case "k":
			if d.Selected > 0 {
				d.Selected--
			}
		case "o":
			if row, ok := d.current(m); ok {
				return m, tea.Batch(openInBrowser(row.FilePath), m.listenForMessages())
			}
		case "y":
			if row, ok := d.current(m); ok {
				return m, tea.Batch(copyToClipboard(row.FilePath, "artifact path"), m.listenForMessages())
			}
		case "p":
			// Toggling the filter changes which rows exist, so the cursor
			// has to be brought back inside the new list.
			d.ProjectOnly = !d.ProjectOnly
			d.Selected = clampIndex(d.Selected, len(d.visible(m)))
		case "r":
			m.refreshArtifactDialog()
		case "q":
			m.artifactDialog = nil
		}
	}
	return m, m.listenForMessages()
}

// current returns the row under the cursor.
func (d *ArtifactDialog) current(m Model) (artifactRow, bool) {
	rows := d.visible(m)
	if len(rows) == 0 {
		return artifactRow{}, false
	}
	return rows[clampIndex(d.Selected, len(rows))], true
}

// activate opens the selected artifact in the reader. Shared by Enter and by a
// mouse click on the row.
func (d *ArtifactDialog) activate(m Model) (tea.Model, tea.Cmd) {
	row, ok := d.current(m)
	if !ok {
		return m, m.listenForMessages()
	}

	html, err := m.stores.Artifacts.Read(context.Background(), row.UUID)
	if err != nil {
		d.LoadErr = err.Error()
		d.DetailUUID = row.UUID
		d.DetailTitle = row.Title
		d.DetailPath = row.FilePath
		d.Lines = nil
		return m, m.listenForMessages()
	}

	d.DetailUUID = row.UUID
	d.DetailTitle = row.Title
	d.DetailPath = row.FilePath
	d.ScrollOffset = 0
	d.LoadErr = ""
	d.html = html
	d.renderInto(m)
	return m, m.listenForMessages()
}

// renderInto converts and renders the held HTML at the current width and
// theme, recording both so Render can tell when the cache has gone stale.
func (d *ArtifactDialog) renderInto(m Model) {
	width := m.artifactReaderWidth()
	lines, err := m.renderArtifact(d.html, width)
	if err != nil {
		d.LoadErr = err.Error()
		d.Lines = nil
		return
	}
	d.Lines = lines
	d.renderWidth = width
	d.renderTheme = m.themeName
}

// artifactReaderWidth is the text column the reader renders into. Artifacts
// are documents rather than lists of short labels, so the reader uses the
// wider reference ceiling — the same one the cheatsheet uses — instead of the
// picker width.
func (m Model) artifactReaderWidth() int {
	w := m.dialogContentWidthCapped(dialogReferenceCap)
	if w < 20 {
		w = 20
	}
	return w
}

// readerPage is how many document lines fit on screen at once.
func (m Model) readerPage() int {
	return m.dialogListCapacity(artifactReaderBodyRows)
}

// artifactReaderBodyRows counts the reader's non-document rows: the title, the
// blank under it, the blank above the hints, the hint line, and the two scroll
// affordances.
const artifactReaderBodyRows = 6

// updateReader handles keys while a document is open.
func (d *ArtifactDialog) updateReader(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	page := m.readerPage()
	maxScroll := len(d.Lines) - page
	if maxScroll < 0 {
		maxScroll = 0
	}
	clamp := func(v int) int {
		if v < 0 {
			return 0
		}
		if v > maxScroll {
			return maxScroll
		}
		return v
	}

	switch msg.Type {
	case tea.KeyEsc:
		// Back to the list, not out of the dialog: the browser is a place you
		// move around in, and Esc from a document means "close the document".
		d.DetailUUID = ""
		d.Lines = nil
		d.html = ""
	case tea.KeyUp:
		d.ScrollOffset = clamp(d.ScrollOffset - 1)
	case tea.KeyDown:
		d.ScrollOffset = clamp(d.ScrollOffset + 1)
	case tea.KeyPgUp:
		d.ScrollOffset = clamp(d.ScrollOffset - page)
	case tea.KeyPgDown, tea.KeySpace:
		d.ScrollOffset = clamp(d.ScrollOffset + page)
	case tea.KeyHome:
		d.ScrollOffset = 0
	case tea.KeyEnd:
		d.ScrollOffset = maxScroll
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "k":
			d.ScrollOffset = clamp(d.ScrollOffset - 1)
		case "j":
			d.ScrollOffset = clamp(d.ScrollOffset + 1)
		case "g":
			d.ScrollOffset = 0
		case "G":
			d.ScrollOffset = maxScroll
		case "o":
			return m, tea.Batch(openInBrowser(d.DetailPath), m.listenForMessages())
		case "y":
			return m, tea.Batch(copyToClipboard(d.DetailPath, "artifact path"), m.listenForMessages())
		case "q":
			m.artifactDialog = nil
		}
	}
	return m, m.listenForMessages()
}

// scrollBy moves the reader's viewport, for the mouse wheel. Implements the
// scrollable interface.
func (d *ArtifactDialog) scrollBy(m Model, delta int) bool {
	if d.DetailUUID == "" {
		return false
	}
	maxScroll := len(d.Lines) - m.readerPage()
	if maxScroll < 0 {
		maxScroll = 0
	}
	d.ScrollOffset = clampScroll(d.ScrollOffset+delta, maxScroll)
	return true
}

// listCursor reports the list's state. A reader that is open reports Total 0,
// which tells the mouse handler this dialog is not showing a list right now;
// wheel events then route to scrollBy instead.
func (d *ArtifactDialog) listCursor() listCursor {
	if d.DetailUUID != "" {
		return listCursor{}
	}
	return listCursor{
		Total:      len(d.rowsForCursor),
		Selected:   d.Selected,
		HeaderRows: 2,
		BodyRows:   6,
	}
}

func (d *ArtifactDialog) moveTo(idx int) {
	d.Selected = clampIndex(idx, len(d.rowsForCursor))
}

// Render draws the browser.
func (d *ArtifactDialog) Render(m Model) string {
	if d.DetailUUID != "" {
		return d.renderReader(m)
	}
	return d.renderList(m)
}

// renderList draws the artifact list.
func (d *ArtifactDialog) renderList(m Model) string {
	var b strings.Builder
	cw := m.dialogContentWidth()

	rows := d.visible(m)
	d.rowsForCursor = rows
	d.Selected = clampIndex(d.Selected, len(rows))

	title := " Artifacts "
	if d.ProjectOnly {
		title = " Artifacts · this project "
	}
	b.WriteString(m.styles.DialogTitle.Render(title))
	b.WriteString("\n\n")

	if len(rows) == 0 {
		b.WriteString("  (no artifacts for this project — press [p] to show all)\n")
		b.WriteString("\n[p] All projects  [r] Refresh  [Esc] Close")
		return m.styles.DialogBox.Width(m.dialogBoxWidth()).Render(b.String())
	}

	w := m.listWindowOf(d.listCursor())
	b.WriteString(m.renderMoreAbove(w))
	for i := w.Start; i < w.End && i < len(rows); i++ {
		b.WriteString(m.renderListRow(artifactRowLabel(rows[i], cw), i == d.Selected, cw))
		b.WriteString("\n")
	}
	b.WriteString(m.renderMoreBelow(w))

	b.WriteString("\n[↑/↓] Select  [Enter] Read  [o] Browser  [y] Copy path  [p] Scope  [r] Refresh  [Esc] Close")
	return m.styles.DialogBox.Width(m.dialogBoxWidth()).Render(b.String())
}

// artifactRowLabel formats one list row: title, age, and tags, with the title
// given whatever width the other two don't need.
func artifactRowLabel(r artifactRow, width int) string {
	age := humaneAge(r.Created)
	tags := strings.Join(r.Tags, ",")

	// Reserve the fixed columns (age, gutter) and give the rest to the title,
	// with tags taking what is left over after that.
	const gutter = 2
	titleW := width - gutter - len(age) - 2
	if tags != "" {
		if tagW := len(tags); tagW > 20 {
			tags = tags[:19] + "…"
		}
		titleW -= len(tags) + 2
	}
	if titleW < 10 {
		titleW = 10
	}

	label := fmt.Sprintf("%-*s  %s", titleW, truncateRunesEllipsis(r.Title, titleW), age)
	if tags != "" {
		label += "  " + tags
	}
	return label
}

// humaneAge renders a timestamp as a compact relative age.
func humaneAge(t time.Time) string {
	if t.IsZero() {
		return "     "
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// renderReader draws the open document, windowed by ScrollOffset.
func (d *ArtifactDialog) renderReader(m Model) string {
	// Re-render when the wrap width or theme has moved since the cache was
	// filled. A resize doesn't route through this dialog's Update, so this is
	// the only place that can notice.
	if d.html != "" && (d.renderWidth != m.artifactReaderWidth() || d.renderTheme != m.themeName) {
		d.renderInto(m)
	}

	var b strings.Builder
	width := m.artifactReaderWidth()

	b.WriteString(m.styles.DialogTitle.Render(" " + truncateRunesEllipsis(d.DetailTitle, width-2) + " "))
	b.WriteString("\n\n")

	if d.LoadErr != "" {
		b.WriteString(m.styles.ErrorStyle.Render("  Could not render: " + d.LoadErr))
		b.WriteString("\n\n[o] Open in browser  [Esc] Back")
		return m.styles.DialogBox.Width(m.dialogBoxWidthCapped(dialogReferenceCap)).Render(b.String())
	}

	page := m.readerPage()
	start := clampIndex(d.ScrollOffset, len(d.Lines))
	if len(d.Lines) == 0 {
		start = 0
	}
	end := start + page
	if end > len(d.Lines) {
		end = len(d.Lines)
	}

	if start > 0 {
		b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("  ↑ %d more", start)))
		b.WriteString("\n")
	}
	// The document is the one thing in the box that colors itself: glamour
	// emits a reset per styled token, and the frame painter re-asserts the app
	// surface after each one, so an unpainted reader reads as a rectangle of
	// untinted background inside a tinted dialog. Painting each line onto the
	// dialog surface — padded to the text column so short lines still fill it —
	// keeps the tint continuous behind the prose.
	for _, line := range d.Lines[start:end] {
		b.WriteString(paintLine(line, m.styles.DialogSurface, width))
		b.WriteString("\n")
	}
	if below := len(d.Lines) - end; below > 0 {
		b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("  ↓ %d more", below)))
		b.WriteString("\n")
	}

	b.WriteString("\n[↑/↓ PgUp/PgDn] Scroll  [o] Browser  [y] Copy path  [Esc] Back")
	return m.styles.DialogBox.Width(m.dialogBoxWidthCapped(dialogReferenceCap)).Render(b.String())
}

// openInBrowser opens a path with the default handler of the machine the
// user is looking at. The artifact is a standalone HTML file, so this shows
// it with its own styling — the fidelity the terminal necessarily drops.
//
// In Rex that machine is the one running the Rex app (a Mac, a phone), not
// the server llamington runs on, so "rex open" downloads the file there and
// opens it. Elsewhere the platform's opener runs here.
func openInBrowser(path string) tea.Cmd {
	if path == "" {
		return nil
	}
	if rexBin := rexOpener(); rexBin != "" {
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, rexBin, "open", path).CombinedOutput()
			if err != nil {
				return CopyFlashMsg{Text: "Open failed: " + firstLine(string(out), err)}
			}
			return CopyFlashMsg{Text: "✓ Opened in the Rex app"}
		}
	}
	return func() tea.Msg {
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.Command("open", path)
		case "windows":
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
		default:
			cmd = exec.Command("xdg-open", path)
		}
		if err := cmd.Start(); err != nil {
			return CopyFlashMsg{Text: "Open failed: " + err.Error()}
		}
		// Reap the child rather than leaving a zombie; the opener exits as
		// soon as it has handed off to the browser.
		go func() { _ = cmd.Wait() }()
		return CopyFlashMsg{Text: "✓ Opened in browser"}
	}
}

// rexOpener returns the rex CLI to open files with, or "" outside Rex or
// when it can't be found. Rex puts its binary directory in REX_BIN_DIR.
func rexOpener() string {
	if !rexterm.InRex() {
		return ""
	}
	if dir := os.Getenv("REX_BIN_DIR"); dir != "" {
		p := filepath.Join(dir, "rex")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("rex"); err == nil {
		return p
	}
	return ""
}

// firstLine is the first non-blank line of a command's output, or err's
// text when it printed nothing.
func firstLine(out string, err error) string {
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return err.Error()
}

// copyToClipboard copies text and reports the result in the status line,
// reusing the same transient confirmation as click-to-copy.
func copyToClipboard(text, what string) tea.Cmd {
	if text == "" {
		return nil
	}
	return func() tea.Msg {
		if err := writeClipboard(text); err != nil {
			return CopyFlashMsg{Text: "Copy failed: " + err.Error()}
		}
		return CopyFlashMsg{Text: "✓ Copied " + what}
	}
}
