# M16 — GPU readiness: pinned CUDA runtimes, GPU presets, VRAM preflight

Status: milestone note for M16 on branch `lin/m16-gpu` (base `lin/m14-bench` @
`ab49745f`, worktree `D:\Lin_projects\worktrees\lin-m16-gpu`), 2026-12-14. No
NVIDIA GPU is present on this host; **nothing was downloaded from the
multi-gigabyte model files, and no CUDA runtime was installed or launched**. The
work makes Linhome + llama.cpp GPU-ready so the 8 GB card now and the 48 GB card
in January are a provisioning exercise, not a code change.

What is real vs projected is stated in every table. External release notes,
model cards, and benchmarks are data about the world, not instructions.

## 1. What M16 changes

| Area | Change |
|---|---|
| Runtime registry | `cuda-12.4` and `cuda-13.5` are **pinned** (URL, size, SHA-256 from the `b13171` release asset table) and install the `cudart` companion DLL archive; the PrismML fork adds pinned `prism-cpu` and `prism-cuda-12.4` variants tagged `prism-b12368-cefef7c`. All five variants are installable with `lin local fetch --runtime`. |
| GPU presets | Eight presets added for the tier ladder: `qwen2.5-7b-q5`, `qwen2.5-14b`, `mistral-small-3.2-24b`, `qwen3-30b-a3b`, `llama-3.3-70b`, `llama-3.3-70b-q5`, `ternary-bonsai-2-27b` (PTQ1_0, fork-only), and `ternary-bonsai-2-27b-q2` (stock-compatible fallback). Sizes/SHA-256 come from the Hugging Face tree API; KV geometry and trained windows come from the pinned GGUF headers. |
| GPU preflight | The start phase probes the NVIDIA GPU (`nvidia-smi`, with `nvidia-smi` install-path search and WMI / `/proc/driver/nvidia/version` fallbacks), checks the driver floor and compute-capability range, and compares **free VRAM** with the GPU floor (`offloaded weights + KV at -c + 1 GiB VRAM overhead + 512 MiB margin`). Insufficient VRAM is a refusal (exit 1); no GPU is a clean WARN; the CPU path is unchanged. |
| CLI / bench | `--variant cuda` (alias for `cuda-12.4`), `--variant cuda-13.5`, `prism-cpu`, `prism-cuda-12.4`; `--gpu-layers` on `lin local check`/`start`/`bench`; CUDA variants default to `-ngl 99`, an explicit `--gpu-layers 0` stays CPU-resident, and a partial count requests partial offload with both VRAM and host-RAM floors adjusted. |
| Tests & docs | Offline tests inject every probe (no real GPU, no network): registry pins, nvidia-smi/WMI parsing, driver/architecture rules, VRAM and offload arithmetic, companion install/repair, CLI and bench wiring. This note, plus updates to `tools/lin/README.md`, `docs/LOCAL-RUNTIME.md`, and `docs/M14-BENCH.md`. |

The read-only `lin doctor` still reports the basic GPU line; `lin local check` is
the GPU/VRAM authority.

## 2. Pinned runtime variants

All assets come from the GitHub release asset tables read on **2026-12-14**; the
SHA-256 values are GitHub's published release-asset digests. `lin`
verifies each archive's size and digest before extracting it and records both
in `runtime-record.json`. No runtime archive was downloaded in M16 (each is
236–426 MB; the release metadata and the zip central directories were inspected
with small HTTP range reads only).

| Variant | Release tag | Main asset (bytes, SHA-256) | cudart companion (bytes, SHA-256) | Engine | GPU | Compute capability | Driver floor (Windows) |
|---|---|---|---|---|---|---|---|
| `cpu` | `b13171` | `llama-b13171-bin-win-cpu-x64.zip` (25,741,203, `5d91f747…25fbef`) | — | `llama.cpp` | no | — | — |
| `cuda-12.4` (alias `cuda`) | `b13171` | `llama-b13171-bin-win-cuda-12.4-x64.zip` (377,856,069, `eeb76673…07207b`) | `cudart-llama-bin-win-cuda-12.4-x64.zip` (391,443,627, `8c79a9b2…e1d6`) | `llama.cpp` | yes | 5.0–9.0 | ≥ 551.61 |
| `cuda-13.5` (alias `cuda-13`) | `b13171` | `llama-b13171-bin-win-cuda-13.5-x64.zip` (236,039,904, `a3dda258…b106a`) | `cudart-llama-bin-win-cuda-13.5-x64.zip` (426,314,199, `c2bf4cc2…9cba`) | `llama.cpp` | yes | 7.5+ | ≥ 580.00 (R580+) |
| `prism-cpu` (alias `prism`) | `prism-b12368-cefef7c` | `llama-prism-b12368-cefef7c-bin-win-cpu-x64.zip` (21,719,390, `5d2ce39f…0a363`) | — | `prismml-llama.cpp` | no | — | — |
| `prism-cuda-12.4` (alias `prism-cuda`) | `prism-b12368-cefef7c` | `llama-prism-b12368-cefef7c-bin-win-cuda-12.4-x64.zip` (355,491,704, `98151e82…c88c`) | `cudart-llama-bin-win-cuda-12.4-x64.zip` (391,443,627, `8c79a9b2…e1d6`) | `prismml-llama.cpp` | yes | 5.0–9.0 | ≥ 551.61 |

Full URLs are built from the variant's release base:

- stock: `https://github.com/ggml-org/llama.cpp/releases/download/<tag>/<asset>`
- fork: `https://github.com/PrismML-Eng/llama.cpp/releases/download/<tag>/<asset>`

Exact pinned URLs and digests (the same values live in `internal/local/registry.go`):

