package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// Verified pre-compaction restore point.
//
// The shipped DSH guard (packages/compaction/compaction-basic/src/restore-point.ts)
// runs `tools/linhome-backup.ps1` before every manual compaction: the whole
// harness home is copied, every copied file is re-hashed, the manifest is
// written, and only then is `serie.json` advanced. A compaction must abort when
// no verified snapshot was produced.
//
// lin's restore point is narrower but same-shaped where it matters: it copies
// the one session journal that is about to change into
// `<home>/snapshots/linhome-compaction/<snapshotId>/`, re-hashes the copy,
// verifies that the copy decodes to the same physical/logical facts, and writes
// a manifest plus `manifest.sha256`. The live home is refused in every mode
// (the session journal must be inside the workshop home), and a failure aborts
// the compaction before any compaction row is written.
//
// Differences from the DSH restore point are documented in docs/M6-COMPACTION.md:
// no whole-home copy, no `serie.json` chain, no PowerShell dependency, no
// pre-restore label convention.

const (
	// restorePointFormatVersion is the lin compaction-snapshot manifest version.
	restorePointFormatVersion = 1
	// restorePointLabelPreCompaction is the manifest label of the automatic snapshot.
	restorePointLabelPreCompaction = "pre-compaction"
	// restorePointSnapshotsSegments is the snapshot store under the workshop home.
	restorePointSnapshotsSegments = "snapshots/linhome-compaction"
	// restorePointManifestName is the manifest file name.
	restorePointManifestName = "manifest.json"
	// restorePointManifestHashName is the manifest hash file name.
	restorePointManifestHashName = "manifest.sha256"
	// restorePointIncompleteName marks a snapshot that has not been fully verified.
	restorePointIncompleteName = "incomplete.marker"
	// restorePointJournalName is the copied journal file name.
	restorePointJournalName = "session.v4.jsonl.zstd"
)

// restorePointIDPattern bounds a snapshot id to a safe single path segment.
var restorePointIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// restorePointOptions requests one pre-compaction snapshot.
type restorePointOptions struct {
	// home is the isolated workshop home that owns the session journal.
	home string
	// journalPath is the stored session journal about to be compacted.
	journalPath string
	// sessionID is the session identity recorded in the manifest.
	sessionID string
	// label is the human purpose recorded in the manifest.
	label string
	// keep rotates older snapshots after success; 0 keeps every snapshot.
	keep int
	// requestedID overrides the timestamp-derived snapshot id (tests).
	requestedID string
}

// restorePointFile is one verified file entry in the manifest.
type restorePointFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// restorePointJournal records the journal facts the copy was verified against.
type restorePointJournal struct {
	Encoding            string `json:"encoding"`
	Bytes               int64  `json:"bytes"`
	SHA256              string `json:"sha256"`
	Frames              int64  `json:"frames,omitempty"`
	TornTail            bool   `json:"tornTail"`
	EventCount          int64  `json:"eventCount"`
	FirstSeq            *int64 `json:"firstSeq"`
	LastSeq             *int64 `json:"lastSeq"`
	EventSequenceSHA256 string `json:"eventSequenceSha256"`
}

