package llamington

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// plainRows strips a laid-out message to its visible rows.
func plainRows(lay *mdLayout) []string {
	out := make([]string, len(lay.rows))
	for i, r := range lay.rows {
		out[i] = strings.TrimRight(r.plain, " ")
	}
	return out
}

// assertGreedy checks the one invariant that rules out orphan lines: no soft
// continuation starts with a word that would have fitted on the row above.
// It also checks that no row is wider than the limit.
func assertGreedy(t *testing.T, lay *mdLayout, limit int) {
	t.Helper()
	for i, r := range lay.rows {
		if w := ansi.StringWidth(r.styled); w > limit {
			t.Errorf("row %d is %d cells wide, limit %d: %q", i, w, limit, r.plain)
		}
		if !r.soft || i == 0 || r.joiner != " " {
			continue
		}
		prev := strings.TrimRight(lay.rows[i-1].plain, " ")
		body := strings.TrimLeft(sliceCells(r.plain, r.indent, -1), " ")
		first := body
		if sp := strings.IndexByte(body, ' '); sp >= 0 {
			first = body[:sp]
		}
		if ansi.StringWidth(prev)+1+ansi.StringWidth(first) <= limit {
			t.Errorf("row %d left %q on the next line although it fitted after %q", i-1, first, prev)
		}
	}
}

func layoutModel(width int) Model {
	m := Model{width: width, height: 40, styles: GetTheme("dark"), themeName: "dark"}
	m.updateMarkdownRenderer()
	return m
}

const longSentence = "this sentence is long enough that it will certainly need to wrap around the end of the terminal line and keep going for a while longer"

// TestLayoutNoOrphansInNestedBlocks is the regression test for the stray
// one-word lines: glamour used to wrap a paragraph and then wrap the result
// again for each enclosing blockquote or list, so lines that were already at
// the limit spilled their last word onto a line of their own.
func TestLayoutNoOrphansInNestedBlocks(t *testing.T) {
	m := layoutModel(80)
	shapes := map[string]string{
		"quote note":      "> **Note:** " + longSentence + " and " + longSentence,
		"quote list":      "> - Quoted bullet " + longSentence + "\n> - Another " + longSentence,
		"loose numbered":  "1. **First** " + longSentence + "\n\n2. **Second** " + longSentence,
		"nested loose":    "- Outer " + longSentence + "\n\n  - Inner " + longSentence + "\n\n    - Deeper " + longSentence,
		"nested quote":    "> outer " + longSentence + "\n> > inner " + longSentence,
		"plain paragraph": longSentence + " " + longSentence,
		"code spans":      "- Use `go test ./...` then `go build -o ollama-acp ./cmd/ollama-acp` and finally `go vet ./...` " + longSentence,
	}
	for name, md := range shapes {
		lay := m.layoutMarkdown(md)
		assertGreedy(t, lay, m.mdWidth)
		if t.Failed() {
			t.Logf("%s:\n%s", name, strings.Join(plainRows(lay), "\n"))
		}
	}
}

// TestLayoutHangingIndent checks continuation rows sit under the item text
// for lists and keep the bar for blockquotes.
func TestLayoutHangingIndent(t *testing.T) {
	m := layoutModel(60)

	rows := plainRows(m.layoutMarkdown("- bullet " + longSentence))
	if len(rows) < 2 {
		t.Fatalf("bullet did not wrap: %q", rows)
	}
	if !strings.HasPrefix(rows[0], "• bullet") {
		t.Errorf("first row = %q, want a bullet", rows[0])
	}
	if !strings.HasPrefix(rows[1], "  ") || strings.HasPrefix(rows[1], "   ") {
		t.Errorf("continuation = %q, want exactly two cells of hang under the bullet text", rows[1])
	}

	rows = plainRows(m.layoutMarkdown("> " + longSentence))
	if len(rows) < 2 {
		t.Fatalf("quote did not wrap: %q", rows)
	}
	for i, r := range rows {
		if r != "" && !strings.HasPrefix(r, "│ ") {
			t.Errorf("quote row %d = %q, want the bar repeated", i, r)
		}
	}

	rows = plainRows(m.layoutMarkdown("1. numbered " + longSentence))
	if len(rows) < 2 || !strings.HasPrefix(rows[1], "   ") {
		t.Errorf("numbered continuation = %q, want a three-cell hang", rows)
	}
}

// TestLayoutCodeBlocks checks fenced code is located exactly in row space,
// tabs are expanded to the same width the viewport would give them, and a
// wrapped code line rejoins to its source.
func TestLayoutCodeBlocks(t *testing.T) {
	m := layoutModel(50)
	src := "Intro.\n\n```go\nfunc main() {\n\tif err := doSomething(); err != nil {\n\t\treturn fmt.Errorf(\"a long message here: %w\", err)\n\t}\n}\n```\n\nAfter."
	lay := m.layoutMarkdown(src)
	assertGreedy(t, lay, m.mdWidth)

	if len(lay.codeBlocks) != 1 {
		t.Fatalf("codeBlocks = %+v, want one block", lay.codeBlocks)
	}
	b := lay.codeBlocks[0]
	for y := b.StartY; y < b.EndY; y++ {
		if lay.rows[y].code != 0 {
			t.Errorf("row %d inside the block is not tagged as code", y)
		}
	}
	for y, r := range lay.rows {
		if (y < b.StartY || y >= b.EndY) && r.code != -1 {
			t.Errorf("row %d outside the block is tagged as code", y)
		}
		if strings.Contains(r.plain, "\t") {
			t.Errorf("row %d still contains a tab: %q", y, r.plain)
		}
	}

	// The long line wrapped; rejoining the rows through their joiners must
	// give back the source line, tabs expanded.
	var joined strings.Builder
	for y := b.StartY; y < b.EndY; y++ {
		r := lay.rows[y]
		if r.soft {
			joined.WriteString(r.joiner)
		} else if y > b.StartY {
			joined.WriteString("\n")
		}
		joined.WriteString(r.text())
	}
	want := "func main() {\n    if err := doSomething(); err != nil {\n        return fmt.Errorf(\"a long message here: %w\", err)\n    }\n}"
	if got := joined.String(); got != want {
		t.Errorf("rejoined code =\n%s\nwant\n%s", got, want)
	}
}

