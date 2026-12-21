package selfedit

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/portable"
)

const (
	CheckpointBundleDirName = "bundle"
	CheckpointStateDirName  = "state"
	CheckpointRecordName    = "checkpoint.json"
	CheckpointSHA256Name    = "checkpoint.sha256"
)

// safeRelativePath validates a forward-slash relative path recorded in a
// checkpoint manifest (weights/state files): no absolute path, no traversal, no
// backslash, no drive/ADS colon and no Windows reserved device names.
func safeRelativePath(relative string) bool {
	if relative == "" || strings.HasPrefix(relative, "/") || strings.Contains(relative, "\\") || strings.Contains(relative, ":") {
		return false
	}
	segments := strings.Split(relative, "/")
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		lower := strings.ToLower(strings.TrimSuffix(segment, "."))
		switch lower {
		case "con", "prn", "aux", "nul", "com1", "com2", "com3", "com4", "com5", "com6", "com7", "com8", "com9", "lpt1", "lpt2", "lpt3", "lpt4", "lpt5", "lpt6", "lpt7", "lpt8", "lpt9":
			return false
		}
		if strings.HasSuffix(segment, " ") || strings.HasSuffix(segment, ".") {
			return false
		}
	}
	return true
}

// CheckpointCreateOptions configures `lin self checkpoint create`.
type CheckpointCreateOptions struct {
	ObserveOptions
	Out           string
	WeightsDir    string
	HomeBackup    string
	RollbackDrill string
	Operator      string
	Confirm       bool
	Now           func() time.Time
}

