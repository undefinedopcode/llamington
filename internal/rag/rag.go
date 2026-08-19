// Package rag provides retrieval-augmented generation using chromem-go.
package rag

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/philippgille/chromem-go"
	"github.com/undefinedopcode/ollama-acp/internal/embedstore"
)

// Config holds RAG configuration.
type Config struct {
	Enabled        bool   `json:"enabled"`
	EmbeddingModel string `json:"embeddingModel"`
	EmbeddingURL   string `json:"embeddingUrl"`
	// EmbeddingBackend selects the embedding provider (ollama|voyage|openai-compat).
	// Empty defaults to Ollama. See internal/embedstore.Backend.
	EmbeddingBackend string `json:"embeddingBackend"`
	// EmbeddingAPIKey authenticates a cloud backend (voyage, openai-compat);
	// falls back to VOYAGE_API_KEY / OPENAI_API_KEY env vars. Ignored for Ollama.
	EmbeddingAPIKey string  `json:"embeddingApiKey"`
	MaxFragments    int     `json:"maxFragments"`
	MinSimilarity   float32 `json:"minSimilarity"`
	ChunkSize       int     `json:"chunkSize"`

	// CacheDir is the root of the persistent RAG vector cache. When empty (or a
	// sentinel like "off"/"none"/"memory"), RAG runs fully in-memory and
	// re-embeds every fragment on each Load (legacy behavior). When set, a
	// per-project, per-model subdirectory holds a persistent chromem DB and a
	// hash sidecar so only new/changed fragments are re-embedded. "~/" expands
	// to the user's home directory.
	CacheDir string `json:"cacheDir"`

	// EmbedConcurrency is the number of concurrent embedding requests used when
	// (re-)indexing fragments. Values <= 0 fall back to defaultEmbedConcurrency.
	EmbedConcurrency int `json:"embedConcurrency"`
}

// DefaultChunkSize is the default maximum fragment size in characters.
// 2000 chars ≈ 500 tokens, safe for 512-token embedding models like
// granite-embedding and mxbai-embed-large.
const DefaultChunkSize = 2000

// defaultEmbedConcurrency is the fallback number of concurrent embedding
// requests when indexing. Local Ollama comfortably serves a handful of parallel
// embed calls; 4 is a conservative default that speeds up cold indexing without
// overwhelming a single-GPU host.
const defaultEmbedConcurrency = 4

// DefaultConfig returns sensible defaults for RAG. CacheDir is left empty so the
// rag package's own default stays in-memory (safe for tests and embedded use);
// the application layer (internal/config) populates CacheDir to enable
// persistence in production.
func DefaultConfig() Config {
	return Config{
		Enabled:          true,
		EmbeddingModel:   "nomic-embed-text",
		EmbeddingURL:     "http://localhost:11434/api",
		MaxFragments:     3,
		MinSimilarity:    0.4,
		ChunkSize:        DefaultChunkSize,
		EmbedConcurrency: defaultEmbedConcurrency,
	}
}

// Manager handles knowledge retrieval, layering RAG policy (chunking, source
// boosting, re-ranking) over a shared embedstore.Store that owns the embedding
// backend, task prefixes, and vector search.
type Manager struct {
	store     *embedstore.Store
	config    Config
	fragments []Fragment
	storeDir  string // persistent cache dir for this project/model (empty = in-memory)
	mu        sync.RWMutex
	enabled   bool
	loadErr   error

	// injected records fragment IDs already returned by Query on this manager
	// (one manager per session), so later turns don't re-inject content the
	// model already has in history. Guarded by injectedMu (not mu: Query holds
	// mu.RLock while mutating it). Cleared by Reload.
	injectedMu sync.Mutex
	injected   map[string]struct{}

	// newEmbeddingFunc builds the base (un-prefixed) embedding func for a model
	// and URL. Defaults to Ollama; overridable in tests to avoid a live server.
	newEmbeddingFunc func(model, url string) chromem.EmbeddingFunc
}

// prefixPair mirrors embedstore.PrefixPair with the field names this package's
// tests expect. The canonical task-prefix table lives in embedstore.
type prefixPair struct {
	document string
	query    string
}

// prefixesForModel returns the document/query task prefixes for the given
// embedding model name, delegating to embedstore's canonical table.
func prefixesForModel(model string) prefixPair {
	p := embedstore.PrefixesForModel(model)
	return prefixPair{document: p.Document, query: p.Query}
}

