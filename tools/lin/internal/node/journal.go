package node

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// SnapshotJournal reads every v4 session journal under <home>/sessions and
// returns a portable, read-only digest. The home is never modified; absolute
// paths are not recorded, only paths relative to sessions/ with forward
// slashes, so two bearers with different home locations can agree on the same
// journal state.
//
// A torn, corrupt or unreadable journal is refused: a signed checkpoint claims
// a complete sealed state, so it must not silently seal a partial frame.
func SnapshotJournal(home string) (*JournalSnapshot, error) {
	if strings.TrimSpace(home) == "" {
		return nil, journal.Usagef("node: journal home must not be blank")
	}
	absolute, err := filepath.Abs(home)
	if err != nil {
		return nil, journal.Usagef("node: resolve journal home %q: %v", home, err)
	}
	absolute = filepath.Clean(absolute)
	info, err := os.Stat(absolute)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Dataf("journal home %s does not exist", absolute)
		}
		return nil, fmt.Errorf("stat journal home %s: %w", absolute, err)
	}
	if !info.IsDir() {
		return nil, journal.Dataf("journal home %s is not a directory", absolute)
	}
	root := filepath.Join(absolute, "sessions")
	if _, err := os.Stat(root); err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Dataf("journal home %s has no sessions/ directory to seal", absolute)
		}
		return nil, fmt.Errorf("stat sessions root %s: %w", root, err)
	}

	files := make([]JournalFile, 0)
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Name() != journal.LogFilename {
			return nil
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		slashPath := filepath.ToSlash(relative)
		if !safeSnapshotPath(slashPath) {
			return fmt.Errorf("journal path %q does not match the v4 layout <project>/<session>/%s", slashPath, journal.LogFilename)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("read journal %s: %w", path, readErr)
		}
		decoded, analyzeErr := journal.Analyze(data, journal.EncodingZstd, journal.AnalyzeOptions{})
		if analyzeErr != nil {
			return fmt.Errorf("journal %s does not decode: %w", slashPath, analyzeErr)
		}
		if decoded.Header == nil {
			return fmt.Errorf("journal %s has no v4 header", slashPath)
		}
		if decoded.Header.Version != journal.SessionFormatVersion {
			return fmt.Errorf("journal %s is v%d; a checkpoint seals v%d only", slashPath, decoded.Header.Version, journal.SessionFormatVersion)
		}
		if decoded.TornStart != nil {
			return fmt.Errorf("journal %s has a torn final frame at byte %d; refusing to seal a partial journal", slashPath, *decoded.TornStart)
		}
		lastSeq := int64(-1)
		if decoded.LastSeq != nil {
			lastSeq = *decoded.LastSeq
		} else if decoded.EventCount != 0 {
			return fmt.Errorf("journal %s reports %d events without a last seq", slashPath, decoded.EventCount)
		}
		files = append(files, JournalFile{
			Path:                slashPath,
			Bytes:               decoded.Bytes,
			Sha256:              decoded.Sha256,
			Events:              decoded.EventCount,
			LastSeq:             lastSeq,
			EventSequenceSha256: decoded.EventSequenceSha256,
		})
		return nil
	})
	if walkErr != nil {
		return nil, journal.Dataf("snapshot journal home %s: %v", absolute, walkErr)
	}
	if len(files) == 0 {
		return nil, journal.Dataf("journal home %s has no v4 session journals under sessions/", absolute)
	}
	sort.Slice(files, func(left, right int) bool { return files[left].Path < files[right].Path })
	snapshot := &JournalSnapshot{Files: files, FileCount: len(files)}
	for _, file := range files {
		snapshot.TotalBytes += file.Bytes
		snapshot.TotalEvents += file.Events
	}
	digest, err := journalSnapshotDigest(files)
	if err != nil {
		return nil, fmt.Errorf("digest journal snapshot: %w", err)
	}
	snapshot.Digest = digest
	if err := ValidateJournalSnapshot(snapshot); err != nil {
		return nil, journal.Dataf("internal journal snapshot check failed: %v", err)
	}
	return snapshot, nil
}

