// Package config provides configuration loading for ollama-acp.
//
// A single Config type carries both the agent/server settings (model, provider
// URL, keys, context size, RAG, memory, transcripts, bash prefixes, auto-mode)
// and the TUI settings (theme, model list). It is the one source of truth for
// the in-process llamington engine and all of its frontends.
//
// The canonical user file is ~/.llamington/config.json (JSON). Two legacy files
// are still read for backward compatibility: ~/.llamington/settings.json (the
// old TUI JSON file) and ~/.ollama-acp/config.yaml (the old server YAML file).
// Migration is lossless: a legacy file is read but never rewritten or deleted;
// the first Save writes the new canonical JSON file instead.
package config

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/embedstore"
	"github.com/undefinedopcode/ollama-acp/internal/notify"
	"github.com/undefinedopcode/ollama-acp/internal/remote"
)

// RAGConfig holds retrieval-augmented generation settings. It is shared by the
// server (which builds a rag.Config and forwards a wire SessionRAGConfig) and
// the TUI.
type RAGConfig struct {
	// Enabled controls whether RAG is active.
	Enabled bool `json:"enabled" yaml:"enabled"`

	// EmbeddingModel is the Ollama model to use for embeddings.
	EmbeddingModel string `json:"embeddingModel,omitempty" yaml:"embeddingModel"`

	// EmbeddingURL is the Ollama URL for embeddings (defaults to localhost). This
	// allows using local embeddings while chat uses a remote provider.
	EmbeddingURL string `json:"embeddingUrl,omitempty" yaml:"embeddingUrl"`

	// EmbeddingBackend selects the embedding provider. Empty (or "ollama") uses
	// the local Ollama endpoint at EmbeddingURL. "voyage" uses the Voyage AI
	// OpenAI-compatible API (EmbeddingURL defaults to api.voyageai.com/v1).
	// "openai-compat" uses an arbitrary OpenAI-compatible API at EmbeddingURL.
	// Cloud backends authenticate with EmbeddingAPIKey (or VOYAGE_API_KEY /
	// OPENAI_API_KEY when empty).
	EmbeddingBackend string `json:"embeddingBackend,omitempty" yaml:"embeddingBackend"`

	// EmbeddingAPIKey authenticates a cloud embedding backend (voyage,
	// openai-compat). Falls back to VOYAGE_API_KEY (voyage) or OPENAI_API_KEY
	// (openai-compat) when empty. Ignored for the Ollama backend.
	EmbeddingAPIKey string `json:"embeddingApiKey,omitempty" yaml:"embeddingApiKey"`

	// MaxFragments is the maximum number of fragments to retrieve per query.
	MaxFragments int `json:"maxFragments,omitempty" yaml:"maxFragments"`

	// MinSimilarity is the minimum similarity threshold for retrieved fragments.
	MinSimilarity float32 `json:"minSimilarity,omitempty" yaml:"minSimilarity"`

	// ChunkSize is the maximum fragment size in characters before splitting.
	ChunkSize int `json:"chunkSize,omitempty" yaml:"chunkSize"`

	// CacheDir is the root directory for the persistent RAG vector cache. A
	// per-project, per-model subdirectory is created underneath it. When empty,
	// RAG runs fully in-memory and re-embeds every fragment on each session
	// (legacy behavior). The default config populates this so production runs
	// persist embeddings and re-embed only changed fragments (content-hash
	// invalidation). "~" is expanded to the user's home directory.
	CacheDir string `json:"cacheDir,omitempty" yaml:"cacheDir"`

	// EmbedConcurrency is the number of concurrent embedding requests used when
	// (re-)indexing fragments. Defaults to 4 when unset.
	EmbedConcurrency int `json:"embedConcurrency,omitempty" yaml:"embedConcurrency"`
}

// MemoryConfig holds configuration for the persistent agent memory store.
// Memory is a writable, cross-session store the model populates via tools
// (memory_remember/recall/update/forget), distinct from RAG's read-only
// knowledge fragments.
type MemoryConfig struct {
	// Enabled controls whether the memory store is active.
	Enabled bool `json:"enabled" yaml:"enabled"`

	// EmbeddingModel is the Ollama model to use for embeddings. Defaults to the
	// RAG embedding model when empty.
	EmbeddingModel string `json:"embeddingModel,omitempty" yaml:"embeddingModel"`

	// EmbeddingURL is the Ollama URL for embeddings. Defaults to the RAG
	// embedding URL when empty.
	EmbeddingURL string `json:"embeddingUrl,omitempty" yaml:"embeddingUrl"`

	// EmbeddingBackend selects the embedding provider; inherits from RAG when
	// empty. See RAGConfig.EmbeddingBackend.
	EmbeddingBackend string `json:"embeddingBackend,omitempty" yaml:"embeddingBackend"`

	// EmbeddingAPIKey authenticates a cloud embedding backend; inherits from
	// RAG when empty. See RAGConfig.EmbeddingAPIKey.
	EmbeddingAPIKey string `json:"embeddingApiKey,omitempty" yaml:"embeddingApiKey"`

	// AutoRecall, when true, automatically injects the top relevant memories
	// before each chat call (in addition to the explicit memory_recall tool).
	AutoRecall bool `json:"autoRecall,omitempty" yaml:"autoRecall"`

	// MaxResults is the default number of memories to retrieve per recall.
	MaxResults int `json:"maxResults,omitempty" yaml:"maxResults"`

	// MinSimilarity is the minimum similarity threshold for retrieved memories.
	MinSimilarity float32 `json:"minSimilarity,omitempty" yaml:"minSimilarity"`

	// HalfLifeDays is the recency-decay half-life for decaying memory kinds
	// (episodes). Facts, preferences, and decisions do not decay.
	HalfLifeDays float64 `json:"halfLifeDays,omitempty" yaml:"halfLifeDays"`

	// TaskHalfLifeDays is the faster decay half-life for task-type memories.
	TaskHalfLifeDays float64 `json:"taskHalfLifeDays,omitempty" yaml:"taskHalfLifeDays"`

	// DedupSimilarity is the similarity above which memory_remember nudges the
	// caller to update an existing entry instead of creating a duplicate.
	DedupSimilarity float32 `json:"dedupSimilarity,omitempty" yaml:"dedupSimilarity"`

	// MaxEntries is the soft cap on stored memories; oldest low-importance
	// entries are pruned beyond this.
	MaxEntries int `json:"maxEntries,omitempty" yaml:"maxEntries"`
}

