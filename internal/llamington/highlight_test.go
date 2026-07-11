package llamington

import "testing"

func TestAnsiVisibleLen(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want int
	}{
		{"plain", "hello", 5},
		{"empty", "", 0},
		{"single sgr", "\x1b[31mhi\x1b[0m", 2},
		{"leading and trailing escapes", "\x1b[1;32mabc\x1b[0m", 3},
		{"escape only", "\x1b[0m", 0},
		{"multibyte counts as runes", "héllo", 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ansiVisibleLen(tt.in); got != tt.want {
				t.Errorf("ansiVisibleLen(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestExpandTabs(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		tabStop int
		want    string
	}{
		{"no tabs", "abc", 4, "abc"},
		{"leading tab", "\tx", 4, "    x"},
		{"mid tab aligns to stop", "ab\tc", 4, "ab  c"},
		{"tab at boundary", "abcd\te", 4, "abcd    e"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := expandTabs(tt.in, tt.tabStop); got != tt.want {
				t.Errorf("expandTabs(%q,%d) = %q, want %q", tt.in, tt.tabStop, got, tt.want)
			}
		})
	}
}

func TestParseHexColor(t *testing.T) {
	tests := []struct {
		name       string
		in         string
		wr, wg, wb int
	}{
		{"black", "#000000", 0, 0, 0},
		{"white", "#ffffff", 255, 255, 255},
		{"mixed case", "#Ff8800", 255, 136, 0},
		{"too short", "#fff", -1, -1, -1},
		{"no hash", "ffffff", -1, -1, -1},
		{"bad digit", "#gggggg", -1, -1, -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, g, b := parseHexColor(tt.in)
			if r != tt.wr || g != tt.wg || b != tt.wb {
				t.Errorf("parseHexColor(%q) = %d,%d,%d, want %d,%d,%d", tt.in, r, g, b, tt.wr, tt.wg, tt.wb)
			}
		})
	}
}
