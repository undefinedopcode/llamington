package bridge

import (
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

func TestClaudeMCPConfig(t *testing.T) {
	servers := []acp.MCPServer{
		{Name: "kandoo", Command: acp.FlexibleCommand{"node", "kandoo.js"}, Args: []string{"--port", "1"}, Env: acp.FlexibleEnv{"KANDOO_TOKEN": "abc"}},
		{Name: "ccperm", Command: acp.FlexibleCommand{"ccperm"}},   // reserved, skipped
		{Name: "acp-tools", Command: acp.FlexibleCommand{"tools"}}, // reserved, skipped
		{Name: "http-only", URL: "http://x", Command: nil},         // no stdio command, skipped
		{Name: "", Command: acp.FlexibleCommand{"named-server"}},   // default name
	}

	got := claudeMCPConfig(servers)
	if got == nil {
		t.Fatal("claudeMCPConfig returned nil for non-empty input")
	}

	// kandoo maps fully.
	k, ok := got["kandoo"]
	if !ok {
		t.Fatalf("expected kandoo entry, got %v", got)
	}
	if k.Command != "node" {
		t.Errorf("kandoo.Command = %q, want node", k.Command)
	}
	if len(k.Args) != 3 || k.Args[0] != "kandoo.js" || k.Args[1] != "--port" || k.Args[2] != "1" {
		t.Errorf("kandoo.Args = %v, want [kandoo.js --port 1]", k.Args)
	}
	if k.Env["KANDOO_TOKEN"] != "abc" {
		t.Errorf("kandoo.Env = %v, want KANDOO_TOKEN=abc", k.Env)
	}

	// Reserved servers excluded.
	if _, ok := got["ccperm"]; ok {
		t.Error("ccperm should be skipped (reserved)")
	}
	if _, ok := got["acp-tools"]; ok {
		t.Error("acp-tools should be skipped (reserved)")
	}
	// No-command servers excluded.
	if _, ok := got["http-only"]; ok {
		t.Error("http-only should be skipped (no stdio command)")
	}
	// Empty name defaults to "server".
	if _, ok := got["server"]; !ok {
		t.Errorf("empty-name server should default to key 'server', got %v", got)
	}
}

func TestClaudeMCPConfigNilAndEmpty(t *testing.T) {
	if got := claudeMCPConfig(nil); got != nil {
		t.Errorf("claudeMCPConfig(nil) = %v, want nil", got)
	}
	// All skipped servers → nil.
	got := claudeMCPConfig([]acp.MCPServer{{Name: "ccperm", Command: acp.FlexibleCommand{"ccperm"}}})
	if got != nil {
		t.Errorf("claudeMCPConfig with only reserved/no-command servers = %v, want nil", got)
	}
}

func TestMergeMCPConfigs(t *testing.T) {
	a := map[string]agent.MCPEntry{"kandoo": {Command: "a"}, "mine": {Command: "a"}}
	b := map[string]agent.MCPEntry{"kandoo": {Command: "b"}, "extra": {Command: "b"}}

	got := mergeMCPConfigs(a, b)
	if got["kandoo"].Command != "a" {
		t.Errorf("caller-supplied entry should win: kandoo.Command = %q, want a", got["kandoo"].Command)
	}
	if got["mine"].Command != "a" {
		t.Errorf("entry present only in a should survive: mine.Command = %q, want a", got["mine"].Command)
	}
	if got["extra"].Command != "b" {
		t.Errorf("entry present only in b should be added: extra.Command = %q, want b", got["extra"].Command)
	}

	// nil + nil → nil; nil + non-nil → non-nil (all of b's entries).
	if got := mergeMCPConfigs(nil, nil); got != nil {
		t.Errorf("mergeMCPConfigs(nil,nil) = %v, want nil", got)
	}
	if got := mergeMCPConfigs(nil, b); len(got) != 2 {
		t.Errorf("mergeMCPConfigs(nil,b) should carry b's entries, got %v", got)
	}
}