// ArtifactsConfig holds settings for the artifact store — self-contained HTML
// documents the agent publishes at /artifact/<uuid> via the web UI. See
// internal/artifacts.
type ArtifactsConfig struct {
	// Enabled controls whether the artifact store is active.
	Enabled bool `json:"enabled" yaml:"enabled"`

	// Dir overrides the on-disk root for global artifacts. When empty, the
	// global store lives under ~/.llamington/artifacts/.
	Dir string `json:"dir,omitempty" yaml:"dir"`

	// MaxSizeKB is the soft cap on the HTML body size of a single artifact.
	MaxSizeKB int `json:"maxSizeKb,omitempty" yaml:"maxSizeKb"`
}

// CronConfig holds settings for the scheduled-prompt store — one-off or
// recurring prompts that fire as full agent turns in the owning session. See
// internal/cron.
type CronConfig struct {
	// Enabled controls whether the cron store is active.
	Enabled bool `json:"enabled" yaml:"enabled"`

	// Dir overrides the on-disk root for the global schedule file. When empty,
	// the global store lives under ~/.llamington/.
	Dir string `json:"dir,omitempty" yaml:"dir"`

	// MaxSchedules caps the number of schedules per project. 0 = unlimited.
	MaxSchedules int `json:"maxSchedules,omitempty" yaml:"maxSchedules"`

	// MaxQueueDepth caps how many fired prompts may be queued for a single
	// session before a cron fire is skipped. 0 = default (8).
	MaxQueueDepth int `json:"maxQueueDepth,omitempty" yaml:"maxQueueDepth"`

	// AllowInterrupt permits the "interrupt" collision policy, which cancels
	// the active turn to run a fired prompt. Off by default.
	AllowInterrupt bool `json:"allowInterrupt,omitempty" yaml:"allowInterrupt"`

	// CatchUpOnRestart replays one missed fire per entry after downtime
	// (capped internally). Off by default.
	CatchUpOnRestart bool `json:"catchUpOnRestart,omitempty" yaml:"catchUpOnRestart"`
}

// WorkflowsConfig holds settings for the workflow orchestration engine —
// stateful, resumable agent workflows defined in YAML under
// ~/.llamington/workflows/ (global) and .llamington/workflows/ (project). See
// internal/workflows.
type WorkflowsConfig struct {
	// Enabled controls whether the workflow engine is active.
	Enabled bool `json:"enabled" yaml:"enabled"`

	// Dir overrides the on-disk root for global workflow definitions. When
	// empty, definitions load from ~/.llamington/workflows/.
	Dir string `json:"dir,omitempty" yaml:"dir"`

	// MaxConcurrent caps the number of simultaneously running workflow
	// instances across all definitions. 0 = default (8); negative = uncapped.
	// A workflow definition can cap its own runs with max_concurrent; a start
	// that would breach either cap is refused rather than queued.
	MaxConcurrent int `json:"maxConcurrent,omitempty" yaml:"maxConcurrent"`
}

// BrowserConfig holds settings for the agentic browser-control subsystem — a
// dedicated, plugin-owned Chrome instance driven over the Chrome DevTools
// Protocol. The agent gets browser_* tools to create tabs, navigate, click,
// type, evaluate JS, inspect the console/network, and take screenshots inside
// an isolated ephemeral profile. See internal/browser.
type BrowserConfig struct {
	// Enabled controls whether the browser subsystem is active. When false
	// the browser_* tools are hidden and no Chrome process is launched.
	Enabled bool `json:"enabled" yaml:"enabled"`

	// ChromePath overrides the Chrome/Chromium executable path. When empty
	// the manager probes BROWSER_CHROME_PATH/CHROME env vars and well-known
	// install locations.
	ChromePath string `json:"chromePath,omitempty" yaml:"chromePath"`

	// Headless selects the headless mode. "new" (the default) uses
	// --headless=new (real compositor) so screenshots match a headed user.
	// Takes effect only when Headed is false.
	Headless string `json:"headless,omitempty" yaml:"headless"`

	// Headed runs the browser in a real, user-visible window (no --headless
	// flag) instead of headlessly. Requires a display server. Useful for
	// demos and for watching the agent drive a live browser. Overrides
	// Headless when set. The BROWSER_HEADED=1 env var forces this on too.
	Headed bool `json:"headed,omitempty" yaml:"headed"`

	// UserDataDir overrides the ephemeral profile directory. When empty a
	// fresh temp dir is created per session and removed on teardown. A
	// non-empty value is reused and NOT deleted (useful for debugging).
	UserDataDir string `json:"userDataDir,omitempty" yaml:"userDataDir"`

	// ViewportWidth / ViewportHeight are forced per tab at creation via
	// Emulation.setDeviceMetricsOverride for deterministic screenshots. 0 uses
	// the default (1366×768); a negative value (-1) opts out of the override so
	// the page tracks the real Chrome window size (flexible mode).
	ViewportWidth  int `json:"viewportWidth,omitempty" yaml:"viewportWidth"`
	ViewportHeight int `json:"viewportHeight,omitempty" yaml:"viewportHeight"`

	// NavTimeoutMs is the default timeout for navigation + wait operations.
	// 0 = 30000.
	NavTimeoutMs int `json:"navTimeoutMs,omitempty" yaml:"navTimeoutMs"`

	// EvaluateTimeoutMs is the default timeout for Runtime.evaluate.
	// 0 = 20000.
	EvaluateTimeoutMs int `json:"evaluateTimeoutMs,omitempty" yaml:"evaluateTimeoutMs"`

	// ScreenshotDir overrides where screenshot files are written. When empty
	// the OS temp dir is used.
	ScreenshotDir string `json:"screenshotDir,omitempty" yaml:"screenshotDir"`
}

