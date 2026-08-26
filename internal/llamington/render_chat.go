package llamington

import (
	"context"
	"fmt"
	"math/rand"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/glamour"
	gansi "github.com/charmbracelet/glamour/ansi"
	gstyles "github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/reflow/wordwrap"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// updateMarkdownRenderer creates or updates the markdown renderer for the current width.
func (m *Model) updateMarkdownRenderer() {
	// Content budget for glamour's word-wrap. Only two things actually
	// consume columns of the rendered output:
	//   - 2 columns for the "⬢ " label that prefixes the first line of
	//     every assistant message, and the matching 2-space indent that
	//     indentContinuations stamps on every continuation line.
	//   - 2 columns of right-side gutter so text never runs flush against
	//     the viewport edge.
	// The chat viewport itself applies no left/right padding, so there is
	// no additional margin to subtract. The previous "- 4" here was a
	// phantom margin that wrapped ~4 columns too narrow, causing lines to
	// break early and leaving a visible gap on the right — the spurious
	// wrapping users reported.
	//
	// The budget is based on chatWidth(), not the full terminal width: when
	// the plan panel is expanded it claims columns on the right, and markdown
	// wrapped to the full width would run under the panel (the joinSideBySide
	// rows would misalign and the text would be clipped). chatWidth() equals
	// m.width when the panel is hidden, so the panel-off behaviour is
	// unchanged. The floor matches renderChat's wrapWidth floor (20) rather
	// than 40, because with the panel visible on a narrow terminal the chat
	// column can legitimately be narrower than 44.
	width := m.chatWidth() - 2 - 2
	if width < 20 {
		width = 20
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

	// Inline code spans get a " " prefix and " " suffix from the stock style.
	// Those spaces are emitted *inside* the span's ANSI colour escapes (e.g.
	// "\x1b[..m cd \x1b[0m"), so muesli/reflow's wordwrap treats " cd " as a
	// single unbreakable word — the trapped spaces can't act as break points.
	// When several code spans sit adjacent (`a` `b` `c` ...), they merge into
	// one token whose visible width exceeds the wrap limit but can't be split,
	// so the line overflows by ~1 column per merged run. Clearing the
	// prefix/suffix keeps the code background while letting wordwrap see the
	// real word boundaries, so wrapping is width-accurate again.
	cfg.Code.Prefix = ""
	cfg.Code.Suffix = ""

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

// applyThemeToMarkdown overrides body, heading, link, blockquote and code-fence
// colors on a glamour StyleConfig from the current theme's palette. Body text
// takes the surface foreground, heading colors reuse the assistant accent,
// links the user accent, blockquotes the muted summary color, and code fences
// the theme's chroma style (THEME-2). Only non-empty overrides are applied so
// the stock config supplies the rest.
func (m *Model) applyThemeToMarkdown(cfg *gansi.StyleConfig) {
	// glamour's stock dark/light styles hardcode the document text color (252
	// on dark, 234 on light) and every paragraph, list item and table cell
	// inherits it. Left alone, assistant messages — the bulk of the chat —
	// ignore the theme entirely: on "turbo" they came out glamour's gray rather
	// than the IDE's yellow. Overriding Document is what makes body text a
	// themed color instead of a coincidence.
	body := m.styles.Surface.Fg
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

	setColor(&cfg.Document.StylePrimitive, body)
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
// from a palette hex, so this recovers the palette slot for renderers
// (glamour) that need raw hex rather than a lipgloss style.
func fgHexString(s lipgloss.Style) string {
	if c, ok := s.GetForeground().(lipgloss.Color); ok {
		return string(c)
	}
	return ""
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

// renderMarkdownCached renders an assistant message's markdown, reusing a
// cached result when none of its inputs (content, wrap width, theme) have
// changed. The streaming block calls renderMarkdown directly because its
// content mutates on every tick; committed messages go through here so a long
// transcript doesn't re-run glamour on every state change.
func (m Model) renderMarkdownCached(msg *ChatMessage) string {
	key := m.mdCacheKey(msg.Content)
	if msg.mdCacheValid && msg.mdCacheKey == key {
		return msg.mdRendered
	}
	msg.mdRendered = m.renderMarkdown(msg.Content)
	// Locate the fenced blocks in the output while it is in hand: the scan
	// needs the rendered lines, and it shares this cache's invalidation
	// exactly (content, width and theme all move the blocks).
	msg.codeBlocks = findCodeBlocks(msg.Content, msg.mdRendered)
	msg.mdCacheKey = key
	msg.mdCacheValid = true
	return msg.mdRendered
}

// mdCacheKey is the composite of inputs that affect glamour output for a
// message: the content itself, the chat column width (which sets the wrap
// width in updateMarkdownRenderer — chatWidth(), not the raw terminal width,
// so toggling the plan panel invalidates cached renders), and the active
// theme name (which sets colors).
func (m Model) mdCacheKey(content string) string {
	return fmt.Sprintf("%s|%d|%s", content, m.chatWidth(), m.themeName)
}

// View renders the UI.
func (m Model) View() string {
	if m.width == 0 {
		return "Initializing..."
	}

	var b strings.Builder

	// Main chat area. When the plan panel is expanded it is laid out side by
	// side with the chat (the chat viewport is already sized to chatWidth()),
	// so the two share the chat-area rows rather than the panel overlaying the
	// chat. The collapsed tab is still an overlay (a thin right-edge strip)
	// because it doesn't claim layout width.
	if m.planPanelVisible() {
		b.WriteString(m.joinSideBySide(m.viewport.View(), m.planViewport.View(), m.chatWidth(), m.planWidth))
	} else {
		b.WriteString(m.viewport.View())
	}
	b.WriteString("\n")

	// Status line
	status := m.renderStatus()
	b.WriteString(status)
	b.WriteString("\n")

	// Input area
	b.WriteString(m.textarea.View())

	out := b.String()

	// Overlay the toast (copy flash / error) at the bottom of the viewport
	// area. Rendered before the dialog so a centered dialog paints over it
	// where they overlap, but the toast stays visible in the margins.
	if toast := m.renderToast(); toast != "" {
		out = m.overlayToast(out, toast)
	}

	// Overlay the single active dialog, if any.
	if d := m.activeDialog(); d != nil {
		out = m.overlayDialog(out, d.Render(m), dialogAnchorOf(d))
	}

	// Overlay the collapsed plan tab (a thin right-edge strip) when a plan is
	// active but collapsed. The expanded panel is laid out side by side above
	// and does not go through the overlay path. Gated by planPanelEnabled so the
	// tab never appears while the feature is off.
	if m.planPanelEnabled && m.plan != nil && m.planCollapsed {
		if tab := m.renderPlanTab(); tab != "" {
			out = m.overlayPanelRight(out, tab)
		}
	}

	// Paint the theme background last, over the whole composed frame. Doing it
	// here — rather than per component — is what makes the surface even: every
	// row of the frame, including tool blocks, block separators, viewport
	// scroll padding, the input box and the rows below it, gets the same
	// background out to the right edge. See surface.go.
	return paintFrame(out, m.styles.Surface, m.width, m.height)
}

// joinSideBySide lays out two rendered blocks horizontally: the left block
// padded to leftWidth, a 1-column gutter, then the right block padded to
// rightWidth. The blocks are joined row-by-row; if one is shorter than the
// other its missing rows are blank-padded so every output row spans
// leftWidth+1+rightWidth columns. Used to sit the plan panel beside the chat
// viewport at the same height, instead of overlaying the panel on the chat.
func (m Model) joinSideBySide(left, right string, leftWidth, rightWidth int) string {
	leftLines := strings.Split(left, "\n")
	rightLines := strings.Split(right, "\n")
	gutter := " "
	rows := len(leftLines)
	if len(rightLines) > rows {
		rows = len(rightLines)
	}
	out := make([]string, rows)
	for i := 0; i < rows; i++ {
		var l, r string
		if i < len(leftLines) {
			l = leftLines[i]
		}
		if i < len(rightLines) {
			r = rightLines[i]
		}
		// Hard-clip each side to its allotted width (ANSI-aware) before
		// padding. Renderers are supposed to wrap chat content at chatWidth(),
		// but any line that slips through wider (a long unbreakable token, an
		// unwrapped preview, a renderer that missed the chatWidth memo) would
		// otherwise push this row's panel segment out of column and let chat
		// text run under the panel. Clipping guarantees the panel's left
		// margin is inviolable no matter what the chat emits.
		if lipgloss.Width(l) > leftWidth {
			l = ansi.Truncate(l, leftWidth, "")
		}
		if lipgloss.Width(r) > rightWidth {
			r = ansi.Truncate(r, rightWidth, "")
		}
		// Right-pad each side to its allotted width so the gutter and the
		// opposite block align even when a line is short. lipgloss.Width
		// measures visible width.
		lw := lipgloss.Width(l)
		rw := lipgloss.Width(r)
		out[i] = l + strings.Repeat(" ", max(0, leftWidth-lw)) + gutter +
			r + strings.Repeat(" ", max(0, rightWidth-rw))
	}
	return strings.Join(out, "\n")
}

// overlayDialog centers a dialog on top of the output, preserving the chat
// content on both sides of the dialog rather than blanking the full width of
// every row the dialog occupies.
//
// Each overlaid row is rebuilt as: originalLeft (startX cells) + dialogLine +
// originalRight (everything past startX+dialogWidth). The slicing is
// ANSI-aware via x/ansi so styled chat text keeps its escape codes intact.
func (m Model) overlayDialog(output, dialog string, anchor dialogAnchor) string {
	lines := strings.Split(dialog, "\n")
	// The dialog box width is the widest line — using lines[0] alone breaks
	// when the first line (e.g. a title) is narrower than the body.
	dialogWidth, _ := measureBlock(dialog)

	outputLines := strings.Split(output, "\n")

	// Center the dialog within the actual frame height (len(outputLines)),
	// not m.height. The frame View() emits is shorter than m.height: the
	// viewport takes height-6 rows and the status row + input box account
	// for a few more, so the last rows are never drawn. Centering against
	// m.height pushes a tall dialog (e.g. the system-prompt editor, which is
	// only a couple of lines shorter than the terminal) down past the last
	// drawn row, dropping its bottom border and hints off-screen.
	//
	// The centring itself lives in dialogOriginFor so the mouse hit-test can
	// resolve the same box position without a composed frame in hand.
	startX, startY := dialogOriginFor(m.width, len(outputLines), m.chatRows(), dialogWidth, len(lines), anchor)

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

	// Reserve some space for borders/padding. The chat viewport is laid out at
	// chatWidth() (which already subtracts the plan panel allocation when the
	// panel is visible), so wrapping follows the actual rendered width rather
	// than the full terminal width.
	cw := m.chatWidth()
	wrapWidth := cw - 4
	if wrapWidth < 20 {
		wrapWidth = 20
	}

	// Running count of newlines written to b so far. renderChat used to call
	// strings.Count(b.String(), "\n") for every message to find each block's
	// line offset — that rescan re-copies and re-scans the whole transcript
	// once per message, making the whole render O(n²) (and with the render
	// re-run at 4 fps during tool activity, a long session ground to a crawl).
	// Keeping a counter in step with every write (msgStr, tool blocks, the
	// "\n\n" separators) gives the same offsets in O(total output).
	lineCount := 0
	for i := range m.messages {
		msg := &m.messages[i]
		// True line offset of this block's line within the rendered chat
		// string. Used for click-to-copy hit-testing; stays in lock-step with
		// the actual newlines emitted, so it can never drift from the layout.
		startY := lineCount

		// Non-tool messages are assembled into msgStr and written below; tool
		// blocks write themselves so they can record their own hit-box. Neither
		// paints a background here — View() paints the whole composed frame in
		// one pass (see surface.go), which is what keeps tool blocks, message
		// separators and the right-hand margin on the same surface.
		var msgStr string
		switch msg.Role {
		case "banner":
			msgStr = m.renderBanner()
		case "user":
			// The solid left border and indent consume columns, so wrap the
			// content tighter. The block is stretched to the full chat width
			// (cw) so the border and tint run edge to edge even for short
			// messages, and it sits flush against the left edge (no label).
			msgStr = m.styles.UserMessage.Width(cw).Render(wordwrap.String(msg.Content, cw-2))
		case "assistant":
			msgStr = m.styles.AssistantLabel.UnsetBold().Render("⬢") + " " + indentContinuations(m.renderMarkdownCached(msg), 2)
		case "system":
			msgStr = m.styles.SystemMessage.Render(wordwrap.String(msg.Content, wrapWidth))
		case "command":
			msgStr = m.styles.CommandOutput.Render(wordwrap.String(msg.Content, wrapWidth-3)) + "\n" // Account for border
		case "error":
			msgStr = m.styles.ErrorBox.Render(wordwrap.String(msg.Content, wrapWidth-3)) + "\n" // Account for border
		case "reasoning":
			// Dynamic reasoning RAG context (blue border)
			header := m.styles.ReasoningLabel.Render("RAG Context")
			content := m.styles.ReasoningText.Render(wordwrap.String(msg.Content, wrapWidth-3)) // Account for border
			msgStr = m.styles.ReasoningBorder.Render(header+"\n"+content) + "\n"
		case "image":
			// Pasted/loaded image preview. The badge line labels the image
			// (size + format); the Preview block is rendered verbatim because
			// it carries its own per-cell ANSI colors (half-block image). The
			// surface painter recognizes image-role messages and leaves their
			// preview rows un-repainted so the image colors survive.
			msgStr = m.styles.CommandOutput.Render(msg.Content) + "\n"
			if msg.Preview != "" {
				msgStr += msg.Preview + "\n"
			}
		case "tool":
			if msg.ToolCall != nil {
				// The tool block's own line-height (click to expand/collapse),
				// measured from the running newline count so it can never drift
				// from the real layout.
				msg.ToolCall.RenderY = lineCount
				rendered := m.renderToolCall(msg.ToolCall)
				b.WriteString(rendered)
				msg.ToolCall.RenderHeight = strings.Count(rendered, "\n") + 1
				lineCount += strings.Count(rendered, "\n")
			}
		}

		if msg.Role != "tool" {
			b.WriteString(msgStr)
			lineCount += strings.Count(msgStr, "\n")
		}

		// Record the message-level hit-box for click-to-copy. It spans from
		// startY through (but not including) the trailing "\n\n" separator we
		// add below — i.e. just the message content, so a click on blank space
		// between messages doesn't count as hitting the prior message. Tool
		// blocks own their own hit-box (handled in handleToolClick), so we
		// exclude them here to avoid a single click both toggling a tool and
		// copying its parent message.
		endY := lineCount
		if msg.Role != "tool" && msg.Role != "banner" {
			msg.RenderY = startY
			// A block of N lines contains N-1 newlines, so the raw difference
			// is one short — which left a one-line message with height 0 and
			// therefore no hit-box at all, and clipped the last line off every
			// other message. Roles that append their own trailing newline
			// (command, error, reasoning, image) already count correctly;
			// adding one for them would claim the blank separator row below.
			msg.RenderHeight = endY - startY
			if !strings.HasSuffix(msgStr, "\n") {
				msg.RenderHeight++
			}
		}
		b.WriteString("\n\n")
		lineCount += 2
	}

	return b.String()
}

// renderStreamingBlock renders the in-progress assistant text held in
// streamBuffer using the same label and markdown rendering as a committed
// assistant message. It is composed onto the cached transcript prefix during
// throttled live streaming.
func (m Model) renderStreamingBlock() string {
	label := m.styles.AssistantLabel.UnsetBold().Render("⬢") + " "
	return label + indentContinuations(m.renderMarkdown(m.streamBuffer.String()), 2)
}

// indentContinuations prefixes every line of s except the first with n spaces,
// so an assistant message's first line stays flush with the "⬢ " label while
// wrapped/continuation lines line up beneath it. Blank lines are left bare to
// avoid trailing whitespace. The indent is width-neutral with respect to the
// markdown word-wrap: updateMarkdownRenderer already reserves 2 columns for
// the label indent on every line, so shifting continuation lines right by 2
// lands them exactly under the first line's text without changing the wrap
// column.
func indentContinuations(s string, n int) string {
	if n <= 0 || s == "" {
		return s
	}
	pad := strings.Repeat(" ", n)
	lines := strings.Split(s, "\n")
	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			lines[i] = pad + lines[i]
		}
	}
	return strings.Join(lines, "\n")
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

	// Uniform coconut texture (no random spots).
	sprinkleRow := func() string {
		return "│░░░░░░░░░│"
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

	activeModel := m.displayModelName()
	model := m.styles.BannerModel.Render(activeModel)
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

	// Calculate box width from the chat column so the banner doesn't run under
	// the plan panel if a re-render happens while the panel is expanded.
	boxWidth := m.chatWidth() - 4
	if boxWidth < 40 {
		boxWidth = 40
	}

	boxStyle := m.styles.BannerBox.Width(boxWidth).Height(6)

	return boxStyle.Render(content.String())
}

// statusAction is what clicking a status-row chip does. The row already
// carries the model name, a task count and a running-workflow count — each of
// which is the label of a thing you would then want to open — but they read as
// decoration because nothing happened when you pointed at them.
type statusAction int

const (
	statusActionNone statusAction = iota
	statusActionModel
	statusActionTasks
	statusActionWorkflows
	statusActionScrollBottom
)

// statusPart is one chip on the right-hand side of the status row.
type statusPart struct {
	Text   string // already styled
	Width  int    // visible width
	Action statusAction
}

// statusSep is what separates the right-hand chips.
const statusSep = " | "

// statusLayout is the fully resolved status row: what goes where, and how wide
// each piece is. Rendering and click hit-testing both work from one of these,
// so the chip a click lands on is by construction the chip that was drawn
// under the pointer.
type statusLayout struct {
	Left      string
	LeftWidth int
	Parts     []statusPart
	FillCount int
	Gradient  string
	Accent    lipgloss.Style
	AccentHex string
}

// PartsStart is the column the first right-hand chip begins at.
func (l statusLayout) PartsStart() int {
	return l.LeftWidth + 1 + l.FillCount + 1
}

// ActionAt resolves the chip covering column x, or statusActionNone.
func (l statusLayout) ActionAt(x int) statusAction {
	col := l.PartsStart()
	for _, p := range l.Parts {
		if x >= col && x < col+p.Width {
			return p.Action
		}
		col += p.Width + len(statusSep)
	}
	return statusActionNone
}

// statusLayoutOf resolves the status row's contents and widths.
func (m Model) statusLayoutOf() statusLayout {
	// Choose accent: blue when connected, red when disconnected. The raw hex
	// is tracked alongside the style for the gradient rule, which interpolates
	// a color per cell rather than wrapping a string in a style.
	l := statusLayout{
		Accent:    m.styles.StatusAccent,
		AccentHex: m.styles.Palette.Accent,
		Gradient:  "░▒▓█",
	}
	if !m.connected {
		l.Accent = m.styles.ErrorStyle
		l.AccentHex = m.styles.Palette.Red
	}

	// Left side: ⬢ Connected/Disconnected or spinner + thinking
	if m.pendingPrompt {
		l.Left = m.spinner.View() + m.styles.StatusLabel.Render(m.thinkingLabel())
		if p := m.turnProgress(); p != "" {
			l.Left += m.styles.StatusInfo.Render(" " + p)
		}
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
		l.Left = l.Accent.Render("⬢") + " " + m.styles.StatusLabel.Render(stateText)
	}
	l.LeftWidth = lipgloss.Width(l.Left)

	add := func(text string, action statusAction) {
		l.Parts = append(l.Parts, statusPart{
			Text:   m.styles.StatusInfo.Render(text),
			Width:  lipgloss.Width(text),
			Action: action,
		})
	}

	// Scroll position indicator: only when the viewport is scrolled away
	// from the bottom (the resting position), so it doesn't add noise while
	// following the live transcript. Shows the scrolled percentage so you can
	// tell how far back you are. Clicking it returns to the bottom.
	if m.viewport.TotalLineCount() > m.viewport.VisibleLineCount() && !m.viewport.AtBottom() {
		pct := int(m.viewport.ScrollPercent() * 100)
		add(fmt.Sprintf("↑ %d%%", pct), statusActionScrollBottom)
	}
	if m.connected {
		if activeModel := m.displayModelName(); activeModel != "" {
			add(activeModel, statusActionModel)
		}
		if m.gitBranch != "" {
			add(m.gitBranch, statusActionNone)
		}
		if m.contextMaxTokens > 0 && m.contextTokens > 0 {
			// Already styled by renderContextBar, which color-bands the meter.
			bar := m.renderContextBar()
			l.Parts = append(l.Parts, statusPart{
				Text:   bar,
				Width:  lipgloss.Width(bar),
				Action: statusActionNone,
			})
		}
		if m.turnCount > 0 {
			add(fmt.Sprintf("~%d turns", m.turnCount), statusActionNone)
		}
		if taskCount := m.handlers.TaskCount(); taskCount > 0 {
			add(fmt.Sprintf("%d tasks", taskCount), statusActionTasks)
		}
		// Running workflow instances — same ambient-background signal as the
		// task count. List() is an in-memory map read under a mutex (Phase 1),
		// cheap enough for the render path. nil wfStore = disabled (external
		// mode); the chip is omitted.
		if m.wfStore != nil {
			if summaries, err := m.wfStore.List(context.Background()); err == nil {
				wfRunning := 0
				for _, s := range summaries {
					if s.Status == "running" {
						wfRunning++
					}
				}
				if wfRunning > 0 {
					add(fmt.Sprintf("⚙ %d wf", wfRunning), statusActionWorkflows)
				}
			}
		}
	}

	// Width budget for the row. The segments actually emitted below are
	//   left [+ " " + fill] [+ " " + info] [+ " " + gradient]
	// so the fill's own leading space has to be reserved alongside the segments
	// themselves — leaving it out made the row render one column wider than the
	// terminal, which the surface paint then padded and wrapped.
	const gradientWidth = 4 // "░▒▓█"
	partsWidth := func() int {
		if len(l.Parts) == 0 {
			return 0
		}
		w := len(statusSep) * (len(l.Parts) - 1)
		for _, p := range l.Parts {
			w += p.Width
		}
		return w
	}
	fillFor := func(infoWidth, gradWidth int) int {
		used := l.LeftWidth + 1 // the space that precedes the fill
		if infoWidth > 0 {
			used += 1 + infoWidth
		}
		if gradWidth > 0 {
			used += 1 + gradWidth
		}
		return m.width - used
	}

	l.FillCount = fillFor(partsWidth(), gradientWidth)
	// Narrow terminal: drop right info if fill < 3
	if l.FillCount < 3 && len(l.Parts) > 0 {
		l.Parts = nil
		l.FillCount = fillFor(0, gradientWidth)
	}
	// Still too narrow: drop gradient
	if l.FillCount < 3 {
		l.Gradient = ""
		l.FillCount = fillFor(partsWidth(), 0)
	}
	if l.FillCount < 0 {
		l.FillCount = 0
	}
	return l
}

func (m Model) renderStatus() string {
	l := m.statusLayoutOf()

	var b strings.Builder
	b.WriteString(l.Left)
	if l.FillCount > 0 {
		b.WriteString(" ")
		b.WriteString(m.styles.fillRun(l.FillCount, l.AccentHex))
	}
	for i, p := range l.Parts {
		if i == 0 {
			b.WriteString(" ")
		} else {
			b.WriteString(m.styles.StatusInfo.Render(statusSep))
		}
		b.WriteString(p.Text)
	}
	if l.Gradient != "" {
		b.WriteString(" ")
		b.WriteString(l.Accent.Render(l.Gradient))
	}

	return b.String()
}

// renderToast builds the transient-notice overlay: the copy confirmation and
// the last error, stacked. Both can show at once (the old status-line slot was
// mutually exclusive). Returns "" when neither is active, so View() skips the
// overlay pass entirely.
func (m Model) renderToast() string {
	var lines []string
	if m.copyFlash != "" {
		lines = append(lines, m.styles.StatusInfo.Render(" "+m.copyFlash+" "))
	}
	if m.lastError != "" {
		lines = append(lines, m.styles.ErrorStyle.Render(" ⚠ "+m.lastError+" "))
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n")
}

// overlayPanelRight splices a panel string onto the right edge of the output,
// occupying the panel's width across the full frame height. It is the
// right-edge counterpart of overlayDialog: each row is rebuilt as
// originalLeft (everything up to the panel's left edge) + panelLine + (if the
// panel is narrower than the terminal) whatever original content sat beyond
// the panel's right edge. The slicing is ANSI-aware via x/ansi so styled chat
// text keeps its escape codes.
//
// The panel is bottom-aligned when shorter than the frame (the tab and the
// plan body both sit toward the lower portion of the screen, like the webui's
// bottom-anchored drawer), and each panel line is right-padded to the panel
// width so the left portion always aligns even when a line is narrow.
func (m Model) overlayPanelRight(output, panel string) string {
	panelLines := strings.Split(panel, "\n")
	panelWidth := 0
	for _, l := range panelLines {
		if w := lipgloss.Width(l); w > panelWidth {
			panelWidth = w
		}
	}
	if panelWidth <= 0 || panelWidth >= m.width {
		// Panel wider than the terminal: nothing useful to overlay.
		return output
	}

	outputLines := strings.Split(output, "\n")
	n := len(outputLines)
	pn := len(panelLines)

	// Bottom-align the panel within the CHAT AREA, not the whole frame: the
	// frame's last rows are the status line and the input box, and a
	// frame-bottom anchor would paint the tab over the input area. The chat
	// viewport occupies the first (height - chatViewportHeightOff) rows, so
	// the tab's last line sits on the chat area's last row instead.
	// Centering would push a short tab to the middle of the screen, which
	// reads as a stray glyph rather than a drawer.
	chatRows := m.height - chatViewportHeightOff
	if chatRows > n {
		chatRows = n
	}
	startY := chatRows - pn
	if startY < 0 {
		startY = 0
	}
	// The panel's left edge, measured from the left of the frame.
	startX := m.width - panelWidth
	if startX < 0 {
		startX = 0
	}

	for i, line := range panelLines {
		y := startY + i
		if y < 0 || y >= n {
			continue
		}
		orig := outputLines[y]
		lineWidth := lipgloss.Width(line)

		// Left portion: original row up to the panel's left edge.
		leftPart := ansi.Truncate(orig, startX, "")

		// Right portion: original content past the panel's right edge, if any.
		// Pad the panel line to panelWidth so the right portion aligns.
		paddedLine := line + strings.Repeat(" ", max(0, panelWidth-lineWidth))
		rightPart := ansi.TruncateLeft(orig, startX+panelWidth, "")

		outputLines[y] = leftPart + paddedLine + rightPart
	}
	return strings.Join(outputLines, "\n")
}

// overlayToast places a toast string at the bottom-left of the chat viewport
// area, preserving the original content on the right of each toast line (the
// same ANSI-aware slicing technique as overlayDialog). The toast sits just
// above the status line, so it never pushes the textarea down — the viewport
// keeps its fixed height-6 budget regardless of whether a notice is showing.
func (m Model) overlayToast(output, toast string) string {
	toastLines := strings.Split(toast, "\n")
	n := len(toastLines)
	parts := strings.Split(output, "\n")
	// View() layout: [viewport lines...] + status + input, joined by "\n".
	// So parts[last] is the input area and parts[last-1] is the status line.
	if len(parts) < n+2 {
		return output
	}
	// Splice the toast into the n viewport rows immediately above the status.
	statusIdx := len(parts) - 2
	startIdx := statusIdx - n
	if startIdx < 0 {
		startIdx = 0
	}
	for i, line := range toastLines {
		row := startIdx + i
		if row < 0 || row >= statusIdx {
			continue
		}
		w := lipgloss.Width(line)
		rightPart := ansi.TruncateLeft(parts[row], w, "")
		parts[row] = line + rightPart
	}
	return strings.Join(parts, "\n")
}

// thinkingLabel builds the status-line label while a turn is in flight. When
// one or more tools are pending or in_progress, it names them (e.g.
// "running Bash, Read…") so you can see what the agent is doing instead of a
// generic "thinking…". Tool names reuse the same shortenToolName mapping the
// tool blocks use, so the status line and the transcript agree. The list is
// sorted for a stable display (m.toolCalls is an unordered map).
func (m Model) thinkingLabel() string {
	var running []string
	for _, tc := range m.toolCalls {
		if tc.Status == "pending" || tc.Status == "in_progress" {
			running = append(running, shortenToolName(tc.Title))
		}
	}
	sort.Strings(running)
	switch len(running) {
	case 0:
		return "thinking..."
	case 1:
		return "running " + running[0] + "…"
	default:
		return "running " + strings.Join(running, ", ") + "…"
	}
}

// turnProgress reports how long the in-flight turn has been running, and how
// fast text is arriving, as a dim suffix to the status label. Without it a
// slow local model is indistinguishable from a wedged one: the spinner turns
// either way, and "is it stuck?" was a question the UI did not answer.
//
// The rate is an estimate and says so. It divides the characters streamed so
// far by four, the usual rough characters-per-token ratio for English — the
// same order of approximation as the "~N turns" and estimated context figures
// already on this row. It only appears once a couple of seconds have passed,
// because a rate computed over a fraction of a second is noise.
func (m Model) turnProgress() string {
	if m.turnStart.IsZero() {
		return ""
	}
	elapsed := time.Since(m.turnStart)
	if elapsed < 0 {
		return ""
	}

	out := formatElapsed(elapsed)
	if secs := elapsed.Seconds(); secs >= 2 && m.streamBuffer != nil {
		if chars := m.streamBuffer.Len(); chars > 0 {
			out += fmt.Sprintf(" · ~%.0f tok/s", float64(chars)/4/secs)
		}
	}
	return out
}

// formatElapsed renders a turn duration compactly: whole seconds under a
// minute, then minutes and seconds. Sub-second precision would just flicker.
func formatElapsed(d time.Duration) string {
	total := int(d.Seconds())
	if total < 60 {
		return fmt.Sprintf("%ds", total)
	}
	return fmt.Sprintf("%dm%02ds", total/60, total%60)
}

// renderContextBar draws a compact 8-cell usage bar for the context window,
// color-shifting from the theme's cool accent (low) through warm (mid) to red
// (near-full). It replaces the old "ctx NN%" text with a glanceable meter that
// fits the status line's one-line budget.
//
// The fill is drawn to eighth-of-a-cell precision using the partial block
// glyphs. At whole-cell granularity eight cells means 12.5% steps, so the
// meter sat motionless through most of a turn and then jumped — which reads
// as a broken widget rather than a slow one. Eighths give it 64 positions in
// the same eight columns, so it visibly creeps.
func (m Model) renderContextBar() string {
	const cells = 8
	pct := float64(m.contextTokens) / float64(m.contextMaxTokens)
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}

	// Color band: accent < 60%, warm < 85%, red at/above 85%.
	t := m.styles.Palette
	var color string
	switch {
	case pct >= 0.85:
		color = t.Red
	case pct >= 0.60:
		color = t.Warm
	default:
		color = t.Accent
	}
	barStyle := m.styles.StatusInfo.Foreground(lipgloss.Color(color))

	return barStyle.Render("ctx " + meterBar(pct, cells))
}

// eighthBlocks are the left-aligned partial block glyphs, indexed by eighths
// of a cell. Index 0 is unused (a zero-width fill draws nothing).
var eighthBlocks = []string{"", "▏", "▎", "▍", "▌", "▋", "▊", "▉"}

// meterBar renders a proportional fill across n cells, to eighth-of-a-cell
// precision. The result is always exactly n cells wide: callers budget row
// width against that, so a bar that came out short or long would push the
// status row off its column.
func meterBar(pct float64, n int) string {
	if n <= 0 {
		return ""
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}

	eighths := int(pct * float64(n) * 8)
	full := eighths / 8
	rem := eighths % 8
	if full > n {
		full, rem = n, 0
	}

	var b strings.Builder
	b.WriteString(strings.Repeat("█", full))
	if full < n {
		// The partial cell, then the unfilled remainder. A zero remainder has
		// no glyph, so that cell falls through to the empty shade.
		if rem > 0 {
			b.WriteString(eighthBlocks[rem])
			b.WriteString(strings.Repeat("░", n-full-1))
		} else {
			b.WriteString(strings.Repeat("░", n-full))
		}
	}
	return b.String()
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
