// Package modeldetect probes the local machine for reachable LLM providers and
// the models they expose, so a user with an empty config can be handed a
// working models[] list instead of having to author one by hand.
//
// Three rules shape the design:
//
//   - Never spend tokens. Every probe is a free listing endpoint or a local
//     read. There is deliberately no code path that issues a chat completion.
//   - Never fail the caller. A dead daemon or an expired key downgrades to a
//     human-readable reason on the Report; it is not an error.
//   - Never print key material. Reports say "set", never a prefix or a length.
//
// Providers differ enormously in what metadata they return. Ollama, xAI,
// Mistral, Anthropic, Groq and Gemini all report an exact context window in the
// same call that lists models; OpenAI reports nothing beyond an id. Candidates
// therefore carry the Confidence of their ContextSize so callers can tell a
// measured window from a guess.
package modeldetect

import (
	"context"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Confidence records where a Candidate's ContextSize came from. Callers use it
// to decide how loudly to caveat a number, and to prefer a better source when
// the same model is reported twice.
type Confidence int

const (
	// ConfUnknown means no context size was determined at all.
	ConfUnknown Confidence = iota
	// ConfFallback is the blanket default, used when nothing else answered.
	ConfFallback
	// ConfTable is a value from the bundled static table.
	ConfTable
	// ConfDerived is a value from a third-party catalog (OpenRouter).
	ConfDerived
	// ConfExact is a value the provider itself reported.
	ConfExact
)

// String renders the confidence for the human-readable report.
func (c Confidence) String() string {
	switch c {
	case ConfExact:
		return "exact"
	case ConfDerived:
		return "derived"
	case ConfTable:
		return "table"
	case ConfFallback:
		return "default"
	default:
		return "unknown"
	}
}

// DefaultContextSize mirrors the bridge's blanket fallback for a model whose
// window could not be determined by any other means.
const DefaultContextSize = 32768

// Candidate is one model a prober found, described well enough to become a
// config.ModelConfig entry.
type Candidate struct {
	// Spec is the provider-prefixed model id, e.g. "ollama:granite4:latest".
	Spec string
	// Name is the suggested short name for the config entry.
	Name string
	// ProviderURL pins the endpoint for specs that do not resolve to their
	// provider's default host — an OpenAI-compatible service such as Groq or a
	// local inference server. Empty means the default for the spec's prefix.
	ProviderURL string
	// ContextSize is the model's input window in tokens; 0 when unknown.
	ContextSize int
	// ContextConf records where ContextSize came from.
	ContextConf Confidence
	// Vision reports image input support. Nil when the provider did not say,
	// matching config.ModelConfig's tri-state field.
	Vision *bool
	// Tools reports whether the model can call tools. A model that cannot is
	// close to useless to Llamington and is filtered out of the proposal.
	Tools bool
	// Reasoning reports extended-thinking support, for display only.
	Reasoning bool
	// Embedding marks an embedding-only model, which is never a chat candidate.
	Embedding bool
	// Deprecated marks a model the provider has flagged for removal.
	Deprecated bool
	// Local marks a model whose weights live on this machine, so the proposal
	// can prefer it over a metered cloud endpoint.
	Local bool
	// Provider is the name of the prober that found this model. Set by the
	// runner, not by probers themselves.
	Provider string
	// Aliases are other ids the provider publishes for the same model. Used to
	// collapse duplicate entries — Mistral, for instance, lists both
	// "codestral-2508" and its "codestral-latest" alias as separate models.
	Aliases []string
	// Source names the prober or catalog that produced the metadata.
	Source string
	// Note carries a short human remark shown in the report.
	Note string
	// Released is the provider's release timestamp, used to rank newer models
	// first. Zero when unknown.
	Released time.Time
}

// ProviderResult is one prober's outcome. A prober that could not run is not an
// error: Available is false and Reason explains why, which is what the report
// shows the user.
type ProviderResult struct {
	Provider   string
	Available  bool
	Reason     string
	Candidates []Candidate
	Err        error
	Elapsed    time.Duration
}

// Report is the full outcome of a detection run.
type Report struct {
	Results []ProviderResult
	Elapsed time.Duration
}

// Candidates flattens every available provider's candidates into one slice,
// ranked by Rank.
func (r Report) Candidates() []Candidate {
	var out []Candidate
	for _, res := range r.Results {
		out = append(out, res.Candidates...)
	}
	Rank(out)
	return out
}

// Prober probes one provider. Implementations must be safe to run concurrently
// and must respect ctx cancellation.
type Prober interface {
	// Name is the provider label used in the report, e.g. "ollama".
	Name() string
	// Available reports whether this provider is reachable, plus a
	// human-readable reason when it is not ("no OPENAI_API_KEY", "daemon not
	// running on :11434"). It must be cheap: no network calls where a local
	// check will do.
	Available(ctx context.Context) (bool, string)
	// Probe enumerates models. It is only called when Available returned true.
	Probe(ctx context.Context) ([]Candidate, error)
}

// Options tunes a detection run.
type Options struct {
	// HTTPClient is used by every network-based prober. Nil means a client with
	// CloudTimeout.
	HTTPClient *http.Client
	// LocalTimeout bounds probes against loopback endpoints.
	LocalTimeout time.Duration
	// CloudTimeout bounds probes against remote APIs.
	CloudTimeout time.Duration
	// Catalog supplies context sizes for providers that do not report their
	// own. Nil disables enrichment entirely.
	Catalog *Catalog
	// Env reads environment variables. Nil means os.Getenv. Injectable so
	// tests do not have to mutate the real environment.
	Env func(string) string
}

func (o *Options) withDefaults() {
	if o.LocalTimeout <= 0 {
		o.LocalTimeout = 3 * time.Second
	}
	if o.CloudTimeout <= 0 {
		o.CloudTimeout = 10 * time.Second
	}
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{Timeout: o.CloudTimeout}
	}
	if o.Env == nil {
		o.Env = getenv
	}
}

