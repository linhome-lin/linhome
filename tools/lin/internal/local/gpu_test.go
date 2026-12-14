package local

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// TestParseNvidiaSMICSV pins the nvidia-smi CSV parser for the three query
// shapes and the multi-GPU/comma-in-name cases.
func TestParseNvidiaSMICSV(t *testing.T) {
	full := "NVIDIA GeForce RTX 4070, 555.99, 12282, 11000, 8.9\n"
	info, err := parseNvidiaSMICsv(full, 5)
	if err != nil {
		t.Fatalf("parseNvidiaSMICsv(full): %v", err)
	}
	if !info.Detected || info.Name != "NVIDIA GeForce RTX 4070" || info.DriverVersion != "555.99" {
		t.Fatalf("parsed info = %+v", info)
	}
	if info.MemoryTotalBytes != 12282*1024*1024 || info.MemoryFreeBytes != 11000*1024*1024 {
		t.Errorf("memory = (%d, %d), want MiB converted to bytes", info.MemoryTotalBytes, info.MemoryFreeBytes)
	}
	if info.ComputeCapability != "8.9" || info.Count != 1 {
		t.Errorf("compute capability/count = (%q, %d)", info.ComputeCapability, info.Count)
	}

	multi := "NVIDIA GeForce RTX 4090, 551.61, 24564, 24000, 8.9\nNVIDIA GeForce RTX 3060, 551.61, 12288, 12000, 8.6\n"
	info, err = parseNvidiaSMICsv(multi, 5)
	if err != nil {
		t.Fatalf("parseNvidiaSMICsv(multi): %v", err)
	}
	if info.Count != 2 || info.Name != "NVIDIA GeForce RTX 4090" {
		t.Errorf("multi-GPU selection = %+v, want GPU 0 with count 2", info)
	}

	// A comma inside the board name must not shift the trailing fields.
	commaName := "NVIDIA RTX PRO 6000, Blackwell Edition, 580.88, 97887, 95000, 12.0\n"
	info, err = parseNvidiaSMICsv(commaName, 5)
	if err != nil {
		t.Fatalf("parseNvidiaSMICsv(comma name): %v", err)
	}
	if info.Name != "NVIDIA RTX PRO 6000, Blackwell Edition" || info.ComputeCapability != "12.0" || info.MemoryTotalBytes != 97887*1024*1024 {
		t.Errorf("comma-name parse = %+v", info)
	}

	// N/A fields are unknown, not values.
	unknown := "NVIDIA GeForce RTX 3060, 551.61, 12288, N/A, N/A\n"
	info, err = parseNvidiaSMICsv(unknown, 5)
	if err != nil {
		t.Fatalf("parseNvidiaSMICsv(N/A): %v", err)
	}
	if info.MemoryFreeBytes != 0 || info.ComputeCapability != "" {
		t.Errorf("N/A fields = %+v, want empty/zero", info)
	}

	// Older drivers: 4-field query (no compute_cap) and 2-field fallback.
	info, err = parseNvidiaSMICsv("NVIDIA GeForce RTX 3060, 551.61, 12288, 11000\n", 4)
	if err != nil || info.ComputeCapability != "" || info.MemoryFreeBytes != 11000*1024*1024 {
		t.Errorf("4-field parse = (%+v, %v)", info, err)
	}
	info, err = parseNvidiaSMICsv("NVIDIA GeForce RTX 3060, 12288\n", 2)
	if err != nil || info.DriverVersion != "" || info.MemoryTotalBytes != 12288*1024*1024 {
		t.Errorf("2-field parse = (%+v, %v)", info, err)
	}

	if _, err := parseNvidiaSMICsv("garbage", 5); err == nil {
		t.Fatal("parseNvidiaSMICsv accepted a short row")
	}
	if _, err := parseNvidiaSMICsv("", 5); err == nil {
		t.Fatal("parseNvidiaSMICsv accepted empty output")
	}
	if _, err := parseNvidiaSMICsv("a, b, c", 3); err == nil {
		t.Fatal("parseNvidiaSMICsv accepted an unsupported field count")
	}
}

