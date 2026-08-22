// Package memory provides a persistent, writable memory store for the agent.
//
// Unlike internal/rag (which loads read-only knowledge fragments at session
// start), memory is a writable store the model populates itself via tools
// (memory_remember / memory_recall / memory_update / memory_forget). Entries
// persist across sessions on disk and are recalled using vector similarity
// combined with importance and recency weighting.
//
// Storage uses chromem-go's persistent DB for vector embeddings/similarity
// search (reusing the same embedding model as RAG), plus a small JSON sidecar
// index holding per-entry metadata (kind, importance, timestamps, tags). The
// sidecar exists because chromem-go's Collection does not expose enumeration of
// all documents; we only need it for decay, status, and listing.
package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/philippgille/chromem-go"
	"github.com/undefinedopcode/ollama-acp/internal/embedstore"
)

// Kind classifies a memory entry and drives its decay behaviour.
type Kind string

const (
	// KindFact is a durable piece of knowledge: "the API gateway listens on :8080".
	// Facts do not decay.
	KindFact Kind = "fact"
	// KindPreference captures a user working preference: "prefers tabs over spaces".
	// Preferences do not decay.
	KindPreference Kind = "preference"
	// KindDecision records a decision and its rationale so future turns respect it.
	// Decisions do not decay.
	KindDecision Kind = "decision"
	// KindTask is transient state tied to ongoing work. Tasks decay quickly.
	KindTask Kind = "task"
	// KindEpisode is a short recap of a past interaction. Episodes decay slowly.
	KindEpisode Kind = "episode"
)

// Entry is a single memory record.
type Entry struct {
	ID           string    `json:"id"`
	Kind         Kind      `json:"kind"`
	Content      string    `json:"content"`
	Importance   float32   `json:"importance"` // 0.0–1.0
	CreatedAt    time.Time `json:"createdAt"`
	LastAccessed time.Time `json:"lastAccessed"`
	AccessCount  int       `json:"accessCount"`
	Origin       string    `json:"origin"` // sessionID that created it
	Tags         []string  `json:"tags"`
	// Similarity is only populated on Recall results; never persisted.
	Similarity float32 `json:"-"`
}

// storeMeta records the embedding backend that produced the on-disk vectors in
// the chromem collection. It is written to memory.meta.json alongside the
// memory.json index and used to detect a model or backend change on Open: when
// the configured model/backend no longer matches the stored one, the vectors
// are stale and must be re-embedded (see reEmbed). The model and backend are
// the primary keys; the URL is recorded for diagnostics but a URL-only change
// does not trigger a re-embed.
type storeMeta struct {
	EmbeddingModel   string `json:"embeddingModel,omitempty"`
	EmbeddingURL     string `json:"embeddingUrl,omitempty"`
	EmbeddingBackend string `json:"embeddingBackend,omitempty"`
}

// Config holds memory configuration.
type Config struct {
	Enabled          bool    `json:"enabled"`
	EmbeddingModel   string  `json:"embeddingModel"`
	EmbeddingURL     string  `json:"embeddingUrl"`
	EmbeddingBackend string  `json:"embeddingBackend"` // ollama|voyage|openai-compat; inherits RAG when empty
	EmbeddingAPIKey  string  `json:"embeddingApiKey"`  // cloud backend key; inherits RAG when empty
	AutoRecall       bool    `json:"autoRecall"`       // inject top memories before each chat call
	MaxResults       int     `json:"maxResults"`       // default k for recall
	MinSimilarity    float32 `json:"minSimilarity"`    // below this, results are dropped
	HalfLifeDays     float64 `json:"halfLifeDays"`     // recency decay for decaying kinds
	TaskHalfLifeDays float64 `json:"taskHalfLifeDays"` // faster decay for task entries
	DedupSimilarity  float32 `json:"dedupSimilarity"`  // remember nudge threshold
	MaxEntries       int     `json:"maxEntries"`       // soft cap; oldest low-importance pruned
}

// DefaultConfig returns sensible defaults for memory.
func DefaultConfig() Config {
	return Config{
		Enabled:          true,
		EmbeddingModel:   "nomic-embed-text",
		EmbeddingURL:     "http://localhost:11434/api", // chromem-go appends /embed
		AutoRecall:       false,
		MaxResults:       5,
		MinSimilarity:    0.35,
		HalfLifeDays:     14,
		TaskHalfLifeDays: 2,
		DedupSimilarity:  0.85,
		MaxEntries:       1000,
	}
}

