package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Tab is one registry-owned browsing context. It is the trust-boundary record:
// every tool call resolves a tabId through the Manager's registry and rejects
// unknown ids. Tab holds per-tab CDP session state plus console/network
// capture buffers.
type Tab struct {
	ID         string // plugin-minted tab id (t1, t2, ...)
	TargetID   string // CDP Target.targetId
	SessionID  string // CDP flattened session id
	OpenerID   string // CDP target openerId (for popups); "" for plugin-created
	URL        string
	Title      string
	CreatedAt  time.Time
	LastActive time.Time

	// console buffer
	consoleMu sync.Mutex
	consoleEntries []ConsoleEntry
	consoleSeen     int // total entries ever, for "since last read" deltas

	// network buffer
	netMu       sync.Mutex
	netEntries  []NetworkEntry
	netSeen     int

	// last navigation result
	navMu     sync.Mutex
	lastNav   *NavResult

	// lifecycle overlay installed during navigation waits (see helpers.go).
	olMu    sync.Mutex
	overlay *lifecycleOverlay
}

// ConsoleEntry is one captured console message or exception.
type ConsoleEntry struct {
	Level     string    // "log","info","warning","error","debug","exception"
	Text      string
	URL       string
	Line      int
	Col       int
	Timestamp time.Time
	IsException bool
	StackTrace string
}

// NetworkEntry is one captured network request/response/failure summary.
type NetworkEntry struct {
	RequestID    string
	Method       string
	URL          string
	Status       int
	MimeType     string
	Type         string // Document, XHR, Fetch, etc.
	DurationMs   int64
	Failed       bool
	FailureText  string
	FromServiceWorker bool
	Timestamp    time.Time
}

// NavResult records the outcome of a browser_navigate call.
type NavResult struct {
	URL    string
	Status int
	Title  string
	Error  string
	At     time.Time
}

// CreateTab opens a new page in a dedicated browser context and enrolls it in
// the registry. It is the only entry point that mints tab ids.
func (m *Manager) CreateTab(ctx context.Context, url string) (*Tab, error) {
	if !m.Enabled() {
		return nil, errors.New("browser: not enabled")
	}
	if url == "" {
		url = "about:blank"
	}
	// Create a new target (page). Target.createTarget returns a targetId.
	res, err := m.cdp.send(ctx, "Target.createTarget", map[string]any{"url": url})
	if err != nil {
		return nil, fmt.Errorf("browser: create target: %w", err)
	}
	var cr struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(res, &cr); err != nil || cr.TargetID == "" {
		return nil, fmt.Errorf("browser: create target: bad response: %w", err)
	}

	// Attach to the target to get a flattened session id.
	tab, err := m.attach(ctx, cr.TargetID, "")
	if err != nil {
		// Best-effort cleanup of the orphaned target.
		_, _ = m.cdp.send(ctx, "Target.closeTarget", map[string]any{"targetId": cr.TargetID})
		return nil, err
	}
	return tab, nil
}

// attach establishes a CDP flattened session for an existing target (either a
// plugin-created target id, or a popup whose openerId is a registry tab) and
// enrolls it. openerTargetID is "" for plugin-created tabs.
func (m *Manager) attach(ctx context.Context, targetID, openerTargetID string) (*Tab, error) {
	res, err := m.cdp.send(ctx, "Target.attachToTarget", map[string]any{
		"targetId": targetID,
		"flatten":  true,
	})
	if err != nil {
		return nil, fmt.Errorf("browser: attach target: %w", err)
	}
	var ar struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(res, &ar); err != nil || ar.SessionID == "" {
		return nil, fmt.Errorf("browser: attach target: bad response: %w", err)
	}

	id := m.mintTabID()
	tab := &Tab{
		ID:        id,
		TargetID:  targetID,
		SessionID: ar.SessionID,
		OpenerID:  openerTargetID,
		CreatedAt: time.Now(),
		LastActive: time.Now(),
	}

	// Wire per-session event handling: console + network + lifecycle. The
	// lifecycle overlay (used by Navigate/WaitFor) is chained in here so it
	// keeps working alongside capture during navigation.
	m.cdp.setSessionHandler(ar.SessionID, func(method string, params json.RawMessage) {
		forwardLifecycle(tab, method, params)
		m.handleTabEvent(tab, method, params)
	})

	// Enable the domains we need for this tab.
	for _, cmd := range []string{"Page.enable", "Runtime.enable", "Network.enable", "Log.enable"} {
		_, _ = m.cdp.sendSession(context.Background(), ar.SessionID, cmd, nil)
	}

	// Force deterministic viewport metrics for stable screenshots. A negative
	// width or height opts out of the override entirely, letting the page track
	// the real Chrome window size (flexible mode).
	if m.cfg.ViewportWidth >= 0 && m.cfg.ViewportHeight >= 0 {
		_, _ = m.cdp.sendSession(context.Background(), ar.SessionID, "Emulation.setDeviceMetricsOverride", map[string]any{
			"width":  m.cfg.ViewportWidth,
			"height": m.cfg.ViewportHeight,
			"deviceScaleFactor": 1,
			"mobile": false,
		})
	}

	// Seed URL/title from the target's current state.
	if info, err := m.tabInfo(ctx, tab); err == nil && info != nil {
		tab.URL = info.URL
		tab.Title = info.Title
	}

	m.tabMu.Lock()
	m.tabs[id] = tab
	m.tabMu.Unlock()
	return tab, nil
}

