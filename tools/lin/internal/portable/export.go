package portable

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// ExportOptions configures `lin home export`.
type ExportOptions struct {
	Home                   string
	Out                    string
	AdapterStore           string
	MemoryDB               string
	Operator               string
	IncludeWeightsMetadata bool
	AllowLiveSource        bool
	Confirm                bool
	Now                    func() time.Time
}

// Export builds a portable-home bundle from a home. The source is only read:
// no lock, lease, journal write, memory write or mkdir ever happens inside it.
// A source overlapping a live home is refused unless --allow-live-source was
// passed together with --operator and --confirm; even then the source is read
// only. The output must be a new or empty directory outside live fences and
// outside the source.
func Export(opts ExportOptions) (*ExportResult, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	operator := strings.TrimSpace(opts.Operator)
	if len(operator) > 64 {
		return nil, journal.Usagef("portable: --operator is limited to 64 characters")
	}

	// Resolve and fence the source home. A live source needs the explicit
	// read-only gate (--allow-live-source) plus operator confirmation.
	home, liveFence, err := resolvePath(opts.Home, "source home", opts.AllowLiveSource)
	if err != nil {
		return nil, err
	}
	if err := requireRealDir(home, "source home"); err != nil {
		return nil, err
	}

	out, _, err := resolvePath(opts.Out, "bundle output", false)
	if err != nil {
		return nil, err
	}
	if pathsOverlap(out, home) {
		return nil, journal.Refusalf("portable: refusing bundle output %s: it overlaps the source home %s; choose a directory outside the home", out, home)
	}
	if isVolumeRoot(out) {
		return nil, journal.Refusalf("portable: refusing bundle output %s: a volume root cannot be a bundle directory", out)
	}
	outExists, outInfo, err := requireNoFinalSymlink(out, "bundle output")
	if err != nil {
		return nil, err
	}
	if outExists {
		if !outInfo.IsDir() {
			return nil, journal.Refusalf("portable: refusing bundle output %s: it exists and is not a directory", out)
		}
		empty, emptyErr := dirIsEmpty(out)
		if emptyErr != nil {
			return nil, fmt.Errorf("portable: inspect bundle output %s: %w", out, emptyErr)
		}
		if !empty {
			return nil, journal.Refusalf("portable: refusing bundle output %s: the directory is not empty; choose a new or empty --out", out)
		}
	}

	// Resolve optional explicit adapter store and memory database; they follow
	// the same live-read gate as the source.
	adapterStore := ""
	adapterLiveFence := ""
	if strings.TrimSpace(opts.AdapterStore) != "" {
		adapterStore, adapterLiveFence, err = resolvePath(opts.AdapterStore, "adapter store", opts.AllowLiveSource)
		if err != nil {
			return nil, err
		}
		if err := requireRealDir(adapterStore, "adapter store"); err != nil {
			return nil, err
		}
		if pathsOverlap(out, adapterStore) {
			return nil, journal.Refusalf("portable: refusing bundle output %s: it overlaps the adapter store %s", out, adapterStore)
		}
	}
	memoryDB := ""
	memoryLiveFence := ""
	if strings.TrimSpace(opts.MemoryDB) != "" {
		memoryDB, memoryLiveFence, err = resolvePath(opts.MemoryDB, "memory database", opts.AllowLiveSource)
		if err != nil {
			return nil, err
		}
		if pathsOverlap(out, memoryDB) {
			return nil, journal.Refusalf("portable: refusing bundle output %s: it overlaps the memory database %s", out, memoryDB)
		}
	}
	liveReads := []string{}
	for _, fence := range []string{liveFence, adapterLiveFence, memoryLiveFence} {
		if fence != "" {
			liveReads = append(liveReads, fence)
		}
	}
	liveReads = stringSet(liveReads)
	readOnlySource := len(liveReads) > 0
	if readOnlySource {
		if operator == "" {
			return nil, journal.Refusalf("portable: exporting a live source read-only requires --operator <name> and --confirm (the source is never written; the flag authorises reading live data into a bundle)")
		}
		if !opts.Confirm {
			return nil, journal.Refusalf("portable: exporting a live source read-only requires --confirm (with --operator <name>); nothing was written")
		}
	}

	// The output parent must exist for the sibling lock/staging. Create it only
	// after every source/output validation passed.
	parent := filepath.Dir(out)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, fmt.Errorf("portable: create bundle output parent %s: %w", parent, err)
	}
	lock, err := acquirePathLock(lockPathFor("export", out), "bundle export", 0, 0)
	if err != nil {
		return nil, err
	}
	defer lock.release()

	// Scan the source read-only.
	scan, err := scanHome(ScanOptions{
		Home:                   home,
		MemoryDB:               memoryDB,
		AdapterStore:           adapterStore,
		IncludeWeightsMetadata: opts.IncludeWeightsMetadata,
		Now:                    now,
	})
	if err != nil {
		return nil, err
	}
	if scan.State.Anchors.Agents == nil {
		return nil, journal.Dataf("portable: source home %s has no AGENTS.md; a portable Linhome home needs its identity anchors (refusing to build a bundle without them)", home)
	}
	// Secret fence: refuse before writing anything if a finding exists.
	findings, scannedFiles, err := scanCollectedSecrets(scan.Files)
	if err != nil {
		return nil, err
	}
	if len(findings) > 0 {
		return nil, journal.Refusalf("portable: refusing to export: secret-like content detected: %s; remove/rotate the secret or export from a sanitized copy (matched values are never printed)", formatFindings(findings))
	}

	state := scan.State
	state.Anchors.IdentityKeys = stringSet(state.Anchors.IdentityKeys)
	state.Anchors.DerivedLineID = deriveLineID(state.Anchors.Agents.Sha256, state.Anchors.LinAnchors)
	state.Anchors.DerivedAnchorSet = sha256Hex([]byte(anchorMaterial(state.Anchors.Agents.Sha256, state.Anchors.LinAnchors)))
	sort.Slice(scan.Files, func(left, right int) bool { return scan.Files[left].Path < scan.Files[right].Path })
	manifestFiles := make([]File, 0, len(scan.Files))
	for _, file := range scan.Files {
		if file.Path == LineFileName {
			file.Kind = KindLine
		}
		manifestFiles = append(manifestFiles, File{Path: file.Path, Kind: file.Kind, Bytes: file.Bytes, Sha256: file.Sha256})
	}
	counts := buildCounts(scan.Files, state)
	versions := Versions{
		Lin:           ToolVersion,
		BundleFormat:  SchemaVersion,
		JournalFormat: journal.SessionFormatVersion,
	}
	if state.Board != nil {
		versions.BoardSchema = state.Board.SchemaVersion
	}
	if state.Memory != nil {
		versions.MemorySchema = "dsh-living-memory-sqlite"
	}
	createdAt := nowUTC(now)
	bundleID := "m25-" + nowUTCCompact(now) + "-" + shortHex(sha256Hex([]byte(state.Line.ID+"\n"+createdAt)), 8)
	weightsMetadata := false
	weightsPointer := ""
	if state.Adapters != nil {
		weightsMetadata = state.Adapters.WeightsMetadata
		weightsPointer = state.Adapters.WeightsPointer
	}
	manifest := &Manifest{
		SchemaVersion: SchemaVersion,
		Kind:          Kind,
		Tool:          Tool,
		ToolVersion:   ToolVersion,
		BundleID:      bundleID,
		CreatedAt:     createdAt,
		ExportedBy:    operator,
		Source: SourceInfo{
			Home:           home,
			ReadOnlySource: readOnlySource,
			LiveFence:      strings.Join(liveReads, ", "),
			MemorySource:   memorySourceOf(state.Memory),
			AdapterSource:  adapterSourceOf(state.Adapters),
		},
		LineID:   state.Line.ID,
		Line:     state.Line,
		Versions: versions,
		Counts:   counts,
		Files:    manifestFiles,
		Anchors:  state.Anchors,
		Journal:  state.Journal,
		Memory:   state.Memory,
		Board:    state.Board,
		Adapters: state.Adapters,
		Books:    state.Books,
		Weights: WeightsInfo{
			Included: false,
			Metadata: weightsMetadata,
			Pointer:  weightsPointer,
			Note:     WeightsNote,
		},
		Excluded: ExcludedInfo{
			Categories: ExcludedCategories(),
			Detected:   scan.ExcludedDetected,
			Note:       ExcludedNote,
		},
		SecretScan: SecretScan{
			ScannedFiles: scannedFiles,
			Rules:        SecretRuleNames(),
			Findings:     0,
			Note:         SecretNote,
		},
	}

	manifestBytes, err := canonicalManifestBytes(manifest)
	if err != nil {
		return nil, err
	}
	manifestSHA := sha256Hex(manifestBytes)

	// Build the bundle in a sibling staging directory, verify it, then swap.
	base := filepath.Base(out)
	staging := filepath.Join(parent, "."+base+".linhome-export-staging-"+randomSuffix())
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return nil, fmt.Errorf("portable: create export staging dir: %w", err)
	}
	defer removeIfExists(staging)
	for _, file := range scan.Files {
		target := bundleFilePath(staging, file.Path)
		if err := writeFileMkdirAll(target, file.Data, 0o600); err != nil {
			return nil, fmt.Errorf("portable: write bundle file %s: %w", file.Path, err)
		}
	}
	if err := writeFileAtomic(filepath.Join(staging, ManifestFileName), manifestBytes, 0o600); err != nil {
		return nil, fmt.Errorf("portable: write manifest.json: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(staging, ManifestSHAFileName), []byte(manifestSHA+"  "+ManifestFileName+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("portable: write manifest.sha256: %w", err)
	}
	selfCheck, err := Verify(VerifyOptions{BundleDir: staging, Now: now})
	if err != nil {
		return nil, fmt.Errorf("portable: self-verify staged bundle: %w", err)
	}
	if selfCheck.Result != "PASS" {
		return nil, journal.Dataf("portable: internal error: staged bundle failed self-verification: %s", summarizeIssues(selfCheck.Issues))
	}

	// Re-check the output under the lock: another process may have populated or
	// removed it since the pre-lock check. Never move/delete data we did not
	// expect to be there.
	existsNow, infoNow, checkErr := requireNoFinalSymlink(out, "bundle output")
	if checkErr != nil {
		return nil, checkErr
	}
	if existsNow {
		if !infoNow.IsDir() {
			return nil, journal.Refusalf("portable: refusing bundle output %s: it became a non-directory during export", out)
		}
		empty, emptyErr := dirIsEmpty(out)
		if emptyErr != nil {
			return nil, fmt.Errorf("portable: inspect bundle output %s: %w", out, emptyErr)
		}
		if !empty {
			return nil, journal.Refusalf("portable: refusing bundle output %s: the directory became non-empty during export; nothing was written there", out)
		}
		outExists = true
	} else {
		outExists = false
	}

	// Swap staging into out. If out exists it is guaranteed empty.
	tombstone := ""
	if outExists {
		tombstone = filepath.Join(parent, "."+base+".linhome-export-empty-"+randomSuffix())
		if err := os.Rename(out, tombstone); err != nil {
			return nil, fmt.Errorf("portable: move empty output aside: %w", err)
		}
		defer removeIfExists(tombstone)
	}
	if err := os.Rename(staging, out); err != nil {
		if tombstone != "" {
			_ = os.Rename(tombstone, out)
		}
		return nil, fmt.Errorf("portable: move staged bundle into place: %w", err)
	}

	continuityCommand := fmt.Sprintf("lin home continuity check --bundle %q --after <target-home>", out)
	if readOnlySource {
		continuityCommand = fmt.Sprintf("lin home continuity check --before %q --after <target-home>", home)
	}
	result := &ExportResult{
		SchemaVersion:      SchemaVersion,
		Kind:               Kind,
		Tool:               Tool,
		ToolVersion:        ToolVersion,
		Action:             "export",
		Bundle:             out,
		BundleID:           bundleID,
		LineID:             state.Line.ID,
		CreatedAt:          createdAt,
		Operator:           operator,
		ReadOnlySource:     readOnlySource,
		LiveFence:          strings.Join(liveReads, ", "),
		ManifestSHA256:     manifestSHA,
		Files:              len(manifestFiles),
		TotalBytes:         counts.TotalBytes,
		Counts:             counts,
		ExcludedCategories: ExcludedCategories(),
		ExcludedDetected:   scan.ExcludedDetected,
		WeightsIncluded:    false,
		WeightsMetadata:    weightsMetadata,
		VerifyResult:       selfCheck.Result,
		ContinuityCommand:  continuityCommand,
		Message:            "portable home bundle written and self-verified; the source home was read-only. Install it on an empty target with `lin home import`, verify continuity, and only then start exactly one live line.",
	}
	return result, nil
}

func memorySourceOf(memory *MemorySummary) string {
	if memory == nil {
		return ""
	}
	return memory.Source
}

func adapterSourceOf(adapters *AdaptersSummary) string {
	if adapters == nil {
		return ""
	}
	return adapters.Source
}

// summarizeIssues renders verification issues compactly for an error message
// (path + code only; details never contain secret values).
func summarizeIssues(issues []VerifyIssue) string {
	if len(issues) == 0 {
		return "no issues"
	}
	parts := make([]string, 0, len(issues))
	for index, issue := range issues {
		if index >= 6 {
			parts = append(parts, fmt.Sprintf("... and %d more", len(issues)-index))
			break
		}
		entry := issue.Code
		if issue.Path != "" {
			entry += ":" + issue.Path
		}
		entry += " (" + issue.Detail + ")"
		parts = append(parts, entry)
	}
	return strings.Join(parts, "; ")
}
