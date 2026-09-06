package modeldetect

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// OpenRouterURL is the public model catalog. It needs no API key, which is the
// whole reason it is useful here: it can fill in metadata for providers whose
// own listing endpoints are thin (notably OpenAI, which returns nothing beyond
// an id) without the user holding an OpenRouter account.
//
// Its numbers reflect OpenRouter's own routing configuration and can differ
// from or lag the first-party limit, so anything sourced from it is recorded as
// ConfDerived, never ConfExact.
const OpenRouterURL = "https://openrouter.ai/api/v1/models"

// catalogCacheTTL bounds how long a fetched catalog is reused. The list changes
// on the order of days, and a stale context window is far cheaper than a
// network call on every session setup.
const catalogCacheTTL = 24 * time.Hour

// Catalog resolves model metadata that a provider did not report itself. It
// consults, in order: the bundled static table, then the OpenRouter catalog.
// The zero value is not usable — construct one with NewCatalog.
type Catalog struct {
	client *http.Client

	// AllowNetwork gates the OpenRouter lookup. When false the catalog answers
	// only from the static table and any cache already on disk.
	AllowNetwork bool

	// CachePath is where the fetched catalog is persisted. Empty disables
	// persistence (used by tests).
	CachePath string

	// URL is the catalog endpoint; overridable for tests.
	URL string

	once   sync.Once
	mu     sync.RWMutex
	models map[string]catalogEntry
	err    error
}

type catalogEntry struct {
	ContextLength int
	Vision        bool
	Tools         bool
}

// NewCatalog builds a Catalog. allowNetwork=false keeps it entirely offline,
// answering from the static table and any previously cached fetch.
func NewCatalog(client *http.Client, allowNetwork bool) *Catalog {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &Catalog{
		client:       client,
		AllowNetwork: allowNetwork,
		CachePath:    defaultCatalogCachePath(),
		URL:          OpenRouterURL,
	}
}

func defaultCatalogCachePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".llamington", "cache", "openrouter-models.json")
}

// ContextSize resolves a context window for the given provider-prefixed model
// spec. It returns the size, the confidence tier it came from, and a short
// source label for the report. A zero size means nothing was found.
func (c *Catalog) ContextSize(ctx context.Context, spec string) (int, Confidence, string) {
	if n, ok := staticContextSize(spec); ok {
		return n, ConfTable, "static"
	}
	if e, ok := c.lookup(ctx, spec); ok && e.ContextLength > 0 {
		return e.ContextLength, ConfDerived, "openrouter"
	}
	return 0, ConfUnknown, ""
}

// Vision reports image-input support from the catalog. The bool result is only
// meaningful when ok is true.
func (c *Catalog) Vision(ctx context.Context, spec string) (v bool, ok bool) {
	e, found := c.lookup(ctx, spec)
	if !found {
		return false, false
	}
	return e.Vision, true
}

// Tools reports tool-calling support from the catalog.
func (c *Catalog) Tools(ctx context.Context, spec string) (t bool, ok bool) {
	e, found := c.lookup(ctx, spec)
	if !found {
		return false, false
	}
	return e.Tools, true
}

// lookup finds a catalog entry for a Llamington model spec, loading the catalog
// on first use.
func (c *Catalog) lookup(ctx context.Context, spec string) (catalogEntry, bool) {
	c.load(ctx)

	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.models) == 0 {
		return catalogEntry{}, false
	}

	for _, id := range openRouterIDs(spec) {
		if e, ok := c.models[id]; ok {
			return e, true
		}
	}

	// Last resort: match on the bare model name after the vendor prefix. This
	// is deliberately the final attempt — it can collide across vendors, so it
	// only runs once the qualified forms have all missed.
	bare := bareModelName(spec)
	if bare == "" {
		return catalogEntry{}, false
	}
	for id, e := range c.models {
		if _, name, ok := strings.Cut(id, "/"); ok && name == bare {
			return e, true
		}
	}
	return catalogEntry{}, false
}

