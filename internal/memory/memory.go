// Package memory provides a persistent, writable memory store for the agent.
//
// Unlike internal/rag (which loads read-only knowledge fragments at session
// start), memory is a writable store the model populates itself via tools
// (memory.remember / memory.recall / memory.update / memory.forget). Entries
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

// Config holds memory configuration.
type Config struct {
	Enabled          bool    `json:"enabled"`
	EmbeddingModel   string  `json:"embeddingModel"`
	EmbeddingURL     string  `json:"embeddingUrl"`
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
	mu        sync.RWMutex
	enabled   bool
	loadErr   error

	// newEmbeddingFunc builds the base (un-prefixed) embedding func for a model
	// and URL. Defaults to Ollama (via embedstore); overridable in tests.
	newEmbeddingFunc func(model, url string) chromem.EmbeddingFunc
}

// NewManager creates a new memory manager.
func NewManager(config Config) *Manager {
	if config.EmbeddingURL == "" {
		config.EmbeddingURL = "http://localhost:11434/api"
	}
	return &Manager{
		config:  config,
		enabled: config.Enabled,
		index:   make(map[string]*Entry),
	}
}

// Open initializes the persistent DB and loads the metadata index from disk.
// projectDir scopes memory to .llamington/memory/; global memory lives under
// ~/.llamington/memory/.
func (m *Manager) Open(ctx context.Context, projectDir string) error {
	if !m.enabled {
		return nil
	}

	// Resolve the on-disk directory. Prefer project-scoped memory; fall back to
	// a global home directory location when no project dir is provided.
	dir := projectDir
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.TempDir()
		}
		dir = filepath.Join(home, ".llamington", "memory")
	} else {
		dir = filepath.Join(dir, ".llamington", "memory")
	}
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
	if err := m.loadIndex(); err != nil {
		// A missing/corrupt index is non-fatal: start empty. Vector docs left
		// over from a previous run are harmless dead weight (they'll be matched
		// by Recall but yield no metadata and be skipped).
		slog.Warn("memory: failed to load index, starting empty", "error", err)
		m.index = make(map[string]*Entry)
	}

	slog.Debug("memory opened", "entries", len(m.index), "dir", dir)
	return nil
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
	return os.Rename(tmp, m.indexPath)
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
	if args.Kind == "" {
		args.Kind = KindFact
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Dedup: search for a near-duplicate among existing entries.
	if hits := m.queryLocked(ctx, args.Content, 1); len(hits) > 0 {
		if hits[0].Similarity >= m.config.DedupSimilarity {
			slog.Debug("memory: dedup nudge", "existing", hits[0].ID, "sim", hits[0].Similarity)
			return hits[0], false, nil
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

// Recall returns the top-k entries relevant to query, ranked by combined
// similarity, importance, and recency. Access metadata is updated for returned
// entries (and persisted lazily).
func (m *Manager) Recall(ctx context.Context, query string, k int) []*Entry {
	if !m.enabled || m.store == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.queryLocked(ctx, query, k)
}

// queryLocked performs a recall assuming the write lock is held.
func (m *Manager) queryLocked(ctx context.Context, query string, k int) []*Entry {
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

	type scored struct {
		entry *Entry
		score float32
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
		ranked = append(ranked, scored{
			entry: entry,
			score: m.rank(r.Similarity, entry, now),
		})
	}

	// Sort by combined score descending.
	for i := 0; i < len(ranked)-1; i++ {
		for j := i + 1; j < len(ranked); j++ {
			if ranked[j].score > ranked[i].score {
				ranked[i], ranked[j] = ranked[j], ranked[i]
			}
		}
	}

	out := make([]*Entry, 0, k)
	touched := false
	for i, s := range ranked {
		if i >= k {
			break
		}
		e := s.entry
		// Populate the ephemeral similarity for callers and bump access stats.
		e.Similarity = s.score
		e.LastAccessed = now
		e.AccessCount++
		out = append(out, e)
		touched = true
	}
	if touched {
		if err := m.saveIndex(); err != nil {
			slog.Debug("memory: failed to persist access stats", "error", err)
		}
	}
	return out
}

// rank combines similarity, importance, and recency into a single score.
// Recency decay only applies to decaying kinds (tasks, episodes); facts,
// preferences, and decisions are timeless.
func (m *Manager) rank(similarity float32, e *Entry, now time.Time) float32 {
	// Importance contributes up to 40% of the score.
	score := similarity * (0.6 + 0.4*e.Importance)

	var halfLifeDays float64
	switch e.Kind {
	case KindTask:
		halfLifeDays = taskHalfLifeOrConfig(m.config.TaskHalfLifeDays)
	case KindEpisode:
		halfLifeDays = 14.0
	default:
		return score
	}
	if halfLifeDays <= 0 {
		return score
	}
	days := now.Sub(e.CreatedAt).Hours() / 24
	if days < 0 {
		days = 0
	}
	lambda := math.Ln2 / halfLifeDays
	factor := math.Exp(-lambda * days)
	return score * float32(factor)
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

// List returns all entries (a snapshot copy), ordered by created-at descending.
func (m *Manager) List() []*Entry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Entry, 0, len(m.index))
	for _, e := range m.index {
		copy := *e
		out = append(out, &copy)
	}
	// Newest first.
	for i := 0; i < len(out)-1; i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].CreatedAt.After(out[i].CreatedAt) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// Decay applies importance decay to decaying-kind entries based on age, and
// prunes entries below a floor. Facts, preferences, and decisions are immune.
// This is intended to be called periodically (e.g. on session start) or via a
// dedicated slash command.
func (m *Manager) Decay(ctx context.Context) (int, error) {
	if !m.enabled {
		return 0, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	removed := 0
	for id, e := range m.index {
		var halfLifeDays float64
		switch e.Kind {
		case KindTask:
			halfLifeDays = taskHalfLifeOrConfig(m.config.TaskHalfLifeDays)
		case KindEpisode:
			halfLifeDays = 14.0
		default:
			continue
		}
		days := now.Sub(e.CreatedAt).Hours() / 24
		if days < 0 {
			days = 0
		}
		lambda := math.Ln2 / halfLifeDays
		factor := math.Exp(-lambda * days)
		e.Importance = e.Importance * float32(factor)
		if e.Importance < 0.02 {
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
	for i := 0; i < len(cands)-1; i++ {
		for j := i + 1; j < len(cands); j++ {
			if cands[j].key < cands[i].key {
				cands[i], cands[j] = cands[j], cands[i]
			}
		}
	}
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
	AutoRecall     bool
	EntryCount     int
	MaxResults     int
	MinSimilarity  float32
	HalfLifeDays   float64
	MaxEntries     int
	Error          string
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
	sb.WriteString(fmt.Sprintf("Entries: %d\n", s.EntryCount))
	sb.WriteString(fmt.Sprintf("Max per recall: %d\n", s.MaxResults))
	sb.WriteString(fmt.Sprintf("Min similarity: %.2f\n", s.MinSimilarity))
	sb.WriteString(fmt.Sprintf("Half-life (days): %.1f\n", s.HalfLifeDays))
	sb.WriteString(fmt.Sprintf("Soft cap: %d\n", s.MaxEntries))
	sb.WriteString(fmt.Sprintf("Auto-recall: %v", s.AutoRecall))
	return sb.String()
}

// FormatEntries renders a list of entries as a compact, model-friendly string.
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
		sb.WriteString(fmt.Sprintf("%d. [%s] %s%s\n", i+1, e.Kind, e.Content, tags))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// newID derives a stable, content-addressed ID for an entry.
func newID(content string, kind Kind) string {
	h := sha256.Sum256([]byte(string(kind) + "\x00" + content))
	return hex.EncodeToString(h[:8])
}

func taskHalfLifeOrConfig(cfg float64) float64 {
	if cfg > 0 {
		return cfg
	}
	return 2.0
}

// Close flushes any pending state. Persistent DB is flushed per-write, so this
// is mostly a no-op for now.
func (m *Manager) Close() error {
	return nil
}
