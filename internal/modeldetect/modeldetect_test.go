package modeldetect

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/config"
)

// TestHumanTokens covers the two conventions context windows are quoted in:
// binary multiples (131072 is called "128k") and round decimals (200000 is
// called "200k", not "195.3k").
func TestHumanTokens(t *testing.T) {
	cases := []struct {
		in   int
		want string
	}{
		{131072, "128k"},
		{262144, "256k"},
		{1048576, "1M"},
		{200000, "200k"},
		{1000000, "1M"},
		{256000, "250k"}, // 256000 is an exact binary multiple: 250 * 1024
		{500000, "500k"},
		{62500, "62.5k"},
		{2048, "2k"},
		{512, "512"},
	}
	for _, c := range cases {
		if got := humanTokens(c.in); got != c.want {
			t.Errorf("humanTokens(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestDropAliasesMutual is a regression test. Providers list alias
// relationships from both sides (A names B, B names A), so a two-phase
// "collect every claimed name, then filter" implementation marks every model in
// the group as claimed and drops the entire provider. The greedy single pass
// must keep exactly one representative per group.
func TestDropAliases(t *testing.T) {
	cands := []Candidate{
		{Provider: "mistral", Spec: "mistral:codestral-2508", Aliases: []string{"codestral-latest"}},
		{Provider: "mistral", Spec: "mistral:codestral-latest", Aliases: []string{"codestral-2508"}},
		{Provider: "mistral", Spec: "mistral:ministral-8b", Aliases: nil},
	}

	got := dropAliases(cands)
	if len(got) != 2 {
		t.Fatalf("dropAliases kept %d candidates, want 2: %+v", len(got), specs(got))
	}
	if got[0].Spec != "mistral:codestral-2508" {
		t.Errorf("expected the first-ranked alias-group member to survive, got %q", got[0].Spec)
	}
	if got[1].Spec != "mistral:ministral-8b" {
		t.Errorf("unaliased model was dropped: %v", specs(got))
	}
}

// TestDropAliasesScopedByProvider checks that an alias claim from one provider
// cannot suppress a same-named model on another.
func TestDropAliasesScopedByProvider(t *testing.T) {
	cands := []Candidate{
		{Provider: "mistral", Spec: "mistral:small", Aliases: []string{"tiny"}},
		{Provider: "xai", Spec: "xai:tiny"},
	}
	if got := dropAliases(cands); len(got) != 2 {
		t.Errorf("cross-provider alias suppression: got %v, want both kept", specs(got))
	}
}

// TestInterleaveByProvider verifies a provider with many models cannot crowd
// the others out of a capped proposal.
func TestInterleaveByProvider(t *testing.T) {
	var cands []Candidate
	for i := 0; i < 5; i++ {
		cands = append(cands, Candidate{Provider: "mistral", Spec: "mistral:m"})
	}
	cands = append(cands,
		Candidate{Provider: "ollama", Spec: "ollama:a"},
		Candidate{Provider: "claude-code", Spec: "claude:opus"},
	)

	got := interleaveByProvider(cands)
	if len(got) != len(cands) {
		t.Fatalf("interleave lost candidates: got %d, want %d", len(got), len(cands))
	}
	// The first three must be one from each provider.
	seen := map[string]bool{}
	for _, c := range got[:3] {
		seen[c.Provider] = true
	}
	if len(seen) != 3 {
		t.Errorf("first three entries came from %d provider(s), want 3: %v", len(seen), specs(got[:3]))
	}
}

// TestProposeFiltersUnusable checks that models the agent loop cannot drive are
// kept out of a proposal: embedding models and completion-only models.
func TestProposeFiltersUnusable(t *testing.T) {
	report := Report{Results: []ProviderResult{{
		Provider:  "ollama",
		Available: true,
		Candidates: []Candidate{
			{Provider: "ollama", Spec: "ollama:chat", Name: "chat", Tools: true},
			{Provider: "ollama", Spec: "ollama:embed", Name: "embed", Embedding: true},
			{Provider: "ollama", Spec: "ollama:completion-only", Name: "co"},
			{Provider: "ollama", Spec: "ollama:old", Name: "old", Tools: true, Deprecated: true},
		},
	}}}

	p := Propose(report)
	if len(p.Models) != 1 {
		t.Fatalf("Propose kept %d models, want 1: %+v", len(p.Models), p.Models)
	}
	if p.Models[0].Model != "ollama:chat" {
		t.Errorf("kept the wrong model: %q", p.Models[0].Model)
	}
	if p.Default != "chat" {
		t.Errorf("Default = %q, want %q", p.Default, "chat")
	}
}

// TestProposeUniqueNames checks that a short-name collision across providers is
// resolved, so /model <name> stays unambiguous. The two providers are both
// cloud APIs on purpose: pairing one with ollama: would exercise preferOllama
// instead, which collapses the duplicate before naming ever happens.
func TestProposeUniqueNames(t *testing.T) {
	report := Report{Results: []ProviderResult{{
		Provider:  "a",
		Available: true,
		Candidates: []Candidate{
			{Provider: "a", Spec: "mistral:llama3", Name: "llama3", Tools: true},
			{Provider: "a", Spec: "openai:llama3", Name: "llama3", Tools: true},
		},
	}}}

	p := Propose(report)
	if len(p.Models) != 2 {
		t.Fatalf("got %d models, want 2", len(p.Models))
	}
	if p.Models[0].Name == p.Models[1].Name {
		t.Errorf("duplicate names not resolved: both %q", p.Models[0].Name)
	}
}

// TestApplyClearsPlaceholder covers the trap that a "brand new" config is never
// actually empty: loading one synthesizes a single entry for the built-in
// default model. Left in place it shadows the detected entry for the same
// model, which is how the real context size gets lost.
func TestApplyClearsPlaceholder(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Models = []config.ModelConfig{{Name: "latest", Model: config.DefaultModel}}

	p := Proposal{Models: []config.ModelConfig{
		{Name: "granite4", Model: config.DefaultModel, ContextSize: 131072},
		{Name: "opus", Model: "claude:opus", ContextSize: 200000},
	}}

	added := p.Apply(cfg)
	if added != 2 {
		t.Errorf("Apply added %d, want 2", added)
	}
	if len(cfg.Models) != 2 {
		t.Fatalf("config has %d models, want 2: %+v", len(cfg.Models), cfg.Models)
	}
	if cfg.Models[0].ContextSize != 131072 {
		t.Errorf("placeholder shadowed the detected entry; contextSize = %d, want 131072",
			cfg.Models[0].ContextSize)
	}
}

// TestApplyKeepsCuratedConfig checks the opposite case: a config the user has
// touched is never pruned, and existing entries are never overwritten.
func TestApplyKeepsCuratedConfig(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Models = []config.ModelConfig{
		{Name: "mine", Model: config.DefaultModel, ContextSize: 4096},
	}

	p := Proposal{Models: []config.ModelConfig{
		{Name: "granite4", Model: config.DefaultModel, ContextSize: 131072},
		{Name: "opus", Model: "claude:opus", ContextSize: 200000},
	}}

	added := p.Apply(cfg)
	if added != 1 {
		t.Errorf("Apply added %d, want 1 (the existing model must not be re-added)", added)
	}
	if cfg.Models[0].ContextSize != 4096 {
		t.Errorf("hand-set contextSize was overwritten: got %d, want 4096", cfg.Models[0].ContextSize)
	}
	if cfg.Models[0].Name != "mine" {
		t.Errorf("hand-set name was overwritten: got %q", cfg.Models[0].Name)
	}
}

// TestApplyIsIdempotent checks that re-running detection on an already-detected
// config is a no-op, which is what makes /detect save safe to repeat.
func TestApplyIsIdempotent(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Models = nil

	p := Proposal{Models: []config.ModelConfig{
		{Name: "opus", Model: "claude:opus", ContextSize: 200000},
	}}

	if added := p.Apply(cfg); added != 1 {
		t.Fatalf("first Apply added %d, want 1", added)
	}
	if added := p.Apply(cfg); added != 0 {
		t.Errorf("second Apply added %d, want 0", added)
	}
	if len(cfg.Models) != 1 {
		t.Errorf("config grew to %d models across two applies", len(cfg.Models))
	}
}

// TestPreferOllama covers the case that motivated it: a model the user reaches
// through their Ollama subscription was being proposed as a Mistral API call,
// under a name punctuated differently by each vendor.
func TestPreferOllama(t *testing.T) {
	cands := []Candidate{
		{Provider: "mistral", Spec: "mistral:glm-5-2", Tools: true},
		{Provider: "ollama", Spec: "ollama:glm-5.2:cloud", Tools: true},
		{Provider: "mistral", Spec: "mistral:codestral-2508", Tools: true},
	}

	got := specs(preferOllama(cands))
	want := []string{"ollama:glm-5.2:cloud", "mistral:codestral-2508"}
	if len(got) != len(want) {
		t.Fatalf("preferOllama kept %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("preferOllama kept %v, want %v", got, want)
			break
		}
	}
}

// TestPreferOllamaLeavesCloudPairsAlone checks the preference is one-sided: two
// cloud providers serving the same weights are both kept, because there is no
// reason to pick between them on the user's behalf.
func TestPreferOllamaLeavesCloudPairsAlone(t *testing.T) {
	cands := []Candidate{
		{Provider: "mistral", Spec: "mistral:llama3", Tools: true},
		{Provider: "openai", Spec: "openai:llama3", Tools: true},
	}
	if got := preferOllama(cands); len(got) != 2 {
		t.Errorf("preferOllama dropped a cloud-only duplicate: %v", specs(got))
	}
}

// TestRankPrefersOllama checks an Ollama-served model outranks a cloud API one
// even when Ollama is running it remotely, so the daemon's models lead each
// round of the interleave.
func TestRankPrefersOllama(t *testing.T) {
	cands := []Candidate{
		{Provider: "mistral", Spec: "mistral:big", Tools: true},
		{Provider: "ollama", Spec: "ollama:remote:cloud", Tools: true},
	}
	Rank(cands)
	if cands[0].Spec != "ollama:remote:cloud" {
		t.Errorf("Rank put %q first, want the ollama model", cands[0].Spec)
	}
}

// TestClaudeSpecPrefersLongContext checks the aliases that accept the CLI's
// "[1m]" suffix are proposed in that form. Without it the CLI assumes — and
// auto-compacts to — a 200k window.
func TestClaudeSpecPrefersLongContext(t *testing.T) {
	cases := map[string]string{
		"opus":   "claude:opus[1m]",
		"fable":  "claude:fable[1m]",
		"sonnet": "claude:sonnet",
		// haiku[1m] is rejected by the API, so it must stay plain.
		"haiku": "claude:haiku",
	}
	for alias, want := range cases {
		if got := claudeSpec(alias); got != want {
			t.Errorf("claudeSpec(%q) = %q, want %q", alias, got, want)
		}
	}
	for alias, spec := range cases {
		size, _ := staticContextSize(spec)
		want := claudeDefaultContext
		if containsFold(ClaudeLongContextAliases, alias) {
			want = claudeLongContext
		}
		if size != want {
			t.Errorf("context for %q = %d, want %d", spec, size, want)
		}
	}
}

// TestStaticContextSize covers the claude: aliases, which are the one case no
// listing API can answer: the CLI has no models command at all.
func TestStaticContextSize(t *testing.T) {
	cases := []struct {
		spec string
		want int
		ok   bool
	}{
		{"claude:opus", claudeDefaultContext, true},
		{"claude-code:sonnet", claudeDefaultContext, true},
		{"claude:claude-fable-5[1m]", claudeLongContext, true},
		{"ollama:granite4", 0, false},
		{"openai:gpt-4", 0, false},
		{"claude:", 0, false},
	}
	for _, c := range cases {
		got, ok := staticContextSize(c.spec)
		if ok != c.ok || got != c.want {
			t.Errorf("staticContextSize(%q) = (%d, %v), want (%d, %v)", c.spec, got, ok, c.want, c.ok)
		}
	}
}

// TestCatalogFillsOpenAIGap is the point of the catalog: OpenAI's listing
// endpoint reports no context window at all, so without a fallback every OpenAI
// model would land in a config with an unknown window.
func TestCatalogFillsOpenAIGap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[
			{"id":"openai/gpt-9-turbo","context_length":400000,
			 "architecture":{"input_modalities":["text","image"]},
			 "supported_parameters":["tools","reasoning"]}
		]}`))
	}))
	defer srv.Close()

	cat := &Catalog{client: srv.Client(), AllowNetwork: true, URL: srv.URL}
	ctx := context.Background()

	size, conf, src := cat.ContextSize(ctx, "openai:gpt-9-turbo")
	if size != 400000 {
		t.Errorf("ContextSize = %d, want 400000", size)
	}
	// Catalog numbers reflect a third party's routing config, so they must
	// never claim the authority of a first-party answer.
	if conf != ConfDerived {
		t.Errorf("Confidence = %v, want %v", conf, ConfDerived)
	}
	if src != "openrouter" {
		t.Errorf("source = %q, want %q", src, "openrouter")
	}

	if v, ok := cat.Vision(ctx, "openai:gpt-9-turbo"); !ok || !v {
		t.Errorf("Vision = (%v, %v), want (true, true)", v, ok)
	}
	if tl, ok := cat.Tools(ctx, "openai:gpt-9-turbo"); !ok || !tl {
		t.Errorf("Tools = (%v, %v), want (true, true)", tl, ok)
	}
}

// TestCatalogStaticWinsOverNetwork checks tier ordering: the bundled table is
// more authoritative than the third-party catalog.
func TestCatalogStaticWinsOverNetwork(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"anthropic/opus","context_length":1}]}`))
	}))
	defer srv.Close()

	cat := &Catalog{client: srv.Client(), AllowNetwork: true, URL: srv.URL}
	size, conf, _ := cat.ContextSize(context.Background(), "claude:opus")
	if size != claudeDefaultContext || conf != ConfTable {
		t.Errorf("got (%d, %v), want (%d, %v)", size, conf, claudeDefaultContext, ConfTable)
	}
}

