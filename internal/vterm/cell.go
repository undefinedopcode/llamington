package vterm

import (
	"github.com/gdamore/tcell/v2"
)

// Cell represents a single terminal cell with character and attributes
type Cell struct {
	Rune       rune
	Foreground tcell.Color
	Background tcell.Color
	Bold       bool
	Underline  bool
	Reverse    bool
}

// NewCell creates a new cell with default attributes
func NewCell() Cell {
	return Cell{
		Rune:       ' ',
		Foreground: tcell.ColorLightGray,
		Background: tcell.ColorBlack,
		Bold:       false,
		Underline:  false,
		Reverse:    false,
	}
}

// NewCellWithColors creates a new cell with specific colors
func NewCellWithColors(fg, bg tcell.Color) Cell {
	return Cell{
		Rune:       ' ',
		Foreground: fg,
		Background: bg,
		Bold:       false,
		Underline:  false,
		Reverse:    false,
	}
}

// CellBuffer manages a 2D array of cells
type CellBuffer struct {
	cells        [][]Cell
	cursorX      int
	cursorY      int
	cols         int
	rows         int
	savedX       int
	savedY       int
	scrollTop    int
	scrollBottom int

	// Current attributes for new characters
	currentFg    tcell.Color
	currentBg    tcell.Color
	currentBold  bool
	currentUnder bool
	currentRev   bool

	// Default colors (for reset operations)
	defaultFg tcell.Color
	defaultBg tcell.Color

	// Cursor visibility and style
	cursorVisible bool
	cursorStyle   int    // 0-6 for different cursor styles
	cursorColor   string // Cursor color in hex or named format

	// Alternate screen buffer
	altScreen  [][]Cell
	altCursorX int
	altCursorY int
	usingAlt   bool

	// Scrollback buffer
	scrollback      [][]Cell // Ring buffer for history
	scrollbackSize  int      // Max scrollback lines
	scrollbackHead  int      // Current write position in ring buffer
	scrollbackCount int      // Number of lines in scrollback
	viewportOffset  int      // How far scrolled up (0 = viewing bottom/live)

	// Terminal metadata
	windowTitle      string // Terminal window title
	tabTitle         string // Terminal tab title
	workingDirectory string // Current working directory

	// Title change callback
	onTitleChange func(windowTitle, tabTitle string)

	// Synchronized update support
	syncUpdateMode   bool     // Whether synchronized update is active
	syncUpdateBuffer [][]Cell // Buffer for pending updates during sync mode
}

// NewCellBuffer creates a new cell buffer with optional colors
func NewCellBuffer(cols, rows int, colors ...tcell.Color) *CellBuffer {
	const defaultScrollbackSize = 10000 // Default scrollback lines

	// Default colors
	defaultFg := tcell.ColorLightGray
	defaultBg := tcell.ColorBlack

	// Override with provided colors if any
	if len(colors) > 0 {
		defaultFg = colors[0]
	}
	if len(colors) > 1 {
		defaultBg = colors[1]
	}

	cb := &CellBuffer{
		cols:             cols,
		rows:             rows,
		cells:            make([][]Cell, rows),
		cursorX:          0,
		cursorY:          0,
		scrollTop:        0,
		scrollBottom:     rows - 1,
		currentFg:        defaultFg,
		currentBg:        defaultBg,
		defaultFg:        defaultFg,
		defaultBg:        defaultBg,
		cursorVisible:    true,
		cursorStyle:      0,  // Default: blinking block
		cursorColor:      "", // Default: use terminal default
		usingAlt:         false,
		scrollbackSize:   defaultScrollbackSize,
		scrollback:       make([][]Cell, defaultScrollbackSize),
		scrollbackHead:   0,
		scrollbackCount:  0,
		viewportOffset:   0,
		windowTitle:      "",
		tabTitle:         "",
		workingDirectory: "",
	}

	// Initialize all cells with the default colors
	for i := range cb.cells {
		cb.cells[i] = make([]Cell, cols)
		for j := range cb.cells[i] {
			cb.cells[i][j] = NewCellWithColors(defaultFg, defaultBg)
		}
	}

	return cb
}

// newDefaultCell creates a new cell with the buffer's default colors
func (cb *CellBuffer) newDefaultCell() Cell {
	return Cell{
		Rune:       ' ',
		Foreground: cb.defaultFg,
		Background: cb.defaultBg,
		Bold:       false,
		Underline:  false,
		Reverse:    false,
	}
}

