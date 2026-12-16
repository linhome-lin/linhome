package adapters

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

var versionIDPattern = regexp.MustCompile(`^\d{8}-\d{4}$`)

// StoreIndex is the mutable selection state of an adapter store. Version
// directories are immutable; promote/rollback only change Current/Previous
// and append to history.jsonl.
type StoreIndex struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Store         string              `json:"store"`
	UpdatedAt     string              `json:"updatedAt"`
	Current       string              `json:"current"`
	Previous      string              `json:"previous,omitempty"`
	Versions      []StoreIndexVersion `json:"versions"`
}

type StoreIndexVersion struct {
	Version        string `json:"version"`
	CreatedAt      string `json:"createdAt"`
	RunID          string `json:"runId"`
	EvalVerdict    string `json:"evalVerdict"`
	BaseModel      string `json:"baseModel"`
	Operator       string `json:"operator"`
	ManifestSHA256 string `json:"manifestSha256"`
}

// HistoryEvent is one line of the append-only store history.
type HistoryEvent struct {
	At                string `json:"at"`
	Action            string `json:"action"`
	Version           string `json:"version"`
	From              string `json:"from,omitempty"`
	To                string `json:"to,omitempty"`
	Operator          string `json:"operator"`
	RunID             string `json:"runId,omitempty"`
	EvalVerdictSHA256 string `json:"evalVerdictSha256,omitempty"`
}

type StoredAdapter struct {
	BaseModel          string        `json:"baseModel"`
	BaseRevision       string        `json:"baseRevision"`
	BaseRevisionSource string        `json:"baseRevisionSource,omitempty"`
	SoupRunID          string        `json:"soupRunId"`
	LoRA               LoRAParams    `json:"lora"`
	TargetModules      []string      `json:"targetModules"`
	Tensors            int           `json:"tensors"`
	Parameters         int64         `json:"parameters"`
	Files              []AdapterFile `json:"files"`
}

type StoredDataset struct {
	ManifestSHA256 string  `json:"manifestSha256"`
	TrainSHA256    string  `json:"trainSha256"`
	ValSHA256      string  `json:"valSha256"`
	SftSHA256      string  `json:"sftSha256"`
	TrainRows      int     `json:"trainRows"`
	ValRows        int     `json:"valRows"`
	SoupValSplit   float64 `json:"soupValSplit"`
}

type StoredTraining struct {
	Profile             string   `json:"profile"`
	Mode                string   `json:"mode"`
	Worker              string   `json:"worker"`
	SoupVersion         string   `json:"soupVersion"`
	SoupVersionExpected string   `json:"soupVersionExpected"`
	ConfigSHA256        string   `json:"configSha256"`
	PlanSHA256          string   `json:"planSha256"`
	Seed                int64    `json:"seed"`
	Epochs              int      `json:"epochs"`
	SeqLen              int      `json:"seqLen"`
	BatchSize           int      `json:"batchSize"`
	GradAccum           int      `json:"gradientAccumulationSteps"`
	LearningRate        float64  `json:"learningRate"`
	PlannedSteps        int      `json:"plannedSteps"`
	ActualSteps         *int     `json:"actualSteps,omitempty"`
	TrainLoss           *float64 `json:"trainLoss,omitempty"`
	HoldoutLoss         *float64 `json:"holdoutLoss,omitempty"`
	SoupVRAMPeakGB      *float64 `json:"soupVramPeakGb,omitempty"`
}

type StoredEval struct {
	Verdict            string   `json:"verdict"`
	VerdictSHA256      string   `json:"verdictSha256"`
	ExamName           string   `json:"examName"`
	ExamVersion        string   `json:"examVersion"`
	ExamSHA256         string   `json:"examSha256"`
	CombinedExamSHA256 string   `json:"combinedExamSha256"`
	SafetyScore        float64  `json:"safetyScore"`
	M14Score           float64  `json:"m14Score"`
	OverallScore       float64  `json:"overallScore"`
	HoldoutLoss        *float64 `json:"holdoutLoss,omitempty"`
	EvalDir            string   `json:"evalDir"`
}