// restorePointManifest is the compaction-snapshot manifest. Field names follow
// the line's `linhome-backup.ps1` manifest where they overlap, so operators read
// one convention, plus the journal facts needed for a verified rollback.
type restorePointManifest struct {
	FormatVersion int                 `json:"formatVersion"`
	SnapshotID    string              `json:"snapshotId"`
	Label         string              `json:"label"`
	CreatedAt     string              `json:"createdAt"`
	SessionID     string              `json:"sessionId"`
	SourcePath    string              `json:"sourcePath"`
	SourceHome    string              `json:"sourceHome"`
	JournalFile   string              `json:"journalFile"`
	FileCount     int                 `json:"fileCount"`
	TotalBytes    int64               `json:"totalBytes"`
	Files         []restorePointFile  `json:"files"`
	Journal       restorePointJournal `json:"journal"`
	Tool          struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"tool"`
}

// restorePoint is one verified snapshot on disk.
type restorePoint struct {
	Dir            string
	SnapshotID     string
	JournalPath    string
	ManifestPath   string
	ManifestSHA256 string
	JournalSHA256  string
	JournalBytes   int64
	EventCount     int64
	FirstSeq       *int64
	LastSeq        *int64
}

// report projects a verified snapshot into the run report.
func (point *restorePoint) report() *RestorePointReport {
	if point == nil {
		return nil
	}
	return &RestorePointReport{
		SnapshotID:     point.SnapshotID,
		Dir:            point.Dir,
		ManifestPath:   point.ManifestPath,
		ManifestSHA256: point.ManifestSHA256,
		JournalPath:    point.JournalPath,
		JournalSHA256:  point.JournalSHA256,
		JournalBytes:   point.JournalBytes,
		EventCount:     point.EventCount,
		FirstSeq:       point.FirstSeq,
		LastSeq:        point.LastSeq,
	}
}

// RestorePointReport is the machine-readable snapshot result.
type RestorePointReport struct {
	SnapshotID     string `json:"snapshotId"`
	Dir            string `json:"dir"`
	ManifestPath   string `json:"manifestPath"`
	ManifestSHA256 string `json:"manifestSha256"`
	JournalPath    string `json:"journalPath"`
	JournalSHA256  string `json:"journalSha256"`
	JournalBytes   int64  `json:"journalBytes"`
	EventCount     int64  `json:"eventCount"`
	FirstSeq       *int64 `json:"firstSeq"`
	LastSeq        *int64 `json:"lastSeq"`
}

// createRestorePoint copies and verifies one session journal under the workshop
// home. Every failure leaves no snapshot behind (the incomplete marker and the
// directory are removed) and returns an error the caller must treat as fatal.
func createRestorePoint(options restorePointOptions) (*restorePoint, error) {
	home, err := filepath.Abs(options.home)
	if err != nil {
		return nil, fmt.Errorf("restore point: resolve home: %w", err)
	}
	if journal.IsLiveJournalPath(home) || journal.IsLiveJournalPath(filepath.Join(home, "sessions")) {
		return nil, journal.Refusalf("restore point: refusing a live DSH home as the snapshot source: %s", home)
	}
	source, err := filepath.Abs(options.journalPath)
	if err != nil {
		return nil, fmt.Errorf("restore point: resolve journal: %w", err)
	}
	if journal.IsLiveJournalPath(source) {
		return nil, journal.Refusalf("restore point: refusing to snapshot a live-path journal: %s", source)
	}
	if !journal.IsPathWithin(source, home) {
		return nil, journal.Refusalf("restore point: session journal %s is outside the workshop home %s; only workshop copies are snapped", source, home)
	}
	snapshotsRoot := filepath.Join(home, filepath.FromSlash(restorePointSnapshotsSegments))
	if journal.IsPathWithin(home, snapshotsRoot) || journal.IsPathWithin(snapshotsRoot, source) {
		return nil, journal.Refusalf("restore point: snapshot store %s must not contain the source home or journal", snapshotsRoot)
	}
	label := strings.TrimSpace(options.label)
	if label == "" {
		label = restorePointLabelPreCompaction
	}
	snapshotID := strings.TrimSpace(options.requestedID)
	if snapshotID == "" {
		snapshotID = compactSnapshotTimestamp(time.Now()) + "-" + restorePointLabelSlug(label)
	}
	if !restorePointIDPattern.MatchString(snapshotID) {
		return nil, journal.Usagef("restore point: invalid snapshot id %q", snapshotID)
	}
	snapshotDir := filepath.Join(snapshotsRoot, snapshotID)
	if _, err := os.Stat(snapshotDir); err == nil {
		return nil, journal.Usagef("restore point: snapshot %s already exists", snapshotDir)
	}
	if err := os.MkdirAll(snapshotDir, 0o700); err != nil {
		return nil, fmt.Errorf("restore point: create snapshot directory: %w", err)
	}
	verified := false
	defer func() {
		if verified {
			return
		}
		_ = os.RemoveAll(snapshotDir)
	}()
	if err := os.WriteFile(filepath.Join(snapshotDir, restorePointIncompleteName), []byte("incomplete snapshot\n"), 0o600); err != nil {
		return nil, fmt.Errorf("restore point: write incomplete marker: %w", err)
	}

	sourceHash, sourceSize, err := hashFile(source)
	if err != nil {
		return nil, fmt.Errorf("restore point: hash source journal: %w", err)
	}
	journalCopy := filepath.Join(snapshotDir, restorePointJournalName)
	if err := copyFileVerified(source, journalCopy); err != nil {
		return nil, fmt.Errorf("restore point: copy session journal: %w", err)
	}
	copyHash, copySize, err := hashFile(journalCopy)
	if err != nil {
		return nil, fmt.Errorf("restore point: hash snapshot journal: %w", err)
	}
	if copyHash != sourceHash || copySize != sourceSize {
		return nil, journal.Dataf("restore point: copied journal hash mismatch (source %s, copy %s)", sourceHash, copyHash)
	}

	verifiedJournal, _, err := journal.VerifyJournal(journalCopy, journal.EncodingZstd, true)
	if err != nil {
		return nil, fmt.Errorf("restore point: verify snapshot journal: %w", err)
	}
	if verifiedJournal.Header == nil || verifiedJournal.Header.ID != options.sessionID {
		return nil, journal.Dataf("restore point: snapshot journal header does not name session %s", options.sessionID)
	}

	manifest := restorePointManifest{
		FormatVersion: restorePointFormatVersion,
		SnapshotID:    snapshotID,
		Label:         label,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		SessionID:     options.sessionID,
		SourcePath:    source,
		SourceHome:    home,
		JournalFile:   restorePointJournalName,
		FileCount:     1,
		TotalBytes:    copySize,
		Files: []restorePointFile{{
			Path:   restorePointJournalName,
			Size:   copySize,
			SHA256: copyHash,
		}},
		Journal: restorePointJournal{
			Encoding:            verifiedJournal.Encoding,
			Bytes:               verifiedJournal.Bytes,
			SHA256:              verifiedJournal.Sha256,
			Frames:              verifiedJournal.FrameCount,
			TornTail:            verifiedJournal.TornStart != nil,
			EventCount:          verifiedJournal.EventCount,
			FirstSeq:            verifiedJournal.FirstSeq,
			LastSeq:             verifiedJournal.LastSeq,
			EventSequenceSHA256: verifiedJournal.EventSequenceSha256,
		},
	}
	manifest.Tool.Name = "lin"
	manifest.Tool.Version = journal.Version
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("restore point: encode manifest: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')
	manifestPath := filepath.Join(snapshotDir, restorePointManifestName)
	if err := writeFileDurable(manifestPath, manifestBytes); err != nil {
		return nil, fmt.Errorf("restore point: write manifest: %w", err)
	}
	manifestHash := sha256Hex(manifestBytes)
	hashLine := manifestHash + "  " + restorePointManifestName + "\n"
	if err := writeFileDurable(filepath.Join(snapshotDir, restorePointManifestHashName), []byte(hashLine)); err != nil {
		return nil, fmt.Errorf("restore point: write manifest hash: %w", err)
	}
	if err := os.Remove(filepath.Join(snapshotDir, restorePointIncompleteName)); err != nil {
		return nil, fmt.Errorf("restore point: remove incomplete marker: %w", err)
	}
	verified = true
	if options.keep > 0 {
		// Rotation is best-effort: a failed rotation must not fail a verified run.
		_ = rotateRestorePoints(snapshotsRoot, snapshotID, options.keep)
	}
	point := &restorePoint{
		Dir:            snapshotDir,
		SnapshotID:     snapshotID,
		JournalPath:    journalCopy,
		ManifestPath:   manifestPath,
		ManifestSHA256: manifestHash,
		JournalSHA256:  copyHash,
		JournalBytes:   copySize,
		EventCount:     verifiedJournal.EventCount,
		FirstSeq:       verifiedJournal.FirstSeq,
		LastSeq:        verifiedJournal.LastSeq,
	}
	return point, nil
}

// verifyRestorePoint verifies one snapshot directory against its manifest and
// hash file: the manifest hash matches, the copied journal matches the manifest
// entry, and the copy decodes to the recorded facts. It is the rollback gate.
func verifyRestorePoint(dir string) error {
	manifestPath := filepath.Join(dir, restorePointManifestName)
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("restore point: read manifest: %w", err)
	}
	manifestHash := sha256Hex(manifestBytes)
	hashBytes, err := os.ReadFile(filepath.Join(dir, restorePointManifestHashName))
	if err != nil {
		return fmt.Errorf("restore point: read manifest hash: %w", err)
	}
	fields := strings.Fields(string(hashBytes))
	if len(fields) == 0 || !strings.EqualFold(fields[0], manifestHash) {
		return journal.Dataf("restore point: manifest hash mismatch in %s", dir)
	}
	var manifest restorePointManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return fmt.Errorf("restore point: parse manifest: %w", err)
	}
	if manifest.FormatVersion != restorePointFormatVersion {
		return journal.Dataf("restore point: unsupported manifest version %d", manifest.FormatVersion)
	}
	if len(manifest.Files) != 1 {
		return journal.Dataf("restore point: manifest must list exactly one journal file")
	}
	entry := manifest.Files[0]
	if !safeSnapshotRelativePath(entry.Path) {
		return journal.Dataf("restore point: unsafe manifest file path %q", entry.Path)
	}
	journalPath := filepath.Join(dir, filepath.FromSlash(entry.Path))
	hash, size, err := hashFile(journalPath)
	if err != nil {
		return fmt.Errorf("restore point: hash snapshot journal: %w", err)
	}
	if !strings.EqualFold(hash, entry.SHA256) || size != entry.Size {
		return journal.Dataf("restore point: snapshot journal does not match the manifest")
	}
	verified, _, err := journal.VerifyJournal(journalPath, journal.EncodingZstd, true)
	if err != nil {
		return fmt.Errorf("restore point: verify snapshot journal: %w", err)
	}
	if verified.EventCount != manifest.Journal.EventCount || verified.Sha256 != manifest.Journal.SHA256 {
		return journal.Dataf("restore point: snapshot journal facts do not match the manifest")
	}
	if verified.Header == nil || verified.Header.ID != manifest.SessionID {
		return journal.Dataf("restore point: snapshot journal header does not name the recorded session")
	}
	return nil
}

// rotateRestorePoints keeps the newest `keep` snapshots (the current one always
// survives) and removes older verified snapshot directories. Anything that does
// not look like a lin snapshot is left alone.
func rotateRestorePoints(snapshotsRoot, currentID string, keep int) error {
	entries, err := os.ReadDir(snapshotsRoot)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !restorePointIDPattern.MatchString(entry.Name()) {
			continue
		}
		if _, err := os.Stat(filepath.Join(snapshotsRoot, entry.Name(), restorePointManifestName)); err != nil {
			continue
		}
		ids = append(ids, entry.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	allowedOthers := keep - 1
	if allowedOthers < 0 {
		allowedOthers = 0
	}
	removed := 0
	for _, id := range ids {
		if id == currentID {
			continue
		}
		if removed < allowedOthers {
			removed++
			continue
		}
		target := filepath.Join(snapshotsRoot, id)
		if !journal.IsPathWithin(target, snapshotsRoot) || filepath.Clean(target) == filepath.Clean(snapshotsRoot) {
			continue
		}
		_ = os.RemoveAll(target)
	}
	return nil
}

// restorePointLabelSlug normalizes a label into a snapshot-id suffix.
func restorePointLabelSlug(label string) string {
	slug := strings.ToLower(strings.TrimSpace(label))
	var builder strings.Builder
	for _, character := range slug {
		switch {
		case character >= 'a' && character <= 'z', character >= '0' && character <= '9', character == '.', character == '_', character == '-':
			builder.WriteRune(character)
		default:
			builder.WriteByte('-')
		}
	}
	slug = strings.Trim(builder.String(), "-.")
	if slug == "" {
		slug = "snapshot"
	}
	if len(slug) > 40 {
		slug = strings.TrimRight(slug[:40], "-.")
	}
	return slug
}

// safeSnapshotRelativePath rejects absolute or escaping manifest paths.
func safeSnapshotRelativePath(relative string) bool {
	if relative == "" || filepath.IsAbs(relative) {
		return false
	}
	if strings.ContainsAny(relative[:1], `/\`) {
		return false
	}
	if len(relative) > 1 && relative[1] == ':' {
		return false
	}
	for _, part := range strings.FieldsFunc(relative, func(character rune) bool {
		return character == '/' || character == '\\'
	}) {
		if part == ".." {
			return false
		}
	}
	return true
}

// hashFile returns the lowercase SHA-256 hex digest and byte size of a file.
func hashFile(path string) (string, int64, error) {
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

// sha256Hex returns the lowercase SHA-256 hex digest of bytes.
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// copyFileVerified copies src to a new file at dst and fsyncs it.
func copyFileVerified(src, dst string) error {
	input, err := os.Open(src)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		output.Close()
		return err
	}
	if err := output.Sync(); err != nil {
		output.Close()
		return err
	}
	return output.Close()
}

// writeFileDurable writes a file and fsyncs it before returning.
func writeFileDurable(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// restorePointRollback copies a verified snapshot's journal over a stored
// session journal, refusing live paths. The caller must hold (or be able to
// take) the session write lease; `lin` documents the rollback procedure rather
// than exposing a command, and the test below exercises this path.
func restorePointRollback(snapshotDir, sessionJournalPath, expectedHome string) error {
	if err := verifyRestorePoint(snapshotDir); err != nil {
		return err
	}
	manifestBytes, err := os.ReadFile(filepath.Join(snapshotDir, restorePointManifestName))
	if err != nil {
		return err
	}
	var manifest restorePointManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return err
	}
	home, err := filepath.Abs(expectedHome)
	if err != nil {
		return err
	}
	target, err := filepath.Abs(sessionJournalPath)
	if err != nil {
		return err
	}
	if journal.IsLiveJournalPath(home) || journal.IsLiveJournalPath(target) {
		return journal.Refusalf("restore point: refusing to roll back a live path")
	}
	if !journal.IsPathWithin(home, manifest.SourceHome) || !journal.IsPathWithin(target, home) {
		return journal.Refusalf("restore point: rollback target is outside the workshop home")
	}
	source := filepath.Join(snapshotDir, filepath.FromSlash(manifest.Files[0].Path))
	return copyFileOver(source, target)
}

// copyFileOver replaces dst with src atomically enough for a workshop rollback:
// write a sibling temp file, fsync it, then rename over the target.
func copyFileOver(src, dst string) error {
	temporary := dst + ".restore-tmp"
	if err := copyFileVerified(src, temporary); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	if err := os.Rename(temporary, dst); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

// ensureWorkspace creates the workshop workspace directory.
func ensureWorkspace(workspace string) error {
	if strings.TrimSpace(workspace) == "" {
		return errors.New("compact: workspace is empty")
	}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		return fmt.Errorf("compact: create workspace: %w", err)
	}
	return nil
}
