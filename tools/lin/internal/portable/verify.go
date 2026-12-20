package portable

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// VerifyOptions configures `lin home verify` and the bundle check embedded in
// import/continuity. Verify is read-only.
type VerifyOptions struct {
	BundleDir string
	Now       func() time.Time
}

// Verify validates a portable-home bundle: layout, manifest checksum, schema,
// every file's size/SHA-256, recomputed counts, anchors/identity, journals,
// memory snapshot, board state, adapter pins/evidence, optional book list,
// weights exclusion, and secret-like names/patterns. It returns a report with
// Result PASS/FAIL; operational path errors (missing bundle, live fence,
// symlink root) are returned as errors.
func Verify(opts VerifyOptions) (*VerifyReport, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	bundle, _, err := resolvePath(opts.BundleDir, "bundle", false)
	if err != nil {
		return nil, err
	}
	if err := requireRealDir(bundle, "bundle"); err != nil {
		return nil, err
	}
	report := &VerifyReport{
		SchemaVersion: SchemaVersion,
		Kind:          Kind,
		Tool:          Tool,
		ToolVersion:   ToolVersion,
		Action:        "verify",
		Bundle:        bundle,
		Checks:        []VerifyCheck{},
		VerifiedAt:    nowUTC(now),
	}
	issues := make([]VerifyIssue, 0)
	warnings := make([]string, 0)
	addIssue := func(code, path, format string, args ...any) {
		issues = append(issues, VerifyIssue{Code: code, Path: path, Detail: fmt.Sprintf(format, args...)})
	}
	addCheck := func(name string, before int, detail string) {
		ok := len(issues) == before
		if !ok {
			detail = fmt.Sprintf("%d issue(s) in this step", len(issues)-before)
		}
		report.Checks = append(report.Checks, VerifyCheck{Name: name, OK: ok, Detail: detail})
	}
	finish := func() *VerifyReport {
		report.Issues = issues
		report.Warnings = warnings
		report.SecretFindings = collectSecretFindings(issues)
		if len(issues) == 0 {
			report.Result = "PASS"
		} else {
			report.Result = "FAIL"
		}
		return report
	}

	// 1. Bundle root layout: only manifest.json, manifest.sha256 and home/.
	stepStart := len(issues)
	rootEntries, readErr := os.ReadDir(bundle)
	if readErr != nil {
		addIssue("layout", "", "read bundle root: %v", readErr)
		addCheck("layout", stepStart, "")
		return finish(), nil
	}
	foundManifest, foundChecksum, foundHome := false, false, false
	for _, entry := range rootEntries {
		switch entry.Name() {
		case ManifestFileName:
			foundManifest = true
		case ManifestSHAFileName:
			foundChecksum = true
		case HomeDirName:
			foundHome = true
		default:
			addIssue("layout", entry.Name(), "unexpected bundle-root entry %q (allowed: %s, %s, %s/)", entry.Name(), ManifestFileName, ManifestSHAFileName, HomeDirName)
		}
	}
	if !foundManifest {
		addIssue("layout", ManifestFileName, "missing %s", ManifestFileName)
	}
	if !foundChecksum {
		addIssue("layout", ManifestSHAFileName, "missing %s", ManifestSHAFileName)
	}
	if !foundHome {
		addIssue("layout", HomeDirName, "missing %s/ directory", HomeDirName)
	}
	addCheck("layout", stepStart, "bundle root has manifest.json, manifest.sha256 and home/")
	if !foundManifest {
		return finish(), nil
	}

	// 2. Manifest bytes and manifest.sha256.
	stepStart = len(issues)
	manifestPath := filepath.Join(bundle, ManifestFileName)
	manifestInfo, statErr := os.Lstat(manifestPath)
	var manifestBytes []byte
	if statErr != nil {
		addIssue("manifest", ManifestFileName, "stat: %v", statErr)
	} else if manifestInfo.Mode()&os.ModeSymlink != 0 {
		addIssue("manifest", ManifestFileName, "manifest.json is a symlink")
	} else if !manifestInfo.Mode().IsRegular() {
		addIssue("manifest", ManifestFileName, "manifest.json is not a regular file")
	} else if manifestInfo.Size() > MaxFileBytes {
		addIssue("manifest", ManifestFileName, "manifest.json is %d bytes, over the %d-byte limit", manifestInfo.Size(), MaxFileBytes)
	} else if data, readErr := os.ReadFile(manifestPath); readErr != nil {
		addIssue("manifest", ManifestFileName, "read: %v", readErr)
	} else {
		manifestBytes = data
	}
	report.ManifestSHA256 = sha256Hex(manifestBytes)
	checksumPath := filepath.Join(bundle, ManifestSHAFileName)
	if checksumData, readErr := os.ReadFile(checksumPath); readErr != nil {
		addIssue("manifest-sha256", ManifestSHAFileName, "read: %v", readErr)
	} else {
		declared := strings.TrimSpace(string(checksumData))
		if fields := strings.Fields(declared); len(fields) > 0 {
			declared = fields[0]
		}
		if !isHex64(declared) {
			addIssue("manifest-sha256", ManifestSHAFileName, "manifest.sha256 is not a SHA-256 hex digest")
		} else if declared != report.ManifestSHA256 {
			addIssue("manifest-sha256", ManifestSHAFileName, "manifest.sha256 %s does not match manifest.json bytes %s", shortHex(declared, 12), shortHex(report.ManifestSHA256, 12))
		} else {
			report.ManifestMatches = true
		}
	}
	addCheck("manifest-sha256", stepStart, "manifest.sha256 matches manifest.json bytes")

	// 3. Parse and validate the manifest schema.
	stepStart = len(issues)
	var manifest Manifest
	if len(manifestBytes) > 0 {
		if parseErr := parseManifestStrict(manifestBytes, &manifest); parseErr != nil {
			addIssue("manifest", ManifestFileName, "manifest.json is invalid: %v", parseErr)
		} else if schemaErr := validateManifestSchema(&manifest); schemaErr != nil {
			addIssue("manifest", ManifestFileName, "manifest schema: %v", schemaErr)
		}
	} else {
		addIssue("manifest", ManifestFileName, "manifest.json could not be read")
	}
	addCheck("manifest-schema", stepStart, "manifest schemaVersion 1, kind/tool/versions and file table are valid")
	if len(issues) > 0 && len(manifest.Files) == 0 {
		return finish(), nil
	}
	report.BundleID = manifest.BundleID
	report.LineID = manifest.LineID
	report.CreatedAt = manifest.CreatedAt
	report.WeightsIncluded = manifest.Weights.Included
	report.WeightsMetadata = manifest.Weights.Metadata
	report.FileCount = len(manifest.Files)
	for _, file := range manifest.Files {
		report.TotalBytes += file.Bytes
	}

	// 4. Collect bundle home/ files and verify every manifest entry.
	stepStart = len(issues)
	homeDir := filepath.Join(bundle, HomeDirName)
	collected := make(map[string][]byte)
	collectedFiles := make([]ScannedFile, 0, len(manifest.Files))
	manifestByPath := make(map[string]File, len(manifest.Files))
	for _, file := range manifest.Files {
		manifestByPath[file.Path] = file
	}
	if info, statErr := os.Lstat(homeDir); statErr != nil {
		addIssue("file", HomeDirName, "stat home/: %v", statErr)
	} else if info.Mode()&os.ModeSymlink != 0 {
		addIssue("file", HomeDirName, "home/ is a symlink")
	} else if !info.IsDir() {
		addIssue("file", HomeDirName, "home/ is not a directory")
	} else {
		walkErr := filepath.WalkDir(homeDir, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				addIssue("file", "", "walk home/: %v", walkErr)
				return nil
			}
			if entry.IsDir() {
				return nil
			}
			relative, relErr := filepath.Rel(homeDir, path)
			if relErr != nil {
				addIssue("file", "", "relative path: %v", relErr)
				return nil
			}
			slashRelative := normalizeSlash(relative)
			if entry.Type()&os.ModeSymlink != 0 {
				addIssue("layout", slashRelative, "symlink inside the bundle home tree")
				return nil
			}
			if !entry.Type().IsRegular() {
				addIssue("layout", slashRelative, "special file inside the bundle home tree")
				return nil
			}
			if !safeRelativePath(slashRelative) {
				addIssue("layout", slashRelative, "unsafe home-relative path")
				return nil
			}
			info, infoErr := entry.Info()
			if infoErr != nil {
				addIssue("file", slashRelative, "stat: %v", infoErr)
				return nil
			}
			if info.Size() > MaxFileBytes {
				addIssue("file", slashRelative, "file is %d bytes, over the %d-byte per-file limit", info.Size(), MaxFileBytes)
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				addIssue("file", slashRelative, "read: %v", readErr)
				return nil
			}
			collected[slashRelative] = data
			collectedFiles = append(collectedFiles, ScannedFile{Path: slashRelative, Bytes: int64(len(data)), Sha256: sha256Hex(data), Data: data})
			return nil
		})
		if walkErr != nil {
			addIssue("file", "", "walk home/: %v", walkErr)
		}
	}
	if len(collectedFiles) > MaxFiles {
		addIssue("file", "", "bundle home has %d files, over the %d-file limit", len(collectedFiles), MaxFiles)
	}
	var total int64
	for _, file := range collectedFiles {
		total += file.Bytes
	}
	if total > MaxTotalBytes {
		addIssue("file", "", "bundle home content is %d bytes, over the %d-byte limit", total, MaxTotalBytes)
	}
	sort.Slice(collectedFiles, func(left, right int) bool { return collectedFiles[left].Path < collectedFiles[right].Path })
	for _, expected := range manifest.Files {
		data, present := collected[expected.Path]
		if !present {
			addIssue("file", expected.Path, "listed in manifest but missing from home/")
			continue
		}
		if int64(len(data)) != expected.Bytes {
			addIssue("file", expected.Path, "size %d does not match manifest %d", len(data), expected.Bytes)
		}
		if actual := sha256Hex(data); actual != expected.Sha256 {
			addIssue("file", expected.Path, "sha256 %s does not match manifest %s", shortHex(actual, 12), shortHex(expected.Sha256, 12))
		}
	}
	for _, file := range collectedFiles {
		if _, listed := manifestByPath[file.Path]; !listed {
			addIssue("file", file.Path, "file present in home/ but not listed in the manifest")
		}
	}
	addCheck("file-hashes", stepStart, fmt.Sprintf("%d file(s) match manifest size and SHA-256", len(manifest.Files)))
	if len(issues) > 0 && len(collected) == 0 {
		return finish(), nil
	}

	// 5. Secret scan (file names and decoded/plain content).
	stepStart = len(issues)
	findings, scanned, scanErr := scanCollectedSecrets(collectedFiles)
	if scanErr != nil {
		addIssue("secret", "", "secret scan: %v", scanErr)
	}
	for _, finding := range findings {
		addIssue("secret", finding.Path, "secret-like content/name matches rule %q (value withheld)", finding.Rule)
	}
	if manifest.SecretScan.Findings != 0 {
		addIssue("secret", "", "manifest records %d secret finding(s); a portable bundle must have zero", manifest.SecretScan.Findings)
	}
	if manifest.SecretScan.ScannedFiles != scanned {
		addIssue("secret", "", "manifest secretScan.scannedFiles=%d but %d file(s) were scanned", manifest.SecretScan.ScannedFiles, scanned)
	}
	addCheck("secrets", stepStart, fmt.Sprintf("%d file(s) scanned for secret-like names/patterns; findings=%d", scanned, len(findings)))

	// 6. Recompute anchors, line identity and board.
	stepStart = len(issues)
	fileKinds := make(map[string]string, len(manifest.Files))
	for _, file := range manifest.Files {
		fileKinds[file.Path] = file.Kind
	}
	recomputedAnchors, anchorProblems := recomputeAnchors(collected, fileKinds)
	for _, problem := range anchorProblems {
		addIssue("anchors", "", "%s", problem)
	}
	if manifest.Anchors.Agents == nil {
		addIssue("anchors", "AGENTS.md", "manifest has no AGENTS.md identity anchor")
	}
	if !anchorsEqual(manifest.Anchors, recomputedAnchors) {
		addIssue("anchors", "", "manifest anchors differ from the anchor files in home/")
	}
	if !recomputedAnchors.BoardSelf {
		warnings = append(warnings, "board.self is not present: continuity will not claim a board self anchor")
	}
	addCheck("anchors", stepStart, fmt.Sprintf("identity anchors present: %s", strings.Join(recomputedAnchors.IdentityKeys, ", ")))

	stepStart = len(issues)
	lineData, hasLine := collected[LineFileName]
	if !hasLine {
		addIssue("line", LineFileName, "missing line.json in bundle home/")
	} else {
		parsedLine, parseErr := parseLineFile(lineData)
		if parseErr != nil {
			addIssue("line", LineFileName, "line.json is invalid: %v", parseErr)
		} else {
			if parsedLine.LineID != manifest.LineID || parsedLine.LineID != manifest.Line.ID {
				addIssue("line", LineFileName, "lineId %q does not match manifest lineId %q / line.id %q", parsedLine.LineID, manifest.LineID, manifest.Line.ID)
			}
			if manifest.Line.Name != parsedLine.Name || manifest.Line.CreatedAt != parsedLine.CreatedAt {
				addIssue("line", LineFileName, "line name/createdAt does not match line.json")
			}
			if manifest.Line.Source == "derived-anchors" {
				derived := recomputedAnchors.DerivedLineID
				if derived == "" {
					addIssue("line", LineFileName, "line.source is derived-anchors but AGENTS.md is missing")
				} else if derived != parsedLine.LineID {
					addIssue("line", LineFileName, "derived line id %s does not match line.json %s (anchors changed?)", derived, parsedLine.LineID)
				} else if len(recomputedAnchors.IdentityKeys) > 0 && len(collectedJournalSessions(collected, fileKinds)) > 0 {
					earliest := earliestSessionCreatedAt(collected, fileKinds)
					if earliest != "" && parsedLine.CreatedAt != "" && parsedLine.CreatedAt != earliest {
						addIssue("line", LineFileName, "derived line createdAt %q does not match earliest journal createdAt %q", parsedLine.CreatedAt, earliest)
					}
				}
			} else if manifest.Line.Source != "line.json" {
				addIssue("line", LineFileName, "manifest line.source %q is not line.json or derived-anchors", manifest.Line.Source)
			}
		}
	}
	addCheck("line", stepStart, "line identity matches line.json and (when derived) the identity anchors")

	stepStart = len(issues)
	var recomputedBoard *BoardSummary
	if data, ok := collected["board-state.json"]; ok {
		summary, boardErr := summarizeBoard("board-state.json", data)
		if boardErr != nil {
			addIssue("board", "board-state.json", "invalid board state: %v", boardErr)
		} else {
			recomputedBoard = summary
		}
	}
	if recomputedBoard == nil && manifest.Board != nil {
		addIssue("board", "board-state.json", "manifest records board state but the file is absent")
	}
	if recomputedBoard != nil && manifest.Board == nil {
		addIssue("board", "board-state.json", "board-state.json is present but manifest has no board summary")
	}
	if recomputedBoard != nil && manifest.Board != nil && !boardsEqual(*manifest.Board, *recomputedBoard) {
		addIssue("board", "board-state.json", "manifest board summary differs from board-state.json")
	}
	if recomputedBoard != nil && (recomputedBoard.BoardSelfMismatch(recomputedAnchors)) {
		addIssue("board", "board-state.json", "board self summary disagrees with anchors.boardSelf")
	}
	addCheck("board", stepStart, "board-state.json is valid and matches the manifest")

	// 7. Journals.
	stepStart = len(issues)
	recomputedJournal, journalProblems := recomputeJournalSummary(collected, fileKinds)
	for _, problem := range journalProblems {
		addIssue("journal", "", "%s", problem)
	}
	if !journalSummariesEqual(manifest.Journal, recomputedJournal) {
		addIssue("journal", "", "manifest journal summary differs from the journal files in home/")
	}
	if len(recomputedJournal.Sessions) == 0 {
		warnings = append(warnings, "bundle carries no v4 session journals")
	}
	addCheck("journal", stepStart, fmt.Sprintf("%d journal(s), %d event(s), %d byte(s)", recomputedJournal.Files, recomputedJournal.Events, recomputedJournal.Bytes))

	// 8. Memory snapshot.
	stepStart = len(issues)
	var recomputedMemory *MemorySummary
	if data, ok := collected["memory.sqlite3"]; ok {
		summary, memErr := inspectMemoryBytes(data)
		if memErr != nil {
			addIssue("memory", "memory.sqlite3", "memory snapshot is invalid: %v", memErr)
		} else {
			recomputedMemory = summary
		}
	}
	if recomputedMemory == nil && manifest.Memory != nil {
		addIssue("memory", "memory.sqlite3", "manifest records memory but memory.sqlite3 is absent")
	}
	if recomputedMemory != nil && manifest.Memory == nil {
		addIssue("memory", "memory.sqlite3", "memory.sqlite3 is present but manifest has no memory summary")
	}
	if recomputedMemory != nil && manifest.Memory != nil && !memorySummariesEqual(*manifest.Memory, *recomputedMemory) {
		addIssue("memory", "memory.sqlite3", "manifest memory summary differs from the memory snapshot")
	}
	if recomputedMemory == nil {
		warnings = append(warnings, "bundle carries no living-memory snapshot")
	}
	addCheck("memory", stepStart, "memory snapshot integrity, counts and logical digest match the manifest")

	// 9. Adapters: registry/pins/evidence, weight exclusion, optional pointer.
	stepStart = len(issues)
	adapterFiles := make(map[string][]byte)
	for path, data := range collected {
		if strings.HasPrefix(path, AdapterStoreDirName+"/") && path != AdapterStoreDirName+"/"+WeightsPointerFileName {
			adapterFiles[strings.TrimPrefix(path, AdapterStoreDirName+"/")] = data
		}
	}
	weightViolations := weightFilesInBundle(manifest, collected)
	for _, violation := range weightViolations {
		addIssue("weights", violation, "weight bytes or non-allowlisted adapter files must not be in a portable bundle")
	}
	var recomputedAdapters *AdaptersSummary
	var recomputedPointerEntries []WeightPointerEntry
	if len(adapterFiles) > 0 {
		for relative := range adapterFiles {
			if _, allowed := adapterAllowlisted(relative); !allowed {
				addIssue("adapters", AdapterStoreDirName+"/"+relative, "adapter file is not in the evidence/manifest allowlist")
			}
		}
		summary, pointerEntries, adapterErr := analyzeAdapterFiles(adapterFiles)
		if adapterErr != nil {
			addIssue("adapters", AdapterStoreDirName, "%v", adapterErr)
		} else {
			recomputedAdapters = summary
			recomputedPointerEntries = pointerEntries
			recomputedAdapters.Files = len(adapterFiles)
		}
	}
	pointerData, hasPointer := collected[AdapterStoreDirName+"/"+WeightsPointerFileName]
	if hasPointer && manifest.Adapters != nil && !manifest.Adapters.WeightsMetadata {
		addIssue("weights", AdapterStoreDirName+"/"+WeightsPointerFileName, "weights pointer is present but manifest weightsMetadata is false")
	}
	if hasPointer && manifest.Adapters == nil {
		addIssue("weights", AdapterStoreDirName+"/"+WeightsPointerFileName, "weights pointer is present without adapter evidence")
	}
	if manifest.Adapters != nil {
		if manifest.Adapters.WeightsIncluded {
			addIssue("weights", "", "manifest claims weights are included; weight bytes are never part of M25")
		}
		if recomputedAdapters == nil {
			addIssue("adapters", AdapterStoreDirName, "manifest records adapters but no adapter evidence files exist in the bundle")
		} else {
			recomputedAdapters.WeightsMetadata = manifest.Adapters.WeightsMetadata
			recomputedAdapters.WeightsPointer = manifest.Adapters.WeightsPointer
			if manifest.Adapters.WeightsMetadata {
				recomputedAdapters.Files++
			}
			if !adapterSummariesEqual(*manifest.Adapters, *recomputedAdapters) {
				addIssue("adapters", AdapterStoreDirName, "manifest adapter pins/selection differ from the adapter files in the bundle")
			}
			if len(manifest.Adapters.Entries) > 0 && (manifest.Adapters.Base == nil || strings.TrimSpace(manifest.Adapters.Base.Model) == "" || strings.TrimSpace(manifest.Adapters.Base.Revision) == "") {
				addIssue("adapters", AdapterStoreDirName, "adapter base pin is missing or incomplete")
			}
		}
		if manifest.Adapters.WeightsMetadata {
			if manifest.Adapters.WeightsPointer != AdapterStoreDirName+"/"+WeightsPointerFileName {
				addIssue("weights", "", "manifest adapters.weightsPointer %q is not %q", manifest.Adapters.WeightsPointer, AdapterStoreDirName+"/"+WeightsPointerFileName)
			}
			if !hasPointer {
				addIssue("weights", AdapterStoreDirName+"/"+WeightsPointerFileName, "manifest weightsMetadata is true but the weights pointer is missing")
			} else {
				recomputedPointerEntries = recomputePointerEntriesWithSkipped(recomputedPointerEntries, manifest.Adapters.SkippedWeightFiles)
				expected := buildWeightsPointer(manifest.Adapters.Base, recomputedPointerEntries, nil)
				if err := validateWeightsPointer(pointerData, expected); err != nil {
					addIssue("weights", AdapterStoreDirName+"/"+WeightsPointerFileName, "weights pointer is invalid: %v", err)
				}
			}
		} else if hasPointer {
			addIssue("weights", AdapterStoreDirName+"/"+WeightsPointerFileName, "weights pointer present but manifest weightsMetadata is false")
		}
		for _, skipped := range manifest.Adapters.SkippedWeightFiles {
			if _, present := collected[AdapterStoreDirName+"/"+skipped.Path]; present {
				addIssue("weights", AdapterStoreDirName+"/"+skipped.Path, "a skipped weight file is present in the bundle")
			}
		}
	} else if hasPointer {
		addIssue("weights", AdapterStoreDirName+"/"+WeightsPointerFileName, "weights pointer present without adapter evidence")
	}
	if recomputedAdapters == nil {
		warnings = append(warnings, "bundle carries no adapter bank")
	} else if !manifest.Weights.Included {
		warnings = append(warnings, "adapter weights are not in the bundle (by design); registry, pins and hashes only")
	}
	if manifest.Weights.Included {
		addIssue("weights", "", "manifest weights.included is true; weight bytes are never part of M25")
	}
	addCheck("adapters", stepStart, "adapter registry, base pin, evidence and selection match; no weight bytes; pointer valid")

	// 10. Optional book list.
	stepStart = len(issues)
	recomputedBooks := recomputeBooks(collected, fileKinds)
	if recomputedBooks == nil && manifest.Books != nil {
		addIssue("books", "", "manifest records a book list but no book files are present")
	}
	if recomputedBooks != nil && manifest.Books == nil {
		addIssue("books", "", "book list files are present but manifest has no books summary")
	}
	if recomputedBooks != nil && manifest.Books != nil && !booksSummariesEqual(*manifest.Books, *recomputedBooks) {
		addIssue("books", "", "manifest book summary differs from the book list files")
	}
	addCheck("books", stepStart, "optional book list matches the manifest")

	// 11. Recompute counts and cross-check every field.
	stepStart = len(issues)
	recomputedState := HomeState{
		Line:     manifest.Line,
		Anchors:  recomputedAnchors,
		Journal:  recomputedJournal,
		Memory:   recomputedMemory,
		Board:    recomputedBoard,
		Adapters: recomputedAdapters,
		Books:    recomputedBooks,
	}
	if recomputedState.Adapters != nil && manifest.Adapters != nil {
		recomputedState.Adapters.WeightsMetadata = manifest.Adapters.WeightsMetadata
		recomputedState.Adapters.WeightsPointer = manifest.Adapters.WeightsPointer
	}
	recomputedFiles := make([]ScannedFile, 0, len(collectedFiles))
	for _, file := range collectedFiles {
		recomputedFiles = append(recomputedFiles, file)
	}
	recomputedCounts := buildCounts(recomputedFiles, recomputedState)
	report.Counts = recomputedCounts
	if !countsEqual(manifest.Counts, recomputedCounts) {
		addIssue("counts", "", "manifest counts %+v differ from recomputed counts %+v", manifest.Counts, recomputedCounts)
	}
	// versions.* consistency.
	if manifest.Versions.Lin != manifest.ToolVersion {
		addIssue("manifest", "", "versions.lin %q does not equal toolVersion %q", manifest.Versions.Lin, manifest.ToolVersion)
	}
	if recomputedBoard != nil && manifest.Versions.BoardSchema != 1 {
		addIssue("manifest", "", "versions.boardSchema is %d but a board state is present (want 1)", manifest.Versions.BoardSchema)
	}
	if recomputedMemory != nil && manifest.Versions.MemorySchema == "" {
		addIssue("manifest", "", "versions.memorySchema is empty but a memory snapshot is present")
	}
	addCheck("counts", stepStart, "recomputed file/journal/memory/board/adapter/anchor/book counts match the manifest")

	return finish(), nil
}

