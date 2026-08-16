package rag

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/philippgille/chromem-go"
)

func TestParseMarkdownString(t *testing.T) {
	input := `# Project Title

## First Section
This is the content of the first section.
It has multiple lines.

## Second Section
Content of second section.

## Third Section
Third section content.
`

	fragments := ParseMarkdownString(input, "test")

	if len(fragments) != 3 {
		t.Fatalf("expected 3 fragments, got %d", len(fragments))
	}

	// Check first fragment
	if fragments[0].Section != "First Section" {
		t.Errorf("expected section 'First Section', got %q", fragments[0].Section)
	}
	if fragments[0].Source != "test" {
		t.Errorf("expected source 'test', got %q", fragments[0].Source)
	}
	if fragments[0].ID != "test-0" {
		t.Errorf("expected ID 'test-0', got %q", fragments[0].ID)
	}

	// Check second fragment
	if fragments[1].Section != "Second Section" {
		t.Errorf("expected section 'Second Section', got %q", fragments[1].Section)
	}

	// Check third fragment
	if fragments[2].Section != "Third Section" {
		t.Errorf("expected section 'Third Section', got %q", fragments[2].Section)
	}
}

func TestParseMarkdownStringSkipsTopLevelHeading(t *testing.T) {
	input := `# This Should Be Skipped

Some content before any section (should be ignored).

## Actual Section
This content should be captured.
`

	fragments := ParseMarkdownString(input, "test")

	if len(fragments) != 1 {
		t.Fatalf("expected 1 fragment, got %d", len(fragments))
	}

	if fragments[0].Section != "Actual Section" {
		t.Errorf("expected 'Actual Section', got %q", fragments[0].Section)
	}
}

func TestParseMarkdownStringEmptySections(t *testing.T) {
	input := `## Empty Section

## Section With Content
Actual content here.

## Another Empty

`

	fragments := ParseMarkdownString(input, "test")

	// Only the section with content should be captured
	if len(fragments) != 1 {
		t.Fatalf("expected 1 fragment (only non-empty), got %d", len(fragments))
	}

	if fragments[0].Section != "Section With Content" {
		t.Errorf("expected 'Section With Content', got %q", fragments[0].Section)
	}
}

func TestLoadMarkdownFile(t *testing.T) {
	// Create temp file
	dir := t.TempDir()
	path := filepath.Join(dir, "TEST.md")

	content := `# Test File

## Build Command
Run make to build.

## Test Command
Run go test ./...
`

	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write temp file: %v", err)
	}

	fragments, err := LoadMarkdownFile(path)
	if err != nil {
		t.Fatalf("LoadMarkdownFile failed: %v", err)
	}

	if len(fragments) != 2 {
		t.Fatalf("expected 2 fragments, got %d", len(fragments))
	}

	// Check source paths
	if fragments[0].Source != path {
		t.Errorf("expected source %q, got %q", path, fragments[0].Source)
	}

	// Check IDs include filename
	if fragments[0].ID != "TEST.md-0" {
		t.Errorf("expected ID 'TEST.md-0', got %q", fragments[0].ID)
	}
}

func TestLoadMarkdownFileNotFound(t *testing.T) {
	_, err := LoadMarkdownFile("/nonexistent/path/file.md")
	if err == nil {
		t.Error("expected error for nonexistent file")
	}
}
func TestParseMarkdownSplitsOnH3(t *testing.T) {
	input := `---
title: "turtleSpaces Logo commands: ai"
topic: command-reference/ai
---

# Command reference: ai

Every turtleSpaces Logo command in the **ai** category.

### instructai

` + "`instructai`" + ` sends state to the current AI session.

### promptai

` + "`promptai`" + ` starts an AI session.
`
	fragments := ParseMarkdownString(input, "30-cmd-ai.md")
	if len(fragments) != 2 {
		t.Fatalf("expected 2 per-command fragments, got %d: %+v", len(fragments), fragments)
	}
	first, second := fragments[0], fragments[1]
	if first.Section != "instructai" || second.Section != "promptai" {
		t.Errorf("sections = %q, %q, want command names", first.Section, second.Section)
	}
	if first.ID != "30-cmd-ai.md-0" || second.ID != "30-cmd-ai.md-1" {
		t.Errorf("IDs = %q, %q, want 30-cmd-ai.md-0/-1", first.ID, second.ID)
	}
	if strings.Contains(first.Content, "title:") || strings.Contains(first.Content, "# Command reference") {
		t.Errorf("frontmatter or title leaked into content:\n%s", first.Content)
	}
	if !strings.Contains(first.Content, "sends state") || strings.Contains(first.Content, "promptai") {
		t.Errorf("first fragment should hold only the instructai entry:\n%s", first.Content)
	}
	if !strings.Contains(second.Content, "starts an AI session") {
		t.Errorf("second fragment missing promptai entry:\n%s", second.Content)
	}
}

