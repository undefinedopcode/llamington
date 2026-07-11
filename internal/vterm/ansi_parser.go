package vterm

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"
)

// Parse state constants
type parseState int

const (
	stateNormal parseState = iota
	stateEscape
	stateCSI
	stateOSC
	stateOSCEscape
	stateCharSet
)

// ANSIParserCells parses ANSI escape sequences and updates cell buffer
type ANSIParserCells struct {
	state       parseState
	escapeSeq   []byte
	buffer      *CellBuffer
	utf8Buffer  []byte       // Buffer for accumulating UTF-8 bytes
	ptyWriter   func([]byte) // Callback to write responses to PTY
	debugLogger func(string) // Callback for debug logging
}

// NewANSIParserCells creates a new ANSI parser with cell buffer
func NewANSIParserCells(buffer *CellBuffer) *ANSIParserCells {
	return &ANSIParserCells{
		state:      stateNormal,
		escapeSeq:  make([]byte, 0, 32),
		buffer:     buffer,
		utf8Buffer: make([]byte, 0, 4),
		ptyWriter:  nil,
	}
}

// SetPTYWriter sets the callback for writing responses to PTY
func (p *ANSIParserCells) SetPTYWriter(writer func([]byte)) {
	p.ptyWriter = writer
}

// SetDebugLogger sets the callback for debug logging
func (p *ANSIParserCells) SetDebugLogger(logger func(string)) {
	p.debugLogger = logger
}

// ProcessByte processes a single byte and updates the buffer
func (p *ANSIParserCells) ProcessByte(b byte) {
	switch p.state {
	case stateNormal:
		if b == 27 { // ESC
			p.state = stateEscape
			p.escapeSeq = p.escapeSeq[:0]
		} else if b == '\r' {
			p.buffer.CarriageReturn()
		} else if b == '\n' {
			p.buffer.LineFeed()
		} else if b == '\b' {
			p.buffer.Backspace()
		} else if b == '\t' {
			p.buffer.WriteRune('\t')
		} else if b < 32 {
			// Control character - ignore most
		} else if b < 128 {
			// ASCII character
			p.buffer.WriteRune(rune(b))
		} else {
			// UTF-8 handling
			p.handleUTF8Byte(b)
		}

	case stateEscape:
		p.escapeSeq = append(p.escapeSeq, b)

		switch b {
		case '[':
			p.state = stateCSI
			p.escapeSeq = p.escapeSeq[:0] // Reset for CSI parameters
		case ']':
			// OSC (Operating System Command)
			p.state = stateOSC
			p.escapeSeq = p.escapeSeq[:0]
		case '(':
			// G0 character set designation
			p.state = stateCharSet
		case ')':
			// G1 character set designation
			p.state = stateCharSet
		case '*':
			// G2 character set designation
			p.state = stateCharSet
		case '+':
			// G3 character set designation
			p.state = stateCharSet
		case '7':
			// Save cursor position
			p.buffer.SaveCursor()
			p.state = stateNormal
		case '8':
			// Restore cursor position
			p.buffer.RestoreCursor()
			p.state = stateNormal
		case 'D':
			// Index (move down one line)
			p.buffer.LineFeed()
			p.state = stateNormal
		case 'M':
			// Reverse index (move up one line)
			p.buffer.MoveCursorUp(1)
			p.state = stateNormal
		case 'E':
			// Next line
			p.buffer.LineFeed()
			p.buffer.CarriageReturn()
			p.state = stateNormal
		case 'c':
			// RIS - Reset to Initial State
			p.buffer.ClearScreen()
			p.buffer.MoveCursor(1, 1)
			p.state = stateNormal
		case '=':
			// DECKPAM - Keypad Application Mode
			p.state = stateNormal
		case '>':
			// DECKPNM - Keypad Numeric Mode
			p.state = stateNormal
		case 'H':
			// HTS - Horizontal Tab Set
			p.state = stateNormal
		default:
			// Unknown escape sequence
			if p.debugLogger != nil {
				p.debugLogger(fmt.Sprintf("Terminal: Unrecognized ESC sequence: ESC %c (0x%02X)", b, b))
			}
			p.state = stateNormal
		}

	case stateCSI:
		if (b >= '0' && b <= '9') || b == ';' || b == '?' || b == '!' || b == '=' || b == '>' || b == ' ' {
			// Parameter bytes and intermediates
			p.escapeSeq = append(p.escapeSeq, b)
		} else if b >= '@' && b <= '~' {
			// Final byte - process the sequence
			p.processCSI(b)
			p.state = stateNormal
		} else {
			// Invalid character in CSI sequence
			p.state = stateNormal
		}

	case stateOSC:
		// Accumulate until we see BEL or ST (ESC \)
		if b == 7 { // BEL
			// Process OSC command
			p.processOSC()
			p.state = stateNormal
		} else if b == 27 { // Might be start of ST
			p.state = stateOSCEscape
		} else {
			p.escapeSeq = append(p.escapeSeq, b)
		}

	case stateOSCEscape:
		if b == '\\' {
			// ST (String Terminator) found
			p.processOSC()
			p.state = stateNormal
		} else {
			// False alarm, back to OSC
			p.state = stateOSC
			p.escapeSeq = append(p.escapeSeq, 27, b)
		}

	case stateCharSet:
		// Character set designation - we accept but ignore these
		p.state = stateNormal
	}
}

