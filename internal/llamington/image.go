package llamington

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// PendingImage is an image queued for the next prompt.
type PendingImage struct {
	Data      string // base64-encoded image bytes
	MediaType string // e.g., "image/png"
	Filename  string // original filename or "clipboard"
	Size      int    // size in bytes (before base64)
}

// loadImageFromFile reads an image file from disk and returns a PendingImage.
func loadImageFromFile(path string) (*PendingImage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading image file: %w", err)
	}
	mediaType := detectMIMEType(data)
	if mediaType == "" {
		return nil, fmt.Errorf("unsupported image format (expected PNG, JPEG, GIF, or WebP)")
	}
	return &PendingImage{
		Data:      base64.StdEncoding.EncodeToString(data),
		MediaType: mediaType,
		Filename:  filepath.Base(path),
		Size:      len(data),
	}, nil
}

// loadImageFromClipboard attempts to read an image from the system clipboard.
// Returns nil, nil if the clipboard does not contain an image.
func loadImageFromClipboard() (*PendingImage, error) {
	data, err := readClipboardImage()
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, nil // no image on clipboard
	}
	mediaType := detectMIMEType(data)
	if mediaType == "" {
		return nil, nil // not a recognized image format
	}
	return &PendingImage{
		Data:      base64.StdEncoding.EncodeToString(data),
		MediaType: mediaType,
		Filename:  "clipboard",
		Size:      len(data),
	}, nil
}

// readClipboardImage reads raw image bytes from the system clipboard.
// Returns nil, nil if no image is available.
func readClipboardImage() ([]byte, error) {
	switch runtime.GOOS {
	case "linux":
		return readClipboardImageLinux()
	case "darwin":
		return readClipboardImageDarwin()
	default:
		return nil, nil // unsupported platform
	}
}

func readClipboardImageLinux() ([]byte, error) {
	// Try wl-paste first (Wayland), then xclip (X11).
	for _, cmd := range []string{"wl-paste", "xclip"} {
		path, err := exec.LookPath(cmd)
		if err != nil {
			continue
		}
		var c *exec.Cmd
		if cmd == "wl-paste" {
			c = exec.Command(path, "--type", "image/png")
		} else {
			c = exec.Command(path, "-selection", "clipboard", "-t", "image/png", "-o")
		}
		out, err := c.Output()
		if err != nil || len(out) == 0 {
			continue
		}
		return out, nil
	}
	return nil, nil
}

func readClipboardImageDarwin() ([]byte, error) {
	// Use pngpaste if available, otherwise try osascript.
	if path, err := exec.LookPath("pngpaste"); err == nil {
		cmd := exec.Command(path, "-")
		out, err := cmd.Output()
		if err == nil && len(out) > 0 {
			return out, nil
		}
	}
	// Fallback: osascript to get TIFF, then convert with sips.
	// This is complex; skip for now and rely on pngpaste.
	return nil, nil
}

// detectMIMEType detects the MIME type from magic bytes.
func detectMIMEType(data []byte) string {
	if len(data) < 8 {
		return ""
	}
	// PNG
	if data[0] == 0x89 && data[1] == 0x50 && data[2] == 0x4E && data[3] == 0x47 {
		return "image/png"
	}
	// JPEG
	if data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "image/jpeg"
	}
	// GIF
	if data[0] == 'G' && data[1] == 'I' && data[2] == 'F' {
		return "image/gif"
	}
	// WebP
	if data[0] == 'R' && data[1] == 'I' && data[2] == 'F' && data[3] == 'F' &&
		len(data) >= 12 &&
		data[8] == 'W' && data[9] == 'E' && data[10] == 'B' && data[11] == 'P' {
		return "image/webp"
	}
	return ""
}

// formatImageSize returns a human-readable size string.
func formatImageSize(bytes int) string {
	if bytes < 1024 {
		return fmt.Sprintf("%dB", bytes)
	}
	if bytes < 1024*1024 {
		return fmt.Sprintf("%dKB", bytes/1024)
	}
	return fmt.Sprintf("%.1fMB", float64(bytes)/(1024*1024))
}

// imageBadge returns a display string for a pending image.
func imageBadge(img PendingImage) string {
	ext := strings.TrimPrefix(img.MediaType, "image/")
	return fmt.Sprintf("[🖼 %s %s]", formatImageSize(img.Size), ext)
}

// imagePreview renders a colored inline preview for an image's raw bytes,
// respecting the terminal's color profile and the configured max row count. It
// returns the preview string and the number of terminal rows it occupies, or
// ("", 0) when previews are disabled or the image can't be decoded. maxRows
// caps the preview height; maxW is the available width (typically the chat
// wrap width).
func imagePreview(img PendingImage, maxW, maxRows int) (string, int) {
	raw, err := base64.StdEncoding.DecodeString(img.Data)
	if err != nil {
		return "", 0
	}
	// Real pixels where the terminal can show them (Rex, Ghostty, Kitty);
	// the half-block rendering otherwise, or if sending the image fails.
	preview := ""
	if kittyImagesWanted() {
		preview = renderKittyPreview(raw, maxW, maxRows)
	}
	if preview == "" {
		preview = renderImagePreview(raw, maxW, maxRows)
	}
	if preview == "" {
		return "", 0
	}
	rows := strings.Count(preview, "\n") + 1
	return preview, rows
}

// imageMessage builds a ChatMessage for a pasted/loaded image. When inline
// image previews are enabled in the config and the image decodes, it returns
// an "image"-role message whose Preview is the rendered ANSI art and whose
// Content is the badge line shown above it. Otherwise it falls back to a
// "command"-role message with just the badge, preserving the original
// behaviour. The leading comment labels the image source (clipboard vs file).
func (m *Model) imageMessage(img PendingImage, lead string) ChatMessage {
	badge := imageBadge(img)
	content := fmt.Sprintf("%s: %s (%s)", lead, badge, img.Filename)
	if m.config == nil || m.config.TUI == nil || !m.config.TUI.InlineImages {
		return ChatMessage{Role: "command", Content: content, Timestamp: time.Now()}
	}
	maxRows := m.config.TUI.MaxImageRows
	if maxRows <= 0 {
		maxRows = 18
	}
	// Width budget: the chat wrap width minus a couple of columns of margin so
	// the preview doesn't butt against the right edge.
	maxW := m.width - 4
	if maxW < 20 {
		maxW = 20
	}
	preview, _ := imagePreview(img, maxW, maxRows)
	if preview == "" {
		return ChatMessage{Role: "command", Content: content, Timestamp: time.Now()}
	}
	return ChatMessage{
		Role:      "image",
		Content:   content,
		Preview:   preview,
		Timestamp: time.Now(),
	}
}
