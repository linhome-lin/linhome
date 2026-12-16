package adapters

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
)

const (
	defaultSSHHost       = "laptop"
	defaultRemoteRoot    = "D:/SoupLab/m21"
	defaultRemoteLabRoot = "D:/SoupLab"
	// DefaultTrainTimeout bounds one training run. The laptop smoke run takes
	// minutes; a 7B Stage 3 run on 48 GB may take hours.
	DefaultTrainTimeout = 6 * time.Hour
)

var runIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{2,63}$`)

// TrainOptions configures `lin adapters train`.
type TrainOptions struct {
	M21Dir        string
	ProfileName   string
	DatasetDir    string
	OutDir        string
	RunID         string
	Worker        string
	DryRun        bool
	Execute       bool
	Confirm       bool
	ConfirmRemote bool
	Operator      string
	SoupBin       string
	SSHHost       string
	RemoteRoot    string
	RemoteLabRoot string
	RemoteSoup    string
	Timeout       time.Duration
	CleanupRemote bool
	Now           func() time.Time
	Remote        RemoteTransport
}

type AdapterFile struct {
	Name     string `json:"name"`
	SHA256   string `json:"sha256"`
	Bytes    int64  `json:"bytes"`
	Required bool   `json:"required"`
}

type AdapterEvidence struct {
	Dir                string        `json:"dir"`
	BaseModel          string        `json:"baseModel"`
	BaseRevision       string        `json:"baseRevision"`
	BaseRevisionSource string        `json:"baseRevisionSource"`
	SoupRunID          string        `json:"soupRunId"`
	TrainingDataSHA256 string        `json:"trainingDataSha256"`
	TargetModules      []string      `json:"targetModules"`
	R                  int           `json:"r"`
	Alpha              int           `json:"alpha"`
	Dropout            float64       `json:"dropout"`
	Files              []AdapterFile `json:"files"`
	Tensors            int           `json:"tensors"`
	Parameters         int64         `json:"parameters"`
	AllZero            bool          `json:"allZero"`
}

type RunMetrics struct {
	TrainLoss           *float64 `json:"trainLoss,omitempty"`
	HoldoutLoss         *float64 `json:"holdoutLoss,omitempty"`
	HoldoutSource       string   `json:"holdoutSource,omitempty"`
	HoldoutValRows      int      `json:"holdoutValRows"`
	ActualSteps         *int     `json:"actualSteps,omitempty"`
	TrainRuntimeSeconds *float64 `json:"trainRuntimeSeconds,omitempty"`
	SoupVRAMPeakGB      *float64 `json:"soupVramPeakGb,omitempty"`
	SoupVRAMTotalGB     *float64 `json:"soupVramTotalGb,omitempty"`
}

// RunManifest records everything needed to reproduce and audit one training
// run: pinned base revision, Soup version, config/data/plan hashes, adapter
// files, holdout loss and environment.
type RunManifest struct {
	SchemaVersion             int               `json:"schemaVersion"`
	Tool                      string            `json:"tool"`
	ToolVersion               string            `json:"toolVersion"`
	CreatedAt                 string            `json:"createdAt"`
	Status                    string            `json:"status"`
	Error                     string            `json:"error,omitempty"`
	RunID                     string            `json:"runId"`
	Profile                   string            `json:"profile"`
	Mode                      string            `json:"mode"`
	Hardware                  string            `json:"hardware"`
	Worker                    string            `json:"worker"`
	Operator                  string            `json:"operator,omitempty"`
	LocalRunDir               string            `json:"localRunDir"`
	RemoteRunDir              string            `json:"remoteRunDir,omitempty"`
	RemoteHost                string            `json:"remoteHost,omitempty"`
	RemoteCleaned             bool              `json:"remoteCleaned,omitempty"`
	BaseModel                 string            `json:"baseModel"`
	BaseRevision              string            `json:"baseRevision,omitempty"`
	BaseRevisionSource        string            `json:"baseRevisionSource,omitempty"`
	SoupVersion               string            `json:"soupVersion,omitempty"`
	SoupVersionExpected       string            `json:"soupVersionExpected"`
	SoupRunID                 string            `json:"soupRunId,omitempty"`
	PlanFile                  string            `json:"planFile"`
	PlanSHA256                string            `json:"planSha256"`
	ConfigFile                string            `json:"configFile"`
	ConfigSHA256              string            `json:"configSha256"`
	DatasetManifestSHA256     string            `json:"datasetManifestSha256"`
	TrainSHA256               string            `json:"trainSha256"`
	ValSHA256                 string            `json:"valSha256"`
	SftSHA256                 string            `json:"sftSha256"`
	TrainingDataSHA256        string            `json:"trainingDataSha256"`
	Seed                      int64             `json:"seed"`
	Epochs                    int               `json:"epochs"`
	SeqLen                    int               `json:"seqLen"`
	BatchSize                 int               `json:"batchSize"`
	GradientAccumulationSteps int               `json:"gradientAccumulationSteps"`
	LearningRate              float64           `json:"learningRate"`
	PlannedSteps              int               `json:"plannedSteps"`
	LoRA                      LoRAParams        `json:"lora"`
	Dataset                   PlanDataset       `json:"dataset"`
	Metrics                   *RunMetrics       `json:"metrics,omitempty"`
	Adapter                   *AdapterEvidence  `json:"adapter,omitempty"`
	Artifacts                 map[string]string `json:"artifacts"`
	Env                       map[string]string `json:"env"`
	StartedAt                 string            `json:"startedAt"`
	FinishedAt                string            `json:"finishedAt,omitempty"`
	ElapsedSeconds            float64           `json:"elapsedSeconds,omitempty"`
	Warnings                  []string          `json:"warnings,omitempty"`
}

// TrainResult is the outcome of a dry-run, a successful run, or a recorded
// failure (Manifest.Status != "ok").
type TrainResult struct {
	Plan           *TrainPlan
	Manifest       *RunManifest
	ManifestPath   string
	ManifestSHA256 string
	RunDir         string
	LogPath        string
	DryRun         bool
	RemoteCleaned  bool
}

func generateRunID(now func() time.Time) string {
	if now == nil {
		now = time.Now
	}
	suffix := make([]byte, 2)
	if _, err := rand.Read(suffix); err != nil {
		suffix = []byte{0x42, 0x21}
	}
	return "run_" + now().UTC().Format("20060102_150405") + "_" + hex.EncodeToString(suffix)
}

func plannedSteps(trainRows, batch, accum, epochs int) int {
	if trainRows <= 0 || batch <= 0 || accum <= 0 || epochs <= 0 {
		return 0
	}
	perEpoch := int(math.Ceil(float64(trainRows) / float64(batch*accum)))
	return perEpoch * epochs
}

// Train validates the dataset and profile, then either prints/writes the plan
// (dry-run) or runs the pinned Soup config locally or on the laptop worker.
func Train(opts TrainOptions) (*TrainResult, error) {
	if opts.DryRun && opts.Execute {
		return nil, journal.Usagef("adapters: --dry-run and --execute are mutually exclusive")
	}
	if !opts.DryRun && !opts.Execute {
		return nil, journal.Usagef("adapters: specify --dry-run (plan only) or --execute (run training)")
	}
	worker := strings.ToLower(strings.TrimSpace(opts.Worker))
	if worker == "" {
		worker = "local"
	}
	if worker != "local" && worker != "laptop" {
		return nil, journal.Usagef("adapters: --worker must be local or laptop (got %q)", opts.Worker)
	}
	if strings.TrimSpace(opts.OutDir) == "" {
		return nil, journal.Usagef("adapters: --out <run-dir> is required")
	}
	if opts.Execute {
		if !opts.Confirm {
			return nil, journal.Refusalf("adapters: training execution requires explicit operator confirmation (--confirm); agents must not run training")
		}
		if worker == "laptop" && !opts.ConfirmRemote {
			return nil, journal.Refusalf("adapters: training on the laptop requires --confirm-remote in addition to --confirm")
		}
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTrainTimeout
	}

	assetsDir, err := FindAssetsDir(opts.M21Dir)
	if err != nil {
		return nil, err
	}
	profiles, err := LoadProfiles(assetsDir)
	if err != nil {
		return nil, err
	}
	profileName := strings.TrimSpace(opts.ProfileName)
	if profileName == "" {
		profileName = profiles.DefaultProfile
	}
	profile, ok := profiles.Profiles[profileName]
	if !ok {
		names := make([]string, 0, len(profiles.Profiles))
		for name := range profiles.Profiles {
			names = append(names, name)
		}
		sort.Strings(names)
		return nil, journal.Usagef("adapters: unknown profile %q (available: %s)", profileName, strings.Join(names, ", "))
	}

	outAbs, err := fenceWrite(opts.OutDir, "run directory")
	if err != nil {
		return nil, err
	}
	datasetAbs, err := fenceRead(opts.DatasetDir, "dataset directory")
	if err != nil {
		return nil, err
	}
	if journal.IsPathWithin(outAbs, datasetAbs) || journal.IsPathWithin(datasetAbs, outAbs) {
		return nil, journal.Usagef("adapters: run directory %s and dataset directory %s must not overlap", outAbs, datasetAbs)
	}
	dataset, datasetManifestSHA, err := LoadDataset(opts.DatasetDir)
	if err != nil {
		return nil, err
	}

	runID := strings.TrimSpace(opts.RunID)
	if runID == "" {
		runID = generateRunID(opts.Now)
	}
	if !runIDPattern.MatchString(runID) {
		return nil, journal.Usagef("adapters: --run-id must match [A-Za-z0-9][A-Za-z0-9._-]{2,63} (got %q)", opts.RunID)
	}

	var (
		remoteRunDir string
		sshHost      string
		remoteRoot   string
		remoteLab    string
		remoteSoup   string
		remoteScript string
	)
	if worker == "laptop" {
		sshHost = strings.TrimSpace(opts.SSHHost)
		if sshHost == "" {
			sshHost = defaultSSHHost
		}
		if strings.ContainsAny(sshHost, " \t\r\n'\"") {
			return nil, journal.Usagef("adapters: --ssh-host must be a bare host alias (got %q)", sshHost)
		}
		remoteRoot = strings.TrimRight(strings.TrimSpace(opts.RemoteRoot), "/\\")
		if remoteRoot == "" {
			remoteRoot = defaultRemoteRoot
		}
		remoteRoot = slashPath(remoteRoot)
		if err := validateRemotePath(remoteRoot, "--remote-root"); err != nil {
			return nil, err
		}
		remoteLab = strings.TrimRight(strings.TrimSpace(opts.RemoteLabRoot), "/\\")
		if remoteLab == "" {
			remoteLab = defaultRemoteLabRoot
		}
		remoteLab = slashPath(remoteLab)
		if err := validateRemotePath(remoteLab, "--remote-lab-root"); err != nil {
			return nil, err
		}
		remoteSoup = strings.TrimSpace(opts.RemoteSoup)
		if remoteSoup == "" {
			remoteSoup = remoteLab + "/venv/Scripts/soup.exe"
		}
		remoteSoup = slashPath(remoteSoup)
		if err := validateRemotePath(remoteSoup, "--remote-soup"); err != nil {
			return nil, err
		}
		remoteRunDir = remoteRoot + "/runs/" + runID
		if err := validateRemotePath(remoteRunDir, "remote run directory"); err != nil {
			return nil, err
		}
		remoteScript = remoteRunDir + "/remote-train.ps1"
	}
	targetDir := outAbs
	if worker == "laptop" {
		targetDir = remoteRunDir
	}
	targetDirSlash := slashPath(targetDir)
	configYAML := RenderConfig(profileName, profile, targetDir, FormatValSplit(dataset.Split.SoupValSplit))
	configSHA := sha256Hex([]byte(configYAML))
	plan := buildTrainPlan(profileName, profile, dataset, datasetManifestSHA, datasetAbs, runID, worker, targetDirSlash, outAbs, remoteRunDir, sshHost, remoteScript, configYAML, configSHA, opts)
	if opts.DryRun {
		return &TrainResult{Plan: plan, RunDir: outAbs, DryRun: true}, nil
	}

	if err := requireAbsent(outAbs, "run directory"); err != nil {
		return nil, err
	}
	soupBin := strings.TrimSpace(opts.SoupBin)
	if soupBin == "" {
		soupBin = strings.TrimSpace(os.Getenv("SOUP_BIN"))
	}
	if soupBin == "" {
		soupBin = "soup"
	}
	startedAt := nowUTC(opts.Now)
	started := time.Now()
	manifest := &RunManifest{
		SchemaVersion:             SchemaVersion,
		Tool:                      "lin adapters train",
		ToolVersion:               ToolVersion,
		CreatedAt:                 startedAt,
		Status:                    "running",
		RunID:                     runID,
		Profile:                   profileName,
		Mode:                      profile.Mode,
		Hardware:                  profile.Hardware,
		Worker:                    worker,
		Operator:                  strings.TrimSpace(opts.Operator),
		LocalRunDir:               outAbs,
		RemoteRunDir:              remoteRunDir,
		RemoteHost:                sshHost,
		BaseModel:                 profile.BaseModel,
		SoupVersionExpected:       profile.SoupVersion,
		PlanFile:                  "plan.json",
		PlanSHA256:                "",
		ConfigFile:                "config.yaml",
		ConfigSHA256:              configSHA,
		DatasetManifestSHA256:     datasetManifestSHA,
		TrainSHA256:               dataset.Outputs["train"].SHA256,
		ValSHA256:                 dataset.Outputs["val"].SHA256,
		SftSHA256:                 dataset.Outputs["sft"].SHA256,
		TrainingDataSHA256:        dataset.Outputs["sft"].SHA256,
		Seed:                      profile.Seed,
		Epochs:                    profile.Epochs,
		SeqLen:                    profile.MaxLength,
		BatchSize:                 profile.BatchSize,
		GradientAccumulationSteps: profile.GradientAccumulationSteps,
		LearningRate:              profile.LearningRate,
		PlannedSteps:              plan.PlannedSteps,
		LoRA:                      plan.LoRA,
		Dataset:                   plan.Dataset,
		Artifacts:                 map[string]string{"plan": "plan.json", "config": "config.yaml", "trainLog": "train.log"},
		Env:                       collectEnv(worker, soupBin, remoteLab, remoteSoup, profile),
		StartedAt:                 startedAt,
		Warnings:                  plan.Warnings,
	}
	result := &TrainResult{Plan: plan, RunDir: outAbs, LogPath: filepath.Join(outAbs, "train.log")}
	finish := func(status string, runErr error) (*TrainResult, error) {
		manifest.Status = status
		if runErr != nil {
			manifest.Error = runErr.Error()
		}
		manifest.FinishedAt = nowUTC(opts.Now)
		manifest.ElapsedSeconds = math.Round(time.Since(started).Seconds()*100) / 100
		manifestPath := filepath.Join(outAbs, "run-manifest.json")
		if err := writeJSONFile(manifestPath, manifest); err != nil {
			return result, fmt.Errorf("write run manifest: %w", err)
		}
		digest, _, err := sha256File(manifestPath)
		if err != nil {
			return result, err
		}
		result.Manifest = manifest
		result.ManifestPath = manifestPath
		result.ManifestSHA256 = digest
		return result, runErr
	}

	if err := os.MkdirAll(filepath.Join(outAbs, "data"), 0o755); err != nil {
		return finish("failed", fmt.Errorf("create run directory: %w", err))
	}
	if err := os.MkdirAll(filepath.Join(outAbs, "dataset"), 0o755); err != nil {
		return finish("failed", fmt.Errorf("create dataset snapshot directory: %w", err))
	}
	planBytes, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return finish("failed", fmt.Errorf("marshal plan: %w", err))
	}
	planBytes = append(planBytes, '\n')
	if err := os.WriteFile(filepath.Join(outAbs, "plan.json"), planBytes, 0o644); err != nil {
		return finish("failed", fmt.Errorf("write plan.json: %w", err))
	}
	manifest.PlanSHA256 = sha256Hex(planBytes)
	if err := os.WriteFile(filepath.Join(outAbs, "config.yaml"), []byte(configYAML), 0o644); err != nil {
		return finish("failed", fmt.Errorf("write config.yaml: %w", err))
	}
	for _, item := range []struct{ src, dst string }{
		{filepath.Join(datasetAbs, "sft.jsonl"), filepath.Join(outAbs, "data", "sft.jsonl")},
		{filepath.Join(datasetAbs, "train.jsonl"), filepath.Join(outAbs, "dataset", "train.jsonl")},
		{filepath.Join(datasetAbs, "val.jsonl"), filepath.Join(outAbs, "dataset", "val.jsonl")},
		{filepath.Join(datasetAbs, "manifest.json"), filepath.Join(outAbs, "dataset", "manifest.json")},
	} {
		data, err := os.ReadFile(item.src)
		if err != nil {
			return finish("failed", fmt.Errorf("snapshot dataset file %s: %w", item.src, err))
		}
		if err := os.WriteFile(item.dst, data, 0o644); err != nil {
			return finish("failed", fmt.Errorf("write dataset snapshot %s: %w", item.dst, err))
		}
	}

	var (
		soupVersion     string
		remoteResultDoc *remoteResult
	)
	if worker == "laptop" {
		scriptBytes, err := os.ReadFile(filepath.Join(assetsDir, "remote", "remote-train.ps1"))
		if err != nil {
			return finish("failed", journal.Dataf("adapters: read remote runner script: %v", err))
		}
		if err := os.WriteFile(filepath.Join(outAbs, "remote-train.ps1"), scriptBytes, 0o644); err != nil {
			return finish("failed", fmt.Errorf("stage remote runner script: %w", err))
		}
		transport := opts.Remote
		if transport == nil {
			transport = &SSHTransport{Host: sshHost}
		}
		remoteTimeout := timeout + 3*time.Minute
		if err := transport.Mkdir(remoteRunDir); err != nil {
			return finish("failed", fmt.Errorf("stage remote run directory: %w", err))
		}
		if err := transport.Mkdir(remoteRunDir + "/data"); err != nil {
			return finish("failed", fmt.Errorf("stage remote data directory: %w", err))
		}
		if err := transport.Put(remoteRunDir, filepath.Join(outAbs, "plan.json"), filepath.Join(outAbs, "config.yaml"), filepath.Join(outAbs, "remote-train.ps1")); err != nil {
			return finish("failed", fmt.Errorf("copy run files to laptop: %w", err))
		}
		if err := transport.Put(remoteRunDir+"/data", filepath.Join(outAbs, "data", "sft.jsonl")); err != nil {
			return finish("failed", fmt.Errorf("copy training data to laptop: %w", err))
		}
		script := "& " + psSingleQuote(winPath(remoteScript)) +
			" -RunDir " + psSingleQuote(winPath(remoteRunDir)) +
			" -LabRoot " + psSingleQuote(winPath(remoteLab)) +
			" -Soup " + psSingleQuote(winPath(remoteSoup)) +
			" -ExpectedVersion " + psSingleQuote(profile.SoupVersion) +
			" -TimeoutSeconds " + strconv.Itoa(int(math.Ceil(timeout.Seconds()))) +
			"; exit $LASTEXITCODE"
		exitCode, sshStdout, sshStderr, runErr := transport.RunPowerShell(script, remoteTimeout)
		_ = os.WriteFile(filepath.Join(outAbs, "remote-ssh.log"), []byte("exitCode="+strconv.Itoa(exitCode)+"\n--- stdout ---\n"+sshStdout+"\n--- stderr ---\n"+sshStderr+"\n"), 0o644)
		if runErr != nil {
			// Do not delete a remote run directory while a remote process may still be writing.
			return finish("remote-error", runErr)
		}
		fetchBestEffort := func(name string) {
			_ = transport.Get(remoteRunDir, outAbs, name)
		}
		fetchBestEffort("remote-result.json")
		fetchBestEffort("train.log")
		fetchBestEffort("version.txt")
		fetchBestEffort("doctor.txt")
		resultPath := filepath.Join(outAbs, "remote-result.json")
		if data, err := os.ReadFile(resultPath); err == nil {
			var doc remoteResult
			if json.Unmarshal(data, &doc) == nil {
				remoteResultDoc = &doc
			}
		}
		status := "remote-error"
		exit := exitCode
		errText := ""
		if remoteResultDoc != nil {
			status = remoteResultDoc.Status
			exit = remoteResultDoc.ExitCode
			errText = remoteResultDoc.Error
			soupVersion = firstLine(remoteResultDoc.SoupVersion)
		}
		if status == "ok" && exit == 0 {
			if err := transport.Get(remoteRunDir, outAbs, "adapter/adapter_config.json", "adapter/adapter_model.safetensors", "adapter/soup_run.json"); err != nil {
				return finish("failed", journal.Dataf("adapters: fetch adapter from laptop: %v", err))
			}
			for _, optional := range []string{"adapter/chat_template.jinja", "adapter/tokenizer.json", "adapter/tokenizer_config.json"} {
				_ = transport.Get(remoteRunDir, outAbs, optional)
			}
		}
		if opts.CleanupRemote {
			if err := transport.Remove(remoteRunDir); err != nil {
				manifest.Warnings = append(manifest.Warnings, "remote cleanup failed: "+err.Error())
			} else {
				manifest.RemoteCleaned = true
			}
		}
		if status != "ok" || exit != 0 {
			failure := remoteFailure(status, exit, errText, remoteResultDoc)
			if status == "version-mismatch" {
				manifest.SoupVersion = soupVersion
			}
			return finish("failed", failure)
		}
		manifest.Artifacts["remoteResult"] = "remote-result.json"
		manifest.Artifacts["version"] = "version.txt"
		manifest.Artifacts["doctor"] = "doctor.txt"
	} else {
		env := mergedEnv(localSoupEnv())
		versionLog := filepath.Join(outAbs, "version.txt")
		code, _, err := runProcess(soupBin, []string{"--version"}, outAbs, env, versionLog, 30*time.Second)
		if err != nil {
			return finish("failed", fmt.Errorf("run soup --version: %w", err))
		}
		manifest.Artifacts["version"] = "version.txt"
		versionBytes, _ := os.ReadFile(versionLog)
		soupVersion = firstLine(string(versionBytes))
		manifest.SoupVersion = soupVersion
		if code != 0 || !strings.Contains(soupVersion, "v"+profile.SoupVersion) {
			return finish("failed", journal.Refusalf("adapters: soup version mismatch: want v%s, got %q (pin Soup %s or update the profile deliberately)", profile.SoupVersion, oneLine(soupVersion), profile.SoupVersion))
		}
		doctorLog := filepath.Join(outAbs, "doctor.txt")
		doctorCode, doctorTimedOut, err := runProcess(soupBin, []string{"doctor"}, outAbs, env, doctorLog, 2*time.Minute)
		if err != nil {
			return finish("failed", fmt.Errorf("run soup doctor: %w", err))
		}
		manifest.Artifacts["doctor"] = "doctor.txt"
		if doctorTimedOut || doctorCode != 0 {
			return finish("failed", journal.Dataf("adapters: soup doctor failed (exit %d, timedOut=%t); see %s", doctorCode, doctorTimedOut, doctorLog))
		}
		trainCode, timedOut, err := runProcess(soupBin, append([]string{}, plan.SoupTrainArgs...), outAbs, env, filepath.Join(outAbs, "train.log"), timeout)
		if err != nil {
			return finish("failed", fmt.Errorf("run soup train: %w", err))
		}
		if timedOut {
			return finish("timeout", fmt.Errorf("training exceeded timeout %s; process tree killed", timeout))
		}
		if trainCode != 0 {
			return finish("failed", fmt.Errorf("soup train exited with code %d; see %s", trainCode, filepath.Join(outAbs, "train.log")))
		}
	}

	adapter, err := verifyAdapter(outAbs, profile, dataset)
	if err != nil {
		return finish("failed", err)
	}
	manifest.Adapter = adapter
	manifest.BaseRevision = adapter.BaseRevision
	manifest.BaseRevisionSource = adapter.BaseRevisionSource
	manifest.SoupRunID = adapter.SoupRunID
	if soupVersion == "" {
		if data, readErr := os.ReadFile(filepath.Join(outAbs, "version.txt")); readErr == nil {
			soupVersion = firstLine(string(data))
		}
	}
	manifest.SoupVersion = soupVersion
	if !strings.Contains(soupVersion, "v"+profile.SoupVersion) {
		return finish("failed", journal.Refusalf("adapters: soup version mismatch: want v%s, got %q", profile.SoupVersion, oneLine(soupVersion)))
	}
	logBytes, err := os.ReadFile(filepath.Join(outAbs, "train.log"))
	if err != nil {
		return finish("failed", fmt.Errorf("read train log: %w", err))
	}
	metrics := parseTrainLog(string(logBytes))
	metrics.HoldoutValRows = dataset.Counts.Val
	if dataset.Counts.Val > 0 {
		if metrics.HoldoutLoss == nil {
			manifest.Warnings = append(manifest.Warnings, "no eval_loss/Val loss found in the train log although the dataset has holdout rows; the exam holdout gate will fail closed")
		} else {
			metrics.HoldoutSource = "train-log:eval_loss"
		}
	}
	manifest.Metrics = metrics
	manifest.Status = "ok"
	if remoteResultDoc != nil && remoteResultDoc.DoctorExit != 0 && worker == "laptop" {
		manifest.Warnings = append(manifest.Warnings, fmt.Sprintf("remote doctor exit %d", remoteResultDoc.DoctorExit))
	}
	return finish("ok", nil)
}

func buildTrainPlan(profileName string, profile Profile, dataset *DatasetManifest, datasetManifestSHA, datasetAbs, runID, worker, targetDirSlash, outAbs, remoteRunDir, sshHost, remoteScript, configYAML, configSHA string, opts TrainOptions) *TrainPlan {
	adapterDir := targetDirSlash + "/adapter"
	soupArgs := []string{"train", "--config", targetDirSlash + "/config.yaml", "--yes"}
	warnings := make([]string, 0, 3)
	if worker == "laptop" && strings.Contains(profile.Hardware, "48 GB") {
		warnings = append(warnings, "profile is sized for 48 GB; the laptop worker is intended for the low-VRAM/smoke profiles")
	}
	if dataset.Counts.Val == 0 {
		warnings = append(warnings, "dataset has no holdout rows; the exam's holdout-loss gate will fail closed")
	}
	plan := &TrainPlan{
		SchemaVersion:             SchemaVersion,
		Tool:                      "lin adapters train",
		ToolVersion:               ToolVersion,
		CreatedAt:                 nowUTC(opts.Now),
		RunID:                     runID,
		Profile:                   profileName,
		ProfileDescription:        profile.Description,
		Mode:                      profile.Mode,
		Hardware:                  profile.Hardware,
		Worker:                    worker,
		BaseModel:                 profile.BaseModel,
		SoupVersion:               profile.SoupVersion,
		SoupTrainArgs:             soupArgs,
		LoRA:                      LoRAParams{R: profile.Lora.R, Alpha: profile.Lora.Alpha, Dropout: profile.Lora.Dropout, TargetModules: append([]string{}, profile.Lora.TargetModules...)},
		Quantization:              profile.Quantization,
		GradientCheckpointing:     profile.GradientCheckpointing,
		Optimizer:                 profile.Optimizer,
		SeqLen:                    profile.MaxLength,
		BatchSize:                 profile.BatchSize,
		GradientAccumulationSteps: profile.GradientAccumulationSteps,
		Epochs:                    profile.Epochs,
		LearningRate:              profile.LearningRate,
		Seed:                      profile.Seed,
		PlannedSteps:              plannedSteps(dataset.Counts.Train, profile.BatchSize, profile.GradientAccumulationSteps, profile.Epochs),
		PlannedStepsNote:          "ceil(trainRows / (batch * gradAccum)) * epochs; Soup reports the actual step count",
		Dataset: PlanDataset{
			Dir:            datasetAbs,
			ManifestSHA256: datasetManifestSHA,
			TrainFile:      "train.jsonl",
			ValFile:        "val.jsonl",
			SftFile:        "sft.jsonl",
			TrainRows:      dataset.Counts.Train,
			ValRows:        dataset.Counts.Val,
			TrainSHA256:    dataset.Outputs["train"].SHA256,
			ValSHA256:      dataset.Outputs["val"].SHA256,
			SftSHA256:      dataset.Outputs["sft"].SHA256,
			SoupValSplit:   dataset.Split.SoupValSplit,
		},
		ConfigFile:   "config.yaml",
		ConfigSHA256: configSHA,
		ConfigYAML:   configYAML,
		RunDir:       targetDirSlash,
		OutputDir:    adapterDir,
		LocalRunDir:  outAbs,
		RemoteRunDir: remoteRunDir,
		RemoteHost:   sshHost,
		RemoteScript: remoteScript,
		Warnings:     warnings,
	}
	return plan
}

func remoteFailure(status string, exit int, errText string, doc *remoteResult) error {
	detail := strings.TrimSpace(errText)
	if doc != nil && detail == "" {
		detail = fmt.Sprintf("remote status %s, exit %d", doc.Status, doc.ExitCode)
	}
	switch status {
	case "version-mismatch":
		return journal.Refusalf("adapters: laptop worker refused the run: %s", detail)
	case "doctor-failed":
		return journal.Dataf("adapters: laptop worker doctor failed: %s", detail)
	case "missing-soup", "missing-config", "missing-input":
		return journal.Dataf("adapters: laptop worker staging problem: %s", detail)
	case "timeout":
		return fmt.Errorf("adapters: laptop training timed out: %s", detail)
	default:
		if detail == "" {
			detail = fmt.Sprintf("remote exit %d", exit)
		}
		return fmt.Errorf("adapters: laptop training failed: %s", detail)
	}
}

func localSoupEnv() map[string]string {
	overrides := map[string]string{
		"SOUP_TELEMETRY":           "0",
		"SOUP_NO_AUDIT_LOG":        "1",
		"DO_NOT_TRACK":             "1",
		"HF_HUB_DISABLE_TELEMETRY": "1",
		"WANDB_MODE":               "disabled",
		"NO_COLOR":                 "1",
		"PYTHONUTF8":               "1",
		"PYTHONUNBUFFERED":         "1",
		"TOKENIZERS_PARALLELISM":   "false",
	}
	if runtime.GOOS == "windows" {
		overrides["USE_HUB_KERNELS"] = "0"
	}
	return overrides
}

func mergedEnv(overrides map[string]string) []string {
	values := make(map[string]string)
	original := make(map[string]string)
	for _, entry := range os.Environ() {
		index := strings.IndexByte(entry, '=')
		if index <= 0 {
			continue
		}
		name := entry[:index]
		key := strings.ToUpper(name)
		values[key] = entry[index+1:]
		original[key] = name
	}
	for name, value := range overrides {
		key := strings.ToUpper(name)
		values[key] = value
		original[key] = name
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]string, 0, len(keys))
	for _, key := range keys {
		result = append(result, original[key]+"="+values[key])
	}
	return result
}

func collectEnv(worker, soupBin, remoteLab, remoteSoup string, profile Profile) map[string]string {
	env := map[string]string{
		"goos":                  runtime.GOOS,
		"goarch":                runtime.GOARCH,
		"goVersion":             runtime.Version(),
		"linVersion":            ToolVersion,
		"soupVersionExpected":   profile.SoupVersion,
		"soupTelemetry":         "0",
		"soupNoAuditLog":        "1",
		"doNotTrack":            "1",
		"hfHubDisableTelemetry": "1",
		"wandbMode":             "disabled",
		"noColor":               "1",
		"pythonutf8":            "1",
		"tokenizersParallelism": "false",
	}
	if runtime.GOOS == "windows" {
		env["useHubKernels"] = "0"
	}
	if worker == "laptop" {
		env["worker"] = "laptop"
		env["remoteLabRoot"] = remoteLab
		env["remoteSoup"] = remoteSoup
		env["remoteUserProfile"] = remoteLab + "/home"
		env["remoteHfHome"] = remoteLab + "/hf-cache"
		env["remoteTemp"] = remoteLab + "/tmp"
	} else {
		env["worker"] = "local"
		env["soupBin"] = soupBin
		for _, name := range []string{"HF_HOME", "HUGGINGFACE_HUB_CACHE", "USERPROFILE", "HOME", "TEMP", "TMP", "CUDA_VISIBLE_DEVICES"} {
			if value := strings.TrimSpace(os.Getenv(name)); value != "" {
				env["inherited."+strings.ToLower(name)] = value
			}
		}
	}
	return env
}

// runProcess starts binary with stdout+stderr redirected to logPath. On
// timeout it kills the process tree through local.OSKiller and returns
// exitCode 124 with timedOut=true.
func runProcess(binary string, args []string, dir string, env []string, logPath string, timeout time.Duration) (int, bool, error) {
	logFile, err := os.Create(logPath)
	if err != nil {
		return 0, false, err
	}
	command := exec.Command(binary, args...)
	command.Dir = dir
	command.Env = env
	command.Stdout = logFile
	command.Stderr = logFile
	if err := command.Start(); err != nil {
		logFile.Close()
		return 0, false, err
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- command.Wait() }()
	var timer *time.Timer
	var timerCh <-chan time.Time
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		defer timer.Stop()
		timerCh = timer.C
	}
	select {
	case waitErr := <-waitCh:
		_ = logFile.Close()
		if waitErr != nil {
			var exitErr *exec.ExitError
			if errors.As(waitErr, &exitErr) {
				return exitErr.ExitCode(), false, nil
			}
			return 0, false, waitErr
		}
		return 0, false, nil
	case <-timerCh:
		_ = local.OSKiller{}.KillTree(command.Process.Pid)
		select {
		case <-waitCh:
		case <-time.After(15 * time.Second):
			_ = command.Process.Kill()
			<-waitCh
		}
		_ = logFile.Close()
		return 124, true, nil
	}
}

type soupRunFile struct {
	BaseModel          string `json:"base_model"`
	BaseRevision       string `json:"base_revision"`
	BaseRevisionSource string `json:"base_revision_source"`
	RunID              string `json:"run_id"`
	TrainingDataSHA256 string `json:"training_data_sha256"`
	SchemaVersion      int    `json:"schema_version"`
}

type adapterConfigFile struct {
	BaseModelNameOrPath string   `json:"base_model_name_or_path"`
	R                   int      `json:"r"`
	LoraAlpha           int      `json:"lora_alpha"`
	LoraDropout         float64  `json:"lora_dropout"`
	TargetModules       []string `json:"target_modules"`
}

// verifyAdapter checks the produced adapter against the pinned profile and
// the training data hash, and parses the safetensors artifact so an empty or
// all-zero adapter is rejected.
func verifyAdapter(runDir string, profile Profile, dataset *DatasetManifest) (*AdapterEvidence, error) {
	adapterDir := filepath.Join(runDir, "adapter")
	required := []struct {
		name string
		req  bool
	}{
		{"adapter_config.json", true},
		{"adapter_model.safetensors", true},
		{"soup_run.json", true},
		{"chat_template.jinja", false},
		{"tokenizer.json", false},
		{"tokenizer_config.json", false},
	}
	evidence := &AdapterEvidence{Dir: "adapter"}
	for _, item := range required {
		path := filepath.Join(adapterDir, item.name)
		info, err := os.Lstat(path)
		if err != nil {
			if item.req {
				return nil, journal.Dataf("adapters: adapter artifact %s is missing: %v", item.name, err)
			}
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, journal.Refusalf("adapters: refusing symlinked adapter artifact %s", item.name)
		}
		if !info.Mode().IsRegular() {
			return nil, journal.Dataf("adapters: adapter artifact %s is not a regular file", item.name)
		}
		digest, size, err := sha256File(path)
		if err != nil {
			return nil, fmt.Errorf("hash adapter artifact %s: %w", item.name, err)
		}
		if size == 0 {
			return nil, journal.Dataf("adapters: adapter artifact %s is empty", item.name)
		}
		evidence.Files = append(evidence.Files, AdapterFile{Name: item.name, SHA256: digest, Bytes: size, Required: item.req})
	}
	configBytes, err := os.ReadFile(filepath.Join(adapterDir, "adapter_config.json"))
	if err != nil {
		return nil, journal.Dataf("adapters: read adapter_config.json: %v", err)
	}
	var config adapterConfigFile
	if err := json.Unmarshal(configBytes, &config); err != nil {
		return nil, journal.Dataf("adapters: adapter_config.json is invalid: %v", err)
	}
	if config.BaseModelNameOrPath != profile.BaseModel {
		return nil, journal.Dataf("adapters: adapter base model %q does not match pinned profile base %q", config.BaseModelNameOrPath, profile.BaseModel)
	}
	if config.R != profile.Lora.R || config.LoraAlpha != profile.Lora.Alpha || math.Abs(config.LoraDropout-profile.Lora.Dropout) > 1e-9 {
		return nil, journal.Dataf("adapters: adapter LoRA config (r=%d alpha=%d dropout=%g) does not match pinned profile (r=%d alpha=%d dropout=%g)", config.R, config.LoraAlpha, config.LoraDropout, profile.Lora.R, profile.Lora.Alpha, profile.Lora.Dropout)
	}
	if !sameStringSet(config.TargetModules, profile.Lora.TargetModules) {
		return nil, journal.Dataf("adapters: adapter target_modules %v do not match pinned explicit set %v", config.TargetModules, profile.Lora.TargetModules)
	}
	evidence.TargetModules = append([]string{}, config.TargetModules...)
	evidence.R = config.R
	evidence.Alpha = config.LoraAlpha
	evidence.Dropout = config.LoraDropout

	soupBytes, err := os.ReadFile(filepath.Join(adapterDir, "soup_run.json"))
	if err != nil {
		return nil, journal.Dataf("adapters: read soup_run.json: %v", err)
	}
	var soupRun soupRunFile
	if err := json.Unmarshal(soupBytes, &soupRun); err != nil {
		return nil, journal.Dataf("adapters: soup_run.json is invalid: %v", err)
	}
	if soupRun.BaseModel != profile.BaseModel {
		return nil, journal.Dataf("adapters: soup_run base_model %q does not match pinned base %q", soupRun.BaseModel, profile.BaseModel)
	}
	if strings.TrimSpace(soupRun.BaseRevision) == "" {
		return nil, journal.Dataf("adapters: soup_run.json has no base_revision; cannot pin the base model")
	}
	expectedData := dataset.Outputs["sft"].SHA256
	if soupRun.TrainingDataSHA256 != expectedData {
		return nil, journal.Dataf("adapters: soup_run training_data_sha256 %q does not match sft.jsonl %q", soupRun.TrainingDataSHA256, expectedData)
	}
	if strings.TrimSpace(soupRun.RunID) == "" {
		return nil, journal.Dataf("adapters: soup_run.json has no run_id")
	}
	evidence.BaseModel = soupRun.BaseModel
	evidence.BaseRevision = soupRun.BaseRevision
	evidence.BaseRevisionSource = soupRun.BaseRevisionSource
	evidence.SoupRunID = soupRun.RunID
	evidence.TrainingDataSHA256 = soupRun.TrainingDataSHA256

	tensors, params, allZero, err := inspectSafetensors(filepath.Join(adapterDir, "adapter_model.safetensors"))
	if err != nil {
		return nil, journal.Dataf("adapters: adapter_model.safetensors is not valid safetensors: %v", err)
	}
	if tensors <= 0 || params <= 0 {
		return nil, journal.Dataf("adapters: adapter_model.safetensors has no tensors")
	}
	if allZero {
		return nil, journal.Dataf("adapters: adapter_model.safetensors tensors are all zero; the adapter was not trained")
	}
	evidence.Tensors = tensors
	evidence.Parameters = params
	evidence.AllZero = allZero
	return evidence, nil
}

func sameStringSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	counts := make(map[string]int, len(left))
	for _, item := range left {
		counts[item]++
	}
	for _, item := range right {
		counts[item]--
		if counts[item] < 0 {
			return false
		}
	}
	for _, count := range counts {
		if count != 0 {
			return false
		}
	}
	return true
}

const maxAdapterBytes = 2 << 30

type safetensorsTensor struct {
	Dtype       string  `json:"dtype"`
	Shape       []int64 `json:"shape"`
	DataOffsets []int64 `json:"data_offsets"`
}

// inspectSafetensors parses the tensor header, counts tensors and parameters,
// and reports whether every tensor byte is zero.
func inspectSafetensors(path string) (tensors int, parameters int64, allZero bool, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, 0, false, err
	}
	if info.Size() <= 8 || info.Size() > maxAdapterBytes {
		return 0, 0, false, fmt.Errorf("unexpected safetensors size %d", info.Size())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false, err
	}
	headerLen := int64(data[0]) | int64(data[1])<<8 | int64(data[2])<<16 | int64(data[3])<<24 |
		int64(data[4])<<32 | int64(data[5])<<40 | int64(data[6])<<48 | int64(data[7])<<56
	if headerLen <= 0 || headerLen > int64(len(data))-8 {
		return 0, 0, false, fmt.Errorf("invalid header length %d", headerLen)
	}
	header := data[8 : 8+headerLen]
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(header, &entries); err != nil {
		return 0, 0, false, fmt.Errorf("decode header: %w", err)
	}
	dataStart := 8 + headerLen
	allZero = true
	for name, raw := range entries {
		if name == "__metadata__" {
			continue
		}
		var tensor safetensorsTensor
		if err := json.Unmarshal(raw, &tensor); err != nil {
			return 0, 0, false, fmt.Errorf("decode tensor %q: %w", name, err)
		}
		if len(tensor.DataOffsets) != 2 || tensor.DataOffsets[0] < 0 || tensor.DataOffsets[1] < tensor.DataOffsets[0] {
			return 0, 0, false, fmt.Errorf("tensor %q has invalid data offsets", name)
		}
		start := dataStart + tensor.DataOffsets[0]
		end := dataStart + tensor.DataOffsets[1]
		if end > int64(len(data)) {
			return 0, 0, false, fmt.Errorf("tensor %q data extends past end of file", name)
		}
		count := int64(1)
		for _, dim := range tensor.Shape {
			if dim < 0 {
				return 0, 0, false, fmt.Errorf("tensor %q has negative dimension", name)
			}
			count *= dim
		}
		tensors++
		parameters += count
		for _, value := range data[start:end] {
			if value != 0 {
				allZero = false
				break
			}
		}
	}
	return tensors, parameters, allZero, nil
}

var (
	evalLossPattern  = regexp.MustCompile(`'eval_loss':\s*'([0-9]+(?:\.[0-9]+)?)'`)
	valLossPattern   = regexp.MustCompile(`Val loss:\s*([0-9]+(?:\.[0-9]+)?)`)
	trainLossPattern = regexp.MustCompile(`'train_loss':\s*'([0-9]+(?:\.[0-9]+)?)'`)
	trainRuntimePat  = regexp.MustCompile(`'train_runtime':\s*'([0-9]+(?:\.[0-9]+)?)'`)
	stepPattern      = regexp.MustCompile(`Step:\s*(\d+)/(\d+)`)
	soupVRAMPattern  = regexp.MustCompile(`GPU peak:\s*([0-9]+(?:\.[0-9]+)?)/([0-9]+(?:\.[0-9]+)?)\s*GB`)
)

func lastFloatMatch(pattern *regexp.Regexp, text string) *float64 {
	matches := pattern.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	value, err := strconv.ParseFloat(matches[len(matches)-1][1], 64)
	if err != nil {
		return nil
	}
	return &value
}

func parseTrainLog(text string) *RunMetrics {
	metrics := &RunMetrics{}
	if value := lastFloatMatch(evalLossPattern, text); value != nil {
		metrics.HoldoutLoss = value
	} else if value := lastFloatMatch(valLossPattern, text); value != nil {
		metrics.HoldoutLoss = value
	}
	metrics.TrainLoss = lastFloatMatch(trainLossPattern, text)
	metrics.TrainRuntimeSeconds = lastFloatMatch(trainRuntimePat, text)
	if matches := stepPattern.FindAllStringSubmatch(text, -1); len(matches) > 0 {
		if steps, err := strconv.Atoi(matches[len(matches)-1][1]); err == nil {
			metrics.ActualSteps = &steps
		}
	}
	if matches := soupVRAMPattern.FindAllStringSubmatch(text, -1); len(matches) > 0 {
		last := matches[len(matches)-1]
		if peak, err := strconv.ParseFloat(last[1], 64); err == nil {
			metrics.SoupVRAMPeakGB = &peak
		}
		if total, err := strconv.ParseFloat(last[2], 64); err == nil {
			metrics.SoupVRAMTotalGB = &total
		}
	}
	return metrics
}