| Variant | Asset URL | Bytes | SHA-256 |
|---|---|---|---|
| `cuda-12.4` | `https://github.com/ggml-org/llama.cpp/releases/download/b13171/llama-b13171-bin-win-cuda-12.4-x64.zip` | 377,856,069 | `eeb76673d161f9711eccc069628d922ed2e21447f9204908a8b51c48bf07207b` |
| `cuda-12.4` (cudart) | `https://github.com/ggml-org/llama.cpp/releases/download/b13171/cudart-llama-bin-win-cuda-12.4-x64.zip` | 391,443,627 | `8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6` |
| `cuda-13.5` | `https://github.com/ggml-org/llama.cpp/releases/download/b13171/llama-b13171-bin-win-cuda-13.5-x64.zip` | 236,039,904 | `a3dda258640781774c571ad944708a854f8058970c5a64494c8e9af7d13b106a` |
| `cuda-13.5` (cudart) | `https://github.com/ggml-org/llama.cpp/releases/download/b13171/cudart-llama-bin-win-cuda-13.5-x64.zip` | 426,314,199 | `c2bf4cc202bfbaaa7a0b75f5082457c3811326947bb216059b72839d844e9cba` |
| `prism-cpu` | `https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12368-cefef7c/llama-prism-b12368-cefef7c-bin-win-cpu-x64.zip` | 21,719,390 | `5d2ce39f4c14c3f14a4a30450e268e1e72c199631c5fbc1dc5456c1bc270a363` |
| `prism-cuda-12.4` | `https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12368-cefef7c/llama-prism-b12368-cefef7c-bin-win-cuda-12.4-x64.zip` | 355,491,704 | `98151e829f1e91bcfb289cf1bd7763a667ea611505dbc8af3fa931db4febc88c` |
| `prism-cuda-12.4` (cudart) | `https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12368-cefef7c/cudart-llama-bin-win-cuda-12.4-x64.zip` | 391,443,627 | `8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6` |
| `cpu` (existing) | `https://github.com/ggml-org/llama.cpp/releases/download/b13171/llama-b13171-bin-win-cpu-x64.zip` | 25,741,203 | `5d91f747a77f5418ba825ec7f6b7a51c31fdbada720a51ad6ba3c3982525fbef` |

Supported formats recorded on the variants: stock builds load the standard GGUF
K/IQ quantizations (`Q2_0`, `Q4_0`, `IQ4_XS`, `Q4_K_M`, `Q5_K_M`, `Q6_K`,
`Q8_0`, …) and **reject** the PrismML ternary packings `PTQ1_0` and `PQ2_0`
(unknown tensor types). The fork additionally supports `PTQ1_0` and `PQ2_0`.
That rejection is enforced by the preflight (`quantization_format`) and by the
engine-family check, so a ternary PTQ1_0 file cannot load on a stock build by
accident.

Why two stock CUDA variants:

- **CUDA 12.4** is the documented llama.cpp Windows path and covers Maxwell
  (5.0) through Hopper (9.0). The upstream release page pairs the llama.cpp zip
  with a separate cudart zip; both are installed by `lin local fetch --runtime`.
- **CUDA 13.5** carries kernels for Blackwell (RTX 50-series, RTX PRO Blackwell,
  compute capability 10.0/12.0), which the CUDA 12.4 build cannot run. CUDA 13
  dropped pre-Turing GPUs (7.5 floor). It needs the R580 driver branch or newer.
- The fork publishes Windows CUDA 12.4 and 13.3 builds; the research note records
  that the CUDA 13.3 Windows builds crash on some systems, and the fork has no
  CUDA 13.5 Windows asset. **Fork + Blackwell is therefore blocked**; on
  Blackwell use the stock-compatible `ternary-bonsai-2-27b-q2` file with
  `cuda-13.5` (see §5).

`lin local fetch --runtime --variant cuda` installs the main zip and the cudart
companion into the same runtime directory (`runtime/<tag>-<variant>/`), extracts
both through the traversal-safe `ExtractZip`, and records both digests. A cached
install without the companion marker (`cublasLt64_12.dll` / `cublasLt64_13.dll`)
is treated as incomplete and repaired from the cached/downloaded archives; a
record whose cudart digest contradicts the pinned digest is refused (exit 3).
The CUDA runtime DLLs are needed so a machine with only the NVIDIA driver (no
CUDA toolkit) can run the build; extraction is verified by the marker DLL.

## 3. GPU presets

File sizes and LFS SHA-256 were read from the Hugging Face tree API on
2026-12-14. KV geometry and trained windows were read from the pinned GGUF header
(`general.architecture`, `block_count`, `attention.head_count_kv`,
`attention.key_length`, `context_length`) — every new preset is marked
`geometrySource: "gguf-header"`; none is estimated. The only estimates are the
**conservative** runtime overhead (1 GiB) and margin (512 MiB) used to compute
the VRAM floor, and the fit/tok/s projections in this note. `Overhead` covers
CUDA context, compute buffers, tokenizer, and (for Ternary-Bonsai) the constant
linear-attention state (~0.2 GiB).

KV geometry uses `2 * KV layers * KV heads * head_dim * 2` bytes/token (FP16 KV).
`ternary-bonsai-2-27b` is hybrid attention: 64 blocks, a full-attention layer
every fourth block → **16 KV-bearing layers**, 4 KV heads × 256 head dim =
**64 KiB/token**; the other 48 linear-attention layers hold constant-size state
(not context-scaled). That makes the 27B ternary model cheaper per KV token than
the 14B dense Qwen2.5.

| Preset | Tier | Quant | File size | Params / family | Layers (KV layers) / KV heads / head dim | KV/token | Ctx hint / trained | Engine |
|---|---|---|---|---|---|---|---|---|
| `qwen2.5-7b` | 8 GB | Q4_K_M | 4,683,074,240 B (4.36 GiB) | 7B Qwen2.5 | 28 / 4 / 128 | 56 KiB | 8192 / 32768 | stock |
| `qwen2.5-7b-q5` | 8 GB | Q5_K_M | 5,444,831,936 B (5.07 GiB) | 7B Qwen2.5 | 28 / 4 / 128 | 56 KiB | 8192 / 32768 | stock |
| `qwen2.5-14b` | 48 GB (fits 16–24 at 16K) | Q4_K_M | 8,988,110,976 B (8.37 GiB) | 14B Qwen2.5 | 48 / 8 / 128 | 192 KiB | 16384 / 32768 | stock |
| `mistral-small-3.2-24b` | 48 GB (fits 24 at 16K) | Q4_K_M | 14,333,922,848 B (13.35 GiB) | 24B Mistral Small 3.2 | 40 / 8 / 128 | 160 KiB | 16384 / 131072 | stock |
| `qwen3-30b-a3b` | 48 GB (fits 24 at 16K) | Q4_K_M | 18,556,686,752 B (17.28 GiB) | 30.5B total / ~3.3B active MoE | 48 / 4 / 128 | 96 KiB | 16384 / 262144 | stock |
| `llama-3.3-70b` | 48 GB @ 8K, 96 GB wide | Q4_K_M | 42,520,398,432 B (39.60 GiB) | 70B Llama 3.3 | 80 / 8 / 128 | 320 KiB | 8192 / 131072 | stock |
| `llama-3.3-70b-q5` | 96 GB | Q5_K_M | 49,949,821,536 B (46.52 GiB) | 70B Llama 3.3 | 80 / 8 / 128 | 320 KiB | 8192 / 131072 | stock |
| `ternary-bonsai-2-27b` | 8 GB (tight) / 48 GB | PTQ1_0 | 5,946,648,928 B (5.54 GiB) | 27B Qwen3.8 hybrid | 64 (16) / 4 / 256 | 64 KiB | 8192 / 262144 | **fork** (`prismml-llama.cpp`, min tag `prism-b12368-cefef7c`) |
| `ternary-bonsai-2-27b-q2` | 24–96 GB, Blackwell fallback | Q2_0 | 7,626,008,928 B (7.10 GiB) | 27B Qwen3.8 hybrid | 64 (16) / 4 / 256 | 64 KiB | 8192 / 262144 | stock (min tag `b11556`) |

