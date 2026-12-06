package config

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func migrationTestConfig(t *testing.T, home, transcriptDir string) *Config {
	t.Helper()
	t.Setenv("HOME", home)
	cfg := DefaultConfig()
	cfg.TranscriptDir = transcriptDir
	cfg.configPath = filepath.Join(home, ".llamington", "config.json")
	return cfg
}

func TestIsLegacyTranscriptDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if !IsLegacyTranscriptDir(LegacyTranscriptDir) {
		t.Error("literal legacy path not recognized")
	}
	if !IsLegacyTranscriptDir(filepath.Join(home, ".ollama-acp", "transcripts")) {
		t.Error("expanded legacy path not recognized")
	}
	if IsLegacyTranscriptDir("~/.ollama-acp/other") {
		t.Error("custom path treated as legacy default")
	}
	if IsLegacyTranscriptDir("") {
		t.Error("empty path treated as legacy default")
	}
}

func TestMigrateLegacyTranscriptsMovesData(t *testing.T) {
	home := t.TempDir()
	legacyFile := filepath.Join(home, ".ollama-acp", "transcripts", "proj", "session.jsonl")
	writeFile(t, legacyFile, "session data")
	cfg := migrationTestConfig(t, home, LegacyTranscriptDir)

	var out bytes.Buffer
	if err := MigrateLegacyData(cfg, MigrateOptions{Out: &out}); err != nil {
		t.Fatalf("MigrateLegacyData: %v", err)
	}

	moved := filepath.Join(home, ".llamington", "transcripts", "proj", "session.jsonl")
	if _, err := os.Stat(moved); err != nil {
		t.Fatalf("transcript not moved: %v", err)
	}
	if _, err := os.Stat(legacyFile); !os.IsNotExist(err) {
		t.Fatalf("legacy transcript still present after move: %v", err)
	}
	if cfg.TranscriptDir != DefaultTranscriptDir {
		t.Errorf("transcriptDir = %q, want %q", cfg.TranscriptDir, DefaultTranscriptDir)
	}
	data, err := os.ReadFile(filepath.Join(home, ".llamington", "config.json"))
	if err != nil {
		t.Fatalf("canonical config not saved: %v", err)
	}
	if !strings.Contains(string(data), `"transcriptDir": "~/.llamington/transcripts"`) {
		t.Errorf("saved config did not normalize transcriptDir:\n%s", data)
	}
}

func TestMigrateLegacyTranscriptsDryRun(t *testing.T) {
	home := t.TempDir()
	legacyFile := filepath.Join(home, ".ollama-acp", "transcripts", "proj", "session.jsonl")
	writeFile(t, legacyFile, "session data")
	cfg := migrationTestConfig(t, home, LegacyTranscriptDir)

	if err := MigrateLegacyData(cfg, MigrateOptions{DryRun: true, Out: io.Discard}); err != nil {
		t.Fatalf("MigrateLegacyData dry-run: %v", err)
	}
	if _, err := os.Stat(legacyFile); err != nil {
		t.Fatalf("dry-run moved legacy data: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".llamington", "transcripts")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created destination: %v", err)
	}
	if cfg.TranscriptDir != LegacyTranscriptDir {
		t.Errorf("dry-run changed transcriptDir to %q", cfg.TranscriptDir)
	}
	if _, err := os.Stat(filepath.Join(home, ".llamington", "config.json")); !os.IsNotExist(err) {
		t.Fatalf("dry-run wrote config: %v", err)
	}
}

