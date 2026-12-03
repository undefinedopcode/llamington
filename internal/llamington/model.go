package llamington

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/x/ansi"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/remote"
	"github.com/undefinedopcode/ollama-acp/internal/version"
)

// Version is the current version of llamington, shared with the server via
// internal/version (override with -ldflags at build time).
var Version = version.Version

// ChatMessage represents a message in the chat.
type ChatMessage struct {
	Role      string // "user", "assistant", "system", "tool", "image"
	Content   string
	Timestamp time.Time
	ToolCall  *ToolCallState

	// Preview is a pre-rendered ANSI image preview shown verbatim by renderChat
	// for the "image" role (pasted/loaded images). It is not re-wrapped or
	// re-styled; the surface painter leaves it alone so its per-cell colors win
	// over the theme background.
	Preview string

	// Mouse hit-testing (click-to-copy). RenderY is the true line offset of
	// this message's block within the rendered chat string; RenderHeight is its
	// line span. Set by renderChat from the builder's newline counts so the
	// range can never drift from the actual layout.
	RenderY      int
	RenderHeight int

	// Markdown render cache. glamour rendering is the most expensive step in
	// renderChat, and a long transcript re-renders every committed assistant
	// message on each state change. Cache the rendered output keyed by the
	// inputs that affect it (content, wrap width, theme) so unchanged messages
	// are reused. mdCacheValid is false when the cache must be rebuilt.
	mdRendered   string
	mdCacheKey   string // content + "|" + width + "|" + theme
	mdCacheValid bool
	// layout is the row model behind mdRendered: one entry per drawn line,
	// recording the structural indent and soft breaks so a drag selection can
	// copy the content accurately (see layout.go and selection.go).
	layout *mdLayout

	// codeBlocks maps the fenced code blocks in this message to line ranges
	// within its rendered output, so a click inside one copies just the code
	// rather than the whole message. Computed with the markdown render and
	// cached with it, since locating the blocks means scanning the rendered
	// lines and both share the same invalidation.
	codeBlocks []codeBlock
}

// ToolCallState tracks a tool call's status.
type ToolCallState struct {
	ID        string
	Title     string
	Kind      string
	Status    string
	RawInput  string
	RawOutput string
	Expanded  bool
	// UserToggled is set when the user has manually expanded/collapsed this
	// tool via click or keybinding. Auto-collapse (of stale read-only tools
	// once the turn moves on) never touches a user-toggled tool, so a manual
	// choice always wins over the heuristic defaults.
	UserToggled bool
	// StartedAt is when this tool call first appeared, and Duration how long
	// it took to reach a terminal status. Every update rebuilds the state
	// struct, so StartedAt is carried across updates the way Expanded is;
	// Duration is stamped once, on the transition to completed or failed, so
	// it stops counting rather than growing for the rest of the session.
	// Both are zero for tools restored from a transcript, which have no
	// timing to recover — those simply show no badge.
	StartedAt time.Time
	Duration  time.Duration

	// For mouse click detection
	RenderY      int // Y position in chat content
	RenderHeight int // Height of rendered box

	// Rendered-details cache. An expanded block's body (diff highlighting,
	// output previews, the subagent card) is the most expensive part of
	// renderChat by a wide margin, and edit blocks stay expanded for the life
	// of the session — so without this every transcript render re-highlighted
	// every diff ever made. The key holds everything the body depends on;
	// detailsValid is false when it must be rebuilt (see renderToolDetailsCached).
	detailsRendered string
	detailsKey      toolDetailsKey
	detailsValid    bool
}

// toolDetailsKey is the set of inputs that determine renderToolDetails' output
// for a tool call: the chat width (wrapping), the theme (colors and chroma
// style), and the call's own title, status and raw payloads. Comparing the raw
// strings is cheap in the common case — the same backing string is compared to
// itself — and exact in the rare one.
type toolDetailsKey struct {
	width     int
	theme     string
	title     string
	status    string
	rawInput  string
	rawOutput string
}

// Model is the main bubbletea model.
type Model struct {
	// Connection
	client     *Client
	handlers   *Handlers
	stores     Stores            // shared subsystem handles the TUI itself reads from
	inProcOpts []InProcessOption // in-process engine options to re-apply on /model switch; nil in external mode
	sessionID  string
	connected  bool
	cwd        string
	config     *Config

	// Channel for RPC messages
	teaChan chan tea.Msg

	// UI dimensions
	width  int
	height int

	// Chat state
	messages      []ChatMessage
	streamBuffer  *strings.Builder
	pendingPrompt bool
	toolCalls     map[string]*ToolCallState

	// Components
	viewport viewport.Model
	textarea textarea.Model
	spinner  spinner.Model
	styles   Styles

	// Permission dialog (nil if not showing)
	permDialog *PermissionDialog

	// Llamington Remote: the hub (nil when the build has none), the number of
	// phones attached (status chip), and the /remote dialog. See remote.go.
	remote        *remote.Hub
	remoteClients int
	remoteDialog  *RemoteDialog
	// Workflow poll for the phones: generation of the live chain, and whether
	// one is running. See startRemoteWorkflowPoll.
	remoteWfPollGen int
	remoteWfPolling bool

	// Model selection dialog (nil if not showing)
	modelDialog *ModelDialog

	// Command picker dialog (nil if not showing)
	cmdDialog *CommandDialog

	// System prompt editor dialog (nil if not showing)
	promptDialog *PromptDialog

	// Session resume dialog (nil if not showing)
	sessionDialog *SessionDialog

	// Task dialog (nil if not showing)
	taskDialog *TaskDialog

	// Workflow dialog (nil if not showing)
	workflowDialog *WorkflowDialog
	// workflowPollGen is bumped each time the workflow dialog opens; a
	// WorkflowPollMsg carrying an older generation is ignored so only one
	// poll chain runs per open dialog.
	workflowPollGen int

	// Artifact browser (nil if not showing)
	artifactDialog *ArtifactDialog

	// Question dialog (nil if not showing)
	questionDialog *QuestionDialog

	// Transcript search dialog (nil if not showing)
	searchDialog *SearchDialog

	// Keyboard/mouse cheatsheet (nil if not showing)
	helpDialog *HelpDialog

	// Settings browser (nil if not showing)
	settingsDialog *SettingsDialog

	// Path to ollama-acp binary for model switching
	acpPath string

	// Markdown renderer for assistant messages
	mdRenderer *glamour.TermRenderer
	// mdWidth is the column budget markdown is laid out to (see
	// updateMarkdownRenderer); glamour itself no longer wraps.
	mdWidth int

	// chatContent is the string most recently handed to the chat viewport,
	// kept so a drag selection can be resolved against exactly what is on
	// screen (the viewport does not expose its lines).
	chatContent string

	// sel is the in-progress or most recent drag selection over the chat.
	sel selection

	// Error state
	lastError string

	// Transient "Copied N chars" confirmation shown in the status line after a
	// click-to-copy; cleared by a CopyFlashClearMsg tick.
	copyFlash string

	// hoveredToolID is the tool call currently under the mouse pointer, or ""
	// when the pointer is off the transcript. Tool headers are clickable
	// (click toggles expansion) but nothing said so; underlining the hovered
	// header makes the affordance visible. Tracked as an ID rather than an
	// index so it survives the transcript growing underneath the pointer, and
	// the chat is only re-rendered when the value actually changes — motion
	// events arrive per cell, and re-rendering on each would be wasteful.
	hoveredToolID string

	// Slash commands from agent
	commands []acp.SlashCommand

	// Current theme name
	themeName string

	// mouseEnabled tracks whether mouse reporting is on. It is on at startup
	// (main passes tea.WithMouseCellMotion), which is what powers click-to-
	// copy, tool toggling, hover and drag selection (selection.go) — but it
	// also means the terminal never makes a native selection of its own, so
	// selecting across the status row or the input box needs the terminal's
	// Shift override, and not every terminal offers that. /mouse turns
	// reporting off so native selection works, and back on again.
	mouseEnabled bool

	// Input history
	history *History

	// Track if banner has been shown
	bannerShown bool

	// Banner random state. The face, tip and sprinkle rows are chosen once
	// when a banner marker is created so the banner stays stable across
	// re-renders (keystrokes, resize, /theme); styling and wrapping are then
	// applied fresh from the current theme/width inside renderChat.
	bannerFace  string
	bannerTip   string
	bannerLine2 string
	bannerLine4 string

	// Custom commands loaded from .llamington/commands/
	customCommands []CustomCommand

	// Pending images queued for the next prompt (via /image or clipboard paste).
	pendingImages []PendingImage

	// Active plan, mirrored from the agent's plan_update notifications so the
	// TUI can show a progress chip in the status line and a full plan dialog on
	// demand. nil means no plan has been created (or it was cleared).
	plan *acp.PlanUpdate
	// planDialog, when non-nil, is the open plan dialog (a centered overlay
	// showing the full step list). Opened by Ctrl+P or by clicking the plan
	// chip in the status row.
	planDialog *PlanDialog

	// turnStart is when the in-flight turn began, or the zero time when no
	// turn is running. Kept in step with pendingPrompt by syncTurnClock rather
	// than set at each of the several places that start or end a turn, so a
	// new path can't forget to wind or stop the clock.
	turnStart time.Time

	// lastTurnEnd is how the last turn ended (its stop reason, "error" or
	// "cancelled"), or "" while a turn runs or before the first one. The
	// terminal's program status (rexstatus.go) reads it to tell a finished
	// turn from a failed or cancelled one.
	lastTurnEnd string
	// lastTurnErr is the error that ended the last turn, kept apart from
	// lastError because the error toast clears that one.
	lastTurnErr string
	// asyncTurn is set while a turn the TUI didn't start (cron fire,
	// workflow notification, background-subagent completion) is streaming
	// or running tools, and cleared by its finalize marker. The program
	// status reports it as working.
	asyncTurn bool

	// Status line info
	gitBranch        string
	turnCount        int
	contextTokens    int // Estimated tokens used
	contextMaxTokens int // Max context size

	// liveModel is the friendly label of the currently active model as reported
	// by the server via context_info updates. It is set so the status line and
	// banner stay correct after a server-side /model switch, which updates the
	// agent in place and never touches m.config. Empty until the server first
	// reports it; callers fall back to m.config.ActiveModel().
	liveModel string

	// Listener guard: ensures only one goroutine reads teaChan at a time.
	// Without this, every Update() call spawns a new blocking goroutine,
	// leaking thousands of goroutines over a session and causing GC freezes.
	listening *atomic.Bool

	// Live-streaming render state. During a turn the committed transcript is
	// rendered once and cached in streamStatic; each throttled StreamTickMsg
	// then re-renders only the growing streamBuffer on top of that prefix, so
	// we never re-render the whole transcript per token.
	streamStatic        string // cached render of committed messages (the prefix)
	streamStaticValid   bool   // whether streamStatic is current
	streamRenderPending bool   // a StreamTickMsg is already scheduled
	// Adaptive streaming cadence. We measure the gap between consecutive
	// agent-message chunks to pick the throttled render interval: a fast
	// interval when tokens arrive in a burst (snappier, ~25 fps) and a slow
	// interval when they trickle in or stall (gentler on the CPU, ~4 fps).
	// Hysteresis (two thresholds) keeps the mode from flapping on every chunk.
	streamTickFast bool      // current mode: true = fast interval
	lastChunkAt    time.Time // arrival time of the most recent chunk
	// streamFlushedIdx is the index in m.messages of the assistant message the
	// most recent PromptDoneMsg flushed from streamBuffer. The final streaming
	// chunk can be delivered to the UI after PromptDoneMsg (the two Cmd results
	// race in bubbletea's batched-cmd delivery: notifyWG.Wait() guarantees the
	// chunk is queued into teaChan before the RPC response returns, but the
	// listenForMessages Cmd reading teaChan may not have delivered it yet when
	// PromptDoneMsg is processed). Without this, that late chunk is dropped by
	// the stray-chunk guard and the assistant message renders truncated. So a
	// chunk arriving after the turn ends appends to this message instead of
	// being discarded. Cleared on the next sendPrompt so it only catches the
	// just-finished turn's stragglers. -1 means no message to merge into.
	streamFlushedIdx int

	// stragglerWindowOpen is true between PromptDoneMsg (user turn flush) and
	// the agent_message finalize marker. During this window, a chunk arriving
	// with no flush target (streamFlushedIdx == -1) is a genuine late straggler
	// and is dropped — it belongs to a turn that already ended. Once the
	// agent_message marker arrives (or a new sendPrompt starts), the window
	// closes; a subsequent chunk with no flush target is then the FIRST chunk
	// of a new async turn (cron fire, workflow notification, background
	// subagent) and must accumulate in streamBuffer for the marker to flush.
	// Without this distinction, the first chunk of an async turn would either
	// be dropped (text lost) or append to the prior turn's message (the
	// "notification merged into the previous reply" bug).
	stragglerWindowOpen bool
	// stragglerGen numbers each opening of the straggler window so a stale
	// StragglerWindowCloseMsg tick (from an earlier turn) can't close a newer
	// window early.
	stragglerGen int
	// turnFinalized records that the in-flight user turn's agent_message
	// marker was already processed. The server sends the marker BEFORE the
	// prompt RPC response, and notifyWG guarantees it is queued in teaChan
	// ahead of PromptDoneMsg, so it usually arrives first — PromptDoneMsg must
	// then not open the straggler window, because nothing would ever close it
	// and the next async turn's chunks (e.g. a Claude Code background-task
	// completion) would be dropped as stragglers.
	turnFinalized bool

	// resumePath, when non-empty, holds the transcript path of the most recent
	// main session to resume on startup (set by the -continue CLI flag). It is
	// consumed once on the first ConnectedMsg: the conversation is loaded via
	// loadSession and the field cleared. Subagent transcripts are excluded
	// because ListSessions only returns top-level sessions.
	resumePath string
}

