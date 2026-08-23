package bridge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

// fakeCaptioner is an agent.VisionCaptioner for testing describe_image without
// a real captioning model. It records the images it was asked to describe.
type fakeCaptioner struct {
	caption string
	err     error
	calls   int
	last    []agent.ImageContent
}

func (f *fakeCaptioner) Describe(_ context.Context, images []agent.ImageContent) ([]agent.ImageDescription, error) {
	f.calls++
	f.last = images
	if f.err != nil {
		return nil, f.err
	}
	return []agent.ImageDescription{{Index: 0, Caption: f.caption}}, nil
}

// minimalPNG is an 8x8 valid PNG (magic bytes 0x89 0x50 0x4E 0x47 ...) used to
// exercise the file-loading + MIME sniff path without an image decoder.
var minimalPNG = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, // PNG signature
	0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52, // IHDR chunk header
}

// TestDescribeImageTool verifies the describe_image tool loads a file from disk,
// sniffs its MIME type, base64-encodes the bytes, and returns the captioner's
// description. It also covers the missing-captioner and missing-path error
// paths.
func TestDescribeImageTool(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{Model: "ollama:test"})
	cap := &fakeCaptioner{caption: "A small PNG."}
	b.SetVisionProxy("sess-test", &acp.SessionVisionProxyConfig{
		Enabled:      true,
		CaptionModel: "ollama:vision",
	}, true)
	// Replace the bridge's captioner with our fake so Describe is deterministic.
	b.visionCaptioners["sess-test"] = cap

	// Write a temp PNG.
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(imgPath, minimalPNG, 0o644); err != nil {
		t.Fatalf("write temp png: %v", err)
	}

	tool := b.createDescribeImageTool("sess-test", dir)
	if tool.Name != "describe_image" {
		t.Fatalf("tool name = %q, want describe_image", tool.Name)
	}
	if tool.Description == "" || len(tool.Parameters) == 0 {
		t.Fatal("tool has empty description or parameters")
	}

	ctx := context.Background()

	// Happy path: absolute path.
	out, err := tool.Handler(ctx, map[string]any{"path": imgPath})
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	if !strings.Contains(out, "A small PNG.") {
		t.Fatalf("output %q missing caption", out)
	}
	if cap.calls != 1 {
		t.Fatalf("captioner calls = %d, want 1", cap.calls)
	}
	if len(cap.last) != 1 || cap.last[0].MediaType != "image/png" {
		t.Fatalf("captioner received %+v, want one image/png", cap.last)
	}
	if cap.last[0].Data == "" {
		t.Fatal("captioner received empty base64 data")
	}

	// Relative path resolves against the session CWD.
	out, _ = tool.Handler(ctx, map[string]any{"path": "shot.png"})
	if !strings.Contains(out, "A small PNG.") {
		t.Fatalf("relative-path output %q missing caption", out)
	}

	// Optional prompt focuses the description.
	out, _ = tool.Handler(ctx, map[string]any{"path": imgPath, "prompt": "read the error"})
	if !strings.Contains(out, "read the error") {
		t.Fatalf("focused output %q missing prompt text", out)
	}

	// Missing path arg.
	out, _ = tool.Handler(ctx, map[string]any{})
	if !strings.Contains(out, "path is required") {
		t.Fatalf("missing-path output = %q, want path is required", out)
	}

	// Nonexistent file.
	out, _ = tool.Handler(ctx, map[string]any{"path": filepath.Join(dir, "nope.png")})
	if !strings.Contains(out, "Error reading image file") {
		t.Fatalf("missing-file output = %q, want Error reading image file", out)
	}

	// Unsupported format: write a text file with a .png name.
	badPath := filepath.Join(dir, "notimage.png")
	if err := os.WriteFile(badPath, []byte("hello, not an image"), 0o644); err != nil {
		t.Fatalf("write bad file: %v", err)
	}
	out, _ = tool.Handler(ctx, map[string]any{"path": badPath})
	if !strings.Contains(out, "unsupported image format") {
		t.Fatalf("bad-format output = %q, want unsupported image format", out)
	}
}

// TestDescribeImageNoCaptioner verifies the tool reports a clear error when no
// vision proxy is configured for the session (e.g. /vision off or no captionModel
// in config). The tool is only registered when a captioner exists at setup time,
// but the call-time check defends against a /vision toggle off after setup.
func TestDescribeImageNoCaptioner(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{Model: "ollama:test"})
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(imgPath, minimalPNG, 0o644); err != nil {
		t.Fatalf("write temp png: %v", err)
	}
	tool := b.createDescribeImageTool("sess-none", dir)
	out, _ := tool.Handler(context.Background(), map[string]any{"path": imgPath})
	if !strings.Contains(out, "no vision proxy configured") {
		t.Fatalf("output = %q, want no vision proxy configured", out)
	}
}