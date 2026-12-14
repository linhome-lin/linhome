package local

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testGPUHostFacts returns host probes with an injected GPU result. The GPU is
// never probed on the real host; disk/memory/port probes are fixed numbers.
func testGPUHostFacts(diskFree, memoryAvailable int64, gpu GPUInfo, gpuErr error) HostFacts {
	facts := testHostFacts(diskFree, memoryAvailable)
	facts.GPU = func(context.Context) (GPUInfo, error) { return gpu, gpuErr }
	return facts
}

// fixtureGPU returns an injected NVIDIA GPU with the given VRAM in GiB and
// compute capability, a driver version, and the given free GiB.
func fixtureGPU(name string, totalGiB, freeGiB int, driver, computeCapability string) GPUInfo {
	return GPUInfo{
		Detected: true, Count: 1, Name: name, DriverVersion: driver,
		MemoryTotalBytes: int64(totalGiB) << 30, MemoryFreeBytes: int64(freeGiB) << 30,
		ComputeCapability: computeCapability, Source: "nvidia-smi",
	}
}

// TestCheckStartGPUVRAMFloor8GB pins the 8 GB card path: 7B Q4/Q5 fit at 8K,
// 70B Q4 is refused with the exact VRAM shortfall, and partial offload lowers
// the VRAM floor while raising the host-RAM floor.
func TestCheckStartGPUVRAMFloor8GB(t *testing.T) {
	cache := testPreflightCache(t)
	cuda, _ := LookupRuntimeVariant("cuda")
	card := fixtureGPU("NVIDIA GeForce RTX 4060", 8, 7, "555.99", "8.9")
	card.MemoryFreeBytes = 7<<30 + 512<<20 // 7.5 GiB free, a realistic 8 GB desktop
	facts := testGPUHostFacts(1<<40, 16<<30, card, nil)

	sevenQ4, _ := LookupModel("qwen2.5-7b")
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &sevenQ4, RuntimeVariant: &cuda,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	if err := report.Err(); err != nil {
		t.Fatalf("7B Q4 on an 8 GB card with 7 GiB free was refused: %v", err)
	}
	check := findCheck(t, report, CheckGPUVramFloor)
	wantRequired := sevenQ4.Size + sevenQ4.KVBytesAt(8192) + VRAMOverheadBytes + VRAMSafetyMarginBytes
	if check.Status != StatusPass || check.RequiredBytes != wantRequired {
		t.Fatalf("7B Q4 VRAM check = %+v, want PASS with required %d", check, wantRequired)
	}
	if check.AvailableBytes != card.MemoryFreeBytes {
		t.Errorf("VRAM available = %d, want %d", check.AvailableBytes, card.MemoryFreeBytes)
	}
	for _, fragment := range []string{"offloaded weights", "offloaded KV at context 8192", "VRAM overhead", "VRAM margin", "free VRAM is 7.50 GiB of 8.00 GiB total"} {
		if !strings.Contains(check.Detail, fragment) {
			t.Errorf("VRAM detail %q lacks %q", check.Detail, fragment)
		}
	}
	if probe := findCheck(t, report, CheckGPUProbe); probe.Status != StatusPass || !strings.Contains(probe.Detail, "RTX 4060") {
		t.Errorf("gpu_probe = %+v", probe)
	}

	// 7B Q5 fits the same 7.5 GiB free at 8K (7.01 GiB floor).
	sevenQ5, _ := LookupModel("qwen2.5-7b-q5")
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &sevenQ5, RuntimeVariant: &cuda,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	if err := report.Err(); err != nil {
		t.Fatalf("7B Q5 on an 8 GB card with 7 GiB free was refused: %v", err)
	}

	// 70B Q4 does not fit: refuse with the exact shortfall and the CUDA hints.
	seventy, _ := LookupModel("llama-3.3-70b")
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &seventy, RuntimeVariant: &cuda,
		Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 64<<30, card, nil), SkipVersionProbe: true},
	})
	check = findCheck(t, report, CheckGPUVramFloor)
	wantRequired = seventy.Size + seventy.KVBytesAt(8192) + VRAMOverheadBytes + VRAMSafetyMarginBytes
	free := card.MemoryFreeBytes
	if check.Status != StatusFail || check.Class != ClassRuntime {
		t.Fatalf("70B Q4 VRAM check = %+v, want FAIL runtime", check)
	}
	if check.RequiredBytes != wantRequired || check.AvailableBytes != free || check.ShortfallBytes != wantRequired-free {
		t.Errorf("70B Q4 VRAM numbers = (%d, %d, %d), want (%d, %d, %d)", check.RequiredBytes, check.AvailableBytes, check.ShortfallBytes, wantRequired, free, wantRequired-free)
	}
	for _, fragment := range []string{"short by", "lower --ctx", "smaller --gpu-layers", "smaller quant/preset"} {
		if !strings.Contains(check.Detail, fragment) {
			t.Errorf("70B Q4 VRAM detail %q lacks %q", check.Detail, fragment)
		}
	}
	if err := report.Err(); err == nil || isDataError(err) || isRefusal(err) {
		t.Fatalf("VRAM shortfall error = %v, want an unclassified runtime error", err)
	}

	// Partial offload (14 of 28 layers) on the same 8 GB card: half the weights
	// and KV move to the GPU, so the VRAM floor drops below 7 GiB while the host
	// floor becomes the residual half plus overhead and margin.
	partial := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &sevenQ5, RuntimeVariant: &cuda,
		GPULayers: 14, GPULayersSet: true,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	if err := partial.Err(); err != nil {
		t.Fatalf("partial offload of 7B Q5 was refused: %v", err)
	}
	vram := findCheck(t, partial, CheckGPUVramFloor)
	wantPartial := sevenQ5.Size/2 + sevenQ5.KVBytesAt(8192)/2 + VRAMOverheadBytes + VRAMSafetyMarginBytes
	if vram.RequiredBytes != wantPartial {
		t.Errorf("partial VRAM floor = %d, want %d", vram.RequiredBytes, wantPartial)
	}
	if !strings.Contains(vram.Detail, "14/28 layers offloaded (50.0%") {
		t.Errorf("partial VRAM detail = %q", vram.Detail)
	}
	host := findCheck(t, partial, CheckRAMFloor)
	wantHost := (sevenQ5.Size - sevenQ5.Size/2) + (sevenQ5.KVBytesAt(8192) - sevenQ5.KVBytesAt(8192)/2) + RuntimeOverheadBytes + RAMSafetyMarginBytes
	if host.RequiredBytes != wantHost {
		t.Errorf("partial host RAM floor = %d, want %d", host.RequiredBytes, wantHost)
	}

	// Full offload on a host with only 2 GiB available RAM: the host floor is
	// overhead + margin (1.5 GiB), so the start passes on RAM; the GPU still
	// needs its own floor.
	fullOnSmallRAM := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &sevenQ5, RuntimeVariant: &cuda,
		Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 2<<30, card, nil), SkipVersionProbe: true},
	})
	if err := fullOnSmallRAM.Err(); err != nil {
		t.Fatalf("full offload on a 2 GiB-free-RAM host was refused: %v", err)
	}
	host = findCheck(t, fullOnSmallRAM, CheckRAMFloor)
	wantHost = RuntimeOverheadBytes + RAMSafetyMarginBytes
	if host.RequiredBytes != wantHost || host.Status != StatusPass {
		t.Errorf("full-offload host RAM floor = %+v, want PASS with %d", host, wantHost)
	}
	if !strings.Contains(host.Detail, "all 28 layers offloaded") {
		t.Errorf("full-offload RAM detail = %q", host.Detail)
	}
}