// AutoModeConfig holds LLM risk-assessment auto-approval settings. When enabled,
// tool calls in the enabled kinds that aren't auto-approved by a static stage are
// classified by an LLM risk assessor: safe calls run automatically, unsafe ones
// are blocked, and uncertain ones still prompt. See internal/authz.
type AutoModeConfig struct {
	Enabled                  bool     `json:"enabled" yaml:"enabled"`
	AssessorModel            string   `json:"assessorModel,omitempty" yaml:"assessorModel"`
	AssessorProviderURL      string   `json:"assessorProviderUrl,omitempty" yaml:"assessorProviderUrl"`
	AssessorAPIKey           string   `json:"assessorApiKey,omitempty" yaml:"assessorApiKey"`
	TimeoutMs                int      `json:"timeoutMs,omitempty" yaml:"timeoutMs"`
	AllowConfidenceThreshold float64  `json:"allowConfidenceThreshold,omitempty" yaml:"allowConfidenceThreshold"`
	DenyPatterns             []string `json:"denyPatterns,omitempty" yaml:"denyPatterns"`
	// EnabledKinds lists the tool names eligible for LLM auto-approval (e.g.
	// "bash", "write", "edit", "workflow_start", "artifact_create"). Empty
	// means only "bash" (backwards-compatible default). Destructive tools are
	// never auto-approved regardless of this list.
	EnabledKinds []string `json:"enabledKinds,omitempty" yaml:"enabledKinds"`
}

// VisionProxyConfig configures a fallback captioning model used when the active
// model does not support vision. When enabled and the active model lacks vision
// (or AlwaysProxy is set), image attachments are sent to CaptionModel first; the
// resulting textual description replaces the image bytes in the user message so a
// text-only model can still reason about image content.
//
// Mirrors AutoModeConfig's "second model" pattern: a separate provider URL/key
// may be supplied, falling back to the main provider when empty.
type VisionProxyConfig struct {
	// Enabled controls whether the proxy is active.
	Enabled bool `json:"enabled" yaml:"enabled"`

	// CaptionModel is the model used to describe images (e.g.
	// "ollama:glm-ocr:latest" for document/text-heavy images, or
	// "ollama:kimi-k2.7-code:cloud" for general scene understanding).
	CaptionModel string `json:"captionModel,omitempty" yaml:"captionModel"`

	// CaptionProviderURL is the base URL for the captioning model's provider.
	// Empty falls back to the main ProviderURL.
	CaptionProviderURL string `json:"captionProviderUrl,omitempty" yaml:"captionProviderUrl"`

	// CaptionAPIKey is the API key for the captioning model's provider. Empty
	// falls back to the main APIKey.
	CaptionAPIKey string `json:"captionApiKey,omitempty" yaml:"captionApiKey"`

	// Prompt overrides the captioning instruction. Empty uses a default that
	// asks for a thorough description including any visible text.
	Prompt string `json:"prompt,omitempty" yaml:"prompt"`

	// MaxImages caps the number of images captioned per turn (0 = unlimited).
	MaxImages int `json:"maxImages,omitempty" yaml:"maxImages"`

	// AlwaysProxy forces captioning even when the active model supports vision.
	// Useful when you want a cheaper/dedicated OCR model to pre-process images
	// regardless of the main model's native vision ability.
	AlwaysProxy bool `json:"alwaysProxy,omitempty" yaml:"alwaysProxy"`
}

// ClaudeCodeConfig holds settings for the Claude Code CLI provider, used when
// the active model spec has a "claude:" or "claude-code:" prefix. The provider
// spawns the `claude` CLI in stream-json mode; these settings control
// streaming, tool exposure, and permission routing. See internal/agent
// ClaudeCodeProvider.
type ClaudeCodeConfig struct {
	// PartialMessages enables token-by-token streaming via claude's
	// --include-partial-messages flag. Recommended for live output.
	PartialMessages bool `json:"partialMessages,omitempty" yaml:"partialMessages"`

	// ExposeACPTools adds the acp-tools stdio MCP server to claude's
	// --mcp-config so claude can call llamington's tool surface (read, edit,
	// bash, grep, …) under the mcp__acp-tools__ prefix. The server is the
	// llamington binary re-executed as `llamington mcp-tools`.
	ExposeACPTools bool `json:"exposeAcpTools,omitempty" yaml:"exposeAcpTools"`

	// ExposeToolSurface exposes the FULL llamington session tool surface —
	// the plan/tools, memory, artifacts, cron, workflow, ask_user_question,
	// subagent, plus the file tools — to claude via the session-tool bridge
	// (llamington re-executed as `llamington mcp-tools` in bridge mode,
	// proxying to a per-session socket hosted by the bridge). Takes precedence
	// over ExposeACPTools. Tool logic stays in the bridge process, so
	// permissions (via the ccperm helper), plan reminders, and plan-panel
	// updates behave as on the native providers. Default false (standalone
	// tool behavior).
	ExposeToolSurface bool `json:"exposeToolSurface,omitempty" yaml:"exposeToolSurface"`

	// CcpermBinary optionally overrides the permission-prompt MCP server with
	// a legacy standalone ccperm binary. Empty = re-exec this binary.
	CcpermBinary string `json:"ccpermBinary,omitempty" yaml:"ccpermBinary"`

	// ACPToolsBinary optionally overrides the acp-tools MCP server with a
	// legacy standalone ollama-acp-tools binary. Empty = re-exec this binary.
	ACPToolsBinary string `json:"acpToolsBinary,omitempty" yaml:"acpToolsBinary"`

	// Binary overrides the path to the claude executable. Empty = "claude" on
	// PATH.
	Binary string `json:"binary,omitempty" yaml:"binary"`
}

// NotificationsConfig controls OS-level desktop notifications. Each toggle
// gates one event; Enabled is the master switch (false disables all). A nil
// config falls back to the defaults via finalizeDefaults.
// Every field is a *bool so that "absent" and "explicitly false" are
// different states. With plain bools they are the same value, and the
// load-time defaulting could not tell a user who had switched an event off
// from one who had never mentioned it — so it restored the default and the
// toggle silently reverted on the next launch. Use the accessors below rather
// than reading the pointers; all four default to on.
type NotificationsConfig struct {
	// Enabled is the master switch. When false no notifications fire at all.
	Enabled *bool `json:"enabled,omitempty" yaml:"enabled"`

	// TurnEnd fires when an agent turn finishes — success, refusal, or error.
	// User cancellation is treated as an expected outcome and is skipped.
	TurnEnd *bool `json:"turnEnd,omitempty" yaml:"turnEnd"`

	// AskQuestion fires when the ask_user_question tool is invoked.
	AskQuestion *bool `json:"askQuestion,omitempty" yaml:"askQuestion"`

	// PermissionRequest fires when the agent needs an interactive permission
	// decision it could not auto-resolve.
	PermissionRequest *bool `json:"permissionRequest,omitempty" yaml:"permissionRequest"`
}

