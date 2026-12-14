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

	// PrismReleaseDownloadBaseURL serves the PrismML fork's release assets (the
	// fork is a separate GitHub repository with the same asset naming shape).
	PrismReleaseDownloadBaseURL = "https://github.com/PrismML-Eng/llama.cpp/releases/download"

	// EngineLlamaCPP is the stock ggml-org llama.cpp engine family: the builds
	// published as releases such as the pinned b13171 CPU build.
	EngineLlamaCPP = "llama.cpp"

	// EnginePrismMLLlamaCPP is PrismML's patched llama.cpp fork, the only engine
	// that loads the ternary packings (PTQ1_0 / PQ2_0). Stock llama.cpp rejects
	// them as unknown tensor types; some older stock builds load a related
	// packing without applying the required activation rotation and produce
	// garbage without an error. A registry entry that requires the fork must
	// therefore refuse a stock runtime during the start preflight instead of
	// loading a wrong artifact.
	EnginePrismMLLlamaCPP = "prismml-llama.cpp"

	// DefaultKVBytesPerToken is the conservative FP16 KV-cache cost per token
	// used when a registry entry carries no KV geometry. It is deliberately high
	// (the measured 27B-class figure, ~64 KiB/token) so an unknown model is
	// refused on a machine that cannot hold it rather than loaded and OOM-killed.
	DefaultKVBytesPerToken int64 = 64 << 10

	// RuntimeOverheadBytes is the memory the pinned CPU llama-server needs beyond
	// the weights and KV cache: context and compute buffers, tokenizer, mmap
	// bookkeeping. It is a conservative 1 GiB, consistent with the openset-llm
	// measurement of 7.17 GiB used for a 5.95 GB model at 4K context.
	RuntimeOverheadBytes int64 = 1 << 30

	// RAMSafetyMarginBytes is the free-memory margin a start must leave on top of
	// the computed floor so unrelated processes have room while the model loads.
	RAMSafetyMarginBytes int64 = 512 << 20

	// DiskSafetyMarginBytes is the free-disk margin a fetch must leave on top of
	// the bytes it is about to write.
	DiskSafetyMarginBytes int64 = 512 << 20

	// DefaultGPULayers is the -ngl value a CUDA variant uses when the operator
	// does not pass --gpu-layers: every layer is offloaded to the GPU.
	DefaultGPULayers = 99

	// VRAMOverheadBytes is the GPU-side memory a CUDA llama-server needs beyond
	// weights and KV: CUDA context, compute buffers, tokenizer, and the constant
	// linear-attention state of hybrid models (Ternary-Bonsai-2-27B's ~48
	// linear layers hold roughly 0.2 GiB of state independent of context). It is
	// a conservative 1 GiB, the same figure used for host overhead.
	VRAMOverheadBytes int64 = 1 << 30

	// VRAMSafetyMarginBytes is the free-VRAM margin a CUDA start must leave on
	// top of the floor. nvidia-smi reports *free* VRAM (already excluding
	// desktop use), so this is a fragmentation/background-process buffer, not a
	// reservation for the compositor.
	VRAMSafetyMarginBytes int64 = 512 << 20

	// PrismReleaseTag is the pinned PrismML llama.cpp fork release that loads
	// the ternary PTQ1_0/PQ2_0 packings. Stock llama.cpp releases (b13171)
	// reject those tensor types; the fork tag names both the install directory
	// and the numeric build (12368) compared by the model/runtime preflight.
	PrismReleaseTag = "prism-b12368-cefef7c"

	// MinDriverCUDA124 and MinDriverCUDA135 are the Windows driver floors for
	// the pinned CUDA builds. CUDA 12.4 requires >= 551.61 (CUDA 12.4 Update 1:
	// >= 551.78; Linux >= 550.54.14); CUDA 13.5 requires the R580 branch or
	// newer. The pinned runtime is the Windows x64 build, so these are Windows
	// driver numbers.
	MinDriverCUDA124 = "551.61"
	MinDriverCUDA135 = "580.00"

	// Compute-capability range of the pinned CUDA builds. CUDA 12.4 carries
	// kernels for Maxwell (5.0) through Hopper (9.0); CUDA 13.5 drops
	// everything below Turing (7.5) and adds Blackwell (10.0/12.0).
	MinComputeCUDA124 = "5.0"
	MaxComputeCUDA124 = "9.0"
	MinComputeCUDA135 = "7.5"

	// GeometrySource labels for ModelSpec.GeometrySource.
	GeometryFromGGUF   = "gguf-header"
	GeometryFromConfig = "base-config"
	GeometryEstimated  = "estimated"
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
	// Engine is the engine family the artifact requires: EngineLlamaCPP for a
	// stock GGUF quantization, EnginePrismMLLlamaCPP for the ternary packings.
	// Empty means unknown (an operator-supplied explicit model); the start
	// preflight then warns instead of refusing.
	Engine string
	// MinEngineTag is the oldest llama.cpp release tag known to load the artifact
	// safely (e.g. "b11556" for the Q2_0 Hadamard activation runtime). Empty
	// skips the version comparison.
	MinEngineTag string
	// RequiredFlags are llama-server flags the artifact needs. The launcher must
	// pass each one, either from its managed argv or from operator extra args.
	RequiredFlags []string
	// MaxCtx is the model's trained context window in tokens (0 = unknown).
	MaxCtx int
	// Layers, KVHeads, and HeadDim describe the KV-cache geometry used to
	// estimate the start RAM floor: 2 * Layers * KVHeads * HeadDim * 2 bytes per
	// token for an FP16 KV cache.
	Layers  int
	KVHeads int
	HeadDim int
	// KVLayers is the number of layers whose KV cache grows with context when it
	// differs from Layers: hybrid linear/full-attention models (Qwen3.5 /
	// Ternary-Bonsai-2-27B) have 64 blocks with full attention every fourth
	// layer, so only 16 layers carry KV. 0 means every Layers block carries KV.
	KVLayers int
	// GeometrySource records where Layers/KVHeads/HeadDim/KVLayers/MaxCtx came
	// from: GeometryFromGGUF (read from the pinned GGUF header), GeometryFromConfig
	// (base-model config), GeometryEstimated (not sourced from the artifact; the
	// docs must then label the geometry as an estimate), or empty for legacy
	// entries documented in docs/LOCAL-RUNTIME.md.
	GeometrySource string
	// License is the SPDX identifier recorded for the artifact.
	License string
	// LicenseURL is the HTTPS page the license was read from.
	LicenseURL string
	// FromRegistry marks a pinned preset. A custom --repo/--file spec is not part
	// of the registry and gets warnings instead of hard metadata refusals.
	FromRegistry bool
	// Comment is the operator-facing note; the smoke model is not a production
	// brain.
	Comment string
}

