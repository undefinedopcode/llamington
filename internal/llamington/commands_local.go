package llamington

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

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
		// Open the cheatsheet rather than printing a command list into the
		// transcript: the slash commands were only ever part of what there is
		// to know, and a scrollback dump is not somewhere you can look
		// something up mid-turn.
		m.showHelpDialog()
		return true, *m, m.listenForMessages()

	case "/remote":
		// Pair a phone, or see what is paired: the hub status and QR code.
		m.showRemoteDialog()
		return true, *m, m.listenForMessages()

	case "/mouse":
		// Mouse reporting powers click-to-copy, tool toggling and hover, but
		// while it is on the terminal routes drags to us rather than making a
		// native selection — so copying text out to another program means
		// holding Shift, which not every terminal supports. Toggling it off
		// hands selection back.
		m.mouseEnabled = !m.mouseEnabled
		toggle := tea.Cmd(tea.DisableMouse)
		note := "Mouse reporting off. Drag to select text natively; /mouse again to re-enable."
		if m.mouseEnabled {
			toggle = tea.EnableMouseCellMotion
			note = "Mouse reporting on. Click to copy, click tool headers to expand."
		}
		m.messages = append(m.messages, ChatMessage{
			Role:      "command",
			Content:   note,
			Timestamp: time.Now(),
		})
		m.setChatContent(m.renderChat())
		m.viewport.GotoBottom()
		return true, *m, tea.Batch(toggle, m.listenForMessages())

	case "/theme":
		if len(parts) < 2 {
			// Show available themes
			themeList := "Available themes: " + strings.Join(ThemeNames, ", ") + "\nCurrent: " + m.themeName
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   themeList,
				Timestamp: time.Now(),
			})
			m.setChatContent(m.renderChat())
			m.viewport.GotoBottom()
			return true, *m, m.listenForMessages()
		}

		themeName := parts[1]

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
			m.setChatContent(m.renderChat())
			m.viewport.GotoBottom()
			return true, *m, m.listenForMessages()
		}

		// Rebuild every theme-dependent piece of state through the single
		// applyTheme entry point (styles, spinner, textarea, markdown renderer,
		// and cache invalidation) so no consumer is missed. Re-styling the
		// textarea interrupts cursor blinking, so batch the Cmd that restarts
		// it with the usual message listener.
		blink := m.applyTheme(themeName)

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
		m.setChatContent(m.renderChat())
		m.viewport.GotoBottom()
		return true, *m, tea.Batch(m.listenForMessages(), blink)

	case "/image":
		if len(parts) < 2 {
			// Show current pending images
			if len(m.pendingImages) == 0 {
				m.messages = append(m.messages, ChatMessage{
					Role:      "command",
					Content:   "No images queued. Use /image <path> to add an image, or paste an image from clipboard with Ctrl+V.",
					Timestamp: time.Now(),
				})
			} else {
				var b strings.Builder
				b.WriteString("Queued images:\n")
				for i, img := range m.pendingImages {
					b.WriteString(fmt.Sprintf("  %d. %s %s\n", i+1, imageBadge(img), img.Filename))
				}
				b.WriteString("\nUse /image clear to remove all images.")
				m.messages = append(m.messages, ChatMessage{
					Role:      "command",
					Content:   b.String(),
					Timestamp: time.Now(),
				})
			}
			m.setChatContent(m.renderChat())
			m.viewport.GotoBottom()
			return true, *m, m.listenForMessages()
		}

		arg := parts[1]
		if arg == "clear" {
			m.pendingImages = nil
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   "Cleared all queued images.",
				Timestamp: time.Now(),
			})
			m.setChatContent(m.renderChat())
			m.viewport.GotoBottom()
			return true, *m, m.listenForMessages()
		}

		// Load image from file
		img, err := loadImageFromFile(arg)
		if err != nil {
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   fmt.Sprintf("Failed to load image: %v", err),
				Timestamp: time.Now(),
			})
			m.setChatContent(m.renderChat())
			m.viewport.GotoBottom()
			return true, *m, m.listenForMessages()
		}
		m.pendingImages = append(m.pendingImages, *img)
		m.messages = append(m.messages, m.imageMessage(*img, "Image queued"))
		m.setChatContent(m.renderChat())
		m.viewport.GotoBottom()
		return true, *m, m.listenForMessages()

	default:
		// Everything below this point is command dispatch, so none of it may
		// run for ordinary chat text. handleClientCommand is called on every
		// submitted line (see sendPrompt), not only on slash-prefixed ones —
		// without this guard, typing "Hi" reached the unknown-command
		// rejection below and was swallowed instead of being sent to the
		// model. That regression is what forced the revert of 8c8432b.
		//
		// The guard also fixes an older, quieter version of the same bug: the
		// custom-command loop matched on strings.TrimPrefix(cmd, "/"), which
		// is a no-op on unprefixed text, so a message whose first word
		// happened to equal a custom command's name ("research …") was
		// silently replaced by that command's markdown body.
		if !strings.HasPrefix(cmd, "/") {
			return false, *m, nil
		}

		// Client-side commands that don't map to the /exit /help /mouse /theme
		// /image cases above. These are advertised in the command picker and
		// the help dialog, so they must dispatch here rather than falling
		// through to the server, which has no case for them and would answer
		// "Unknown command". Each helper handles its own empty/unavailable
		// state, so this only has to route.
		switch cmd {
		case "/tasks":
			return true, *m, m.showTaskDialog()
		case "/workflows":
			return true, *m, m.showWorkflowDialog()
		case "/artifacts":
			return true, *m, m.showArtifactDialog()
		case "/settings", "/config":
			m.showSettingsDialog()
			return true, *m, m.listenForMessages()
		case "/resume", "/sessions":
			return true, *m, m.showSessionDialog()
		case "/permissions":
			m.handlePermissionsCommand(parts)
			m.setChatContent(m.renderChat())
			m.viewport.GotoBottom()
			return true, *m, m.listenForMessages()
		case "/prompt":
			return true, *m, m.showPromptEditor()
		case "/plan":
			// Same toggle as Ctrl+P and the status-row plan chip: summon the
			// plan dialog, or dismiss it if it is already up. A no-op when no
			// plan is active.
			if m.plan != nil {
				if m.planDialog == nil {
					m.planDialog = &PlanDialog{ScrollOffset: 0}
				} else {
					m.planDialog = nil
				}
			}
			return true, *m, m.listenForMessages()
		}

		// Check if it matches a custom command
		cmdName := strings.TrimPrefix(cmd, "/")
		for _, cc := range m.customCommands {
			if cc.Name == cmdName {
				// Extract user-provided arguments after the command name
				userArgs := strings.TrimSpace(text[len("/"+cc.Name):])
				// Send the command's markdown content as a normal user prompt
				m.pendingPrompt = true
				// New turn: the previous turn's cached streaming prefix is stale,
				// and any late-chunk merge target no longer applies.
				m.streamStaticValid = false
				m.streamFlushedIdx = -1
				m.stragglerWindowOpen = false
				m.turnFinalized = false
				m.messages = append(m.messages, ChatMessage{
					Role:      "user",
					Content:   "/" + cc.Name,
					Timestamp: time.Now(),
				})
				m.setChatContent(m.renderChat())
				m.viewport.GotoBottom()
				// Substitute {{args}} placeholders with user-provided arguments
				promptContent := strings.ReplaceAll(cc.Content, "{{args}}", userArgs)
				return true, *m, func() tea.Msg {
					stopReason, err := m.client.Prompt(context.Background(), m.sessionID, promptContent, nil)
					if err != nil {
						return ErrorMsg{Err: err}
					}
					return PromptDoneMsg{StopReason: stopReason}
				}
			}
		}

		// A "/" prefix means the user meant a command, but nothing here or on
		// the server claims it. Reject it locally with the same hint the help
		// dialog gives, rather than sending the raw "/name" to the server for
		// an "Unknown command" round-trip.
		//
		// Only when the command list is actually populated: m.commands is
		// filled from the server's initialize response (ConnectedMsg), so
		// before the connection lands every server-side command would look
		// unknown. An empty list means "we don't know yet", not "nothing is
		// valid" — fall through and let the server answer.
		if len(m.commands) > 0 && !m.knownCommand(cmdName) {
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   fmt.Sprintf("Unknown command: %s\nType /help for available commands.", cmd),
				Timestamp: time.Now(),
			})
			m.setChatContent(m.renderChat())
			m.viewport.GotoBottom()
			return true, *m, m.listenForMessages()
		}
		return false, *m, nil
	}
}

