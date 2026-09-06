package llamington

import (
	"errors"
	"math"
	"strconv"

	"fmt"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"sort"
	"strings"
)

// The declarative registry of user-editable settings behind the settings
// dialog.
//
// config.Config carries fifteen-odd optional sub-structs and well over a
// hundred JSON fields. Exposing that by walking it reflectively would produce
// a screen with no help text, no validation, no ordering and no way to tell
// which changes actually take effect — so the exposed surface is curated by
// hand here instead, and the dialog is a pure renderer over this slice.
//
// Adding a setting is a one-line change in this file and nothing else.
//
// Get/Set are closures rather than reflected field paths for one concrete
// reason: every interesting sub-struct is a nil-able pointer with omitempty.
// Setting rag.maxFragments on a config whose RAG block is nil has to allocate
// that block *with its defaults* first, or the write produces a config that
// silently drops the rest of the RAG settings. A reflective walker needs a
// special case for exactly that; a closure just calls the section helper.

// SettingKind is how a setting's value is displayed and edited.
type SettingKind int

const (
	// KindBool is a toggle. Enter/Space flips it in place.
	KindBool SettingKind = iota
	// KindEnum is a fixed set of string values, cycled in place.
	KindEnum
	// KindInt is a bounded integer, typed into an inline editor.
	KindInt
	// KindFloat is a bounded real number, typed into an inline editor. Used
	// for the similarity thresholds and decay half-lives, where the useful
	// range is fractional and an integer would be too coarse to tune with.
	KindFloat
	// KindString is free text, typed into an inline editor.
	KindString
	// KindSecret is an API key. Displayed masked and never editable from the
	// TUI — see the note on secretSetting.
	KindSecret
	// KindAction is not a value at all: the row runs something when
	// activated, and its "value" column shows the current state that action
	// would change. It rides on the Setting shape so an action row gets the
	// list layout, navigation and mouse handling for free rather than needing
	// a parallel kind of row.
	KindAction
)

// String renders the kind for diagnostics and tests.
func (k SettingKind) String() string {
	switch k {
	case KindBool:
		return "bool"
	case KindEnum:
		return "enum"
	case KindInt:
		return "int"
	case KindFloat:
		return "float"
	case KindString:
		return "string"
	case KindSecret:
		return "secret"
	case KindAction:
		return "action"
	}
	return "unknown"
}

// ApplyScope is when a change to a setting actually takes effect.
//
// This exists because most of the config is read once, by the bridge, at
// session setup. Flipping such a value at runtime updates a struct field that
// nothing will read again until a new session starts. A settings screen that
// does not say so reads as broken, so every row carries its scope and the
// dialog shows it.
type ApplyScope int

const (
	// ApplyLive takes effect on the next repaint. Only TUI-local display
	// state qualifies.
	ApplyLive ApplyScope = iota
	// ApplyNextSession is read by the bridge at SetupSession, so an existing
	// session keeps the old value.
	ApplyNextSession
	// ApplyRestart is read once during process startup.
	ApplyRestart
)

// String renders the scope as the badge text the dialog shows on each row.
func (s ApplyScope) String() string {
	switch s {
	case ApplyLive:
		return "live"
	case ApplyNextSession:
		return "next session"
	case ApplyRestart:
		return "restart"
	}
	return "unknown"
}

// Setting is one editable configuration value.
type Setting struct {
	// Key is the dotted config path ("browser.headed"). It is the stable
	// identity of the setting: unique across the registry, used by tests and
	// shown on the row.
	Key string
	// Section groups the setting on the first level of the dialog.
	Section string
	// Label is the human-readable name shown in the list.
	Label string
	// Help is the single line shown beneath the cursor row. It should say
	// what the setting does and, where relevant, what overrides it.
	Help string
	// Kind selects the editor and the display format.
	Kind SettingKind
	// Enum is the permitted value set for KindEnum, in cycling order.
	Enum []string
	// Min and Max bound a KindInt or KindFloat, inclusive. Held as float64
	// for both so there is one range concept rather than two; the int
	// constructor takes ints and widens them, so the registry still reads in
	// whole numbers where that is what the setting means.
	Min, Max float64
	// Scope is when a change takes effect.
	Scope ApplyScope

	// Get reads the current value: a bool, string, int or float64 matching
	// Kind.
	Get func(*Config) any
	// Set validates and writes a new value. It allocates any nil sub-struct
	// it needs, and returns an error for a wrong type, an out-of-range int or
	// an unknown enum member, leaving the config untouched in each case.
	Set func(*Config, any) error
}

