package modeldetect

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

func getenv(k string) string { return os.Getenv(k) }

// DefaultProbers returns the standard prober set, in report order: local
// backends first (they are free and usually what a new user actually has), then
// cloud providers keyed off environment credentials.
func DefaultProbers(opts Options) []Prober {
	opts.withDefaults()
	return []Prober{
		&OllamaProber{opts: opts},
		&ClaudeCodeProber{opts: opts},
		&LocalOpenAIProber{opts: opts},
		newCloudProber(anthropicSpec, opts),
		newCloudProber(openAISpec, opts),
		newCloudProber(mistralSpec, opts),
		newCloudProber(xaiSpec, opts),
		newCloudProber(groqSpec, opts),
	}
}

// --- ollama ---------------------------------------------------------------

// OllamaProber probes a local (or OLLAMA_HOST-configured) Ollama daemon. It is
// the richest source available: a single unauthenticated /api/tags call returns
// every model with its context length, capabilities, parameter size and whether
// the weights are local or cloud-hosted.
type OllamaProber struct {
	opts Options
	// BaseURL overrides the resolved host; used by tests.
	BaseURL string
}

func (p *OllamaProber) Name() string { return "ollama" }

func (p *OllamaProber) baseURL() string {
	if p.BaseURL != "" {
		return strings.TrimSuffix(p.BaseURL, "/")
	}
	return OllamaBaseURL(p.opts.Env)
}

// OllamaBaseURL resolves the daemon address the same way the ollama client
// does: OLLAMA_HOST when set (with a scheme supplied if the user omitted one),
// otherwise the default loopback port.
func OllamaBaseURL(env func(string) string) string {
	if env == nil {
		env = getenv
	}
	h := strings.TrimSpace(env("OLLAMA_HOST"))
	if h == "" {
		return "http://localhost:11434"
	}
	if !strings.Contains(h, "://") {
		h = "http://" + h
	}
	return strings.TrimSuffix(h, "/")
}

func (p *OllamaProber) Available(ctx context.Context) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, p.opts.LocalTimeout)
	defer cancel()

	var v struct {
		Version string `json:"version"`
	}
	if err := getJSON(ctx, p.opts.HTTPClient, p.baseURL()+"/api/version", nil, &v); err != nil {
		return false, fmt.Sprintf("no daemon reachable at %s", p.baseURL())
	}
	return true, ""
}

// ollamaTag is the subset of /api/tags we consume.
type ollamaTag struct {
	Name         string   `json:"name"`
	Model        string   `json:"model"`
	RemoteModel  string   `json:"remote_model"`
	RemoteHost   string   `json:"remote_host"`
	ModifiedAt   string   `json:"modified_at"`
	Capabilities []string `json:"capabilities"`
	Details      struct {
		ParameterSize     string `json:"parameter_size"`
		QuantizationLevel string `json:"quantization_level"`
		ContextLength     int    `json:"context_length"`
	} `json:"details"`
}

func (p *OllamaProber) Probe(ctx context.Context) ([]Candidate, error) {
	ctx, cancel := context.WithTimeout(ctx, p.opts.LocalTimeout)
	defer cancel()

	var body struct {
		Models []ollamaTag `json:"models"`
	}
	if err := getJSON(ctx, p.opts.HTTPClient, p.baseURL()+"/api/tags", nil, &body); err != nil {
		return nil, err
	}

	out := make([]Candidate, 0, len(body.Models))
	for _, m := range body.Models {
		name := m.Name
		if name == "" {
			name = m.Model
		}
		if name == "" {
			continue
		}

		c := Candidate{
			Spec:      "ollama:" + name,
			Name:      shortName(name),
			Tools:     containsFold(m.Capabilities, "tools"),
			Reasoning: containsFold(m.Capabilities, "thinking"),
			Embedding: containsFold(m.Capabilities, "embedding"),
			Local:     m.RemoteModel == "",
			Source:    "ollama-api",
		}
		if vision := containsFold(m.Capabilities, "vision"); vision {
			v := true
			c.Vision = &v
		} else if len(m.Capabilities) > 0 {
			// The daemon enumerated capabilities and vision was not among them,
			// which is a definite "no" rather than a missing answer.
			v := false
			c.Vision = &v
		}
		if t, err := time.Parse(time.RFC3339, m.ModifiedAt); err == nil {
			c.Released = t
		}

		// Context length: /api/tags carries it on newer daemons. On older ones
		// the field is absent and it must be read per-model from /api/show,
		// where it lives under model_info as "<architecture>.context_length".
		if n := m.Details.ContextLength; n > 0 {
			c.ContextSize, c.ContextConf = n, ConfExact
		} else if n := p.showContextSize(ctx, name); n > 0 {
			c.ContextSize, c.ContextConf = n, ConfExact
		}

		var notes []string
		if m.Details.ParameterSize != "" {
			notes = append(notes, m.Details.ParameterSize)
		}
		if m.Details.QuantizationLevel != "" {
			notes = append(notes, m.Details.QuantizationLevel)
		}
		if m.RemoteHost != "" {
			notes = append(notes, "cloud")
		}
		c.Note = strings.Join(notes, " ")

		out = append(out, c)
	}
	return out, nil
}

