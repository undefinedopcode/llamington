// Package embedstore is a thin, policy-free wrapper around chromem-go and an
// Ollama embedding backend. It owns the concerns that internal/rag and
// internal/memory previously duplicated: embedding-func construction, the
// model-aware task-prefix table, collection creation (in-memory or persistent),
// and add/query/similarity plumbing. Higher layers keep their own policy
// (chunking, boosting, decay, status formatting) and treat a Store as the
// single seam to the vector database.
package embedstore

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/philippgille/chromem-go"
)

// Backend identifies which embedding backend (provider) to use. The empty
// string and "ollama" select the local Ollama embedding endpoint. "voyage"
// and "openai-compat" select an OpenAI-compatible HTTP embeddings API
// (Voyage AI ships one at https://api.voyageai.com/v1), authenticated with an
// API key read from Options.APIKey or a backend-specific env var.
type Backend string

const (
	BackendOllama       Backend = "ollama"
	BackendVoyage       Backend = "voyage"
	BackendOpenAICompat Backend = "openai-compat"
)

// DefaultVoyageBaseURL is the Voyage AI OpenAI-compatible embeddings endpoint.
// It can be overridden via Options.URL (useful for self-hosted gateways).
const DefaultVoyageBaseURL = "https://api.voyageai.com/v1"

// Factory builds a base (un-prefixed) embedding func for a model and base URL.
// It defaults to Ollama and is overridable in tests to avoid a live server.
type Factory func(model, url string) chromem.EmbeddingFunc

// PrefixPair holds the task prefixes a model expects for indexed documents and
// for queries. Either may be empty (no prefix).
type PrefixPair struct {
	Document string
	Query    string
}

// modelPrefixes maps an embedding-model name prefix to its task prefixes.
// Matched by prefix so "nomic-embed-text:latest" still matches "nomic-embed".
// Extend this table as new embedding models are supported.
var modelPrefixes = []struct {
	match  string
	prefix PrefixPair
}{
	// nomic-embed-* is trained with distinct document/query task prefixes.
	{"nomic-embed", PrefixPair{Document: "search_document: ", Query: "search_query: "}},
	// mxbai-embed-large uses a retrieval instruction on queries only.
	{"mxbai-embed", PrefixPair{Document: "", Query: "Represent this sentence for searching relevant passages: "}},
	// granite embedding models use no task prefixes.
	{"granite", PrefixPair{}},
}

// PrefixesForModel returns the document/query task prefixes for the given
// embedding model name. Unknown models get no prefixes.
func PrefixesForModel(model string) PrefixPair {
	m := strings.ToLower(strings.TrimSpace(model))
	for _, entry := range modelPrefixes {
		if strings.HasPrefix(m, entry.match) {
			return entry.prefix
		}
	}
	return PrefixPair{}
}

// WithPrefix wraps base so that prefix is prepended to every text before
// embedding. If prefix is empty, base is returned unchanged.
func WithPrefix(base chromem.EmbeddingFunc, prefix string) chromem.EmbeddingFunc {
	if prefix == "" {
		return base
	}
	return func(ctx context.Context, text string) ([]float32, error) {
		return base(ctx, prefix+text)
	}
}

// Options configures a Store. Model and URL identify the embedding backend;
// Collection names the underlying chromem collection. When Persistent is true,
// the DB is opened on disk at Path (chromem's persistent store, created if
// absent); otherwise an in-memory DB is used and Path is ignored.
type Options struct {
	Model      string
	URL        string
	Collection string
	Persistent bool
	Path       string
	Compress   bool // persistent-only gzip flag
	// Backend selects the embedding provider. Empty (or "ollama") uses the
	// local Ollama endpoint at URL. "voyage" uses the Voyage AI
	// OpenAI-compatible API (URL defaults to DefaultVoyageBaseURL).
	// "openai-compat" uses an arbitrary OpenAI-compatible API at URL. For the
	// non-Ollama backends, APIKey authenticates; when empty it falls back to
	// VOYAGE_API_KEY (voyage) or OPENAI_API_KEY (openai-compat).
	Backend Backend
	APIKey  string
	// NewEmbeddingFunc overrides the base embedding-func factory. When nil,
	// a backend-appropriate default is built from Backend/URL/APIKey.
	NewEmbeddingFunc Factory
}

// Store wraps a chromem collection with model-aware document/query prefixing.
// Documents added through the Store are embedded with the model's document
// prefix (the collection is created with that func); queries are embedded
// separately with the model's query prefix and matched via QueryEmbedding, so
// documents and queries receive the correct, distinct task prefixes (RAG-1).
type Store struct {
	db         *chromem.DB
	collection *chromem.Collection
	queryEmbed chromem.EmbeddingFunc
}

