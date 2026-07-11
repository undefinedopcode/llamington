// Package rag provides retrieval-augmented generation using chromem-go.
package rag

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/philippgille/chromem-go"
)

// Config holds RAG configuration.
type Config struct {
	Enabled        bool    `json:"enabled"`
	EmbeddingModel string  `json:"embeddingModel"`
	EmbeddingURL   string  `json:"embeddingUrl"`
	MaxFragments   int     `json:"maxFragments"`
	MinSimilarity  float32 `json:"minSimilarity"`
	ChunkSize      int     `json:"chunkSize"`
}

// DefaultChunkSize is the default maximum fragment size in characters.
// 2000 chars ≈ 500 tokens, safe for 512-token embedding models like
// granite-embedding and mxbai-embed-large.
const DefaultChunkSize = 2000

// DefaultConfig returns sensible defaults for RAG.
func DefaultConfig() Config {
	return Config{
		Enabled:        true,
		EmbeddingModel: "nomic-embed-text",
		EmbeddingURL:   "http://localhost:11434/api",
		MaxFragments:   3,
		MinSimilarity:  0.4,
		ChunkSize:      DefaultChunkSize,
	}
}

// Manager handles knowledge retrieval using chromem-go.
type Manager struct {
	db         *chromem.DB
	collection *chromem.Collection
	config     Config
	fragments  []Fragment
	mu         sync.RWMutex
	enabled    bool
	loadErr    error

	// queryEmbed embeds query text with the model's query task prefix. It is
	// separate from the collection's document-prefixing embed func so that
	// documents and queries receive different task prefixes (see RAG-1).
	queryEmbed chromem.EmbeddingFunc

	// newEmbeddingFunc builds the base (un-prefixed) embedding func for a model
	// and URL. Defaults to Ollama; overridable in tests to avoid a live server.
	newEmbeddingFunc func(model, url string) chromem.EmbeddingFunc
}

// prefixPair holds the task prefixes a model expects for indexed documents and
// for queries. Either may be empty (no prefix).
type prefixPair struct {
	document string
	query    string
}

// modelPrefixes maps an embedding-model name prefix to its task prefixes.
// Matched by prefix so "nomic-embed-text:latest" still matches "nomic-embed".
// Extend this table as new embedding models are supported.
var modelPrefixes = []struct {
	match  string
	prefix prefixPair
}{
	// nomic-embed-* is trained with distinct document/query task prefixes.
	{"nomic-embed", prefixPair{document: "search_document: ", query: "search_query: "}},
	// mxbai-embed-large uses a retrieval instruction on queries only.
	{"mxbai-embed", prefixPair{document: "", query: "Represent this sentence for searching relevant passages: "}},
	// granite embedding models use no task prefixes.
	{"granite", prefixPair{}},
}

// prefixesForModel returns the document/query task prefixes for the given
// embedding model name. Unknown models get no prefixes.
func prefixesForModel(model string) prefixPair {
	m := strings.ToLower(strings.TrimSpace(model))
	for _, entry := range modelPrefixes {
		if strings.HasPrefix(m, entry.match) {
			return entry.prefix
		}
	}
	return prefixPair{}
}

// withPrefix wraps base so that prefix is prepended to every text before
// embedding. If prefix is empty, base is returned unchanged.
func withPrefix(base chromem.EmbeddingFunc, prefix string) chromem.EmbeddingFunc {
	if prefix == "" {
		return base
	}
	return func(ctx context.Context, text string) ([]float32, error) {
		return base(ctx, prefix+text)
	}
}

// embedText returns the text that should be embedded for a fragment: the
// section heading (when present) followed by the content, so that embeddings
// carry section context (see RAG-2).
func embedText(section, content string) string {
	if section == "" {
		return content
	}
	return "## " + section + "\n" + content
}

// headingOverhead returns the number of characters embedText prepends for the
// given section (0 when there is no section).
func headingOverhead(section string) int {
	if section == "" {
		return 0
	}
	return len("## ") + len(section) + len("\n")
}