// mintTabID returns the next plugin-minted tab id ("t1", "t2", ...).
func (m *Manager) mintTabID() string {
	n := m.nextTabID.Add(1)
	return fmt.Sprintf("t%d", n)
}

// tabInfo fetches the current URL/title for a tab via Target.getTargetInfo.
type targetInfo struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

func (m *Manager) tabInfo(ctx context.Context, tab *Tab) (*targetInfo, error) {
	res, err := m.cdp.send(ctx, "Target.getTargetInfo", map[string]any{"targetId": tab.TargetID})
	if err != nil {
		return nil, err
	}
	var wrap struct {
		Info targetInfo `json:"targetInfo"`
	}
	if err := json.Unmarshal(res, &wrap); err != nil {
		return nil, err
	}
	return &wrap.Info, nil
}

// ListTabs returns a snapshot of all registry-owned tabs, ordered by creation.
func (m *Manager) ListTabs() []*Tab {
	m.tabMu.Lock()
	defer m.tabMu.Unlock()
	out := make([]*Tab, 0, len(m.tabs))
	for _, t := range m.tabs {
		out = append(out, t)
	}
	// Stable order by id (creation order).
	sortTabsByID(out)
	return out
}

// CloseTab destroys a registry-owned tab and purges its buffers. Unknown ids
// are rejected.
func (m *Manager) CloseTab(ctx context.Context, tabID string) error {
	tab, ok := m.lookup(tabID)
	if !ok {
		return fmt.Errorf("browser: unknown tab %q", tabID)
	}
	_, err := m.cdp.send(ctx, "Target.closeTarget", map[string]any{"targetId": tab.TargetID})
	m.cdp.setSessionHandler(tab.SessionID, nil)
	m.tabMu.Lock()
	delete(m.tabs, tabID)
	m.tabMu.Unlock()
	return err
}

// lookup returns the registry tab for an id, or ok=false if not owned.
func (m *Manager) lookup(tabID string) (*Tab, bool) {
	m.tabMu.Lock()
	defer m.tabMu.Unlock()
	t, ok := m.tabs[tabID]
	return t, ok
}

// resolveTab is the gate every tool call passes through.
func (m *Manager) resolveTab(tabID string) (*Tab, error) {
	tab, ok := m.lookup(tabID)
	if !ok {
		return nil, fmt.Errorf("browser: unknown tab %q (only plugin-created tabs are allowed)", tabID)
	}
	return tab, nil
}

