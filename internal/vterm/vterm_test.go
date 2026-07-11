package vterm

import (
	"strings"
	"testing"
	"time"
)

// --- Unit tests (no PTY) ---

func TestCellBuffer_WriteAndRead(t *testing.T) {
	cb := NewCellBuffer(10, 5)

	cb.WriteRune('H')
	cb.WriteRune('i')

	c := cb.GetCell(0, 0)
	if c.Rune != 'H' {
		t.Fatalf("expected 'H', got %q", c.Rune)
	}
	c = cb.GetCell(1, 0)
	if c.Rune != 'i' {
		t.Fatalf("expected 'i', got %q", c.Rune)
	}
}

func TestCellBuffer_LineFeedAndScroll(t *testing.T) {
	cb := NewCellBuffer(5, 3)

	// Fill 3 rows + trigger scroll
	cb.WriteRune('A')
	cb.LineFeed()
	cb.CarriageReturn()
	cb.WriteRune('B')
	cb.LineFeed()
	cb.CarriageReturn()
	cb.WriteRune('C')
	cb.LineFeed() // triggers scroll: A scrolls off, B→row0, C→row1, row2 clear
	cb.CarriageReturn()
	cb.WriteRune('D')

	// After scroll: row0='B', row1='C', row2='D'
	if cb.GetCell(0, 0).Rune != 'B' {
		t.Fatalf("expected 'B' on row 0, got %q", cb.GetCell(0, 0).Rune)
	}
	if cb.GetCell(0, 1).Rune != 'C' {
		t.Fatalf("expected 'C' on row 1, got %q", cb.GetCell(0, 1).Rune)
	}
	if cb.GetCell(0, 2).Rune != 'D' {
		t.Fatalf("expected 'D' on row 2, got %q", cb.GetCell(0, 2).Rune)
	}
}

func TestCellBuffer_ClearScreen(t *testing.T) {
	cb := NewCellBuffer(5, 3)
	cb.WriteRune('X')
	cb.ClearScreen()

	if cb.GetCell(0, 0).Rune != ' ' {
		t.Fatalf("expected space after clear, got %q", cb.GetCell(0, 0).Rune)
	}
	x, y := cb.GetCursorPosition()
	if x != 0 || y != 0 {
		t.Fatalf("expected cursor at 0,0 after clear, got %d,%d", x, y)
	}
}

func TestCellBuffer_Resize(t *testing.T) {
	cb := NewCellBuffer(5, 3)
	cb.WriteRune('A')
	cb.Resize(10, 6)

	if cb.cols != 10 || cb.rows != 6 {
		t.Fatalf("expected 10x6, got %dx%d", cb.cols, cb.rows)
	}
	if cb.GetCell(0, 0).Rune != 'A' {
		t.Fatalf("expected 'A' preserved after resize, got %q", cb.GetCell(0, 0).Rune)
	}
}

func TestCellBuffer_AlternateScreen(t *testing.T) {
	cb := NewCellBuffer(5, 3)
	cb.WriteRune('M')

	cb.SaveScreen()
	// After save, screen should be cleared and we're on alt
	if !cb.usingAlt {
		t.Fatal("expected usingAlt=true after SaveScreen")
	}
	if cb.GetCell(0, 0).Rune != ' ' {
		t.Fatalf("expected cleared screen on alt, got %q", cb.GetCell(0, 0).Rune)
	}

	cb.WriteRune('Z')
	cb.RestoreScreen()

	if cb.usingAlt {
		t.Fatal("expected usingAlt=false after RestoreScreen")
	}
	if cb.GetCell(0, 0).Rune != 'M' {
		t.Fatalf("expected 'M' restored, got %q", cb.GetCell(0, 0).Rune)
	}
}

// --- ANSI parser tests ---

func TestANSIParser_PlainText(t *testing.T) {
	cb := NewCellBuffer(20, 5)
	parser := NewANSIParserCells(cb)

	parser.Process([]byte("Hello"))

	for i, expected := range "Hello" {
		got := cb.GetCell(i, 0).Rune
		if got != expected {
			t.Fatalf("position %d: expected %q, got %q", i, expected, got)
		}
	}
}

func TestANSIParser_CursorMovement(t *testing.T) {
	cb := NewCellBuffer(20, 5)
	parser := NewANSIParserCells(cb)

	// Move cursor to row 2, col 3
	parser.Process([]byte("\x1b[2;3H"))

	x, y := cb.GetCursorPosition()
	// 1-based to 0-based: row=1, col=2
	if x != 2 || y != 1 {
		t.Fatalf("expected cursor at 2,1, got %d,%d", x, y)
	}
}