// SetAttributes sets the current attributes for new characters
func (cb *CellBuffer) SetAttributes(fg, bg tcell.Color, bold, underline, reverse bool) {
	cb.currentFg = fg
	cb.currentBg = bg
	cb.currentBold = bold
	cb.currentUnder = underline
	cb.currentRev = reverse
}

// WriteRune writes a rune at the current cursor position with current attributes
func (cb *CellBuffer) WriteRune(r rune) {
	// Auto-scroll to bottom when new output arrives while scrolled up
	if cb.IsScrolledUp() {
		cb.ResetScroll()
	}

	// Handle special characters
	switch r {
	case '\n':
		cb.LineFeed()
		return
	case '\r':
		cb.CarriageReturn()
		return
	case '\b':
		cb.Backspace()
		return
	case '\t':
		// Move to next tab stop (every 8 columns)
		nextTab := ((cb.cursorX / 8) + 1) * 8
		if nextTab >= cb.cols {
			nextTab = cb.cols - 1
		}
		for cb.cursorX < nextTab {
			cb.WriteRune(' ')
		}
		return
	}

	// Handle deferred wrap - if cursor is past the end of line from previous write
	if cb.cursorX >= cb.cols {
		cb.cursorX = 0
		cb.LineFeed()
	}

	// Ensure cursor is within bounds
	if cb.cursorY >= cb.rows || cb.cursorX >= cb.cols {
		return
	}

	// Set the cell
	cb.cells[cb.cursorY][cb.cursorX] = Cell{
		Rune:       r,
		Foreground: cb.currentFg,
		Background: cb.currentBg,
		Bold:       cb.currentBold,
		Underline:  cb.currentUnder,
		Reverse:    cb.currentRev,
	}

	// Move cursor forward
	cb.cursorX++
	// Note: We don't wrap immediately when reaching the end of line.
	// The wrap happens on the next character write (deferred wrap).
	// This matches the behavior of most terminals.
}

// MoveCursor moves the cursor to the specified position (1-based)
func (cb *CellBuffer) MoveCursor(row, col int) {
	// Convert from 1-based to 0-based
	row--
	col--

	// Clamp to buffer bounds
	if row < 0 {
		row = 0
	}
	if row >= cb.rows {
		row = cb.rows - 1
	}
	if col < 0 {
		col = 0
	}
	if col >= cb.cols {
		col = cb.cols - 1
	}

	cb.cursorY = row
	cb.cursorX = col
}

// MoveCursorUp moves the cursor up n lines
func (cb *CellBuffer) MoveCursorUp(n int) {
	cb.cursorY -= n
	if cb.cursorY < 0 {
		cb.cursorY = 0
	}
}

// MoveCursorDown moves the cursor down n lines
func (cb *CellBuffer) MoveCursorDown(n int) {
	cb.cursorY += n
	if cb.cursorY >= cb.rows {
		cb.cursorY = cb.rows - 1
	}
}

// MoveCursorForward moves the cursor forward n columns
func (cb *CellBuffer) MoveCursorForward(n int) {
	cb.cursorX += n
	if cb.cursorX >= cb.cols {
		cb.cursorX = cb.cols - 1
	}
}

// MoveCursorBackward moves the cursor backward n columns
func (cb *CellBuffer) MoveCursorBackward(n int) {
	cb.cursorX -= n
	if cb.cursorX < 0 {
		cb.cursorX = 0
	}
}

// LineFeed moves cursor down one line, scrolling if necessary
func (cb *CellBuffer) LineFeed() {
	cb.cursorY++
	if cb.cursorY > cb.scrollBottom {
		cb.ScrollUp()
		cb.cursorY = cb.scrollBottom
	}
}

// CarriageReturn moves cursor to beginning of line
func (cb *CellBuffer) CarriageReturn() {
	cb.cursorX = 0
}

// Backspace moves cursor back one position
func (cb *CellBuffer) Backspace() {
	if cb.cursorX > 0 {
		cb.cursorX--
	}
}

// ClearScreen clears the entire screen
func (cb *CellBuffer) ClearScreen() {
	for i := range cb.cells {
		for j := range cb.cells[i] {
			cb.cells[i][j] = cb.newDefaultCell()
		}
	}
	cb.cursorX = 0
	cb.cursorY = 0
}