func TestParseMarkdownNestedH3Labels(t *testing.T) {
	input := `# Title

## Physics
Overview of the physics engine.

### elastic
Makes a turtle elastic.

### elasticity
Returns the elasticity.

## Sound
Audio commands.
`
	fragments := ParseMarkdownString(input, "guide.md")
	want := []struct{ section, contains string }{
		{"Physics", "Overview of the physics engine."},
		{"Physics › elastic", "Makes a turtle elastic."},
		{"Physics › elasticity", "Returns the elasticity."},
		{"Sound", "Audio commands."},
	}
	if len(fragments) != len(want) {
		t.Fatalf("expected %d fragments, got %d: %+v", len(want), len(fragments), fragments)
	}
	for i, w := range want {
		if fragments[i].Section != w.section {
			t.Errorf("fragment %d section = %q, want %q", i, fragments[i].Section, w.section)
		}
		if !strings.Contains(fragments[i].Content, w.contains) {
			t.Errorf("fragment %d (%s) missing %q:\n%s", i, w.section, w.contains, fragments[i].Content)
		}
	}
}

func TestLoadDocDirIngestsNoH2Markdown(t *testing.T) {
	dir := t.TempDir()
	content := "---\ntitle: command index\n---\n\n# Command index\n\nAlphabetical index of every command.\n"
	path := filepath.Join(dir, "20-command-index.md")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	// A file with ## sections should still split as before.
	h2 := "# Title\n\n## First\nOne.\n\n## Second\nTwo.\n"
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte(h2), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ignore.bin"), []byte("nope"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	fragments, err := LoadDocDir(dir)
	if err != nil {
		t.Fatalf("LoadDocDir: %v", err)
	}
	if len(fragments) != 3 {
		t.Fatalf("expected 3 fragments (1 whole-file + 2 ## sections), got %d: %+v", len(fragments), fragments)
	}

	var whole, first, second bool
	for _, f := range fragments {
		switch {
		case f.Section == "20-command-index" && strings.Contains(f.Content, "Alphabetical index"):
			whole = true
			if strings.Contains(f.Content, "title:") {
				t.Errorf("frontmatter leaked: %s", f.Content)
			}
		case f.Section == "First":
			first = true
		case f.Section == "Second":
			second = true
		}
	}
	if !whole || !first || !second {
		t.Errorf("missing expected fragments (whole=%v first=%v second=%v): %+v", whole, first, second, fragments)
	}
}

func TestStripFrontmatterUnterminatedLeavesContent(t *testing.T) {
	input := "---\ntitle: dangling\n# still here\nbody text\n"
	got := stripFrontmatter(input)
	if got != input {
		t.Errorf("unterminated frontmatter should be left intact, got %q", got)
	}
}