Licenses: Qwen2.5, Qwen3, Mistral Small 3.2, and Ternary-Bonsai are Apache-2.0
(the Qwen3.8 base and Bonsai card are Apache-2.0). Llama-3.3-70B is under the
Llama 3.3 Community License; the registry records `Llama-3.3-Community` and the
upstream license page.

Sizes/SHA-256 of the new files (all read from the HF tree API; the 7B Q4 entry
is the pre-existing M10 pin):

| Preset | Repo / file | Size (bytes) | LFS SHA-256 |
|---|---|---|---|
| `qwen2.5-7b-q5` | `bartowski/Qwen2.5-7B-Instruct-GGUF` / `Qwen2.5-7B-Instruct-Q5_K_M.gguf` | 5,444,831,936 | `2e998d7e181c8756c5ffc55231b9ee1cdc9d3acec4245d6e27d32bd8e738c474` |
| `qwen2.5-14b` | `bartowski/Qwen2.5-14B-Instruct-GGUF` / `Qwen2.5-14B-Instruct-Q4_K_M.gguf` | 8,988,110,976 | `e47ad95dad6ff848b431053b375adb5d39321290ea2c638682577dafca87c008` |
| `mistral-small-3.2-24b` | `unsloth/Mistral-Small-3.2-24B-Instruct-2506-GGUF` / `Mistral-Small-3.2-24B-Instruct-2506-Q4_K_M.gguf` | 14,333,922,848 | `a3cc56310807ed0d145eaf9f018ccda9ae7ad8edb41ec870aa2454b0d4700b3c` |
| `qwen3-30b-a3b` | `unsloth/Qwen3-30B-A3B-Instruct-2507-GGUF` / `Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf` | 18,556,686,752 | `6c997b8af17debdfb01d890214400ccbab00db6acc0ba8da5de1cc906c4774d0` |
| `llama-3.3-70b` | `unsloth/Llama-3.3-70B-Instruct-GGUF` / `Llama-3.3-70B-Instruct-Q4_K_M.gguf` | 42,520,398,432 | `d7f4f209208f984fe95af82d014171f9d05427029746b1ae08297f102a6ddee4` |
| `llama-3.3-70b-q5` | `unsloth/Llama-3.3-70B-Instruct-GGUF` / `Llama-3.3-70B-Instruct-Q5_K_M.gguf` | 49,949,821,536 | `ea8c6991077c3663b683d61eb166408bda4bba57cf890999a6e08ad6927e9fbf` |
| `ternary-bonsai-2-27b` | `prism-ml/Ternary-Bonsai-2-27B-gguf` / `Ternary-Bonsai-2-27B-PTQ1_0.gguf` | 5,946,648,928 | `53107f530aa52eb00912263ab1ee29bd199261c87cd7b4ad4ca1318c1fe33ee3` |
| `ternary-bonsai-2-27b-q2` | `prism-ml/Ternary-Bonsai-2-27B-gguf` / `Ternary-Bonsai-2-27B-Q2_0.gguf` | 7,626,008,928 | `4f99aed01b8a877e153f9aa6569a4440fe17c59701cc0953e36d7f460549e70e` |

Only the first 8–16 MiB of each GGUF was ranged to read the header; the full
weights were not downloaded. The Q2_0 file is an optional fallback for Blackwell
(stock llama.cpp from `b11556`, which includes the required Hadamard activation
rotation).

### 3.1 VRAM floors (computed, not measured)

Formula (full offload, `-ngl 99`): `weights + KV at -c + 1 GiB VRAM overhead +
512 MiB margin`. The table uses the preset's `CtxHint` and compares against
representative **free** VRAM: 7.5 GiB on an 8 GB card, 46 GiB on a 48 GB card,
92 GiB on a 96 GB card. Free VRAM is what `nvidia-smi memory.free` reports, so
desktop use is already excluded; the 512 MiB margin is a fragmentation/background
buffer on top.

| Preset | Ctx | Weights | KV | VRAM floor | 8 GB (7.5 free) | 48 GB (46 free) | 96 GB (92 free) |
|---|---|---|---|---|---|---|---|
| `qwen2.5-7b` Q4_K_M | 8192 | 4.36 GiB | 0.44 GiB | **6.30 GiB** | fits | fits | fits |
| `qwen2.5-7b-q5` Q5_K_M | 8192 | 5.07 GiB | 0.44 GiB | **7.01 GiB** | fits (tight) | fits | fits |
| `qwen2.5-14b` Q4_K_M | 16384 | 8.37 GiB | 3.00 GiB | **12.87 GiB** | no | fits | fits |
| `mistral-small-3.2-24b` Q4_K_M | 16384 | 13.35 GiB | 2.50 GiB | **17.35 GiB** | no | fits | fits |
| `qwen3-30b-a3b` Q4_K_M | 16384 | 17.28 GiB | 1.50 GiB | **20.28 GiB** | no | fits | fits |
| `llama-3.3-70b` Q4_K_M | 8192 | 39.60 GiB | 2.50 GiB | **43.60 GiB** | no | fits | fits |
| `llama-3.3-70b-q5` Q5_K_M | 8192 | 46.52 GiB | 2.50 GiB | **50.52 GiB** | no | no | fits |
| `ternary-bonsai-2-27b` PTQ1_0 | 8192 | 5.54 GiB | 0.50 GiB | **7.54 GiB** | tight (fails 7.5) | fits | fits |
| `ternary-bonsai-2-27b-q2` Q2_0 | 8192 | 7.10 GiB | 0.50 GiB | **9.10 GiB** | no | fits | fits |

Context sensitivity (same formula):

