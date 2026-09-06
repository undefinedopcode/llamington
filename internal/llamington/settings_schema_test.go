package llamington

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tempConfig returns a config bound to a throwaway file, so Save() writes
// there rather than to the user's real ~/.llamington/config.json. LoadTUI
// only applies the legacy fallback chain for the canonical path, so a
// non-canonical path is loaded and saved in isolation — which is exactly what
// a test wants.
func tempConfig(t *testing.T) *Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ConfigPath() != path {
		t.Fatalf("config bound to %q, want the temp path %q — a test must never write the real config", cfg.ConfigPath(), path)
	}
	return cfg
}

// otherValue picks a valid value for s that differs from the config's current
// one, so a round-trip test can tell "persisted" from "silently reverted".
func otherValue(t *testing.T, s Setting, c *Config) any {
	t.Helper()
	switch s.Kind {
	case KindBool:
		return !s.Get(c).(bool)
	case KindInt:
		cur := s.Get(c).(int)
		if cur < int(s.Max) {
			return cur + 1
		}
		return cur - 1
	case KindFloat:
		// A step that stays in range at either end, and is representable
		// after the float32 round trip several of these make.
		cur := s.Get(c).(float64)
		if cur+0.05 <= s.Max {
			return roundFloat(cur + 0.05)
		}
		return roundFloat(cur - 0.05)
	case KindEnum:
		cur := s.Get(c).(string)
		for _, opt := range s.Enum {
			if opt != cur {
				return opt
			}
		}
		t.Fatalf("%s: enum has no alternative to %q", s.Key, cur)
	case KindString:
		return "settings-test-value"
	}
	t.Fatalf("%s: no alternative value for kind %s", s.Key, s.Kind)
	return nil
}

// TestRegistryInvariants checks the properties every entry must hold. These
// are the mistakes a one-line registry addition actually makes: a duplicated
// key, a forgotten Help, an enum with no members, an int with no range.
func TestRegistryInvariants(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range settingsRegistry {
		if s.Key == "" {
			t.Fatalf("setting with empty key (label %q)", s.Label)
		}
		if seen[s.Key] {
			t.Errorf("%s: duplicate key", s.Key)
		}
		seen[s.Key] = true

		if s.Section == "" || s.Label == "" || s.Help == "" {
			t.Errorf("%s: section/label/help must all be set", s.Key)
		}
		if s.Get == nil || s.Set == nil {
			t.Errorf("%s: Get and Set must both be set", s.Key)
		}
		if s.Kind == KindEnum && len(s.Enum) < 2 {
			t.Errorf("%s: enum needs at least two options, has %d", s.Key, len(s.Enum))
		}
		if (s.Kind == KindInt || s.Kind == KindFloat) && s.Min >= s.Max {
			t.Errorf("%s: %s range %v..%v is empty", s.Key, s.Kind, s.Min, s.Max)
		}
		if (s.Kind == KindInt || s.Kind == KindFloat) && s.rangeText() == "" {
			t.Errorf("%s: numeric setting has no range text", s.Key)
		}
	}
	if len(settingsRegistry) == 0 {
		t.Fatal("registry is empty")
	}
}

// TestGetKindAgreement pins that every Get returns the Go type its Kind
// implies. The constructors make this true by construction; the test is what
// stops a hand-written Setting from slipping in later and panicking inside
// FormatValue's type assertion.
func TestGetKindAgreement(t *testing.T) {
	cfg := DefaultConfig()
	for _, s := range settingsRegistry {
		v := s.Get(cfg)
		var ok bool
		switch s.Kind {
		case KindBool:
			_, ok = v.(bool)
		case KindInt:
			_, ok = v.(int)
		case KindFloat:
			_, ok = v.(float64)
		case KindEnum, KindString, KindSecret, KindAction:
			_, ok = v.(string)
		}
		if !ok {
			t.Errorf("%s: kind %s but Get returned %T", s.Key, s.Kind, v)
		}
	}
}