// Manager handles persistent agent memory. It layers memory policy (decay,
// dedup, importance/recency ranking, the JSON metadata sidecar) over a shared
// embedstore.Store that owns the persistent vector DB, embedding backend, and
// model-aware task prefixes.
type Manager struct {
	config    Config
	store     *embedstore.Store
	index     map[string]*Entry // id -> entry (authoritative metadata)
	indexPath string            // JSON sidecar path
	metaPath  string            // model-marker sidecar path (memory.meta.json)
	stored    storeMeta         // model/URL the on-disk vectors were built with
	mu        sync.RWMutex
	enabled   bool
	loadErr   error

	// Access-stat persistence is throttled: pure recalls only bump in-memory
	// counters and the index is rewritten at most once per statsSaveInterval
	// (mutating operations always save, which also flushes pending stats).
	statsDirty    bool
	lastStatsSave time.Time

	// newEmbeddingFunc builds the base (un-prefixed) embedding func for a model
	// and URL. Defaults to Ollama (via embedstore); overridable in tests.
	newEmbeddingFunc func(model, url string) chromem.EmbeddingFunc
}

// NewManager creates a new memory manager.
func NewManager(config Config) *Manager {
	if config.EmbeddingURL == "" &&
		(embedstore.Backend(config.EmbeddingBackend) == embedstore.BackendOllama || config.EmbeddingBackend == "") {
		// Default the local Ollama endpoint only for the Ollama backend (or the
		// empty/unset default, which is also Ollama). Cloud backends resolve
		// their own base URL inside embedstore; pointing them at localhost:11434
		// would silently break embeddings (mirrors the RAG fix in config's
		// finalizeDefaults).
		config.EmbeddingURL = "http://localhost:11434/api"
	}
	return &Manager{
		config:  config,
		enabled: config.Enabled,
		index:   make(map[string]*Entry),
	}
}

// resolveDir returns the on-disk memory directory for a project dir: project
// scoped when one is given, otherwise a global home directory location.
func resolveDir(projectDir string) string {
	if projectDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.TempDir()
		}
		return filepath.Join(home, ".llamington", "memory")
	}
	return filepath.Join(projectDir, ".llamington", "memory")
}

// Process-wide registry of open managers, keyed by resolved memory dir.
var (
	sharedMu sync.Mutex
	shared   = make(map[string]*Manager)
)

// OpenShared returns the process-wide Manager for the directory projectDir
// resolves to, opening one on first use. Concurrent sessions in the same
// project must share a single Manager: each holds the authoritative index in
// memory and persists it with whole-file rewrites, so two independent
// instances over the same dir would silently drop each other's writes
// (last-write-wins). The first opener's config wins for the lifetime of the
// process. Shared managers are never shut down; Close() on one only flushes
// pending state, so per-session Close calls are safe.
func OpenShared(ctx context.Context, cfg Config, projectDir string) *Manager {
	dir := resolveDir(projectDir)
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if m, ok := shared[dir]; ok {
		return m
	}
	m := NewManager(cfg)
	if err := m.Open(ctx, projectDir); err != nil {
		// Open soft-disables on failure and returns nil today; guard anyway.
		slog.Warn("memory: open failed", "dir", dir, "error", err)
	}
	shared[dir] = m
	return m
}

