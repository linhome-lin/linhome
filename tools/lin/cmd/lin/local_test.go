package main

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/mockllm"
)

// localCLI runs the whole CLI with an isolated local cache root.
func localCLI(t *testing.T, cacheRoot string, args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("LIN_LOCAL_CACHE", cacheRoot)
	return runChatCLI(t, "", args...)
}

func TestLocalUsageAndUnknownCommandCLI(t *testing.T) {
	code, stdout, _ := runChatCLI(t, "", "local", "--help")
	if code != exitOK || !strings.Contains(stdout, "lin local") || !strings.Contains(stdout, "start") {
		t.Fatalf("lin local --help: code=%d stdout=%q", code, stdout)
	}
	code, _, stderr := runChatCLI(t, "", "local")
	if code != exitUsage || !strings.Contains(stderr, "lin local") {
		t.Fatalf("lin local (no subcommand): code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runChatCLI(t, "", "local", "bogus")
	if code != exitUsage || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("lin local bogus: code=%d stderr=%q", code, stderr)
	}
	code, stdout, _ = runChatCLI(t, "", "help")
	if code != exitOK || !strings.Contains(stdout, "lin local") {
		t.Fatalf("root help must list the local command family: code=%d stdout=%q", code, stdout)
	}
}

func TestLocalListCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "list", "--json")
	if code != exitOK {
		t.Fatalf("local list: code=%d stderr=%q", code, stderr)
	}
	var output struct {
		CacheRoot string `json:"cacheRoot"`
		Models    []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"models"`
		Runtimes []struct {
			Variant string `json:"variant"`
			Status  string `json:"status"`
		} `json:"runtimes"`
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("local list JSON: %v\n%s", err, stdout)
	}
	if len(output.Models) < 2 {
		t.Fatalf("pinned models = %d, want at least 2", len(output.Models))
	}
	if len(output.Runtimes) < 2 {
		t.Fatalf("runtime variants = %d, want at least 2", len(output.Runtimes))
	}
	for _, model := range output.Models {
		if model.Status != "MISSING" {
			t.Fatalf("empty cache model %s status = %q", model.Name, model.Status)
		}
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatal("local list created the cache root; it must be read-only")
	}
}

func TestLocalStartDryRunCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "start", "--dry-run", "--json")
	if code != exitOK {
		t.Fatalf("local start --dry-run: code=%d stderr=%q", code, stderr)
	}
	// The dry run prints the plan nested under "dryRun" for compatibility.
	var output struct {
		DryRun struct {
			Plan struct {
				Host      string   `json:"host"`
				Port      int      `json:"port"`
				Args      []string `json:"argv"`
				ServerExe string   `json:"serverExe"`
				ModelPath string   `json:"modelPath"`
			} `json:"plan"`
		} `json:"dryRun"`
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("local start dry-run JSON: %v\n%s", err, stdout)
	}
	plan := output.DryRun.Plan
	if plan.Host != local.DefaultHost || plan.Port == 0 {
		t.Fatalf("plan address = %s:%d", plan.Host, plan.Port)
	}
	if !containsArg(plan.Args, "--jinja") || !containsArg(plan.Args, "--host") {
		t.Fatalf("plan argv = %v", plan.Args)
	}
	if plan.ModelPath == "" || plan.ServerExe == "" {
		t.Fatalf("plan paths = %+v", plan)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatal("a dry run wrote the local cache")
	}
}

// containsArg reports whether args contains value.
func containsArg(args []string, value string) bool {
	for _, argument := range args {
		if argument == value {
			return true
		}
	}
	return false
}

func TestLocalStopAndStatusWithoutRecordCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, _, stderr := localCLI(t, cacheRoot, "local", "stop")
	if code != exitVerification || !strings.Contains(stderr, "no PID record") {
		t.Fatalf("local stop (no record): code=%d stderr=%q", code, stderr)
	}
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "status", "--json")
	if code != exitOK {
		t.Fatalf("local status: code=%d stderr=%q", code, stderr)
	}
	var output struct {
		Running bool   `json:"running"`
		Result  string `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("local status JSON: %v\n%s", err, stdout)
	}
	if output.Running || output.Result != "STOPPED" {
		t.Fatalf("status = %+v", output)
	}
}

func TestLocalFetchOfflineMissingCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, _, stderr := localCLI(t, cacheRoot, "local", "fetch", "--offline", "--model", "smoke")
	if code != exitVerification || !strings.Contains(stderr, "offline") {
		t.Fatalf("local fetch --offline (empty cache): code=%d stderr=%q", code, stderr)
	}
}

func TestLocalFetchDryRunCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "fetch", "--dry-run", "--model", "qwen2.5-1.5b", "--json")
	if code != exitOK {
		t.Fatalf("local fetch --dry-run: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "qwen2.5-1.5b-instruct-q4_k_m.gguf") || !strings.Contains(stdout, "DRY-RUN") {
		t.Fatalf("dry-run result = %s", stdout)
	}
}