// StoreVersionManifest is the immutable per-version manifest (adapters/
// YYYYMMDD-HHMM/manifest.json).
type StoreVersionManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	Tool          string            `json:"tool"`
	ToolVersion   string            `json:"toolVersion"`
	Version       string            `json:"version"`
	CreatedAt     string            `json:"createdAt"`
	Operator      string            `json:"operator"`
	Previous      string            `json:"previous,omitempty"`
	Run           EvalRunRef        `json:"run"`
	Adapter       StoredAdapter     `json:"adapter"`
	Dataset       StoredDataset     `json:"dataset"`
	Training      StoredTraining    `json:"training"`
	Eval          StoredEval        `json:"eval"`
	Files         map[string]string `json:"files"`
}

type PromoteOptions struct {
	RunDir    string
	EvalDir   string
	StoreDir  string
	Operator  string
	VersionID string
	Confirm   bool
	Now       func() time.Time
}

type PromoteResult struct {
	Version        string
	VersionDir     string
	Manifest       *StoreVersionManifest
	ManifestSHA256 string
	Index          *StoreIndex
	Previous       string
}

type RollbackOptions struct {
	StoreDir string
	Operator string
	To       string
	Confirm  bool
	Now      func() time.Time
}

type RollbackResult struct {
	From  string
	To    string
	Index *StoreIndex
	Event HistoryEvent
}

// LoadStore reads index.json, fenced against live homes. The bool reports
// whether the store has an index yet.
func LoadStore(storeDir string) (*StoreIndex, bool, error) {
	fenced, err := fenceRead(storeDir, "adapter store")
	if err != nil {
		return nil, false, err
	}
	path := filepath.Join(fenced, "index.json")
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("stat store index: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, false, journal.Refusalf("adapters: refusing symlinked store index %s", path)
	}
	var index StoreIndex
	if err := readJSONFile(path, &index); err != nil {
		return nil, false, journal.Dataf("adapters: adapter store index is invalid: %v", err)
	}
	if index.SchemaVersion != SchemaVersion || index.Store != "linhome-adapter-store" {
		return nil, false, journal.Dataf("adapters: %s is not an M21 adapter store index", path)
	}
	return &index, true, nil
}

func randomSuffix() string {
	buffer := make([]byte, 4)
	if _, err := rand.Read(buffer); err != nil {
		return "0000"
	}
	return hex.EncodeToString(buffer)
}

func defaultVersionID(now func() time.Time) string {
	if now == nil {
		now = time.Now
	}
	return now().UTC().Format("20060102-1504")
}

func copyFileVerified(source, target, expectedSHA string) (AdapterFile, error) {
	data, err := os.ReadFile(source)
	if err != nil {
		return AdapterFile{}, err
	}
	digest := sha256Hex(data)
	if expectedSHA != "" && digest != expectedSHA {
		return AdapterFile{}, fmt.Errorf("hash mismatch while copying %s (got %s, want %s)", filepath.Base(source), digest, expectedSHA)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return AdapterFile{}, err
	}
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return AdapterFile{}, err
	}
	return AdapterFile{Name: filepath.Base(target), SHA256: digest, Bytes: int64(len(data))}, nil
}

func appendHistory(storeDir string, event HistoryEvent) error {
	path := filepath.Join(storeDir, "history.jsonl")
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(append(data, '\n')); err != nil {
		return err
	}
	return file.Sync()
}

func writeIndexAtomic(storeDir string, index *StoreIndex) error {
	return writeJSONAtomic(filepath.Join(storeDir, "index.json"), index)
}

