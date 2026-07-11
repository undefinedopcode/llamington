package llamington

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	gansi "github.com/charmbracelet/glamour/ansi"
	gstyles "github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/reflow/wordwrap"
	"github.com/muesli/termenv"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/rag"
	"github.com/undefinedopcode/ollama-acp/internal/transcript"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// Version is the current version of llamington.
const Version = "0.1.1"

// ChatMessage represents a message in the chat.
type ChatMessage struct {
	Role      string // "user", "assistant", "system", "tool"
	Content   string
	Timestamp time.Time
	ToolCall  *ToolCallState

	// Mouse hit-testing (click-to-copy). RenderY is the true line offset of
	// this message's block within the rendered chat string; RenderHeight is its
	// line span. Set by renderChat from the builder's newline counts so the
	// range can never drift from the actual layout.
	RenderY      int
	RenderHeight int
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
	// For mouse click detection
	RenderY      int // Y position in chat content
	RenderHeight int // Height of rendered box
}

// PermissionDialog state for the permission prompt.
type PermissionDialog struct {
	RequestID    *jsonrpc.RequestID
	ToolCall     acp.ToolCallInfo
	Options      []acp.PermissionOption
	Selected     int
	ContentLines []string // Pre-rendered content lines for scrolling
	ScrollOffset int      // Current scroll position
	MaxVisible   int      // Max visible lines in content area
}

// ModelDialog state for the model selection dialog.
type ModelDialog struct {
	Models   []ModelConfig
	Selected int
}

// CommandDialog state for the command picker popup.
type CommandDialog struct {
	Filter   string             // Current filter text (without leading /)
	Commands []acp.SlashCommand // All available commands
	Filtered []acp.SlashCommand // Filtered commands based on input
	Selected int                // Currently selected index in filtered list
}

// PromptDialog state for the system prompt editor.
type PromptDialog struct {
	Editor textarea.Model
}

// SessionDialog state for the session resume picker.
type SessionDialog struct {
	Sessions []SessionItem // Available sessions
	Selected int           // Currently selected index
}

// TaskDialog state for the background tasks popup.
type TaskDialog struct {
	Tasks     []acp.TaskInfo
	Selected  int
	LogView   string // Non-empty when showing logs
	LogTaskID string
}

// QuestionDialog state for the ask-user-question dialog.
type QuestionDialog struct {
	RequestID *jsonrpc.RequestID
	Questions []acp.UserQuestion
	CurrentQ  int               // index of current question
	Selected  int               // cursor position in options list
	Toggled   map[int]bool      // for multiSelect: toggled option indices
	Answers   map[string]string // accumulated answers (question -> answer)
	OtherMode bool              // user is typing custom "Other" text
	OtherText string            // accumulated custom text
}

// SessionItem represents a session in the resume picker.
type SessionItem struct {
	ID        string
	Path      string
	StartTime time.Time
	Preview   string
}

// Model is the main bubbletea model.
type Model struct {
	// Connection
	client    *Client
	handlers  *Handlers
	sessionID string
	connected bool
	cwd       string
	config    *Config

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

	// Question dialog (nil if not showing)
	questionDialog *QuestionDialog

	// Path to ollama-acp binary for model switching
	acpPath string

	// Markdown renderer for assistant messages
	mdRenderer *glamour.TermRenderer

	// Error state
	lastError string

	// Transient "Copied N chars" confirmation shown in the status line after a
	// click-to-copy; cleared by a CopyFlashClearMsg tick.
	copyFlash string

	// Slash commands from agent
	commands []acp.SlashCommand

	// Current theme name
	themeName string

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

	// Status line info
	gitBranch        string
	turnCount        int
	contextTokens    int // Estimated tokens used
	contextMaxTokens int // Max context size

	// Dynamic reasoning RAG (experimental)
	ragManager       *rag.Manager
	intentBuffer     *strings.Builder // Accumulates text for sentence detection
	lastIntentLookup string           // Last intent we looked up (to avoid duplicates)
	intentPatterns   []*regexp.Regexp // Patterns to detect intent statements
	pendingIntent    string           // Intent detected, pending RAG lookup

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
}

// streamRenderInterval throttles live streaming re-renders (~10 fps): fast
// enough to feel responsive, slow enough that token bursts don't peg the CPU.
const streamRenderInterval = 100 * time.Millisecond

// NewModel creates a new TUI model.
func NewModel(client *Client, handlers *Handlers, config *Config, teaChan chan tea.Msg, cwd, acpPath string) Model {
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

	// Load theme from config or use default
	themeName := config.Theme
	if themeName == "" {
		themeName = "default"
	}
	styles := GetTheme(themeName)
	sp.Style = styles.Spinner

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

	// Initialize dynamic reasoning RAG if enabled
	var ragMgr *rag.Manager
	intentPatterns := compileIntentPatterns()
	if config.RAG != nil && config.RAG.DynamicReasoning {
		ragConfig := rag.Config{
			Enabled:        true,
			EmbeddingModel: config.RAG.EmbeddingModel,
			MaxFragments:   config.RAG.MaxFragments,
			MinSimilarity:  config.RAG.MinSimilarity,
			ChunkSize:      config.RAG.ChunkSize,
		}
		if ragConfig.EmbeddingModel == "" {
			ragConfig.EmbeddingModel = "nomic-embed-text"
		}
		if ragConfig.MaxFragments == 0 {
			ragConfig.MaxFragments = 3
		}
		if ragConfig.MinSimilarity == 0 {
			ragConfig.MinSimilarity = 0.4
		}
		ragMgr = rag.NewManager(ragConfig)
		// Load RAG data in background
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := ragMgr.Load(ctx, cwd); err != nil {
				slog.Warn("Failed to load dynamic reasoning RAG", "error", err)
			}
		}()
	}

	return Model{
		client:         client,
		handlers:       handlers,
		config:         config,
		teaChan:        teaChan,
		cwd:            cwd,
		acpPath:        acpPath,
		messages:       []ChatMessage{},
		streamBuffer:   &strings.Builder{},
		toolCalls:      make(map[string]*ToolCallState),
		textarea:       ta,
		spinner:        sp,
		styles:         styles,
		themeName:      themeName,
		history:        history,
		customCommands: customCommands,
		ragManager:     ragMgr,
		intentBuffer:   &strings.Builder{},
		intentPatterns: intentPatterns,
		listening:      &atomic.Bool{},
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
		var ragCfg *acp.SessionRAGConfig
		if m.config.RAG != nil {
			ragCfg = &acp.SessionRAGConfig{
				Enabled:        m.config.RAG.Enabled,
				EmbeddingModel: m.config.RAG.EmbeddingModel,
				MaxFragments:   m.config.RAG.MaxFragments,
				MinSimilarity:  m.config.RAG.MinSimilarity,
				ChunkSize:      m.config.RAG.ChunkSize,
			}
		}
		sessionID, err := m.client.NewSession(ctx, m.cwd, m.config.MCPServers, m.config.HiddenTools, m.config.MaxTurns, ragCfg, m.config.AllowedBashPrefixes, m.config.AutoMode.ToSessionConfig())
		if err != nil {
			return ErrorMsg{Err: err}
		}

		return ConnectedMsg{SessionID: sessionID}
	}
}

