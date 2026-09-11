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
	"errors"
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

// InheritEmbedding fills the embedding endpoint, model, backend and API key
// from a RAG configuration where the memory config leaves them empty, so a
// single embedding service serves both unless memory overrides it. Every
// opener of a shared store must resolve its config the same way, or the first
// opener's settings silently win for the rest of the process.
func (c Config) InheritEmbedding(url, model, backend, apiKey string) Config {
	if c.EmbeddingURL == "" && url != "" {
		c.EmbeddingURL = url
	}
	if c.EmbeddingModel == "" && model != "" {
		c.EmbeddingModel = model
	}
	if c.EmbeddingBackend == "" && backend != "" {
		c.EmbeddingBackend = backend
	}
	if c.EmbeddingAPIKey == "" && apiKey != "" {
		c.EmbeddingAPIKey = apiKey
	}
	return c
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

	// pendingDeletes records IDs this manager removed from m.index since the
	// last successful saveIndex (Forget/Decay/prune mutate the index and the
	// vector store BEFORE saving). saveIndex's cross-process merge must not
	// re-adopt these entries from the still-stale on-disk sidecar — that
	// would resurrect every pruned entry, defeating the cap. Cleared on each
	// successful save.
	pendingDeletes map[string]struct{}

	// bg tracks the background housekeeping goroutine started at Open
	// (re-embed + decay), so Close can drain it instead of leaving it writing
	// to files a test teardown may be deleting. nil when no goroutine is
	// running. Guarded by bgMu: Open may itself run inside a goroutine spawned
	// by OpenShared, so the write in Open and the read in Close are not
	// otherwise ordered.
	//
	// openDone (when non-nil) is closed when the OpenShared-initiated Open
	// call finishes — Close waits on it FIRST, so an early Close cannot miss
	// the housekeeping goroutine that Open has not yet spawned.
	bg       chan struct{}
	openDone chan struct{}
	bgMu     sync.Mutex

	// reembedPending is set by Open when the stored vectors were built with a
	// different model/backend; the background goroutine consumes it (re-embeds,
	// stamps the marker on success) so session creation does not block on a
	// potentially long migration.
	reembedPending bool

	// reconcilePending is set by Open so the background goroutine runs one
	// reconcile pass: heal zombie entries (index entry with no vector) and
	// report orphaned vectors. Keeps the sidecar authoritative.
	reconcilePending bool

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
	for {
		sharedMu.Lock()
		if m, ok := shared[dir]; ok {
			// Already opened (open completed at least once).
			sharedMu.Unlock()
			return m
		}
		if w, ok := opening[dir]; ok {
			// Another goroutine is opening this dir right now. Wait for it
			// and take whatever manager it produced, then re-check: this is
			// the same-config-wins first-opener semantics, extended across
			// concurrent first openers.
			sharedMu.Unlock()
			<-w
			continue
		}

		// Reserve the slot and run Open WITHOUT holding sharedMu: Open may
		// re-embed every entry (a network call per entry, potentially tens
		// of seconds after a model switch) — holding sharedMu across that
		// would block session creation for every OTHER project directory in
		// the process. The reservation makes concurrent callers for this dir
		// wait on opening[dir] instead of racing us.
		done := make(chan struct{})
		opening[dir] = done
		m := NewManager(cfg)
		// Publish the open-completion channel on the manager BEFORE returning
		// it: Close must be able to wait for a still-running Open (and then
		// drain the housekeeping goroutine Open spawns), even when it is
		// called the instant OpenShared returns.
		m.bgMu.Lock()
		m.openDone = done
		m.bgMu.Unlock()
		sharedMu.Unlock()

		go func() {
			defer func() {
				sharedMu.Lock()
				if shared[dir] == nil {
					shared[dir] = m
				}
				delete(opening, dir)
				sharedMu.Unlock()
				close(done)
			}()
			if err := m.Open(ctx, projectDir); err != nil {
				// Open soft-disables on failure and returns nil today; guard anyway.
				slog.Warn("memory: open failed", "dir", dir, "error", err)
			}
		}()

		// Return the manager immediately: it soft-disables itself (Enabled()
		// reports false, and all tools error with "memory not enabled") until
		// Open finishes, at which point they start working. This keeps session
		// creation from blocking on a potentially long re-embed.
		return m
	}
}

// opening tracks in-flight Open calls from OpenShared, keyed by dir, so a
// second session arriving mid-open waits for the first rather than racing it.
// Guarded by sharedMu.
var opening = make(map[string]chan struct{})

