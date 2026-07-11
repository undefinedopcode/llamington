package agent

import (
	"os"
	"strings"
	"testing"
)

// SEC-7: the environment passed to spawned MCP servers must NOT include the
// parent's secrets (API keys), only the minimal allowlist plus explicit
// per-server config env.
func TestMinimalMCPEnvExcludesSecrets(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-secret")
	t.Setenv("OPENAI_API_KEY", "sk-also-secret")
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("HOME", "/home/tester")
	t.Setenv("SOME_RANDOM_TOKEN", "leak-me")

	env := minimalMCPEnv(nil)

	if hasKey(env, "ANTHROPIC_API_KEY") {
		t.Errorf("ANTHROPIC_API_KEY leaked into MCP env: %v", env)
	}
	if hasKey(env, "OPENAI_API_KEY") {
		t.Errorf("OPENAI_API_KEY leaked into MCP env: %v", env)
	}
	if hasKey(env, "SOME_RANDOM_TOKEN") {
		t.Errorf("non-allowlisted var leaked into MCP env: %v", env)
	}
	if !hasKeyValue(env, "PATH", "/usr/bin:/bin") {
		t.Errorf("PATH should be passed through, env=%v", env)
	}
	if !hasKeyValue(env, "HOME", "/home/tester") {
		t.Errorf("HOME should be passed through, env=%v", env)
	}
}

// Config env is always included and takes precedence over an inherited value of
// the same name. This is how ACP_SESSION_CWD reaches the bundled tools server.
func TestMinimalMCPEnvConfigOverrides(t *testing.T) {
	t.Setenv("PATH", "/inherited/bin")

	cfg := map[string]string{
		"ACP_SESSION_CWD": "/work/project",
		"PATH":            "/override/bin",
	}
	env := minimalMCPEnv(cfg)

	if !hasKeyValue(env, "ACP_SESSION_CWD", "/work/project") {
		t.Errorf("explicit config env missing, env=%v", env)
	}
	if !hasKeyValue(env, "PATH", "/override/bin") {
		t.Errorf("config PATH should override inherited value, env=%v", env)
	}
	// And exactly one PATH entry (config wins, no duplicate from allowlist).
	if n := countKey(env, "PATH"); n != 1 {
		t.Errorf("expected exactly one PATH entry, got %d in %v", n, env)
	}
}

// A var in the allowlist that isn't set in the parent is simply omitted (no
// empty "TERM=" entry).
func TestMinimalMCPEnvOmitsUnsetAllowlisted(t *testing.T) {
	// TERM is in the allowlist; ensure an unset one is not emitted.
	t.Setenv("PATH", "/usr/bin")
	// Deliberately do not set TERM here; but the test process may already have
	// it. Guard by only asserting when it is genuinely unset.
	if _, present := os.LookupEnv("TERM"); !present {
		env := minimalMCPEnv(nil)
		if hasKey(env, "TERM") {
			t.Errorf("unset TERM should be omitted, env=%v", env)
		}
	}
}

func hasKey(env []string, key string) bool {
	return countKey(env, key) > 0
}

func countKey(env []string, key string) int {
	n := 0
	for _, e := range env {
		if strings.HasPrefix(e, key+"=") {
			n++
		}
	}
	return n
}

func hasKeyValue(env []string, key, val string) bool {
	for _, e := range env {
		if e == key+"="+val {
			return true
		}
	}
	return false
}
