package llamington

import (
	"bytes"
	"image"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi/kitty"
)

func TestBannerPNGDecodes(t *testing.T) {
	img, format, err := image.Decode(bytes.NewReader(bannerPNG))
	if err != nil {
		t.Fatalf("embedded banner: %v", err)
	}
	if format != "png" {
		t.Errorf("format = %q, want png", format)
	}
	if img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
		t.Fatalf("empty banner bounds: %v", img.Bounds())
	}
}

func TestMakeKittyBannerTransmitsOnce(t *testing.T) {
	readOutput := withTerminalOutput(t)
	t.Setenv(BannerEnv, "kitty")

	banner := &kittyBannerImage{}
	first := banner.render()
	if first == "" {
		t.Fatal("kitty banner is empty")
	}
	if !strings.ContainsRune(first, kitty.Placeholder) {
		t.Error("banner has no kitty placeholder cells")
	}
	if rows := strings.Count(first, "\n") + 1; rows != kittyBannerMaxRows {
		t.Errorf("banner rows = %d, want %d", rows, kittyBannerMaxRows)
	}
	outOnce := readOutput()
	if !strings.Contains(outOnce, "\x1b_G") {
		t.Errorf("terminal output has no kitty graphics sequence: %q", outOnce)
	}

	// The banner is rendered through value copies of Model; the shared cache
	// must still emit the image only once.
	if second := banner.render(); second != first {
		t.Error("second render returned different placeholder text")
	}
	if outTwice := readOutput(); outTwice != outOnce {
		t.Error("second render transmitted the image again")
	}
}

func TestNewModelDefersKittyBanner(t *testing.T) {
	readOutput := withTerminalOutput(t)
	t.Setenv(BannerEnv, "kitty")

	m := NewModel(nil, nil, Stores{}, nil, &Config{}, make(chan tea.Msg, 1), t.TempDir())
	if out := readOutput(); out != "" {
		t.Fatalf("NewModel transmitted before the alt screen: %q", out)
	}
	if got := m.bannerKitty.render(); got == "" {
		t.Fatal("first banner render did not produce the kitty logo")
	}
	if out := readOutput(); !strings.Contains(out, "\x1b_G") {
		t.Errorf("first render did not transmit the image: %q", out)
	}
}

func TestMakeKittyBannerASCIIOverride(t *testing.T) {
	readOutput := withTerminalOutput(t)
	t.Setenv(BannerEnv, "ascii")
	t.Setenv(ImagesEnv, "kitty")

	if got := makeKittyBanner(); got != "" {
		t.Errorf("ascii override returned %q", got)
	}
	if out := readOutput(); out != "" {
		t.Errorf("ascii override wrote terminal graphics: %q", out)
	}
}

func TestRenderBannerUsesKittyLogo(t *testing.T) {
	m := NewModel(nil, nil, Stores{}, nil, &Config{}, make(chan tea.Msg, 1), t.TempDir())
	m.bannerKitty = &kittyBannerImage{rendered: "KITTY-ROW-1\nKITTY-ROW-2\nKITTY-ROW-3\nKITTY-ROW-4\nKITTY-ROW-5"}

	got := m.renderBanner()
	if !strings.Contains(got, "KITTY-ROW-1") {
		t.Errorf("banner does not contain kitty logo:\n%s", got)
	}
	if strings.Contains(got, "╭─────────╮") {
		t.Errorf("banner still contains the ASCII logo:\n%s", got)
	}
}

func TestRenderBannerFallsBackToASCII(t *testing.T) {
	m := NewModel(nil, nil, Stores{}, nil, &Config{}, make(chan tea.Msg, 1), t.TempDir())
	m.bannerKitty = nil

	got := m.renderBanner()
	if !strings.Contains(got, "╭─────────╮") {
		t.Errorf("banner is missing the ASCII logo:\n%s", got)
	}
}