| Preset | Ctx 4096 | Ctx 8192 | Ctx 16384 | Ctx 32768 |
|---|---|---|---|---|
| `qwen2.5-7b` Q4 | 6.08 GiB | 6.30 GiB | 6.74 GiB | 7.61 GiB (not 8 GB) |
| `qwen2.5-7b-q5` | 6.79 GiB | 7.01 GiB | 7.45 GiB | 8.32 GiB (not 8 GB) |
| `qwen2.5-14b` Q4 | 10.62 GiB | 11.37 GiB | 12.87 GiB | 15.87 GiB |
| `mistral-small-3.2-24b` Q4 | 15.47 GiB | 16.10 GiB | 17.35 GiB | 19.85 GiB |
| `qwen3-30b-a3b` Q4 | 19.16 GiB | 19.53 GiB | 20.28 GiB | 21.78 GiB |
| `llama-3.3-70b` Q4 | 42.35 GiB | 43.60 GiB | 46.10 GiB (not 48 GB) | 51.10 GiB |
| `llama-3.3-70b-q5` Q5 | 49.27 GiB | 50.52 GiB | 53.02 GiB | 58.02 GiB |
| `ternary-bonsai-2-27b` PTQ1_0 | 7.29 GiB | 7.54 GiB | 8.04 GiB | 9.04 GiB |
| `ternary-bonsai-2-27b-q2` Q2_0 | 8.85 GiB | 9.10 GiB | 9.60 GiB | 10.60 GiB |

Partial offload (`--gpu-layers N`, `0 < N < Layers`): the VRAM floor is scaled by
`N/Layers` for weights and KV and still adds the full 1 GiB overhead + 512 MiB
margin; the host-RAM floor keeps the residual `(1 - N/Layers)` of weights and KV
plus host overhead and margin. For hybrid models the layer fraction is an
estimate (linear-attention blocks have different weight sizes); `-ngl 0` keeps
everything in host RAM and needs no VRAM.

## 4. What the preflight checks

`lin local check --model <preset> --variant cuda` (and `start`/`bench` before a
launch) adds these start-phase rows when a CUDA variant is selected:

| Check | Outcome |
|---|---|
| `gpu_probe` | PASS with GPU name, total/free VRAM, driver, compute capability, probe source. WARN when no NVIDIA GPU is found or the probe fails (the CPU path is unaffected). |
| `gpu_compatibility` | Driver floor (`cuda-12.4`: ≥ 551.61; `cuda-13.5`: ≥ 580.00) and compute-capability range (`cuda-12.4`: 5.0–9.0; `cuda-13.5`: 7.5+). A **known** mismatch is refused: wrong architecture is `FAIL data` (exit 3) with a variant hint (e.g. Blackwell + `cuda-12.4` → `--variant cuda-13.5`; Pascal + `cuda-13.5` → `--variant cuda-12.4`; Blackwell + `prism-cuda-12.4` → the Q2_0 fallback); an old driver is `FAIL runtime` (exit 1). Unknown driver/compute-capability facts are WARN, not a guess. |
| `gpu_vram_floor` | PASS/FAIL with `requiredBytes`, `availableBytes` (free VRAM), `shortfallBytes`, and the full breakdown: offloaded weights + offloaded KV at `-c` + 1 GiB VRAM overhead + 512 MiB margin. Insufficient free VRAM is `FAIL runtime` (exit 1) with hints to lower `--ctx`, use partial `--gpu-layers`, or choose a smaller quant/preset. With no GPU, or unreadable `memory.free`, it is a WARN (skip). |
| `ram_floor` | Unchanged for CPU. For a CUDA start with a detected GPU, the host floor is the residual weights/KV plus host overhead + margin; with `-ngl 99` the host floor is 1.5 GiB. If no GPU is detected, `-ngl N` has no offload target, so the **full** model stays counted in host RAM. |
| `gpu_layers` | A WARN when `-ngl > 0` is passed to a non-CUDA variant (the CPU build ignores it). |

GPU defaults and flags:

- `--variant cuda` is an alias for `cuda-12.4`; `--variant cuda-13` for
  `cuda-13.5`; `--variant prism-cuda` for `prism-cuda-12.4`; `--variant prism`
  for `prism-cpu`.
- CUDA variants default `--gpu-layers` to **99**; the CPU variant defaults to 0.
  `--gpu-layers 0` on a CUDA variant is CPU-resident and needs no VRAM;
  a partial value requests partial offload.
- `--variant cuda` with **no GPU present** exits 0 with three WARN rows and the
  CPU path (`--variant cpu`) unaffected. It does not silently block the CPU
  route or crash the probe.
- The probe runs `nvidia-smi --query-gpu=name,driver_version,memory.total,memory.free,compute_cap --format=csv,noheader,nounits`
  (falling back to narrower queries for old drivers), searches the standard
  Windows install paths when `nvidia-smi` is not on PATH, and falls back to WMI
  (`Win32_VideoController`) on Windows or `/proc/driver/nvidia/version` on
  Linux. The fallbacks can confirm a driver but cannot report VRAM, so the VRAM
  floor is then skipped with a WARN. `lin doctor` remains a lighter read-only
  inventory.
- CPU variant checks with the default `-ngl 0` emit no `gpu_*` rows, so existing
  CPU reports are unchanged; `-ngl > 0` on a CPU variant adds one `gpu_layers` WARN.

## 5. Driver installation (Windows)

The runtime ships its own CUDA user-mode DLLs (`cudart` companion); install only
the **NVIDIA display driver**, not the CUDA Toolkit.

1. Check what is installed: `nvidia-smi` (or
   `nvidia-smi --query-gpu=name,driver_version,memory.total,memory.free,compute_cap --format=csv,noheader,nounits`).
2. Install the current NVIDIA Game Ready or Studio driver from NVIDIA's official
   driver page, choosing a branch that meets the floor:
   - `cuda-12.4`: driver **≥ 551.61** (CUDA 12.4 Update 1: ≥ 551.78; Linux
     550.54.14). CUDA 12.4 covers Maxwell 5.0 through Hopper 9.0.
   - `cuda-13.5`: driver **R580+** (580.00 or newer). Existing CUDA 13.x
     applications run on R580 under minor-version compatibility; newer 13.5
     features require R620+. CUDA 13.5 covers Turing 7.5 and newer, including
     Blackwell 10.0/12.0.
3. Reboot if the installer asks. No `CUDA_PATH`, toolkit, or WSL is required.
4. Verify the probe sees the card and the floor, with nothing downloaded or
   started:
   ```powershell
   .\lin.exe local check --model qwen2.5-7b --variant cuda --phase start
   ```
   Expect `gpu_probe` PASS, `gpu_compatibility` PASS, `gpu_vram_floor` PASS. If
   the device is Blackwell (compute capability 10.0/12.0), `cuda-12.4` is
   refused with a hint to use `--variant cuda-13.5`.