// Open initializes the persistent DB and loads the metadata index from disk.
// projectDir scopes memory to .llamington/memory/; global memory lives under
// ~/.llamington/memory/. Most callers should prefer OpenShared so concurrent
// sessions over the same directory share one index.
func (m *Manager) Open(ctx context.Context, projectDir string) error {
	// The state-mutating part runs under m.mu: OpenShared calls Open from a
	// goroutine while the session that triggered it is already serving tool
	// calls, so every write here (enabled, store, index, paths, stored) races
	// the readiness checks and the index reads on the calling goroutine unless
	// it is locked. Callers see "memory not enabled" until this completes.
	m.mu.Lock()
	opened := m.openLocked(projectDir)
	m.mu.Unlock()
	if !opened {
		return nil // Soft-disabled; don't fail session creation.
	}

	// Housekeeping (background): reconcile the two stores, re-embed on
	// model/backend change, then decay stale task/episode entries. All take
	// the manager lock themselves and mutate vectors through the store, so
	// they are safe alongside normal traffic; failures are non-fatal. Close
	// drains the goroutine via m.bg so a test's TempDir teardown cannot race
	// its writes.
	bg := make(chan struct{})
	m.bgMu.Lock()
	m.bg = bg
	m.bgMu.Unlock()
	go func() {
		defer close(bg)
		if m.reconcilePending {
			m.reconcilePending = false
			healed, swept, err := m.reconcile(context.Background())
			if err != nil {
				slog.Warn("memory: reconcile pass failed", "error", err)
			}
			if healed > 0 {
				slog.Info("memory: healed zombie entries (re-embedded missing vectors)", "count", healed)
			}
			if swept > 0 {
				slog.Info("memory: swept orphaned vectors", "count", swept)
			}
		}
		if m.reembedPending {
			m.reembedPending = false
			if n, err := m.ReEmbed(context.Background()); err != nil {
				slog.Warn("memory: re-embed failed; recall may be stale until /memory reembed",
					"reembedded", n, "error", err)
			} else {
				slog.Info("memory: re-embed complete", "entries", n)
			}
		}
		if removed, err := m.Decay(context.Background()); err != nil {
			slog.Debug("memory: background decay failed", "error", err)
		} else if removed > 0 {
			slog.Info("memory: background decay removed stale entries", "removed", removed)
		}
	}()

	return nil
}

// openLocked performs the state-mutating half of Open. It reports whether the
// manager came up usable (false when memory is disabled or soft-disabled by a
// failure, in which case no housekeeping goroutine should start). The caller
// must hold m.mu.
func (m *Manager) openLocked(projectDir string) bool {
	if !m.enabled {
		return false
	}

	dir := resolveDir(projectDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.loadErr = fmt.Errorf("create memory dir: %w", err)
		m.enabled = false
		slog.Warn("memory disabled: cannot create dir", "error", m.loadErr)
		return false // Don't fail session creation
	}

	// Open the persistent vector store. embedstore builds the model-aware
	// document/query task prefixes (RAG-1): documents are embedded with the
	// document prefix and recall queries with the query prefix, so nomic-style
	// models get their correct search_document:/search_query: prefixes here too.
	store, err := openMemoryStore(dir, m)
	if err != nil {
		m.loadErr = fmt.Errorf("create collection: %w", err)
		m.enabled = false
		slog.Warn("memory disabled: persistent DB failed", "error", m.loadErr)
		return false
	}
	m.store = store

	// Load the metadata sidecar. The sidecar is the PRIMARY record: it holds
	// every entry's full content and metadata, so the vector store beneath it
	// is a rebuildable cache.
	m.indexPath = filepath.Join(dir, "memory.json")
	m.metaPath = filepath.Join(dir, "memory.meta.json")
	if err := m.loadIndex(); err != nil {
		// A corrupt index is non-fatal: start empty. Orphaned vectors left
		// over from a previous run are swept by the reconcile pass below
		// rather than left as unbounded dead weight.
		slog.Warn("memory: failed to load index, starting empty", "error", err)
		m.index = make(map[string]*Entry)
	}
	m.loadMeta()

	// Reconcile the two stores (background, below): heal zombie entries
	// (index entry without a vector — listed but never recallable) by
	// re-embedding them, and sweep orphaned vectors (vector without an index
	// entry — e.g. from a lost sidecar or a crash between the two writes)
	// which otherwise eat recall slots and disk. This makes the sidecar
	// authoritative and chromem a rebuildable cache.
	m.reconcilePending = true

	// Auto-migrate: when the on-disk vectors were built with a different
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
		// Run in the background housekeeping goroutine below: a model switch
		// over a full store is up to N sequential embedding round trips, and
		// blocking Open (and therefore session creation) on it stalls the
		// first session after every model change. Recall may be stale for the
		// seconds the migration takes; the marker is only stamped on success,
		// so a partial failure retries next process start.
		m.reembedPending = true
	}

	slog.Debug("memory opened", "entries", len(m.index), "dir", dir)

	return true
}

