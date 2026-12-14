package worker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// VerifiedOutbox is a fully validated worker outbox. Only data described by it
// may be shown to the home operator or copied into the reviewed inbox; nothing
// in it is trusted to be correct, only to match the manifest, the task binding
// and the budgets.
type VerifiedOutbox struct {
	Result         *Result
	Manifest       *Manifest
	ManifestSHA256 string
	ResultSHA256   string
	PayloadBytes   int64
}

// verifyOutbox validates the complete outbox against the task: every file is
// listed in manifest.json, matches its recorded size and SHA-256, stays within
// the task's budgets, is a regular file under outbox/, and result.json is bound
// to the task id and per-task token. It refuses before accepting any file:
//
//   - structural/data failures (missing manifest, malformed JSON, hash/size
//     mismatch, unlisted file, oversize) are journal.DataError (CLI exit 3);
//   - safety failures (symbolic links, path traversal, wrong task/token
//     binding) are journal.RefusalError (CLI exit 4).
func verifyOutbox(workDir string, task *Task) (*VerifiedOutbox, error) {
	outbox := OutboxPath(workDir)
	info, err := os.Lstat(outbox)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Dataf("outbox %s is missing: the worker produced no evidence", outbox)
		}
		return nil, fmt.Errorf("worker: stat outbox: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, journal.Refusalf("worker: refusing outbox %s: it is a symbolic link", outbox)
	}
	if !info.IsDir() {
		return nil, journal.Refusalf("worker: refusing outbox %s: it is not a directory", outbox)
	}

	manifestPath := ManifestPath(workDir)
	manifestBytes, err := readOutboxDocument(manifestPath, MaxManifestBytes, "manifest.json")
	if err != nil {
		return nil, err
	}
	var manifest Manifest
	if err := decodeStrictJSON(manifestBytes, &manifest); err != nil {
		return nil, journal.Dataf("worker: manifest.json is not valid: %v", err)
	}
	if err := ValidateManifestShape(&manifest, task); err != nil {
		return nil, err
	}

	listed := make(map[string]ManifestEntry, len(manifest.Files))
	for _, file := range manifest.Files {
		listed[file.Path] = file
	}
	limits := task.Limits
	limitFor := func(path string) int64 {
		switch path {
		case ResultFile:
			return MaxResultBytes
		case StdoutFile:
			return limits.MaxStdoutBytes
		case StderrFile:
			return limits.MaxStderrBytes
		default:
			return limits.MaxArtifactBytes
		}
	}

	// Verify every manifest entry against the real file before trusting any
	// content: shape, existence, regular-file type, exact size and SHA-256.
	for _, file := range manifest.Files {
		limit := limitFor(file.Path)
		if file.Bytes > limit {
			what := "file"
			switch file.Path {
			case ResultFile:
				what = "result.json"
			case StdoutFile, StderrFile:
				what = file.Path
			default:
				what = "artifact " + file.Path
			}
			return nil, journal.Dataf("worker: %s is %d bytes; the budget is %d", what, file.Bytes, limit)
		}
		fullPath := filepath.Join(outbox, filepath.FromSlash(file.Path))
		if !journal.IsPathWithin(fullPath, outbox) {
			return nil, journal.Refusalf("worker: refusing manifest path %q: it escapes the outbox", file.Path)
		}
		entryInfo, err := os.Lstat(fullPath)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, journal.Dataf("worker: manifest lists %s but the file is missing", file.Path)
			}
			return nil, fmt.Errorf("worker: stat %s: %w", file.Path, err)
		}
		if entryInfo.Mode()&os.ModeSymlink != 0 {
			return nil, journal.Refusalf("worker: refusing %s: it is a symbolic link", file.Path)
		}
		if !entryInfo.Mode().IsRegular() {
			return nil, journal.Refusalf("worker: refusing %s: it is not a regular file", file.Path)
		}
		if entryInfo.Size() != file.Bytes {
			return nil, journal.Dataf("worker: %s is %d bytes on disk but manifest.json records %d", file.Path, entryInfo.Size(), file.Bytes)
		}
		size, sha, err := HashFileLimited(fullPath, limit)
		if err != nil {
			return nil, journal.Dataf("worker: hash %s: %v", file.Path, err)
		}
		if size != file.Bytes {
			return nil, journal.Dataf("worker: %s changed size while it was hashed", file.Path)
		}
		if !constantTimeEqual(sha, file.SHA256) {
			return nil, journal.Dataf("worker: %s hash mismatch: manifest records %s, file hashes to %s", file.Path, file.SHA256, sha)
		}
	}

	// Walk the whole outbox: directories are allowed, but every non-directory
	// entry must be a regular file listed in the manifest (manifest.json itself
	// is the only unlisted exception). Symlinks and special files are refused.
	manifestSeen := make(map[string]struct{}, len(manifest.Files)+1)
	entries := 0
	walkErr := filepath.WalkDir(outbox, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == outbox {
			return nil
		}
		entries++
		if entries > HardMaxArtifacts*4+64 {
			return journal.Dataf("worker: outbox holds more than %d entries", HardMaxArtifacts*4+64)
		}
		relative, err := filepath.Rel(outbox, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if entry.Type()&os.ModeSymlink != 0 {
			return journal.Refusalf("worker: refusing %s in the outbox: it is a symbolic link", relative)
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return journal.Refusalf("worker: refusing %s in the outbox: it is not a regular file", relative)
		}
		if relative == ManifestFile {
			manifestSeen[relative] = struct{}{}
			return nil
		}
		if _, ok := listed[relative]; !ok {
			return journal.Dataf("worker: outbox contains unlisted file %s (only manifest-listed regular files are accepted)", relative)
		}
		manifestSeen[relative] = struct{}{}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	if len(manifestSeen) != len(manifest.Files)+1 {
		return nil, journal.Dataf("worker: outbox does not match manifest.json: listed %d files, found %d", len(manifest.Files), len(manifestSeen)-1)
	}

	// Read and validate result.json now that its bytes are verified.
	resultBytes, err := readOutboxDocument(ResultPath(workDir), MaxResultBytes, "result.json")
	if err != nil {
		return nil, err
	}
	if resultEntry, ok := listed[ResultFile]; !ok || resultEntry.Bytes != int64(len(resultBytes)) || !constantTimeEqual(resultEntry.SHA256, HashBytes(resultBytes)) {
		return nil, journal.Dataf("worker: result.json changed after its manifest hash was verified")
	}
	var result Result
	if err := decodeStrictJSON(resultBytes, &result); err != nil {
		return nil, journal.Dataf("worker: result.json is not valid: %v", err)
	}
	if err := ValidateResultShape(&result, task); err != nil {
		return nil, err
	}

	// Cross-check result.json's file references against the manifest so the two
	// documents cannot disagree about what the worker produced.
	if err := matchManifestRef(&result.Stdout, listed, StdoutFile); err != nil {
		return nil, err
	}
	if err := matchManifestRef(&result.Stderr, listed, StderrFile); err != nil {
		return nil, err
	}
	artifactSet := make(map[string]struct{}, len(result.Artifacts))
	for _, artifact := range result.Artifacts {
		if _, duplicate := artifactSet[artifact.Path]; duplicate {
			return nil, journal.Dataf("worker: result lists artifact %s twice", artifact.Path)
		}
		artifactSet[artifact.Path] = struct{}{}
		entry, ok := listed[artifact.Path]
		if !ok {
			return nil, journal.Dataf("worker: result lists artifact %s but manifest.json does not", artifact.Path)
		}
		if entry.Bytes != artifact.Bytes || !constantTimeEqual(entry.SHA256, artifact.SHA256) {
			return nil, journal.Dataf("worker: result and manifest disagree about artifact %s", artifact.Path)
		}
	}
	for _, file := range manifest.Files {
		switch file.Path {
		case ResultFile, StdoutFile, StderrFile:
			continue
		}
		if _, ok := artifactSet[file.Path]; !ok {
			return nil, journal.Dataf("worker: manifest lists %s but result.json does not describe it as an artifact", file.Path)
		}
	}
	payload := result.Stdout.Bytes + result.Stderr.Bytes
	for _, artifact := range result.Artifacts {
		payload += artifact.Bytes
	}
	if payload > task.Limits.MaxTotalBytes {
		return nil, journal.Dataf("worker: payload is %d bytes; the total budget is %d", payload, task.Limits.MaxTotalBytes)
	}

	return &VerifiedOutbox{
		Result:         &result,
		Manifest:       &manifest,
		ManifestSHA256: HashBytes(manifestBytes),
		ResultSHA256:   HashBytes(resultBytes),
		PayloadBytes:   payload,
	}, nil
}

// readOutboxDocument reads one fixed top-level outbox document with a size cap
// and strict regular-file checks.
func readOutboxDocument(path string, limit int64, what string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Dataf("worker: %s is missing from the outbox", what)
		}
		return nil, fmt.Errorf("worker: stat %s: %w", what, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, journal.Refusalf("worker: refusing %s: it is a symbolic link", what)
	}
	if !info.Mode().IsRegular() {
		return nil, journal.Refusalf("worker: refusing %s: it is not a regular file", what)
	}
	if info.Size() > limit {
		return nil, journal.Dataf("worker: %s is %d bytes; the limit is %d", what, info.Size(), limit)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("worker: read %s: %w", what, err)
	}
	if int64(len(data)) > limit {
		return nil, journal.Dataf("worker: %s grew past the %d-byte limit while reading", what, limit)
	}
	return data, nil
}

// matchManifestRef verifies that a result file reference matches the manifest
// entry for the same path.
func matchManifestRef(ref *FileRef, listed map[string]ManifestEntry, what string) error {
	entry, ok := listed[what]
	if !ok {
		return journal.Dataf("worker: manifest does not list %s", what)
	}
	if ref.Path != what {
		return journal.Dataf("worker: result %s path is %q", what, ref.Path)
	}
	if entry.Bytes != ref.Bytes {
		return journal.Dataf("worker: result and manifest disagree about %s size (%d vs %d)", what, ref.Bytes, entry.Bytes)
	}
	if !constantTimeEqual(entry.SHA256, ref.SHA256) {
		return journal.Dataf("worker: result and manifest disagree about %s hash", what)
	}
	return nil
}

// normalizeAdoptPath normalizes an --adopt argument to the forward-slash form
// used in artifact paths.
func normalizeAdoptPath(raw string) string {
	normalized := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	normalized = strings.TrimPrefix(normalized, "./")
	return normalized
}
