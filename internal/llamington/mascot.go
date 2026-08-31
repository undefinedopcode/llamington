package llamington

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// The banner mascot: a lamington drawn with Unicode block elements — a
// chocolate-coated cube with coconut showing through, a bright face, and two
// stubby feet. It is authored once as a sub-pixel grid, two grid rows per
// terminal row, and rendered two ways (mirroring image_render.go):
//
//   - color profiles: every terminal cell is a half-block "▀" whose
//     foreground paints the upper sub-pixel and whose background paints the
//     lower one. That doubles the vertical resolution and lets one glyph
//     carry two colors — chocolate coat against coconut, bright eyes on
//     coat — the same trick the inline image preview uses.
//   - Ascii profiles (no color): the grid collapses to one glyph per cell
//     through a hand-mapped pair table onto the block ramp (█▓▒░▀▄▂), so the
//     silhouette, eyes and mouth stay legible with zero color support.
//
// Class colors come from the theme palette so the mascot restyles with
// /theme like the rest of the banner: coat = Warm (the old logo color),
// coconut = theme background (dark dents on dark themes, white flakes on
// light ones), eyes/mouth = theme foreground, transparency = the surface.

// mascotClass is one sub-pixel class in the mascot grid.
type mascotClass uint8

const (
	mascotNone  mascotClass = iota // transparent — shows the surface
	mascotCoat                     // chocolate coating (theme Warm)
	mascotFleck                    // coconut showing through (theme background)
	mascotEye                      // bright eye pixel (theme foreground)
	mascotMouth                    // bright mouth pixel (theme foreground)
)

// mascotClassFromChar maps an authoring character to its grid class.
var mascotClassFromChar = map[byte]mascotClass{
	'.': mascotNone,
	'C': mascotCoat,
	'f': mascotFleck,
	'o': mascotEye,
	'm': mascotMouth,
}

// Grid geometry: the mascot is mascotWidth cells wide and five terminal rows
// tall, authored as mascotGridRows sub-pixel rows (two per terminal row).
const (
	mascotWidth    = 9
	mascotGridRows = 10
)

// mascotBase is the body every mood shares: a rounded top edge, a band of
// coconut flecks, the face band (sub-rows 3..7, patched per mood), the
// bottom edge and the feet. Rows are authored as strings of class
// characters (see mascotClassFromChar); the face band is left empty here and
// filled in by mascotGrid.
var mascotBase = [mascotGridRows]string{
	".CCCCCCC.", // rounded top edge
	"CCfCCCfCC", // coconut flecks
	"CCCCfCCCC", // forehead fleck
	"",          // face band start — sub-row 3
	"",          // sub-row 4
	"",          // sub-row 5
	"",          // sub-row 6
	"",          // face band end — sub-row 7
	".CCCCCCC.", // bottom edge
	".CC...CC.", // feet (with a gap between them)
}

// mascotMood is one facial expression: the five face-band sub-rows that are
// spliced over mascotBase. Eyes live at columns 1 and 7, the mouth around
// column 4; 'o' marks eye pixels and 'm' mouth pixels, both bright. The
// mouth class is separate from the eye class because the mono pair table
// renders them differently: an eye is a light dot (░) while a mouth rides
// low in its cell (▂▄) so a smile still dips in mono.
type mascotMood struct {
	name string
	rows [5]string // face band, sub-rows 3..7
}

// mascotMoods mirrors the eight expressions the old banner faces had.
var mascotMoods = []mascotMood{
	{
		name: "happy",
		rows: [5]string{
			"CCCCCCCCC",
			"CoCCCCCoC",
			"CoCCCCCoC",
			"CCCCmCCCC",
			"CCCmmmCCC",
		},
	},
	{
		name: "excited",
		rows: [5]string{
			"CoCCCCCoC", // tall eyes: top half pokes into sub-row 3
			"CoCCCCCoC",
			"CoCCCCCoC",
			"CCmmmmmCC", // wide grin with upturned corners
			"CCCmmmCCC",
		},
	},
	{
		name: "thinking",
		rows: [5]string{
			"CCCCCCCCC",
			"CoCCCCCoC",
			"CoCCCCCoC",
			"CCCCCCCCC",
			"CCCmmmCCC", // flat low mouth
		},
	},
	{
		name: "focused",
		rows: [5]string{
			"CCCCCCCCC",
			"CoCCCCCoC",
			"CoCCCCCoC",
			"CCCCCCCCC",
			"CCCCmCCCC", // tiny mouth
		},
	},
	{
		name: "cute",
		rows: [5]string{
			"CCCCCCCCC",
			"CoCCCCCoC",
			"CoCCCCCoC",
			"CCCmCmCCC", // ω: bumps reach up at the sides…
			"CCCCmCCCC", // …and dip in the middle
		},
	},
	{
		name: "cheerful",
		rows: [5]string{
			"CoCCCCCoC", // tall sparkly eyes
			"CoCCCCCoC",
			"CoCCCCCoC",
			"CCCCmCCCC",
			"CCCmmmCCC", // soft smile
		},
	},
	{
		name: "surprised",
		rows: [5]string{
			"CfCCCCCfC", // raised brows (flecks above the eyes)
			"CoCCCCCoC",
			"CoCCCCCoC",
			"CCCmmmCCC", // open mouth
			"CCCmmmCCC",
		},
	},
	{
		name: "content",
		rows: [5]string{
			"CCCCCCCCC",
			"CCCCCCCCC", // sleepy: eyes only in the lower halves
			"CoCCCCCoC",
			"CCCCmCCCC",
			"CCCmmmCCC",
		},
	},
}