func TestANSIParser_ClearSequences(t *testing.T) {
	cb := NewCellBuffer(10, 3)
	parser := NewANSIParserCells(cb)

	parser.Process([]byte("ABCDEFGHIJ"))
	// Cursor wraps, now at col 0, row 1 (deferred wrap triggered by 'J' exceeding col 9)
	// Actually: cols=10, so A-J fill row 0, cursor is at col=10 (past end, deferred)

	// Clear screen
	parser.Process([]byte("\x1b[2J"))

	if cb.GetCell(0, 0).Rune != ' ' {
		t.Fatalf("expected cleared screen, got %q", cb.GetCell(0, 0).Rune)
	}
}

func TestANSIParser_SGRColors(t *testing.T) {
	cb := NewCellBuffer(20, 5)
	parser := NewANSIParserCells(cb)

	// Set bold + red foreground
	parser.Process([]byte("\x1b[1;31mX\x1b[0m"))

	cell := cb.GetCell(0, 0)
	if cell.Rune != 'X' {
		t.Fatalf("expected 'X', got %q", cell.Rune)
	}
	if !cell.Bold {
		t.Fatal("expected bold=true")
	}
}

func TestANSIParser_UTF8(t *testing.T) {
	cb := NewCellBuffer(20, 5)
	parser := NewANSIParserCells(cb)

	parser.Process([]byte("café"))

	expected := []rune{'c', 'a', 'f', 'é'}
	for i, exp := range expected {
		got := cb.GetCell(i, 0).Rune
		if got != exp {
			t.Fatalf("position %d: expected %q, got %q", i, exp, got)
		}
	}
}

func TestANSIParser_EraseInLine(t *testing.T) {
	cb := NewCellBuffer(10, 3)
	parser := NewANSIParserCells(cb)

	parser.Process([]byte("ABCDEFGHIJ"))
	// Move to column 5 (1-based col 6)
	parser.Process([]byte("\x1b[1;6H"))
	// Clear from cursor to end of line
	parser.Process([]byte("\x1b[K"))

	// First 5 chars should remain
	for i, exp := range "ABCDE" {
		got := cb.GetCell(i, 0).Rune
		if got != exp {
			t.Fatalf("position %d: expected %q, got %q", i, exp, got)
		}
	}
	// Position 5 onward should be blank
	for i := 5; i < 10; i++ {
		got := cb.GetCell(i, 0).Rune
		if got != ' ' {
			t.Fatalf("position %d: expected space, got %q", i, got)
		}
	}
}

// --- Snapshot tests ---

func TestSnapshot_PlainText(t *testing.T) {
	cb := NewCellBuffer(20, 5)
	parser := NewANSIParserCells(cb)

	parser.Process([]byte("Hello\r\nWorld"))

	vt := &VTerm{
		cellBuffer: cb,
		ansiParser: parser,
		rows:       5,
		cols:       20,
		done:       make(chan struct{}),
	}

	snap := vt.Snapshot()
	if !strings.Contains(snap, "Hello") {
		t.Fatalf("snapshot should contain 'Hello', got: %q", snap)
	}
	if !strings.Contains(snap, "World") {
		t.Fatalf("snapshot should contain 'World', got: %q", snap)
	}
}

func TestSnapshot_ANSIStripped(t *testing.T) {
	cb := NewCellBuffer(20, 5)
	parser := NewANSIParserCells(cb)

	// Write colored text
	parser.Process([]byte("\x1b[31mRed\x1b[0m Normal"))

	vt := &VTerm{
		cellBuffer: cb,
		ansiParser: parser,
		rows:       5,
		cols:       20,
		done:       make(chan struct{}),
	}

	snap := vt.Snapshot()
	if !strings.HasPrefix(snap, "Red Normal") {
		t.Fatalf("snapshot should be 'Red Normal', got: %q", snap)
	}
	// Should not contain escape sequences
	if strings.Contains(snap, "\x1b") {
		t.Fatal("snapshot should not contain escape sequences")
	}
}