// localPreflightJSON is the shape `lin local check --json` prints.
type localPreflightJSON struct {
	CacheRoot string `json:"cacheRoot"`
	Phase     string `json:"phase"`
	Result    string `json:"result"`
	Summary   string `json:"summary"`
	ExitCode  int    `json:"exitCode"`
	Error     string `json:"error"`
	Preflight struct {
		Phase  string `json:"phase"`
		Checks []struct {
			Name   string `json:"name"`
			Phase  string `json:"phase"`
			Status string `json:"status"`
			Class  string `json:"class"`
			Detail string `json:"detail"`
		} `json:"checks"`
	} `json:"preflight"`
}

// TestLocalCheckCLI pins the read-only preflight command: an empty cache passes,
// both phases are reported, and nothing is created.
func TestLocalCheckCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "check", "--json")
	if code != exitOK {
		t.Fatalf("local check: code=%d stderr=%q", code, stderr)
	}
	var output localPreflightJSON
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("local check JSON: %v\n%s", err, stdout)
	}
	if output.Result != "OK" || output.ExitCode != 0 || output.Phase != "all" {
		t.Fatalf("check output = %+v", output)
	}
	if len(output.Preflight.Checks) < 8 {
		t.Fatalf("preflight checks = %d, want the fetch and start checks", len(output.Preflight.Checks))
	}
	names := map[string]string{}
	phases := map[string]bool{}
	for _, check := range output.Preflight.Checks {
		names[check.Name] = check.Status
		phases[check.Phase] = true
	}
	for _, name := range []string{"disk_space", "sha256_pinned", "license_recorded", "live_port", "ram_floor", "engine_family", "loopback_host"} {
		if _, present := names[name]; !present {
			t.Errorf("preflight report is missing the %q check: %v", name, names)
		}
	}
	if !phases["fetch"] || !phases["start"] {
		t.Errorf("check --json must report both phases: %v", phases)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatal("local check created the cache root; it must be read-only")
	}

	// The human form prints the check table and a summary.
	code, human, _ := localCLI(t, cacheRoot, "local", "check")
	if code != exitOK || !strings.Contains(human, "preflight") || !strings.Contains(human, "RESULT:") {
		t.Fatalf("human check: code=%d output=%q", code, human)
	}
}

// TestLocalCheckCLIRefusals pins the exit codes: live port 4, occupied port 1,
// bad flags/phase 2.
func TestLocalCheckCLIRefusals(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, stdout, _ := localCLI(t, cacheRoot, "local", "check", "--json", "--port", "5363")
	if code != exitRefusal {
		t.Fatalf("live port check: code=%d, want %d\n%s", code, exitRefusal, stdout)
	}
	var output localPreflightJSON
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("live port JSON: %v\n%s", err, stdout)
	}
	if output.Result != "FAILED" || output.ExitCode != exitRefusal || !strings.Contains(output.Error, "live DSH web port") {
		t.Fatalf("live port output = %+v", output)
	}

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("bind listener: %v", err)
	}
	defer listener.Close()
	occupied := listener.Addr().(*net.TCPAddr).Port
	code, stdout, _ = localCLI(t, cacheRoot, "local", "check", "--json", "--port", strconv.Itoa(occupied))
	if code != exitRuntime {
		t.Fatalf("occupied port check: code=%d, want %d\n%s", code, exitRuntime, stdout)
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("occupied port JSON: %v\n%s", err, stdout)
	}
	if output.Result != "FAILED" || !strings.Contains(output.Error, "port_available") {
		t.Fatalf("occupied port output = %+v", output)
	}

	for _, arguments := range [][]string{
		{"local", "check", "--phase", "bogus"},
		{"local", "check", "--model", "nope"},
	} {
		code, _, stderr := localCLI(t, cacheRoot, arguments...)
		if code != exitUsage {
			t.Fatalf("%v: code=%d, want %d (stderr %q)", arguments, code, exitUsage, stderr)
		}
	}
}

