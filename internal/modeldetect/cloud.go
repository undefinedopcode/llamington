package modeldetect

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/config"
)

// cloudSpec describes one credential-gated HTTP provider. Everything that
// differs between them — where the key comes from, how it is presented, and how
// much metadata the listing response carries — is data rather than code, so
// adding a provider is a table entry plus a parse function.
type cloudSpec struct {
	// name is the report label.
	name string
	// prefix is the Llamington model-spec prefix, e.g. "openai".
	prefix string
	// envKeys are the environment variables checked, in order.
	envKeys []string
	// modelsURL is the full listing endpoint. When keyInQuery is set the key is
	// appended as a query parameter instead of a header.
	modelsURL string
	// header builds the auth headers for a key.
	header func(key string) map[string]string
	// keyInQuery names the query parameter carrying the key (Gemini-style).
	keyInQuery string
	// parse turns the response body into candidates.
	parse func([]byte) ([]Candidate, error)
	// supported reports whether Llamington can actually run these models. A
	// provider we can detect but not use is reported as a note, not offered as
	// a config entry.
	supported bool
}

// cloudProber probes one cloudSpec.
type cloudProber struct {
	spec cloudSpec
	opts Options
	key  string
}

func newCloudProber(spec cloudSpec, opts Options) *cloudProber {
	return &cloudProber{spec: spec, opts: opts}
}

func (p *cloudProber) Name() string { return p.spec.name }

func (p *cloudProber) Available(ctx context.Context) (bool, string) {
	p.key = resolveKey(p.opts.Env, p.spec.envKeys)
	if p.key == "" {
		return false, "no " + strings.Join(p.spec.envKeys, " or ")
	}
	// Reachability is not checked separately: the listing call in Probe is the
	// cheapest thing this provider offers, so a second round trip would only
	// double the latency for no extra information.
	return true, ""
}

func (p *cloudProber) Probe(ctx context.Context) ([]Candidate, error) {
	ctx, cancel := context.WithTimeout(ctx, p.opts.CloudTimeout)
	defer cancel()

	url := p.spec.modelsURL
	var headers map[string]string
	if p.spec.keyInQuery != "" {
		url = fmt.Sprintf("%s?%s=%s", url, p.spec.keyInQuery, p.key)
	} else if p.spec.header != nil {
		headers = p.spec.header(p.key)
	}

	var raw json.RawMessage
	if err := getJSON(ctx, p.opts.HTTPClient, url, headers, &raw); err != nil {
		return nil, err
	}

	cands, err := p.spec.parse(raw)
	if err != nil {
		return nil, err
	}
	for i := range cands {
		if cands[i].Source == "" {
			cands[i].Source = p.spec.name + "-api"
		}
	}
	return cands, nil
}

// resolveKey mirrors config.ResolveAPIKey's precedence: the provider-specific
// variables in order, then the provider-agnostic fallback.
func resolveKey(env func(string) string, keys []string) string {
	if env == nil {
		env = getenv
	}
	for _, k := range keys {
		if v := strings.TrimSpace(env(k)); v != "" {
			return v
		}
	}
	return strings.TrimSpace(env(config.APIKeyEnvVar))
}

// --- anthropic ------------------------------------------------------------

// anthropicSpec probes the Anthropic Messages API. Its listing endpoint is the
// most informative of any cloud provider: an exact input window plus a
// structured capability tree.
//
// Note this is a different credential from the Claude Code CLI, which
// authenticates with an OAuth grant. An authenticated CLI does not imply a
// usable ANTHROPIC_API_KEY, so the two probers are independent.
var anthropicSpec = cloudSpec{
	name:      "anthropic",
	prefix:    "anthropic",
	envKeys:   []string{"ANTHROPIC_API_KEY"},
	modelsURL: "https://api.anthropic.com/v1/models?limit=1000",
	header: func(key string) map[string]string {
		return map[string]string{
			"x-api-key":         key,
			"anthropic-version": "2023-06-01",
		}
	},
	supported: true,
	parse: func(b []byte) ([]Candidate, error) {
		var body struct {
			Data []struct {
				ID            string    `json:"id"`
				DisplayName   string    `json:"display_name"`
				CreatedAt     time.Time `json:"created_at"`
				MaxInputToken int       `json:"max_input_tokens"`
				Capabilities  struct {
					ImageInput struct {
						Supported bool `json:"supported"`
					} `json:"image_input"`
					Thinking struct {
						Supported bool `json:"supported"`
					} `json:"thinking"`
				} `json:"capabilities"`
			} `json:"data"`
		}
		if err := json.Unmarshal(b, &body); err != nil {
			return nil, err
		}
		out := make([]Candidate, 0, len(body.Data))
		for _, m := range body.Data {
			vision := m.Capabilities.ImageInput.Supported
			c := Candidate{
				Spec:      "anthropic:" + m.ID,
				Name:      shortName(m.ID),
				Vision:    &vision,
				Tools:     true,
				Reasoning: m.Capabilities.Thinking.Supported,
				Released:  m.CreatedAt,
				Note:      m.DisplayName,
			}
			// The API documents max_input_tokens as nullable and its own
			// example uses 0 as a placeholder, so a zero means "unknown" and
			// must fall through to the catalog rather than being trusted.
			if m.MaxInputToken > 0 {
				c.ContextSize, c.ContextConf = m.MaxInputToken, ConfExact
			}
			out = append(out, c)
		}
		return out, nil
	},
}