// offlineClientCommands are the client-side commands that work before (and
// without) a connection to the agent: they only touch TUI state. They are
// advertised as soon as the banner is drawn.
//
// This and connectedClientCommands exist so the picker's client-side list has
// one definition. It used to be spelled out at each of the three sites that
// build m.commands, and a command added to two of them silently vanished from
// the picker at the third — /settings never appeared at all, and /plan
// disappeared after a model switch.
func offlineClientCommands() []acp.SlashCommand {
	return []acp.SlashCommand{
		{Name: "theme", Description: "Change UI theme", Args: "<name>"},
		{Name: "exit", Description: "Quit llamington"},
		{Name: "plan", Description: "Open the plan dialog"},
		{Name: "help", Description: "Show keys, gestures and commands"},
		{Name: "remote", Description: "Pair a phone to watch and steer this session"},
		{Name: "mouse", Description: "Toggle mouse reporting (off restores native text selection)"},
		{Name: "settings", Description: "Browse and edit llamington settings"},
	}
}

// connectedClientCommands are the client-side commands that need a live
// session — they query the server or act on it — and so are only advertised
// once the connection lands.
func connectedClientCommands() []acp.SlashCommand {
	return []acp.SlashCommand{
		{Name: "prompt", Description: "Edit system prompt"},
		{Name: "resume", Description: "Resume a previous session"},
		{Name: "tasks", Description: "Show background tasks"},
		{Name: "workflows", Description: "Show workflow instances"},
		{Name: "artifacts", Description: "Browse artifacts created by the agent"},
		{Name: "permissions", Description: "List or clear saved permission rules", Args: "[clear]"},
	}
}

// knownCommand reports whether a command name (without the leading "/") is one
// the picker advertises — either a client-side command handled in
// handleClientCommand, a server-side one from the initialize response, or a
// custom .md command. Anything else is rejected locally as unknown.
//
// The client-side list must stay in sync with the cases in
// handleClientCommand; a command dispatched there but missing here is still
// dispatched (the switch runs first), so the cost of drift is only that the
// name stops being recognised by anything else that consults this.
func (m *Model) knownCommand(name string) bool {
	switch name {
	case "exit", "quit", "help", "mouse", "theme", "image", "tasks", "workflows",
		"artifacts", "settings", "config", "resume", "sessions", "permissions", "prompt", "plan":
		return true
	}
	for _, c := range m.commands {
		if c.Name == name {
			return true
		}
	}
	for _, cc := range m.customCommands {
		if cc.Name == name {
			return true
		}
	}
	return false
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
