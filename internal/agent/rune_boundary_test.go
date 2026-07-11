package agent

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TOOL-8: truncation points must not split a UTF-8 rune. trimToRuneBoundary is
// the shared helper; verify it never yields invalid UTF-8 regardless of where
// the byte cut lands inside a multibyte rune.
func TestTrimToRuneBoundaryNeverSplitsRune(t *testing.T) {
	// "世" is 3 bytes each; a byte cut in the middle would be invalid UTF-8.
	s := strings.Repeat("世", 50) // 150 bytes
	for n := 0; n <= len(s); n++ {
		got := trimToRuneBoundary(s, n)
		if !utf8.ValidString(got) {
			t.Fatalf("trimToRuneBoundary(%d) produced invalid UTF-8: %q", n, got)
		}
		if len(got) > n {
			t.Fatalf("trimToRuneBoundary(%d) returned %d bytes, must not exceed n", n, len(got))
		}
	}
}

// The mixed ASCII + multibyte case, exercising a cut that lands mid-rune.
func TestTrimToRuneBoundaryMixed(t *testing.T) {
	s := "abc世界def" // 3 + 3 + 3 + 3 = 12 bytes
	// Byte 4 lands in the middle of "世" (bytes 3..5); must trim back to 3.
	got := trimToRuneBoundary(s, 4)
	if got != "abc" {
		t.Fatalf("expected %q, got %q", "abc", got)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("invalid UTF-8: %q", got)
	}
}

// The SummarizeMessages fallback path (used when tldr fails) must also be
// rune-safe. We can't easily force tldr to fail, so assert the helper it now
// uses behaves correctly for the >200-byte multibyte case.
func TestSummarizeFallbackRuneSafe(t *testing.T) {
	// 100 * 3 bytes = 300 bytes of multibyte text; cutting at byte 200 lands
	// mid-rune (200 is not a multiple of 3).
	text := strings.Repeat("世", 100)
	got := trimToRuneBoundary(text, 200) + "..."
	if !utf8.ValidString(got) {
		t.Fatalf("fallback truncation produced invalid UTF-8: %q", got)
	}
}