func TestDefaultFragments(t *testing.T) {
	fragments := DefaultFragments()

	if len(fragments) == 0 {
		t.Error("expected default fragments, got none")
	}

	// All defaults should have source "builtin"
	for _, f := range fragments {
		if f.Source != "builtin" {
			t.Errorf("expected source 'builtin', got %q", f.Source)
		}
	}

	// Check that we have some expected sections
	sections := make(map[string]bool)
	for _, f := range fragments {
		sections[f.Section] = true
	}

	expectedSections := []string{
		"Check for unstaged or modified files",
		"Find files by name or pattern",
		"Read file contents",
	}

	for _, expected := range expectedSections {
		if !sections[expected] {
			t.Errorf("missing expected section %q", expected)
		}
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if !cfg.Enabled {
		t.Error("expected Enabled=true by default")
	}

	if cfg.EmbeddingModel != "nomic-embed-text" {
		t.Errorf("expected EmbeddingModel 'nomic-embed-text', got %q", cfg.EmbeddingModel)
	}

	if cfg.EmbeddingURL != "http://localhost:11434/api" {
		t.Errorf("expected EmbeddingURL 'http://localhost:11434/api', got %q", cfg.EmbeddingURL)
	}

	if cfg.MaxFragments != 3 {
		t.Errorf("expected MaxFragments 3, got %d", cfg.MaxFragments)
	}

	if cfg.MinSimilarity != 0.4 {
		t.Errorf("expected MinSimilarity 0.4, got %f", cfg.MinSimilarity)
	}

	if cfg.ChunkSize != DefaultChunkSize {
		t.Errorf("expected ChunkSize %d, got %d", DefaultChunkSize, cfg.ChunkSize)
	}
}

func TestSplitOversizedFragments_NoSplitNeeded(t *testing.T) {
	fragments := []Fragment{
		{ID: "f1", Content: "short content", Section: "Test"},
	}
	result := SplitOversizedFragments(fragments, 100)
	if len(result) != 1 {
		t.Fatalf("expected 1 fragment, got %d", len(result))
	}
	if result[0].ID != "f1" {
		t.Errorf("expected original ID preserved, got %q", result[0].ID)
	}
}

func TestSplitOversizedFragments_SplitsByParagraph(t *testing.T) {
	content := "First paragraph with some text.\n\nSecond paragraph with more text.\n\nThird paragraph here."
	fragments := []Fragment{
		{ID: "f1", Content: content, Section: "Sec", Source: "test.md"},
	}
	// Set max to force splits between paragraphs
	result := SplitOversizedFragments(fragments, 50)
	if len(result) < 2 {
		t.Fatalf("expected multiple fragments after split, got %d", len(result))
	}
	// All chunks should preserve section and source
	for _, f := range result {
		if f.Section != "Sec" {
			t.Errorf("expected section 'Sec', got %q", f.Section)
		}
		if f.Source != "test.md" {
			t.Errorf("expected source 'test.md', got %q", f.Source)
		}
	}
	// No chunk should exceed the limit
	for _, f := range result {
		if len(f.Content) > 50 {
			t.Errorf("chunk exceeds max size: %d chars", len(f.Content))
		}
	}
}

func TestSplitOversizedFragments_SplitsByLine(t *testing.T) {
	// A single paragraph with multiple lines — no double newlines to split on
	content := "line one of content\nline two of content\nline three of content\nline four of content"
	fragments := []Fragment{
		{ID: "f1", Content: content, Section: "S"},
	}
	result := SplitOversizedFragments(fragments, 45)
	if len(result) < 2 {
		t.Fatalf("expected multiple fragments, got %d", len(result))
	}
	for _, f := range result {
		if len(f.Content) > 45 {
			t.Errorf("chunk exceeds max size: %d chars", len(f.Content))
		}
	}
}

func TestSplitOversizedFragments_ZeroMaxPreservesAll(t *testing.T) {
	fragments := []Fragment{
		{ID: "f1", Content: "some content"},
	}
	result := SplitOversizedFragments(fragments, 0)
	if len(result) != 1 {
		t.Fatalf("expected 1 fragment with maxChars=0, got %d", len(result))
	}
}

func TestSplitOversizedFragments_ChunkIDs(t *testing.T) {
	content := "aaa\n\nbbb\n\nccc"
	fragments := []Fragment{
		{ID: "orig", Content: content},
	}
	result := SplitOversizedFragments(fragments, 5)
	for i, f := range result {
		expected := "orig-chunk" + string(rune('0'+i))
		if f.ID != expected {
			t.Errorf("chunk %d: expected ID %q, got %q", i, expected, f.ID)
		}
	}
}

func TestNewManagerDefaults(t *testing.T) {
	cfg := Config{Enabled: true}
	mgr := NewManager(cfg)

	if mgr.config.EmbeddingURL != "http://localhost:11434/api" {
		t.Errorf("expected default EmbeddingURL, got %q", mgr.config.EmbeddingURL)
	}
}

func TestStatusFormatting(t *testing.T) {
	status := Status{
		Enabled:        true,
		Functional:     true,
		EmbeddingModel: "nomic-embed-text",
		EmbeddingURL:   "http://localhost:11434/api",
		FragmentCount:  5,
		MaxFragments:   3,
		MinSimilarity:  0.4,
		ChunkSize:      2000,
	}

	formatted := status.FormatStatus()

	if formatted == "" {
		t.Error("expected non-empty formatted status")
	}

	// Check key info is present
	if !contains(formatted, "enabled") {
		t.Error("expected 'enabled' in status")
	}
	if !contains(formatted, "nomic-embed-text") {
		t.Error("expected model name in status")
	}
	if !contains(formatted, "5") {
		t.Error("expected fragment count in status")
	}
}

func TestStatusFormattingDisabled(t *testing.T) {
	status := Status{
		Enabled: false,
	}

	formatted := status.FormatStatus()

	if !contains(formatted, "disabled") {
		t.Error("expected 'disabled' in status when not enabled")
	}
}

func TestStatusFormattingNotFunctional(t *testing.T) {
	status := Status{
		Enabled:    true,
		Functional: false,
		Error:      "embedding model not found",
	}

	formatted := status.FormatStatus()

	if !contains(formatted, "not functional") {
		t.Error("expected 'not functional' in status")
	}
	if !contains(formatted, "embedding model not found") {
		t.Error("expected error message in status")
	}
}

// --- RAG-1: model task-prefix selection ---

func TestPrefixesForModel(t *testing.T) {
	cases := []struct {
		model string
		doc   string
		query string
	}{
		{"nomic-embed-text", "search_document: ", "search_query: "},
		{"nomic-embed-text:latest", "search_document: ", "search_query: "},
		{"NOMIC-EMBED-TEXT", "search_document: ", "search_query: "}, // case-insensitive
		{"mxbai-embed-large", "", "Represent this sentence for searching relevant passages: "},
		{"granite-embedding", "", ""},
		{"some-unknown-model", "", ""},
	}
	for _, c := range cases {
		got := prefixesForModel(c.model)
		if got.document != c.doc {
			t.Errorf("%s: document prefix = %q, want %q", c.model, got.document, c.doc)
		}
		if got.query != c.query {
			t.Errorf("%s: query prefix = %q, want %q", c.model, got.query, c.query)
		}
	}
}

func TestWithPrefix(t *testing.T) {
	var seen string
	base := func(_ context.Context, text string) ([]float32, error) {
		seen = text
		return []float32{1, 0}, nil
	}
	// Empty prefix returns base unchanged.
	if got := withPrefix(base, ""); &got == nil { // just ensure non-nil
		t.Fatal("withPrefix returned nil for empty prefix")
	}
	wrapped := withPrefix(base, "search_query: ")
	_, _ = wrapped(context.Background(), "how do I build")
	if seen != "search_query: how do I build" {
		t.Errorf("prefix not applied: got %q", seen)
	}
}

// --- RAG-2: embed-text composition (heading included, no display doubling) ---

func TestEmbedTextComposition(t *testing.T) {
	if got := embedText("Build Command", "run make"); got != "## Build Command\nrun make" {
		t.Errorf("embedText = %q", got)
	}
	if got := embedText("", "no section"); got != "no section" {
		t.Errorf("embedText without section = %q", got)
	}
}

func TestStripHeadingRoundTrip(t *testing.T) {
	section := "Build Command"
	content := "run make to build"
	embedded := embedText(section, content)
	// The embedded text must include the heading exactly once.
	if strings.Count(embedded, "## "+section) != 1 {
		t.Errorf("heading not embedded exactly once: %q", embedded)
	}
	// Stripping recovers the original content (no doubling on display).
	if got := stripHeading(section, embedded); got != content {
		t.Errorf("stripHeading = %q, want %q", got, content)
	}
	// No-section case is a passthrough.
	if got := stripHeading("", content); got != content {
		t.Errorf("stripHeading no-section = %q", got)
	}
}

// --- RAG-2: chunk size respected after heading + overlap ---

func TestSplitOversizedFragments_HeadingBudgetRespected(t *testing.T) {
	// Content large enough to force multiple chunks.
	content := strings.TrimSpace(strings.Repeat("para one has words here.\n\npara two has words here.\n\n", 6))
	section := "A Fairly Long Section Heading"
	fragments := []Fragment{{ID: "f1", Content: content, Section: section, Source: "t.md"}}

	maxChars := 120
	result := SplitOversizedFragments(fragments, maxChars)
	if len(result) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(result))
	}
	for _, f := range result {
		// The embedded text is heading + chunk; it must stay within maxChars.
		full := embedText(f.Section, f.Content)
		if len(full) > maxChars {
			t.Errorf("embedded chunk exceeds budget: %d > %d (%q)", len(full), maxChars, full)
		}
		if f.Section != section {
			t.Errorf("chunk lost section: %q", f.Section)
		}
	}
}