// TestLocalCheckVariantCudaCLI pins the CUDA preflight CLI wiring offline: the
// alias resolves to cuda-12.4, -ngl defaults to 99, the GPU rows are reported,
// and on a host without nvidia-smi the GPU checks are clean WARNs (exit 0).
func TestLocalCheckVariantCudaCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "check", "--json", "--phase", "start", "--variant", "cuda")
	if code != exitOK {
		t.Fatalf("local check --variant cuda: code=%d stderr=%q", code, stderr)
	}
	type cudaCheckJSON struct {
		Result    string `json:"result"`
		ExitCode  int    `json:"exitCode"`
		Preflight struct {
			RuntimeVariant string `json:"runtimeVariant"`
			GPULayers      int    `json:"gpuLayers"`
			GPU            *struct {
				Detected bool `json:"detected"`
			} `json:"gpu"`
			Checks []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
				Detail string `json:"detail"`
			} `json:"checks"`
		} `json:"preflight"`
	}
	var output cudaCheckJSON
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("check JSON: %v\n%s", err, stdout)
	}
	if output.Result != "OK" || output.ExitCode != 0 || output.Preflight.RuntimeVariant != "cuda-12.4" || output.Preflight.GPULayers != 99 {
		t.Fatalf("cuda check = %+v", output)
	}
	statuses := map[string]string{}
	details := map[string]string{}
	for _, check := range output.Preflight.Checks {
		statuses[check.Name] = check.Status
		details[check.Name] = check.Detail
	}
	for _, name := range []string{"gpu_probe", "gpu_compatibility", "gpu_vram_floor", "ram_floor"} {
		if _, present := statuses[name]; !present {
			t.Errorf("cuda check report is missing %q: %v", name, statuses)
		}
	}
	if _, lookErr := exec.LookPath("nvidia-smi"); lookErr != nil {
		// This host has no NVIDIA driver: the GPU rows must be clean WARNs and no
		// cache root may be created.
		for _, name := range []string{"gpu_probe", "gpu_compatibility", "gpu_vram_floor"} {
			if statuses[name] != "WARN" {
				t.Errorf("%s on a no-GPU host = %s (%s), want WARN", name, statuses[name], details[name])
			}
		}
		if !strings.Contains(details["gpu_probe"], "no NVIDIA GPU detected") {
			t.Errorf("gpu_probe detail = %q", details["gpu_probe"])
		}
		if !strings.Contains(details["ram_floor"], "no NVIDIA GPU detected") || !strings.Contains(details["ram_floor"], "KV at context 8192") {
			t.Errorf("no-GPU ram_floor detail = %q", details["ram_floor"])
		}
		if output.Preflight.GPU != nil && output.Preflight.GPU.Detected {
			t.Error("gpu probe reported a GPU without nvidia-smi")
		}
	} else {
		t.Logf("nvidia-smi is present on this host; GPU row statuses: probe=%s compat=%s vram=%s",
			statuses["gpu_probe"], statuses["gpu_compatibility"], statuses["gpu_vram_floor"])
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatal("local check --variant cuda created the cache root; it must be read-only")
	}

	// Explicit --gpu-layers overrides the CUDA default.
	output = cudaCheckJSON{}
	code, stdout, stderr = localCLI(t, cacheRoot, "local", "check", "--json", "--phase", "start", "--variant", "cuda", "--gpu-layers", "14")
	if code != exitOK {
		t.Fatalf("local check --variant cuda --gpu-layers 14: code=%d stderr=%q", code, stderr)
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("check JSON (gpu-layers): %v\n%s", err, stdout)
	}
	if output.Preflight.GPULayers != 14 {
		t.Errorf("explicit gpu-layers = %d, want 14", output.Preflight.GPULayers)
	}

	// --gpu-layers 0 is CPU-resident: the VRAM row must pass with a zero floor.
	output = cudaCheckJSON{}
	code, stdout, _ = localCLI(t, cacheRoot, "local", "check", "--json", "--phase", "start", "--variant", "cuda", "--gpu-layers", "0")
	if code != exitOK {
		t.Fatalf("local check --variant cuda --gpu-layers 0: code=%d", code)
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("check JSON (gpu-layers 0): %v\n%s", err, stdout)
	}
	if output.Preflight.GPULayers != 0 {
		t.Errorf("explicit gpu-layers 0 = %d", output.Preflight.GPULayers)
	}
	for _, check := range output.Preflight.Checks {
		if check.Name == "gpu_vram_floor" && (check.Status != "PASS" || !strings.Contains(check.Detail, "gpu-layers 0")) {
			t.Errorf("gpu-layers 0 VRAM check = %+v, want PASS with a zero floor", check)
		}
	}

	// A negative -ngl is a usage error.
	code, _, stderr = localCLI(t, cacheRoot, "local", "check", "--variant", "cuda", "--gpu-layers", "-1")
	if code != exitUsage {
		t.Errorf("negative gpu-layers: code=%d, want %d (stderr %q)", code, exitUsage, stderr)
	}
}

