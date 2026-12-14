package local

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Host facts for tests: fixed numbers, no real disk, memory, or port probes.
func testHostFacts(diskFree, memoryAvailable int64) HostFacts {
	return HostFacts{
		DiskFree:        func(string) (int64, error) { return diskFree, nil },
		MemoryAvailable: func() (int64, error) { return memoryAvailable, nil },
		PortFree:        func(int) bool { return true },
		VersionProbe: func(context.Context, string) (string, error) {
			return "version: 1.1.1-dev (build 13171, commit 88405c1af)\nbuilt with the lin test harness\n", nil
		},
	}
}

// testPreflightCache returns an empty cache under a temp directory.
func testPreflightCache(t *testing.T) *Cache {
	t.Helper()
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	return cache
}

// findCheck returns the named check row or fails the test.
func findCheck(t *testing.T, report PreflightReport, name string) PreflightCheck {
	t.Helper()
	for _, check := range report.Checks {
		if check.Name == name {
			return check
		}
	}
	t.Fatalf("preflight report has no %q check: %+v", name, report.Checks)
	return PreflightCheck{}
}

// registryModel returns a pinned preset by name.
func registryModel(t *testing.T, name string) ModelSpec {
	t.Helper()
	spec, err := LookupModel(name)
	if err != nil {
		t.Fatalf("LookupModel(%q): %v", name, err)
	}
	return spec
}

// writeCachedModel writes contents into the cache destination for spec.
func writeCachedModel(t *testing.T, cache *Cache, spec ModelSpec, contents []byte) string {
	t.Helper()
	path := cache.ModelPath(spec)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir model cache: %v", err)
	}
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatalf("write cached model: %v", err)
	}
	return path
}

// TestCheckFetchRegistryModelsPass pins that the preflight accepts every model
// kept in the pinned registry (existing models must keep working).
func TestCheckFetchRegistryModelsPass(t *testing.T) {
	cache := testPreflightCache(t)
	for _, model := range Models() {
		model := model
		report := RunPreflight(context.Background(), PreflightRequest{
			Cache: cache, Phase: PhaseFetch, Model: &model,
			Options: PreflightOptions{Host: testHostFacts(1<<40, 1<<40)},
		})
		if err := report.Err(); err != nil {
			t.Fatalf("preflight rejected registry model %q: %v", model.Name, err)
		}
		if len(report.Checks) < 6 {
			t.Fatalf("registry model %q preflight has only %d checks", model.Name, len(report.Checks))
		}
		for _, name := range []string{CheckArtifactSize, CheckSHA256Pinned, CheckLicenseRecorded, CheckArtifactURL, CheckCacheFence, CheckDiskSpace} {
			if check := findCheck(t, report, name); check.Status != StatusPass {
				t.Errorf("registry model %q check %q = %s: %s", model.Name, name, check.Status, check.Detail)
			}
		}
	}
}

// TestCheckFetchDiskShortfall injects a small free-disk number and pins the
// exact shortfall the report reports.
func TestCheckFetchDiskShortfall(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "qwen2.5-7b")
	const free = int64(1 << 20)
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &model,
		Options: PreflightOptions{Host: testHostFacts(free, 1<<40)},
	})
	check := findCheck(t, report, CheckDiskSpace)
	if check.Status != StatusFail || check.Class != ClassRuntime {
		t.Fatalf("disk check = %+v, want FAIL runtime", check)
	}
	wanted := model.Size + DiskSafetyMarginBytes
	if check.RequiredBytes != wanted {
		t.Errorf("required bytes = %d, want %d", check.RequiredBytes, wanted)
	}
	if check.AvailableBytes != free {
		t.Errorf("available bytes = %d, want %d", check.AvailableBytes, free)
	}
	if check.ShortfallBytes != wanted-free {
		t.Errorf("shortfall = %d, want %d", check.ShortfallBytes, wanted-free)
	}
	if !strings.Contains(check.Detail, "short by") {
		t.Errorf("disk detail = %q, want the exact shortfall", check.Detail)
	}
	if err := report.Err(); err == nil || isDataError(err) || isRefusal(err) {
		t.Fatalf("disk shortfall error = %v, want an unclassified runtime error", err)
	}
}

