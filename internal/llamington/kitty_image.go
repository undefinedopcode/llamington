package llamington

import (
	"bytes"
	"image"
	"image/color"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"

	"github.com/undefinedopcode/ollama-acp/internal/rexterm"
)

// ImagesEnv overrides how inline image previews are drawn: "kitty" (real
// pixels, Kitty graphics with Unicode placeholders) or "blocks" (colored
// half-block characters). Unset picks automatically (see kittyImagesWanted).
const ImagesEnv = "LLAMINGTON_IMAGES"

// Pixel budget per terminal cell for a transmitted image. Cells are about
// twice as tall as wide; twice a typical cell's pixels keeps previews sharp
// on high-density screens without sending a full-size screenshot.
const (
	kittyPxPerCol = 20
	kittyPxPerRow = 40
)

// kittyImagesWanted reports whether to draw image previews with Kitty
// graphics. It uses the startup capability probe when available, so any
// terminal that implements the protocol (not just the ones we can name in the
// environment) gets real pixels. The env override forces a mode; the fallback
// heuristics keep the feature working when the probe was inconclusive.
func kittyImagesWanted() bool {
	switch os.Getenv(ImagesEnv) {
	case "kitty":
		return terminalOutput() != nil
	case "blocks":
		return false
	}
	if terminalOutput() == nil {
		return false
	}
	if s, ok := currentKittySupport(); ok && s.Known {
		return s.Graphics && s.UnicodePlaceholders
	}
	return rexterm.InRex() ||
		os.Getenv("TERM_PROGRAM") == "ghostty" ||
		os.Getenv("KITTY_WINDOW_ID") != "" ||
		os.Getenv("WEZTERM_EXECUTABLE") != "" ||
		os.Getenv("KONSOLE_VERSION") != "" ||
		strings.EqualFold(os.Getenv("TERM_PROGRAM"), "wezterm") ||
		strings.EqualFold(os.Getenv("TERM_PROGRAM"), "rio")
}

var (
	kittyMu  sync.Mutex
	kittyIDs []uint32 // images this process sent, deleted on exit
)

// newKittyImageID picks an image id. Placeholders carry the id in their
// 24-bit foreground color, so ids are below 2^24. Ids are per terminal, and
// other programs in it pick their own, so a random one avoids clashing.
func newKittyImageID() uint32 {
	for {
		if id := rand.Uint32() & 0xFFFFFF; id > 255 {
			return id
		}
	}
}

// renderKittyPreview sends img to the terminal and returns the placeholder
// text that shows it, fitted within maxW columns and maxRows rows. It
// returns "" when the image can't be sent, so the caller falls back to the
// half-block preview.
func renderKittyPreview(raw []byte, maxW, maxRows int) string {
	out := terminalOutput()
	if out == nil || maxW < 2 || maxRows < 1 || len(raw) == 0 {
		return ""
	}
	if maxW > imagePreviewMaxWidth {
		maxW = imagePreviewMaxWidth
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return ""
	}
	cols, rows := kittyCells(b.Dx(), b.Dy(), maxW, maxRows)

	// Send no more pixels than the cells can show.
	img = downscale(img, cols*kittyPxPerCol, rows*kittyPxPerRow)

	id := newKittyImageID()
	var seq bytes.Buffer
	err = kitty.EncodeGraphics(&seq, img, &kitty.Options{
		Action:           kitty.TransmitAndPut,
		ID:               int(id),
		Format:           kitty.PNG,
		Transmission:     kitty.Direct,
		Chunk:            true,
		VirtualPlacement: true,
		Columns:          cols,
		Rows:             rows,
		Quite:            2, // no replies: they would arrive as keyboard input
	})
	if err != nil {
		return ""
	}
	out.WriteSequence(seq.String())
	kittyMu.Lock()
	kittyIDs = append(kittyIDs, id)
	kittyMu.Unlock()
	return kittyPlaceholders(id, cols, rows)
}

// kittyCells sizes the preview in cells: as large as fits maxW × maxRows
// with the image's aspect ratio (a cell is about twice as tall as wide), and
// never larger than the image at kittyPxPerCol/2 pixels per column, so a
// small icon isn't blown up.
func kittyCells(pxW, pxH, maxW, maxRows int) (cols, rows int) {
	natCols := (pxW + kittyPxPerCol/2 - 1) / (kittyPxPerCol / 2)
	if natCols < 1 {
		natCols = 1
	}
	cols = min(maxW, natCols)
	// rows = cols * (pxH/pxW) / 2, rounded, at least 1.
	rows = (cols*pxH + pxW) / (2 * pxW)
	if rows < 1 {
		rows = 1
	}
	if rows > maxRows {
		rows = maxRows
		cols = (2*rows*pxW + pxH/2) / pxH
		if cols < 1 {
			cols = 1
		}
		cols = min(cols, maxW)
	}
	return cols, rows
}

// kittyPlaceholders is the text that shows image id over cols × rows cells:
// one placeholder per cell, its row and column given by diacritics and the
// image by the foreground color.
func kittyPlaceholders(id uint32, cols, rows int) string {
	fg := "\x1b[38;2;" + strconv.Itoa(int(id>>16&0xFF)) + ";" + strconv.Itoa(int(id>>8&0xFF)) + ";" + strconv.Itoa(int(id&0xFF)) + "m"
	var sb strings.Builder
	for r := 0; r < rows; r++ {
		if r > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(fg)
		for c := 0; c < cols; c++ {
			sb.WriteRune(kitty.Placeholder)
			sb.WriteRune(kitty.Diacritic(r))
			sb.WriteRune(kitty.Diacritic(c))
		}
		sb.WriteString(ansi.ResetStyle)
	}
	return sb.String()
}

// DeleteKittyImages frees the images this process sent from the terminal's
// memory. Call it once the TUI has quit.
func DeleteKittyImages() {
	out := terminalOutput()
	kittyMu.Lock()
	ids := kittyIDs
	kittyIDs = nil
	kittyMu.Unlock()
	if out == nil {
		return
	}
	for _, id := range ids {
		out.WriteSequence(ansi.KittyGraphics(nil, "a=d", "d=I", "i="+strconv.Itoa(int(id)), "q=2"))
	}
}

// downscale shrinks img to fit maxW × maxH pixels, keeping its aspect ratio,
// by averaging each destination pixel over its source area. An image that
// already fits is returned as is.
func downscale(img image.Image, maxW, maxH int) image.Image {
	b := img.Bounds()
	w, h := fitWithin(b.Dx(), b.Dy(), maxW, maxH)
	if w >= b.Dx() && h >= b.Dy() {
		return img
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		y0 := b.Min.Y + b.Dy()*y/h
		y1 := max(b.Min.Y+b.Dy()*(y+1)/h, y0+1)
		for x := 0; x < w; x++ {
			x0 := b.Min.X + b.Dx()*x/w
			x1 := max(b.Min.X+b.Dx()*(x+1)/w, x0+1)
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					pr, pg, pb, pa := img.At(sx, sy).RGBA() // premultiplied
					r += uint64(pr)
					g += uint64(pg)
					bl += uint64(pb)
					a += uint64(pa)
					n++
				}
			}
			dst.Set(x, y, color.RGBA64{
				R: uint16(r / n), G: uint16(g / n), B: uint16(bl / n), A: uint16(a / n),
			})
		}
	}
	return dst
}