// TestGetNeverMutates pins reads as pure.
//
// The dialog calls Get for every visible row on every repaint. If a read
// allocated its block the way a write does, merely opening the dialog on a
// sparse config would materialise every default into it, and the next edit
// would save a file full of values the user never chose.
func TestGetNeverMutates(t *testing.T) {
	for _, name := range []string{"empty", "defaults"} {
		cfg := &Config{}
		if name == "defaults" {
			cfg = DefaultConfig()
		}
		before, err := json.Marshal(cfg)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		for _, s := range settingsRegistry {
			_ = s.Get(cfg)
			_ = s.FormatValue(cfg)
			_ = s.IsDefault(cfg)
		}
		for _, section := range settingSections() {
			_ = changedInSection(cfg, section)
		}
		after, err := json.Marshal(cfg)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if string(before) != string(after) {
			t.Errorf("%s config: reading every setting mutated it\nbefore: %s\nafter:  %s", name, before, after)
		}
	}
}

// TestRoundTripInMemory verifies Set-then-Get for every editable setting.
func TestRoundTripInMemory(t *testing.T) {
	for _, s := range settingsRegistry {
		if !s.Editable() {
			continue
		}
		cfg := DefaultConfig()
		want := otherValue(t, s, cfg)
		if err := s.Set(cfg, want); err != nil {
			t.Errorf("%s: Set(%v): %v", s.Key, want, err)
			continue
		}
		if got := s.Get(cfg); got != want {
			t.Errorf("%s: Get after Set = %v, want %v", s.Key, got, want)
		}
	}
}

// TestSetAllocatesNilBlockPreservingDefaults is the bug the Get/Set closures
// exist to prevent.
//
// Every interesting sub-struct is a nil-able pointer. Writing one field of a
// nil block by allocating a bare &RAGConfig{} would leave every *other* field
// at its zero value, so saving the config would silently disable the rest of
// the section — a user who nudged maxFragments would find their embedding
// model gone. The block helpers allocate from DefaultConfig instead; this
// pins that.
func TestSetAllocatesNilBlockPreservingDefaults(t *testing.T) {
	cfg := &Config{} // every sub-struct nil, as a hand-built config has

	if err := setByKey(cfg, "rag.maxFragments", 9); err != nil {
		t.Fatalf("set rag.maxFragments: %v", err)
	}
	if cfg.RAG == nil {
		t.Fatal("rag block still nil after a write into it")
	}
	if cfg.RAG.MaxFragments != 9 {
		t.Errorf("maxFragments = %d, want 9", cfg.RAG.MaxFragments)
	}
	d := DefaultConfig().RAG
	if cfg.RAG.EmbeddingModel != d.EmbeddingModel {
		t.Errorf("embeddingModel = %q, want the default %q — the sibling fields were zeroed", cfg.RAG.EmbeddingModel, d.EmbeddingModel)
	}
	if cfg.RAG.ChunkSize != d.ChunkSize {
		t.Errorf("chunkSize = %d, want the default %d", cfg.RAG.ChunkSize, d.ChunkSize)
	}
	if cfg.RAG.CacheDir != d.CacheDir {
		t.Errorf("cacheDir = %q, want the default %q", cfg.RAG.CacheDir, d.CacheDir)
	}

	// The same for a block the defaults leave nil: it must at least come into
	// existence rather than panicking.
	if err := setByKey(cfg, "visionProxy.enabled", true); err != nil {
		t.Fatalf("set visionProxy.enabled: %v", err)
	}
	if cfg.VisionProxy == nil || !cfg.VisionProxy.Enabled {
		t.Error("visionProxy block not allocated by a write into it")
	}
}

// blockOf returns the config block a key writes into ("rag" for
// "rag.maxFragments"), or "" for a top-level field.
func blockOf(key string) string {
	if i := strings.IndexByte(key, '.'); i > 0 {
		return key[:i]
	}
	return ""
}

// TestEveryBlockSurvivesAWriteIntoIt generalises the case above across the
// whole registry: writing any setting into an empty config must leave every
// other setting *in the same block* at its default.
//
// Scoped to blocks on purpose. Top-level fields (maxTurns, transcriptDir, …)
// have no sub-struct to allocate, so an empty config legitimately reports
// them as zero and the invariant does not apply — it is specifically the
// allocate-a-nil-pointer path that can zero its neighbours.
func TestEveryBlockSurvivesAWriteIntoIt(t *testing.T) {
	for _, s := range settingsRegistry {
		block := blockOf(s.Key)
		if !s.Editable() || block == "" {
			continue
		}
		empty := &Config{}
		want := otherValue(t, s, DefaultConfig())
		if err := s.Set(empty, want); err != nil {
			t.Errorf("%s: Set into empty config: %v", s.Key, err)
			continue
		}
		for _, sib := range settingsRegistry {
			if sib.Key == s.Key || blockOf(sib.Key) != block {
				continue
			}
			if got, def := sib.Get(empty), sib.DefaultValue(); got != def {
				t.Errorf("after writing %s into an empty config, sibling %s = %v, want the default %v",
					s.Key, sib.Key, got, def)
			}
		}
	}
}