// chatViewportHeight is the row budget the chat viewport gets (terminal height
// minus the status row + input box).
const chatViewportHeightOff = 6

// chatWidth returns the width the chat viewport is laid out at. With the plan
// moved to a dialog, the chat always spans the full terminal width — the plan
// never compresses it.
func (m Model) chatWidth() int {
	w := m.width
	if w < 20 {
		w = 20
	}
	return w
}

// streamRenderIntervalFast is used while tokens arrive in a burst; the slow
// interval is used once they trickle in or stall. The gap thresholds below
// decide which one applies (with hysteresis between them).
const (
	streamRenderIntervalFast = 40 * time.Millisecond  // ~25 fps during bursts
	streamRenderIntervalSlow = 250 * time.Millisecond // ~4 fps during trickle/silence

	// Hysteresis bands for the inter-chunk gap (measured between consecutive
	// agent-message chunks). Below fastGap → fast mode; above slowGap → slow
	// mode; in between, hold the current mode.
	streamGapFast = 120 * time.Millisecond
	streamGapSlow = 400 * time.Millisecond
)

// NewModel creates a new TUI model.
func NewModel(client *Client, handlers *Handlers, stores Stores, inProcOpts []InProcessOption, config *Config, teaChan chan tea.Msg, cwd, acpPath string) Model {
	ta := textarea.New()
	ta.Placeholder = "Type a message..."
	ta.Focus()
	ta.CharLimit = 0
	ta.SetHeight(3)
	ta.ShowLineNumbers = false

	sp := spinner.New()
	sp.Spinner = spinner.Spinner{
		Frames: []string{"⣾ ", "⣽ ", "⣻ ", "⢿ ", "⡿ ", "⣟ ", "⣯ ", "⣷ "},
		FPS:    time.Second / 4, // 4 FPS — gentle on CPU while still animated
	}

	// Resolve the startup theme: an explicit config theme wins, otherwise pick
	// dark vs light from the terminal background (THEME-7). applyTheme below
	// installs every theme-dependent piece of state.
	themeName := detectDefaultTheme(config.Theme)

	// Load input history
	history := NewHistory(500)
	history.Load()

	// Load custom commands from ~/.llamington/commands/ and ./.llamington/commands/
	var globalCmdDir string
	if homeDir, err := os.UserHomeDir(); err == nil {
		globalCmdDir = filepath.Join(homeDir, ".llamington", "commands")
	}
	projectCmdDir := filepath.Join(cwd, ".llamington", "commands")
	customCommands := LoadCommands(globalCmdDir, projectCmdDir)

	m := Model{
		client:           client,
		handlers:         handlers,
		stores:           stores,
		inProcOpts:       inProcOpts,
		config:           config,
		teaChan:          teaChan,
		cwd:              cwd,
		acpPath:          acpPath,
		messages:         []ChatMessage{},
		streamBuffer:     &strings.Builder{},
		toolCalls:        make(map[string]*ToolCallState),
		textarea:         ta,
		spinner:          sp,
		history:          history,
		customCommands:   customCommands,
		listening:        &atomic.Bool{},
		mouseEnabled:     true, // main starts the program with mouse reporting on
		streamFlushedIdx: -1,
	}
	// Install styles, spinner, textarea styling and the markdown renderer for
	// the resolved theme through the single applyTheme entry point.
	m.applyTheme(themeName)
	return m
}

// applyTheme rebuilds every theme-dependent piece of model state from the named
// theme: the style set, spinner style, textarea styles, and the markdown
// renderer, and it invalidates the cached streaming transcript. It is the one
// place theming is applied, called from both NewModel and the /theme handler so
// no stateful consumer can be missed.
func (m *Model) applyTheme(name string) tea.Cmd {
	m.themeName = name
	m.styles = GetTheme(name)
	m.spinner.Style = m.styles.Spinner
	cmd := m.applyTextareaStyles()
	m.updateMarkdownRenderer()
	// The viewport and textarea deliberately carry no background style: View()
	// paints the theme surface over the whole composed frame in one pass (see
	// surface.go), so /theme needs no per-component background refresh here.
	// The cached streaming transcript prefix was rendered with the previous
	// theme's styles and must be rebuilt (mirrors the resize path).
	m.streamStaticValid = false
	// Per-message markdown caches were rendered under the previous theme;
	// the cache key includes themeName so they'll miss on next render, but
	// clearing mdCacheValid avoids holding stale rendered strings.
	m.invalidateMarkdownCaches()
	return cmd
}

// invalidateMarkdownCaches marks every committed message's cached markdown
// render stale. Called on theme change and terminal resize, both of which
// change glamour's wrap width or color inputs. The next renderChat rebuilds
// each cache entry lazily.
func (m *Model) invalidateMarkdownCaches() {
	for i := range m.messages {
		m.messages[i].mdCacheValid = false
		// Same reasoning for the tool-details cache: its key includes width
		// and theme so it would miss anyway, but dropping the stale string
		// frees it now rather than on the next render.
		if tc := m.messages[i].ToolCall; tc != nil {
			tc.detailsValid = false
			tc.detailsRendered = ""
		}
	}
}

// applyTextareaStyles themes the input textarea from the active palette so the
// prompt gutter, typed text, placeholder and cursor follow /theme (THEME-8).
//
// The trailing Focus/Blur call is load-bearing, not a state change. A bubbles
// textarea renders through an unexported *Style pointer that Focus() and Blur()
// aim at FocusedStyle or BlurredStyle; assigning to those fields afterwards
// does not move the pointer. NewModel focuses the textarea before copying it
// into the Model struct, so the pointer aimed at the pre-copy local's
// FocusedStyle and every assignment here landed on a struct nothing rendered
// from — the input drew with bubbles' stock styles (including an opaque black
// cursor-line background) no matter what the theme said. Re-focusing re-aims
// the pointer at this Model's styles.
//
// The returned Cmd restarts cursor blinking, which Focus() interrupts. Callers
// that can thread a Cmd should return it; NewModel need not, because Init
// issues textarea.Blink anyway.
func (m *Model) applyTextareaStyles() tea.Cmd {
	m.textarea.FocusedStyle.Prompt = m.styles.InputPrompt
	m.textarea.FocusedStyle.Text = m.styles.InputText
	m.textarea.FocusedStyle.Placeholder = m.styles.InputPlaceholder
	m.textarea.FocusedStyle.CursorLine = m.styles.InputText
	m.textarea.FocusedStyle.EndOfBuffer = m.styles.InputPlaceholder
	m.textarea.BlurredStyle.Prompt = m.styles.StatusInfo
	m.textarea.BlurredStyle.Text = m.styles.InputText
	m.textarea.BlurredStyle.Placeholder = m.styles.InputPlaceholder
	m.textarea.BlurredStyle.CursorLine = m.styles.InputText
	m.textarea.BlurredStyle.EndOfBuffer = m.styles.InputPlaceholder
	m.textarea.Cursor.Style = m.styles.InputCursor

	if m.textarea.Focused() {
		return m.textarea.Focus()
	}
	m.textarea.Blur()
	return nil
}