// ClearFromCursorToEnd clears from cursor to end of screen
func (cb *CellBuffer) ClearFromCursorToEnd() {
	// Clear rest of current line
	for x := cb.cursorX; x < cb.cols; x++ {
		cb.cells[cb.cursorY][x] = cb.newDefaultCell()
	}

	// Clear lines below
	for y := cb.cursorY + 1; y < cb.rows; y++ {
		for x := 0; x < cb.cols; x++ {
			cb.cells[y][x] = cb.newDefaultCell()
		}
	}
}

// ClearFromStartToCursor clears from start of screen to cursor
func (cb *CellBuffer) ClearFromStartToCursor() {
	// Clear lines above
	for y := 0; y < cb.cursorY; y++ {
		for x := 0; x < cb.cols; x++ {
			cb.cells[y][x] = cb.newDefaultCell()
		}
	}

	// Clear start of current line
	for x := 0; x <= cb.cursorX && x < cb.cols; x++ {
		cb.cells[cb.cursorY][x] = cb.newDefaultCell()
	}
}

// ClearLine clears the current line
func (cb *CellBuffer) ClearLine() {
	for x := 0; x < cb.cols; x++ {
		cb.cells[cb.cursorY][x] = cb.newDefaultCell()
	}
}

// ClearLineFromCursor clears from cursor to end of line
func (cb *CellBuffer) ClearLineFromCursor() {
	for x := cb.cursorX; x < cb.cols; x++ {
		cb.cells[cb.cursorY][x] = cb.newDefaultCell()
	}
}

// ClearLineToCursor clears from start of line to cursor
func (cb *CellBuffer) ClearLineToCursor() {
	for x := 0; x <= cb.cursorX && x < cb.cols; x++ {
		cb.cells[cb.cursorY][x] = cb.newDefaultCell()
	}
}

// ScrollUp scrolls the content up by one line
func (cb *CellBuffer) ScrollUp() {
	// Move lines up within scroll region
	if cb.scrollTop < cb.scrollBottom {
		// Save the top line to scrollback before it's lost
		cb.AddToScrollback(cb.cells[cb.scrollTop])

		// Copy lines up
		for y := cb.scrollTop; y < cb.scrollBottom; y++ {
			cb.cells[y] = cb.cells[y+1]
		}
		// Clear the bottom line
		cb.cells[cb.scrollBottom] = make([]Cell, cb.cols)
		for x := 0; x < cb.cols; x++ {
			cb.cells[cb.scrollBottom][x] = cb.newDefaultCell()
		}

		// If we're scrolled up, we need to adjust offset to maintain view position
		if cb.viewportOffset > 0 {
			cb.viewportOffset++
		}
	}
}

// ScrollDown scrolls the content down by one line
func (cb *CellBuffer) ScrollDown() {
	// Move lines down within scroll region
	if cb.scrollTop < cb.scrollBottom {
		// Copy lines down
		for y := cb.scrollBottom; y > cb.scrollTop; y-- {
			cb.cells[y] = cb.cells[y-1]
		}
		// Clear the top line
		cb.cells[cb.scrollTop] = make([]Cell, cb.cols)
		for x := 0; x < cb.cols; x++ {
			cb.cells[cb.scrollTop][x] = cb.newDefaultCell()
		}
	}
}

// SaveCursor saves the current cursor position
func (cb *CellBuffer) SaveCursor() {
	cb.savedX = cb.cursorX
	cb.savedY = cb.cursorY
}

// RestoreCursor restores the saved cursor position
func (cb *CellBuffer) RestoreCursor() {
	cb.cursorX = cb.savedX
	cb.cursorY = cb.savedY
}

// SetScrollRegion sets the scroll region
func (cb *CellBuffer) SetScrollRegion(top, bottom int) {
	// Convert from 1-based to 0-based
	top--
	bottom--

	if top < 0 {
		top = 0
	}
	if bottom >= cb.rows {
		bottom = cb.rows - 1
	}
	if top <= bottom {
		cb.scrollTop = top
		cb.scrollBottom = bottom
	}
}

