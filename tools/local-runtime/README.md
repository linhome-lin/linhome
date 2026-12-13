# Local LLM runtime prototype (llama.cpp sidecar)

This directory is the executable prototype for Linhome's own local brains: a pinned
[llama.cpp](https://github.com/ggml-org/llama.cpp) `llama-server` process on `127.0.0.1`,
managed as an external killable sidecar, plus a verified GGUF cache. The shipped `lin` gateway
already speaks the Anthropic Messages wire, and current `llama-server` serves that wire at
`POST /v1/messages`, so `lin chat --base-url http://127.0.0.1:<port>` needs no adapter and no
API key. The architecture, survey, model matrix, and measured performance are in
[`docs/LOCAL-RUNTIME.md`](../../docs/LOCAL-RUNTIME.md); this file is the operator's manual.

The production owner of the same contract is [`tools/lin/internal/local`](../lin/README.md),
exposed as `lin local list|fetch|start|stop|status|test` on branch `lin/local-go`. This PowerShell
prototype remains the reference implementation and the evidence harness; the two share the cache
layout and the pinned identities, so either can verify the other's downloads.

The prototype never touches the live home (`C:\Linhome\home`, `$DSH_HOME`) and never uses a
provider credential: it writes only under `.cache/` and a throwaway `lin` workshop home, binds
only loopback, and refuses port 5363 (the live DSH web port).

## Quick start

Windows PowerShell 5.1, `curl.exe`, and network access on first use. Disk: 560 MiB for the
0.5B smoke path, 1.6 GiB after the optional 1.5B model (measured; see the doc).

```powershell
# From the repository root.
powershell -NoProfile -ExecutionPolicy Bypass -File tools/local-runtime/Get-LocalModel.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File tools/local-runtime/Start-LocalRuntime.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File tools/local-runtime/Test-LocalRuntime.ps1

# Optional: prove a real `lin` agent turn against the sidecar (keyless loopback).
go -C tools/lin build -o lin.exe ./cmd/lin
powershell -NoProfile -ExecutionPolicy Bypass -File tools/local-runtime/Test-LocalRuntime.ps1 `
  -LinExe (Resolve-Path tools/lin/lin.exe)

# Stop the sidecar (PID record re-validation happens before the kill).
powershell -NoProfile -ExecutionPolicy Bypass -File tools/local-runtime/Stop-LocalRuntime.ps1

# Offline gate for the guards, header parser, and launcher plan path.
powershell -NoProfile -ExecutionPolicy Bypass -File tools/local-runtime/Test-LocalRuntime.ps1 -OfflineSelfTest
```

`Start-LocalRuntime.ps1` prints `BASE_URL`, the Anthropic endpoint (`/v1/messages`), the OpenAI
endpoint (`/v1`), the PID, the log path, and the exact stop command. It waits for `/health` and
exits nonzero if the server dies or never becomes healthy.

## Scripts

| File | Responsibility |
|---|---|
| [`LocalRuntimeCommon.ps1`](LocalRuntimeCommon.ps1) | Cache layout, loopback and live-home refusals, HuggingFace resolve/download with SHA-256 verification, pinned llama.cpp install, PID records, and the health wait. |
| [`Get-LocalModel.ps1`](Get-LocalModel.ps1) | Resolve one GGUF on HuggingFace, print size/commit/SHA-256, download with resume, verify. `-Offline` uses the pinned preset only and prints the exact `curl.exe` command when the file is absent. |
| [`Start-LocalRuntime.ps1`](Start-LocalRuntime.ps1) | Install the pinned Windows CPU release of llama.cpp if needed, allocate a loopback port, start `llama-server`, wait for health, write the PID record. `-DryRun` prints argv without downloading or starting anything. |
| [`Stop-LocalRuntime.ps1`](Stop-LocalRuntime.ps1) | Stop only a recorded `llama-server`: PID alive, command line names `llama-server` and the recorded model, start time matches within five seconds. |
| [`Test-LocalRuntime.ps1`](Test-LocalRuntime.ps1) | `/health`, `/v1/models`, non-streaming `/v1/messages`, streaming `/v1/messages` (SSE events, TTFT, decode tokens/s), `/v1/chat/completions`, and an optional real `lin chat` turn. Writes an evidence JSON. `-OfflineSelfTest` is the no-network gate. |

## Local state

Everything below `.cache/` is gitignored:

| Path | Content |
|---|---|
| `.cache/models/<repo>/<file>.gguf` | Verified GGUF cache. |
| `.cache/downloads/` | The llama.cpp release zip and its unpack staging directory. |
| `.cache/runtime/<release-tag>-cpu/` | Extracted `llama-server.exe` and DLLs plus `runtime-record.json` (release tag, asset, zip SHA-256). |
| `.cache/run/` | PID records (`latest.json` plus one timestamped record per start) and evidence JSON files. |
| `.cache/logs/` | Server stdout/stderr logs and download logs. |

The pinned values live at the top of `LocalRuntimeCommon.ps1`: the llama.cpp release tag
(`b13171`, assets `llama-b13171-bin-win-cpu-x64.zip`, 25,741,203 bytes) and the smoke preset
(`Qwen/Qwen2.5-0.5B-Instruct-GGUF`, `qwen2.5-0.5b-instruct-q4_k_m.gguf`, 491,400,032 bytes,
SHA-256 `74a4da8c...73d7a9db`). `Get-LocalModel.ps1 -Repo <org/repo> -File <file.gguf>` fetches
any other GGUF without adding a preset; the resolver-reported size and LFS SHA-256 are printed
and enforced. GitHub publishes no checksum for llama.cpp assets, so the script prints the zip
SHA-256 and records it in `runtime-record.json`; pin a release tag rather than "latest" for a
reproducible binary.

## Safety rules

- The server binds `127.0.0.1` only; a non-loopback URL is refused, and port 5363 is refused.
- Downloads come from `huggingface.co` and `github.com` over HTTPS; the model is verified
  against the HuggingFace LFS SHA-256 before use.
- The stop path refuses a PID whose command line does not name the recorded `llama-server` and
  model, and whose start time does not match the record; there is no force flag.
- No provider key is read or written. `Test-LocalRuntime.ps1` clears the inherited
  `DEEPSEEK_API_KEY` for the `lin` child so the keyless loopback path is what gets tested.
- The live home and the live DSH web port are never written or signalled; the live-home guard
  covers `$DSH_HOME`, `~/.dsh`, and `C:\Linhome\home`.

## Gates

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File tools/local-runtime/Test-LocalRuntime.ps1 -OfflineSelfTest  # no network
powershell -NoProfile -ExecutionPolicy Bypass -File tools/local-runtime/Test-LocalRuntime.ps1                   # running sidecar
go -C tools/lin test ./... -short                                                                               # `lin` gateway/chat gates
```

GPU (CUDA) installation is deliberately not automated here. The exact release assets and the
16 GB projections are in [`docs/LOCAL-RUNTIME.md`](../../docs/LOCAL-RUNTIME.md); the launcher
already accepts `-GpuLayers` for the day a CUDA build is installed.
