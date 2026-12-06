package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// MigrateOptions controls legacy-data migration.
type MigrateOptions struct {
	// DryRun reports what would change without moving files or writing config.
	DryRun bool
	// Out receives human-readable progress. Nil discards output.
	Out io.Writer
}

// LegacyTranscriptsExist reports whether the pre-realignment transcript
// directory is present. Used to decide whether an existing config can be
// normalized safely without a data migration.
func LegacyTranscriptsExist() bool {
	info, err := os.Stat(expandPath(LegacyTranscriptDir))
	return err == nil && info.IsDir()
}

// MigrateLegacyData moves transcript data from the pre-realignment default
// (~/.ollama-acp/transcripts) into the configured destination and normalizes
// the legacy default in cfg. It also merges any missing keys from
// ~/.ollama-acp/.env into ~/.llamington/.env.
//
// Migration is non-destructive: the legacy directory is never deleted, and
// existing destination files are never overwritten. A custom transcriptDir is
// left alone. The caller should run this before constructing an engine or
// transcript logger.
func MigrateLegacyData(cfg *Config, opts MigrateOptions) error {
	out := opts.Out
	if out == nil {
		out = io.Discard
	}

	legacyCfg := IsLegacyTranscriptDir(cfg.TranscriptDir)
	switch {
	case legacyCfg:
		if err := migrateTranscripts(cfg, DefaultTranscriptDir, opts, out); err != nil {
			return err
		}
	case cfg.TranscriptDir == "" || expandPath(cfg.TranscriptDir) == expandPath(DefaultTranscriptDir):
		if err := migrateTranscripts(cfg, cfg.TranscriptDir, opts, out); err != nil {
			return err
		}
	default:
		fmt.Fprintf(out, "Transcripts: leaving custom transcriptDir %s unchanged.\n", cfg.TranscriptDir)
	}

	if err := migrateLegacyEnv(opts, out); err != nil {
		return err
	}
	return nil
}

// migrateTranscripts moves or merges the legacy transcript directory into
// destRaw and updates cfg. When dry-run is set it only reports the plan.
func migrateTranscripts(cfg *Config, destRaw string, opts MigrateOptions, out io.Writer) error {
	source := expandPath(LegacyTranscriptDir)
	dest := expandPath(destRaw)
	if source == dest {
		return nil
	}

	srcInfo, srcErr := os.Stat(source)
	sourceExists := srcErr == nil && srcInfo.IsDir()
	_, destErr := os.Stat(dest)
	destExists := destErr == nil

	files, bytes := dirStats(source)
	fmt.Fprintln(out, "Transcript migration:")
	fmt.Fprintf(out, "  source:      %s\n", source)
	fmt.Fprintf(out, "  destination: %s\n", dest)

	switch {
	case !sourceExists:
		fmt.Fprintln(out, "  no legacy transcript directory found")
	case !destExists:
		fmt.Fprintf(out, "  move %d files (%s)\n", files, formatBytes(bytes))
	default:
		fmt.Fprintf(out, "  merge %d files (%s); existing destination files are kept\n", files, formatBytes(bytes))
	}

	if opts.DryRun {
		if IsLegacyTranscriptDir(cfg.TranscriptDir) {
			fmt.Fprintf(out, "  would set transcriptDir to %s\n", DefaultTranscriptDir)
		}
		return nil
	}

	if sourceExists {
		var err error
		if !destExists {
			err = moveDir(source, dest)
		} else {
			err = mergeDir(source, dest, out)
		}
		if err != nil {
			return fmt.Errorf("migrate transcripts: %w", err)
		}
		fmt.Fprintln(out, "  transcript data migrated")
	}

	if IsLegacyTranscriptDir(cfg.TranscriptDir) {
		cfg.TranscriptDir = DefaultTranscriptDir
		if err := cfg.Save(); err != nil {
			return fmt.Errorf("save migrated config: %w", err)
		}
		fmt.Fprintf(out, "  transcriptDir set to %s\n", DefaultTranscriptDir)
	}
	return nil
}