// mascotMonoPairs maps a vertical pair of sub-pixel classes to the glyph
// that best represents it without color, indexed [top][bottom]. Edges stay
// crisp (▀/▄), the body reads solid (█), flecks soften it (▓/▒), eyes become
// light dots (░) and mouths ride low (▂/▄) so a smile still dips.
var mascotMonoPairs = [5][5]rune{
	// top \ bottom:  none  coat  fleck  eye   mouth
	/* none   */ {' ', '▄', '▄', '▄', '▄'},
	/* coat   */ {'▀', '█', '▓', '▒', '▂'},
	/* fleck  */ {'▀', '▓', '▒', '▒', '▒'},
	/* eye    */ {'▀', '▒', '▒', '░', '░'},
	/* mouth  */ {'▀', '▀', '▒', '░', '▄'},
}

// mascotGrid composes the base body with a mood's face band into a
// mascotGridRows × mascotWidth class grid. An out-of-range mood wraps
// around rather than erroring, so a stale session file can pick any mood.
func mascotGrid(mood int) [][]mascotClass {
	rows := mascotBase
	band := mascotMoods[mood%len(mascotMoods)].rows
	for i, bandRow := range band {
		rows[3+i] = bandRow
	}
	grid := make([][]mascotClass, mascotGridRows)
	for y, row := range rows {
		grid[y] = make([]mascotClass, mascotWidth)
		for x := 0; x < mascotWidth; x++ {
			if x < len(row) {
				grid[y][x] = mascotClassFromChar[row[x]]
			} else {
				// Short rows (defensive) render as transparency.
				grid[y][x] = mascotNone
			}
		}
	}
	return grid
}

// MascotArt renders the mascot as five terminal rows. On a color profile
// every cell is a half-block pair (foreground = upper sub-pixel, background
// = lower); on Ascii the grid collapses to the mono pair table. styles is
// the precomputed per-cell style table from BuildStyles (Styles.Mascot) —
// the profile check happens once here, not per cell.
func MascotArt(mood int, styles Styles, profile termenv.Profile) []string {
	grid := mascotGrid(mood)
	if profile == termenv.Ascii {
		return mascotMonoRows(grid, styles.BannerLogo)
	}
	return mascotColoredRows(grid, styles.Mascot)
}

// mascotColoredRows renders the grid with half-block pairs: "▀" with the
// upper sub-pixel as foreground and the lower as background, one styled
// glyph per cell. Every cell — including transparent ones — carries
// explicit fg+bg (the [none][none] pair is the surface), so no cell falls
// through to whatever the previous span left behind; the surface audit
// requires this, and a leaking background would fill the rounded corners.
func mascotColoredRows(grid [][]mascotClass, table [5][5]lipgloss.Style) []string {
	rows := len(grid) / 2
	out := make([]string, 0, rows)
	for r := 0; r < rows; r++ {
		topPx, bottomPx := grid[r*2], grid[r*2+1]
		var b strings.Builder
		for x := 0; x < mascotWidth; x++ {
			style := table[topPx[x]][bottomPx[x]]
			if topPx[x] == mascotNone && bottomPx[x] == mascotNone {
				b.WriteString(style.Render(" "))
				continue
			}
			b.WriteString(style.Render("▀"))
		}
		out = append(out, b.String())
	}
	return out
}

// mascotMonoRows renders the grid one glyph per cell via the mono pair
// table — the no-color fallback, where the block ramp carries all the
// structure. warm styles the glyphs; on an Ascii profile lipgloss strips
// it, so this emits nothing but the glyphs themselves.
func mascotMonoRows(grid [][]mascotClass, warm lipgloss.Style) []string {
	rows := len(grid) / 2
	out := make([]string, 0, rows)
	for r := 0; r < rows; r++ {
		topPx, bottomPx := grid[r*2], grid[r*2+1]
		glyphs := make([]rune, 0, mascotWidth)
		for x := 0; x < mascotWidth; x++ {
			glyphs = append(glyphs, mascotMonoPairs[topPx[x]][bottomPx[x]])
		}
		out = append(out, warm.Render(string(glyphs)))
	}
	return out
}
