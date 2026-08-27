package llamington

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/charmbracelet/glamour"

	"github.com/undefinedopcode/ollama-acp/pkg/web"
)

// Rendering a stored artifact for the terminal.
//
// An artifact on disk is a self-contained themed HTML document. The reader
// turns it into something a terminal can show by reusing the two converters
// already in the binary: pkg/web's HTML→Markdown (what web_fetch uses) and
// glamour (what every assistant message uses). The only artifact-specific
// step is repairing what the theme's markup loses when its CSS goes away.

// artifactHeadingNum matches a numbered section heading whose separator was
// carried by CSS rather than by text. The artifact theme writes headings as
//
//	<h2><span class="num">01</span>Why it matters</h2>
//
// with the gap after the number supplied by the stylesheet. Conversion drops
// the stylesheet, so the heading arrives as "## 01Why it matters".
//
// The trailing class is deliberately narrow to avoid mangling headings that
// legitimately start with digits: a following digit rules out years and
// versions ("## 2024 in review"), and the punctuation exclusions rule out
// headings that already carry a separator ("## 01. Already numbered").
var artifactHeadingNum = regexp.MustCompile(`(?m)^(#{1,6} )(\d{2})([^\s\d.):\-])`)

// artifactMarkdown converts a stored artifact's HTML document to Markdown.
//
// Everything structural survives: the theme's embedded <style> block is
// dropped by the converter's base plugin, headings/lists/fenced code/tables
// come through as Markdown, and the visual-only wrappers (cards, grids,
// callouts) flatten to their text. What is lost is presentational — colour,
// columns, inline SVG — which is what the reader's "open in browser" action
// is for.
func artifactMarkdown(html string) (string, error) {
	md, err := web.ConvertHTMLToMarkdown(html)
	if err != nil {
		return "", fmt.Errorf("convert artifact HTML: %w", err)
	}
	return artifactHeadingNum.ReplaceAllString(md, "$1$2. $3"), nil
}

// renderArtifact converts an artifact's HTML and renders it with glamour at
// the given wrap width, returning the result as individual lines ready for
// the reader's scroll window.
//
// The line slice is the unit the reader works in: pre-splitting here means
// scrolling is a slice index rather than a re-render, which matters because
// glamour costs ~25ms on a typical artifact — fine once, far too slow per
// keypress.
func (m Model) renderArtifact(html string, width int) ([]string, error) {
	md, err := artifactMarkdown(html)
	if err != nil {
		return nil, err
	}

	renderer, err := glamour.NewTermRenderer(
		glamour.WithStyles(m.markdownStyleConfig()),
		glamour.WithWordWrap(width),
	)
	if err != nil {
		return nil, fmt.Errorf("build renderer: %w", err)
	}
	out, err := renderer.Render(md)
	if err != nil {
		return nil, fmt.Errorf("render markdown: %w", err)
	}

	lines := strings.Split(strings.Trim(out, "\n"), "\n")
	// glamour pads short documents with trailing blanks; drop them so End
	// lands on real content rather than on empty rows.
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines, nil
}