// Detect runs every prober concurrently and returns a Report. It never returns
// an error: an unreachable provider is reported, not raised. The only way to
// stop it early is to cancel ctx.
func Detect(ctx context.Context, opts Options) Report {
	opts.withDefaults()
	return Run(ctx, DefaultProbers(opts), opts)
}

// DetectAll is the convenience entry point used by the CLI, the /detect slash
// command and the first-run wizard: the standard prober set with catalog
// enrichment enabled. allowNetwork=false keeps the catalog offline, answering
// only from the static table and any cache already on disk.
func DetectAll(ctx context.Context, allowNetwork bool) Report {
	opts := Options{Catalog: NewCatalog(nil, allowNetwork)}
	return Detect(ctx, opts)
}

// Run executes the given probers concurrently. Exported separately from Detect
// so tests can supply their own set.
func Run(ctx context.Context, probers []Prober, opts Options) Report {
	opts.withDefaults()

	start := time.Now()
	results := make([]ProviderResult, len(probers))

	var wg sync.WaitGroup
	for i, p := range probers {
		wg.Add(1)
		go func(i int, p Prober) {
			defer wg.Done()
			results[i] = runOne(ctx, p, opts)
		}(i, p)
	}
	wg.Wait()

	// Enrichment runs after the fan-out because the catalog is fetched once and
	// shared, and because it only needs to touch the gaps the probers left.
	if opts.Catalog != nil {
		for i := range results {
			enrich(ctx, results[i].Candidates, opts.Catalog)
		}
	}

	for i := range results {
		Rank(results[i].Candidates)
	}

	return Report{Results: results, Elapsed: time.Since(start)}
}

// runOne runs a single prober, converting a panic or an error into a reported
// failure rather than letting it escape. A misbehaving prober must not be able
// to take down a first-run wizard.
func runOne(ctx context.Context, p Prober, opts Options) (res ProviderResult) {
	res.Provider = p.Name()
	start := time.Now()
	defer func() {
		res.Elapsed = time.Since(start)
		if r := recover(); r != nil {
			res.Available = false
			res.Reason = "probe panicked"
			res.Candidates = nil
		}
	}()

	ok, reason := p.Available(ctx)
	if !ok {
		res.Reason = reason
		return res
	}
	res.Available = true

	cands, err := p.Probe(ctx)
	if err != nil {
		res.Err = err
		res.Reason = err.Error()
		return res
	}
	for i := range cands {
		cands[i].Provider = res.Provider
	}
	res.Candidates = cands
	return res
}

// enrich fills in context sizes the provider did not report, consulting the
// catalog. It only ever improves a candidate: a value the provider stated
// exactly is never overwritten.
func enrich(ctx context.Context, cands []Candidate, cat *Catalog) {
	for i := range cands {
		c := &cands[i]
		if c.ContextConf >= ConfExact && c.ContextSize > 0 {
			continue
		}
		size, conf, src := cat.ContextSize(ctx, c.Spec)
		if size > 0 && conf > c.ContextConf {
			c.ContextSize = size
			c.ContextConf = conf
			if c.Source == "" {
				c.Source = src
			} else if src != "" {
				c.Source = c.Source + "+" + src
			}
		}
		if c.Vision == nil {
			if v, ok := cat.Vision(ctx, c.Spec); ok {
				c.Vision = &v
			}
		}
		if !c.Tools {
			if t, ok := cat.Tools(ctx, c.Spec); ok && t {
				c.Tools = true
			}
		}
	}
}

// Rank sorts candidates into the order a user most likely wants to see them:
// usable before unusable, Ollama before the metered APIs, local weights before
// remote ones, newer before older, then by name for stability.
func Rank(cands []Candidate) {
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.Deprecated != b.Deprecated {
			return !a.Deprecated
		}
		if a.Tools != b.Tools {
			return a.Tools
		}
		// Ollama outranks the cloud APIs even for the models it serves
		// remotely: it is the endpoint the user has already chosen and paid
		// for, so a model reachable through it should not be offered as
		// somebody else's metered API call.
		if ao, bo := fromOllama(a), fromOllama(b); ao != bo {
			return ao
		}
		if a.Local != b.Local {
			return a.Local
		}
		if !a.Released.Equal(b.Released) {
			return a.Released.After(b.Released)
		}
		return a.Spec < b.Spec
	})
}

// Chat reports whether a candidate is usable as a Llamington chat model.
// Embedding-only models and models without tool support are excluded: the agent
// loop is built on tool calling, so a completion-only model fails on its first
// turn rather than degrading gracefully.
func (c Candidate) Chat() bool {
	return !c.Embedding && c.Tools
}
