package llamington

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Locating fenced code blocks inside a rendered assistant message.
//
// Clicking a message copies it to the clipboard, which for an assistant reply
// meant getting the prose along with the code. In a coding TUI the fenced
// block is almost always the thing you actually wanted, so a click that lands
// inside one should copy just that.
//
// Finding the block is the awkward part: what is on screen is glamour's
// output, and there is no offset map back to the source markdown. Rather than
// render the message in pieces — which would change list numbering and spacing
// across segment boundaries — the fences are read out of the source and then
// located in the rendered lines by matching their first line of code.
//
// This is deliberately conservative. Where the match fails, or where glamour
// soft-wrapped a long code line so the row count no longer matches the source,
// the range comes out short or missing and the click falls back to copying the
// whole message. Losing the refinement is fine; copying the wrong text is not.

// codeBlock is a fenced block located within a message's rendered output. The
// line range is relative to the message's own first rendered line.
type codeBlock struct {
	StartY int    // first rendered line of the block, inclusive
	EndY   int    // one past the last rendered line
	Code   string // the block's source text, without the fences
}

// extractFences returns the code bodies of the ``` fenced blocks in markdown
// source, in document order. Indented (four-space) code blocks are ignored:
// they have no delimiter to anchor on and are rare in model output.
func extractFences(src string) []string {
	var out []string
	lines := strings.Split(src, "\n")

	inFence := false
	var body []string
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			if inFence {
				out = append(out, strings.Join(body, "\n"))
				body = nil
				inFence = false
			} else {
				inFence = true
			}
			continue
		}
		if inFence {
			body = append(body, line)
		}
	}
	// An unterminated fence is still worth offering — a streaming reply is
	// mid-block more often than not. Trailing blank lines are dropped: with
	// no closing fence the source's final newline would otherwise ride along
	// into the clipboard.
	if inFence {
		if partial := strings.TrimRight(strings.Join(body, "\n"), "\n"); partial != "" {
			out = append(out, partial)
		}
	}
	return out
}

// findCodeBlocks locates each of the source's fenced blocks in the rendered
// output, returning the ones it could place. rendered is the message's
// markdown as drawn, so the returned ranges are line offsets within it.
func findCodeBlocks(src, rendered string) []codeBlock {
	fences := extractFences(src)
	if len(fences) == 0 {
		return nil
	}

	// Strip styling once: glamour and chroma wrap code rows in escapes, and
	// pad them out to the block width.
	renderedLines := strings.Split(rendered, "\n")
	plain := make([]string, len(renderedLines))
	for i, l := range renderedLines {
		plain[i] = strings.TrimSpace(ansi.Strip(l))
	}

	var blocks []codeBlock
	cursor := 0
	for _, code := range fences {
		codeLines := strings.Split(code, "\n")
		anchor := firstNonBlank(codeLines)
		if anchor == "" {
			continue
		}

		start := indexFrom(plain, anchor, cursor)
		if start < 0 {
			// Not locatable — most likely soft-wrapped. Skip it rather than
			// guess at a range.
			continue
		}

		// The block occupies as many rendered rows as it has source lines,
		// clamped to what was actually rendered.
		end := start + len(codeLines)
		if end > len(plain) {
			end = len(plain)
		}
		blocks = append(blocks, codeBlock{StartY: start, EndY: end, Code: code})
		cursor = end
	}
	return blocks
}

// firstNonBlank returns the first line with content, trimmed, or "".
func firstNonBlank(lines []string) string {
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			return t
		}
	}
	return ""
}

// indexFrom returns the index of the first line at or after from that equals
// want, or -1.
func indexFrom(lines []string, want string, from int) int {
	if from < 0 {
		from = 0
	}
	for i := from; i < len(lines); i++ {
		if lines[i] == want {
			return i
		}
	}
	return -1
}

// codeBlockAt returns the source of the fenced block covering the given line
// offset within the message, or "" when the offset is not inside one.
func (msg *ChatMessage) codeBlockAt(offset int) string {
	for _, b := range msg.codeBlocks {
		if offset >= b.StartY && offset < b.EndY {
			return b.Code
		}
	}
	return ""
}