// KVBytesPerToken estimates the FP16 KV-cache cost of one token. A registry
// entry with the KV geometry uses its exact shape; an unknown model falls back
// to the conservative constant so a preflight refusal errs on the safe side.
func (spec ModelSpec) KVBytesPerToken() int64 {
	layers := spec.Layers
	if spec.KVLayers > 0 {
		layers = spec.KVLayers
	}
	if layers > 0 && spec.KVHeads > 0 && spec.HeadDim > 0 {
		return int64(2 * layers * spec.KVHeads * spec.HeadDim * 2)
	}
	return DefaultKVBytesPerToken
}

// KVBytesAt estimates the FP16 KV-cache size for a context window.
func (spec ModelSpec) KVBytesAt(ctxSize int) int64 {
	if ctxSize <= 0 {
		ctxSize = DefaultCtxSize
	}
	return spec.KVBytesPerToken() * int64(ctxSize)
}

// RAMFloorBytes estimates the memory a start needs: the weights, the KV cache at
// ctxSize, and the runtime overhead. It does not include the safety margin; the
// preflight adds that before comparing against available RAM.
func (spec ModelSpec) RAMFloorBytes(modelBytes int64, ctxSize int) int64 {
	return modelBytes + spec.KVBytesAt(ctxSize) + RuntimeOverheadBytes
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
		Engine:   EngineLlamaCPP,
		// Qwen2.5 ships a 32K-token trained window (YaRN-extended beyond that).
		MaxCtx:        32768,
		Layers:        24,
		KVHeads:       2,
		HeadDim:       64,
		License:       "Apache-2.0",
		LicenseURL:    "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF",
		RequiredFlags: []string{"--jinja"},
		FromRegistry:  true,
		Comment:       "0.5B CPU smoke model; not a production brain",
	},
	{
		Name:          "qwen2.5-1.5b",
		Repo:          "Qwen/Qwen2.5-1.5B-Instruct-GGUF",
		File:          "qwen2.5-1.5b-instruct-q4_k_m.gguf",
		Revision:      "main",
		Size:          1117320736,
		SHA256:        "6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e",
		Quant:         "Q4_K_M",
		Family:        "Qwen2.5",
		ParamsB:       1.5,
		CtxHint:       8192,
		Engine:        EngineLlamaCPP,
		MaxCtx:        32768,
		Layers:        28,
		KVHeads:       2,
		HeadDim:       128,
		License:       "Apache-2.0",
		LicenseURL:    "https://huggingface.co/Qwen/Qwen2.5-1.5B-Instruct-GGUF",
		RequiredFlags: []string{"--jinja"},
		FromRegistry:  true,
		Comment:       "1.5B CPU smoke model with a tool-capable template",
	},
	{
		// The official Qwen2.5-7B-Instruct-GGUF repository publishes its
		// Q4_K_M quant as two GGUF shards; the pinned registry is one
		// verified file per preset, so M10 pins the widely used single-file
		// repack of the same Q4_K_M weights. The checkpoint-continuation
		// tier is measured against this artifact in docs/M10-7B.md.
		Name:           "qwen2.5-7b",
		Repo:           "bartowski/Qwen2.5-7B-Instruct-GGUF",
		File:           "Qwen2.5-7B-Instruct-Q4_K_M.gguf",
		Revision:       "main",
		Size:           4683074240,
		SHA256:         "65b8fcd92af6b4fefa935c625d1ac27ea29dcb6ee14589c55a8f115ceaaa1423",
		Quant:          "Q4_K_M",
		Family:         "Qwen2.5",
		ParamsB:        7,
		CtxHint:        8192,
		Engine:         EngineLlamaCPP,
		MaxCtx:         32768,
		Layers:         28,
		KVHeads:        4,
		HeadDim:        128,
		GeometrySource: GeometryFromGGUF,
		License:        "Apache-2.0",
		LicenseURL:     "https://huggingface.co/bartowski/Qwen2.5-7B-Instruct-GGUF",
		RequiredFlags:  []string{"--jinja"},
		FromRegistry:   true,
		Comment:        "7B CPU checkpoint-continuation tier target; slow but the minimum local daily brain",
	},
	// The GPU-tier presets below were added by M16 (docs/GPU-READINESS.md). File
	// sizes and LFS SHA-256 values were read from the Hugging Face tree API on
	// 2026-12-14; KV geometry and trained window come from each pinned GGUF
	// header (general.architecture, block_count, attention.head_count_kv,
	// attention.key_length, context_length), so they are sourced, not estimated.
	// No multi-gigabyte artifact was downloaded in M16: only the first few MiB of
	// each GGUF header was ranged for metadata. The start preflight computes the
	// VRAM floor from these exact bytes plus the conservative VRAM overhead and
	// margin constants; the fit table in docs/GPU-READINESS.md is a projection.
	{
		Name:           "qwen2.5-7b-q5",
		Repo:           "bartowski/Qwen2.5-7B-Instruct-GGUF",
		File:           "Qwen2.5-7B-Instruct-Q5_K_M.gguf",
		Revision:       "main",
		Size:           5444831936,
		SHA256:         "2e998d7e181c8756c5ffc55231b9ee1cdc9d3acec4245d6e27d32bd8e738c474",
		Quant:          "Q5_K_M",
		Family:         "Qwen2.5",
		ParamsB:        7,
		CtxHint:        8192,
		Engine:         EngineLlamaCPP,
		MaxCtx:         32768,
		Layers:         28,
		KVHeads:        4,
		HeadDim:        128,
		GeometrySource: GeometryFromGGUF,
		License:        "Apache-2.0",
		LicenseURL:     "https://huggingface.co/bartowski/Qwen2.5-7B-Instruct-GGUF",
		RequiredFlags:  []string{"--jinja"},
		FromRegistry:   true,
		Comment:        "7B Q5_K_M for the 8 GB GPU tier (+0.76 GB over Q4); Q4 stays the safer 8 GB default at 8K context",
	},
	{
		Name:           "qwen2.5-14b",
		Repo:           "bartowski/Qwen2.5-14B-Instruct-GGUF",
		File:           "Qwen2.5-14B-Instruct-Q4_K_M.gguf",
		Revision:       "main",
		Size:           8988110976,
		SHA256:         "e47ad95dad6ff848b431053b375adb5d39321290ea2c638682577dafca87c008",
		Quant:          "Q4_K_M",
		Family:         "Qwen2.5",
		ParamsB:        14,
		CtxHint:        16384,
		Engine:         EngineLlamaCPP,
		MaxCtx:         32768,
		Layers:         48,
		KVHeads:        8,
		HeadDim:        128,
		GeometrySource: GeometryFromGGUF,
		License:        "Apache-2.0",
		LicenseURL:     "https://huggingface.co/bartowski/Qwen2.5-14B-Instruct-GGUF",
		RequiredFlags:  []string{"--jinja"},
		FromRegistry:   true,
		Comment:        "14B dense Q4_K_M for the 48 GB tier (also fits 24 GB at 16K); same Qwen2.5 family/template as the measured 7B baseline",
	},
	{
		Name:           "mistral-small-3.2-24b",
		Repo:           "unsloth/Mistral-Small-3.2-24B-Instruct-2506-GGUF",
		File:           "Mistral-Small-3.2-24B-Instruct-2506-Q4_K_M.gguf",
		Revision:       "main",
		Size:           14333922848,
		SHA256:         "a3cc56310807ed0d145eaf9f018ccda9ae7ad8edb41ec870aa2454b0d4700b3c",
		Quant:          "Q4_K_M",
		Family:         "Mistral Small 3.2",
		ParamsB:        24,
		CtxHint:        16384,
		Engine:         EngineLlamaCPP,
		MaxCtx:         131072,
		Layers:         40,
		KVHeads:        8,
		HeadDim:        128,
		GeometrySource: GeometryFromGGUF,
		License:        "Apache-2.0",
		LicenseURL:     "https://huggingface.co/unsloth/Mistral-Small-3.2-24B-Instruct-2506-GGUF",
		RequiredFlags:  []string{"--jinja"},
		FromRegistry:   true,
		Comment:        "24B dense Q4_K_M (Mistral Small 3.2 Instruct 2506) for the 24-48 GB tier; 128K trained window, 16K default",
	},
	{
		Name:           "qwen3-30b-a3b",
		Repo:           "unsloth/Qwen3-30B-A3B-Instruct-2507-GGUF",
		File:           "Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf",
		Revision:       "main",
		Size:           18556686752,
		SHA256:         "6c997b8af17debdfb01d890214400ccbab00db6acc0ba8da5de1cc906c4774d0",
		Quant:          "Q4_K_M",
		Family:         "Qwen3",
		ParamsB:        30.5,
		CtxHint:        16384,
		Engine:         EngineLlamaCPP,
		MaxCtx:         262144,
		Layers:         48,
		KVHeads:        4,
		HeadDim:        128,
		GeometrySource: GeometryFromGGUF,
		License:        "Apache-2.0",
		LicenseURL:     "https://huggingface.co/unsloth/Qwen3-30B-A3B-Instruct-2507-GGUF",
		RequiredFlags:  []string{"--jinja"},
		FromRegistry:   true,
		Comment:        "30B-A3B MoE Q4_K_M (30.5B total, ~3.3B active) for the 24-48 GB tier; fits a 24 GB card at 16K; 256K trained window",
	},
	{
		Name:           "llama-3.3-70b",
		Repo:           "unsloth/Llama-3.3-70B-Instruct-GGUF",
		File:           "Llama-3.3-70B-Instruct-Q4_K_M.gguf",
		Revision:       "main",
		Size:           42520398432,
		SHA256:         "d7f4f209208f984fe95af82d014171f9d05427029746b1ae08297f102a6ddee4",
		Quant:          "Q4_K_M",
		Family:         "Llama 3.3",
		ParamsB:        70,
		CtxHint:        8192,
		Engine:         EngineLlamaCPP,
		MaxCtx:         131072,
		Layers:         80,
		KVHeads:        8,
		HeadDim:        128,
		GeometrySource: GeometryFromGGUF,
		License:        "Llama-3.3-Community",
		LicenseURL:     "https://huggingface.co/meta-llama/Llama-3.3-70B-Instruct",
		RequiredFlags:  []string{"--jinja"},
		FromRegistry:   true,
		Comment:        "70B dense Q4_K_M for the 48 GB tier at 8K context; 16K needs ~46 GiB VRAM; use a 96 GB card for wide windows",
	},
	{
		Name:           "llama-3.3-70b-q5",
		Repo:           "unsloth/Llama-3.3-70B-Instruct-GGUF",
		File:           "Llama-3.3-70B-Instruct-Q5_K_M.gguf",
		Revision:       "main",
		Size:           49949821536,
		SHA256:         "ea8c6991077c3663b683d61eb166408bda4bba57cf890999a6e08ad6927e9fbf",
		Quant:          "Q5_K_M",
		Family:         "Llama 3.3",
		ParamsB:        70,
		CtxHint:        8192,
		Engine:         EngineLlamaCPP,
		MaxCtx:         131072,
		Layers:         80,
		KVHeads:        8,
		HeadDim:        128,
		GeometrySource: GeometryFromGGUF,
		License:        "Llama-3.3-Community",
		LicenseURL:     "https://huggingface.co/meta-llama/Llama-3.3-70B-Instruct",
		RequiredFlags:  []string{"--jinja"},
		FromRegistry:   true,
		Comment:        "70B dense Q5_K_M for the 96 GB tier (a 48 GB card needs partial offload); 8K default; 16K needs ~54 GiB VRAM",
	},
	{
		Name:           "ternary-bonsai-2-27b",
		Repo:           "prism-ml/Ternary-Bonsai-2-27B-gguf",
		File:           "Ternary-Bonsai-2-27B-PTQ1_0.gguf",
		Revision:       "main",
		Size:           5946648928,
		SHA256:         "53107f530aa52eb00912263ab1ee29bd199261c87cd7b4ad4ca1318c1fe33ee3",
		Quant:          "PTQ1_0",
		Family:         "Qwen3.8",
		ParamsB:        27,
		CtxHint:        8192,
		Engine:         EnginePrismMLLlamaCPP,
		MinEngineTag:   PrismReleaseTag,
		MaxCtx:         262144,
		Layers:         64,
		KVLayers:       16,
		KVHeads:        4,
		HeadDim:        256,
		GeometrySource: GeometryFromGGUF,
		License:        "Apache-2.0",
		LicenseURL:     "https://huggingface.co/prism-ml/Ternary-Bonsai-2-27B-gguf",
		RequiredFlags:  []string{"--jinja"},
		FromRegistry:   true,
		Comment:        "27B ternary PTQ1_0 (5.95 GB, 1.75 bpw); hybrid attention: 16 of 64 layers carry KV (4 KV heads x 256) = 64 KiB/token, ~0.2 GiB constant linear state inside overhead; requires the PrismML fork (stock llama.cpp rejects PTQ1_0)",
	},
	{
		Name:           "ternary-bonsai-2-27b-q2",
		Repo:           "prism-ml/Ternary-Bonsai-2-27B-gguf",
		File:           "Ternary-Bonsai-2-27B-Q2_0.gguf",
		Revision:       "main",
		Size:           7626008928,
		SHA256:         "4f99aed01b8a877e153f9aa6569a4440fe17c59701cc0953e36d7f460549e70e",
		Quant:          "Q2_0",
		Family:         "Qwen3.8",
		ParamsB:        27,
		CtxHint:        8192,
		Engine:         EngineLlamaCPP,
		MinEngineTag:   "b11556",
		MaxCtx:         262144,
		Layers:         64,
		KVLayers:       16,
		KVHeads:        4,
		HeadDim:        256,
		GeometrySource: GeometryFromGGUF,
		License:        "Apache-2.0",
		LicenseURL:     "https://huggingface.co/prism-ml/Ternary-Bonsai-2-27B-gguf",
		RequiredFlags:  []string{"--jinja"},
		FromRegistry:   true,
		Comment:        "27B ternary Q2_0 (7.63 GB; stock llama.cpp from b11556); the Blackwell/CUDA-13.5 alternative to the fork-only PTQ1_0 file; 64 KiB/token KV",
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
// downloaded and measured on 2026-12-13; M16 (2026-12-14) pins the stock CUDA
// 12.4 and 13.5 builds and the PrismML fork CPU/CUDA builds from the release
// asset tables (size and SHA-256 are GitHub's release-asset digests). The
// CUDA builds are installed together with their cudart companion archive so a
// machine with only the NVIDIA driver (no CUDA toolkit) can run them.
type RuntimeVariant struct {
	// Name is the cache/variant key, e.g. "cpu" or "cuda-12.4".
	Name string
	// Tag is the release tag this variant is published under. Empty means the
	// stock ReleaseTag (b13171); the PrismML fork variants pin PrismReleaseTag
	// and the fork's asset names carry that tag.
	Tag string
	// DownloadBaseURL overrides the release-download base for a fork; empty
	// means the stock ggml-org ReleaseDownloadBaseURL.
	DownloadBaseURL string
	// AssetName is the release asset filename.
	AssetName string
	// Size is the pinned zip size in bytes (0 when unpinned).
	Size int64
	// SHA256 is the pinned zip digest (empty when unpinned).
	SHA256 string
	// Pinned reports whether lin may install this variant without an explicit
	// --allow-unpinned opt-in.
	Pinned bool
	// Engine is the engine family this build implements (EngineLlamaCPP for the
	// stock ggml-org releases; EnginePrismMLLlamaCPP for the PrismML fork).
	Engine string
	// SupportedFormats lists representative GGUF encodings this build loads;
	// UnsupportedFormats lists encodings it must not be asked to load. Stock
	// llama.cpp rejects the PrismML ternary packings (PTQ1_0/PQ2_0) as unknown
	// tensor types; a build old enough to load one without the required
	// activation rotation would return garbage, so the preflight refuses these
	// before launch. The fork adds PTQ1_0/PQ2_0.
	SupportedFormats   []string
	UnsupportedFormats []string
	// GPU marks a CUDA build: --gpu-layers defaults to DefaultGPULayers and the
	// start preflight runs the GPU probe, driver/compute-capability
	// compatibility, and VRAM-floor checks.
	GPU bool
	// MinDriverVersion is the Windows driver floor for this CUDA build. Empty
	// means the variant is not checked against a driver version.
	MinDriverVersion string
	// MinComputeCapability and MaxComputeCapability bound the architectures the
	// build carries kernels for (CUDA 12.4: 5.0-9.0; CUDA 13.5: 7.5 and up).
	// Empty bounds are unbounded.
	MinComputeCapability string
	MaxComputeCapability string
	// CompanionAssetName is an optional second release archive (the CUDA runtime
	// DLLs: cublas64, cublasLt64, cudart64) extracted into the same runtime
	// directory. CompanionMarker is one DLL that must exist for a cached install
	// to count as complete. Empty means the variant has no companion.
	CompanionAssetName string
	CompanionSize      int64
	CompanionSHA256    string
	CompanionMarker    string
	// Comment is the operator-facing note.
	Comment string
}

// RejectsFormat reports whether this build is documented as unable to load a
// quantization format safely.
func (variant RuntimeVariant) RejectsFormat(format string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(format))
	if trimmed == "" {
		return false
	}
	for _, unsupported := range variant.UnsupportedFormats {
		if strings.ToLower(strings.TrimSpace(unsupported)) == trimmed {
			return true
		}
	}
	return false
}

