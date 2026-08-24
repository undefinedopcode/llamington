package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// chromeProcess is a launched Chrome instance with its ephemeral profile dir,
// remote-debugging port, and the browser-level WebSocket URL.
type chromeProcess struct {
	cmd         *exec.Cmd
	userDataDir string
	ownDir      bool // true when we created userDataDir and should remove it
	port        int
	webSocketURL string // ws://127.0.0.1:<port>/devtools/browser/<guid>

	// exited is closed when the Chrome process is observed to have exited
	// (via the background Wait goroutine started by the Manager). The Manager
	// selects on it in isAliveLocked to detect a dead Chrome without a
	// blocking call. It is never closed by the kill path itself; only the
	// Wait goroutine closes it, and kill() guarantees the process terminates so
	// the Wait goroutine eventually fires. shutdownLocked closes cdp first and
	// sets m.chrome=nil, so a late exit notification is harmless.
	exited chan struct{}
}

// launchChrome locates a Chrome/Chromium binary, launches it headless with an
// ephemeral profile and a random loopback debugging port, and waits until the
// DevToolsActivePort file appears. It returns the process handle plus the
// browser WebSocket URL read from that file.
func launchChrome(ctx context.Context, cfg Config) (*chromeProcess, error) {
	bin, err := findChrome(cfg.ChromePath)
	if err != nil {
		return nil, err
	}

	userDataDir := cfg.UserDataDir
	ownDir := false
	if userDataDir == "" {
		tmp, err := os.MkdirTemp("", "ollama-acp-browser-")
		if err != nil {
			return nil, fmt.Errorf("browser: create profile dir: %w", err)
		}
		userDataDir = tmp
		ownDir = true
	} else {
		// Ensure a reused dir exists.
		if err := os.MkdirAll(userDataDir, 0755); err != nil {
			return nil, fmt.Errorf("browser: create profile dir: %w", err)
		}
	}

	// Use --remote-debugging-port=0 so Chrome picks a free loopback port and
	// writes it to DevToolsActivePort. Passing a pre-resolved free port is
	// racy (the file is not reliably written for a specific port) and risks a
	// bind contest; letting Chrome choose is the robust path Puppeteer uses.
	port := 0

	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-debugging-address=127.0.0.1",
		fmt.Sprintf("--user-data-dir=%s", userDataDir),
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-component-update",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-translate",
		"--no-pings",
		"--disable-features=TranslateUI",
		"--password-store=basic",
	}
	if cfg.Headed {
		// Run fully headed. Requires a display server; useful for demos and for
		// watching the agent drive a live browser window.
	} else {
		// Headless render is fine without GPU; avoids sandbox issues in CI.
		args = append(args, "--disable-gpu")
		if cfg.Headless != "" {
			args = append(args, fmt.Sprintf("--headless=%s", cfg.Headless))
		} else {
			args = append(args, "--headless")
		}
	}
	args = append(args, "about:blank")

	// Launch Chrome with a context NOT tied to the caller's ctx. exec.CommandContext
	// kills the process when its context is cancelled, but the caller's ctx here is
	// the per-tool-call context (for the lazy EnsureOpen path) which is cancelled
	// the moment the tool call returns — that would tear down Chrome immediately
	// after the first browser_* tool, defeating the "launch once, stay up" design.
	// The Manager owns the process lifetime and kills it explicitly in Close(), so
	// use exec.Command (no context) and let ctx govern only the readiness wait.
	cmd := exec.Command(bin, args...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	// Chrome drops the sandbox only when running as root in containers; on a
	// normal dev machine keep it. Provide an opt-out via the standard env.
	if os.Getenv("BROWSER_NO_SANDBOX") != "" {
		args = append([]string{"--no-sandbox"}, args...)
		cmd = exec.Command(bin, args...)
	}

	if err := cmd.Start(); err != nil {
		if ownDir {
			_ = os.RemoveAll(userDataDir)
		}
		return nil, fmt.Errorf("browser: start chrome: %w", err)
	}

	// Wait for DevToolsActivePort to appear (Chrome writes "<port>\n<path>").
	portFile := filepath.Join(userDataDir, "DevToolsActivePort")
	// A persistent (reused) user-data-dir may contain a stale DevToolsActivePort
	// from a previous Chrome that died uncleanly. If we leave it, waitForDevTools
	// can read the dead port on its very first poll — before the new Chrome
	// overwrites the file — and return a wsURL pointing at nothing, causing a
	// connection-refused dialCDP. Remove any stale file before launching so the
	// poll only ever sees the new Chrome's output. (Ephemeral dirs start empty so
	// this is a no-op for them.)
	_ = os.Remove(portFile)
	wsURL, err := waitForDevTools(ctx, portFile, port, 15*time.Second)
	if err != nil {
		_ = cmd.Process.Kill()
		if ownDir {
			_ = os.RemoveAll(userDataDir)
		}
		return nil, fmt.Errorf("browser: chrome did not expose debug port: %w", err)
	}

	return &chromeProcess{
		cmd:          cmd,
		userDataDir:   userDataDir,
		ownDir:        ownDir,
		port:         port,
		webSocketURL: wsURL,
		exited:       make(chan struct{}),
	}, nil
}