// BoolOr resolves an optional bool, returning def when it is unset.
func BoolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// BoolPtr returns a pointer to v, for setting an optional bool.
func BoolPtr(v bool) *bool { return &v }

// On reports the master switch. A nil config, or an unset field, is on.
func (n *NotificationsConfig) On() bool {
	return n == nil || BoolOr(n.Enabled, true)
}

// TurnEndOn reports whether turn-end notifications fire, honouring the master
// switch.
func (n *NotificationsConfig) TurnEndOn() bool {
	return n.On() && (n == nil || BoolOr(n.TurnEnd, true))
}

// AskQuestionOn reports whether question notifications fire.
func (n *NotificationsConfig) AskQuestionOn() bool {
	return n.On() && (n == nil || BoolOr(n.AskQuestion, true))
}

// PermissionRequestOn reports whether permission notifications fire.
func (n *NotificationsConfig) PermissionRequestOn() bool {
	return n.On() && (n == nil || BoolOr(n.PermissionRequest, true))
}

// ToNotify converts the config to the internal/notify.Config the Notifier
// consumes. Callers should invoke the nil-safe DefaultNotificationsConfig
// first so an unset (nil) config still resolves to the enabled-by-defaults.
func (n *NotificationsConfig) ToNotify() notify.Config {
	return notify.Config{
		Enabled:           n.On(),
		TurnEnd:           n.TurnEndOn(),
		AskQuestion:       n.AskQuestionOn(),
		PermissionRequest: n.PermissionRequestOn(),
	}
}

// TUIConfig holds TUI-only display options that don't affect the agent. A nil
// config (the default) resolves to the enabled-by-defaults via finalizeDefaults,
// so a user who omits the block still gets inline image previews.
type TUIConfig struct {
	// InlineImages renders pasted/loaded images as a colored ASCII/Unicode
	// preview inline in the transcript instead of just a "[🖼 12KB png]" badge.
	// On by default; disable for terminals without truecolor/256-color support
	// or where the preview is unwanted.
	InlineImages bool `json:"inlineImages" yaml:"inlineImages"`

	// MaxImageRows caps the rendered preview height in terminal rows. A full
	// screenshot would otherwise eat the whole viewport; the default keeps the
	// preview to a glanceable strip. The preview keeps aspect ratio within
	// (terminal width, MaxImageRows).
	MaxImageRows int `json:"maxImageRows,omitempty" yaml:"maxImageRows"`
}

// ModelConfig defines a selectable model with an optional provider URL and key.
type ModelConfig struct {
	// Name is a short display name for selection (e.g., "granite", "llama3").
	Name string `json:"name" yaml:"name"`

	// Model is the full model identifier (e.g., "ollama:granite4:latest").
	Model string `json:"model" yaml:"model"`

	// ProviderURL is the base URL for this model's provider (optional).
	ProviderURL string `json:"providerUrl,omitempty" yaml:"providerUrl"`

	// APIKey is the API key for this model's provider (optional).
	APIKey string `json:"apiKey,omitempty" yaml:"apiKey"`

	// ContextSize overrides the model's context window size (in tokens). If 0,
	// auto-detected from the provider (Ollama) or defaults to 32768.
	ContextSize int `json:"contextSize,omitempty" yaml:"contextSize"`

	// Vision indicates the model accepts image inputs. When false and a
	// VisionProxy is configured, image attachments are captioned to text by the
	// proxy model before reaching this one. Auto-detected for Ollama when unset
	// (nil); explicit true/false overrides detection.
	Vision *bool `json:"vision,omitempty" yaml:"vision"`
}

// ResolveAPIKey returns the API key to use for this model, falling back to the
// provider-specific and OLLAMA_ACP_API_KEY environment variables via the shared
// package-level ResolveAPIKey.
func (m ModelConfig) ResolveAPIKey() string {
	return ResolveAPIKey(m.Model, m.APIKey)
}