// TestLocalStartDryRunCudaCLI pins the CUDA and PrismML-fork launch plans: the
// default -ngl 99, the resolved variant tag, and the fork install directory.
func TestLocalStartDryRunCudaCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	type dryRunOutput struct {
		DryRun struct {
			Plan struct {
				RuntimeVariant string   `json:"runtimeVariant"`
				RuntimeTag     string   `json:"runtimeTag"`
				ServerExe      string   `json:"serverExe"`
				GPULayers      int      `json:"gpuLayers"`
				Args           []string `json:"argv"`
			} `json:"plan"`
			Preflight struct {
				Phase  string `json:"phase"`
				Checks []struct {
					Name   string `json:"name"`
					Status string `json:"status"`
				} `json:"checks"`
			} `json:"preflight"`
		} `json:"dryRun"`
	}
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "start", "--dry-run", "--json", "--variant", "cuda", "--model", "qwen2.5-7b")
	if code != exitOK {
		t.Fatalf("start --dry-run --variant cuda: code=%d stderr=%q", code, stderr)
	}
	var output dryRunOutput
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("start dry-run JSON: %v\n%s", err, stdout)
	}
	plan := output.DryRun.Plan
	if plan.RuntimeVariant != "cuda-12.4" || plan.RuntimeTag != local.ReleaseTag {
		t.Errorf("plan variant/tag = (%q, %q), want (cuda-12.4, %s)", plan.RuntimeVariant, plan.RuntimeTag, local.ReleaseTag)
	}
	if plan.GPULayers != 99 {
		t.Errorf("plan gpuLayers = %d, want 99", plan.GPULayers)
	}
	if !containsArg(plan.Args, "-ngl") || !containsArg(plan.Args, "99") {
		t.Errorf("plan argv = %v, want -ngl 99", plan.Args)
	}
	if !strings.Contains(plan.ServerExe, filepath.Join("runtime", "b13171-cuda-12.4", "llama-server.exe")) {
		t.Errorf("plan server = %q, want the b13171-cuda-12.4 runtime", plan.ServerExe)
	}
	if output.DryRun.Preflight.Phase != "start" || len(output.DryRun.Preflight.Checks) < 10 {
		t.Errorf("start dry-run preflight = %+v", output.DryRun.Preflight)
	}
	foundGPU := false
	for _, check := range output.DryRun.Preflight.Checks {
		if check.Name == "gpu_probe" {
			foundGPU = true
		}
	}
	if !foundGPU {
		t.Error("start --variant cuda preflight has no gpu_probe row")
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatal("a CUDA dry run wrote the cache root")
	}

	// Explicit --gpu-layers 14 must flow into the argv.
	code, stdout, stderr = localCLI(t, cacheRoot, "local", "start", "--dry-run", "--json", "--variant", "cuda", "--model", "qwen2.5-7b", "--gpu-layers", "14")
	if code != exitOK {
		t.Fatalf("start --dry-run --gpu-layers 14: code=%d stderr=%q", code, stderr)
	}
	output = dryRunOutput{}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("start dry-run JSON (gpu-layers): %v\n%s", err, stdout)
	}
	if output.DryRun.Plan.GPULayers != 14 || !containsArg(output.DryRun.Plan.Args, "14") {
		t.Errorf("explicit partial offload plan = %+v", output.DryRun.Plan)
	}

	// Fork ternary dry run: fork tag, fork runtime directory, fork engine pair.
	code, stdout, stderr = localCLI(t, cacheRoot, "local", "start", "--dry-run", "--json", "--model", "ternary-bonsai-2-27b", "--variant", "prism-cuda")
	if code != exitOK {
		t.Fatalf("start --dry-run --variant prism-cuda: code=%d stderr=%q", code, stderr)
	}
	output = dryRunOutput{}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("fork start dry-run JSON: %v\n%s", err, stdout)
	}
	plan = output.DryRun.Plan
	if plan.RuntimeVariant != "prism-cuda-12.4" || plan.RuntimeTag != local.PrismReleaseTag {
		t.Errorf("fork plan variant/tag = (%q, %q), want (prism-cuda-12.4, %s)", plan.RuntimeVariant, plan.RuntimeTag, local.PrismReleaseTag)
	}
	if plan.GPULayers != 99 || !containsArg(plan.Args, "99") {
		t.Errorf("fork plan gpu layers = %d argv=%v, want 99", plan.GPULayers, plan.Args)
	}
	if !strings.Contains(plan.ServerExe, filepath.Join("runtime", local.PrismReleaseTag+"-prism-cuda-12.4", "llama-server.exe")) {
		t.Errorf("fork plan server = %q, want the fork runtime directory", plan.ServerExe)
	}
	statuses := map[string]string{}
	for _, check := range output.DryRun.Preflight.Checks {
		statuses[check.Name] = check.Status
	}
	for _, name := range []string{"engine_family", "engine_version", "quantization_format"} {
		if statuses[name] != "PASS" {
			t.Errorf("fork ternary %s = %q, want PASS", name, statuses[name])
		}
	}
}