// TestValidationRejectsBadValues checks that Set refuses bad input and leaves
// the config untouched, rather than half-applying it.
func TestValidationRejectsBadValues(t *testing.T) {
	cfg := DefaultConfig()

	t.Run("int out of range", func(t *testing.T) {
		s, _ := settingByKey("rag.maxFragments")
		before := s.Get(cfg)
		if err := s.Set(cfg, s.Max+1); err == nil {
			t.Error("above-max value accepted")
		}
		if err := s.Set(cfg, s.Min-1); err == nil {
			t.Error("below-min value accepted")
		}
		if got := s.Get(cfg); got != before {
			t.Errorf("value changed to %v after a rejected write, want %v", got, before)
		}
	})

	t.Run("unknown enum member", func(t *testing.T) {
		s, _ := settingByKey("theme")
		before := s.Get(cfg)
		if err := s.Set(cfg, "no-such-theme"); err == nil {
			t.Error("unknown enum member accepted")
		}
		if got := s.Get(cfg); got != before {
			t.Errorf("value changed to %v after a rejected write, want %v", got, before)
		}
	})

	t.Run("wrong type", func(t *testing.T) {
		for _, key := range []string{"rag.enabled", "rag.maxFragments", "theme", "transcriptDir"} {
			s, _ := settingByKey(key)
			if err := s.Set(cfg, struct{}{}); err == nil {
				t.Errorf("%s: struct{}{} accepted", key)
			}
		}
	})
}

// TestSecretsAreNotEditable pins the security posture: an API key is readable
// (masked) but cannot be written from the TUI.
func TestSecretsAreNotEditable(t *testing.T) {
	cfg := DefaultConfig()
	found := 0
	for _, s := range settingsRegistry {
		if s.Kind != KindSecret {
			continue
		}
		found++
		if s.Editable() {
			t.Errorf("%s: secret reports itself editable", s.Key)
		}
		if err := s.Set(cfg, "sk-live-0123456789abcdef"); err == nil {
			t.Errorf("%s: secret accepted a write", s.Key)
		}
	}
	if found == 0 {
		t.Fatal("no secret settings registered; the masking path is untested")
	}
}

// TestMaskSecretNeverLeaksTheKey checks the display path for a secret: enough
// to recognise which key is set, never enough to reconstruct it.
func TestMaskSecretNeverLeaksTheKey(t *testing.T) {
	const key = "sk-proj-abcdefghijklmnopqrstuvwxyz0123456789"
	masked := maskSecret(key)
	if strings.Contains(masked, "efghijklmnop") {
		t.Errorf("mask %q contains the body of the key", masked)
	}
	if len(masked) >= len(key) {
		t.Errorf("mask %q is not shorter than the key", masked)
	}
	if got := maskSecret(""); got != "(unset)" {
		t.Errorf("empty secret rendered as %q, want (unset)", got)
	}
	if got := maskSecret("short"); got != "••••" {
		t.Errorf("short secret rendered as %q, want a full mask", got)
	}
}

