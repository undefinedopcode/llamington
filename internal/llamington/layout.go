package llamington

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

// One wrapper for the whole chat.
//
// Wrapping used to happen in four places at once: glamour wrapped markdown
// (once per paragraph, then again for every list or blockquote that contained
// it, which is where the stray one-word lines came from), the bubbles viewport
// re-wrapped every line through lipgloss, the plain roles went through
// reflow's wordwrap, and tool blocks truncated by byte count. Every layer
// measured text differently, so a line one layer thought fitted could be
// broken again by the next.
//
// Now glamour is told not to wrap at all (wrap width 0 gives its styled output
// one logical line per block line, with the structure prefixes — bullets,
// numbers, quote bars, the code indent — intact) and the layout here inserts
// every line break, measuring with the same width table the viewport and the
// surface painter use. Each output row records what it is: how many leading
// cells are structure rather than content, and whether it continues the row
// above. That record is what makes copy accurate — a drag across a wrapped
// paragraph rejoins the soft breaks and drops the decoration — and it is only
// available because the breaks are made here.

// layoutTabWidth matches lipgloss's default tab expansion, so a tab measured
// here occupies the same cells the viewport would give it.
const layoutTabWidth = 4

// mdRow is one visual line of laid-out content.
type mdRow struct {
	styled string // the row as drawn, ANSI included, no trailing padding
	plain  string // styled with escapes removed and tabs expanded
	// indent is the number of leading cells of plain that are structure rather
	// than content: quote bars and the code indent on a first row, the whole
	// continuation prefix on a soft row. Dropped when the row is copied. A
	// list marker on a first row counts as content, since it carries meaning.
	indent int
	soft   bool   // continues the previous row: the break between them is ours
	joiner string // what to put back between the previous row and this one when rejoining (" " for a break at a space, "" for a hard break)
	code   int    // index of the fenced block this row belongs to, or -1
}

// text is the row's copyable content: plain with the structural indent dropped
// and trailing whitespace trimmed.
func (r mdRow) text() string {
	return strings.TrimRight(sliceCells(r.plain, r.indent, -1), " ")
}

// mdLayout is a laid-out markdown message: its rows, the joined text that
// renderChat draws, and the fenced blocks located in row space.
type mdLayout struct {
	rows       []mdRow
	text       string
	codeBlocks []codeBlock
}

// rowPrefixRE picks the structural prefix off a glamour line: leading indent,
// any number of blockquote bars, and at most one list marker (bullet, number,
// task box or heading hashes) followed by its spacing. Everything matched
// before the marker repeats on continuation rows; the marker's cells become
// blank so wrapped text hangs under the item's first word.
var rowPrefixRE = regexp.MustCompile(`^( *)((?:│ )*)(?:(•|◦|▪|‣|-|\*|\+|\d{1,3}[.)]|\[[ xX✓]\]|#{1,6}) +)?`)

// layoutRendered wraps glamour's unwrapped output to width. codeLines gives
// the fenced blocks as line ranges of rendered; rows produced from those
// lines are tagged with the block index so a click or a drag can copy the
// source rather than the styled render.
func layoutRendered(rendered string, width int, codeLines []codeBlock) *mdLayout {
	if width < 1 {
		width = 1
	}
	lines := strings.Split(rendered, "\n")
	lay := &mdLayout{rows: make([]mdRow, 0, len(lines))}

	codeAt := func(line int) int {
		for i, b := range codeLines {
			if line >= b.StartY && line < b.EndY {
				return i
			}
		}
		return -1
	}

	// Row ranges of each fenced block, in the order the blocks appear.
	blockStart := make([]int, len(codeLines))
	blockEnd := make([]int, len(codeLines))
	for i := range blockStart {
		blockStart[i] = -1
	}

	for i, line := range lines {
		code := codeAt(i)

		var hang string
		var indent int
		if code >= 0 {
			// Code keeps its two-cell block indent; a wrapped code line
			// continues two cells further in so the break is visible, and
			// the whole prefix is dropped again on copy.
			indent = leadingSpaces(ansi.Strip(line))
			if indent > 2 {
				indent = 2
			}
			hang = strings.Repeat(" ", indent+2)
		}
		// Tabs expand against the code's own columns, not the block indent,
		// so a tab-indented line looks as it would in an editor.
		styled := expandStyledTabs(line, indent)
		plain := ansi.Strip(styled)
		if code < 0 {
			hang, indent = prefixOf(styled, plain)
		}

		var wrapped []wrappedRow
		if code < 0 && isTableRow(plain) {
			// Tables are laid out by glamour at their natural width and
			// have no sensible wrap; keep the row whole and clip it.
			wrapped = []wrappedRow{{styled: ansi.Truncate(styled, width, "…")}}
		} else {
			wrapped = wrapStyled(styled, width, hang)
		}

		for _, w := range wrapped {
			r := mdRow{
				styled: w.styled,
				plain:  ansi.Strip(w.styled),
				indent: indent,
				soft:   w.soft,
				joiner: w.joiner,
				code:   code,
			}
			if w.soft {
				r.indent = ansi.StringWidth(hang)
			}
			if code >= 0 {
				if blockStart[code] < 0 {
					blockStart[code] = len(lay.rows)
				}
				blockEnd[code] = len(lay.rows) + 1
			}
			lay.rows = append(lay.rows, r)
		}
	}

	for i, b := range codeLines {
		if blockStart[i] < 0 {
			continue
		}
		lay.codeBlocks = append(lay.codeBlocks, codeBlock{StartY: blockStart[i], EndY: blockEnd[i], Code: b.Code})
	}

	var sb strings.Builder
	for i, r := range lay.rows {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(r.styled)
	}
	lay.text = sb.String()
	return lay
}