// TestCheckFetchCachedArtifactNeedsNoDiskSpace pins the openset behavior of
// asking only for the room a download needs, not for an already-present model.
func TestCheckFetchCachedArtifactNeedsNoDiskSpace(t *testing.T) {
	cache := testPreflightCache(t)
	contents := []byte("already verified model bytes")
	spec := ModelSpec{
		Name: "cached", Repo: "test/cached", File: "model.gguf", Revision: "main",
		Size: int64(len(contents)), SHA256: sha256HexOf(contents), Quant: "Q4_K_M",
	}
	writeCachedModel(t, cache, spec, contents)
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &spec,
		Options: PreflightOptions{Host: testHostFacts(0, 1<<40)},
	})
	if err := report.Err(); err != nil {
		t.Fatalf("cached artifact preflight failed on a full disk: %v", err)
	}
	if check := findCheck(t, report, CheckDiskSpace); check.Status != StatusPass {
		t.Fatalf("cached disk check = %+v, want PASS", check)
	}
}

// TestCheckFetchUnpinnedDigest covers the digest/revision metadata checks.
func TestCheckFetchUnpinnedDigest(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	unpinned := model
	unpinned.SHA256 = ""

	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &unpinned,
		Options: PreflightOptions{Host: testHostFacts(1<<40, 1<<40)},
	})
	check := findCheck(t, report, CheckSHA256Pinned)
	if check.Status != StatusFail || check.Class != ClassData {
		t.Fatalf("unpinned sha check = %+v, want FAIL data", check)
	}
	if err := report.Err(); !isDataError(err) {
		t.Fatalf("unpinned digest error = %v, want data error", err)
	}

	// --allow-unpinned downgrades the missing digest to a warning, not a block.
	allowed := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &unpinned, AllowUnpinned: true,
		Options: PreflightOptions{Host: testHostFacts(1<<40, 1<<40)},
	})
	if err := allowed.Err(); err != nil {
		t.Fatalf("--allow-unpinned preflight still failed: %v", err)
	}
	if check := findCheck(t, allowed, CheckSHA256Pinned); check.Status != StatusWarn {
		t.Fatalf("--allow-unpinned sha check = %+v, want WARN", check)
	}

	malformed := model
	malformed.SHA256 = "not-a-digest"
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &malformed,
		Options: PreflightOptions{Host: testHostFacts(1<<40, 1<<40)},
	})
	if check := findCheck(t, report, CheckSHA256Pinned); check.Status != StatusFail || !strings.Contains(check.Detail, "malformed") {
		t.Fatalf("malformed sha check = %+v", check)
	}
}

// TestCheckFetchLicenseAndRevisionMetadata covers the registry-metadata checks:
// a preset must record its license and URL, and a mutable revision without a
// digest cannot be trusted.
func TestCheckFetchLicenseAndRevisionMetadata(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	broken := model
	broken.License = ""
	broken.LicenseURL = "http://example.com/license"
	broken.Revision = ""
	broken.SHA256 = ""
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &broken,
		Options: PreflightOptions{Host: testHostFacts(1<<40, 1<<40)},
	})
	license := findCheck(t, report, CheckLicenseRecorded)
	if license.Status != StatusFail || license.Class != ClassData {
		t.Fatalf("missing license check = %+v, want FAIL data", license)
	}
	revision := findCheck(t, report, CheckRevisionPinned)
	if revision.Status != StatusFail || revision.Class != ClassData {
		t.Fatalf("missing revision check = %+v, want FAIL data", revision)
	}
	if err := report.Err(); !isDataError(err) {
		t.Fatalf("metadata error = %v, want data error", err)
	}

	// A mutable revision with a pinned digest is a warning (the digest is the
	// trust anchor), which is the shape of every existing registry entry.
	ok := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &model,
		Options: PreflightOptions{Host: testHostFacts(1<<40, 1<<40)},
	})
	if err := ok.Err(); err != nil {
		t.Fatalf("pinned registry entry failed: %v", err)
	}
	if check := findCheck(t, ok, CheckRevisionPinned); check.Status != StatusWarn {
		t.Fatalf("mutable-revision check = %+v, want WARN", check)
	}
}

