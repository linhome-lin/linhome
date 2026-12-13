package local

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// VerifiedFile is one checked artifact.
type VerifiedFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Status string `json:"status"`
}

// HashFile streams a SHA-256 digest (lowercase hex) without reading the file
// into memory.
func HashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// VerifyFile checks size and SHA-256 against the pinned identity. A mismatch is
// a data error (CLI exit 3); a missing file is a runtime error.
func VerifyFile(path string, expectedSize int64, expectedSHA256 string) (VerifiedFile, error) {
	info, err := os.Stat(path)
	if err != nil {
		return VerifiedFile{}, fmt.Errorf("local: stat artifact %s: %w", path, err)
	}
	digest, err := HashFile(path)
	if err != nil {
		return VerifiedFile{}, fmt.Errorf("local: hash artifact %s: %w", path, err)
	}
	if expectedSize > 0 && info.Size() != expectedSize {
		return VerifiedFile{Path: path, Size: info.Size(), SHA256: digest},
			journal.Dataf("local: %s is %d bytes, expected %d", path, info.Size(), expectedSize)
	}
	expected := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if expected != "" && digest != expected {
		return VerifiedFile{Path: path, Size: info.Size(), SHA256: digest},
			journal.Dataf("local: SHA-256 mismatch for %s: got %s, expected %s", path, digest, expected)
	}
	return VerifiedFile{Path: path, Size: info.Size(), SHA256: digest, Status: "PRESENT"}, nil
}

// ExtractZip extracts a zip into destination. Entries are validated first:
// absolute paths, drive-relative paths, and ".." components are refused, so a
// hostile archive cannot write outside the staging directory. When the archive
// has a single top-level directory (the llama.cpp release layout), its contents
// are flattened into destination exactly like the prototype's installer.
func ExtractZip(archivePath, destination string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return journal.Dataf("local: open runtime archive %s: %v", archivePath, err)
	}
	defer reader.Close()
	destination, err = SafePath(destination, "runtime extraction directory")
	if err != nil {
		return err
	}
	staging := filepath.Join(destination, ".extract")
	if err := os.RemoveAll(staging); err != nil {
		return fmt.Errorf("local: clear extraction staging: %w", err)
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return fmt.Errorf("local: create extraction staging: %w", err)
	}
	defer os.RemoveAll(staging)
	for _, entry := range reader.File {
		name, err := safeArchiveEntry(entry.Name)
		if err != nil {
			return journal.Dataf("local: refusing runtime archive entry %q: %v", entry.Name, err)
		}
		target := filepath.Join(staging, filepath.FromSlash(name))
		if !isWithin(target, staging) {
			return journal.Dataf("local: refusing runtime archive entry %q outside the extraction root", entry.Name)
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("local: create archive directory: %w", err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("local: create archive parent: %w", err)
		}
		if err := extractZipFile(entry, target); err != nil {
			return err
		}
	}
	sourceRoot := staging
	tops, err := os.ReadDir(staging)
	if err != nil {
		return fmt.Errorf("local: read extraction staging: %w", err)
	}
	if len(tops) == 1 && tops[0].IsDir() {
		sourceRoot = filepath.Join(staging, tops[0].Name())
	}
	if err := moveDirectoryContents(sourceRoot, destination); err != nil {
		return err
	}
	return nil
}

// extractZipFile writes one archive entry to target.
func extractZipFile(entry *zip.File, target string) error {
	input, err := entry.Open()
	if err != nil {
		return fmt.Errorf("local: open archive entry %s: %w", entry.Name, err)
	}
	defer input.Close()
	output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("local: create archive entry %s: %w", entry.Name, err)
	}
	if _, err := io.Copy(output, input); err != nil {
		output.Close()
		return fmt.Errorf("local: write archive entry %s: %w", entry.Name, err)
	}
	if err := output.Sync(); err != nil {
		output.Close()
		return fmt.Errorf("local: sync archive entry %s: %w", entry.Name, err)
	}
	return output.Close()
}

// moveDirectoryContents moves every child of source into destination. The
// llama.cpp zip is extracted into a staging directory first so a failed install
// never leaves a half-populated runtime directory.
func moveDirectoryContents(source, destination string) error {
	entries, err := os.ReadDir(source)
	if err != nil {
		return fmt.Errorf("local: read staging directory: %w", err)
	}
	if err := os.MkdirAll(destination, 0o755); err != nil {
		return fmt.Errorf("local: create runtime directory: %w", err)
	}
	for _, entry := range entries {
		from := filepath.Join(source, entry.Name())
		to := filepath.Join(destination, entry.Name())
		if err := os.RemoveAll(to); err != nil {
			return fmt.Errorf("local: clear existing runtime file %s: %w", to, err)
		}
		if err := os.Rename(from, to); err != nil {
			return fmt.Errorf("local: move runtime file %s: %w", to, err)
		}
	}
	return nil
}

// safeArchiveEntry validates one archive entry name.
func safeArchiveEntry(name string) (string, error) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(name, `\`, "/"))
	if trimmed == "" {
		return "", fmt.Errorf("empty entry name")
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "//") {
		return "", fmt.Errorf("absolute path")
	}
	if len(trimmed) >= 2 && trimmed[1] == ':' {
		return "", fmt.Errorf("drive-qualified path")
	}
	cleaned := filepath.ToSlash(filepath.Clean(filepath.FromSlash(trimmed)))
	if cleaned == "." || strings.HasPrefix(cleaned, "../") || cleaned == ".." {
		return "", fmt.Errorf("path escapes the extraction root")
	}
	return cleaned, nil
}

// isWithin reports whether child is parent or below it (case-insensitive on
// Windows, like journal.IsPathWithin).
func isWithin(child, parent string) bool {
	child = filepath.Clean(child)
	parent = filepath.Clean(parent)
	if strings.EqualFold(child, parent) {
		return true
	}
	return strings.HasPrefix(strings.ToLower(child), strings.ToLower(parent)+string(os.PathSeparator))
}