// Open initializes the persistent DB and loads the metadata index from disk.
// projectDir scopes memory to .llamington/memory/; global memory lives under
// ~/.llamington/memory/. Most callers should prefer OpenShared so concurrent
// sessions over the same directory share one index.
func (m *Manager) Open(ctx context.Context, projectDir string) error {
	if !m.enabled {
		return nil
	}

	dir := resolveDir(projectDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.loadErr = fmt.Errorf("create memory dir: %w", err)
		m.enabled = false
		slog.Warn("memory disabled: cannot create dir", "error", m.loadErr)
		return nil // Don't fail session creation
	}

	// Open the persistent vector store. embedstore builds the model-aware
	// document/query task prefixes (RAG-1): documents are embedded with the
	// document prefix and recall queries with the query prefix, so nomic-style
	// models get their correct search_document:/search_query: prefixes here too.
	store, err := embedstore.Open(embedstore.Options{
		Model:            m.config.EmbeddingModel,
		URL:              m.config.EmbeddingURL,
		Backend:          embedstore.Backend(m.config.EmbeddingBackend),
		APIKey:           m.config.EmbeddingAPIKey,
		Collection:       "memory",
		Persistent:       true,
		Path:             filepath.Join(dir, "chromem"),
		NewEmbeddingFunc: m.newEmbeddingFunc,
	})
	if err != nil {
		m.loadErr = fmt.Errorf("create collection: %w", err)
		m.enabled = false
		slog.Warn("memory disabled: persistent DB failed", "error", m.loadErr)
		return nil
	}
	m.store = store

	// Load the metadata sidecar.
	m.indexPath = filepath.Join(dir, "memory.json")
	m.metaPath = filepath.Join(dir, "memory.meta.json")
	if err := m.loadIndex(); err != nil {
		// A missing/corrupt index is non-fatal: start empty. Vector docs left
		// over from a previous run are harmless dead weight (they'll be matched
		// by Recall but yield no metadata and be skipped).
		slog.Warn("memory: failed to load index, starting empty", "error", err)
		m.index = make(map[string]*Entry)
	}
	m.loadMeta()

	// Auto-migrate: when the on-disk vectors were built with a different
	// embedding model or backend than the one now configured, the vectors are
	// stale (a different vector space, possibly different dimensions) and
	// recall is broken until they are re-embedded. Rebuild them under the
	// current model/backend. An empty stored marker means it predates this
	// check (or the store was created before markers existed): if there are
	// entries, migrate them and stamp the marker; an empty store just needs
	// its marker stamped.
	storedModel := m.stored.EmbeddingModel
	if storedModel == "" && len(m.index) == 0 {
		m.stored = storeMeta{
			EmbeddingModel:   m.config.EmbeddingModel,
			EmbeddingURL:     m.config.EmbeddingURL,
			EmbeddingBackend: m.config.EmbeddingBackend,
		}
		if err := m.saveMeta(); err != nil {
			slog.Warn("memory: failed to persist model marker", "error", err)
		}
	} else if m.storedNeedsReembed() {
		slog.Info("memory: embedding model/backend changed, re-embedding",
			"storedModel", storedModel, "configuredModel", m.config.EmbeddingModel,
			"storedBackend", m.stored.EmbeddingBackend, "configuredBackend", m.config.EmbeddingBackend,
			"entries", len(m.index))
		m.mu.Lock()
		n, err := m.reEmbed(ctx)
		m.mu.Unlock()
		if err != nil {
			// Non-fatal: recall will be poor until a manual /memory reembed,
			// but the session still works.
			slog.Warn("memory: re-embed failed; recall may be stale until /memory reembed",
				"reembedded", n, "error", err)
		} else {
			slog.Info("memory: re-embed complete", "entries", n)
		}
	}

	slog.Debug("memory opened", "entries", len(m.index), "dir", dir)
	return nil
}

// storedNeedsReembed reports whether the on-disk vectors were built with a
// different model or backend than the one now configured, and so must be
// re-embedded before recall is trustworthy. The URL is intentionally ignored:
// a URL-only change (e.g. pointing at a different Ollama host running the same
// model) does not invalidate the vector space.
func (m *Manager) storedNeedsReembed() bool {
	if m.stored.EmbeddingModel != m.config.EmbeddingModel {
		return true
	}
	// Treat empty backend as Ollama on both sides so a marker written before
	// backends existed matches an explicit "ollama" config.
	return normalizeBackendString(m.stored.EmbeddingBackend) !=
		normalizeBackendString(m.config.EmbeddingBackend)
}

// normalizeBackendString lowercases and trims a backend string, folding "" to
// "ollama" so an unset backend compares equal to an explicit Ollama one.
func normalizeBackendString(b string) string {
	b = strings.ToLower(strings.TrimSpace(b))
	if b == "" {
		return "ollama"
	}
	return b
}

// loadIndex reads the JSON sidecar into m.index.
func (m *Manager) loadIndex() error {
	data, err := os.ReadFile(m.indexPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var entries []*Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return err
	}
	m.index = make(map[string]*Entry, len(entries))
	for _, e := range entries {
		m.index[e.ID] = e
	}
	return nil
}

// saveIndex writes the metadata sidecar atomically.
func (m *Manager) saveIndex() error {
	if m.indexPath == "" {
		return nil
	}
	entries := make([]*Entry, 0, len(m.index))
	for _, e := range m.index {
		entries = append(entries, e)
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.indexPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.indexPath); err != nil {
		return err
	}
	// Any successful save writes the full index, so pending access stats are
	// flushed as a side effect.
	m.statsDirty = false
	m.lastStatsSave = time.Now()
	return nil
}