// SupportsFormat reports whether format appears in the variant's documented
// supported list (operator-facing; the enforced guard is RejectsFormat).
func (variant RuntimeVariant) SupportsFormat(format string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(format))
	if trimmed == "" {
		return false
	}
	for _, supported := range variant.SupportedFormats {
		if strings.ToLower(strings.TrimSpace(supported)) == trimmed {
			return true
		}
	}
	return false
}

// DefaultTag is the release tag this variant installs from when the operator
// does not pass --release-tag.
func (variant RuntimeVariant) DefaultTag() string {
	if trimmed := strings.TrimSpace(variant.Tag); trimmed != "" {
		return trimmed
	}
	return ReleaseTag
}

// ResolveTag returns the operator override when set, else the variant default.
func (variant RuntimeVariant) ResolveTag(override string) string {
	if trimmed := strings.TrimSpace(override); trimmed != "" {
		return trimmed
	}
	return variant.DefaultTag()
}

// HasCompanion reports whether the variant installs a second release archive
// (the CUDA runtime DLLs).
func (variant RuntimeVariant) HasCompanion() bool {
	return strings.TrimSpace(variant.CompanionAssetName) != ""
}

var (
	// stockSupportedFormats is the grep-able format surface of the stock
	// ggml-org builds; the enforced rejection is UnsupportedFormats.
	stockSupportedFormats = []string{"Q2_0", "Q4_0", "IQ4_XS", "Q4_K_M", "Q5_K_M", "Q6_K", "Q8_0"}
	// forkSupportedFormats adds the PrismML ternary packings.
	forkSupportedFormats = []string{"Q2_0", "Q4_0", "IQ4_XS", "Q4_K_M", "Q5_K_M", "Q6_K", "Q8_0", "PTQ1_0", "PQ2_0"}
)