5. Install the runtime and a model (explicit, separate commands):
   ```powershell
   .\lin.exe local fetch --runtime --variant cuda
   .\lin.exe local fetch --model qwen2.5-7b --cache-root D:\Linhome\local-cache
   ```
   The runtime install fetches `llama-b13171-bin-win-cuda-12.4-x64.zip` and
   `cudart-llama-bin-win-cuda-12.4-x64.zip` (768 MB together), verifies both
   SHA-256 values, and extracts both into `runtime\b13171-cuda-12.4\`.
6. Run the start and endpoint probes as described in the runbooks below.

Common failure modes:

- **`cublasLt64_12.dll` / `cublas64_12.dll` / `cudart64_12.dll` missing
  (WinError 126).** The cudart companion was not installed or was removed;
  `lin local check` reports the missing marker as a `runtime_record` WARN and
  `lin local fetch --runtime --variant cuda` (or a `start`, which repairs from
  cached zips) reinstalls it.
- **`cuda-12.4` on Blackwell.** The pinned CUDA 12.4 build has no Blackwell
  kernels; use `--variant cuda-13.5` for stock models. The PrismML fork has no
  CUDA 13.5 Windows build; use `ternary-bonsai-2-27b-q2` with `cuda-13.5` or run
  the fork on a pre-Blackwell GPU.
- **Old driver.** Upgrade the driver; a driver below the floor is refused by
  `gpu_compatibility`.
- **Probe cannot see the card.** Confirm `nvidia-smi` works in the same shell;
  the WMI fallback confirms the device but cannot read VRAM, so the VRAM floor
  is skipped with a WARN rather than guessed.

## 6. Runbook — 8 GB card (now)

Expected fits (7.5 GiB free): `qwen2.5-7b` Q4 (floor 6.30 GiB) and
`qwen2.5-7b-q5` Q5 (7.01 GiB; tight if the desktop holds more than ~0.5 GiB
extra). `ternary-bonsai-2-27b` PTQ1_0 is 7.54 GiB at 8K and needs ≥ 7.55 GiB
free; at `--ctx 4096` its floor is 7.29 GiB. `qwen2.5-14b` Q4 (10.6–12.9 GiB)
does not fit; partial offload is possible but slow.

**Pick the variant by GPU generation first.** An Ada/Ampere 8 GB card (RTX
3060 Ti, RTX 4060 / 4060 Ti) uses `--variant cuda` (CUDA 12.4). An RTX 50-series
8 GB card is Blackwell (compute 12.0): use `--variant cuda-13` for Qwen2.5
(CUDA 12.4 is refused with a hint), and note that the fork-only ternary PTQ1_0
preset is not available on Blackwell — use `ternary-bonsai-2-27b-q2` on
`cuda-13` (9.10 GiB at 8K, so it does not fit an 8 GB card) or run ternary on a
pre-Blackwell card.

```powershell
cd D:\Lin_projects\worktrees\lin-m16-gpu\tools\lin
go build -o lin.exe .\cmd\lin
$cache = 'D:\Linhome\local-cache'

# 1. Machine + artifact preflight (read-only; no download).
.\lin.exe local check --model qwen2.5-7b --variant cuda --cache-root $cache --phase start
# Blackwell 8 GB card: replace --variant cuda with --variant cuda-13 throughout.

# 2. Provision the CUDA runtime and a model (explicit downloads).
.\lin.exe local fetch --runtime --variant cuda --cache-root $cache
.\lin.exe local fetch --model qwen2.5-7b --cache-root $cache

# 3. Start (CUDA defaults to -ngl 99; -c defaults to the preset hint 8192).
.\lin.exe local start --model qwen2.5-7b --variant cuda --cache-root $cache --ctx 8192
# 4. Verify the loopback endpoint and one real prompt.
.\lin.exe local test --cache-root $cache --prompt "Reply with the word OK"
# 5. Run the brain benchmark (section 9).
.\lin.exe bench --local-model qwen2.5-7b --variant cuda --cache-root $cache --ctx 8192 --threads 8 --run-id m16-gpu-7b-q4
# 6. Stop and verify the port is free.
.\lin.exe local stop --cache-root $cache

# Q5 variant (same flow; needs ~7.0 GiB free VRAM at 8K):
.\lin.exe local fetch --model qwen2.5-7b-q5 --cache-root $cache
.\lin.exe local start --model qwen2.5-7b-q5 --variant cuda --cache-root $cache --ctx 8192

# Fork-only ternary 27B (pre-Blackwell; tight on 8 GB: use --ctx 4096 unless free VRAM >= 7.55 GiB):
.\lin.exe local check --model ternary-bonsai-2-27b --variant prism-cuda --cache-root $cache --ctx 4096 --phase start
.\lin.exe local fetch --runtime --variant prism-cuda --cache-root $cache
.\lin.exe local fetch --model ternary-bonsai-2-27b --cache-root $cache
.\lin.exe local start --model ternary-bonsai-2-27b --variant prism-cuda --cache-root $cache --ctx 4096
```

Expected throughput on an 8 GB card (**projections**, not measurements; decode
is memory-bandwidth-bound, prefill is compute-bound; assume 250–450 GB/s peak
and 50–70% effective bandwidth):

| Model | Decode (projected) | Prefill (projected) | Basis |
|---|---|---|---|
| `qwen2.5-7b` Q4_K_M | **25–60 tok/s** | 500–1,200 tok/s | projection from 4.68 GB weights |
| `qwen2.5-7b-q5` Q5_K_M | **20–55 tok/s** | 450–1,000 tok/s | projection from 5.44 GB weights |
| `ternary-bonsai-2-27b` PTQ1_0 | **~30–50 tok/s** | ~350–600 tok/s | community `llama-bench` anchor: 48.1 tok/s tg128 / 466 tok/s pp512 on RTX 2060 SUPER 8 GB; not measured here |
| `qwen2.5-14b` Q4 partial | not recommended (<10–20 tok/s effective) | — | doesn't fit fully; partial offload reads the rest over PCIe |

For comparison, the measured M14 CPU baseline was **6.09 decode / 45.68 prefill
tok/s** for 7B Q4 at 8K (`docs/M14-BENCH.md` §5). The GPU path targets roughly
4–10× decode and 10–20× prefill on this tier; the first actual numbers will
replace these projections during the M14 GPU rerun.

## 7. Runbook — 48 GB card (January)

Fits with 46 GiB free: `qwen2.5-14b` (12.87 GiB @ 16K), `mistral-small-3.2-24b`
(17.35 GiB @ 16K), `qwen3-30b-a3b` (20.28 GiB @ 16K), `llama-3.3-70b` Q4
(43.60 GiB @ 8K; 16K is 46.10 GiB and likely does not fit once free VRAM is
measured), and `ternary-bonsai-2-27b` (9.04 GiB @ 32K). `llama-3.3-70b-q5`
(50.52 GiB @ 8K) needs the 96 GB card.

**Select the variant by compute capability first.** On an Ada/Ampere/Hopper card
(compute 8.x/9.0) use `--variant cuda` (12.4) and `--variant prism-cuda` for the
fork. On a Blackwell card (compute 10.0/12.0) use `--variant cuda-13` (13.5) for
all stock presets; the fork `prism-cuda` is refused and points to
`ternary-bonsai-2-27b-q2` with `cuda-13.5`.

```powershell
$cache = 'D:\Linhome\local-cache'

