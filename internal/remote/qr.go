package remote

import (
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

// QRRows renders text as a QR code in half-block characters, two modules per
// text row, with the quiet zone included. Each returned string is one text
// row; a dark module is drawn with the upper or lower half block so the code
// reads as black-on-white once the caller paints it with those colours.
//
// Scanners want dark modules on a light ground, so callers must style the
// rows with a black foreground on a white background whatever the terminal
// theme: an inverted code scans on some phones and not others.
func QRRows(text string) ([]string, error) {
	q, err := qrcode.New(text, qrcode.Medium)
	if err != nil {
		return nil, err
	}
	bits := q.Bitmap() // includes a quiet zone of 4 modules
	rows := make([]string, 0, (len(bits)+1)/2)
	for y := 0; y < len(bits); y += 2 {
		var b strings.Builder
		for x := range bits[y] {
			top := bits[y][x]
			bottom := y+1 < len(bits) && bits[y+1][x]
			switch {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		rows = append(rows, b.String())
	}
	return rows, nil
}