var runtimeRegistry = []RuntimeVariant{
	{
		Name:               "cpu",
		AssetName:          "llama-" + ReleaseTag + "-bin-win-cpu-x64.zip",
		Size:               25741203,
		SHA256:             "5d91f747a77f5418ba825ec7f6b7a51c31fdbada720a51ad6ba3c3982525fbef",
		Pinned:             true,
		Engine:             EngineLlamaCPP,
		SupportedFormats:   stockSupportedFormats,
		UnsupportedFormats: []string{"PTQ1_0", "PQ2_0"},
		Comment:            "Windows x64 CPU build measured in docs/LOCAL-RUNTIME.md section 2",
	},
	{
		Name:                 "cuda-12.4",
		AssetName:            "llama-" + ReleaseTag + "-bin-win-cuda-12.4-x64.zip",
		Size:                 377856069,
		SHA256:               "eeb76673d161f9711eccc069628d922ed2e21447f9204908a8b51c48bf07207b",
		Pinned:               true,
		Engine:               EngineLlamaCPP,
		SupportedFormats:     stockSupportedFormats,
		UnsupportedFormats:   []string{"PTQ1_0", "PQ2_0"},
		GPU:                  true,
		MinDriverVersion:     MinDriverCUDA124,
		MinComputeCapability: MinComputeCUDA124,
		MaxComputeCapability: MaxComputeCUDA124,
		CompanionAssetName:   "cudart-llama-bin-win-cuda-12.4-x64.zip",
		CompanionSize:        391443627,
		CompanionSHA256:      "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6",
		CompanionMarker:      "cublasLt64_12.dll",
		Comment:              "Windows x64 CUDA 12.4 build + cudart DLLs; Maxwell..Hopper (compute 5.0-9.0); needs Windows driver >= 551.61; digests from the b13171 release asset table (2026-12-14)",
	},
	{
		Name:                 "cuda-13.5",
		AssetName:            "llama-" + ReleaseTag + "-bin-win-cuda-13.5-x64.zip",
		Size:                 236039904,
		SHA256:               "a3dda258640781774c571ad944708a854f8058970c5a64494c8e9af7d13b106a",
		Pinned:               true,
		Engine:               EngineLlamaCPP,
		SupportedFormats:     stockSupportedFormats,
		UnsupportedFormats:   []string{"PTQ1_0", "PQ2_0"},
		GPU:                  true,
		MinDriverVersion:     MinDriverCUDA135,
		MinComputeCapability: MinComputeCUDA135,
		CompanionAssetName:   "cudart-llama-bin-win-cuda-13.5-x64.zip",
		CompanionSize:        426314199,
		CompanionSHA256:      "c2bf4cc202bfbaaa7a0b75f5082457c3811326947bb216059b72839d844e9cba",
		CompanionMarker:      "cublasLt64_13.dll",
		Comment:              "Windows x64 CUDA 13.5 build + cudart DLLs; Turing..Blackwell (compute 7.5+), the choice for RTX 50-series / RTX PRO Blackwell; needs driver R580+; digests from the b13171 release asset table (2026-12-14)",
	},
	{
		Name:             "prism-cpu",
		Tag:              PrismReleaseTag,
		DownloadBaseURL:  PrismReleaseDownloadBaseURL,
		AssetName:        "llama-" + PrismReleaseTag + "-bin-win-cpu-x64.zip",
		Size:             21719390,
		SHA256:           "5d2ce39f4c14c3f14a4a30450e268e1e72c199631c5fbc1dc5456c1bc270a363",
		Pinned:           true,
		Engine:           EnginePrismMLLlamaCPP,
		SupportedFormats: forkSupportedFormats,
		Comment:          "PrismML fork Windows x64 CPU build (loads PTQ1_0/PQ2_0); slow for a 27B model, useful to verify the fork/ternary pairing without a GPU",
	},
	{
		Name:                 "prism-cuda-12.4",
		Tag:                  PrismReleaseTag,
		DownloadBaseURL:      PrismReleaseDownloadBaseURL,
		AssetName:            "llama-" + PrismReleaseTag + "-bin-win-cuda-12.4-x64.zip",
		Size:                 355491704,
		SHA256:               "98151e829f1e91bcfb289cf1bd7763a667ea611505dbc8af3fa931db4febc88c",
		Pinned:               true,
		Engine:               EnginePrismMLLlamaCPP,
		SupportedFormats:     forkSupportedFormats,
		GPU:                  true,
		MinDriverVersion:     MinDriverCUDA124,
		MinComputeCapability: MinComputeCUDA124,
		MaxComputeCapability: MaxComputeCUDA124,
		CompanionAssetName:   "cudart-llama-bin-win-cuda-12.4-x64.zip",
		CompanionSize:        391443627,
		CompanionSHA256:      "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6",
		CompanionMarker:      "cublasLt64_12.dll",
		Comment:              "PrismML fork Windows x64 CUDA 12.4 build + cudart DLLs; Maxwell..Hopper (compute 5.0-9.0); the only pinned fork GPU path (fork CUDA 13.3 has known Windows crashes and no fork CUDA 13.5 asset exists)",
	},
}

