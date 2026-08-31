package llamington

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// The banner mascot: a lamington drawn with Unicode block elements — a
// chocolate-coated cube with coconut showing through, a face of dark
// chocolate eyes and smile, rosy cheeks, and cream flecks. It is authored
// once as a sub-pixel grid, two grid rows per terminal row, and rendered two
// ways (mirroring image_render.go):
//
//   - color profiles: every terminal cell is a half-block "▀" whose
//     foreground paints the upper sub-pixel and whose background paints the
//     lower one. That doubles the vertical resolution and lets one glyph
//     carry two colors — chocolate coat against cream, dark eyes on coat —
//     the same trick the inline image preview uses.
//   - Ascii profiles (no color): the grid collapses to one glyph per cell
//     through a hand-mapped pair table onto the block ramp (█▓▒░▀▄▂), so the
//     silhouette, eyes and mouth stay legible with zero color support.
//
// Class colors are fixed brand constants, not theme slots: a lamington is
// chocolate brown with cream coconut regardless of /theme, and the old
// theme-slot mapping painted coconut as the terminal background, which read
// as dark dents on dark themes — backwards for coconut. Only transparency
// stays theme-aware (it resolves to the chat surface, so the rounded corners
// and feet gap still cut out to the conversation).

// mascotClass is one sub-pixel class in the mascot grid.
type mascotClass uint8

const (
	mascotNone  mascotClass = iota // transparent — shows the surface
	mascotCoat                     // chocolate coating
	mascotFleck                    // coconut showing through (cream)
	mascotEye                      // dark eye pixel
	mascotMouth                    // dark mouth pixel
	mascotCheek                    // rosy cheek pixel
)

// Brand palette for the mascot. Fixed hex values (matching the reference
// art the mascot was re-drawn from), shared by mascotPairStyles in
// styles.go; transparency resolves to the theme surface instead.
const (
	mascotCoatHex  = "#4A2C1A" // chocolate
	mascotFleckHex = "#FBF3E4" // coconut cream
	mascotFaceHex  = "#2A1810" // eyes and mouth (dark chocolate)
	mascotCheekHex = "#A85C60" // cheeks (rosy)
)

// mascotClassFromChar maps an authoring character to its grid class.
var mascotClassFromChar = map[byte]mascotClass{
	'.': mascotNone,
	'C': mascotCoat,
	'f': mascotFleck,
	'o': mascotEye,
	'm': mascotMouth,
	'p': mascotCheek,
}

// Grid geometry: the mascot is mascotWidth cells wide and five terminal rows
// tall, authored as mascotGridRows sub-pixel rows (two per terminal row).
const (
	mascotWidth    = 9
	mascotGridRows = 10
)

// mascotBase is the body every mood shares: a rounded top edge, cream
// coconut flecks on the shoulders and chin, the face band (sub-rows 3..7,
// patched per mood), and a rounded bottom edge — no feet, matching the
// reference art. Rows are authored as strings of class characters (see
// mascotClassFromChar); the face band is left empty here and filled in by
// mascotGrid.
var mascotBase = [mascotGridRows]string{
	".CCCCCCC.", // rounded top edge
	"CCfCCCfCC", // coconut flecks on the shoulders
	"CfCCCCCCf", // flecks at the temples
	"",          // face band start — sub-row 3
	"",          // sub-row 4
	"",          // sub-row 5
	"",          // sub-row 6
	"",          // face band end — sub-row 7
	"CCCCCCCCC", // plain coat
	".CCCCCCC.", // rounded bottom edge — no feet, matching the reference
}

// mascotMood is one facial expression: the five face-band sub-rows that are
// spliced over mascotBase. Eyes live at columns 2 and 6 (two wide), cheeks
// at column 1 and 7 on sub-row 5, the mouth around column 4; 'o' marks eye
// pixels, 'm' mouth pixels and 'p' cheek pixels. The reference face is:
//
//	CCECCCECC   tall eyes
//	CCECCCECC
//	CPCCCCCPC   cheeks
//	CCCMCMCCC   smile corners (high)
//	CWCCMCCWC   smile dip (low, flanked by chin flecks)
type mascotMood struct {
	name string
	rows [5]string // face band, sub-rows 3..7
}

