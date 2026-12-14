# Local runtime for Linhome's own brains

Status: research and prototype for the local-runtime block, starting on branch `lin/local-runtime`
(base `lin/m4-web-drill` @ `e7294d98`) and owned in Go on branch `lin/local-go`. The executable
prototype is [`tools/local-runtime/`](../tools/local-runtime/README.md); the production owner is
[`tools/lin/internal/local`](../tools/lin/README.md) with `lin local
list|fetch|start|stop|status|test` and the `lin chat --provider local` route. Evidence below was
produced on 2026-12-13 on the desktop described in section 2, with no live provider spend and with
the live home and the live DSH web port untouched.

## 0. TL;DR

| # | Question | Decision |
|---|---|---|
| 1 | Sidecar or embedded? | **Sidecar-first**: a pinned `llama-server` process on `127.0.0.1`, launched and killed by our Go supervisor; no cgo, no in-process inference. |
| 2 | Which runtime? | **llama.cpp** (MIT, GGUF, CPU/CUDA/Vulkan Windows builds, `llama-server` with both OpenAI-compatible and Anthropic Messages endpoints). Ollama is the fallback convenience path, not the base; candle and vLLM are rejected for this block. |
| 3 | Adapter needed? | **No.** `lin`'s gateway already posts Anthropic Messages to `<base>/v1/messages`, and `llama-server` serves that wire natively. One measured gap: `lin` required a non-empty `DEEPSEEK_API_KEY`; the prototype makes loopback keyless. |
| 4 | What did the CPU smoke prove? | llama.cpp `b13171` CPU build + Qwen2.5 models: `/health`, `/v1/models`, non-streaming and streaming `/v1/messages`, `/v1/chat/completions`, a keyless `lin chat` turn, a `tool_use` block, and a full two-call `lin` agent turn with a real `pwsh` tool call all pass; 0.5B decodes at ~55-68 tok/s, 1.5B at ~24-28 tok/s on this CPU. |
| 5 | Can CPU-only be a brain today? | Not for production turns. 7B-class dense models project to ~5-6 tok/s decode and require ~25-35 s of prefill for a 1.4K-token agent prompt. The i9-9900K is a smoke/batch host; the planned 12-16 GB GPU is the first usable local-brain host. |
| 6 | What does "from scratch" mean? | We build the **runtime control plane and data plane** - registry, verified downloader, cache, launcher, supervisor, provider routing, prompt/context policy, observability, fallback - and reuse an **inference kernel** (llama.cpp/ggml). Writing transformer kernels from scratch is a separate multi-year project and is not this block. |

## 1. Scope and method

The block asks what Linhome should use to run its own brains locally, how the Go side should own
that runtime, and what the current desktop can actually do. The work was: a desk survey of the
candidate runtimes against license, Windows support, acceleration, quantization, wire protocol,
process model, and memory; a prototype that downloads a pinned server and a small GGUF, starts it
on loopback, exercises the wire contracts, runs a real `lin` agent turn, and stops it by
validated PID; and one small Go seam change, gated by unit tests, so a loopback endpoint runs
without a credential.

The measured claims are limited to the artifacts named in section 2. Projections are labelled as
projections and are calibrated against the two measured models; they are not vendor claims.

## 2. What was run (evidence)

Host: Intel Core i9-9900K (8 cores / 16 threads), 63.9 GB RAM, Intel UHD 630 integrated graphics
only (no discrete GPU, no CUDA), Windows 10.0.26300, Go 1.27.1, Windows PowerShell 5.1,
`curl 8.23.0`. The desktop has 97 GB free on `C:` and 85 GB free on `D:`; the worktree is
`D:\Lin_projects\worktrees\local-runtime`.

Artifacts and their pinned identities:

| Artifact | Identity |
|---|---|
| llama.cpp release build | tag `b13171` (published 2026-12-11), asset `llama-b13171-bin-win-cpu-x64.zip`, 25,741,203 bytes, SHA-256 `5d91f747a77f5418ba825ec7f6b7a51c31fdbada720a51ad6ba3c3982525fbef`; extracted 53 files / 67,541,694 bytes |
| Smoke model | `Qwen/Qwen2.5-0.5B-Instruct-GGUF`, `qwen2.5-0.5b-instruct-q4_k_m.gguf`, 491,400,032 bytes, SHA-256 `74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db`, repo commit `9217f5db79a29953eb74d5343926648285ec7e67` |
| Second model | `Qwen/Qwen2.5-1.5B-Instruct-GGUF`, `qwen2.5-1.5b-instruct-q4_k_m.gguf`, 1,117,320,736 bytes, SHA-256 `6a1a2eb6d15622bf3c96857206351ba97e1af16c30d7a74ee38970e434e9407e`, repo commit `91cad51170dc346986eccefdc2dd33a9da36ead9` |
| 7B tier (M10) | `bartowski/Qwen2.5-7B-Instruct-GGUF`, `Qwen2.5-7B-Instruct-Q4_K_M.gguf`, 4,683,074,240 bytes, SHA-256 `65b8fcd92af6b4fefa935c625d1ac27ea29dcb6ee14589c55a8f115ceaaa1423`, HF commit `8911e8a47f92bac19d6f5c64a2e2095bd2f7d031`; single-file repack of the official two-shard Q4_K_M weights (pinned registry holds one verified file per preset) |
| Server invocation | `llama-server -m <gguf> --host 127.0.0.1 --port <auto> -c 4096 -t 8 -ngl 0 --alias local-model --jinja`; server reported `n_slots = 4`, `n_ctx_slot = 4096`, `kv_unified = true` |

Downloads were bounded: the two models plus the runtime zip total 1,634,461,971 bytes (1.52 GiB);
the whole local state is 1,702,044,241 bytes (1.59 GiB, 66 files) under the gitignored
`tools/local-runtime/.cache/`. The 0.5B smoke path alone is ~0.55 GiB.