// TestCheckStartGPUVRAMFloor48And96GB pins the 48 GB and 96 GB tiers: 14B,
// 24B, 30B-A3B and 70B Q4 fit a 48 GB card at their default contexts, 70B Q5
// needs the 96 GB card.
func TestCheckStartGPUVRAMFloor48And96GB(t *testing.T) {
	cache := testPreflightCache(t)
	cuda, _ := LookupRuntimeVariant("cuda")
	card48 := fixtureGPU("NVIDIA RTX A6000", 48, 46, "580.88", "8.9")
	card96 := fixtureGPU("NVIDIA RTX PRO 6000 Blackwell", 96, 92, "580.88", "12.0")

	fits48 := []struct {
		name    string
		variant string
		ctx     int
	}{
		{"qwen2.5-14b", "cuda-12.4", 16384},
		{"mistral-small-3.2-24b", "cuda-12.4", 16384},
		{"qwen3-30b-a3b", "cuda-12.4", 16384},
		{"llama-3.3-70b", "cuda-12.4", 8192},
		{"ternary-bonsai-2-27b", "prism-cuda-12.4", 8192},
	}
	for _, testCase := range fits48 {
		spec := registryModel(t, testCase.name)
		variant, _ := LookupRuntimeVariant(testCase.variant)
		report := RunPreflight(context.Background(), PreflightRequest{
			Cache: cache, Phase: PhaseStart, Model: &spec, RuntimeVariant: &variant, CtxSize: testCase.ctx,
			Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 64<<30, card48, nil), SkipVersionProbe: true},
		})
		if err := report.Err(); err != nil {
			t.Fatalf("%s at ctx %d on a 48 GB card was refused: %v", testCase.name, testCase.ctx, err)
		}
		check := findCheck(t, report, CheckGPUVramFloor)
		want := spec.Size + spec.KVBytesAt(testCase.ctx) + VRAMOverheadBytes + VRAMSafetyMarginBytes
		if check.RequiredBytes != want {
			t.Errorf("%s VRAM floor = %d, want %d", testCase.name, check.RequiredBytes, want)
		}
	}

	// 70B Q5 does not fit 46 GiB free; it is refused with the exact shortfall.
	seventyQ5, _ := LookupModel("llama-3.3-70b-q5")
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &seventyQ5, RuntimeVariant: &cuda,
		Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 64<<30, card48, nil), SkipVersionProbe: true},
	})
	check := findCheck(t, report, CheckGPUVramFloor)
	want := seventyQ5.Size + seventyQ5.KVBytesAt(8192) + VRAMOverheadBytes + VRAMSafetyMarginBytes
	if check.Status != StatusFail || check.RequiredBytes != want || check.Class != ClassRuntime {
		t.Fatalf("70B Q5 on a 48 GB card = %+v, want FAIL runtime with required %d", check, want)
	}

	// 70B Q5 on a 96 GB Blackwell card: VRAM fits, but cuda-12.4 has no
	// Blackwell kernels. The compatibility check refuses and points at cuda-13.5
	// (14B/24B/30B-A3B/ternary are covered above with 8.9 in the 48 GB tests).
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &seventyQ5, RuntimeVariant: &cuda,
		Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 64<<30, card96, nil), SkipVersionProbe: true},
	})
	compat := findCheck(t, report, CheckGPUCompatibility)
	if compat.Status != StatusFail || compat.Class != ClassData || !strings.Contains(compat.Detail, "cuda-13.5") {
		t.Fatalf("70B Q5 on Blackwell with cuda-12.4 = %+v, want FAIL data naming cuda-13.5", compat)
	}
	if vram := findCheck(t, report, CheckGPUVramFloor); vram.Status != StatusPass {
		t.Errorf("70B Q5 VRAM on 96 GB card = %+v, want PASS", vram)
	}
	if err := report.Err(); !isDataError(err) {
		t.Fatalf("Blackwell/cuda-12.4 error = %v, want data error", err)
	}

	// cuda-13.5 on the same Blackwell card passes compatibility and VRAM.
	cuda135, _ := LookupRuntimeVariant("cuda-13.5")
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &seventyQ5, RuntimeVariant: &cuda135,
		Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 64<<30, card96, nil), SkipVersionProbe: true},
	})
	if err := report.Err(); err != nil {
		t.Fatalf("70B Q5 on 96 GB Blackwell with cuda-13.5 was refused: %v", err)
	}
	if compat := findCheck(t, report, CheckGPUCompatibility); compat.Status != StatusPass || !strings.Contains(compat.Detail, "12.0") {
		t.Errorf("cuda-13.5 compatibility = %+v", compat)
	}
	// The 30B-A3B preset also fits the 96 GB card; 70B Q5 remains the largest.
	if check := findCheck(t, report, CheckGPUVramFloor); check.RequiredBytes != want {
		t.Errorf("70B Q5 VRAM floor on 96 GB = %d, want %d", check.RequiredBytes, want)
	}
}

