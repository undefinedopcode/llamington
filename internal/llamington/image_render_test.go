package llamington

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

// encodePNG encodes a small RGBA image to PNG bytes for use in renderer tests.
func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	return buf.Bytes()
}

// newCheckerImage builds a 4x4 RGBA image with a checkerboard of red (top half)
// and blue (bottom half) pixels, so the half-block render has distinct
// top/bottom colors per cell.
func newCheckerImage() image.Image {
	const w, h = 4, 4
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		c := color.RGBA{R: 255, A: 255} // red
		if y >= h/2 {
			c = color.RGBA{B: 255, A: 255} // blue
		}
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

// TestRenderImagePreviewColored verifies the renderer produces a non-empty
// preview. On a color-capable profile it should contain the half-block glyph
// ▀ and ANSI color escapes; on a mono terminal (the test runner's default) it
// falls back to a grayscale ASCII ramp, so we assert the disjunction: either
// colored+half-block OR plain ASCII.
func TestRenderImagePreviewColored(t *testing.T) {
	pngBytes := encodePNG(t, newCheckerImage())
	got := renderImagePreview(pngBytes, 40, 10)
	if got == "" {
		t.Fatal("renderImagePreview returned empty for a valid PNG")
	}
	colored := strings.Contains(got, "\x1b[")
	hasHalfBlock := strings.Contains(got, "▀")
	if colored && !hasHalfBlock {
		t.Errorf("colored preview missing half-block glyph ▀:\n%s", got)
	}
	// The preview must always contain *some* visible content (glyph or ramp).
	if stripANSI(got) == "" {
		t.Errorf("preview has no visible content:\n%s", got)
	}
}

// TestRenderImagePreviewRespectsMaxDimensions checks the preview width never
// exceeds the requested maxW and the row count never exceeds maxH.
func TestRenderImagePreviewRespectsMaxDimensions(t *testing.T) {
	pngBytes := encodePNG(t, newCheckerImage())
	got := renderImagePreview(pngBytes, 8, 4)
	if got == "" {
		t.Fatal("renderImagePreview returned empty")
	}
	for _, line := range strings.Split(got, "\n") {
		if w := visibleWidth(line); w > 8 {
			t.Errorf("preview line wider than maxW: width=%d\n%q", w, line)
		}
	}
	if rows := strings.Count(got, "\n") + 1; rows > 4 {
		t.Errorf("preview has %d rows, want <= maxH=4", rows)
	}
}

// TestRenderImagePreviewBadBytes returns "" for non-image input rather than
// panicking.
func TestRenderImagePreviewBadBytes(t *testing.T) {
	if got := renderImagePreview([]byte("not an image"), 40, 10); got != "" {
		t.Errorf("renderImagePreview on bad bytes returned %q, want empty", got)
	}
}

// TestRenderImagePreviewEmptyForTinyBudget returns "" when the budget is too
// small to draw.
func TestRenderImagePreviewEmptyForTinyBudget(t *testing.T) {
	pngBytes := encodePNG(t, newCheckerImage())
	if got := renderImagePreview(pngBytes, 1, 10); got != "" {
		t.Errorf("renderImagePreview with maxW=1 returned %q, want empty", got)
	}
	if got := renderImagePreview(pngBytes, 10, 0); got != "" {
		t.Errorf("renderImagePreview with maxH=0 returned %q, want empty", got)
	}
}

// TestRenderImagePreviewSmallImageNotUpscaled checks a 4x4 image isn't blown up
// to fill the budget — the preview should stay at the image's natural
// dimensions. Width stays at 4 columns; height is 4 px → 2 terminal rows in the
// colored half-block render or 4 rows in the mono grayscale fallback, so the
// bound accounts for both.
func TestRenderImagePreviewSmallImageNotUpscaled(t *testing.T) {
	pngBytes := encodePNG(t, newCheckerImage())
	got := renderImagePreview(pngBytes, 80, 40)
	if got == "" {
		t.Fatal("renderImagePreview returned empty")
	}
	for _, line := range strings.Split(got, "\n") {
		if w := visibleWidth(line); w > 4 {
			t.Errorf("small image upscaled horizontally: width=%d", w)
		}
	}
	if rows := strings.Count(got, "\n") + 1; rows > 4 {
		t.Errorf("small image upscaled vertically: rows=%d", rows)
	}
}

// TestImagePreviewHelper wraps renderImagePreview through the PendingImage
// helper used by the paste path, confirming base64 decoding works.
func TestImagePreviewHelper(t *testing.T) {
	pngBytes := encodePNG(t, newCheckerImage())
	img := PendingImage{
		Data:      base64.StdEncoding.EncodeToString(pngBytes),
		MediaType: "image/png",
		Filename:  "test.png",
		Size:      len(pngBytes),
	}
	preview, rows := imagePreview(img, 40, 10)
	if preview == "" {
		t.Fatal("imagePreview returned empty for a valid PendingImage")
	}
	if rows <= 0 {
		t.Errorf("imagePreview rows = %d, want > 0", rows)
	}
}

// TestImageMessageDisabledConfig checks that when inline images are disabled
// in the config, imageMessage falls back to a plain command-role badge.
func TestImageMessageDisabledConfig(t *testing.T) {
	pngBytes := encodePNG(t, newCheckerImage())
	img := PendingImage{
		Data:      base64.StdEncoding.EncodeToString(pngBytes),
		MediaType: "image/png",
		Filename:  "test.png",
		Size:      len(pngBytes),
	}
	m := &Model{
		config: &Config{}, // TUI nil → InlineImages false via zero value
		width:  80,
	}
	msg := m.imageMessage(img, "Image queued")
	if msg.Role != "command" {
		t.Errorf("disabled config role = %q, want command", msg.Role)
	}
	if msg.Preview != "" {
		t.Errorf("disabled config should not carry a preview")
	}
}

// TestImageMessageEnabledConfig checks that an enabled config produces an
// image-role message with a preview.
func TestImageMessageEnabledConfig(t *testing.T) {
	pngBytes := encodePNG(t, newCheckerImage())
	img := PendingImage{
		Data:      base64.StdEncoding.EncodeToString(pngBytes),
		MediaType: "image/png",
		Filename:  "test.png",
		Size:      len(pngBytes),
	}
	m := &Model{
		config: &Config{TUI: defaultTUIConfigForTest()},
		width:  80,
	}
	msg := m.imageMessage(img, "Image pasted from clipboard")
	if msg.Role != "image" {
		t.Errorf("enabled config role = %q, want image", msg.Role)
	}
	if msg.Preview == "" {
		t.Error("enabled config produced an empty preview")
	}
	if !strings.Contains(msg.Content, "🖼") {
		t.Errorf("image message content missing badge: %q", msg.Content)
	}
}

// defaultTUIConfigForTest returns a TUIConfig with inline images enabled, for
// tests that need the enabled path regardless of the host terminal's color
// profile.
func defaultTUIConfigForTest() *TUIConfig {
	return &TUIConfig{InlineImages: true, MaxImageRows: 18}
}