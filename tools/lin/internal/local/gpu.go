package local

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// NVIDIA GPU detection for the start preflight.
//
// The primary probe is nvidia-smi (shipped with every current NVIDIA driver).
// When it is not on PATH the probe looks in the standard install locations, and
// when it is absent or its query fails it falls back to a read-only alternative:
// Win32_VideoController through WMI on Windows, or /proc/driver/nvidia/version
// on Linux. The fallbacks can confirm an NVIDIA driver is present but cannot
// report VRAM, so the VRAM floor is then skipped with a WARN instead of being
// guessed. No probe installs a driver, touches the network, or writes state.
//
// Every probe is injected through GPUProbe/HostFacts so tests exercise the
// parser and the preflight decisions without a real GPU.

// GPUInfo is one NVIDIA GPU snapshot as the preflight probed it.
type GPUInfo struct {
	Detected          bool   `json:"detected"`
	Count             int    `json:"count,omitempty"`
	Name              string `json:"name,omitempty"`
	DriverVersion     string `json:"driverVersion,omitempty"`
	MemoryTotalBytes  int64  `json:"memoryTotalBytes,omitempty"`
	MemoryFreeBytes   int64  `json:"memoryFreeBytes,omitempty"`
	ComputeCapability string `json:"computeCapability,omitempty"`
	// Source names the probe that produced the record: "nvidia-smi", "wmi",
	// "proc", or empty when nothing was found.
	Source string `json:"source,omitempty"`
	// Note carries the operator-facing detection detail (missing tool, partial
	// fields, multi-GPU selection).
	Note string `json:"note,omitempty"`
}

// GPUProbe holds the injectable probes and fallback switch used by ProbeGPU.
type GPUProbe struct {
	// LookPath resolves the nvidia-smi executable (default: exec.LookPath).
	LookPath func(string) (string, error)
	// RunCommand runs one probe command (default: bounded exec.CommandContext).
	RunCommand func(ctx context.Context, name string, args ...string) ([]byte, error)
	// Fallbacks enables the WMI and /proc/driver/nvidia alternatives when
	// nvidia-smi is absent or fails. DefaultGPUProbe sets it; the zero value is
	// deterministic test mode.
	Fallbacks bool
}

// DefaultGPUProbe is the production probe.
func DefaultGPUProbe() GPUProbe {
	return GPUProbe{
		LookPath:   exec.LookPath,
		RunCommand: defaultGPURunCommand,
		Fallbacks:  true,
	}
}

// defaultGPURunCommand runs one bounded probe with the scrubbed environment.
func defaultGPURunCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	command := exec.CommandContext(probeCtx, name, args...)
	command.Env = scrubbedEnvironment(nil)
	return command.Output()
}

// nvidiaSMICandidates are the standard install locations searched when
// nvidia-smi is not on PATH.
func nvidiaSMICandidates() []string {
	if runtime.GOOS == "windows" {
		candidates := make([]string, 0, 4)
		if systemRoot := strings.TrimSpace(os.Getenv("SystemRoot")); systemRoot != "" {
			candidates = append(candidates, filepath.Join(systemRoot, "System32", "nvidia-smi.exe"))
		}
		for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramW6432")} {
			if strings.TrimSpace(base) != "" {
				candidates = append(candidates, filepath.Join(base, "NVIDIA Corporation", "NVSMI", "nvidia-smi.exe"))
			}
		}
		return candidates
	}
	return []string{"/usr/bin/nvidia-smi", "/usr/local/nvidia/bin/nvidia-smi"}
}

