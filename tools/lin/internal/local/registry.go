// Package local owns Linhome's local inference runtime: the pinned llama.cpp
// artifact registry, the verified GGUF cache, the loopback-bound llama-server
// launcher/supervisor, the PID record that makes a started server killable, and
// the loopback route guards the `lin local` commands and `lin chat --provider
// local` route rely on.
//
// The contract is the one designed in docs/LOCAL-RUNTIME.md and prototyped in
// tools/local-runtime/*.ps1: a sidecar process on 127.0.0.1, artifacts pinned by
// size and SHA-256, a cache under a gitignored directory, and no path that
// touches a live home or the live DSH web port. The package never downloads on
// its own during a start: fetch and start are separate commands, and nothing is
// trusted before its digest it verified or explicitly recorded.
package local

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// Pinned release and cache contract. The values mirror the PowerShell prototype
// (tools/local-runtime/LocalRuntimeCommon.ps1) and the measurements recorded in
// docs/LOCAL-RUNTIME.md section 2.
const (
	// SchemaVersion is the local state record format (PID records and the
	// runtime install record).
	SchemaVersion = 1

	// ReleaseTag is the pinned llama.cpp release tag.
	ReleaseTag = "b13171"

	// LiveWebPort is the live DSH web port; the local runtime never listens on
	// it and never allocates from it.
	LiveWebPort = 5363

	// DefaultHost is the only interface the sidecar may bind.
	DefaultHost = "127.0.0.1"

	// DefaultAlias is the model alias llama-server reports on /v1/models. It is
	// cosmetic: the process the supervisor started is the provenance that
	// matters, not this string.
	DefaultAlias = "local-model"

	// DefaultCtxSize is the context window a local preset starts with. The
	// design fixes 8192 for small models: the measured agent prompt is ~1.4K
	// tokens before history (docs/LOCAL-RUNTIME.md section 6).
	DefaultCtxSize = 8192

	// MinCtxSize is the smallest context the launcher accepts.
	MinCtxSize = 512

	// DefaultHealthTimeout bounds WaitHealthy on the CPU builds measured here.
	DefaultHealthTimeout = 180 * time.Second

	// HealthPollInterval is the /health polling interval.
	HealthPollInterval = 250 * time.Millisecond

	// StopStartTimeTolerance is how far the recorded start time may differ from
	// the live process's start time before Stop refuses the PID as reused. The
	// prototype uses the same five seconds.
	StopStartTimeTolerance = 5 * time.Second

	// UserAgent identifies lin's downloads to Hugging Face and GitHub.
	UserAgent = "linhome-lin-local/" + "0.1"

	// ResolveBaseURL serves Hugging Face repository file resolution.
	ResolveBaseURL = "https://huggingface.co"

	// ReleaseDownloadBaseURL serves pinned llama.cpp release assets.
	ReleaseDownloadBaseURL = "https://github.com/ggml-org/llama.cpp/releases/download"
)

// Artifact hosts the fetch layer may contact. HTTPS only; a redirect may leave
// these hosts (Hugging Face CDN), which the HTTP client follows.
var allowedArtifactHosts = map[string]struct{}{
	"huggingface.co": {},
	"github.com":     {},
}

// ModelSpec is one pinned GGUF model in the local registry. Size and SHA256 are
// the Hugging Face LFS identity as recorded on 2026-12-13; a fetch cross-checks
// the resolver against them before downloading, and the cache verifies the file
// against them before the launcher uses it.
type ModelSpec struct {
	// Name is the registry key, e.g. "smoke".
	Name string
	// Repo is the Hugging Face repository, e.g. "Qwen/Qwen2.5-0.5B-Instruct-GGUF".
	Repo string
	// File is the GGUF filename inside the repository.
	File string
	// Revision is the repository revision requested from the resolver.
	Revision string
	// Size is the pinned byte size.
	Size int64
	// SHA256 is the pinned lowercase hex LFS digest.
	SHA256 string
	// Quant is the quantization, e.g. "Q4_K_M".
	Quant string
	// Family is the model family, e.g. "Qwen2.5".
	Family string
	// ParamsB is the parameter count in billions (0.5 for the smoke model).
	ParamsB float64
	// CtxHint is the context size the local preset suggests for this model.
	CtxHint int
	// Comment is the operator-facing note; the smoke model is not a production
	// brain.
	Comment string
}

