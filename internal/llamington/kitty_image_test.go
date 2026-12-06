package llamington

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi/kitty"

	"github.com/undefinedopcode/ollama-acp/internal/rexterm"
)

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestKittyCells(t *testing.T) {
	cases := []struct {
		pxW, pxH, maxW, maxRows int
		cols, rows              int
	}{
		{1600, 800, 60, 18, 60, 15}, // wide screenshot: width-bound
		{800, 1600, 60, 18, 18, 18}, // tall: row-bound, aspect kept
		{40, 20, 60, 18, 4, 1},      // small icon: not blown up
	}
	for _, c := range cases {
		cols, rows := kittyCells(c.pxW, c.pxH, c.maxW, c.maxRows)
		if cols != c.cols || rows != c.rows {
			t.Errorf("kittyCells(%d,%d,%d,%d) = %d×%d, want %d×%d", c.pxW, c.pxH, c.maxW, c.maxRows, cols, rows, c.cols, c.rows)
		}
	}
}

func TestKittyPlaceholders(t *testing.T) {
	text := kittyPlaceholders(0x123456, 5, 3)
	lines := strings.Split(text, "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 rows, got %d", len(lines))
	}
	for r, line := range lines {
		if w := lipgloss.Width(line); w != 5 {
			t.Fatalf("row %d is %d cells wide, want 5", r, w)
		}
		if !strings.HasPrefix(line, "\x1b[38;2;18;52;86m") {
			t.Fatalf("row %d doesn't set the id color: %q", r, line)
		}
		if !strings.Contains(line, string([]rune{kitty.Placeholder, kitty.Diacritic(r), kitty.Diacritic(4)})) {
			t.Fatalf("row %d lacks its last cell", r)
		}
	}
}

// withTerminalOutput points terminal writes at a temp file for the test and
// returns a function that reads what was written.
func withTerminalOutput(t *testing.T) func() string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	SetTerminalOutput(rexterm.NewOutput(f))
	t.Cleanup(func() { SetTerminalOutput(nil) })
	return func() string {
		data, _ := os.ReadFile(f.Name())
		return string(data)
	}
}

func TestRenderKittyPreviewTransmits(t *testing.T) {
	written := withTerminalOutput(t)
	text := renderKittyPreview(testPNG(t, 400, 200), 40, 18)
	if text == "" {
		t.Fatal("no preview")
	}
	out := written()
	if !strings.HasPrefix(out, "\x1b_G") || !strings.Contains(out, "a=T") || !strings.Contains(out, "U=1") || !strings.Contains(out, "q=2") {
		t.Fatalf("transmission = %.120q", out)
	}
	if n := strings.Count(text, "\n") + 1; n != 10 {
		t.Fatalf("want 10 rows for a 2:1 image 40 columns wide, got %d", n)
	}
	DeleteKittyImages()
	if !strings.Contains(written(), "a=d") {
		t.Fatal("DeleteKittyImages sent no delete")
	}
}

func TestKittyImagesWanted(t *testing.T) {
	t.Setenv(ImagesEnv, "")
	t.Setenv("TERM_PROGRAM", "rex")
	t.Setenv("REX_BLOCK", "")
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("WEZTERM_EXECUTABLE", "")
	t.Setenv("KONSOLE_VERSION", "")
	if kittyImagesWanted() {
		t.Fatal("no terminal output: must fall back to blocks")
	}
	withTerminalOutput(t)
	if !kittyImagesWanted() {
		t.Fatal("in Rex: want kitty")
	}
	t.Setenv(ImagesEnv, "blocks")
	if kittyImagesWanted() {
		t.Fatal("override: want blocks")
	}
	t.Setenv(ImagesEnv, "")
	t.Setenv("TERM_PROGRAM", "xterm")
	if kittyImagesWanted() {
		t.Fatal("plain xterm: want blocks")
	}
}

// TestKittyPreviewThroughRenderChat checks a placeholder preview survives
// the chat layout: every row present and as wide as it was drawn.
func TestKittyPreviewThroughRenderChat(t *testing.T) {
	withTerminalOutput(t)
	t.Setenv(ImagesEnv, "kitty")
	m := newStreamingTestModel()
	m.config = &Config{TUI: &TUIConfig{InlineImages: true, MaxImageRows: 8}}
	img := PendingImage{Data: base64.StdEncoding.EncodeToString(testPNG(t, 400, 200)), MediaType: "image/png", Filename: "x.png", Size: 1}
	msg := m.imageMessage(img, "Image")
	if msg.Role != "image" || !strings.ContainsRune(msg.Preview, kitty.Placeholder) {
		t.Fatalf("not a kitty preview: role=%s", msg.Role)
	}
	m.messages = append(m.messages, msg)
	chat := m.renderChat()
	var rows []string
	for _, line := range strings.Split(chat, "\n") {
		if strings.ContainsRune(line, kitty.Placeholder) {
			rows = append(rows, line)
		}
	}
	if len(rows) != 8 {
		t.Fatalf("want 8 placeholder rows in the chat, got %d", len(rows))
	}
	want := strings.Count(strings.Split(msg.Preview, "\n")[0], string(kitty.Placeholder))
	for i, r := range rows {
		if got := strings.Count(r, string(kitty.Placeholder)); got != want {
			t.Fatalf("row %d has %d cells, want %d", i, got, want)
		}
	}
}