// showContextSize is the older-daemon fallback for a model whose /api/tags
// entry carried no context_length. Mirrors agent.OllamaProvider's lookup.
func (p *OllamaProber) showContextSize(ctx context.Context, model string) int {
	req := map[string]string{"model": model}
	var body struct {
		ModelInfo   map[string]json.RawMessage `json:"model_info"`
		RemoteModel string                     `json:"remote_model"`
	}
	if err := postJSON(ctx, p.opts.HTTPClient, p.baseURL()+"/api/show", req, &body); err != nil {
		return 0
	}
	for k, v := range body.ModelInfo {
		if !strings.HasSuffix(k, ".context_length") {
			continue
		}
		var n int
		if json.Unmarshal(v, &n) == nil && n > 0 {
			return n
		}
	}
	return 0
}

// --- claude code ----------------------------------------------------------

// ClaudeCodeProber detects an authenticated Claude Code CLI. Two things make it
// unlike every other prober: authentication is an OAuth grant in the CLI's own
// config rather than ANTHROPIC_API_KEY, and there is no model listing command
// at all — so the candidate list comes from the documented aliases and the
// context window from the static table.
type ClaudeCodeProber struct {
	opts Options
	// Binary overrides the executable name; used by tests.
	Binary string

	status claudeAuthStatus
}

type claudeAuthStatus struct {
	LoggedIn         bool   `json:"loggedIn"`
	AuthMethod       string `json:"authMethod"`
	APIProvider      string `json:"apiProvider"`
	SubscriptionType string `json:"subscriptionType"`
	OrgName          string `json:"orgName"`
}

func (p *ClaudeCodeProber) Name() string { return "claude-code" }

func (p *ClaudeCodeProber) binary() string {
	if p.Binary != "" {
		return p.Binary
	}
	return "claude"
}

func (p *ClaudeCodeProber) Available(ctx context.Context) (bool, string) {
	if _, err := exec.LookPath(p.binary()); err != nil {
		return false, "claude CLI not on PATH"
	}

	ctx, cancel := context.WithTimeout(ctx, p.opts.CloudTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, p.binary(), "auth", "status").Output()
	if err != nil {
		return false, "claude CLI present but `claude auth status` failed"
	}
	if err := json.Unmarshal(trimToJSON(out), &p.status); err != nil {
		return false, "claude CLI present but auth status was not readable"
	}
	if !p.status.LoggedIn {
		return false, "claude CLI present but not logged in (run `claude auth login`)"
	}
	return true, ""
}

func (p *ClaudeCodeProber) Probe(ctx context.Context) ([]Candidate, error) {
	note := p.status.SubscriptionType
	if note != "" {
		note = "subscription: " + note
	}

	out := make([]Candidate, 0, len(ClaudeAliases))
	for _, alias := range ClaudeAliases {
		spec := claudeSpec(alias)
		size, conf, _ := staticContextSizeOr(spec)
		out = append(out, Candidate{
			Spec:        spec,
			Name:        alias,
			ContextSize: size,
			ContextConf: conf,
			Tools:       true,
			Reasoning:   true,
			Source:      "claude-cli",
			Note:        note,
		})
	}
	return out, nil
}