// TestCheckFetchLivePathRefused pins the live-home fence in the fetch phase.
func TestCheckFetchLivePathRefused(t *testing.T) {
	liveHome := t.TempDir()
	t.Setenv("DSH_HOME", liveHome)
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &model,
		ModelPath: filepath.Join(liveHome, "models", "model.gguf"),
		Options:   PreflightOptions{Host: testHostFacts(1<<40, 1<<40)},
	})
	check := findCheck(t, report, CheckCacheFence)
	if check.Status != StatusFail || check.Class != ClassRefusal {
		t.Fatalf("live cache path check = %+v, want FAIL refusal", check)
	}
	if err := report.Err(); !isRefusal(err) {
		t.Fatalf("live path error = %v, want refusal", err)
	}
}

// TestCheckFetchOffline pins the offline fetch rule: only a present cache is
// acceptable and nothing may be downloaded.
func TestCheckFetchOffline(t *testing.T) {
	cache := testPreflightCache(t)
	contents := []byte("offline model bytes")
	spec := ModelSpec{
		Name: "offline", Repo: "test/offline", File: "model.gguf", Revision: "main",
		Size: int64(len(contents)), SHA256: sha256HexOf(contents), Quant: "Q4_K_M",
	}
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &spec, Offline: true,
		Options: PreflightOptions{Host: testHostFacts(1<<40, 1<<40)},
	})
	check := findCheck(t, report, CheckOfflineCache)
	if check.Status != StatusFail || !strings.Contains(check.Detail, "offline") {
		t.Fatalf("offline missing-cache check = %+v", check)
	}
	if err := report.Err(); !isDataError(err) {
		t.Fatalf("offline error = %v, want data error", err)
	}

	writeCachedModel(t, cache, spec, contents)
	present := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &spec, Offline: true,
		Options: PreflightOptions{Host: testHostFacts(1<<40, 1<<40)},
	})
	if err := present.Err(); err != nil {
		t.Fatalf("offline present-cache preflight failed: %v", err)
	}
	if check := findCheck(t, present, CheckOfflineCache); check.Status != StatusPass {
		t.Fatalf("offline present-cache check = %+v, want PASS", check)
	}
}

// TestCheckStartRAMFloor pins the exact RAM floor and shortfall.
func TestCheckStartRAMFloor(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "qwen2.5-7b")
	const ctxSize = 8192
	required := model.RAMFloorBytes(model.Size, ctxSize) + RAMSafetyMarginBytes
	available := required - 4096
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, CtxSize: ctxSize,
		Options: PreflightOptions{Host: testHostFacts(1<<40, available)},
	})
	check := findCheck(t, report, CheckRAMFloor)
	if check.Status != StatusFail || check.Class != ClassRuntime {
		t.Fatalf("RAM check = %+v, want FAIL runtime", check)
	}
	if check.RequiredBytes != required {
		t.Errorf("required RAM = %d, want %d (weights + KV + overhead + margin)", check.RequiredBytes, required)
	}
	if check.AvailableBytes != available {
		t.Errorf("available RAM = %d, want %d", check.AvailableBytes, available)
	}
	if check.ShortfallBytes != 4096 {
		t.Errorf("RAM shortfall = %d, want 4096", check.ShortfallBytes)
	}
	if !strings.Contains(check.Detail, "short by") || !strings.Contains(check.Detail, "KV at context 8192") {
		t.Errorf("RAM detail = %q, want the floor breakdown", check.Detail)
	}
	if err := report.Err(); err == nil || isDataError(err) || isRefusal(err) {
		t.Fatalf("RAM error = %v, want an unclassified runtime error", err)
	}
}