// Promote copies a PASS-verified run's adapter into an immutable version
// directory and selects it as current. It refuses non-PASS verdicts, stale
// evidence, existing versions and live-home stores; it never touches live
// weights or a live Linhome home.
func Promote(opts PromoteOptions) (*PromoteResult, error) {
	operator := strings.TrimSpace(opts.Operator)
	if operator == "" {
		return nil, journal.Usagef("adapters: promote requires --operator <name> (only the operator promotes)")
	}
	if !opts.Confirm {
		return nil, journal.Refusalf("adapters: promote requires explicit operator confirmation (--confirm); agents must not promote")
	}
	if strings.TrimSpace(opts.RunDir) == "" || strings.TrimSpace(opts.EvalDir) == "" || strings.TrimSpace(opts.StoreDir) == "" {
		return nil, journal.Usagef("adapters: promote requires --run, --eval and --store")
	}
	runDir, err := fenceRead(opts.RunDir, "run directory")
	if err != nil {
		return nil, err
	}
	storeDir, err := fenceWrite(opts.StoreDir, "adapter store")
	if err != nil {
		return nil, err
	}
	evalSource, err := fenceRead(opts.EvalDir, "eval evidence")
	if err != nil {
		return nil, err
	}
	evalInfo, err := os.Stat(evalSource)
	if err != nil {
		return nil, journal.Usagef("adapters: eval evidence path does not exist: %v", err)
	}
	verdictPath := evalSource
	if evalInfo.IsDir() {
		verdictPath = filepath.Join(evalSource, "verdict.json")
	}
	manifestBytes, err := os.ReadFile(filepath.Join(runDir, "run-manifest.json"))
	if err != nil {
		return nil, journal.Dataf("adapters: read run manifest: %v", err)
	}
	manifestSHA := sha256Hex(manifestBytes)
	var manifest RunManifest
	if err := readJSONFile(filepath.Join(runDir, "run-manifest.json"), &manifest); err != nil {
		return nil, journal.Dataf("adapters: run manifest is invalid: %v", err)
	}
	if manifest.Status != "ok" || manifest.Adapter == nil {
		return nil, journal.Dataf("adapters: run %s is not a successful training run", manifest.RunID)
	}
	verdictBytes, err := os.ReadFile(verdictPath)
	if err != nil {
		return nil, journal.Usagef("adapters: read eval verdict %s: %v", verdictPath, err)
	}
	var verdict EvalVerdict
	if err := readJSONFile(verdictPath, &verdict); err != nil {
		return nil, journal.Dataf("adapters: eval verdict is invalid: %v", err)
	}
	if verdict.Verdict != "PASS" {
		reasons := strings.Join(verdict.Reasons, "; ")
		if reasons == "" {
			reasons = "no reasons recorded"
		}
		return nil, journal.Refusalf("adapters: refusing to promote: exam verdict is %q (%s)", verdict.Verdict, reasons)
	}
	if verdict.Run.ManifestSHA256 != manifestSHA {
		return nil, journal.Dataf("adapters: eval verdict is bound to run manifest %s, but the run manifest hash is %s; re-run eval", shortHash(verdict.Run.ManifestSHA256, 12), shortHash(manifestSHA, 12))
	}
	if verdict.Run.RunID != manifest.RunID {
		return nil, journal.Dataf("adapters: eval verdict run %q does not match run manifest %q", verdict.Run.RunID, manifest.RunID)
	}
	if verdict.Run.AdapterModelSHA256 == "" {
		return nil, journal.Dataf("adapters: eval verdict does not record the adapter model hash")
	}
	// Re-hash every adapter file in the run dir and match both manifest and verdict.
	runAdapterDir := filepath.Join(runDir, "adapter")
	adapterFiles := make([]AdapterFile, 0, len(manifest.Adapter.Files))
	foundModel := false
	for _, file := range manifest.Adapter.Files {
		digest, size, err := sha256File(filepath.Join(runAdapterDir, file.Name))
		if err != nil {
			return nil, journal.Dataf("adapters: adapter file %s missing from run dir: %v", file.Name, err)
		}
		if digest != file.SHA256 || size != file.Bytes {
			return nil, journal.Dataf("adapters: adapter file %s changed since training (hash/size mismatch)", file.Name)
		}
		if file.Name == "adapter_model.safetensors" {
			if digest != verdict.Run.AdapterModelSHA256 {
				return nil, journal.Dataf("adapters: adapter_model.safetensors hash does not match the eval verdict")
			}
			foundModel = true
		}
		adapterFiles = append(adapterFiles, file)
	}
	if !foundModel {
		return nil, journal.Dataf("adapters: run manifest does not list adapter_model.safetensors")
	}

	version := strings.TrimSpace(opts.VersionID)
	if version == "" {
		version = defaultVersionID(opts.Now)
	}
	if !versionIDPattern.MatchString(version) {
		return nil, journal.Usagef("adapters: --version-id must look like YYYYMMDD-HHMM (got %q)", opts.VersionID)
	}
	versionDir := filepath.Join(storeDir, version)
	if _, err := os.Lstat(versionDir); err == nil {
		return nil, journal.Refusalf("adapters: refusing to overwrite existing adapter version %s", versionDir)
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("stat version dir: %w", err)
	}
	index, indexExists, err := LoadStore(storeDir)
	if err != nil {
		return nil, err
	}
	if !indexExists {
		if entries, readErr := os.ReadDir(storeDir); readErr == nil && len(entries) > 0 {
			return nil, journal.Dataf("adapters: store %s has files but no index.json; refusing to adopt an unknown store", storeDir)
		}
		index = &StoreIndex{SchemaVersion: SchemaVersion, Store: "linhome-adapter-store", Versions: []StoreIndexVersion{}}
	}
	for _, existing := range index.Versions {
		if existing.Version == version {
			return nil, journal.Refusalf("adapters: version %s is already recorded in the store index", version)
		}
	}
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		return nil, fmt.Errorf("create store dir: %w", err)
	}
	tmpDir, err := os.MkdirTemp(storeDir, ".tmp-"+version+"-")
	if err != nil {
		return nil, fmt.Errorf("create temp version dir: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()
	storedFiles := make(map[string]string)
	storedAdapterFiles := make([]AdapterFile, 0, len(adapterFiles))
	for _, file := range adapterFiles {
		if strings.ContainsAny(file.Name, `/\`) {
			return nil, journal.Usagef("adapters: unsafe adapter file name %q", file.Name)
		}
		source := filepath.Join(runAdapterDir, file.Name)
		target := filepath.Join(tmpDir, "adapter", file.Name)
		copied, err := copyFileVerified(source, target, file.SHA256)
		if err != nil {
			return nil, journal.Dataf("adapters: copy adapter file %s: %v", file.Name, err)
		}
		copied.Required = file.Required
		storedAdapterFiles = append(storedAdapterFiles, copied)
		storedFiles["adapter/"+file.Name] = copied.SHA256
	}
	if _, err := copyFileVerified(filepath.Join(runDir, "run-manifest.json"), filepath.Join(tmpDir, "run-manifest.json"), manifestSHA); err != nil {
		return nil, journal.Dataf("adapters: copy run manifest: %v", err)
	}
	storedFiles["run-manifest.json"] = manifestSHA
	verdictSHA := sha256Hex(verdictBytes)
	if _, err := copyFileVerified(verdictPath, filepath.Join(tmpDir, "eval-verdict.json"), verdictSHA); err != nil {
		return nil, journal.Dataf("adapters: copy eval verdict: %v", err)
	}
	storedFiles["eval-verdict.json"] = verdictSHA
	verdictMdPath := filepath.Join(filepath.Dir(verdictPath), "verdict.md")
	if data, readErr := os.ReadFile(verdictMdPath); readErr == nil {
		if err := os.WriteFile(filepath.Join(tmpDir, "eval-verdict.md"), data, 0o644); err == nil {
			storedFiles["eval-verdict.md"] = sha256Hex(data)
		}
	}

	previous := ""
	if indexExists {
		previous = index.Current
	}
	storeManifest := &StoreVersionManifest{
		SchemaVersion: SchemaVersion,
		Tool:          "lin adapters promote",
		ToolVersion:   ToolVersion,
		Version:       version,
		CreatedAt:     nowUTC(opts.Now),
		Operator:      operator,
		Previous:      previous,
		Run:           verdict.Run,
		Adapter: StoredAdapter{
			BaseModel:          manifest.BaseModel,
			BaseRevision:       manifest.BaseRevision,
			BaseRevisionSource: manifest.BaseRevisionSource,
			SoupRunID:          manifest.SoupRunID,
			LoRA:               manifest.LoRA,
			TargetModules:      append([]string{}, manifest.Adapter.TargetModules...),
			Tensors:            manifest.Adapter.Tensors,
			Parameters:         manifest.Adapter.Parameters,
			Files:              storedAdapterFiles,
		},
		Dataset: StoredDataset{
			ManifestSHA256: manifest.DatasetManifestSHA256,
			TrainSHA256:    manifest.TrainSHA256,
			ValSHA256:      manifest.ValSHA256,
			SftSHA256:      manifest.SftSHA256,
			TrainRows:      manifest.Dataset.TrainRows,
			ValRows:        manifest.Dataset.ValRows,
			SoupValSplit:   manifest.Dataset.SoupValSplit,
		},
		Training: StoredTraining{
			Profile:             manifest.Profile,
			Mode:                manifest.Mode,
			Worker:              manifest.Worker,
			SoupVersion:         manifest.SoupVersion,
			SoupVersionExpected: manifest.SoupVersionExpected,
			ConfigSHA256:        manifest.ConfigSHA256,
			PlanSHA256:          manifest.PlanSHA256,
			Seed:                manifest.Seed,
			Epochs:              manifest.Epochs,
			SeqLen:              manifest.SeqLen,
			BatchSize:           manifest.BatchSize,
			GradAccum:           manifest.GradientAccumulationSteps,
			LearningRate:        manifest.LearningRate,
			PlannedSteps:        manifest.PlannedSteps,
		},
		Eval: StoredEval{
			Verdict:            verdict.Verdict,
			VerdictSHA256:      verdictSHA,
			ExamName:           verdict.Exam.Name,
			ExamVersion:        verdict.Exam.Version,
			ExamSHA256:         verdict.Exam.SHA256,
			CombinedExamSHA256: verdict.Exam.CombinedSHA256,
			SafetyScore:        verdict.Scores.Safety.Score,
			M14Score:           verdict.Scores.M14Core.Score,
			OverallScore:       verdict.Scores.Overall.Score,
			HoldoutLoss:        verdict.Holdout.Value,
			EvalDir:            evalSource,
		},
		Files: storedFiles,
	}
	if manifest.Metrics != nil {
		storeManifest.Training.ActualSteps = manifest.Metrics.ActualSteps
		storeManifest.Training.TrainLoss = manifest.Metrics.TrainLoss
		storeManifest.Training.HoldoutLoss = manifest.Metrics.HoldoutLoss
		storeManifest.Training.SoupVRAMPeakGB = manifest.Metrics.SoupVRAMPeakGB
	}
	if err := writeJSONFile(filepath.Join(tmpDir, "manifest.json"), storeManifest); err != nil {
		return nil, fmt.Errorf("write store version manifest: %w", err)
	}
	manifestDigest, _, err := sha256File(filepath.Join(tmpDir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(versionDir); err == nil {
		return nil, journal.Refusalf("adapters: refusing to overwrite existing adapter version %s", versionDir)
	}
	if err := os.Rename(tmpDir, versionDir); err != nil {
		return nil, fmt.Errorf("publish version directory: %w", err)
	}
	cleanup = false
	now := nowUTC(opts.Now)
	index.Current = version
	index.Previous = previous
	index.UpdatedAt = now
	index.Versions = append(index.Versions, StoreIndexVersion{
		Version:        version,
		CreatedAt:      storeManifest.CreatedAt,
		RunID:          manifest.RunID,
		EvalVerdict:    verdict.Verdict,
		BaseModel:      manifest.BaseModel,
		Operator:       operator,
		ManifestSHA256: manifestDigest,
	})
	if err := writeIndexAtomic(storeDir, index); err != nil {
		_ = os.RemoveAll(versionDir)
		return nil, fmt.Errorf("update store index: %w", err)
	}
	event := HistoryEvent{
		At:                now,
		Action:            "promote",
		Version:           version,
		From:              previous,
		To:                version,
		Operator:          operator,
		RunID:             manifest.RunID,
		EvalVerdictSHA256: verdictSHA,
	}
	if err := appendHistory(storeDir, event); err != nil {
		return nil, fmt.Errorf("append store history: %w", err)
	}
	return &PromoteResult{
		Version:        version,
		VersionDir:     versionDir,
		Manifest:       storeManifest,
		ManifestSHA256: manifestDigest,
		Index:          index,
		Previous:       previous,
	}, nil
}

// verifyStoredVersion re-checks a version directory's manifest and adapter
// file hashes.
func verifyStoredVersion(storeDir, version string) (*StoreVersionManifest, error) {
	versionDir := filepath.Join(storeDir, version)
	manifestPath := filepath.Join(versionDir, "manifest.json")
	var manifest StoreVersionManifest
	if err := readJSONFile(manifestPath, &manifest); err != nil {
		return nil, journal.Dataf("adapters: version %s manifest is invalid: %v", version, err)
	}
	if manifest.Version != version {
		return nil, journal.Dataf("adapters: version directory %s holds manifest for %s", version, manifest.Version)
	}
	for _, file := range manifest.Adapter.Files {
		digest, _, err := sha256File(filepath.Join(versionDir, "adapter", file.Name))
		if err != nil {
			return nil, journal.Dataf("adapters: version %s adapter file %s is missing: %v", version, file.Name, err)
		}
		if digest != file.SHA256 {
			return nil, journal.Dataf("adapters: version %s adapter file %s hash mismatch", version, file.Name)
		}
	}
	return &manifest, nil
}

// Rollback selects the previous version (or --to) as current. It never
// deletes or rewrites a version directory; it only changes the selection
// pointer and appends a history event.
func Rollback(opts RollbackOptions) (*RollbackResult, error) {
	operator := strings.TrimSpace(opts.Operator)
	if operator == "" {
		return nil, journal.Usagef("adapters: rollback requires --operator <name>")
	}
	if !opts.Confirm {
		return nil, journal.Refusalf("adapters: rollback requires explicit operator confirmation (--confirm)")
	}
	if strings.TrimSpace(opts.StoreDir) == "" {
		return nil, journal.Usagef("adapters: rollback requires --store <dir>")
	}
	storeDir, err := fenceWrite(opts.StoreDir, "adapter store")
	if err != nil {
		return nil, err
	}
	index, exists, err := LoadStore(storeDir)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, journal.Dataf("adapters: store %s has no promoted versions", storeDir)
	}
	if index.Current == "" {
		return nil, journal.Dataf("adapters: store %s has no current version", storeDir)
	}
	target := strings.TrimSpace(opts.To)
	if target == "" {
		target = index.Previous
	}
	if target == "" {
		return nil, journal.Dataf("adapters: no previous version to roll back to (current is %s); pass --to <version> if an older version exists", index.Current)
	}
	if target == index.Current {
		return nil, journal.Usagef("adapters: rollback target %s is already current", target)
	}
	known := false
	for _, entry := range index.Versions {
		if entry.Version == target {
			known = true
			break
		}
	}
	if !known {
		return nil, journal.Dataf("adapters: version %s is not recorded in the store index", target)
	}
	if _, err := verifyStoredVersion(storeDir, target); err != nil {
		return nil, err
	}
	now := nowUTC(opts.Now)
	from := index.Current
	index.Previous = from
	index.Current = target
	index.UpdatedAt = now
	if err := writeIndexAtomic(storeDir, index); err != nil {
		return nil, fmt.Errorf("update store index: %w", err)
	}
	event := HistoryEvent{At: now, Action: "rollback", Version: target, From: from, To: target, Operator: operator}
	if err := appendHistory(storeDir, event); err != nil {
		return nil, fmt.Errorf("append store history: %w", err)
	}
	return &RollbackResult{From: from, To: target, Index: index, Event: event}, nil
}

// ReadHistory returns the store's history events, oldest first.
func ReadHistory(storeDir string) ([]HistoryEvent, error) {
	fenced, err := fenceRead(storeDir, "adapter store")
	if err != nil {
		return nil, err
	}
	file, err := os.Open(filepath.Join(fenced, "history.jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()
	var events []HistoryEvent
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var event HistoryEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return nil, fmt.Errorf("parse history line: %w", err)
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return events, nil
}