// parseManifestStrict decodes manifest.json with unknown-field and trailing-data
// rejection so a modified manifest cannot smuggle extra semantics.
func parseManifestStrict(data []byte, manifest *Manifest) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(manifest); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("unexpected trailing data after the manifest object")
	}
	return nil
}

// validateManifestSchema checks the manifest's self-describing fields.
func validateManifestSchema(manifest *Manifest) error {
	if manifest.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schemaVersion %d (want %d)", manifest.SchemaVersion, SchemaVersion)
	}
	if manifest.Kind != Kind {
		return fmt.Errorf("kind %q is not %q", manifest.Kind, Kind)
	}
	if manifest.Tool != Tool {
		return fmt.Errorf("tool %q is not %q", manifest.Tool, Tool)
	}
	if strings.TrimSpace(manifest.ToolVersion) == "" {
		return fmt.Errorf("toolVersion is empty")
	}
	if strings.TrimSpace(manifest.BundleID) == "" {
		return fmt.Errorf("bundleId is empty")
	}
	if _, err := time.Parse(time.RFC3339, manifest.CreatedAt); err != nil {
		return fmt.Errorf("createdAt %q is not RFC3339", manifest.CreatedAt)
	}
	if err := validateLineID(manifest.LineID); err != nil {
		return err
	}
	if manifest.Line.ID != manifest.LineID {
		return fmt.Errorf("line.id %q does not equal lineId %q", manifest.Line.ID, manifest.LineID)
	}
	if manifest.Versions.Lin == "" || manifest.Versions.BundleFormat != 1 || manifest.Versions.JournalFormat != journal.SessionFormatVersion {
		return fmt.Errorf("versions block is incomplete or unsupported (lin=%q bundle=%d journal=%d)", manifest.Versions.Lin, manifest.Versions.BundleFormat, manifest.Versions.JournalFormat)
	}
	if len(manifest.Files) == 0 {
		return fmt.Errorf("files list is empty")
	}
	if len(manifest.Files) > MaxFiles {
		return fmt.Errorf("files list has %d entries, over the %d-file limit", len(manifest.Files), MaxFiles)
	}
	previous := ""
	for index, file := range manifest.Files {
		if !safeRelativePath(file.Path) {
			return fmt.Errorf("files[%d].path %q is not a safe relative path", index, file.Path)
		}
		if index > 0 && file.Path <= previous {
			return fmt.Errorf("files list is not sorted/unique at %q", file.Path)
		}
		previous = file.Path
		if file.Bytes < 0 {
			return fmt.Errorf("files[%d].bytes is negative", index)
		}
		if !isHex64(file.Sha256) {
			return fmt.Errorf("files[%d].sha256 is not a SHA-256 hex digest", index)
		}
		if !knownFileKind(file.Kind) {
			return fmt.Errorf("files[%d].kind %q is not a known kind", index, file.Kind)
		}
	}
	return nil
}

