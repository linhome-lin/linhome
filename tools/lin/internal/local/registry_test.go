package local

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
)

func TestPinnedRegistryMatchesPrototype(t *testing.T) {
	models := Models()
	if len(models) < 2 {
		t.Fatalf("registry has %d models, want at least the two pinned Qwen2.5 presets", len(models))
	}
	smoke, err := LookupModel("smoke")
	if err != nil {
		t.Fatalf("LookupModel(smoke): %v", err)
	}
	if smoke.Repo != "Qwen/Qwen2.5-0.5B-Instruct-GGUF" || smoke.File != "qwen2.5-0.5b-instruct-q4_k_m.gguf" {
		t.Fatalf("smoke spec = %+v", smoke)
	}
	if smoke.Size != 491400032 {
		t.Errorf("smoke size = %d, want 491400032", smoke.Size)
	}
	const smokeSHA = "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db"
	if smoke.SHA256 != smokeSHA {
		t.Errorf("smoke sha = %q, want %q", smoke.SHA256, smokeSHA)
	}
	if smoke.RepoDirName() != "Qwen2.5-0.5B-Instruct-GGUF" {
		t.Errorf("smoke repo dir = %q", smoke.RepoDirName())
	}
	wantURL := "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/main/qwen2.5-0.5b-instruct-q4_k_m.gguf"
	if got := smoke.ResolveURL(); got != wantURL {
		t.Errorf("smoke resolve URL = %q, want %q", got, wantURL)
	}
	onePointFive, err := LookupModel("qwen2.5-1.5b")
	if err != nil {
		t.Fatalf("LookupModel(qwen2.5-1.5b): %v", err)
	}
	if onePointFive.Size != 1117320736 {
		t.Errorf("1.5B size = %d, want 1117320736", onePointFive.Size)
	}
	seven, err := LookupModel("qwen2.5-7b")
	if err != nil {
		t.Fatalf("LookupModel(qwen2.5-7b): %v", err)
	}
	if seven.Repo != "bartowski/Qwen2.5-7B-Instruct-GGUF" || seven.File != "Qwen2.5-7B-Instruct-Q4_K_M.gguf" {
		t.Fatalf("7B spec = %+v", seven)
	}
	if seven.Size != 4683074240 {
		t.Errorf("7B size = %d, want 4683074240", seven.Size)
	}
	const sevenSHA = "65b8fcd92af6b4fefa935c625d1ac27ea29dcb6ee14589c55a8f115ceaaa1423"
	if seven.SHA256 != sevenSHA {
		t.Errorf("7B sha = %q, want %q", seven.SHA256, sevenSHA)
	}
	if seven.ParamsB < MinCheckpointContinuationParamsB {
		t.Errorf("7B preset params = %.1f, want >= the %.1fB checkpoint tier", seven.ParamsB, MinCheckpointContinuationParamsB)
	}

	variants := RuntimeVariants()
	if len(variants) < 2 {
		t.Fatalf("runtime variants = %d, want cpu and cuda-12.4 entries", len(variants))
	}
	cpu, err := LookupRuntimeVariant("cpu")
	if err != nil {
		t.Fatalf("LookupRuntimeVariant(cpu): %v", err)
	}
	if cpu.AssetName != "llama-b13171-bin-win-cpu-x64.zip" {
		t.Errorf("cpu asset = %q", cpu.AssetName)
	}
	if cpu.Size != 25741203 {
		t.Errorf("cpu zip size = %d, want 25741203", cpu.Size)
	}
	const cpuSHA = "5d91f747a77f5418ba825ec7f6b7a51c31fdbada720a51ad6ba3c3982525fbef"
	if cpu.SHA256 != cpuSHA {
		t.Errorf("cpu zip sha = %q", cpu.SHA256)
	}
	if !cpu.Pinned {
		t.Error("cpu variant must be pinned")
	}
	if got := cpu.DownloadURL(ReleaseTag); got != "https://github.com/ggml-org/llama.cpp/releases/download/b13171/llama-b13171-bin-win-cpu-x64.zip" {
		t.Errorf("cpu download URL = %q", got)
	}
	cuda, err := LookupRuntimeVariant("cuda-12.4")
	if err != nil {
		t.Fatalf("LookupRuntimeVariant(cuda-12.4): %v", err)
	}
	if cuda.Pinned || cuda.SHA256 != "" {
		t.Errorf("cuda variant must be documented as unpinned in this block: %+v", cuda)
	}
	if !strings.Contains(cuda.AssetName, "cuda-12.4") {
		t.Errorf("cuda asset = %q", cuda.AssetName)
	}
}

