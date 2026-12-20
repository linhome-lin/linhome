package portable

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// importPostSwapHook is a test seam: when set, it runs after the staged home is
// renamed into place and before the post-swap verification. Tests use it to
// simulate a failure that must roll the previous target back. Production code
// never sets it.
var importPostSwapHook func(target string) error

// ImportOptions configures `lin home import`.
type ImportOptions struct {
	In       string
	Target   string
	Operator string
	Confirm  bool
	DryRun   bool
	Replace  bool
	LockWait time.Duration
	Now      func() time.Time
}

// Import installs a verified portable bundle onto a new/empty target home (or,
// with --replace, over an existing one after backing it up). It verifies the
// bundle, stages and re-hashes every file, swaps the staged tree into place
// atomically on the target volume, verifies the restored tree, and writes
// <target>/.linhome-import.json. It never starts an agent, model, server or
// provider call. Failure after the swap restores the previous target.
func Import(opts ImportOptions) (*ImportResult, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	operator := strings.TrimSpace(opts.Operator)
	if len(operator) > 64 {
		return nil, journal.Usagef("portable: --operator is limited to 64 characters")
	}
	if !opts.DryRun {
		if operator == "" {
			return nil, journal.Refusalf("portable: import requires --operator <name> and --confirm; nothing was written")
		}
		if !opts.Confirm {
			return nil, journal.Refusalf("portable: import requires explicit operator confirmation (--confirm); nothing was written")
		}
	}

	// 1. Verify the bundle first; a bad bundle never touches the target.
	bundle, _, err := resolvePath(opts.In, "bundle", false)
	if err != nil {
		return nil, err
	}
	if err := requireRealDir(bundle, "bundle"); err != nil {
		return nil, err
	}
	report, err := Verify(VerifyOptions{BundleDir: bundle, Now: now})
	if err != nil {
		return nil, err
	}
	if report.Result != "PASS" {
		return nil, journal.Dataf("portable: refusing to import: bundle failed verification: %s", summarizeIssues(report.Issues))
	}
	manifest, manifestSHA, err := readVerifiedManifest(bundle)
	if err != nil {
		return nil, err
	}

	// 2. Resolve and fence the target: never live, never never-fenced, never
	// overlapping the bundle or its source home.
	target, _, err := resolvePath(opts.Target, "import target", false)
	if err != nil {
		return nil, err
	}
	if isVolumeRoot(target) {
		return nil, journal.Refusalf("portable: refusing import target %s: a volume root cannot be a home", target)
	}
	if pathsOverlap(target, bundle) {
		return nil, journal.Refusalf("portable: refusing import target %s: it overlaps the bundle %s", target, bundle)
	}
	if strings.TrimSpace(manifest.Source.Home) != "" && pathsOverlap(target, manifest.Source.Home) {
		return nil, journal.Refusalf("portable: refusing import target %s: it overlaps the export source home %s; import must install onto a new empty home (never in place)", target, manifest.Source.Home)
	}
	targetExists, targetInfo, err := requireNoFinalSymlink(target, "import target")
	if err != nil {
		return nil, err
	}
	targetEmpty := false
	replaced := false
	if targetExists {
		if !targetInfo.IsDir() {
			return nil, journal.Refusalf("portable: refusing import target %s: it exists and is not a directory", target)
		}
		empty, emptyErr := dirIsEmpty(target)
		if emptyErr != nil {
			return nil, fmt.Errorf("portable: inspect import target %s: %w", target, emptyErr)
		}
		targetEmpty = empty
		if !empty {
			if !opts.Replace {
				return nil, journal.Refusalf("portable: refusing import target %s: the directory is not empty; choose a new/empty home or pass --replace (which backs the current target up first)", target)
			}
			replaced = true
		}
	}
	backupPath := ""
	if replaced {
		backupPath, err = chooseBackupPath(target, now)
		if err != nil {
			return nil, err
		}
	}
	continuityCommand := fmt.Sprintf("lin home continuity check --bundle %q --after %q", bundle, target)
	baseResult := func(dryRun bool) *ImportResult {
		return &ImportResult{
			SchemaVersion:        SchemaVersion,
			Kind:                 Kind,
			Tool:                 Tool,
			ToolVersion:          ToolVersion,
			Action:               "import",
			Bundle:               bundle,
			Target:               target,
			DryRun:               dryRun,
			Operator:             operator,
			BundleManifestSha256: manifestSHA,
			BundleID:             manifest.BundleID,
			LineID:               manifest.LineID,
			FilesRestored:        len(manifest.Files),
			BytesRestored:        manifest.Counts.TotalBytes,
			Replaced:             replaced,
			BackupPath:           backupPath,
			ContinuityCommand:    continuityCommand,
		}
	}
	if opts.DryRun {
		result := baseResult(true)
		plan := fmt.Sprintf("dry run: bundle verified (%d file(s), %d byte(s)); target %s is %s", len(manifest.Files), manifest.Counts.TotalBytes, target, targetStateText(targetExists, targetEmpty))
		if replaced {
			plan += "; --replace would back the current target up to " + backupPath
		}
		plan += "; nothing was written"
		result.Message = plan
		return result, nil
	}

	// 3. Create the target parent and take the sibling import lock.
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, fmt.Errorf("portable: create import target parent %s: %w", parent, err)
	}
	lock, err := acquirePathLock(lockPathFor("import", target), "bundle import", opts.LockWait, 0)
	if err != nil {
		return nil, err
	}
	defer lock.release()

	// Re-check the target under the lock: a competing process may have created
	// or populated it since the pre-lock check.
	targetExists, targetInfo, err = requireNoFinalSymlink(target, "import target")
	if err != nil {
		return nil, err
	}
	targetEmpty = false
	if targetExists {
		if !targetInfo.IsDir() {
			return nil, journal.Refusalf("portable: refusing import target %s: it exists and is not a directory", target)
		}
		empty, emptyErr := dirIsEmpty(target)
		if emptyErr != nil {
			return nil, fmt.Errorf("portable: inspect import target %s: %w", target, emptyErr)
		}
		targetEmpty = empty
		if !empty && !opts.Replace {
			return nil, journal.Refusalf("portable: refusing import target %s: the directory became non-empty; choose a new/empty home or pass --replace", target)
		}
		// The backup decision may have changed since the pre-lock check.
		replaced = !empty
		if replaced {
			backupPath, err = chooseBackupPath(target, now)
			if err != nil {
				return nil, err
			}
		} else {
			backupPath = ""
		}
	}

	// 4. Stage every manifest file, re-hashing on the way in.
	base := filepath.Base(target)
	staging := filepath.Join(parent, "."+base+".linhome-import-staging-"+randomSuffix())
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return nil, fmt.Errorf("portable: create import staging dir: %w", err)
	}
	defer removeIfExists(staging)
	importedAt := nowUTC(now)
	for _, file := range manifest.Files {
		data, readErr := os.ReadFile(bundleFilePath(bundle, file.Path))
		if readErr != nil {
			return nil, journal.Dataf("portable: read bundle file %s: %v", file.Path, readErr)
		}
		if int64(len(data)) != file.Bytes || sha256Hex(data) != file.Sha256 {
			return nil, journal.Dataf("portable: bundle changed during import: %s no longer matches the manifest", file.Path)
		}
		if writeErr := writeFileMkdirAll(filepath.Join(staging, filepath.FromSlash(file.Path)), data, 0o600); writeErr != nil {
			return nil, fmt.Errorf("portable: stage %s: %w", file.Path, writeErr)
		}
	}
	var backupRecord *ImportBackup
	if replaced {
		files, bytes, countErr := countTree(target)
		if countErr != nil {
			return nil, fmt.Errorf("portable: inspect target for backup: %w", countErr)
		}
		backupRecord = &ImportBackup{Path: backupPath, CreatedAt: importedAt, Files: files, Bytes: bytes}
	}
	record := &ImportRecord{
		SchemaVersion:        1,
		Kind:                 ImportRecordKind,
		Tool:                 Tool,
		ToolVersion:          ToolVersion,
		ImportedAt:           importedAt,
		Operator:             operator,
		Target:               target,
		BundleManifestSha256: manifestSHA,
		BundleID:             manifest.BundleID,
		LineID:               manifest.LineID,
		FilesRestored:        len(manifest.Files),
		BytesRestored:        manifest.Counts.TotalBytes,
		Replaced:             replaced,
		Backup:               backupRecord,
		Note:                 ImportNote,
	}
	recordBytes, err := marshalJSONIndent(record)
	if err != nil {
		return nil, fmt.Errorf("portable: marshal import record: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(staging, ImportRecordFileName), recordBytes, 0o600); err != nil {
		return nil, fmt.Errorf("portable: write import record: %w", err)
	}
	if err := verifyRestoredTree(staging, manifest, ImportRecordFileName, true); err != nil {
		return nil, journal.Dataf("portable: staged home failed verification before the swap: %v", err)
	}

	// 5. Swap. The previous target is renamed aside, never deleted first.
	movedAside := ""
	asideKind := ""
	if targetExists {
		if targetEmpty {
			asideKind = "empty"
			movedAside = filepath.Join(parent, "."+base+".linhome-import-empty-"+randomSuffix())
		} else {
			asideKind = "backup"
			movedAside = backupPath
		}
		if renameErr := os.Rename(target, movedAside); renameErr != nil {
			return nil, fmt.Errorf("portable: move previous target aside: %w", renameErr)
		}
	}
	rollback := func(cause error) error {
		removeIfExists(target)
		if movedAside != "" {
			if restoreErr := os.Rename(movedAside, target); restoreErr != nil {
				return journal.Dataf("portable: import failed (%v) and restoring the previous target from %s failed (%v); restore it manually", cause, movedAside, restoreErr)
			}
		} else if targetExists {
			_ = os.MkdirAll(target, 0o700)
		}
		return cause
	}
	if renameErr := os.Rename(staging, target); renameErr != nil {
		if movedAside != "" {
			_ = os.Rename(movedAside, target)
		}
		return nil, fmt.Errorf("portable: move staged home into place: %w", renameErr)
	}
	// From here on the new tree is at target; staging no longer exists.
	if importPostSwapHook != nil {
		if hookErr := importPostSwapHook(target); hookErr != nil {
			return nil, rollback(journal.Dataf("portable: post-swap hook failed: %v; previous target restored", hookErr))
		}
	}
	if verifyErr := verifyRestoredTree(target, manifest, ImportRecordFileName, false); verifyErr != nil {
		return nil, rollback(journal.Dataf("portable: restored home failed post-swap verification: %v; previous target restored", verifyErr))
	}
	if asideKind == "empty" {
		removeIfExists(movedAside)
	}

	result := baseResult(false)
	result.Operator = operator
	result.ImportedAt = importedAt
	result.Replaced = replaced
	result.BackupPath = backupPath
	result.ImportRecordPath = filepath.Join(target, ImportRecordFileName)
	result.Message = ImportNote
	return result, nil
}