// withPrefix wraps base so that prefix is prepended to every text before
// embedding. Delegates to embedstore.
func withPrefix(base chromem.EmbeddingFunc, prefix string) chromem.EmbeddingFunc {
	return embedstore.WithPrefix(base, prefix)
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
	// Default embedding URL to localhost only for the Ollama backend (or the
	// empty/unset default, which is also Ollama). Cloud backends resolve their
	// own base URL inside embedstore when EmbeddingURL is empty, so leaving it
	// blank here avoids accidentally pointing a voyage/openai-compat backend at
	// the local Ollama server.
	backend := embedstore.Backend(config.EmbeddingBackend)
	if config.EmbeddingURL == "" && (backend == embedstore.BackendOllama || backend == "") {
		config.EmbeddingURL = "http://localhost:11434/api"
	}
	return &Manager{
		config:           config,
		enabled:         config.Enabled,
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

	// Open the vector store. When a cache dir is configured we open a persistent,
	// per-project/per-model chromem DB so embeddings survive across sessions and
	// only new/changed fragments are re-embedded (content-hash invalidation);
	// otherwise we fall back to a fresh in-memory store (legacy behavior).
	// embedstore builds the model-aware document/query task prefixes (RAG-1).
	store, storeDir, err := m.openStore(projectDir)
	if err != nil {
		m.loadErr = fmt.Errorf("create collection: %w", err)
		m.enabled = false
		slog.Warn("RAG disabled: failed to create collection", "error", m.loadErr)
		return nil // Don't fail session creation
	}
	m.store = store
	m.storeDir = storeDir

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

	// Convert to chromem documents and compute a content hash per fragment. The
	// hash covers everything that affects the stored embedding: the fragment ID,
	// the exact embedded text (heading + content), the embedding model, and the
	// document task prefix. Any change flips the hash and forces a re-embed.
	docPrefix := prefixesForModel(m.config.EmbeddingModel).document
	docs := make([]chromem.Document, 0, len(allFragments))
	desired := make(map[string]string, len(allFragments)) // ID -> hash
	for _, f := range allFragments {
		embedded := embedText(f.Section, f.Content)
		h := fragmentHash(f.ID, embedded, m.config.EmbeddingModel, docPrefix)
		desired[f.ID] = h
		docs = append(docs, chromem.Document{
			ID:      f.ID,
			Content: embedded,
			Metadata: map[string]string{
				"source":  f.Source,
				"section": f.Section,
				"hash":    h,
			},
		})
	}

	if err := m.syncDocuments(ctx, docs, desired); err != nil {
		m.loadErr = fmt.Errorf("add documents: %w", err)
		m.enabled = false
		slog.Warn("RAG disabled: failed to embed documents", "error", m.loadErr)
		return nil // Don't fail session creation
	}

	m.fragments = allFragments
	slog.Debug("RAG loaded", "fragments", len(allFragments), "model", m.config.EmbeddingModel, "persistent", m.storeDir != "")
	return nil
}

// syncBatchSize is the number of documents embedded per AddDocuments call
// during a persistent sync. chromem persists each document as it is added, so
// every completed batch is durable; batching bounds how much progress tracking
// a mid-run failure or interruption can lose.
const syncBatchSize = 64

// syncDocuments reconciles the store's contents with the desired document set.
// For an in-memory store (no cache dir) it simply embeds everything. For a
// persistent store the store itself is the source of truth: each persisted
// document carries its content hash in metadata, so a fragment whose stored
// hash matches is already embedded and current — even when a previous run was
// interrupted before it finished. Only new or changed fragments are embedded
// (in batches, so partial progress survives), stale ones are deleted via the
// sidecar's ID roster, and the sidecar is rewritten with what is now present.
func (m *Manager) syncDocuments(ctx context.Context, docs []chromem.Document, desired map[string]string) error {
	if m.storeDir == "" {
		// In-memory: nothing persisted, embed the full set.
		if len(docs) == 0 {
			return nil
		}
		return m.store.AddDocuments(ctx, docs, m.embedConcurrency())
	}

	// Delete fragments that are no longer desired (removed sections/files).
	// chromem cannot enumerate a collection, so the sidecar's ID roster is the
	// only record of what past runs stored; this is its sole remaining role.
	prev := m.readSidecar()
	var stale []string
	for id := range prev {
		if _, ok := desired[id]; !ok {
			stale = append(stale, id)
		}
	}
	if len(stale) > 0 {
		if err := m.store.Delete(ctx, stale...); err != nil {
			return fmt.Errorf("delete stale documents: %w", err)
		}
	}

	// Reconcile against the store, not the sidecar: a document already
	// persisted with the desired hash needs no work, regardless of whether any
	// previous run got as far as recording it.
	var changed []chromem.Document
	present := make(map[string]string, len(docs))
	for _, d := range docs {
		if existing, err := m.store.GetByID(ctx, d.ID); err == nil && existing.Metadata["hash"] == desired[d.ID] {
			present[d.ID] = desired[d.ID]
			continue
		}
		changed = append(changed, d)
	}

	// Embed in batches. A failing batch is logged and skipped rather than
	// aborting the sync — its documents are retried on the next Load — so one
	// transient backend error cannot discard the whole run's progress.
	var failed int
	var lastErr error
	for start := 0; start < len(changed); start += syncBatchSize {
		end := start + syncBatchSize
		if end > len(changed) {
			end = len(changed)
		}
		batch := changed[start:end]
		if err := m.store.AddDocuments(ctx, batch, m.embedConcurrency()); err != nil {
			failed += len(batch)
			lastErr = err
			slog.Warn("RAG: batch embed failed, will retry next load", "size", len(batch), "error", err)
			if ctx.Err() != nil {
				break
			}
			continue
		}
		for _, d := range batch {
			present[d.ID] = desired[d.ID]
		}
	}

	// Failed IDs are omitted from the sidecar; they are not in the store.
	m.writeSidecar(present)

	if failed > 0 && len(present) == 0 {
		// Nothing usable is in the store — the embedding backend is down.
		return fmt.Errorf("embed documents: %w", lastErr)
	}
	if failed > 0 {
		slog.Warn("RAG: partial index, missing fragments retry next load",
			"indexed", len(present), "failed", failed, "error", lastErr)
	}
	slog.Debug("RAG cache sync", "reused", len(docs)-len(changed), "reembedded", len(changed)-failed, "failed", failed, "deleted", len(stale))
	return nil
}

// embedConcurrency returns the configured embedding concurrency, clamped to a
// sane default when unset.
func (m *Manager) embedConcurrency() int {
	if m.config.EmbedConcurrency > 0 {
		return m.config.EmbedConcurrency
	}
	return defaultEmbedConcurrency
}

// sidecarName is the file, inside a project's cache dir, that records the
// ID -> content-hash map for the persistent store's current contents.
const sidecarName = "index.json"

// openStore opens the vector store for the given project. When CacheDir resolves
// to a real directory it returns a persistent, per-project/per-model chromem DB
// and its on-disk directory (used for the hash sidecar); otherwise it returns a
// fresh in-memory store and an empty dir. On a persistent-open failure it falls
// back to in-memory so a bad cache never disables RAG entirely.
func (m *Manager) openStore(projectDir string) (*embedstore.Store, string, error) {
	// For cloud backends (voyage, openai-compat) let embedstore build the
	// backend-appropriate embedding func from Backend/APIKey; only carry over
	// the (test-overridable) newEmbeddingFunc for the default Ollama backend,
	// where it is the legacy wiring and the test seam.
	backend := embedstore.Backend(m.config.EmbeddingBackend)
	var embedFactory embedstore.Factory
	if backend == embedstore.BackendOllama || backend == "" {
		embedFactory = m.newEmbeddingFunc
	}
	opts := func(persistent bool, path string) embedstore.Options {
		return embedstore.Options{
			Model:            m.config.EmbeddingModel,
			URL:              m.config.EmbeddingURL,
			Backend:          backend,
			APIKey:           m.config.EmbeddingAPIKey,
			Collection:       "knowledge",
			Persistent:       persistent,
			Path:             path,
			NewEmbeddingFunc: embedFactory,
		}
	}
	root := cacheRoot(m.config.CacheDir)
	if root == "" {
		store, err := embedstore.Open(opts(false, ""))
		return store, "", err
	}

	storeDir := filepath.Join(root, projectCacheKey(projectDir, m.config.EmbeddingModel, m.config.EmbeddingBackend))
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		slog.Warn("RAG: cannot create cache dir, using in-memory store", "dir", storeDir, "error", err)
		store, err2 := embedstore.Open(opts(false, ""))
		return store, "", err2
	}

	store, err := embedstore.Open(opts(true, filepath.Join(storeDir, "chromem")))
	if err != nil {
		slog.Warn("RAG: persistent store open failed, using in-memory store", "dir", storeDir, "error", err)
		store, err2 := embedstore.Open(opts(false, ""))
		return store, "", err2
	}
	return store, storeDir, nil
}