// applyShellModePrompt recolors the textarea's left prompt bar (the thick
// border strip the bubbles textarea draws as its Prompt) to flag shell mode.
// When the current input begins with "!", submitting runs it in the local
// shell rather than prompting the model — a destructive-enough change that
// the subtle "Shell mode" status label alone is easy to miss. Turning the bar
// red makes the mode change obvious at a glance.
//
// It is called from Update after the textarea has digested the latest
// keystroke, so the recolor tracks the input character-by-character on the
// next View(). It re-focuses the textarea for the same reason
// applyTextareaStyles does: a bubbles textarea renders through an unexported
// *Style pointer aimed at FocusedStyle by Focus(), and Update receives the
// model by value, so the copy's pointer still aims at the previous copy's
// FocusedStyle and assigning to this copy's FocusedStyle.Prompt would land
// somewhere nothing renders from. Re-focusing re-aims it.
//
// Focus() also returns a fresh BlinkCmd, but we deliberately DROP it. The
// textarea's own blink loop is already sustained by the cmd its Update returns
// (threaded back at the call site). Re-issuing Focus()'s BlinkCmd here would
// schedule an extra blink tick every time one fires, and because this branch
// runs for every message — including BlinkMsg — the count doubles each tick
// (1 -> 2 -> 4 -> ...), pegging the CPU within seconds. Only call Focus() for
// its side effect of re-aiming the style pointer; never re-batch its cmd.
//
// The bar is only recolored while the textarea is actually interactive: when
// a prompt is in flight (pendingPrompt) or the session is disconnected, the
// input is not accepting a shell command, so the accent color is restored to
// avoid a stale red bar.
func (m *Model) applyShellModePrompt() {
	shell := m.connected && !m.pendingPrompt && strings.HasPrefix(m.textarea.Value(), "!")
	if shell {
		m.textarea.FocusedStyle.Prompt = m.styles.ErrorStyle
	} else {
		m.textarea.FocusedStyle.Prompt = m.styles.InputPrompt
	}
	if m.textarea.Focused() {
		// Re-aim the textarea's *Style pointer at this copy's FocusedStyle so
		// the recolor reaches the renderer. Discard the returned BlinkCmd —
		// see the docstring above.
		_ = m.textarea.Focus()
	}
}

// Init initializes the model.
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		textarea.Blink,
		m.spinner.Tick,
		m.listenForMessages(),
		m.initializeConnection(),
	)
}

func (m Model) listenForMessages() tea.Cmd {
	if !m.listening.CompareAndSwap(false, true) {
		return nil // listener already active
	}
	return func() tea.Msg {
		msg := <-m.teaChan
		m.listening.Store(false)
		return msg
	}
}

func (m Model) initializeConnection() tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		if err := m.client.Initialize(ctx); err != nil {
			return ErrorMsg{Err: err}
		}

		// Forward RAG config from llamington settings to the server
		ragCfg := m.config.RAG.ToSession()
		sessionID, err := m.client.NewSession(ctx, m.cwd, m.config.MCPServers, m.config.HiddenTools, nil, m.config.MaxTurns, ragCfg, m.config.AllowedBashPrefixes, m.config.AutoMode.ToSessionConfig(), m.config.VisionProxy.ToSessionConfig(), 0, "")
		if err != nil {
			return ErrorMsg{Err: err}
		}

		return ConnectedMsg{SessionID: sessionID}
	}
}

// SetResumePath configures the model to resume the transcript at path once the
// connection is established. It is used by the -continue CLI flag: main.go
// resolves the newest main-session transcript (subagent transcripts are
// excluded by ListSessions) and hands the path here so the first ConnectedMsg
// triggers a loadSession. Safe to call on the value receiver returned by
// NewModel before the program starts.
func (m *Model) SetResumePath(path string) {
	m.resumePath = path
}

// closeStaleToolCalls drops any tool call still marked pending or in_progress
// from the tracking map when a turn ends. Nothing can still be running once
// the turn is over, but a tool whose terminal update never arrived (or
// arrived under a different ToolCallID — a server-side ID-matching bug the
// claude code provider exposed) would otherwise sit in m.toolCalls forever
// and accumulate in the status line's "running Edit, Edit, ..." label on
// every subsequent turn. Entries with a terminal status stay: completed and
// failed tools are referenced by transcript messages. Dropped entries carry
// no message (messages are only appended on completed/failed), and a late
// terminal update for a dropped ID is simply treated as new and re-tracked,
// which is the correct outcome anyway.
func (m *Model) closeStaleToolCalls() {
	for id, tc := range m.toolCalls {
		if tc.Status == "pending" || tc.Status == "in_progress" {
			delete(m.toolCalls, id)
		}
	}
}

// setChatContentFollow replaces the chat viewport's content, auto-scrolling to
// the bottom only when the viewport was already at the bottom beforehand
// ("follow mode"). Agent-driven updates (streaming ticks, tool-call updates,
// turn completion, async errors, shell-command results) must use this instead
// of an unconditional GotoBottom: when the user has scrolled up to read
// earlier messages, new content arriving must not yank them back to the
// bottom. SetContent preserves the viewport's YOffset (clamping only if the
// content shrank), so the user's reading position holds; once they scroll
// back to the bottom, following resumes automatically. User-initiated paths
// (sending a prompt, cancelling, resuming a session) still jump to the bottom
// unconditionally — the user asked for what's about to appear there.
func (m *Model) setChatContentFollow(content string) {
	follow := m.viewport.AtBottom()
	m.setChatContent(content)
	if follow {
		m.viewport.GotoBottom()
	}
}