// modelRegistry is the pinned model table. Values match
// tools/local-runtime/LocalRuntimeCommon.ps1 and docs/LOCAL-RUNTIME.md section 2.
var modelRegistry = []ModelSpec{
	{
		Name:     "smoke",
		Repo:     "Qwen/Qwen2.5-0.5B-Instruct-GGUF",
		File:     "qwen2.5-0.5b-instruct-q4_k_m.gguf",
		Revision: "main",
		Size:     491400032,
		SHA256:   "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db",
		Quant:    "Q4_K_M",
		Family:   "Qwen2.5",
		ParamsB:  0.5,
		CtxHint:  8192,
		Comment:  "0.5B CPU smoke model; not a production brain",
	},
	{
		Name:     "qwen2.5-1.5b",
		Repo:     "Qwen/Qwen2.5-1.5B-Instruct-GGUF",
		File:     "qwen2.5-1.5b-instruct-q4_k_m.gguf",
		Revision: "main",
		Size:     1117320736,
		SHA256:   "6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e",
		Quant:    "Q4_K_M",
		Family:   "Qwen2.5",
		ParamsB:  1.5,
		CtxHint:  8192,
		Comment:  "1.5B CPU smoke model with a tool-capable template",
	},
	{
		// The official Qwen2.5-7B-Instruct-GGUF repository publishes its
		// Q4_K_M quant as two GGUF shards; the pinned registry is one
		// verified file per preset, so M10 pins the widely used single-file
		// repack of the same Q4_K_M weights. The checkpoint-continuation
		// tier is measured against this artifact in docs/M10-7B.md.
		Name:     "qwen2.5-7b",
		Repo:     "bartowski/Qwen2.5-7B-Instruct-GGUF",
		File:     "Qwen2.5-7B-Instruct-Q4_K_M.gguf",
		Revision: "main",
		Size:     4683074240,
		SHA256:   "65b8fcd92af6b4fefa935c625d1ac27ea29dcb6ee14589c55a8f115ceaaa1423",
		Quant:    "Q4_K_M",
		Family:   "Qwen2.5",
		ParamsB:  7,
		CtxHint:  8192,
		Comment:  "7B CPU checkpoint-continuation tier target; slow but the minimum local daily brain",
	},
}

// Models returns the pinned model registry in deterministic order.
func Models() []ModelSpec {
	models := make([]ModelSpec, len(modelRegistry))
	copy(models, modelRegistry)
	return models
}

// MinCheckpointContinuationParamsB is the smallest parameter count (in billions)
// that `lin` is willing to trust to continue a task after a compaction
// checkpoint without an explicit operator opt-in. The M8 soak measured that a
// 1.5B Qwen2.5 model echoes the checkpoint text instead of acting on it
// (docs/M8-SOAK.md §5, failure 1); the threshold is a documented recommendation,
// not a hard capability boundary.
const MinCheckpointContinuationParamsB = 7.0

// paramsPattern finds a "<n>b" / "<n>B" parameter-count marker in a model id or
// file name ("qwen2.5-1.5b", "Qwen2.5-7B-Instruct"). It requires the B to end a
// token so quantization tags such as "Q4_K_M" never match.
var paramsPattern = regexp.MustCompile(`(?i)([0-9]+(?:\.[0-9]+)?)\s*b(?:[^a-z0-9]|$)`)

// ParamsBillions estimates a model's parameter count in billions from its
// registry identity or its id/file name. known is false when nothing parses, so
// a caller can stay silent instead of guessing.
func ParamsBillions(model string) (paramsB float64, known bool) {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" {
		return 0, false
	}
	for _, spec := range modelRegistry {
		if strings.EqualFold(trimmed, spec.Name) ||
			strings.EqualFold(trimmed, spec.File) ||
			strings.EqualFold(filepath.Base(trimmed), spec.File) ||
			strings.EqualFold(trimmed, spec.Repo) {
			return spec.ParamsB, spec.ParamsB > 0
		}
	}
	if match := paramsPattern.FindStringSubmatch(trimmed); match != nil {
		if parsed, err := strconv.ParseFloat(match[1], 64); err == nil && parsed > 0 {
			return parsed, true
		}
	}
	return 0, false
}

// LookupModel resolves a registry name to its pinned spec. The returned error is
// a usage error: an unknown preset is operator input, not a runtime failure.
func LookupModel(name string) (ModelSpec, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ModelSpec{}, journal.Usagef("a model name is required (known presets: %s)", strings.Join(ModelNames(), ", "))
	}
	for _, model := range modelRegistry {
		if strings.EqualFold(model.Name, trimmed) {
			return model, nil
		}
	}
	return ModelSpec{}, journal.Usagef("unknown model preset %q (known presets: %s)", trimmed, strings.Join(ModelNames(), ", "))
}

// ModelNames returns the sorted registry keys.
func ModelNames() []string {
	names := make([]string, 0, len(modelRegistry))
	for _, model := range modelRegistry {
		names = append(names, model.Name)
	}
	sort.Strings(names)
	return names
}

// RepoDirName returns the cache directory component for the model repository
// (the last path segment, matching the prototype's layout).
func (spec ModelSpec) RepoDirName() string {
	parts := strings.Split(strings.Trim(spec.Repo, "/"), "/")
	return parts[len(parts)-1]
}

// ResolveURL is the Hugging Face resolve URL for this model.
func (spec ModelSpec) ResolveURL() string {
	revision := spec.Revision
	if revision == "" {
		revision = "main"
	}
	return fmt.Sprintf("%s/%s/resolve/%s/%s", ResolveBaseURL, strings.Trim(spec.Repo, "/"), revision, spec.File)
}