// Update handles messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Handle dialogs first
		if m.permDialog != nil {
			return m.updatePermissionDialog(msg)
		}
		if m.modelDialog != nil {
			return m.updateModelDialog(msg)
		}
		if m.cmdDialog != nil {
			return m.updateCommandDialog(msg)
		}
		if m.promptDialog != nil {
			return m.updatePromptDialog(msg)
		}
		if m.sessionDialog != nil {
			return m.updateSessionDialog(msg)
		}
		if m.taskDialog != nil {
			return m.updateTaskDialog(msg)
		}
		if m.questionDialog != nil {
			return m.updateQuestionDialog(msg)
		}

		switch msg.Type {
		case tea.KeyCtrlC:
			// Cancel current prompt, don't quit (use /exit to quit)
			if m.pendingPrompt && m.sessionID != "" {
				m.client.Cancel(context.Background(), m.sessionID)
				m.pendingPrompt = false
				// Flush any partial stream content before showing cancelled
				if m.streamBuffer.Len() > 0 {
					m.messages = append(m.messages, ChatMessage{
						Role:      "assistant",
						Content:   m.streamBuffer.String(),
						Timestamp: time.Now(),
					})
					m.streamBuffer.Reset()
				}
				m.messages = append(m.messages, ChatMessage{
					Role:      "system",
					Content:   "Cancelled.",
					Timestamp: time.Now(),
				})
				m.viewport.SetContent(m.renderChat())
				m.viewport.GotoBottom()
			}
			return m, nil
		case tea.KeyCtrlO:
			// Open model dialog if not in pending prompt and have models
			if !m.pendingPrompt && len(m.config.Models) > 0 {
				m.modelDialog = &ModelDialog{
					Models:   m.config.Models,
					Selected: m.config.SelectedIndex(),
				}
			}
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
		case tea.KeyTab:
			// Toggle tool expansion (last tool only)
			m.toggleLastToolExpansion()
			m.viewport.SetContent(m.renderChat())
		case tea.KeyShiftTab:
			// Toggle all tool expansions
			m.toggleAllToolExpansion()
			m.viewport.SetContent(m.renderChat())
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
		case tea.KeyPgUp:
			// Scroll the chat viewport up one page, but only when the input is
			// single-line so we don't steal PgUp from multi-line editing.
			if strings.Count(m.textarea.Value(), "\n") == 0 {
				m.viewport.PageUp()
				return m, nil
			}
		case tea.KeyPgDown:
			if strings.Count(m.textarea.Value(), "\n") == 0 {
				m.viewport.PageDown()
				return m, nil
			}
		case tea.KeyCtrlU:
			// Half-page up — only when not typing a Ctrl+U literally in
			// multi-line input. Bubble Tea delivers Ctrl+U as a KeyMsg, and
			// the textarea treats it as a line delete in some setups; to keep
			// this simple, bind it only for single-line input.
			if strings.Count(m.textarea.Value(), "\n") == 0 {
				m.viewport.HalfPageUp()
				return m, nil
			}
		case tea.KeyCtrlD:
			if strings.Count(m.textarea.Value(), "\n") == 0 {
				m.viewport.HalfPageDown()
				return m, nil
			}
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
		}

	case tea.MouseMsg:
		// Only handle mouse release (click complete) to avoid double-toggle
		if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionRelease {
			// Check if click is in viewport area (not status bar or input)
			viewportHeight := m.height - 6 // Same as viewport creation
			if msg.Y < viewportHeight {
				// Tool blocks take precedence: a click on a tool header toggles
				// its expansion and is not also treated as copy-to-clipboard.
				if m.handleToolClick(msg.Y) {
					m.viewport.SetContent(m.renderChat())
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
		// Handle scroll wheel
		if msg.Button == tea.MouseButtonWheelUp {
			m.viewport.LineUp(3)
		} else if msg.Button == tea.MouseButtonWheelDown {
			m.viewport.LineDown(3)
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.viewport = viewport.New(msg.Width, msg.Height-6)
		m.textarea.SetWidth(msg.Width - 2)
		m.updateMarkdownRenderer()
		// Width changed: the cached streaming prefix was wrapped to the old
		// width and must be rebuilt.
		m.streamStaticValid = false
		// Show banner on first size message (before connection completes)
		if !m.bannerShown {
			m.bannerShown = true
			m.messages = append(m.messages, m.bannerMessage())
			// Add client-side commands immediately so /exit works even if connection fails
			m.commands = append(m.commands,
				acp.SlashCommand{
					Name:        "theme",
					Description: "Change UI theme",
					Args:        "<name>",
				},
				acp.SlashCommand{
					Name:        "exit",
					Description: "Quit llamington",
				},
			)
		}
		m.viewport.SetContent(m.renderChat())

	case ConnectedMsg:
		m.connected = true
		m.sessionID = msg.SessionID
		m.gitBranch = getGitBranch(m.cwd)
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
		m.commands = append(m.commands,
			acp.SlashCommand{
				Name:        "prompt",
				Description: "Edit system prompt",
			},
			acp.SlashCommand{
				Name:        "resume",
				Description: "Resume a previous session",
			},
			acp.SlashCommand{
				Name:        "tasks",
				Description: "Show background tasks",
			},
			acp.SlashCommand{
				Name:        "permissions",
				Description: "List or clear saved permission rules",
				Args:        "[clear]",
			},
		)
		// Sort commands alphabetically
		sort.Slice(m.commands, func(i, j int) bool {
			return m.commands[i].Name < m.commands[j].Name
		})
		// Banner already shown on WindowSizeMsg
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()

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
			m.viewport.SetContent(content)
			m.viewport.GotoBottom()
		} else if m.pendingPrompt && m.streamBuffer.Len() > 0 && !m.streamRenderPending {
			// New streaming text arrived — schedule one throttled render.
			m.streamRenderPending = true
			cmds = append(cmds, tea.Tick(streamRenderInterval, func(time.Time) tea.Msg {
				return StreamTickMsg{}
			}))
		}

		// Check for pending intent from dynamic reasoning
		if m.pendingIntent != "" {
			intent := m.pendingIntent
			m.pendingIntent = ""
			return m, tea.Batch(m.listenForMessages(), m.performDynamicRAGLookup(intent))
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
			m.viewport.SetContent(m.streamStatic + m.renderStreamingBlock())
			m.viewport.GotoBottom()
		}

	case DynamicRAGResultMsg:
		// Display RAG results as a reasoning message
		m.messages = append(m.messages, ChatMessage{
			Role:      "reasoning",
			Content:   msg.Results,
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()

	case PromptDoneMsg:
		m.pendingPrompt = false
		m.turnCount++
		// Flush any remaining stream buffer
		if m.streamBuffer.Len() > 0 {
			m.messages = append(m.messages, ChatMessage{
				Role:      "assistant",
				Content:   m.streamBuffer.String(),
				Timestamp: time.Now(),
			})
			m.streamBuffer.Reset()
		}
		// Surface an abnormal stop reason so the turn doesn't end silently
		// (e.g. hitting the turn cap, which previously just stopped).
		if note := stopReasonNote(msg.StopReason); note != "" {
			m.messages = append(m.messages, ChatMessage{
				Role:      "system",
				Content:   note,
				Timestamp: time.Now(),
			})
		}
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()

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
		m.permDialog.ContentLines = m.preparePermissionContent()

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
		m.pendingPrompt = false
		m.lastError = msg.Err.Error()
		// Flush any partial stream content before showing the error
		if m.streamBuffer.Len() > 0 {
			m.messages = append(m.messages, ChatMessage{
				Role:      "assistant",
				Content:   m.streamBuffer.String(),
				Timestamp: time.Now(),
			})
			m.streamBuffer.Reset()
		}
		// Format a helpful error message
		errContent := m.formatConnectionError(msg.Err)
		m.messages = append(m.messages, ChatMessage{
			Role:      "error",
			Content:   errContent,
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()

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
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()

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
		m.messages = append(m.messages, ChatMessage{
			Role:      "user",
			Content:   "! " + msg.Command,
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return m, func() tea.Msg {
			stopReason, err := m.client.Prompt(context.Background(), m.sessionID, framed)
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
			m.viewport.SetContent(m.renderChat())
		} else {
			// Create editor with the current prompt
			editor := textarea.New()
			editor.SetValue(msg.Prompt)
			editor.Focus()
			editor.CharLimit = 0
			editor.SetWidth(m.width - 10)
			editor.SetHeight(m.height - 10)
			editor.ShowLineNumbers = false
			m.promptDialog = &PromptDialog{Editor: editor}
		}

	case PromptSavedMsg:
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   "System prompt updated.",
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()

	case SessionsLoadedMsg:
		if msg.Err != nil {
			m.messages = append(m.messages, ChatMessage{
				Role:      "system",
				Content:   "Error loading sessions: " + msg.Err.Error(),
				Timestamp: time.Now(),
			})
			m.viewport.SetContent(m.renderChat())
		} else if len(msg.Sessions) == 0 {
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   "No previous sessions found for this project.",
				Timestamp: time.Now(),
			})
			m.viewport.SetContent(m.renderChat())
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
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()

	case ModelSwitchedMsg:
		// Adopt the new client here, on the Update goroutine, so m.client/m.config
		// are never mutated from the switchModel goroutine (ARCH-3 data race).
		if msg.Client != nil {
			m.client = msg.Client
		}
		m.config.SetActiveModel(msg.ModelIndex)
		m.sessionID = msg.SessionID
		m.connected = true
		m.commands = m.client.Commands() // Refresh commands for new connection
		// Re-add client-side commands
		m.commands = append(m.commands,
			acp.SlashCommand{Name: "theme", Description: "Change UI theme", Args: "<name>"},
			acp.SlashCommand{Name: "exit", Description: "Quit llamington"},
			acp.SlashCommand{Name: "prompt", Description: "Edit system prompt"},
			acp.SlashCommand{Name: "resume", Description: "Resume a previous session"},
			acp.SlashCommand{Name: "tasks", Description: "Show background tasks"},
			acp.SlashCommand{Name: "permissions", Description: "List or clear saved permission rules", Args: "[clear]"},
		)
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
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()

	case ModelSwitchErrorMsg:
		m.lastError = msg.Err.Error()
		m.messages = append(m.messages, ChatMessage{
			Role:      "system",
			Content:   "Model switch failed: " + msg.Err.Error(),
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		cmds = append(cmds, cmd)
		// Spinner shows in status line — no chat re-render needed

	case CopyFlashMsg:
		// Clipboard write completed (in the goroutine spawned by the click
		// handler). Show whatever it reported — either the success count or a
		// failure reason — and schedule it to clear.
		m.copyFlash = msg.Text
		cmds = append(cmds, m.scheduleCopyFlashClear())

	case CopyFlashClearMsg:
		// Clear the transient confirmation. Don't overwrite a newer flash
		// that may have arrived since this tick was scheduled.
		m.copyFlash = ""
	}

	// Update textarea
	if m.permDialog == nil {
		var cmd tea.Cmd
		m.textarea, cmd = m.textarea.Update(msg)
		cmds = append(cmds, cmd)
	}

	// Update viewport — but only with mouse events.
	//
	// We handle wheel scrolling ourselves above (LineUp/LineDown) and the
	// viewport's own mouse handler isn't needed either, but forwarding mouse
	// messages is harmless. Critically, we must NOT forward tea.KeyMsg here:
	// the viewport's DefaultKeyMap binds single letters (j/k/u/d/b/f/h/l and
	// even the spacebar) to paging actions, so every such keystroke typed
	// into the chat input would also scroll the chat viewport, making the
	// scroll position jump around while typing. Keyboard scrolling is instead
	// handled explicitly in the KeyMsg switch above (PgUp/PgDn/etc.) so the
	// textarea keeps ownership of ordinary typing.
	if mm, ok := msg.(tea.MouseMsg); ok {
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(mm)
		cmds = append(cmds, cmd)
	}

	// Keep listening for messages
	cmds = append(cmds, m.listenForMessages())

	return m, tea.Batch(cmds...)
}

func (m Model) sendPrompt() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.textarea.Value())
	if text == "" {
		return m, nil
	}

	// Add to history before reset
	m.history.Add(text)
	m.textarea.Reset()

	// Shell mode: a leading "!" runs the rest of the line in the shell. The
	// command executes locally (not via the agent) and its captured output is
	// fed to the model afterward as a record of something that already ran.
	if strings.HasPrefix(text, "!") {
		return m.runShellCommand(strings.TrimSpace(text[1:]))
	}

	// Handle client-side commands
	if handled, newModel, cmd := m.handleClientCommand(text); handled {
		return newModel, cmd
	}

	m.pendingPrompt = true
	// New turn: the previous turn's cached streaming prefix is stale.
	m.streamStaticValid = false
	m.messages = append(m.messages, ChatMessage{
		Role:      "user",
		Content:   text,
		Timestamp: time.Now(),
	})
	m.viewport.SetContent(m.renderChat())
	m.viewport.GotoBottom()

	// Deliver PromptDoneMsg directly as the Cmd result (not via teaChan) so it
	// is processed promptly when the turn ends, instead of being queued behind
	// any backlog of streaming chunk messages still draining from teaChan.
	// Clearing pendingPrompt promptly lets the stray-chunk guard in
	// handleSessionUpdate drop the leftovers.
	return m, func() tea.Msg {
		stopReason, err := m.client.Prompt(context.Background(), m.sessionID, text)
		if err != nil {
			return ErrorMsg{Err: err}
		}
		return PromptDoneMsg{StopReason: stopReason}
	}
}

// runShellCommand launches a shell command typed via the "!command" prompt
// prefix. It executes `bash -c <command>` in the session's working directory,
// capturing combined stdout+stderr so nothing is lost. The command runs in a
// background tea.Cmd (a goroutine) so the TUI never blocks; on completion it
// emits ShellCommandDoneMsg, which Update turns into a local output line and a
// framing user message for the model.
//
// An empty command (just "!") is a no-op.
func (m Model) runShellCommand(command string) (tea.Model, tea.Cmd) {
	if command == "" {
		return m, nil
	}
	// Echo what we're about to run so the user sees the local action.
	m.messages = append(m.messages, ChatMessage{
		Role:      "command",
		Content:   "$ " + command,
		Timestamp: time.Now(),
	})
	m.viewport.SetContent(m.renderChat())
	m.viewport.GotoBottom()

	cwd := m.cwd
	return m, func() tea.Msg {
		cmd := exec.Command("bash", "-c", command)
		if cwd != "" {
			cmd.Dir = cwd
		}
		out, err := cmd.CombinedOutput()
		return ShellCommandDoneMsg{
			Command: command,
			Output:  string(out),
			Err:     err,
		}
	}
}

// handleClientCommand handles commands that are processed locally.
// Returns (handled, model, cmd) - if handled is true, use the returned model and cmd.
func (m *Model) handleClientCommand(text string) (bool, Model, tea.Cmd) {
	parts := strings.Fields(text)
	if len(parts) == 0 {
		return false, *m, nil
	}

	cmd := parts[0]

	switch cmd {
	case "/exit", "/quit":
		return true, *m, tea.Quit

	case "/help":
		// Build help text from all commands
		var helpText strings.Builder
		helpText.WriteString("Available commands:\n")
		// First pass: find max command+args width for alignment
		maxWidth := 0
		for _, c := range m.commands {
			w := len(c.Name) + 3 // "  /" prefix
			if c.Args != "" {
				w += 1 + len(c.Args)
			}
			if w > maxWidth {
				maxWidth = w
			}
		}
		padTo := maxWidth + 2 // gap before "- "
		for _, c := range m.commands {
			line := fmt.Sprintf("  /%s", c.Name)
			if c.Args != "" {
				line += " " + c.Args
			}
			if c.Description != "" {
				for len(line) < padTo {
					line += " "
				}
				line += "- " + c.Description
			}
			helpText.WriteString(line + "\n")
		}
		// Shell mode isn't a slash command; document it separately.
		helpText.WriteString("  !<command>      - Run a shell command locally; output is captured and sent to the model as context\n")
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   strings.TrimSuffix(helpText.String(), "\n"),
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return true, *m, m.listenForMessages()

	case "/prompt":
		// Fetch current prompt and show editor
		return true, *m, m.showPromptEditor()

	case "/resume":
		// Show session resume picker
		return true, *m, m.showSessionDialog()

	case "/tasks":
		// Show the background tasks dialog.
		return true, *m, m.showTaskDialog()

	case "/permissions", "/perms":
		m.handlePermissionsCommand(parts)
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return true, *m, m.listenForMessages()

	case "/rag":
		// Handle /rag dynamic locally, pass others to server
		if len(parts) >= 2 && parts[1] == "dynamic" {
			if m.config.RAG == nil {
				m.config.RAG = &RAGConfig{}
			}
			m.config.RAG.DynamicReasoning = !m.config.RAG.DynamicReasoning
			status := "disabled"
			if m.config.RAG.DynamicReasoning {
				status = "enabled"
			}
			if err := m.config.Save(); err != nil {
				m.messages = append(m.messages, ChatMessage{
					Role:      "command",
					Content:   fmt.Sprintf("Dynamic reasoning RAG: %s (failed to save: %v)", status, err),
					Timestamp: time.Now(),
				})
			} else {
				m.messages = append(m.messages, ChatMessage{
					Role:      "command",
					Content:   fmt.Sprintf("Dynamic reasoning RAG: %s", status),
					Timestamp: time.Now(),
				})
			}
			m.viewport.SetContent(m.renderChat())
			m.viewport.GotoBottom()
			return true, *m, m.listenForMessages()
		}
		// Other /rag commands go to server
		return false, *m, nil

	case "/theme":
		if len(parts) < 2 {
			// Show available themes
			themeList := "Available themes: " + strings.Join(ThemeNames, ", ") + "\nCurrent: " + m.themeName
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   themeList,
				Timestamp: time.Now(),
			})
			m.viewport.SetContent(m.renderChat())
			m.viewport.GotoBottom()
			return true, *m, m.listenForMessages()
		}

		themeName := parts[1]
		newStyles := GetTheme(themeName)

		// Check if theme exists
		found := false
		for _, name := range ThemeNames {
			if name == themeName {
				found = true
				break
			}
		}

		if !found {
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   fmt.Sprintf("Unknown theme: %s\nAvailable: %s", themeName, strings.Join(ThemeNames, ", ")),
				Timestamp: time.Now(),
			})
			m.viewport.SetContent(m.renderChat())
			m.viewport.GotoBottom()
			return true, *m, m.listenForMessages()
		}

		m.styles = newStyles
		m.themeName = themeName
		m.spinner.Style = newStyles.Spinner
		m.updateMarkdownRenderer() // Update glamour style for new theme
		// The cached streaming transcript prefix was rendered with the old
		// theme's styles and must be rebuilt (mirrors the resize path).
		m.streamStaticValid = false

		// Persist to config
		if err := m.config.SetTheme(themeName); err != nil {
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   fmt.Sprintf("Theme changed to: %s (failed to save: %v)", themeName, err),
				Timestamp: time.Now(),
			})
		} else {
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   fmt.Sprintf("Theme changed to: %s (saved)", themeName),
				Timestamp: time.Now(),
			})
		}
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return true, *m, m.listenForMessages()

	default:
		// Check if it matches a custom command
		cmdName := strings.TrimPrefix(cmd, "/")
		for _, cc := range m.customCommands {
			if cc.Name == cmdName {
				// Extract user-provided arguments after the command name
				userArgs := strings.TrimSpace(text[len("/"+cc.Name):])
				// Send the command's markdown content as a normal user prompt
				m.pendingPrompt = true
				// New turn: the previous turn's cached streaming prefix is stale.
				m.streamStaticValid = false
				m.messages = append(m.messages, ChatMessage{
					Role:      "user",
					Content:   "/" + cc.Name,
					Timestamp: time.Now(),
				})
				m.viewport.SetContent(m.renderChat())
				m.viewport.GotoBottom()
				// Substitute {{args}} placeholders with user-provided arguments
				promptContent := strings.ReplaceAll(cc.Content, "{{args}}", userArgs)
				return true, *m, func() tea.Msg {
					stopReason, err := m.client.Prompt(context.Background(), m.sessionID, promptContent)
					if err != nil {
						return ErrorMsg{Err: err}
					}
					return PromptDoneMsg{StopReason: stopReason}
				}
			}
		}
		return false, *m, nil
	}
}

// handlePermissionsCommand handles "/permissions" (list) and
// "/permissions clear" (reset) by querying/clearing the session's cached
// permission rules on the server. It appends a result message to the chat.
func (m *Model) handlePermissionsCommand(parts []string) {
	add := func(content string) {
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   content,
			Timestamp: time.Now(),
		})
	}

	if m.sessionID == "" {
		add("Permissions are unavailable until connected.")
		return
	}

	ctx := context.Background()

	if len(parts) >= 2 && (parts[1] == "clear" || parts[1] == "reset") {
		n, err := m.client.ClearPermissions(ctx, m.sessionID)
		if err != nil {
			add("Failed to clear permissions: " + err.Error())
			return
		}
		switch n {
		case 0:
			add("No saved permission rules to clear.")
		case 1:
			add("Cleared 1 saved permission rule. You'll be prompted again as needed.")
		default:
			add(fmt.Sprintf("Cleared %d saved permission rules. You'll be prompted again as needed.", n))
		}
		return
	}

	rules, err := m.client.ListPermissions(ctx, m.sessionID)
	if err != nil {
		add("Failed to load permissions: " + err.Error())
		return
	}
	if len(rules) == 0 {
		add("No saved permission rules for this session.\nDecisions you make in permission dialogs (\"Allow always\", \"Allow this folder\", etc.) appear here. Use /permissions clear to reset them.")
		return
	}

	var b strings.Builder
	b.WriteString("Saved permission rules for this session:\n")
	for _, r := range rules {
		b.WriteString("  " + formatPermissionRule(r) + "\n")
	}
	b.WriteString("\nUse /permissions clear to reset them.")
	add(strings.TrimSuffix(b.String(), "\n"))
}

// formatPermissionRule renders a permission rule as a human-readable line.
func formatPermissionRule(r acp.PermissionRuleInfo) string {
	decision := "allow"
	if !r.Allowed {
		decision = "deny"
	}
	// MatchType values mirror the bridge package's MatchType constants
	// ("blanket", "command", "path", "folder").
	switch r.MatchType {
	case "blanket":
		return fmt.Sprintf("%s — all %s operations", decision, r.Kind)
	case "command":
		return fmt.Sprintf("%s — command %q", decision, r.Pattern)
	case "path":
		return fmt.Sprintf("%s — file %s", decision, r.Pattern)
	case "folder":
		return fmt.Sprintf("%s — folder %s/", decision, r.Pattern)
	default:
		if r.Pattern != "" {
			return fmt.Sprintf("%s — %s %s (%s)", decision, r.Kind, r.Pattern, r.MatchType)
		}
		return fmt.Sprintf("%s — %s", decision, r.Kind)
	}
}

// toggleLastToolExpansion toggles the expanded state of the most recent tool call.
func (m *Model) toggleLastToolExpansion() {
	// Find the last tool message
	for i := len(m.messages) - 1; i >= 0; i-- {
		if m.messages[i].Role == "tool" && m.messages[i].ToolCall != nil {
			m.messages[i].ToolCall.Expanded = !m.messages[i].ToolCall.Expanded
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
		}
	}
}