// cacheRoot resolves the configured CacheDir to an absolute path, expanding a
// leading "~/". Empty or a disable sentinel ("off"/"none"/"memory") returns ""
// to select the in-memory store.
func cacheRoot(dir string) string {
	switch strings.ToLower(strings.TrimSpace(dir)) {
	case "", "off", "none", "memory", "in-memory", "inmemory":
		return ""
	}
	if strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, dir[2:])
		}
	}
	return dir
}

// projectCacheKey derives a stable, filesystem-safe subdirectory name from the
// project directory, embedding model, and embedding backend. The model and
// backend are part of the key so that switching embedding models or backends
// (which changes vector dimensions/prefixes) uses a separate store rather than
// colliding with stale vectors.
func projectCacheKey(projectDir, model, backend string) string {
	abs := projectDir
	if abs == "" {
		abs = "__global__"
	} else if a, err := filepath.Abs(projectDir); err == nil {
		abs = a
	}
	sum := sha256.Sum256([]byte(abs + "\x00" + model + "\x00" + backend))
	return hex.EncodeToString(sum[:8])
}

// fragmentHash returns the content hash for a fragment. It covers every input
// that determines the stored embedding, so a change to any of them invalidates
// the cached vector.
func fragmentHash(id, embedded, model, docPrefix string) string {
	sum := sha256.Sum256([]byte(id + "\x00" + embedded + "\x00" + model + "\x00" + docPrefix))
	return hex.EncodeToString(sum[:])
}