// Validate checks that a spec is pinned enough to be used without a resolver:
// an empty size or digest is only acceptable when the caller explicitly allows
// unpinned artifacts.
func (spec ModelSpec) Validate() error {
	if strings.TrimSpace(spec.Repo) == "" || strings.TrimSpace(spec.File) == "" {
		return journal.Usagef("a model spec needs a repository and a file name")
	}
	if strings.ContainsAny(spec.Repo, `\`) || strings.Contains(spec.File, "/") || strings.Contains(spec.File, `\`) {
		return journal.Usagef("invalid model repository or file name: %s / %s", spec.Repo, spec.File)
	}
	if spec.Size < 0 {
		return journal.Usagef("invalid model size %d for %s", spec.Size, spec.File)
	}
	return nil
}

// RuntimeVariant is one pinned llama.cpp Windows build. The CPU build was
// downloaded and measured on 2026-12-13; the CUDA build is listed as data for
// the January GPU path and is deliberately not pinned or installed by this
// block (no GPU work is done here).
type RuntimeVariant struct {
	// Name is the cache/variant key, e.g. "cpu" or "cuda-12.4".
	Name string
	// AssetName is the release asset filename.
	AssetName string
	// Size is the pinned zip size in bytes (0 when unpinned).
	Size int64
	// SHA256 is the pinned zip digest (empty when unpinned).
	SHA256 string
	// Installed reports whether lin may install this variant without an
	// explicit --allow-unpinned opt-in.
	Pinned bool
	// Comment is the operator-facing note.
	Comment string
}

var runtimeRegistry = []RuntimeVariant{
	{
		Name:      "cpu",
		AssetName: "llama-" + ReleaseTag + "-bin-win-cpu-x64.zip",
		Size:      25741203,
		SHA256:    "5d91f747a77f5418ba825ec7f6b7a51c31fdbada720a51ad6ba3c3982525fbef",
		Pinned:    true,
		Comment:   "Windows x64 CPU build measured in docs/LOCAL-RUNTIME.md section 2",
	},
	{
		Name:      "cuda-12.4",
		AssetName: "llama-" + ReleaseTag + "-bin-win-cuda-12.4-x64.zip",
		Pinned:    false,
		Comment:   "CUDA path for the January GPU; install manually or with --allow-unpinned (no checksum is published)",
	},
}

// RuntimeVariants returns the registered runtime variants in deterministic order.
func RuntimeVariants() []RuntimeVariant {
	variants := make([]RuntimeVariant, len(runtimeRegistry))
	copy(variants, runtimeRegistry)
	return variants
}

// LookupRuntimeVariant resolves a variant name (default: cpu).
func LookupRuntimeVariant(name string) (RuntimeVariant, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		trimmed = "cpu"
	}
	for _, variant := range runtimeRegistry {
		if strings.EqualFold(variant.Name, trimmed) {
			return variant, nil
		}
	}
	names := make([]string, 0, len(runtimeRegistry))
	for _, variant := range runtimeRegistry {
		names = append(names, variant.Name)
	}
	return RuntimeVariant{}, journal.Usagef("unknown runtime variant %q (known variants: %s)", trimmed, strings.Join(names, ", "))
}

// DownloadURL is the release asset URL for a tag.
func (variant RuntimeVariant) DownloadURL(tag string) string {
	if strings.TrimSpace(tag) == "" {
		tag = ReleaseTag
	}
	return fmt.Sprintf("%s/%s/%s", ReleaseDownloadBaseURL, tag, variant.AssetName)
}

// ReleaseTagForVariant returns the tag the runtime directory is keyed by.
func variantDirectory(tag, variant string) string {
	if strings.TrimSpace(tag) == "" {
		tag = ReleaseTag
	}
	return tag + "-" + variant
}

// ServerExecutableName is the file the launcher requires inside a runtime
// directory. The basename is also the process-identity marker Stop validates.
const ServerExecutableName = "llama-server.exe"

// ServerExecutableBaseName is the substring every owned server process command
// line must contain; Stop refuses a reused PID otherwise.
const ServerExecutableBaseName = "llama-server"

// physicalCores returns the processor count to default --threads to. The
// prototype preferred physical cores from WMI; Go has no portable physical-core
// API without extra dependencies, so the logical count is the documented
// default (it is only a default; --threads overrides it).
func physicalCores() int {
	count := 0
	if value := os.Getenv("NUMBER_OF_PROCESSORS"); value != "" {
		// Windows sets NUMBER_OF_PROCESSORS to the logical count; parse it
		// without importing strconv at package scope elsewhere.
		if parsed, err := strconv.Atoi(value); err == nil && parsed > 0 {
			count = parsed
		}
	}
	if count <= 0 {
		count = runtime.NumCPU()
	}
	if count <= 0 {
		count = 4
	}
	return count
}

// defaultServerWorkingDirectory is the directory llama-server runs in: its own
// install directory, so the DLLs beside the executable resolve. A test override
// may point the launcher at a copied executable.
func defaultServerWorkingDirectory(exe string) string {
	return filepath.Dir(exe)
}

// itoa renders a non-negative integer without importing strconv at every call
// site (the argv builder uses it on every start).
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		digits = append([]byte{'-'}, digits...)
	}
	return string(digits)
}