// Process processes a byte array
func (p *ANSIParserCells) Process(data []byte) {
	for _, b := range data {
		p.ProcessByte(b)
	}
}

// handleUTF8Byte handles UTF-8 multibyte sequences
func (p *ANSIParserCells) handleUTF8Byte(b byte) {
	if b&0x80 == 0 {
		// ASCII - shouldn't get here
		p.buffer.WriteRune(rune(b))
		return
	}

	// Check if this is a start byte or continuation byte
	if b&0xC0 == 0xC0 {
		// Start of new UTF-8 sequence
		// Clear any incomplete sequence
		p.utf8Buffer = p.utf8Buffer[:0]
		p.utf8Buffer = append(p.utf8Buffer, b)
	} else if b&0xC0 == 0x80 {
		// Continuation byte
		if len(p.utf8Buffer) > 0 {
			p.utf8Buffer = append(p.utf8Buffer, b)

			// Try to decode the UTF-8 sequence
			if r, size := p.decodeUTF8(); size > 0 {
				p.buffer.WriteRune(r)
				p.utf8Buffer = p.utf8Buffer[:0]
			} else if len(p.utf8Buffer) >= 4 {
				// Invalid sequence, clear buffer
				p.utf8Buffer = p.utf8Buffer[:0]
			}
		}
	}
}

// decodeUTF8 attempts to decode the current UTF-8 buffer
func (p *ANSIParserCells) decodeUTF8() (rune, int) {
	if len(p.utf8Buffer) == 0 {
		return 0, 0
	}

	b0 := p.utf8Buffer[0]

	// 2-byte sequence
	if b0&0xE0 == 0xC0 {
		if len(p.utf8Buffer) >= 2 {
			r := rune(b0&0x1F)<<6 | rune(p.utf8Buffer[1]&0x3F)
			return r, 2
		}
	}

	// 3-byte sequence
	if b0&0xF0 == 0xE0 {
		if len(p.utf8Buffer) >= 3 {
			r := rune(b0&0x0F)<<12 | rune(p.utf8Buffer[1]&0x3F)<<6 | rune(p.utf8Buffer[2]&0x3F)
			return r, 3
		}
	}

	// 4-byte sequence
	if b0&0xF8 == 0xF0 {
		if len(p.utf8Buffer) >= 4 {
			r := rune(b0&0x07)<<18 | rune(p.utf8Buffer[1]&0x3F)<<12 |
				rune(p.utf8Buffer[2]&0x3F)<<6 | rune(p.utf8Buffer[3]&0x3F)
			return r, 4
		}
	}

	return 0, 0
}

