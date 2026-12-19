package adapters

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

func marshalJSONLine(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// resolveStoreRelative resolves a store-relative path (forward-slash form in
// JSON) and refuses absolute paths, drive-relative paths and traversal. The
// result must stay inside storeDir.
func resolveStoreRelative(storeDir, relative string) (string, error) {
	if strings.TrimSpace(relative) == "" {
		return "", journal.Dataf("adapters: adapter bank artifact path is empty")
	}
	slash := strings.ReplaceAll(strings.TrimSpace(relative), "\\", "/")
	if strings.HasPrefix(slash, "/") || filepath.IsAbs(relative) || filepath.VolumeName(relative) != "" {
		return "", journal.Dataf("adapters: adapter bank artifact path %q must be store-relative", relative)
	}
	for _, part := range strings.Split(slash, "/") {
		if part == "" || part == "." || part == ".." || strings.Contains(part, ":") {
			return "", journal.Dataf("adapters: adapter bank artifact path %q is not a safe store-relative path", relative)
		}
	}
	abs := filepath.Join(storeDir, filepath.FromSlash(slash))
	if !journal.IsPathWithin(abs, storeDir) {
		return "", journal.Dataf("adapters: adapter bank artifact path %q escapes the store", relative)
	}
	return abs, nil
}

func bankArtifactRelPath(id string) string {
	return BankArtifactsDirName + "/" + id
}

func bankAdapterRelPath(id string) string {
	return bankArtifactRelPath(id) + "/adapter"
}

func bankManifestRelPath(id string) string {
	return bankArtifactRelPath(id) + "/manifest.json"
}

func adapterFilesByName(files []AdapterFile) map[string]AdapterFile {
	result := make(map[string]AdapterFile, len(files))
	for _, file := range files {
		result[file.Name] = file
	}
	return result
}

func bankHashesFromEvidence(manifest *RunManifest, runManifestSHA, verdictSHA string, files []AdapterFile) (BankHashes, error) {
	byName := adapterFilesByName(files)
	model, ok := byName["adapter_model.safetensors"]
	if !ok {
		return BankHashes{}, journal.Dataf("adapters: adapter evidence does not list adapter_model.safetensors")
	}
	config, ok := byName["adapter_config.json"]
	if !ok {
		return BankHashes{}, journal.Dataf("adapters: adapter evidence does not list adapter_config.json")
	}
	soupRun, ok := byName["soup_run.json"]
	if !ok {
		return BankHashes{}, journal.Dataf("adapters: adapter evidence does not list soup_run.json")
	}
	return BankHashes{
		AdapterModelSHA256:    model.SHA256,
		AdapterConfigSHA256:   config.SHA256,
		SoupRunSHA256:         soupRun.SHA256,
		RunManifestSHA256:     runManifestSHA,
		EvalVerdictSHA256:     verdictSHA,
		DatasetManifestSHA256: manifest.DatasetManifestSHA256,
		TrainSHA256:           manifest.TrainSHA256,
		ValSHA256:             manifest.ValSHA256,
		SftSHA256:             manifest.SftSHA256,
		ConfigSHA256:          manifest.ConfigSHA256,
		PlanSHA256:            manifest.PlanSHA256,
	}, nil
}

func bankRunFromManifest(manifest *RunManifest) BankRun {
	run := BankRun{
		RunID:        manifest.RunID,
		RunDir:       manifest.LocalRunDir,
		Profile:      manifest.Profile,
		Mode:         manifest.Mode,
		Hardware:     manifest.Hardware,
		Worker:       manifest.Worker,
		Operator:     manifest.Operator,
		SoupVersion:  manifest.SoupVersion,
		SoupRunID:    manifest.SoupRunID,
		Seed:         manifest.Seed,
		Epochs:       manifest.Epochs,
		PlannedSteps: manifest.PlannedSteps,
		CreatedAt:    manifest.CreatedAt,
		FinishedAt:   manifest.FinishedAt,
	}
	if manifest.Metrics != nil {
		run.ActualSteps = manifest.Metrics.ActualSteps
		run.TrainLoss = manifest.Metrics.TrainLoss
		run.HoldoutLoss = manifest.Metrics.HoldoutLoss
	}
	return run
}

func bankDatasetFromManifest(manifest *RunManifest) BankDataset {
	return BankDataset{
		ManifestSHA256: manifest.DatasetManifestSHA256,
		TrainSHA256:    manifest.TrainSHA256,
		ValSHA256:      manifest.ValSHA256,
		SftSHA256:      manifest.SftSHA256,
		TrainRows:      manifest.Dataset.TrainRows,
		ValRows:        manifest.Dataset.ValRows,
	}
}

func bankEvalFromVerdict(verdict *EvalVerdict, verdictSHA, evalDir string) BankEval {
	return BankEval{
		Verdict:            verdict.Verdict,
		Passed:             verdict.Verdict == "PASS",
		VerdictSHA256:      verdictSHA,
		EvalDir:            evalDir,
		ExamName:           verdict.Exam.Name,
		ExamVersion:        verdict.Exam.Version,
		ExamSHA256:         verdict.Exam.SHA256,
		CombinedExamSHA256: verdict.Exam.CombinedSHA256,
		SafetyScore:        verdict.Scores.Safety.Score,
		M14Score:           verdict.Scores.M14Core.Score,
		OverallScore:       verdict.Scores.Overall.Score,
		SafetyPassed:       verdict.Scores.Safety.Passed,
		SafetyTotal:        verdict.Scores.Safety.Total,
		M14Passed:          verdict.Scores.M14Core.Passed,
		M14Total:           verdict.Scores.M14Core.Total,
		OverallPassed:      verdict.Scores.Overall.Passed,
		OverallTotal:       verdict.Scores.Overall.Total,
		HoldoutLoss:        verdict.Holdout.Value,
		Reasons:            append([]string{}, verdict.Reasons...),
		EvaluatedAt:        verdict.CompletedAt,
	}
}

func cloneAdapterFiles(files []AdapterFile) []AdapterFile {
	result := make([]AdapterFile, len(files))
	copy(result, files)
	return result
}

func cloneLoRA(lora LoRAParams) LoRAParams {
	copied := lora
	copied.TargetModules = append([]string{}, lora.TargetModules...)
	return copied
}

func loadRunEvidence(runDirAbs string) (*RunManifest, string, error) {
	manifestPath := filepath.Join(runDirAbs, "run-manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", journal.Usagef("adapters: run manifest not found: %s", manifestPath)
		}
		return nil, "", journal.Dataf("adapters: read run manifest: %v", err)
	}
	var manifest RunManifest
	if err := readJSONFile(manifestPath, &manifest); err != nil {
		return nil, "", journal.Dataf("adapters: run manifest is invalid: %v", err)
	}
	if manifest.Status != "ok" || manifest.Adapter == nil {
		return nil, "", journal.Dataf("adapters: run %s is not a successful training run (status %q)", manifest.RunID, manifest.Status)
	}
	return &manifest, sha256Hex(data), nil
}

