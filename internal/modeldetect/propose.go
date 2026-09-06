package modeldetect

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/config"
)

// MaxProposed caps how many models a first-run proposal offers. A user with a
// full cloud key set can see several hundred candidates, which is not a config
// so much as a wall of text; the ranking already puts the good ones first.
const MaxProposed = 24

// Proposal is a config the user can accept, reject, or edit. It is deliberately
// a separate type from config.Config: nothing is written until the user says so.
type Proposal struct {
	// Models is the suggested models[] list, already ranked and deduplicated.
	Models []config.ModelConfig
	// Default is the Name of the entry recommended as the starting model.
	Default string
	// Candidates is the metadata behind Models, index-aligned, for rendering.
	Candidates []Candidate
	// Report is the detection run that produced this proposal.
	Report Report
	// Truncated is how many usable candidates were dropped by MaxProposed.
	Truncated int
}

// Empty reports whether the proposal has nothing to offer.
func (p Proposal) Empty() bool { return len(p.Models) == 0 }

// Propose turns a detection Report into a config proposal: filter to usable
// chat models, dedupe, cap, name them uniquely, and pick a default.
func Propose(r Report) Proposal {
	usable := make([]Candidate, 0)
	for _, c := range r.Candidates() {
		if !c.Chat() || c.Deprecated {
			continue
		}
		usable = append(usable, c)
	}
	usable = dedupe(usable)
	usable = dropAliases(usable)
	usable = preferOllama(usable)
	usable = interleaveByProvider(usable)

	p := Proposal{Report: r}
	if len(usable) > MaxProposed {
		p.Truncated = len(usable) - MaxProposed
		usable = usable[:MaxProposed]
	}

	names := make(map[string]int, len(usable))
	for _, c := range usable {
		m := config.ModelConfig{
			Name:        uniqueName(names, c.Name),
			Model:       c.Spec,
			ProviderURL: c.ProviderURL,
			ContextSize: c.ContextSize,
		}
		// Only record vision when the provider actually answered. Writing a
		// speculative false would suppress the vision proxy for a model that
		// can in fact see.
		if c.Vision != nil {
			v := *c.Vision
			m.Vision = &v
		}
		p.Models = append(p.Models, m)
		p.Candidates = append(p.Candidates, c)
	}

	if len(p.Models) > 0 {
		p.Default = p.Models[0].Name
	}
	return p
}