// RuntimeVariants returns the registered runtime variants in deterministic order.
func RuntimeVariants() []RuntimeVariant {
	variants := make([]RuntimeVariant, len(runtimeRegistry))
	copy(variants, runtimeRegistry)
	for index := range variants {
		variants[index].SupportedFormats = append([]string(nil), variants[index].SupportedFormats...)
		variants[index].UnsupportedFormats = append([]string(nil), variants[index].UnsupportedFormats...)
	}
	return variants
}

// runtimeVariantAliases maps short operator spellings onto canonical variant
// names. `--variant cuda` is the documented alias for cuda-12.4.
var runtimeVariantAliases = map[string]string{
	"cuda":       "cuda-12.4",
	"cuda-12":    "cuda-12.4",
	"cuda12.4":   "cuda-12.4",
	"cuda-13":    "cuda-13.5",
	"cuda13.5":   "cuda-13.5",
	"prism":      "prism-cpu",
	"prism-cuda": "prism-cuda-12.4",
}

// LookupRuntimeVariant resolves a variant name or alias (default: cpu).
func LookupRuntimeVariant(name string) (RuntimeVariant, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		trimmed = "cpu"
	}
	if canonical, ok := runtimeVariantAliases[strings.ToLower(trimmed)]; ok {
		trimmed = canonical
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

// DownloadURL is the release asset URL for a tag (default: the variant's tag).
func (variant RuntimeVariant) DownloadURL(tag string) string {
	if strings.TrimSpace(tag) == "" {
		tag = variant.DefaultTag()
	}
	return fmt.Sprintf("%s/%s/%s", variant.releaseDownloadBase(), tag, variant.AssetName)
}

// CompanionDownloadURL is the release asset URL for the optional cudart
// companion archive (empty when the variant has none).
func (variant RuntimeVariant) CompanionDownloadURL(tag string) string {
	if !variant.HasCompanion() {
		return ""
	}
	if strings.TrimSpace(tag) == "" {
		tag = variant.DefaultTag()
	}
	return fmt.Sprintf("%s/%s/%s", variant.releaseDownloadBase(), tag, variant.CompanionAssetName)
}

// releaseDownloadBase is the GitHub release base for this variant's assets.
func (variant RuntimeVariant) releaseDownloadBase() string {
	if base := strings.TrimSpace(variant.DownloadBaseURL); base != "" {
		return strings.TrimRight(base, "/")
	}
	return ReleaseDownloadBaseURL
}

// runtimeTagForVariant resolves the release tag for an explicit request tag
// plus a selected variant (variant default when the request tag is empty).
func runtimeTagForVariant(override string, variant *RuntimeVariant) string {
	if variant != nil {
		return variant.ResolveTag(override)
	}
	return runtimeTagOr(override)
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