// --- RAG-2: chunk overlap carries context across boundaries ---

func TestSplitOversizedFragments_Overlap(t *testing.T) {
	// Distinct paragraphs so we can detect carried-over context.
	content := "alpha alpha alpha alpha\n\nbravo bravo bravo bravo\n\ncharlie charlie charlie charlie\n\ndelta delta delta delta"
	fragments := []Fragment{{ID: "f1", Content: content, Section: "", Source: "t.md"}}

	maxChars := 60
	result := SplitOversizedFragments(fragments, maxChars)
	if len(result) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(result))
	}
	// Respect the size budget (no section, so budget == maxChars).
	for _, f := range result {
		if len(f.Content) > maxChars {
			t.Errorf("chunk exceeds max size: %d > %d", len(f.Content), maxChars)
		}
	}
	// At least one later chunk should begin with text from the previous chunk.
	foundOverlap := false
	for i := 1; i < len(result); i++ {
		prev := result[i-1].Content
		cur := result[i].Content
		// The overlap prefix is the head of cur; check it appears in prev.
		head := cur
		if nl := strings.IndexByte(cur, '\n'); nl >= 0 {
			head = cur[:nl]
		}
		if head != "" && strings.Contains(prev, head) {
			foundOverlap = true
			break
		}
	}
	if !foundOverlap {
		t.Errorf("expected overlap between adjacent chunks; chunks=%v", chunkContents(result))
	}
}