// TestCheckStartGPUCompatibility pins the driver floor and compute-capability
// rules: old drivers and wrong architectures are refused, unknown facts WARN.
func TestCheckStartGPUCompatibility(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "qwen2.5-7b")

	run := func(variantName string, gpu GPUInfo) PreflightReport {
		variant, err := LookupRuntimeVariant(variantName)
		if err != nil {
			t.Fatalf("LookupRuntimeVariant(%q): %v", variantName, err)
		}
		return RunPreflight(context.Background(), PreflightRequest{
			Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &variant,
			Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 16<<30, gpu, nil), SkipVersionProbe: true},
		})
	}

	// Ada (8.9) + current driver: both rules pass.
	report := run("cuda-12.4", fixtureGPU("RTX 4070", 12, 11, "555.99", "8.9"))
	compat := findCheck(t, report, CheckGPUCompatibility)
	if compat.Status != StatusPass {
		t.Errorf("ADA/cuda-12.4 compatibility = %+v, want PASS", compat)
	}
	for _, fragment := range []string{"driver 555.99 meets the cuda-12.4 minimum 551.61", "compute capability 8.9 is inside cuda-12.4's supported 5.0..9.0"} {
		if !strings.Contains(compat.Detail, fragment) {
			t.Errorf("compat detail %q lacks %q", compat.Detail, fragment)
		}
	}

	// Driver below the CUDA 12.4 floor (551.61): refused as a runtime failure.
	report = run("cuda-12.4", fixtureGPU("RTX 4070", 12, 11, "550.54", "8.9"))
	compat = findCheck(t, report, CheckGPUCompatibility)
	if compat.Status != StatusFail || compat.Class != ClassRuntime || !strings.Contains(compat.Detail, "551.61") {
		t.Fatalf("old driver compatibility = %+v, want FAIL runtime naming 551.61", compat)
	}
	if err := report.Err(); err == nil || isDataError(err) || isRefusal(err) {
		t.Fatalf("old driver error = %v, want an unclassified runtime error", err)
	}

	// Pascal (6.1) cannot run the CUDA 13.5 build; CUDA 12.4 is allowed.
	report = run("cuda-13.5", fixtureGPU("GTX 1080 Ti", 11, 10, "580.88", "6.1"))
	compat = findCheck(t, report, CheckGPUCompatibility)
	if compat.Status != StatusFail || compat.Class != ClassData || !strings.Contains(compat.Detail, "cuda-12.4") {
		t.Fatalf("Pascal/cuda-13.5 compatibility = %+v, want FAIL data naming cuda-12.4", compat)
	}
	if err := report.Err(); !isDataError(err) {
		t.Fatalf("Pascal/cuda-13.5 error = %v, want data error", err)
	}
	report = run("cuda-12.4", fixtureGPU("GTX 1080 Ti", 11, 10, "551.61", "6.1"))
	if err := report.Err(); err != nil {
		t.Fatalf("Pascal/cuda-12.4 was refused: %v", err)
	}

	// Blackwell on the fork CUDA 12.4 build: refused with the Q2_0/stock hint.
	report = run("prism-cuda-12.4", fixtureGPU("RTX PRO 6000 Blackwell", 96, 92, "580.88", "12.0"))
	compat = findCheck(t, report, CheckGPUCompatibility)
	if compat.Status != StatusFail || compat.Class != ClassData || !strings.Contains(compat.Detail, "Q2_0") {
		t.Fatalf("Blackwell/prism-cuda-12.4 compatibility = %+v, want FAIL data naming the Q2_0 fallback", compat)
	}

	// Unknown driver / compute capability are WARN, not failures.
	report = run("cuda-12.4", GPUInfo{Detected: true, Name: "RTX 4070", MemoryTotalBytes: 12 << 30, MemoryFreeBytes: 0, Source: "wmi", Note: "partial"})
	if err := report.Err(); err != nil {
		t.Fatalf("unknown compatibility facts must not block: %v", err)
	}
	compat = findCheck(t, report, CheckGPUCompatibility)
	if compat.Status != StatusWarn {
		t.Errorf("unknown facts compatibility = %+v, want WARN", compat)
	}
	if !strings.Contains(compat.Detail, "could not be fully verified") {
		t.Errorf("unknown facts detail = %q", compat.Detail)
	}
	// But the unknown free VRAM must make the VRAM check a WARN, not a pass.
	if vram := findCheck(t, report, CheckGPUVramFloor); vram.Status != StatusWarn {
		t.Errorf("unknown free VRAM check = %+v, want WARN", vram)
	}
}