// handleToolClick checks if a click hit a tool call and toggles it.
func (m *Model) handleToolClick(screenY int) bool {
	// screenY maps directly to a viewport line; add the scroll offset to get
	// the corresponding line in the rendered chat content.
	contentY := screenY + m.viewport.YOffset

	// Search in reverse order (most recent first). RenderY/RenderHeight are now
	// exact (measured from the builder's newline counts in renderChat), so we
	// match against the precise block range — no generous +2 fudge, which
	// previously let adjacent tool boxes overlap and made clicks toggle the
	// wrong tool.
	for i := len(m.messages) - 1; i >= 0; i-- {
		if m.messages[i].Role == "tool" && m.messages[i].ToolCall != nil {
			tc := m.messages[i].ToolCall
			startY := tc.RenderY
			endY := tc.RenderY + tc.RenderHeight // exclusive upper bound
			if contentY >= startY && contentY < endY {
				tc.Expanded = !tc.Expanded
				return true
			}
		}
	}
	return false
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
			text := messagePlainText(msg)
			if text == "" {
				return nil
			}
			captured := text // copy for the closure
			return func() tea.Msg {
				if err := clipboard.WriteAll(captured); err != nil {
					return CopyFlashMsg{Text: "Copy failed: " + err.Error()}
				}
				return CopyFlashMsg{Text: fmt.Sprintf("✓ Copied %d chars", len([]rune(captured)))}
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

// copyFlashDuration is how long the "✓ Copied" confirmation stays on screen.
const copyFlashDuration = 1500 * time.Millisecond

// updateMarkdownRenderer creates or updates the markdown renderer for the current width.
func (m *Model) updateMarkdownRenderer() {
	// Leave room for margins (4) plus the "⬢ " label prefix (2 columns) that
	// precedes the first line of every assistant message. Without subtracting
	// the label indent, glamour wraps at m.width-4 but the first line is
	// actually prefixed by "⬢ ", so its last word overflows the viewport's
	// content area and soft-wraps onto an extra line — producing a spurious
	// blank line break before the next wrapped line. Wrapping narrower by
	// the indent keeps the first line within the content area.
	width := m.width - 4 - 2
	if width < 40 {
		width = 40
	}

	// Use light or dark glamour style based on theme
	styleName := "dark"
	if IsLightTheme(m.themeName) {
		styleName = "light"
	}

	// Glamour's "dark"/"light" standard styles apply a 2-space document
	// margin to every rendered line. That margin is applied per-line and
	// wrapped in ANSI colour escapes, which made it difficult to strip after
	// rendering. Instead, start from the standard style config and disable
	// the document margin outright so output starts flush at column 0.
	cfg := *gstyles.DefaultStyles[styleName]
	margin := uint(0)
	cfg.Document.Margin = &margin

	// Recolor the stock config from the active theme so headings, links,
	// blockquotes and fenced code follow /theme instead of the fixed
	// dark/light palette.
	m.applyThemeToMarkdown(&cfg)

	renderer, _ := glamour.NewTermRenderer(
		glamour.WithStyles(cfg),
		glamour.WithWordWrap(width),
	)
	m.mdRenderer = renderer
}

// applyThemeToMarkdown overrides heading, link, blockquote and code-fence
// colors on a glamour StyleConfig from the current theme's palette. Heading
// colors reuse the assistant accent, links the user accent, blockquotes the
// muted summary color, and code fences the theme's chroma style (THEME-2). Only
// non-empty overrides are applied so the stock config supplies the rest.
func (m *Model) applyThemeToMarkdown(cfg *gansi.StyleConfig) {
	heading := fgHexString(m.styles.AssistantLabel)
	link := fgHexString(m.styles.UserLabel)
	quote := fgHexString(m.styles.ToolSummary)

	setColor := func(p *gansi.StylePrimitive, hex string) {
		if hex == "" {
			return
		}
		c := hex
		p.Color = &c
	}

	if heading != "" {
		for _, h := range []*gansi.StyleBlock{&cfg.H1, &cfg.H2, &cfg.H3, &cfg.H4, &cfg.H5, &cfg.H6} {
			setColor(&h.StylePrimitive, heading)
		}
	}
	setColor(&cfg.Link, link)
	setColor(&cfg.BlockQuote.StylePrimitive, quote)

	// Route fenced code blocks through the theme's chroma style. Clearing
	// Chroma forces glamour to honor Theme (a non-nil Chroma overrides it).
	cfg.CodeBlock.Chroma = nil
	cfg.CodeBlock.Theme = m.styles.ChromaStyle
}

// fgHexString returns the hex string of a lipgloss style's foreground color, or
// "" if it is unset or not a plain hex color. All theme styles set foregrounds
// via lipgloss.Color("#..."), so this recovers the palette slot for renderers
// (glamour) that need raw hex rather than a lipgloss style.
func fgHexString(s lipgloss.Style) string {
	if c, ok := s.GetForeground().(lipgloss.Color); ok {
		return string(c)
	}
	return ""
}

// highlightLine applies chroma syntax highlighting to a single line of code.
// It uses the filename to detect the language and highlights with the given
// chroma style name (from the active theme's Styles.ChromaStyle). On any error
// it returns the original code unmodified.
func highlightLine(code, filename, chromaStyle string) string {
	return highlightLineWithBackground(code, filename, chromaStyle, "", 0)
}

// highlightDiffLine renders a diff line with line number and +/- prefix inside the colored background.
// The line number is colored with lineNumFg (e.g., light red for removals, light green for additions).
// The diffPrefix should be "-" or "+" to indicate removal or addition.
func highlightDiffLine(lineNum, lineNumWidth int, line, diffPrefix, filename, chromaStyle, bgColor, lineNumFg string, padWidth int) string {
	// Expand tabs in the line content
	line = expandTabs(line, 4)

	// Calculate line number area width (just the line number + space, NOT the diff prefix)
	lineNumAreaWidth := 0
	if lineNum > 0 {
		lineNumAreaWidth = lineNumWidth + 1 // line number digits + trailing space
	}

	// Calculate available width for code (after line number and diff prefix + space)
	codeWidth := padWidth - lineNumAreaWidth - 2 // -2 for diff prefix + space
	if codeWidth < 10 {
		codeWidth = 10
	}

	// Truncate line if needed
	if len(line) > codeWidth {
		line = line[:codeWidth-3] + "..."
	}

	// Get ANSI codes for colors
	bgAnsi := hexToAnsiBackground(bgColor)
	fgAnsi := hexToAnsiForeground(lineNumFg)

	// Build the code part for syntax highlighting (just the content, no diff prefix)
	// This will be padded to fill the remaining width after line number and diff prefix
	highlighted := highlightLineWithBackground(line, filename, chromaStyle, bgColor, padWidth-lineNumAreaWidth-2)

	var result strings.Builder

	// Start with background color
	result.WriteString(bgAnsi)

	// Write line number with its foreground color
	if lineNum > 0 && lineNumFg != "" {
		result.WriteString(fgAnsi)
		result.WriteString(fmt.Sprintf("%*d ", lineNumWidth, lineNum))
	}

	// Write diff prefix (+/-) with the same foreground color as line number
	if lineNumFg != "" {
		result.WriteString(fgAnsi)
	}
	result.WriteString(diffPrefix)
	result.WriteString(" ")

	// Now append the highlighted code (which already has background and is padded)
	// Strip the leading background since we already started with one
	highlightedCode := strings.TrimPrefix(highlighted, bgAnsi)
	result.WriteString(highlightedCode)

	return result.String()
}

// chromaFormatterName returns the chroma formatter to use for syntax
// highlighting. When the terminal supports truecolor we use terminal16m so
// token colors are emitted as 24-bit (matching the 24-bit diff backgrounds);
// otherwise we fall back to the 256-color formatter which lipgloss/termenv can
// degrade further if needed.
func chromaFormatterName() string {
	if lipgloss.ColorProfile() == termenv.TrueColor {
		return "terminal16m"
	}
	return "terminal256"
}

// hexToAnsiForeground converts a hex color like "#ff8888" to a 24-bit true-color
// ANSI foreground sequence. Returns an empty string if the color cannot be parsed.
func hexToAnsiForeground(hexColor string) string {
	r, g, b := parseHexColor(hexColor)
	if r < 0 {
		return ""
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

// highlightLineWithBackground applies chroma syntax highlighting with a forced background color.
// The background color should be a hex color like "#2d4a2d". This post-processes the chroma
// output to inject the background after every ANSI reset, ensuring the background persists
// through syntax highlighting segments. If padWidth > 0, the line is right-padded with spaces
// so the background extends to the given visible width.
func highlightLineWithBackground(code, filename, chromaStyle, bgColor string, padWidth int) string {
	// Expand tabs to spaces so visible width matches byte length for
	// consistent truncation and right-margin padding.
	code = expandTabs(code, 4)

	lexer := lexers.Match(filename)
	if lexer == nil {
		lexer = lexers.Fallback
	}

	styleName := chromaStyle
	if styleName == "" {
		styleName = "monokai"
	}
	style := styles.Get(styleName)

	formatter := formatters.Get(chromaFormatterName())

	iter, err := lexer.Tokenise(nil, code)
	if err != nil {
		return code
	}

	var buf bytes.Buffer
	if err := formatter.Format(&buf, style, iter); err != nil {
		return code
	}

	result := strings.TrimRight(buf.String(), "\n")

	// If no background color specified, return as-is
	if bgColor == "" {
		return result
	}

	// Convert hex color to ANSI 256 background code
	bgAnsi := hexToAnsiBackground(bgColor)
	if bgAnsi == "" {
		return result
	}

	// Post-process: inject background after every reset and at the start
	result = injectBackgroundAfterResets(result, bgAnsi)

	// Pad with spaces so background extends to the right margin
	if padWidth > 0 {
		visLen := ansiVisibleLen(result)
		if visLen < padWidth {
			result += strings.Repeat(" ", padWidth-visLen)
		}
	}

	// Ensure background is terminated with a reset
	return result + "\x1b[0m"
}

// hexToAnsiBackground converts a hex color like "#2d4a2d" to a 24-bit true-color
// ANSI background sequence. Returns an empty string if the color cannot be parsed.
func hexToAnsiBackground(hexColor string) string {
	r, g, b := parseHexColor(hexColor)
	if r < 0 {
		return ""
	}
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, b)
}

// parseHexColor parses a hex color string like "#2d4a2d" into RGB values.
func parseHexColor(hexColor string) (r, g, b int) {
	if len(hexColor) != 7 || hexColor[0] != '#' {
		return -1, -1, -1
	}

	hexToInt := func(h string) int {
		var v int
		for _, c := range h {
			v <<= 4
			switch {
			case c >= '0' && c <= '9':
				v += int(c - '0')
			case c >= 'a' && c <= 'f':
				v += int(c-'a') + 10
			case c >= 'A' && c <= 'F':
				v += int(c-'A') + 10
			default:
				return -1
			}
		}
		return v
	}

	r = hexToInt(hexColor[1:3])
	g = hexToInt(hexColor[3:5])
	b = hexToInt(hexColor[5:7])

	if r < 0 || g < 0 || b < 0 {
		return -1, -1, -1
	}

	return r, g, b
}

// injectBackgroundAfterResets processes ANSI-escaped text to inject a background color
// after every reset sequence and at the start of the string.
func injectBackgroundAfterResets(text, bgAnsi string) string {
	if bgAnsi == "" || text == "" {
		return text
	}

	// Reset sequence
	reset := "\x1b[0m"

	var result strings.Builder

	// Check if text starts with ANSI escape
	startsWithEscape := strings.HasPrefix(text, "\x1b[")

	// If text doesn't start with an escape, prepend the background
	if !startsWithEscape {
		result.WriteString(bgAnsi)
	}

	// Replace all resets with reset + background
	idx := 0
	for {
		resetPos := strings.Index(text[idx:], reset)
		if resetPos < 0 {
			// No more resets, append the rest
			result.WriteString(text[idx:])
			break
		}

		// Write up to and including the reset
		result.WriteString(text[idx : idx+resetPos+len(reset)])
		// Inject background color
		result.WriteString(bgAnsi)
		idx += resetPos + len(reset)
	}

	return result.String()
}

// expandTabs replaces tab characters with spaces aligned to tabStop boundaries.
func expandTabs(s string, tabStop int) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			spaces := tabStop - (col % tabStop)
			b.WriteString(strings.Repeat(" ", spaces))
			col += spaces
		} else {
			b.WriteRune(r)
			col++
		}
	}
	return b.String()
}

// ansiVisibleLen returns the visible length of a string, ignoring ANSI escape sequences.
func ansiVisibleLen(s string) int {
	n := 0
	inEscape := false
	for _, r := range s {
		if inEscape {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
				inEscape = false
			}
			continue
		}
		if r == '\x1b' {
			inEscape = true
			continue
		}
		n++
	}
	return n
}

// renderMarkdown renders markdown content, falling back to plain text on error.
func (m Model) renderMarkdown(content string) string {
	if m.mdRenderer == nil {
		return content
	}

	rendered, err := m.mdRenderer.Render(content)
	if err != nil {
		return content
	}

	// Trim leading/trailing newlines that glamour adds
	return strings.Trim(rendered, "\n")
}

func (m Model) updatePermissionDialog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	maxScroll := len(m.permDialog.ContentLines) - m.permDialog.MaxVisible
	if maxScroll < 0 {
		maxScroll = 0
	}

	switch msg.Type {
	case tea.KeyUp:
		if m.permDialog.Selected > 0 {
			m.permDialog.Selected--
		}
	case tea.KeyDown:
		if m.permDialog.Selected < len(m.permDialog.Options)-1 {
			m.permDialog.Selected++
		}
	case tea.KeyEnter:
		selected := m.permDialog.Options[m.permDialog.Selected]
		resp := &acp.RequestPermissionResponse{
			Outcome: acp.PermissionOutcome{
				Type:     "selected",
				OptionID: selected.ID,
			},
		}
		m.client.RespondToRequest(m.permDialog.RequestID, resp)
		m.permDialog = nil
	case tea.KeyEsc:
		resp := &acp.RequestPermissionResponse{
			Outcome: acp.PermissionOutcome{
				Type: "cancelled",
			},
		}
		m.client.RespondToRequest(m.permDialog.RequestID, resp)
		m.permDialog = nil
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "j": // Scroll content down
			if m.permDialog.ScrollOffset < maxScroll {
				m.permDialog.ScrollOffset++
			}
		case "k": // Scroll content up
			if m.permDialog.ScrollOffset > 0 {
				m.permDialog.ScrollOffset--
			}
		}
	case tea.KeyPgDown:
		m.permDialog.ScrollOffset += m.permDialog.MaxVisible
		if m.permDialog.ScrollOffset > maxScroll {
			m.permDialog.ScrollOffset = maxScroll
		}
	case tea.KeyPgUp:
		m.permDialog.ScrollOffset -= m.permDialog.MaxVisible
		if m.permDialog.ScrollOffset < 0 {
			m.permDialog.ScrollOffset = 0
		}
	}
	return m, m.listenForMessages()
}

func (m Model) updateQuestionDialog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	q := m.questionDialog.Questions[m.questionDialog.CurrentQ]
	optCount := len(q.Options) + 1 // +1 for "Other" entry

	if m.questionDialog.OtherMode {
		// In "Other" text input mode
		switch msg.Type {
		case tea.KeyEsc:
			m.questionDialog.OtherMode = false
			m.questionDialog.OtherText = ""
		case tea.KeyEnter:
			if m.questionDialog.OtherText != "" {
				m.questionDialog.Answers[q.Question] = m.questionDialog.OtherText
				m.questionDialog.OtherMode = false
				m.questionDialog.OtherText = ""
				m.advanceQuestion()
			}
		case tea.KeyBackspace:
			if len(m.questionDialog.OtherText) > 0 {
				m.questionDialog.OtherText = m.questionDialog.OtherText[:len(m.questionDialog.OtherText)-1]
			}
		case tea.KeySpace:
			m.questionDialog.OtherText += " "
		case tea.KeyRunes:
			m.questionDialog.OtherText += string(msg.Runes)
		}
		return m, m.listenForMessages()
	}

	switch msg.Type {
	case tea.KeyUp:
		if m.questionDialog.Selected > 0 {
			m.questionDialog.Selected--
		}
	case tea.KeyDown:
		if m.questionDialog.Selected < optCount-1 {
			m.questionDialog.Selected++
		}
	case tea.KeySpace:
		if q.MultiSelect && m.questionDialog.Selected < len(q.Options) {
			idx := m.questionDialog.Selected
			m.questionDialog.Toggled[idx] = !m.questionDialog.Toggled[idx]
		}
	case tea.KeyEnter:
		if m.questionDialog.Selected == len(q.Options) {
			// "Other" entry selected
			m.questionDialog.OtherMode = true
			m.questionDialog.OtherText = ""
		} else if q.MultiSelect {
			// Collect toggled options
			var selected []string
			for i, opt := range q.Options {
				if m.questionDialog.Toggled[i] {
					selected = append(selected, opt.Label)
				}
			}
			if len(selected) == 0 {
				// If nothing toggled, use the cursor position
				selected = append(selected, q.Options[m.questionDialog.Selected].Label)
			}
			m.questionDialog.Answers[q.Question] = strings.Join(selected, ", ")
			m.advanceQuestion()
		} else {
			// Single select
			m.questionDialog.Answers[q.Question] = q.Options[m.questionDialog.Selected].Label
			m.advanceQuestion()
		}
	case tea.KeyEsc:
		// Cancel the entire dialog
		resp := &acp.AskUserQuestionResponse{Cancelled: true}
		m.client.RespondToRequest(m.questionDialog.RequestID, resp)
		m.questionDialog = nil
	}
	return m, m.listenForMessages()
}