// TestLocalFetchRuntimeCudaDryRunCLI pins that a CUDA runtime fetch plans both
// the llama.cpp zip and the cudart companion, with the right URLs/tags, and
// counts both archives in the fetch disk requirement.
func TestLocalFetchRuntimeCudaDryRunCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	smoke, _ := local.LookupModel("smoke")
	cuda, _ := local.LookupRuntimeVariant("cuda")
	type fetchOutput struct {
		Model struct {
			Status    string `json:"status"`
			Preflight struct {
				Checks []struct {
					Name          string `json:"name"`
					Status        string `json:"status"`
					RequiredBytes int64  `json:"requiredBytes"`
				} `json:"checks"`
			} `json:"preflight"`
		} `json:"model"`
		Runtime struct {
			ReleaseTag         string `json:"releaseTag"`
			Variant            string `json:"variant"`
			Asset              string `json:"asset"`
			URL                string `json:"url"`
			CompanionAsset     string `json:"companionAsset"`
			CompanionURL       string `json:"companionUrl"`
			CompanionZipSHA256 string `json:"companionZipSha256"`
			ZipSHA256          string `json:"zipSha256"`
			Status             string `json:"status"`
		} `json:"runtime"`
	}
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "fetch", "--runtime", "--variant", "cuda", "--dry-run", "--json", "--model", "smoke")
	if code != exitOK {
		t.Fatalf("fetch --runtime --variant cuda --dry-run: code=%d stderr=%q", code, stderr)
	}
	var output fetchOutput
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("fetch dry-run JSON: %v\n%s", err, stdout)
	}
	runtime := output.Runtime
	if runtime.ReleaseTag != local.ReleaseTag || runtime.Variant != "cuda-12.4" || runtime.Status != "DRY-RUN" {
		t.Errorf("runtime plan = %+v", runtime)
	}
	if runtime.Asset != "llama-b13171-bin-win-cuda-12.4-x64.zip" || !strings.Contains(runtime.URL, "/releases/download/b13171/llama-b13171-bin-win-cuda-12.4-x64.zip") {
		t.Errorf("runtime main asset = (%q, %q)", runtime.Asset, runtime.URL)
	}
	if runtime.CompanionAsset != "cudart-llama-bin-win-cuda-12.4-x64.zip" || !strings.Contains(runtime.CompanionURL, "/releases/download/b13171/cudart-llama-bin-win-cuda-12.4-x64.zip") {
		t.Errorf("runtime companion = (%q, %q)", runtime.CompanionAsset, runtime.CompanionURL)
	}
	if runtime.CompanionURL == "" || runtime.ZipSHA256 != "" || runtime.CompanionZipSHA256 != "" {
		t.Errorf("dry-run runtime digests = (%q, %q), want empty (nothing downloaded)", runtime.ZipSHA256, runtime.CompanionZipSHA256)
	}
	var disk struct {
		Name          string
		Status        string
		RequiredBytes int64
	}
	for _, check := range output.Model.Preflight.Checks {
		if check.Name == "disk_space" {
			disk.Name, disk.Status, disk.RequiredBytes = check.Name, check.Status, check.RequiredBytes
		}
	}
	wantDisk := smoke.Size + cuda.Size + cuda.CompanionSize + local.DiskSafetyMarginBytes
	if disk.Status != "PASS" || disk.RequiredBytes != wantDisk {
		t.Errorf("fetch disk_space = %+v, want PASS with %d (model + CUDA zip + cudart zip + margin)", disk, wantDisk)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatal("a fetch dry run wrote the cache root")
	}

	// Fork runtime dry run: fork repo/tag and the same cudart naming.
	code, stdout, stderr = localCLI(t, cacheRoot, "local", "fetch", "--runtime", "--variant", "prism-cuda", "--dry-run", "--json", "--model", "smoke")
	if code != exitOK {
		t.Fatalf("fetch --runtime --variant prism-cuda --dry-run: code=%d stderr=%q", code, stderr)
	}
	output = fetchOutput{}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("fork fetch dry-run JSON: %v\n%s", err, stdout)
	}
	runtime = output.Runtime
	if runtime.ReleaseTag != local.PrismReleaseTag || runtime.Variant != "prism-cuda-12.4" {
		t.Errorf("fork runtime plan = %+v", runtime)
	}
	if !strings.Contains(runtime.URL, "PrismML-Eng/llama.cpp/releases/download/"+local.PrismReleaseTag+"/llama-"+local.PrismReleaseTag+"-bin-win-cuda-12.4-x64.zip") {
		t.Errorf("fork runtime URL = %q", runtime.URL)
	}
	if !strings.Contains(runtime.CompanionURL, "PrismML-Eng/llama.cpp/releases/download/"+local.PrismReleaseTag+"/cudart-llama-bin-win-cuda-12.4-x64.zip") {
		t.Errorf("fork companion URL = %q", runtime.CompanionURL)
	}
}