func TestLookupModelRejectsUnknownAndBlank(t *testing.T) {
	if _, err := LookupModel("nope"); err == nil || !isUsageError(err) {
		t.Fatalf("LookupModel(nope) error = %v, want usage error", err)
	}
	if _, err := LookupModel("  "); err == nil {
		t.Fatal("LookupModel(blank) accepted")
	}
	if _, err := LookupRuntimeVariant("rocm"); err == nil {
		t.Fatal("LookupRuntimeVariant(rocm) accepted")
	}
}

func TestModelPathLayout(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	smoke, _ := LookupModel("smoke")
	want := filepath.Join(cache.Root(), "models", "Qwen2.5-0.5B-Instruct-GGUF", "qwen2.5-0.5b-instruct-q4_k_m.gguf")
	if got := cache.ModelPath(smoke); got != want {
		t.Errorf("ModelPath = %q, want %q", got, want)
	}
	if got := cache.ServerExe("b13171", "cpu"); !strings.HasSuffix(got, filepath.Join("runtime", "b13171-cpu", "llama-server.exe")) {
		t.Errorf("ServerExe = %q", got)
	}
	if got := cache.LatestRecordPath(); !strings.HasSuffix(got, filepath.Join("run", "latest.json")) {
		t.Errorf("LatestRecordPath = %q", got)
	}
}

func TestSafePathRefusesLiveHomes(t *testing.T) {
	liveHome := t.TempDir()
	t.Setenv("DSH_HOME", liveHome)
	if _, err := SafePath(filepath.Join(liveHome, "sessions"), "test path"); err == nil || !isRefusal(err) {
		t.Fatalf("SafePath under DSH_HOME error = %v, want refusal", err)
	}
	if _, err := SafePath(liveHome, "cache root"); err == nil || !isRefusal(err) {
		t.Fatalf("SafePath equal to DSH_HOME error = %v, want refusal", err)
	}
	for _, live := range []string{`C:\Linhome\home\workspace`, `C:\Linhome\app\cache`} {
		if _, err := SafePath(live, "test path"); err == nil || !isRefusal(err) {
			t.Fatalf("SafePath(%s) error = %v, want refusal", live, err)
		}
	}
	if _, err := NewCache(liveHome); err == nil {
		t.Fatal("NewCache accepted the live DSH home")
	}
	safe, err := SafePath(filepath.Join(t.TempDir(), "cache"), "cache root")
	if err != nil {
		t.Fatalf("SafePath(temp) error = %v", err)
	}
	if !filepath.IsAbs(safe) {
		t.Fatalf("SafePath(temp) = %q, want absolute", safe)
	}
}

func TestDefaultCacheRootHonorsEnv(t *testing.T) {
	want := filepath.Join(t.TempDir(), "custom-cache")
	t.Setenv("LIN_LOCAL_CACHE", want)
	if got := DefaultCacheRoot(); got != want {
		t.Errorf("DefaultCacheRoot = %q, want %q", got, want)
	}
}

func TestValidateLoopbackURL(t *testing.T) {
	valid := []string{
		"http://127.0.0.1:8080",
		"http://localhost:18080/",
		"http://127.0.0.1:65000",
	}
	for _, value := range valid {
		if _, err := ValidateLoopbackURL(value); err != nil {
			t.Errorf("ValidateLoopbackURL(%q) error = %v", value, err)
		}
	}
	invalid := []struct {
		value string
		want  string
	}{
		{"https://127.0.0.1:8080", "plain HTTP"},
		{"http://10.0.0.5:8080", "non-loopback"},
		{"http://example.com:8080", "non-loopback"},
		{"http://127.0.0.1:5363", "live DSH web port"},
		{"http://127.0.0.1:80", "privileged"},
		{"http://127.0.0.1", "must name the port"},
		{"http://user:pass@127.0.0.1:8080", "without credentials"},
		{"http://127.0.0.1:8080/?x=1", "without credentials"},
		{"ftp://127.0.0.1:8080", "plain HTTP"},
	}
	for _, testCase := range invalid {
		_, err := ValidateLoopbackURL(testCase.value)
		if err == nil {
			t.Errorf("ValidateLoopbackURL(%q) accepted", testCase.value)
			continue
		}
		if !strings.Contains(err.Error(), testCase.want) {
			t.Errorf("ValidateLoopbackURL(%q) error = %v, want substring %q", testCase.value, err, testCase.want)
		}
	}
}