// TestCheckStartOccupiedPort binds a real loopback port and expects the
// availability check to refuse it, then pass once it is released.
func TestCheckStartOccupiedPort(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("bind test listener: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	facts := HostFacts{
		DiskFree:        func(string) (int64, error) { return 1 << 40, nil },
		MemoryAvailable: func() (int64, error) { return 1 << 40, nil },
		VersionProbe:    testHostFacts(0, 0).VersionProbe,
	}
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, Port: port,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	check := findCheck(t, report, CheckPortAvailable)
	if check.Status != StatusFail || check.Class != ClassRuntime || !strings.Contains(check.Detail, "not available") {
		t.Fatalf("occupied-port check = %+v, want FAIL runtime", check)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	freed := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, Port: port,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	if check := findCheck(t, freed, CheckPortAvailable); check.Status != StatusPass {
		t.Fatalf("free-port check = %+v, want PASS", check)
	}
}

// TestCheckStartLivePortAndHost pins the live DSH port, privileged-port, and
// non-loopback host refusals.
func TestCheckStartLivePortAndHost(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	facts := testHostFacts(1<<40, 1<<40)
	for _, port := range []int{LiveWebPort, 80} {
		report := RunPreflight(context.Background(), PreflightRequest{
			Cache: cache, Phase: PhaseStart, Model: &model, Port: port,
			Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
		})
		if check := findCheck(t, report, CheckLivePort); check.Status != StatusFail || check.Class != ClassRefusal {
			t.Fatalf("port %d check = %+v, want FAIL refusal", port, check)
		}
		if err := report.Err(); !isRefusal(err) {
			t.Fatalf("port %d error = %v, want refusal", port, err)
		}
	}
	hostReport := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, Host: "0.0.0.0",
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	if check := findCheck(t, hostReport, CheckLoopbackHost); check.Status != StatusFail || check.Class != ClassRefusal {
		t.Fatalf("non-loopback host check = %+v, want FAIL refusal", check)
	}
}

// TestCheckStartEngineCompatibility pins the ternary/fork refusal: a model whose
// weights require the PrismML fork must not load on the stock llama.cpp runtime.
func TestCheckStartEngineCompatibility(t *testing.T) {
	cache := testPreflightCache(t)
	ternary := ModelSpec{
		Name: "bonsai", Repo: "prism-ml/Ternary-Bonsai-2-27B-gguf", File: "Ternary-Bonsai-2-27B-PTQ1_0.gguf",
		Revision: "main", Size: 5946648928, SHA256: strings.Repeat("a", 64), Quant: "PTQ1_0",
		Family: "Qwen3.8", ParamsB: 27, CtxHint: 8192,
		Engine: EnginePrismMLLlamaCPP, MaxCtx: 262144, Layers: 64, KVHeads: 8, HeadDim: 128,
		License: "Apache-2.0", LicenseURL: "https://huggingface.co/prism-ml/Ternary-Bonsai-2-27B-gguf",
		RequiredFlags: []string{"--jinja"}, FromRegistry: true,
	}
	cpu, err := LookupRuntimeVariant("cpu")
	if err != nil {
		t.Fatalf("LookupRuntimeVariant(cpu): %v", err)
	}
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &ternary, RuntimeVariant: &cpu,
		Options: PreflightOptions{Host: testHostFacts(1<<40, 1<<40), SkipVersionProbe: true},
	})
	family := findCheck(t, report, CheckEngineFamily)
	if family.Status != StatusFail || family.Class != ClassData {
		t.Fatalf("engine family check = %+v, want FAIL data", family)
	}
	if !strings.Contains(family.Detail, EnginePrismMLLlamaCPP) {
		t.Errorf("engine family detail = %q, want the required engine name", family.Detail)
	}
	quant := findCheck(t, report, CheckQuantization)
	if quant.Status != StatusFail || quant.Class != ClassData {
		t.Fatalf("quantization check = %+v, want FAIL data", quant)
	}
	if err := report.Err(); !isDataError(err) {
		t.Fatalf("engine mismatch error = %v, want data error", err)
	}
}

// TestCheckStartEngineVersionTooOld pins the minimum-engine-build refusal.
func TestCheckStartEngineVersionTooOld(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	model.MinEngineTag = "b99999"
	cpu, err := LookupRuntimeVariant("cpu")
	if err != nil {
		t.Fatalf("LookupRuntimeVariant(cpu): %v", err)
	}
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &cpu, RuntimeTag: ReleaseTag,
		Options: PreflightOptions{Host: testHostFacts(1<<40, 1<<40), SkipVersionProbe: true},
	})
	check := findCheck(t, report, CheckEngineVersion)
	if check.Status != StatusFail || check.Class != ClassData {
		t.Fatalf("engine version check = %+v, want FAIL data", check)
	}
	if !strings.Contains(check.Detail, "older") {
		t.Errorf("engine version detail = %q", check.Detail)
	}
}