// DefaultValue is the value this setting has with no config file on disk.
//
// Deriving it rather than storing a copy on the Setting means the two can
// never drift: a change to the package defaults is picked up here for free.
//
// The baseline is FinalizedDefaults, not DefaultConfig, because the load-time
// defaulting pass fills fields DefaultConfig leaves zero — rag.embeddingUrl
// gets the local Ollama endpoint, for one. Comparing against DefaultConfig
// reported that setting as customised on a config the user had never
// touched, so a pristine RAG section claimed "1 changed".
//
// Note that a zero here does not always mean "off". Several subsystems keep
// their own fallbacks for an unset value (browser viewport 0 means 1366×768,
// resolved in internal/browser), which is why those settings say so in Help.
func (s Setting) DefaultValue() any {
	return s.Get(FinalizedDefaults())
}

// IsDefault reports whether the config's current value is the default one. The
// dialog uses this for the "N changed" count on a section row.
func (s Setting) IsDefault(c *Config) bool {
	if s.Kind == KindAction {
		// An action has no value, so it can never be "changed". Without this
		// the Models row would count itself as customised the moment a model
		// was configured, which is not what the section's summary means.
		return true
	}
	return s.Get(c) == s.DefaultValue()
}

// Reset restores the setting to its default value.
func (s Setting) Reset(c *Config) error {
	return s.Set(c, s.DefaultValue())
}

// Editable reports whether the setting holds a value the dialog can change.
// An action is not editable in this sense even though activating it does
// something — there is no value to set, cycle or reset.
func (s Setting) Editable() bool {
	return s.Kind != KindSecret && s.Kind != KindAction
}

// --- section accessors -------------------------------------------------

// settingSections returns the section names in registry order (first
// appearance wins), so the dialog's top level is ordered deliberately here
// rather than alphabetically by accident.
func settingSections() []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range settingsRegistry {
		if !seen[s.Section] {
			seen[s.Section] = true
			out = append(out, s.Section)
		}
	}
	return out
}

// settingsIn returns the settings in a section, in registry order.
func settingsIn(section string) []Setting {
	var out []Setting
	for _, s := range settingsRegistry {
		if s.Section == section {
			out = append(out, s)
		}
	}
	return out
}

// settingByKey looks a setting up by its dotted key.
func settingByKey(key string) (Setting, bool) {
	for _, s := range settingsRegistry {
		if s.Key == key {
			return s, true
		}
	}
	return Setting{}, false
}

// changedInSection counts the settings in a section that differ from their
// default, for the section row's summary.
func changedInSection(c *Config, section string) int {
	n := 0
	for _, s := range settingsIn(section) {
		if !s.IsDefault(c) {
			n++
		}
	}
	return n
}

// --- sub-struct accessors ----------------------------------------------
//
// Two families, and the split matters.
//
// The *Block writers allocate the named block from FinalizedDefaults when it
// is nil, so the other fields in the block keep their defaults instead of being
// zeroed. LoadTUI's finalizeDefaults already guarantees non-nil for a loaded
// config; these exist for configs built in memory (tests, a first run) and to
// make the invariant local to the write rather than an assumption about the
// caller.
//
// The *Read readers never mutate. Get is called for every visible row on
// every repaint, so if reads allocated too, merely opening the dialog on a
// sparse config would materialise every default into it — and the next edit
// would then save a file full of values the user never chose. Reads fall back
// to a throwaway defaults instance instead.

// readOr returns have when it is set, and the default block otherwise. The
// returned pointer must never be stored into a config: it may belong to a
// throwaway DefaultConfig.
func readOr[T any](have, def *T) *T {
	if have == nil {
		return def
	}
	return have
}

func ragRead(c *Config) *RAGConfig            { return readOr(c.RAG, FinalizedDefaults().RAG) }
func memoryRead(c *Config) *MemoryConfig      { return readOr(c.Memory, FinalizedDefaults().Memory) }
func browserRead(c *Config) *BrowserConfig    { return readOr(c.Browser, FinalizedDefaults().Browser) }
func tuiRead(c *Config) *TUIConfig            { return readOr(c.TUI, FinalizedDefaults().TUI) }
func visionRead(c *Config) *VisionProxyConfig { return readOr(c.VisionProxy, &VisionProxyConfig{}) }
func autoModeRead(c *Config) *AutoModeConfig  { return readOr(c.AutoMode, &AutoModeConfig{}) }
func artifactsRead(c *Config) *ArtifactsConfig {
	return readOr(c.Artifacts, FinalizedDefaults().Artifacts)
}
func cronRead(c *Config) *CronConfig { return readOr(c.Cron, FinalizedDefaults().Cron) }
func workflowsRead(c *Config) *WorkflowsConfig {
	return readOr(c.Workflows, FinalizedDefaults().Workflows)
}
func notificationsRead(c *Config) *NotificationsConfig {
	return readOr(c.Notifications, FinalizedDefaults().Notifications)
}

