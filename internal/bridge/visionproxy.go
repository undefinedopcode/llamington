package bridge

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

// defaultVisionCaptionPrompt is the instruction sent to the captioning model
// when VisionProxyConfig.Prompt is empty. It asks for a thorough description
// including any visible text, and — when multiple images are captioned in one
// call — instructs the model to separate them with "=== image N ===" headers so
// the bridge can split the response back into per-image descriptions.
const defaultVisionCaptionPrompt = `You are an image description assistant. Describe the following image(s) in detail for a text-only model that cannot see them. For each image: describe the scene, objects, layout, and any visible text (transcribe it verbatim). Be precise and concise. If the image is a screenshot, diagram, or document, prioritize structure and text content.

If multiple images are provided, begin each image's description with a header line of the form "=== image N ===" (where N is the 1-based image number) on its own line, and separate images with a blank line.`

// llmCaptioner is a VisionCaptioner backed by a second agent.Provider. It sends
// all images in a single chat call with a captioning instruction and returns the
// model's textual response as the description of each image. Constructed by the
// bridge from SessionVisionProxyConfig, mirroring newAssessorProvider/storeAssessor.
type llmCaptioner struct {
	provider  agent.Provider
	model     string
	prompt    string
	maxImages int
}

// Describe implements agent.VisionCaptioner. It batches all images into one
// non-streaming chat call. For a single image the whole response is that
// image's description; for multiple images the response is split on
// "=== image N ===" headers (which the default prompt asks for). If the model
// ignores the format and produces no headers, the entire text is assigned to
// image 1 and the rest get empty captions so the main model still sees something.
func (c *llmCaptioner) Describe(ctx context.Context, images []agent.ImageContent) ([]agent.ImageDescription, error) {
	if len(images) == 0 {
		return nil, nil
	}
	if c.maxImages > 0 && len(images) > c.maxImages {
		images = images[:c.maxImages]
	}
	prompt := c.prompt
	if prompt == "" {
		prompt = defaultVisionCaptionPrompt
	}
	req := &agent.ChatRequest{
		Model:    c.model,
		Messages: []agent.Message{{Role: agent.RoleUser, Content: prompt, Images: images}},
	}
	resp, err := c.provider.Chat(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(images) == 1 {
		return []agent.ImageDescription{{Index: 0, Caption: strings.TrimSpace(resp.Content)}}, nil
	}
	return splitImageCaptions(resp.Content, len(images)), nil
}

// imageHeaderRe matches the "=== image N ===" header lines the caption prompt
// asks for. It is matched case-insensitively against the start of a line.
var imageHeaderRe = regexp.MustCompile(`(?m)^===\s*image\s*(\d+)\s*===\s*$`)

// splitImageCaptions splits a multi-image caption response on "=== image N ==="
// headers. Each match introduces the description for image N (1-based); the
// text up to the next header (or end of string) is that image's caption. If no
// headers are present at all (a model that ignored the format instruction), the
// whole text is assigned to image 1 and the remaining images get empty captions
// so the main model at least sees the aggregate description under image 1.
func splitImageCaptions(text string, n int) []agent.ImageDescription {
	out := make([]agent.ImageDescription, n)
	matches := imageHeaderRe.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		out[0] = agent.ImageDescription{Index: 0, Caption: strings.TrimSpace(text)}
		for i := 1; i < n; i++ {
			out[i] = agent.ImageDescription{Index: i}
		}
		return out
	}
	for i, m := range matches {
		// m[2]:m[3] is the captured image-number group.
		numStr := text[m[2]:m[3]]
		var idx int
		if _, err := fmt.Sscanf(numStr, "%d", &idx); err != nil {
			continue
		}
		idx-- // header is 1-based; slice is 0-based
		if idx < 0 || idx >= n {
			continue
		}
		start := m[1] // end of the header line
		var end int
		if i+1 < len(matches) {
			end = matches[i+1][0] // start of next header
		} else {
			end = len(text)
		}
		out[idx] = agent.ImageDescription{Index: idx, Caption: strings.TrimSpace(text[start:end])}
	}
	// Fill any indices that never got a header with an empty entry (already
	// zero-valued) so the caller still sees the right count.
	for i := range out {
		out[i].Index = i
	}
	return out
}