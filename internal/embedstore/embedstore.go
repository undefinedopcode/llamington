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
	"strings"

	"github.com/philippgille/chromem-go"
)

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
	// NewEmbeddingFunc overrides the base embedding-func factory. When nil,
	// chromem's Ollama backend is used.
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

// Open builds the embedding funcs and creates (or opens) the collection.
// For persistent stores an existing collection is reused via
// GetOrCreateCollection; for in-memory stores a fresh collection is created.
func Open(opts Options) (*Store, error) {
	factory := opts.NewEmbeddingFunc
	if factory == nil {
		factory = chromem.NewEmbeddingFuncOllama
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
	if s.queryEmbed == nil {
		return s.collection.Query(ctx, text, nResults, nil, nil)
	}
	vec, err := s.queryEmbed(ctx, text)
	if err != nil {
		return nil, err
	}
	return s.collection.QueryEmbedding(ctx, vec, nResults, nil, nil)
}