// TestLocalCheckForkTernaryCLI pins the fork-only ternary pairing through the
// CLI: prism-cuda/prism-cpu accept PTQ1_0, stock cpu/cuda refuse it with exit 3.
func TestLocalCheckForkTernaryCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "check", "--json", "--phase", "start", "--model", "ternary-bonsai-2-27b", "--variant", "prism-cuda")
	if code != exitOK {
		t.Fatalf("ternary --variant prism-cuda: code=%d stderr=%q\n%s", code, stderr, stdout)
	}
	var output localPreflightJSON
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("fork ternary JSON: %v\n%s", err, stdout)
	}
	statuses := map[string]string{}
	for _, check := range output.Preflight.Checks {
		statuses[check.Name] = check.Status
	}
	for _, name := range []string{"engine_family", "engine_version", "quantization_format"} {
		if statuses[name] != "PASS" {
			t.Errorf("fork ternary %s = %q, want PASS", name, statuses[name])
		}
	}
	if output.Result != "OK" {
		t.Errorf("fork ternary result = %q", output.Result)
	}

	// Stock CPU build: engine family and quantization are both refused (exit 3).
	code, stdout, _ = localCLI(t, cacheRoot, "local", "check", "--json", "--phase", "start", "--model", "ternary-bonsai-2-27b", "--variant", "cpu")
	if code != exitVerification {
		t.Fatalf("ternary --variant cpu: code=%d, want %d\n%s", code, exitVerification, stdout)
	}
	output = localPreflightJSON{}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("stock ternary JSON: %v\n%s", err, stdout)
	}
	statuses = map[string]string{}
	for _, check := range output.Preflight.Checks {
		statuses[check.Name] = check.Status
	}
	if statuses["engine_family"] != "FAIL" || statuses["quantization_format"] != "FAIL" {
		t.Errorf("stock ternary statuses = %v, want engine_family and quantization_format FAIL", statuses)
	}

	// Prism CPU fork: the ternary pairing passes without a GPU.
	code, stdout, stderr = localCLI(t, cacheRoot, "local", "check", "--json", "--phase", "start", "--model", "ternary-bonsai-2-27b", "--variant", "prism-cpu")
	if code != exitOK {
		t.Fatalf("ternary --variant prism-cpu: code=%d stderr=%q\n%s", code, stderr, stdout)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatal("local check wrote the cache root")
	}
}

// TestLocalListCudaAndPresetsCLI pins the M16 registry visibility: GPU presets
// with their sourced geometry and the pinned CUDA/fork runtime variants.
func TestLocalListCudaAndPresetsCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "list", "--json")
	if code != exitOK {
		t.Fatalf("local list: code=%d stderr=%q", code, stderr)
	}
	var output struct {
		Models []struct {
			Name           string `json:"name"`
			Engine         string `json:"engine"`
			KVLayers       int    `json:"kvLayers"`
			Layers         int    `json:"layers"`
			GeometrySource string `json:"geometrySource"`
			KVEstimated    bool   `json:"kvEstimated"`
		} `json:"models"`
		Runtimes []struct {
			Variant        string   `json:"variant"`
			Tag            string   `json:"tag"`
			Pinned         bool     `json:"pinned"`
			GPU            bool     `json:"gpu"`
			CompanionAsset string   `json:"companionAsset"`
			Formats        []string `json:"supportedFormats"`
		} `json:"runtimes"`
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("list JSON: %v\n%s", err, stdout)
	}
	models := map[string]int{}
	for index, model := range output.Models {
		models[model.Name] = index
	}
	for _, name := range []string{"qwen2.5-7b-q5", "qwen2.5-14b", "mistral-small-3.2-24b", "qwen3-30b-a3b", "llama-3.3-70b", "llama-3.3-70b-q5", "ternary-bonsai-2-27b", "ternary-bonsai-2-27b-q2"} {
		if _, present := models[name]; !present {
			t.Errorf("local list is missing GPU preset %q", name)
		}
	}
	for _, model := range output.Models {
		if model.Name == "ternary-bonsai-2-27b" {
			if model.Engine != local.EnginePrismMLLlamaCPP || model.KVLayers != 16 || model.Layers != 64 || model.GeometrySource != local.GeometryFromGGUF || model.KVEstimated {
				t.Errorf("ternary list entry = %+v", model)
			}
		}
	}
	runtimes := map[string]struct {
		Tag            string
		Pinned         bool
		GPU            bool
		CompanionAsset string
		Formats        []string
	}{}
	for _, runtime := range output.Runtimes {
		runtimes[runtime.Variant] = struct {
			Tag            string
			Pinned         bool
			GPU            bool
			CompanionAsset string
			Formats        []string
		}{runtime.Tag, runtime.Pinned, runtime.GPU, runtime.CompanionAsset, runtime.Formats}
	}
	for _, name := range []string{"cpu", "cuda-12.4", "cuda-13.5", "prism-cpu", "prism-cuda-12.4"} {
		if _, present := runtimes[name]; !present {
			t.Errorf("local list is missing runtime variant %q", name)
		}
	}
	cuda := runtimes["cuda-12.4"]
	if !cuda.Pinned || !cuda.GPU || cuda.Tag != local.ReleaseTag || cuda.CompanionAsset != "cudart-llama-bin-win-cuda-12.4-x64.zip" {
		t.Errorf("cuda-12.4 list entry = %+v", cuda)
	}
	prism := runtimes["prism-cuda-12.4"]
	if !prism.Pinned || !prism.GPU || prism.Tag != local.PrismReleaseTag || prism.CompanionAsset != "cudart-llama-bin-win-cuda-12.4-x64.zip" {
		t.Errorf("prism-cuda-12.4 list entry = %+v", prism)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatal("local list wrote the cache root")
	}
}