// processCSI processes a complete CSI sequence
func (p *ANSIParserCells) processCSI(finalByte byte) {
	params := p.parseParams(string(p.escapeSeq))

	switch finalByte {
	case 'A': // Cursor up
		n := 1
		if len(params) > 0 && params[0] > 0 {
			n = params[0]
		}
		p.buffer.MoveCursorUp(n)

	case 'B': // Cursor down
		n := 1
		if len(params) > 0 && params[0] > 0 {
			n = params[0]
		}
		p.buffer.MoveCursorDown(n)

	case 'C': // Cursor forward
		n := 1
		if len(params) > 0 && params[0] > 0 {
			n = params[0]
		}
		p.buffer.MoveCursorForward(n)

	case 'D': // Cursor backward
		n := 1
		if len(params) > 0 && params[0] > 0 {
			n = params[0]
		}
		p.buffer.MoveCursorBackward(n)

	case 'E': // Cursor next line
		n := 1
		if len(params) > 0 && params[0] > 0 {
			n = params[0]
		}
		p.buffer.MoveCursorDown(n)
		p.buffer.CarriageReturn()

	case 'F': // Cursor previous line
		n := 1
		if len(params) > 0 && params[0] > 0 {
			n = params[0]
		}
		p.buffer.MoveCursorUp(n)
		p.buffer.CarriageReturn()

	case 'G': // Cursor horizontal absolute
		col := 1
		if len(params) > 0 && params[0] > 0 {
			col = params[0]
		}
		_, row := p.buffer.GetCursorPosition()
		p.buffer.MoveCursor(row+1, col)

	case 'H', 'f': // Cursor position
		row := 1
		col := 1
		if len(params) > 0 && params[0] > 0 {
			row = params[0]
		}
		if len(params) > 1 && params[1] > 0 {
			col = params[1]
		}
		p.buffer.MoveCursor(row, col)

	case 'J': // Erase display
		mode := 0
		if len(params) > 0 {
			mode = params[0]
		}
		switch mode {
		case 0: // Clear from cursor to end
			p.buffer.ClearFromCursorToEnd()
		case 1: // Clear from beginning to cursor
			p.buffer.ClearFromStartToCursor()
		case 2, 3: // Clear entire screen (3 also clears scrollback)
			p.buffer.ClearScreen()
		}

	case 'K': // Erase line
		mode := 0
		if len(params) > 0 {
			mode = params[0]
		}
		switch mode {
		case 0: // Clear from cursor to end of line
			p.buffer.ClearLineFromCursor()
		case 1: // Clear from beginning of line to cursor
			p.buffer.ClearLineToCursor()
		case 2: // Clear entire line
			p.buffer.ClearLine()
		}

	case 'L': // Insert lines
		n := 1
		if len(params) > 0 && params[0] > 0 {
			n = params[0]
		}
		p.buffer.InsertLines(n)

	case 'M': // Delete lines
		n := 1
		if len(params) > 0 && params[0] > 0 {
			n = params[0]
		}
		p.buffer.DeleteLines(n)

	case '@': // Insert characters
		n := 1
		if len(params) > 0 && params[0] > 0 {
			n = params[0]
		}
		p.buffer.InsertChars(n)

	case 'P': // Delete characters
		n := 1
		if len(params) > 0 && params[0] > 0 {
			n = params[0]
		}
		p.buffer.DeleteChars(n)

	case 'd': // Line position absolute
		row := 1
		if len(params) > 0 && params[0] > 0 {
			row = params[0]
		}
		col, _ := p.buffer.GetCursorPosition()
		p.buffer.MoveCursor(row, col+1)

	case 'r': // Set scroll region
		top := 1
		bottom := p.buffer.rows
		if len(params) > 0 && params[0] > 0 {
			top = params[0]
		}
		if len(params) > 1 && params[1] > 0 {
			bottom = params[1]
		}
		p.buffer.SetScrollRegion(top, bottom)

	case 's': // Save cursor position
		p.buffer.SaveCursor()

	case 'u': // Restore cursor position
		p.buffer.RestoreCursor()

	case 'm': // SGR (Select Graphic Rendition) - colors and attributes
		p.processSGR(params)

	case 'h': // Set mode
		if len(p.escapeSeq) > 0 && p.escapeSeq[0] == '?' {
			// Private modes (DEC)
			for _, param := range params {
				switch param {
				case 25:
					// Show cursor
					p.buffer.SetCursorVisible(true)
				case 1049:
					// Use alternate screen buffer
					p.buffer.SaveScreen()
					p.buffer.ClearScreen()
				case 2026:
					// Begin synchronized update
					p.buffer.BeginSynchronizedUpdate()
					if p.debugLogger != nil {
						p.debugLogger("Terminal: Begin synchronized update (ESC[?2026h)")
					}
				}
			}
		}

	case 'l': // Reset mode
		if len(p.escapeSeq) > 0 && p.escapeSeq[0] == '?' {
			// Private modes (DEC)
			for _, param := range params {
				switch param {
				case 25:
					// Hide cursor
					p.buffer.SetCursorVisible(false)
				case 1049:
					// Use normal screen buffer
					p.buffer.RestoreScreen()
				case 2026:
					// End synchronized update and flush
					p.buffer.EndSynchronizedUpdate()
					if p.debugLogger != nil {
						p.debugLogger("Terminal: End synchronized update (ESC[?2026l)")
					}
				}
			}
		}

	case 'n': // Device status report
		if len(params) > 0 && params[0] == 6 {
			// Report cursor position
			col, row := p.buffer.GetCursorPosition()
			response := fmt.Sprintf("\x1b[%d;%dR", row+1, col+1)
			if p.ptyWriter != nil {
				p.ptyWriter([]byte(response))
			}
		}

	case 'c': // Device attributes
		// Primary DA - report terminal type
		// Respond as VT102
		if len(params) == 0 || params[0] == 0 {
			if p.ptyWriter != nil {
				p.ptyWriter([]byte("\x1b[?1;2c"))
			}
		}

	case 'q': // DECSCUSR - Set cursor style
		if len(p.escapeSeq) > 0 && p.escapeSeq[len(p.escapeSeq)-1] == ' ' {
			style := 0
			if len(params) > 0 {
				style = params[0]
			}
			p.buffer.SetCursorStyle(style)
			if p.debugLogger != nil {
				p.debugLogger(fmt.Sprintf("Terminal: DECSCUSR - Set cursor style to %d", style))
			}
		} else {
			if p.debugLogger != nil {
				seq := string(p.escapeSeq)
				p.debugLogger(fmt.Sprintf("Terminal: CSI q without space, seq='%s', ignoring", seq))
			}
		}

	case 'X': // ECH - Erase characters
		n := 1
		if len(params) > 0 && params[0] > 0 {
			n = params[0]
		}
		p.buffer.EraseChars(n)

	default:
		// Unknown CSI sequence
		if p.debugLogger != nil {
			seq := string(p.escapeSeq)
			if seq == "" {
				p.debugLogger(fmt.Sprintf("Terminal: Unrecognized CSI sequence: ESC[%c", finalByte))
			} else {
				p.debugLogger(fmt.Sprintf("Terminal: Unrecognized CSI sequence: ESC[%s%c", seq, finalByte))
			}
		}
	}
}