// TestCatalogOfflineIsSilent checks that a catalog denied the network answers
// "unknown" rather than erroring, so it can be the tier before "give up".
func TestCatalogOfflineIsSilent(t *testing.T) {
	cat := &Catalog{client: http.DefaultClient, AllowNetwork: false, URL: "http://127.0.0.1:1"}
	if size, conf, _ := cat.ContextSize(context.Background(), "openai:gpt-9"); size != 0 || conf != ConfUnknown {
		t.Errorf("offline catalog returned (%d, %v), want (0, unknown)", size, conf)
	}
}

func TestOpenRouterIDs(t *testing.T) {
	cases := []struct {
		spec string
		want string
	}{
		{"openai:gpt-9", "openai/gpt-9"},
		{"anthropic:claude-opus-5", "anthropic/claude-opus-5"},
		{"claude:opus", "anthropic/opus"},
		{"mistral:codestral", "mistralai/codestral"},
		{"xai:grok-4", "x-ai/grok-4"},
	}
	for _, c := range cases {
		got := openRouterIDs(c.spec)
		if len(got) == 0 || got[0] != c.want {
			t.Errorf("openRouterIDs(%q) = %v, want first element %q", c.spec, got, c.want)
		}
	}
	// Ollama specs have no vendor namespace upstream, so the qualified form is
	// meaningless and only the bare-name fallback should apply.
	if got := openRouterIDs("ollama:granite4:latest"); got != nil {
		t.Errorf("openRouterIDs(ollama) = %v, want nil", got)
	}
}