// loadMeta reads the model-marker sidecar. A missing file (e.g. a store from
// before this field existed) leaves stored empty; the caller may treat that as
// "unknown" and stamp the current model on the next save.
func (m *Manager) loadMeta() {
	if m.metaPath == "" {
		return
	}
	data, err := os.ReadFile(m.metaPath)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("memory: failed to read model marker, assuming unknown", "error", err)
		}
		return
	}
	var meta storeMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		slog.Warn("memory: corrupt model marker, assuming unknown", "error", err)
		return
	}
	m.stored = meta
}

// saveMeta writes the model-marker sidecar atomically, recording the backend
// that produced the on-disk vectors.
func (m *Manager) saveMeta() error {
	if m.metaPath == "" {
		return nil
	}
	data, err := json.MarshalIndent(m.stored, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.metaPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.metaPath)
}

// RememberArgs holds parameters for a write.
type RememberArgs struct {
	Kind       Kind
	Content    string
	Importance float32
	Tags       []string
	Origin     string
}

// Remember stores a new memory entry. Before writing, it checks for a
// near-duplicate via Recall; if one is found whose similarity meets
// DedupSimilarity, the existing entry is returned as a nudge instead of
// creating a duplicate. Returns the resulting entry and whether it was newly
// created (created=true) or an existing match was found (created=false).
func (m *Manager) Remember(ctx context.Context, args RememberArgs) (*Entry, bool, error) {
	if !m.enabled || m.store == nil {
		return nil, false, fmt.Errorf("memory not enabled")
	}
	args.Content = strings.TrimSpace(args.Content)
	if args.Content == "" {
		return nil, false, fmt.Errorf("content is required")
	}
	if args.Importance < 0 {
		args.Importance = 0
	} else if args.Importance > 1 {
		args.Importance = 1
	}
	args.Kind = normalizeKind(args.Kind)

	m.mu.Lock()
	defer m.mu.Unlock()

	// Dedup: search for a near-duplicate among existing entries. Compare raw
	// cosine similarity, not the blended rank score — the score discounts by
	// importance and recency, so an identical string stored at importance 0.5
	// would otherwise never reach the threshold. Scan a few candidates because
	// the blended ordering can rank an important-but-less-similar entry above
	// the true near-duplicate.
	for _, h := range m.searchLocked(ctx, args.Content, 5, Filter{}) {
		if h.similarity >= m.config.DedupSimilarity {
			slog.Debug("memory: dedup nudge", "existing", h.entry.ID, "sim", h.similarity)
			// Fold the new call's metadata into the existing entry rather than
			// dropping it: union the tags and keep the higher importance.
			e := h.entry
			changed := false
			for _, t := range args.Tags {
				if !slices.Contains(e.Tags, t) {
					e.Tags = append(e.Tags, t)
					changed = true
				}
			}
			if args.Importance > e.Importance {
				e.Importance = args.Importance
				changed = true
			}
			if changed {
				if err := m.saveIndex(); err != nil {
					slog.Warn("memory: failed to persist index", "error", err)
				}
			}
			cp := *e
			cp.Similarity = h.similarity
			return &cp, false, nil
		}
	}

	id := newID(args.Content, args.Kind)
	doc := chromem.Document{
		ID:      id,
		Content: args.Content,
		Metadata: map[string]string{
			"kind":   string(args.Kind),
			"origin": args.Origin,
		},
	}
	if err := m.store.AddDocument(ctx, doc); err != nil {
		return nil, false, fmt.Errorf("add document: %w", err)
	}

	now := time.Now().UTC()
	entry := &Entry{
		ID:           id,
		Kind:         args.Kind,
		Content:      args.Content,
		Importance:   args.Importance,
		CreatedAt:    now,
		LastAccessed: now,
		AccessCount:  0,
		Origin:       args.Origin,
		Tags:         args.Tags,
	}
	m.index[id] = entry

	m.pruneLocked()
	if err := m.saveIndex(); err != nil {
		slog.Warn("memory: failed to persist index", "error", err)
	}
	return entry, true, nil
}

// Filter narrows recall and list results by entry metadata.
type Filter struct {
	Kind Kind     // empty = all kinds
	Tags []string // non-empty = entry must carry at least one listed tag
}

func (f Filter) matches(e *Entry) bool {
	if f.Kind != "" && e.Kind != f.Kind {
		return false
	}
	if len(f.Tags) == 0 {
		return true
	}
	for _, want := range f.Tags {
		if slices.Contains(e.Tags, want) {
			return true
		}
	}
	return false
}