func knownFileKind(kind string) bool {
	switch kind {
	case KindLine, KindAnchor, KindBoard, KindMemory, KindJournal,
		KindAdapterRegistry, KindAdapterHistory, KindAdapterLog, KindAdapterManifest,
		KindAdapterEvidence, KindAdapterConfig, KindAdapterPointer, KindBook:
		return true
	}
	return false
}

func isHex64(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, character := range value {
		if !((character >= '0' && character <= '9') || (character >= 'a' && character <= 'f')) {
			return false
		}
	}
	return true
}

// recomputeAnchors derives the anchor summary from the bundle's home files.
func recomputeAnchors(collected map[string][]byte, kinds map[string]string) (Anchors, []string) {
	anchors := Anchors{IdentityKeys: []string{}}
	problems := make([]string, 0)
	anchorFile := func(path string) *AnchorFile {
		data, ok := collected[path]
		if !ok {
			return nil
		}
		if kinds[path] != KindAnchor {
			problems = append(problems, fmt.Sprintf("%s is present but its manifest kind is %q (want %q)", path, kinds[path], KindAnchor))
		}
		return &AnchorFile{Path: path, Bytes: int64(len(data)), Sha256: sha256Hex(data)}
	}
	if agents := anchorFile("AGENTS.md"); agents != nil {
		anchors.Agents = agents
		anchors.IdentityKeys = append(anchors.IdentityKeys, "AGENTS.md")
	} else {
		problems = append(problems, "AGENTS.md is missing from home/")
	}
	for _, name := range []string{"LIN-ANCHORS.md", "LIN-ANCHORS.json", "LIN-ANCHORS.txt"} {
		if anchor := anchorFile(name); anchor != nil {
			anchors.LinAnchors = append(anchors.LinAnchors, *anchor)
			anchors.IdentityKeys = append(anchors.IdentityKeys, name)
		}
	}
	if plan := anchorFile("PLAN.md"); plan != nil {
		anchors.Plan = plan
		anchors.IdentityKeys = append(anchors.IdentityKeys, "PLAN.md")
	}
	if readme := anchorFile("README.md"); readme != nil {
		anchors.Readme = readme
		anchors.IdentityKeys = append(anchors.IdentityKeys, "README.md")
	}
	if data, ok := collected["board-state.json"]; ok {
		if board, err := summarizeBoard("board-state.json", data); err == nil && board.SelfPresent {
			anchors.BoardSelf = true
			anchors.BoardSelfSha256 = board.SelfSha256
			anchors.IdentityKeys = append(anchors.IdentityKeys, "board.self")
		}
	}
	if anchors.Agents != nil {
		anchors.DerivedLineID = deriveLineID(anchors.Agents.Sha256, anchors.LinAnchors)
		anchors.DerivedAnchorSet = sha256Hex([]byte(anchorMaterial(anchors.Agents.Sha256, anchors.LinAnchors)))
	}
	anchors.IdentityKeys = stringSet(anchors.IdentityKeys)
	return anchors, problems
}