// advanceQuestion moves to the next question or finishes the dialog.
func (m *Model) advanceQuestion() {
	m.questionDialog.CurrentQ++
	if m.questionDialog.CurrentQ >= len(m.questionDialog.Questions) {
		// All questions answered, send response
		resp := &acp.AskUserQuestionResponse{Answers: m.questionDialog.Answers}
		m.client.RespondToRequest(m.questionDialog.RequestID, resp)
		m.questionDialog = nil
	} else {
		// Reset selection state for next question
		m.questionDialog.Selected = 0
		m.questionDialog.Toggled = make(map[int]bool)
	}
}

func (m Model) updateModelDialog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyUp:
		if m.modelDialog.Selected > 0 {
			m.modelDialog.Selected--
		}
	case tea.KeyDown:
		if m.modelDialog.Selected < len(m.modelDialog.Models)-1 {
			m.modelDialog.Selected++
		}
	case tea.KeyEnter:
		selectedIndex := m.modelDialog.Selected
		m.modelDialog = nil
		// Only switch if different from current
		if selectedIndex != m.config.SelectedIndex() {
			return m, m.switchModel(selectedIndex)
		}
	case tea.KeyEsc:
		m.modelDialog = nil
	}
	return m, m.listenForMessages()
}

// showCommandDialog opens the command picker popup.
func (m *Model) showCommandDialog() {
	m.cmdDialog = &CommandDialog{
		Filter:   "",
		Commands: m.commands,
		Filtered: m.commands,
		Selected: 0,
	}
}

// updateCommandDialog handles input in the command picker.
func (m Model) updateCommandDialog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyUp:
		if m.cmdDialog.Selected > 0 {
			m.cmdDialog.Selected--
		}
	case tea.KeyDown:
		if m.cmdDialog.Selected < len(m.cmdDialog.Filtered)-1 {
			m.cmdDialog.Selected++
		}
	case tea.KeyEnter:
		if len(m.cmdDialog.Filtered) > 0 {
			selected := m.cmdDialog.Filtered[m.cmdDialog.Selected]
			cmd := "/" + selected.Name
			if selected.Args != "" && !strings.HasPrefix(selected.Args, "[") {
				// Command requires arguments - insert and let user type
				cmd += " "
				m.textarea.SetValue(cmd)
				m.textarea.CursorEnd()
				m.cmdDialog = nil
				return m, m.listenForMessages()
			}
			// No arguments or optional arguments - execute immediately
			m.textarea.SetValue(cmd)
			m.cmdDialog = nil
			return m.sendPrompt()
		}
		m.cmdDialog = nil
	case tea.KeyTab:
		// Tab inserts command into textarea for arg entry (useful for optional-arg commands)
		if len(m.cmdDialog.Filtered) > 0 {
			selected := m.cmdDialog.Filtered[m.cmdDialog.Selected]
			cmd := "/" + selected.Name + " "
			m.textarea.SetValue(cmd)
			m.textarea.CursorEnd()
			m.cmdDialog = nil
			return m, m.listenForMessages()
		}
	case tea.KeyEsc:
		m.cmdDialog = nil
	case tea.KeyBackspace:
		if len(m.cmdDialog.Filter) > 0 {
			m.cmdDialog.Filter = m.cmdDialog.Filter[:len(m.cmdDialog.Filter)-1]
			m.filterCommands()
		} else {
			// Backspace on empty filter closes dialog
			m.cmdDialog = nil
		}
	case tea.KeyRunes:
		// Add typed characters to filter
		m.cmdDialog.Filter += string(msg.Runes)
		m.filterCommands()
	}
	return m, m.listenForMessages()
}

// filterCommands updates the filtered command list based on current filter.
func (m *Model) filterCommands() {
	if m.cmdDialog == nil {
		return
	}
	filter := strings.ToLower(m.cmdDialog.Filter)
	m.cmdDialog.Filtered = nil
	for _, cmd := range m.cmdDialog.Commands {
		if strings.HasPrefix(strings.ToLower(cmd.Name), filter) {
			m.cmdDialog.Filtered = append(m.cmdDialog.Filtered, cmd)
		}
	}
	// Reset selection if out of bounds
	if m.cmdDialog.Selected >= len(m.cmdDialog.Filtered) {
		m.cmdDialog.Selected = 0
	}
}

// PromptLoadedMsg is sent when the system prompt is fetched.
type PromptLoadedMsg struct {
	Prompt string
	Err    error
}

// showPromptEditor fetches the current prompt and opens the editor.
func (m *Model) showPromptEditor() tea.Cmd {
	return func() tea.Msg {
		prompt, err := m.client.GetSystemPrompt(context.Background(), m.sessionID)
		return PromptLoadedMsg{Prompt: prompt, Err: err}
	}
}

// updatePromptDialog handles input in the prompt editor.
func (m Model) updatePromptDialog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.promptDialog = nil
		return m, m.listenForMessages()
	case tea.KeyCtrlS:
		// Save and close
		newPrompt := m.promptDialog.Editor.Value()
		m.promptDialog = nil
		return m, m.saveSystemPrompt(newPrompt)
	}

	// Let the textarea handle other keys
	var cmd tea.Cmd
	m.promptDialog.Editor, cmd = m.promptDialog.Editor.Update(msg)
	return m, tea.Batch(cmd, m.listenForMessages())
}

// SessionsLoadedMsg is sent when sessions are loaded.
type SessionsLoadedMsg struct {
	Sessions []SessionItem
	Err      error
}

// showSessionDialog loads sessions and shows the picker.
func (m *Model) showSessionDialog() tea.Cmd {
	currentSessionID := m.sessionID // Capture for closure
	cwd := m.cwd
	return func() tea.Msg {
		sessions, err := transcript.ListSessions("~/.ollama-acp/transcripts", cwd)
		if err != nil {
			return SessionsLoadedMsg{Err: err}
		}

		// Filter out current session
		var items []SessionItem
		for _, s := range sessions {
			if s.ID == currentSessionID {
				continue // Skip current session
			}
			items = append(items, SessionItem{
				ID:        s.ID,
				Path:      s.Path,
				StartTime: s.StartTime,
				Preview:   s.Preview,
			})
		}
		return SessionsLoadedMsg{Sessions: items}
	}
}

// updateSessionDialog handles input in the session picker.
func (m Model) updateSessionDialog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyUp:
		if m.sessionDialog.Selected > 0 {
			m.sessionDialog.Selected--
		}
	case tea.KeyDown:
		if m.sessionDialog.Selected < len(m.sessionDialog.Sessions)-1 {
			m.sessionDialog.Selected++
		}
	case tea.KeyEnter:
		if len(m.sessionDialog.Sessions) > 0 {
			selected := m.sessionDialog.Sessions[m.sessionDialog.Selected]
			m.sessionDialog = nil
			return m, m.loadSession(selected.Path)
		}
		m.sessionDialog = nil
	case tea.KeyEsc:
		m.sessionDialog = nil
	}
	return m, m.listenForMessages()
}

// showTaskDialog opens the task dialog or shows a message if no tasks exist.
func (m *Model) showTaskDialog() tea.Cmd {
	tasks := m.handlers.Tasks()
	if len(tasks) == 0 {
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   "No background tasks.",
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return m.listenForMessages()
	}
	// Sort by start time (oldest first)
	sort.Slice(tasks, func(i, j int) bool {
		return tasks[i].StartedAt < tasks[j].StartedAt
	})
	m.taskDialog = &TaskDialog{Tasks: tasks, Selected: 0}
	return m.listenForMessages()
}

// refreshTaskDialog refreshes the task list from handlers. Closes the dialog if empty.
func (m *Model) refreshTaskDialog() {
	tasks := m.handlers.Tasks()
	if len(tasks) == 0 {
		m.taskDialog = nil
		return
	}
	sort.Slice(tasks, func(i, j int) bool {
		return tasks[i].StartedAt < tasks[j].StartedAt
	})
	m.taskDialog.Tasks = tasks
	if m.taskDialog.Selected >= len(tasks) {
		m.taskDialog.Selected = len(tasks) - 1
	}
}

// updateTaskDialog handles input in the task dialog.
func (m Model) updateTaskDialog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// If in log sub-view, Esc goes back to list
	if m.taskDialog.LogView != "" {
		if msg.Type == tea.KeyEsc {
			m.taskDialog.LogView = ""
			m.taskDialog.LogTaskID = ""
		}
		return m, m.listenForMessages()
	}

	switch msg.Type {
	case tea.KeyUp:
		if m.taskDialog.Selected > 0 {
			m.taskDialog.Selected--
		}
	case tea.KeyDown:
		if m.taskDialog.Selected < len(m.taskDialog.Tasks)-1 {
			m.taskDialog.Selected++
		}
	case tea.KeyEnter:
		if len(m.taskDialog.Tasks) > 0 {
			t := m.taskDialog.Tasks[m.taskDialog.Selected]
			output, _, _, err := m.handlers.TaskLogs(t.TaskID)
			if err == nil {
				m.taskDialog.LogView = output
				m.taskDialog.LogTaskID = t.TaskID
			}
		}
	case tea.KeyEsc:
		m.taskDialog = nil
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "l":
			if len(m.taskDialog.Tasks) > 0 {
				t := m.taskDialog.Tasks[m.taskDialog.Selected]
				output, _, _, err := m.handlers.TaskLogs(t.TaskID)
				if err == nil {
					m.taskDialog.LogView = output
					m.taskDialog.LogTaskID = t.TaskID
				}
			}
		case "s":
			if len(m.taskDialog.Tasks) > 0 {
				t := m.taskDialog.Tasks[m.taskDialog.Selected]
				_ = m.handlers.StopTask(t.TaskID)
				m.refreshTaskDialog()
			}
		case "r":
			if len(m.taskDialog.Tasks) > 0 {
				t := m.taskDialog.Tasks[m.taskDialog.Selected]
				m.handlers.ReleaseTask(t.TaskID)
				m.refreshTaskDialog()
			}
		}
	}
	return m, m.listenForMessages()
}

// renderTaskDialog renders the task dialog popup.
func (m Model) renderTaskDialog() string {
	var b strings.Builder

	// Log sub-view
	if m.taskDialog.LogView != "" {
		b.WriteString(m.styles.DialogTitle.Render(" Task Logs "))
		b.WriteString("\n\n")

		lines := strings.Split(m.taskDialog.LogView, "\n")
		maxLines := 15
		start := 0
		if len(lines) > maxLines {
			start = len(lines) - maxLines
		}
		for _, line := range lines[start:] {
			if len(line) > 70 {
				line = line[:67] + "..."
			}
			b.WriteString("  " + line + "\n")
		}
		if len(lines) > maxLines {
			b.WriteString(fmt.Sprintf("\n  ... showing last %d of %d lines", maxLines, len(lines)))
		}

		b.WriteString("\n\n[Esc] Back")
		return m.styles.DialogBox.Render(b.String())
	}

	// Task list view
	b.WriteString(m.styles.DialogTitle.Render(" Background Tasks "))
	b.WriteString("\n\n")

	maxItems := 10
	if len(m.taskDialog.Tasks) < maxItems {
		maxItems = len(m.taskDialog.Tasks)
	}

	for i := 0; i < maxItems; i++ {
		t := m.taskDialog.Tasks[i]

		// Status icon
		icon := "●" // running
		if !t.Running {
			if t.ExitCode != nil && *t.ExitCode == 0 {
				icon = "✓"
			} else {
				icon = "✗"
			}
		}

		// Name or command
		name := t.Name
		if name == "" {
			name = t.Command
		}

		// Elapsed time
		elapsed := time.Since(time.UnixMilli(t.StartedAt)).Truncate(time.Second)
		line := fmt.Sprintf("%s %s  %s", icon, name, elapsed)

		// Truncate
		if len(line) > 60 {
			line = line[:57] + "..."
		}

		if i == m.taskDialog.Selected {
			b.WriteString(m.styles.SelectedOpt.Render("> " + line))
		} else {
			b.WriteString("  " + line)
		}
		b.WriteString("\n")
	}

	if len(m.taskDialog.Tasks) > maxItems {
		b.WriteString(fmt.Sprintf("\n  ... and %d more", len(m.taskDialog.Tasks)-maxItems))
	}

	b.WriteString("\n\n[↑/↓] Select  [Enter/l] Logs  [s] Stop  [r] Release  [Esc] Close")

	return m.styles.DialogBox.Render(b.String())
}

// SessionLoadedMsg is sent when a session transcript is loaded.
type SessionLoadedMsg struct {
	Messages []transcript.ConversationMessage
	Err      error
}

// loadSession loads conversation from a transcript file.
func (m *Model) loadSession(path string) tea.Cmd {
	return func() tea.Msg {
		messages, err := transcript.LoadConversation(path)
		return SessionLoadedMsg{Messages: messages, Err: err}
	}
}

// saveSystemPrompt sends the new prompt to the server.
func (m *Model) saveSystemPrompt(prompt string) tea.Cmd {
	return func() tea.Msg {
		err := m.client.SetSystemPrompt(context.Background(), m.sessionID, prompt)
		if err != nil {
			return ErrorMsg{Err: err}
		}
		return PromptSavedMsg{}
	}
}