// Config holds the unified application configuration.
type Config struct {
	// ---- Agent / server settings ----

	// Model to use (e.g., "ollama:llama3.1" or "openai:gpt-4"). For the TUI the
	// active model comes from Models; this is the effective single model for the
	// server and the fallback for ActiveModel.
	Model string `json:"model,omitempty" yaml:"model"`

	// ProviderURL is the base URL for the provider API (for OpenAI-compatible
	// endpoints like LM Studio).
	ProviderURL string `json:"providerUrl,omitempty" yaml:"providerUrl"`

	// APIKey is the API key for the provider (for authenticated APIs).
	APIKey string `json:"apiKey,omitempty" yaml:"apiKey"`

	// ContextSize overrides the model's context window size (in tokens). If 0,
	// auto-detected from the provider or defaults to 32768.
	ContextSize int `json:"contextSize,omitempty" yaml:"contextSize"`

	// ModelContextSizes provides per-model context size overrides (in tokens).
	ModelContextSizes map[string]int `json:"modelContextSizes,omitempty" yaml:"modelContextSizes"`

	// OllamaKeepAlive overrides the keep_alive sent on Ollama chat requests
	// (default "30m"). Ollama's prompt prefix cache lives only while the model
	// stays loaded, so a longer keep_alive avoids re-evaluating the whole
	// conversation after an idle pause. Accepts a Go duration ("10m", "24h");
	// a negative duration ("-1m") keeps the model loaded indefinitely. Note
	// this takes precedence over the server's OLLAMA_KEEP_ALIVE default.
	OllamaKeepAlive string `json:"ollamaKeepAlive,omitempty" yaml:"ollamaKeepAlive"`

	// TranscriptDir is the directory for session transcripts.
	TranscriptDir string `json:"transcriptDir,omitempty" yaml:"transcriptDir"`

	// AllowedBashPrefixes is a list of command prefixes that are auto-approved.
	// Matching is conservative: prefixes match only at a token boundary, and a
	// command containing shell metacharacters is never auto-approved. See
	// internal/authz.
	AllowedBashPrefixes []string `json:"allowedBashPrefixes,omitempty" yaml:"allowedBashPrefixes"`

	// MCPServers to connect in each session.
	MCPServers []acp.MCPServer `json:"mcpServers,omitempty" yaml:"mcpServers"`

	// HiddenTools is a list of tool names to hide from the LLM (in addition to
	// the default-demoted set, unless ShowAllTools is set).
	HiddenTools []string `json:"hiddenTools,omitempty" yaml:"hiddenTools"`

	// ShowAllTools disables the default demotion of rarely-needed tools. By
	// default the agent hides a small set of tools that duplicate simpler ones
	// for small models (the task_* terminal tools — bash covers them; the
	// plan_*_step surgery tools — plan replaces the whole plan; and, for
	// non-Anthropic models, str_replace_editor — read/write/edit/insert cover
	// it). Set true to advertise the full tool surface; HiddenTools still
	// applies on top, so you can re-hide individual tools.
	ShowAllTools bool `json:"showAllTools,omitempty" yaml:"showAllTools"`

	// MaxTurns is the maximum number of agent turns per prompt (default: 300).
	MaxTurns int `json:"maxTurns,omitempty" yaml:"maxTurns"`

	// MaxSubagentDepth caps how deeply the built-in `subagent` tool may nest
	// (a subagent spawning a subagent). 0 disables the subagent tool entirely;
	// a positive value allows that many levels of nesting below the top-level
	// session (1 = the agent may spawn one subagent, but that subagent may not
	// spawn its own). The default is 3. See internal/bridge createSubagentTool.
	MaxSubagentDepth int `json:"maxSubagentDepth,omitempty" yaml:"maxSubagentDepth"`

	// RAG holds retrieval-augmented generation settings.
	RAG *RAGConfig `json:"rag,omitempty" yaml:"rag"`

	// Memory holds persistent agent memory settings.
	Memory *MemoryConfig `json:"memory,omitempty" yaml:"memory"`

	// Artifacts holds artifact store settings (self-contained HTML documents
	// served at /artifact/<uuid> by the web UI).
	Artifacts *ArtifactsConfig `json:"artifacts,omitempty" yaml:"artifacts"`

	// Cron holds scheduled-prompt settings (one-off or recurring prompts that
	// fire as full agent turns in the owning session).
	Cron *CronConfig `json:"cron,omitempty" yaml:"cron"`

	// Workflows holds workflow orchestration settings (stateful, resumable
	// agent workflows defined in YAML).
	Workflows *WorkflowsConfig `json:"workflows,omitempty" yaml:"workflows"`

	// Browser holds settings for the agentic browser-control subsystem (a
	// dedicated Chrome instance driven over CDP). The browser_* tools let the
	// agent test and debug webapps in an isolated ephemeral profile.
	Browser *BrowserConfig `json:"browser,omitempty" yaml:"browser"`

	// AutoMode configures the LLM risk-assessment auto-approval mode.
	AutoMode *AutoModeConfig `json:"autoMode,omitempty" yaml:"autoMode"`

	// VisionProxy configures the image-captioning fallback for non-vision models.
	VisionProxy *VisionProxyConfig `json:"visionProxy,omitempty" yaml:"visionProxy"`

	// ClaudeCode holds settings for the Claude Code CLI provider (model specs
	// with the "claude:" / "claude-code:" prefix). When present and the active
	// model is a claude code spec, the bridge passes these options to the
	// ClaudeCodeProvider. When nil, sensible defaults are used.
	ClaudeCode *ClaudeCodeConfig `json:"claudeCode,omitempty" yaml:"claudeCode"`

	// Notifications configures desktop (OS-level) notifications. When enabled
	// the agent fires a toast at the end of a turn, when it asks a question,
	// and when it requests permission — useful when the user has switched
	// away from the TUI/web window mid-turn. Nil falls back to the defaults
	// (enabled for all events). See internal/notify.
	Notifications *NotificationsConfig `json:"notifications,omitempty" yaml:"notifications"`

	// Remote configures Llamington Remote: a phone as a second screen and
	// keyboard for the TUI session (internal/remote). Off unless enabled; the
	// pairing secret lives in ~/.llamington/remote.json, not here.
	Remote *remote.Config `json:"remote,omitempty" yaml:"remote"`

	// ---- TUI settings ----

	// Theme is the UI color theme name.
	Theme string `json:"theme,omitempty" yaml:"theme"`

	// Models is the list of selectable models (TUI). The active model folds into
	// the top-level Model/ProviderURL/APIKey/ContextSize via ForModel.
	Models []ModelConfig `json:"models,omitempty" yaml:"models"`

	// DefaultModel optionally pins the default active model by its ModelConfig
	// Name or full Model id, overriding the usual "first entry in Models" rule.
	// It is primarily set by a project-level config overlay so each project can
	// choose its own default model without reordering the global Models list.
	// When empty, or when no Models entry matches, ActiveModel falls back to
	// Models[0].
	DefaultModel string `json:"defaultModel,omitempty" yaml:"defaultModel"`

	// TUI holds TUI-only display options (inline image previews, preview row
	// cap). Nil falls back to the enabled-by-defaults via finalizeDefaults.
	TUI *TUIConfig `json:"tui,omitempty" yaml:"tui"`

	// ---- runtime-only (never serialized) ----

	// selectedIndex tracks the currently active model.
	selectedIndex int

	// configPath stores where a Save should write. Loading a legacy file points
	// this at the new canonical file so the first Save migrates.
	configPath string
}

// DefaultModel is the model a config falls back to when none is configured.
// It is a guess about a machine we know nothing about, so callers that have
// actually probed the machine (see internal/modeldetect) should treat an
// untouched entry for it as a placeholder rather than a user choice.
const DefaultModel = "ollama:granite4:latest"