// anchorsEqual compares the manifest anchor summary with the recomputed one.
func anchorsEqual(left, right Anchors) bool {
	if !anchorFileEqual(left.Agents, right.Agents) || !anchorFileEqual(left.Plan, right.Plan) || !anchorFileEqual(left.Readme, right.Readme) {
		return false
	}
	if len(left.LinAnchors) != len(right.LinAnchors) {
		return false
	}
	for index := range left.LinAnchors {
		if left.LinAnchors[index] != right.LinAnchors[index] {
			return false
		}
	}
	if !sameStrings(left.IdentityKeys, right.IdentityKeys) {
		return false
	}
	return left.BoardSelf == right.BoardSelf &&
		left.BoardSelfSha256 == right.BoardSelfSha256 &&
		left.DerivedLineID == right.DerivedLineID &&
		left.DerivedAnchorSet == right.DerivedAnchorSet
}

func anchorFileEqual(left, right *AnchorFile) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func sameStringMap(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
}

// BoardSelfMismatch reports whether the board's self summary disagrees with the
// anchors' boardSelf fields (a consistency check after recomputation).
func (summary BoardSummary) BoardSelfMismatch(anchors Anchors) bool {
	if summary.SelfPresent != anchors.BoardSelf {
		return true
	}
	return summary.SelfPresent && summary.SelfSha256 != anchors.BoardSelfSha256
}