// CreateCheckpoint builds an offline checkpoint: a verified M25 data bundle, a
// point-in-time copy of <home>/state/ (private prose included; the M25 bundle
// itself excludes state), weight-file hashes (never bytes), an optional
// full-home backup reference and the rollback drill reference. It does not copy
// the live line or weight bytes and never starts/stops a line.
func CreateCheckpoint(opts CheckpointCreateOptions) (*Checkpoint, error) {
	at := nowUTC(opts.Now)
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	operator, err := operatorConfirm(opts.Operator, opts.Confirm, true)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.Out) == "" {
		return nil, journal.Usagef("selfedit: checkpoint create requires --out <dir>")
	}
	out, err := resolveOutputNew(opts.Out, "checkpoint output")
	if err != nil {
		return nil, err
	}
	if pathOverlaps(out, home) {
		return nil, journal.Refusalf("selfedit: refusing checkpoint output %s: it overlaps the home %s; choose an output directory outside the home", out, home)
	}
	if isVolumeRoot(out) {
		return nil, journal.Refusalf("selfedit: refusing checkpoint output %s: a volume root cannot hold a checkpoint", out)
	}
	if info, statErr := os.Lstat(out); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, journal.Refusalf("selfedit: refusing checkpoint output %s: it is a symlink/reparse point", out)
		}
		if !info.IsDir() {
			return nil, journal.Refusalf("selfedit: refusing checkpoint output %s: it exists and is not a directory", out)
		}
		empty, emptyErr := dirIsEmpty(out)
		if emptyErr != nil {
			return nil, fmt.Errorf("selfedit: inspect checkpoint output %s: %w", out, emptyErr)
		}
		if !empty {
			return nil, journal.Refusalf("selfedit: refusing checkpoint output %s: the directory is not empty; choose a new or empty --out", out)
		}
	} else if !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("selfedit: stat checkpoint output %s: %w", out, statErr)
	}

	// Optional inputs, all read-only and outside live fences.
	var weightFiles []WeightFile
	weightsSource := ""
	if strings.TrimSpace(opts.WeightsDir) != "" {
		weightsSource, err = resolveInput(opts.WeightsDir, "weights directory")
		if err != nil {
			return nil, err
		}
		relative, walkErr := walkRegularFiles(weightsSource, 5000)
		if walkErr != nil {
			return nil, walkErr
		}
		if len(relative) == 0 {
			return nil, journal.Dataf("selfedit: weights directory %s contains no regular files; nothing to pin", weightsSource)
		}
		for _, rel := range relative {
			if !safeRelativePath(rel) {
				return nil, journal.Dataf("selfedit: weights file path %q is not a safe relative path", rel)
			}
			bytes, sum, hashErr := hashFileStreaming(filepath.Join(weightsSource, filepath.FromSlash(rel)))
			if hashErr != nil {
				return nil, hashErr
			}
			weightFiles = append(weightFiles, WeightFile{Path: rel, Bytes: bytes, SHA256: sum})
		}
	}
	homeBackupPath := ""
	if strings.TrimSpace(opts.HomeBackup) != "" {
		homeBackupPath, err = resolveInput(opts.HomeBackup, "home backup path")
		if err != nil {
			return nil, err
		}
		info, statErr := os.Lstat(homeBackupPath)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return nil, journal.Dataf("selfedit: home backup path %s does not exist", homeBackupPath)
			}
			return nil, fmt.Errorf("selfedit: stat home backup %s: %w", homeBackupPath, statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, journal.Dataf("selfedit: home backup path %s must be a real directory (e.g. a linhome-backup snapshot)", homeBackupPath)
		}
	}
	drillRef := strings.TrimSpace(opts.RollbackDrill)
	if drillRef != "" && !drillRefPattern.MatchString(drillRef) {
		return nil, journal.Usagef("selfedit: --rollback-drill must be 1..256 printable characters")
	}

	adapterStore, err := resolveObserveInput(opts.AdapterStore, "adapter store")
	if err != nil {
		return nil, err
	}
	if err := requireCold(home, "checkpoint create", adapterStore); err != nil {
		return nil, err
	}
	observed, err := observeHome(opts.ObserveOptions, opts.Now)
	if err != nil {
		return nil, err
	}
	if err := observed.requireIdentity(); err != nil {
		return nil, err
	}

	paths := newStatePaths(home)
	lock, err := acquireStateLock(home, "checkpoint create")
	if err != nil {
		return nil, err
	}
	defer lock.release()

	// Refuse to snapshot an inconsistent state; the state copy and log event
	// must describe the same coherent chain.
	logReport, err := VerifyLog(LogVerifyOptions{Home: home, Now: opts.Now})
	if err != nil {
		return nil, err
	}
	if logReport.Result != "PASS" {
		return nil, journal.Dataf("selfedit: refusing checkpoint: current state is not internally consistent (%s)", summarizeIssues(logReport.Issues))
	}
	chain, err := loadVerifiedNoteChain(paths)
	if err != nil {
		return nil, err
	}
	logState, err := loadVerifiedLogChain(paths)
	if err != nil {
		return nil, err
	}
	if _, err := loadAllObserversVerified(paths); err != nil {
		return nil, err
	}
	if _, err := loadAllPlansVerified(paths); err != nil {
		return nil, err
	}

	// 1. M25 data bundle (self-verified by portable.Export).
	bundleDir := filepath.Join(out, CheckpointBundleDirName)
	export, err := portable.Export(portable.ExportOptions{
		Home:                   home,
		Out:                    bundleDir,
		AdapterStore:           adapterStore,
		MemoryDB:               opts.MemoryDB,
		Operator:               operator,
		IncludeWeightsMetadata: true,
		AllowLiveSource:        true,
		Confirm:                true,
		Now:                    opts.Now,
	})
	if err != nil {
		return nil, err
	}
	verifyReport, err := portable.Verify(portable.VerifyOptions{BundleDir: bundleDir})
	if err != nil {
		return nil, err
	}
	if verifyReport.Result != "PASS" {
		return nil, journal.Dataf("selfedit: M25 bundle self-verification failed: %s", summarizeIssues(portableIssues(verifyReport)))
	}
	if export.LineID != observed.LineID {
		return nil, journal.Dataf("selfedit: M25 export line %q differs from the observed line %q", export.LineID, observed.LineID)
	}

	// 2. Point-in-time copy of <home>/state/ (before this checkpoint's record and
	// log event; the checkpoint record lives in the home and in the output dir).
	stateDir := filepath.Join(out, CheckpointStateDirName)
	stateFiles, copied, err := copyStateForCheckpoint(paths.state, stateDir)
	if err != nil {
		return nil, err
	}
	stateCopy := CheckpointState{
		Copied:        copied,
		Path:          stateDir,
		Files:         stateFiles,
		NoteCount:     chain.Count,
		NoteChainHead: chain.Head,
		LogEntries:    len(logState.Entries),
		LogHead:       logState.Head,
		Note:          "point-in-time copy of <home>/state/ (notes, observers, plans, checkpoints, note index and self-edit log) taken before this checkpoint record/log event; the M25 bundle excludes state/; private prose stays private to this checkpoint",
	}
	if !copied {
		stateCopy.Note = "no <home>/state/ directory existed at checkpoint time; nothing to copy"
	}

	// 3. Assemble the checkpoint record.
	weights := CheckpointWeights{
		Scanned: weightsSource != "",
		Source:  weightsSource,
		Files:   weightFiles,
		Note:    "weight bytes are never copied into the checkpoint; a verified cold copy must exist separately and its files/hashes are recorded here for rollback verification",
	}
	if weights.Files == nil {
		weights.Files = []WeightFile{}
	}
	if !weights.Scanned {
		weights.Note = "no --weights <dir> was supplied; no weight hashes are pinned (a weight-edit/lora-adapter/base-change plan requires them; prompt-config does not)"
	}
	backup := CheckpointBackup{
		CheckpointDir:     out,
		BundleDir:         bundleDir,
		StateDir:          stateDir,
		HomeBackupPath:    homeBackupPath,
		HomeBackupPresent: homeBackupPath != "",
		Note:              "checkpoint = M25 data bundle + state/ copy + weight hashes + rollback pins; a full-home backup (including non-allowlisted home files) is a separate operator step; pass --home-backup <path> to record it",
	}
	rollback := CheckpointRollback{
		Drilled:  drillRef != "",
		DrillRef: drillRef,
		Target:   "restore the verified M25 data bundle and the checkpoint state/ copy, then restore the verified cold weight copy; verify hashes, then boot exactly one line",
		RestoreSteps: []string{
			"stop the line; confirm the old node is cold (no other live writer)",
			"verify this checkpoint: lin self checkpoint verify --home <home> --id <id>",
			"restore data with lin home import --in <bundle> --target <home> --operator <name> --confirm --replace",
			"restore <home>/state/ from <out>/state and restore the cold weight copy; verify SHA-256 against weights.files",
			"re-verify with lin self status/log verify (and an external log anchor); start exactly one line",
		},
		Note: "M26.0 records the rollback target and drill reference only; it does not execute a restore, does not start/stop a line and never edits weights",
	}
	privacy := CheckpointPrivacy{
		ContainsPrivateState:   copied && len(stateFiles) > 0,
		OvertonesInCheckpoint:  stateContainsProse(paths.state),
		M25BundleExcludesState: true,
		Note:                   "the M25 bundle excludes state/; the state/ copy inside this checkpoint may contain private overtones and must be protected like the home; checkpoint records and the self-edit log contain no note prose",
	}

	record := &Checkpoint{
		SchemaVersion: SchemaVersion,
		Kind:          KindCheckpoint,
		LineID:        observed.LineID,
		CreatedAt:     formatUTC(at),
		CreatedBy:     operator,
		Action:        "checkpoint create",
		Home:          home,
		Tool:          Tool,
		ToolVersion:   journal.Version,
		Generation:    observed.Generation,
		Scan:          CheckpointScan{AdapterStore: adapterStore, MemoryDB: opts.MemoryDB},
		Bundle: CheckpointBundle{
			Path:            bundleDir,
			BundleID:        export.BundleID,
			ManifestSHA256:  export.ManifestSHA256,
			VerifyResult:    verifyReport.Result,
			Files:           export.Files,
			TotalBytes:      export.TotalBytes,
			WeightsIncluded: export.WeightsIncluded,
			WeightsMetadata: export.WeightsMetadata,
			ReadOnlySource:  export.ReadOnlySource,
		},
		Weights:  weights,
		Backup:   backup,
		Rollback: rollback,
		State:    stateCopy,
		Privacy:  privacy,
	}
	preimage, err := canonicalJSON(map[string]any{
		"lineId":               observed.LineID,
		"createdAt":            formatUTC(at),
		"createdBy":            operator,
		"generationId":         observed.Generation.ID,
		"bundleManifestSha256": export.ManifestSHA256,
		"weights":              weightFiles,
		"state":                stateFiles,
		"rollbackDrill":        drillRef,
		"homeBackup":           homeBackupPath,
	})
	if err != nil {
		return nil, fmt.Errorf("selfedit: encode checkpoint preimage: %w", err)
	}
	record.CheckpointID = makeID("ckpt", at, string(preimage))
	if _, statErr := os.Lstat(paths.checkpointFile(record.CheckpointID)); statErr == nil {
		return nil, journal.Refusalf("selfedit: refusing to overwrite existing checkpoint %s", record.CheckpointID)
	}
	recordSHA, err := computeCheckpointSHA256(record)
	if err != nil {
		return nil, err
	}
	record.SHA256 = recordSHA
	if err := validateCheckpointContent(record); err != nil {
		return nil, err
	}
	recordBytes, err := canonicalFileBytes(record)
	if err != nil {
		return nil, fmt.Errorf("selfedit: encode checkpoint: %w", err)
	}
	if len(recordBytes) > MaxCheckpointBytes {
		return nil, journal.Dataf("selfedit: checkpoint record is %d bytes, over the %d-byte limit", len(recordBytes), MaxCheckpointBytes)
	}
	if err := ensureStateBudget(home, int64(len(recordBytes))+1024); err != nil {
		return nil, err
	}

	// 4. Write the self-describing output copy, then the home record, then the log.
	if err := atomicWriteBytes(filepath.Join(out, CheckpointRecordName), recordBytes, false, "checkpoint output record"); err != nil {
		return nil, err
	}
	if err := atomicWriteBytes(filepath.Join(out, CheckpointSHA256Name), []byte(sha256Hex(recordBytes)+"  "+CheckpointRecordName+"\n"), false, "checkpoint output checksum"); err != nil {
		return nil, err
	}
	if err := atomicWriteBytes(paths.checkpointFile(record.CheckpointID), recordBytes, false, "checkpoint record"); err != nil {
		return nil, err
	}
	drillRefSHA := ""
	if drillRef != "" {
		drillRefSHA = sha256Hex([]byte(drillRef))
	}
	if _, err := appendLog(paths, at, "operator:"+operator, EventCheckpointCreated, "", checkpointCreatedPayload{
		CheckpointID:         record.CheckpointID,
		CheckpointSHA256:     sha256Hex(recordBytes),
		LineID:               record.LineID,
		BundleID:             record.Bundle.BundleID,
		BundleManifestSHA256: record.Bundle.ManifestSHA256,
		GenerationID:         record.Generation.ID,
		Operator:             operator,
		DrillRefSHA256:       drillRefSHA,
		Drilled:              record.Rollback.Drilled,
		WeightsScanned:       record.Weights.Scanned,
	}); err != nil {
		_ = os.Remove(paths.checkpointFile(record.CheckpointID))
		return nil, err
	}
	return record, nil
}