// TestLocalFetchDryRunIncludesPreflight pins the fetch integration: the dry run
// carries the fetch-phase report and still writes nothing.
func TestLocalFetchDryRunIncludesPreflight(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "fetch", "--dry-run", "--json", "--model", "smoke")
	if code != exitOK {
		t.Fatalf("local fetch --dry-run: code=%d stderr=%q", code, stderr)
	}
	var output struct {
		Model struct {
			Status    string `json:"status"`
			Preflight struct {
				Phase  string `json:"phase"`
				Checks []struct {
					Name   string `json:"name"`
					Status string `json:"status"`
				} `json:"checks"`
			} `json:"preflight"`
		} `json:"model"`
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("fetch dry-run JSON: %v\n%s", err, stdout)
	}
	if output.Model.Status != "DRY-RUN" || output.Model.Preflight.Phase != "fetch" {
		t.Fatalf("fetch dry-run output = %+v", output)
	}
	if len(output.Model.Preflight.Checks) < 5 {
		t.Fatalf("fetch dry-run preflight checks = %+v", output.Model.Preflight.Checks)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatal("a fetch dry run wrote the cache root")
	}
}

// TestLocalStartDryRunIncludesPreflight pins the start integration: the dry run
// carries the start-phase report and still starts nothing.
func TestLocalStartDryRunIncludesPreflight(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "start", "--dry-run", "--json")
	if code != exitOK {
		t.Fatalf("local start --dry-run: code=%d stderr=%q", code, stderr)
	}
	var output struct {
		DryRun struct {
			Preflight struct {
				Phase  string `json:"phase"`
				Checks []struct {
					Name   string `json:"name"`
					Status string `json:"status"`
				} `json:"checks"`
			} `json:"preflight"`
		} `json:"dryRun"`
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("start dry-run JSON: %v\n%s", err, stdout)
	}
	if output.DryRun.Preflight.Phase != "start" || len(output.DryRun.Preflight.Checks) < 6 {
		t.Fatalf("start dry-run preflight = %+v", output.DryRun.Preflight)
	}
	if _, err := os.Stat(cacheRoot); !os.IsNotExist(err) {
		t.Fatal("a start dry run wrote the cache root")
	}
}

// writeLocalRecord seeds a PID record for the status/stop CLI tests.
func writeLocalRecord(t *testing.T, cacheRoot string, record local.PIDRecord) {
	t.Helper()
	cache, err := local.NewCache(cacheRoot)
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	if err := cache.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories: %v", err)
	}
	if _, err := local.WritePIDRecord(cache, record); err != nil {
		t.Fatalf("WritePIDRecord: %v", err)
	}
}

func TestLocalStatusWithStaleRecordCLI(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	writeLocalRecord(t, cacheRoot, local.PIDRecord{
		SchemaVersion: 1,
		PID:           999999,
		Port:          18081,
		BaseURL:       "http://127.0.0.1:18081",
		Host:          local.DefaultHost,
		Alias:         local.DefaultAlias,
		ModelPath:     filepath.Join(t.TempDir(), "model.gguf"),
		ModelSHA256:   strings.Repeat("a", 64),
		CtxSize:       8192,
		Threads:       8,
		RuntimeTag:    local.ReleaseTag,
		ServerExe:     filepath.Join(t.TempDir(), "llama-server.exe"),
		StartedAtUTC:  "2026-12-13T12:00:00Z",
	})
	code, stdout, stderr := localCLI(t, cacheRoot, "local", "status", "--json")
	if code != exitOK {
		t.Fatalf("local status: code=%d stderr=%q", code, stderr)
	}
	var output struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		t.Fatalf("status JSON: %v\n%s", err, stdout)
	}
	if output.Result != "STALE" {
		t.Fatalf("stale record status result = %q", output.Result)
	}
}