// processSGR handles Select Graphic Rendition (colors and styles)
func (p *ANSIParserCells) processSGR(params []int) {
	// Handle empty SGR (ESC[m) as reset
	if len(params) == 0 {
		params = []int{0} // Default to reset
	}

	fg := p.buffer.currentFg
	bg := p.buffer.currentBg
	bold := p.buffer.currentBold
	under := p.buffer.currentUnder
	rev := p.buffer.currentRev

	for i := 0; i < len(params); i++ {
		param := params[i]

		switch param {
		case 0: // Reset
			fg = p.buffer.defaultFg
			bg = p.buffer.defaultBg
			bold = false
			under = false
			rev = false

		case 1: // Bold
			bold = true
		case 4: // Underline
			under = true
		case 7: // Reverse
			rev = true
		case 22: // Normal intensity
			bold = false
		case 24: // No underline
			under = false
		case 27: // No reverse
			rev = false

		// Foreground colors
		case 30:
			fg = tcell.ColorBlack
		case 31:
			fg = tcell.ColorRed
		case 32:
			fg = tcell.ColorGreen
		case 33:
			fg = tcell.ColorYellow
		case 34:
			fg = tcell.ColorBlue
		case 35:
			fg = tcell.ColorPurple
		case 36:
			fg = tcell.ColorTeal
		case 37:
			fg = tcell.ColorSilver
		case 39: // Default foreground
			fg = p.buffer.defaultFg

		// Background colors
		case 40:
			bg = tcell.ColorBlack
		case 41:
			bg = tcell.ColorRed
		case 42:
			bg = tcell.ColorGreen
		case 43:
			bg = tcell.ColorYellow
		case 44:
			bg = tcell.ColorBlue
		case 45:
			bg = tcell.ColorPurple
		case 46:
			bg = tcell.ColorTeal
		case 47:
			bg = tcell.ColorSilver
		case 49: // Default background
			bg = p.buffer.defaultBg

		// Bright foreground colors
		case 90:
			fg = tcell.ColorGray
		case 91:
			fg = tcell.ColorRed
		case 92:
			fg = tcell.ColorLime
		case 93:
			fg = tcell.ColorYellow
		case 94:
			fg = tcell.ColorBlue
		case 95:
			fg = tcell.ColorFuchsia
		case 96:
			fg = tcell.ColorAqua
		case 97:
			fg = tcell.ColorWhite

		// Bright background colors
		case 100:
			bg = tcell.ColorGray
		case 101:
			bg = tcell.ColorRed
		case 102:
			bg = tcell.ColorLime
		case 103:
			bg = tcell.ColorYellow
		case 104:
			bg = tcell.ColorBlue
		case 105:
			bg = tcell.ColorFuchsia
		case 106:
			bg = tcell.ColorAqua
		case 107:
			bg = tcell.ColorWhite

		// 256-color support
		case 38:
			if i+2 < len(params) && params[i+1] == 5 {
				// 256-color foreground
				fg = p.ansi256ToTcell(params[i+2])
				i += 2
			} else if i+4 < len(params) && params[i+1] == 2 {
				// RGB color foreground
				r := params[i+2]
				g := params[i+3]
				b := params[i+4]
				fg = tcell.NewRGBColor(int32(r), int32(g), int32(b))
				i += 4
			}

		case 48:
			if i+2 < len(params) && params[i+1] == 5 {
				// 256-color background
				bg = p.ansi256ToTcell(params[i+2])
				i += 2
			} else if i+4 < len(params) && params[i+1] == 2 {
				// RGB color background
				r := params[i+2]
				g := params[i+3]
				b := params[i+4]
				bg = tcell.NewRGBColor(int32(r), int32(g), int32(b))
				i += 4
			}
		}
	}

	// Update buffer attributes
	p.buffer.SetAttributes(fg, bg, bold, under, rev)
}