// PromptSavedMsg indicates the prompt was saved successfully.
type PromptSavedMsg struct{}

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

	// Forward RAG config from llamington settings to the server.
	var switchRagCfg *acp.SessionRAGConfig
	if m.config.RAG != nil {
		switchRagCfg = &acp.SessionRAGConfig{
			Enabled:        m.config.RAG.Enabled,
			EmbeddingModel: m.config.RAG.EmbeddingModel,
			MaxFragments:   m.config.RAG.MaxFragments,
			MinSimilarity:  m.config.RAG.MinSimilarity,
			ChunkSize:      m.config.RAG.ChunkSize,
		}
	}

	return func() tea.Msg {
		// Build the new client for the active mode. acpPath == "" means
		// in-process: rebuild the engine directly, no process spawn.
		var newClient *Client
		var err error
		if acpPath == "" {
			serverCfg := BuildServerConfig(newModel)
			newClient, err = NewInProcessClient(serverCfg, teaChan)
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
		handlers.RegisterHandlers(newClient)
		go newClient.Run(context.Background())

		ctx := context.Background()
		if err := newClient.Initialize(ctx); err != nil {
			newClient.Close()
			return ModelSwitchErrorMsg{Err: fmt.Errorf("failed to initialize: %w", err)}
		}

		sessionID, err := newClient.NewSession(ctx, cwd, mcpServers, hiddenTools, maxTurns, switchRagCfg, allowedPrefixes, autoMode)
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
		if existing, ok := m.toolCalls[update.ToolCallID]; ok {
			expanded = existing.Expanded
		}

		tc := &ToolCallState{
			ID:       update.ToolCallID,
			Title:    update.Title,
			Kind:     string(update.Kind),
			Status:   string(update.Status),
			Expanded: expanded,
		}
		if update.RawInput != nil {
			tc.RawInput = string(update.RawInput)
		}
		if update.RawOutput != nil {
			tc.RawOutput = string(update.RawOutput)
		}

		// Auto-expand failed tools, edit tools, and todowrite
		if update.Status == acp.ToolStatusFailed {
			tc.Expanded = true
		}
		if strings.Contains(strings.ToLower(update.Title), "edit") ||
			strings.Contains(strings.ToLower(update.Title), "replace_lines") {
			tc.Expanded = true
		}
		if strings.Contains(strings.ToLower(update.Title), "todo_") {
			tc.Expanded = true
		}
		if strings.HasPrefix(strings.ToLower(update.Title), "plan") {
			tc.Expanded = true
		}

		m.toolCalls[update.ToolCallID] = tc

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

	case acp.UpdateTypeAgentMessageChunk:
		// Extract text from content
		if cb, ok := update.Content.(map[string]any); ok {
			if text, ok := cb["text"].(string); ok {
				// Ignore stray chunks that arrive after the turn already ended.
				// This can happen when a streaming chunk notification is in
				// flight while the JSON-RPC response has already completed.
				if !m.pendingPrompt {
					return false
				}
				m.streamBuffer.WriteString(text)

				// Dynamic reasoning: detect intent statements (disabled - too noisy)
				// Enable with /rag dynamic if you want to experiment
				// if m.config.RAG != nil && m.config.RAG.DynamicReasoning && m.ragManager != nil {
				// 	if intent := m.detectIntent(text); intent != "" {
				// 		m.pendingIntent = intent
				// 	}
				// }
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
		// frame anyway — no transcript re-render needed.
		m.contextTokens = update.EstimatedTokens
		m.contextMaxTokens = update.MaxTokens
		return false
	}
	return false
}

// View renders the UI.
func (m Model) View() string {
	if m.width == 0 {
		return "Initializing..."
	}

	var b strings.Builder

	// Main chat area
	b.WriteString(m.viewport.View())
	b.WriteString("\n")

	// Status line
	status := m.renderStatus()
	b.WriteString(status)
	b.WriteString("\n")

	// Input area
	b.WriteString(m.textarea.View())

	// Permission dialog overlay
	if m.permDialog != nil {
		dialog := m.renderPermissionDialog()
		return m.overlayDialog(b.String(), dialog)
	}

	// Model dialog overlay
	if m.modelDialog != nil {
		dialog := m.renderModelDialog()
		return m.overlayDialog(b.String(), dialog)
	}

	// Command picker overlay
	if m.cmdDialog != nil {
		dialog := m.renderCommandDialog()
		return m.overlayDialog(b.String(), dialog)
	}

	// Prompt editor overlay
	if m.promptDialog != nil {
		dialog := m.renderPromptDialog()
		return m.overlayDialog(b.String(), dialog)
	}

	// Session resume dialog overlay
	if m.sessionDialog != nil {
		dialog := m.renderSessionDialog()
		return m.overlayDialog(b.String(), dialog)
	}

	// Task dialog overlay
	if m.taskDialog != nil {
		dialog := m.renderTaskDialog()
		return m.overlayDialog(b.String(), dialog)
	}

	// Question dialog overlay
	if m.questionDialog != nil {
		dialog := m.renderQuestionDialog()
		return m.overlayDialog(b.String(), dialog)
	}

	return b.String()
}

// overlayDialog centers a dialog on top of the output, preserving the chat
// content on both sides of the dialog rather than blanking the full width of
// every row the dialog occupies.
//
// Each overlaid row is rebuilt as: originalLeft (startX cells) + dialogLine +
// originalRight (everything past startX+dialogWidth). The slicing is
// ANSI-aware via x/ansi so styled chat text keeps its escape codes intact.
func (m Model) overlayDialog(output, dialog string) string {
	lines := strings.Split(dialog, "\n")
	// The dialog box width is the widest line — using lines[0] alone breaks
	// when the first line (e.g. a title) is narrower than the body.
	dialogWidth := 0
	for _, l := range lines {
		if w := lipgloss.Width(l); w > dialogWidth {
			dialogWidth = w
		}
	}
	startY := (m.height - len(lines)) / 2
	startX := (m.width - dialogWidth) / 2
	if startX < 0 {
		startX = 0
	}

	outputLines := strings.Split(output, "\n")

	for i, line := range lines {
		y := startY + i
		if y < 0 || y >= len(outputLines) {
			continue
		}
		orig := outputLines[y]
		lineWidth := lipgloss.Width(line)

		// Left portion of the original row: first startX cells. Truncate
		// keeps the leading n cells and drops the rest (tail = "").
		leftPart := ansi.Truncate(orig, startX, "")

		// Right portion of the original row: everything past the dialog.
		// TruncateLeft drops the leading n cells and returns the remainder,
		// so passing (startX + dialogWidth) yields the tail of the row.
		// We pad the dialog line to dialogWidth so the right portion aligns
		// even when this particular line is narrower than the box.
		paddedLine := line + strings.Repeat(" ", max(0, dialogWidth-lineWidth))
		rightPart := ansi.TruncateLeft(orig, startX+dialogWidth, "")

		outputLines[y] = leftPart + paddedLine + rightPart
	}
	return strings.Join(outputLines, "\n")
}

func (m Model) renderChat() string {
	var b strings.Builder

	// Reserve some space for borders/padding
	wrapWidth := m.width - 4
	if wrapWidth < 20 {
		wrapWidth = 20
	}

	for i := range m.messages {
		msg := &m.messages[i]
		// True line offset of this message block within the rendered chat
		// string, measured from the builder's actual newline count. Used for
		// click-to-copy hit-testing; can never drift from the real layout.
		startY := strings.Count(b.String(), "\n")

		switch msg.Role {
		case "banner":
			b.WriteString(m.renderBanner())
		case "user":
			b.WriteString(m.styles.UserLabel.Render("❱ "))
			wrapped := wordwrap.String(msg.Content, wrapWidth-5)
			b.WriteString(m.styles.UserMessage.Render(wrapped))
		case "assistant":
			b.WriteString(m.styles.AssistantLabel.UnsetBold().Render("⬢") + " ")
			b.WriteString(m.renderMarkdown(msg.Content))
		case "system":
			wrapped := wordwrap.String(msg.Content, wrapWidth)
			b.WriteString(m.styles.SystemMessage.Render(wrapped))
		case "command":
			wrapped := wordwrap.String(msg.Content, wrapWidth-3) // Account for border
			b.WriteString(m.styles.CommandOutput.Render(wrapped))
			b.WriteString("\n")
		case "error":
			wrapped := wordwrap.String(msg.Content, wrapWidth-3) // Account for border
			b.WriteString(m.styles.ErrorBox.Render(wrapped))
			b.WriteString("\n")
		case "reasoning":
			// Dynamic reasoning RAG context (blue border)
			header := m.styles.ReasoningLabel.Render("RAG Context")
			wrapped := wordwrap.String(msg.Content, wrapWidth-3) // Account for border
			content := m.styles.ReasoningText.Render(wrapped)
			b.WriteString(m.styles.ReasoningBorder.Render(header + "\n" + content))
			b.WriteString("\n")
		case "tool":
			if msg.ToolCall != nil {
				// The tool block's own hit-box (click to expand/collapse),
				// measured from the builder's actual newline count so it can
				// never drift from the real layout.
				msg.ToolCall.RenderY = strings.Count(b.String(), "\n")
				rendered := m.renderToolCall(msg.ToolCall)
				b.WriteString(rendered)
				msg.ToolCall.RenderHeight = strings.Count(rendered, "\n") + 1
			}
		}

		// Record the message-level hit-box for click-to-copy. It spans from
		// startY through (but not including) the trailing "\n\n" separator we
		// add below — i.e. just the message content, so a click on blank space
		// between messages doesn't count as hitting the prior message. Tool
		// blocks own their own hit-box (handled in handleToolClick), so we
		// exclude them here to avoid a single click both toggling a tool and
		// copying its parent message.
		endY := strings.Count(b.String(), "\n")
		if msg.Role != "tool" && msg.Role != "banner" {
			msg.RenderY = startY
			msg.RenderHeight = endY - startY
		}
		b.WriteString("\n\n")
	}

	return b.String()
}

// renderStreamingBlock renders the in-progress assistant text held in
// streamBuffer using the same label and markdown rendering as a committed
// assistant message. It is composed onto the cached transcript prefix during
// throttled live streaming.
func (m Model) renderStreamingBlock() string {
	label := m.styles.AssistantLabel.UnsetBold().Render("⬢") + " "
	return label + m.renderMarkdown(m.streamBuffer.String())
}

// stopReasonNote returns a user-facing note for a turn stop reason that needs
// explaining, or "" for normal endings. end_turn is the expected case, and
// cancelled is already surfaced by the Ctrl+C path, so both are silent here.
func stopReasonNote(reason string) string {
	switch reason {
	case string(acp.StopReasonMaxTurnRequests):
		return "⚠ Stopped: reached the max turns limit before finishing. " +
			"Increase `maxTurns` in your llamington config (or send another message to continue) to allow longer tasks."
	case string(acp.StopReasonMaxTokens):
		return "⚠ Stopped: reached the model's maximum output length."
	case string(acp.StopReasonRefusal):
		return "⚠ Stopped: the model declined to continue (refusal)."
	default:
		return ""
	}
}

// formatConnectionError formats an error message with helpful suggestions.
func (m Model) formatConnectionError(err error) string {
	errStr := err.Error()
	var b strings.Builder

	b.WriteString("Connection Error\n\n")
	b.WriteString(errStr)
	b.WriteString("\n\n")

	// Add suggestions based on error type
	if strings.Contains(errStr, "connection refused") || strings.Contains(errStr, "cannot connect") {
		b.WriteString("Suggestions:\n")
		b.WriteString("  • Check that your model provider is running\n")
		b.WriteString("  • For Ollama: run 'ollama serve' or check if Ollama app is running\n")
		b.WriteString("  • For LM Studio/OpenAI: verify the server is started\n")
		b.WriteString("  • Check your ~/.llamington/settings.json for correct providerUrl\n")
	} else if strings.Contains(errStr, "timeout") {
		b.WriteString("Suggestions:\n")
		b.WriteString("  • The model provider may be slow to respond\n")
		b.WriteString("  • Check if the model is still loading\n")
		b.WriteString("  • Verify network connectivity\n")
	} else if strings.Contains(errStr, "404") || strings.Contains(errStr, "not found") {
		b.WriteString("Suggestions:\n")
		b.WriteString("  • The model may not be installed\n")
		b.WriteString("  • For Ollama: run 'ollama pull <model-name>'\n")
		b.WriteString("  • Check model name in ~/.llamington/settings.json\n")
	} else {
		b.WriteString("Check ~/.llamington/settings.json for configuration issues.\n")
	}

	b.WriteString("\nPress /exit to quit.")
	return b.String()
}

// initBannerState chooses the banner's random elements (face, tip, and the two
// sprinkle rows) once. It is called whenever a banner marker is added to the
// chat so those elements stay fixed while the banner restyles/rewraps on
// /theme and resize.
func (m *Model) initBannerState() {
	faces := []string{
		"◠  ‿  ◠", // happy
		"◉  ◡  ◉", // excited
		"◠  _  ◠", // thinking
		"●  ◕  ●", // focused
		"◠  ω  ◠", // cute
		"◕  ‿  ◕", // cheerful
		"◉  ◠  ◉", // surprised
		"◠  ▽  ◠", // content
	}
	m.bannerFace = faces[rand.Intn(len(faces))]

	tips := []string{
		"Press Ctrl+O to switch models",
		"Type / to open the command picker",
		"Use /resume to continue a past session",
		"Press Ctrl+C to cancel a streaming response",
		"Use Tab to toggle tool expansion",
		"Try /prompt to customize the system prompt",
		"Press Up/Down arrows for input history",
		"Use /theme to change the color scheme",
		"Try Shift+Tab to expand all tool details",
		"Use /tasks to check background operations",
	}
	m.bannerTip = tips[rand.Intn(len(tips))]

	// Generate random sprinkle positions for coconut flakes.
	sprinkleChars := []string{"░", "·", "•", "°"}
	sprinkleRow := func() string {
		row := "│"
		for i := 0; i < 9; i++ {
			if rand.Intn(4) == 0 {
				row += sprinkleChars[rand.Intn(len(sprinkleChars))]
			} else {
				row += "░"
			}
		}
		return row + "│"
	}
	m.bannerLine2 = sprinkleRow()
	m.bannerLine4 = sprinkleRow()
}

// bannerMessage seeds the banner's random state and returns the role-only chat
// marker for it. The actual styling/wrapping happens in renderBanner at render
// time so the banner tracks the current theme and terminal width.
func (m *Model) bannerMessage() ChatMessage {
	m.initBannerState()
	return ChatMessage{Role: "banner", Timestamp: time.Now()}
}

func (m Model) renderBanner() string {
	// Fall back to freshly generated state if a banner marker predates the
	// stored state (e.g. a resumed session before initBannerState ran).
	face := m.bannerFace
	line2 := m.bannerLine2
	line4 := m.bannerLine4
	tip := m.bannerTip
	if face == "" {
		m.initBannerState()
		face, line2, line4, tip = m.bannerFace, m.bannerLine2, m.bannerLine4, m.bannerTip
	}

	// Cute lamington ASCII art - a happy chocolate-coated coconut cube
	logoLines := []string{
		"╭─────────╮",
		line2,
		"│ " + face + " │",
		line4,
		"╰─O─────O─╯",
	}

	logoStyle := m.styles.BannerLogo
	title := m.styles.BannerTitle.Render("Llamington")
	version := m.styles.BannerVersion.Render("v" + Version)
	labelStyle := m.styles.BannerVersion

	activeModel := m.config.ActiveModel()
	model := m.styles.BannerModel.Render(activeModel.Name)
	cwd := m.styles.BannerDir.Render(m.cwd)
	tipStyle := m.styles.BannerTip.Render("💡 " + tip)

	// Text lines to show next to the logo
	textLines := []string{
		"",
		title + " " + version,
		labelStyle.Render("Model: ") + model,
		labelStyle.Render("Dir:   ") + cwd,
	}

	// Combine logo and text side by side
	var content strings.Builder
	for i, logoLine := range logoLines {
		content.WriteString(logoStyle.Render(logoLine))
		content.WriteString("  ")
		if i < len(textLines) {
			content.WriteString(textLines[i])
		}
		content.WriteString("\n")
	}

	// Add tip line below the logo
	content.WriteString("  ")
	content.WriteString(tipStyle)
	content.WriteString("\n")

	// Calculate box width
	boxWidth := m.width - 4
	if boxWidth < 40 {
		boxWidth = 40
	}

	boxStyle := lipgloss.NewStyle().
		Padding(0, 1).
		Width(boxWidth).Height(6)

	return boxStyle.Render(content.String())
}

func (m Model) renderToolCall(tc *ToolCallState) string {
	// Select accent style by status
	var accentStyle lipgloss.Style
	switch tc.Status {
	case "completed":
		accentStyle = m.styles.ToolAccentGreen
	case "failed":
		accentStyle = m.styles.ToolAccentRed
	default: // pending, in_progress
		accentStyle = m.styles.ToolAccentGray
	}

	// Override accent for non-zero exit codes (handles both JSON and text formats)
	if tc.RawOutput != "" {
		if ec := extractExitCode(tc.RawOutput); ec != "" && ec != "0" {
			accentStyle = m.styles.ToolAccentRed
		}
	}

	shortName := shortenToolName(tc.Title)
	summary := getToolSummary(tc)

	// Build header: ■ Name ┄┄┄fill┄┄┄ summary ░▒▓█
	nameStr := m.styles.ToolName.Render(shortName)
	nameWidth := lipgloss.Width(nameStr)
	gradient := "░▒▓█"

	summaryStr := ""
	summaryWidth := 0
	if summary != "" {
		summaryStr = m.styles.ToolSummary.Render(summary)
		summaryWidth = lipgloss.Width(summaryStr)
	}

	// Calculate fill: ■(1) + space(1) + name + space(1) + fill + space(1) + summary + space(1) + gradient(4)
	usedWidth := 2 + nameWidth // "■ " + name
	if summaryWidth > 0 {
		usedWidth += 1 + summaryWidth // " " + summary
	}
	usedWidth += 1 + 4 // " " + gradient

	fillCount := m.width - usedWidth
	// Narrow terminal: drop summary if fill < 3
	if fillCount < 3 && summaryWidth > 0 {
		summaryStr = ""
		summaryWidth = 0
		usedWidth = 2 + nameWidth + 1 + 4
		fillCount = m.width - usedWidth
	}
	// Still too narrow: drop gradient
	if fillCount < 3 {
		gradient = ""
		usedWidth = 2 + nameWidth
		if summaryWidth > 0 {
			usedWidth += 1 + summaryWidth
		}
		fillCount = m.width - usedWidth
	}
	if fillCount < 0 {
		fillCount = 0
	}

	var header strings.Builder
	header.WriteString(accentStyle.Render("⬢"))
	header.WriteString(" ")
	header.WriteString(nameStr)
	if fillCount > 0 {
		header.WriteString(" ")
		header.WriteString(accentStyle.Render(strings.Repeat("┄", fillCount)))
	}
	if summaryStr != "" {
		header.WriteString(" ")
		header.WriteString(summaryStr)
	}
	if gradient != "" {
		header.WriteString(" ")
		header.WriteString(accentStyle.Render(gradient))
	}

	var content strings.Builder
	content.WriteString(header.String())

	// Expanded content (no border wrapper)
	if tc.Expanded && (tc.Status == "completed" || tc.Status == "failed") {
		content.WriteString("\n")
		content.WriteString(m.renderToolDetails(tc))
	}

	return content.String()
}

// shortenToolName converts full tool names to short display names.
func shortenToolName(title string) string {
	// Common patterns: "bash" -> "Bash"
	name := strings.ToLower(title)

	switch {
	case strings.Contains(name, "bash"):
		return "Bash"
	case strings.Contains(name, "edit"):
		return "Edit"
	case strings.Contains(name, "todo_start"), strings.Contains(name, "todo_done"),
		strings.Contains(name, "todo_skip"), strings.Contains(name, "todo_list"):
		return "Todo"
	case strings.Contains(name, "write"), strings.Contains(name, "fs_write"):
		return "Write"
	case strings.Contains(name, "read"), strings.Contains(name, "fs_read"):
		return "Read"
	case strings.Contains(name, "glob"):
		return "Glob"
	case strings.Contains(name, "grep"):
		return "Grep"
	case strings.Contains(name, "replace_lines"):
		return "ReplaceLines"
	case strings.Contains(name, "insert"):
		return "Insert"
	case strings.Contains(name, "symbols"):
		return "Symbols"
	case strings.Contains(name, "recall"):
		return "Recall"
	case strings.HasPrefix(name, "plan"):
		return "Plan"
	case strings.Contains(name, "web_fetch"):
		return "WebFetch"
	case strings.Contains(name, "web_search"):
		return "WebSearch"
	case strings.Contains(name, "ask_user_question"):
		return "Question"
	case strings.Contains(name, "tree"):
		return "Tree"
	case strings.Contains(name, "stat"):
		return "Stat"
	case strings.Contains(name, "diff"):
		return "Diff"
	case strings.Contains(name, "task_"):
		return "Task"
	default:
		// Try to extract last part after __ or /
		if idx := strings.LastIndex(title, "__"); idx >= 0 {
			return strings.Title(title[idx+2:])
		}
		if idx := strings.LastIndex(title, "/"); idx >= 0 {
			return strings.Title(title[idx+1:])
		}
		return title
	}
}

// getToolSummary returns a brief description based on tool type and input.
func getToolSummary(tc *ToolCallState) string {
	name := strings.ToLower(tc.Title)
	input := tc.RawInput

	switch {
	case strings.Contains(name, "bash"):
		// Extract command from input JSON
		if cmd := extractJSONField(input, "command"); cmd != "" {
			if len(cmd) > 60 {
				cmd = cmd[:57] + "..."
			}
			return cmd
		}
	case strings.Contains(name, "edit"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "todo_start"), strings.Contains(name, "todo_done"),
		strings.Contains(name, "todo_skip"), strings.Contains(name, "todo_list"):
		// Count todos by status from output
		output := extractMCPText(tc.RawOutput)
		if output == "" {
			output = tc.RawOutput
		}
		pending := strings.Count(output, "[ ]")
		inProgress := strings.Count(output, "[>]")
		completed := strings.Count(output, "[x]")
		total := pending + inProgress + completed
		if total > 0 {
			return fmt.Sprintf("%d tasks", total)
		}
	case strings.Contains(name, "write"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "read"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
		if path := extractJSONField(input, "path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "glob"):
		if pattern := extractJSONField(input, "pattern"); pattern != "" {
			return pattern
		}
	case strings.Contains(name, "grep"):
		if pattern := extractJSONField(input, "pattern"); pattern != "" {
			if len(pattern) > 40 {
				pattern = pattern[:37] + "..."
			}
			return pattern
		}
	case strings.Contains(name, "replace_lines"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "insert"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "symbols"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "recall"):
		if query := extractJSONField(input, "query"); query != "" {
			if len(query) > 50 {
				query = query[:47] + "..."
			}
			return fmt.Sprintf("%q", query)
		}
	case name == "plan":
		if title := extractJSONField(input, "title"); title != "" {
			if len(title) > 50 {
				title = title[:47] + "..."
			}
			output := extractMCPText(tc.RawOutput)
			if output == "" {
				output = tc.RawOutput
			}
			if idx := strings.Index(output, "Progress: "); idx >= 0 {
				end := strings.Index(output[idx:], "\n")
				if end < 0 {
					end = len(output) - idx
				}
				return fmt.Sprintf("%s (%s)", title, output[idx+len("Progress: "):idx+end])
			}
			return title
		}
	case strings.HasPrefix(name, "plan_update"):
		stepID := extractJSONField(input, "step_id")
		status := extractJSONField(input, "status")
		if stepID != "" && status != "" {
			return fmt.Sprintf("%s → %s", stepID, status)
		}
	case strings.HasPrefix(name, "plan_status"):
		output := extractMCPText(tc.RawOutput)
		if output == "" {
			output = tc.RawOutput
		}
		if idx := strings.Index(output, "Progress: "); idx >= 0 {
			end := strings.Index(output[idx:], "\n")
			if end < 0 {
				end = len(output) - idx
			}
			return output[idx : idx+end]
		}
		return "Checking progress"
	case strings.Contains(name, "ask_user_question"):
		// Show first question's header as summary
		if header := extractJSONField(input, "header"); header != "" {
			return header
		}
		if question := extractJSONField(input, "question"); question != "" {
			if len(question) > 50 {
				question = question[:47] + "..."
			}
			return question
		}
	case strings.Contains(name, "web_fetch"):
		if url := extractJSONField(input, "url"); url != "" {
			return shortPath(url)
		}
	case strings.Contains(name, "web_search"):
		if query := extractJSONField(input, "query"); query != "" {
			if len(query) > 50 {
				query = query[:47] + "..."
			}
			return query
		}
	case strings.Contains(name, "tree"):
		if path := extractJSONField(input, "path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "stat"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "diff"):
		// Summarize by counting changed files in the diff output.
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			if files := strings.Count(content, "diff --git"); files > 0 {
				if files == 1 {
					return "1 file"
				}
				return fmt.Sprintf("%d files", files)
			}
		}
	}
	return ""
}

// extractJSONField extracts a string field from JSON input.
func extractJSONField(jsonStr, field string) string {
	// Try multiple patterns for field extraction
	patterns := []string{
		fmt.Sprintf(`"%s":"`, field),
		fmt.Sprintf(`"%s": "`, field),
	}

	for _, search := range patterns {
		idx := strings.Index(jsonStr, search)
		if idx >= 0 {
			start := idx + len(search)
			// Scan character by character to find the closing quote,
			// properly handling escape sequences like \" and \\
			i := start
			for i < len(jsonStr) {
				ch := jsonStr[i]
				if ch == '\\' && i+1 < len(jsonStr) {
					// Skip escaped character (including \", \\, \n, etc.)
					i += 2
					continue
				}
				if ch == '"' {
					// Found the closing quote
					value := jsonStr[start:i]
					return unescapeJSON(value)
				}
				i++
			}
		}
	}
	return ""
}

// extractJSONNumber extracts a numeric field value from JSON input.
func extractJSONNumber(jsonStr, field string) string {
	for _, sep := range []string{`"` + field + `":`, `"` + field + `": `} {
		idx := strings.Index(jsonStr, sep)
		if idx >= 0 {
			start := idx + len(sep)
			// skip whitespace
			for start < len(jsonStr) && jsonStr[start] == ' ' {
				start++
			}
			end := start
			for end < len(jsonStr) && jsonStr[end] >= '0' && jsonStr[end] <= '9' {
				end++
			}
			if end > start {
				return jsonStr[start:end]
			}
		}
	}
	return ""
}

// extractExitCode extracts exit code from tool output in either format:
// - Structured JSON: {"exitCode":127,...}
// - Text suffix: [Exit code: 127]
func extractExitCode(rawOutput string) string {
	// Try structured JSON first
	if ec := extractJSONNumber(rawOutput, "exitCode"); ec != "" {
		return ec
	}
	// Try text pattern [Exit code: N] from MCP text content
	text := rawOutput
	if idx := strings.Index(text, `"text":"`); idx >= 0 {
		// Quick extract from MCP wrapper for pattern matching
		inner := text[idx:]
		if ci := strings.Index(inner, "[Exit code: "); ci >= 0 {
			rest := inner[ci+len("[Exit code: "):]
			if end := strings.IndexByte(rest, ']'); end > 0 {
				return rest[:end]
			}
		}
	}
	if idx := strings.Index(text, "[Exit code: "); idx >= 0 {
		rest := text[idx+len("[Exit code: "):]
		if end := strings.IndexByte(rest, ']'); end > 0 {
			return rest[:end]
		}
	}
	return ""
}

// extractMCPText extracts text from MCP tool result format [{"type":"text","text":"..."}]
func extractMCPText(jsonStr string) string {
	// Look for "text":" pattern (MCP TextContent format)
	text := extractJSONField(jsonStr, "text")
	if text != "" {
		return text
	}
	// Fallback: if it doesn't look like JSON, return as-is
	if !strings.HasPrefix(strings.TrimSpace(jsonStr), "[") && !strings.HasPrefix(strings.TrimSpace(jsonStr), "{") {
		return jsonStr
	}
	return ""
}

// extractStartLine extracts the start line number from "(lines N-M)" in edit tool output.
// Returns the start line number, or 0 if not found.
func extractStartLine(output string) int {
	re := regexp.MustCompile(`\(lines (\d+)-\d+\)`)
	if m := re.FindStringSubmatch(output); len(m) > 1 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	return 0
}

// unescapeJSON unescapes JSON escape sequences including Unicode.
func unescapeJSON(s string) string {
	// Try using strconv.Unquote for proper JSON string unescaping
	// Wrap in quotes since Unquote expects a quoted string
	if unquoted, err := strconv.Unquote(`"` + s + `"`); err == nil {
		return unquoted
	}
	// Fallback to manual replacement if Unquote fails
	s = strings.ReplaceAll(s, `\"`, `"`)
	s = strings.ReplaceAll(s, `\\`, `\`)
	s = strings.ReplaceAll(s, `\n`, "\n")
	s = strings.ReplaceAll(s, `\t`, "\t")
	s = strings.ReplaceAll(s, `\r`, "\r")
	return s
}

// shortPath returns a shortened file path.
func shortPath(path string) string {
	// Show just filename or last 2 components
	parts := strings.Split(path, "/")
	if len(parts) <= 2 {
		return path
	}
	return ".../" + strings.Join(parts[len(parts)-2:], "/")
}

// renderToolDetails renders expanded tool output.
func (m Model) renderToolDetails(tc *ToolCallState) string {
	name := strings.ToLower(tc.Title)
	indent := "  "

	// Width for wrapped content (account for indent)
	wrapWidth := m.width - 4
	if wrapWidth < 20 {
		wrapWidth = 20
	}

	var b strings.Builder
	detailStyle := m.styles.ToolDetailText

	switch {
	case strings.Contains(name, "bash"):
		// Show command output — bash tool returns plain text with [Exit code: N] suffix
		if tc.RawOutput != "" {
			output := extractMCPText(tc.RawOutput)
			if output == "" {
				output = tc.RawOutput
			}
			// Don't show raw JSON wrapper as output
			if output == "" || output == tc.RawOutput && strings.HasPrefix(strings.TrimSpace(output), "{") {
				break
			}
			lines := strings.Split(output, "\n")
			maxLines := 10
			if len(lines) > maxLines {
				lines = append(lines[:maxLines], fmt.Sprintf("... (%d more lines)", len(lines)-maxLines))
			}
			for _, line := range lines {
				if len(line) > wrapWidth {
					line = line[:wrapWidth-3] + "..."
				}
				b.WriteString(indent)
				// Style exit code lines as errors
				if strings.HasPrefix(line, "[Exit code: ") {
					b.WriteString(m.styles.ToolStderr.Render(line))
				} else {
					b.WriteString(detailStyle.Render(line))
				}
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "edit"):
		// Show diff-like output with syntax highlighting and background
		filePath := extractJSONField(tc.RawInput, "file_path")
		oldStr := extractJSONField(tc.RawInput, "old_string")
		newStr := extractJSONField(tc.RawInput, "new_string")
		// Extract start line number from tool output (e.g. "(lines 42-45)")
		startLine := 0
		if tc.RawOutput != "" {
			outputText := extractMCPText(tc.RawOutput)
			startLine = extractStartLine(outputText)
		}
		diffWidth := wrapWidth - len(indent)
		if oldStr != "" || newStr != "" {
			m.renderDiffBlock(&b, oldStr, newStr, filePath, indent, startLine, diffWidth)
		}

	case strings.Contains(name, "read"):
		// Show file preview
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			lines := strings.Split(content, "\n")
			maxLines := 8
			if len(lines) > maxLines {
				lines = append(lines[:maxLines], fmt.Sprintf("... (%d more lines)", len(lines)-maxLines))
			}
			for _, line := range lines {
				if len(line) > wrapWidth {
					line = line[:wrapWidth-3] + "..."
				}
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(line))
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "glob"), strings.Contains(name, "grep"):
		// Show matched files
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			lines := strings.Split(content, "\n")
			maxLines := 8
			if len(lines) > maxLines {
				lines = append(lines[:maxLines], fmt.Sprintf("... (%d more)", len(lines)-maxLines))
			}
			for _, line := range lines {
				if line != "" {
					b.WriteString(indent)
					b.WriteString(detailStyle.Render(shortPath(line)))
					b.WriteString("\n")
				}
			}
		}

	case strings.Contains(name, "todo_start"), strings.Contains(name, "todo_done"),
		strings.Contains(name, "todo_skip"), strings.Contains(name, "todo_list"):
		// Show todo list with styled status icons
		if tc.RawOutput != "" {
			// Extract text from MCP format
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			lines := strings.Split(content, "\n")
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				b.WriteString(indent)
				switch {
				case strings.HasPrefix(line, "[ ]"):
					// Pending - dim
					b.WriteString(detailStyle.Render(line))
				case strings.HasPrefix(line, "[>]"):
					// In progress - yellow/highlight
					b.WriteString(m.styles.ToolEmphasis.Render(line))
				case strings.HasPrefix(line, "[x]"):
					// Completed - green
					b.WriteString(m.styles.ToolDiffAdd.Render(line))
				case strings.HasPrefix(line, "→"):
					// Prompt - cyan
					b.WriteString(m.styles.ToolEmphasis.Render(line))
				case strings.HasPrefix(line, "All tasks"):
					// All done - green
					b.WriteString(m.styles.ToolDiffAdd.Render(line))
				default:
					b.WriteString(detailStyle.Render(line))
				}
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "replace_lines"):
		// Show diff-like output with syntax highlighting (similar to edit)
		filePath := extractJSONField(tc.RawInput, "file_path")
		newStr := extractJSONField(tc.RawInput, "new_content")
		// Old content comes from the tool output JSON
		oldStr := extractJSONField(extractMCPText(tc.RawOutput), "old_content")
		// Get start line from input args
		rlStartLine := 0
		if s := extractJSONNumber(tc.RawInput, "start_line"); s != "" {
			rlStartLine, _ = strconv.Atoi(s)
		}
		diffWidth := wrapWidth - len(indent)
		if oldStr != "" || newStr != "" {
			m.renderDiffBlock(&b, oldStr, newStr, filePath, indent, rlStartLine, diffWidth)
		}

	case name == "plan" || strings.HasPrefix(name, "plan_update") || strings.HasPrefix(name, "plan_status"):
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			for _, line := range strings.Split(content, "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					b.WriteString("\n")
					continue
				}
				b.WriteString(indent)
				switch {
				case strings.HasPrefix(trimmed, "✓"):
					b.WriteString(m.styles.ToolDiffAdd.Render(trimmed))
				case strings.HasPrefix(trimmed, "→"):
					b.WriteString(m.styles.ToolEmphasis.Render(trimmed))
				case strings.HasPrefix(trimmed, "○"):
					b.WriteString(detailStyle.Render(trimmed))
				case strings.HasPrefix(trimmed, "–"):
					b.WriteString(detailStyle.Render(trimmed))
				case strings.HasPrefix(trimmed, "## Plan:"):
					b.WriteString(m.styles.ToolName.Render(trimmed))
				case strings.HasPrefix(trimmed, "Progress:"):
					b.WriteString(m.styles.ToolSummary.Render(trimmed))
				case strings.HasPrefix(trimmed, "Plan created"):
					b.WriteString(m.styles.ToolSummary.Render(trimmed))
				case strings.HasPrefix(trimmed, "Next step:"):
					b.WriteString(m.styles.ToolEmphasis.Render(trimmed))
				default:
					b.WriteString(detailStyle.Render(trimmed))
				}
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "web_search"):
		// Format search results as a summary
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			// Parse and display search results in a concise format
			lines := strings.Split(content, "\n")
			resultCount := 0
			for _, line := range lines {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				// Count result lines (those starting with ### or containing URLs)
				if strings.HasPrefix(trimmed, "###") || strings.Contains(trimmed, "- URL:") {
					resultCount++
				}
			}
			// Show a summary line
			if resultCount > 0 {
				b.WriteString(indent)
				b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("%d results", resultCount)))
				b.WriteString("\n")
			}
			// Show first few result titles
			titleCount := 0
			for _, line := range lines {
				if titleCount >= 5 {
					break
				}
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "### ") {
					title := strings.TrimPrefix(trimmed, "### ")
					if len(title) > wrapWidth-len(indent)-3 {
						title = title[:wrapWidth-len(indent)-6] + "..."
					}
					b.WriteString(indent)
					b.WriteString(m.styles.ToolName.Render("▸ " + title))
					b.WriteString("\n")
					titleCount++
				}
			}
			if titleCount > 0 && titleCount < resultCount {
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(fmt.Sprintf("... and %d more", resultCount-titleCount)))
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "web_fetch"):
		// Format web fetch as a summary
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			lines := strings.Split(content, "\n")
			// Count non-empty lines
			lineCount := 0
			for _, line := range lines {
				if strings.TrimSpace(line) != "" {
					lineCount++
				}
			}
			b.WriteString(indent)
			b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("%d lines fetched", lineCount)))
			b.WriteString("\n")
			// Show first few lines of content
			previewCount := 0
			for _, line := range lines {
				if previewCount >= 3 {
					break
				}
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				if len(trimmed) > wrapWidth-len(indent)-3 {
					trimmed = trimmed[:wrapWidth-len(indent)-6] + "..."
				}
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(trimmed))
				b.WriteString("\n")
				previewCount++
			}
			if lineCount > previewCount {
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(fmt.Sprintf("... (%d more lines)", lineCount-previewCount)))
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "ask_user_question"):
		// Show questions and answers
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			for _, line := range strings.Split(content, "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				b.WriteString(indent)
				if strings.HasPrefix(trimmed, "- ") {
					// Answer line "- question: answer" — highlight the answer
					if idx := strings.Index(trimmed[2:], ": "); idx >= 0 {
						q := trimmed[:2+idx+2]
						a := trimmed[2+idx+2:]
						b.WriteString(detailStyle.Render(q))
						b.WriteString(m.styles.ToolName.Render(a))
					} else {
						b.WriteString(detailStyle.Render(trimmed))
					}
				} else if strings.HasPrefix(trimmed, "User") {
					b.WriteString(m.styles.ToolSummary.Render(trimmed))
				} else {
					b.WriteString(detailStyle.Render(trimmed))
				}
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "recall"):
		// Format RAG recall results
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			// Count result entries (lines starting with digits like "1. **")
			lines := strings.Split(content, "\n")
			resultCount := 0
			for _, line := range lines {
				trimmed := strings.TrimSpace(line)
				// Count lines like "1. **Section Name**"
				if matched, _ := regexp.MatchString(`^\d+\.\s+\*\*`, trimmed); matched {
					resultCount++
				}
			}
			// Show result count
			if resultCount > 0 {
				b.WriteString(indent)
				b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("%d results", resultCount)))
				b.WriteString("\n")
			}
			// Show section titles and sources
			for _, line := range lines {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					continue
				}
				// Match "1. **Section Name** (relevance: X%)"
				if matched, _ := regexp.MatchString(`^\d+\.\s+\*\*`, trimmed); matched {
					// Extract just the section name without the number and formatting
					title := regexp.MustCompile(`^\d+\.\s+\*\*`).ReplaceAllString(trimmed, "")
					title = strings.TrimSuffix(title, "**")
					// Remove relevance part if present
					if idx := strings.Index(title, "** (relevance:"); idx >= 0 {
						title = title[:idx]
					}
					if len(title) > wrapWidth-len(indent)-3 {
						title = title[:wrapWidth-len(indent)-6] + "..."
					}
					b.WriteString(indent)
					b.WriteString(m.styles.ToolName.Render("▸ " + title))
					b.WriteString("\n")
				} else if strings.HasPrefix(trimmed, "Source:") {
					// Show source info
					source := strings.TrimPrefix(trimmed, "Source:")
					source = strings.TrimSpace(source)
					if len(source) > wrapWidth-len(indent)-3 {
						source = source[:wrapWidth-len(indent)-6] + "..."
					}
					b.WriteString(indent)
					b.WriteString(detailStyle.Render("   " + source))
					b.WriteString("\n")
				}
			}
		}

	case strings.Contains(name, "diff"):
		// The `diff` tool runs `git diff` and returns the unified diff as
		// text. There's no dedicated case above, so without this it fell
		// through to the default branch whose `len(RawOutput) < 500` guard
		// suppresses any real diff (almost always > 500 chars) — leaving the
		// expanded tool body blank. Render the diff with add/remove/context
		// coloring, capping by line count rather than byte length.
		if tc.RawOutput != "" {
			content := extractMCPText(tc.RawOutput)
			if content == "" {
				content = tc.RawOutput
			}
			lines := strings.Split(content, "\n")
			maxLines := 200 // keep huge diffs from blowing up the viewport
			truncated := false
			if len(lines) > maxLines {
				lines = lines[:maxLines]
				truncated = true
			}
			for _, line := range lines {
				if len(line) > wrapWidth {
					line = line[:wrapWidth-3] + "..."
				}
				b.WriteString(indent)
				switch {
				case strings.HasPrefix(line, "diff --git") || strings.HasPrefix(line, "diff --cc"):
					b.WriteString(m.styles.ToolName.Render(line))
				case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
					b.WriteString(m.styles.ToolEmphasis.Render(line))
				case strings.HasPrefix(line, "@@"):
					b.WriteString(m.styles.ToolSummary.Render(line))
				case strings.HasPrefix(line, "+"):
					b.WriteString(m.styles.ToolDiffAdd.Render(line))
				case strings.HasPrefix(line, "-"):
					b.WriteString(m.styles.ToolDiffRemove.Render(line))
				default:
					b.WriteString(detailStyle.Render(line))
				}
				b.WriteString("\n")
			}
			if truncated {
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(fmt.Sprintf("... (%d more lines)", len(strings.Split(content, "\n"))-maxLines)))
				b.WriteString("\n")
			}
		}

	default:
		// Generic output
		if tc.RawOutput != "" && len(tc.RawOutput) < 500 {
			b.WriteString(indent)
			b.WriteString(detailStyle.Render(truncateLines(tc.RawOutput, 5)))
			b.WriteString("\n")
		}
	}

	return b.String()
}

// truncateLines limits text to n lines.
func truncateLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[:n], "\n") + fmt.Sprintf("\n... (%d more lines)", len(lines)-n)
}

func (m Model) renderStatus() string {
	// Choose accent: blue when connected, red when disconnected
	accentStyle := m.styles.StatusAccent
	if !m.connected {
		accentStyle = m.styles.ErrorStyle
	}

	// Left side: ⬢ Connected/Disconnected or spinner + thinking
	var leftStr string
	if m.pendingPrompt {
		leftStr = m.spinner.View() + m.styles.StatusLabel.Render("thinking...")
	} else {
		stateText := "Connected"
		if !m.connected {
			stateText = "Disconnected"
		}
		// Shell mode: when the current input starts with "!", indicate
		// that submitting will run it in the shell rather than prompt
		// the model. The connection is unaffected; only the label changes.
		if m.connected && strings.HasPrefix(m.textarea.Value(), "!") {
			stateText = "Shell mode"
		}
		leftStr = accentStyle.Render("⬢") + " " + m.styles.StatusLabel.Render(stateText)
	}
	leftWidth := lipgloss.Width(leftStr)

	// Right info parts (only when connected)
	gradient := "░▒▓█"
	var rightParts []string
	if m.connected {
		activeModel := m.config.ActiveModel()
		if activeModel.Name != "" {
			rightParts = append(rightParts, activeModel.Name)
		}
		if m.gitBranch != "" {
			rightParts = append(rightParts, m.gitBranch)
		}
		if m.contextMaxTokens > 0 && m.contextTokens > 0 {
			pct := float64(m.contextTokens) / float64(m.contextMaxTokens) * 100
			rightParts = append(rightParts, fmt.Sprintf("ctx %.0f%%", pct))
		}
		if m.turnCount > 0 {
			rightParts = append(rightParts, fmt.Sprintf("~%d turns", m.turnCount))
		}
		if taskCount := m.handlers.TaskCount(); taskCount > 0 {
			rightParts = append(rightParts, fmt.Sprintf("%d tasks", taskCount))
		}
	}

	rightStr := ""
	rightWidth := 0
	if len(rightParts) > 0 {
		rightStr = m.styles.StatusInfo.Render(strings.Join(rightParts, " | "))
		rightWidth = lipgloss.Width(rightStr)
	}

	// Calculate fill: ⬢(1) + space(1) + label + space(1) + fill + space(1) + info + space(1) + gradient(4)
	usedWidth := leftWidth
	if rightWidth > 0 {
		usedWidth += 1 + rightWidth // " " + info
	}
	usedWidth += 1 + 4 // " " + gradient

	fillCount := m.width - usedWidth
	// Narrow terminal: drop right info if fill < 3
	if fillCount < 3 && rightWidth > 0 {
		rightStr = ""
		rightWidth = 0
		usedWidth = leftWidth + 1 + 4
		fillCount = m.width - usedWidth
	}
	// Still too narrow: drop gradient
	if fillCount < 3 {
		gradient = ""
		usedWidth = leftWidth
		if rightWidth > 0 {
			usedWidth += 1 + rightWidth
		}
		fillCount = m.width - usedWidth
	}
	if fillCount < 0 {
		fillCount = 0
	}

	var b strings.Builder
	b.WriteString(leftStr)
	if fillCount > 0 {
		b.WriteString(" ")
		b.WriteString(accentStyle.Render(strings.Repeat("┄", fillCount)))
	}
	if rightStr != "" {
		b.WriteString(" ")
		b.WriteString(rightStr)
	}
	if gradient != "" {
		b.WriteString(" ")
		b.WriteString(accentStyle.Render(gradient))
	}

	result := b.String()

	// Append a single extra line below the status bar for transient notices.
	// Prefer the copy confirmation while it's active; otherwise show the last
	// error. Keeping them mutually exclusive avoids pushing the textarea down
	// by more than one line (the viewport is sized for height-6 assuming a
	// single status line, so we never stack both).
	if m.copyFlash != "" {
		result += "\n" + m.styles.StatusInfo.Render(m.copyFlash)
	} else if m.lastError != "" {
		result += "\n" + m.styles.ErrorStyle.Render("Error: "+m.lastError)
	}

	return result
}

// getGitBranch returns the current git branch for the given directory,
// or an empty string if not in a git repo or on error.
func getGitBranch(cwd string) string {
	cmd := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD")
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (m Model) renderPermissionDialog() string {
	var b strings.Builder

	// Use most of window width, with some padding
	maxWidth := m.width - 12
	if maxWidth < 60 {
		maxWidth = 60
	}

	b.WriteString(m.styles.DialogTitle.Render(" Permission Required "))
	b.WriteString("\n\n")

	// Tool name
	toolName := shortenToolName(m.permDialog.ToolCall.Name)
	b.WriteString(fmt.Sprintf("Tool: %s\n", toolName))

	// Scrollable content area
	if len(m.permDialog.ContentLines) > 0 {
		b.WriteString("\n")

		// Calculate visible range
		start := m.permDialog.ScrollOffset
		end := start + m.permDialog.MaxVisible
		if end > len(m.permDialog.ContentLines) {
			end = len(m.permDialog.ContentLines)
		}

		// Show scroll indicator if needed
		if start > 0 {
			b.WriteString(m.styles.ToolSummary.Render("  ↑ more above"))
			b.WriteString("\n")
		}

		// Render visible lines (already styled, don't truncate - let dialog box handle it)
		for i := start; i < end; i++ {
			b.WriteString(m.permDialog.ContentLines[i])
			b.WriteString("\n")
		}

		// Show scroll indicator if needed
		if end < len(m.permDialog.ContentLines) {
			b.WriteString(m.styles.ToolSummary.Render(fmt.Sprintf("  ↓ %d more lines", len(m.permDialog.ContentLines)-end)))
			b.WriteString("\n")
		}
	}

	b.WriteString("\n")

	// Options
	for i, opt := range m.permDialog.Options {
		cursor := "  "
		style := m.styles.OptionItem
		if i == m.permDialog.Selected {
			cursor = "> "
			style = m.styles.SelectedOpt
		}
		b.WriteString(style.Render(fmt.Sprintf("%s%s", cursor, opt.Label)))
		b.WriteString("\n")
	}

	// Help text
	helpText := "[↑/↓] Select  [Enter] Confirm  [Esc] Cancel"
	if len(m.permDialog.ContentLines) > m.permDialog.MaxVisible {
		helpText = "[j/k] Scroll  [↑/↓] Select  [Enter] Confirm  [Esc] Cancel"
	}
	b.WriteString("\n" + m.styles.ToolSummary.Render(helpText))

	return m.styles.DialogBox.Width(maxWidth).Render(b.String())
}

// preparePermissionContent generates the content lines for the permission dialog
// with syntax highlighting for edit (diff) and write (code) operations.
func (m Model) preparePermissionContent() []string {
	name := strings.ToLower(m.permDialog.ToolCall.Name)
	input := m.permDialog.ToolCall.RawInput
	var lines []string

	switch {
	case strings.Contains(name, "edit"):
		// Show diff view
		filePath := extractJSONField(input, "file_path")
		oldStr := extractJSONField(input, "old_string")
		newStr := extractJSONField(input, "new_string")

		if filePath != "" {
			lines = append(lines, m.styles.ToolSummary.Render("File: "+shortPath(filePath)))
			lines = append(lines, "")
		}

		if oldStr != "" || newStr != "" {
			ops := diffLines(strings.Split(oldStr, "\n"), strings.Split(newStr, "\n"))
			for _, op := range ops {
				highlighted := highlightLine(op.Content, filePath, m.styles.ChromaStyle)
				switch op.Kind {
				case DiffEqual:
					lines = append(lines, m.styles.ToolDetailText.Render("  "+highlighted))
				case DiffDelete:
					lines = append(lines, m.styles.ToolDiffRemove.Render("- "+highlighted))
				case DiffInsert:
					lines = append(lines, m.styles.ToolDiffAdd.Render("+ "+highlighted))
				}
			}
		}

	case strings.Contains(name, "write"):
		// Show code content
		filePath := extractJSONField(input, "file_path")
		content := extractJSONField(input, "content")

		if filePath != "" {
			lines = append(lines, m.styles.ToolSummary.Render("File: "+shortPath(filePath)))
			lines = append(lines, "")
		}

		if content != "" {
			for _, line := range strings.Split(content, "\n") {
				lines = append(lines, m.styles.ToolDetailText.Render(line))
			}
		}

	case strings.Contains(name, "bash"):
		// Show command
		command := extractJSONField(input, "command")
		if command != "" {
			lines = append(lines, m.styles.ToolSummary.Render("Command:"))
			for _, line := range strings.Split(command, "\n") {
				lines = append(lines, "  "+line)
			}
		}

	case strings.Contains(name, "replace_lines"):
		// Show file, line range, and new content
		filePath := extractJSONField(input, "file_path")
		startLine := extractJSONField(input, "start_line")
		endLine := extractJSONField(input, "end_line")
		newContent := extractJSONField(input, "new_content")

		if filePath != "" {
			lines = append(lines, m.styles.ToolSummary.Render("File: "+shortPath(filePath)))
		}
		if startLine != "" && endLine != "" {
			lines = append(lines, m.styles.ToolSummary.Render(fmt.Sprintf("Lines: %s-%s", startLine, endLine)))
		}
		lines = append(lines, "")

		if newContent != "" {
			lines = append(lines, m.styles.ToolSummary.Render("New content:"))
			for _, line := range strings.Split(newContent, "\n") {
				highlighted := highlightLine(line, filePath, m.styles.ChromaStyle)
				lines = append(lines, m.styles.ToolDiffAdd.Render("+ "+highlighted))
			}
		}

	default:
		// Generic JSON display
		if input != "" {
			lines = append(lines, m.styles.ToolSummary.Render("Input:"))
			// Pretty print JSON if possible
			var prettyJSON map[string]any
			if err := json.Unmarshal([]byte(input), &prettyJSON); err == nil {
				for k, v := range prettyJSON {
					vStr := fmt.Sprintf("%v", v)
					if len(vStr) > 50 {
						vStr = vStr[:47] + "..."
					}
					lines = append(lines, fmt.Sprintf("  %s: %s", k, vStr))
				}
			} else {
				lines = append(lines, "  "+input)
			}
		}
	}

	return lines
}

func (m Model) renderQuestionDialog() string {
	var b strings.Builder

	maxWidth := m.width - 12
	if maxWidth < 60 {
		maxWidth = 60
	}

	q := m.questionDialog.Questions[m.questionDialog.CurrentQ]

	// Header chip + progress
	header := q.Header
	if len(m.questionDialog.Questions) > 1 {
		header += fmt.Sprintf(" (%d/%d)", m.questionDialog.CurrentQ+1, len(m.questionDialog.Questions))
	}
	b.WriteString(m.styles.DialogTitle.Render(" " + header + " "))
	b.WriteString("\n\n")

	// Question text (word-wrapped)
	wrapWidth := maxWidth - 6
	if wrapWidth < 40 {
		wrapWidth = 40
	}
	wrapped := wordwrap.String(q.Question, wrapWidth)
	b.WriteString(wrapped)
	b.WriteString("\n\n")

	// Options list
	for i, opt := range q.Options {
		cursor := "  "
		if i == m.questionDialog.Selected {
			cursor = "> "
		}

		var line string
		if q.MultiSelect {
			check := "[ ]"
			if m.questionDialog.Toggled[i] {
				check = "[x]"
			}
			line = fmt.Sprintf("%s%s %s", cursor, check, opt.Label)
		} else {
			line = fmt.Sprintf("%s%s", cursor, opt.Label)
		}

		style := m.styles.OptionItem
		if i == m.questionDialog.Selected {
			style = m.styles.SelectedOpt
		}
		b.WriteString(style.Render(line))
		b.WriteString("\n")

		// Show description in muted style
		if opt.Description != "" {
			desc := wordwrap.String(opt.Description, wrapWidth-6)
			b.WriteString(m.styles.ToolSummary.Render("      " + desc))
			b.WriteString("\n")
		}
	}

	// "Other" entry
	otherCursor := "  "
	otherIdx := len(q.Options)
	if m.questionDialog.Selected == otherIdx {
		otherCursor = "> "
	}
	otherStyle := m.styles.OptionItem
	if m.questionDialog.Selected == otherIdx {
		otherStyle = m.styles.SelectedOpt
	}
	b.WriteString(otherStyle.Render(otherCursor + "Other..."))
	b.WriteString("\n")

	// "Other" text input area
	if m.questionDialog.OtherMode {
		b.WriteString("\n")
		inputLine := "  > " + m.questionDialog.OtherText + "_"
		b.WriteString(m.styles.SelectedOpt.Render(inputLine))
		b.WriteString("\n")
	}

	// Help text
	b.WriteString("\n")
	helpParts := []string{"[↑/↓] Select", "[Enter] Confirm", "[Esc] Cancel"}
	if q.MultiSelect {
		helpParts = []string{"[↑/↓] Select", "[Space] Toggle", "[Enter] Confirm", "[Esc] Cancel"}
	}
	if m.questionDialog.OtherMode {
		helpParts = []string{"[Type] Enter text", "[Enter] Confirm", "[Esc] Back"}
	}
	b.WriteString(m.styles.ToolSummary.Render(strings.Join(helpParts, "  ")))

	return m.styles.DialogBox.Width(maxWidth).Render(b.String())
}

func (m Model) renderModelDialog() string {
	var b strings.Builder

	b.WriteString(m.styles.DialogTitle.Render(" Select Model "))
	b.WriteString("\n\n")

	currentIndex := m.config.SelectedIndex()
	for i, model := range m.modelDialog.Models {
		cursor := "  "
		style := m.styles.OptionItem
		if i == m.modelDialog.Selected {
			cursor = "> "
			style = m.styles.SelectedOpt
		}

		label := model.Name
		if model.Model != "" && model.Model != model.Name {
			label = fmt.Sprintf("%s (%s)", model.Name, model.Model)
		}

		// Mark current model
		if i == currentIndex {
			label += " ●"
		}

		b.WriteString(style.Render(fmt.Sprintf("%s%s", cursor, label)))
		b.WriteString("\n")
	}

	b.WriteString("\n[Up/Down] Select  [Enter] Switch  [Esc] Cancel")

	return m.styles.DialogBox.Render(b.String())
}

func (m Model) renderCommandDialog() string {
	var b strings.Builder

	b.WriteString(m.styles.DialogTitle.Render(" Commands "))
	b.WriteString("\n\n")

	// Show filter input
	filterDisplay := "/" + m.cmdDialog.Filter
	if m.cmdDialog.Filter == "" {
		filterDisplay = "/..."
	}
	b.WriteString(fmt.Sprintf("  %s\n\n", filterDisplay))

	// Show filtered commands
	if len(m.cmdDialog.Filtered) == 0 {
		b.WriteString(m.styles.SystemMessage.Render("  No matching commands"))
		b.WriteString("\n")
	} else {
		// First pass: find max command+args width for alignment
		maxWidth := 0
		for _, cmd := range m.cmdDialog.Filtered {
			w := len(cmd.Name) + 1 // "/" prefix
			if cmd.Args != "" {
				w += 1 + len(cmd.Args)
			}
			if w > maxWidth {
				maxWidth = w
			}
		}
		padTo := maxWidth + 2 // gap before "- "
		for i, cmd := range m.cmdDialog.Filtered {
			cursor := "  "
			style := m.styles.OptionItem
			if i == m.cmdDialog.Selected {
				cursor = "> "
				style = m.styles.SelectedOpt
			}

			label := "/" + cmd.Name
			if cmd.Args != "" {
				label += " " + cmd.Args
			}
			if cmd.Description != "" {
				for len(label) < padTo {
					label += " "
				}
				label += "- " + cmd.Description
			}

			b.WriteString(style.Render(fmt.Sprintf("%s%s", cursor, label)))
			b.WriteString("\n")
		}
	}

	b.WriteString("\n[↑/↓] Select  [Enter] Run  [Tab] Insert  [Esc] Cancel")

	return m.styles.DialogBox.Render(b.String())
}

func (m Model) renderPromptDialog() string {
	var b strings.Builder

	b.WriteString(m.styles.DialogTitle.Render(" System Prompt "))
	b.WriteString("\n\n")

	b.WriteString(m.promptDialog.Editor.View())
	b.WriteString("\n\n")

	b.WriteString("[Ctrl+S] Save  [Esc] Cancel")

	return m.styles.DialogBox.Render(b.String())
}

func (m Model) renderSessionDialog() string {
	var b strings.Builder

	b.WriteString(m.styles.DialogTitle.Render(" Resume Session "))
	b.WriteString("\n\n")

	// Show sessions (limit to fit screen)
	maxItems := 10
	if len(m.sessionDialog.Sessions) < maxItems {
		maxItems = len(m.sessionDialog.Sessions)
	}

	for i := 0; i < maxItems; i++ {
		sess := m.sessionDialog.Sessions[i]

		// Format time
		timeStr := sess.StartTime.Format("Jan 02 15:04")

		// Build line
		preview := sess.Preview
		if preview == "" {
			preview = "(empty session)"
		}
		line := fmt.Sprintf("%s  %s", timeStr, preview)

		// Truncate if too long
		maxWidth := 60
		if len(line) > maxWidth {
			line = line[:maxWidth-3] + "..."
		}

		if i == m.sessionDialog.Selected {
			b.WriteString(m.styles.SelectedOpt.Render("> " + line))
		} else {
			b.WriteString("  " + line)
		}
		b.WriteString("\n")
	}

	if len(m.sessionDialog.Sessions) > maxItems {
		b.WriteString(fmt.Sprintf("\n  ... and %d more", len(m.sessionDialog.Sessions)-maxItems))
	}

	b.WriteString("\n\n[↑/↓] Select  [Enter] Resume  [Esc] Cancel")

	return m.styles.DialogBox.Render(b.String())
}

// compileIntentPatterns returns compiled regex patterns for detecting intent statements.
func compileIntentPatterns() []*regexp.Regexp {
	patterns := []string{
		// Direct intent statements - allow start of string, after period, or after newline
		`(?i)(?:^|[.\n]\s*)(?:Now I (?:need to|should|will|must|want to|'ll)|Let me|I (?:need to|should|will|must|want to|'ll)|First,? I (?:need to|should|will|must|'ll))[^.!?\n]*[.!?]`,
		// Goal statements
		`(?i)(?:^|[.\n]\s*)(?:To do this,? I (?:need to|should|will)|In order to|My goal is to|I'm going to)[^.!?\n]*[.!?]`,
		// Planning statements
		`(?i)(?:^|[.\n]\s*)(?:The next step is|I'll start by|Let's|I can|I'll need to)[^.!?\n]*[.!?]`,
	}

	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		if r, err := regexp.Compile(p); err == nil {
			compiled = append(compiled, r)
		}
	}
	return compiled
}

// detectIntent checks the buffer for intent statements and returns the detected intent.
func (m *Model) detectIntent(text string) string {
	// Add text to intent buffer
	m.intentBuffer.WriteString(text)
	content := m.intentBuffer.String()

	// Only check if we have a sentence boundary
	if !strings.ContainsAny(content, ".!?") {
		return ""
	}

	// Check each pattern
	for _, pattern := range m.intentPatterns {
		if matches := pattern.FindStringSubmatch(content); len(matches) > 0 {
			// Extract the full intent statement
			fullMatch := matches[0]

			// Skip if we already looked up this intent (or very similar)
			if m.lastIntentLookup != "" && strings.Contains(fullMatch, m.lastIntentLookup) {
				continue
			}

			// Reset buffer, keeping only content after the match
			idx := strings.Index(content, fullMatch)
			if idx >= 0 {
				remaining := content[idx+len(fullMatch):]
				m.intentBuffer.Reset()
				m.intentBuffer.WriteString(remaining)
			}

			// Clean up the intent for lookup
			intent := strings.TrimSpace(fullMatch)
			intent = strings.TrimPrefix(intent, ". ")
			intent = strings.TrimPrefix(intent, ".")

			m.lastIntentLookup = intent
			return intent
		}
	}

	// Keep buffer from growing too large
	if len(content) > 500 {
		m.intentBuffer.Reset()
		m.intentBuffer.WriteString(content[len(content)-200:])
	}

	return ""
}

// performDynamicRAGLookup performs a RAG lookup for the detected intent.
func (m *Model) performDynamicRAGLookup(intent string) tea.Cmd {
	return func() tea.Msg {
		if m.ragManager == nil {
			return DynamicRAGResultMsg{
				Intent:  intent,
				Results: fmt.Sprintf("Detected: %q\n\n(RAG not initialized)", intent),
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Query RAG with the intent
		results := m.ragManager.Search(ctx, intent, 2)
		if len(results) == 0 {
			return DynamicRAGResultMsg{
				Intent:  intent,
				Results: fmt.Sprintf("Detected: %q\n\n(No matching knowledge found)", intent),
			}
		}

		// Format results
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("Detected: %q\n\n", intent))
		for _, r := range results {
			sb.WriteString(fmt.Sprintf("• [%.2f] %s\n", r.BoostedScore, r.Section))
			// Truncate content
			content := r.Content
			if len(content) > 150 {
				content = content[:150] + "..."
			}
			sb.WriteString(fmt.Sprintf("  %s\n\n", content))
		}

		return DynamicRAGResultMsg{
			Intent:  intent,
			Results: sb.String(),
		}
	}
}

// DynamicRAGResultMsg carries the result of a dynamic RAG lookup.
type DynamicRAGResultMsg struct {
	Intent  string
	Results string
}