// TestOllamaProber exercises the richest probe: one call yielding context
// length, capabilities and local-vs-cloud for every model.
func TestOllamaProber(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_, _ = w.Write([]byte(`{"version":"0.32.5"}`))
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[
				{"name":"granite4:latest","capabilities":["completion","tools"],
				 "details":{"context_length":131072,"parameter_size":"3.4B","quantization_level":"Q4_K_M"}},
				{"name":"seer:latest","capabilities":["completion","tools","vision"],
				 "details":{"context_length":262144}},
				{"name":"nomic-embed-text:latest","capabilities":["embedding"],
				 "details":{"context_length":2048}},
				{"name":"kimi:cloud","remote_model":"kimi","remote_host":"https://ollama.com",
				 "capabilities":["completion","tools","thinking"],"details":{"context_length":1048576}}
			]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := &OllamaProber{opts: Options{}, BaseURL: srv.URL}
	p.opts.withDefaults()

	if ok, reason := p.Available(context.Background()); !ok {
		t.Fatalf("Available = false (%s)", reason)
	}
	cands, err := p.Probe(context.Background())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if len(cands) != 4 {
		t.Fatalf("got %d candidates, want 4", len(cands))
	}

	by := map[string]Candidate{}
	for _, c := range cands {
		by[c.Spec] = c
	}

	g := by["ollama:granite4:latest"]
	if g.ContextSize != 131072 || g.ContextConf != ConfExact {
		t.Errorf("granite4 context = (%d, %v), want (131072, exact)", g.ContextSize, g.ContextConf)
	}
	if !g.Tools || !g.Local {
		t.Errorf("granite4: tools=%v local=%v, want both true", g.Tools, g.Local)
	}
	if g.Vision == nil || *g.Vision {
		t.Errorf("granite4 vision = %v, want an explicit false", g.Vision)
	}

	if s := by["ollama:seer:latest"]; s.Vision == nil || !*s.Vision {
		t.Errorf("seer vision = %v, want true", s.Vision)
	}

	// An embedding model must be detectable so the proposal can exclude it.
	if e := by["ollama:nomic-embed-text:latest"]; !e.Embedding || e.Chat() {
		t.Errorf("embed model: Embedding=%v Chat=%v, want true/false", e.Embedding, e.Chat())
	}

	if k := by["ollama:kimi:cloud"]; k.Local {
		t.Error("cloud-hosted model marked local")
	}
}