func ragBlock(c *Config) *RAGConfig {
	if c.RAG == nil {
		c.RAG = FinalizedDefaults().RAG
	}
	return c.RAG
}

func memoryBlock(c *Config) *MemoryConfig {
	if c.Memory == nil {
		c.Memory = FinalizedDefaults().Memory
	}
	return c.Memory
}

func browserBlock(c *Config) *BrowserConfig {
	if c.Browser == nil {
		c.Browser = FinalizedDefaults().Browser
	}
	return c.Browser
}

func tuiBlock(c *Config) *TUIConfig {
	if c.TUI == nil {
		c.TUI = FinalizedDefaults().TUI
	}
	return c.TUI
}

func visionBlock(c *Config) *VisionProxyConfig {
	if c.VisionProxy == nil {
		c.VisionProxy = &VisionProxyConfig{}
	}
	return c.VisionProxy
}

func autoModeBlock(c *Config) *AutoModeConfig {
	if c.AutoMode == nil {
		c.AutoMode = &AutoModeConfig{}
	}
	return c.AutoMode
}

func artifactsBlock(c *Config) *ArtifactsConfig {
	if c.Artifacts == nil {
		c.Artifacts = FinalizedDefaults().Artifacts
	}
	return c.Artifacts
}

func cronBlock(c *Config) *CronConfig {
	if c.Cron == nil {
		c.Cron = FinalizedDefaults().Cron
	}
	return c.Cron
}

func workflowsBlock(c *Config) *WorkflowsConfig {
	if c.Workflows == nil {
		c.Workflows = FinalizedDefaults().Workflows
	}
	return c.Workflows
}

func notificationsBlock(c *Config) *NotificationsConfig {
	if c.Notifications == nil {
		c.Notifications = FinalizedDefaults().Notifications
	}
	return c.Notifications
}

// --- constructors ------------------------------------------------------
//
// These keep the registry readable and, more usefully, keep the type
// assertion in exactly one place per kind. A Setting built through them
// cannot have a Get that returns one type and a Set that expects another,
// which is the mistake a hand-written `func(*Config, any) error` invites.

func boolSetting(key, section, label, help string, scope ApplyScope,
	get func(*Config) bool, set func(*Config, bool)) Setting {
	return Setting{
		Key: key, Section: section, Label: label, Help: help,
		Kind: KindBool, Scope: scope,
		Get: func(c *Config) any { return get(c) },
		Set: func(c *Config, v any) error {
			b, ok := v.(bool)
			if !ok {
				return fmt.Errorf("%s: want bool, got %T", key, v)
			}
			set(c, b)
			return nil
		},
	}
}

func intSetting(key, section, label, help string, scope ApplyScope, min, max int,
	get func(*Config) int, set func(*Config, int)) Setting {
	return Setting{
		Key: key, Section: section, Label: label, Help: help,
		Kind: KindInt, Scope: scope, Min: float64(min), Max: float64(max),
		Get: func(c *Config) any { return get(c) },
		Set: func(c *Config, v any) error {
			n, ok := v.(int)
			if !ok {
				return fmt.Errorf("%s: want int, got %T", key, v)
			}
			if n < min || n > max {
				return fmt.Errorf("%s: %d out of range %d..%d", key, n, min, max)
			}
			set(c, n)
			return nil
		},
	}
}

// floatSetting builds a bounded real-valued setting.
//
// Get is wrapped in roundFloat because several of these live in float32
// fields on the config. Widening a float32 back to float64 reintroduces the
// representation error — 0.4 comes back as 0.4000000059604645 — which would
// print as noise in the value column and make a setting at its default
// compare unequal to that default. Rounding at the boundary makes the
// narrower storage invisible to everything above it.
func floatSetting(key, section, label, help string, scope ApplyScope, min, max float64,
	get func(*Config) float64, set func(*Config, float64)) Setting {
	return Setting{
		Key: key, Section: section, Label: label, Help: help,
		Kind: KindFloat, Scope: scope, Min: min, Max: max,
		Get: func(c *Config) any { return roundFloat(get(c)) },
		Set: func(c *Config, v any) error {
			f, ok := v.(float64)
			if !ok {
				return fmt.Errorf("%s: want float64, got %T", key, v)
			}
			if f < min || f > max {
				return fmt.Errorf("%s: %s out of range %s..%s", key, formatFloat(f), formatFloat(min), formatFloat(max))
			}
			set(c, roundFloat(f))
			return nil
		},
	}
}