// TestDefaultsAreDefault checks that a config with no file behind it reports
// every setting as being at its default, and that Reset restores one that
// isn't.
//
// The baseline is FinalizedDefaults, which is what a user with no config file
// actually runs with. DefaultConfig is not it: the load-time defaulting pass
// fills rag.embeddingUrl, so comparing against DefaultConfig made a pristine
// RAG section claim "1 changed".
func TestDefaultsAreDefault(t *testing.T) {
	cfg := FinalizedDefaults()
	for _, s := range settingsRegistry {
		if !s.IsDefault(cfg) {
			t.Errorf("%s: a freshly defaulted config does not report the default value (%v vs %v)",
				s.Key, s.Get(cfg), s.DefaultValue())
		}
	}
	for _, section := range settingSections() {
		if n := changedInSection(cfg, section); n != 0 {
			t.Errorf("section %q reports %d changed settings in a default config", section, n)
		}
	}

	// Reset must undo an edit, including for an enum whose default is
	// synthesised rather than stored (theme reports "default" for "").
	for _, s := range settingsRegistry {
		if !s.Editable() {
			continue
		}
		c := FinalizedDefaults()
		if err := s.Set(c, otherValue(t, s, c)); err != nil {
			t.Errorf("%s: Set: %v", s.Key, err)
			continue
		}
		if s.IsDefault(c) {
			t.Errorf("%s: still reports default after being changed", s.Key)
		}
		if err := s.Reset(c); err != nil {
			t.Errorf("%s: Reset: %v", s.Key, err)
			continue
		}
		if !s.IsDefault(c) {
			t.Errorf("%s: not back to default after Reset (got %v, want %v)",
				s.Key, s.Get(c), s.DefaultValue())
		}
	}
}

// TestFreshlyLoadedConfigHasNoChangedSettings pins the baseline against a real
// load. A user who has never written a config file must see every section
// reporting nothing changed; if finalizeDefaults grows a field DefaultConfig
// leaves zero, this catches it.
func TestFreshlyLoadedConfigHasNoChangedSettings(t *testing.T) {
	cfg := tempConfig(t)
	for _, section := range settingSections() {
		if n := changedInSection(cfg, section); n != 0 {
			var which []string
			for _, s := range settingsIn(section) {
				if !s.IsDefault(cfg) {
					which = append(which, fmt.Sprintf("%s (%v vs %v)", s.Key, s.Get(cfg), s.DefaultValue()))
				}
			}
			t.Errorf("section %q reports %d changed settings on a fresh config: %s",
				section, n, strings.Join(which, ", "))
		}
	}
}

// TestPersistenceRoundTrip is the test that matters most: change each setting,
// Save, load the file back, and confirm the value survived.
//
// A setting that cannot survive this is worse than an absent one — the dialog
// would show the user a control that silently reverts. Anything failing here
// should be fixed or dropped from the registry, not shipped.
func TestPersistenceRoundTrip(t *testing.T) {
	for _, s := range settingsRegistry {
		if !s.Editable() {
			continue
		}
		t.Run(s.Key, func(t *testing.T) {
			cfg := tempConfig(t)
			want := otherValue(t, s, cfg)
			if err := s.Set(cfg, want); err != nil {
				t.Fatalf("Set(%v): %v", want, err)
			}
			if err := cfg.Save(); err != nil {
				t.Fatalf("Save: %v", err)
			}
			reloaded, err := LoadConfig(cfg.ConfigPath())
			if err != nil {
				t.Fatalf("reload: %v", err)
			}
			if got := s.Get(reloaded); got != want {
				t.Errorf("did not survive save+load: got %v, want %v", got, want)
			}
		})
	}
}

// TestSetWritesExpectedJSONPath confirms the dotted key really is the JSON
// path, so the key shown on a row is something the user can go and find in
// the file by hand.
func TestSetWritesExpectedJSONPath(t *testing.T) {
	cases := []struct {
		key  string
		val  any
		path []string
	}{
		{"rag.maxFragments", 7, []string{"rag", "maxFragments"}},
		{"memory.autoRecall", true, []string{"memory", "autoRecall"}},
		{"browser.headed", true, []string{"browser", "headed"}},
		{"tui.inlineImages", false, []string{"tui", "inlineImages"}},
		{"maxTurns", 42, []string{"maxTurns"}},
		{"theme", "dracula", []string{"theme"}},
	}
	for _, tc := range cases {
		cfg := DefaultConfig()
		if err := setByKey(cfg, tc.key, tc.val); err != nil {
			t.Errorf("%s: %v", tc.key, err)
			continue
		}
		data, err := json.Marshal(cfg)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var raw map[string]any
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		got, ok := digJSON(raw, tc.path)
		if !ok {
			t.Errorf("%s: no value at JSON path %s", tc.key, strings.Join(tc.path, "."))
			continue
		}
		if !jsonEqual(got, tc.val) {
			t.Errorf("%s: JSON path %s = %v, want %v", tc.key, strings.Join(tc.path, "."), got, tc.val)
		}
	}
}