// stripHeading removes the leading "## <section>\n" that embedText adds,
// recovering the original fragment content for display.
func stripHeading(section, content string) string {
	if section == "" {
		return content
	}
	return strings.TrimPrefix(content, "## "+section+"\n")
}

// Fragment represents a knowledge chunk.
type Fragment struct {
	ID      string
	Content string
	Source  string // file path
	Section string // markdown heading
}

// NewManager creates a new RAG manager.
func NewManager(config Config) *Manager {
	// Default embedding URL to localhost if not specified
	// Note: chromem-go expects base URL ending with /api (it appends /embed)
	if config.EmbeddingURL == "" {
		config.EmbeddingURL = "http://localhost:11434/api"
	}
	return &Manager{
		config:           config,
		enabled:          config.Enabled,
		newEmbeddingFunc: chromem.NewEmbeddingFuncOllama,
	}
}

// Load initializes the RAG database and loads knowledge from the given directory.
// It looks for LLAMINGTON.md in the directory and ~/.llamington/knowledge/default.md for global knowledge.
func (m *Manager) Load(ctx context.Context, projectDir string) error {
	if !m.enabled {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Create in-memory database
	db := chromem.NewDB()
	m.db = db

	// Build task-prefixed embedding functions. Documents and queries get
	// different prefixes (RAG-1): the collection is created with the
	// document-prefixing func (used by AddDocuments), while queries are embedded
	// separately with the query-prefixing func and retrieved via QueryEmbedding.
	newBase := m.newEmbeddingFunc
	if newBase == nil {
		newBase = chromem.NewEmbeddingFuncOllama
	}
	base := newBase(m.config.EmbeddingModel, m.config.EmbeddingURL)
	prefixes := prefixesForModel(m.config.EmbeddingModel)
	docEmbed := withPrefix(base, prefixes.document)
	m.queryEmbed = withPrefix(base, prefixes.query)

	// Create collection
	collection, err := db.CreateCollection("knowledge", nil, docEmbed)
	if err != nil {
		m.loadErr = fmt.Errorf("create collection: %w", err)
		m.enabled = false
		slog.Warn("RAG disabled: failed to create collection", "error", m.loadErr)
		return nil // Don't fail session creation
	}
	m.collection = collection

	// Load fragments from files
	var allFragments []Fragment

	// 1. Load default built-in knowledge
	defaults := DefaultFragments()
	allFragments = append(allFragments, defaults...)

	// 2. Load global knowledge from ~/.llamington/knowledge/default.md
	homeDir, _ := os.UserHomeDir()
	if homeDir != "" {
		globalPath := filepath.Join(homeDir, ".llamington", "knowledge", "default.md")
		if fragments, err := LoadMarkdownFile(globalPath); err == nil {
			allFragments = append(allFragments, fragments...)
		}
	}

	// 3. Load project-specific knowledge from LLAMINGTON.md
	if projectDir != "" {
		projectPath := filepath.Join(projectDir, "LLAMINGTON.md")
		if fragments, err := LoadMarkdownFile(projectPath); err == nil {
			allFragments = append(allFragments, fragments...)
		}
	}

	// 4. Load project-level RAG documents from .llamington/RAG/
	if projectDir != "" {
		ragDir := filepath.Join(projectDir, ".llamington", "RAG")
		if fragments, err := LoadDocDir(ragDir); err == nil && len(fragments) > 0 {
			slog.Debug("RAG: loaded project documents", "dir", ragDir, "fragments", len(fragments))
			allFragments = append(allFragments, fragments...)
		}
	}

	if len(allFragments) == 0 {
		slog.Debug("RAG: no knowledge fragments found")
		return nil
	}

	// Split oversized fragments to fit the embedding model's context window
	chunkSize := m.config.ChunkSize
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize
	}
	allFragments = SplitOversizedFragments(allFragments, chunkSize)

	// Convert to chromem documents
	docs := make([]chromem.Document, 0, len(allFragments))
	for _, f := range allFragments {
		docs = append(docs, chromem.Document{
			ID:      f.ID,
			Content: embedText(f.Section, f.Content),
			Metadata: map[string]string{
				"source":  f.Source,
				"section": f.Section,
			},
		})
	}

	// Add documents with embeddings
	if err := collection.AddDocuments(ctx, docs, runtime()); err != nil {
		m.loadErr = fmt.Errorf("add documents: %w", err)
		m.enabled = false
		slog.Warn("RAG disabled: failed to embed documents", "error", m.loadErr)
		return nil // Don't fail session creation
	}

	m.fragments = allFragments
	slog.Debug("RAG loaded", "fragments", len(allFragments), "model", m.config.EmbeddingModel)
	return nil
}

