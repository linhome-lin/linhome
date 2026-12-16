// Package adapters implements the M21 adapter factory for Stage 3 ("sleep"):
// curated episodes -> sanitized dataset -> pinned Soup QLoRA run -> exam
// verdict -> versioned adapter store with rollback.
//
// It never reads the live home implicitly, never changes live weights, and
// never promotes without an explicit operator confirmation and a PASS verdict.
package adapters

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
)

const (
	// ToolVersion is the `lin` version that owns the M21 adapter factory.
	ToolVersion = journal.Version
	// SchemaVersion is written into every M21 JSON manifest.
	SchemaVersion = 1
	// SanitizerVersion names the drop rules and lexicons used by build-dataset.
	SanitizerVersion = "m21-sanitizer-v1"
)

func nowUTC(now func() time.Time) string {
	if now == nil {
		now = time.Now
	}
	return now().UTC().Format(time.RFC3339)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// sha256File hashes a regular file and returns its hex digest and size.
func sha256File(path string) (string, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	hasher := sha256.New()
	size, err := io.Copy(hasher, file)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hasher.Sum(nil)), size, nil
}

func writeJSONFile(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

// writeJSONAtomic replaces path through a temp file in the same directory.
func writeJSONAtomic(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

func readJSONFile(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("unexpected trailing JSON in %s", filepath.Base(path))
	}
	return nil
}

// fenceRead resolves an explicitly named input path and refuses anything that
// overlaps a live home. It never opens the path.
func fenceRead(path, what string) (string, error) {
	return local.SafePath(path, what)
}

// fenceWrite resolves an output path and refuses anything that overlaps a live
// home.
func fenceWrite(path, what string) (string, error) {
	return local.SafePath(path, what)
}

// requireAbsent refuses to overwrite an existing path.
func requireAbsent(path, what string) error {
	if _, err := os.Lstat(path); err == nil {
		return journal.Refusalf("adapters: refusing to overwrite existing %s %s", what, path)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	return nil
}

// requireRegularNoSymlink stats path without following a final symlink.
func requireRegularNoSymlink(path, what string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Usagef("adapters: %s does not exist: %s", what, path)
		}
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, journal.Refusalf("adapters: refusing symlink %s %s", what, path)
	}
	return info, nil
}

func shortHash(value string, n int) string {
	if len(value) <= n {
		return value
	}
	return value[:n]
}

func isNotExist(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	var pathErr *os.PathError
	return errors.As(err, &pathErr) && os.IsNotExist(pathErr)
}

// trimToRunes shortens a string for human display without splitting a rune.
func trimToRunes(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

// OneLine replaces newlines with spaces for compact human output.
func oneLine(value string) string {
	replacer := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")
	return strings.TrimSpace(replacer.Replace(value))
}

// firstLine returns the first non-empty line of tool output (Soup's --version
// prints its version followed by the project URL).
func firstLine(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	for _, line := range strings.Split(value, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