// Update handles messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Typing drops a lingering selection highlight.
		m.clearSelection()
		// Handle dialogs first: a single active dialog owns all key input.
		if d := m.activeDialog(); d != nil {
			return d.Update(m, msg)
		}

		// A paste that is nothing but image file paths (what Rex types after
		// uploading an image pasted on a Mac or phone, or what a terminal
		// types for dropped files) attaches the images instead of the text.
		if msg.Paste && !m.pendingPrompt && m.attachPastedImages(string(msg.Runes)) {
			return m, m.listenForMessages()
		}

		switch msg.Type {
		case tea.KeyCtrlC:
			// Cancel current prompt, don't quit (use /exit to quit)
			m.cancelTurn()
			return m, nil
		case tea.KeyCtrlO:
			// Open model dialog if not in pending prompt and have models
			if !m.pendingPrompt && len(m.config.Models) > 0 {
				m.modelDialog = &ModelDialog{
					Models:   m.config.Models,
					Selected: m.config.SelectedIndex(),
				}
			}
		case tea.KeyF1:
			m.showHelpDialog()
			return m, m.listenForMessages()
		case tea.KeyF2, tea.KeyCtrlG:
			// Open the settings browser. Two bindings because neither alone
			// covers both habits: F2 sits next to F1's help and cannot collide
			// with anything, and Ctrl+G is reachable without leaving the home
			// row. Ctrl+, is the desktop convention but is not an ASCII
			// control code, so terminals cannot deliver it.
			m.showSettingsDialog()
			return m, m.listenForMessages()
		case tea.KeyCtrlF:
			// Open transcript search. Available even during a pending prompt so
			// you can look back while the model is working; the dialog owns keys.
			if m.searchDialog == nil {
				m.searchDialog = newSearchDialog()
			}
		case tea.KeyCtrlP:
			// Toggle the plan dialog: a centered overlay showing the full step
			// list. The plan never compresses the chat; Ctrl+P summons the
			// detail on demand (same as clicking the plan chip in the status
			// row). A no-op when no plan is active.
			if m.plan != nil {
				if m.planDialog == nil {
					m.planDialog = &PlanDialog{ScrollOffset: 0}
				} else {
					m.planDialog = nil
				}
			}
			return m, nil
		case tea.KeyEnter:
			// Plain Enter sends message; Alt+Enter inserts newline
			// Note: Shift+Enter detection varies by terminal - Alt+Enter is more reliable
			if !msg.Alt && !m.pendingPrompt {
				return m.sendPrompt()
			}
			// Alt+Enter (or other modified Enter): insert newline
			if msg.Alt {
				m.textarea.InsertString("\n")
				return m, nil
			}
		case tea.KeyCtrlV:
			// Try image paste from clipboard before falling through to text paste.
			if !m.pendingPrompt {
				img, err := loadImageFromClipboard()
				if err == nil && img != nil {
					m.pendingImages = append(m.pendingImages, *img)
					m.messages = append(m.messages, m.imageMessage(*img, "Image pasted from clipboard"))
					m.setChatContent(m.renderChat())
					m.viewport.GotoBottom()
					return m, m.listenForMessages()
				}
			}
			// Fall through to textarea for normal text paste.
		case tea.KeyTab:
			// Toggle tool expansion (last tool only)
			m.toggleLastToolExpansion()
			m.setChatContent(m.renderChat())
		case tea.KeyShiftTab:
			// Toggle all tool expansions
			m.toggleAllToolExpansion()
			m.setChatContent(m.renderChat())
		case tea.KeyUp:
			// Navigate history (only when textarea is single line or at top)
			if !m.pendingPrompt && m.textarea.Line() == 0 {
				if newInput, ok := m.history.Up(m.textarea.Value()); ok {
					m.textarea.SetValue(newInput)
					m.textarea.CursorEnd()
					return m, nil
				}
			}
		case tea.KeyDown:
			// Navigate history (only when at bottom of textarea)
			lines := strings.Count(m.textarea.Value(), "\n")
			if !m.pendingPrompt && m.textarea.Line() == lines {
				if newInput, ok := m.history.Down(m.textarea.Value()); ok {
					m.textarea.SetValue(newInput)
					m.textarea.CursorEnd()
					return m, nil
				}
			}
		case tea.KeyCtrlUp:
			// Jump to the previous message boundary. Line and page scrolling
			// land wherever the arithmetic puts them, which in a transcript of
			// tool blocks and long replies means hunting for where the thing
			// you wanted actually starts.
			m.scrollToAdjacentMessage(-1)
			return m, nil
		case tea.KeyCtrlDown:
			m.scrollToAdjacentMessage(+1)
			return m, nil
		case tea.KeyPgUp:
			// PgUp/PgDn scroll the chat viewport and are not bound by the
			// bubbles textarea, so they work regardless of whether the input
			// is single- or multi-line.
			m.viewport.PageUp()
			return m, nil
		case tea.KeyPgDown:
			m.viewport.PageDown()
			return m, nil
		case tea.KeyCtrlU:
			// Half-page scroll. The textarea does not bind Ctrl-U, so this is
			// safe during multi-line editing.
			m.viewport.HalfPageUp()
			return m, nil
		case tea.KeyCtrlD:
			m.viewport.HalfPageDown()
			return m, nil
		case tea.KeyHome:
			// Home/End: jump to top/bottom of chat when input is single-line;
			// otherwise let the textarea move the caret within the input.
			if strings.Count(m.textarea.Value(), "\n") == 0 {
				m.viewport.GotoTop()
				return m, nil
			}
		case tea.KeyEnd:
			if strings.Count(m.textarea.Value(), "\n") == 0 {
				m.viewport.GotoBottom()
				return m, nil
			}
		case tea.KeyRunes:
			// Check if "/" is typed at the start of empty input to show command picker
			if len(msg.Runes) == 1 && msg.Runes[0] == '/' && m.textarea.Value() == "" && !m.pendingPrompt {
				m.showCommandDialog()
				return m, m.listenForMessages()
			}
			// "?" on an empty prompt opens the cheatsheet, mirroring the "/"
			// picker. Gated on an empty input so a message that merely starts
			// with a question mark still types normally.
			if len(msg.Runes) == 1 && msg.Runes[0] == '?' && m.textarea.Value() == "" {
				m.showHelpDialog()
				return m, m.listenForMessages()
			}
		}

	case tea.MouseMsg:
		// A dialog is modal and owns the pointer while it is open. Dialogs
		// that present a selectable list handle the event (hover, click,
		// wheel); any other open dialog swallows it. Either way it must not
		// reach the chat hit-testing below — before this, a click on a dialog
		// fell through and copied the transcript message behind it.
		if d := m.activeDialog(); d != nil {
			// A scrolling document takes the wheel first. The artifact
			// browser is both kinds of dialog — a list, and a reader once a
			// document is open — and scrollBy reports false in the list view
			// so the wheel still moves the cursor there.
			if m.dialogWheel(d, msg) {
				return m, m.listenForMessages()
			}
			if sl, ok := d.(selectList); ok {
				return m.dialogMouse(sl, msg)
			}
			return m, m.listenForMessages()
		}

		// Track which tool header the pointer is over so its name can be
		// underlined. Done before the click handling below so a click also
		// leaves the hover state correct.
		if m.updateHover(msg) {
			m.setChatContentFollow(m.renderChat())
		}

		// A left press in the chat anchors a drag selection; motion while the
		// button is held extends it. Release below decides between a drag
		// (copy the selection) and a click (toggle a tool, copy a message).
		if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
			if msg.Y < m.height-chatViewportHeightOff {
				m.selectionPress(msg.X, msg.Y)
			} else {
				m.clearSelection()
			}
		}
		if msg.Action == tea.MouseActionMotion {
			m.selectionMove(msg.X, msg.Y)
		}

		// Only handle mouse release (click complete) to avoid double-toggle
		if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionRelease {
			if cmd, consumed := m.selectionRelease(); consumed {
				// A drag ended (copy what it covered) or a click dismissed a
				// highlight: neither is a click on what is under the pointer.
				if cmd != nil {
					cmds = append(cmds, cmd)
				}
			} else {
				// The status row sits one line below the chat area. Its chips
				// (model name, task count, running workflows, the plan chip, the
				// scroll indicator) each label something you would then want to
				// open, so clicking one opens it.
				if msg.Y == m.height-chatViewportHeightOff {
					if cmd, handled := m.runStatusAction(m.statusLayoutOf().ActionAt(msg.X)); handled {
						if cmd != nil {
							cmds = append(cmds, cmd)
						}
						return m, tea.Batch(cmds...)
					}
				}

				// Check if click is in the chat column: above the status bar and
				// input. The chat spans the full terminal width.
				viewportHeight := m.height - chatViewportHeightOff
				if msg.Y < viewportHeight {
					// Tool blocks take precedence: a click on a tool header toggles
					// its expansion and is not also treated as copy-to-clipboard.
					if m.handleToolClick(msg.Y) {
						m.setChatContent(m.renderChat())
					} else if cmd := m.handleMessageClick(msg.Y); cmd != nil {
						// Copy the clicked message's text to the clipboard. The
						// actual clipboard write runs as a tea.Cmd (a goroutine)
						// so shelling out to pbcopy/xclip/wl-copy can't block the
						// UI. The Cmd returns a CopyFlashMsg carrying either a
						// "✓ Copied N chars" confirmation or a failure reason,
						// which the CopyFlashMsg case renders and schedules to
						// clear.
						cmds = append(cmds, cmd)
					}
				}
			}
		}
		// Scroll wheel scrolls the chat (the plan dialog, when open, owns its
		// own scrolling and is closed by the modal key handling above).
		if msg.Button == tea.MouseButtonWheelUp {
			m.viewport.LineUp(3)
		} else if msg.Button == tea.MouseButtonWheelDown {
			m.viewport.LineDown(3)
		}

	case RemotePromptMsg:
		return m.handleRemotePrompt(msg)

	case RemoteCancelMsg:
		m.cancelTurn()

	case RemoteAnswerMsg:
		m.handleRemoteAnswer(msg)

	case RemoteClientsMsg:
		m.remoteClients = msg.N
		// The first phone to attach starts the workflow poll; the chain
		// stops itself once the last one leaves.
		if msg.N > 0 && !m.remoteWfPolling {
			cmds = append(cmds, m.startRemoteWorkflowPoll())
		}

	case RemoteWorkflowPollMsg:
		if msg.Gen != m.remoteWfPollGen {
			break
		}
		if m.remoteClients == 0 || m.remote == nil {
			m.remoteWfPolling = false
			break
		}
		busy := m.syncRemoteWorkflows()
		cmds = append(cmds, m.scheduleRemoteWorkflowPoll(busy))

	case RemoteRoleMsg:
		// Nothing to store: the hub reports its role when asked. The
		// message exists so the frame repaints when the role changes.

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		chatH := msg.Height - chatViewportHeightOff
		if chatH < 1 {
			chatH = 1
		}
		// Keep the reading position across a resize. Replacing the viewport
		// reset it to the top, so a resize right after a resumed transcript
		// loaded (a restored Rex pane gets its final size after starting)
		// showed the start of the conversation instead of its end. A view at
		// the bottom stays at the bottom; one scrolled up keeps its place
		// proportionally, since rewrapping changes the line count.
		firstSize := m.viewport.Width == 0 && m.viewport.Height == 0
		follow := firstSize || m.viewport.AtBottom()
		scrollPct := m.viewport.ScrollPercent()
		if firstSize {
			m.viewport = viewport.New(m.chatWidth(), chatH)
		} else {
			m.viewport.Width = m.chatWidth()
			m.viewport.Height = chatH
		}
		m.textarea.SetWidth(msg.Width - 2)
		m.updateMarkdownRenderer()
		// Width changed: the cached streaming prefix was wrapped to the old
		// width and must be rebuilt.
		m.streamStaticValid = false
		// Per-message markdown caches were wrapped to the old width; the
		// cache key includes width so they'll miss on next render, but clear
		// them to drop the stale rendered strings.
		m.invalidateMarkdownCaches()
		// Show banner on first size message (before connection completes)
		if !m.bannerShown {
			m.bannerShown = true
			m.messages = append(m.messages, m.bannerMessage())
			// Add client-side commands immediately so /exit works even if connection fails
			m.commands = append(m.commands, offlineClientCommands()...)
		}
		m.setChatContent(m.renderChat())
		if follow {
			m.viewport.GotoBottom()
		} else if maxOff := m.viewport.TotalLineCount() - m.viewport.Height; maxOff > 0 {
			m.viewport.SetYOffset(int(scrollPct*float64(maxOff) + 0.5))
		}

	case ConnectedMsg:
		m.connected = true
		m.sessionID = msg.SessionID
		m.gitBranch = getGitBranch(m.cwd)
		m.remoteSession()
		// Add agent-provided commands
		m.commands = append(m.commands, m.client.Commands()...)
		// Add custom commands from .llamington/commands/
		for _, cc := range m.customCommands {
			m.commands = append(m.commands, acp.SlashCommand{
				Name:        cc.Name,
				Description: cc.Description,
				Args:        cc.Args,
			})
		}
		// Add client-side commands that require a connection
		m.commands = append(m.commands, connectedClientCommands()...)
		// Sort commands alphabetically
		sort.Slice(m.commands, func(i, j int) bool {
			return m.commands[i].Name < m.commands[j].Name
		})
		// Banner already shown on WindowSizeMsg
		m.setChatContent(m.renderChat())
		m.viewport.GotoBottom()

		// If -continue was passed, resume the latest main-session transcript
		// now that the connection (and a fresh session id) is established.
		// loadSession loads the conversation and feeds it into the agent via
		// the SessionLoadedMsg handler. The path is consumed once.
		if m.resumePath != "" {
			path := m.resumePath
			m.resumePath = ""
			cmds = append(cmds, m.loadSession(path))
		}

	case DisconnectedMsg:
		m.connected = false
		m.lastError = msg.Err.Error()
		return m, tea.Quit

	case SessionUpdateMsg:
		// A re-render here only happens when the update changed committed
		// transcript content (tool calls, command output, a flushed message).
		// Streaming text chunks accumulate into streamBuffer and are drawn by
		// the throttled StreamTickMsg path instead, so we never re-render the
		// whole transcript per token (that was the O(chunks × transcript) CPU
		// storm).
		if m.handleSessionUpdate(msg.Update) {
			content := m.renderChat()
			m.streamStatic = content
			m.streamStaticValid = true
			// Follow mode: only auto-scroll if the user was already at the
			// bottom — never yank them out of scrollback they're reading.
			m.setChatContentFollow(content)
		} else if m.pendingPrompt && m.streamBuffer.Len() > 0 && !m.streamRenderPending {
			// New streaming text arrived — schedule one throttled render.
			// The interval is adaptive (set in handleSessionUpdate based on
			// the inter-chunk gap): tight during bursts, loose during trickle.
			m.streamRenderPending = true
			interval := streamRenderIntervalSlow
			if m.streamTickFast {
				interval = streamRenderIntervalFast
			}
			cmds = append(cmds, tea.Tick(interval, func(time.Time) tea.Msg {
				return StreamTickMsg{}
			}))
		}

	case StreamTickMsg:
		// Throttled live render of the in-progress streaming text. Compose the
		// cached committed-transcript prefix with a fresh render of the growing
		// buffer (re-rendered each tick so partial markdown reflows as it
		// completes), without touching the rest of the transcript.
		m.streamRenderPending = false
		if m.pendingPrompt && m.streamBuffer.Len() > 0 {
			if !m.streamStaticValid {
				m.streamStatic = m.renderChat()
				m.streamStaticValid = true
			}
			// Follow mode: keep the user's scrollback position while tokens
			// stream in; only track the growing tail when already at bottom.
			m.setChatContentFollow(m.streamStatic + m.renderStreamingBlock())
		}

	case PromptDoneMsg:
		m.pendingPrompt = false
		m.turnCount++
		m.turnEnded(msg.StopReason)
		// The turn is over: nothing is still running, so drop any tool entry
		// that never received a terminal status — otherwise it would haunt
		// the status line's "running ..." label on every later turn.
		m.closeStaleToolCalls()
		// Flush any remaining stream buffer. The final streaming chunk can
		// arrive after PromptDoneMsg (the listenForMessages Cmd reading teaChan
		// races this Cmd's result in bubbletea's batched delivery), so record
		// the flushed message's index: a late agent_message_chunk appends to it
		// instead of being dropped by the stray-chunk guard. Cleared on the
		// next sendPrompt.
		m.streamFlushedIdx = -1
		if m.streamBuffer.Len() > 0 {
			m.messages = append(m.messages, ChatMessage{
				Role:      "assistant",
				Content:   m.streamBuffer.String(),
				Timestamp: time.Now(),
			})
			m.streamFlushedIdx = len(m.messages) - 1
			m.streamBuffer.Reset()
		}
		// Open the late-straggler window: a final chunk may race ahead of
		// PromptDoneMsg. The agent_message finalize marker (sent by the
		// server after the turn) closes it. While open, a chunk with no
		// flush target is dropped (genuine straggler); once closed, a chunk
		// with no target starts a new async turn's buffer. If the marker
		// already arrived (the usual order), the turn is finalized and there
		// is nothing left to wait for — leave the window closed.
		if !m.turnFinalized {
			cmds = append(cmds, m.openStragglerWindow())
		}
		m.turnFinalized = false
		// Surface an abnormal stop reason so the turn doesn't end silently
		// (e.g. hitting the turn cap, which previously just stopped).
		if note := stopReasonNote(msg.StopReason); note != "" {
			m.messages = append(m.messages, ChatMessage{
				Role:      "system",
				Content:   note,
				Timestamp: time.Now(),
			})
		}
		// Follow mode: a turn ending while the user reads scrollback must not
		// snap them to the bottom.
		m.setChatContentFollow(m.renderChat())

	case PermissionRequestMsg:
		// The server auto-approves allowlisted bash commands before a request
		// is ever sent (see permcheck), so any permission request that reaches
		// the client genuinely needs the user's decision — show the dialog.
		// Calculate max visible based on window height
		maxVisible := m.height/2 - 8
		if maxVisible < 8 {
			maxVisible = 8
		}
		if maxVisible > 24 {
			maxVisible = 24
		}
		m.permDialog = &PermissionDialog{
			RequestID:  msg.RequestID,
			ToolCall:   msg.Request.ToolCall,
			Options:    msg.Request.Options,
			Selected:   0,
			MaxVisible: maxVisible,
		}
		m.permDialog.ContentLines = m.permDialog.prepareContent(m)

	case AskUserQuestionMsg:
		m.questionDialog = &QuestionDialog{
			RequestID: msg.RequestID,
			Questions: msg.Request.Questions,
			CurrentQ:  0,
			Selected:  0,
			Toggled:   make(map[int]bool),
			Answers:   make(map[string]string),
		}

	case ErrorMsg:
		if m.pendingPrompt {
			m.turnEnded("error")
			m.lastTurnErr = msg.Err.Error()
		}
		m.pendingPrompt = false
		m.lastError = msg.Err.Error()
		// Auto-clear the toast so it doesn't linger over the transcript; the
		// full error is appended as a transcript message below, so nothing is
		// lost when it disappears.
		cmds = append(cmds, m.scheduleErrorToastClear())
		// The turn ended (in error): sweep tool entries stuck in a non-terminal
		// status so they don't linger in the "running ..." label.
		m.closeStaleToolCalls()
		// Flush any partial stream content before showing the error. Record
		// the index so a late straggler chunk merges in (same race as
		// PromptDoneMsg).
		m.streamFlushedIdx = -1
		if m.streamBuffer.Len() > 0 {
			m.messages = append(m.messages, ChatMessage{
				Role:      "assistant",
				Content:   m.streamBuffer.String(),
				Timestamp: time.Now(),
			})
			m.streamFlushedIdx = len(m.messages) - 1
			m.streamBuffer.Reset()
		}
		// Open the straggler window (closed by agent_message, or by the
		// timeout — a failed prompt sends no marker).
		cmds = append(cmds, m.openStragglerWindow())
		m.turnFinalized = false
		// Format a helpful error message
		errContent := m.formatConnectionError(msg.Err)
		m.messages = append(m.messages, ChatMessage{
			Role:      "error",
			Content:   errContent,
			Timestamp: time.Now(),
		})
		// Follow mode: the error is also surfaced by the status-line toast
		// (lastError), so there's no need to yank a scrolled-up user down.
		m.setChatContentFollow(m.renderChat())

	case ShellCommandDoneMsg:
		// Render the captured output locally so the user sees what ran.
		out := msg.Output
		if out == "" && msg.Err == nil {
			out = "(no output)"
		}
		display := "$ " + msg.Command + "\n" + strings.TrimRight(out, "\n")
		if msg.Err != nil {
			display += "\n(exit " + msg.Err.Error() + ")"
		}
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   display,
			Timestamp: time.Now(),
		})
		// Follow mode: a long-running "!command" can complete while the user
		// reads scrollback; don't snap them to the bottom when it does.
		m.setChatContentFollow(m.renderChat())

		// Send the model a framed record: the command already ran; here is
		// its output. This lets the agent react to real state without us
		// pretending the model issued the call itself.
		framed := "I ran the following shell command directly (it has ALREADY executed; do not re-run it unless I ask):\n\n$ " + msg.Command +
			"\n\nOutput:\n" + msg.Output
		if msg.Err != nil {
			framed += "\n(non-zero exit: " + msg.Err.Error() + ")"
		}
		m.pendingPrompt = true
		m.streamStaticValid = false
		m.streamFlushedIdx = -1
		m.stragglerWindowOpen = false
		m.turnFinalized = false
		m.messages = append(m.messages, ChatMessage{
			Role:      "user",
			Content:   "! " + msg.Command,
			Timestamp: time.Now(),
		})
		m.setChatContentFollow(m.renderChat())
		return m, func() tea.Msg {
			stopReason, err := m.client.Prompt(context.Background(), m.sessionID, framed, nil)
			if err != nil {
				return ErrorMsg{Err: err}
			}
			return PromptDoneMsg{StopReason: stopReason}
		}

	case PromptLoadedMsg:
		if msg.Err != nil {
			m.messages = append(m.messages, ChatMessage{
				Role:      "system",
				Content:   "Error loading prompt: " + msg.Err.Error(),
				Timestamp: time.Now(),
			})
			m.setChatContent(m.renderChat())
		} else {
			// Create editor with the current prompt. Reserve vertical room
			// for the dialog chrome: the DialogBox adds 2 border rows + 2
			// padding rows, and Render adds the title, a blank line, a blank
			// line after the editor, and the hints line (4 more). Height 16
			// leaves the editor at roughly height-16 so the whole box sits
			// comfortably inside the frame with margin top and bottom.
			editor := textarea.New()
			editor.SetValue(msg.Prompt)
			editor.Focus()
			editor.CharLimit = 0
			editor.SetWidth(m.width - 10)
			editor.SetHeight(m.height - 16)
			editor.ShowLineNumbers = false
			m.promptDialog = &PromptDialog{Editor: editor}
		}

	case PromptSavedMsg:
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   "System prompt updated.",
			Timestamp: time.Now(),
		})
		m.setChatContent(m.renderChat())
		m.viewport.GotoBottom()

	case SessionsLoadedMsg:
		if msg.Err != nil {
			m.messages = append(m.messages, ChatMessage{
				Role:      "system",
				Content:   "Error loading sessions: " + msg.Err.Error(),
				Timestamp: time.Now(),
			})
			m.setChatContent(m.renderChat())
		} else if len(msg.Sessions) == 0 {
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   "No previous sessions found for this project.",
				Timestamp: time.Now(),
			})
			m.setChatContent(m.renderChat())
		} else {
			m.sessionDialog = &SessionDialog{
				Sessions: msg.Sessions,
				Selected: 0,
			}
		}

	case SessionLoadedMsg:
		if msg.Err != nil {
			m.messages = append(m.messages, ChatMessage{
				Role:      "system",
				Content:   "Error loading session: " + msg.Err.Error(),
				Timestamp: time.Now(),
			})
		} else {
			// Clear current messages and load conversation
			m.messages = []ChatMessage{m.bannerMessage()}
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   fmt.Sprintf("Resumed session with %d messages.", len(msg.Messages)),
				Timestamp: time.Now(),
			})

			// Convert to ACP format and load into agent context
			var contextMessages []acp.ContextMessage
			for _, convMsg := range msg.Messages {
				contextMessages = append(contextMessages, acp.ContextMessage{
					Role:       convMsg.Role,
					Content:    convMsg.Content,
					ToolName:   convMsg.ToolName,
					ToolInput:  convMsg.ToolInput,
					ToolOutput: convMsg.ToolOutput,
				})
			}

			// Load context into agent (fire and forget for now)
			go func() {
				if err := m.client.LoadContext(context.Background(), m.sessionID, contextMessages); err != nil {
					// Log error but don't block UI
					// The messages are still shown in chat
				}
			}()

			// Add conversation messages to UI
			for _, convMsg := range msg.Messages {
				if convMsg.Role == "tool" {
					// Create a tool call state for display
					toolState := &ToolCallState{
						ID:        convMsg.ToolName,
						Title:     convMsg.ToolName,
						RawInput:  convMsg.ToolInput,
						Status:    "completed",
						RawOutput: convMsg.ToolOutput,
						Expanded:  false,
					}
					m.messages = append(m.messages, ChatMessage{
						Role:      "tool",
						Timestamp: time.Now(),
						ToolCall:  toolState,
					})
				} else {
					m.messages = append(m.messages, ChatMessage{
						Role:      convMsg.Role,
						Content:   convMsg.Content,
						Timestamp: time.Now(),
					})
				}
			}
		}
		m.setChatContent(m.renderChat())
		m.viewport.GotoBottom()

	case ModelSwitchedMsg:
		// Adopt the new client here, on the Update goroutine, so m.client/m.config
		// are never mutated from the switchModel goroutine (ARCH-3 data race).
		if msg.Client != nil {
			m.client = msg.Client
		}
		m.config.SetActiveModel(msg.ModelIndex)
		// A fresh client/session starts with the newly selected model; reset the
		// live label so it reflects m.config until the new server reports in.
		m.liveModel = ""
		m.sessionID = msg.SessionID
		m.connected = true
		m.remoteSession()
		m.commands = m.client.Commands() // Refresh commands for new connection
		// Re-add client-side commands. The reassignment above dropped the ones
		// the banner added, so both halves have to come back, not just the
		// connected ones.
		m.commands = append(m.commands, offlineClientCommands()...)
		m.commands = append(m.commands, connectedClientCommands()...)
		for _, cc := range m.customCommands {
			m.commands = append(m.commands, acp.SlashCommand{
				Name: cc.Name, Description: cc.Description, Args: cc.Args,
			})
		}
		sort.Slice(m.commands, func(i, j int) bool {
			return m.commands[i].Name < m.commands[j].Name
		})
		m.gitBranch = getGitBranch(m.cwd)
		m.turnCount = 0
		// Clear chat history for fresh start
		m.messages = []ChatMessage{}
		m.streamBuffer.Reset()
		m.toolCalls = make(map[string]*ToolCallState)
		// Add banner with new model
		m.messages = append(m.messages, m.bannerMessage())
		m.messages = append(m.messages, ChatMessage{
			Role:      "system",
			Content:   fmt.Sprintf("Switched to model: %s", msg.ModelName),
			Timestamp: time.Now(),
		})
		m.setChatContent(m.renderChat())
		m.viewport.GotoBottom()

	case ModelSwitchErrorMsg:
		m.lastError = msg.Err.Error()
		cmds = append(cmds, m.scheduleErrorToastClear())
		m.messages = append(m.messages, ChatMessage{
			Role:      "system",
			Content:   "Model switch failed: " + msg.Err.Error(),
			Timestamp: time.Now(),
		})
		m.setChatContent(m.renderChat())

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		cmds = append(cmds, cmd)
		// The status row is no longer the spinner's only home: an in-flight
		// tool block spins its own bullet, so the transcript has to be
		// re-rendered for the frame to advance. Guarded on there actually
		// being a running tool, so an idle session isn't rebuilding the whole
		// chat four times a second for nothing.
		if m.hasRunningTools() {
			m.setChatContentFollow(m.renderChat())
		}

	case CopyFlashMsg:
		// Clipboard write completed (in the goroutine spawned by the click
		// handler). Show whatever it reported — either the success count or a
		// failure reason — and schedule it to clear.
		m.copyFlash = msg.Text
		cmds = append(cmds, m.scheduleCopyFlashClear())

	case settingsDetectMsg:
		// Provider detection finished off-thread. Merge, save, and report in
		// the toast slot the settings dialog already uses.
		cmds = append(cmds, m.flash(m.applyDetection(msg.proposal)))

	case CopyFlashClearMsg:
		// Clear the transient confirmation. Don't overwrite a newer flash
		// that may have arrived since this tick was scheduled.
		m.copyFlash = ""

	case StragglerWindowCloseMsg:
		// Backstop for turns that end without an agent_message marker
		// (errors, cancellation): stop treating chunks as stragglers so a
		// later async turn's text isn't dropped. Ignore ticks from an older
		// window.
		if msg.Gen == m.stragglerGen {
			m.stragglerWindowOpen = false
		}

	case ErrorToastClearMsg:
		// Clear the transient error toast. Don't overwrite a newer error
		// that may have arrived since this tick was scheduled.
		m.lastError = ""

	case WorkflowPollMsg:
		// Live refresh for the /workflows dialog. The chain ends on its own
		// when the dialog closes (no reschedule) or when a newer generation
		// has taken over.
		if m.workflowDialog != nil && msg.Gen == m.workflowPollGen {
			m.refreshWorkflowDialog()
			if m.workflowDialog != nil {
				cmds = append(cmds, m.scheduleWorkflowPoll())
			}
		}
	}

	// Keep the turn clock in step with pendingPrompt. Doing it here, once,
	// covers every path that starts or ends a turn (send, cancel, done, error,
	// custom commands) without each having to remember to wind or stop it.
	m.syncTurnClock()

	// Update textarea
	if m.permDialog == nil {
		var cmd tea.Cmd
		m.textarea, cmd = m.textarea.Update(msg)
		cmds = append(cmds, cmd)
		// Recolor the prompt bar for shell mode now that the input has
		// changed, and re-aim the textarea's style pointer at this copy's
		// FocusedStyle so the recolor reaches the renderer. We deliberately
		// do NOT batch the BlinkCmd Focus() returns — the textarea's own blink
		// loop (sustained by cmd above) is already running, and re-issuing it
		// here would double the pending blinks on every tick (1 -> 2 -> 4 ->
		// ...), pegging the CPU. applyShellModePrompt drops it internally.
		m.applyShellModePrompt()
	}

	// The viewport's own Update is deliberately never called. Its key map binds
	// single letters (j/k/u/d/b/f/h/l and even the spacebar) to paging, so
	// forwarding tea.KeyMsg would scroll the chat on every keystroke typed into
	// the input; keyboard scrolling is handled explicitly in the KeyMsg switch
	// above instead. Mouse messages used to be forwarded as "harmless", but the
	// viewport handles the wheel too (MouseWheelEnabled, delta 3 by default),
	// so each notch scrolled twice — 6 lines instead of the 3 the wheel case
	// above asks for.

	// Keep listening for messages
	cmds = append(cmds, m.listenForMessages())

	return m, tea.Batch(cmds...)
}