func TestMigrateLegacyTranscriptsMergesWithoutOverwrite(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".ollama-acp", "transcripts", "proj", "old.jsonl"), "old")
	writeFile(t, filepath.Join(home, ".ollama-acp", "transcripts", "proj", "same.jsonl"), "old-long")
	writeFile(t, filepath.Join(home, ".llamington", "transcripts", "proj", "new.jsonl"), "new")
	writeFile(t, filepath.Join(home, ".llamington", "transcripts", "proj", "same.jsonl"), "new")
	cfg := migrationTestConfig(t, home, LegacyTranscriptDir)

	var out bytes.Buffer
	if err := MigrateLegacyData(cfg, MigrateOptions{Out: &out}); err != nil {
		t.Fatalf("MigrateLegacyData: %v", err)
	}

	for _, name := range []string{"old.jsonl", "new.jsonl", "same.jsonl"} {
		if _, err := os.Stat(filepath.Join(home, ".llamington", "transcripts", "proj", name)); err != nil {
			t.Errorf("merged file %s missing: %v", name, err)
		}
	}
	kept, err := os.ReadFile(filepath.Join(home, ".llamington", "transcripts", "proj", "same.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(kept) != "new" {
		t.Errorf("destination file overwritten: %q", kept)
	}
	if !strings.Contains(out.String(), "conflict") {
		t.Errorf("merge did not report conflict:\n%s", out.String())
	}
	// Merge leaves the source in place for rollback.
	if _, err := os.Stat(filepath.Join(home, ".ollama-acp", "transcripts", "proj", "old.jsonl")); err != nil {
		t.Errorf("merge removed source: %v", err)
	}
}

func TestMigrateLeavesCustomTranscriptDir(t *testing.T) {
	home := t.TempDir()
	legacyFile := filepath.Join(home, ".ollama-acp", "transcripts", "proj", "session.jsonl")
	writeFile(t, legacyFile, "session data")
	custom := "~/custom-transcripts"
	cfg := migrationTestConfig(t, home, custom)

	if err := MigrateLegacyData(cfg, MigrateOptions{Out: io.Discard}); err != nil {
		t.Fatalf("MigrateLegacyData: %v", err)
	}
	if cfg.TranscriptDir != custom {
		t.Errorf("custom transcriptDir changed to %q", cfg.TranscriptDir)
	}
	if _, err := os.Stat(legacyFile); err != nil {
		t.Errorf("custom path migration moved legacy data: %v", err)
	}
}

func TestMigrateLegacyEnvMergesMissingKeys(t *testing.T) {
	home := t.TempDir()
	legacyEnv := filepath.Join(home, ".ollama-acp", ".env")
	canonicalEnv := filepath.Join(home, ".llamington", ".env")
	writeFile(t, legacyEnv, "A=legacy\nB=legacy-only\n")
	writeFile(t, canonicalEnv, "A=canonical\nC=canonical-only\n")
	cfg := migrationTestConfig(t, home, DefaultTranscriptDir)

	var out bytes.Buffer
	if err := MigrateLegacyData(cfg, MigrateOptions{Out: &out}); err != nil {
		t.Fatalf("MigrateLegacyData: %v", err)
	}

	data, err := os.ReadFile(canonicalEnv)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{"A=canonical", "B=legacy-only", "C=canonical-only"} {
		if !strings.Contains(got, want) {
			t.Errorf("canonical env missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "A=legacy") {
		t.Errorf("legacy value overrode canonical:\n%s", got)
	}
	legacy, err := os.ReadFile(legacyEnv)
	if err != nil {
		t.Fatal(err)
	}
	if string(legacy) != "A=legacy\nB=legacy-only\n" {
		t.Errorf("legacy env was modified:\n%s", legacy)
	}
}

func TestMigrateLegacyEnvCreatesCanonicalFile(t *testing.T) {
	home := t.TempDir()
	legacyEnv := filepath.Join(home, ".ollama-acp", ".env")
	writeFile(t, legacyEnv, "ONLY=legacy\n")
	cfg := migrationTestConfig(t, home, DefaultTranscriptDir)

	if err := MigrateLegacyData(cfg, MigrateOptions{Out: io.Discard}); err != nil {
		t.Fatalf("MigrateLegacyData: %v", err)
	}
	canonical := filepath.Join(home, ".llamington", ".env")
	data, err := os.ReadFile(canonical)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "ONLY=legacy") {
		t.Errorf("canonical env missing legacy key:\n%s", data)
	}
	info, err := os.Stat(canonical)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("canonical env mode = %o, want 600", info.Mode().Perm())
	}
}