// TestCheckStartBadModelArtifact pins the wrong-size and wrong-digest refusals.
func TestCheckStartBadModelArtifact(t *testing.T) {
	cache := testPreflightCache(t)
	contents := []byte("synthetic model bytes")
	spec := ModelSpec{
		Name: "artifact", Repo: "test/artifact", File: "model.gguf", Revision: "main",
		Size: int64(len(contents)), SHA256: sha256HexOf(contents), Quant: "Q4_K_M",
	}
	path := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatalf("write model: %v", err)
	}
	facts := testHostFacts(1<<40, 1<<40)

	wrongSize := spec
	wrongSize.Size = int64(len(contents)) + 1
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &wrongSize, ModelPath: path,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	check := findCheck(t, report, CheckModelArtifact)
	if check.Status != StatusFail || check.Class != ClassData || !strings.Contains(check.Detail, "size mismatch") {
		t.Fatalf("wrong-size model check = %+v", check)
	}

	wrongDigest := spec
	wrongDigest.SHA256 = strings.Repeat("f", 64)
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &wrongDigest, ModelPath: path,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true, VerifyDigest: true},
	})
	check = findCheck(t, report, CheckModelArtifact)
	if check.Status != StatusFail || check.Class != ClassData || !strings.Contains(check.Detail, "SHA-256 mismatch") {
		t.Fatalf("wrong-digest model check = %+v", check)
	}
	if err := report.Err(); !isDataError(err) {
		t.Fatalf("wrong-digest error = %v, want data error", err)
	}
}

// TestCheckStartRuntimeVersion pins the installed llama-server build check: a
// mismatched build is refused, an unreadable version is only a warning.
func TestCheckStartRuntimeVersion(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	cpu, err := LookupRuntimeVariant("cpu")
	if err != nil {
		t.Fatalf("LookupRuntimeVariant(cpu): %v", err)
	}
	exe := filepath.Join(t.TempDir(), "llama-server.exe")
	if err := os.WriteFile(exe, []byte("fake llama-server"), 0o644); err != nil {
		t.Fatalf("write fake exe: %v", err)
	}
	facts := testHostFacts(1<<40, 1<<40)
	facts.VersionProbe = func(context.Context, string) (string, error) {
		return "version: 9.9.9-dev (build 9999, commit deadbeef)\nbuilt with Clang\n", nil
	}
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &cpu,
		RuntimeTag: ReleaseTag, ServerExe: exe,
		Options: PreflightOptions{Host: facts},
	})
	check := findCheck(t, report, CheckRuntimeArtifact)
	if check.Status != StatusFail || check.Class != ClassData {
		t.Fatalf("runtime version check = %+v, want FAIL data", check)
	}
	if !strings.Contains(check.Detail, "build 9999") {
		t.Errorf("runtime version detail = %q", check.Detail)
	}

	facts.VersionProbe = func(context.Context, string) (string, error) {
		return "", os.ErrPermission
	}
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &cpu,
		RuntimeTag: ReleaseTag, ServerExe: exe,
		Options: PreflightOptions{Host: facts},
	})
	if check := findCheck(t, report, CheckRuntimeArtifact); check.Status != StatusWarn {
		t.Fatalf("unreadable-version check = %+v, want WARN", check)
	}
	if err := report.Err(); err != nil {
		t.Fatalf("unreadable version must not block the start: %v", err)
	}
}

// TestCheckStartLivePathRefused pins the start-phase live-home fence.
func TestCheckStartLivePathRefused(t *testing.T) {
	liveHome := t.TempDir()
	t.Setenv("DSH_HOME", liveHome)
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	cpu, err := LookupRuntimeVariant("cpu")
	if err != nil {
		t.Fatalf("LookupRuntimeVariant(cpu): %v", err)
	}
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &cpu,
		ModelPath: filepath.Join(liveHome, "model.gguf"),
		Options:   PreflightOptions{Host: testHostFacts(1<<40, 1<<40), SkipVersionProbe: true},
	})
	check := findCheck(t, report, CheckLivePath)
	if check.Status != StatusFail || check.Class != ClassRefusal {
		t.Fatalf("live model path check = %+v, want FAIL refusal", check)
	}
	if err := report.Err(); !isRefusal(err) {
		t.Fatalf("live path error = %v, want refusal", err)
	}
}