// ProbeGPU detects an NVIDIA GPU and its driver/VRAM/compute-capability facts.
// It never fails the caller: an absent or unreadable GPU is returned as
// Detected:false with a Note the preflight turns into a WARN.
func ProbeGPU(ctx context.Context, probe GPUProbe) GPUInfo {
	if ctx == nil {
		ctx = context.Background()
	}
	lookPath := probe.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	runCommand := probe.RunCommand
	if runCommand == nil {
		runCommand = defaultGPURunCommand
	}
	path, err := lookPath("nvidia-smi")
	if err != nil || strings.TrimSpace(path) == "" {
		for _, candidate := range nvidiaSMICandidates() {
			if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
				path = candidate
				err = nil
				break
			}
		}
	}
	if err != nil || strings.TrimSpace(path) == "" {
		if probe.Fallbacks {
			if fallback := probeGPUAlternative(ctx, runCommand); fallback.Detected {
				return fallback
			}
		}
		return GPUInfo{Detected: false, Note: "no NVIDIA GPU detected (nvidia-smi not found)"}
	}

	// Query the richest shape first, then drop fields an older driver does not
	// know. nvidia-smi reports memory in MiB with --format=csv,noheader,nounits.
	queries := []struct {
		args   []string
		fields int
	}{
		{[]string{"--query-gpu=name,driver_version,memory.total,memory.free,compute_cap", "--format=csv,noheader,nounits"}, 5},
		{[]string{"--query-gpu=name,driver_version,memory.total,memory.free", "--format=csv,noheader,nounits"}, 4},
		{[]string{"--query-gpu=name,memory.total", "--format=csv,noheader,nounits"}, 2},
	}
	var lastErr error
	for index, query := range queries {
		output, runErr := runCommand(ctx, path, query.args...)
		if runErr != nil {
			lastErr = runErr
			continue
		}
		if strings.TrimSpace(string(output)) == "" {
			lastErr = fmt.Errorf("nvidia-smi printed no GPU rows")
			continue
		}
		info, parseErr := parseNvidiaSMICsv(string(output), query.fields)
		if parseErr != nil {
			lastErr = parseErr
			continue
		}
		info.Source = "nvidia-smi"
		if index > 0 {
			appendGPUNote(&info, "the installed nvidia-smi does not expose every query field; some driver/compute-capability facts are unknown")
		}
		if info.Count > 1 {
			appendGPUNote(&info, fmt.Sprintf("%d GPUs detected; the preflight checks GPU 0 (set CUDA_VISIBLE_DEVICES to choose another)", info.Count))
		}
		return info
	}
	if probe.Fallbacks {
		if fallback := probeGPUAlternative(ctx, runCommand); fallback.Detected {
			if lastErr != nil {
				appendGPUNote(&fallback, "nvidia-smi was found but its query failed: "+lastErr.Error())
			}
			return fallback
		}
	}
	note := "nvidia-smi was found but the GPU query failed"
	if lastErr != nil {
		note += ": " + lastErr.Error()
	}
	note += "; treat the GPU as unavailable"
	return GPUInfo{Detected: false, Note: note}
}

// appendGPUNote appends a detail to the GPU note.
func appendGPUNote(info *GPUInfo, detail string) {
	if info == nil || strings.TrimSpace(detail) == "" {
		return
	}
	if strings.TrimSpace(info.Note) == "" {
		info.Note = detail
		return
	}
	info.Note += "; " + detail
}