// dedupe collapses candidates that resolve to the same model spec, keeping the
// one whose context size is better attested. The same model legitimately shows
// up twice — a local ollama copy and a cloud endpoint, say — and the ranking
// has already put the preferred one first.
func dedupe(cands []Candidate) []Candidate {
	seen := make(map[string]int, len(cands))
	out := make([]Candidate, 0, len(cands))
	for _, c := range cands {
		key := strings.ToLower(c.Spec)
		if i, ok := seen[key]; ok {
			if c.ContextConf > out[i].ContextConf {
				out[i] = c
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, c)
	}
	return out
}

// dropAliases removes candidates that are merely another name for a model
// already in the list. Mistral publishes each alias as its own entry, so an
// unfiltered proposal offers "codestral-2508", "codestral-latest" and
// "mistral-code-latest" as three separate models when they are one.
//
// The highest-ranked member of each alias group wins and consumes the rest.
// This must be a single greedy pass rather than a "collect all claims, then
// filter": alias relationships are mutual (A lists B, B lists A), so a
// two-phase filter claims every model in the group and drops the lot.
func dropAliases(cands []Candidate) []Candidate {
	consumed := make(map[string]bool, len(cands))
	out := make([]Candidate, 0, len(cands))

	for _, c := range cands {
		// Alias groups are scoped by the model spec's own prefix, not by the
		// prober that found it: one prober can emit several prefixes (Groq and
		// local servers both produce "openai:" specs), and "ollama:llama3" and
		// "openai:llama3" are genuinely different models.
		prefix := specPrefix(c.Spec)
		key := aliasKey(prefix, bareModelName(c.Spec))
		if consumed[key] {
			continue
		}
		out = append(out, c)
		consumed[key] = true
		for _, a := range c.Aliases {
			consumed[aliasKey(prefix, a)] = true
		}
	}
	return out
}

func aliasKey(prefix, model string) string {
	return strings.ToLower(prefix + ":" + model)
}

// preferOllama drops a cloud-API candidate when the same model is also reachable
// through the Ollama daemon. Both routes work, but Ollama is the one the user
// has already set up — local weights or their own subscription — so offering the
// third-party API copy alongside it spends a capped proposal slot on the worse
// of two identical choices, and (as with "glm-5-2" arriving under mistral:)
// files a model under a provider the user does not think of it as belonging to.
//
// Only Ollama wins this way: two cloud providers serving the same weights are
// left alone, since there is no reason to prefer either.
func preferOllama(cands []Candidate) []Candidate {
	served := make(map[string]bool, len(cands))
	for _, c := range cands {
		if fromOllama(c) {
			served[normalizedModelName(c.Spec)] = true
		}
	}
	if len(served) == 0 {
		return cands
	}

	out := make([]Candidate, 0, len(cands))
	for _, c := range cands {
		if !fromOllama(c) && served[normalizedModelName(c.Spec)] {
			continue
		}
		out = append(out, c)
	}
	return out
}

// fromOllama reports whether a candidate is served by the Ollama daemon. It
// keys on the spec rather than the prober name so it holds for a candidate
// assembled by hand, and because the spec prefix is what actually routes the
// request at run time.
func fromOllama(c Candidate) bool { return specPrefix(strings.ToLower(c.Spec)) == "ollama" }

// normalizedModelName reduces a spec to a comparable identity — no provider
// prefix, no Ollama tag, punctuation folded — so that the same model published
// under different house styles compares equal. Ollama tags GLM 5.2 as
// "glm-5.2:cloud" where Mistral lists it as "glm-5-2".
func normalizedModelName(spec string) string {
	s := bareModelName(spec)
	s = strings.ReplaceAll(s, ".", "-")
	s = strings.ReplaceAll(s, "_", "-")
	return s
}

// specPrefix returns the provider portion of a model spec ("ollama" for
// "ollama:granite4:latest").
func specPrefix(spec string) string {
	if p, _, ok := strings.Cut(spec, ":"); ok {
		return p
	}
	return spec
}

// interleaveByProvider round-robins candidates across providers so the capped
// proposal shows a representative sample rather than whichever provider happens
// to expose the most models. Without it a single cloud account with 50 models
// crowds out the local Ollama daemon and the Claude CLI entirely.
//
// Within each provider the existing rank order is preserved, so each round
// contributes that provider's next-best model.
func interleaveByProvider(cands []Candidate) []Candidate {
	if len(cands) == 0 {
		return cands
	}

	order := make([]string, 0, 8)
	groups := make(map[string][]Candidate, 8)
	for _, c := range cands {
		if _, seen := groups[c.Provider]; !seen {
			order = append(order, c.Provider)
		}
		groups[c.Provider] = append(groups[c.Provider], c)
	}

	out := make([]Candidate, 0, len(cands))
	for len(out) < len(cands) {
		progressed := false
		for _, p := range order {
			g := groups[p]
			if len(g) == 0 {
				continue
			}
			out = append(out, g[0])
			groups[p] = g[1:]
			progressed = true
		}
		if !progressed {
			break
		}
	}
	return out
}

// uniqueName resolves short-name collisions across providers by suffixing a
// counter, so "/model <name>" stays unambiguous.
func uniqueName(seen map[string]int, name string) string {
	if name == "" {
		name = "model"
	}
	n, ok := seen[name]
	if !ok {
		seen[name] = 1
		return name
	}
	for {
		n++
		candidate := fmt.Sprintf("%s-%d", name, n)
		if _, taken := seen[candidate]; !taken {
			seen[name] = n
			seen[candidate] = 1
			return candidate
		}
	}
}

// Apply writes the proposal into cfg. Existing entries are preserved: a model
// already in the config is never replaced, so re-running detection on a tuned
// config adds what is new without discarding hand-set context sizes. It returns
// the number of entries added.
func (p Proposal) Apply(cfg *config.Config) int {
	clearPlaceholder(cfg)

	existing := make(map[string]bool, len(cfg.Models))
	names := make(map[string]int, len(cfg.Models))
	for _, m := range cfg.Models {
		existing[strings.ToLower(m.Model)] = true
		names[m.Name] = 1
	}

	added := 0
	for _, m := range p.Models {
		if existing[strings.ToLower(m.Model)] {
			continue
		}
		m.Name = uniqueName(names, m.Name)
		cfg.Models = append(cfg.Models, m)
		existing[strings.ToLower(m.Model)] = true
		added++
	}

	// Only claim the default slot on a config that had no models at all;
	// otherwise the user's existing choice stands.
	if cfg.Model == "" && len(cfg.Models) > 0 {
		cfg.Model = cfg.Models[0].Model
	}
	return added
}

// clearPlaceholder drops the synthesized entry a never-saved config carries.
//
// Loading a config with no models[] synthesizes one from the built-in default
// model spec, so "brand new" does not look empty. That placeholder is a guess
// about a machine nothing had yet examined, and leaving it in place is actively
// harmful: it shadows the detected entry for the same model (losing its context
// size), and if the model is not installed it leaves the config pointing at
// something that cannot run.
//
// It is only removed when it is the sole entry and still untouched — any
// customisation, or any second model, means the user has curated this list and
// it is not ours to prune.
func clearPlaceholder(cfg *config.Config) {
	if len(cfg.Models) != 1 {
		return
	}
	m := cfg.Models[0]
	if m.Model != config.DefaultModel || m.ContextSize != 0 || m.ProviderURL != "" || m.Vision != nil {
		return
	}
	cfg.Models = nil
	if cfg.Model == config.DefaultModel {
		cfg.Model = ""
	}
}

// --- rendering ------------------------------------------------------------

// FormatReport renders the provider-level outcome: what was found, and for
// everything that was not, why. The "why" is the useful half for a user who
// expected a provider to show up.
func FormatReport(r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Provider detection (%s):\n", r.Elapsed.Round(time.Millisecond*10))

	results := append([]ProviderResult(nil), r.Results...)
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Available != results[j].Available {
			return results[i].Available
		}
		return results[i].Provider < results[j].Provider
	})

	for _, res := range results {
		switch {
		case res.Available && len(res.Candidates) > 0:
			fmt.Fprintf(&b, "  ✓ %-13s %d model(s)\n", res.Provider, len(res.Candidates))
		case res.Available:
			fmt.Fprintf(&b, "  ✓ %-13s reachable, no usable models\n", res.Provider)
		default:
			reason := res.Reason
			if reason == "" {
				reason = "unavailable"
			}
			fmt.Fprintf(&b, "  · %-13s %s\n", res.Provider, reason)
		}
	}
	return b.String()
}