func boardsEqual(left, right BoardSummary) bool {
	return left.Path == right.Path &&
		left.Bytes == right.Bytes &&
		left.Sha256 == right.Sha256 &&
		left.SchemaVersion == right.SchemaVersion &&
		left.UpdatedAt == right.UpdatedAt &&
		left.Availability == right.Availability &&
		left.Notes == right.Notes &&
		left.Unread == right.Unread &&
		left.Worklog == right.Worklog &&
		left.SelfPresent == right.SelfPresent &&
		left.ReportPresent == right.ReportPresent &&
		left.AutoPresent == right.AutoPresent &&
		left.SelfSha256 == right.SelfSha256
}

// collectedJournalSessions decodes every journal file in the collected set.
func collectedJournalSessions(collected map[string][]byte, kinds map[string]string) []SessionInfo {
	sessions := make([]SessionInfo, 0)
	for path, data := range collected {
		if kinds[path] != KindJournal {
			continue
		}
		session, err := decodeJournalData(path, data)
		if err == nil {
			sessions = append(sessions, session)
		}
	}
	sort.Slice(sessions, func(left, right int) bool { return sessions[left].Path < sessions[right].Path })
	return sessions
}

// earliestSessionCreatedAt returns the RFC3339 UTC time of the earliest journal
// createdAt, or "" when no journal records one.
func earliestSessionCreatedAt(collected map[string][]byte, kinds map[string]string) string {
	var earliest int64
	found := false
	for _, session := range collectedJournalSessions(collected, kinds) {
		if session.CreatedAt <= 0 {
			continue
		}
		if !found || session.CreatedAt < earliest {
			earliest = session.CreatedAt
			found = true
		}
	}
	if !found {
		return ""
	}
	return time.UnixMilli(earliest).UTC().Format(time.RFC3339)
}