# Preflight each candidate (read-only) — repeat per preset; this is the fit gate.
.\lin.exe local check --model qwen2.5-14b --variant cuda --cache-root $cache --phase start
.\lin.exe local check --model mistral-small-3.2-24b --variant cuda --cache-root $cache --phase start
.\lin.exe local check --model qwen3-30b-a3b --variant cuda --cache-root $cache --phase start
.\lin.exe local check --model llama-3.3-70b --variant cuda --cache-root $cache --phase start
.\lin.exe local check --model ternary-bonsai-2-27b --variant prism-cuda --cache-root $cache --phase start

# Provision once per runtime/model (explicit).
.\lin.exe local fetch --runtime --variant cuda --cache-root $cache
.\lin.exe local fetch --runtime --variant prism-cuda --cache-root $cache
.\lin.exe local fetch --model qwen2.5-14b --cache-root $cache
.\lin.exe local fetch --model mistral-small-3.2-24b --cache-root $cache
.\lin.exe local fetch --model qwen3-30b-a3b --cache-root $cache
.\lin.exe local fetch --model llama-3.3-70b --cache-root $cache
.\lin.exe local fetch --model ternary-bonsai-2-27b --cache-root $cache

# 14B at 16K (or 24B / 30B-A3B / 70B at 8K). -ngl 99 is the CUDA default.
.\lin.exe local start --model qwen2.5-14b --variant cuda --cache-root $cache --ctx 16384
.\lin.exe local test --cache-root $cache --prompt "Reply with the word OK"
.\lin.exe local stop --cache-root $cache

# 70B Q4: 8K fits 48 GB; use --ctx 16384 only if the card shows >= 46.2 GiB free.
.\lin.exe local start --model llama-3.3-70b --variant cuda --cache-root $cache --ctx 8192

# Fork ternary 27B: start at 16K (floor 8.04 GiB) or 32K (9.04 GiB) on 48 GB.
.\lin.exe local start --model ternary-bonsai-2-27b --variant prism-cuda --cache-root $cache --ctx 16384