// runStatusAction performs a status-row chip's action, reporting whether the
// chip had one. Each action is the same entry point its keyboard or slash
// command uses, so a click can't drift from the other route to the same place.
func (m *Model) runStatusAction(a statusAction) (tea.Cmd, bool) {
	switch a {
	case statusActionModel:
		// Same guard as Ctrl+O: no switching mid-turn, and nothing to show
		// without configured models.
		if !m.pendingPrompt && len(m.config.Models) > 0 {
			m.modelDialog = &ModelDialog{
				Models:   m.config.Models,
				Selected: m.config.SelectedIndex(),
			}
		}
		return m.listenForMessages(), true
	case statusActionTasks:
		return m.showTaskDialog(), true
	case statusActionWorkflows:
		return m.showWorkflowDialog(), true
	case statusActionPlan:
		// Same toggle as Ctrl+P / /plan: open the plan dialog if a plan exists.
		if m.plan != nil && m.planDialog == nil {
			m.planDialog = &PlanDialog{ScrollOffset: 0}
		}
		return m.listenForMessages(), true
	case statusActionScrollBottom:
		m.viewport.GotoBottom()
		return nil, true
	case statusActionRemote:
		m.showRemoteDialog()
		return m.listenForMessages(), true
	}
	return nil, false
}

