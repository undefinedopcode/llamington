package llamington

import (
	"strings"
	"testing"
	"time"
)

func TestExtractFences(t *testing.T) {
	src := "Intro text\n\n```go\nfunc main() {}\n```\n\nMiddle\n\n```\nplain\nlines\n```\n\nEnd"
	got := extractFences(src)

	want := []string{"func main() {}", "plain\nlines"}
	if len(got) != len(want) {
		t.Fatalf("extracted %d fences, want %d: %q", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("fence %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestExtractFencesNone(t *testing.T) {
	if got := extractFences("just prose, with `inline code` in it"); got != nil {
		t.Errorf("extracted %q from prose with no fences, want none", got)
	}
}

// TestExtractFencesUnterminated covers a streaming reply, which is mid-block
// as often as not.
func TestExtractFencesUnterminated(t *testing.T) {
	got := extractFences("Here you go:\n\n```go\nfunc main() {\n")
	if len(got) != 1 || got[0] != "func main() {" {
		t.Errorf("extractFences = %q, want the partial block", got)
	}
}

// TestFindCodeBlocksLocatesRange checks a fence is found in rendered output
// that carries styling and padding, which is what glamour actually emits.
func TestFindCodeBlocksLocatesRange(t *testing.T) {
	src := "Intro\n\n```go\nalpha()\nbeta()\n```\n\nOutro"
	// Rendered: prose, blank, then the styled and padded code rows.
	rendered := strings.Join([]string{
		"Intro",
		"",
		"\x1b[38;5;231m  alpha()          \x1b[0m",
		"\x1b[38;5;231m  beta()           \x1b[0m",
		"",
		"Outro",
	}, "\n")

	blocks := findCodeBlocks(src, rendered)
	if len(blocks) != 1 {
		t.Fatalf("found %d blocks, want 1", len(blocks))
	}
	if blocks[0].StartY != 2 || blocks[0].EndY != 4 {
		t.Errorf("block range [%d,%d), want [2,4)", blocks[0].StartY, blocks[0].EndY)
	}
	if blocks[0].Code != "alpha()\nbeta()" {
		t.Errorf("block code = %q, want the source lines", blocks[0].Code)
	}
}

// TestFindCodeBlocksSkipsUnlocatable is the conservatism guard: when a fence
// cannot be placed in the output, it is dropped rather than guessed at, and
// the click falls back to copying the whole message.
func TestFindCodeBlocksSkipsUnlocatable(t *testing.T) {
	src := "```\nnot in the render at all\n```"
	blocks := findCodeBlocks(src, "Intro\n\nsomething else entirely")
	if len(blocks) != 0 {
		t.Errorf("placed %d blocks that are not in the rendered output", len(blocks))
	}
}

// TestFindCodeBlocksTwoFencesInOrder checks the second fence is searched for
// after the first, so two blocks sharing a first line don't both resolve to
// the earlier one.
func TestFindCodeBlocksTwoFencesInOrder(t *testing.T) {
	src := "```\nsame()\n```\n\nand again\n\n```\nsame()\n```"
	rendered := strings.Join([]string{
		"  same()",
		"",
		"and again",
		"",
		"  same()",
	}, "\n")

	blocks := findCodeBlocks(src, rendered)
	if len(blocks) != 2 {
		t.Fatalf("found %d blocks, want 2", len(blocks))
	}
	if blocks[0].StartY != 0 {
		t.Errorf("first block starts at %d, want 0", blocks[0].StartY)
	}
	if blocks[1].StartY != 4 {
		t.Errorf("second block starts at %d, want 4 (it resolved to the first)", blocks[1].StartY)
	}
}

func TestCodeBlockAt(t *testing.T) {
	msg := &ChatMessage{codeBlocks: []codeBlock{
		{StartY: 2, EndY: 5, Code: "first"},
		{StartY: 9, EndY: 11, Code: "second"},
	}}

	cases := []struct {
		offset int
		want   string
	}{
		{0, ""}, {1, ""},
		{2, "first"}, {4, "first"},
		{5, ""}, {8, ""},
		{9, "second"}, {10, "second"},
		{11, ""},
	}
	for _, tt := range cases {
		if got := msg.codeBlockAt(tt.offset); got != tt.want {
			t.Errorf("codeBlockAt(%d) = %q, want %q", tt.offset, got, tt.want)
		}
	}
}

// TestClickInCodeBlockCopiesCode drives the whole path: render a reply with a
// fence, click a row inside it, and check the copy Cmd carries the code rather
// than the prose.
func TestClickInCodeBlockCopiesCode(t *testing.T) {
	m := newStreamingTestModel()
	m.messages = append(m.messages, ChatMessage{
		Role:      "assistant",
		Content:   "Here is the fix:\n\n```go\nfoo := 1\nbar := 2\n```\n\nThat should do it.",
		Timestamp: time.Now(),
	})
	m.viewport.SetContent(m.renderChat())

	msg := &m.messages[len(m.messages)-1]
	if len(msg.codeBlocks) != 1 {
		t.Fatalf("rendered message has %d located code blocks, want 1", len(msg.codeBlocks))
	}

	cmd := m.handleMessageClick(msg.RenderY + msg.codeBlocks[0].StartY)
	if cmd == nil {
		t.Fatal("click inside the code block produced no copy command")
	}
	flash, ok := cmd().(CopyFlashMsg)
	if !ok {
		t.Fatalf("copy command returned %T, want CopyFlashMsg", cmd())
	}
	// A headless test box may have no clipboard; the label is what identifies
	// which branch ran.
	if strings.HasPrefix(flash.Text, "Copy failed") {
		t.Skip("no clipboard available in this environment")
	}
	if !strings.Contains(flash.Text, "code") {
		t.Errorf("flash = %q, want it to report copying code", flash.Text)
	}
}

// TestClickOutsideCodeBlockCopiesMessage checks the fallback still copies the
// whole message when the click is in the prose.
func TestClickOutsideCodeBlockCopiesMessage(t *testing.T) {
	m := newStreamingTestModel()
	m.messages = append(m.messages, ChatMessage{
		Role:      "assistant",
		Content:   "Here is the fix:\n\n```go\nfoo := 1\n```\n\nThat should do it.",
		Timestamp: time.Now(),
	})
	m.viewport.SetContent(m.renderChat())
	msg := &m.messages[len(m.messages)-1]

	// The first rendered line is prose.
	cmd := m.handleMessageClick(msg.RenderY)
	if cmd == nil {
		t.Fatal("click on the prose produced no copy command")
	}
	flash := cmd().(CopyFlashMsg)
	if strings.HasPrefix(flash.Text, "Copy failed") {
		t.Skip("no clipboard available in this environment")
	}
	if !strings.Contains(flash.Text, "message") {
		t.Errorf("flash = %q, want it to report copying the message", flash.Text)
	}
}