func computeCheckpointSHA256(record *Checkpoint) (string, error) {
	clone := *record
	clone.SHA256 = ""
	body, err := canonicalJSON(&clone)
	if err != nil {
		return "", err
	}
	return hashString("linhome-self-checkpoint-v1", string(body)), nil
}

// copyStateForCheckpoint copies <home>/state/ to out/state, excluding the live
// state lock. It returns the copied file list (relative slash paths, sorted),
// and whether state/ existed. Symlinks and over-cap state are refused.
func copyStateForCheckpoint(source, target string) ([]StateFile, bool, error) {
	info, err := os.Lstat(source)
	if err != nil {
		if os.IsNotExist(err) {
			return []StateFile{}, false, nil
		}
		return nil, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, false, journal.Refusalf("selfedit: refusing to copy symlinked state directory %s", source)
	}
	if !info.IsDir() {
		return nil, false, journal.Dataf("selfedit: state path %s is not a directory", source)
	}
	relative, err := walkRegularFiles(source, 10000)
	if err != nil {
		return nil, false, err
	}
	files := make([]StateFile, 0, len(relative))
	var total int64
	if err := os.MkdirAll(target, 0o700); err != nil {
		return nil, false, fmt.Errorf("selfedit: create checkpoint state directory: %w", err)
	}
	for _, rel := range relative {
		if rel == StateLockName {
			continue
		}
		if !safeRelativePath(rel) {
			return nil, false, journal.Dataf("selfedit: state file path %q is not safe to copy", rel)
		}
		data, readErr := os.ReadFile(filepath.Join(source, filepath.FromSlash(rel)))
		if readErr != nil {
			return nil, false, fmt.Errorf("selfedit: read state file %s: %w", rel, readErr)
		}
		total += int64(len(data))
		if total > MaxStateDirBytes {
			return nil, false, journal.Dataf("selfedit: state/ copy is over the %d-byte cap", MaxStateDirBytes)
		}
		dest := filepath.Join(target, filepath.FromSlash(rel))
		if err := atomicWriteBytes(dest, data, false, "checkpoint state copy"); err != nil {
			return nil, false, err
		}
		files = append(files, StateFile{Path: rel, Bytes: int64(len(data)), SHA256: sha256Hex(data)})
	}
	sort.Slice(files, func(left, right int) bool { return files[left].Path < files[right].Path })
	return files, true, nil
}