// --- openai ---------------------------------------------------------------

type openAIModelList struct {
	Data []struct {
		ID      string `json:"id"`
		Created int64  `json:"created"`
		OwnedBy string `json:"owned_by"`
	} `json:"data"`
}

// openAISpec probes OpenAI. Its listing endpoint returns id, object, created
// and owned_by — and nothing else. Every context window here has to come from
// the catalog, which is the single largest reason the catalog exists.
var openAISpec = cloudSpec{
	name:      "openai",
	prefix:    "openai",
	envKeys:   []string{"OPENAI_API_KEY"},
	modelsURL: "https://api.openai.com/v1/models",
	header: func(key string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + key}
	},
	supported: true,
	parse: func(b []byte) ([]Candidate, error) {
		var body openAIModelList
		if err := json.Unmarshal(b, &body); err != nil {
			return nil, err
		}
		out := make([]Candidate, 0, len(body.Data))
		for _, m := range body.Data {
			if !openAIChatModel(m.ID) {
				continue
			}
			out = append(out, Candidate{
				Spec:     "openai:" + m.ID,
				Name:     shortName(m.ID),
				Tools:    true,
				Released: time.Unix(m.Created, 0),
				Note:     "context from catalog",
			})
		}
		return out, nil
	},
}

// openAIChatModel filters out the non-chat models the endpoint returns
// alongside the useful ones. The listing carries no type field, so this is
// necessarily name-based — it errs towards keeping a model rather than hiding
// one, since a false positive is merely noise in the proposal.
func openAIChatModel(id string) bool {
	s := strings.ToLower(id)
	for _, bad := range []string{
		"embedding", "whisper", "tts", "dall-e", "moderation",
		"audio", "realtime", "transcribe", "image", "search", "sora",
	} {
		if strings.Contains(s, bad) {
			return false
		}
	}
	return true
}

// --- mistral --------------------------------------------------------------

// mistralSpec probes Mistral, whose listing is the most detailed capability
// model of any provider: an explicit per-capability struct plus deprecation
// metadata, so a detected config never silently offers a retired model.
var mistralSpec = cloudSpec{
	name:      "mistral",
	prefix:    "mistral",
	envKeys:   []string{"MISTRAL_API_KEY"},
	modelsURL: "https://api.mistral.ai/v1/models",
	header: func(key string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + key}
	},
	supported: true,
	parse: func(b []byte) ([]Candidate, error) {
		var body struct {
			Data []struct {
				ID           string   `json:"id"`
				Created      int64    `json:"created"`
				MaxContext   int      `json:"max_context_length"`
				Deprecation  *string  `json:"deprecation"`
				Aliases      []string `json:"aliases"`
				Capabilities struct {
					CompletionChat  bool `json:"completion_chat"`
					FunctionCalling bool `json:"function_calling"`
					Reasoning       bool `json:"reasoning"`
					Vision          bool `json:"vision"`
				} `json:"capabilities"`
			} `json:"data"`
		}
		if err := json.Unmarshal(b, &body); err != nil {
			return nil, err
		}
		out := make([]Candidate, 0, len(body.Data))
		for _, m := range body.Data {
			if !m.Capabilities.CompletionChat {
				continue
			}
			vision := m.Capabilities.Vision
			c := Candidate{
				Spec:       "mistral:" + m.ID,
				Name:       shortName(m.ID),
				Aliases:    m.Aliases,
				Vision:     &vision,
				Tools:      m.Capabilities.FunctionCalling,
				Reasoning:  m.Capabilities.Reasoning,
				Deprecated: m.Deprecation != nil && *m.Deprecation != "",
				Released:   time.Unix(m.Created, 0),
			}
			if m.MaxContext > 0 {
				c.ContextSize, c.ContextConf = m.MaxContext, ConfExact
			}
			if c.Deprecated {
				c.Note = "deprecated"
			}
			out = append(out, c)
		}
		return out, nil
	},
}