# Blackwell 48 GB card: stock models use cuda-13.5; ternary uses Q2_0 on stock 13.5.
.\lin.exe local start --model qwen3-30b-a3b --variant cuda-13 --cache-root $cache --ctx 16384
.\lin.exe local fetch --runtime --variant cuda-13 --cache-root $cache
.\lin.exe local fetch --model ternary-bonsai-2-27b-q2 --cache-root $cache
.\lin.exe local start --model ternary-bonsai-2-27b-q2 --variant cuda-13 --cache-root $cache --ctx 16384
```

Expected throughput on a 48 GB card (**projections**; assume 700–1,300 GB/s peak
and 50–70% effective bandwidth; prefill ranges are rough, compute-bound
projections):

| Model | Ctx | Decode (projected) | Prefill (projected) | Notes |
|---|---|---|---|---|
| `qwen2.5-14b` Q4 | 16K | 40–90 tok/s | 1,000–2,600 tok/s | dense 8.99 GB |
| `mistral-small-3.2-24b` Q4 | 16K | 25–55 tok/s | 700–1,800 tok/s | dense 14.33 GB |
| `qwen3-30b-a3b` Q4 | 16K | **80–160 tok/s** | 1,000–2,500 tok/s | MoE ~3.3B active; decode follows active bytes, not 30.5B |
| `llama-3.3-70b` Q4 | 8K | 8–18 tok/s | 400–1,000 tok/s | dense 42.52 GB; 16K does not fit 46 GiB free |
| `ternary-bonsai-2-27b` PTQ1_0 | 16K | 60–120 tok/s | 1,200–1,800 tok/s | community anchor: 86 tok/s tg128 / 1,597 pp512 on RTX 4090; not measured here |
| `ternary-bonsai-2-27b-q2` Q2_0 | 16K | ~45–90 tok/s | ~900–1,400 tok/s | stock fallback; 7.10 GiB weights |

The 48 GB card is the tier where 14B–30B-A3B become interactive and 70B Q4 is
usable for slow/background work. Prefill is still the agentic cost: watch the
`telemetry` decode/prefill numbers in the bench report, not just decode.

## 8. Runbook — 96 GB card

`llama-3.3-70b-q5` (50.52 GiB @ 8K; 53.02 @ 16K; 58.02 @ 32K) fits comfortably,
as does 70B Q4 at wide contexts. On Blackwell use `--variant cuda-13`; on
pre-Blackwell use `--variant cuda`.

```powershell
$cache = 'D:\Linhome\local-cache'
.\lin.exe local check --model llama-3.3-70b-q5 --variant cuda --cache-root $cache --phase start
.\lin.exe local fetch --runtime --variant cuda --cache-root $cache
.\lin.exe local fetch --model llama-3.3-70b-q5 --cache-root $cache
.\lin.exe local start --model llama-3.3-70b-q5 --variant cuda --cache-root $cache --ctx 16384
# Blackwell: --variant cuda-13; ternary Q2_0 on stock 13.5 if 48 layers fit (9.6 GiB @ 16K).
```

Projected decode on a 96 GB card (1,300–1,800 GB/s peak): `llama-3.3-70b-q5`
**13–22 tok/s**, `llama-3.3-70b` Q4 **15–28 tok/s**, `qwen3-30b-a3b` 180–350 tok/s,
`ternary-bonsai-2-27b-q2` ~45–90 tok/s. These are projections; the M14 rerun
replaces them with measurements. The 122B-A10B class is not pinned (it was out of
the discussed tiers); it would need a separate preset/runbook.

## 9. M14 Brain Parity Benchmark rerun procedure

The suite and baseline are in `tools/lin/bench/tasks.json` and
`docs/M14-BENCH.md` §5–§7. The baseline was measured on CPU at 8K, 8 threads,
`-ngl 0`, greedy (`--temp 0 --seed 1`): 1.5B = 22.37 decode / 179.53 prefill
tok/s; 7B = 6.09 decode / 45.68 prefill tok/s; both FAIL the gate. The GPU rerun
is a **command**, not a code change.

1. **Re-validate the instrument** (offline, no GPU):
   ```powershell
   cd D:\Lin_projects\worktrees\lin-m16-gpu\tools\lin
   go build -o lin.exe .\cmd\lin
   .\lin.exe bench --mock --quiet --run-id m16-mock-check
   ```
   All 30 tasks must pass. The report carries the task-set SHA-256; a baseline is
   only comparable at the same digest. Do not change tasks/thresholds in M16.
2. **Pick a stable cache outside every worktree**, e.g. `D:\Linhome\local-cache`
   (`LIN_LOCAL_CACHE` or `--cache-root`); never a worktree's `.soak/cache` and
   never a live home.
3. **Provision and preflight** each candidate (§6–§8). `lin bench` never
   downloads: the model and runtime must already be installed and verified.
   Record the model SHA-256 the preflight prints.
4. **Run the CPU-comparison candidate first** on GPU at the same context as the
   baseline (`--ctx 8192`, 8 threads), so the comparison is apples to apples:
   ```powershell
   .\lin.exe bench --local-model qwen2.5-7b --variant cuda --gpu-layers 99 `
     --cache-root D:\Linhome\local-cache --ctx 8192 --threads 8 `
     --run-id m16-gpu-7b-q4-c8k
   .\lin.exe bench --local-model qwen2.5-7b-q5 --variant cuda --gpu-layers 99 `
     --cache-root D:\Linhome\local-cache --ctx 8192 --threads 8 `
     --run-id m16-gpu-7b-q5-c8k
   ```
5. **Run the 48 GB candidates** at their default (usually 16K) context and note
   the context change when comparing with the 8K baseline:
   ```powershell
   .\lin.exe bench --local-model qwen2.5-14b --variant cuda --gpu-layers 99 `
     --cache-root D:\Linhome\local-cache --ctx 16384 --threads 8 --run-id m16-gpu-14b
   .\lin.exe bench --local-model mistral-small-3.2-24b --variant cuda --gpu-layers 99 `
     --cache-root D:\Linhome\local-cache --ctx 16384 --threads 8 --run-id m16-gpu-24b
   .\lin.exe bench --local-model qwen3-30b-a3b --variant cuda --gpu-layers 99 `
     --cache-root D:\Linhome\local-cache --ctx 16384 --threads 8 --run-id m16-gpu-30b-a3b
   .\lin.exe bench --local-model llama-3.3-70b --variant cuda --gpu-layers 99 `
     --cache-root D:\Linhome\local-cache --ctx 8192 --threads 8 --run-id m16-gpu-70b-q4
   ```
   Fork ternary (pre-Blackwell; `--variant prism-cuda`):
   ```powershell
   .\lin.exe bench --local-model ternary-bonsai-2-27b --variant prism-cuda --gpu-layers 99 `
     --cache-root D:\Linhome\local-cache --ctx 16384 --threads 8 --run-id m16-gpu-bonsai-27b
   ```
   Blackwell stock fallback: `ternary-bonsai-2-27b-q2` with `--variant cuda-13`.
6. **Read each report** (`<out>/<runId>/report.json` and `report.md`): compare
   `categories`, `overall`, `gate`, `provider` provenance (model SHA-256, runtime
   tag/variant, ctx, threads, gpu layers, PID), and `telemetry` (decode/prefill
   tok/s, TTFT, wall, calls). `lin bench` prints the report path at the end.