// TestOllamaProberFallsBackToShow covers older daemons, whose /api/tags carries
// no context_length: the value must be read per-model from /api/show, where it
// lives under model_info as "<architecture>.context_length".
func TestOllamaProberFallsBackToShow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			_, _ = w.Write([]byte(`{"version":"0.1.0"}`))
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"granite4:latest","capabilities":["completion","tools"],"details":{}}]}`))
		case "/api/show":
			_, _ = w.Write([]byte(`{"model_info":{"granite.context_length":131072,"granite.embedding_length":2560}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := &OllamaProber{opts: Options{}, BaseURL: srv.URL}
	p.opts.withDefaults()

	cands, err := p.Probe(context.Background())
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if len(cands) != 1 || cands[0].ContextSize != 131072 {
		t.Fatalf("show fallback failed: %+v", cands)
	}
	if cands[0].ContextConf != ConfExact {
		t.Errorf("confidence = %v, want exact", cands[0].ContextConf)
	}
}

func TestOllamaBaseURL(t *testing.T) {
	cases := []struct{ env, want string }{
		{"", "http://localhost:11434"},
		{"192.168.1.5:11434", "http://192.168.1.5:11434"},
		{"https://ollama.example.com/", "https://ollama.example.com"},
	}
	for _, c := range cases {
		got := OllamaBaseURL(func(string) string { return c.env })
		if got != c.want {
			t.Errorf("OllamaBaseURL(%q) = %q, want %q", c.env, got, c.want)
		}
	}
}

