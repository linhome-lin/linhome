package doctor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/local"
)

// inspectLocalRuntime reads the local-runtime cache and the GPU/CUDA state.
// It only stats cached files and reads latest.json; SHA-256 verification stays
// with `lin local check`.
func inspectLocalRuntime(opts Options, liveHomes []string) LocalRuntimeInventory {
	defaultRoot := local.DefaultCacheRoot()
	inventory := LocalRuntimeInventory{DefaultCacheRoot: defaultRoot}
	root := strings.TrimSpace(opts.LocalCache)
	if root == "" {
		root = strings.TrimSpace(os.Getenv("LIN_LOCAL_CACHE"))
	}
	if root == "" {
		root = defaultRoot
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		absolute = filepath.Clean(root)
	}
	inventory.CacheRoot = absolute
	inventory.GPU = detectGPU(opts)
	if available, ramErr := local.AvailableMemoryBytes(); ramErr == nil {
		inventory.AvailableRAMBytes = available
	}
	if overlap := overlapPath(absolute, liveHomes); overlap != "" {
		inventory.FenceOverlap = overlap
		return inventory
	}
	info, statErr := os.Stat(absolute)
	if statErr != nil || !info.IsDir() {
		return inventory
	}
	inventory.Present = true
	cache, err := local.NewCache(absolute)
	if err != nil {
		inventory.Note = err.Error()
		return inventory
	}
	if usage, usageErr := cache.Usage(); usageErr == nil {
		inventory.CacheBytes = usage
	}
	for _, model := range local.Models() {
		entry := LocalModel{
			Name:        model.Name,
			Path:        cache.ModelPath(model),
			PinnedBytes: model.Size,
		}
		if fileInfo, fileErr := os.Stat(entry.Path); fileErr == nil && fileInfo.Mode().IsRegular() {
			entry.Present = true
			entry.PresentBytes = fileInfo.Size()
			if fileInfo.Size() == model.Size {
				entry.Status = "PRESENT"
			} else {
				entry.Status = "SIZE-MISMATCH"
			}
		} else {
			entry.Status = "MISSING"
		}
		inventory.Models = append(inventory.Models, entry)
	}
	for _, variant := range local.RuntimeVariants() {
		entry := LocalRuntime{
			Variant: variant.Name,
			Asset:   variant.AssetName,
			Pinned:  variant.Pinned,
		}
		if exe, exeErr := os.Stat(cache.ServerExe(variant.ResolveTag(""), variant.Name)); exeErr == nil && exe.Mode().IsRegular() {
			entry.Installed = true
			entry.Status = "INSTALLED"
		} else {
			entry.Status = "MISSING"
		}
		inventory.Runtimes = append(inventory.Runtimes, entry)
	}
	if record, recordErr := local.ReadLatestRecord(cache); recordErr == nil && record != nil {
		inventory.Latest = &LatestRun{
			PID:          record.PID,
			BaseURL:      record.BaseURL,
			ModelPath:    record.ModelPath,
			CtxSize:      record.CtxSize,
			StartedAtUTC: record.StartedAtUTC,
			RecordPath:   cache.LatestRecordPath(),
			Note:         "record read only; process state not probed",
		}
	}
	return inventory
}

// detectGPU checks for an NVIDIA driver via nvidia-smi. It never touches the
// network and never installs anything; absence means the local route is
// CPU-only (which is the documented state of this box).
func detectGPU(opts Options) GPUInfo {
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	path, err := lookPath("nvidia-smi")
	if err != nil {
		return GPUInfo{Detected: false, Note: "no NVIDIA GPU detected (nvidia-smi not found); local route is CPU-only"}
	}
	run := opts.RunCommand
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			return exec.CommandContext(probeCtx, name, args...).Output()
		}
	}
	output, runErr := run(context.Background(), path, "--query-gpu=name,memory.total", "--format=csv,noheader")
	if runErr != nil {
		return GPUInfo{Detected: false, Note: fmt.Sprintf("nvidia-smi found but the GPU query failed: %v; treat the local route as CPU-only", runErr)}
	}
	text := strings.TrimSpace(string(output))
	if text == "" {
		return GPUInfo{Detected: false, Note: "nvidia-smi returned no GPU; local route is CPU-only"}
	}
	line := strings.Split(text, "\n")[0]
	parts := strings.SplitN(line, ",", 2)
	info := GPUInfo{Detected: true, Name: strings.TrimSpace(parts[0]), Note: "NVIDIA driver responds to nvidia-smi; the CUDA runtime variant is still gated separately by lin local check"}
	if len(parts) > 1 {
		info.Memory = strings.TrimSpace(parts[1])
	}
	return info
}