// recomputeJournalSummary rebuilds the journal summary from collected files and
// reports any file/kind inconsistency.
func recomputeJournalSummary(collected map[string][]byte, kinds map[string]string) (JournalSummary, []string) {
	summary := JournalSummary{Sessions: []SessionInfo{}}
	problems := make([]string, 0)
	for path := range collected {
		if strings.HasPrefix(path, "sessions/") && kinds[path] != KindJournal {
			problems = append(problems, fmt.Sprintf("%s is under sessions/ but its manifest kind is %q (want %q)", path, kinds[path], KindJournal))
		}
		if kinds[path] == KindJournal && !strings.HasPrefix(path, "sessions/") {
			problems = append(problems, fmt.Sprintf("%s has kind journal but is not under sessions/", path))
		}
	}
	for _, session := range collectedJournalSessions(collected, kinds) {
		summary.Sessions = append(summary.Sessions, session)
	}
	summary.Files = len(summary.Sessions)
	for _, session := range summary.Sessions {
		summary.Events += session.Events
		summary.Bytes += session.Bytes
	}
	summary.Digest = journalDigest(summary.Sessions)
	return summary, problems
}

func journalSummariesEqual(left, right JournalSummary) bool {
	if left.Files != right.Files || left.Events != right.Events || left.Bytes != right.Bytes || left.Digest != right.Digest || len(left.Sessions) != len(right.Sessions) {
		return false
	}
	for index := range left.Sessions {
		if left.Sessions[index] != right.Sessions[index] {
			return false
		}
	}
	return true
}