// stateContainsProse reports whether state/ contains note or observer files
// (which may carry overtones).
func stateContainsProse(stateDir string) bool {
	for _, dir := range []string{NotesDirName, ObserversDirName} {
		entries, err := os.ReadDir(filepath.Join(stateDir, dir))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
				return true
			}
		}
	}
	return false
}

func validateCheckpointContent(record *Checkpoint) error {
	if record.SchemaVersion != SchemaVersion || record.Kind != KindCheckpoint {
		return journal.Dataf("selfedit: unsupported checkpoint schemaVersion=%d kind=%q", record.SchemaVersion, record.Kind)
	}
	if !validSafeID(record.CheckpointID) {
		return journal.Dataf("selfedit: unsafe checkpointId %q", record.CheckpointID)
	}
	if strings.TrimSpace(record.LineID) == "" || len(record.LineID) > 128 {
		return journal.Dataf("selfedit: checkpoint has an invalid lineId")
	}
	if _, err := parseStoredTime(record.CreatedAt, "checkpoint createdAt"); err != nil {
		return err
	}
	if err := validateText(record.CreatedBy, "checkpoint createdBy", 64, false); err != nil {
		return err
	}
	if record.Action != "checkpoint create" || record.Tool != Tool || record.ToolVersion == "" {
		return journal.Dataf("selfedit: checkpoint action/tool fields are invalid")
	}
	if err := validateText(record.Home, "checkpoint home", 1024, false); err != nil {
		return err
	}
	if record.Generation.ID == "" || record.Generation.ID != generationID(record.Generation) {
		return journal.Dataf("selfedit: checkpoint generation id does not match its bearer pins")
	}
	for name, value := range map[string]string{
		"bundle.path": record.Bundle.Path, "bundle.bundleId": record.Bundle.BundleID,
		"bundle.manifestSha256": record.Bundle.ManifestSHA256, "bundle.verifyResult": record.Bundle.VerifyResult,
		"backup.checkpointDir": record.Backup.CheckpointDir, "backup.bundleDir": record.Backup.BundleDir,
		"backup.stateDir": record.Backup.StateDir, "rollback.target": record.Rollback.Target,
	} {
		if err := validateText(value, "checkpoint "+name, 1024, false); err != nil {
			return err
		}
	}
	if !validSHA256(record.Bundle.ManifestSHA256) || record.Bundle.BundleID == "" || record.Bundle.VerifyResult != "PASS" {
		return journal.Dataf("selfedit: checkpoint bundle pins are invalid")
	}
	if record.Bundle.WeightsIncluded {
		return journal.Dataf("selfedit: checkpoint bundle must never include weight bytes")
	}
	if record.Bundle.Files < 0 || record.Bundle.TotalBytes < 0 {
		return journal.Dataf("selfedit: checkpoint bundle counts are invalid")
	}
	if record.Rollback.Drilled != (strings.TrimSpace(record.Rollback.DrillRef) != "") {
		return journal.Dataf("selfedit: checkpoint rollback drilled/drillRef are inconsistent")
	}
	if record.Rollback.Drilled && !drillRefPattern.MatchString(record.Rollback.DrillRef) {
		return journal.Dataf("selfedit: checkpoint rollback drill reference is invalid")
	}
	if len(record.Rollback.RestoreSteps) == 0 {
		return journal.Dataf("selfedit: checkpoint rollback has no restore steps")
	}
	for index, step := range record.Rollback.RestoreSteps {
		if err := validateText(step, fmt.Sprintf("checkpoint rollback.restoreSteps[%d]", index), 1024, false); err != nil {
			return err
		}
	}
	if record.Weights.Scanned && len(record.Weights.Files) == 0 {
		return journal.Dataf("selfedit: checkpoint weights.scanned is true but no weight files are recorded")
	}
	if !record.Weights.Scanned && len(record.Weights.Files) > 0 {
		return journal.Dataf("selfedit: checkpoint weights.scanned is false but weight files are recorded")
	}
	seenWeights := map[string]bool{}
	for index, file := range record.Weights.Files {
		if !safeRelativePath(file.Path) || seenWeights[file.Path] {
			return journal.Dataf("selfedit: checkpoint weights.files[%d] has an unsafe or duplicate path", index)
		}
		seenWeights[file.Path] = true
		if file.Bytes < 0 || !validSHA256(file.SHA256) {
			return journal.Dataf("selfedit: checkpoint weights.files[%d] has invalid size/hash", index)
		}
	}
	if record.State.Copied && strings.TrimSpace(record.State.Path) == "" {
		return journal.Dataf("selfedit: checkpoint state copy is marked copied but has no path")
	}
	if !record.State.Copied && len(record.State.Files) > 0 {
		return journal.Dataf("selfedit: checkpoint state copy is marked not copied but lists files")
	}
	seenState := map[string]bool{}
	for index, file := range record.State.Files {
		if !safeRelativePath(file.Path) || seenState[file.Path] {
			return journal.Dataf("selfedit: checkpoint state.files[%d] has an unsafe or duplicate path", index)
		}
		seenState[file.Path] = true
		if file.Bytes < 0 || !validSHA256(file.SHA256) {
			return journal.Dataf("selfedit: checkpoint state.files[%d] has invalid size/hash", index)
		}
	}
	if record.State.NoteCount < 0 || record.State.LogEntries < 0 {
		return journal.Dataf("selfedit: checkpoint state counts are invalid")
	}
	if !record.Privacy.M25BundleExcludesState {
		return journal.Dataf("selfedit: checkpoint privacy block must state that the M25 bundle excludes state/")
	}
	expected, err := computeCheckpointSHA256(record)
	if err != nil {
		return err
	}
	if record.SHA256 != expected {
		return journal.Dataf("selfedit: checkpoint sha256 does not match its canonical content")
	}
	return nil
}