// roundFloat trims a float to six decimal places, which is finer than any of
// these settings is tuned to and coarse enough to erase float32 round-trip
// error.
func roundFloat(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

// formatFloat renders a float without trailing-zero noise: 0.4, 0.85, 14.
func formatFloat(v float64) string {
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// rangeText describes a numeric setting's permitted range, for the editor's
// help line.
func (s Setting) rangeText() string {
	switch s.Kind {
	case KindInt:
		return fmt.Sprintf("%d to %d", int(s.Min), int(s.Max))
	case KindFloat:
		return formatFloat(s.Min) + " to " + formatFloat(s.Max)
	}
	return ""
}

func stringSetting(key, section, label, help string, scope ApplyScope,
	get func(*Config) string, set func(*Config, string)) Setting {
	return Setting{
		Key: key, Section: section, Label: label, Help: help,
		Kind: KindString, Scope: scope,
		Get: func(c *Config) any { return get(c) },
		Set: func(c *Config, v any) error {
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("%s: want string, got %T", key, v)
			}
			set(c, s)
			return nil
		},
	}
}

func enumSetting(key, section, label, help string, scope ApplyScope, options []string,
	get func(*Config) string, set func(*Config, string)) Setting {
	return Setting{
		Key: key, Section: section, Label: label, Help: help,
		Kind: KindEnum, Scope: scope, Enum: options,
		Get: func(c *Config) any { return get(c) },
		Set: func(c *Config, v any) error {
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("%s: want string, got %T", key, v)
			}
			for _, opt := range options {
				if opt == s {
					set(c, s)
					return nil
				}
			}
			return fmt.Errorf("%s: %q is not one of %s", key, s, strings.Join(options, ", "))
		},
	}
}

// actionSetting builds a row that does something rather than holding a value.
//
// status supplies the value column: what the action would change, so the row
// says why you might press it. The behaviour itself lives in the dialog,
// switched on Key the same way applyLiveSetting is — keeping this file pure
// data and free of any dependency on the dialog.
func actionSetting(key, section, label, help string, status func(*Config) string) Setting {
	return Setting{
		Key: key, Section: section, Label: label, Help: help,
		Kind: KindAction, Scope: ApplyLive,
		Get: func(c *Config) any { return status(c) },
		Set: func(_ *Config, _ any) error {
			return fmt.Errorf("%s is an action, not a value", key)
		},
	}
}

// secretSetting is a read-only, masked view of an API key.
//
// Editing is deliberately refused rather than merely discouraged. A TUI text
// field paints into terminal scrollback, and this application also writes a
// transcript of the session; a key typed here would be committed to at least
// two places nobody was thinking about at the time. The cost of the
// restriction is one trip to $EDITOR for a rare operation. Help names the
// config key and the environment variable that overrides it, so the row is a
// pointer rather than a dead end.
func secretSetting(key, section, label, help string, get func(*Config) string) Setting {
	return Setting{
		Key: key, Section: section, Label: label, Help: help,
		Kind: KindSecret, Scope: ApplyNextSession,
		Get: func(c *Config) any { return get(c) },
		Set: func(_ *Config, _ any) error {
			return errors.New(secretNotEditableReason(key))
		},
	}
}

// secretNotEditableReason is the single wording for "you cannot set an API key
// here", shared by the rejected write and by the dialog's own toast so the two
// can never say different things.
func secretNotEditableReason(key string) string {
	return fmt.Sprintf("%s is not editable here — edit %s or set the provider's API key environment variable", key, DefaultConfigPath())
}

// maskSecret renders a secret for display: enough to recognise which key is
// configured, not enough to reconstruct it.
func maskSecret(v string) string {
	if v == "" {
		return "(unset)"
	}
	if len(v) <= 8 {
		return "••••"
	}
	return v[:3] + "…" + v[len(v)-4:]
}

// FormatValue renders a setting's current value for the list row.
func (s Setting) FormatValue(c *Config) string {
	v := s.Get(c)
	switch s.Kind {
	case KindBool:
		if v.(bool) {
			return "on"
		}
		return "off"
	case KindSecret:
		return maskSecret(v.(string))
	case KindInt:
		return fmt.Sprintf("%d", v.(int))
	case KindFloat:
		return formatFloat(v.(float64))
	case KindAction:
		return v.(string)
	default:
		if str, _ := v.(string); str == "" {
			return "(auto)"
		}
		return v.(string)
	}
}

// --- the registry ------------------------------------------------------