// messageStarts returns the rendered line offset of every block in the
// transcript, in order. Tool blocks record their own RenderY (they are
// hit-tested separately for click-to-expand), so both kinds are collected.
func (m Model) messageStarts() []int {
	starts := make([]int, 0, len(m.messages))
	for i := range m.messages {
		msg := &m.messages[i]
		if msg.Role == "tool" {
			if msg.ToolCall != nil && msg.ToolCall.RenderHeight > 0 {
				starts = append(starts, msg.ToolCall.RenderY)
			}
			continue
		}
		if msg.RenderHeight > 0 {
			starts = append(starts, msg.RenderY)
		}
	}
	sort.Ints(starts)
	return starts
}

// scrollToAdjacentMessage moves the viewport to the start of the previous
// (dir < 0) or next (dir > 0) block. At the ends it stops rather than wrapping:
// wrapping from the top of a long transcript to the bottom is disorienting when
// the gesture is "go up one more".
func (m *Model) scrollToAdjacentMessage(dir int) {
	starts := m.messageStarts()
	if len(starts) == 0 {
		return
	}
	cur := m.viewport.YOffset

	if dir < 0 {
		for i := len(starts) - 1; i >= 0; i-- {
			if starts[i] < cur {
				m.viewport.SetYOffset(starts[i])
				return
			}
		}
		m.viewport.GotoTop()
		return
	}
	for _, s := range starts {
		if s > cur {
			m.viewport.SetYOffset(s)
			return
		}
	}
	m.viewport.GotoBottom()
}

// hasRunningTools reports whether any tool call is still pending or running.
func (m Model) hasRunningTools() bool {
	for _, tc := range m.toolCalls {
		if tc.Status == "pending" || tc.Status == "in_progress" {
			return true
		}
	}
	return false
}

// spinnerGlyph returns the spinner's current frame with its styling and
// padding removed, so a caller can paint it in a color of its own. Reading it
// off the one shared spinner keeps every animated glyph in the UI on the same
// frame instead of drifting against each other.
func (m Model) spinnerGlyph() string {
	return strings.TrimSpace(ansi.Strip(m.spinner.View()))
}

// cancelTurn cancels the running turn, flushing partial output and noting
// the cancellation in the transcript. Shared by Ctrl+C and the remote's
// cancel. It reports whether there was a turn to cancel.
func (m *Model) cancelTurn() bool {
	if !m.pendingPrompt || m.sessionID == "" {
		return false
	}
	m.client.Cancel(context.Background(), m.sessionID)
	m.pendingPrompt = false
	// The turn was cancelled: sweep tool entries stuck in a
	// non-terminal status (a cancelled tool never completes).
	m.closeStaleToolCalls()
	// Flush any partial stream content before showing cancelled.
	// Record the index so a late straggler chunk merges in
	// (same race as PromptDoneMsg).
	m.streamFlushedIdx = -1
	if m.streamBuffer.Len() > 0 {
		m.messages = append(m.messages, ChatMessage{
			Role:      "assistant",
			Content:   m.streamBuffer.String(),
			Timestamp: time.Now(),
		})
		m.streamFlushedIdx = len(m.messages) - 1
		m.streamBuffer.Reset()
	}
	// Open the straggler window (closed by agent_message).
	m.stragglerWindowOpen = true
	m.messages = append(m.messages, ChatMessage{
		Role:      "system",
		Content:   "Cancelled.",
		Timestamp: time.Now(),
	})
	m.setChatContent(m.renderChat())
	m.viewport.GotoBottom()
	m.turnEnded("cancelled")
	return true
}

// syncTurnClock starts the turn clock when a turn begins and clears it when
// one ends, deriving both from pendingPrompt.
func (m *Model) syncTurnClock() {
	if !m.pendingPrompt {
		m.turnStart = time.Time{}
		return
	}
	if m.turnStart.IsZero() {
		m.turnStart = time.Now()
	}
}

// toggleLastToolExpansion toggles the expanded state of the most recent tool call.
func (m *Model) toggleLastToolExpansion() {
	// Find the last tool message
	for i := len(m.messages) - 1; i >= 0; i-- {
		if m.messages[i].Role == "tool" && m.messages[i].ToolCall != nil {
			m.messages[i].ToolCall.Expanded = !m.messages[i].ToolCall.Expanded
			m.messages[i].ToolCall.UserToggled = true
			return
		}
	}
}

// toggleAllToolExpansion toggles all tool calls to expanded or collapsed.
// If any are collapsed, expand all. If all are expanded, collapse all.
func (m *Model) toggleAllToolExpansion() {
	// First pass: check if any tools are collapsed
	anyCollapsed := false
	for i := range m.messages {
		if m.messages[i].Role == "tool" && m.messages[i].ToolCall != nil {
			if !m.messages[i].ToolCall.Expanded {
				anyCollapsed = true
				break
			}
		}
	}

	// Second pass: set all to the target state
	targetExpanded := anyCollapsed // If any collapsed, expand all; otherwise collapse all
	for i := range m.messages {
		if m.messages[i].Role == "tool" && m.messages[i].ToolCall != nil {
			m.messages[i].ToolCall.Expanded = targetExpanded
			m.messages[i].ToolCall.UserToggled = true
		}
	}
}