func chunkContents(frags []Fragment) []string {
	out := make([]string, len(frags))
	for i, f := range frags {
		out[i] = f.Content
	}
	return out
}

// --- RAG-1 + RAG-2 end-to-end via a fake embedding func (no Ollama) ---

// recordingEmbed captures every text passed for embedding and returns a
// deterministic bag-of-words vector (no live server). Texts sharing words score
// higher, so retrieval is reproducible without ties.
type recordingEmbed struct {
	mu    sync.Mutex
	texts []string
}

func (r *recordingEmbed) newFunc(_, _ string) chromem.EmbeddingFunc {
	return func(_ context.Context, text string) ([]float32, error) {
		r.mu.Lock()
		r.texts = append(r.texts, text)
		r.mu.Unlock()
		return bagOfWordsVector(text), nil
	}
}

// bagOfWordsVector hashes each word into a fixed-dimension term-frequency vector
// and normalizes it, giving a deterministic cosine similarity between texts.
func bagOfWordsVector(text string) []float32 {
	const dim = 64
	vec := make([]float32, dim)
	for _, w := range strings.Fields(strings.ToLower(text)) {
		w = strings.Trim(w, ".,:;#`()\"'")
		if w == "" {
			continue
		}
		h := fnv32a(w) % dim
		vec[h]++
	}
	var norm float32
	for _, v := range vec {
		norm += v * v
	}
	if norm == 0 {
		vec[0] = 1
		return vec
	}
	inv := float32(1.0) / float32(math.Sqrt(float64(norm)))
	for i := range vec {
		vec[i] *= inv
	}
	return vec
}

func fnv32a(s string) uint32 {
	const (
		offset = 2166136261
		prime  = 16777619
	)
	h := uint32(offset)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= prime
	}
	return h
}

func (r *recordingEmbed) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.texts))
	copy(out, r.texts)
	return out
}

func TestLoadAndQuery_PrefixesAndHeading(t *testing.T) {
	dir := t.TempDir()
	// Distinctive vocabulary (not present in built-in defaults) so this fragment
	// is the unambiguous nearest neighbor for the query below.
	llam := "# Project\n\n## Widget Assembly\nFrobnicate the gizmo before shipping.\n"
	if err := os.WriteFile(filepath.Join(dir, "LLAMINGTON.md"), []byte(llam), 0644); err != nil {
		t.Fatal(err)
	}

	rec := &recordingEmbed{}
	mgr := NewManager(Config{
		Enabled:        true,
		EmbeddingModel: "nomic-embed-text",
		MaxFragments:   3,
		MinSimilarity:  0.0,
		ChunkSize:      DefaultChunkSize,
	})
	mgr.newEmbeddingFunc = rec.newFunc

	if err := mgr.Load(context.Background(), dir); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !mgr.Enabled() {
		t.Fatal("expected manager enabled after Load")
	}

	query := "how do I frobnicate the gizmo widget"
	out := mgr.Query(context.Background(), query, 3)
	if out == "" {
		t.Fatal("expected non-empty query result")
	}

	// The project section heading appears in the returned context, exactly once
	// (embedded heading, not doubled by display formatting).
	if !strings.Contains(out, "## Widget Assembly") {
		t.Errorf("returned context missing section heading:\n%s", out)
	}
	if n := strings.Count(out, "## Widget Assembly"); n != 1 {
		t.Errorf("section heading appears %d times, want 1:\n%s", n, out)
	}

	texts := rec.all()
	// Documents were embedded with the nomic document prefix AND the heading.
	docSeen := false
	querySeen := false
	for _, txt := range texts {
		if strings.HasPrefix(txt, "search_document: ## Widget Assembly\n") {
			docSeen = true
		}
		if txt == "search_query: "+query {
			querySeen = true
		}
	}
	if !docSeen {
		t.Errorf("no document embedded with 'search_document: ## <heading>' prefix; got %v", texts)
	}
	if !querySeen {
		t.Errorf("query not embedded with 'search_query: ' prefix; got %v", texts)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsHelper(s, substr))
}

func containsHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