func TestChatLocalRouteCLI(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("the local model answered", mockllm.Usage{Input: 9, Output: 3, CacheRead: 40}))
	defer server.Close()
	home := t.TempDir()
	cacheRoot := filepath.Join(t.TempDir(), "local-cache")
	t.Setenv("DEEPSEEK_API_KEY", "")
	code, stdout, stderr := localCLI(t, cacheRoot,
		"chat", "--headless", "--json", "--home", home,
		"--provider", "local", "--base-url", server.URL(), "--model", "qwen2.5-0.5b",
		"say hello")
	if code != exitOK {
		t.Fatalf("local chat turn: code=%d stderr=%q", code, stderr)
	}
	events := parseChatEvents(t, stdout)
	sessionID := ""
	sawFinal := false
	for _, event := range events {
		if event["type"] == "session" {
			sessionID, _ = event["sessionId"].(string)
		}
		if event["type"] == "final" {
			sawFinal = true
		}
	}
	if sessionID == "" || !sawFinal {
		t.Fatalf("local chat events = %+v", events)
	}
	if server.RequestCount() != 1 {
		t.Fatalf("model requests = %d, want 1", server.RequestCount())
	}
	if authorization := server.Request(0).Header.Get("authorization"); authorization != "" {
		t.Fatalf("the local route sent an authorization header: %q", authorization)
	}
	// The local telemetry line proves the latency/cost log contract end to end.
	telemetryPath := filepath.Join(cacheRoot, "logs", "local-turns.jsonl")
	contents, err := os.ReadFile(telemetryPath)
	if err != nil {
		t.Fatalf("read local telemetry: %v", err)
	}
	scanner := bufio.NewScanner(strings.NewReader(string(contents)))
	var entry local.TurnEntry
	lines := 0
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) == "" {
			continue
		}
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			t.Fatalf("decode telemetry line: %v", err)
		}
		lines++
	}
	if lines != 1 {
		t.Fatalf("telemetry lines = %d, want 1", lines)
	}
	if entry.Route != local.LocalRouteName || entry.SessionID != sessionID {
		t.Fatalf("telemetry entry = %+v", entry)
	}
	if entry.CostUSD != 0 || entry.OutputTokens != 3 || entry.PromptTokens != 49 {
		t.Fatalf("telemetry tokens = %+v", entry)
	}
	if entry.WallMillis < 0 || entry.TTFTMillis < 0 {
		t.Fatalf("telemetry timing = %+v", entry)
	}
	// The session journal records the local route, not the remote default.
	journalPath := findSessionJournal(t, home)
	_, journalEvents, loadErr := journal.LoadFile(journalPath)
	if loadErr != nil {
		t.Fatalf("read session journal: %v", loadErr)
	}
	foundLocalSelection := false
	for _, event := range journalEvents {
		if event.Type != "model/selection" {
			continue
		}
		var data struct {
			Provider string `json:"provider"`
		}
		if err := json.Unmarshal(event.Data, &data); err == nil && data.Provider == local.LocalRouteName {
			foundLocalSelection = true
		}
	}
	if !foundLocalSelection {
		t.Fatal("the session journal has no local-llama-cpp model/selection row")
	}
}

func TestChatProviderLocalRequiresLoopbackCLI(t *testing.T) {
	home := t.TempDir()
	code, stdout, _ := runChatCLI(t, "", "chat", "--headless", "--json", "--home", home,
		"--provider", "local", "--base-url", "https://api.deepseek.com/anthropic", "task")
	if code != exitUsage {
		t.Fatalf("local provider with a remote base URL: code=%d", code)
	}
	if !strings.Contains(stdout, "loopback") {
		t.Fatalf("usage error must name the loopback rule: %s", stdout)
	}
}

func TestChatFallbackRemoteRequiresLocalProviderCLI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DEEPSEEK_API_KEY", "test-key")
	code, stdout, _ := runChatCLI(t, "", "chat", "--headless", "--json", "--home", home,
		"--fallback-remote", "task")
	if code != exitUsage || !strings.Contains(stdout, "--provider local") {
		t.Fatalf("fallback without local provider: code=%d stdout=%s", code, stdout)
	}
}

func TestChatLocalFallbackRemoteCLI(t *testing.T) {
	// The local endpoint is a closed loopback port, so the pre-turn health probe
	// fails and the turn must run on the remote fallback route.
	dead := httptest.NewServer(nil)
	deadURL := dead.URL
	dead.Close()
	remote := mockllm.NewServer(mockllm.TextResponse("the remote fallback answered", mockllm.Usage{Input: 5, Output: 3}))
	defer remote.Close()
	home := t.TempDir()
	cacheRoot := filepath.Join(t.TempDir(), "local-cache")
	t.Setenv("DEEPSEEK_API_KEY", "remote-test-key")
	code, _, stderr := localCLI(t, cacheRoot,
		"chat", "--headless", "--json", "--home", home,
		"--provider", "local", "--base-url", deadURL,
		"--fallback-remote", "--fallback-base-url", remote.URL(), "--fallback-model", "deepseek-flash",
		"say hello")
	if code != exitOK {
		t.Fatalf("local fallback turn: code=%d stderr=%q", code, stderr)
	}
	if remote.RequestCount() != 1 {
		t.Fatalf("remote requests = %d, want 1", remote.RequestCount())
	}
	if authorization := remote.Request(0).Header.Get("authorization"); authorization != "Bearer remote-test-key" {
		t.Fatalf("remote authorization = %q", authorization)
	}
	if _, err := os.Stat(filepath.Join(cacheRoot, "logs", "local-turns.jsonl")); !os.IsNotExist(err) {
		t.Fatal("a remote fallback turn wrote local telemetry")
	}
}

// findSessionJournal locates the single v4 journal under a workshop home.
func findSessionJournal(t *testing.T, home string) string {
	t.Helper()
	var matches []string
	err := filepath.WalkDir(home, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".jsonl.zstd") {
			matches = append(matches, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk workshop home: %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("session journals found = %d, want 1 (%v)", len(matches), matches)
	}
	return matches[0]
}