// runtime returns the concurrency level for embedding operations.
func runtime() int {
	return 1 // Single-threaded for Ollama to avoid overwhelming it
}

// projectBoost is the score multiplier for project-specific (non-builtin) fragments.
// This gives precedence to LLAMINGTON.md content over built-in defaults.
const projectBoost = 1.20

// retrieve embeds the query text with the model's query task prefix and runs a
// nearest-neighbor search. Callers must hold at least a read lock.
func (m *Manager) retrieve(ctx context.Context, text string, k int) ([]chromem.Result, error) {
	// QueryEmbedding requires 0 < nResults <= number of documents.
	if k > len(m.fragments) {
		k = len(m.fragments)
	}
	if k < 1 {
		k = 1
	}
	if m.queryEmbed == nil {
		return m.collection.Query(ctx, text, k, nil, nil)
	}
	vec, err := m.queryEmbed(ctx, text)
	if err != nil {
		return nil, err
	}
	return m.collection.QueryEmbedding(ctx, vec, k, nil, nil)
}

// Query retrieves the most relevant fragments for a given prompt.
// Returns formatted context string to prepend to the system prompt.
func (m *Manager) Query(ctx context.Context, prompt string, topK int) string {
	if !m.enabled || m.collection == nil {
		return ""
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if topK <= 0 {
		topK = m.config.MaxFragments
	}

	// Query extra results to allow re-ranking with source boost
	queryK := topK * 2
	if queryK < 6 {
		queryK = 6
	}

	results, err := m.retrieve(ctx, prompt, queryK)
	if err != nil {
		slog.Debug("RAG query failed", "error", err)
		return ""
	}

	// Boost project sources and re-rank
	type ranked struct {
		result chromem.Result
		score  float32
	}
	var rankedResults []ranked
	for _, r := range results {
		score := r.Similarity
		// Boost non-builtin sources (project LLAMINGTON.md)
		if r.Metadata["source"] != "builtin" {
			score *= projectBoost
		}
		rankedResults = append(rankedResults, ranked{r, score})
	}

	// Sort by boosted score descending
	for i := 0; i < len(rankedResults)-1; i++ {
		for j := i + 1; j < len(rankedResults); j++ {
			if rankedResults[j].score > rankedResults[i].score {
				rankedResults[i], rankedResults[j] = rankedResults[j], rankedResults[i]
			}
		}
	}

	// Take top K after re-ranking
	var relevant []string
	for i, rr := range rankedResults {
		if i >= topK {
			break
		}
		r := rr.result
		if r.Similarity >= m.config.MinSimilarity {
			// r.Content already begins with the "## <Section>" heading because
			// embedText embeds heading+content, so return it as-is (no doubling).
			relevant = append(relevant, r.Content)
		}
	}

	if len(relevant) == 0 {
		return ""
	}

	return strings.Join(relevant, "\n\n")
}

// Search performs a debug search and returns detailed results.
// Results include boosted scores to show effective ranking.
func (m *Manager) Search(ctx context.Context, query string, topK int) []SearchResult {
	if !m.enabled || m.collection == nil {
		return nil
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if topK <= 0 {
		topK = m.config.MaxFragments
	}

	// Query extra for re-ranking
	queryK := topK * 2
	if queryK < 6 {
		queryK = 6
	}

	results, err := m.retrieve(ctx, query, queryK)
	if err != nil {
		slog.Debug("RAG search failed", "error", err)
		return nil
	}

	// Build results with boosted scores
	var searchResults []SearchResult
	for _, r := range results {
		score := r.Similarity
		boosted := false
		if r.Metadata["source"] != "builtin" {
			score *= projectBoost
			boosted = true
		}
		section := r.Metadata["section"]
		searchResults = append(searchResults, SearchResult{
			Section: section,
			Source:  r.Metadata["source"],
			// Content is embedded as heading+content; Section is reported
			// separately, so strip the heading to avoid duplicating it.
			Content:      stripHeading(section, r.Content),
			Similarity:   r.Similarity,
			BoostedScore: score,
			Boosted:      boosted,
		})
	}

	// Sort by boosted score
	for i := 0; i < len(searchResults)-1; i++ {
		for j := i + 1; j < len(searchResults); j++ {
			if searchResults[j].BoostedScore > searchResults[i].BoostedScore {
				searchResults[i], searchResults[j] = searchResults[j], searchResults[i]
			}
		}
	}

	// Return top K
	if len(searchResults) > topK {
		searchResults = searchResults[:topK]
	}

	return searchResults
}

// SearchResult contains detailed search information for debugging.
type SearchResult struct {
	Section      string
	Source       string
	Content      string
	Similarity   float32
	BoostedScore float32
	Boosted      bool
}

// Reload reloads knowledge from disk.
func (m *Manager) Reload(ctx context.Context, projectDir string) error {
	m.mu.Lock()
	// Reset state
	m.db = nil
	m.collection = nil
	m.fragments = nil
	m.enabled = m.config.Enabled
	m.loadErr = nil
	m.mu.Unlock()

	return m.Load(ctx, projectDir)
}

// Enabled returns whether RAG is currently enabled and functional.
func (m *Manager) Enabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.enabled && m.collection != nil
}

// Status returns status information for display.
func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()

	chunkSize := m.config.ChunkSize
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize
	}
	status := Status{
		Enabled:        m.config.Enabled,
		Functional:     m.enabled && m.collection != nil,
		EmbeddingModel: m.config.EmbeddingModel,
		EmbeddingURL:   m.config.EmbeddingURL,
		FragmentCount:  len(m.fragments),
		MaxFragments:   m.config.MaxFragments,
		MinSimilarity:  m.config.MinSimilarity,
		ChunkSize:      chunkSize,
	}

	if m.loadErr != nil {
		status.Error = m.loadErr.Error()
	}

	return status
}