// readVerifiedManifest reads and strictly parses the already-verified bundle
// manifest, returning its bytes' SHA-256.
func readVerifiedManifest(bundle string) (*Manifest, string, error) {
	path := filepath.Join(bundle, ManifestFileName)
	data, _, err := readRegularFile(path, "manifest")
	if err != nil {
		return nil, "", err
	}
	var manifest Manifest
	if err := parseManifestStrict(data, &manifest); err != nil {
		return nil, "", journal.Dataf("portable: manifest.json is invalid: %v", err)
	}
	if err := validateManifestSchema(&manifest); err != nil {
		return nil, "", journal.Dataf("portable: manifest schema: %v", err)
	}
	return &manifest, sha256Hex(data), nil
}

// chooseBackupPath picks a non-existing sibling path for the pre-import target
// backup: <target>.pre-import-<UTC stamp> (with a numeric suffix on collision).
func chooseBackupPath(target string, now func() time.Time) (string, error) {
	stamp := nowUTCCompact(now)
	base := target + ".pre-import-" + stamp
	for attempt := 1; attempt < 1000; attempt++ {
		candidate := base
		if attempt > 1 {
			candidate = fmt.Sprintf("%s-%d", base, attempt)
		}
		if _, err := os.Lstat(candidate); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("portable: stat backup path %s: %w", candidate, err)
		}
		// The backup is a write path: it must stay outside live/protected fences.
		resolved, _, fenceErr := resolvePath(candidate, "backup path", false)
		if fenceErr != nil {
			return "", fenceErr
		}
		return resolved, nil
	}
	return "", journal.Dataf("portable: could not choose a free backup path beside %s", target)
}

