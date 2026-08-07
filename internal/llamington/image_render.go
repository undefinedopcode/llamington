package llamington

import (
	"bytes"
	"fmt"
	"image"
	"strings"

	// Register the stdlib image decoders so image.Decode handles PNG/JPEG/GIF.
	// WebP/TIFF would need golang.org/x/image, but those formats are rare for
	// pasted screenshots; detectMIMEType in image.go already accepts the common
	// ones (PNG/JPEG/GIF/WebP), and image.Decode returns a friendly error for
	// any it can't handle.
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// imagePreviewMaxWidth caps the preview width so it never spans the whole
// terminal: a couple of columns of margin keep it from butting against the
// right edge and the plan panel.
const imagePreviewMaxWidth = 80

// renderImagePreview converts raw image bytes into a colored Unicode preview
// suitable for inline display in the chat transcript. It uses the half-block
// technique: each terminal row represents two image pixel rows — the upper
// pixel row drives the cell's foreground color and the lower pixel row its
// background, with the "▀" (upper-half block) glyph. This doubles the vertical
// resolution vs. a plain one-char-per-pixel ASCII render while keeping every
// cell a single column wide, so the preview lines up with the chat.
//
// Colors are emitted through lipgloss's active color profile, so they degrade
// from truecolor → 256 → 16 → mono automatically. On a profile with no color
// support the preview falls back to a grayscale ASCII ramp (one char per pixel
// row) so the image is still legible in a mono terminal.
//
// Returns "" on decode failure or when maxW/maxH leave no room to draw.
func renderImagePreview(data []byte, maxW, maxH int) string {
	if maxW < 2 || maxH < 1 || len(data) == 0 {
		return ""
	}
	if maxW > imagePreviewMaxWidth {
		maxW = imagePreviewMaxWidth
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return ""
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return ""
	}

	// Each terminal row covers two image pixel rows (half-block), so the
	// character grid is maxW × maxH but the sampled image grid is maxW × 2*maxH.
	// Fit the image into (maxW, 2*maxH) preserving aspect ratio.
	sampleW, sampleH := fitWithin(srcW, srcH, maxW, 2*maxH)
	if sampleW < 1 {
		sampleW = 1
	}
	if sampleH < 2 {
		sampleH = 2 // need at least two rows for a half-block pair
	}
	// sampleH must be even so every terminal row has a top and bottom pixel.
	if sampleH%2 != 0 {
		sampleH++
	}

	profile := lipgloss.ColorProfile()
	colored := profile != termenv.Ascii

	// Pre-sample the image into a grid of RGBA colors so the render loop is a
	// simple lookup. Sampling centers each output pixel on its source region
	// rather than point-sampling the corner, which avoids the diagonal shear
	// you get from naive nearest-neighbour on downscale.
	grid := sampleGrid(img, b, sampleW, sampleH)

	var out strings.Builder
	if colored {
		renderHalfBlockColored(&out, grid, sampleW, sampleH, profile)
	} else {
		renderAsciiGrayscale(&out, grid, sampleW, sampleH)
	}
	return strings.TrimRight(out.String(), "\n")
}

// fitWithin scales (srcW, srcH) to fit inside (maxW, maxH) while preserving
// aspect ratio, returning the target sampling dimensions. It never upscales
// (an image smaller than the budget stays at its natural size), which keeps
// small icons crisp instead of blocky.
func fitWithin(srcW, srcH, maxW, maxH int) (int, int) {
	w, h := srcW, srcH
	if w > maxW {
		h = h * maxW / w
		w = maxW
	}
	if h > maxH {
		w = w * maxH / h
		h = maxH
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return w, h
}

// sampleGrid downsamples the image into a w×h grid of RGBA colors by
// averaging each destination cell over its source region. A simple average
// (rather than a point sample) keeps thin lines and text readable when
// downscaling a screenshot.
func sampleGrid(img image.Image, bounds image.Rectangle, w, h int) [][]colorAt {
	grid := make([][]colorAt, h)
	for y := 0; y < h; y++ {
		grid[y] = make([]colorAt, w)
	}
	for y := 0; y < h; y++ {
		y0 := bounds.Min.Y + bounds.Dy()*y/h
		y1 := bounds.Min.Y + bounds.Dy()*(y+1)/h
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < w; x++ {
			x0 := bounds.Min.X + bounds.Dx()*x/w
			x1 := bounds.Min.X + bounds.Dx()*(x+1)/w
			if x1 <= x0 {
				x1 = x0 + 1
			}
			grid[y][x] = averageRegion(img, x0, y0, x1, y1)
		}
	}
	return grid
}

// colorAt is a premultiplied-free RGBA color at a sampled grid cell.
type colorAt struct {
	r, g, b, a uint32
}

// averageRegion returns the mean opaque RGBA over the source rectangle, so a
// downsampled cell blends its constituent pixels instead of picking one. The
// alpha is used to blend each pixel over an opaque background first, so
// semi-transparent PNGs render against a solid backdrop rather than against
// whatever the terminal shows through the gap.
func averageRegion(img image.Image, x0, y0, x1, y1 int) colorAt {
	var rSum, gSum, bSum uint64
	const opaque = 0xFFFF
	count := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			r, g, b, a := img.At(x, y).RGBA()
			// Blend over opaque white background by alpha. a is 16-bit.
			if a == 0 {
				r, g, b = opaque, opaque, opaque
			} else {
				// Composite src over opaque white: out = src + (1-a)*dst.
				inv := opaque - a
				r = (r*opaque + inv*opaque) / opaque
				g = (g*opaque + inv*opaque) / opaque
				b = (b*opaque + inv*opaque) / opaque
			}
			rSum += uint64(r)
			gSum += uint64(g)
			bSum += uint64(b)
			count++
		}
	}
	if count == 0 {
		return colorAt{a: opaque}
	}
	return colorAt{
		r: uint32(rSum / uint64(count)),
		g: uint32(gSum / uint64(count)),
		b: uint32(bSum / uint64(count)),
		a: opaque,
	}
}