// prefixOf splits the structural prefix off a prose line. It returns the
// styled continuation prefix (the repeating part, with the list marker's
// cells blanked) and the number of leading cells to drop on copy.
func prefixOf(styled, plain string) (hang string, indent int) {
	m := rowPrefixRE.FindStringSubmatch(plain)
	if m == nil || m[0] == "" {
		return "", 0
	}
	repeat := ansi.StringWidth(m[1] + m[2])
	marker := ansi.StringWidth(m[0]) - repeat
	if repeat > 0 {
		// Take the bars with their colour from the styled line, closing any
		// style they leave open so the blank cells after them stay bare.
		hang = ansi.Truncate(styled, repeat, "") + "\x1b[0m"
	}
	hang += strings.Repeat(" ", marker)
	return hang, repeat
}

// isTableRow reports whether a glamour line is part of a rendered table: a
// cell separator or a rule junction somewhere after the prefix. A blockquote
// bar only counts when it is not at the start.
func isTableRow(plain string) bool {
	body := strings.TrimLeft(plain, " │")
	return strings.ContainsAny(body, "│┼")
}

func leadingSpaces(s string) int {
	return len(s) - len(strings.TrimLeft(s, " "))
}

// wrapText wraps plain (or already styled) multi-line text to width with no
// hanging indent. It is the single wrapper for the non-markdown chat roles.
func wrapText(s string, width int) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		for _, r := range wrapStyled(line, width, "") {
			out = append(out, r.styled)
		}
	}
	return strings.Join(out, "\n")
}

// wrappedRow is one output line of wrapStyled.
type wrappedRow struct {
	styled string
	soft   bool
	joiner string
}

// segment is one unit of a styled line: an escape sequence (width 0) or a
// single grapheme cluster.
type segment struct {
	s     string
	width int
	esc   bool
	space bool
}

// wrapStyled breaks one styled line into rows no wider than limit, preferring
// to break at spaces and breaking inside a word only when the word alone is
// wider than a row. Every continuation row starts with hang, and any SGR
// style open at the break is closed before the newline and reopened after
// the hang, so a wrapped bold span or code span stays styled without
// bleeding onto the indent. Widths are measured per grapheme cluster with
// the same table the viewport uses.
func wrapStyled(s string, limit int, hang string) []wrappedRow {
	hangCells := ansi.StringWidth(hang)
	if limit <= hangCells {
		limit = hangCells + 1
	}
	segs := segmentize(s)

	var out []wrappedRow
	var cur []segment
	width := 0
	pen := ""    // SGR state at the end of cur
	brk := -1    // index in cur of the last space we could break at
	brkPen := "" // SGR state just before that space
	soft := false
	joiner := ""

	emit := func(row []segment) {
		var b strings.Builder
		for _, sg := range row {
			b.WriteString(sg.s)
		}
		out = append(out, wrappedRow{styled: b.String(), soft: soft, joiner: joiner})
	}

	// startRow begins a continuation row holding carry (already-consumed
	// segments that did not fit) in the SGR state carryPen.
	startRow := func(carry []segment, carryPen string) {
		next := make([]segment, 0, len(carry)+3)
		if hang != "" {
			next = append(next, segment{s: hang, width: hangCells, esc: true})
		}
		if carryPen != "" {
			next = append(next, segment{s: carryPen, esc: true})
		}
		width = hangCells
		// Drop spaces left at the start of the carried text: they were the
		// break's own whitespace, not content.
		for len(carry) > 0 && carry[0].space {
			carry = carry[1:]
		}
		for _, sg := range carry {
			next = append(next, sg)
			width += sg.width
		}
		cur = next
		brk = -1
		soft = true
	}

	for _, sg := range segs {
		if sg.esc {
			cur = append(cur, sg)
			pen = advancePen(pen, sg.s)
			continue
		}
		if width+sg.width > limit && width > hangCells {
			// Close the open style before the newline so the terminal does
			// not carry it across the break, then reopen it after the hang.
			closer := segment{s: "", esc: true}
			if pen != "" {
				closer.s = "\x1b[0m"
			}
			switch {
			case sg.space:
				// Breaking exactly at this space: it is consumed by the break.
				emit(append(cur, closer))
				joiner = " "
				startRow(nil, pen)
				continue
			case brk >= 0:
				carry := append([]segment(nil), cur[brk+1:]...)
				row := append(append([]segment(nil), cur[:brk]...), closer)
				emit(row)
				joiner = " "
				startRow(carry, brkPen)
			default:
				emit(append(cur, closer))
				joiner = ""
				startRow(nil, pen)
			}
		}
		// A space is a break candidate only once the row holds content past
		// its prefix; breaking before any content would leave a bare prefix.
		if sg.space && width > hangCells {
			brk = len(cur)
			brkPen = pen
		}
		cur = append(cur, sg)
		width += sg.width
	}
	emit(cur)
	return out
}