// reconcile aligns the vector store with the sidecar index, making the sidecar
// primary: index entries whose vector is missing (zombies — e.g. after a
// crash between the vector write and the sidecar save, or a chromem rebuild)
// are re-embedded; vectors whose index entry is missing (orphans — dead
// weight that eats recall slots and disk) are deleted. Returns (healed,
// swept, error); partial progress is kept on error.
func (m *Manager) reconcile(ctx context.Context) (healed, swept int, err error) {
	if !m.ready() {
		return 0, 0, fmt.Errorf("memory not enabled")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	// Pass 1: heal zombies. Every index entry must have a vector; missing
	// ones are re-embedded from the sidecar's content.
	var healErrs []error
	for id, e := range m.index {
		if _, err := m.store.GetByID(ctx, id); err == nil {
			continue // vector exists
		}
		if err := m.reembedEntry(ctx, e); err != nil {
			healErrs = append(healErrs, fmt.Errorf("heal %s: %w", id, err))
			continue
		}
		healed++
	}

	// Pass 2: sweep orphans. A vector doc whose ID is not in the index is
	// either a leftover from a lost sidecar or a cross-process clobber — the
	// sidecar is primary, so remove it. chromem-go cannot enumerate its
	// documents, but its persistent file names are deterministic
	// (getDocPath: hex(sha256(docID)[:4]) + ".gob"), so scan the collection
	// directory and delete files whose name matches no known index ID.
	// Quarantined/corrupt files that fail to parse are also swept: they would
	// otherwise break the NEXT open (chromem fails the whole DB on one
	// unreadable document).
	chromemDir := filepath.Join(filepath.Dir(m.indexPath), "chromem")
	if n, err := m.sweepOrphans(ctx, chromemDir); err != nil {
		slog.Debug("memory: orphan sweep failed", "error", err)
	} else if n > 0 {
		swept = n
	}

	if len(healErrs) > 0 {
		return healed, swept, errors.Join(healErrs...)
	}
	return healed, swept, nil
}

// sweepOrphans deletes vector doc files in the chromem dir that belong to no
// index entry. chromem-go names doc files deterministically:
// hex(sha256(docID)[:4]) + ".gob" (+"​.gz" when compressed; we don't
// compress). A file matching no live ID is an orphan — the sidecar is the
// primary record, so its vectors are dead weight that would otherwise eat
// recall slots and disk, and (if truncated mid-write) brick the next open.
// The caller must hold m.mu. Returns the number of files removed.
func (m *Manager) sweepOrphans(ctx context.Context, chromemDir string) (int, error) {
	// Map each live entry to its expected doc file name.
	live := make(map[string]struct{}, len(m.index))
	for id := range m.index {
		live[chromemDocName(id)] = struct{}{}
	}
	// The collection dir is <chromemDir>/<hash2hex("memory")>/.
	colDir := filepath.Join(chromemDir, chromemDocName("memory"))
	entries, err := os.ReadDir(colDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		base := strings.TrimSuffix(strings.TrimSuffix(name, ".gz"), ".gob")
		if len(base) != 8 {
			continue // unknown file: not a doc, leave it alone
		}
		// chromem-go reserves the all-zero doc name for the collection's
		// metadata file (persistence.go: metadataFileName = "00000000").
		// Deleting it would corrupt the collection; our IDs are 8 hex chars
		// of sha256, which cannot legitimately be "00000000" for real content
		// (and even if it collided, the ID would map to the same file chromem
		// uses — a pathological case we resolve in favor of chromem's file).
		if base == "00000000" {
			continue
		}
		if _, ok := live[base]; ok {
			continue
		}
		if err := os.Remove(filepath.Join(colDir, name)); err != nil {
			slog.Debug("memory: failed to remove orphaned vector file", "file", name, "error", err)
			continue
		}
		removed++
	}
	return removed, nil
}

// chromemDocName returns the deterministic file name chromem-go uses for a
// document ID on disk: hex(sha256(id)[:4]) — 8 hex chars (persistence.go
// hash2hex). The ".gob" suffix is appended by callers as needed.
func chromemDocName(id string) string {
	h := sha256.Sum256([]byte(id))
	return hex.EncodeToString(h[:4])
}

// openMemoryStore opens the persistent chromem store, recovering from
// corruption: chromem-go's persistent DB fails the WHOLE open on a single
// unreadable document file (e.g. a truncated gob from a crash mid-write),
// which would otherwise brick memory for the project with no in-code remedy.
// The sidecar holds every entry's content, so the vector store is a
// rebuildable cache: quarantine the corrupt directory, open a fresh one, and
// let the caller's re-embed pass rebuild the vectors.
func openMemoryStore(dir string, m *Manager) (*embedstore.Store, error) {
	chromemDir := filepath.Join(dir, "chromem")
	store, err := embedstore.Open(embedstore.Options{
		Model:            m.config.EmbeddingModel,
		URL:              m.config.EmbeddingURL,
		Backend:          embedstore.Backend(m.config.EmbeddingBackend),
		APIKey:           m.config.EmbeddingAPIKey,
		Collection:       "memory",
		Persistent:       true,
		Path:             chromemDir,
		NewEmbeddingFunc: m.newEmbeddingFunc,
	})
	if err == nil {
		return store, nil
	}

	// Corrupt store: quarantine it (keep the evidence, don't hard-delete) and
	// rebuild. Rebuilt vectors come from the sidecar via the re-embed path —
	// but only if the model marker matches; after a rebuild the stored marker
	// still describes the OLD vectors' model, so unless the configured model
	// changed too, the rebuilt store needs a full re-embed. Force it by
	// clearing the marker comparison: the sidecar's content is authoritative,
	// so we simply always re-embed after a rebuild.
	quarantine := chromemDir + ".corrupt-" + time.Now().UTC().Format("20060102T150405Z")
	slog.Warn("memory: chromem store unreadable; quarantining and rebuilding from sidecar",
		"dir", chromemDir, "quarantine", quarantine, "error", err)
	if rErr := os.Rename(chromemDir, quarantine); rErr != nil {
		// Rename can fail if the dir is a mount or partially missing; fall
		// back to reporting the original failure.
		return nil, fmt.Errorf("open store: %w (quarantine failed: %v)", err, rErr)
	}
	store2, err2 := embedstore.Open(embedstore.Options{
		Model:            m.config.EmbeddingModel,
		URL:              m.config.EmbeddingURL,
		Backend:          embedstore.Backend(m.config.EmbeddingBackend),
		APIKey:           m.config.EmbeddingAPIKey,
		Collection:       "memory",
		Persistent:       true,
		Path:             chromemDir,
		NewEmbeddingFunc: m.newEmbeddingFunc,
	})
	if err2 != nil {
		return nil, err2
	}
	// The rebuilt store is empty: every entry must be re-embedded. The
	// reconcile pass heals zombie (vector-less) entries, so setting the
	// marker to something that matches means reconcile does the rebuild.
	// Simplest correct approach: stamp the marker to the CURRENT model so
	// storedNeedsReembed() is false, and let the reconcile pass's zombie
	// heal re-embed everything (it heals all vector-less entries).
	m.stored = storeMeta{
		EmbeddingModel:   m.config.EmbeddingModel,
		EmbeddingURL:     m.config.EmbeddingURL,
		EmbeddingBackend: m.config.EmbeddingBackend,
	}
	if sErr := m.saveMeta(); sErr != nil {
		slog.Warn("memory: failed to persist model marker after rebuild", "error", sErr)
	}
	return store2, nil
}

// storedNeedsReembed reports whether the on-disk vectors were built with a
// different model or backend than the one now configured, and so must be
// re-embedded before recall is trustworthy. The URL is intentionally ignored:
// a URL-only change (e.g. pointing at a different Ollama host running the same
// model) does not invalidate the vector space. Model names are compared with
// their tag suffix stripped ("nomic-embed-text:latest" == "nomic-embed-text"):
// a tag bump does not invalidate the vector space, and re-embedding a full
// store over a tag rename wastes calls (real money on a cloud backend).
func (m *Manager) storedNeedsReembed() bool {
	if stripModelTag(m.stored.EmbeddingModel) != stripModelTag(m.config.EmbeddingModel) {
		return true
	}
	// Treat empty backend as Ollama on both sides so a marker written before
	// backends existed matches an explicit "ollama" config.
	return normalizeBackendString(m.stored.EmbeddingBackend) !=
		normalizeBackendString(m.config.EmbeddingBackend)
}

// stripModelTag removes the :tag suffix from an Ollama model name, keeping
// digests ("model@sha256:...") intact. Empty/unknown names pass through.
func stripModelTag(model string) string {
	if model == "" {
		return ""
	}
	// Don't touch a digest reference; only the first colon splits a tag.
	if i := strings.IndexByte(model, '@'); i >= 0 {
		model = model[:i]
	}
	if i := strings.IndexByte(model, ':'); i >= 0 {
		model = model[:i]
	}
	return strings.ToLower(strings.TrimSpace(model))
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
		if e == nil {
			// A null element (hand-edited or partially written file) must not
			// panic the load; skip it and keep the rest.
			slog.Warn("memory: skipping null entry in index sidecar")
			continue
		}
		if e.ID == "" {
			slog.Warn("memory: skipping entry with empty ID in index sidecar", "kind", e.Kind)
			continue
		}
		// Fold legacy/unknown kinds to fact so decay and filters behave
		// predictably; normalizeKind logs at debug/warn as appropriate.
		e.Kind = normalizeKind(e.Kind)
		m.index[e.ID] = e
	}
	return nil
}