// parseParams parses CSI parameters
func (p *ANSIParserCells) parseParams(seq string) []int {
	// Remove any trailing spaces (for sequences like "ESC[n q")
	seq = strings.TrimRight(seq, " ")

	// Find where numeric parameters start (after any prefix chars)
	numStart := 0
	for i, ch := range seq {
		if (ch >= '0' && ch <= '9') || ch == ';' {
			numStart = i
			break
		} else if ch != '?' && ch != '!' && ch != '=' && ch != '>' {
			if i > 0 {
				break
			}
			return []int{}
		}
	}

	// Get just the numeric part
	numSeq := seq[numStart:]

	// Remove any trailing non-numeric characters
	for i, ch := range numSeq {
		if ch != ';' && (ch < '0' || ch > '9') {
			numSeq = numSeq[:i]
			break
		}
	}

	if numSeq == "" {
		return []int{}
	}

	parts := strings.Split(numSeq, ";")
	params := make([]int, 0, len(parts))

	for _, part := range parts {
		if part == "" {
			params = append(params, 0)
		} else if val, err := strconv.Atoi(part); err == nil {
			params = append(params, val)
		} else {
			params = append(params, 0)
		}
	}

	return params
}

// processOSC processes Operating System Command sequences
func (p *ANSIParserCells) processOSC() {
	if len(p.escapeSeq) == 0 {
		return
	}

	// Find the command number and semicolon
	cmdEnd := 0
	for i, b := range p.escapeSeq {
		if b == ';' {
			cmdEnd = i
			break
		}
		if b < '0' || b > '9' {
			// Invalid OSC sequence
			return
		}
	}

	if cmdEnd == 0 {
		// No semicolon found, invalid OSC
		return
	}

	// Parse command number
	cmd := 0
	for i := 0; i < cmdEnd; i++ {
		cmd = cmd*10 + int(p.escapeSeq[i]-'0')
	}

	// Get the parameter string (after semicolon)
	param := string(p.escapeSeq[cmdEnd+1:])

	switch cmd {
	case 0: // Set both icon/tab and window title
		p.buffer.SetTabTitle(param)
		if p.debugLogger != nil {
			p.debugLogger(fmt.Sprintf("Terminal: OSC 0 - Set tab and window title: %s", param))
		}

	case 1: // Set icon/tab title
		p.buffer.SetTabTitle(param)
		if p.debugLogger != nil {
			p.debugLogger(fmt.Sprintf("Terminal: OSC 1 - Set tab title: %s", param))
		}

	case 2: // Set just window title
		p.buffer.SetWindowTitle(param)
		if p.debugLogger != nil {
			p.debugLogger(fmt.Sprintf("Terminal: OSC 2 - Set window title: %s", param))
		}

	case 7: // Set current working directory
		p.buffer.SetWorkingDirectory(param)
		if p.debugLogger != nil {
			p.debugLogger(fmt.Sprintf("Terminal: OSC 7 - Set working directory: %s", param))
		}

	case 10: // Set foreground/text color
		if p.debugLogger != nil {
			p.debugLogger(fmt.Sprintf("Terminal: OSC 10 - Set text color: %s", param))
		}

	case 11: // Set background color
		if p.debugLogger != nil {
			p.debugLogger(fmt.Sprintf("Terminal: OSC 11 - Set background color: %s", param))
		}

	case 12: // Set cursor color
		p.buffer.SetCursorColor(param)
		if p.debugLogger != nil {
			p.debugLogger(fmt.Sprintf("Terminal: OSC 12 - Set cursor color: %s", param))
		}

	default:
		if p.debugLogger != nil {
			p.debugLogger(fmt.Sprintf("Terminal: Unhandled OSC %d: %s", cmd, param))
		}
	}
}

// ansi256ToTcell converts 256-color ANSI codes to tcell colors
func (p *ANSIParserCells) ansi256ToTcell(code int) tcell.Color {
	// Standard colors 0-15
	if code < 16 {
		standardColors := []tcell.Color{
			tcell.ColorBlack, tcell.ColorMaroon, tcell.ColorGreen, tcell.ColorOlive,
			tcell.ColorNavy, tcell.ColorPurple, tcell.ColorTeal, tcell.ColorSilver,
			tcell.ColorGray, tcell.ColorRed, tcell.ColorLime, tcell.ColorYellow,
			tcell.ColorBlue, tcell.ColorFuchsia, tcell.ColorAqua, tcell.ColorWhite,
		}
		return standardColors[code]
	}

	// 216-color cube (16-231)
	if code >= 16 && code <= 231 {
		code -= 16
		r := (code / 36) * 51
		g := ((code % 36) / 6) * 51
		b := (code % 6) * 51
		return tcell.NewRGBColor(int32(r), int32(g), int32(b))
	}

	// Grayscale (232-255)
	if code >= 232 && code <= 255 {
		gray := 8 + (code-232)*10
		return tcell.NewRGBColor(int32(gray), int32(gray), int32(gray))
	}

	return tcell.ColorWhite
}