// SubscriptionType exposes the plan the CLI reported, which is what determines
// whether defaulting to an expensive model is realistic.
func (p *ClaudeCodeProber) SubscriptionType() string { return p.status.SubscriptionType }

func staticContextSizeOr(spec string) (int, Confidence, string) {
	if n, ok := staticContextSize(spec); ok {
		return n, ConfTable, "static"
	}
	return 0, ConfUnknown, ""
}

// trimToJSON strips anything before the first '{'. The CLI is generally clean
// but may emit an update notice ahead of its JSON.
func trimToJSON(b []byte) []byte {
	if i := strings.IndexByte(string(b), '{'); i > 0 {
		return b[i:]
	}
	return b
}

// --- local OpenAI-compatible servers --------------------------------------

// LocalOpenAIPorts are the loopback ports checked for an OpenAI-compatible
// inference server: LM Studio, llama.cpp's server, vLLM, and Jan.
var LocalOpenAIPorts = []int{1234, 8080, 8000, 1337}

// LocalOpenAIProber scans loopback for an OpenAI-compatible server. These
// expose /v1/models but almost never report a context window, so candidates
// come back needing catalog enrichment or a user-supplied size.
type LocalOpenAIProber struct {
	opts  Options
	Ports []int

	found []string
}

func (p *LocalOpenAIProber) Name() string { return "local-openai" }

func (p *LocalOpenAIProber) ports() []int {
	if len(p.Ports) > 0 {
		return p.Ports
	}
	return LocalOpenAIPorts
}

func (p *LocalOpenAIProber) Available(ctx context.Context) (bool, string) {
	// Deliberately short: a first-run wizard must not stall for seconds on
	// ports where nothing is listening.
	ctx, cancel := context.WithTimeout(ctx, p.opts.LocalTimeout)
	defer cancel()

	for _, port := range p.ports() {
		url := fmt.Sprintf("http://localhost:%d/v1", port)
		var body openAIModelList
		if err := getJSON(ctx, p.opts.HTTPClient, url+"/models", nil, &body); err != nil {
			continue
		}
		if len(body.Data) > 0 {
			p.found = append(p.found, url)
		}
	}
	if len(p.found) == 0 {
		return false, "no OpenAI-compatible server on loopback"
	}
	return true, ""
}

func (p *LocalOpenAIProber) Probe(ctx context.Context) ([]Candidate, error) {
	ctx, cancel := context.WithTimeout(ctx, p.opts.LocalTimeout)
	defer cancel()

	var out []Candidate
	for _, base := range p.found {
		var body openAIModelList
		if err := getJSON(ctx, p.opts.HTTPClient, base+"/models", nil, &body); err != nil {
			continue
		}
		for _, m := range body.Data {
			if m.ID == "" {
				continue
			}
			out = append(out, Candidate{
				Spec:        "openai:" + m.ID,
				Name:        shortName(m.ID),
				ProviderURL: base,
				// Tool support is not advertised by these servers. Assume yes
				// rather than filtering the model out entirely — the user
				// chose to run it, and a wrong "no" would hide it.
				Tools:  true,
				Local:  true,
				Source: "local-openai",
				Note:   base,
			})
		}
	}
	return out, nil
}

// ProviderURLs reports the local base URLs that answered, so the config writer
// can set providerUrl on the entries it creates.
func (p *LocalOpenAIProber) ProviderURLs() []string { return p.found }

// --- shared helpers -------------------------------------------------------

// shortName derives a config-friendly short name from a model id: the last
// path segment, minus a version tag and any vendor prefix.
func shortName(model string) string {
	s := model
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSuffix(s, ":latest")
	if i := strings.IndexByte(s, ':'); i > 0 {
		s = s[:i]
	}
	return s
}

func getJSON(ctx context.Context, client *http.Client, url string, headers map[string]string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return doJSON(client, req, out)
}

func postJSON(ctx context.Context, client *http.Client, url string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(data)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return doJSON(client, req, out)
}

func doJSON(client *http.Client, req *http.Request, out any) error {
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: unexpected status %d", req.URL.Host, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