func TestSnapshot_TrailingWhitespaceTrimmed(t *testing.T) {
	cb := NewCellBuffer(20, 5)
	parser := NewANSIParserCells(cb)

	parser.Process([]byte("Hi"))

	vt := &VTerm{
		cellBuffer: cb,
		ansiParser: parser,
		rows:       5,
		cols:       20,
		done:       make(chan struct{}),
	}

	snap := vt.Snapshot()
	// Should not have trailing spaces or empty lines
	if strings.HasSuffix(snap, " ") {
		t.Fatal("snapshot should not have trailing spaces")
	}
	if strings.HasSuffix(snap, "\n") {
		t.Fatal("snapshot should not have trailing newlines")
	}
	if snap != "Hi" {
		t.Fatalf("expected 'Hi', got %q", snap)
	}
}

// --- Integration tests (require PTY) ---

func TestVTerm_EchoHello(t *testing.T) {
	vt, err := New("echo", []string{"hello"})
	if err != nil {
		t.Fatalf("failed to create vterm: %v", err)
	}
	defer vt.Close()

	select {
	case <-vt.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for process to exit")
	}

	snap := vt.Snapshot()
	if !strings.Contains(snap, "hello") {
		t.Fatalf("snapshot should contain 'hello', got: %q", snap)
	}

	code := vt.ExitCode()
	if code == nil {
		t.Fatal("exit code should not be nil")
	}
	if *code != 0 {
		t.Fatalf("expected exit code 0, got %d", *code)
	}
}

func TestVTerm_ExitCode(t *testing.T) {
	vt, err := New("bash", []string{"-c", "exit 42"})
	if err != nil {
		t.Fatalf("failed to create vterm: %v", err)
	}
	defer vt.Close()

	select {
	case <-vt.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for process to exit")
	}

	code := vt.ExitCode()
	if code == nil {
		t.Fatal("exit code should not be nil")
	}
	if *code != 42 {
		t.Fatalf("expected exit code 42, got %d", *code)
	}
}

func TestVTerm_IsRunning(t *testing.T) {
	vt, err := New("sleep", []string{"10"})
	if err != nil {
		t.Fatalf("failed to create vterm: %v", err)
	}

	if !vt.IsRunning() {
		t.Fatal("expected IsRunning=true")
	}

	vt.Kill()
	select {
	case <-vt.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for process to die")
	}

	if vt.IsRunning() {
		t.Fatal("expected IsRunning=false after kill")
	}

	vt.Close()
}

func TestVTerm_WithSize(t *testing.T) {
	vt, err := New("echo", []string{"test"}, WithSize(40, 12))
	if err != nil {
		t.Fatalf("failed to create vterm: %v", err)
	}
	defer vt.Close()

	if vt.cols != 40 || vt.rows != 12 {
		t.Fatalf("expected 40x12, got %dx%d", vt.cols, vt.rows)
	}

	<-vt.Done()
}

func TestVTerm_WithCWD(t *testing.T) {
	vt, err := New("pwd", nil, WithCWD("/tmp"))
	if err != nil {
		t.Fatalf("failed to create vterm: %v", err)
	}
	defer vt.Close()

	<-vt.Done()

	snap := vt.Snapshot()
	// /tmp may resolve to /private/tmp on macOS
	if !strings.Contains(snap, "tmp") {
		t.Fatalf("expected output to contain 'tmp', got: %q", snap)
	}
}

// TestClose_TimeoutDoesNotBlockForever exercises the Close() timeout safety
// net: if the reaper never closes vt.done (a process that never reaps), Close()
// must still return within closeTimeout rather than blocking forever.
func TestClose_TimeoutDoesNotBlockForever(t *testing.T) {
	// done is deliberately never closed; cmd is nil so killLocked is a no-op.
	vt := &VTerm{done: make(chan struct{})}

	start := time.Now()
	returned := make(chan struct{})
	go func() {
		vt.Close()
		close(returned)
	}()

	select {
	case <-returned:
	case <-time.After(closeTimeout + 3*time.Second):
		t.Fatal("Close() blocked well past the timeout")
	}

	if elapsed := time.Since(start); elapsed < closeTimeout {
		t.Fatalf("Close() returned in %v, before the %v timeout — timeout path not exercised", elapsed, closeTimeout)
	}
}

func TestVTerm_CloseCleanup(t *testing.T) {
	vt, err := New("sleep", []string{"60"})
	if err != nil {
		t.Fatalf("failed to create vterm: %v", err)
	}

	// Close should kill and wait
	done := make(chan struct{})
	go func() {
		vt.Close()
		close(done)
	}()

	select {
	case <-done:
		// OK
	case <-time.After(5 * time.Second):
		t.Fatal("Close() did not return in time")
	}
}