// Navigate loads a URL in a tab and waits for the page lifecycle.
func (m *Manager) Navigate(ctx context.Context, tabID, url string, waitUntil string) (*NavResult, error) {
	tab, err := m.resolveTab(tabID)
	if err != nil {
		return nil, err
	}
	if url == "" {
		return nil, errors.New("browser: url is required")
	}
	if waitUntil == "" {
		waitUntil = "load"
	}

	timeout := time.Duration(m.cfg.NavTimeoutMs) * time.Millisecond
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Subscribe to lifecycle events for this session before navigating so we
	// don't race. We use a one-shot event channel.
	lifecycleCh := make(chan string, 4)
	// Temporarily wrap the existing handler to also forward lifecycle events.
	wrapLifecycle(tab, lifecycleCh)

	res, err := m.cdp.sendSession(cctx, tab.SessionID, "Page.navigate", map[string]any{"url": url})
	if err != nil {
		unwrapLifecycle(tab)
		return nil, fmt.Errorf("browser: navigate: %w", err)
	}
	var nr struct {
		ErrorText string `json:"errorText"`
	}
	_ = json.Unmarshal(res, &nr)

	navErr := nr.ErrorText
	// Wait for the lifecycle event matching waitUntil.
	target := mapWaitUntil(waitUntil)
	waitCtx, waitCancel := context.WithTimeout(cctx, timeout)
	defer waitCancel()
	if target != "" {
		got := waitForLifecycle(waitCtx, lifecycleCh, target)
		if !got && navErr == "" {
			navErr = "navigation lifecycle timeout"
		}
	}
	unwrapLifecycle(tab)

	// Refresh URL/title.
	info, _ := m.tabInfo(ctx, tab)
	finalURL := url
	title := ""
	if info != nil {
		finalURL = info.URL
		title = info.Title
	}
	tab.LastActive = time.Now()
	r := &NavResult{URL: finalURL, Title: title, Error: navErr, At: time.Now()}
	// HTTP status is best-effort from the network buffer (first main-frame
	// document response). We don't strictly need it; surface 0 if unknown.
	r.Status = m.lastDocumentStatus(tab, finalURL)
	tab.navMu.Lock()
	tab.lastNav = r
	tab.navMu.Unlock()
	if r.Error != "" {
		return r, fmt.Errorf("browser: navigate: %s", r.Error)
	}
	return r, nil
}

// lastDocumentStatus scans the tab's network buffer for the most recent
// document response for url, returning its HTTP status (0 if unknown).
func (m *Manager) lastDocumentStatus(tab *Tab, url string) int {
	tab.netMu.Lock()
	defer tab.netMu.Unlock()
	for i := len(tab.netEntries) - 1; i >= 0; i-- {
		e := tab.netEntries[i]
		if e.URL == url && (e.Type == "Document" || strings.HasSuffix(e.Type, "Document")) && e.Status > 0 {
			return e.Status
		}
	}
	return 0
}

// Evaluate runs a JavaScript expression in a tab and returns the JSON result.
func (m *Manager) Evaluate(ctx context.Context, tabID, expression string, awaitPromise bool) (string, error) {
	tab, err := m.resolveTab(tabID)
	if err != nil {
		return "", err
	}
	if expression == "" {
		return "", errors.New("browser: expression is required")
	}
	timeout := time.Duration(m.cfg.EvaluateTimeoutMs) * time.Millisecond
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := m.cdp.sendSession(cctx, tab.SessionID, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue":  true,
		"awaitPromise":   awaitPromise,
		"userGesture":    true,
	})
	if err != nil {
		return "", fmt.Errorf("browser: evaluate: %w", err)
	}
	var ev struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(res, &ev); err != nil {
		return "", fmt.Errorf("browser: evaluate: bad response: %w", err)
	}
	if ev.ExceptionDetails != nil {
		return "", fmt.Errorf("browser: evaluate exception: %s", ev.ExceptionDetails.Text)
	}
	tab.LastActive = time.Now()
	// Value is already JSON; return as a string (possibly a JSON string literal).
	v := strings.TrimSpace(string(ev.Result.Value))
	if v == "" || v == "null" {
		return "null", nil
	}
	// If it's a JSON string, unwrap once for readability.
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		var s string
		if json.Unmarshal([]byte(v), &s) == nil {
			return s, nil
		}
	}
	return v, nil
}

