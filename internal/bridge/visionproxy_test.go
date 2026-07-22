package bridge

import (
	"strings"
	"testing"
)

func TestSplitImageCaptions(t *testing.T) {
	t.Run("well-formed headers", func(t *testing.T) {
		text := `=== image 1 ===
A photo of an IBM PCJr.

=== image 2 ===
A screenshot of a terminal.`
		out := splitImageCaptions(text, 2)
		if len(out) != 2 {
			t.Fatalf("expected 2 descriptions, got %d", len(out))
		}
		if out[0].Index != 0 || !strings.Contains(out[0].Caption, "IBM PCJr") {
			t.Errorf("image 1 wrong: %+v", out[0])
		}
		if out[1].Index != 1 || !strings.Contains(out[1].Caption, "terminal") {
			t.Errorf("image 2 wrong: %+v", out[1])
		}
	})

	t.Run("no headers falls back to image 1", func(t *testing.T) {
		text := "A single block of text with no headers at all."
		out := splitImageCaptions(text, 3)
		if len(out) != 3 {
			t.Fatalf("expected 3 descriptions, got %d", len(out))
		}
		if !strings.Contains(out[0].Caption, "no headers at all") {
			t.Errorf("expected full text on image 1, got: %q", out[0].Caption)
		}
		if out[1].Caption != "" || out[2].Caption != "" {
			t.Errorf("expected empty captions for images 2 and 3, got %+v %+v", out[1], out[2])
		}
	})

	t.Run("out-of-range header index ignored", func(t *testing.T) {
		text := `=== image 5 ===
bogus`
		out := splitImageCaptions(text, 2)
		if len(out) != 2 {
			t.Fatalf("expected 2 descriptions, got %d", len(out))
		}
		// Bogus index 5 maps to slice idx 4, out of range → ignored, all empty.
		if out[0].Caption != "" || out[1].Caption != "" {
			t.Errorf("expected empty captions, got %+v", out)
		}
	})
}