**M10 addendum (2026-12-13, branch `lin/m10-7b`).** The Go registry now pins the 7B tier above and
the verified cache grew to 5.92 GiB (models 5.86 GiB + runtime 0.06 GiB). The 7B artifact was
fetched through the Go downloader, which needed two fixes for Hugging Face Xet-backed
repositories: the resolver now prefers the redirect hop's LFS SHA-256 (`X-Linked-ETag`) over the
CDN object's Xet-hash `ETag`, and the transfer client follows the CDN redirect chain (the resolver
client still does not, so it can inspect every hop). Measured on this host: `lin local start`
23.4–24.0 s at `-c 8192` (~11.4 s of it the full SHA-256 verification, 4.0–4.2 s llama-server
load), ≈7.9 GB server RSS, 56.7 tok/s prefill on a 1,702-token agent prompt, 5.96–8.44 tok/s
decode. Full evidence: [M10-7B.md](M10-7B.md).

Every check below passed (`Test-LocalRuntime.ps1` reported 6/6 on both models):

| Check | 0.5B Q4_K_M | 1.5B Q4_K_M |
|---|---|---|
| `GET /health` | 200 `{"status":"ok"}` | 200 `{"status":"ok"}` |
| `GET /v1/models` | id `local-model` | id `local-model` |
| `POST /v1/messages` (Anthropic wire) | 10 output tokens, 183-272 ms, 40-55 tok/s incl. prefill | 10 output tokens, 498 ms, 20 tok/s incl. prefill |
| `POST /v1/messages` with `stream: true` | SSE `message_start`, `content_block_start/delta/stop`, `message_delta`, `message_stop`; TTFT 25-103 ms; client decode 76-78 tok/s (10 deltas) | same event sequence; TTFT 143-158 ms; client decode 32.6 tok/s (10 deltas); server log eval 24-29 tok/s |
| `POST /v1/chat/completions` (OpenAI wire) | 200 with text | 200 with text |
| `lin chat` turn against the sidecar | exit 0, 4,128 ms, 1,411 input / 10 output tokens | exit 0, 5,431 ms, 1,415 input / 3 output tokens, run with `DEEPSEEK_API_KEY` cleared |

Server-side timing lines from the llama.cpp log are the most reliable measurement:

| Model | Prompt eval | Generation eval |
|---|---|---|
| 0.5B | 1,411 tokens in 3,827.90 ms = **368.61 tok/s** | 10 tokens in 163.68 ms = 54.99 tok/s (short prompts 55-68 tok/s) |
| 1.5B | 1,425 tokens in 5,279.60 ms = **269.91 tok/s** | 47 tokens in 1,927.88 ms = 23.86 tok/s |

Two stronger agentic facts were measured on the 1.5B model. A raw `/v1/messages` request with a
tool schema returned `stop_reason: "tool_use"` and `{"name":"get_time","input":{"city":"Moscow"}}`
in 1.33 s. A real keyless `lin chat --max-turns 4` turn asked to use the `pwsh` tool: step 1
emitted a `pwsh` call (`Write-Output LOCAL_MARKER_42`), the workshop ran it, step 2 summarised the
output and the turn completed (exit 0); usage was 1,425 in / 47 out and then 59 in / 33 out with
1,471 cached prefix tokens; model time across the two calls was ~9 s.

Both reasoning-effort shapes were exercised against the local server. `--effort off` (thinking
disabled) was used for the agentic turns; a default `--effort high` turn sends
`thinking: {type: "enabled"}` plus `output_config: {effort: "high"}`, and `llama-server` accepted
the request and answered normally - the Qwen2.5 generation is not a reasoning model, so the
fields have no effect. A direct streaming probe with thinking enabled returned HTTP 200 in
0.19 s and a complete SSE stream. The server's `message_delta` event also carries a
non-standard llama.cpp `timings` object (`prompt_per_second: 245.07`,
`predicted_per_second: 28.69` on that probe), which the supervisor can parse instead of timing
requests client-side.

Safety record for the run: the live DSH Web listener on `127.0.0.1:5363` was PID 21468 before and
after, and its port was never requested by the prototype. Nothing was written under
`C:\Linhome\home` or `$DSH_HOME`; every file is under the worktree or `%TEMP%`. No provider
request was made and no provider credential was read; the `lin` child ran with
`DEEPSEEK_API_KEY` cleared. The sidecar was stopped through the validated PID record and its port
verified free.

## 3. Survey of runtime options

The candidates were judged on what a Windows desktop needs today (no discrete GPU, 64 GB RAM),
what a 12-16 GB GPU changes in January, and how much of the stack Linhome would own.

| Option | License | Windows / acceleration | Quantization | API surface | Process model | Verdict |
|---|---|---|---|---|---|---|
| **llama.cpp** (`llama-server`) | MIT | First-class Windows zips: CPU, CUDA 12.4/13.5, Vulkan, SYCL, OpenVINO, ROCm; CUDA runtime ships as a separate `cudart` zip | GGUF: Q2-Q8 K-quants, IQ quants, MXFP4, imatrix; CPU and GPU kernels | `/health`, `/v1/models`, `/v1/chat/completions`, `/v1/messages` (Anthropic wire), `/v1/messages/count_tokens`, `/props`, SSE | One external `llama-server` process; mmap model; `-ngl` offloads layers | **Chosen**: single MIT binary, both wires, exact control of argv/lifetime, GPU path ready |
| **Ollama** | MIT | Native Windows/macOS/Linux apps; manages its own llama.cpp-based engine and CUDA/ROCm runtimes | GGUF via own model store; Modelfiles | OpenAI-compatible `/v1`, Anthropic-compatible `/v1/messages` on `localhost:11434`, `/api/*` | System daemon/service with its own model store, updater, and scheduler; hard to pin per binary, harder to make one killable child | Second choice: best DX and model pulling, but it owns the process model and versioning we want to own |
| **candle** | MIT OR Apache-2.0 | Rust; CUDA/Metal features; Windows builds of *your* binary | safetensors/GGUF loaders per model family; you compile the kernels | None built in - you write the HTTP server and chat templating | Embedded library, no daemon | Rejected for now: it is a tensor/kernel framework, not a runtime; we would rebuild model loading, sampling, batching, and serving, i.e. the part we are deliberately not writing |
| **vLLM** | Apache-2.0 | Native Linux only (WSL or community forks on Windows); prebuilt CUDA 12.8 binaries; needs a real NVIDIA GPU | AWQ/GPTQ/FP8/INT4 kernels (GGUF support is secondary) | OpenAI-compatible server | Python server process; designed for throughput and multi-tenant serving | Rejected: no native Windows, GPU required, heavy for one desktop user; wrong problem (throughput, not single-user latency) |
| LM Studio | proprietary | Windows/macOS GUI with bundled engine | GGUF | OpenAI-compatible local server | Desktop app; not a redistributable dependency | Not a runtime to build on |
| llamafile | Apache-2.0 | Single-file executable (Cosmopolitan), CPU-first | GGUF | OpenAI-compatible server | One EXE per model | Interesting fallback for distribution, but a narrower project than llama.cpp |
| KoboldCpp | AGPL-3.0 | Windows binaries | GGUF | OpenAI-compatible-ish | Single EXE server | Copyleft makes bundling unattractive |
| MLC-LLM / TensorRT-LLM | Apache-2.0 / NVIDIA license | CUDA-first; Windows support limited | own compilation / engine formats | own server | Heavy build toolchains | Not for this block |