// Click clicks an element by CSS selector, scrolling it into view first.
// Falls back to a coordinate click when x/y are provided and selector is empty.
func (m *Manager) Click(ctx context.Context, tabID, selector string, x, y float64) error {
	tab, err := m.resolveTab(tabID)
	if err != nil {
		return err
	}
	if selector != "" {
		// Resolve, scroll into view, get content quads center, click there.
		// Use Runtime.evaluate to find the element and its rect (robust across
		// shadow DOM via querySelector on the light DOM).
		js := fmt.Sprintf(`(function(){
  var el = document.querySelector(%q);
  if(!el){return {ok:false, reason:"selector not found"};}
  el.scrollIntoView({block:"center", behavior:"instant"});
  var r = el.getBoundingClientRect();
  return {ok:true, x:r.x+r.width/2, y:r.y+r.height/2};
})()`, selector)
		out, err := m.Evaluate(ctx, tabID, js, false)
		if err != nil {
			return err
		}
		var pos struct {
			OK     bool    `json:"ok"`
			Reason string  `json:"reason"`
			X      float64 `json:"x"`
			Y      float64 `json:"y"`
		}
		if json.Unmarshal([]byte(out), &pos) != nil || !pos.OK {
			if pos.Reason != "" {
				return fmt.Errorf("browser: click: %s", pos.Reason)
			}
			return errors.New("browser: click: could not resolve element position")
		}
		x, y = pos.X, pos.Y
	}
	return m.dispatchMouseClick(ctx, tab, x, y)
}

// dispatchMouseClick synthesizes a trusted mouse press+release at coords.
func (m *Manager) dispatchMouseClick(ctx context.Context, tab *Tab, x, y float64) error {
	for _, typ := range []string{"mousePressed", "mouseReleased"} {
		_, err := m.cdp.sendSession(ctx, tab.SessionID, "Input.dispatchMouseEvent", map[string]any{
			"type":       typ,
			"x":          x,
			"y":          y,
			"button":     "left",
			"clickCount": 1,
		})
		if err != nil {
			return fmt.Errorf("browser: click: %w", err)
		}
	}
	tab.LastActive = time.Now()
	return nil
}

// Type focuses an element (by selector) and inserts text. When clear is true,
// the field is cleared first. Falls back to Input.insertText for speed.
func (m *Manager) Type(ctx context.Context, tabID, selector, text string, clear bool) error {
	tab, err := m.resolveTab(tabID)
	if err != nil {
		return err
	}
	if selector != "" {
		focusJS := fmt.Sprintf(`(function(){
  var el = document.querySelector(%q);
  if(!el){return false;}
  el.focus();
  if(el.select && !el.readOnly){try{el.select();}catch(e){}}
  return true;
})()`, selector)
		out, err := m.Evaluate(ctx, tabID, focusJS, false)
		if err != nil {
			return err
		}
		if strings.TrimSpace(out) != "true" {
			return fmt.Errorf("browser: type: selector not found: %s", selector)
		}
		if clear {
			// Select all and delete.
			_ = m.pressKeyRaw(ctx, tab, "Backspace", "Backspace")
			// A more reliable clear: set value via evaluate.
			clearJS := fmt.Sprintf(`(function(){
  var el = document.querySelector(%q);
  if(!el){return;}
  var native = el.value !== undefined;
  if(native){el.value=""; el.dispatchEvent(new Event("input",{bubbles:true}));}
  else {el.textContent="";}
})()`, selector)
			_, _ = m.Evaluate(ctx, tabID, clearJS, false)
		}
	}
	// Insert text via Input.insertText (fast, trusted).
	if text != "" {
		if _, err := m.cdp.sendSession(ctx, tab.SessionID, "Input.insertText", map[string]any{"text": text}); err != nil {
			// Fallback: dispatch key events per char (slower, but works with
			// apps that ignore insertText).
			return m.typeByKeystrokes(ctx, tab, text)
		}
	}
	tab.LastActive = time.Now()
	return nil
}

// typeByKeystrokes dispatches keyDown/keyUp per character via the US keyboard
// layout's keyIdentifier. Used only when Input.insertText fails.
func (m *Manager) typeByKeystrokes(ctx context.Context, tab *Tab, text string) error {
	for _, r := range text {
		key := string(r)
		if err := m.pressKeyRaw(ctx, tab, key, key); err != nil {
			return err
		}
	}
	return nil
}

// PressKey dispatches a single key or shortcut (e.g. "Enter", "Tab", "Control+a").
func (m *Manager) PressKey(ctx context.Context, tabID, key string) error {
	tab, err := m.resolveTab(tabID)
	if err != nil {
		return err
	}
	// Support "Modifier+key" combos, e.g. "Control+a", "Shift+ArrowDown".
	parts := strings.Split(key, "+")
	if len(parts) == 1 {
		return m.pressKeyRaw(ctx, tab, parts[0], parts[0])
	}
	// Hold modifiers, press the final key, release in reverse.
	mods := parts[:len(parts)-1]
	finalKey := parts[len(parts)-1]
	for _, mod := range mods {
		if err := m.pressKeyRaw(ctx, tab, mod, "", true); err != nil {
			return err
		}
	}
	if err := m.pressKeyRaw(ctx, tab, finalKey, finalKey); err != nil {
		return err
	}
	for i := len(mods) - 1; i >= 0; i-- {
		if err := m.pressKeyRaw(ctx, tab, mods[i], "", false); err != nil {
			return err
		}
	}
	tab.LastActive = time.Now()
	return nil
}