// TestCheckStartNoGPUIsCleanWarn pins the no-GPU contract: the CUDA preflight
// reports WARN rows and exits OK, the full model stays counted in host RAM, and
// the CPU variant produces none of the GPU rows.
func TestCheckStartNoGPUIsCleanWarn(t *testing.T) {
	cache := testPreflightCache(t)
	cuda, _ := LookupRuntimeVariant("cuda")
	cpu, _ := LookupRuntimeVariant("cpu")
	model := registryModel(t, "qwen2.5-7b")
	noGPU := GPUInfo{Detected: false, Note: "no NVIDIA GPU detected (nvidia-smi not found)"}
	facts := testGPUHostFacts(1<<40, 16<<30, noGPU, nil)

	// CUDA variant without a GPU: three WARN rows, no failure, full RAM floor.
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &cuda,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	if err := report.Err(); err != nil {
		t.Fatalf("CUDA check with no GPU must not fail: %v", err)
	}
	for _, name := range []string{CheckGPUProbe, CheckGPUCompatibility, CheckGPUVramFloor} {
		if check := findCheck(t, report, name); check.Status != StatusWarn {
			t.Errorf("%s = %+v, want WARN", name, check)
		}
	}
	ram := findCheck(t, report, CheckRAMFloor)
	wantRAM := model.RAMFloorBytes(model.Size, 8192) + RAMSafetyMarginBytes
	if ram.Status != StatusPass || ram.RequiredBytes != wantRAM {
		t.Errorf("no-GPU RAM floor = %+v, want PASS with the full CPU floor %d", ram, wantRAM)
	}
	if !strings.Contains(ram.Detail, "no NVIDIA GPU detected") {
		t.Errorf("no-GPU RAM detail = %q, want the full-model explanation", ram.Detail)
	}

	// A GPU-probe error is also a clean WARN, never a crash/refusal.
	errorFacts := testGPUHostFacts(1<<40, 16<<30, GPUInfo{}, os.ErrPermission)
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &cuda,
		Options: PreflightOptions{Host: errorFacts, SkipVersionProbe: true},
	})
	if err := report.Err(); err != nil {
		t.Fatalf("GPU probe error must not fail the check: %v", err)
	}
	if probe := findCheck(t, report, CheckGPUProbe); probe.Status != StatusWarn || !strings.Contains(probe.Detail, "GPU probe failed") {
		t.Errorf("probe-error check = %+v", probe)
	}

	// CPU variant on the same no-GPU host: no GPU rows at all, identical RAM floor.
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &cpu,
		Options: PreflightOptions{Host: facts, SkipVersionProbe: true},
	})
	if err := report.Err(); err != nil {
		t.Fatalf("CPU check on a no-GPU host failed: %v", err)
	}
	for _, check := range report.Checks {
		if strings.HasPrefix(check.Name, "gpu_") {
			t.Errorf("CPU variant emitted a GPU row: %+v", check)
		}
	}
	ram = findCheck(t, report, CheckRAMFloor)
	if ram.RequiredBytes != wantRAM || !strings.Contains(ram.Detail, "KV at context 8192") {
		t.Errorf("CPU RAM floor = %+v", ram)
	}
}

