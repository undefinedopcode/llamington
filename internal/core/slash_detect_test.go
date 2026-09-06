package core

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/modeldetect"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
)

// stubReport is a detection result standing in for a real probe: one reachable
// provider with a usable model, and one that could not be reached.
func stubReport() modeldetect.Report {
	return modeldetect.Report{Results: []modeldetect.ProviderResult{
		{
			Provider:  "ollama",
			Available: true,
			Candidates: []modeldetect.Candidate{{
				Provider: "ollama", Spec: "ollama:granite4:latest", Name: "granite4",
				ContextSize: 131072, ContextConf: modeldetect.ConfExact, Tools: true, Local: true,
			}},
		},
		{Provider: "openai", Reason: "no OPENAI_API_KEY"},
	}}
}

// stubDetect installs a fake detector for the duration of a test.
func stubDetect(t *testing.T, r modeldetect.Report) {
	t.Helper()
	prev := detectFn
	detectFn = func(context.Context, bool) modeldetect.Report { return r }
	t.Cleanup(func() { detectFn = prev })
}

func newDetectServer(t *testing.T, cfg *config.Config) *server {
	t.Helper()
	h := transport.NewHandler(transport.NewStdioTransport(strings.NewReader(""), io.Discard), nil)
	b := bridge.NewBridge(h, bridge.BridgeConfig{Model: "ollama:granite4:latest"})
	return &server{bridge: b, engine: &Engine{cfg: cfg}}
}

// TestSlashDetectReportsWithoutSaving is the central guarantee of the command:
// a bare /detect changes nothing on disk.
func TestSlashDetectReportsWithoutSaving(t *testing.T) {
	stubDetect(t, stubReport())

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg, err := config.LoadTUI(path)
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}

	s := newDetectServer(t, cfg)
	out, send := s.slashResult(context.Background(), newTestSession(), "/detect")
	if !send {
		t.Fatal("/detect should produce output")
	}

	if !strings.Contains(out, "ollama") {
		t.Errorf("report omitted the reachable provider:\n%s", out)
	}
	// The reason a provider is absent is the more useful half of the output.
	if !strings.Contains(out, "no OPENAI_API_KEY") {
		t.Errorf("report omitted why openai was skipped:\n%s", out)
	}
	if !strings.Contains(out, "/detect save") {
		t.Errorf("report did not point at the save command:\n%s", out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("/detect wrote a config file without being asked to")
	}
}

// TestSlashDetectSavePersists checks the save path writes the proposal and
// makes it immediately selectable, without a restart.
func TestSlashDetectSavePersists(t *testing.T) {
	stubDetect(t, stubReport())

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg, err := config.LoadTUI(path)
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}

	s := newDetectServer(t, cfg)
	out, _ := s.slashResult(context.Background(), newTestSession(), "/detect save")
	if !strings.Contains(out, "Added 1 model") {
		t.Errorf("unexpected save result:\n%s", out)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("config was not written: %v", err)
	}
	var written struct {
		Models []config.ModelConfig `json:"models"`
	}
	if err := json.Unmarshal(data, &written); err != nil {
		t.Fatalf("written config is not valid JSON: %v", err)
	}
	if len(written.Models) != 1 {
		t.Fatalf("wrote %d models, want 1: %+v", len(written.Models), written.Models)
	}
	if written.Models[0].ContextSize != 131072 {
		t.Errorf("detected context size was lost on save: got %d, want 131072",
			written.Models[0].ContextSize)
	}

	// The bridge must see the new entry straight away, so /model can switch to
	// it in the same session.
	if got := s.bridge.ListConfigModels(); len(got) != 1 || got[0].Name != "granite4" {
		t.Errorf("bridge model list not refreshed after save: %+v", got)
	}
}

// TestSlashDetectSaveIsIdempotent checks that repeating /detect save does not
// accumulate duplicates.
func TestSlashDetectSaveIsIdempotent(t *testing.T) {
	stubDetect(t, stubReport())

	cfg, err := config.LoadTUI(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}
	s := newDetectServer(t, cfg)

	s.slashResult(context.Background(), newTestSession(), "/detect save")
	out, _ := s.slashResult(context.Background(), newTestSession(), "/detect save")

	if !strings.Contains(out, "already in your config") {
		t.Errorf("second save was not a no-op:\n%s", out)
	}
	if len(cfg.Models) != 1 {
		t.Errorf("config grew to %d models across two saves", len(cfg.Models))
	}
}

// TestSlashDetectEmptyResult checks the command degrades gracefully on a
// machine where nothing at all was found.
func TestSlashDetectEmptyResult(t *testing.T) {
	stubDetect(t, modeldetect.Report{Results: []modeldetect.ProviderResult{
		{Provider: "ollama", Reason: "no daemon reachable"},
	}})

	cfg, err := config.LoadTUI(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("LoadTUI: %v", err)
	}
	s := newDetectServer(t, cfg)

	out, _ := s.slashResult(context.Background(), newTestSession(), "/detect save")
	if !strings.Contains(out, "No usable models detected") {
		t.Errorf("unexpected empty-result output:\n%s", out)
	}
}

// TestSlashHelpListsDetect checks the command is discoverable.
func TestSlashHelpListsDetect(t *testing.T) {
	s := newDetectServer(t, config.DefaultConfig())
	out, _ := s.slashResult(context.Background(), newTestSession(), "/help")
	if !strings.Contains(out, "/detect") {
		t.Errorf("/help does not mention /detect:\n%s", out)
	}
}