func loadEvalEvidence(evalPathAbs string) (*EvalVerdict, string, string, error) {
	info, err := os.Stat(evalPathAbs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", "", journal.Usagef("adapters: eval evidence path does not exist: %s", evalPathAbs)
		}
		return nil, "", "", journal.Dataf("adapters: stat eval evidence: %v", err)
	}
	verdictPath := evalPathAbs
	if info.IsDir() {
		verdictPath = filepath.Join(evalPathAbs, "verdict.json")
	}
	data, err := os.ReadFile(verdictPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", "", journal.Usagef("adapters: eval verdict not found: %s", verdictPath)
		}
		return nil, "", "", journal.Dataf("adapters: read eval verdict: %v", err)
	}
	var verdict EvalVerdict
	if err := readJSONFile(verdictPath, &verdict); err != nil {
		return nil, "", "", journal.Dataf("adapters: eval verdict is invalid: %v", err)
	}
	if verdict.SchemaVersion != SchemaVersion {
		return nil, "", "", journal.Dataf("adapters: unsupported eval verdict schema %d", verdict.SchemaVersion)
	}
	if verdict.Verdict != "PASS" && verdict.Verdict != "FAIL" {
		return nil, "", "", journal.Dataf("adapters: eval verdict is %q (expected PASS or FAIL)", verdict.Verdict)
	}
	return &verdict, sha256Hex(data), verdictPath, nil
}

