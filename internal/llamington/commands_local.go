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

	case "/workflows", "/wf":
		// Show the workflow instances dialog (running + recent).
		return true, *m, m.showWorkflowDialog()

	case "/permissions", "/perms":
		m.handlePermissionsCommand(parts)
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return true, *m, m.listenForMessages()

	case "/plan":
		// Toggle the right-hand plan panel between expanded and collapsed. A
		// no-op with a hint when no plan is active (the agent hasn't created
		// one yet, or it was cleared). Ctrl+P is the keyboard equivalent.
		if m.plan == nil {
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   "No active plan. The plan panel appears once the agent creates a plan.",
				Timestamp: time.Now(),
			})
		} else {
			m.planCollapsed = !m.planCollapsed
			m.applyPlanPanelResize()
			state := "expanded"
			if m.planCollapsed {
				state = "collapsed"
			}
			m.messages = append(m.messages, ChatMessage{
				Role:      "command",
				Content:   fmt.Sprintf("Plan panel %s. (Ctrl+P toggles.)", state),
				Timestamp: time.Now(),
			})
		}
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()
		return true, *m, m.listenForMessages()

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
		m.viewport.SetContent(m.renderChat())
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
			m.viewport.SetContent(m.renderChat())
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
			m.viewport.SetContent(m.renderChat())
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
			m.viewport.SetContent(m.renderChat())
			m.viewport.GotoBottom()
			return true, *m, m.listenForMessages()
		}
		m.pendingImages = append(m.pendingImages, *img)
		m.messages = append(m.messages, m.imageMessage(*img, "Image queued"))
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
				// New turn: the previous turn's cached streaming prefix is stale,
				// and any late-chunk merge target no longer applies.
				m.streamStaticValid = false
				m.streamFlushedIdx = -1
				m.stragglerWindowOpen = false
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
					stopReason, err := m.client.Prompt(context.Background(), m.sessionID, promptContent, nil)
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