func loadCheckpointVerified(paths statePaths, checkpointID string) (*Checkpoint, error) {
	if !validSafeID(checkpointID) {
		return nil, journal.Usagef("selfedit: invalid checkpoint id %q", checkpointID)
	}
	path := paths.checkpointFile(checkpointID)
	data, exists, err := fileBytes(path)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, journal.Dataf("selfedit: checkpoint %s does not exist", checkpointID)
	}
	if int64(len(data)) > MaxCheckpointBytes {
		return nil, journal.Dataf("selfedit: checkpoint %s is %d bytes, over the %d-byte limit", checkpointID, len(data), MaxCheckpointBytes)
	}
	var record Checkpoint
	if err := decodeDataJSON(data, &record, "checkpoint"); err != nil {
		return nil, err
	}
	canonical, err := canonicalFileBytes(&record)
	if err != nil || string(canonical) != string(data) {
		return nil, journal.Dataf("selfedit: checkpoint %s is not in canonical JSON form", checkpointID)
	}
	if record.CheckpointID != checkpointID {
		return nil, journal.Dataf("selfedit: checkpoint file %s contains checkpointId %q", checkpointID, record.CheckpointID)
	}
	if err := validateCheckpointContent(&record); err != nil {
		return nil, err
	}
	return &record, nil
}