// InsertLines inserts n blank lines at cursor position
func (cb *CellBuffer) InsertLines(n int) {
	if cb.cursorY < cb.scrollBottom {
		for i := 0; i < n && cb.cursorY+i <= cb.scrollBottom; i++ {
			// Shift lines down
			for y := cb.scrollBottom; y > cb.cursorY; y-- {
				cb.cells[y] = cb.cells[y-1]
			}
			// Clear the inserted line
			cb.cells[cb.cursorY] = make([]Cell, cb.cols)
			for x := 0; x < cb.cols; x++ {
				cb.cells[cb.cursorY][x] = cb.newDefaultCell()
			}
		}
	}
}

// DeleteLines deletes n lines at cursor position
func (cb *CellBuffer) DeleteLines(n int) {
	if cb.cursorY <= cb.scrollBottom {
		for i := 0; i < n && cb.cursorY <= cb.scrollBottom; i++ {
			// Shift lines up
			for y := cb.cursorY; y < cb.scrollBottom; y++ {
				cb.cells[y] = cb.cells[y+1]
			}
			// Clear the bottom line
			cb.cells[cb.scrollBottom] = make([]Cell, cb.cols)
			for x := 0; x < cb.cols; x++ {
				cb.cells[cb.scrollBottom][x] = cb.newDefaultCell()
			}
		}
	}
}

// GetCursorPosition returns the current cursor position (0-based)
func (cb *CellBuffer) GetCursorPosition() (x, y int) {
	return cb.cursorX, cb.cursorY
}

// GetCell returns the cell at the specified position
func (cb *CellBuffer) GetCell(x, y int) Cell {
	if y >= 0 && y < cb.rows && x >= 0 && x < cb.cols {
		return cb.cells[y][x]
	}
	return cb.newDefaultCell()
}

// Resize resizes the buffer
func (cb *CellBuffer) Resize(cols, rows int) {
	newCells := make([][]Cell, rows)

	// Copy existing cells
	for y := 0; y < rows; y++ {
		newCells[y] = make([]Cell, cols)
		for x := 0; x < cols; x++ {
			if y < len(cb.cells) && x < len(cb.cells[y]) {
				newCells[y][x] = cb.cells[y][x]
			} else {
				newCells[y][x] = cb.newDefaultCell()
			}
		}
	}

	cb.cells = newCells
	cb.cols = cols
	cb.rows = rows

	// Adjust cursor position
	if cb.cursorY >= rows {
		cb.cursorY = rows - 1
	}
	if cb.cursorX >= cols {
		cb.cursorX = cols - 1
	}

	// Adjust scroll region
	cb.scrollBottom = rows - 1
	if cb.scrollTop >= rows {
		cb.scrollTop = rows - 1
	}
}

// SetCursorVisible sets cursor visibility
func (cb *CellBuffer) SetCursorVisible(visible bool) {
	cb.cursorVisible = visible
}

// IsCursorVisible returns cursor visibility
func (cb *CellBuffer) IsCursorVisible() bool {
	return cb.cursorVisible
}

// SaveScreen switches to alternate screen buffer
func (cb *CellBuffer) SaveScreen() {
	if !cb.usingAlt {
		// Save current screen
		cb.altScreen = make([][]Cell, cb.rows)
		for i := range cb.cells {
			cb.altScreen[i] = make([]Cell, cb.cols)
			copy(cb.altScreen[i], cb.cells[i])
		}
		cb.altCursorX = cb.cursorX
		cb.altCursorY = cb.cursorY

		// Clear main screen for alternate buffer
		cb.ClearScreen()
		cb.cursorX = 0
		cb.cursorY = 0
		cb.usingAlt = true
	}
}

// RestoreScreen switches back to main screen buffer
func (cb *CellBuffer) RestoreScreen() {
	if cb.usingAlt && cb.altScreen != nil {
		// Restore saved screen
		cb.cells = cb.altScreen
		cb.cursorX = cb.altCursorX
		cb.cursorY = cb.altCursorY
		cb.altScreen = nil
		cb.usingAlt = false
	}
}

// InsertChars inserts n blank characters at cursor position
func (cb *CellBuffer) InsertChars(n int) {
	if cb.cursorY >= 0 && cb.cursorY < cb.rows {
		row := cb.cells[cb.cursorY]
		// Shift characters to the right
		for i := cb.cols - 1; i >= cb.cursorX+n && i >= n; i-- {
			if i-n >= 0 && i-n < cb.cols {
				row[i] = row[i-n]
			}
		}
		// Insert blank characters
		for i := 0; i < n && cb.cursorX+i < cb.cols; i++ {
			row[cb.cursorX+i] = cb.newDefaultCell()
		}
	}
}