// TestNotificationTogglesPersistWhenOff is the regression guard for the bug
// that kept these three settings out of the registry.
//
// The fields were plain bools, so an explicit false and an absent field were
// the same value, and the load-time defaulting restored anything it saw as
// false. Switching an event off therefore could not survive a restart. They
// are optional bools now; this pins that each of the four switches persists
// in both directions, independently of the others.
func TestNotificationTogglesPersistWhenOff(t *testing.T) {
	keys := []string{
		"notifications.enabled",
		"notifications.turnEnd",
		"notifications.askQuestion",
		"notifications.permissionRequest",
	}
	for _, key := range keys {
		for _, want := range []bool{false, true} {
			s, ok := settingByKey(key)
			if !ok {
				t.Fatalf("%s is not registered", key)
			}
			cfg := tempConfig(t)
			if err := s.Set(cfg, want); err != nil {
				t.Fatalf("%s: Set(%v): %v", key, want, err)
			}
			if err := cfg.Save(); err != nil {
				t.Fatalf("%s: Save: %v", key, err)
			}
			back, err := LoadConfig(cfg.ConfigPath())
			if err != nil {
				t.Fatalf("%s: reload: %v", key, err)
			}
			if got := s.Get(back).(bool); got != want {
				t.Errorf("%s: set %v, reloaded as %v", key, want, got)
			}
		}
	}
}

// TestNotificationMasterSwitchGatesTheEvents checks the master switch still
// silences the individual events, which is what ToNotify feeds the notifier.
func TestNotificationMasterSwitchGatesTheEvents(t *testing.T) {
	cfg := FinalizedDefaults()
	if !cfg.Notifications.TurnEndOn() {
		t.Fatal("turn-end notifications are off by default")
	}
	off := false
	cfg.Notifications.Enabled = &off
	if cfg.Notifications.TurnEndOn() || cfg.Notifications.AskQuestionOn() || cfg.Notifications.PermissionRequestOn() {
		t.Error("an event still fires with the master switch off")
	}
}

// TestNotificationsUnsetMeansOn checks the three states an absent block can
// take — nil, empty, and partially set — all resolve to the documented
// defaults rather than to Go's zero values.
func TestNotificationsUnsetMeansOn(t *testing.T) {
	var nilCfg *NotificationsConfig
	if !nilCfg.On() || !nilCfg.TurnEndOn() {
		t.Error("a nil notifications block does not default to on")
	}

	empty := &NotificationsConfig{}
	if !empty.On() || !empty.TurnEndOn() || !empty.AskQuestionOn() || !empty.PermissionRequestOn() {
		t.Error("an empty notifications block does not default to on")
	}

	off := false
	partial := &NotificationsConfig{TurnEnd: &off}
	if partial.TurnEndOn() {
		t.Error("an explicitly disabled event reads as on")
	}
	if !partial.AskQuestionOn() || !partial.PermissionRequestOn() {
		t.Error("disabling one event disabled the others")
	}
}

// TestSectionsCoverRegistry checks the two views of the registry agree, since
// the dialog navigates by section and would silently hide anything missed.
func TestSectionsCoverRegistry(t *testing.T) {
	total := 0
	for _, section := range settingSections() {
		in := settingsIn(section)
		if len(in) == 0 {
			t.Errorf("section %q has no settings", section)
		}
		total += len(in)
	}
	if total != len(settingsRegistry) {
		t.Errorf("sections cover %d settings, registry has %d", total, len(settingsRegistry))
	}
	for _, key := range settingKeys() {
		if _, ok := settingByKey(key); !ok {
			t.Errorf("settingByKey(%q) missed a registered key", key)
		}
	}
	if _, ok := settingByKey("no.such.setting"); ok {
		t.Error("settingByKey invented a setting")
	}
}