// fakeGPUProbe returns a probe whose LookPath/RunCommand are scripted. The
// fallback switch is off unless the caller sets Fallbacks.
func fakeGPUProbe(path string, pathErr error, run func(ctx context.Context, name string, args ...string) ([]byte, error)) GPUProbe {
	return GPUProbe{
		LookPath: func(string) (string, error) { return path, pathErr },
		RunCommand: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return run(ctx, name, args...)
		},
	}
}

// TestProbeGPUWithInjectedCommand pins the nvidia-smi path, the field fallback
// for older drivers, and the clean no-GPU result. No real GPU or process runs.
func TestProbeGPUWithInjectedCommand(t *testing.T) {
	// Full query works.
	probe := fakeGPUProbe("C:\\Windows\\System32\\nvidia-smi.exe", nil, func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "C:\\Windows\\System32\\nvidia-smi.exe" {
			t.Fatalf("probe ran %q, want nvidia-smi", name)
		}
		return []byte("NVIDIA GeForce RTX 4070, 555.99, 12282, 11000, 8.9\n"), nil
	})
	info := ProbeGPU(context.Background(), probe)
	if !info.Detected || info.Source != "nvidia-smi" || info.Name != "NVIDIA GeForce RTX 4070" {
		t.Fatalf("ProbeGPU(full) = %+v", info)
	}
	if info.MemoryFreeBytes != 11000*1024*1024 || info.ComputeCapability != "8.9" || info.DriverVersion != "555.99" {
		t.Errorf("ProbeGPU(full) fields = %+v", info)
	}

	// The richest query fails (old driver): the 4-field query is retried and
	// the missing compute capability is reported as unknown, not invented.
	calls := 0
	probe = fakeGPUProbe("nvidia-smi", nil, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls++
		if calls == 1 {
			return nil, fmt.Errorf("unknown field compute_cap")
		}
		return []byte("NVIDIA GeForce RTX 3060, 551.61, 12288, 11000\n"), nil
	})
	info = ProbeGPU(context.Background(), probe)
	if calls != 2 {
		t.Fatalf("probe calls = %d, want 2 (full then 4-field)", calls)
	}
	if !info.Detected || info.ComputeCapability != "" || info.DriverVersion != "551.61" {
		t.Errorf("ProbeGPU(fallback) = %+v", info)
	}
	if !strings.Contains(info.Note, "does not expose every query field") {
		t.Errorf("fallback note = %q", info.Note)
	}

	// No nvidia-smi and no fallback: clean no-GPU record.
	probe = fakeGPUProbe("", fmt.Errorf("executable file not found"), func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("RunCommand must not be called when nvidia-smi is missing and fallbacks are off")
		return nil, nil
	})
	info = ProbeGPU(context.Background(), probe)
	if info.Detected {
		t.Fatalf("ProbeGPU(no tool) = %+v, want not detected", info)
	}
	if !strings.Contains(info.Note, "nvidia-smi not found") {
		t.Errorf("no-tool note = %q", info.Note)
	}

	// nvidia-smi found but every query fails: not detected, note explains why.
	probe = fakeGPUProbe("nvidia-smi", nil, func(context.Context, string, ...string) ([]byte, error) {
		return nil, fmt.Errorf("driver query failed")
	})
	info = ProbeGPU(context.Background(), probe)
	if info.Detected || !strings.Contains(info.Note, "GPU query failed") {
		t.Errorf("ProbeGPU(query failure) = %+v", info)
	}
}