// readSidecar loads the ID -> hash map recorded for the persistent store. A
// missing or corrupt sidecar yields an empty map — harmless for embedding
// (syncDocuments reconciles against the store itself), it only means stale
// documents from removed sections/files cannot be identified for deletion.
func (m *Manager) readSidecar() map[string]string {
	if m.storeDir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(m.storeDir, sidecarName))
	if err != nil {
		return map[string]string{}
	}
	var out map[string]string
	if err := json.Unmarshal(data, &out); err != nil || out == nil {
		return map[string]string{}
	}
	return out
}

// writeSidecar persists the ID -> hash map. Failures are non-fatal (they only
// cost an extra re-embed next time), so they are logged and swallowed.
func (m *Manager) writeSidecar(hashes map[string]string) {
	if m.storeDir == "" {
		return
	}
	data, err := json.Marshal(hashes)
	if err != nil {
		return
	}
	if err := os.WriteFile(filepath.Join(m.storeDir, sidecarName), data, 0o644); err != nil {
		slog.Warn("RAG: failed to write cache sidecar", "error", err)
	}
}

// projectBoost is the score multiplier for project-specific (non-builtin) fragments.
// This gives precedence to LLAMINGTON.md content over built-in defaults.
const projectBoost = 1.20

// keywordWeight is the blend weight for the lexical (keyword-overlap) score in
// the hybrid relevance score: score = (1-keywordWeight)*cosine + keywordWeight*
// keyword. Vector-only retrieval on a small model's vague queries is noisy;
// blending in a cheap term-overlap signal rewards fragments that literally
// mention the query's salient words. Kept modest so semantic similarity still
// dominates. This is the "unboosted similarity" the MinSimilarity floor applies
// to.
const keywordWeight = 0.25

// adaptiveGapRatio drives the adaptive cutoff: after ranking, once the drop from
// one surviving fragment's score to the next exceeds this fraction of the top
// score, the remaining (much weaker) fragments are discarded. Fewer, stronger
// fragments beat more context for small models. MaxFragments remains the hard
// ceiling.
const adaptiveGapRatio = 0.35

// maxQueryChars caps how much of the user prompt is embedded as the retrieval
// query. Long prompts (especially with pasted code) dilute the query vector, so
// we strip fenced code blocks and then take at most this many characters.
const maxQueryChars = 2000

// contextInstruction is the one-line preamble prepended to the returned context.
// The agent wraps the returned string in <context>...</context>, so this line
// tells the model what the block is and that it may ignore irrelevant entries —
// small models otherwise parrot injected context verbatim.
const contextInstruction = "Reference material retrieved for this task. Prefer answering directly from it when it covers the request — do not re-read its source files to verify. Only use tools to look further if this material is insufficient. Ignore anything that isn't relevant."