// DeleteChars deletes n characters at cursor position
func (cb *CellBuffer) DeleteChars(n int) {
	if cb.cursorY >= 0 && cb.cursorY < cb.rows {
		row := cb.cells[cb.cursorY]
		// Shift characters to the left
		for i := cb.cursorX; i < cb.cols-n; i++ {
			if i+n < cb.cols {
				row[i] = row[i+n]
			}
		}
		// Fill the end with blank characters
		for i := cb.cols - n; i < cb.cols; i++ {
			if i >= 0 {
				row[i] = cb.newDefaultCell()
			}
		}
	}
}

// AddToScrollback adds a line to the scrollback buffer
func (cb *CellBuffer) AddToScrollback(line []Cell) {
	// Don't add to scrollback when using alternate screen (like vim)
	if cb.usingAlt {
		return
	}

	// Copy the line to scrollback
	cb.scrollback[cb.scrollbackHead] = make([]Cell, len(line))
	copy(cb.scrollback[cb.scrollbackHead], line)

	// Update ring buffer position
	cb.scrollbackHead = (cb.scrollbackHead + 1) % cb.scrollbackSize

	// Update count (up to max size)
	if cb.scrollbackCount < cb.scrollbackSize {
		cb.scrollbackCount++
	}
}

// ScrollViewport scrolls the viewport up (positive) or down (negative)
func (cb *CellBuffer) ScrollViewport(delta int) {
	newOffset := cb.viewportOffset + delta

	// Clamp to valid range
	maxOffset := cb.scrollbackCount
	if newOffset < 0 {
		newOffset = 0
	} else if newOffset > maxOffset {
		newOffset = maxOffset
	}

	cb.viewportOffset = newOffset
}

// IsScrolledUp returns true if the viewport is scrolled up from bottom
func (cb *CellBuffer) IsScrolledUp() bool {
	return cb.viewportOffset > 0
}

// ResetScroll returns viewport to bottom (live view)
func (cb *CellBuffer) ResetScroll() {
	cb.viewportOffset = 0
}

// GetScrollbackCount returns the number of lines in scrollback
func (cb *CellBuffer) GetScrollbackCount() int {
	return cb.scrollbackCount
}

// GetViewportOffset returns the current viewport offset (how far scrolled up)
func (cb *CellBuffer) GetViewportOffset() int {
	return cb.viewportOffset
}

// GetLine returns a specific line from the buffer (including scrollback)
// The row parameter is in absolute buffer coordinates where 0 is the oldest scrollback line
func (cb *CellBuffer) GetLine(row int) []Cell {
	// If row is in scrollback range
	if row < cb.scrollbackCount {
		// Calculate position in scrollback ring buffer
		idx := (cb.scrollbackHead - cb.scrollbackCount + row) % cb.scrollbackSize
		if idx < 0 {
			idx += cb.scrollbackSize
		}
		if idx >= 0 && idx < cb.scrollbackSize && cb.scrollback[idx] != nil {
			return cb.scrollback[idx]
		}
		return nil
	}

	// Row is in current buffer
	bufferRow := row - cb.scrollbackCount
	if bufferRow >= 0 && bufferRow < len(cb.cells) {
		return cb.cells[bufferRow]
	}

	return nil
}

// GetVisibleLines returns the lines that should be displayed
func (cb *CellBuffer) GetVisibleLines() [][]Cell {
	if cb.viewportOffset == 0 {
		// Normal view - just return current buffer
		return cb.cells
	}

	// Scrolled up - need to show mix of scrollback and current buffer
	visible := make([][]Cell, cb.rows)

	// Calculate how many lines from scrollback vs current buffer
	scrollbackLinesToShow := cb.viewportOffset
	if scrollbackLinesToShow > cb.rows {
		scrollbackLinesToShow = cb.rows
	}

	// Copy lines from scrollback
	for i := 0; i < scrollbackLinesToShow && i < cb.rows; i++ {
		// Calculate position in scrollback ring buffer
		idx := cb.scrollbackHead - cb.viewportOffset + i
		if idx < 0 {
			idx += cb.scrollbackSize
		}
		if idx >= 0 && idx < cb.scrollbackSize && cb.scrollback[idx] != nil {
			visible[i] = cb.scrollback[idx]
		} else {
			// Empty line if no scrollback data
			visible[i] = make([]Cell, cb.cols)
			for j := range visible[i] {
				visible[i][j] = cb.newDefaultCell()
			}
		}
	}

	// Fill remaining with current buffer lines
	for i := scrollbackLinesToShow; i < cb.rows; i++ {
		bufferRow := i - scrollbackLinesToShow
		if bufferRow < len(cb.cells) {
			visible[i] = cb.cells[bufferRow]
		}
	}

	return visible
}