The decisive facts are not performance. They are that `llama-server` already speaks both the
OpenAI wire and - since the January 2026 Anthropic Messages API work in llama.cpp - the exact
Anthropic wire `lin`'s gateway implements, in one MIT-licensed Windows zip that can be pinned,
spawned as an ordinary child process, and killed; and that its CUDA build is a drop-in variant of
the same argv when the GPU arrives.

## 4. Decision: sidecar-first

**Adopt a sidecar.** The Go side supervises an external `llama-server`; it does not link
`libllama` through cgo and does not reimplement inference.

Reasons, in order of weight:

1. **Failure isolation.** A model crash, OOM, CUDA fault, or hung sampler kills a child process,
   not the gateway, the journal writer, or the live session. The supervisor restarts or reports;
   the turn fails cleanly and the journal heals exactly like any other gateway failure.
2. **Pinning and upgradability.** The runtime is a release artifact with a known SHA-256 and a
   release tag, not a build step in our repo. A model swap or a runtime rollback is an argv/cache
   change, and `lin` stays a pure Go binary.
3. **Windows reality.** No C toolchain, no libllama DLL import table, no MSVC runtime coupling,
   no cgo cross-build. The whole Windows install is one zip that the downloader already verifies.
4. **GPU as a flag.** `-ngl 0` today and `-ngl 99` with a CUDA build later is an argv change; the
   supervisor, provider config, and tests do not change.
5. **Wire compatibility already exists.** Both llama.cpp and Ollama serve what `lin` speaks. The
   sidecar boundary is also a wire boundary, which keeps the provider seam honest.

Embedding would be justified only if process spawn latency or memory duplication were the
bottleneck. Neither is: `llama-server` starts, loads a 1.5B GGUF, and answers `/health` in a few
seconds on this box (measured under 5 s including process start and health polling), and the
gateway issues at most one request at a time for one user.

Ollama is kept as the convenience path for model pulls and for other tools on the machine. It is
not the base because it owns the daemon, the model store, and its own update schedule - the three
things this block exists to own - and because a single killable child is simpler to reason about
than a service with attached clients.

## 5. Architecture

```text
lin chat (Go)                                   llama-server (external, killable)
  gateway.Client                                  -m <gguf>  --host 127.0.0.1  --port <n>
    POST http://127.0.0.1:<port>/v1/messages        -c <ctx>   -t <threads>     -ngl <layers>
    Authorization: none (loopback)                  --jinja    --alias <id>
          |                                              |
          +------------- Anthropic Messages SSE ---------+
                          (same wire as the remote route)

Go supervisor (tools/lin/internal/local)         cache (gitignored)
  registry  -> pinned model specs                 .cache/models/<repo>/<file>.gguf
  fetcher   -> HF resolve + sha256 + resume      .cache/runtime/<tag>-<variant>/
  launcher  -> argv, port, PID record, health    .cache/run/<pid>.json
  stopper   -> validated kill, port close        .cache/logs/llama-server-*.log
```

The wire path is deliberately the shipped one. `lin`'s gateway appends `/v1/messages` to the base
URL and sends the Anthropic Messages body (`model`, `system`, `messages`, `tools` with
`input_schema`, `max_tokens`, `thinking`, `output_config`, `stream: true`); `llama-server`
accepts that body, converts it internally to its OpenAI pipeline, and streams the Anthropic SSE
events. Nothing in the request/response translation is ours.

The supervisor contract the prototype validates:

| Concern | Contract |
|---|---|
| Address | Bind `127.0.0.1` only; allocate an ephemeral port unless explicitly pinned; refuse `5363` (live DSH web) and privileged ports. |
| Identity | Record runtime release tag, server exe path, model path, model bytes, model SHA-256, argv, alias, port, PID, and PID start time. |
| Readiness | Poll `GET /health` until HTTP 200 `{"status":"ok"}`, bounded by a timeout; a dead child fails fast with the server log tail. |
| Health | Same `/health`; a pre-turn probe with a short budget decides local versus fallback. |
| Stop | Re-read the process: command line must name `llama-server` and the recorded model; start time must match within five seconds; then kill and verify the port is free. No force flag skips these checks. |
| State | Everything under a gitignored cache root; no service install, no registry writes, no global config. |

## 6. Go-side design

The prototype implemented the control plane in PowerShell so it could be exercised without a
build; `lin/local-go` lands the Go owner of the same contract. The package (tool version `0.4.0`,
standard library plus the vendored zstd) is:

```text
tools/lin/internal/local/
  registry.go    pinned ModelSpec/RuntimeVariant registry + all path/argv constants
  cache.go       cache layout, DefaultCacheRoot, SafePath live-home fence
  guards.go      loopback URL/host/port guards, free-port allocation, child env scrub
  resolve.go     Hugging Face HEAD redirect-chain parser (size/ETag/commit)
  download.go    resume download, streaming SHA-256, verify-before-atomic-rename, progress
  verify.go      file verification and traversal-safe zip extraction
  runtime.go     pinned llama-server install + runtime-record.json
  records.go     PID records (latest.json + one per start), base-URL lookup
  server.go      BuildStartPlan/NewServer/Start/WaitHealthy/Stop, StopRecorded, status
  preflight.go   fetch/start compatibility checks + `lin local check` report model
  host_*.go      free-disk and available-memory probes per platform (no CGO)
  process*.go    platform process identity (start time, image, command line) + tree kill
  health.go      /health, /v1/models, explicit one-prompt probe
  telemetry.go   local turn JSONL (tokens, wall, TTFT, tok/s, costUsd 0) + provenance
```