// pressKeyRaw dispatches a key event. key is the key (e.g. "a", "Enter");
// text is the generated text (empty for modifier-only presses). down controls
// keyDown vs keyUp.
func (m *Manager) pressKeyRaw(ctx context.Context, tab *Tab, key, text string, down ...bool) error {
	pressDown := true
	if len(down) > 0 {
		pressDown = down[0]
	}
	// CDP requires "text" to be a single generated character. Enter/Tab emit
	// control chars ("\r"/"\t"); everything else (arrows, Escape, modifiers,
	// and a bare "Space") has no character text so it is omitted. Passing the
	// bare key name (e.g. "Enter") as text makes CDP reject the event with
	// -32602 "Invalid 'text' parameter".
	var textChar string
	switch text {
	case "Enter":
		textChar = "\r"
	case "Tab":
		textChar = "\t"
	case "Space":
		textChar = " "
	default:
		if len([]rune(text)) == 1 {
			textChar = text
		}
	}
	// The DOM "key" attribute differs from the physical "code". Printable
	// characters must be reported as the literal character (Chrome sets
	// event.key from the character; "Space" as a key would yield "" for a
	// space and apps that read event.key.charCodeAt(0) would see NaN). Special
	// keys keep their canonical names ("Enter", "Tab", "ArrowUp", ...).
	keyField := key
	if textChar != "" && textChar != "\r" && textChar != "\t" {
		keyField = textChar
	}
	evt := map[string]any{
		"type":                 map[bool]string{true: "keyDown", false: "keyUp"}[pressDown],
		"key":                  keyField,
		"code":                 keyCodeFor(key),
		"windowsVirtualKeyCode": vkeyFor(key),
	}
	if textChar != "" {
		evt["text"] = textChar
	}
	_, err := m.cdp.sendSession(ctx, tab.SessionID, "Input.dispatchKeyEvent", evt)
	return err
}