// EraseChars erases n characters starting from cursor position without moving cursor
func (cb *CellBuffer) EraseChars(n int) {
	if cb.cursorY >= cb.rows {
		return
	}

	for i := 0; i < n && cb.cursorX+i < cb.cols; i++ {
		cb.cells[cb.cursorY][cb.cursorX+i] = Cell{
			Rune:       ' ',
			Foreground: cb.currentFg,
			Background: cb.currentBg,
			Bold:       false,
			Underline:  false,
			Reverse:    false,
		}
	}
}

// SetCursorStyle sets the cursor display style
// 0, 1 = Blinking block
// 2 = Steady block
// 3 = Blinking underline
// 4 = Steady underline
// 5 = Blinking bar
// 6 = Steady bar
func (cb *CellBuffer) SetCursorStyle(style int) {
	cb.cursorStyle = style
}

// SetWindowTitle sets the terminal window title
func (cb *CellBuffer) SetWindowTitle(title string) {
	cb.windowTitle = title
	if cb.onTitleChange != nil {
		cb.onTitleChange(title, cb.tabTitle)
	}
}

// SetTabTitle sets the terminal tab title
func (cb *CellBuffer) SetTabTitle(title string) {
	cb.tabTitle = title
	if cb.onTitleChange != nil {
		cb.onTitleChange(cb.windowTitle, title)
	}
}

// SetWorkingDirectory sets the current working directory
func (cb *CellBuffer) SetWorkingDirectory(dir string) {
	cb.workingDirectory = dir
}

// SetCursorColor sets the cursor color
func (cb *CellBuffer) SetCursorColor(color string) {
	cb.cursorColor = color
}

// SetDefaultColors updates the default foreground and background colors
func (cb *CellBuffer) SetDefaultColors(fg, bg tcell.Color) {
	cb.defaultFg = fg
	cb.defaultBg = bg
	// Also update current colors if they match the old defaults
	cb.currentFg = fg
	cb.currentBg = bg
}

// GetCursorStyle returns the current cursor style
func (cb *CellBuffer) GetCursorStyle() int {
	return cb.cursorStyle
}

// GetWindowTitle returns the current window title
func (cb *CellBuffer) GetWindowTitle() string {
	return cb.windowTitle
}

// GetTabTitle returns the current tab title
func (cb *CellBuffer) GetTabTitle() string {
	return cb.tabTitle
}

// SetOnTitleChange sets the callback for title changes
func (cb *CellBuffer) SetOnTitleChange(callback func(windowTitle, tabTitle string)) {
	cb.onTitleChange = callback
}

// GetWorkingDirectory returns the current working directory
func (cb *CellBuffer) GetWorkingDirectory() string {
	return cb.workingDirectory
}

// GetCursorColor returns the cursor color
func (cb *CellBuffer) GetCursorColor() string {
	return cb.cursorColor
}

// BeginSynchronizedUpdate starts synchronized update mode
// During this mode, all updates are buffered and not displayed
func (cb *CellBuffer) BeginSynchronizedUpdate() {
	if !cb.syncUpdateMode {
		cb.syncUpdateMode = true
	}
}

// EndSynchronizedUpdate ends synchronized update mode and flushes updates
// All buffered changes are applied atomically to avoid flicker
func (cb *CellBuffer) EndSynchronizedUpdate() {
	if cb.syncUpdateMode {
		cb.syncUpdateMode = false
		cb.syncUpdateBuffer = nil
	}
}

// IsSynchronizedUpdateMode returns whether synchronized update mode is active
func (cb *CellBuffer) IsSynchronizedUpdateMode() bool {
	return cb.syncUpdateMode
}