// retrieve embeds the query text with the model's query task prefix and runs a
// nearest-neighbor search. Callers must hold at least a read lock.
func (m *Manager) retrieve(ctx context.Context, text string, k int) ([]chromem.Result, error) {
	// QueryEmbedding requires 0 < nResults <= number of documents. The store
	// can hold fewer documents than there are fragments after a partial index,
	// so clamp to both.
	if k > len(m.fragments) {
		k = len(m.fragments)
	}
	if c := m.store.Count(); k > c {
		k = c
	}
	if k < 1 {
		k = 1
	}
	return m.store.Query(ctx, capQueryText(text), k)
}

// rankedFragment pairs a retrieved result with its scores. baseScore is the
// unboosted hybrid similarity (cosine blended with keyword overlap); the
// MinSimilarity floor is applied to it. boostedScore additionally applies the
// project-source boost and is the sort key.
type rankedFragment struct {
	result     chromem.Result
	baseScore  float32
	boosted    float32
	boostedSrc bool
}

// rankFragments computes hybrid + boosted scores for each result and returns
// them sorted by boosted score (descending). Sorting by the boosted score means
// a project fragment can outrank a slightly-more-similar builtin; the floor
// (applied by callers on baseScore, before this boost) keeps that meaningful.
func (m *Manager) rankFragments(results []chromem.Result, query string) []rankedFragment {
	terms := queryTerms(query)
	ranked := make([]rankedFragment, 0, len(results))
	for _, r := range results {
		base := (1-keywordWeight)*r.Similarity + keywordWeight*keywordScore(terms, r.Content)
		boosted := base
		src := false
		if r.Metadata["source"] != "builtin" {
			boosted = base * projectBoost
			src = true
		}
		ranked = append(ranked, rankedFragment{result: r, baseScore: base, boosted: boosted, boostedSrc: src})
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].boosted > ranked[j].boosted })
	return ranked
}