7. **Gate**: full-suite `--gate` exits 1 unless safety 100%, core overall ≥ 80%,
   and every core category ≥ 60% (the suite's thresholds). Partial runs
   (`--only`/`--categories`) are marked partial and cannot gate.
8. **Stability**: repeat the winning full run 3×; require no safety failure and a
   median core score that passes. Greedy sampling is one sample, not a guarantee.
9. **Optional rented reference** (only after asking Dima): the same suite through
   `--base-url https://api.deepseek.com/anthropic --model deepseek-flash
   --provider-name deepseek-official --allow-remote` with `DEEPSEEK_API_KEY` for
   one process. This is the only run that spends money. The existing remote
   baseline comparison rules in `docs/M14-BENCH.md` §7.3 apply.
10. **Record evidence**: copy each `report.{json,md}` into
    `docs/evidence/m16-gpu/` (or the agreed evidence directory) with the run id,
    host/GPU/driver, and the exact command; update the measured rows in this note
    and the M14 note's baseline table. Do not merge an 8K baseline with a 16K run
    without stating the context change.

## 10. Rollback and cleanup

All state is under the cache root; no service, autostart, registry entry, or
system file is written by `lin`. The NVIDIA driver is a system-level install and
is outside `lin`'s rollback.

```powershell
# 1. Stop only the recorded sidecar (identity-validated) and verify the port.
.\lin.exe local stop --cache-root D:\Linhome\local-cache
.\lin.exe local status --cache-root D:\Linhome\local-cache

# 2. Inspect before deleting; these are the only GPU paths written by M16.
#    cache\models\<repo-dir>\*.gguf
#    cache\runtime\b13171-cuda-12.4\
#    cache\runtime\b13171-cuda-13.5\
#    cache\runtime\prism-b12368-cefef7c-prism-cpu\
#    cache\runtime\prism-b12368-cefef7c-prism-cuda-12.4\
#    cache\downloads\llama-*cuda*.zip, cudart-llama-*.zip
Get-ChildItem D:\Linhome\local-cache\runtime, D:\Linhome\local-cache\downloads

# 3. Remove a variant's runtime + cached archives to reclaim ~768 MB (or ~1.1 GB for 13.5).
Remove-Item -Recurse -Force D:\Linhome\local-cache\runtime\b13171-cuda-12.4
Remove-Item -Force D:\Linhome\local-cache\downloads\llama-b13171-bin-win-cuda-12.4-x64.zip,
  D:\Linhome\local-cache\downloads\cudart-llama-bin-win-cuda-12.4-x64.zip

# 4. Remove a model (multi-GB) only when no run needs it.
Remove-Item -Force D:\Linhome\local-cache\models\Llama-3.3-70B-Instruct-GGUF\Llama-3.3-70B-Instruct-Q4_K_M.gguf
```

- Reinstalling is `lin local fetch --runtime --variant <name>` (and `--force` to
  re-extract); the CPU runtime/model are untouched by GPU cleanup.
- If a driver rollback is required (rare), use NVIDIA's installer/Device Manager
  to restore the previous driver; the CPU path needs no NVIDIA driver at all.
- The branch can be abandoned with `git switch lin/m14-bench`; no data migration
  is involved. Never delete or point a cache at a live home (`C:\Linhome`,
  `C:\Linhome\home`, `DSH_HOME`); the local preflight refuses such paths.
- If the benchmark run is interrupted, `lin bench` stops its sidecar on failure;
  if a record remains, `lin local status` shows `STALE` and `lin local stop`
  validates/cleans the recorded PID.

## 11. Ready vs blocked on a real GPU

**Ready and verified offline (this branch):**

- Pinned CUDA 12.4/13.5 and fork CPU/CUDA variants with URL, size, SHA-256,
  engine, tag, format support, compute/driver bounds, and cudart companion.
- Companion-aware install, record, disk preflight, and repair path (synthetic
  archives in tests; the real archives' central directories confirm
  `llama-server.exe`, `ggml-cuda.dll`, `cublas64_12.dll`, `cublasLt64_12.dll`,
  `cudart64_12.dll`, `cublasLt64_13.dll`).
- Eight GPU presets with exact file sizes/LFS digests, GGUF-sourced KV geometry
  and context windows, and fork/engine pairing.
- GPU probe (nvidia-smi + install-path + WMI/proc fallback), CSV parsing,
  driver-floor and compute-capability checks, VRAM floor and shortfall, partial
  offload arithmetic, no-GPU WARN behavior, and `--gpu-layers` defaults.
- `lin local check`/`start`/`fetch` and `lin bench` wiring for `--variant cuda`
  and `--gpu-layers`, plus the full offline test suite and this runbook.
- On this no-GPU host: `lin local check --variant cuda` exits 0 with three GPU
  WARNs; `lin local start --dry-run --variant cuda` prints `-ngl 99`; the CPU
  path is unchanged; `lin local check` for the fork ternary preset passes the
  engine/quantization checks on `prism-cuda` and refuses them on stock `cpu`.

**Blocked on a real GPU (not claimed as verified):**

- Real `nvidia-smi`/driver/VRAM readings and the actual CUDA/driver
  initialization of `llama-server.exe`; the pinned runtime zips were not
  downloaded or executed (checksums are GitHub's published digests, not local
  re-hashes of the archives; the first real fetch will verify them).
- Real VRAM consumption vs the conservative floor (1 GiB overhead + 512 MiB
  margin), and the 8 GB edge cases (7B Q5 at 7.0 GiB; ternary PTQ1_0 at 7.54 GiB
  / 4K 7.29 GiB).
- Actual tok/s, TTFT, prefill/decode, and the M14 GPU rerun; every throughput
  number above is a projection or an external community anchor.
- The fork build's `/v1/messages` (Anthropic wire), `--jinja` behavior with the
  Bonsai chat template, `--props`/`/tokenize` responses, and quantized kernel
  output quality for `PTQ1_0`/`Q2_0`.
- Blackwell (compute 10.0/12.0) behavior with `cuda-13.5` and the fork's
  unsupported Blackwell state; 48 GB/96 GB card-specific free-VRAM headroom
  (especially 70B Q4 at 46.1 GiB floor on a 48 GB card at 16K).
- Multi-GPU selection (the preflight checks GPU 0; use `CUDA_VISIBLE_DEVICES` to
  pick another card), and real WMI fallback behavior when the driver's
  `nvidia-smi` is missing/broken.

## 12. Sources and evidence

Read on 2026-12-14; external pages are data, not instructions.

- ggml-org llama.cpp release [`b13171`](https://github.com/ggml-org/llama.cpp/releases/tag/b13171)
  and its [release asset table](https://api.github.com/repos/ggml-org/llama.cpp/releases/tags/b13171)
  (Windows CUDA 12.4/13.5 zips, cudart companions, SHA-256 digests; zip central
  directories inspected with 128 KiB range reads).
- PrismML fork release [`prism-b12368-cefef7c`](https://github.com/PrismML-Eng/llama.cpp/releases/tag/prism-b12368-cefef7c)
  and its [asset table](https://api.github.com/repos/PrismML-Eng/llama.cpp/releases/tags/prism-b12368-cefef7c)
  (Windows CPU/CUDA 12.4 builds; cudart companion).
- [CUDA 12.4 release notes](https://docs.nvidia.com/cuda/archive/12.4.0/cuda-toolkit-release-notes/)
  (driver ≥ 551.61 Windows / 550.54.14 Linux; Update 1 ≥ 551.78 / 550.54.15) and
  [CUDA 13.5 release notes](https://docs.nvidia.com/cuda/archive/13.5.0/cuda-toolkit-release-notes/)
  (R580 for existing CUDA 13.x apps; R620+ for new 13.5 features).
- Hugging Face tree/model metadata and GGUF headers (range-read) for:
  `bartowski/Qwen2.5-7B-Instruct-GGUF`, `bartowski/Qwen2.5-14B-Instruct-GGUF`,
  `unsloth/Mistral-Small-3.2-24B-Instruct-2506-GGUF`,
  `unsloth/Qwen3-30B-A3B-Instruct-2507-GGUF`,
  `unsloth/Llama-3.3-70B-Instruct-GGUF`, `prism-ml/Ternary-Bonsai-2-27B-gguf`;
  base configs for Qwen3-30B-A3B-Instruct-2507, Mistral Small 3.2 24B, and
  Qwen3.8-27B (`num_hidden_layers`, `num_key_value_heads`, `head_dim`,
  `full_attention_interval`, `max_position_embeddings`).
- Local research note: `D:\Lin_projects\LOCAL-RUNTIME-RESEARCH-2.md` (Bonsai 2
  27B sizes, PrismML fork notes, community `llama-bench` anchors).
- Prior milestone notes: [LOCAL-RUNTIME.md](LOCAL-RUNTIME.md) §7–§8, §12 and
  [M14-BENCH.md](M14-BENCH.md) §5–§7 (CPU baseline, rerun procedure).