// defaultFactory returns a Factory (func(model, url) EmbeddingFunc) for the
// given backend, closing over a resolved API key where applicable. For Ollama
// it returns chromem.NewEmbeddingFuncOllama directly. For voyage and
// openai-compat it wraps chromem.NewEmbeddingFuncOpenAICompat, defaulting the
// URL (voyage only) and resolving the API key from Options.APIKey or the
// backend's env var. When a cloud backend has no usable key, the returned
// factory produces an EmbeddingFunc that errors clearly on first call so the
// misconfiguration surfaces with context rather than a silent 401.
func defaultFactory(backend Backend, apiKey string) Factory {
	switch normalizeBackend(backend) {
	case BackendVoyage:
		key := resolveAPIKey(apiKey, "VOYAGE_API_KEY")
		if key == "" {
			return errFactory("voyage", "VOYAGE_API_KEY")
		}
		return func(model, url string) chromem.EmbeddingFunc {
			if url == "" {
				url = DefaultVoyageBaseURL
			}
			return chromem.NewEmbeddingFuncOpenAICompat(url, key, model, nil)
		}
	case BackendOpenAICompat:
		key := resolveAPIKey(apiKey, "OPENAI_API_KEY")
		if key == "" {
			return errFactory("openai-compat", "OPENAI_API_KEY")
		}
		return func(model, url string) chromem.EmbeddingFunc {
			return chromem.NewEmbeddingFuncOpenAICompat(url, key, model, nil)
		}
	default: // BackendOllama or empty
		return chromem.NewEmbeddingFuncOllama
	}
}

// resolveAPIKey returns key when non-empty, otherwise the named env var.
func resolveAPIKey(key, envVar string) string {
	if key != "" {
		return key
	}
	return os.Getenv(envVar)
}

// errFactory returns a Factory whose EmbeddingFunc always errors with a
// message naming the missing API key, so a cloud backend misconfiguration is
// debuggable instead of producing a nil func or opaque 401.
func errFactory(backend, envVar string) Factory {
	return func(model, url string) chromem.EmbeddingFunc {
		return func(context.Context, string) ([]float32, error) {
			return nil, fmt.Errorf("embedding backend %q requires an API key: set %s or Options.APIKey", backend, envVar)
		}
	}
}

// normalizeBackend lowercases and trims so "Voyage" / "OLLAMA" config values
// match the constants.
func normalizeBackend(b Backend) Backend {
	return Backend(strings.ToLower(strings.TrimSpace(string(b))))
}

// Open builds the embedding funcs and creates (or opens) the collection.
// For persistent stores an existing collection is reused via
// GetOrCreateCollection; for in-memory stores a fresh collection is created.
func Open(opts Options) (*Store, error) {
	factory := opts.NewEmbeddingFunc
	if factory == nil {
		factory = defaultFactory(opts.Backend, opts.APIKey)
	}
	base := factory(opts.Model, opts.URL)
	prefixes := PrefixesForModel(opts.Model)
	docEmbed := WithPrefix(base, prefixes.Document)
	queryEmbed := WithPrefix(base, prefixes.Query)

	name := opts.Collection
	if name == "" {
		name = "default"
	}

	var (
		db         *chromem.DB
		collection *chromem.Collection
		err        error
	)
	if opts.Persistent {
		db, err = chromem.NewPersistentDB(opts.Path, opts.Compress)
		if err != nil {
			return nil, err
		}
		collection, err = db.GetOrCreateCollection(name, nil, docEmbed)
	} else {
		db = chromem.NewDB()
		collection, err = db.CreateCollection(name, nil, docEmbed)
	}
	if err != nil {
		return nil, err
	}

	return &Store{db: db, collection: collection, queryEmbed: queryEmbed}, nil
}

// AddDocuments embeds and stores documents with the given concurrency.
func (s *Store) AddDocuments(ctx context.Context, docs []chromem.Document, concurrency int) error {
	return s.collection.AddDocuments(ctx, docs, concurrency)
}

// AddDocument embeds and stores a single document.
func (s *Store) AddDocument(ctx context.Context, doc chromem.Document) error {
	return s.collection.AddDocument(ctx, doc)
}

// Delete removes documents by ID.
func (s *Store) Delete(ctx context.Context, ids ...string) error {
	return s.collection.Delete(ctx, nil, nil, ids...)
}

// GetByID returns the stored document with the given ID, or an error when the
// ID is not present in the collection.
func (s *Store) GetByID(ctx context.Context, id string) (chromem.Document, error) {
	return s.collection.GetByID(ctx, id)
}

// Count returns the number of documents currently in the collection.
func (s *Store) Count() int {
	return s.collection.Count()
}

// Query embeds text with the model's query prefix and returns the nResults
// nearest documents. Callers must ensure 1 <= nResults <= Count(); chromem
// errors otherwise.
func (s *Store) Query(ctx context.Context, text string, nResults int) ([]chromem.Result, error) {
	vec, err := s.EmbedQuery(ctx, text)
	if err != nil {
		return nil, err
	}
	return s.Search(ctx, vec, nResults)
}

// EmbedQuery embeds text with the model's query prefix. Split from Query so
// callers can run the (network) embedding outside a lock and do the in-memory
// search under it.
func (s *Store) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	if s.queryEmbed == nil {
		return nil, fmt.Errorf("store has no query embedding func")
	}
	return s.queryEmbed(ctx, text)
}

// Search runs the in-memory cosine search over an already-embedded query
// vector. Pure CPU, no network: safe to call under a caller-held lock.
// Callers must ensure 1 <= nResults <= Count(); chromem errors otherwise.
func (s *Store) Search(ctx context.Context, queryEmbedding []float32, nResults int) ([]chromem.Result, error) {
	if s.queryEmbed == nil {
		return s.collection.Query(ctx, "", nResults, nil, nil)
	}
	if len(queryEmbedding) == 0 {
		return nil, fmt.Errorf("query embedding is empty")
	}
	return s.collection.QueryEmbedding(ctx, queryEmbedding, nResults, nil, nil)
}