// TestProbeGPUFallbackAlternative pins the WMI fallback on Windows and the
// /proc/driver/nvidia/version parser used on Linux. The fallback can confirm a
// driver but never invents VRAM.
func TestProbeGPUFallbackAlternative(t *testing.T) {
	if runtime.GOOS == "windows" {
		probe := fakeGPUProbe("", fmt.Errorf("not found"), func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "powershell" {
				t.Fatalf("fallback ran %q, want powershell", name)
			}
			return []byte("NVIDIA GeForce RTX 4070\r\n"), nil
		})
		probe.Fallbacks = true
		info := ProbeGPU(context.Background(), probe)
		if !info.Detected || info.Source != "wmi" || info.Name != "NVIDIA GeForce RTX 4070" {
			t.Fatalf("WMI fallback = %+v", info)
		}
		if info.MemoryTotalBytes != 0 || info.MemoryFreeBytes != 0 || info.ComputeCapability != "" {
			t.Errorf("WMI fallback must not invent VRAM/driver facts: %+v", info)
		}
		if !strings.Contains(info.Note, "VRAM") {
			t.Errorf("WMI fallback note = %q, want the VRAM caveat", info.Note)
		}
	}
	if got := parseNvidiaProcVersion("NVRM version: NVIDIA UNIX Open Kernel Module for x86_64  580.65.06  Release Build  (dvs-builder)\n"); got != "580.65.06" {
		t.Errorf("parseNvidiaProcVersion = %q, want 580.65.06", got)
	}
	if got := parseNvidiaProcVersion("no version here\n"); got != "" {
		t.Errorf("parseNvidiaProcVersion(no version) = %q", got)
	}
}

// TestVersionAndComputeCapabilityHelpers pins the driver-floor and
// compute-capability range comparisons used by gpu_compatibility.
func TestVersionAndComputeCapabilityHelpers(t *testing.T) {
	versionCases := []struct {
		got, want string
		atLeast   bool
		known     bool
	}{
		{"551.61", "551.61", true, true},
		{"555.99", "551.61", true, true},
		{"551.60", "551.61", false, true},
		{"580.65.06", "580.00", true, true},
		{"579.99", "580.00", false, true},
		{"580", "580.00", true, true},
		{"", "551.61", false, false},
		{"N/A", "551.61", false, false},
	}
	for _, testCase := range versionCases {
		atLeast, known := versionAtLeast(testCase.got, testCase.want)
		if atLeast != testCase.atLeast || known != testCase.known {
			t.Errorf("versionAtLeast(%q, %q) = (%t, %t), want (%t, %t)", testCase.got, testCase.want, atLeast, known, testCase.atLeast, testCase.known)
		}
	}

	capabilityCases := []struct {
		text         string
		major, minor int
		ok           bool
	}{
		{"8.9", 8, 9, true},
		{"12.0", 12, 0, true},
		{"10", 10, 0, true},
		{"", 0, 0, false},
		{"N/A", 0, 0, false},
		{"x.y", 0, 0, false},
	}
	for _, testCase := range capabilityCases {
		major, minor, ok := parseComputeCapability(testCase.text)
		if major != testCase.major || minor != testCase.minor || ok != testCase.ok {
			t.Errorf("parseComputeCapability(%q) = (%d, %d, %t), want (%d, %d, %t)", testCase.text, major, minor, ok, testCase.major, testCase.minor, testCase.ok)
		}
	}

	cuda124, _ := LookupRuntimeVariant("cuda-12.4")
	cuda135, _ := LookupRuntimeVariant("cuda-13.5")
	forkCuda, _ := LookupRuntimeVariant("prism-cuda-12.4")
	rangeCases := []struct {
		variant   RuntimeVariant
		cc        string
		supported bool
		verified  bool
	}{
		{cuda124, "5.0", true, true},
		{cuda124, "8.9", true, true},
		{cuda124, "9.0", true, true},
		{cuda124, "10.0", false, true},
		{cuda124, "12.0", false, true},
		{cuda124, "4.9", false, true},
		{cuda124, "", false, false},
		{cuda135, "7.5", true, true},
		{cuda135, "7.4", false, true},
		{cuda135, "12.0", true, true},
		{cuda135, "10.0", true, true},
		{forkCuda, "12.0", false, true},
	}
	for _, testCase := range rangeCases {
		supported, verified, detail := checkComputeCapability(testCase.cc, testCase.variant)
		if supported != testCase.supported || verified != testCase.verified {
			t.Errorf("checkComputeCapability(%q, %s) = (%t, %t, %q), want (%t, %t)", testCase.cc, testCase.variant.Name, supported, verified, detail, testCase.supported, testCase.verified)
		}
	}
	if hint := gpuVariantHint("12.0", &cuda124); !strings.Contains(hint, "cuda-13.5") {
		t.Errorf("Blackwell hint for cuda-12.4 = %q, want cuda-13.5", hint)
	}
	if hint := gpuVariantHint("12.0", &forkCuda); !strings.Contains(hint, "Q2_0") {
		t.Errorf("Blackwell hint for prism-cuda-12.4 = %q, want the Q2_0/stock fallback", hint)
	}
	if hint := gpuVariantHint("6.1", &cuda135); !strings.Contains(hint, "cuda-12.4") {
		t.Errorf("Pascal hint for cuda-13.5 = %q, want cuda-12.4", hint)
	}
}