// TestCheckStartContextWindow pins the -c window checks: below the launcher
// minimum is a usage failure, above the trained window is a warning.
func TestCheckStartContextWindow(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	facts := testHostFacts(1<<40, 1<<40)
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, CtxSize: MinCtxSize - 1,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	check := findCheck(t, report, CheckContextWindow)
	if check.Status != StatusFail || check.Class != ClassUsage {
		t.Fatalf("small-context check = %+v, want FAIL usage", check)
	}
	if err := report.Err(); !isUsageError(err) {
		t.Fatalf("small-context error = %v, want usage error", err)
	}

	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, CtxSize: model.MaxCtx + 1,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	if check := findCheck(t, report, CheckContextWindow); check.Status != StatusWarn {
		t.Fatalf("oversized-context check = %+v, want WARN", check)
	}
	if err := report.Err(); err != nil {
		t.Fatalf("oversized context must not block: %v", err)
	}
}

// TestCheckStartRequiredFlags pins the required-flag gating.
func TestCheckStartRequiredFlags(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	model.RequiredFlags = []string{"--jinja", "--reasoning-format"}
	facts := testHostFacts(1<<40, 1<<40)
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	check := findCheck(t, report, CheckRequiredFlags)
	if check.Status != StatusFail || !strings.Contains(check.Detail, "--reasoning-format") {
		t.Fatalf("missing-flag check = %+v, want FAIL naming the flag", check)
	}

	covered := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model,
		ExtraArgs: []string{"--reasoning-format=deepseek"},
		Options:   PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	if check := findCheck(t, covered, CheckRequiredFlags); check.Status != StatusPass {
		t.Fatalf("covered-flag check = %+v, want PASS", check)
	}
}

// TestCheckStartToleratesMissingArtifacts pins the "check before fetch" use
// case: an empty cache yields OK with informational rows, not failures.
func TestCheckStartToleratesMissingArtifacts(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	cpu, err := LookupRuntimeVariant("cpu")
	if err != nil {
		t.Fatalf("LookupRuntimeVariant(cpu): %v", err)
	}
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &cpu,
		Options: PreflightOptions{Host: testHostFacts(1<<40, 1<<40), SkipVersionProbe: true},
	})
	if err := report.Err(); err != nil {
		t.Fatalf("empty-cache check failed: %v", err)
	}
	if check := findCheck(t, report, CheckModelArtifact); check.Status != StatusPass {
		t.Fatalf("missing model check = %+v, want PASS (fetch happens first)", check)
	}
	if check := findCheck(t, report, CheckRuntimeArtifact); check.Status != StatusPass {
		t.Fatalf("missing runtime check = %+v, want PASS (install happens first)", check)
	}
}

// TestCheckPhaseSelection pins --phase behavior and the unknown-phase refusal.
func TestCheckPhaseSelection(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	facts := testHostFacts(1<<40, 1<<40)
	fetchOnly := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &model, Options: PreflightOptions{Host: facts},
	})
	for _, check := range fetchOnly.Checks {
		if check.Phase != PhaseFetch {
			t.Fatalf("fetch phase ran a %s check: %+v", check.Phase, check)
		}
	}
	all := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseAll, Model: &model,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	seen := map[CheckPhase]bool{}
	for _, check := range all.Checks {
		seen[check.Phase] = true
	}
	if !seen[PhaseFetch] || !seen[PhaseStart] {
		t.Fatalf("all-phase report is missing a phase: %+v", all.Checks)
	}
	unknown := RunPreflight(context.Background(), PreflightRequest{Phase: "bogus", Model: &model})
	if err := unknown.Err(); err == nil || !isUsageError(err) {
		t.Fatalf("unknown phase error = %v, want usage error", err)
	}
}