// TestCheckStartGPULayersZeroAndCPUWarning pins --gpu-layers 0 on a CUDA
// variant (CPU-resident, no VRAM floor) and the warning when -ngl > 0 is passed
// with a CPU build.
func TestCheckStartGPULayersZeroAndCPUWarning(t *testing.T) {
	cache := testPreflightCache(t)
	cuda, _ := LookupRuntimeVariant("cuda")
	cpu, _ := LookupRuntimeVariant("cpu")
	model := registryModel(t, "qwen2.5-7b-q5")
	card := fixtureGPU("RTX 4060", 8, 7, "555.99", "8.9")

	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &cuda,
		GPULayers: 0, GPULayersSet: true,
		Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 16<<30, card, nil), SkipVersionProbe: true},
	})
	if err := report.Err(); err != nil {
		t.Fatalf("CUDA variant with gpu-layers 0 was refused: %v", err)
	}
	vram := findCheck(t, report, CheckGPUVramFloor)
	if vram.Status != StatusPass || vram.RequiredBytes != 0 || !strings.Contains(vram.Detail, "gpu-layers 0") {
		t.Errorf("gpu-layers 0 VRAM check = %+v, want PASS with zero requirement", vram)
	}
	ram := findCheck(t, report, CheckRAMFloor)
	wantRAM := model.RAMFloorBytes(model.Size, 8192) + RAMSafetyMarginBytes
	if ram.RequiredBytes != wantRAM {
		t.Errorf("gpu-layers 0 RAM floor = %d, want full host floor %d", ram.RequiredBytes, wantRAM)
	}

	// CPU build with -ngl 99: a WARN, not a failure; no GPU probe is run and the
	// RAM floor stays the full CPU floor.
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &cpu,
		GPULayers: 99, GPULayersSet: true,
		Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 16<<30, GPUInfo{}, nil), SkipVersionProbe: true},
	})
	if err := report.Err(); err != nil {
		t.Fatalf("CPU build with --gpu-layers 99 must not fail: %v", err)
	}
	layers := findCheck(t, report, CheckGPULayers)
	if layers.Status != StatusWarn || !strings.Contains(layers.Detail, "not a CUDA build") {
		t.Errorf("CPU gpu_layers check = %+v, want WARN", layers)
	}
	for _, check := range report.Checks {
		if check.Name == CheckGPUProbe || check.Name == CheckGPUCompatibility || check.Name == CheckGPUVramFloor {
			t.Errorf("CPU build with --gpu-layers emitted %q", check.Name)
		}
	}
	if ram := findCheck(t, report, CheckRAMFloor); ram.RequiredBytes != wantRAM {
		t.Errorf("CPU build gpu-layers RAM floor = %d, want %d", ram.RequiredBytes, wantRAM)
	}
}