// TestResolveKeyPrecedence mirrors config.ResolveAPIKey: the provider-specific
// variable wins, with the provider-agnostic one as a fallback.
func TestResolveKeyPrecedence(t *testing.T) {
	env := map[string]string{
		"XAI_API_KEY":       "specific",
		config.APIKeyEnvVar: "generic",
	}
	get := func(k string) string { return env[k] }

	if got := resolveKey(get, []string{"XAI_API_KEY"}); got != "specific" {
		t.Errorf("got %q, want the provider-specific key", got)
	}
	if got := resolveKey(get, []string{"OPENAI_API_KEY"}); got != "generic" {
		t.Errorf("got %q, want the generic fallback", got)
	}
	if got := resolveKey(func(string) string { return "" }, []string{"OPENAI_API_KEY"}); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

// TestUnavailableProviderIsNotAnError checks the central promise of the design:
// a provider that cannot be reached is reported, never raised, so one dead
// endpoint cannot fail a first-run wizard.
func TestUnavailableProviderIsNotAnError(t *testing.T) {
	report := Run(context.Background(), []Prober{
		&stubProber{name: "dead", reason: "no key"},
		&stubProber{name: "broken", available: true, err: errBoom},
		&stubProber{name: "panicky", available: true, panics: true},
		&stubProber{name: "good", available: true, cands: []Candidate{
			{Spec: "ollama:x", Name: "x", Tools: true},
		}},
	}, Options{})

	if len(report.Results) != 4 {
		t.Fatalf("got %d results, want 4", len(report.Results))
	}
	byName := map[string]ProviderResult{}
	for _, r := range report.Results {
		byName[r.Provider] = r
	}
	if byName["dead"].Available || byName["dead"].Reason != "no key" {
		t.Errorf("unavailable provider lost its reason: %+v", byName["dead"])
	}
	if byName["broken"].Err == nil {
		t.Error("erroring prober did not record its error")
	}
	if byName["panicky"].Available {
		t.Error("panicking prober was reported as available")
	}
	if len(byName["good"].Candidates) != 1 {
		t.Errorf("healthy prober lost its candidates: %+v", byName["good"])
	}
	// The runner must tag candidates with their provider; interleaving depends
	// on it and probers do not set it themselves.
	if byName["good"].Candidates[0].Provider != "good" {
		t.Errorf("Provider not stamped on candidate: %q", byName["good"].Candidates[0].Provider)
	}

	// A report containing failures still yields a usable proposal.
	if p := Propose(report); len(p.Models) != 1 {
		t.Errorf("Propose over a partly-failed report gave %d models, want 1", len(p.Models))
	}
}

// TestFormatReportExplainsAbsence checks the report tells a user why a provider
// they expected is missing, which is the more useful half of the output.
func TestFormatReportExplainsAbsence(t *testing.T) {
	report := Run(context.Background(), []Prober{
		&stubProber{name: "openai", reason: "no OPENAI_API_KEY"},
	}, Options{})

	out := FormatReport(report)
	if !strings.Contains(out, "openai") || !strings.Contains(out, "no OPENAI_API_KEY") {
		t.Errorf("report did not explain the absence:\n%s", out)
	}
}

func TestFormatProposalFlagsUnknownContext(t *testing.T) {
	p := Proposal{
		Models:     []config.ModelConfig{{Name: "x", Model: "openai:x"}},
		Candidates: []Candidate{{Spec: "openai:x"}},
	}
	out := FormatProposal(p)
	if !strings.Contains(out, "32768") {
		t.Errorf("proposal did not warn about the fallback window:\n%s", out)
	}
}

// --- helpers --------------------------------------------------------------

type stubError struct{}

func (stubError) Error() string { return "boom" }

var errBoom = stubError{}

type stubProber struct {
	name      string
	available bool
	reason    string
	cands     []Candidate
	err       error
	panics    bool
}

func (s *stubProber) Name() string { return s.name }

func (s *stubProber) Available(context.Context) (bool, string) {
	return s.available, s.reason
}

func (s *stubProber) Probe(context.Context) ([]Candidate, error) {
	if s.panics {
		panic("probe exploded")
	}
	return s.cands, s.err
}

func specs(cands []Candidate) []string {
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.Spec
	}
	return out
}