// journalSnapshotDigest is sha256(JournalSnapshotDomain + canonicalJSON(files)).
// The digest commits to paths, sizes, container hashes, event counts and
// logical event-sequence hashes in sorted path order.
func journalSnapshotDigest(files []JournalFile) (string, error) {
	raw, err := json.Marshal(files)
	if err != nil {
		return "", err
	}
	canonical, err := canonicalJSON(raw)
	if err != nil {
		return "", err
	}
	return sha256Hex(append([]byte(JournalSnapshotDomain), canonical...)), nil
}

// ValidateJournalSnapshot checks the internal consistency of a checkpoint's
// journal digest. It is called on every signed checkpoint before it can enter
// the lineage, so a peer cannot smuggle an inconsistent snapshot.
func ValidateJournalSnapshot(snapshot *JournalSnapshot) error {
	if snapshot == nil {
		return fmt.Errorf("journal snapshot is missing")
	}
	if len(snapshot.Files) == 0 {
		return fmt.Errorf("journal snapshot has no files")
	}
	if snapshot.FileCount != len(snapshot.Files) {
		return fmt.Errorf("journal snapshot file_count %d does not match %d files", snapshot.FileCount, len(snapshot.Files))
	}
	var totalBytes, totalEvents int64
	previousPath := ""
	for index, file := range snapshot.Files {
		if err := validateJournalFile(file); err != nil {
			return fmt.Errorf("file %d: %v", index, err)
		}
		if index > 0 && file.Path <= previousPath {
			return fmt.Errorf("journal snapshot files are not strictly sorted by path (%q after %q)", file.Path, previousPath)
		}
		previousPath = file.Path
		totalBytes += file.Bytes
		totalEvents += file.Events
	}
	if snapshot.TotalBytes != totalBytes {
		return fmt.Errorf("journal snapshot total_bytes %d does not match %d", snapshot.TotalBytes, totalBytes)
	}
	if snapshot.TotalEvents != totalEvents {
		return fmt.Errorf("journal snapshot total_events %d does not match %d", snapshot.TotalEvents, totalEvents)
	}
	digest, err := journalSnapshotDigest(snapshot.Files)
	if err != nil {
		return err
	}
	if !isHex64(snapshot.Digest) || snapshot.Digest != digest {
		return fmt.Errorf("journal snapshot digest %q does not match the files (expected %s)", snapshot.Digest, digest)
	}
	return nil
}

func validateJournalFile(file JournalFile) error {
	if !safeSnapshotPath(file.Path) {
		return fmt.Errorf("path %q is not a safe v4 journal path", file.Path)
	}
	if file.Bytes < 0 {
		return fmt.Errorf("path %q has negative size %d", file.Path, file.Bytes)
	}
	if !isHex64(file.Sha256) {
		return fmt.Errorf("path %q has invalid sha256", file.Path)
	}
	if !isHex64(file.EventSequenceSha256) {
		return fmt.Errorf("path %q has invalid event_sequence_sha256", file.Path)
	}
	if file.Events < 0 {
		return fmt.Errorf("path %q has negative event count", file.Path)
	}
	if file.Events == 0 {
		if file.LastSeq != -1 {
			return fmt.Errorf("path %q has no events but last_seq is %d (want -1)", file.Path, file.LastSeq)
		}
	} else if file.LastSeq < 0 {
		return fmt.Errorf("path %q has %d events but last_seq is %d", file.Path, file.Events, file.LastSeq)
	}
	return nil
}

// safeSnapshotPath accepts exactly the v4 layout
// <project>/<session>/session.v4.jsonl.zstd, using forward slashes and only
// encoded-safe characters.
func safeSnapshotPath(path string) bool {
	if path == "" || strings.Contains(path, "\\") || strings.HasPrefix(path, "/") {
		return false
	}
	parts := strings.Split(path, "/")
	if len(parts) != 3 || parts[2] != journal.LogFilename {
		return false
	}
	for _, part := range parts[:2] {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, character := range part {
			switch {
			case character >= 'A' && character <= 'Z':
			case character >= 'a' && character <= 'z':
			case character >= '0' && character <= '9':
			case character == '.' || character == '_' || character == '-' || character == '~':
			default:
				return false
			}
		}
	}
	return true
}