// Recall returns the top-k entries relevant to query, ranked by combined
// similarity, importance, and recency. Access metadata is updated for returned
// entries (and persisted lazily). The returned entries are copies; Similarity
// holds the raw cosine similarity from the vector store.
func (m *Manager) Recall(ctx context.Context, query string, k int) []*Entry {
	return m.RecallFiltered(ctx, query, k, Filter{})
}

// RecallFiltered is Recall restricted to entries matching the filter.
func (m *Manager) RecallFiltered(ctx context.Context, query string, k int, filter Filter) []*Entry {
	if !m.enabled || m.store == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	ranked := m.searchLocked(ctx, query, k, filter)
	if len(ranked) == 0 {
		return nil
	}
	now := time.Now()
	out := make([]*Entry, 0, len(ranked))
	for _, s := range ranked {
		s.entry.LastAccessed = now
		s.entry.AccessCount++
		cp := *s.entry
		cp.Similarity = s.similarity
		out = append(out, &cp)
	}
	// Access stats are the only change here; don't rewrite the whole index on
	// every query. They persist on the next mutation, the next interval tick,
	// or Close().
	m.statsDirty = true
	if time.Since(m.lastStatsSave) >= statsSaveInterval {
		if err := m.saveIndex(); err != nil {
			slog.Debug("memory: failed to persist access stats", "error", err)
		}
	}
	return out
}

// statsSaveInterval bounds how often pure recalls may rewrite the index just
// to persist access statistics.
const statsSaveInterval = time.Minute

// scored pairs an index entry with its raw vector similarity and the blended
// rank score used for ordering.
type scored struct {
	entry      *Entry
	similarity float32
	score      float32
}