// parseNvidiaSMICsv parses `nvidia-smi --query-gpu=... --format=csv,noheader,nounits`
// rows for the supported field counts: 5 (name, driver, total MiB, free MiB,
// compute capability), 4 (without compute capability), and 2 (name, total MiB).
// A comma inside the GPU name is tolerated because the trailing fields are
// counted from the right.
func parseNvidiaSMICsv(output string, fieldCount int) (GPUInfo, error) {
	if fieldCount != 2 && fieldCount != 4 && fieldCount != 5 {
		return GPUInfo{}, fmt.Errorf("unsupported nvidia-smi field count %d", fieldCount)
	}
	rows := make([]GPUInfo, 0, 2)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := make([]string, 0, fieldCount)
		for _, part := range strings.Split(line, ",") {
			parts = append(parts, strings.TrimSpace(part))
		}
		if len(parts) < fieldCount {
			return GPUInfo{}, fmt.Errorf("unexpected nvidia-smi row %q (want %d fields)", line, fieldCount)
		}
		nameParts := len(parts) - (fieldCount - 1)
		row := GPUInfo{Detected: true, Name: strings.Join(parts[:nameParts], ", ")}
		rest := parts[nameParts:]
		switch fieldCount {
		case 5:
			row.DriverVersion = cleanNvidiaValue(rest[0])
			row.MemoryTotalBytes = mibToBytes(rest[1])
			row.MemoryFreeBytes = mibToBytes(rest[2])
			row.ComputeCapability = cleanNvidiaValue(rest[3])
		case 4:
			row.DriverVersion = cleanNvidiaValue(rest[0])
			row.MemoryTotalBytes = mibToBytes(rest[1])
			row.MemoryFreeBytes = mibToBytes(rest[2])
		case 2:
			row.MemoryTotalBytes = mibToBytes(rest[0])
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return GPUInfo{}, fmt.Errorf("nvidia-smi returned no GPU rows")
	}
	chosen := rows[0]
	chosen.Count = len(rows)
	return chosen, nil
}

// cleanNvidiaValue normalizes one nvidia-smi text field; N/A and unsupported
// placeholders become empty rather than being treated as values.
func cleanNvidiaValue(value string) string {
	trimmed := strings.TrimSpace(value)
	lower := strings.ToLower(trimmed)
	if trimmed == "" || lower == "n/a" || lower == "[n/a]" || lower == "not supported" || lower == "[not supported]" {
		return ""
	}
	return trimmed
}

// mibToBytes parses an nvidia-smi memory value in MiB and returns bytes. N/A
// and unparseable values become 0 (unknown).
func mibToBytes(value string) int64 {
	cleaned := cleanNvidiaValue(value)
	if cleaned == "" {
		return 0
	}
	if parsed, err := strconv.ParseInt(cleaned, 10, 64); err == nil && parsed > 0 {
		return parsed * 1024 * 1024
	}
	if parsed, err := strconv.ParseFloat(cleaned, 64); err == nil && parsed > 0 {
		return int64(parsed * 1024 * 1024)
	}
	return 0
}

// probeGPUAlternative detects a driver without nvidia-smi: WMI on Windows,
// /proc/driver/nvidia/version on Linux. It cannot read VRAM.
func probeGPUAlternative(ctx context.Context, runCommand func(context.Context, string, ...string) ([]byte, error)) GPUInfo {
	switch runtime.GOOS {
	case "windows":
		output, err := runCommand(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command",
			"Get-CimInstance Win32_VideoController | Where-Object { $_.Name -match 'NVIDIA' } | Select-Object -First 1 -ExpandProperty Name")
		if err != nil {
			return GPUInfo{}
		}
		name := strings.TrimSpace(strings.Split(string(output), "\n")[0])
		if name == "" {
			return GPUInfo{}
		}
		return GPUInfo{
			Detected: true, Count: 1, Name: name, Source: "wmi",
			Note: "detected through WMI because nvidia-smi is unavailable; driver version, VRAM and compute capability are unknown so the VRAM floor cannot be checked",
		}
	case "linux":
		contents, err := os.ReadFile("/proc/driver/nvidia/version")
		if err != nil {
			return GPUInfo{}
		}
		version := parseNvidiaProcVersion(string(contents))
		if version == "" && strings.TrimSpace(string(contents)) == "" {
			return GPUInfo{}
		}
		return GPUInfo{
			Detected: true, Count: 1, DriverVersion: version, Source: "proc",
			Note: "detected through /proc/driver/nvidia/version because nvidia-smi is unavailable; GPU name, VRAM and compute capability are unknown so the VRAM floor cannot be checked",
		}
	default:
		return GPUInfo{}
	}
}

// parseNvidiaProcVersion extracts the driver version from /proc/driver/nvidia/version.
func parseNvidiaProcVersion(contents string) string {
	for _, line := range strings.Split(contents, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		for _, field := range strings.Fields(line) {
			if strings.Count(field, ".") >= 1 {
				if _, ok := parseNumericVersion(field); ok {
					return field
				}
			}
		}
	}
	return ""
}