// TestParseEngineBuild pins release-tag parsing, including a fork tag.
func TestParseEngineBuild(t *testing.T) {
	cases := []struct {
		tag   string
		build int
		ok    bool
	}{
		{"b13171", 13171, true},
		{"b11556", 11556, true},
		{"prism-b12368-cefef7c", 12368, true},
		{"prism-b12220-41c86f7", 12220, true},
		{"  b13171  ", 13171, true},
		{"13171", 13171, true},
		{"main", 0, false},
		{"", 0, false},
		{"prism-latest", 0, false},
	}
	for _, testCase := range cases {
		build, ok := ParseEngineBuild(testCase.tag)
		if build != testCase.build || ok != testCase.ok {
			t.Errorf("ParseEngineBuild(%q) = (%d, %v), want (%d, %v)", testCase.tag, build, ok, testCase.build, testCase.ok)
		}
	}
}

// TestParseServerVersion pins the version-output parser for the measured pinned
// build shape and for the fallbacks.
func TestParseServerVersion(t *testing.T) {
	build, version, ok := ParseServerVersion("version: 1.1.1-dev (build 13171, commit 88405c1af)\nbuilt with Clang 22.1.8 for Windows x86_64\n")
	if !ok || build != 13171 || version != "1.1.1-dev" {
		t.Fatalf("ParseServerVersion = (%d, %q, %v)", build, version, ok)
	}
	build, version, ok = ParseServerVersion("llama-server.exe : version: 1.1.1-dev (build 13171, commit 88405c1af)")
	if !ok || build != 13171 {
		t.Fatalf("ParseServerVersion(prefixed) = (%d, %q, %v)", build, version, ok)
	}
	build, _, ok = ParseServerVersion("some wrapper (b13171) output")
	if !ok || build != 13171 {
		t.Fatalf("ParseServerVersion(tag fallback) = (%d, %v)", build, ok)
	}
	if _, _, ok := ParseServerVersion("no version here"); ok {
		t.Fatal("ParseServerVersion accepted output without a version")
	}
}

// TestProbeServerVersionHelper runs the real child-process probe against the
// test stand-in llama-server (offline; no network).
func TestProbeServerVersionHelper(t *testing.T) {
	executable := buildHelperServer(t)
	output, err := probeServerVersion(context.Background(), executable)
	if err != nil {
		t.Fatalf("probeServerVersion: %v", err)
	}
	build, version, ok := ParseServerVersion(output)
	if !ok || build != 13171 || version == "" {
		t.Fatalf("helper version output parsed as (%d, %q, %v): %q", build, version, ok, output)
	}
	wanted, known := ParseEngineBuild(ReleaseTag)
	if !known || build != wanted {
		t.Fatalf("helper build = %d, pinned tag = %s (build %d, known=%v)", build, ReleaseTag, wanted, known)
	}
}

// TestHostProbesReal verifies the platform probes on the test host without
// requiring a specific amount of either resource.
func TestHostProbesReal(t *testing.T) {
	memory, err := AvailableMemoryBytes()
	if err != nil {
		t.Skipf("available memory probe unavailable: %v", err)
	}
	if memory <= 0 {
		t.Fatalf("available memory = %d, want > 0", memory)
	}
	directory := t.TempDir()
	disk, err := FreeDiskSpaceBytes(directory)
	if err != nil {
		t.Skipf("free disk probe unavailable: %v", err)
	}
	if disk <= 0 {
		t.Fatalf("free disk = %d, want > 0", disk)
	}
}

// TestDiskProbePath finds an existing ancestor before the cache tree exists.
func TestDiskProbePath(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c")
	if got := diskProbePath(deep); got != filepath.Clean(root) {
		t.Fatalf("diskProbePath(%s) = %q, want %q", deep, got, filepath.Clean(root))
	}
}

// TestReportClassification pins the report summary and error classification.
func TestReportClassification(t *testing.T) {
	report := PreflightReport{Phase: "start"}
	report.pass("a", PhaseStart, "ok")
	report.warn("b", PhaseStart, "maybe")
	if !report.OK() || report.Err() != nil {
		t.Fatal("a warning-only report must not fail")
	}
	if got := report.Summary(); !strings.Contains(got, "1 warning") {
		t.Fatalf("summary = %q", got)
	}
	report.fail("c", PhaseStart, ClassData, "bad digest")
	if report.OK() {
		t.Fatal("a failing report reported OK")
	}
	if err := report.Err(); !isDataError(err) {
		t.Fatalf("data failure error = %v", err)
	}
	report.fail("d", PhaseStart, ClassRefusal, "live home")
	if err := report.Err(); !isDataError(err) {
		t.Fatalf("first failure must win: %v", err)
	}
	refusalOnly := PreflightReport{Phase: "start"}
	refusalOnly.fail("d", PhaseStart, ClassRefusal, "live home")
	if err := refusalOnly.Err(); !isRefusal(err) {
		t.Fatalf("refusal error = %v", err)
	}
}