// FormatProposal renders the models a proposal would write, annotating each
// context size with the confidence tier it came from so a guessed number is
// visibly different from a measured one.
func FormatProposal(p Proposal) string {
	if p.Empty() {
		return "No usable models detected.\n"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Proposed models (%d):\n", len(p.Models))
	for i, m := range p.Models {
		c := p.Candidates[i]

		ctx := "unknown"
		if m.ContextSize > 0 {
			ctx = fmt.Sprintf("%s (%s)", humanTokens(m.ContextSize), c.ContextConf)
		}

		var flags []string
		if c.Local {
			flags = append(flags, "local")
		}
		if c.Vision != nil && *c.Vision {
			flags = append(flags, "vision")
		}
		if c.Reasoning {
			flags = append(flags, "thinking")
		}

		fmt.Fprintf(&b, "  %-24s %-42s ctx %-16s %s\n",
			m.Name, m.Model, ctx, strings.Join(flags, " "))
	}
	if p.Truncated > 0 {
		fmt.Fprintf(&b, "  … and %d more not shown\n", p.Truncated)
	}
	if p.Default != "" {
		fmt.Fprintf(&b, "\nDefault model: %s\n", p.Default)
	}

	if n := countUnknownContext(p); n > 0 {
		fmt.Fprintf(&b, "\n%d model(s) have no known context window and will fall back to %d tokens.\n",
			n, DefaultContextSize)
		b.WriteString("Set contextSize on those entries once you know the real value.\n")
	}
	return b.String()
}

func countUnknownContext(p Proposal) int {
	n := 0
	for _, m := range p.Models {
		if m.ContextSize <= 0 {
			n++
		}
	}
	return n
}

// humanTokens renders a token count the way the number is normally quoted.
// Context windows come in both flavours — 131072 is universally called "128k"
// while 200000 is called "200k" — so binary units are used when the value is an
// exact binary multiple and decimal units otherwise. Dividing everything by
// 1024 would render 200000 as the unrecognisable "195.3k".
func humanTokens(n int) string {
	switch {
	case n >= 1<<20 && n%(1<<20) == 0:
		return fmt.Sprintf("%dM", n/(1<<20))
	case n >= 1024 && n%1024 == 0:
		return fmt.Sprintf("%dk", n/1024)
	case n >= 1_000_000 && n%1_000_000 == 0:
		return fmt.Sprintf("%dM", n/1_000_000)
	case n >= 1000 && n%1000 == 0:
		return fmt.Sprintf("%dk", n/1000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