// saveIndex writes the metadata sidecar atomically, coordinating with other
// PROCESSES over the same directory: it takes an exclusive flock on
// memory.lock, reloads the sidecar from disk, and merges in any entries
// another process added (or that this process's stale snapshot lacks) before
// writing. In-process concurrency is already handled by OpenShared (one
// Manager per dir) plus m.mu; the flock covers the two-llamington-processes-
// on-one-project case, where whole-file rewrites would otherwise silently
// drop the other process's entries (last-write-wins).
//
// The temp file is created with a random name (not a fixed .tmp sibling):
// concurrent writers would otherwise clobber each other's temp file
// mid-write. The write happens with the file still open (and is synced)
// before the rename, so the rename publishes a complete file.
//
// The caller must hold m.mu.
func (m *Manager) saveIndex() error {
	if m.indexPath == "" {
		return nil
	}
	// Reload-and-merge under the flock. Merging rule: entries present on disk
	// but missing from our in-memory index are either (a) added by another
	// process since we last saw the file, or (b) deleted by US but re-added by
	// another process. In both cases, keeping them is the safe choice — the
	// alternative (dropping them) is the data-loss bug this flock fixes. Our
	// own view of entries we know about wins for shared IDs, because ours
	// carries the fresher metadata (importance/tags/access stats we just
	// mutated).
	release, err := m.flockIndex()
	if err != nil {
		// Locking is best-effort: a read-only dir (or a platform without flock)
		// degrades to the old last-write-wins behaviour rather than failing
		// every memory write.
		slog.Debug("memory: index flock unavailable, writing without cross-process guard", "error", err)
	} else {
		defer release()
		if err := m.mergeIndexFromDisk(); err != nil {
			slog.Debug("memory: cross-process merge load failed, writing our view", "error", err)
		}
	}

	entries := make([]*Entry, 0, len(m.index))
	for _, e := range m.index {
		entries = append(entries, e)
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	if err := writeSidecar(m.indexPath, data); err != nil {
		return err
	}
	// Any successful save writes the full index, so pending access stats are
	// flushed as a side effect, and pending deletes are now durably absent
	// from the sidecar — the merge must not resurrect them on the NEXT save.
	m.statsDirty = false
	m.lastStatsSave = time.Now()
	m.pendingDeletes = nil
	return nil
}

// flockIndex takes an exclusive advisory lock on memory.lock in the sidecar's
// directory. It returns a release func; a nil func means the lock could not be
// taken (caller proceeds best-effort). The lock file is never deleted: deleting
// a POSIX flock file is racy (a second process may hold a lock on the unlinked
// inode while a third creates a fresh file and locks it too).
func (m *Manager) flockIndex() (func(), error) {
	if m.indexPath == "" {
		return nil, fmt.Errorf("no index path")
	}
	lockPath := filepath.Join(filepath.Dir(m.indexPath), "memory.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	release, err := lockFile(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		release()
		_ = f.Close()
	}, nil
}

// mergeIndexFromDisk re-reads the sidecar and folds entries into m.index.
// Entries already in m.index are left alone (our view is fresher); entries
// only on disk (another process's additions) are adopted. The caller must
// hold m.mu and the index flock.
func (m *Manager) mergeIndexFromDisk() error {
	if m.indexPath == "" {
		return nil
	}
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
	added := 0
	for _, e := range entries {
		if e == nil || e.ID == "" {
			continue
		}
		if _, ok := m.index[e.ID]; ok {
			continue
		}
		// Do not resurrect entries this process deleted since its last
		// successful save: the on-disk sidecar predates the delete (Forget,
		// Decay, prune mutate the index and vectors BEFORE saving), so
		// adopting them back would undo the deletion.
		if _, deleted := m.pendingDeletes[e.ID]; deleted {
			continue
		}
		e.Kind = normalizeKind(e.Kind)
		m.index[e.ID] = e
		added++
	}
	if added > 0 {
		slog.Info("memory: adopted entries written by another process", "count", added)
	}
	return nil
}

// writeSidecar atomically writes data to path via a randomly-named temp file
// in the same directory, fsync, and rename.
func writeSidecar(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		// Best-effort cleanup of the temp file when the rename below failed.
		if _, statErr := os.Stat(tmp); statErr == nil {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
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
	return writeSidecar(m.metaPath, data)
}

// RememberArgs holds parameters for a write.
type RememberArgs struct {
	Kind       Kind
	Content    string
	Importance float32
	Tags       []string
	Origin     string
	// Force skips the dedup nudge and stores the entry even when a
	// near-duplicate exists. The model should use it only when the new
	// content genuinely differs in substance (e.g. a contradicting detail)
	// from an existing entry it has just been nudged about.
	Force bool
}

// Remember stores a new memory entry. Before writing, it checks for a
// near-duplicate via Recall; if one is found whose similarity meets
// DedupSimilarity, the existing entry is returned as a nudge instead of
// creating a duplicate. Returns the resulting entry and whether it was newly
// created (created=true) or an existing match was found (created=false). The
// returned entry carries the raw similarity of the match on the nudge path
// (Entry.Similarity), so callers can tell the model how close the match was.
func (m *Manager) Remember(ctx context.Context, args RememberArgs) (*Entry, bool, error) {
	if !m.ready() {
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

	// Embed the new content (document prefix) and, for the dedup search, the
	// query vector, OUTSIDE the lock: these are network calls to the embedder.
	// Holding m.mu across them would serialize every remember/recall in the
	// project behind each other's embedding round trips.
	var dedupVec []float32
	if !args.Force {
		vec, err := m.store.EmbedQuery(ctx, args.Content)
		if err != nil {
			return nil, false, fmt.Errorf("embed for dedup: %w", err)
		}
		dedupVec = vec
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Dedup: search for a near-duplicate among existing entries. Compare raw
	// cosine similarity, not the blended rank score — the score discounts by
	// importance and recency, so an identical string stored at importance 0.5
	// would otherwise never reach the threshold. Scan a few candidates because
	// the blended ordering can rank an important-but-less-similar entry above
	// the true near-duplicate.
	if !args.Force {
		for _, h := range m.searchLocked(ctx, dedupVec, 5, Filter{}) {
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
	}

	id := newID(args.Content, args.Kind)
	// Collision guard: IDs are content-addressed (sha256 of kind+content), so a
	// Remember of content that was previously stored under this ID — most
	// commonly after an Update rewrote that entry's content, leaving the old
	// ID attached to different content — would silently overwrite the index
	// entry (and, via chromem's add-replaces-by-ID, its vector), destroying
	// tags, importance, and access stats. Treat it as a dedup nudge instead.
	if existing, ok := m.index[id]; ok {
		slog.Info("memory: remember ID collision with live entry, nudging", "id", id)
		cp := *existing
		// The exact kind+content matches, which is a perfect similarity signal.
		cp.Similarity = 1
		return &cp, false, nil
	}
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

	pruned := m.pruneLocked(entry)
	if err := m.saveIndex(); err != nil {
		// Keep the two stores consistent: the vector is already on disk, so
		// without this rollback it would become an orphan (recallable but
		// metadata-less, or skipped and never swept) on the next open. Undo
		// the index mutation, restore anything prune removed alongside it,
		// and report the failure so the model is not told "Remembered".
		delete(m.index, id)
		for id2, e2 := range pruned {
			m.index[id2] = e2
		}
		if dErr := m.store.Delete(ctx, id); dErr != nil {
			slog.Warn("memory: failed to roll back vector after index save failure", "id", id, "error", dErr)
		}
		for id2 := range pruned {
			// Best effort: re-add the pruned entries' vectors. Failure leaves
			// them zombie (listed but not recallable) — visible, at least,
			// rather than silently gone.
			if e2 := pruned[id2]; e2 != nil {
				if aErr := m.reembedEntry(ctx, e2); aErr != nil {
					slog.Warn("memory: failed to restore pruned entry's vector", "id", id2, "error", aErr)
				}
			}
		}
		return nil, false, fmt.Errorf("persist index: %w", err)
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

// RecallFiltered is Recall restricted to entries matching the filter. The
// query is embedded OUTSIDE the manager lock (a network round trip to the
// embedder); only the in-memory search and the access-stat bump run under the
// lock, so concurrent sessions in one project do not serialize behind each
// other's embedding calls.
func (m *Manager) RecallFiltered(ctx context.Context, query string, k int, filter Filter) []*Entry {
	if !m.ready() {
		return nil
	}
	if strings.TrimSpace(query) == "" {
		return nil
	}

	// Embed the query without holding the lock.
	queryVec, err := m.store.EmbedQuery(ctx, query)
	if err != nil {
		slog.Debug("memory query embedding failed", "error", err)
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	ranked := m.searchLocked(ctx, queryVec, k, filter)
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

// searchLocked runs the in-memory cosine search over an already-embedded
// query vector and returns up to k entries ordered by blended score, filtered
// by MinSimilarity and the metadata filter. It has no side effects: access
// stats are untouched and nothing is persisted. Assumes the lock is held.
func (m *Manager) searchLocked(ctx context.Context, queryVec []float32, k int, filter Filter) []scored {
	if k <= 0 {
		k = m.config.MaxResults
	}
	if k <= 0 {
		k = 5
	}
	if len(queryVec) == 0 {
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

	results, err := m.store.Search(ctx, queryVec, queryK)
	if err != nil {
		slog.Debug("memory query failed", "error", err)
		return nil
	}

	var ranked []scored
	now := time.Now()
	// Score floor: MinSimilarity gates raw similarity, but a decaying entry can
	// pass it while its blended score is near zero (e.g. a month-old task at
	// similarity 0.9). Without a floor such entries surface whenever fewer
	// than k better hits exist — including via auto-recall into prompts. The
	// floor is the blended score a full-strength hit would earn at importance
	// 0: MinSimilarity × 0.6. (Decay's own eviction threshold, 0.02, is the
	// point at which entries are garbage-collected; recall should not surface
	// anything meaningfully deader than that.)
	scoreFloor := m.config.MinSimilarity * 0.6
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
		score := m.rank(r.Similarity, entry, now)
		if score < scoreFloor {
			continue
		}
		ranked = append(ranked, scored{
			entry:      entry,
			similarity: r.Similarity,
			score:      score,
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
//
// Age is measured from the later of CreatedAt and LastAccessed: an entry that
// keeps being recalled keeps its freshness (a spaced-repetition effect), so
// repeatedly-useful episodes outlive abandoned ones of the same age. Stored
// importance is never touched — the factor is applied virtually at rank,
// prune, and decay-check time.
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
	anchor := e.CreatedAt
	if e.LastAccessed.After(anchor) {
		anchor = e.LastAccessed
	}
	days := now.Sub(anchor).Hours() / 24
	if days < 0 {
		days = 0
	}
	return math.Exp(-math.Ln2 / halfLifeDays * days)
}

// UpdateArgs carries the mutable fields for Update. nil pointers and empty
// strings mean "keep the existing value"; a non-empty Tags replaces the tag
// set (pass Tags with a nil pointer to keep).
type UpdateArgs struct {
	Content    *string
	Importance *float32
	Kind       *Kind
	Tags       *[]string
}

// Update modifies an existing entry (content, importance, kind, tags),
// re-embedding when the content or kind changed. The ID is kept so references
// stay stable.
func (m *Manager) Update(ctx context.Context, id string, args UpdateArgs) (*Entry, error) {
	if !m.ready() {
		return nil, fmt.Errorf("memory not enabled")
	}
	newContent := strings.TrimSpace(derefOr(args.Content, ""))
	m.mu.Lock()
	defer m.mu.Unlock()

	entry, ok := m.index[id]
	if !ok {
		return nil, fmt.Errorf("no memory with id %s", id)
	}

	if newContent == "" {
		newContent = entry.Content
	}
	newImp := entry.Importance
	if args.Importance != nil {
		v := *args.Importance
		if v < 0 {
			v = 0
		} else if v > 1 {
			v = 1
		}
		newImp = v
	}
	newKind := entry.Kind
	if args.Kind != nil {
		newKind = normalizeKind(*args.Kind)
	}

	// Re-embed: delete the old document and add the new one (chromem-go has no
	// in-place update). Keep the same ID so references stay stable. The kind
	// is stored as document metadata, so a kind change requires re-embedding
	// too.
	if (args.Content != nil && newContent != entry.Content) || (args.Kind != nil && newKind != entry.Kind) {
		if err := m.store.Delete(ctx, id); err != nil {
			slog.Debug("memory: delete on update failed", "error", err)
		}
		doc := chromem.Document{
			ID:      id,
			Content: newContent,
			Metadata: map[string]string{
				"kind":   string(newKind),
				"origin": entry.Origin,
			},
		}
		if err := m.store.AddDocument(ctx, doc); err != nil {
			// Restore the old vector (best effort) so the entry doesn't become
			// permanently unrecallable — the delete above already succeeded.
			doc.Content = entry.Content
			doc.Metadata = map[string]string{
				"kind":   string(entry.Kind),
				"origin": entry.Origin,
			}
			if rerr := m.store.AddDocument(ctx, doc); rerr != nil {
				slog.Warn("memory: entry left without vector after failed update", "id", id, "error", rerr)
			}
			return nil, fmt.Errorf("re-add on update: %w", err)
		}
	}

	entry.Content = newContent
	entry.Importance = newImp
	entry.Kind = newKind
	if args.Tags != nil {
		tags := make([]string, 0, len(*args.Tags))
		for _, t := range *args.Tags {
			if t = strings.TrimSpace(t); t != "" {
				tags = append(tags, t)
			}
		}
		entry.Tags = tags
	}
	if err := m.saveIndex(); err != nil {
		// The vector on disk already holds the new content, so keep the
		// metadata change in memory (it matches the vector) and report the
		// failure: the sidecar rewrite will be retried on the next mutation
		// or Close. What we must NOT do is pretend the update failed when the
		// store is actually updated.
		slog.Warn("memory: index persist failed after update; metadata retained in memory", "id", id, "error", err)
	}
	return entry, nil
}

// derefOr returns *p when non-nil, else def.
func derefOr[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}

// Forget permanently deletes an entry by ID.
func (m *Manager) Forget(ctx context.Context, id string) error {
	if !m.ready() {
		return fmt.Errorf("memory not enabled")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.index[id]; !ok {
		return fmt.Errorf("no memory with id %s", id)
	}
	delete(m.index, id)
	m.notePendingDelete(id)
	if err := m.store.Delete(ctx, id); err != nil {
		slog.Debug("memory: delete vector failed", "error", err)
	}
	return m.saveIndex()
}

// notePendingDelete records an ID removed from the index since the last
// successful save, so the cross-process merge in saveIndex does not re-adopt
// it from the stale on-disk sidecar. The caller must hold m.mu.
func (m *Manager) notePendingDelete(id string) {
	if m.pendingDeletes == nil {
		m.pendingDeletes = make(map[string]struct{})
	}
	m.pendingDeletes[id] = struct{}{}
}

// ReEmbed re-embeds every entry under the currently configured embedding model
// and returns the count. It is the manual entry point for the /memory reembed
// slash command and the background auto-migrate path; batches of entries are
// embedded concurrently to keep a model switch over a full store from taking N
// sequential round trips.
func (m *Manager) ReEmbed(ctx context.Context) (int, error) {
	if !m.ready() {
		return 0, fmt.Errorf("memory not enabled")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	ids := make([]string, 0, len(m.index))
	docs := make([]chromem.Document, 0, len(m.index))
	for id, e := range m.index {
		ids = append(ids, id)
		docs = append(docs, chromem.Document{
			ID:      id,
			Content: e.Content,
			Metadata: map[string]string{
				"kind":   string(e.Kind),
				"origin": e.Origin,
			},
		})
	}
	if len(docs) == 0 {
		return 0, nil
	}

	// Batch so partial progress is visible and resumable: on failure the
	// successfully re-embedded vectors stay in place, m.stored is not stamped,
	// and the next Open retries only what failed (chromem re-adds by ID).
	const batchSize = 50
	concurrency := 4
	count := 0
	for start := 0; start < len(docs); start += batchSize {
		end := start + batchSize
		if end > len(docs) {
			end = len(docs)
		}
		if err := m.store.AddDocuments(ctx, docs[start:end], concurrency); err != nil {
			return count, fmt.Errorf("re-embed batch starting at %d: %w", start, err)
		}
		count += end - start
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

// reembedEntry re-embeds a single entry under its existing ID, overwriting any
// stale vector. Used by rollback restores and (in step 3) the zombie-heal
// path. The caller must hold m.mu.
func (m *Manager) reembedEntry(ctx context.Context, e *Entry) error {
	doc := chromem.Document{
		ID:      e.ID,
		Content: e.Content,
		Metadata: map[string]string{
			"kind":   string(e.Kind),
			"origin": e.Origin,
		},
	}
	return m.store.AddDocument(ctx, doc)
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

// GetEntry returns a snapshot copy of the entry with the given ID, for
// inspection (e.g. /memory show). Returns an error when no such entry exists.
func (m *Manager) GetEntry(id string) (*Entry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.index[id]
	if !ok {
		return nil, fmt.Errorf("no memory with id %s", id)
	}
	cp := *e
	return &cp, nil
}

// Decay prunes decaying-kind entries whose age-discounted importance has
// fallen below a floor. Facts, preferences, and decisions are immune. Stored
// importance is never mutated — the decay factor is applied virtually here and
// at recall time by rank() — so repeated calls are idempotent for a given age
// rather than compounding. Safe to call periodically (e.g. on session start)
// or via a dedicated slash command.
func (m *Manager) Decay(ctx context.Context) (int, error) {
	if !m.ready() {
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
			m.notePendingDelete(id)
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

// pruneLocked drops the least valuable entries when exceeding MaxEntries,
// returning what it removed (id -> entry) so a failed saveIndex can roll the
// removal back. Eviction is by the same blended score that ranks recall —
// similarity is unknowable here, so importance and decay carry the score —
// with non-decaying kinds (facts, preferences, decisions) evicted last: the
// old key (importance − age/365) slowly rotted durable facts while fresh
// low-value tasks survived. The entry Remember is about to return is passed
// in as protect and never evicted. The caller must hold m.mu.
func (m *Manager) pruneLocked(protect *Entry) map[string]*Entry {
	if m.config.MaxEntries <= 0 || len(m.index) <= m.config.MaxEntries {
		return nil
	}
	overflow := len(m.index) - m.config.MaxEntries
	now := time.Now()
	type cand struct {
		id string
		e  *Entry
		// lower sort key = evict sooner
		key     float64
		stale   bool // decaying kind: its key already includes decay
		durable bool // fact/preference/decision: evict last
	}
	cands := make([]cand, 0, len(m.index))
	for id, e := range m.index {
		if protect != nil && id == protect.ID {
			continue
		}
		factor := m.decayFactor(e, now)
		// Blend importance and decay exactly like rank() does (with a nominal
		// similarity of 1): (0.6 + 0.4·imp)·decay. Entries a user keeps
		// recalling should survive longer — decay is anchored to the later of
		// CreatedAt and LastAccessed — so useful-but-old beats fresh-but-noise.
		key := (0.6 + 0.4*float64(e.Importance)) * factor
		cands = append(cands, cand{
			id:      id,
			e:       e,
			key:     key,
			stale:   factor < 1,
			durable: factor >= 1,
		})
	}
	// Sort: lowest blended key first, stale entries before durable ones.
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].stale != cands[j].stale {
			return cands[j].durable // stale (durable=false) sorts before durable
		}
		return cands[i].key < cands[j].key
	})
	removed := make(map[string]*Entry, overflow)
	ctx := context.Background()
	for i := 0; i < overflow && i < len(cands); i++ {
		c := cands[i]
		delete(m.index, c.id)
		m.notePendingDelete(c.id)
		removed[c.id] = c.e
		if err := m.store.Delete(ctx, c.id); err != nil {
			slog.Debug("memory: prune delete failed", "id", c.id, "error", err)
		}
	}
	if len(removed) > 0 {
		slog.Info("memory: pruned entries over cap", "removed", len(removed), "cap", m.config.MaxEntries)
	}
	return removed
}

// Enabled reports whether memory is currently enabled and functional.
func (m *Manager) Enabled() bool {
	return m.ready()
}

// ready reports whether the manager is open and usable. It is the guard every
// operation runs before touching the store, and it takes the read lock itself
// because Open may still be running on another goroutine (OpenShared opens in
// the background). Callers that go on to take m.mu must call this BEFORE
// locking — it is not re-entrant.
func (m *Manager) ready() bool {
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
		origin := e.Origin
		if origin == "" {
			origin = "unknown"
		}
		sb.WriteString(fmt.Sprintf("%d. [%s] (id=%s, importance=%.2f, created=%s, recalled=%dx, origin=%s)%s\n   %s\n",
			i+1, e.Kind, e.ID, e.Importance, e.CreatedAt.Format("2006-01-02"), e.AccessCount, origin, tags, e.Content))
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

// Close drains the background housekeeping goroutine (if any) and flushes
// pending access stats to the index. The persistent vector DB is flushed
// per-write. Close does not shut the Manager down — shared managers
// (OpenShared) are closed by every session that used them, and must keep
// serving the others.
func (m *Manager) Close() error {
	// Drain background work so it cannot race a stats flush or a test's
	// TempDir teardown.
	//
	// 1. Wait for the OpenShared-initiated Open call (if still running) to
	//    finish first — it may not have spawned the housekeeping goroutine
	//    yet, and reading m.bg early would miss it entirely.
	// 2. Then drain the housekeeping goroutine. Receiving from an
	//    already-closed channel returns immediately, so repeated Close calls
	//    (one per session on a shared manager) are safe.
	// Both receives are outside m.mu: the goroutines themselves take the lock.
	m.bgMu.Lock()
	openDone := m.openDone
	m.bgMu.Unlock()
	if openDone != nil {
		<-openDone
	}
	// Re-read m.bg only AFTER the open has finished: Open assigns it on the
	// way out, so a snapshot taken alongside openDone above would still be nil
	// for an early Close and skip the drain entirely.
	m.bgMu.Lock()
	bg := m.bg
	m.bgMu.Unlock()
	if bg != nil {
		<-bg
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.statsDirty || m.indexPath == "" {
		return nil
	}
	return m.saveIndex()
}
