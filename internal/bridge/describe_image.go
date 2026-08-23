// Package bridge — describe_image tool builder.
//
// describe_image lets a non-vision main model "see" any image file on disk —
// for example a screenshot produced by browser_screenshot — by routing it
// through the session's configured vision-proxy captioner (the same
// agent.VisionCaptioner used to caption pasted images before they enter the
// agent loop). The tool loads the file, sniffs its MIME type, base64-encodes
// the bytes, and calls VisionCaptioner.Describe, returning the textual
// description as its tool result. It is registered only when a captioner is
// configured for the session (visionProxy.enabled + captionModel in config),
// so a session with no vision proxy never sees the tool.
package bridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

const describeImageToolName = "describe_image"

// createDescribeImageTool builds the describe_image tool for a session. The
// captioner is resolved at call time from b.VisionCaptioner(sessionID) so the
// tool tracks a /vision toggle that happens after SetupSession.
func (b *Bridge) createDescribeImageTool(sessionID, cwd string) agent.Tool {
	return agent.Tool{
		Name: describeImageToolName,
		Description: "Describe an image file in detail using the configured vision (caption) model. " +
			"Use this when the main model cannot see images — e.g. to read a screenshot produced by " +
			"browser_screenshot, a saved chart, or any PNG/JPEG/GIF/WebP on disk. Returns a thorough " +
			"textual description including any visible text (transcribed verbatim), layout, and structure. " +
			"Requires a vision proxy to be configured (visionProxy.captionModel in config).",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "Path to the image file. Relative paths resolve against the session's working directory."},
    "prompt": {"type": "string", "description": "Optional instruction guiding the description, e.g. \"read the error message\" or \"describe the layout of the form\"."}
  },
  "required": ["path"]
}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			path, _ := args["path"].(string)
			extraPrompt, _ := args["prompt"].(string)
			if strings.TrimSpace(path) == "" {
				return "Error: path is required", nil
			}
			resolved := path
			if !filepath.IsAbs(resolved) && cwd != "" {
				resolved = filepath.Join(cwd, resolved)
			}
			data, err := os.ReadFile(resolved)
			if err != nil {
				return "Error reading image file: " + err.Error(), nil
			}
			mediaType := sniffImageMIME(data)
			if mediaType == "" {
				return "Error: unsupported image format (expected PNG, JPEG, GIF, or WebP)", nil
			}
			cap := b.VisionCaptioner(sessionID)
			if cap == nil {
				return "Error: no vision proxy configured for this session (set visionProxy.captionModel in config, then /vision on)", nil
			}
			descs, err := cap.Describe(ctx, []agent.ImageContent{{
				MediaType: mediaType,
				Data:      base64.StdEncoding.EncodeToString(data),
			}})
			if err != nil {
				return "Error describing image: " + err.Error(), nil
			}
			if len(descs) == 0 {
				return "Error: vision model returned no description", nil
			}
			caption := strings.TrimSpace(descs[0].Caption)
			if caption == "" {
				return "Error: vision model returned an empty description", nil
			}
			if extraPrompt = strings.TrimSpace(extraPrompt); extraPrompt != "" {
				return fmt.Sprintf("Description of %s (focus: %s):\n\n%s", path, extraPrompt, caption), nil
			}
			return fmt.Sprintf("Description of %s:\n\n%s", path, caption), nil
		},
	}
}

// sniffImageMIME detects an image MIME type from leading magic bytes. Returns
// "" for unrecognized formats. Mirrors llamington.detectMIMEType without
// importing the TUI package.
func sniffImageMIME(data []byte) string {
	if len(data) < 12 {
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
		data[8] == 'W' && data[9] == 'E' && data[10] == 'B' && data[11] == 'P' {
		return "image/webp"
	}
	return ""
}