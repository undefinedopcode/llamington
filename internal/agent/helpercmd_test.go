package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/selfcmd"
)

func TestToolsCommandDefaultsToSelf(t *testing.T) {
	t.Setenv(ToolsBinaryEnv, "")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path, args := ToolsCommand()
	if path != exe {
		t.Errorf("path = %q, want current executable %q", path, exe)
	}
	if len(args) != 1 || args[0] != selfcmd.MCPTools {
		t.Errorf("args = %v, want [%q]", args, selfcmd.MCPTools)
	}
}

func TestToolsCommandEnvOverride(t *testing.T) {
	t.Setenv(ToolsBinaryEnv, "/opt/legacy/ollama-acp-tools")
	path, args := ToolsCommand()
	if path != "/opt/legacy/ollama-acp-tools" {
		t.Errorf("path = %q", path)
	}
	if len(args) != 0 {
		t.Errorf("args = %v, want none", args)
	}
}

func TestResolveHelperCommandsDefaultToSelf(t *testing.T) {
	t.Setenv(ToolsBinaryEnv, "")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := NewClaudeCodeProvider(ClaudeCodeOptions{})

	cc, err := p.resolveCcpermCommand()
	if err != nil {
		t.Fatalf("resolveCcpermCommand: %v", err)
	}
	if cc.Path != exe || len(cc.Args) != 1 || cc.Args[0] != selfcmd.Ccperm {
		t.Errorf("ccperm command = %+v, want %s %s", cc, exe, selfcmd.Ccperm)
	}

	toolsPath, toolsArgs := p.resolveACPToolsCommand()
	if toolsPath != exe || len(toolsArgs) != 1 || toolsArgs[0] != selfcmd.MCPTools {
		t.Errorf("acp-tools command = %s %v, want %s %s", toolsPath, toolsArgs, exe, selfcmd.MCPTools)
	}
}

func TestResolveHelperCommandsHonorLegacyOverrides(t *testing.T) {
	legacyCcperm := filepath.Join(t.TempDir(), "ccperm")
	if err := os.WriteFile(legacyCcperm, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := NewClaudeCodeProvider(ClaudeCodeOptions{
		CcpermBinary:   legacyCcperm,
		ACPToolsBinary: "/opt/legacy/ollama-acp-tools",
	})

	cc, err := p.resolveCcpermCommand()
	if err != nil {
		t.Fatalf("resolveCcpermCommand: %v", err)
	}
	if cc.Path != legacyCcperm || len(cc.Args) != 0 {
		t.Errorf("ccperm command = %+v", cc)
	}

	toolsPath, toolsArgs := p.resolveACPToolsCommand()
	if toolsPath != "/opt/legacy/ollama-acp-tools" || len(toolsArgs) != 0 {
		t.Errorf("acp-tools command = %s %v", toolsPath, toolsArgs)
	}
}