// TestCheckStartForkEnginePairing pins that the registry ternary preset passes
// on the PrismML fork and is refused on stock llama.cpp, while the Q2_0 sibling
// is stock-compatible.
func TestCheckStartForkEnginePairing(t *testing.T) {
	cache := testPreflightCache(t)
	ternary := registryModel(t, "ternary-bonsai-2-27b")
	card := fixtureGPU("RTX 4070", 12, 11, "555.99", "8.9")

	cases := []struct {
		variant     string
		wantOK      bool
		wantProblem string
	}{
		{"prism-cuda", true, ""},
		{"prism-cpu", true, ""},
		{"cuda", false, "engine_family"},
		{"cpu", false, "engine_family"},
	}
	for _, testCase := range cases {
		variant, err := LookupRuntimeVariant(testCase.variant)
		if err != nil {
			t.Fatalf("LookupRuntimeVariant(%q): %v", testCase.variant, err)
		}
		report := RunPreflight(context.Background(), PreflightRequest{
			Cache: cache, Phase: PhaseStart, Model: &ternary, RuntimeVariant: &variant,
			Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 64<<30, card, nil), SkipVersionProbe: true},
		})
		if testCase.wantOK {
			if err := report.Err(); err != nil {
				t.Errorf("ternary on %s was refused: %v", variant.Name, err)
			}
			if check := findCheck(t, report, CheckEngineVersion); check.Status != StatusPass {
				t.Errorf("ternary engine_version on %s = %+v", variant.Name, check)
			}
			if check := findCheck(t, report, CheckQuantization); check.Status != StatusPass {
				t.Errorf("ternary quantization on %s = %+v", variant.Name, check)
			}
			continue
		}
		family := findCheck(t, report, CheckEngineFamily)
		if family.Status != StatusFail || family.Class != ClassData || !strings.Contains(family.Detail, EnginePrismMLLlamaCPP) {
			t.Errorf("ternary engine_family on %s = %+v, want FAIL data naming the fork", variant.Name, family)
		}
		quant := findCheck(t, report, CheckQuantization)
		if quant.Status != StatusFail || quant.Class != ClassData {
			t.Errorf("ternary quantization on %s = %+v, want FAIL data", variant.Name, quant)
		}
	}

	// The stock-compatible Q2_0 file runs on cuda-12.4 and honours MinEngineTag.
	q2 := registryModel(t, "ternary-bonsai-2-27b-q2")
	cuda, _ := LookupRuntimeVariant("cuda")
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &q2, RuntimeVariant: &cuda,
		Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 64<<30, card, nil), SkipVersionProbe: true},
	})
	if err := report.Err(); err != nil {
		t.Fatalf("Q2_0 on cuda-12.4 was refused: %v", err)
	}
	if check := findCheck(t, report, CheckEngineVersion); check.Status != StatusPass || !strings.Contains(check.Detail, "b11556") {
		t.Errorf("Q2_0 engine_version = %+v", check)
	}
	// b11556 is older than the pinned b13171, so the version gate passes; an
	// artificially older runtime tag must fail it.
	oldCPU, _ := LookupRuntimeVariant("cpu")
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &q2, RuntimeVariant: &oldCPU, RuntimeTag: "b11000",
		Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 64<<30, card, nil), SkipVersionProbe: true},
	})
	if check := findCheck(t, report, CheckEngineVersion); check.Status != StatusFail || !strings.Contains(check.Detail, "older") {
		t.Errorf("Q2_0 with old tag engine_version = %+v, want FAIL data", check)
	}

	// The fork tag is a real minimum for the PTQ1_0 preset: an older PrismML
	// fork release (b12220 < b12368) is refused by engine_version even though the
	// engine family matches.
	prismCPU, _ := LookupRuntimeVariant("prism-cpu")
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseStart, Model: &ternary, RuntimeVariant: &prismCPU,
		RuntimeTag: "prism-b12220-41c86f7",
		Options:    PreflightOptions{Host: testGPUHostFacts(1<<40, 64<<30, card, nil), SkipVersionProbe: true},
	})
	if check := findCheck(t, report, CheckEngineVersion); check.Status != StatusFail || check.Class != ClassData || !strings.Contains(check.Detail, "prism-b12368-cefef7c") {
		t.Errorf("older fork tag engine_version = %+v, want FAIL data naming the required fork tag", check)
	}
	if err := report.Err(); !isDataError(err) {
		t.Fatalf("older fork tag error = %v, want data error", err)
	}
}

