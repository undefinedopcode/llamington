package vterm

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
)

// closeTimeout bounds how long Close() waits for the process to reap after the
// process group is killed, so a wedged (e.g. uninterruptible-sleep) child can
// never block the caller forever.
const closeTimeout = 5 * time.Second

// VTerm provides headless PTY + ANSI terminal emulation.
type VTerm struct {
	cellBuffer *CellBuffer
	ansiParser *ANSIParserCells
	ptmx       *os.File
	cmd        *exec.Cmd
	rows, cols int
	running    bool
	exitCode   *int
	done       chan struct{}
	mu         sync.Mutex
	resizeMu   sync.Mutex
}

// Option configures a VTerm.
type Option func(*config)

type config struct {
	cols        int
	rows        int
	cwd         string
	env         map[string]string
	debugLogger func(string)
}

// WithSize sets the terminal dimensions (default 80x24).
func WithSize(cols, rows int) Option {
	return func(c *config) {
		c.cols = cols
		c.rows = rows
	}
}

// WithCWD sets the working directory for the process.
func WithCWD(dir string) Option {
	return func(c *config) {
		c.cwd = dir
	}
}

// WithEnv sets additional environment variables.
func WithEnv(env map[string]string) Option {
	return func(c *config) {
		c.env = env
	}
}

// WithDebugLogger sets a debug logging callback.
func WithDebugLogger(fn func(string)) Option {
	return func(c *config) {
		c.debugLogger = fn
	}
}

// New creates a new VTerm, starts the command in a PTY, and begins reading output.
func New(command string, args []string, opts ...Option) (*VTerm, error) {
	cfg := &config{
		cols: 80,
		rows: 24,
	}
	for _, opt := range opts {
		opt(cfg)
	}

	cellBuffer := NewCellBuffer(cfg.cols, cfg.rows)
	ansiParser := NewANSIParserCells(cellBuffer)

	if cfg.debugLogger != nil {
		ansiParser.SetDebugLogger(cfg.debugLogger)
	}

	cmd := exec.Command(command, args...)

	// Build environment
	env := os.Environ()
	env = append(env,
		"TERM=xterm-256color",
		fmt.Sprintf("LINES=%d", cfg.rows),
		fmt.Sprintf("COLUMNS=%d", cfg.cols),
	)
	for k, v := range cfg.env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env

	if cfg.cwd != "" {
		cmd.Dir = cfg.cwd
	}

	// Start via PTY
	ptmx, err := pty.Start(cmd)
	if err != nil {
		return nil, fmt.Errorf("failed to start PTY: %w", err)
	}

	if err := pty.Setsize(ptmx, &pty.Winsize{
		Rows: uint16(cfg.rows),
		Cols: uint16(cfg.cols),
	}); err != nil {
		ptmx.Close()
		cmd.Process.Kill()
		cmd.Wait()
		return nil, fmt.Errorf("failed to set PTY size: %w", err)
	}

	vt := &VTerm{
		cellBuffer: cellBuffer,
		ansiParser: ansiParser,
		ptmx:       ptmx,
		cmd:        cmd,
		rows:       cfg.rows,
		cols:       cfg.cols,
		running:    true,
		done:       make(chan struct{}),
	}

	// Wire parser's ptyWriter callback so device status reports go back to the PTY
	ansiParser.SetPTYWriter(func(data []byte) {
		vt.mu.Lock()
		defer vt.mu.Unlock()
		if vt.ptmx != nil {
			vt.ptmx.Write(data)
		}
	})

	// Read PTY output
	go vt.readPTY()

	// Wait for process exit
	go func() {
		cmd.Wait()
		vt.mu.Lock()
		code := cmd.ProcessState.ExitCode()
		vt.exitCode = &code
		vt.running = false
		vt.mu.Unlock()
		close(vt.done)
	}()

	return vt, nil
}

// readPTY reads from the PTY and feeds bytes through the ANSI parser.
func (vt *VTerm) readPTY() {
	buf := make([]byte, 4096)
	for {
		n, err := vt.ptmx.Read(buf)
		if n > 0 {
			vt.resizeMu.Lock()
			vt.ansiParser.Process(buf[:n])
			vt.resizeMu.Unlock()
		}
		if err != nil {
			if err != io.EOF {
				// Silently ignore read errors after close
			}
			return
		}
	}
}