// TestLayoutTablesClipNotWrap checks a table wider than the budget is clipped
// on the right rather than broken into pieces.
func TestLayoutTablesClipNotWrap(t *testing.T) {
	m := layoutModel(40)
	lay := m.layoutMarkdown("| column one | column two | column three |\n|---|---|---|\n| a fairly long value | another long value | and one more |")
	for i, r := range lay.rows {
		if r.soft {
			t.Errorf("table row %d was wrapped: %q", i, r.plain)
		}
		if w := ansi.StringWidth(r.styled); w > m.mdWidth {
			t.Errorf("table row %d is %d wide, budget %d", i, w, m.mdWidth)
		}
	}
}

// TestLayoutRowText checks what a row gives up on copy: quote bars and the
// code indent go, list markers stay, continuation indents go.
func TestLayoutRowText(t *testing.T) {
	m := layoutModel(60)
	lay := m.layoutMarkdown("> quoted " + longSentence + "\n\n- item " + longSentence)
	var quoteFirst, quoteSoft, itemFirst, itemSoft string
	for _, r := range lay.rows {
		switch {
		case strings.HasPrefix(r.plain, "│ quoted"):
			quoteFirst = r.text()
		case strings.HasPrefix(r.plain, "│") && r.soft && quoteSoft == "":
			quoteSoft = r.text()
		case strings.HasPrefix(r.plain, "• item"):
			itemFirst = r.text()
		case r.soft && !strings.HasPrefix(r.plain, "│") && itemSoft == "":
			itemSoft = r.text()
		}
	}
	if !strings.HasPrefix(quoteFirst, "quoted ") {
		t.Errorf("quote first row text = %q, want the bar dropped", quoteFirst)
	}
	if quoteSoft == "" || strings.HasPrefix(quoteSoft, "│") || strings.HasPrefix(quoteSoft, " ") {
		t.Errorf("quote continuation text = %q, want bar and indent dropped", quoteSoft)
	}
	if !strings.HasPrefix(itemFirst, "• item") {
		t.Errorf("item first row text = %q, want the marker kept", itemFirst)
	}
	if itemSoft == "" || strings.HasPrefix(itemSoft, " ") {
		t.Errorf("item continuation text = %q, want the hang dropped", itemSoft)
	}
}

// TestWrapStyledReopensStyle checks a style spanning a break is closed before
// the newline and reopened after the hang, so the indent stays bare.
func TestWrapStyledReopensStyle(t *testing.T) {
	const bold = "\x1b[1m"
	rows := wrapStyled(bold+"one two three four"+"\x1b[0m", 12, "  ")
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %+v", len(rows), rows)
	}
	if !strings.HasSuffix(rows[0].styled, "\x1b[0m") {
		t.Errorf("first row does not close the style: %q", rows[0].styled)
	}
	if !strings.HasPrefix(rows[1].styled, "  "+bold) {
		t.Errorf("continuation does not reopen the style after the hang: %q", rows[1].styled)
	}
	if !rows[1].soft || rows[1].joiner != " " {
		t.Errorf("continuation soft=%v joiner=%q, want soft with a space joiner", rows[1].soft, rows[1].joiner)
	}
}

// TestWrapStyledHardBreaksLongWords checks a word wider than the row is split
// rather than allowed to overflow, and rejoins with no space.
func TestWrapStyledHardBreaksLongWords(t *testing.T) {
	rows := wrapStyled("see /a/very/long/path/with/no/spaces/in/it ok", 20, "")
	for i, r := range rows {
		if w := ansi.StringWidth(r.styled); w > 20 {
			t.Errorf("row %d is %d wide: %q", i, w, r.styled)
		}
	}
	var joined strings.Builder
	for _, r := range rows {
		if r.soft {
			joined.WriteString(r.joiner)
		}
		joined.WriteString(strings.TrimRight(r.styled, " "))
	}
	if got := joined.String(); got != "see /a/very/long/path/with/no/spaces/in/it ok" {
		t.Errorf("rejoined = %q", got)
	}
}

// TestWrapStyledWideCharacters checks CJK text, which has no spaces to break
// at, is still kept within the limit by cell width.
func TestWrapStyledWideCharacters(t *testing.T) {
	rows := wrapStyled("日本語のテキストを含む段落です。これは幅の計算のテストです。", 20, "")
	if len(rows) < 2 {
		t.Fatalf("wide text did not wrap: %+v", rows)
	}
	for i, r := range rows {
		if w := ansi.StringWidth(r.styled); w > 20 {
			t.Errorf("row %d is %d wide: %q", i, w, r.styled)
		}
	}
}

func TestSliceCells(t *testing.T) {
	cases := []struct {
		s        string
		from, to int
		want     string
	}{
		{"hello world", 0, 5, "hello"},
		{"hello world", 6, -1, "world"},
		{"日本語abc", 0, 4, "日本"},
		{"日本語abc", 6, -1, "abc"},
		{"short", 10, 20, ""},
	}
	for _, c := range cases {
		if got := sliceCells(c.s, c.from, c.to); got != c.want {
			t.Errorf("sliceCells(%q, %d, %d) = %q, want %q", c.s, c.from, c.to, got, c.want)
		}
	}
}