// memorySummariesEqual compares the content-bearing fields; Mode/Source/
// SourceFiles are provenance and not recomputable from a shipped snapshot.
func memorySummariesEqual(left, right MemorySummary) bool {
	return left.Included == right.Included &&
		left.Path == right.Path &&
		left.Bytes == right.Bytes &&
		left.Sha256 == right.Sha256 &&
		left.Entries == right.Entries &&
		left.Active == right.Active &&
		left.Aged == right.Aged &&
		left.Merged == right.Merged &&
		left.Done == right.Done &&
		left.Deleted == right.Deleted &&
		left.OpenTodos == right.OpenTodos &&
		left.Essential == right.Essential &&
		left.FTSRows == right.FTSRows &&
		left.Entities == right.Entities &&
		left.Edges == right.Edges &&
		left.Boards == right.Boards &&
		left.NewestTS == right.NewestTS &&
		left.OldestTS == right.OldestTS &&
		left.LogicalDigest == right.LogicalDigest &&
		left.Integrity == right.Integrity
}

// adapterSummariesEqual compares registry/pin/selection fields that are
// recomputable from the bundle. Source/skipped lists are provenance.
func adapterSummariesEqual(left, right AdaptersSummary) bool {
	if left.Included != right.Included || left.Legacy != right.Legacy ||
		left.RegistryPath != right.RegistryPath || left.RegistrySha256 != right.RegistrySha256 ||
		left.WeightsIncluded != right.WeightsIncluded || left.WeightsMetadata != right.WeightsMetadata ||
		left.WeightsPointer != right.WeightsPointer || left.Files != right.Files {
		return false
	}
	if !adapterBaseEqual(left.Base, right.Base) {
		return false
	}
	if len(left.Entries) != len(right.Entries) {
		return false
	}
	for index := range left.Entries {
		if left.Entries[index] != right.Entries[index] {
			return false
		}
	}
	if !sameStrings(left.Active, right.Active) {
		return false
	}
	return sameStringMap(left.Mappings, right.Mappings) && sameStringMap(left.Sessions, right.Sessions)
}

func adapterBaseEqual(left, right *AdapterBasePin) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