// TestFloatValuesSurviveFloat32Storage is the precision guard.
//
// Several of these settings live in float32 fields. Widening one back to
// float64 reintroduces the representation error — 0.4 becomes
// 0.4000000059604645 — which would show as noise in the value column and make
// a setting sitting at its default compare unequal to that default. The
// rounding in floatSetting is what hides the narrower storage; this pins it.
func TestFloatValuesSurviveFloat32Storage(t *testing.T) {
	s, ok := settingByKey("rag.minSimilarity")
	if !ok {
		t.Fatal("rag.minSimilarity is not registered")
	}
	cfg := FinalizedDefaults()

	if got := s.Get(cfg).(float64); got != 0.4 {
		t.Errorf("default reads back as %v, want exactly 0.4", got)
	}
	if got := s.FormatValue(cfg); got != "0.4" {
		t.Errorf("default renders as %q, want \"0.4\"", got)
	}
	if !s.IsDefault(cfg) {
		t.Error("the default value does not compare equal to itself")
	}

	for _, v := range []float64{0.05, 0.33, 0.7, 0.95, 1} {
		if err := s.Set(cfg, v); err != nil {
			t.Fatalf("Set(%v): %v", v, err)
		}
		if got := s.Get(cfg).(float64); got != v {
			t.Errorf("set %v, read back %v", v, got)
		}
	}
}

// TestFloatRangeIsEnforced checks the bounds reject values outside them and
// leave the config alone.
func TestFloatRangeIsEnforced(t *testing.T) {
	s, _ := settingByKey("rag.minSimilarity")
	cfg := FinalizedDefaults()
	before := s.Get(cfg)

	for _, v := range []float64{-0.1, 1.5} {
		if err := s.Set(cfg, v); err == nil {
			t.Errorf("Set(%v) was accepted; range is %v..%v", v, s.Min, s.Max)
		}
	}
	if got := s.Get(cfg); got != before {
		t.Errorf("a rejected write changed the value to %v", got)
	}
	if err := s.Set(cfg, 1.0); err != nil {
		t.Errorf("the inclusive upper bound was rejected: %v", err)
	}
	// An int is not a float: the kinds must not silently interconvert, or a
	// caller could write 0 where 0.0 was meant and never learn of it.
	if err := s.Set(cfg, 1); err == nil {
		t.Error("an int was accepted for a float setting")
	}
}

// TestFormatValue covers the display strings the dialog puts in the value
// column.
func TestFormatValue(t *testing.T) {
	cfg := DefaultConfig()
	cases := []struct{ key, want string }{
		{"rag.enabled", "on"},
		{"memory.autoRecall", "off"},
		{"rag.maxFragments", "3"},
		{"theme", "default"},
		{"rag.minSimilarity", "0.4"},
		{"memory.dedupSimilarity", "0.85"},
		{"memory.halfLifeDays", "14"},
		{"browser.headless", "(auto)"}, // empty enum member reads as auto
		{"rag.embeddingApiKey", "(unset)"},
	}
	for _, tc := range cases {
		s, ok := settingByKey(tc.key)
		if !ok {
			t.Errorf("%s: not registered", tc.key)
			continue
		}
		if got := s.FormatValue(cfg); got != tc.want {
			t.Errorf("%s: FormatValue = %q, want %q", tc.key, got, tc.want)
		}
	}
}

// TestScopeBadges checks that the scopes are assigned deliberately: the
// Appearance section is the only live one, and nothing else claims to be.
func TestScopeBadges(t *testing.T) {
	for _, s := range settingsRegistry {
		if s.Kind == KindAction {
			// Actions are not values and carry no badge; settingRowText
			// leaves the column blank for them.
			continue
		}
		if s.Scope == ApplyLive && s.Section != "Appearance" {
			t.Errorf("%s: claims ApplyLive outside Appearance; only TUI render state applies live", s.Key)
		}
		if s.Scope.String() == "unknown" {
			t.Errorf("%s: unknown apply scope", s.Key)
		}
	}
}

// --- helpers -----------------------------------------------------------

// setByKey is the "look it up and write it" path the dialog will use.
func setByKey(c *Config, key string, v any) error {
	s, ok := settingByKey(key)
	if !ok {
		return os.ErrNotExist
	}
	return s.Set(c, v)
}

// digJSON walks a decoded JSON object along a path of keys.
func digJSON(m map[string]any, path []string) (any, bool) {
	var cur any = m
	for _, key := range path {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = obj[key]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// jsonEqual compares a decoded JSON value with the Go value that produced it,
// bridging the float64-for-every-number gap.
func jsonEqual(got, want any) bool {
	if n, ok := want.(int); ok {
		f, ok := got.(float64)
		return ok && int(f) == n
	}
	return got == want
}