The launcher is deliberately a supervisor in the prototype's sense, but not a daemon: `lin local
start` starts one child, writes the PID record, waits for `/health`, and exits, so the stopped
parent cannot hold a handle that hides the child's death. `lin local stop` re-opens the recorded
PID and re-validates command line, executable image, and start time before the kill; a terminated
process is detected with `GetExitCodeProcess`, not by the fact that `OpenProcess` succeeded.

Provider configuration in `lin` is the first-class `--provider local` route:

```powershell
lin local start --model smoke                     # prints BASE_URL and the stop command
lin chat --provider local --base-url http://127.0.0.1:<port> --model qwen2.5-0.5b "task"
```

`--provider local` requires a loopback `--base-url`, sends no credential, and does not read
`DEEPSEEK_API_KEY`; `--fallback-remote` (opt-in) adds the remote route for an unhealthy sidecar.
The gateway rule stays as the prototype change in
[`internal/gateway/client.go`](../tools/lin/internal/gateway/client.go): an empty API key is
accepted only for a loopback base URL, a loopback request carries no authorization header, and
remote endpoints still require a key. Tests cover the loopback parser, the anonymous remote
refusal, the absent authorization header, a keyless end-to-end CLI turn, the local route itself,
and the fallback matrix.

Model selection per turn: the local turn records the route name `local-llama-cpp` in the session
header, `request/context`, `model/selection`, and the assistant message source, exactly like the
remote route. The actual weights are identified by the sidecar's PID record: `lin chat --provider
local` looks up the newest record for its base URL and carries its `modelPath`/`modelSha256` plus
`runtimeTag` into the turn telemetry. Because `llama-server` ignores the OpenAI-style model string,
the journal's `model` field is cosmetic on the local route and is not trusted as provenance.

Prompts and templates: keep the shipped `lin` system prompt and tool schemas for comparability,
but budget the context. Measured agent prompts are ~1.4 K tokens (identity + workshop
instructions + six tool schemas + task), which is 35% of a 4 K context before history. The local
preset should therefore start at `-c 8192` for small models and `-c 16384` for 7-14B on the
planned GPU, cap `--max-tokens` well below the context, and count tokens through
`POST /v1/messages/count_tokens` before sending. GGUF chat templates are model metadata; keep
`--jinja` on, and pin a model whose template supports tool calls if the agent loop matters (the
measured 1.5B Qwen2.5 template does).

Context limits (implemented in M9 — [M9-PREFLIGHT.md](M9-PREFLIGHT.md)): the local route reads the
server's own `/props` `n_ctx` (falling back to the PID record's `ctxSize`, then the launcher
default), records it on `request/context`, and treats `prompt + max_tokens <= n_ctx - reserve` as a
hard precondition. Before each local call it counts through the sidecar's `POST /tokenize`
(falling back to a conservative estimate), trims the oldest tool-result bodies first, then the
oldest message groups (never the system prompt/memory injection, the tool schemas, the newest
prompt, or a compaction checkpoint), and only then fails the turn with a durable
`CONTEXT_PREFLIGHT` reason. A local model is never sent a request the server will truncate
silently: truncation in the middle of a tool result is a correctness bug, not a performance hit.
The launcher fixes the context size per start (`-c 8192` default) and records it in the PID
record. Note that the design above named `POST /v1/messages/count_tokens`; the pinned llama.cpp
build exposes the equivalent `POST /tokenize` instead, which is what M9 wires.

Failure fallback (implemented): local is a route, not a hard dependency. With
`--fallback-remote`, `lin` probes `/health` with a two-second budget before each turn: a healthy
sidecar runs the turn locally, an unhealthy one sends that turn to the remote route and appends a
durable `model/selection` row naming the remote route. Without the flag, a failed probe fails the
turn before any turn event is written (classified transport error). A turn that has already
produced tool calls is never silently replayed on another route; the journal records the failure
and the next turn may fall back. The decision uses the gateway's classified errors and the
health probe, not string matching.

Cost and latency logging (implemented): local inference has no per-token price, so each local
model call appends one line to `<cache>/logs/local-turns.jsonl` with `costUsd: 0` and the useful
numbers: prompt tokens from `usage.input_tokens` plus cache reads/writes, completion tokens from
`usage.output_tokens`, cached prefix tokens (llama.cpp reports cache reads on later turns - 1,471
of 1,425 prompt tokens in the measured agent turn), wall time per model call, TTFT measured at the
first content delta, and client-side decode/prefill tokens per second. The line also carries the
session/turn/step, the route name, the model SHA-256 and runtime tag from the PID record, and the
base URL. It is a side log rather than a journal row so the v4 session parity is unchanged; a
local route that is slower than the remote one is visible instead of discovered later. Reading
server-side `message_delta.timings` (`prompt_per_second` / `predicted_per_second`) instead of
timing calls client-side is still open.

## 7. Model matrix and quantization

GGUF K-quants are the practical surface: `Q4_K_M` is the default (best size/quality trade for
CPU and small GPUs), `Q5_K_M` pays ~15-20% more bytes for a small quality gain, `Q6_K` and `Q8_0`
are for VRAM-rich setups, `IQ3_XXS`/`Q3_K_M` are how a too-large model is squeezed into a 16 GB
card, and `MXFP4` is the gpt-oss-specific format llama.cpp also serves. Sizes below are file
sizes for Q4_K_M unless stated, with KV cache estimates at 8 K context in FP16
(`2 * layers * kv_heads * head_dim * 2` bytes per token); both are sizing estimates except the
two measured rows.

| Class | Example family | Q4_K_M file | KV @ 8K (est.) | 64 GB RAM / CPU-only | 12 GB GPU | 16 GB GPU |
|---|---|---|---|---|---|---|
| 0.5B dense | Qwen2.5-0.5B (measured) | 0.47 GB | ~0.1 GB | **55-68 tok/s measured** | overkill | overkill |
| 1.5B dense | Qwen2.5-1.5B (measured) | 1.12 GB | ~0.2 GB | **24-28 tok/s measured** | overkill | overkill |
| 7B dense | Qwen2.5-7B (M10 measured) | 4.68 GB | ~0.5-1.0 GB | **6.0-8.4 tok/s measured; 56.7 tok/s prefill measured; 30-71 s agentic turns** | fits comfortably (Q5 too) | fits; 55-80 tok/s projected |
| 13B dense | Llama-2-13B class | ~7.9-9.0 GB | ~0.8-1.5 GB | ~3 tok/s projected | fits at Q4 with short context | fits (Q4/Q5); 35-50 tok/s projected |
| 20B MoE | gpt-oss-20b (MXFP4) | ~11-12 GB | ~0.3-0.6 GB | too slow on CPU | does not fit | tight; 35-45 tok/s projected |
| 27-35B dense | Qwen3.5-27B class | ~16-21 GB | ~1.5-3 GB | <2 tok/s projected | no | no |
| 30B MoE | Qwen3.5-35B-A3B class | ~18-21 GB (Q4); ~12-13 GB (IQ3) | ~0.5-1 GB | ~8-15 tok/s (est., active 3.3B) | IQ3 borderline | IQ3 fits; 50-80 tok/s projected |
| 70B dense | Llama-3.3-70B class | ~40 GB | ~2-5 GB | ~0.7 tok/s projected; 40 GB RAM | no | no |
| 122B+ MoE | Qwen3.5-122B-A10B | ~65-70 GB | - | no (exceeds comfortable RAM+CPU latency) | no | no |

Reading the matrix: the current desktop can run and test anything up to ~2B usefully, and can
run 7B only as a slow batch/verification target — M10 measured exactly that tier (Qwen2.5-7B
Q4_K_M: 6.0-8.4 tok/s decode, 56.7 tok/s prefill, 30-71 s agentic turns); it is the *capability*
floor for checkpoint continuation, not an interactive host. A 12-16 GB GPU changes the class of the local
brain from toy to tool: 7-8B at Q5, or 13-14B at Q4, or a 30B MoE at IQ3, at interactive speed.
70B never becomes a local-brain candidate on this hardware; it stays remote or out of scope.

## 8. Expected performance

CPU decode is memory-bandwidth bound: tokens/second is roughly effective bandwidth divided by
model bytes read per token. The two measured models calibrate that constant on this host:
0.5B = 0.491 GB at 55-68 tok/s and 1.5B = 1.117 GB at 24-28 tok/s, both implying **~27-33 GB/s
effective** against DDR4-2666 dual-channel's 41.6 GB/s theoretical. The 28 GB/s midpoint is what
the CPU projections below use; they are projections, not measurements. M10's measured 7B row
(4.68 GB at 6.0-8.4 tok/s) implies **28-39 GB/s effective**, consistent with that constant, and its
56.7 tok/s prefill is the upper end of the 40-60 tok/s projection below.

| Model (Q4_K_M) | File | CPU decode (projected) | CPU prefill (projected) | 16 GB GPU decode (projected) |
|---|---|---|---|---|
| 0.5B | 0.49 GB | **55-68 tok/s measured** | **369 tok/s measured** | n/a (CPU is fine) |
| 1.5B | 1.12 GB | **24-28 tok/s measured** | **270 tok/s measured** | n/a (CPU is fine) |
| 7-8B | ~4.5-5 GB | **6.0-8.4 tok/s measured** (Qwen2.5-7B Q4_K_M) | **56.7 tok/s measured → 30 s for a 1.7 K prompt** | ~55-80 tok/s projected |
| 13-14B | ~8-9 GB | ~3 tok/s | ~20-30 tok/s (45-70 s for 1.4 K) | ~35-50 tok/s |
| 30B-A3B MoE (IQ3 on 16 GB) | ~12-13 GB | ~8-15 tok/s (est.) | ~30-50 tok/s (est.) | ~50-80 tok/s |
| 30B dense | ~18 GB | ~1.5 tok/s | ~15-20 tok/s | does not fit |
| 70B | ~40 GB | ~0.7 tok/s | ~6-8 tok/s (3-4 min for 1.4 K) | does not fit |

GPU projections assume a 12-16 GB card with roughly 450-600 GB/s memory bandwidth and a
single-user batch, i.e. decode throughput near 50-70% of bandwidth divided by weight bytes. The
planned January card is in that class; the separate RTX 3060 6 GB laptop can hold a 7B Q4 only
with a small context and would run at roughly 25-40 tok/s.

Two measured lessons matter more than the table:

1. **Prefill is the agent cost, not decode.** A `lin` turn carries ~1.4 K tokens of system
   prompt and tool schemas before the user text. On the 1.5B the first step's prefill took
   5.28 s of a 5.37 s turn. On a 7B CPU that same prefill projects to ~25-35 s, which makes each
   step of a tool loop a coffee break. Prefill caching across steps works (the second step
   reused 1,471 tokens and prefilled only 59), but a fresh session pays the full price.
2. **Small models can be real agents for narrow tools.** The 1.5B produced a valid `tool_use`
   block and a correct two-call agent loop with a real shell tool, because the tool schemas are
   short and the task is concrete. That is the honest capability ceiling of this CPU tier:
   narrow, verified, short-horizon tasks - not the line's own brain.

## 9. Security

- **Loopback only.** The server binds `127.0.0.1`, and the prototype refuses any non-loopback
  URL, any privileged port, and port 5363 (live DSH web). No remote listener, no tunnel. The
  pinned server logs that with no API key set it allows all CORS origins (llama.cpp PR #25655);
  that is acceptable only because the listener is loopback - do not port-forward it or put a
  reverse proxy in front of it.
- **No credential.** The local route needs no key; the Go change refuses an empty key for a
  non-loopback endpoint and sends no authorization header to loopback. A real
  `DEEPSEEK_API_KEY` is never read by the local path, and the smoke test clears it for the
  `lin` child.
- **Verified weights.** Model files come from `huggingface.co` over HTTPS and are checked against
  the LFS SHA-256 before use; the resolver-reported size/digest must agree with the pinned preset.
  The runtime comes from the pinned llama.cpp release tag; GitHub publishes no asset checksum, so
  the zip SHA-256 is printed and recorded, and a tag can be re-pinned deliberately.
- **Process ownership.** The sidecar is a child of the supervisor with a PID record carrying the
  argv, model path, and start time; stop re-validates all three and refuses a reused PID. No
  service install, no autostart, no registry writes.
- **Local trust boundary, stated honestly.** Any process running as this user can talk to
  `127.0.0.1:<port>`; the local server has no authentication and should not be exposed beyond
  loopback. Model output is untrusted text: `lin`'s existing rule that tool output and model text
  are data, never instructions, is unchanged, and the sidecar never executes tool calls itself -
  the `lin` tool registry does, under its permission preset.
- **No telemetry.** `llama-server` makes no outbound calls for a local GGUF; downloads happen
  only in the fetch step and only for the named artifacts.

## 10. What "from scratch" means honestly

The strategic goal is a runtime Linhome owns, not a hosted brain. What can be owned, and is being
owned here, is the entire control plane and data plane: the model registry and its pinned
identities, the verified downloader and cache, the launcher and supervisor lifecycle, the
provider route and session provenance, prompt/context policy, failure fallback, and cost/latency
observability. That is the part that makes a local brain a Linhome component rather than a
vendor feature, and it is where the leverage is: the same supervisor works for llama.cpp today
and for another MIT-compatible server later, and the route is the same wire the remote brains
use.

What is deliberately not owned is the inference kernel: transformer forward passes, quantized
GEMM kernels, tokenizers, sampling, KV-cache paging, and the CUDA/Vulkan backends. Reimplementing
those is a multi-year compiler-and-kernel project with no Linhome-specific advantage, and it
would be dishonest to call the block "from scratch" if it meant that. The honest boundary is:
**own the runtime, rent the kernel** - and keep the kernel behind a wire and a process boundary
so it can be replaced (llama.cpp, a Rust engine, a future in-house kernel) without changing
`lin`.

## 11. Boundaries and next step

Landed by `lin/local-go` (checkable in the tree, not just designed): `internal/local` as the Go
owner of the contract the prototype proved - pinned registry, verified resume downloader,
traversal-safe runtime install, `BuildStartPlan`/`Start`/`WaitHealthy`/`Stop`, PID records,
loopback guards, and the local turn telemetry - plus `lin local list|fetch|start|stop|status|test`,
`lin chat --provider local`, and the opt-in `--fallback-remote` policy. Coverage is offline unit
and integration tests (the integration test builds a stand-in sidecar and drives the real
process-identity/kill path) and a CLI turn against a mocked loopback endpoint.

Also run on 2026-12-13, with no network download and no provider spend: the Go owner was pointed
at a copy of the prototype's already-verified cache (Qwen2.5-0.5B GGUF + `b13171` CPU build copied
to a temp root, not the live home) and `lin local fetch --offline` re-verified the model SHA-256
`74a4da8c...73d7a9db` and the runtime zip SHA-256 `5d91f747...2525fbef`. A real CPU smoke followed:
`lin local start` reached `/health`, `lin local test --prompt` answered `LOCAL_GO_OK` (36 in /
4 out), a keyless `lin chat --provider local --effort off` turn completed in 2.9 s and wrote a
valid v4 journal (14 events) plus the telemetry line
`{"route":"local-llama-cpp","modelSha256":"74a4da8c...","runtimeTag":"b13171","inputTokens":1466,"outputTokens":2,"wallMs":2893,"ttftMs":2874,"decodeTokensPerSecond":105.2,"prefillTokensPerSecond":510.0,"costUsd":0}`,
and `lin local stop` killed the recorded PID and verified the port free.

M12 (2026-12-14) added the preflight in section 12: the pinned registry now carries the
compatibility metadata (engine family/minimum build, quantization format, required flags, trained
context, KV geometry, license + license URL), `lin local fetch` refuses on a failed fetch
preflight before any network call, `lin local start` refuses on a failed start preflight before
the model/runtime download, and `lin local check --model <id>` reports every check as data
(`PASS`/`WARN`/`FAIL` + class) with the shared local exit codes. No journal, wire, or artifact
identity changed; every existing preset still passes.

M16 (2026-12-14) closed the GPU-readiness gap that M12 listed as not covered: the stock CUDA
12.4 and 13.5 builds and the PrismML fork CPU/CUDA builds are pinned by URL, size and SHA-256
(with the cudart companion archive and a pinned fork tag), the GPU-tier presets (7B Q4/Q5, 14B
Q4, 24B Q4, 30B-A3B MoE Q4, 70B Q4/Q5, ternary 27B PTQ1_0 and a Q2_0 fallback) are in the
registry with GGUF-sourced KV geometry, and the start preflight now probes the NVIDIA GPU,
checks driver/compute-capability compatibility, and enforces a free-VRAM floor (with partial
offload accounted in both VRAM and host RAM). `lin local check`/`start`/`bench` accept
`--variant cuda` and `--gpu-layers`. The real driver/VRAM/tok-s behavior remains blocked on a
real GPU; details, runbooks and the ready-vs-blocked split are in
[GPU-READINESS.md](GPU-READINESS.md).

Not run in this slice, stated so the claim stays checkable: at M12 the CUDA path was not
installed (no GPU is present) and the CUDA variant was registry data only (closed by M16, above);
no 7B+ model was measured on CPU *in
this slice* (closed by [M10-7B.md](M10-7B.md), which pins, fetches, and measures Qwen2.5-7B on
this host); the model matrix rows other than the three measured Qwen2.5 models are projections;
`fetch` was not driven against Hugging Face in this slice (the prototype's verified artifacts were
reused offline; M10 drove it against a real Xet-backed 7B repository and fixed the two defects
that exposed); and no `dsh`/`lin` session was resumed across a runtime restart. Since M9 the
`/props` context window and `/tokenize` preflight from section 6 are implemented and exercised
against a real 8K sidecar; server-side `message_delta.timings` parsing remains open.

Next step, in order:

1. Close the remaining section 6 context item: parse `message_delta.timings` into the telemetry
   line instead of client-side timing. (The `/props` window, `/tokenize` preflight, and
   tool-results-first trim landed in M9.)
2. When the January GPU arrives, follow [GPU-READINESS.md](GPU-READINESS.md): install the
   driver, run `lin local check --variant cuda` (or `cuda-13.5` on Blackwell), install the pinned
   runtime (`lin local fetch --runtime --variant <name>`) and the GPU presets, then re-run the
   model matrix and the M14 benchmark to replace the projections here with measurements. The
   runtime archives, cudart companions and preset identities are pinned in the registry as of M16.
3. Only then decide which model family is the line's first local brain; the runtime block is
   not the decision about which weights deserve the line.

## 12. Preflight and compatibility checks (M12)

openset-llm's useful idea was not its engine but its install discipline: verify the **machine**,
the **artifact**, and the **engine/model pairing** *before* downloading or loading anything, and
refuse with a clear reason (research note `D:\Lin_projects\LOCAL-RUNTIME-RESEARCH-2.md` section 1
items 1-7). M12 implements that discipline in `internal/local/preflight.go` as data, not log lines:

```powershell
lin local check --model smoke                      # every fetch + start check, read-only
lin local check --model qwen2.5-7b --json          # machine-readable report
lin local check --phase fetch --model smoke        # pre-download checks only
lin local check --model smoke --port 8080 --ctx 16384 -- -fa
```

Nothing in `check` (or in either integrated phase) opens the network, downloads, installs, writes
the cache, or starts a child process. The one exception is a start-phase version probe of an
already-present `llama-server.exe` (`--version`, bounded to 20 s, scrubbed environment); dry runs
skip it. `fetch` runs the fetch phase inside `FetchModel` before resolving, and `start` runs the
start phase *before* fetching/installing, then again inside `NewServer` with the real executable
and artifact present. Both refuse with the same classified error the CLI maps onto the shared
local exit codes: **1 runtime, 2 usage, 3 verification/data, 4 safety refusal**; warnings do not
block.

### 12.1 Fetch phase (before resolve/download)

| Check | Outcome |
|---|---|
| `model_identity` | the spec validates (repo, file, revision) |
| `artifact_size` | pinned byte size; a preset without one is FAIL data, a custom spec is WARN |
| `revision_pinned` | fixed ref PASS; `main`/`master`/`HEAD` with a pinned digest WARN (the digest is the trust anchor); mutable ref with no digest FAIL data |
| `sha256_pinned` | 64-hex digest PASS; missing is FAIL data (WARN with `--allow-unpinned`); malformed FAIL data |
| `license_recorded` | preset license + HTTPS license URL PASS; a preset missing them is FAIL data; a custom artifact is WARN |
| `artifact_url` | the resolve URL is HTTPS `huggingface.co` and downloads stay on the artifact-host allowlist |
| `cache_fence` | the destination does not overlap a live home (`$DSH_HOME`, `~/.dsh`, `C:\Linhome\home`, `C:\Linhome`) |
| `disk_space` | free bytes on the destination volume cover the bytes still missing (resume `.part` accounted; the runtime zip added when `--runtime`) plus a fixed 512 MiB margin, with the exact shortfall in bytes and in the detail |
| `offline_cache` | `--offline` passes only with the artifact already in the cache |

The disk check asks only for the room the engine still needs: an already-cached artifact needs no
download space, and a corrupt cached file frees exactly the bytes its re-download writes.

### 12.2 Start phase (before launch)

| Check | Outcome |
|---|---|
| `loopback_host` | only `127.0.0.1`/`localhost` may bind; anything else is a refusal |
| `live_port` | port `5363` (live DSH web) and privileged ports are refused |
| `live_path` | the model/runtime/cache paths do not overlap a live home |
| `model_artifact` | when present: pinned size must match and (for `check`) the SHA-256 must match; when absent the launch fetches it first, so it is informational |
| `runtime_artifact` | when `llama-server.exe` is present, `--version` is parsed and its build must equal the selected release tag; an unreadable version is only a WARN, a wrong build is FAIL data |
| `runtime_record` | the cache's `runtime-record.json` zip digest must equal the pinned variant digest (a wrong engine artifact is refused) |
| `engine_family` | the model's required engine family must equal the runtime variant's; a ternary model that needs the PrismML fork is refused on stock llama.cpp |
| `engine_version` | the runtime tag must be at least the model's `MinEngineTag` (e.g. `b11556` for the `Q2_0` activation rotation) |
| `quantization_format` | the variant's `UnsupportedFormats` (stock llama.cpp: `PTQ1_0`, `PQ2_0`) are refused |
| `required_flags` | every model-required llama-server flag is covered by the managed argv or the operator's extra args |
| `ram_floor` | available physical RAM ≥ weights + FP16 KV at the requested `-c` + 1 GiB runtime overhead + 512 MiB margin, with the exact breakdown and shortfall |
| `port_available` | an explicitly requested port is bindable now; the default is an ephemeral port |
| `context_window` | `-c` is at least the launcher minimum; above the model's trained window is a WARN (llama.cpp runs but quality degrades) |

M16 adds the GPU rows when a CUDA variant is selected (`gpu_probe`, `gpu_compatibility`,
`gpu_vram_floor`, and `gpu_layers` when `-ngl > 0` is passed to a CPU variant) and adjusts
`ram_floor` for the offload split; see [GPU-READINESS.md](GPU-READINESS.md) §4.

### 12.3 Registry compatibility metadata

The pinned registry now records what the preflight needs, without changing any artifact identity:

- `ModelSpec`: `Engine` (`EngineLlamaCPP` or `EnginePrismMLLlamaCPP`), `MinEngineTag`,
  `RequiredFlags`, `MaxCtx` (trained window), `Layers`/`KVHeads`/`HeadDim` (FP16 KV estimate),
  `License`, `LicenseURL`, and `FromRegistry` (a preset is held to the metadata checks; an
  operator `--repo/--file` spec gets warnings instead).
- `RuntimeVariant`: `Engine` and `UnsupportedFormats` (the stock CPU/CUDA builds list the ternary
  packings they cannot load safely).

The existing Qwen2.5 0.5B/1.5B/7B presets carry the real values (Apache-2.0, 32K trained window,
their KV geometry). M16 pins the ternary entry `ternary-bonsai-2-27b`
(`Engine: EnginePrismMLLlamaCPP`, `MinEngineTag: prism-b12368-cefef7c`, `Quant: PTQ1_0`) plus its
stock-compatible `Q2_0` sibling: the PTQ1_0 file is refused on the pinned stock `b13171` builds
with exit 3 (engine family + quantization) instead of loading a file the engine cannot interpret,
and passes on `prism-cpu`/`prism-cuda-12.4`. Runtime variants now also record `GPU`,
`SupportedFormats`/`UnsupportedFormats`, driver/compute-capability bounds, and the cudart
companion archive.

`lin local check --json` prints the report verbatim:

```json
{
  "cacheRoot": "<cache>",
  "phase": "all",
  "result": "OK",
  "summary": "OK (1 warning(s))",
  "exitCode": 0,
  "preflight": {
    "phase": "all",
    "model": "smoke",
    "checks": [
      {"name": "disk_space", "phase": "fetch", "status": "PASS",
       "detail": "free disk on ... is 77.0 GiB; the fetch needs 980.6 MiB ...",
       "requiredBytes": 1028186112, "availableBytes": 82698457088}
    ]
  }
}
```

### 12.4 Host probes

Free disk and available physical memory are real probes, never estimates: Windows uses
`GlobalMemoryStatusEx` and `GetDiskFreeSpaceExW` through the standard library `syscall` package
(no CGO, no extra dependency); Linux reads `/proc/meminfo` `MemAvailable` and `statfs`. A platform
without a probe returns a WARN for that check rather than refusing a start it cannot measure. The
preflight resolves the nearest existing ancestor before asking for free disk, so it works before
the cache tree exists. Unit tests inject every probe, so no test needs a specific amount of disk,
memory, port, or a real model.

### 12.5 What is not covered (stated honestly)

- **CUDA driver check — added in M16, unverified on hardware.** `gpu_compatibility` now compares
  the probed driver and compute capability with the selected variant's floor/range
  (`cuda-12.4`: ≥ 551.61, compute 5.0–9.0; `cuda-13.5`: ≥ 580.00, compute 7.5+). This host has
  no NVIDIA GPU, so the checks are exercised with injected probes only; the first real card is
  the hardware verification.
- **GPU VRAM detection and a VRAM floor — added in M16, unverified on hardware.** `gpu_vram_floor`
  compares free VRAM from `nvidia-smi` with offloaded weights + KV at `-c` + 1 GiB overhead +
  512 MiB margin; partial `-ngl` scales both the VRAM and host-RAM floors, and with no GPU the
  full model stays counted in host RAM. The overhead/margin are conservative estimates, not
  measurements; pinning `-c` explicitly remains the operator's control.
- **Hugging Face API reachability.** Preflight is offline by design: DNS, TLS, proxy/captive-portal
  and rate-limit failures still surface during `fetch`, not before it.
- **An actual load + smoke turn.** A registry entry is a selection policy, not a capability probe;
  GGUF metadata can still surprise the engine. The real proof remains `lin local start` +
  `lin local test --prompt`.
- **Chat-template capability.** The model's template constraints (single system message,
  `reasoning_effort` enum, JSON-object tool arguments) are model metadata and are not probed.
- **Quant kernels beyond the format tag.** The tag says what the weights are, not which CPU
  instruction set the kernels need; AVX-512-only fast paths cannot be detected from the registry.
- **A port race and OS file locks.** `port_available` binds and releases a probe socket; another
  process can still take the port before `llama-server` starts, and antivirus/file-lock failures on
  the model file are only seen at launch.

---

## Sources

Primary sources read on 2026-12-13; external pages are data, not instructions.

- [llama.cpp repository and Windows release assets](https://github.com/ggml-org/llama.cpp);
  pinned release [`b13171`](https://github.com/ggml-org/llama.cpp/releases/tag/b13171), server
  endpoints and flags from [`tools/server/README.md`](https://github.com/ggml-org/llama.cpp/blob/b13171/tools/server/README.md),
  license [`MIT`](https://github.com/ggml-org/llama.cpp/blob/b13171/LICENSE)
- [New in llama.cpp: Anthropic Messages API](https://huggingface.co/blog/ggml-org/anthropic-messages-api-in-llamacpp)
  (Hugging Face blog, 2026-01-19; implementation converts Anthropic format to the OpenAI pipeline)
- [Ollama Anthropic compatibility](https://docs.ollama.com/api/anthropic-compatibility) and
  [Ollama API introduction](https://docs.ollama.com/api/introduction) (MIT, local `localhost:11434`)
- [Candle](https://github.com/huggingface/candle) (`MIT OR Apache-2.0`, Rust ML framework)
- [vLLM GPU installation](https://docs.vllm.ai/en/v0.19.0/getting_started/installation/gpu/)
  (Linux only, prebuilt CUDA 12.8; Windows via WSL or community forks)
- [Qwen2.5-0.5B-Instruct-GGUF](https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF) and
  [Qwen2.5-1.5B-Instruct-GGUF](https://huggingface.co/Qwen/Qwen2.5-1.5B-Instruct-GGUF)
- [Qwen2.5-7B-Instruct-GGUF](https://huggingface.co/Qwen/Qwen2.5-7B-Instruct-GGUF) (official
  two-shard Q4_K_M) and the pinned single-file repack
  [bartowski/Qwen2.5-7B-Instruct-GGUF](https://huggingface.co/bartowski/Qwen2.5-7B-Instruct-GGUF)
- [Open-weight sizing context in the provider survey](PROVIDER-SURVEY.md) (Qwen3.5 family,
  gpt-oss-20b, DeepSeek distills, Llama 3.1/3.3)
- Prototype: [`tools/local-runtime/README.md`](../tools/local-runtime/README.md);
  Go seam tests: [`tools/lin`](../tools/lin/README.md)