// renderHalfBlockColored writes the colored half-block preview. Each output
// row pairs two grid rows: the top grid row supplies the cell foreground, the
// bottom grid row the cell background, and the "▀" glyph reveals the top
// color in the upper half of the cell and the bottom color in the lower half.
// A trailing reset keeps the color from bleeding into the chat separator.
func renderHalfBlockColored(out *strings.Builder, grid [][]colorAt, w, h int, profile termenv.Profile) {
	const reset = "\x1b[0m"
	rows := h / 2
	for row := 0; row < rows; row++ {
		top := grid[row*2]
		bottom := grid[row*2+1]
		for x := 0; x < w; x++ {
			fg := profile.Color(fmt.Sprintf("#%02x%02x%02x", top[x].r>>8, top[x].g>>8, top[x].b>>8))
			bg := profile.Color(fmt.Sprintf("#%02x%02x%02x", bottom[x].r>>8, bottom[x].g>>8, bottom[x].b>>8))
			out.WriteString("\x1b[")
			out.WriteString(fg.Sequence(false))
			out.WriteString(";")
			out.WriteString(bg.Sequence(true))
			out.WriteString("m▀")
		}
		out.WriteString(reset)
		if row < rows-1 {
			out.WriteByte('\n')
		}
	}
}

// asciiRamp maps a luminance (0..1) to an ASCII glyph, dark→light. Used for the
// mono-terminal fallback so the image is still recognizable without color.
var asciiRamp = " .:-=+*#%@"

// renderAsciiGrayscale writes a one-glyph-per-pixel-row grayscale preview for
// terminals without color support. Each terminal row corresponds to a single
// grid row (no half-block doubling), so the vertical resolution halves vs. the
// colored render — acceptable for a fallback.
func renderAsciiGrayscale(out *strings.Builder, grid [][]colorAt, w, h int) {
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := grid[y][x]
			// Luminance (Rec. 601) in 0..1.
			lum := (0.299*float64(c.r>>8) + 0.587*float64(c.g>>8) + 0.114*float64(c.b>>8)) / 255
			idx := int(lum * float64(len(asciiRamp)-1))
			if idx < 0 {
				idx = 0
			} else if idx >= len(asciiRamp) {
				idx = len(asciiRamp) - 1
			}
			out.WriteByte(asciiRamp[idx])
		}
		if y < h-1 {
			out.WriteByte('\n')
		}
	}
}