// searchLocked queries the vector store and returns up to k entries ordered by
// blended score, filtered by MinSimilarity and the metadata filter. It has no
// side effects: access stats are untouched and nothing is persisted. Assumes
// the lock is held.
func (m *Manager) searchLocked(ctx context.Context, query string, k int, filter Filter) []scored {
	if k <= 0 {
		k = m.config.MaxResults
	}
	if k <= 0 {
		k = 5
	}
	if strings.TrimSpace(query) == "" {
		return nil
	}

	// Over-fetch to leave room for recency/importance re-ranking and filtered-out
	// results whose metadata is missing (orphaned vectors from a lost index).
	queryK := k * 4
	if queryK < 10 {
		queryK = 10
	}
	// A metadata filter discards an unknowable fraction of hits, so rank the
	// whole collection rather than risk dropping matches past the over-fetch
	// window (bounded by MaxEntries; a full cosine scan at that size is cheap).
	if filter.Kind != "" || len(filter.Tags) > 0 {
		queryK = m.store.Count()
	}
	// chromem-go requires nResults <= the number of documents in the collection,
	// otherwise Query returns an error. Cap to the live document count (and at
	// least 1 so an empty collection still yields a clean "no hits").
	if n := m.store.Count(); n > 0 && queryK > n {
		queryK = n
	}
	if queryK <= 0 {
		return nil
	}

	results, err := m.store.Query(ctx, query, queryK)
	if err != nil {
		slog.Debug("memory query failed", "error", err)
		return nil
	}

	var ranked []scored
	now := time.Now()
	for _, r := range results {
		entry, ok := m.index[r.ID]
		if !ok {
			// Orphaned vector (index lost/rebuilt). Skip; it carries no metadata.
			continue
		}
		if r.Similarity < m.config.MinSimilarity {
			continue
		}
		if !filter.matches(entry) {
			continue
		}
		ranked = append(ranked, scored{
			entry:      entry,
			similarity: r.Similarity,
			score:      m.rank(r.Similarity, entry, now),
		})
	}
	sort.Slice(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
	if len(ranked) > k {
		ranked = ranked[:k]
	}
	return ranked
}

// rank combines similarity, importance, and recency into a single score.
// Recency decay only applies to decaying kinds (tasks, episodes); facts,
// preferences, and decisions are timeless.
func (m *Manager) rank(similarity float32, e *Entry, now time.Time) float32 {
	// Importance contributes up to 40% of the score.
	score := similarity * (0.6 + 0.4*e.Importance)
	return score * float32(m.decayFactor(e, now))
}

// decayFactor returns the age-based decay multiplier for an entry: 1.0 for
// non-decaying kinds (facts, preferences, decisions), exp(-ln2·age/halfLife)
// for tasks and episodes. Half-lives come from config (TaskHalfLifeDays and
// HalfLifeDays respectively), with defaults of 2 and 14 days.
func (m *Manager) decayFactor(e *Entry, now time.Time) float64 {
	var halfLifeDays float64
	switch e.Kind {
	case KindTask:
		halfLifeDays = halfLifeOrDefault(m.config.TaskHalfLifeDays, 2)
	case KindEpisode:
		halfLifeDays = halfLifeOrDefault(m.config.HalfLifeDays, 14)
	default:
		return 1
	}
	days := now.Sub(e.CreatedAt).Hours() / 24
	if days < 0 {
		days = 0
	}
	return math.Exp(-math.Ln2 / halfLifeDays * days)
}

// Update modifies an existing entry's content and importance, re-embedding it.
func (m *Manager) Update(ctx context.Context, id string, content string, importance *float32) (*Entry, error) {
	if !m.enabled || m.store == nil {
		return nil, fmt.Errorf("memory not enabled")
	}
	content = strings.TrimSpace(content)
	m.mu.Lock()
	defer m.mu.Unlock()

	entry, ok := m.index[id]
	if !ok {
		return nil, fmt.Errorf("no memory with id %s", id)
	}

	newContent := entry.Content
	if content != "" {
		newContent = content
	}
	newImp := entry.Importance
	if importance != nil {
		v := *importance
		if v < 0 {
			v = 0
		} else if v > 1 {
			v = 1
		}
		newImp = v
	}

	// Re-embed: delete the old document and add the new one (chromem-go has no
	// in-place update). Keep the same ID so references stay stable.
	if content != "" && content != entry.Content {
		if err := m.store.Delete(ctx, id); err != nil {
			slog.Debug("memory: delete on update failed", "error", err)
		}
		doc := chromem.Document{
			ID:      id,
			Content: newContent,
			Metadata: map[string]string{
				"kind":   string(entry.Kind),
				"origin": entry.Origin,
			},
		}
		if err := m.store.AddDocument(ctx, doc); err != nil {
			// Restore the old vector (best effort) so the entry doesn't become
			// permanently unrecallable — the delete above already succeeded.
			doc.Content = entry.Content
			if rerr := m.store.AddDocument(ctx, doc); rerr != nil {
				slog.Warn("memory: entry left without vector after failed update", "id", id, "error", rerr)
			}
			return nil, fmt.Errorf("re-add on update: %w", err)
		}
	}

	entry.Content = newContent
	entry.Importance = newImp
	if err := m.saveIndex(); err != nil {
		slog.Warn("memory: failed to persist index", "error", err)
	}
	return entry, nil
}

// Forget permanently deletes an entry by ID.
func (m *Manager) Forget(ctx context.Context, id string) error {
	if !m.enabled || m.store == nil {
		return fmt.Errorf("memory not enabled")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.index[id]; !ok {
		return fmt.Errorf("no memory with id %s", id)
	}
	delete(m.index, id)
	if err := m.store.Delete(ctx, id); err != nil {
		slog.Debug("memory: delete vector failed", "error", err)
	}
	return m.saveIndex()
}

// ReEmbed re-embeds every entry under the currently configured embedding model
// and returns the count. It is the manual entry point for the /memory reembed
// slash command; the automatic path runs during Open via reEmbed instead.
func (m *Manager) ReEmbed(ctx context.Context) (int, error) {
	if !m.enabled || m.store == nil {
		return 0, fmt.Errorf("memory not enabled")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reEmbed(ctx)
}

// reEmbed re-embeds every entry in the index under the store's current
// embedding model. It is used to migrate vectors after the configured
// embedding model changes: the store was opened with the new model, so the
// collection's baked-in embedding func is the new model's document-prefix func.
// Re-adding each document with content (and no precomputed embedding) makes
// chromem re-embed via that func, overwriting the stale vector under the same
// ID. Content and metadata are unchanged.
//
// The caller must hold m.mu (or call this under the lock). It stamps m.stored
// to the current model and persists the marker on success. Returns the number
// of entries re-embedded. A failure mid-way leaves the successfully re-embedded
// vectors in place and returns the error; m.stored is not updated.
func (m *Manager) reEmbed(ctx context.Context) (int, error) {
	if !m.enabled || m.store == nil {
		return 0, fmt.Errorf("memory not enabled")
	}
	count := 0
	for id, e := range m.index {
		doc := chromem.Document{
			ID:      id,
			Content: e.Content,
			Metadata: map[string]string{
				"kind":   string(e.Kind),
				"origin": e.Origin,
			},
		}
		if err := m.store.AddDocument(ctx, doc); err != nil {
			return count, fmt.Errorf("re-embed %s: %w", id, err)
		}
		count++
	}
	m.stored = storeMeta{
		EmbeddingModel:   m.config.EmbeddingModel,
		EmbeddingURL:     m.config.EmbeddingURL,
		EmbeddingBackend: m.config.EmbeddingBackend,
	}
	if err := m.saveMeta(); err != nil {
		slog.Warn("memory: failed to persist model marker after re-embed", "error", err)
	}
	return count, nil
}

// List returns all entries (a snapshot copy), ordered by created-at descending.
func (m *Manager) List() []*Entry {
	return m.ListFiltered(Filter{}, 0)
}

// ListFiltered returns entries matching the filter (snapshot copies), newest
// first, capped at limit when limit > 0.
func (m *Manager) ListFiltered(filter Filter, limit int) []*Entry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Entry, 0, len(m.index))
	for _, e := range m.index {
		if !filter.matches(e) {
			continue
		}
		cp := *e
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Decay prunes decaying-kind entries whose age-discounted importance has
// fallen below a floor. Facts, preferences, and decisions are immune. Stored
// importance is never mutated — the decay factor is applied virtually here and
// at recall time by rank() — so repeated calls are idempotent for a given age
// rather than compounding. Safe to call periodically (e.g. on session start)
// or via a dedicated slash command.
func (m *Manager) Decay(ctx context.Context) (int, error) {
	if !m.enabled {
		return 0, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	removed := 0
	for id, e := range m.index {
		factor := m.decayFactor(e, now)
		if factor >= 1 {
			continue
		}
		if e.Importance*float32(factor) < 0.02 {
			delete(m.index, id)
			if err := m.store.Delete(ctx, id); err != nil {
				slog.Debug("memory: decay delete failed", "id", id, "error", err)
			}
			removed++
		}
	}
	if removed > 0 {
		if err := m.saveIndex(); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// pruneLocked drops the oldest low-importance entries when exceeding MaxEntries.
func (m *Manager) pruneLocked() {
	if m.config.MaxEntries <= 0 || len(m.index) <= m.config.MaxEntries {
		return
	}
	overflow := len(m.index) - m.config.MaxEntries
	// Find the lowest-importance, oldest entries to evict.
	type cand struct {
		id  string
		e   *Entry
		key float64 // lower = evict sooner
	}
	cands := make([]cand, 0, len(m.index))
	for id, e := range m.index {
		// key = importance weighted heavily, then recency. Lower key => evict.
		ageDays := time.Since(e.CreatedAt).Hours() / 24
		cands = append(cands, cand{id, e, float64(e.Importance) - ageDays/365.0})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].key < cands[j].key })
	ctx := context.Background()
	for i := 0; i < overflow && i < len(cands); i++ {
		delete(m.index, cands[i].id)
		if err := m.store.Delete(ctx, cands[i].id); err != nil {
			slog.Debug("memory: prune delete failed", "id", cands[i].id, "error", err)
		}
	}
}

// Enabled reports whether memory is currently enabled and functional.
func (m *Manager) Enabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.enabled && m.store != nil
}

// Status returns status information for display.
func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := Status{
		Enabled:        m.config.Enabled,
		Functional:     m.enabled && m.store != nil,
		EmbeddingModel: m.config.EmbeddingModel,
		EmbeddingURL:   m.config.EmbeddingURL,
		StoredModel:    m.stored.EmbeddingModel,
		AutoRecall:     m.config.AutoRecall,
		EntryCount:     len(m.index),
		MaxResults:     m.config.MaxResults,
		MinSimilarity:  m.config.MinSimilarity,
		HalfLifeDays:   m.config.HalfLifeDays,
		MaxEntries:     m.config.MaxEntries,
	}
	if m.loadErr != nil {
		s.Error = m.loadErr.Error()
	}
	return s
}

// Status contains memory status information.
type Status struct {
	Enabled        bool
	Functional     bool
	EmbeddingModel string
	EmbeddingURL   string
	// StoredModel is the embedding model that produced the on-disk vectors. It
	// is empty when the marker is absent (pre-existing store) or matches
	// EmbeddingModel when the store is up to date. A mismatch means the vectors
	// are stale and a re-embed is pending or was attempted.
	StoredModel   string
	AutoRecall    bool
	EntryCount    int
	MaxResults    int
	MinSimilarity float32
	HalfLifeDays  float64
	MaxEntries    int
	Error         string
}

// FormatStatus returns a human-readable status string.
func (s Status) FormatStatus() string {
	var sb strings.Builder
	if !s.Enabled {
		sb.WriteString("Memory: disabled in config\n")
		return sb.String()
	}
	if !s.Functional {
		sb.WriteString("Memory: not functional\n")
		if s.Error != "" {
			sb.WriteString(fmt.Sprintf("Error: %s\n", s.Error))
		}
		return sb.String()
	}
	sb.WriteString("Memory: enabled\n")
	sb.WriteString(fmt.Sprintf("Embedding model: %s\n", s.EmbeddingModel))
	if s.StoredModel != "" && s.StoredModel != s.EmbeddingModel {
		sb.WriteString(fmt.Sprintf("Stored model: %s (stale — re-embed pending)\n", s.StoredModel))
	} else if s.StoredModel != "" {
		sb.WriteString(fmt.Sprintf("Stored model: %s\n", s.StoredModel))
	}
	sb.WriteString(fmt.Sprintf("Entries: %d\n", s.EntryCount))
	sb.WriteString(fmt.Sprintf("Max per recall: %d\n", s.MaxResults))
	sb.WriteString(fmt.Sprintf("Min similarity: %.2f\n", s.MinSimilarity))
	sb.WriteString(fmt.Sprintf("Half-life (days): %.1f\n", s.HalfLifeDays))
	sb.WriteString(fmt.Sprintf("Soft cap: %d\n", s.MaxEntries))
	sb.WriteString(fmt.Sprintf("Auto-recall: %v", s.AutoRecall))
	return sb.String()
}

// FormatEntries renders a list of entries as a compact, model-friendly string.
// Each line carries the entry's id so the model can target it with
// memory_update / memory_forget.
func FormatEntries(entries []*Entry) string {
	if len(entries) == 0 {
		return "No memories."
	}
	var sb strings.Builder
	for i, e := range entries {
		tags := ""
		if len(e.Tags) > 0 {
			tags = " [" + strings.Join(e.Tags, ", ") + "]"
		}
		sb.WriteString(fmt.Sprintf("%d. [%s] (id=%s) %s%s\n", i+1, e.Kind, e.ID, e.Content, tags))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// FormatEntriesVerbose renders entries with the bookkeeping fields (importance,
// created date, access count) that help the model audit and curate the store.
// Used by memory_list; recall output stays compact via FormatEntries.
func FormatEntriesVerbose(entries []*Entry) string {
	if len(entries) == 0 {
		return "No memories."
	}
	var sb strings.Builder
	for i, e := range entries {
		tags := ""
		if len(e.Tags) > 0 {
			tags = " [" + strings.Join(e.Tags, ", ") + "]"
		}
		sb.WriteString(fmt.Sprintf("%d. [%s] (id=%s, importance=%.2f, created=%s, recalled=%dx)%s\n   %s\n",
			i+1, e.Kind, e.ID, e.Importance, e.CreatedAt.Format("2006-01-02"), e.AccessCount, tags, e.Content))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// newID derives a stable, content-addressed ID for an entry.
func newID(content string, kind Kind) string {
	h := sha256.Sum256([]byte(string(kind) + "\x00" + content))
	return hex.EncodeToString(h[:8])
}

// normalizeKind maps an empty or unrecognized kind to KindFact. The tool
// schema constrains the model to the known enum, but direct callers (and older
// stores) can carry arbitrary strings; folding them to fact keeps decay and
// display behaviour predictable.
func normalizeKind(k Kind) Kind {
	switch k {
	case KindFact, KindPreference, KindDecision, KindTask, KindEpisode:
		return k
	case "":
		return KindFact
	default:
		slog.Warn("memory: unknown kind, storing as fact", "kind", k)
		return KindFact
	}
}

func halfLifeOrDefault(cfg, def float64) float64 {
	if cfg > 0 {
		return cfg
	}
	return def
}

// Close flushes pending access stats to the index. The persistent vector DB is
// flushed per-write. Close does not shut the Manager down — shared managers
// (OpenShared) are closed by every session that used them, and must keep
// serving the others.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.statsDirty || m.indexPath == "" {
		return nil
	}
	return m.saveIndex()
}