// TestResolvedGPULayersAndOffloadPlan pins the -ngl default and the weights/KV
// split math for full, partial, zero, and no-GPU cases.
func TestResolvedGPULayersAndOffloadPlan(t *testing.T) {
	cuda, _ := LookupRuntimeVariant("cuda")
	cpu, _ := LookupRuntimeVariant("cpu")
	spec, _ := LookupModel("qwen2.5-7b-q5")

	gpu8 := &GPUInfo{Detected: true, Name: "RTX 4060", MemoryTotalBytes: 8 << 30, MemoryFreeBytes: 7 << 30}
	gpu8Plans := []struct {
		name         string
		request      PreflightRequest
		variant      *RuntimeVariant
		ctxSize      int
		gpu          *GPUInfo
		wantLayers   int
		wantFraction float64
	}{
		{"cuda default", PreflightRequest{}, &cuda, 8192, gpu8, 99, 1},
		{"cuda explicit 0", PreflightRequest{GPULayers: 0, GPULayersSet: true}, &cuda, 8192, gpu8, 0, 0},
		{"cuda half", PreflightRequest{GPULayers: 14, GPULayersSet: true}, &cuda, 8192, gpu8, 14, 0.5},
		{"cpu default", PreflightRequest{}, &cpu, 8192, nil, 0, 0},
	}
	for _, testCase := range gpu8Plans {
		if got := resolvedGPULayers(testCase.request, testCase.variant); got != testCase.wantLayers {
			t.Errorf("%s: resolvedGPULayers = %d, want %d", testCase.name, got, testCase.wantLayers)
		}
		plan := applyGPUOffload(testCase.request, testCase.variant, &spec, "", testCase.ctxSize, testCase.gpu)
		if plan.fraction != testCase.wantFraction {
			t.Errorf("%s: fraction = %v, want %v", testCase.name, plan.fraction, testCase.wantFraction)
		}
	}

	// Full offload at 8K: VRAM = weights + KV + overhead + margin; host floor is
	// overhead + margin only (weights and KV live in VRAM).
	full := applyGPUOffload(PreflightRequest{}, &cuda, &spec, "", 8192, gpu8)
	wantVRAM := spec.Size + spec.KVBytesAt(8192) + VRAMOverheadBytes + VRAMSafetyMarginBytes
	if got := full.vramRequiredBytes(); got != wantVRAM {
		t.Errorf("full-offload VRAM floor = %d, want %d", got, wantVRAM)
	}
	if full.hostWeights != 0 || full.hostKV != 0 {
		t.Errorf("full-offload host residual = (%d, %d), want 0/0", full.hostWeights, full.hostKV)
	}
	if got, want := full.hostRAMRequiredBytes(), RuntimeOverheadBytes+RAMSafetyMarginBytes; got != want {
		t.Errorf("full-offload host floor = %d, want %d", got, want)
	}

	// Partial offload (14/28 layers): half the weights and KV on each side.
	partial := applyGPUOffload(PreflightRequest{GPULayers: 14, GPULayersSet: true}, &cuda, &spec, "", 8192, gpu8)
	if partial.offloadedWeights != spec.Size/2 {
		t.Errorf("partial offloaded weights = %d, want %d", partial.offloadedWeights, spec.Size/2)
	}
	if partial.offloadedKV != spec.KVBytesAt(8192)/2 {
		t.Errorf("partial offloaded KV = %d, want %d", partial.offloadedKV, spec.KVBytesAt(8192)/2)
	}
	if partial.hostWeights+partial.offloadedWeights != spec.Size {
		t.Errorf("partial weights split does not sum to the model size")
	}
	wantPartialVRAM := partial.offloadedWeights + partial.offloadedKV + VRAMOverheadBytes + VRAMSafetyMarginBytes
	if got := partial.vramRequiredBytes(); got != wantPartialVRAM {
		t.Errorf("partial VRAM floor = %d, want %d", got, wantPartialVRAM)
	}
	if partial.vramRequiredBytes() >= full.vramRequiredBytes() {
		t.Errorf("partial VRAM floor %d must be below full floor %d", partial.vramRequiredBytes(), full.vramRequiredBytes())
	}

	// gpu-layers 0 needs no VRAM and keeps the whole model in host RAM.
	zero := applyGPUOffload(PreflightRequest{GPULayers: 0, GPULayersSet: true}, &cuda, &spec, "", 8192, gpu8)
	if zero.vramRequiredBytes() != 0 {
		t.Errorf("gpu-layers 0 VRAM floor = %d, want 0", zero.vramRequiredBytes())
	}
	if zero.hostWeights != spec.Size || zero.hostKV != spec.KVBytesAt(8192) {
		t.Errorf("gpu-layers 0 host residual = (%d, %d), want the full model", zero.hostWeights, zero.hostKV)
	}

	// CUDA variant with no GPU detected: the offload has no target, so the full
	// model stays counted in host RAM and the VRAM floor is skipped by the caller.
	noGPU := applyGPUOffload(PreflightRequest{}, &cuda, &spec, "", 8192, &GPUInfo{Detected: false, Note: "none"})
	if noGPU.hostWeights != spec.Size || noGPU.hostKV != spec.KVBytesAt(8192) {
		t.Errorf("no-GPU host residual = (%d, %d), want the full model", noGPU.hostWeights, noGPU.hostKV)
	}

	// An explicit model path without a block count: -ngl 99 is an unambiguous
	// full offload; a partial -ngl is conservative on both floors.
	fullNoSpec := applyGPUOffload(PreflightRequest{GPULayers: 99, GPULayersSet: true}, &cuda, nil, "", 8192, gpu8)
	if fullNoSpec.conservative || fullNoSpec.fraction != 1 {
		t.Errorf("full offload without a block count = %+v, want fraction 1 and not conservative", fullNoSpec)
	}
	partialNoSpec := applyGPUOffload(PreflightRequest{GPULayers: 10, GPULayersSet: true}, &cuda, nil, "", 8192, gpu8)
	if !partialNoSpec.conservative {
		t.Error("partial offload without a block count must be marked conservative")
	}
}

// TestFormatGPUIdentity pins the operator-facing gpu_probe detail.
func TestFormatGPUIdentity(t *testing.T) {
	detail := formatGPUIdentity(GPUInfo{
		Detected: true, Name: "NVIDIA GeForce RTX 4070", DriverVersion: "555.99",
		MemoryTotalBytes: 12 << 30, MemoryFreeBytes: 11 << 30,
		ComputeCapability: "8.9", Source: "nvidia-smi",
	})
	for _, fragment := range []string{"NVIDIA GeForce RTX 4070", "12.00 GiB VRAM total", "11.00 GiB free", "driver 555.99", "compute capability 8.9", "source nvidia-smi"} {
		if !strings.Contains(detail, fragment) {
			t.Errorf("gpu identity %q lacks %q", detail, fragment)
		}
	}
	fallback := formatGPUIdentity(GPUInfo{Detected: true, Name: "NVIDIA GeForce RTX 4070", Source: "wmi", Note: "VRAM unknown"})
	if !strings.Contains(fallback, "NVIDIA GeForce RTX 4070") || !strings.Contains(fallback, "VRAM unknown") {
		t.Errorf("fallback gpu identity = %q", fallback)
	}
}