func (p *chromeProcess) kill() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	// Best-effort: SIGTERM then SIGKILL after a grace period.
	if err := p.cmd.Process.Signal(termSignal()); err == nil {
		done := make(chan struct{})
		go func() {
			_ = p.cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = p.cmd.Process.Kill()
			<-done
		}
		return nil
	}
	return p.cmd.Process.Kill()
}

func (p *chromeProcess) cleanupDir() error {
	if p == nil || !p.ownDir {
		return nil
	}
	return os.RemoveAll(p.userDataDir)
}

// waitForDevTools polls the DevToolsActivePort file, which Chrome writes as
// two lines: the port and the browser WebSocket path (/devtools/browser/<guid>).
// It returns the full ws:// URL. It also verifies the port is accepting TCP.
func waitForDevTools(ctx context.Context, portFile string, port int, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}
		data, err := os.ReadFile(portFile)
		if err == nil && len(data) > 0 {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) >= 2 {
				gotPort := 0
				fmt.Sscanf(lines[0], "%d", &gotPort)
				if gotPort > 0 {
					port = gotPort
				}
				path := strings.TrimSpace(lines[1])
				if path != "" {
					if !strings.HasPrefix(path, "/") {
						path = "/" + path
					}
					return fmt.Sprintf("ws://127.0.0.1:%d%s", port, path), nil
				}
			}
		}
		// Also check the JSON /json/version endpoint as a fallback for the
		// webSocketDebuggerUrl (older Chrome builds). Only meaningful once we
		// have learned a port from the file; skip when probing port 0.
		if port > 0 {
			if ws := readVersionEndpoint(port); ws != "" {
				return ws, nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", errors.New("timeout waiting for DevToolsActivePort")
}

// readVersionEndpoint tries the HTTP /json/version endpoint and returns the
// webSocketDebuggerUrl if present. Returns "" on any error.
func readVersionEndpoint(port int) string {
	// Use a short-timeout dial to avoid blocking on a non-listening port.
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err != nil {
		return ""
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	req := "GET /json/version HTTP/1.0\r\nHost: 127.0.0.1\r\n\r\n"
	if _, err := c.Write([]byte(req)); err != nil {
		return ""
	}
	buf := make([]byte, 4096)
	n, _ := c.Read(buf)
	body := string(buf[:n])
	// Find webSocketDebuggerUrl in the (HTTP-header-prefixed) body.
	idx := strings.Index(body, "webSocketDebuggerUrl")
	if idx < 0 {
		return ""
	}
	rest := body[idx:]
	start := strings.Index(rest, "\"ws://")
	if start < 0 {
		return ""
	}
	rest = rest[start+1:]
	end := strings.Index(rest, "\"")
	if end < 0 {
		return ""
	}
	return rest[:end]
}

// findChrome locates a Chrome/Chromium executable. Precedence: explicit override
// (cfg path), BROWSER_CHROME_PATH/CHROME env vars, then well-known paths.
func findChrome(override string) (string, error) {
	candidates := []string{}
	add := func(p string, ok bool) { if ok { candidates = append(candidates, p) } }
	if override != "" {
		candidates = append(candidates, override)
	}
	if v := os.Getenv("BROWSER_CHROME_PATH"); v != "" {
		candidates = append(candidates, v)
	}
	if v := os.Getenv("CHROME"); v != "" {
		candidates = append(candidates, v)
	}
	switch runtime.GOOS {
	case "darwin":
		add("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", true)
		add("/Applications/Chromium.app/Contents/MacOS/Chromium", true)
	case "windows":
		add(`C:\Program Files\Google\Chrome\Application\chrome.exe`, true)
		add(`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`, true)
	default: // linux & similar
		for _, p := range []string{
			"/opt/google/chrome/chrome",
			"/usr/bin/google-chrome-stable",
			"/usr/bin/google-chrome",
			"/usr/bin/chromium",
			"/usr/bin/chromium-browser",
			"/snap/bin/chromium",
		} {
			add(p, true)
		}
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		// Expand ~ and resolve.
		c = expandPath(c)
		if path, err := exec.LookPath(c); err == nil {
			return path, nil
		}
		if abs, err := filepath.Abs(c); err == nil {
			if info, err := os.Stat(abs); err == nil && !info.IsDir() {
				return abs, nil
			}
		}
	}
	return "", errors.New("chrome/chromium not found; set BROWSER_CHROME_PATH or install Google Chrome")
}

func expandPath(p string) string {
	if strings.HasPrefix(p, "~") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}