// toolAt resolves the tool call whose rendered block covers the given screen
// row, or nil when the row is not inside one.
//
// Search runs in reverse order (most recent first). RenderY/RenderHeight are
// exact — measured from the builder's newline counts in renderChat — so the
// match is against the precise block range, with no generous fudge factor.
// An earlier +2 fudge let adjacent tool boxes overlap and made clicks toggle
// the wrong tool.
func (m *Model) toolAt(screenY int) *ToolCallState {
	// screenY maps directly to a viewport line; add the scroll offset to get
	// the corresponding line in the rendered chat content.
	contentY := screenY + m.viewport.YOffset

	for i := len(m.messages) - 1; i >= 0; i-- {
		if m.messages[i].Role == "tool" && m.messages[i].ToolCall != nil {
			tc := m.messages[i].ToolCall
			startY := tc.RenderY
			endY := tc.RenderY + tc.RenderHeight // exclusive upper bound
			if contentY >= startY && contentY < endY {
				return tc
			}
		}
	}
	return nil
}

// handleToolClick checks if a click hit a tool call and toggles it.
func (m *Model) handleToolClick(screenY int) bool {
	tc := m.toolAt(screenY)
	if tc == nil {
		return false
	}
	tc.Expanded = !tc.Expanded
	tc.UserToggled = true
	return true
}

// updateHover records which tool block the pointer is over and reports whether
// that changed, so the caller re-renders only on a transition rather than on
// every one of the per-cell motion events tea.WithMouseCellMotion delivers.
//
// A pointer outside the chat column — on the status row or the input box —
// clears the hover rather than leaving the last header stuck underlined.
func (m *Model) updateHover(msg tea.MouseMsg) bool {
	id := ""
	if msg.Y < m.height-chatViewportHeightOff && msg.X < m.chatWidth() {
		if tc := m.toolAt(msg.Y); tc != nil {
			id = tc.ID
		}
	}
	if id == m.hoveredToolID {
		return false
	}
	m.hoveredToolID = id
	return true
}

// handleMessageClick resolves which (non-tool, non-banner) message a click
// landed on and returns a tea.Cmd that copies its plain text to the clipboard
// and reports the result as a CopyFlashMsg. It returns nil when the click hit
// no message (or the message had no text). The clipboard write runs inside
// the Cmd's goroutine so shelling out to pbcopy/xclip/wl-copy never blocks the
// UI loop.
func (m *Model) handleMessageClick(screenY int) tea.Cmd {
	contentY := screenY + m.viewport.YOffset

	// Search newest-first; RenderY/RenderHeight are exact.
	for i := len(m.messages) - 1; i >= 0; i-- {
		msg := &m.messages[i]
		if msg.Role == "tool" || msg.Role == "banner" {
			continue
		}
		if msg.RenderHeight <= 0 {
			continue
		}
		startY := msg.RenderY
		endY := msg.RenderY + msg.RenderHeight // exclusive
		if contentY >= startY && contentY < endY {
			// A click inside a fenced code block copies just the code. In a
			// coding TUI that is nearly always what was wanted, and the whole
			// message — prose and all — is what you had to paste and then
			// edit down before.
			text := msg.codeBlockAt(contentY - startY)
			what := "code"
			if text == "" {
				text = messagePlainText(msg)
				what = "message"
			}
			if text == "" {
				return nil
			}
			captured := text // copy for the closure
			return func() tea.Msg {
				if err := writeClipboard(captured); err != nil {
					return CopyFlashMsg{Text: "Copy failed: " + err.Error()}
				}
				return CopyFlashMsg{Text: fmt.Sprintf("✓ Copied %s (%d chars)", what, len([]rune(captured)))}
			}
		}
	}
	return nil
}

// messagePlainText returns the plain (unstyled) text of a chat message,
// suitable for copying to the clipboard. For assistant messages the markdown
// source is used (preserving code blocks) rather than the ANSI-styled render.
func messagePlainText(msg *ChatMessage) string {
	switch msg.Role {
	case "tool":
		// Tool blocks own their own click handler; we don't reach here, but
		// keep a sane fallback.
		if msg.ToolCall != nil {
			return msg.ToolCall.Title
		}
		return ""
	case "user", "system", "command", "error", "reasoning":
		return strings.TrimSpace(msg.Content)
	case "assistant":
		return strings.TrimSpace(msg.Content)
	default:
		return strings.TrimSpace(msg.Content)
	}
}

// scheduleCopyFlashClear returns a command that fires a CopyFlashClearMsg
// after a short delay, clearing the transient "✓ Copied" confirmation from the
// status line so it doesn't linger.
func (m Model) scheduleCopyFlashClear() tea.Cmd {
	return tea.Tick(copyFlashDuration, func(time.Time) tea.Msg {
		return CopyFlashClearMsg{}
	})
}

// displayModelName returns the friendly label to show for the active model. It
// prefers the live model spec reported by the server via context_info (which
// stays current across server-side /model switches), resolving it to the
// configured Name when possible. Falls back to config.ActiveModel().Name when
// the server hasn't reported yet (e.g. before the first turn).
func (m Model) displayModelName() string {
	if m.liveModel != "" {
		// Prefer the friendly Name from config; fall back to the raw spec.
		for _, mc := range m.config.Models {
			if mc.Model == m.liveModel || mc.Name == m.liveModel {
				if mc.Name != "" {
					return mc.Name
				}
				return mc.Model
			}
		}
		return m.liveModel
	}
	return m.config.ActiveModel().Name
}

// copyFlashDuration is how long the "✓ Copied" confirmation stays on screen.
const copyFlashDuration = 1500 * time.Millisecond

// errorToastDuration is how long the error toast stays on screen before it
// auto-clears. Long enough to read, short enough not to permanently cover the
// transcript it overlays. The full error is also written into the transcript as
// an error message, so clearing the transient toast loses nothing.
const errorToastDuration = 10 * time.Second

// stragglerWindowTTL bounds how long the late-straggler window stays open
// when no agent_message marker arrives to close it. Stragglers are chunks
// already queued in teaChan when the turn ended (notifyWG guarantees that), so
// they drain almost immediately; this only needs to outlast that backlog.
const stragglerWindowTTL = 2 * time.Second

// openStragglerWindow opens the late-straggler window and returns a command
// that closes it after stragglerWindowTTL unless a newer window superseded it.
func (m *Model) openStragglerWindow() tea.Cmd {
	m.stragglerWindowOpen = true
	m.stragglerGen++
	gen := m.stragglerGen
	return tea.Tick(stragglerWindowTTL, func(time.Time) tea.Msg {
		return StragglerWindowCloseMsg{Gen: gen}
	})
}

// scheduleErrorToastClear returns a command that fires an ErrorToastClearMsg
// after errorToastDuration, clearing the error toast (lastError) from the
// status area. Scheduled whenever lastError is set, mirroring the copy-flash
// auto-clear so an error never lingers over the transcript forever.
func (m Model) scheduleErrorToastClear() tea.Cmd {
	return tea.Tick(errorToastDuration, func(time.Time) tea.Msg {
		return ErrorToastClearMsg{}
	})
}

// switchModel creates a command to switch to a different model. It builds a
// fresh client for the current mode (in-process rebuild of the engine, or a
// respawned external process) with a fresh session — matching the current UX of
// a fresh conversation. In in-process mode there is no process to kill/respawn;
// the engine is simply rebuilt in-memory.
//
// The command mutates no Model state: it snapshots everything it needs by value,
// closes the old client only after the new one is ready, and delivers the new
// client to the Update goroutine via ModelSwitchedMsg. This avoids the data
// race where the old code assigned m.client/m.config from inside this goroutine
// (ARCH-3).
func (m *Model) switchModel(modelIndex int) tea.Cmd {
	// Snapshot the values the goroutine needs so it never reads Model fields.
	oldClient := m.client
	baseCfg := m.config
	newModel := m.config.Models[modelIndex]
	handlers := m.handlers
	teaChan := m.teaChan
	acpPath := m.acpPath
	cwd := m.cwd
	mcpServers := m.config.MCPServers
	hiddenTools := m.config.HiddenTools
	maxTurns := m.config.MaxTurns
	allowedPrefixes := m.config.AllowedBashPrefixes
	autoMode := m.config.AutoMode.ToSessionConfig()
	visionProxy := m.config.VisionProxy.ToSessionConfig()

	// Forward RAG config from llamington settings to the server.
	switchRagCfg := m.config.RAG.ToSession()

	return func() tea.Msg {
		// Build the new client for the active mode. acpPath == "" means
		// in-process: rebuild the engine directly, no process spawn.
		var newClient *Client
		var err error
		if acpPath == "" {
			serverCfg := baseCfg.ForModel(newModel)
			// Re-apply the in-process options (artifact store, cron manager,
			// workflow engine, subagent runner, extra-tool provider) so the
			// fresh engine re-exposes the same built-in tools as the initial
			// one. Without this, /model silently drops artifact_*, cron_*,
			// workflow_*, subagent, and extra tools — the system prompt would
			// keep advertising them but the model could not call them.
			newClient, err = NewInProcessClient(serverCfg, teaChan, m.inProcOpts...)
		} else {
			opts := ClientOptions{
				Model:       newModel.Model,
				ProviderURL: newModel.ProviderURL,
				APIKey:      newModel.ResolveAPIKey(),
				ContextSize: newModel.ContextSize,
			}
			newClient, err = NewClient(acpPath, opts, teaChan)
		}
		if err != nil {
			return ModelSwitchErrorMsg{Err: fmt.Errorf("failed to create client: %w", err)}
		}

		// Re-register handlers and start the read loop on the new client.
		RegisterHandlers(handlers, newClient)
		go newClient.Run(context.Background())

		ctx := context.Background()
		if err := newClient.Initialize(ctx); err != nil {
			newClient.Close()
			return ModelSwitchErrorMsg{Err: fmt.Errorf("failed to initialize: %w", err)}
		}

		sessionID, err := newClient.NewSession(ctx, cwd, mcpServers, hiddenTools, nil, maxTurns, switchRagCfg, allowedPrefixes, autoMode, visionProxy, 0, "")
		if err != nil {
			newClient.Close()
			return ModelSwitchErrorMsg{Err: fmt.Errorf("failed to create session: %w", err)}
		}

		// The new client is ready — tear down the old one. Its Close sets the
		// closing flag so the read loop's disconnect does not quit the TUI.
		if oldClient != nil {
			oldClient.Close()
		}

		return ModelSwitchedMsg{
			Client:     newClient,
			SessionID:  sessionID,
			ModelName:  newModel.Name,
			ModelIndex: modelIndex,
		}
	}
}