// parseNumericVersion parses a dotted version ("551.61", "580.65.06", "8.9")
// into three integer components. Non-numeric suffixes are ignored; ok is false
// when the leading component is not numeric.
func parseNumericVersion(text string) ([3]int, bool) {
	trimmed := strings.TrimSpace(text)
	trimmed = strings.TrimPrefix(trimmed, "v")
	trimmed = strings.TrimPrefix(trimmed, "V")
	if trimmed == "" {
		return [3]int{}, false
	}
	parts := strings.FieldsFunc(trimmed, func(character rune) bool {
		return character == '.' || character == '-' || character == '_'
	})
	var version [3]int
	for index := 0; index < len(parts) && index < len(version); index++ {
		parsed, err := strconv.Atoi(parts[index])
		if err != nil || parsed < 0 {
			if index == 0 {
				return [3]int{}, false
			}
			break
		}
		version[index] = parsed
	}
	if parts[0] == "" {
		return [3]int{}, false
	}
	return version, true
}

// versionAtLeast reports whether got >= want. known is false when either side
// does not parse, so callers can WARN instead of guessing.
func versionAtLeast(got, want string) (atLeast bool, known bool) {
	gotVersion, gotOK := parseNumericVersion(got)
	wantVersion, wantOK := parseNumericVersion(want)
	if !gotOK || !wantOK {
		return false, false
	}
	for index := 0; index < 3; index++ {
		if gotVersion[index] != wantVersion[index] {
			return gotVersion[index] > wantVersion[index], true
		}
	}
	return true, true
}

// parseComputeCapability parses an nvidia-smi compute capability ("8.9",
// "12.0") into major/minor. A bare major ("8") is accepted as minor 0.
func parseComputeCapability(text string) (major, minor int, ok bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, 0, false
	}
	parts := strings.Split(trimmed, ".")
	parsedMajor, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || parsedMajor < 0 {
		return 0, 0, false
	}
	parsedMinor := 0
	if len(parts) > 1 {
		value, minorErr := strconv.Atoi(strings.TrimSpace(parts[1]))
		if minorErr != nil || value < 0 {
			return 0, 0, false
		}
		parsedMinor = value
	}
	return parsedMajor, parsedMinor, true
}

// compareComputeCapability returns -1, 0, or 1 comparing two capabilities.
func compareComputeCapability(aMajor, aMinor, bMajor, bMinor int) int {
	switch {
	case aMajor < bMajor:
		return -1
	case aMajor > bMajor:
		return 1
	case aMinor < bMinor:
		return -1
	case aMinor > bMinor:
		return 1
	default:
		return 0
	}
}

// checkComputeCapability reports whether capability is inside the variant's
// documented range. verified is false when the capability or the bounds cannot
// be parsed, or when the variant declares no bounds, so the caller WARNs.
func checkComputeCapability(capability string, variant RuntimeVariant) (supported bool, verified bool, detail string) {
	major, minor, ok := parseComputeCapability(capability)
	if !ok {
		return false, false, "the GPU compute capability is unknown"
	}
	minText := strings.TrimSpace(variant.MinComputeCapability)
	maxText := strings.TrimSpace(variant.MaxComputeCapability)
	if minText == "" && maxText == "" {
		return false, false, fmt.Sprintf("runtime variant %q records no compute-capability range", variant.Name)
	}
	if minText != "" {
		minMajor, minMinor, minOK := parseComputeCapability(minText)
		if !minOK {
			return false, false, fmt.Sprintf("runtime variant %q has an unreadable minimum compute capability %q", variant.Name, minText)
		}
		if compareComputeCapability(major, minor, minMajor, minMinor) < 0 {
			return false, true, fmt.Sprintf("compute capability %d.%d is below the %s minimum %s", major, minor, variant.Name, minText)
		}
	}
	if maxText != "" {
		maxMajor, maxMinor, maxOK := parseComputeCapability(maxText)
		if !maxOK {
			return false, false, fmt.Sprintf("runtime variant %q has an unreadable maximum compute capability %q", variant.Name, maxText)
		}
		if compareComputeCapability(major, minor, maxMajor, maxMinor) > 0 {
			return false, true, fmt.Sprintf("compute capability %d.%d is above the %s maximum %s", major, minor, variant.Name, maxText)
		}
	}
	return true, true, fmt.Sprintf("compute capability %d.%d is inside %s's supported %s%s", major, minor, variant.Name, boundOr(minText, "any"), upperBound(maxText))
}