// Transcript data lives under the canonical llamington home. LegacyTranscriptDir
// is the pre-realignment default, still recognized so existing configs and
// transcript stores can be migrated without touching custom paths.
const (
	DefaultTranscriptDir = "~/.llamington/transcripts"
	LegacyTranscriptDir  = "~/.ollama-acp/transcripts"
)

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		Model:         DefaultModel,
		TranscriptDir: DefaultTranscriptDir,
		RAG: &RAGConfig{
			Enabled:          true,
			EmbeddingModel:   "nomic-embed-text",
			MaxFragments:     3,
			MinSimilarity:    0.4,
			ChunkSize:        2000,
			CacheDir:         "~/.llamington/cache/rag",
			EmbedConcurrency: 4,
		},
		Memory: &MemoryConfig{
			Enabled:          true,
			AutoRecall:       false,
			MaxResults:       5,
			MinSimilarity:    0.35,
			HalfLifeDays:     14,
			TaskHalfLifeDays: 2,
			DedupSimilarity:  0.85,
			MaxEntries:       1000,
		},
		Artifacts: &ArtifactsConfig{
			Enabled:   true,
			MaxSizeKB: 256,
		},
		Cron: &CronConfig{
			Enabled:       true,
			MaxSchedules:  32,
			MaxQueueDepth: 8,
		},
		Workflows: &WorkflowsConfig{
			Enabled:       true,
			MaxConcurrent: 8,
		},
		Browser: &BrowserConfig{
			Enabled: true,
		},
		// Left unset rather than spelled out: every field defaults to on, so
		// an empty block is both the default and the honest representation of
		// "the user has overridden nothing".
		Notifications: &NotificationsConfig{},
		TUI: &TUIConfig{
			InlineImages: true,
			MaxImageRows: 18,
		},
		MaxSubagentDepth: 3,
	}
}

// FinalizedDefaults returns the configuration a user actually gets when there
// is no config file on disk: DefaultConfig plus the same finalizeDefaults pass
// every load applies.
//
// This, not DefaultConfig, is the baseline to compare a live config against
// when deciding whether a value is "at its default" — finalizeDefaults fills
// in fields DefaultConfig leaves zero (the local RAG embedding endpoint, for
// one), so DefaultConfig reports settings as customised that the user has
// never touched.
func FinalizedDefaults() *Config {
	cfg := DefaultConfig()
	finalizeDefaults(cfg)
	return cfg
}

// unmarshalInto decodes data into cfg, choosing JSON or YAML by file extension
// (.yaml/.yml -> YAML, everything else -> JSON).
func unmarshalInto(path string, data []byte, cfg *Config) error {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		return yaml.Unmarshal(data, cfg)
	default:
		return json.Unmarshal(data, cfg)
	}
}

// finalizeDefaults fills in missing RAG and Memory sub-fields from the defaults.
func finalizeDefaults(cfg *Config) {
	defaults := DefaultConfig()

	if cfg.RAG == nil {
		cfg.RAG = defaults.RAG
	} else {
		d := defaults.RAG
		if cfg.RAG.EmbeddingModel == "" {
			cfg.RAG.EmbeddingModel = d.EmbeddingModel
		}
		// Default the local Ollama endpoint only for the Ollama backend (or the
		// empty/unset default, which is also Ollama). Cloud backends (voyage,
		// openai-compat) resolve their own base URL inside embedstore when
		// EmbeddingURL is empty, so leaving it blank here avoids pointing a cloud
		// backend at the local Ollama server.
		if cfg.RAG.EmbeddingURL == "" &&
			(embedstore.Backend(cfg.RAG.EmbeddingBackend) == embedstore.BackendOllama || cfg.RAG.EmbeddingBackend == "") {
			cfg.RAG.EmbeddingURL = "http://localhost:11434/api" // chromem-go appends /embed
		}
		if cfg.RAG.MaxFragments == 0 {
			cfg.RAG.MaxFragments = d.MaxFragments
		}
		if cfg.RAG.MinSimilarity == 0 {
			cfg.RAG.MinSimilarity = d.MinSimilarity
		}
		if cfg.RAG.ChunkSize == 0 {
			cfg.RAG.ChunkSize = d.ChunkSize
		}
		if cfg.RAG.CacheDir == "" {
			cfg.RAG.CacheDir = d.CacheDir
		}
		if cfg.RAG.EmbedConcurrency == 0 {
			cfg.RAG.EmbedConcurrency = d.EmbedConcurrency
		}
	}

	if cfg.Memory == nil {
		cfg.Memory = defaults.Memory
	} else if d := defaults.Memory; d != nil {
		if cfg.Memory.MaxResults == 0 {
			cfg.Memory.MaxResults = d.MaxResults
		}
		if cfg.Memory.MinSimilarity == 0 {
			cfg.Memory.MinSimilarity = d.MinSimilarity
		}
		if cfg.Memory.HalfLifeDays == 0 {
			cfg.Memory.HalfLifeDays = d.HalfLifeDays
		}
		if cfg.Memory.TaskHalfLifeDays == 0 {
			cfg.Memory.TaskHalfLifeDays = d.TaskHalfLifeDays
		}
		if cfg.Memory.DedupSimilarity == 0 {
			cfg.Memory.DedupSimilarity = d.DedupSimilarity
		}
		if cfg.Memory.MaxEntries == 0 {
			cfg.Memory.MaxEntries = d.MaxEntries
		}
	}

	if cfg.Artifacts == nil {
		cfg.Artifacts = defaults.Artifacts
	} else if d := defaults.Artifacts; d != nil {
		if cfg.Artifacts.MaxSizeKB == 0 {
			cfg.Artifacts.MaxSizeKB = d.MaxSizeKB
		}
	}

	if cfg.Cron == nil {
		cfg.Cron = defaults.Cron
	} else if d := defaults.Cron; d != nil {
		if cfg.Cron.MaxSchedules == 0 {
			cfg.Cron.MaxSchedules = d.MaxSchedules
		}
		if cfg.Cron.MaxQueueDepth == 0 {
			cfg.Cron.MaxQueueDepth = d.MaxQueueDepth
		}
	}

	// Browser defaults: a nil block enables the subsystem with defaults; a
	// partially-set block keeps its explicit values and fills the rest from
	// the defaults (mirrors the Workflows/Artifacts pattern).
	if cfg.Browser == nil {
		cfg.Browser = defaults.Browser
	} else if d := defaults.Browser; d != nil {
		if cfg.Browser.Headless == "" {
			cfg.Browser.Headless = d.Headless
		}
		if cfg.Browser.ViewportWidth == 0 {
			cfg.Browser.ViewportWidth = d.ViewportWidth
		}
		if cfg.Browser.ViewportHeight == 0 {
			cfg.Browser.ViewportHeight = d.ViewportHeight
		}
		if cfg.Browser.NavTimeoutMs == 0 {
			cfg.Browser.NavTimeoutMs = d.NavTimeoutMs
		}
		if cfg.Browser.EvaluateTimeoutMs == 0 {
			cfg.Browser.EvaluateTimeoutMs = d.EvaluateTimeoutMs
		}
	}

	// Notifications need no defaulting pass beyond existing: every field is an
	// optional bool that reads as on when unset, so an absent block, an empty
	// one, and one that only flips a single event all resolve correctly
	// through the accessors. This used to be a special case that could not
	// distinguish "off" from "unmentioned" and so kept resurrecting disabled
	// events.
	if cfg.Notifications == nil {
		cfg.Notifications = defaults.Notifications
	}

	// TUI defaults: a nil block enables inline image previews with the default
	// row cap. A partially-set block keeps its explicit values and fills the
	// rest from the defaults.
	if cfg.TUI == nil {
		cfg.TUI = defaults.TUI
	} else if d := defaults.TUI; d != nil {
		if cfg.TUI.MaxImageRows == 0 {
			cfg.TUI.MaxImageRows = d.MaxImageRows
		}
	}
}