func TestRefuseLivePortAndResolveFreePort(t *testing.T) {
	if err := RefuseLivePort(LiveWebPort); err == nil || !isRefusal(err) {
		t.Fatalf("RefuseLivePort(5363) error = %v, want refusal", err)
	}
	if _, err := ResolveFreePort(LiveWebPort); err == nil || !isRefusal(err) {
		t.Fatalf("ResolveFreePort(5363) error = %v, want refusal", err)
	}
	if _, err := ResolveFreePort(80); err == nil || !isRefusal(err) {
		t.Fatalf("ResolveFreePort(80) error = %v, want refusal", err)
	}
	port, err := ResolveFreePort(0)
	if err != nil {
		t.Fatalf("ResolveFreePort(0): %v", err)
	}
	if port < 1024 || port == LiveWebPort {
		t.Fatalf("ephemeral port = %d, want >=1024 and not the live web port", port)
	}
	explicit, err := ResolveFreePort(port)
	if err != nil {
		t.Fatalf("ResolveFreePort(%d) right after release: %v", port, err)
	}
	if explicit != port {
		t.Fatalf("explicit port = %d, want %d", explicit, port)
	}
	if !PortFree(port) {
		t.Fatalf("PortFree(%d) = false after allocation", port)
	}
}

func TestValidateExtraArgsRefusesBindOverrides(t *testing.T) {
	for _, extra := range [][]string{
		{"--host", "0.0.0.0"},
		{"--port=9999"},
		{"-m", "other.gguf"},
		{"--model=other.gguf"},
	} {
		if _, err := validateExtraArgs(extra); err == nil || !isRefusal(err) {
			t.Errorf("validateExtraArgs(%v) error = %v, want refusal", extra, err)
		}
	}
	allowed, err := validateExtraArgs([]string{"--flash-attn", "--batch-size=128"})
	if err != nil {
		t.Fatalf("validateExtraArgs(allowed): %v", err)
	}
	if len(allowed) != 2 {
		t.Fatalf("allowed extra args = %v", allowed)
	}
}

func TestScrubbedEnvironmentRemovesSecrets(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "sk-test")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant")
	t.Setenv("LIN_SOMETHING", "value")
	t.Setenv("LOCAL_RUNTIME_KEEP_ME", "kept")
	environment := scrubbedEnvironment([]string{"LIN_LOCAL_HELPER=1"})
	joined := strings.Join(environment, "\n")
	for _, forbidden := range []string{"DEEPSEEK_API_KEY", "ANTHROPIC_API_KEY", "LIN_SOMETHING"} {
		if strings.Contains(joined, forbidden+"=") {
			t.Errorf("scrubbed environment still carries %s", forbidden)
		}
	}
	if !strings.Contains(joined, "LOCAL_RUNTIME_KEEP_ME=kept") {
		t.Error("scrubbed environment dropped a non-secret variable")
	}
	if !strings.Contains(joined, "LIN_LOCAL_HELPER=1") {
		t.Error("scrubbed environment dropped the explicit extra environment")
	}
}

func TestBuildStartPlanArgsMatchPrototype(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	smoke, _ := LookupModel("smoke")
	plan, err := BuildStartPlan(ServerConfig{
		Cache:     cache,
		ModelSpec: &smoke,
		Threads:   8,
		CtxSize:   4096,
		Alias:     "local-model",
	})
	if err != nil {
		t.Fatalf("BuildStartPlan: %v", err)
	}
	want := []string{
		"-m", plan.ModelPath,
		"--host", "127.0.0.1",
		"--port", itoa(plan.Port),
		"-c", "4096",
		"-t", "8",
		"-ngl", "0",
		"--alias", "local-model",
		"--jinja",
	}
	if strings.Join(plan.Args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %v\nwant %v", plan.Args, want)
	}
	if plan.BaseURL != "http://127.0.0.1:"+itoa(plan.Port) {
		t.Fatalf("base URL = %q", plan.BaseURL)
	}
	if plan.ModelSHA256 != smoke.SHA256 {
		t.Fatalf("plan model sha = %q", plan.ModelSHA256)
	}
}

func TestBuildStartPlanRefusals(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	smoke, _ := LookupModel("smoke")
	cases := []ServerConfig{
		{Cache: cache, ModelSpec: &smoke, Port: LiveWebPort},
		{Cache: cache, ModelSpec: &smoke, Port: 80},
		{Cache: cache, ModelSpec: &smoke, Host: "0.0.0.0"},
		{Cache: cache, ModelSpec: &smoke, CtxSize: 128},
		{Cache: cache, ModelSpec: &smoke, Threads: -1},
		{Cache: cache, ModelSpec: &smoke, GPULayers: -1},
		{Cache: cache, ModelSpec: &smoke, Alias: "bad alias"},
		{Cache: cache, ModelSpec: &smoke, ExtraArgs: []string{"--port", "9999"}},
	}
	for index, config := range cases {
		if _, err := BuildStartPlan(config); err == nil {
			t.Errorf("case %d: BuildStartPlan accepted %+v", index, config)
		}
	}
}

// isUsageError reports whether err is classified as a usage/invalid-input error.
func isUsageError(err error) bool { return journal.IsUsage(err) }

// isRefusal reports whether err is classified as a safety refusal.
func isRefusal(err error) bool { return journal.IsRefusal(err) }