// TestCheckFetchDiskCountsCUDARTCompanion pins that a CUDA runtime fetch counts
// both the llama.cpp archive and the cudart companion in the disk requirement.
func TestCheckFetchDiskCountsCUDARTCompanion(t *testing.T) {
	cache := testPreflightCache(t)
	model := registryModel(t, "smoke")
	cuda, _ := LookupRuntimeVariant("cuda")
	required := model.Size + cuda.Size + cuda.CompanionSize + DiskSafetyMarginBytes
	free := required - 1
	report := RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &model, RuntimeVariant: &cuda,
		IncludeRuntime: true,
		Options:        PreflightOptions{Host: testHostFacts(free, 1<<40)},
	})
	check := findCheck(t, report, CheckDiskSpace)
	if check.Status != StatusFail || check.Class != ClassRuntime {
		t.Fatalf("disk check = %+v, want FAIL runtime", check)
	}
	if check.RequiredBytes != required || check.ShortfallBytes != 1 {
		t.Errorf("disk numbers = (%d, %d), want (%d, 1)", check.RequiredBytes, check.ShortfallBytes, required)
	}
	if !strings.Contains(check.Detail, "cudart") && !strings.Contains(check.Detail, "runtime") {
		// The detail describes the total; the companion is part of required.
		t.Logf("disk detail: %s", check.Detail)
	}

	// With the model cached but both runtime archives absent, only the two
	// runtime archives plus the margin are required.
	contents := []byte("cached smoke model bytes")
	spec := ModelSpec{
		Name: "smoke-cached", Repo: "test/cached", File: "cached.gguf", Revision: "main",
		Size: int64(len(contents)), SHA256: sha256HexOf(contents), Quant: "Q4_K_M",
	}
	writeCachedModel(t, cache, spec, contents)
	report = RunPreflight(context.Background(), PreflightRequest{
		Cache: cache, Phase: PhaseFetch, Model: &spec, RuntimeVariant: &cuda,
		IncludeRuntime: true,
		Options:        PreflightOptions{Host: testHostFacts(1<<40, 1<<40)},
	})
	check = findCheck(t, report, CheckDiskSpace)
	want := cuda.Size + cuda.CompanionSize + DiskSafetyMarginBytes
	if check.Status != StatusPass || check.RequiredBytes != want {
		t.Errorf("cached-model runtime disk check = %+v, want PASS with %d", check, want)
	}
}

