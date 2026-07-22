package agent

import (
	"context"
	"strings"
	"testing"
)

// fakeCaptioner is a test VisionCaptioner that returns canned descriptions.
type fakeCaptioner struct {
	descs []ImageDescription
	err   error
	calls int
}

func (f *fakeCaptioner) Describe(ctx context.Context, images []ImageContent) ([]ImageDescription, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return f.descs, nil
}

// TestVisionProxyReplacesImagesWithText verifies that when a captioner is
// installed, image bytes are replaced by a textual <image_descriptions> block in
// the stored user message, and the model never receives image parts.
func TestVisionProxyReplacesImagesWithText(t *testing.T) {
	provider := &mockProvider{
		responses: []ChatResponse{
			{Content: "It's a PCJr!", FinishReason: "stop"},
		},
	}
	cap := &fakeCaptioner{descs: []ImageDescription{
		{Index: 0, Caption: "An IBM PCJr computer on a desk."},
	}}
	agent := New(provider, WithModel("text-only-model"), WithVisionCaptioner(cap))

	images := []ImageContent{{MediaType: "image/png", Data: "BASE64"}}
	_, err := agent.Run(context.Background(), "What is this?", images, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cap.calls != 1 {
		t.Fatalf("expected captioner called once, got %d", cap.calls)
	}

	// The stored user message must carry the caption as text and NO image bytes.
	msgs := agent.Messages()
	var userMsg *Message
	for i := range msgs {
		if msgs[i].Role == RoleUser {
			userMsg = &msgs[i]
			break
		}
	}
	if userMsg == nil {
		t.Fatal("no user message stored")
	}
	if len(userMsg.Images) != 0 {
		t.Errorf("expected images stripped, got %d", len(userMsg.Images))
	}
	if !strings.Contains(userMsg.Content, "<image_descriptions>") {
		t.Errorf("expected <image_descriptions> block in content, got: %s", userMsg.Content)
	}
	if !strings.Contains(userMsg.Content, "An IBM PCJr computer on a desk.") {
		t.Errorf("expected caption text in content, got: %s", userMsg.Content)
	}
}

// TestVisionProxyErrorsOnCaptionErr verifies that a captioning failure
// surfaces as an error to the caller instead of silently passing the raw
// images through to the (non-vision) main model, which would only produce a
// confusing downstream "model does not support image input" 400 that hides the
// real failure. The proxy exists precisely because the main model can't handle
// images, so fall-through is never the right move.
func TestVisionProxyErrorsOnCaptionErr(t *testing.T) {
	provider := &mockProvider{
		responses: []ChatResponse{
			{Content: "ok", FinishReason: "stop"},
		},
	}
	cap := &fakeCaptioner{err: errBoom}
	agent := New(provider, WithModel("m"), WithVisionCaptioner(cap))

	images := []ImageContent{{MediaType: "image/png", Data: "BASE64"}}
	_, err := agent.Run(context.Background(), "describe", images, nil)
	if err == nil {
		t.Fatal("expected a captioning error, got nil")
	}
	if !strings.Contains(err.Error(), "vision proxy captioning failed") {
		t.Errorf("expected error to mention captioning failure, got: %v", err)
	}
	if !strings.Contains(err.Error(), "captioner unavailable") {
		t.Errorf("expected wrapped captioner error in message, got: %v", err)
	}
}

// TestVisionProxyNoCaptionerPassesThrough verifies that without a captioner,
// images flow through to the main model untouched.
func TestVisionProxyNoCaptionerPassesThrough(t *testing.T) {
	provider := &mockProvider{
		responses: []ChatResponse{
			{Content: "ok", FinishReason: "stop"},
		},
	}
	agent := New(provider, WithModel("m"))

	images := []ImageContent{{MediaType: "image/png", Data: "BASE64"}}
	_, err := agent.Run(context.Background(), "describe", images, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	msgs := agent.Messages()
	var userMsg *Message
	for i := range msgs {
		if msgs[i].Role == RoleUser {
			userMsg = &msgs[i]
			break
		}
	}
	if userMsg == nil {
		t.Fatal("no user message stored")
	}
	if len(userMsg.Images) != 1 {
		t.Errorf("expected images passed through with no captioner, got %d", len(userMsg.Images))
	}
}

var errBoom = &toolResultError{text: "captioner unavailable"}

type toolResultError struct{ text string }

func (e *toolResultError) Error() string { return e.text }