// recomputeBooks derives the book summary from collected book-list files.
func recomputeBooks(collected map[string][]byte, kinds map[string]string) *BooksSummary {
	files := make([]ScannedFile, 0)
	for path, data := range collected {
		if kinds[path] == KindBook {
			files = append(files, ScannedFile{Path: path, Kind: KindBook, Bytes: int64(len(data)), Sha256: sha256Hex(data), Data: data})
		}
	}
	if len(files) == 0 {
		return nil
	}
	sort.Slice(files, func(left, right int) bool { return files[left].Path < files[right].Path })
	summary := &BooksSummary{Included: true, Files: make([]string, 0, len(files))}
	for _, file := range files {
		summary.Files = append(summary.Files, file.Path)
		summary.Bytes += file.Bytes
	}
	summary.Entries = countBookEntries(files)
	return summary
}

func booksSummariesEqual(left, right BooksSummary) bool {
	if left.Included != right.Included || left.Bytes != right.Bytes || left.Entries != right.Entries || len(left.Files) != len(right.Files) {
		return false
	}
	for index := range left.Files {
		if left.Files[index] != right.Files[index] {
			return false
		}
	}
	return true
}

func countsEqual(left, right Counts) bool {
	return left == right
}

// weightFilesInBundle reports weight-like files or manifest-listed skipped
// weight files that appear in the bundle, and any file under adapters/ that is
// not allowlisted and not the optional pointer.
func weightFilesInBundle(manifest Manifest, collected map[string][]byte) []string {
	violations := make([]string, 0)
	for path := range collected {
		if !strings.HasPrefix(path, AdapterStoreDirName+"/") {
			continue
		}
		if path == AdapterStoreDirName+"/"+WeightsPointerFileName {
			if manifest.Adapters == nil || !manifest.Adapters.WeightsMetadata {
				// Reported by the pointer checks; still a bundle-file violation.
				violations = append(violations, path)
			}
			continue
		}
		relative := strings.TrimPrefix(path, AdapterStoreDirName+"/")
		if _, allowed := adapterAllowlisted(relative); !allowed {
			violations = append(violations, path)
		}
	}
	return violations
}

// recomputePointerEntriesWithSkipped merges manifest-declared skipped weight
// files into the pointer entries when evidence did not already list them, so a
// pointer can match its manifest even for weights without evidence hashes.
func recomputePointerEntriesWithSkipped(entries []WeightPointerEntry, skipped []SkippedFile) []WeightPointerEntry {
	if len(skipped) == 0 {
		return entries
	}
	out := make([]WeightPointerEntry, len(entries))
	copy(out, entries)
	for index := range out {
		seen := map[string]bool{}
		for _, file := range out[index].Files {
			seen[file.Path] = true
		}
		for _, file := range skipped {
			if seen[file.Path] {
				continue
			}
			if out[index].ArtifactPath != "" && !strings.HasPrefix(file.Path, out[index].ArtifactPath+"/") {
				continue
			}
			seen[file.Path] = true
			out[index].Files = append(out[index].Files, WeightFile{
				Path:  file.Path,
				Bytes: file.Bytes,
				Note:  "weight file observed in the source store; not included in this bundle (no evidence hash recorded)",
			})
		}
		sort.Slice(out[index].Files, func(left, right int) bool { return out[index].Files[left].Path < out[index].Files[right].Path })
	}
	return out
}

// validateWeightsPointer parses a pointer file and compares its data fields
// (kind/schema/base/entries) with the expected pointer derived from evidence.
func validateWeightsPointer(data []byte, expected *WeightsPointer) error {
	var pointer WeightsPointer
	if err := json.Unmarshal(data, &pointer); err != nil {
		return fmt.Errorf("parse: %v", err)
	}
	if pointer.SchemaVersion != 1 || pointer.Kind != WeightsPointerKind || pointer.Tool != Tool {
		return fmt.Errorf("schema/kind/tool mismatch (schema=%d kind=%q tool=%q)", pointer.SchemaVersion, pointer.Kind, pointer.Tool)
	}
	if !adapterBaseEqual(pointer.Base, expected.Base) {
		return fmt.Errorf("base pin differs from adapter evidence")
	}
	if len(pointer.Entries) != len(expected.Entries) {
		return fmt.Errorf("pointer has %d entries, evidence implies %d", len(pointer.Entries), len(expected.Entries))
	}
	for index := range pointer.Entries {
		got := pointer.Entries[index]
		want := expected.Entries[index]
		if got.ID != want.ID || got.ArtifactPath != want.ArtifactPath || got.AdapterModelSha256 != want.AdapterModelSha256 || !adapterBaseEqual(got.Base, want.Base) || len(got.Files) != len(want.Files) {
			return fmt.Errorf("entry %q differs from the adapter evidence", got.ID)
		}
		for fileIndex := range got.Files {
			if got.Files[fileIndex].Path != want.Files[fileIndex].Path || got.Files[fileIndex].Sha256 != want.Files[fileIndex].Sha256 || got.Files[fileIndex].Bytes != want.Files[fileIndex].Bytes {
				return fmt.Errorf("entry %q weight pointer %q differs from the adapter evidence", got.ID, got.Files[fileIndex].Path)
			}
		}
	}
	return nil
}

// collectSecretFindings projects secret issues into SecretFinding values for
// the report (path and rule only).
func collectSecretFindings(issues []VerifyIssue) []SecretFinding {
	findings := make([]SecretFinding, 0)
	for _, issue := range issues {
		if issue.Code != "secret" || issue.Path == "" {
			continue
		}
		rule := ""
		if start := strings.Index(issue.Detail, "matches rule \""); start >= 0 {
			rest := issue.Detail[start+len("matches rule \""):]
			if end := strings.Index(rest, "\""); end >= 0 {
				rule = rest[:end]
			}
		}
		findings = append(findings, SecretFinding{Path: issue.Path, Rule: rule})
	}
	return findings
}