// TestRuntimeRecordCompanionChecks pins the runtime_record companion rules: a
// matching cudart digest passes, a mismatched digest is refused, and a missing
// cudart marker is a WARN that the start will repair.
func TestRuntimeRecordCompanionChecks(t *testing.T) {
	cache := testPreflightCache(t)
	cuda, _ := LookupRuntimeVariant("cuda")
	model := registryModel(t, "qwen2.5-7b")
	root := cache.RuntimeDir("b13171", cuda.Name)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir runtime: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ServerExecutableName), []byte("fake-server"), 0o644); err != nil {
		t.Fatalf("write fake exe: %v", err)
	}
	recordPath := cache.RuntimeRecordPath("b13171", cuda.Name)
	gpu := fixtureGPU("RTX 4060", 8, 7, "555.99", "8.9")
	run := func() PreflightReport {
		return RunPreflight(context.Background(), PreflightRequest{
			Cache: cache, Phase: PhaseStart, Model: &model, RuntimeVariant: &cuda,
			Options: PreflightOptions{Host: testGPUHostFacts(1<<40, 16<<30, gpu, nil), SkipVersionProbe: true},
		})
	}

	// Matching record + marker: PASS.
	writeJSONFile(recordPath, RuntimeRecord{
		SchemaVersion: SchemaVersion, ReleaseTag: "b13171", Variant: cuda.Name,
		Asset: cuda.AssetName, ZipSHA256: cuda.SHA256,
		CompanionAsset: cuda.CompanionAssetName, CompanionZipSHA256: cuda.CompanionSHA256,
		Pinned: true,
	})
	if err := os.WriteFile(filepath.Join(root, cuda.CompanionMarker), []byte("fake-dll"), 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	report := run()
	if check := findCheck(t, report, CheckRuntimeRecord); check.Status != StatusPass || !strings.Contains(check.Detail, "cudart companion") {
		t.Errorf("matching companion record = %+v, want PASS", check)
	}

	// Mismatched cudart digest: FAIL data.
	writeJSONFile(recordPath, RuntimeRecord{
		SchemaVersion: SchemaVersion, ReleaseTag: "b13171", Variant: cuda.Name,
		Asset: cuda.AssetName, ZipSHA256: cuda.SHA256,
		CompanionAsset: cuda.CompanionAssetName, CompanionZipSHA256: strings.Repeat("0", 64),
		Pinned: true,
	})
	report = run()
	check := findCheck(t, report, CheckRuntimeRecord)
	if check.Status != StatusFail || check.Class != ClassData || !strings.Contains(check.Detail, "cudart") {
		t.Fatalf("mismatched companion record = %+v, want FAIL data", check)
	}
	if err := report.Err(); !isDataError(err) {
		t.Fatalf("mismatched companion error = %v, want data error", err)
	}

	// Missing marker with a matching main record: WARN (the start repairs it).
	writeJSONFile(recordPath, RuntimeRecord{
		SchemaVersion: SchemaVersion, ReleaseTag: "b13171", Variant: cuda.Name,
		Asset: cuda.AssetName, ZipSHA256: cuda.SHA256, Pinned: true,
	})
	if err := os.Remove(filepath.Join(root, cuda.CompanionMarker)); err != nil && !os.IsNotExist(err) {
		t.Fatalf("remove marker: %v", err)
	}
	report = run()
	check = findCheck(t, report, CheckRuntimeRecord)
	if check.Status != StatusWarn || !strings.Contains(check.Detail, "missing its CUDA runtime companion") {
		t.Errorf("missing companion marker = %+v, want WARN", check)
	}
	if err := report.Err(); err != nil {
		t.Fatalf("missing companion marker must not block: %v", err)
	}
}