// --- xai ------------------------------------------------------------------

// xaiSpec probes xAI. /v1/models reports an exact context_length; the sibling
// /v1/language-models additionally reports modalities, but one call is enough
// for a config entry and this keeps the probe to a single round trip.
var xaiSpec = cloudSpec{
	name:      "xai",
	prefix:    "xai",
	envKeys:   []string{"XAI_API_KEY"},
	modelsURL: "https://api.x.ai/v1/models",
	header: func(key string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + key}
	},
	supported: true,
	parse: func(b []byte) ([]Candidate, error) {
		var body struct {
			Data []struct {
				ID         string   `json:"id"`
				Aliases    []string `json:"aliases"`
				ContextLen int      `json:"context_length"`
				Created    int64    `json:"created"`
			} `json:"data"`
		}
		if err := json.Unmarshal(b, &body); err != nil {
			return nil, err
		}
		out := make([]Candidate, 0, len(body.Data))
		for _, m := range body.Data {
			// The same endpoint lists image and video generation models, which
			// are not chat models and cannot drive an agent loop.
			if strings.Contains(strings.ToLower(m.ID), "imagine") {
				continue
			}
			// Prefer the shortest alias as the spec: xAI's canonical ids pin a
			// build date ("grok-4.20-0309-reasoning") that goes stale, while
			// the alias ("grok-4.20") keeps tracking the latest.
			id := m.ID
			if a := shortestAlias(m.Aliases); a != "" {
				id = a
			}
			c := Candidate{
				Spec:      "xai:" + id,
				Name:      shortName(id),
				Tools:     true,
				Reasoning: strings.Contains(strings.ToLower(m.ID), "reasoning"),
				Released:  time.Unix(m.Created, 0),
			}
			if m.ContextLen > 0 {
				c.ContextSize, c.ContextConf = m.ContextLen, ConfExact
			}
			if id != m.ID {
				c.Note = "alias of " + m.ID
			}
			out = append(out, c)
		}
		return out, nil
	},
}

func shortestAlias(aliases []string) string {
	best := ""
	for _, a := range aliases {
		if a == "" {
			continue
		}
		if best == "" || len(a) < len(best) {
			best = a
		}
	}
	return best
}

// --- groq -----------------------------------------------------------------

// groqSpec probes Groq. It is OpenAI-compatible, so it already works through
// the existing OpenAI provider with a providerUrl override, and its listing
// adds context_window on top of the standard shape.
var groqSpec = cloudSpec{
	name:      "groq",
	prefix:    "openai",
	envKeys:   []string{"GROQ_API_KEY"},
	modelsURL: "https://api.groq.com/openai/v1/models",
	header: func(key string) map[string]string {
		return map[string]string{"Authorization": "Bearer " + key}
	},
	supported: true,
	parse: func(b []byte) ([]Candidate, error) {
		var body struct {
			Data []struct {
				ID            string `json:"id"`
				Created       int64  `json:"created"`
				Active        bool   `json:"active"`
				ContextWindow int    `json:"context_window"`
			} `json:"data"`
		}
		if err := json.Unmarshal(b, &body); err != nil {
			return nil, err
		}
		out := make([]Candidate, 0, len(body.Data))
		for _, m := range body.Data {
			if strings.Contains(strings.ToLower(m.ID), "whisper") ||
				strings.Contains(strings.ToLower(m.ID), "guard") {
				continue
			}
			c := Candidate{
				// Groq speaks the OpenAI wire format, so the spec uses the
				// openai: prefix and pins the endpoint via providerUrl.
				Spec:        "openai:" + m.ID,
				Name:        shortName(m.ID),
				ProviderURL: GroqProviderURL,
				Tools:       true,
				Released:    time.Unix(m.Created, 0),
				Note:        "groq",
			}
			if m.ContextWindow > 0 {
				c.ContextSize, c.ContextConf = m.ContextWindow, ConfExact
			}
			out = append(out, c)
		}
		return out, nil
	},
}

// GroqProviderURL is the base URL a groq-sourced config entry needs, since its
// models are addressed through the OpenAI-compatible provider.
const GroqProviderURL = "https://api.groq.com/openai/v1"