// WaitFor polls until a condition is met: a selector appears, text appears, a
// JS predicate returns truthy, or a navigation completes. timeoutMs bounds the
// wait (0 = default nav timeout).
func (m *Manager) WaitFor(ctx context.Context, tabID string, cond WaitForCondition, timeoutMs int) error {
	tab, err := m.resolveTab(tabID)
	if err != nil {
		return err
	}
	if timeoutMs <= 0 {
		timeoutMs = m.cfg.NavTimeoutMs
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	interval := 100 * time.Millisecond

	// Build the JS predicate depending on the condition kind.
	var js string
	switch cond.Kind {
	case WaitForSelector:
		js = fmt.Sprintf(`!!document.querySelector(%q)`, cond.Selector)
	case WaitForText:
		js = fmt.Sprintf(`(document.body && document.body.innerText.includes(%q))`, cond.Text)
	case WaitForJS:
		js = cond.Predicate
	case WaitForNavigation:
		// Just wait for the current navigation to settle.
		_ = m.waitNavigation(ctx, tab, timeoutMs)
		return nil
	default:
		return fmt.Errorf("browser: wait_for: unknown kind %q", cond.Kind)
	}

	for time.Now().Before(deadline) {
		out, err := m.Evaluate(ctx, tabID, "(function(){try{return "+js+";}catch(e){return false;}})()", false)
		if err == nil {
			o := strings.TrimSpace(out)
			if o == "true" {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
	return fmt.Errorf("browser: wait_for: timeout after %dms", timeoutMs)
}

// waitNavigation blocks until the tab's pending navigation settles (lifecycle
// load event). Best-effort.
func (m *Manager) waitNavigation(ctx context.Context, tab *Tab, timeoutMs int) error {
	lifecycleCh := make(chan string, 4)
	wrapLifecycle(tab, lifecycleCh)
	defer unwrapLifecycle(tab)
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	if waitForLifecycle(ctx, lifecycleCh, "load") {
		return nil
	}
	return ctx.Err()
}

// Console returns captured console entries for a tab. When clear is true, the
// buffer is emptied after reading. level filters ("error" returns only errors
// + exceptions). limit caps the number returned (0 = all).
func (m *Manager) Console(tabID string, level string, clear bool, limit int) ([]ConsoleEntry, int, error) {
	tab, err := m.resolveTab(tabID)
	if err != nil {
		return nil, 0, err
	}
	tab.consoleMu.Lock()
	defer tab.consoleMu.Unlock()
	entries := tab.consoleEntries
	seen := tab.consoleSeen
	if clear {
		tab.consoleEntries = nil
	}
	filtered := filterConsole(entries, level, limit)
	return filtered, seen, nil
}

// Network returns captured network entries for a tab. failedOnly filters to
// failures. limit caps the number returned.
func (m *Manager) Network(tabID string, filter string, failedOnly bool, limit int) ([]NetworkEntry, int, error) {
	tab, err := m.resolveTab(tabID)
	if err != nil {
		return nil, 0, err
	}
	tab.netMu.Lock()
	defer tab.netMu.Unlock()
	entries := tab.netEntries
	seen := tab.netSeen
	out := make([]NetworkEntry, 0, len(entries))
	for _, e := range entries {
		if failedOnly && !e.Failed {
			continue
		}
		if filter != "" && !strings.Contains(strings.ToLower(e.URL), strings.ToLower(filter)) {
			continue
		}
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, seen, nil
}

// Screenshot captures a screenshot of a tab. When fullPage is true the whole
// scrollable area is captured; when selector is non-empty only that element is
// captured. The JPEG is written to a temp file and its absolute path returned.
func (m *Manager) Screenshot(ctx context.Context, tabID string, fullPage bool, selector string, format string, quality int) (string, error) {
	tab, err := m.resolveTab(tabID)
	if err != nil {
		return "", err
	}
	if format == "" {
		format = "jpeg"
	}
	if quality <= 0 {
		quality = 75
	}
	params := map[string]any{
		"format":  format,
		"quality": quality,
	}
	if fullPage {
		params["captureBeyondViewport"] = true
	}
	if selector != "" {
		// Get the element's clip rect via evaluate.
		js := fmt.Sprintf(`(function(){
  var el=document.querySelector(%q); if(!el){return null;}
  var r=el.getBoundingClientRect();
  return {x:r.x,y:r.y,width:r.width,height:r.height,scale:1};
})()`, selector)
		out, err := m.Evaluate(ctx, tabID, js, false)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(out) == "null" {
			return "", fmt.Errorf("browser: screenshot: selector not found: %s", selector)
		}
		var clip struct {
			X, Y, Width, Height, Scale float64
		}
		if json.Unmarshal([]byte(out), &clip) != nil {
			return "", errors.New("browser: screenshot: bad element rect")
		}
		params["clip"] = clip
	}
	res, err := m.cdp.sendSession(ctx, tab.SessionID, "Page.captureScreenshot", params)
	if err != nil {
		return "", fmt.Errorf("browser: screenshot: %w", err)
	}
	var sr struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(res, &sr); err != nil || sr.Data == "" {
		return "", fmt.Errorf("browser: screenshot: bad response: %w", err)
	}
	// Decode base64 and write to a file.
	return m.writeScreenshot(tab, sr.Data, format)
}

func (m *Manager) writeScreenshot(tab *Tab, b64, format string) (string, error) {
	data, err := decodeBase64(b64)
	if err != nil {
		return "", err
	}
	dir := m.cfg.ScreenshotDir
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	ext := format
	if ext == "jpeg" {
		ext = "jpg"
	}
	name := fmt.Sprintf("browser-%s-%d.%s", tab.ID, time.Now().UnixNano(), ext)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0644); err != nil {
		return "", err
	}
	return path, nil
}

// TabsState returns a compact snapshot of all registry tabs for cheap re-grounding.
type TabState struct {
	ID              string `json:"tabId"`
	URL             string `json:"url"`
	Title           string `json:"title"`
	LastError       string `json:"lastError,omitempty"`
	ConsoleErrors    int    `json:"consoleErrors"`
	ConsoleErrorsNew int   `json:"consoleErrorsNew"`
}

// TabsState returns a compact per-tab snapshot for cheap re-grounding between
// steps.
func (m *Manager) TabsState() []TabState {
	tabs := m.ListTabs()
	out := make([]TabState, 0, len(tabs))
	for _, t := range tabs {
		t.consoleMu.Lock()
		errCount := 0
		for _, e := range t.consoleEntries {
			if e.Level == "error" || e.IsException {
				errCount++
			}
		}
		seen := t.consoleSeen
		t.consoleMu.Unlock()
		t.navMu.Lock()
		var lastErr string
		if t.lastNav != nil && t.lastNav.Error != "" {
			lastErr = t.lastNav.Error
		}
		t.navMu.Unlock()
		out = append(out, TabState{
			ID:               t.ID,
			URL:              t.URL,
			Title:            t.Title,
			LastError:         lastErr,
			ConsoleErrors:     errCount,
			ConsoleErrorsNew:  max0(errCount - seen), // seen counts prior reads; rough
		})
	}
	return out
}

// --- CDP event handling --------------------------------------------------

// handleTabEvent dispatches a per-tab CDP event into the tab's buffers.
func (m *Manager) handleTabEvent(tab *Tab, method string, params json.RawMessage) {
	switch method {
	case "Runtime.consoleAPICalled":
		var e struct {
			Type string `json:"type"` // log, info, warning, error, debug
			Args []struct {
				Type  string          `json:"type"`
				Value json.RawMessage `json:"value"`
			} `json:"args"`
			StackTrace *struct {
				Entries []struct {
					FunctionName string `json:"functionName"`
					URL          string `json:"url"`
					LineNumber   int    `json:"lineNumber"`
				} `json:"callFrames"`
			} `json:"stackTrace"`
		}
		if json.Unmarshal(params, &e) != nil {
			return
		}
		var text strings.Builder
		for i, a := range e.Args {
			if i > 0 {
				text.WriteString(" ")
			}
			v := strings.Trim(string(a.Value), `"`)
			if v == "" {
				v = a.Type
			}
			text.WriteString(v)
		}
		st := ""
		if e.StackTrace != nil {
			for i, f := range e.StackTrace.Entries {
				if i > 0 {
					st += "\n"
				}
				st += fmt.Sprintf("    at %s (%s:%d)", f.FunctionName, f.URL, f.LineNumber)
			}
		}
		m.pushConsole(tab, ConsoleEntry{
			Level:       e.Type,
			Text:        text.String(),
			StackTrace:  st,
			Timestamp:   time.Now(),
		})
	case "Runtime.exceptionThrown":
		var e struct {
			ExceptionDetails struct {
				Text     string `json:"text"`
				URL      string `json:"url"`
				Line     int    `json:"lineNumber"`
				Col      int    `json:"columnNumber"`
				Exception struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(params, &e) != nil {
			return
		}
		text := e.ExceptionDetails.Text
		if e.ExceptionDetails.Exception.Description != "" {
			text = e.ExceptionDetails.Exception.Description
		}
		m.pushConsole(tab, ConsoleEntry{
			Level:       "error",
			Text:        text,
			URL:         e.ExceptionDetails.URL,
			Line:        e.ExceptionDetails.Line,
			Col:         e.ExceptionDetails.Col,
			IsException: true,
			Timestamp:   time.Now(),
		})
	case "Log.entryAdded":
		var e struct {
			Entry struct {
				Level   string `json:"level"`
				Text    string `json:"text"`
				URL     string `json:"url"`
				Line    int    `json:"lineNumber"`
				Source  string `json:"source"`
			} `json:"entry"`
		}
		if json.Unmarshal(params, &e) != nil {
			return
		}
		if e.Entry.Level == "" {
			return
		}
		m.pushConsole(tab, ConsoleEntry{
			Level:     e.Entry.Level,
			Text:      e.Entry.Text,
			URL:       e.Entry.URL,
			Line:      e.Entry.Line,
			Timestamp: time.Now(),
		})
	case "Network.responseReceived":
		var e struct {
			RequestID string `json:"requestId"`
			Response struct {
				URL      string `json:"url"`
				Status   int    `json:"status"`
				MimeType string `json:"mimeType"`
			} `json:"response"`
			Type string `json:"type"`
		}
		if json.Unmarshal(params, &e) != nil {
			return
		}
		m.upsertNetwork(tab, NetworkEntry{
			RequestID: e.RequestID,
			URL:       e.Response.URL,
			Status:    e.Response.Status,
			MimeType:  e.Response.MimeType,
			Type:      e.Type,
			Timestamp: time.Now(),
		})
	case "Network.loadingFailed":
		var e struct {
			RequestID string `json:"requestId"`
			ErrorText string `json:"errorText"`
			Type      string `json:"type"`
		}
		if json.Unmarshal(params, &e) != nil {
			return
		}
		m.upsertNetwork(tab, NetworkEntry{
			RequestID:  e.RequestID,
			Failed:      true,
			FailureText: e.ErrorText,
			Type:        e.Type,
			Timestamp:   time.Now(),
		})
	case "Network.requestWillBeSent":
		var e struct {
			RequestID string `json:"requestId"`
			Request   struct {
				URL    string `json:"url"`
				Method string `json:"method"`
			} `json:"request"`
			Type string `json:"type"`
		}
		if json.Unmarshal(params, &e) != nil {
			return
		}
		m.upsertNetwork(tab, NetworkEntry{
			RequestID: e.RequestID,
			URL:       e.Request.URL,
			Method:    e.Request.Method,
			Type:      e.Type,
			Timestamp: time.Now(),
		})
	}
}

// pushConsole appends a console entry, capping the buffer at 500 entries.
func (m *Manager) pushConsole(tab *Tab, e ConsoleEntry) {
	tab.consoleMu.Lock()
	defer tab.consoleMu.Unlock()
	tab.consoleEntries = append(tab.consoleEntries, e)
	tab.consoleSeen++
	if len(tab.consoleEntries) > 500 {
		tab.consoleEntries = tab.consoleEntries[len(tab.consoleEntries)-500:]
	}
}

// upsertNetwork adds or merges a network entry by request id, capping at 500.
func (m *Manager) upsertNetwork(tab *Tab, e NetworkEntry) {
	tab.netMu.Lock()
	defer tab.netMu.Unlock()
	// Find existing entry by request id and merge.
	for i := len(tab.netEntries) - 1; i >= 0; i-- {
		if tab.netEntries[i].RequestID == e.RequestID {
			ex := &tab.netEntries[i]
			if e.URL != "" {
				ex.URL = e.URL
			}
			if e.Method != "" {
				ex.Method = e.Method
			}
			if e.Status > 0 {
				ex.Status = e.Status
			}
			if e.MimeType != "" {
				ex.MimeType = e.MimeType
			}
			if e.Failed {
				ex.Failed = true
				ex.FailureText = e.FailureText
			}
			if e.Type != "" {
				ex.Type = e.Type
			}
			return
		}
	}
	tab.netEntries = append(tab.netEntries, e)
	tab.netSeen++
	if len(tab.netEntries) > 500 {
		tab.netEntries = tab.netEntries[len(tab.netEntries)-500:]
	}
}

// --- helpers -----------------------------------------------------------

// WaitForCondition describes a browser_wait_for condition.
type WaitForCondition struct {
	Kind      string // "selector" | "text" | "js" | "navigation"
	Selector  string
	Text      string
	Predicate string
}

const (
	WaitForSelector   = "selector"
	WaitForText        = "text"
	WaitForJS          = "js"
	WaitForNavigation  = "navigation"
)

func mapWaitUntil(w string) string {
	switch w {
	case "load":
		return "load"
	case "domcontentloaded":
		return "DOMContentLoaded"
	case "networkidle":
		return "load" // networkidle is heuristic; we approximate with load
	}
	return "load"
}

// filterConsole filters console entries by level and limit.
func filterConsole(entries []ConsoleEntry, level string, limit int) []ConsoleEntry {
	var out []ConsoleEntry
	for _, e := range entries {
		if level != "" {
			if level == "error" && !(e.Level == "error" || e.IsException) {
				continue
			}
			if level != "error" && e.Level != level {
				continue
			}
		}
		out = append(out, e)
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func max0(n int) int {
	if n < 0 {
		return 0
	}
	return n
}

func sortTabsByID(tabs []*Tab) {
	// Simple stable insertion sort by creation id order (ids are t<n>).
	for i := 1; i < len(tabs); i++ {
		for j := i; j > 0 && tabs[j].CreatedAt.Before(tabs[j-1].CreatedAt); j-- {
			tabs[j], tabs[j-1] = tabs[j-1], tabs[j]
		}
	}
}