// mascotMoods keeps the eight expressions the banner rotates through, all
// re-authored on the reference geometry: 2×2 eyes at columns 2/6 on
// sub-rows 3-4, cheeks at columns 1/7 on sub-row 5, and smiles whose
// corners sit high (sub-row 6) and dip low (sub-row 7). Moods that leave
// columns 1/7 of sub-row 7 free carry the reference's chin flecks there
// (see happy). Tall-eyed moods (excited, cheerful) drop the cheeks so the
// face doesn't crowd, and surprised trades them for brows.
var mascotMoods = []mascotMood{
	{
		name: "happy",
		rows: [5]string{ // the reference face itself
			"CCoCCCoCC",
			"CCoCCCoCC",
			"CpCCCCCpC",
			"CCCmCmCCC", // smile corners, high
			"CfCCmCCfC", // smile dip, low — flanked by chin flecks
		},
	},
	{
		name: "excited",
		rows: [5]string{
			"CCoCCCoCC", // tall eyes: three sub-rows
			"CCoCCCoCC",
			"CCoCCCoCC",
			"CCmmmmmCC", // wide grin, corners up
			"CCCmmmCCC",
		},
	},
	{
		name: "thinking",
		rows: [5]string{
			"CCoCCCoCC",
			"CCoCCCoCC",
			"CpCCCCCpC",
			"CCCCCCCCC",
			"CfCmmmCfC", // flat low mouth between chin flecks
		},
	},
	{
		name: "focused",
		rows: [5]string{
			"CCCCCCCCC",
			"CCoCCCoCC", // narrow one-row eyes
			"CpCCCCCpC",
			"CCCCCCCCC",
			"CfCCmCCfC", // tiny mouth
		},
	},
	{
		name: "cute",
		rows: [5]string{
			"CCoCCCoCC",
			"CCoCCCoCC",
			"CpCCCCCpC",
			"CCCCmCCCC", // ω: bump reaches up in the middle…
			"CCCmCmCCC", // …and the sides dip down
		},
	},
	{
		name: "cheerful",
		rows: [5]string{
			"CCoCCCoCC", // tall sparkly eyes
			"CCoCCCoCC",
			"CCoCCCoCC",
			"CCCCmCCCC", // soft middle-bump smile
			"CCCmmmCCC",
		},
	},
	{
		name: "surprised",
		rows: [5]string{
			"CCfCCCfCC", // raised brows (flecks above the eyes)
			"CCoCCCoCC",
			"CCoCCCoCC",
			"CCCmmmCCC", // open mouth
			"CCCmmmCCC",
		},
	},
	{
		name: "content",
		rows: [5]string{
			"CCCCCCCCC",
			"CCfCCCfCC", // sleepy: eyes closed to cream lines
			"CpCCCCCpC",
			"CCCCmCCCC",
			"CCCmmmCCC", // soft smile
		},
	},
}

// mascotMonoPairs maps a vertical pair of sub-pixel classes to the glyph
// that best represents it without color, indexed [top][bottom]. Edges stay
// crisp (▀/▄), the body reads solid (█), cream flecks lighten it (▓/▒), eyes
// become dark dots in a light halo (░ over ▒), mouths ride low (▂/▄) so a
// smile still dips, and cheeks read as a soft dapple (▒).
var mascotMonoPairs = [6][6]rune{
	// top \ bottom:  none  coat  fleck  eye   mouth  cheek
	/* none   */ {' ', '▄', '▄', '▄', '▄', '▄'},
	/* coat   */ {'▀', '█', '▓', '▒', '▂', '▓'},
	/* fleck  */ {'▀', '▓', '▒', '▒', '▒', '▒'},
	/* eye    */ {'▀', '▒', '▒', '░', '░', '▒'},
	/* mouth  */ {'▀', '▀', '▒', '░', '▄', '▒'},
	/* cheek  */ {'▀', '▓', '▒', '▒', '▒', '▒'},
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
func mascotColoredRows(grid [][]mascotClass, table [6][6]lipgloss.Style) []string {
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