// TestFetchModelPreflightBlocksDownload pins the fetch integration: a failed
// preflight refuses before any directory or file is created.
func TestFetchModelPreflightBlocksDownload(t *testing.T) {
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	cache, cacheErr := NewCache(cacheRoot)
	if cacheErr != nil {
		t.Fatalf("NewCache: %v", cacheErr)
	}
	model := registryModel(t, "qwen2.5-7b")
	result, err := FetchModel(context.Background(), model, FetchOptions{
		Cache:     cache,
		Preflight: PreflightOptions{Host: testHostFacts(1<<20, 1<<40)},
	})
	if err == nil {
		t.Fatal("FetchModel accepted a fetch with 1 MiB free disk")
	}
	if !strings.Contains(err.Error(), CheckDiskSpace) {
		t.Fatalf("fetch error = %v, want the disk preflight failure", err)
	}
	if result.Preflight == nil || result.Preflight.OK() {
		t.Fatalf("fetch result preflight = %+v", result.Preflight)
	}
	if _, statErr := os.Stat(cache.Root()); !os.IsNotExist(statErr) {
		t.Fatal("a preflight-refused fetch created the cache tree")
	}
}

// TestFetchModelCachedArtifactPassesPreflight pins that a verified cached model
// needs no download space.
func TestFetchModelCachedArtifactPassesPreflight(t *testing.T) {
	cache := testPreflightCache(t)
	contents := []byte("cached model for the fetch preflight")
	spec := ModelSpec{
		Name: "cached", Repo: "test/cached", File: "model.gguf", Revision: "main",
		Size: int64(len(contents)), SHA256: sha256HexOf(contents), Quant: "Q4_K_M",
	}
	writeCachedModel(t, cache, spec, contents)
	result, err := FetchModel(context.Background(), spec, FetchOptions{
		Cache:     cache,
		Preflight: PreflightOptions{Host: testHostFacts(0, 1<<40)},
	})
	if err != nil {
		t.Fatalf("FetchModel(cached): %v", err)
	}
	if result.Status != "PRESENT" {
		t.Fatalf("cached fetch status = %q", result.Status)
	}
	if result.Preflight == nil || !result.Preflight.OK() {
		t.Fatalf("cached fetch preflight = %+v", result.Preflight)
	}
}

// TestNewServerRunsStartPreflight pins the start integration: NewServer refuses
// on the RAM floor before spawning the child.
func TestNewServerRunsStartPreflight(t *testing.T) {
	cache := testPreflightCache(t)
	executable := buildHelperServer(t)
	modelBytes := []byte("synthetic model bytes for the preflight test")
	modelPath := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(modelPath, modelBytes, 0o644); err != nil {
		t.Fatalf("write model: %v", err)
	}
	spec := ModelSpec{
		Name: "test", Repo: "test/models", File: "model.gguf", Revision: "main",
		Size: int64(len(modelBytes)), SHA256: sha256HexOf(modelBytes), CtxHint: 1024,
	}
	_, err := NewServer(ServerConfig{
		Cache: cache, Exe: executable, Model: modelPath, ModelSpec: &spec,
		Port: 0, CtxSize: 1024, Threads: 2,
		Preflight: PreflightOptions{Host: testHostFacts(1<<40, 1<<20), SkipVersionProbe: true},
	})
	if err == nil {
		t.Fatal("NewServer accepted a start below the RAM floor")
	}
	if !strings.Contains(err.Error(), CheckRAMFloor) {
		t.Fatalf("NewServer error = %v, want the RAM floor failure", err)
	}
	if isDataError(err) || isRefusal(err) {
		t.Fatalf("RAM floor error = %v, want an unclassified runtime error", err)
	}
}
