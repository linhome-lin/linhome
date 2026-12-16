package adapters

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
)

func TestTrainDryRunPlanLocalAndLaptop(t *testing.T) {
	datasetDir, manifest := demoDatasetT(t)
	outLocal := filepath.Join(t.TempDir(), "run-local")
	result, err := Train(TrainOptions{
		M21Dir:      m21DirT(t),
		ProfileName: "qwen25-0.5b-qlora-tiny-smoke",
		DatasetDir:  datasetDir,
		OutDir:      outLocal,
		RunID:       "run_dryrun_0001",
		Worker:      "local",
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	plan := result.Plan
	if plan == nil || !result.DryRun {
		t.Fatalf("dry-run result missing plan")
	}
	if plan.BaseModel != "Qwen/Qwen2.5-0.5B-Instruct" || plan.SeqLen != 256 || plan.BatchSize != 1 || plan.GradientAccumulationSteps != 1 || plan.Epochs != 1 {
		t.Fatalf("plan training shape = %+v", plan)
	}
	if len(plan.LoRA.TargetModules) != 7 || plan.LoRA.R != 8 || plan.LoRA.Alpha != 16 {
		t.Fatalf("plan LoRA = %+v", plan.LoRA)
	}
	for _, module := range requiredTargetModules {
		found := false
		for _, actual := range plan.LoRA.TargetModules {
			if actual == module {
				found = true
			}
		}
		if !found {
			t.Fatalf("plan target modules missing %s: %v", module, plan.LoRA.TargetModules)
		}
	}
	if plan.PlannedSteps != 14 || plan.Dataset.TrainRows != 14 || plan.Dataset.ValRows != 5 {
		t.Fatalf("plan steps/dataset = steps %d train %d val %d", plan.PlannedSteps, plan.Dataset.TrainRows, plan.Dataset.ValRows)
	}
	if plan.Dataset.SoupValSplit != manifest.Split.SoupValSplit {
		t.Fatalf("plan val split = %.17g, want %.17g", plan.Dataset.SoupValSplit, manifest.Split.SoupValSplit)
	}
	if !strings.HasSuffix(plan.OutputDir, "/run-local/adapter") || !strings.Contains(plan.ConfigYAML, "target_modules: [q_proj, k_proj, v_proj, o_proj, gate_proj, up_proj, down_proj]") {
		t.Fatalf("plan output dir/config unexpected: output=%q config:\n%s", plan.OutputDir, plan.ConfigYAML)
	}
	if plan.ConfigSHA256 != sha256Hex([]byte(plan.ConfigYAML)) {
		t.Fatalf("plan config hash mismatch")
	}
	if _, err := os.Stat(outLocal); !os.IsNotExist(err) {
		t.Fatalf("dry-run wrote the run directory %s", outLocal)
	}

	// Laptop dry-run resolves the remote target paths without touching ssh.
	outLaptop := filepath.Join(t.TempDir(), "run-laptop")
	laptopPlan, err := Train(TrainOptions{
		M21Dir:      m21DirT(t),
		ProfileName: "qwen25-7b-qlora-streamed-8gb",
		DatasetDir:  datasetDir,
		OutDir:      outLaptop,
		RunID:       "run_dryrun_0002",
		Worker:      "laptop",
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("laptop dry-run: %v", err)
	}
	if laptopPlan.Plan.RemoteRunDir != "D:/SoupLab/m21/runs/run_dryrun_0002" || laptopPlan.Plan.OutputDir != "D:/SoupLab/m21/runs/run_dryrun_0002/adapter" {
		t.Fatalf("laptop plan remote paths: %+v", laptopPlan.Plan)
	}
	if !strings.Contains(laptopPlan.Plan.ConfigYAML, "train: D:/SoupLab/m21/runs/run_dryrun_0002/data/sft.jsonl") || !strings.Contains(laptopPlan.Plan.ConfigYAML, "stream_layers: true") {
		t.Fatalf("laptop plan config:\n%s", laptopPlan.Plan.ConfigYAML)
	}
	if _, err := os.Stat(outLaptop); !os.IsNotExist(err) {
		t.Fatalf("laptop dry-run wrote the run directory")
	}
}

func TestTrainExecuteLocalWritesVerifiedManifest(t *testing.T) {
	datasetDir, _ := demoDatasetT(t)
	outDir := filepath.Join(t.TempDir(), "run-exec")
	result, err := Train(TrainOptions{
		M21Dir:      m21DirT(t),
		ProfileName: "qwen25-0.5b-qlora-tiny-smoke",
		DatasetDir:  datasetDir,
		OutDir:      outDir,
		RunID:       "run_exec_0001",
		Worker:      "local",
		Execute:     true,
		Confirm:     true,
		Operator:    "dima",
		SoupBin:     testSoupPath,
		Timeout:     2 * time.Minute,
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	manifest := result.Manifest
	if manifest == nil || manifest.Status != "ok" {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.BaseModel != "Qwen/Qwen2.5-0.5B-Instruct" || manifest.BaseRevision == "" || manifest.BaseRevisionSource != "fake_fixture" {
		t.Fatalf("base provenance = %+v", manifest)
	}
	if manifest.SoupVersion != "soup v0.78.1" || manifest.SoupVersionExpected != "0.78.1" || manifest.SoupRunID == "" {
		t.Fatalf("soup provenance = %+v", manifest)
	}
	if manifest.Adapter == nil || manifest.Adapter.Tensors != 1 || manifest.Adapter.Parameters != 64 || manifest.Adapter.AllZero {
		t.Fatalf("adapter evidence = %+v", manifest.Adapter)
	}
	if manifest.Metrics == nil || manifest.Metrics.HoldoutLoss == nil || *manifest.Metrics.HoldoutLoss != 1.25 || manifest.Metrics.HoldoutValRows != 5 {
		t.Fatalf("metrics = %+v", manifest.Metrics)
	}
	if manifest.Metrics.ActualSteps == nil || *manifest.Metrics.ActualSteps != 14 || manifest.PlannedSteps != 14 {
		t.Fatalf("steps: planned=%d actual=%v", manifest.PlannedSteps, manifest.Metrics.ActualSteps)
	}
	// Hashes bind the manifest to actual files.
	if manifest.PlanSHA256 != fileSHA(t, filepath.Join(outDir, "plan.json")) {
		t.Fatalf("plan hash mismatch")
	}
	if manifest.ConfigSHA256 != fileSHA(t, filepath.Join(outDir, "config.yaml")) {
		t.Fatalf("config hash mismatch")
	}
	if manifest.TrainingDataSHA256 != fileSHA(t, filepath.Join(outDir, "data", "sft.jsonl")) {
		t.Fatalf("training data hash mismatch")
	}
	if digest := fileSHA(t, filepath.Join(outDir, "run-manifest.json")); digest != result.ManifestSHA256 {
		t.Fatalf("manifest hash = %s, want %s", result.ManifestSHA256, digest)
	}
	for _, name := range []string{"plan.json", "config.yaml", "train.log", "version.txt", "doctor.txt", "run-manifest.json", filepath.Join("adapter", "adapter_config.json"), filepath.Join("adapter", "adapter_model.safetensors"), filepath.Join("adapter", "soup_run.json"), filepath.Join("dataset", "manifest.json")} {
		if _, err := os.Stat(filepath.Join(outDir, name)); err != nil {
			t.Fatalf("expected artifact %s: %v", name, err)
		}
	}
	if len(manifest.Adapter.Files) != 6 {
		t.Fatalf("adapter files = %d, want 6 (config, model, soup_run, chat_template, tokenizer.json, tokenizer_config.json)", len(manifest.Adapter.Files))
	}
	for _, file := range manifest.Adapter.Files {
		if file.SHA256 != fileSHA(t, filepath.Join(outDir, "adapter", file.Name)) {
			t.Fatalf("adapter file %s hash mismatch", file.Name)
		}
	}
	// Re-running into the same directory is refused and overwrites nothing.
	before := snapshotTree(t, outDir)
	_, err = Train(TrainOptions{
		M21Dir:      m21DirT(t),
		ProfileName: "qwen25-0.5b-qlora-tiny-smoke",
		DatasetDir:  datasetDir,
		OutDir:      outDir,
		RunID:       "run_exec_0001",
		Worker:      "local",
		Execute:     true,
		Confirm:     true,
		SoupBin:     testSoupPath,
	})
	if err == nil || !journal.IsRefusal(err) {
		t.Fatalf("second execute error = %v, want refusal", err)
	}
	assertUnchanged(t, outDir, before, "second execute")
}

func TestTrainRequiresExplicitConfirmation(t *testing.T) {
	datasetDir, _ := demoDatasetT(t)
	base := TrainOptions{
		M21Dir:      m21DirT(t),
		ProfileName: "qwen25-0.5b-qlora-tiny-smoke",
		DatasetDir:  datasetDir,
		OutDir:      filepath.Join(t.TempDir(), "run"),
		Worker:      "local",
		Execute:     true,
		SoupBin:     testSoupPath,
	}
	cases := []struct {
		name string
		edit func(*TrainOptions)
	}{
		{"no confirm", func(o *TrainOptions) {}},
		{"laptop without remote confirm", func(o *TrainOptions) { o.Worker = "laptop"; o.Confirm = true }},
		{"both dry-run and execute", func(o *TrainOptions) { o.Confirm = true; o.DryRun = true }},
		{"neither dry-run nor execute", func(o *TrainOptions) { o.Execute = false }},
		{"unknown worker", func(o *TrainOptions) { o.Confirm = true; o.Worker = "cloud" }},
	}
	for _, testCase := range cases {
		options := base
		options.OutDir = filepath.Join(t.TempDir(), "run-"+strings.ReplaceAll(testCase.name, " ", "-"))
		testCase.edit(&options)
		_, err := Train(options)
		if err == nil {
			t.Fatalf("%s: expected an error", testCase.name)
		}
		if testCase.name == "no confirm" || testCase.name == "laptop without remote confirm" {
			if !journal.IsRefusal(err) {
				t.Fatalf("%s: error = %v, want refusal", testCase.name, err)
			}
		} else if !journal.IsUsage(err) {
			t.Fatalf("%s: error = %v, want usage error", testCase.name, err)
		}
		if _, statErr := os.Stat(options.OutDir); !os.IsNotExist(statErr) {
			t.Fatalf("%s: run dir was created despite refusal", testCase.name)
		}
	}
	// Unknown profile is a usage error.
	_, err := Train(TrainOptions{
		M21Dir: m21DirT(t), ProfileName: "no-such-profile", DatasetDir: datasetDir,
		OutDir: filepath.Join(t.TempDir(), "run-unknown"), DryRun: true,
	})
	if err == nil || !journal.IsUsage(err) {
		t.Fatalf("unknown profile error = %v, want usage error", err)
	}
}

func TestTrainRefusesVersionMismatchAndDoctorFailure(t *testing.T) {
	datasetDir, _ := demoDatasetT(t)
	t.Run("version mismatch", func(t *testing.T) {
		t.Setenv("M21_FAKE_SOUP_VERSION", "soup v0.77.0")
		outDir := filepath.Join(t.TempDir(), "run-version")
		result, err := Train(TrainOptions{
			M21Dir: m21DirT(t), ProfileName: "qwen25-0.5b-qlora-tiny-smoke", DatasetDir: datasetDir,
			OutDir: outDir, RunID: "run_version_0001", Worker: "local", Execute: true, Confirm: true, SoupBin: testSoupPath,
		})
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("version mismatch error = %v, want refusal", err)
		}
		if result == nil || result.Manifest == nil || result.Manifest.Status != "failed" {
			t.Fatalf("failure manifest not recorded: %+v", result)
		}
		if _, statErr := os.Stat(filepath.Join(outDir, "adapter")); !os.IsNotExist(statErr) {
			t.Fatalf("adapter was produced despite a version mismatch")
		}
	})
	t.Run("doctor failure", func(t *testing.T) {
		t.Setenv("M21_FAKE_DOCTOR_FAIL", "1")
		outDir := filepath.Join(t.TempDir(), "run-doctor")
		result, err := Train(TrainOptions{
			M21Dir: m21DirT(t), ProfileName: "qwen25-0.5b-qlora-tiny-smoke", DatasetDir: datasetDir,
			OutDir: outDir, RunID: "run_doctor_0001", Worker: "local", Execute: true, Confirm: true, SoupBin: testSoupPath,
		})
		if err == nil || !journal.IsData(err) {
			t.Fatalf("doctor failure error = %v, want data error", err)
		}
		if result == nil || result.Manifest == nil || result.Manifest.Status != "failed" {
			t.Fatalf("failure manifest not recorded")
		}
	})
}

func TestTrainRefusesUnverifiedAdapters(t *testing.T) {
	datasetDir, _ := demoDatasetT(t)
	cases := []struct {
		name string
		env  string
	}{
		{"target modules mismatch", "M21_FAKE_ADAPTER_MISMATCH"},
		{"data hash mismatch", "M21_FAKE_BAD_DATA_HASH"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv(testCase.env, "1")
			outDir := filepath.Join(t.TempDir(), "run-verify")
			result, err := Train(TrainOptions{
				M21Dir: m21DirT(t), ProfileName: "qwen25-0.5b-qlora-tiny-smoke", DatasetDir: datasetDir,
				OutDir: outDir, RunID: "run_verify_0001", Worker: "local", Execute: true, Confirm: true, SoupBin: testSoupPath,
			})
			if err == nil || !journal.IsData(err) {
				t.Fatalf("verification failure error = %v, want data error", err)
			}
			if result == nil || result.Manifest == nil || result.Manifest.Status != "failed" || result.Manifest.Adapter != nil {
				t.Fatalf("failure manifest = %+v", result)
			}
			if _, statErr := os.Stat(filepath.Join(outDir, "run-manifest.json")); statErr != nil {
				t.Fatalf("failure manifest file missing: %v", statErr)
			}
		})
	}
}

func TestTrainFailureKeepsEvidence(t *testing.T) {
	datasetDir, _ := demoDatasetT(t)
	t.Setenv("M21_FAKE_TRAIN_FAIL", "1")
	outDir := filepath.Join(t.TempDir(), "run-fail")
	result, err := Train(TrainOptions{
		M21Dir: m21DirT(t), ProfileName: "qwen25-0.5b-qlora-tiny-smoke", DatasetDir: datasetDir,
		OutDir: outDir, RunID: "run_fail_0001", Worker: "local", Execute: true, Confirm: true, SoupBin: testSoupPath,
	})
	if err == nil || journal.IsRefusal(err) || journal.IsData(err) || journal.IsUsage(err) {
		t.Fatalf("training failure error = %v, want runtime failure", err)
	}
	if result == nil || result.Manifest == nil || result.Manifest.Status != "failed" {
		t.Fatalf("failure manifest = %+v", result)
	}
	if _, statErr := os.Stat(filepath.Join(outDir, "train.log")); statErr != nil {
		t.Fatalf("train log missing: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(outDir, "adapter")); !os.IsNotExist(statErr) {
		t.Fatalf("adapter dir exists after failed training")
	}
}

func TestTrainMissingHoldoutLossIsRecorded(t *testing.T) {
	datasetDir, _ := demoDatasetT(t)
	t.Setenv("M21_FAKE_NO_VAL_LOSS", "1")
	outDir := filepath.Join(t.TempDir(), "run-noval")
	result, err := Train(TrainOptions{
		M21Dir: m21DirT(t), ProfileName: "qwen25-0.5b-qlora-tiny-smoke", DatasetDir: datasetDir,
		OutDir: outDir, RunID: "run_noval_0001", Worker: "local", Execute: true, Confirm: true, SoupBin: testSoupPath,
	})
	if err != nil {
		t.Fatalf("train without val loss: %v", err)
	}
	if result.Manifest.Metrics == nil || result.Manifest.Metrics.HoldoutLoss != nil {
		t.Fatalf("holdout loss should be unavailable: %+v", result.Manifest.Metrics)
	}
	foundWarning := false
	for _, warning := range result.Manifest.Warnings {
		if strings.Contains(warning, "holdout") {
			foundWarning = true
		}
	}
	if !foundWarning {
		t.Fatalf("missing holdout warning: %v", result.Manifest.Warnings)
	}
}

func TestTrainRefusesTamperedDataset(t *testing.T) {
	datasetDir, _ := demoDatasetT(t)
	if err := os.WriteFile(filepath.Join(datasetDir, "train.jsonl"), []byte(`{"instruction":"Explain the diagnosis procedure clearly.","input":"","output":"The patient started a new medication after the diagnosis."}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(t.TempDir(), "run-tampered")
	_, err := Train(TrainOptions{
		M21Dir: m21DirT(t), ProfileName: "qwen25-0.5b-qlora-tiny-smoke", DatasetDir: datasetDir,
		OutDir: outDir, RunID: "run_tampered_0001", Worker: "local", Execute: true, Confirm: true, SoupBin: testSoupPath,
	})
	if err == nil || !journal.IsData(err) {
		t.Fatalf("tampered dataset error = %v, want data error before training", err)
	}
	if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
		t.Fatalf("run dir was created for a tampered dataset")
	}
}

// fakeRemote simulates the laptop transport on local disk. Remote paths are
// real local paths (a temp dir), so the staged config/data and fetched
// artifacts exercise the same orchestration as the ssh path without a network.
type fakeRemote struct {
	soup  string
	calls []string
}

func (remote *fakeRemote) local(remotePath string) string {
	return filepath.FromSlash(remotePath)
}

func (remote *fakeRemote) Mkdir(remoteDir string) error {
	remote.calls = append(remote.calls, "mkdir "+remoteDir)
	return os.MkdirAll(remote.local(remoteDir), 0o755)
}

func (remote *fakeRemote) Put(remoteDir string, localPaths ...string) error {
	remote.calls = append(remote.calls, "put "+remoteDir)
	targetDir := remote.local(remoteDir)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return err
	}
	for _, source := range localPaths {
		data, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(targetDir, filepath.Base(source)), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (remote *fakeRemote) Get(remoteDir, localDir string, names ...string) error {
	remote.calls = append(remote.calls, "get "+remoteDir)
	for _, name := range names {
		source := filepath.Join(remote.local(remoteDir), filepath.FromSlash(name))
		data, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		target := filepath.Join(localDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (remote *fakeRemote) Remove(remoteDir string) error {
	remote.calls = append(remote.calls, "remove "+remoteDir)
	return os.RemoveAll(remote.local(remoteDir))
}

var (
	fakeRunDirPattern   = regexp.MustCompile(`-RunDir '([^']+)'`)
	fakeBasePattern     = regexp.MustCompile(`-BaseModel '([^']+)'`)
	fakeExpectedPattern = regexp.MustCompile(`-ExpectedVersion '([^']+)'`)
	fakeMaxTokensPat    = regexp.MustCompile(`-MaxTokens (\d+)`)
	fakeTimeoutPattern  = regexp.MustCompile(`-TimeoutSeconds (\d+)`)
)

func (remote *fakeRemote) RunPowerShell(script string, timeout time.Duration) (int, string, string, error) {
	runDirMatch := fakeRunDirPattern.FindStringSubmatch(script)
	if len(runDirMatch) < 2 {
		return 2, "", "fake remote: no -RunDir in script", nil
	}
	runDir := remote.local(runDirMatch[1])
	expected := ""
	if match := fakeExpectedPattern.FindStringSubmatch(script); len(match) > 1 {
		expected = match[1]
	}
	versionOutput, _ := exec.Command(remote.soup, "--version").CombinedOutput()
	versionText := strings.TrimSpace(string(versionOutput))
	_ = os.WriteFile(filepath.Join(runDir, "version.txt"), []byte(versionText+"\n"), 0o644)
	isTrain := strings.Contains(script, "remote-train.ps1")
	timeoutSeconds := 0
	if match := fakeTimeoutPattern.FindStringSubmatch(script); len(match) > 1 {
		timeoutSeconds, _ = strconv.Atoi(match[1])
	}
	_ = timeoutSeconds
	writeResult := func(status string, exit int, doctorExit int, errText string) {
		doc := remoteResult{
			SchemaVersion: 1, Status: status, ExitCode: exit, RunDir: runDirMatch[1],
			Soup: remote.soup, SoupVersion: versionText, VersionPinned: expected == "" || strings.Contains(versionText, "v"+expected),
			DoctorExit: doctorExit, StartedAt: nowUTC(nil), FinishedAt: nowUTC(nil), Error: errText,
		}
		data, _ := json.MarshalIndent(doc, "", "  ")
		_ = os.WriteFile(filepath.Join(runDir, "remote-result.json"), append(data, '\n'), 0o644)
	}
	if expected != "" && !strings.Contains(versionText, "v"+expected) {
		writeResult("version-mismatch", 4, -1, "fake remote: soup version mismatch")
		return 4, versionText, "", nil
	}
	if isTrain {
		doctorOutput, doctorErr := exec.Command(remote.soup, "doctor").CombinedOutput()
		doctorExit := 0
		if doctorErr != nil {
			doctorExit = 1
		}
		_ = os.WriteFile(filepath.Join(runDir, "doctor.txt"), doctorOutput, 0o644)
		if doctorExit != 0 {
			writeResult("doctor-failed", 3, doctorExit, "fake remote: doctor failed")
			return 3, "", string(doctorOutput), nil
		}
		command := exec.Command(remote.soup, "train", "--config", filepath.Join(runDir, "config.yaml"), "--yes")
		command.Dir = runDir
		output, runErr := command.CombinedOutput()
		_ = os.WriteFile(filepath.Join(runDir, "train.log"), output, 0o644)
		exit := 0
		if runErr != nil {
			exit = 1
			writeResult("failed", exit, doctorExit, "fake remote: train failed")
			return exit, "", string(output), nil
		}
		writeResult("ok", 0, doctorExit, "")
		return 0, "", "", nil
	}
	base := ""
	if match := fakeBasePattern.FindStringSubmatch(script); len(match) > 1 {
		base = match[1]
	}
	maxTokens := "112"
	if match := fakeMaxTokensPat.FindStringSubmatch(script); len(match) > 1 {
		maxTokens = match[1]
	}
	command := exec.Command(remote.soup, "infer", "--model", "adapter", "--base", base, "--input", "prompts.jsonl", "--output", "responses.jsonl", "--max-tokens", maxTokens, "--temperature", "0")
	command.Dir = runDir
	output, runErr := command.CombinedOutput()
	_ = os.WriteFile(filepath.Join(runDir, "infer.log"), output, 0o644)
	if runErr != nil {
		writeResult("failed", 1, -1, "fake remote: infer failed")
		return 1, "", string(output), nil
	}
	writeResult("ok", 0, -1, "")
	return 0, "", "", nil
}

func TestTrainLaptopRemoteWithFakeTransport(t *testing.T) {
	datasetDir, _ := demoDatasetT(t)
	base := t.TempDir()
	if strings.ContainsAny(base, " \t'\"") {
		t.Skipf("temp dir has characters the remote path grammar rejects: %s", base)
	}
	remoteRoot := strings.ReplaceAll(filepath.Join(base, "remote"), `\`, "/")
	outDir := filepath.Join(base, "run-remote")
	transport := &fakeRemote{soup: testSoupPath}
	result, err := Train(TrainOptions{
		M21Dir:        m21DirT(t),
		ProfileName:   "qwen25-0.5b-qlora-tiny-smoke",
		DatasetDir:    datasetDir,
		OutDir:        outDir,
		RunID:         "run_remote_0001",
		Worker:        "laptop",
		Execute:       true,
		Confirm:       true,
		ConfirmRemote: true,
		Operator:      "dima",
		SSHHost:       "laptop",
		RemoteRoot:    remoteRoot,
		CleanupRemote: true,
		Remote:        transport,
		Timeout:       2 * time.Minute,
	})
	if err != nil {
		t.Fatalf("remote train: %v", err)
	}
	manifest := result.Manifest
	if manifest == nil || manifest.Status != "ok" || manifest.Worker != "laptop" {
		t.Fatalf("remote manifest = %+v", manifest)
	}
	expectedRemoteDir := remoteRoot + "/runs/run_remote_0001"
	if manifest.RemoteRunDir != expectedRemoteDir || manifest.RemoteHost != "laptop" || !manifest.RemoteCleaned {
		t.Fatalf("remote provenance = %+v", manifest)
	}
	if _, statErr := os.Stat(filepath.FromSlash(expectedRemoteDir)); !os.IsNotExist(statErr) {
		t.Fatalf("remote run dir was not cleaned: %s", expectedRemoteDir)
	}
	if manifest.Adapter == nil || manifest.Metrics == nil || manifest.Metrics.HoldoutLoss == nil || *manifest.Metrics.HoldoutLoss != 1.25 {
		t.Fatalf("remote adapter/metrics = %+v / %+v", manifest.Adapter, manifest.Metrics)
	}
	// The fetched evidence is complete locally.
	for _, name := range []string{"train.log", "remote-result.json", "version.txt", "doctor.txt", "adapter/adapter_config.json", "adapter/adapter_model.safetensors", "adapter/soup_run.json"} {
		if _, statErr := os.Stat(filepath.Join(outDir, filepath.FromSlash(name))); statErr != nil {
			t.Fatalf("fetched file %s missing: %v", name, statErr)
		}
	}
	if _, statErr := os.Stat(filepath.Join(outDir, "plan.json")); statErr != nil {
		t.Fatalf("plan.json missing: %v", statErr)
	}
	// The remote-trained run can be evaluated on the laptop transport too.
	setOracleEnv(t)
	evalOut := filepath.Join(base, "eval-remote")
	evalResult, err := Evaluate(EvalOptions{
		M21Dir:        m21DirT(t),
		RunDir:        outDir,
		OutDir:        evalOut,
		Worker:        "laptop",
		ConfirmRemote: true,
		CleanupRemote: true,
		SSHHost:       "laptop",
		RemoteRoot:    remoteRoot,
		Remote:        transport,
	})
	if err != nil {
		t.Fatalf("remote eval: %v", err)
	}
	if !evalResult.Passed || evalResult.Verdict.Verdict != "PASS" {
		t.Fatalf("remote eval verdict = %s reasons=%v", evalResult.Verdict.Verdict, evalResult.Verdict.Reasons)
	}
	if !evalResult.Verdict.Inference.RemoteCleaned {
		t.Fatalf("remote eval dir was not cleaned")
	}
	if _, statErr := os.Stat(filepath.Join(evalOut, "responses.jsonl")); statErr != nil {
		t.Fatalf("remote responses not fetched: %v", statErr)
	}
}