// Snapshot renders the cell buffer to plain text, stripping trailing whitespace
// and blank lines. This produces clean output regardless of ANSI escapes.
func (vt *VTerm) Snapshot() string {
	vt.resizeMu.Lock()
	defer vt.resizeMu.Unlock()

	lines := make([]string, vt.cellBuffer.rows)
	for y := 0; y < vt.cellBuffer.rows; y++ {
		var sb strings.Builder
		sb.Grow(vt.cellBuffer.cols)
		for x := 0; x < vt.cellBuffer.cols; x++ {
			cell := vt.cellBuffer.GetCell(x, y)
			r := cell.Rune
			if r == 0 {
				r = ' '
			}
			sb.WriteRune(r)
		}
		lines[y] = strings.TrimRight(sb.String(), " ")
	}

	// Trim trailing empty lines
	last := len(lines) - 1
	for last >= 0 && lines[last] == "" {
		last--
	}
	lines = lines[:last+1]

	return strings.Join(lines, "\n")
}

// Write sends input data to the PTY.
func (vt *VTerm) Write(data []byte) error {
	vt.mu.Lock()
	defer vt.mu.Unlock()
	if vt.ptmx == nil {
		return fmt.Errorf("PTY is closed")
	}
	_, err := vt.ptmx.Write(data)
	return err
}

// Resize changes the terminal dimensions and sends SIGWINCH to the process.
func (vt *VTerm) Resize(cols, rows int) error {
	vt.resizeMu.Lock()
	defer vt.resizeMu.Unlock()

	vt.mu.Lock()
	ptmx := vt.ptmx
	vt.mu.Unlock()

	if ptmx == nil {
		return fmt.Errorf("PTY is closed")
	}

	if err := pty.Setsize(ptmx, &pty.Winsize{
		Rows: uint16(rows),
		Cols: uint16(cols),
	}); err != nil {
		return fmt.Errorf("failed to resize PTY: %w", err)
	}

	vt.cellBuffer.Resize(cols, rows)
	vt.cols = cols
	vt.rows = rows
	return nil
}

// Kill sends SIGKILL to the process group. Signalling the whole group (rather
// than just the direct child) ensures grandchildren spawned by shells such as
// `bash -c "npm run dev"` are terminated too.
func (vt *VTerm) Kill() error {
	vt.mu.Lock()
	defer vt.mu.Unlock()
	return vt.killLocked()
}

// killLocked kills the process group. Callers must hold vt.mu.
func (vt *VTerm) killLocked() error {
	if vt.cmd == nil || vt.cmd.Process == nil {
		return nil
	}
	pid := vt.cmd.Process.Pid
	if err := killGroup(pid); err != nil {
		// Fall back to killing only the direct child (e.g. the group is
		// already gone, or process-group semantics are unavailable).
		return vt.cmd.Process.Kill()
	}
	return nil
}

// Close closes the PTY, kills the process group, and waits for cleanup with a
// bounded timeout so it can never block forever.
func (vt *VTerm) Close() {
	vt.mu.Lock()

	if vt.ptmx != nil {
		vt.ptmx.Close()
		vt.ptmx = nil
	}

	vt.killLocked()
	vt.running = false
	vt.mu.Unlock()

	// Wait for the process to be reaped, but never block indefinitely: the
	// reaper goroutine (cmd.Wait) closes vt.done. If it hasn't within
	// closeTimeout, force-kill the group again and give up waiting.
	select {
	case <-vt.done:
	case <-time.After(closeTimeout):
		vt.mu.Lock()
		vt.killLocked()
		vt.mu.Unlock()
	}
}

// IsRunning returns whether the process is still running.
func (vt *VTerm) IsRunning() bool {
	vt.mu.Lock()
	defer vt.mu.Unlock()
	return vt.running
}

// ExitCode returns the process exit code, or nil if still running.
func (vt *VTerm) ExitCode() *int {
	vt.mu.Lock()
	defer vt.mu.Unlock()
	return vt.exitCode
}

// Done returns a channel that is closed when the process exits.
func (vt *VTerm) Done() <-chan struct{} {
	return vt.done
}