// load populates the catalog exactly once per Catalog value, preferring a fresh
// on-disk cache and falling back to a network fetch.
func (c *Catalog) load(ctx context.Context) {
	c.once.Do(func() {
		if models, ok := c.readCache(); ok {
			c.mu.Lock()
			c.models = models
			c.mu.Unlock()
			return
		}
		if !c.AllowNetwork {
			// A stale cache still beats nothing when we are not allowed to
			// refresh it.
			if models, ok := c.readCacheIgnoringAge(); ok {
				c.mu.Lock()
				c.models = models
				c.mu.Unlock()
			}
			return
		}
		models, err := c.fetch(ctx)
		c.mu.Lock()
		c.models, c.err = models, err
		c.mu.Unlock()
		if err != nil {
			slog.Debug("model catalog fetch failed", "url", c.URL, "err", err)
			return
		}
		c.writeCache(models)
	})
}

// openRouterModel is the subset of OpenRouter's response we consume.
type openRouterModel struct {
	ID           string `json:"id"`
	ContextLen   int    `json:"context_length"`
	Architecture struct {
		InputModalities []string `json:"input_modalities"`
	} `json:"architecture"`
	SupportedParams []string `json:"supported_parameters"`
}

func (c *Catalog) fetch(ctx context.Context) (map[string]catalogEntry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("catalog: unexpected status %d", resp.StatusCode)
	}

	var body struct {
		Data []openRouterModel `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}

	out := make(map[string]catalogEntry, len(body.Data))
	for _, m := range body.Data {
		out[strings.ToLower(m.ID)] = catalogEntry{
			ContextLength: m.ContextLen,
			Vision:        containsFold(m.Architecture.InputModalities, "image"),
			Tools:         containsFold(m.SupportedParams, "tools"),
		}
	}
	return out, nil
}

// cacheFile is the on-disk shape of the persisted catalog.
type cacheFile struct {
	FetchedAt time.Time               `json:"fetchedAt"`
	Models    map[string]catalogEntry `json:"models"`
}

func (c *Catalog) readCache() (map[string]catalogEntry, bool) {
	cf, ok := c.readCacheFile()
	if !ok || time.Since(cf.FetchedAt) > catalogCacheTTL {
		return nil, false
	}
	return cf.Models, true
}

func (c *Catalog) readCacheIgnoringAge() (map[string]catalogEntry, bool) {
	cf, ok := c.readCacheFile()
	if !ok {
		return nil, false
	}
	return cf.Models, true
}

func (c *Catalog) readCacheFile() (cacheFile, bool) {
	if c.CachePath == "" {
		return cacheFile{}, false
	}
	data, err := os.ReadFile(c.CachePath)
	if err != nil {
		return cacheFile{}, false
	}
	var cf cacheFile
	if err := json.Unmarshal(data, &cf); err != nil || len(cf.Models) == 0 {
		return cacheFile{}, false
	}
	return cf, true
}

func (c *Catalog) writeCache(models map[string]catalogEntry) {
	if c.CachePath == "" || len(models) == 0 {
		return
	}
	if err := os.MkdirAll(filepath.Dir(c.CachePath), 0755); err != nil {
		return
	}
	data, err := json.Marshal(cacheFile{FetchedAt: time.Now(), Models: models})
	if err != nil {
		return
	}
	_ = os.WriteFile(c.CachePath, data, 0644)
}

// openRouterIDs maps a Llamington model spec onto the candidate OpenRouter ids
// it might be published under. OpenRouter namespaces by vendor slug, which does
// not always match our provider prefix ("mistral:" vs "mistralai/", "xai:" vs
// "x-ai/"), so several forms are tried in order.
func openRouterIDs(spec string) []string {
	provider, model, ok := strings.Cut(strings.ToLower(spec), ":")
	if !ok {
		return nil
	}
	// Ollama specs may carry a tag ("granite4:latest"); Cut above already split
	// on the first colon, so model still holds it. Drop the tag for matching.
	model = strings.TrimSuffix(model, ":latest")

	var vendors []string
	switch provider {
	case "openai":
		vendors = []string{"openai"}
	case "anthropic", "claude", "claude-code":
		vendors = []string{"anthropic"}
	case "mistral":
		vendors = []string{"mistralai", "mistral"}
	case "xai":
		vendors = []string{"x-ai", "xai"}
	case "groq":
		// Groq serves other vendors' weights; there is no "groq/" namespace.
		vendors = []string{"meta-llama", "google", "mistralai", "qwen"}
	case "ollama":
		// Local ollama models already report an exact window, so the catalog is
		// only a backstop for cloud-hosted ones. Their names are upstream
		// model names without a vendor, so only the bare-name fallback applies.
		return nil
	default:
		vendors = []string{provider}
	}

	out := make([]string, 0, len(vendors))
	for _, v := range vendors {
		out = append(out, v+"/"+model)
	}
	return out
}

// bareModelName returns the model portion of a spec with any provider prefix
// and ollama-style tag removed.
func bareModelName(spec string) string {
	s := strings.ToLower(spec)
	if _, rest, ok := strings.Cut(s, ":"); ok {
		s = rest
	}
	s = strings.TrimSuffix(s, ":latest")
	if i := strings.IndexByte(s, ':'); i > 0 {
		s = s[:i]
	}
	return s
}

func containsFold(hay []string, needle string) bool {
	for _, h := range hay {
		if strings.EqualFold(h, needle) {
			return true
		}
	}
	return false
}

// --- static table ---------------------------------------------------------

// claudeDefaultContext is the window the Claude Code CLI assumes for a model it
// does not recognise, per its own unrecognised-model diagnostic. It is also the
// right default for the alias forms, none of which report a window anywhere.
const claudeDefaultContext = 200000

// claudeLongContext is what the CLI's documented "[1m]" model-name suffix
// selects.
const claudeLongContext = 1000000

// staticContextSize is the bundled table. It is deliberately tiny and covers
// only what cannot be discovered any other way — the "claude:" aliases, which
// the CLI exposes no listing command for.
//
// It does NOT try to enumerate OpenAI's windows: those change with every model
// release, a hardcoded list goes stale silently, and OpenRouter already answers
// the question without a key. A wrong number here would be worse than no
// number, because it would outrank the catalog.
func staticContextSize(spec string) (int, bool) {
	s := strings.ToLower(strings.TrimSpace(spec))
	provider, model, ok := strings.Cut(s, ":")
	if !ok {
		return 0, false
	}
	if provider != "claude" && provider != "claude-code" {
		return 0, false
	}
	if strings.HasSuffix(model, "[1m]") {
		return claudeLongContext, true
	}
	if model == "" {
		return 0, false
	}
	return claudeDefaultContext, true
}

// ClaudeAliases are the model names the Claude Code CLI documents in its
// --help output. The CLI has no listing command, so this is the only way to
// offer the user a choice rather than a blank.
var ClaudeAliases = []string{"opus", "sonnet", "haiku", "fable"}

// ClaudeLongContextSuffix is the model-name suffix the CLI documents for
// selecting the 1M-token window instead of the 200k it otherwise assumes.
const ClaudeLongContextSuffix = "[1m]"

// ClaudeLongContextAliases are the aliases proposed in their [1m] form. It is
// deliberately not every alias: haiku[1m] is rejected at request time with "the
// long context beta is not yet available for this subscription", so offering it
// would write a config entry that fails on its first turn.
var ClaudeLongContextAliases = []string{"opus", "fable"}

// claudeSpec builds the model spec to propose for an alias, preferring the
// long-context form where the CLI accepts it. The suffix costs nothing to ask
// for and five times the window is the better default; without it the CLI
// auto-compacts the session down to 200k.
func claudeSpec(alias string) string {
	if containsFold(ClaudeLongContextAliases, alias) {
		return "claude:" + alias + ClaudeLongContextSuffix
	}
	return "claude:" + alias
}