// migrateLegacyModel populates Models from the deprecated single Model field so
// TUI model selection has at least one entry.
func migrateLegacyModel(cfg *Config) {
	if len(cfg.Models) == 0 && cfg.Model != "" {
		name := cfg.Model
		if idx := strings.LastIndexByte(name, ':'); idx > 0 {
			name = name[idx+1:]
		}
		cfg.Models = []ModelConfig{{
			Name:        name,
			Model:       cfg.Model,
			ProviderURL: cfg.ProviderURL,
		}}
	}
}

// Load loads a legacy server configuration from a file. The file is parsed as
// YAML (.yaml/.yml) or JSON by extension. If the file does not exist, defaults
// are returned. RAG/Memory defaults are filled and the API key is resolved from
// the environment. Kept for compatibility with the old split config and its
// tests; the current entrypoint loads through LoadTUI.
func Load(path string) (*Config, error) {
	path = expandPath(path)

	cfg := DefaultConfig()

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			cfg.APIKey = ResolveAPIKey(cfg.Model, cfg.APIKey)
			return cfg, nil
		}
		return nil, err
	}

	if err := unmarshalInto(path, data, cfg); err != nil {
		return nil, err
	}

	finalizeDefaults(cfg)

	// Resolve API key from environment if not set in config.
	cfg.APIKey = ResolveAPIKey(cfg.Model, cfg.APIKey)

	return cfg, nil
}

// LoadTUI loads the unified configuration for the llamington TUI / in-process
// path. Resolution order:
//
//  1. the given path (or the canonical ~/.llamington/config.json when path is
//     empty), if it exists;
//  2. the legacy ~/.llamington/settings.json (old TUI file);
//  3. the legacy ~/.ollama-acp/config.yaml (old server file);
//  4. built-in defaults.
//
// When a legacy file is loaded, the config's save target is set to the new
// canonical file so the first Save migrates without touching the legacy file.
// Unlike Load, the top-level API key is NOT resolved from the environment here —
// per-model keys are resolved in memory by ForModel so a resolved key is never
// written back to disk.
func LoadTUI(path string) (*Config, error) {
	primary := path
	if primary == "" {
		primary = TUIConfigPath()
	}

	// The legacy fallback chain only applies when loading the canonical file
	// (an empty path or an explicit path pointing at it). A truly custom
	// -config path is loaded in isolation and saved back to itself.
	useLegacyChain := path == "" || expandPath(path) == expandPath(TUIConfigPath())

	// Candidate files, in precedence order. The first that exists wins.
	type candidate struct {
		path   string
		legacy bool
	}
	candidates := []candidate{{primary, false}}
	if useLegacyChain {
		candidates = append(candidates,
			candidate{legacyTUIConfigPath(), true},
			candidate{legacyServerConfigPath(), true},
		)
	}

	cfg := DefaultConfig()
	if useLegacyChain {
		cfg.configPath = expandPath(TUIConfigPath())
	} else {
		cfg.configPath = expandPath(primary)
	}

	for _, c := range candidates {
		p := expandPath(c.path)
		data, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if err := unmarshalInto(p, data, cfg); err != nil {
			return nil, err
		}
		if c.legacy {
			slog.Info("migrating legacy config; the next save writes the new file",
				"from", p, "to", cfg.configPath)
		}
		break
	}

	finalizeDefaults(cfg)
	migrateLegacyModel(cfg)

	return cfg, nil
}

// DefaultConfigPath returns the legacy server configuration file path. It is
// retained for config migration and user-facing error messages; the canonical
// unified path is TUIConfigPath.
func DefaultConfigPath() string {
	return "~/.ollama-acp/config.yaml"
}

// IsLegacyTranscriptDir reports whether path is the pre-realignment default
// transcript directory, either literally or after expanding ~. Custom paths
// are never treated as the legacy default.
func IsLegacyTranscriptDir(path string) bool {
	if path == "" {
		return false
	}
	return expandPath(path) == expandPath(LegacyTranscriptDir)
}

// TUIConfigPath returns the canonical unified user config file path.
func TUIConfigPath() string {
	return "~/.llamington/config.json"
}

// legacyTUIConfigPath is the old llamington settings file (still read).
func legacyTUIConfigPath() string {
	return "~/.llamington/settings.json"
}

// legacyServerConfigPath is the old server YAML file (still read).
func legacyServerConfigPath() string {
	return DefaultConfigPath()
}

// projectOverlayPath returns the project-local config overlay path for the
// given project directory (the session CWD). Mirrors the established
// .llamington/{commands,workflows,RAG,memory,artifacts} project-scoping
// convention: a per-project config file lives under .llamington/ in the
// project root.
func projectOverlayPath(projectDir string) string {
	return filepath.Join(projectDir, ".llamington", "config.json")
}