// moveDir renames src to dst, creating the parent. If the paths are on
// different filesystems it copies and verifies instead, leaving src in place.
func moveDir(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	} else if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	if err := copyTree(src, dst, false, io.Discard); err != nil {
		return err
	}
	return verifyTree(src, dst)
}

// mergeDir copies files missing from dst. Existing files are never
// overwritten; differing files are reported as conflicts.
func mergeDir(src, dst string, out io.Writer) error {
	return copyTree(src, dst, true, out)
}

// copyTree copies src into dst. When merge is true, existing destination
// files are kept and differing collisions are reported. The source is never
// removed.
func copyTree(src, dst string, merge bool, out io.Writer) error {
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dst, 0o755)
		}
		target := filepath.Join(dst, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			return os.MkdirAll(target, info.Mode().Perm())
		case info.Mode().IsRegular():
			if _, err := os.Stat(target); err == nil {
				if !merge {
					return fmt.Errorf("destination exists: %s", target)
				}
				// An existing file is left alone. A same-size file is
				// assumed to be an earlier copy; differing sizes are a
				// conflict worth surfacing.
				if existing, err := os.Stat(target); err == nil && existing.Size() != info.Size() {
					fmt.Fprintf(out, "  conflict (kept destination): %s\n", rel)
				}
				return nil
			}
			return copyFile(path, target, info.Mode().Perm())
		default:
			// Skip symlinks and special files; transcripts are regular
			// JSONL files.
			return nil
		}
	})
}

func copyFile(src, dst string, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// verifyTree checks that every regular file in src exists in dst with the same
// size, used after a cross-filesystem copy.
func verifyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		other, err := os.Stat(filepath.Join(dst, rel))
		if err != nil {
			return err
		}
		if other.Size() != info.Size() {
			return fmt.Errorf("size mismatch after copy: %s", rel)
		}
		return nil
	})
}

func dirStats(path string) (files int, bytes int64) {
	_ = filepath.WalkDir(path, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() {
			files++
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes
}

func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// migrateLegacyEnv merges missing keys from ~/.ollama-acp/.env into
// ~/.llamington/.env. Existing canonical values always win; the legacy file is
// left untouched.
func migrateLegacyEnv(opts MigrateOptions, out io.Writer) error {
	source := expandPath("~/.ollama-acp/.env")
	dest := expandPath("~/.llamington/.env")
	data, err := os.ReadFile(source)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	destData, _ := os.ReadFile(dest)
	keys := envKeys(string(destData))
	var missing []string
	for _, line := range strings.Split(string(data), "\n") {
		key, ok := envLineKey(line)
		if !ok || keys[key] {
			continue
		}
		keys[key] = true
		missing = append(missing, line)
	}
	if len(missing) == 0 {
		fmt.Fprintln(out, "Environment: no legacy keys to migrate")
		return nil
	}

	fmt.Fprintf(out, "Environment: %d legacy key(s) missing from %s\n", len(missing), dest)
	if opts.DryRun {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	_, statErr := os.Stat(dest)
	newFile := os.IsNotExist(statErr)
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	w := bufio.NewWriter(f)
	if newFile {
		_, _ = w.WriteString("# Migrated from ~/.ollama-acp/.env\n")
	} else {
		_, _ = w.WriteString("\n# Migrated from ~/.ollama-acp/.env\n")
	}
	for _, line := range missing {
		_, _ = w.WriteString(line + "\n")
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(out, "  legacy keys merged; existing values were kept")
	return nil
}

func envKeys(s string) map[string]bool {
	keys := make(map[string]bool)
	for _, line := range strings.Split(s, "\n") {
		if key, ok := envLineKey(line); ok {
			keys[key] = true
		}
	}
	return keys
}

func envLineKey(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", false
	}
	key, _, ok := strings.Cut(line, "=")
	if !ok {
		return "", false
	}
	key = strings.TrimSpace(key)
	return key, key != ""
}