// boundOr returns value or fallback when value is blank.
func boundOr(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// upperBound renders "..<max>" for the supported-range detail, or "".
func upperBound(maxText string) string {
	if strings.TrimSpace(maxText) == "" {
		return "+"
	}
	return ".." + strings.TrimSpace(maxText)
}

// resolvedGPULayers applies the --gpu-layers default: a CUDA variant offloads
// every layer (DefaultGPULayers) when the operator did not pass the flag; a CPU
// variant defaults to 0 (CPU-only).
func resolvedGPULayers(request PreflightRequest, variant *RuntimeVariant) int {
	if request.GPULayersSet || request.GPULayers > 0 {
		return request.GPULayers
	}
	if variant != nil && variant.GPU {
		return DefaultGPULayers
	}
	return 0
}

// gpuOffloadPlan is the resolved weights/KV split between GPU VRAM and host RAM
// for one start preflight.
type gpuOffloadPlan struct {
	// applicable is true when the selected runtime is a CUDA build.
	applicable bool
	// gpuLayers is the effective -ngl value after defaulting.
	gpuLayers int
	// ctxSize is the requested -c window the KV share was computed for.
	ctxSize int
	// totalLayers is the model's block count when known, else 0.
	totalLayers int
	// fraction is the share of weights and KV placed on the GPU (0..1).
	fraction float64
	// hostFraction is the share of weights/KV left in host RAM: 1 for
	// gpu-layers 0, 0 for a full offload, 1-fraction for a known partial
	// offload, and 1 when a partial -ngl has no block count (conservative RAM
	// check).
	hostFraction float64
	// modelBytes and kvBytes are the full-model sizes at the requested context.
	modelBytes int64
	kvBytes    int64
	// offloadedWeights/offloadedKV and hostWeights/hostKV are the resolved split.
	offloadedWeights int64
	offloadedKV      int64
	hostWeights      int64
	hostKV           int64
	// conservative is true when an explicit custom model has no layer count and
	// partial offload was requested; both floors then assume the full model.
	conservative bool
	// gpu is the probed GPU (nil when not probed or no GPU was found).
	gpu *GPUInfo
}

// applyGPUOffload resolves the GPU/host split for a start preflight. CPU
// variants and gpuLayers == 0 offload nothing (fraction 0), keeping the RAM
// floor identical to the CPU path.
func applyGPUOffload(request PreflightRequest, variant *RuntimeVariant, spec *ModelSpec, modelPath string, ctxSize int, gpu *GPUInfo) gpuOffloadPlan {
	plan := gpuOffloadPlan{gpuLayers: resolvedGPULayers(request, variant), ctxSize: ctxSize, gpu: gpu}
	if variant != nil && variant.GPU {
		plan.applicable = true
	}
	if spec != nil {
		plan.modelBytes = spec.Size
		plan.kvBytes = spec.KVBytesAt(ctxSize)
		plan.totalLayers = spec.Layers
	}
	if plan.modelBytes <= 0 && strings.TrimSpace(modelPath) != "" {
		if info, err := os.Stat(modelPath); err == nil && !info.IsDir() {
			plan.modelBytes = info.Size()
		}
	}
	if plan.kvBytes <= 0 {
		plan.kvBytes = DefaultKVBytesPerToken * int64(ctxSize)
	}
	if plan.gpuLayers <= 0 {
		plan.fraction = 0
		plan.hostFraction = 1
	} else if plan.totalLayers > 0 && plan.gpuLayers < plan.totalLayers {
		plan.fraction = float64(plan.gpuLayers) / float64(plan.totalLayers)
		plan.hostFraction = 1 - plan.fraction
	} else if plan.totalLayers > 0 {
		plan.fraction = 1
		plan.hostFraction = 0
	} else if plan.gpuLayers >= DefaultGPULayers {
		// Full offload is unambiguous even without a block count.
		plan.fraction = 1
		plan.hostFraction = 0
	} else {
		// A partial -ngl on a model whose block count is unknown: assume the
		// worst case on both sides so neither floor is under-counted.
		plan.fraction = 1
		plan.hostFraction = 1
		plan.conservative = true
	}
	plan.offloadedWeights = scaleBytes(plan.modelBytes, plan.fraction)
	plan.offloadedKV = scaleBytes(plan.kvBytes, plan.fraction)
	plan.hostWeights = scaleBytes(plan.modelBytes, plan.hostFraction)
	plan.hostKV = scaleBytes(plan.kvBytes, plan.hostFraction)
	if plan.gpuLayers > 0 && (plan.gpu == nil || !plan.gpu.Detected) {
		// Without a GPU the CUDA build has no offload target. Keep the full host
		// floor so a no-GPU machine is not told a 70B model fits in RAM because
		// -ngl 99 was passed; the VRAM check is skipped with a WARN.
		plan.hostWeights = plan.modelBytes
		plan.hostKV = plan.kvBytes
	}
	return plan
}

// scaleBytes multiplies bytes by a 0..1 fraction, rounding to the nearest byte.
func scaleBytes(bytes int64, fraction float64) int64 {
	if bytes <= 0 || fraction <= 0 {
		return 0
	}
	if fraction >= 1 {
		return bytes
	}
	return int64(math.Round(float64(bytes) * fraction))
}

// vramRequiredBytes is the GPU floor: offloaded weights + offloaded KV at the
// requested context + VRAM overhead + VRAM safety margin. gpuLayers == 0 needs
// no VRAM at all (the CPU path holds weights and KV in host RAM).
func (plan gpuOffloadPlan) vramRequiredBytes() int64 {
	if plan.gpuLayers <= 0 {
		return 0
	}
	return plan.offloadedWeights + plan.offloadedKV + VRAMOverheadBytes + VRAMSafetyMarginBytes
}

// hostRAMRequiredBytes is the host RAM floor with the offload applied:
// residual weights + residual KV + host overhead + host margin.
func (plan gpuOffloadPlan) hostRAMRequiredBytes() int64 {
	return plan.hostWeights + plan.hostKV + RuntimeOverheadBytes + RAMSafetyMarginBytes
}

// describeOffload renders the -ngl split for check details.
func (plan gpuOffloadPlan) describeOffload() string {
	if plan.gpuLayers <= 0 {
		return "gpu-layers 0: no layers offloaded"
	}
	if plan.totalLayers > 0 {
		if plan.fraction >= 1 {
			return fmt.Sprintf("-ngl %d: all %d layers offloaded (100%%)", plan.gpuLayers, plan.totalLayers)
		}
		return fmt.Sprintf("-ngl %d: %d/%d layers offloaded (%.1f%% of weights and KV)", plan.gpuLayers, plan.gpuLayers, plan.totalLayers, plan.fraction*100)
	}
	if plan.conservative {
		return fmt.Sprintf("-ngl %d with an unknown block count: both floors assume the full model", plan.gpuLayers)
	}
	return fmt.Sprintf("-ngl %d: all layers offloaded (block count unknown)", plan.gpuLayers)
}

// formatGPUName renders a compact identity for the gpu_probe detail.
func formatGPUName(info GPUInfo) string {
	name := strings.TrimSpace(info.Name)
	if name == "" {
		name = "NVIDIA GPU"
	}
	return name
}