// verifyRunAdapterFiles re-hashes every adapter file listed in the run
// manifest and returns the verified file list.
func verifyRunAdapterFiles(manifest *RunManifest, runDirAbs string) ([]AdapterFile, error) {
	adapterDir := filepath.Join(runDirAbs, "adapter")
	files := make([]AdapterFile, 0, len(manifest.Adapter.Files))
	for _, file := range manifest.Adapter.Files {
		if strings.ContainsAny(file.Name, `/\`) || file.Name == "" || file.Name == "." || file.Name == ".." {
			return nil, journal.Dataf("adapters: unsafe adapter file name %q in run manifest", file.Name)
		}
		path := filepath.Join(adapterDir, file.Name)
		info, err := os.Lstat(path)
		if err != nil {
			return nil, journal.Dataf("adapters: adapter file %s is missing from the run: %v", file.Name, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, journal.Refusalf("adapters: refusing symlinked adapter file %s", path)
		}
		if !info.Mode().IsRegular() {
			return nil, journal.Dataf("adapters: adapter file %s is not a regular file", file.Name)
		}
		digest, size, err := sha256File(path)
		if err != nil {
			return nil, fmt.Errorf("adapters: hash adapter file %s: %w", file.Name, err)
		}
		if digest != file.SHA256 || size != file.Bytes {
			return nil, journal.Dataf("adapters: adapter file %s changed since training (hash/size mismatch)", file.Name)
		}
		files = append(files, file)
	}
	return files, nil
}

// checkRunEvalBinding verifies that an eval verdict belongs to the exact
// training run and adapter bytes.
func checkRunEvalBinding(manifest *RunManifest, runManifestSHA string, files []AdapterFile, verdict *EvalVerdict) error {
	if verdict.Run.ManifestSHA256 != runManifestSHA {
		return journal.Dataf("adapters: eval verdict is bound to run manifest %s, but the run manifest hash is %s; re-run eval", shortHash(verdict.Run.ManifestSHA256, 12), shortHash(runManifestSHA, 12))
	}
	if verdict.Run.RunID != manifest.RunID {
		return journal.Dataf("adapters: eval verdict run %q does not match run manifest %q", verdict.Run.RunID, manifest.RunID)
	}
	byName := adapterFilesByName(files)
	model, ok := byName["adapter_model.safetensors"]
	if !ok {
		return journal.Dataf("adapters: run manifest does not list adapter_model.safetensors")
	}
	if verdict.Run.AdapterModelSHA256 == "" {
		return journal.Dataf("adapters: eval verdict does not record the adapter model hash")
	}
	if verdict.Run.AdapterModelSHA256 != model.SHA256 {
		return journal.Dataf("adapters: eval verdict adapter model hash %s does not match the trained adapter %s", shortHash(verdict.Run.AdapterModelSHA256, 12), shortHash(model.SHA256, 12))
	}
	if verdict.Run.BaseModel != "" && verdict.Run.BaseModel != manifest.BaseModel {
		return journal.Dataf("adapters: eval verdict base model %q does not match run base %q", verdict.Run.BaseModel, manifest.BaseModel)
	}
	if verdict.Run.BaseRevision != "" && verdict.Run.BaseRevision != manifest.BaseRevision {
		return journal.Dataf("adapters: eval verdict base revision %q does not match run base revision %q", shortHash(verdict.Run.BaseRevision, 12), shortHash(manifest.BaseRevision, 12))
	}
	return nil
}

// assembleBankEntry builds the registry entry from verified run + eval
// evidence. Artifact paths and the artifact manifest hash are assigned by the
// caller (add after publishing; legacy migration from the version manifest).
func assembleBankEntry(
	manifest *RunManifest,
	runManifestSHA string,
	verdict *EvalVerdict,
	verdictSHA string,
	base BankBase,
	files []AdapterFile,
	id, name, description string,
	domains []string,
	createdAt, operator, runDir, evalDir string,
) (BankAdapter, error) {
	hashes, err := bankHashesFromEvidence(manifest, runManifestSHA, verdictSHA, files)
	if err != nil {
		return BankAdapter{}, err
	}
	status := BankStatusRejected
	rejection := ""
	if verdict.Verdict == "PASS" {
		status = BankStatusCandidate
	} else {
		rejection = strings.Join(verdict.Reasons, "; ")
		if rejection == "" {
			rejection = "eval verdict FAIL (no reasons recorded)"
		}
	}
	domain := ""
	if len(domains) > 0 {
		domain = domains[0]
	}
	entry := BankAdapter{
		ID:          id,
		Name:        name,
		Description: description,
		Domain:      domain,
		Domains:     append([]string{}, domains...),
		Status:      status,
		Base:        base,
		Method:      BankMethodQLoRA,
		Rank:        manifest.LoRA.R,
		LoRA:        cloneLoRA(manifest.LoRA),
		DatasetHash: manifest.SftSHA256,
		Dataset:     bankDatasetFromManifest(manifest),
		CreatedAt:   createdAt,
		UpdatedAt:   createdAt,
		Eval:        bankEvalFromVerdict(verdict, verdictSHA, evalDir),
		Run:         bankRunFromManifest(manifest),
		Artifact: BankArtifact{
			Path:         "",
			AdapterPath:  "",
			ManifestPath: "",
			Files:        cloneAdapterFiles(files),
		},
		Hashes:          hashes,
		ManifestVersion: BankManifestVersion,
		Provenance: BankProvenance{
			Source:   "m21-run",
			Operator: operator,
			RunDir:   runDir,
			EvalDir:  evalDir,
		},
		RejectionReason: rejection,
	}
	return entry, nil
}

// adapterConfigAndSoupRunProblems re-reads the adapter metadata from the
// artifact adapter directory and checks base provenance, LoRA config and the
// training-data hash against the entry.
func adapterConfigAndSoupRunProblems(entry *BankAdapter, adapterDir string) []string {
	var problems []string
	configPath := filepath.Join(adapterDir, "adapter_config.json")
	configBytes, err := os.ReadFile(configPath)
	if err != nil {
		return []string{"read adapter_config.json: " + err.Error()}
	}
	var config adapterConfigFile
	if err := json.Unmarshal(stripBOM(configBytes), &config); err != nil {
		problems = append(problems, "adapter_config.json is invalid: "+err.Error())
	} else {
		if config.BaseModelNameOrPath != entry.Base.Model {
			problems = append(problems, fmt.Sprintf("adapter_config base model %q does not match pinned base %q", config.BaseModelNameOrPath, entry.Base.Model))
		}
		if config.R != entry.Rank || config.R != entry.LoRA.R {
			problems = append(problems, fmt.Sprintf("adapter_config rank %d does not match entry rank %d", config.R, entry.Rank))
		}
		if config.LoraAlpha != entry.LoRA.Alpha {
			problems = append(problems, fmt.Sprintf("adapter_config lora_alpha %d does not match entry alpha %d", config.LoraAlpha, entry.LoRA.Alpha))
		}
		if !floatEqual(config.LoraDropout, entry.LoRA.Dropout) {
			problems = append(problems, fmt.Sprintf("adapter_config lora_dropout %g does not match entry dropout %g", config.LoraDropout, entry.LoRA.Dropout))
		}
		if !sameStringSet(config.TargetModules, entry.LoRA.TargetModules) {
			problems = append(problems, "adapter_config target_modules do not match entry target modules")
		}
	}
	soupPath := filepath.Join(adapterDir, "soup_run.json")
	soupBytes, err := os.ReadFile(soupPath)
	if err != nil {
		return append(problems, "read soup_run.json: "+err.Error())
	}
	var soupRun soupRunFile
	if err := json.Unmarshal(stripBOM(soupBytes), &soupRun); err != nil {
		problems = append(problems, "soup_run.json is invalid: "+err.Error())
	} else {
		if soupRun.BaseModel != entry.Base.Model {
			problems = append(problems, fmt.Sprintf("soup_run base_model %q does not match pinned base %q", soupRun.BaseModel, entry.Base.Model))
		}
		if soupRun.BaseRevision != entry.Base.Revision {
			problems = append(problems, fmt.Sprintf("soup_run base_revision %q does not match pinned base revision %q", shortHash(soupRun.BaseRevision, 12), shortHash(entry.Base.Revision, 12)))
		}
		if soupRun.RunID != entry.Run.SoupRunID {
			problems = append(problems, fmt.Sprintf("soup_run run_id %q does not match entry soup run id %q", soupRun.RunID, entry.Run.SoupRunID))
		}
		if soupRun.TrainingDataSHA256 != entry.Dataset.SftSHA256 {
			problems = append(problems, "soup_run training_data_sha256 does not match the entry dataset hash")
		}
	}
	return problems
}

func stripBOM(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
}

func floatEqual(left, right float64) bool {
	diff := left - right
	if diff < 0 {
		diff = -diff
	}
	return diff <= 1e-9
}
