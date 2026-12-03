package llamington

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestSplitPastedWords(t *testing.T) {
	cases := []struct {
		in   string
		want []string
		ok   bool
	}{
		{"/a/b.png", []string{"/a/b.png"}, true},
		{"  /a/b.png \n", []string{"/a/b.png"}, true},
		{`/a/my\ shot.png /c/d.jpg`, []string{"/a/my shot.png", "/c/d.jpg"}, true},
		{`'/a/it'\''s.png'`, []string{"/a/it's.png"}, true},
		{`"/a/x \"y\".png"`, []string{`/a/x "y".png`}, true},
		{`'/a/b.png`, nil, false},
	}
	for _, c := range cases {
		got, ok := splitPastedWords(c.in)
		if ok != c.ok || strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("splitPastedWords(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestPastedImagePaths(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "Screen Shot.png")
	if err := os.WriteFile(png, testPNG(t, 8, 8), 0o600); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "notes.png") // image name, not image bytes
	if err := os.WriteFile(txt, []byte("not really a png at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	quoted := "'" + png + "'"

	if got := pastedImagePaths(quoted, ""); len(got) != 1 || got[0] != png {
		t.Fatalf("quoted path: got %q", got)
	}
	if got := pastedImagePaths("file://"+strings.ReplaceAll(png, " ", "%20"), ""); len(got) != 1 {
		t.Fatalf("file URL: got %q", got)
	}
	if got := pastedImagePaths(`Screen\ Shot.png`, dir); len(got) != 1 {
		t.Fatalf("relative path: got %q", got)
	}
	for _, text := range []string{
		"look at " + quoted, // prose around a path
		txt,                 // not an image inside
		filepath.Join(dir, "missing.png"),
		quoted + " " + txt, // one of two isn't an image
		"hello world",
	} {
		if got := pastedImagePaths(text, dir); got != nil {
			t.Errorf("%q: got %q, want a text paste", text, got)
		}
	}
}

// TestPasteAttachesImage drives a bracketed paste of an image path through
// Update: the image is queued and the path doesn't land in the input box.
func TestPasteAttachesImage(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(png, testPNG(t, 8, 8), 0o600); err != nil {
		t.Fatal(err)
	}
	m := newStreamingTestModel()
	m.textarea.Focus()
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(png + " "), Paste: true})
	m = next.(Model)
	if len(m.pendingImages) != 1 || m.pendingImages[0].Filename != "shot.png" {
		t.Fatalf("pending images = %+v", m.pendingImages)
	}
	if v := m.textarea.Value(); v != "" {
		t.Fatalf("the path was pasted as text too: %q", v)
	}

	// Ordinary text still pastes as text.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("just words"), Paste: true})
	m = next.(Model)
	if !strings.Contains(m.textarea.Value(), "just words") {
		t.Fatalf("text paste lost: %q", m.textarea.Value())
	}
}