// Status contains RAG status information.
type Status struct {
	Enabled        bool
	Functional     bool
	EmbeddingModel string
	EmbeddingURL   string
	FragmentCount  int
	MaxFragments   int
	MinSimilarity  float32
	ChunkSize      int
	Error          string
}

// FormatStatus returns a human-readable status string.
func (s Status) FormatStatus() string {
	var sb strings.Builder

	if !s.Enabled {
		sb.WriteString("RAG: disabled in config\n")
		return sb.String()
	}

	if !s.Functional {
		sb.WriteString("RAG: not functional\n")
		if s.Error != "" {
			sb.WriteString(fmt.Sprintf("Error: %s\n", s.Error))
		}
		return sb.String()
	}

	sb.WriteString("RAG: enabled\n")
	sb.WriteString(fmt.Sprintf("Embedding model: %s\n", s.EmbeddingModel))
	sb.WriteString(fmt.Sprintf("Embedding URL: %s\n", s.EmbeddingURL))
	sb.WriteString(fmt.Sprintf("Fragments: %d\n", s.FragmentCount))
	sb.WriteString(fmt.Sprintf("Max per query: %d\n", s.MaxFragments))
	sb.WriteString(fmt.Sprintf("Chunk size: %d chars\n", s.ChunkSize))
	sb.WriteString(fmt.Sprintf("Min similarity: %.2f", s.MinSimilarity))

	return sb.String()
}
