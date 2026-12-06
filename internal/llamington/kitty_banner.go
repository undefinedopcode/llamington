package llamington

import (
	_ "embed"
	"os"
	"sync"
)

// BannerEnv overrides the startup banner logo independently of inline image
// previews: "kitty" forces the PNG logo when a terminal writer is available,
// "ascii" forces the classic text lamington, and unset auto-detects through
// kittyImagesWanted. This is an experiment knob; the normal image override
// (LLAMINGTON_IMAGES) still applies in auto mode.
const BannerEnv = "LLAMINGTON_BANNER"

// bannerPNG is the pixel-art llamington mascot. It is embedded so the single
// binary carries the alternate banner with it.
//
//go:embed assets/mascot.png
var bannerPNG []byte

const (
	// The PNG is square; kittyCells keeps its aspect ratio within these bounds,
	// yielding a 10x5-cell logo that lines up with the 5-row text block.
	kittyBannerMaxCols = 12
	kittyBannerMaxRows = 5
)

// kittyBannerImage is the lazily rendered banner. The first render happens in
// the TUI's View, after Bubble Tea has entered the alternate screen; sending
// the image before that would attach it to the normal screen and leave the
// placeholder blank. The pointer is shared by Model's value copies, so once
// guards a single transmission for the process.
type kittyBannerImage struct {
	once     sync.Once
	rendered string
}

func (b *kittyBannerImage) render() string {
	if b == nil {
		return ""
	}
	b.once.Do(func() {
		if b.rendered == "" {
			b.rendered = makeKittyBanner()
		}
	})
	return b.rendered
}

// makeKittyBanner renders the embedded mascot as Kitty graphics placeholders.
// It is called once, lazily, on the first banner render. Returns "" when kitty
// graphics are unavailable or disabled; callers then use the classic ASCII
// lamington.
func makeKittyBanner() string {
	if !kittyBannerWanted() {
		return ""
	}
	return renderKittyPreview(bannerPNG, kittyBannerMaxCols, kittyBannerMaxRows)
}

// kittyBannerWanted reports whether the startup banner should use the PNG
// mascot. Auto mode shares the inline-image capability detection; the banner
// env var gives the experiment an independent switch.
func kittyBannerWanted() bool {
	switch os.Getenv(BannerEnv) {
	case "ascii", "blocks", "off", "0":
		return false
	case "kitty", "on", "1":
		return terminalOutput() != nil
	}
	return kittyImagesWanted()
}