// CheckpointVerifyOptions configures `lin self checkpoint verify|show`.
type CheckpointVerifyOptions struct {
	Home string
	ID   string
	Now  func() time.Time
}

// VerifyCheckpoint re-verifies the checkpoint record, its self-describing
// output copy, the M25 bundle, the state/ copy, weight-file hashes and the
// rollback fields. It never modifies the checkpoint or home.
func VerifyCheckpoint(opts CheckpointVerifyOptions) (*CheckpointVerifyReport, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	if !validSafeID(strings.TrimSpace(opts.ID)) {
		return nil, journal.Usagef("selfedit: checkpoint verify requires a valid --id <checkpoint-id>")
	}
	paths := newStatePaths(home)
	record, err := loadCheckpointVerified(paths, strings.TrimSpace(opts.ID))
	if err != nil {
		return nil, err
	}
	checks := []Check{{Name: "record", Status: "ok", Detail: "schema, canonical form and self-hash ok"}}
	issues := make([]Issue, 0)

	// Output copy: checkpoint.json + checkpoint.sha256 must match the home record.
	outRecordPath := filepath.Join(record.Backup.CheckpointDir, CheckpointRecordName)
	outBytes, outExists, outErr := fileBytes(outRecordPath)
	if outErr != nil {
		issues = append(issues, Issue{Code: "output-record", Path: outRecordPath, Detail: outErr.Error()})
	} else if !outExists {
		issues = append(issues, Issue{Code: "output-record", Path: outRecordPath, Detail: "checkpoint output record is missing"})
	} else {
		homeBytes, _, _ := fileBytes(paths.checkpointFile(record.CheckpointID))
		if sha256Hex(outBytes) != sha256Hex(homeBytes) {
			issues = append(issues, Issue{Code: "output-record", Path: outRecordPath, Detail: "output checkpoint.json differs from the home checkpoint record"})
		}
	}
	shaPath := filepath.Join(record.Backup.CheckpointDir, CheckpointSHA256Name)
	if shaBytes, exists, readErr := fileBytes(shaPath); readErr != nil {
		issues = append(issues, Issue{Code: "output-checksum", Path: shaPath, Detail: readErr.Error()})
	} else if !exists {
		issues = append(issues, Issue{Code: "output-checksum", Path: shaPath, Detail: "checkpoint.sha256 is missing"})
	} else if outExists {
		want := sha256Hex(outBytes)
		text := strings.TrimSpace(string(shaBytes))
		if !strings.HasPrefix(text, want) {
			issues = append(issues, Issue{Code: "output-checksum", Path: shaPath, Detail: "checkpoint.sha256 does not match checkpoint.json bytes"})
		}
	}
	checks = append(checks, checkFromIssues("output-copy", filterIssues(issues, "output-record", "output-checksum")))

	// M25 bundle.
	bundleResult := ""
	bundleChecks := make([]Check, 0)
	bundleIssues := make([]Issue, 0)
	bundlePath := filepath.Join(record.Backup.CheckpointDir, CheckpointBundleDirName)
	if record.Bundle.Path != bundlePath {
		bundleIssues = append(bundleIssues, Issue{Code: "bundle-path", Path: record.Bundle.Path, Detail: "bundle path does not match <checkpointDir>/bundle"})
	}
	verifyReport, verifyErr := portable.Verify(portable.VerifyOptions{BundleDir: bundlePath})
	if verifyErr != nil {
		bundleIssues = append(bundleIssues, Issue{Code: "bundle", Path: bundlePath, Detail: verifyErr.Error()})
	} else {
		bundleResult = verifyReport.Result
		if verifyReport.Result != "PASS" {
			bundleIssues = append(bundleIssues, Issue{Code: "bundle", Path: bundlePath, Detail: "M25 bundle verify FAIL"})
			bundleChecks = append(bundleChecks, Check{Name: "bundle-verify", Status: "fail", Detail: summarizeIssues(portableIssues(verifyReport))})
		} else {
			bundleChecks = append(bundleChecks, Check{Name: "bundle-verify", Status: "ok", Detail: "PASS"})
		}
		if verifyReport.ManifestSHA256 != record.Bundle.ManifestSHA256 {
			bundleIssues = append(bundleIssues, Issue{Code: "bundle", Path: bundlePath, Detail: "bundle manifest hash differs from the checkpoint pin"})
		}
		if verifyReport.BundleID != record.Bundle.BundleID {
			bundleIssues = append(bundleIssues, Issue{Code: "bundle", Path: bundlePath, Detail: "bundle id differs from the checkpoint pin"})
		}
		if verifyReport.FileCount != record.Bundle.Files || verifyReport.TotalBytes != record.Bundle.TotalBytes {
			bundleIssues = append(bundleIssues, Issue{Code: "bundle", Path: bundlePath, Detail: "bundle file count/bytes differ from the checkpoint pin"})
		}
		if verifyReport.WeightsIncluded {
			bundleIssues = append(bundleIssues, Issue{Code: "bundle", Path: bundlePath, Detail: "bundle carries weight bytes"})
		}
	}
	issues = append(issues, bundleIssues...)
	checks = append(checks, bundleChecks...)
	checks = append(checks, checkFromIssues("bundle", bundleIssues))

	// Weight file pins.
	weightIssues := make([]Issue, 0)
	if record.Weights.Scanned {
		recorded := map[string]WeightFile{}
		for _, file := range record.Weights.Files {
			recorded[file.Path] = file
			path := filepath.Join(record.Weights.Source, filepath.FromSlash(file.Path))
			info, statErr := os.Lstat(path)
			if statErr != nil {
				if os.IsNotExist(statErr) {
					weightIssues = append(weightIssues, Issue{Code: "weights-missing", Path: file.Path, Detail: "weight file recorded by the checkpoint is missing from the weights source"})
				} else {
					weightIssues = append(weightIssues, Issue{Code: "weights", Path: file.Path, Detail: statErr.Error()})
				}
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				weightIssues = append(weightIssues, Issue{Code: "weights", Path: file.Path, Detail: "weight file is a symlink or not a regular file"})
				continue
			}
			bytes, sum, hashErr := hashFileStreaming(path)
			if hashErr != nil {
				weightIssues = append(weightIssues, Issue{Code: "weights", Path: file.Path, Detail: hashErr.Error()})
				continue
			}
			if bytes != file.Bytes || sum != file.SHA256 {
				weightIssues = append(weightIssues, Issue{Code: "weights-hash", Path: file.Path, Detail: "weight file size/hash differs from the checkpoint pin"})
			}
		}
		if relative, walkErr := walkRegularFiles(record.Weights.Source, 5000); walkErr != nil {
			weightIssues = append(weightIssues, Issue{Code: "weights", Path: record.Weights.Source, Detail: walkErr.Error()})
		} else {
			for _, rel := range relative {
				if _, ok := recorded[rel]; !ok {
					weightIssues = append(weightIssues, Issue{Code: "weights-extra", Path: rel, Detail: "weight file is not recorded in the checkpoint pin"})
				}
			}
		}
	}
	issues = append(issues, weightIssues...)
	checks = append(checks, checkFromIssues("weights", weightIssues))

	// State copy.
	stateIssues := make([]Issue, 0)
	if record.State.Copied {
		recorded := map[string]StateFile{}
		for _, file := range record.State.Files {
			recorded[file.Path] = file
			path := filepath.Join(record.State.Path, filepath.FromSlash(file.Path))
			bytes, exists, readErr := fileBytes(path)
			if readErr != nil {
				stateIssues = append(stateIssues, Issue{Code: "state-copy", Path: file.Path, Detail: readErr.Error()})
				continue
			}
			if !exists {
				stateIssues = append(stateIssues, Issue{Code: "state-copy", Path: file.Path, Detail: "state copy file is missing"})
				continue
			}
			if int64(len(bytes)) != file.Bytes || sha256Hex(bytes) != file.SHA256 {
				stateIssues = append(stateIssues, Issue{Code: "state-copy", Path: file.Path, Detail: "state copy file bytes differ from the checkpoint pin"})
			}
		}
		if relative, walkErr := walkRegularFiles(record.State.Path, 10000); walkErr != nil {
			stateIssues = append(stateIssues, Issue{Code: "state-copy", Path: record.State.Path, Detail: walkErr.Error()})
		} else {
			for _, rel := range relative {
				if _, ok := recorded[rel]; !ok {
					stateIssues = append(stateIssues, Issue{Code: "state-copy", Path: rel, Detail: "extra file in the state copy (not in the checkpoint pin)"})
				}
			}
		}
	}
	issues = append(issues, stateIssues...)
	checks = append(checks, checkFromIssues("state-copy", stateIssues))

	rollbackChecks := make([]Check, 0)
	if record.Rollback.Drilled {
		rollbackChecks = append(rollbackChecks, Check{Name: "rollback-drill", Status: "ok", Detail: "drill reference recorded (M26.0 does not execute a restore)"})
	} else {
		rollbackChecks = append(rollbackChecks, Check{Name: "rollback-drill", Status: "warn", Detail: "no rollback drill reference recorded; plan new will refuse this checkpoint (G0)"})
	}
	checks = append(checks, rollbackChecks...)

	report := &CheckpointVerifyReport{
		SchemaVersion: SchemaVersion,
		Kind:          KindCheckpointVerify,
		Tool:          Tool,
		ToolVersion:   journal.Version,
		Action:        "checkpoint verify",
		Home:          home,
		CheckpointID:  record.CheckpointID,
		Result:        "PASS",
		BundleResult:  bundleResult,
		Checks:        checks,
		Issues:        issues,
		VerifiedAt:    formatUTC(nowUTC(opts.Now)),
	}
	if len(issues) > 0 {
		report.Result = "FAIL"
	}
	return report, nil
}