var settingsRegistry = []Setting{
	// Models. Model entries themselves are not edited here — detection
	// already knows how to probe, propose and merge without clobbering what
	// is configured, so this offers that rather than a worse hand-rolled
	// editor. See internal/modeldetect.
	actionSetting("models.detect", "Models", "Detect providers…",
		"Probe for reachable providers and add any models that are missing from your config.",
		func(c *Config) string {
			switch n := len(c.Models); n {
			case 1:
				return "1 configured"
			default:
				return fmt.Sprintf("%d configured", n)
			}
		}),

	// Appearance — the only genuinely live section: these are TUI render
	// state, applied through the same entry points /theme already uses.
	// An unset theme resolves to the default palette in themeFor, so Get
	// reports the name rather than "" — otherwise the default value would not
	// be a member of its own enum and Reset could never restore it.
	enumSetting("theme", "Appearance", "Color theme",
		"Palette for chat, diffs, and dialogs.",
		ApplyLive, ThemeNames,
		func(c *Config) string {
			if c.Theme == "" {
				return ThemeNames[0]
			}
			return c.Theme
		},
		func(c *Config, v string) { c.Theme = v }),

	boolSetting("tui.inlineImages", "Appearance", "Inline image previews",
		"Render images in the transcript instead of a [image] badge. Off suits terminals without truecolor.",
		ApplyLive,
		func(c *Config) bool { return tuiRead(c).InlineImages },
		func(c *Config, v bool) { tuiBlock(c).InlineImages = v }),

	intSetting("tui.maxImageRows", "Appearance", "Max image height (rows)",
		"Caps an inline preview so a screenshot cannot eat the whole viewport.",
		ApplyLive, 1, 100,
		func(c *Config) int { return tuiRead(c).MaxImageRows },
		func(c *Config, v int) { tuiBlock(c).MaxImageRows = v }),

	// Agent — read by the bridge when a session is built.
	intSetting("contextSize", "Agent", "Context window override",
		"0 lets the provider or the model catalog decide. Set only to override detection.",
		ApplyNextSession, 0, 10_000_000,
		func(c *Config) int { return c.ContextSize },
		func(c *Config, v int) { c.ContextSize = v }),

	intSetting("maxTurns", "Agent", "Max turns per prompt",
		"Upper bound on tool-call rounds before the agent is stopped. 0 uses the built-in default of 300.",
		ApplyNextSession, 0, 1000,
		func(c *Config) int { return c.MaxTurns },
		func(c *Config, v int) { c.MaxTurns = v }),

	intSetting("maxSubagentDepth", "Agent", "Max subagent depth",
		"How deeply subagents may nest. 0 disables spawning subagents.",
		ApplyNextSession, 0, 10,
		func(c *Config) int { return c.MaxSubagentDepth },
		func(c *Config, v int) { c.MaxSubagentDepth = v }),

	boolSetting("showAllTools", "Agent", "Show all tools",
		"Expose every built-in tool, including ones normally hidden from the model.",
		ApplyNextSession,
		func(c *Config) bool { return c.ShowAllTools },
		func(c *Config, v bool) { c.ShowAllTools = v }),

	stringSetting("ollamaKeepAlive", "Agent", "Ollama keep-alive",
		"How long Ollama holds the model resident between turns (e.g. 30m, -1 for forever). Empty uses the built-in default.",
		ApplyNextSession,
		func(c *Config) string { return c.OllamaKeepAlive },
		func(c *Config, v string) { c.OllamaKeepAlive = v }),

	stringSetting("transcriptDir", "Agent", "Transcript directory",
		"Where per-session JSON transcripts are written. Read once at startup.",
		ApplyRestart,
		func(c *Config) string { return c.TranscriptDir },
		func(c *Config, v string) { c.TranscriptDir = v }),

	// RAG — read-only knowledge retrieval from LLAMINGTON.md.
	boolSetting("rag.enabled", "RAG", "Enabled",
		"Retrieve relevant fragments from project knowledge before each turn.",
		ApplyNextSession,
		func(c *Config) bool { return ragRead(c).Enabled },
		func(c *Config, v bool) { ragBlock(c).Enabled = v }),

	enumSetting("rag.embeddingBackend", "RAG", "Embedding backend",
		"ollama embeds locally; voyage and openai-compat call a cloud API and need a key.",
		ApplyNextSession, []string{"ollama", "voyage", "openai-compat"},
		func(c *Config) string {
			if b := ragRead(c).EmbeddingBackend; b != "" {
				return b
			}
			return "ollama"
		},
		func(c *Config, v string) { ragBlock(c).EmbeddingBackend = v }),

	stringSetting("rag.embeddingModel", "RAG", "Embedding model",
		"Model used to embed fragments. Changing it re-embeds the corpus on next load.",
		ApplyNextSession,
		func(c *Config) string { return ragRead(c).EmbeddingModel },
		func(c *Config, v string) { ragBlock(c).EmbeddingModel = v }),

	stringSetting("rag.embeddingUrl", "RAG", "Embedding URL",
		"Endpoint for the embedding backend. Empty lets a cloud backend resolve its own base URL.",
		ApplyNextSession,
		func(c *Config) string { return ragRead(c).EmbeddingURL },
		func(c *Config, v string) { ragBlock(c).EmbeddingURL = v }),

	intSetting("rag.maxFragments", "RAG", "Fragments per query",
		"How many knowledge fragments are injected into a turn.",
		ApplyNextSession, 1, 50,
		func(c *Config) int { return ragRead(c).MaxFragments },
		func(c *Config, v int) { ragBlock(c).MaxFragments = v }),

	intSetting("rag.chunkSize", "RAG", "Chunk size (chars)",
		"Fragments longer than this are split before embedding.",
		ApplyNextSession, 200, 20_000,
		func(c *Config) int { return ragRead(c).ChunkSize },
		func(c *Config, v int) { ragBlock(c).ChunkSize = v }),

	floatSetting("rag.minSimilarity", "RAG", "Minimum similarity",
		"Fragments scoring below this are not injected. Higher is stricter.",
		ApplyNextSession, 0, 1,
		func(c *Config) float64 { return float64(ragRead(c).MinSimilarity) },
		func(c *Config, v float64) { ragBlock(c).MinSimilarity = float32(v) }),

	intSetting("rag.embedConcurrency", "RAG", "Embed concurrency",
		"Parallel embedding requests while indexing. Lower it if the endpoint rate-limits.",
		ApplyNextSession, 1, 32,
		func(c *Config) int { return ragRead(c).EmbedConcurrency },
		func(c *Config, v int) { ragBlock(c).EmbedConcurrency = v }),

	secretSetting("rag.embeddingApiKey", "RAG", "Embedding API key",
		"Used by the voyage and openai-compat backends. Falls back to VOYAGE_API_KEY / OPENAI_API_KEY.",
		func(c *Config) string { return ragRead(c).EmbeddingAPIKey }),

	// Memory — the writable cross-session store.
	boolSetting("memory.enabled", "Memory", "Enabled",
		"Give the agent the memory_* tools and a persistent store.",
		ApplyNextSession,
		func(c *Config) bool { return memoryRead(c).Enabled },
		func(c *Config, v bool) { memoryBlock(c).Enabled = v }),

	boolSetting("memory.autoRecall", "Memory", "Auto-recall",
		"Inject the most relevant memories before every turn, not just on an explicit recall.",
		ApplyNextSession,
		func(c *Config) bool { return memoryRead(c).AutoRecall },
		func(c *Config, v bool) { memoryBlock(c).AutoRecall = v }),

	intSetting("memory.maxResults", "Memory", "Results per recall",
		"How many memories a recall returns by default.",
		ApplyNextSession, 1, 50,
		func(c *Config) int { return memoryRead(c).MaxResults },
		func(c *Config, v int) { memoryBlock(c).MaxResults = v }),

	intSetting("memory.maxEntries", "Memory", "Max stored entries",
		"Soft cap; oldest low-importance entries are pruned past it.",
		ApplyNextSession, 10, 100_000,
		func(c *Config) int { return memoryRead(c).MaxEntries },
		func(c *Config, v int) { memoryBlock(c).MaxEntries = v }),

	floatSetting("memory.minSimilarity", "Memory", "Minimum similarity",
		"Memories scoring below this are not recalled. Higher is stricter.",
		ApplyNextSession, 0, 1,
		func(c *Config) float64 { return float64(memoryRead(c).MinSimilarity) },
		func(c *Config, v float64) { memoryBlock(c).MinSimilarity = float32(v) }),

	floatSetting("memory.dedupSimilarity", "Memory", "Duplicate threshold",
		"Above this, remembering something nudges you to update the existing entry instead.",
		ApplyNextSession, 0, 1,
		func(c *Config) float64 { return float64(memoryRead(c).DedupSimilarity) },
		func(c *Config, v float64) { memoryBlock(c).DedupSimilarity = float32(v) }),

	floatSetting("memory.halfLifeDays", "Memory", "Decay half-life (days)",
		"Recency decay for episodes. Facts, preferences and decisions never decay.",
		ApplyNextSession, 0.5, 365,
		func(c *Config) float64 { return memoryRead(c).HalfLifeDays },
		func(c *Config, v float64) { memoryBlock(c).HalfLifeDays = v }),

	floatSetting("memory.taskHalfLifeDays", "Memory", "Task half-life (days)",
		"The faster decay applied to task memories, which go stale quickly.",
		ApplyNextSession, 0.5, 365,
		func(c *Config) float64 { return memoryRead(c).TaskHalfLifeDays },
		func(c *Config, v float64) { memoryBlock(c).TaskHalfLifeDays = v }),

	// Browser — the CDP-driven Chrome subsystem.
	boolSetting("browser.enabled", "Browser", "Enabled",
		"Expose the browser_* tools and allow launching Chrome.",
		ApplyNextSession,
		func(c *Config) bool { return browserRead(c).Enabled },
		func(c *Config, v bool) { browserBlock(c).Enabled = v }),

	boolSetting("browser.headed", "Browser", "Visible window",
		"Run Chrome in a real window instead of headless. Needs a display server; BROWSER_HEADED=1 forces it on.",
		ApplyNextSession,
		func(c *Config) bool { return browserRead(c).Headed },
		func(c *Config, v bool) { browserBlock(c).Headed = v }),

	enumSetting("browser.headless", "Browser", "Headless mode",
		"Chrome's headless implementation. Empty passes plain --headless. Ignored when Visible window is on.",
		ApplyNextSession, []string{"", "new", "old"},
		func(c *Config) string { return browserRead(c).Headless },
		func(c *Config, v string) { browserBlock(c).Headless = v }),

	intSetting("browser.viewportWidth", "Browser", "Viewport width",
		"Forced per tab for deterministic screenshots. 0 uses 1366; -1 tracks the real window.",
		ApplyNextSession, -1, 7680,
		func(c *Config) int { return browserRead(c).ViewportWidth },
		func(c *Config, v int) { browserBlock(c).ViewportWidth = v }),

	intSetting("browser.viewportHeight", "Browser", "Viewport height",
		"Forced per tab for deterministic screenshots. 0 uses 768; -1 tracks the real window.",
		ApplyNextSession, -1, 4320,
		func(c *Config) int { return browserRead(c).ViewportHeight },
		func(c *Config, v int) { browserBlock(c).ViewportHeight = v }),

	intSetting("browser.navTimeoutMs", "Browser", "Navigation timeout (ms)",
		"Bounds navigation and wait operations. 0 uses 30000.",
		ApplyNextSession, 0, 300_000,
		func(c *Config) int { return browserRead(c).NavTimeoutMs },
		func(c *Config, v int) { browserBlock(c).NavTimeoutMs = v }),

	// Vision — the captioning proxy for non-vision models.
	boolSetting("visionProxy.enabled", "Vision", "Enabled",
		"Caption images with a vision model so a non-vision chat model can 'see' them.",
		ApplyNextSession,
		func(c *Config) bool { return visionRead(c).Enabled },
		func(c *Config, v bool) { visionBlock(c).Enabled = v }),

	stringSetting("visionProxy.captionModel", "Vision", "Caption model",
		"The vision model used to describe images.",
		ApplyNextSession,
		func(c *Config) string { return visionRead(c).CaptionModel },
		func(c *Config, v string) { visionBlock(c).CaptionModel = v }),

	boolSetting("visionProxy.alwaysProxy", "Vision", "Always proxy",
		"Caption images even when the chat model has native vision.",
		ApplyNextSession,
		func(c *Config) bool { return visionRead(c).AlwaysProxy },
		func(c *Config, v bool) { visionBlock(c).AlwaysProxy = v }),

	intSetting("visionProxy.maxImages", "Vision", "Max images per turn",
		"Upper bound on images captioned in a single turn. 0 means no cap.",
		ApplyNextSession, 0, 20,
		func(c *Config) int { return visionRead(c).MaxImages },
		func(c *Config, v int) { visionBlock(c).MaxImages = v }),

	secretSetting("visionProxy.captionApiKey", "Vision", "Caption API key",
		"Authenticates the caption provider when it is not the local Ollama endpoint.",
		func(c *Config) string { return visionRead(c).CaptionAPIKey }),

	// Auto-approval — LLM risk assessment for bash.
	boolSetting("autoMode.enabled", "Auto-approval", "Enabled",
		"Let an assessor model auto-approve low-risk bash instead of prompting.",
		ApplyNextSession,
		func(c *Config) bool { return autoModeRead(c).Enabled },
		func(c *Config, v bool) { autoModeBlock(c).Enabled = v }),

	stringSetting("autoMode.assessorModel", "Auto-approval", "Assessor model",
		"Model that judges each command. A small fast model is the usual choice.",
		ApplyNextSession,
		func(c *Config) string { return autoModeRead(c).AssessorModel },
		func(c *Config, v string) { autoModeBlock(c).AssessorModel = v }),

	intSetting("autoMode.timeoutMs", "Auto-approval", "Assessor timeout (ms)",
		"How long to wait for a verdict before falling back to prompting.",
		ApplyNextSession, 0, 120_000,
		func(c *Config) int { return autoModeRead(c).TimeoutMs },
		func(c *Config, v int) { autoModeBlock(c).TimeoutMs = v }),

	floatSetting("autoMode.allowConfidenceThreshold", "Auto-approval", "Confidence to auto-allow",
		"The assessor must be at least this confident before a command is approved without asking.",
		ApplyNextSession, 0, 1,
		func(c *Config) float64 { return autoModeRead(c).AllowConfidenceThreshold },
		func(c *Config, v float64) { autoModeBlock(c).AllowConfidenceThreshold = v }),

	secretSetting("autoMode.assessorApiKey", "Auto-approval", "Assessor API key",
		"Authenticates the assessor provider when it is not local.",
		func(c *Config) string { return autoModeRead(c).AssessorAPIKey }),

	// Subsystems with a single meaningful switch plus a cap.
	boolSetting("artifacts.enabled", "Subsystems", "Artifacts",
		"Let the agent publish self-contained HTML documents.",
		ApplyNextSession,
		func(c *Config) bool { return artifactsRead(c).Enabled },
		func(c *Config, v bool) { artifactsBlock(c).Enabled = v }),

	intSetting("artifacts.maxSizeKb", "Subsystems", "Artifact size cap (KB)",
		"Soft cap on a single artifact's HTML body.",
		ApplyNextSession, 16, 4096,
		func(c *Config) int { return artifactsRead(c).MaxSizeKB },
		func(c *Config, v int) { artifactsBlock(c).MaxSizeKB = v }),

	boolSetting("cron.enabled", "Subsystems", "Scheduled prompts",
		"Let the agent schedule prompts that fire as full turns in this session.",
		ApplyNextSession,
		func(c *Config) bool { return cronRead(c).Enabled },
		func(c *Config, v bool) { cronBlock(c).Enabled = v }),

	intSetting("cron.maxSchedules", "Subsystems", "Max schedules",
		"Upper bound on concurrently registered cron entries.",
		ApplyNextSession, 1, 512,
		func(c *Config) int { return cronRead(c).MaxSchedules },
		func(c *Config, v int) { cronBlock(c).MaxSchedules = v }),

	boolSetting("cron.allowInterrupt", "Subsystems", "Allow cron interrupt",
		"Permit a fired schedule to cancel an in-flight turn. Off queues it instead.",
		ApplyNextSession,
		func(c *Config) bool { return cronRead(c).AllowInterrupt },
		func(c *Config, v bool) { cronBlock(c).AllowInterrupt = v }),

	boolSetting("workflows.enabled", "Subsystems", "Workflows",
		"Let the agent run codified multi-step workflow definitions.",
		ApplyNextSession,
		func(c *Config) bool { return workflowsRead(c).Enabled },
		func(c *Config, v bool) { workflowsBlock(c).Enabled = v }),

	intSetting("workflows.maxConcurrent", "Subsystems", "Max concurrent workflows",
		"Upper bound on simultaneously running workflow instances.",
		ApplyNextSession, 1, 64,
		func(c *Config) int { return workflowsRead(c).MaxConcurrent },
		func(c *Config, v int) { workflowsBlock(c).MaxConcurrent = v }),

	// All four notification switches. The three per-event ones were held back
	// until the config could tell an explicit false from an absent field;
	// they are optional bools now, so switching one off survives a restart.
	boolSetting("notifications.enabled", "Notifications", "Enabled",
		"Master switch. Off silences every notification regardless of the toggles below.",
		ApplyNextSession,
		func(c *Config) bool { return notificationsRead(c).On() },
		func(c *Config, v bool) { notificationsBlock(c).Enabled = config.BoolPtr(v) }),

	boolSetting("notifications.turnEnd", "Notifications", "Turn finished",
		"Notify when an agent turn ends. Cancelling a turn yourself is not announced.",
		ApplyNextSession,
		func(c *Config) bool { return config.BoolOr(notificationsRead(c).TurnEnd, true) },
		func(c *Config, v bool) { notificationsBlock(c).TurnEnd = config.BoolPtr(v) }),

	boolSetting("notifications.askQuestion", "Notifications", "Question asked",
		"Notify when the agent asks you something and is waiting on the answer.",
		ApplyNextSession,
		func(c *Config) bool { return config.BoolOr(notificationsRead(c).AskQuestion, true) },
		func(c *Config, v bool) { notificationsBlock(c).AskQuestion = config.BoolPtr(v) }),

	boolSetting("notifications.permissionRequest", "Notifications", "Permission needed",
		"Notify when the agent needs a decision it could not resolve on its own.",
		ApplyNextSession,
		func(c *Config) bool { return config.BoolOr(notificationsRead(c).PermissionRequest, true) },
		func(c *Config, v bool) {
			notificationsBlock(c).PermissionRequest = config.BoolPtr(v)
		}),
}

// settingKeys returns every registered key, sorted. Test and diagnostic
// helper; the dialog iterates sections instead.
func settingKeys() []string {
	out := make([]string, 0, len(settingsRegistry))
	for _, s := range settingsRegistry {
		out = append(out, s.Key)
	}
	sort.Strings(out)
	return out
}