// localCheck reports the local route's cache/GPU state. The local route is an
// optional fallback, never a cutover blocker on its own: it is WARN while the
// 7B tier or CUDA runtime is absent, and FAIL only when the cache root violates
// the live-home fence.
func localCheck(inventory LocalRuntimeInventory) Check {
	check := newCheck("local_runtime", "Local runtime, models and GPU", GateCutover, 2)
	check.Workaround = "keep the remote route as the primary; set LIN_LOCAL_CACHE to a stable cache outside worktrees; copy or fetch qwen2.5-7b (4.36 GiB) before relying on the local route; CPU 8K windows cannot replay the 70K+ token live sessions — use M11 staged compaction or wait for the January GPU"
	if inventory.FenceOverlap != "" {
		check.fail(fmt.Sprintf("local cache root %s overlaps the live home %s; lin's local runtime refuses it", inventory.CacheRoot, inventory.FenceOverlap),
			"choose a cache root outside every live home (set LIN_LOCAL_CACHE or pass --local-cache)")
		return check
	}
	if !inventory.Present {
		check.warn(fmt.Sprintf("local runtime cache not found at %s (default %s); the local route is not provisioned, which is an optional fallback gap rather than a blocker",
			inventory.CacheRoot, inventory.DefaultCacheRoot),
			"set LIN_LOCAL_CACHE or pass --local-cache to the verified cache; remote route needs DEEPSEEK_API_KEY")
		check.Evidence = append(check.Evidence, "provisioning the local route is 1.6–6 GiB of verified artifacts plus the pinned llama.cpp CPU build")
		return check
	}
	if inventory.Note != "" {
		check.fail(fmt.Sprintf("local cache root %s could not be opened safely: %s", inventory.CacheRoot, inventory.Note),
			"point --local-cache at a cache root outside every live home")
		return check
	}
	present := make([]string, 0, len(inventory.Models))
	missing := make([]string, 0, len(inventory.Models))
	for _, model := range inventory.Models {
		if model.Status == "PRESENT" {
			present = append(present, model.Name)
		} else {
			missing = append(missing, model.Name+"="+model.Status)
		}
	}
	installed := make([]string, 0, len(inventory.Runtimes))
	missingRuntime := make([]string, 0, len(inventory.Runtimes))
	for _, runtime := range inventory.Runtimes {
		if runtime.Installed {
			installed = append(installed, runtime.Variant)
		} else {
			missingRuntime = append(missingRuntime, runtime.Variant)
		}
	}
	gpuLine := "GPU: " + inventory.GPU.Note
	if inventory.GPU.Detected {
		gpuLine = fmt.Sprintf("GPU: %s (%s)", inventory.GPU.Name, inventory.GPU.Memory)
	}
	ramLine := ""
	if inventory.AvailableRAMBytes > 0 {
		ramLine = fmt.Sprintf("; available RAM %s", humanBytes(inventory.AvailableRAMBytes))
	}
	detail := fmt.Sprintf("cache %s (%s): models present [%s]; missing [%s]; runtime installed [%s]; missing [%s]; %s%s; record: %s",
		inventory.CacheRoot, humanBytes(inventory.CacheBytes), strings.Join(present, ", "), strings.Join(missing, ", "),
		strings.Join(installed, ", "), strings.Join(missingRuntime, ", "), gpuLine, ramLine, latestSummary(inventory.Latest))
	if len(missing) == 0 && len(missingRuntime) == 0 {
		check.pass(detail+" — local route is optional; the remote route remains primary", "")
	} else {
		check.warn(detail+"; local route is optional and CPU-only here (7B is the checkpoint-continuation tier)", "")
		check.Workaround = "keep remote as primary; copy or fetch qwen2.5-7b into a stable cache before relying on the local route; GPU/CUDA is January work; M11 staged compaction covers >8K windows"
	}
	check.Evidence = append(check.Evidence, "model status is presence/size only; `lin local check --model <id>` verifies pinned SHA-256, runtime build, RAM floor and context")
	for _, model := range inventory.Models {
		check.Evidence = append(check.Evidence, fmt.Sprintf("model %s: %s (%s pinned, %s present)", model.Name, model.Status, humanBytes(model.PinnedBytes), humanBytes(model.PresentBytes)))
	}
	for _, runtime := range inventory.Runtimes {
		check.Evidence = append(check.Evidence, fmt.Sprintf("runtime %s: %s (asset %s, pinned=%t)", runtime.Variant, runtime.Status, runtime.Asset, runtime.Pinned))
	}
	check.Evidence = append(check.Evidence, gpuLine)
	if inventory.DefaultCacheRoot != "" && inventory.DefaultCacheRoot != inventory.CacheRoot {
		check.Evidence = append(check.Evidence, "note: the resolved default cache root is "+inventory.DefaultCacheRoot+"; the cache inspected was overridden")
	}
	return check
}

func latestSummary(latest *LatestRun) string {
	if latest == nil {
		return "none"
	}
	return fmt.Sprintf("latest run pid %d at %s (ctx %d, started %s; process state not probed)", latest.PID, latest.BaseURL, latest.CtxSize, latest.StartedAtUTC)
}