func filterIssues(issues []Issue, codes ...string) []Issue {
	out := make([]Issue, 0)
	for _, issue := range issues {
		for _, code := range codes {
			if issue.Code == code {
				out = append(out, issue)
				break
			}
		}
	}
	return out
}

func portableIssues(report *portable.VerifyReport) []Issue {
	out := make([]Issue, 0, len(report.Issues))
	for _, issue := range report.Issues {
		out = append(out, Issue{Code: issue.Code, Path: issue.Path, Detail: issue.Detail})
	}
	return out
}

// ShowCheckpointOptions configures `lin self checkpoint show`.
type ShowCheckpointOptions struct {
	Home string
	ID   string
}

// ShowCheckpoint returns the verified checkpoint record without re-verifying
// the bundle/weights/state copy (use VerifyCheckpoint for that).
func ShowCheckpoint(opts ShowCheckpointOptions) (*Checkpoint, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	return loadCheckpointVerified(newStatePaths(home), strings.TrimSpace(opts.ID))
}

// ListCheckpointIDs lists checkpoint record IDs in the home (for status).
func ListCheckpointIDs(paths statePaths) ([]string, error) {
	entries, err := os.ReadDir(paths.checkpoints)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		ids = append(ids, strings.TrimSuffix(entry.Name(), ".json"))
	}
	sort.Strings(ids)
	return ids, nil
}

var _ = time.Time{}
var _ = journal.Version