// Query retrieves the most relevant fragments for a given prompt.
// Returns a formatted context string to prepend to the user message.
// Fragments returned by an earlier Query on this manager are skipped (they are
// already in the conversation history), near-duplicate fragments are collapsed
// to the highest-ranked copy, and adjacent chunks of the same source have their
// shared overlap region rendered only once.
func (m *Manager) Query(ctx context.Context, prompt string, topK int) string {
	if !m.enabled || m.store == nil {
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

	ranked := m.rankFragments(results, prompt)

	// Boost/threshold semantics: filter on the UNBOOSTED hybrid similarity first
	// so the MinSimilarity floor is a meaningful relevance gate, then boost + sort
	// (already done in rankFragments) only the survivors.
	survivors := ranked[:0:0]
	for _, rf := range ranked {
		if rf.baseScore >= m.config.MinSimilarity {
			survivors = append(survivors, rf)
		}
	}
	// Dedup before topK/cutoff so dropped fragments free slots for fresh
	// candidates from the queryK over-fetch.
	survivors = m.dropInjected(survivors)
	survivors = dropNearDuplicates(survivors)
	survivors = adaptiveCutoff(survivors, topK)

	if len(survivors) == 0 {
		return ""
	}

	// r.Content already begins with the "## <Section>" heading because embedText
	// embeds heading+content, so render it as-is (no doubling); renderContents
	// only trims duplicated overlap between adjacent chunks.
	parts := make([]string, 0, len(survivors)+1)
	parts = append(parts, contextInstruction)
	parts = append(parts, renderContents(survivors)...)
	m.markInjected(survivors)
	return strings.Join(parts, "\n\n")
}

// adaptiveCutoff trims a boost-sorted slice to at most topK fragments, stopping
// early once the score gap to the next fragment exceeds adaptiveGapRatio of the
// top score.
func adaptiveCutoff(ranked []rankedFragment, topK int) []rankedFragment {
	if len(ranked) == 0 {
		return ranked
	}
	top := ranked[0].boosted
	limit := len(ranked)
	if topK > 0 && topK < limit {
		limit = topK
	}
	out := ranked[:1]
	for i := 1; i < limit; i++ {
		if top > 0 && (ranked[i-1].boosted-ranked[i].boosted) > adaptiveGapRatio*top {
			break
		}
		out = ranked[:i+1]
	}
	return out
}

// Search performs a debug search and returns detailed results.
// Results include boosted scores to show effective ranking.
func (m *Manager) Search(ctx context.Context, query string, topK int) []SearchResult {
	if !m.enabled || m.store == nil {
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

	ranked := m.rankFragments(results, query)

	// Debug view: report the raw cosine similarity and the boosted hybrid score
	// so the effective ranking is visible. Not floor-filtered — this is a
	// diagnostic of what retrieval returned.
	searchResults := make([]SearchResult, 0, len(ranked))
	for _, rf := range ranked {
		section := rf.result.Metadata["section"]
		searchResults = append(searchResults, SearchResult{
			Section: section,
			Source:  rf.result.Metadata["source"],
			// Content is embedded as heading+content; Section is reported
			// separately, so strip the heading to avoid duplicating it.
			Content:      stripHeading(section, rf.result.Content),
			Similarity:   rf.result.Similarity,
			BoostedScore: rf.boosted,
			Boosted:      rf.boostedSrc,
		})
	}

	if len(searchResults) > topK {
		searchResults = searchResults[:topK]
	}

	return searchResults
}

// queryTerms tokenizes a query into a set of distinct, significant lowercase
// terms (short tokens and common stopwords dropped) for keyword scoring.
func queryTerms(query string) map[string]struct{} {
	terms := make(map[string]struct{})
	for _, w := range tokenize(query) {
		terms[w] = struct{}{}
	}
	return terms
}

// keywordScore is the fraction of the query's distinct significant terms that
// literally appear in the fragment text — a cheap, dependency-free lexical
// overlap signal in [0,1].
func keywordScore(terms map[string]struct{}, text string) float32 {
	if len(terms) == 0 {
		return 0
	}
	present := make(map[string]struct{}, len(terms))
	for _, w := range tokenize(text) {
		if _, ok := terms[w]; ok {
			present[w] = struct{}{}
		}
	}
	return float32(len(present)) / float32(len(terms))
}

// stopwords are common words excluded from keyword scoring so overlap reflects
// content terms rather than filler.
var stopwords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "you": {}, "your": {}, "with": {}, "that": {},
	"this": {}, "how": {}, "what": {}, "does": {}, "did": {}, "are": {}, "was": {},
	"can": {}, "will": {}, "should": {}, "would": {}, "have": {}, "has": {}, "not": {},
	"but": {}, "any": {}, "all": {}, "use": {}, "using": {}, "from": {}, "into": {},
	"when": {}, "where": {}, "which": {}, "who": {}, "why": {},
}

// tokenize lowercases text and splits it into significant terms: runs of letters
// and digits at least three characters long that are not stopwords.
func tokenize(text string) []string {
	var out []string
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		w := b.String()
		b.Reset()
		if len(w) < 3 {
			return
		}
		if _, ok := stopwords[w]; ok {
			return
		}
		out = append(out, w)
	}
	for _, r := range strings.ToLower(text) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// capQueryText prepares the prompt for embedding as a retrieval query: it strips
// fenced code blocks (which dilute the query vector) and truncates to
// maxQueryChars. Truncation prefers a whitespace boundary near the limit.
func capQueryText(prompt string) string {
	s := stripFencedCode(prompt)
	s = strings.TrimSpace(s)
	if len(s) <= maxQueryChars {
		return s
	}
	cut := s[:maxQueryChars]
	if idx := strings.LastIndexAny(cut, " \n\t"); idx > maxQueryChars/2 {
		cut = cut[:idx]
	}
	return strings.TrimSpace(cut)
}

// stripFencedCode removes ``` ... ``` fenced blocks from text. Unterminated
// fences drop everything from the opening fence onward.
func stripFencedCode(text string) string {
	if !strings.Contains(text, "```") {
		return text
	}
	parts := strings.Split(text, "```")
	// parts[0], parts[2], parts[4], ... are outside fences; odd indices are code.
	var b strings.Builder
	for i := 0; i < len(parts); i += 2 {
		b.WriteString(parts[i])
		if i+2 < len(parts) {
			b.WriteString(" ")
		}
	}
	return b.String()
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
	m.store = nil
	m.fragments = nil
	m.enabled = m.config.Enabled
	m.loadErr = nil
	m.mu.Unlock()

	// Fragment content may have changed on disk, so the injected-ID record no
	// longer describes what the model has seen; allow everything to be
	// re-injected.
	m.resetInjected()

	return m.Load(ctx, projectDir)
}

// Enabled returns whether RAG is currently enabled and functional.
func (m *Manager) Enabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.enabled && m.store != nil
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
		Functional:     m.enabled && m.store != nil,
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
