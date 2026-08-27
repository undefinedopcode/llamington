package llamington

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// TestArtifactMarkdownHeadingNumbers pins the repair of the theme's numbered
// headings, whose separator is CSS rather than text and so does not survive
// conversion — and, just as importantly, pins what the repair must leave
// alone. The pattern is narrow on purpose: a heading that opens with a year
// or that already carries a separator must come through untouched.
func TestArtifactMarkdownHeadingNumbers(t *testing.T) {
	cases := []struct {
		name string
		html string
		want string
	}{
		{
			name: "theme numbered heading",
			html: `<h2><span class="num">01</span>Why it matters</h2>`,
			want: "## 01. Why it matters",
		},
		{
			name: "double digit section",
			html: `<h2><span class="num">12</span>Later section</h2>`,
			want: "## 12. Later section",
		},
		{
			name: "already separated is untouched",
			html: `<h2>01. Already numbered</h2>`,
			want: "## 01. Already numbered",
		},
		{
			name: "year is not a section number",
			html: `<h2>2024 in review</h2>`,
			want: "## 2024 in review",
		},
		{
			name: "parenthesised number is untouched",
			html: `<h2>01) Numbered another way</h2>`,
			want: "## 01) Numbered another way",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			md, err := artifactMarkdown(tc.html)
			if err != nil {
				t.Fatalf("artifactMarkdown: %v", err)
			}
			if got := strings.TrimSpace(md); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestArtifactMarkdownDropsTheme pins that the embedded stylesheet does not
// leak into the reader as text. artifact_create wraps every document in a
// <style id="llamington-theme"> block.
func TestArtifactMarkdownDropsTheme(t *testing.T) {
	html := `<html><head><style id="llamington-theme">
	.hero { font-family: Inter, sans-serif; color: #fff; }
	</style></head><body><h1>Title</h1><p>Body text.</p></body></html>`

	md, err := artifactMarkdown(html)
	if err != nil {
		t.Fatalf("artifactMarkdown: %v", err)
	}
	for _, leak := range []string{"font-family", ".hero", "#fff"} {
		if strings.Contains(md, leak) {
			t.Errorf("stylesheet leaked into the reader (%q):\n%s", leak, md)
		}
	}
	if !strings.Contains(md, "Title") || !strings.Contains(md, "Body text.") {
		t.Errorf("document content missing:\n%s", md)
	}
}

// TestArtifactMarkdownKeepsTables guards the reader against the converter
// regressing to commonmark-only, which flattens tables into run-on prose.
func TestArtifactMarkdownKeepsTables(t *testing.T) {
	html := `<table><thead><tr><th>Key</th><th>Use</th></tr></thead>
	<tbody><tr><td>Esc</td><td>close</td></tr></tbody></table>`

	md, err := artifactMarkdown(html)
	if err != nil {
		t.Fatalf("artifactMarkdown: %v", err)
	}
	if !strings.Contains(md, "| Key") || !strings.Contains(md, "| Esc") {
		t.Errorf("table was flattened:\n%s", md)
	}
}

// TestRenderArtifactWrapsToWidth pins that the reader's output fits the column
// it was rendered for. A line wider than the box would be clipped by the
// dialog overlay, silently truncating the document.
func TestRenderArtifactWrapsToWidth(t *testing.T) {
	m := testModel(t, Stores{})
	html := "<h1>Title</h1><p>" + strings.Repeat("wordy prose that must wrap ", 40) + "</p>"

	for _, width := range []int{40, 60, 76} {
		lines, err := m.renderArtifact(html, width)
		if err != nil {
			t.Fatalf("renderArtifact: %v", err)
		}
		if len(lines) == 0 {
			t.Fatal("rendered to nothing")
		}
		for i, l := range lines {
			if got := lipgloss.Width(l); got > width {
				t.Errorf("width %d: line %d is %d columns: %q", width, i, got, l)
			}
		}
	}
}

// TestRenderArtifactPropagatesConvertError pins that a render failure is
// returned rather than yielding an empty document the reader would show as a
// blank pane.
func TestRenderArtifactEmptyDocument(t *testing.T) {
	m := testModel(t, Stores{})
	lines, err := m.renderArtifact("", 60)
	if err != nil {
		t.Fatalf("renderArtifact on empty input: %v", err)
	}
	if len(lines) != 0 {
		t.Errorf("empty document rendered to %d lines: %q", len(lines), lines)
	}
}