// verifyRestoredTree re-hashes a staged or imported home against the manifest
// and refuses missing, extra or changed files. When staging is true the import
// record must be the only extra file; after the swap the same holds.
func verifyRestoredTree(root string, manifest *Manifest, recordName string, staging bool) error {
	expected := make(map[string]File, len(manifest.Files))
	for _, file := range manifest.Files {
		expected[file.Path] = file
	}
	seen := make(map[string]bool, len(manifest.Files))
	recordSeen := false
	problems := make([]string, 0, 4)
	walkErr := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		slashRelative := normalizeSlash(relative)
		if slashRelative == recordName {
			if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
				problems = append(problems, fmt.Sprintf("%s is not a regular file", recordName))
				return nil
			}
			recordSeen = true
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			problems = append(problems, fmt.Sprintf("%s is a symlink", slashRelative))
			return nil
		}
		if !entry.Type().IsRegular() {
			problems = append(problems, fmt.Sprintf("%s is not a regular file", slashRelative))
			return nil
		}
		file, ok := expected[slashRelative]
		if !ok {
			problems = append(problems, fmt.Sprintf("unexpected file %s", slashRelative))
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			problems = append(problems, fmt.Sprintf("read %s: %v", slashRelative, readErr))
			return nil
		}
		if int64(len(data)) != file.Bytes || sha256Hex(data) != file.Sha256 {
			problems = append(problems, fmt.Sprintf("%s does not match the manifest size/sha256", slashRelative))
			return nil
		}
		seen[slashRelative] = true
		return nil
	})
	if walkErr != nil {
		return fmt.Errorf("walk restored tree: %w", walkErr)
	}
	for path := range expected {
		if !seen[path] {
			problems = append(problems, fmt.Sprintf("missing file %s", path))
		}
	}
	if !recordSeen {
		problems = append(problems, fmt.Sprintf("missing import record %s", recordName))
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		if len(problems) > 6 {
			problems = append(problems[:6], fmt.Sprintf("... and %d more", len(problems)-6))
		}
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	_ = staging
	return nil
}

func targetStateText(exists, empty bool) string {
	switch {
	case !exists:
		return "absent (new home)"
	case empty:
		return "an existing empty directory"
	default:
		return "a non-empty directory (requires --replace)"
	}
}

// StandaloneManifestJSON is a small helper for tests/CLI: decode a manifest
// from bytes. It is not used to bypass verification.
func StandaloneManifestJSON(data []byte) (*Manifest, error) {
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	return &manifest, nil
}
