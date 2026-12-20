package portable

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linhome/lin/internal/journal"
)

// ToolVersion is the lin version recorded in bundles, pointers and import
// records. It tracks journal.Version so every artifact reports one tool version.
var ToolVersion = journal.Version

// usageError/dataError wrap the shared CLI error classification.
func usageError(format string, args ...any) error {
	return journal.Usagef("portable: "+format, args...)
}

func dataError(format string, args ...any) error {
	return journal.Dataf("portable: "+format, args...)
}

// nowUTC formats the clock as UTC RFC3339 seconds.
func nowUTC(now func() time.Time) string {
	if now == nil {
		now = time.Now
	}
	return now().UTC().Format(time.RFC3339)
}

// nowUTCCompact formats the clock as a sortable UTC stamp for bundle ids and
// backup directory names.
func nowUTCCompact(now func() time.Time) string {
	if now == nil {
		now = time.Now
	}
	return now().UTC().Format("20060102-150405")
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sha256File(path string) (string, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	hasher := sha256.New()
	written, err := io.Copy(hasher, file)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hasher.Sum(nil)), written, nil
}

// normalizeSlash converts a platform path to the forward-slash form used in
// manifests and bundle file names.
func normalizeSlash(path string) string {
	return filepath.ToSlash(path)
}

// safeRelativePath reports whether relative is a safe home/bundle-relative
// path: forward slashes only, no absolute/drive/root, no ".", "..", empty or
// Windows-reserved segments, no control characters, no trailing dot/space and
// no colon (which also blocks alternate data streams). It is the lexical fence
// applied to every manifest path before a file is read or written.
func safeRelativePath(relative string) bool {
	if relative == "" || len(relative) > 1024 || !utf8.ValidString(relative) {
		return false
	}
	if strings.ContainsAny(relative, "\\\x00") {
		return false
	}
	if strings.HasPrefix(relative, "/") {
		return false
	}
	for _, character := range relative {
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	if strings.Count(relative, ":") > 0 {
		return false
	}
	segments := strings.Split(relative, "/")
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		if len(segment) > 255 {
			return false
		}
		if strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " ") {
			return false
		}
		if isReservedWindowsName(segment) {
			return false
		}
	}
	return true
}

// isReservedWindowsName reports whether a path segment is a reserved DOS device
// name (CON, PRN, AUX, NUL, COM1-9, LPT1-9), with or without an extension.
func isReservedWindowsName(segment string) bool {
	base := segment
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	upper := strings.ToUpper(strings.TrimSpace(base))
	switch upper {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) {
		last := upper[3]
		return last >= '1' && last <= '9'
	}
	return false
}

// bundleFilePath maps a manifest path to its file under the bundle's home/.
func bundleFilePath(bundleDir, relative string) string {
	return filepath.Join(bundleDir, HomeDirName, filepath.FromSlash(relative))
}

// writeFileAtomic writes data through a temp file in the same directory and
// renames it into place. The parent must exist.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tempPath := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempPath)
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("fsync %s: %w", path, err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("close %s: %w", path, err)
	}
	if err := os.Chmod(tempPath, perm); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("rename %s into place: %w", path, err)
	}
	return nil
}

// writeFileMkdirAll writes data to path after creating parent directories.
func writeFileMkdirAll(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create directory for %s: %w", path, err)
	}
	return writeFileAtomic(path, data, perm)
}

// readRegularFile reads one regular file after refusing a symlink or special
// file at the final component. The caller has already fenced the path.
func readRegularFile(path, what string) ([]byte, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, journal.Dataf("%s %s does not exist", what, path)
		}
		return nil, nil, fmt.Errorf("stat %s %s: %w", what, path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, nil, journal.Refusalf("portable: refusing symlinked %s %s", what, path)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, journal.Dataf("%s %s is not a regular file", what, path)
	}
	if info.Size() > MaxFileBytes {
		return nil, nil, journal.Dataf("%s %s is %d bytes, over the %d-byte per-file limit", what, path, info.Size(), MaxFileBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s %s: %w", what, path, err)
	}
	return data, info, nil
}

// dirIsEmpty reports whether dir exists and has no entries.
func dirIsEmpty(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	return len(entries) == 0, nil
}

// countTree counts regular files and bytes under root (symlinks/special files
// are refused). It is used for the pre-import target backup summary.
func countTree(root string) (int, int64, error) {
	files := 0
	var total int64
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return journal.Refusalf("portable: refusing symlink %s in the target backup tree", path)
		}
		if !entry.Type().IsRegular() {
			return journal.Dataf("portable: refusing special file %s in the target backup tree", path)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files++
		total += info.Size()
		return nil
	})
	return files, total, err
}

// removeIfExists removes path recursively when it exists, never following a
// symlink at the final component. It is used only for staging/tombstone paths
// created by this package.
func removeIfExists(path string) {
	if path == "" {
		return
	}
	info, err := os.Lstat(path)
	if err != nil {
		return
	}
	if info.Mode()&os.ModeSymlink != 0 {
		_ = os.Remove(path)
		return
	}
	_ = os.RemoveAll(path)
}

// shortHex returns the first n characters of a hash-ish value.
func shortHex(value string, n int) string {
	if len(value) <= n {
		return value
	}
	return value[:n]
}

// stringSet returns the sorted unique elements of values.
func stringSet(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sortStrings(out)
	return out
}

func sortStrings(values []string) {
	for index := 1; index < len(values); index++ {
		for inner := index; inner > 0 && values[inner] < values[inner-1]; inner-- {
			values[inner], values[inner-1] = values[inner-1], values[inner]
		}
	}
}

// marshalJSONIndent renders human-readable deterministic JSON with a trailing
// newline.
func marshalJSONIndent(value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