// handleSessionUpdate applies a session update to the model and reports
// whether the visible transcript changed and therefore needs a re-render.
// Streaming text chunks return false because they only accumulate into the
// (unrendered) streamBuffer; rendering them every chunk is what caused the
// 100% CPU / stuck-turn behaviour.
func (m *Model) handleSessionUpdate(update acp.SessionUpdate) bool {
	switch update.SessionUpdate {
	case acp.UpdateTypeToolCall, acp.UpdateTypeToolCallUpdate:
		// A tool call with no user turn in flight, outside a user turn's
		// straggler window, belongs to an async turn (cron fire, workflow
		// notification, background-subagent completion).
		if !m.pendingPrompt && !m.stragglerWindowOpen {
			m.asyncTurn = true
		}
		// Flush the stream buffer on the FIRST tool-call update of this run,
		// regardless of status. Pending/InProgress/Completed are all valid
		// "first" signals: the interactive-approval path sends Pending, but the
		// auto-approval paths (allowed-bash-prefix allowlist, auto-mode
		// VerdictAllow/VerdictDeny) skip Pending and emit InProgress/Completed
		// directly. Without flushing on those, the buffered assistant text
		// would vanish the moment a tool update triggered a renderChat() (which
		// does not draw the in-flight streamBuffer). The Len()>0 guard makes
		// this idempotent: once flushed the buffer is empty, so later updates
		// for the same or subsequent tools in the turn are no-ops.
		if m.streamBuffer.Len() > 0 {
			m.messages = append(m.messages, ChatMessage{
				Role:      "assistant",
				Content:   m.streamBuffer.String(),
				Timestamp: time.Now(),
			})
			m.streamBuffer.Reset()
		}

		// Preserve existing expanded state if updating
		var expanded bool
		var userToggled bool
		startedAt := time.Now()
		if existing, ok := m.toolCalls[update.ToolCallID]; ok {
			expanded = existing.Expanded
			userToggled = existing.UserToggled
			// Carry the clock across updates: this struct is rebuilt on every
			// one, so a start time set here would otherwise reset each time
			// and the duration would only ever measure the last transition.
			if !existing.StartedAt.IsZero() {
				startedAt = existing.StartedAt
			}
		}

		tc := &ToolCallState{
			ID:          update.ToolCallID,
			Title:       update.Title,
			Kind:        string(update.Kind),
			Status:      string(update.Status),
			Expanded:    expanded,
			UserToggled: userToggled,
			StartedAt:   startedAt,
		}
		if update.RawInput != nil {
			tc.RawInput = string(update.RawInput)
		}
		if update.RawOutput != nil {
			tc.RawOutput = string(update.RawOutput)
		}

		// Contextual expansion defaults. Only decide on a tool's FIRST update
		// (when it has no prior state): later status transitions carry over
		// the user's choice, so collapsing a live tool stays collapsed. A failed
		// tool is always expanded regardless — the user needs to see why.
		isNew := !userToggled && m.toolCalls[update.ToolCallID] == nil
		if isNew {
			switch toolExpandDefault(update.Title) {
			case expandAlways:
				tc.Expanded = true
			case expandCollapsed:
				tc.Expanded = false
			}
		}
		// Failed tools surface their error inline no matter what.
		if update.Status == acp.ToolStatusFailed {
			tc.Expanded = true
		}

		m.toolCalls[update.ToolCallID] = tc

		// Stamp the duration once, on the transition to a terminal status, so
		// the badge freezes at how long the tool took instead of counting up
		// for the rest of the session.
		if update.Status == acp.ToolStatusCompleted || update.Status == acp.ToolStatusFailed {
			tc.Duration = time.Since(tc.StartedAt)
		}

		// Add tool message if completed or failed
		if update.Status == acp.ToolStatusCompleted || update.Status == acp.ToolStatusFailed {
			m.messages = append(m.messages, ChatMessage{
				Role:      "tool",
				Timestamp: time.Now(),
				ToolCall:  tc,
			})
		}
		// Tool state and/or a flushed assistant message changed the transcript.
		return true

	case acp.UpdateTypeAgentMessage:
		// Finalize marker: the server sends agent_message (no content) after a
		// turn's chunks are done so the client flushes its streaming buffer
		// into a permanent message. The synchronous user-prompt path relies on
		// PromptDoneMsg for the flush, but an async turn (cron fire, workflow
		// notification, background-subagent completion) is not initiated by
		// sendPrompt — there is no PromptDoneMsg — so this marker is the only
		// finalize signal for async turns.
		//
		// When chunks accumulated in streamBuffer (an async turn), flush them
		// into a new assistant message. When streamBuffer is empty (a user turn
		// already flushed by PromptDoneMsg), this marker closes the late-
		// straggler window (stragglerWindowOpen): after this point, a chunk
		// arriving with no flush target is the FIRST chunk of a new async turn
		// and must accumulate in streamBuffer — not append to the prior turn's
		// flushed message (the "notification merged into the previous reply"
		// bug).
		m.stragglerWindowOpen = false
		if m.pendingPrompt {
			// The marker for the in-flight user turn beat PromptDoneMsg.
			m.turnFinalized = true
		} else if m.asyncTurn || m.streamBuffer.Len() > 0 {
			// An async turn just finished: the program status reports it
			// done, the way a user turn's PromptDoneMsg does.
			m.asyncTurn = false
			m.lastTurnEnd = "end_turn"
		}
		// The finalize marker also means the turn's tools are done — sweep any
		// entry stuck in a non-terminal status (async turns have no
		// PromptDoneMsg, so this is their only turn-end sweep point).
		m.closeStaleToolCalls()
		if m.streamBuffer.Len() > 0 {
			m.messages = append(m.messages, ChatMessage{
				Role:      "assistant",
				Content:   m.streamBuffer.String(),
				Timestamp: time.Now(),
			})
			m.streamFlushedIdx = len(m.messages) - 1
			m.streamBuffer.Reset()
			return true
		}
		// Close the straggler window for the turn that just ended (user turn
		// flushed by PromptDoneMsg, or an async turn that already flushed).
		m.streamFlushedIdx = -1
		return false

	case acp.UpdateTypeAgentMessageChunk:
		// Extract text from content
		if cb, ok := update.Content.(map[string]any); ok {
			if text, ok := cb["text"].(string); ok {
				// When a turn is in flight (pendingPrompt), chunks accumulate
				// into streamBuffer; PromptDoneMsg (user turn) or the
				// agent_message marker (async turn) flushes them into a
				// permanent message.
				//
				// When no turn is pending, a chunk is one of:
				//  (a) a late straggler arriving AFTER a user turn's
				//      PromptDoneMsg flush, while stragglerWindowOpen is true.
				//      When streamFlushedIdx >= 0 it appends to the flushed
				//      message; when -1 (no assistant text was flushed) it is
				//      dropped.
				//  (b) the FIRST chunk of an async turn (cron fire, workflow
				//      notification, background-subagent completion) the TUI
				//      didn't initiate via sendPrompt. The agent_message
				//      finalize marker closed the prior turn's straggler
				//      window (stragglerWindowOpen == false), so start
				//      accumulating in streamBuffer; the marker for THIS turn
				//      will flush it. Without the window distinction, the
				//      chunk would append to the PRIOR turn's message (the
				//      "notification merged into the previous reply" TUI bug).
				if !m.pendingPrompt {
					if m.stragglerWindowOpen {
						// (a) late straggler after a user turn.
						if text != "" && m.streamFlushedIdx >= 0 && m.streamFlushedIdx < len(m.messages) {
							m.messages[m.streamFlushedIdx].Content += text
							return true
						}
						return false
					}
					// (b) first chunk(s) of an async turn.
					if text == "" {
						return false
					}
					m.asyncTurn = true
					m.streamBuffer.WriteString(text)
					return true
				}
				m.streamBuffer.WriteString(text)
				if text != "" {
					// Adaptive cadence: measure the gap from the previous chunk to
					// pick the render throttle. A fresh text burst (buffer was
					// empty before this chunk) starts in fast mode so the first
					// token shows quickly; otherwise apply hysteresis between
					// fast/slow bands.
					now := time.Now()
					if m.streamBuffer.Len() == len(text) {
						m.streamTickFast = true
					} else if !m.lastChunkAt.IsZero() {
						gap := now.Sub(m.lastChunkAt)
						switch {
						case gap <= streamGapFast:
							m.streamTickFast = true
						case gap >= streamGapSlow:
							m.streamTickFast = false
						}
					}
					m.lastChunkAt = now
				}
			}
		}
		// Streaming text only lands in streamBuffer, which renderChat does not
		// draw — no visible change, so skip the re-render.
		return false

	case acp.UpdateTypeCommandOutput:
		// Command output renders with grey border
		if cb, ok := update.Content.(map[string]any); ok {
			if text, ok := cb["text"].(string); ok {
				m.messages = append(m.messages, ChatMessage{
					Role:      "command",
					Content:   text,
					Timestamp: time.Now(),
				})
				return true
			}
		}
		return false

	case acp.UpdateTypeContextInfo:
		// Token counts only affect the status line, which View redraws every
		// frame anyway — no transcript re-render needed. The Model field lets the
		// status line / banner reflect a server-side /model switch, which swaps
		// the agent's provider in place and never touches m.config.
		m.contextTokens = update.EstimatedTokens
		m.contextMaxTokens = update.MaxTokens
		if update.Model != "" {
			m.liveModel = update.Model
		}
		return false

	case acp.UpdateTypePlanUpdate:
		// plan_update carries the agent's live plan state so a UI can render it
		// without parsing tool-output text. The TUI keeps a copy for the
		// status-row progress chip and the plan dialog. Content is the
		// acp.PlanUpdate struct, but json.Unmarshal lands it as map[string]any,
		// so decode it explicitly to recover the typed steps.
		if pu, ok := decodePlanUpdate(update.Content); ok {
			m.plan = &pu
			// The plan dialog is read on demand; nothing here needs a rebuild.
			// The status chip updates on the next render, and the transcript is
			// untouched.
		} else {
			// An empty/cleared plan (Title == "" and no steps) signals the plan
			// was cleared; drop it entirely, and close the dialog if it was
			// showing the now-gone plan.
			m.plan = nil
			m.planDialog = nil
		}
		return false
	}
	return false
}

// decodePlanUpdate normalises a plan_update Content payload into an
// acp.PlanUpdate. The bridge sends an acp.PlanUpdate struct, which
// json.Unmarshal unmarshals into a generic map[string]any when it lands in the
// SessionUpdate.Content any field; this rebuilds the typed value so the
// renderer can iterate steps without per-field type assertions.
func decodePlanUpdate(content any) (acp.PlanUpdate, bool) {
	raw, err := json.Marshal(content)
	if err != nil {
		return acp.PlanUpdate{}, false
	}
	var pu acp.PlanUpdate
	if err := json.Unmarshal(raw, &pu); err != nil {
		return acp.PlanUpdate{}, false
	}
	// An empty plan (no title and no steps) is the "cleared" signal.
	if pu.Title == "" && len(pu.Steps) == 0 {
		return acp.PlanUpdate{}, false
	}
	return pu, true
}