// ApplyProjectOverrides overlays a project-local .llamington/config.json onto c
// for the fields a project may reasonably set (the default model and theme),
// leaving every other section of the already-loaded global config untouched.
// projectDir is the session working directory; when empty, or when no overlay
// file exists, c is returned unchanged. The overlay is a sparse subset of the
// full Config schema, so it is unmarshalled into a minimal struct rather than
// the whole Config (which would zero out the global's RAG/memory/transcript/etc.
// sections that a sparse project file omits).
func (c *Config) ApplyProjectOverrides(projectDir string) error {
	if projectDir == "" {
		return nil
	}
	p := projectOverlayPath(projectDir)
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var ov projectOverrides
	switch strings.ToLower(filepath.Ext(p)) {
	case ".yaml", ".yml":
		err = yaml.Unmarshal(data, &ov)
	default:
		err = json.Unmarshal(data, &ov)
	}
	if err != nil {
		return err
	}
	if ov.DefaultModel != "" {
		c.DefaultModel = ov.DefaultModel
	}
	if ov.Theme != "" {
		c.Theme = ov.Theme
	}
	return nil
}

// projectOverrides is the subset of Config a project overlay may set. It keeps
// the project file minimal (only the default model and theme) so a project can
// pin a model and a look without reproducing (and accidentally clobbering) the
// user's global configuration.
type projectOverrides struct {
	// DefaultModel pins the active model by Name or full Model id.
	DefaultModel string `json:"defaultModel,omitempty" yaml:"defaultModel"`

	// Theme is the UI color theme name.
	Theme string `json:"theme,omitempty" yaml:"theme"`
}

// ActiveModel returns the currently selected model config. Falls back to the
// legacy top-level Model/ProviderURL fields when Models is empty.
func (c *Config) ActiveModel() ModelConfig {
	if len(c.Models) > 0 {
		// A project-level default (by Name or full Model id) wins over the
		// usual "first entry" rule, so a project can pin a default without
		// reordering the global Models list.
		if idx := c.defaultModelIndex(); idx >= 0 {
			return c.Models[idx]
		}
		if c.selectedIndex >= 0 && c.selectedIndex < len(c.Models) {
			return c.Models[c.selectedIndex]
		}
		return c.Models[0]
	}
	name := c.Model
	if idx := strings.LastIndexByte(name, ':'); idx > 0 {
		name = name[idx+1:]
	}
	return ModelConfig{
		Name:        name,
		Model:       c.Model,
		ProviderURL: c.ProviderURL,
	}
}

// defaultModelIndex returns the index in Models matching DefaultModel, matched
// by Name or full Model id. Returns -1 when DefaultModel is empty or unmatched.
func (c *Config) defaultModelIndex() int {
	if c.DefaultModel == "" {
		return -1
	}
	for i, m := range c.Models {
		if m.Name == c.DefaultModel || m.Model == c.DefaultModel {
			return i
		}
	}
	return -1
}

// SetActiveModel sets the active model by index.
func (c *Config) SetActiveModel(index int) {
	if index >= 0 && index < len(c.Models) {
		c.selectedIndex = index
	}
}

// SelectedIndex returns the currently selected model index.
func (c *Config) SelectedIndex() int {
	return c.selectedIndex
}

// ForModel returns a copy of c with the top-level agent fields (Model,
// ProviderURL, APIKey, ContextSize) resolved from m, applying the /v1 strip
// (matching the external spawn path) and env-based API-key resolution. The
// resolved key stays in memory — in in-process mode it never touches a child
// process argv or environment. All other sections (RAG, Memory, transcripts,
// bash prefixes, auto-mode) are inherited from c unchanged.
func (c *Config) ForModel(m ModelConfig) *Config {
	cp := *c
	cp.Model = m.Model
	if m.ProviderURL != "" {
		cp.ProviderURL = strings.TrimSuffix(m.ProviderURL, "/v1")
	}
	if key := m.ResolveAPIKey(); key != "" {
		cp.APIKey = key
	}
	if m.ContextSize > 0 {
		cp.ContextSize = m.ContextSize
	}
	return &cp
}

// ConfigPath returns the file Save writes to. Useful for telling the user
// exactly which file is about to change before they consent to it.
func (c *Config) ConfigPath() string {
	if c.configPath == "" {
		return expandPath(TUIConfigPath())
	}
	return c.configPath
}

// Save persists the configuration to its canonical JSON file. A config loaded
// from a legacy file is written to the new file; the legacy file is left intact.
func (c *Config) Save() error {
	if c.configPath == "" {
		c.configPath = expandPath(TUIConfigPath())
	}

	dir := filepath.Dir(c.configPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(c.configPath, data, 0644)
}

// SetTheme sets the theme and saves the config.
func (c *Config) SetTheme(theme string) error {
	c.Theme = theme
	return c.Save()
}

// APIKeyEnvVar is a provider-agnostic environment variable for the API key.
// The llamington TUI's external spawn path uses it to pass the key to the
// spawned server via the child's environment instead of argv, keeping it out of
// ps / /proc/*/cmdline.
const APIKeyEnvVar = "OLLAMA_ACP_API_KEY"

// ResolveAPIKey returns the API key for a model.
// If apiKey is provided, it is returned directly. Otherwise, falls back to
// environment variables based on model prefix:
//   - anthropic:* -> ANTHROPIC_API_KEY
//   - mistral:* -> MISTRAL_API_KEY
//   - openai:* -> OPENAI_API_KEY
//   - xai:* -> XAI_API_KEY
//
// As a final, provider-agnostic fallback it reads OLLAMA_ACP_API_KEY, which the
// TUI spawn path uses to hand the key to the child process via its environment.
func ResolveAPIKey(model, apiKey string) string {
	if apiKey != "" {
		return apiKey
	}
	switch {
	case strings.HasPrefix(model, "anthropic:"):
		if v := os.Getenv("ANTHROPIC_API_KEY"); v != "" {
			return v
		}
	case strings.HasPrefix(model, "mistral:"):
		if v := os.Getenv("MISTRAL_API_KEY"); v != "" {
			return v
		}
	case strings.HasPrefix(model, "openai:"):
		if v := os.Getenv("OPENAI_API_KEY"); v != "" {
			return v
		}
	case strings.HasPrefix(model, "xai:"):
		if v := os.Getenv("XAI_API_KEY"); v != "" {
			return v
		}
	}
	return os.Getenv(APIKeyEnvVar)
}