// advancePen folds an escape sequence into the running SGR state: a full
// reset clears it, any other SGR appends, and non-SGR sequences (cursor
// movement, hyperlinks) are ignored.
func advancePen(pen, esc string) string {
	if n, isReset := ansiSequenceAt(esc, 0); n > 0 && n == len(esc) && strings.HasSuffix(esc, "m") {
		if isReset {
			return ""
		}
		return pen + esc
	}
	return pen
}

// segmentize splits a styled line into escape sequences and grapheme
// clusters, expanding tabs to spaces as it goes so their width is fixed.
func segmentize(s string) []segment {
	return segmentizeFrom(s, 0)
}

// segmentizeFrom is segmentize with tab stops measured from origin cells in.
func segmentizeFrom(s string, origin int) []segment {
	var segs []segment
	col := -origin
	for i := 0; i < len(s); {
		if s[i] == '\x1b' {
			n := escapeLen(s, i)
			segs = append(segs, segment{s: s[i : i+n], esc: true})
			i += n
			continue
		}
		end := strings.IndexByte(s[i:], '\x1b')
		if end < 0 {
			end = len(s)
		} else {
			end += i
		}
		run := s[i:end]
		state := -1
		for len(run) > 0 {
			var cluster string
			var w int
			cluster, run, w, state = uniseg.FirstGraphemeClusterInString(run, state)
			if cluster == "\t" {
				n := layoutTabWidth - ((col%layoutTabWidth)+layoutTabWidth)%layoutTabWidth
				for k := 0; k < n; k++ {
					segs = append(segs, segment{s: " ", width: 1, space: true})
				}
				col += n
				continue
			}
			segs = append(segs, segment{s: cluster, width: w, space: cluster == " "})
			col += w
		}
		i = end
	}
	return segs
}

// expandStyledTabs replaces tabs in a styled line with spaces to the next tab
// stop, counting only visible cells. Tab stops are measured from origin, so
// a code block's frame indent does not shift them.
func expandStyledTabs(s string, origin int) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	for _, sg := range segmentizeFrom(s, origin) {
		b.WriteString(sg.s)
	}
	return b.String()
}

// escapeLen returns the byte length of the escape sequence starting at i,
// which must be an ESC. CSI sequences run to their final byte, OSC sequences
// to BEL or ST, anything else is ESC plus one byte.
func escapeLen(s string, i int) int {
	if i+1 >= len(s) {
		return 1
	}
	switch s[i+1] {
	case '[':
		j := i + 2
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
			j++
		}
		if j < len(s) {
			j++ // final byte
		}
		return j - i
	case ']':
		j := i + 2
		for j < len(s) {
			if s[j] == '\a' {
				return j + 1 - i
			}
			if s[j] == '\x1b' && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2 - i
			}
			j++
		}
		return len(s) - i
	default:
		return 2
	}
}

// sliceCells returns the part of plain text s covering cells [from, to). A
// negative to means to the end. A wide cluster is included when its first
// cell is inside the range.
func sliceCells(s string, from, to int) string {
	if from < 0 {
		from = 0
	}
	var b strings.Builder
	col := 0
	state := -1
	for len(s) > 0 {
		var cluster string
		var w int
		cluster, s, w, state = uniseg.FirstGraphemeClusterInString(s, state)
		if to >= 0 && col >= to {
			break
		}
		if col >= from {
			b.WriteString(cluster)
		}
		col += w
	}
	return b.String()
}
