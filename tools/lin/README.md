# `lin` — the minimal Linhome harness (M0 journal tooling, M1 workshop chat, M2 coexistence, M3 UI resume, local runtime, M5 memory, M6 compaction, M7 terminal UI, M9 local context preflight, M10 7B local tier, M11 staged compaction, M12 local-runtime preflight, M13 migration doctor, M14 brain parity bench, M16 GPU readiness)

`lin` is the clean-room Go harness proposed in [docs/MINIMAL-HOME.md](../../docs/MINIMAL-HOME.md).
This module contains the milestones, the local-runtime owner, the M5 memory attachment, the
M6 context compaction/checkpoint layer, the M7 native terminal UI, the M9 local-route context
preflight, the M10 7B local-tier validation, the M11 staged compaction of regions larger than
the local window, the M12 local-runtime preflight/compatibility checks, the M13
migration-readiness doctor, the M14 Brain Parity Benchmark and the M16 GPU-readiness block
(pinned CUDA runtimes, GPU presets, GPU/VRAM preflight) on branch `lin/m16-gpu`
(tool version `0.12.0`):

- **M0 — journal tooling.** Reads, verifies, segments, and stitches the line's v4 session
  journals without Node in the critical path, and never writes to a live journal.
- **M1 — `lin chat`.** One isolated *workshop home*, a real DeepSeek
  Anthropic-compatible Messages gateway, six native tools, a **v4 journal writer** with
  crash repair and the app's cross-process write lease, session resume, a line-oriented UI,
  and the `--headless --json` NDJSON projection.
- **M2 — coexistence drill.** The installed DeepSeek Harness reads (and write-opens) a
  `lin`-written v4 journal, `lin` verifies and resumes a real DSH-written journal and appends
  to it, and the two implementations contend on the same kernel write lease in both
  directions. Evidence and the remaining gaps live in
  [docs/M2-COEXISTENCE.md](../../docs/M2-COEXISTENCE.md); the offline harness is
  [`tools/m2/`](../m2/README.md).
- **M3 — UI resume parity.** A `lin` session now records the state rows the shipped DSH **web
  session-controller/UI** reads — header `agentPreset: "standard"` (the web bundle's default),
  `model/selection`, `permission/preset` + `sandbox/mode` + `approval/policy`, and a
  `session/title` fallback — writes native `request/header`/`request/context` shapes, and packs
  the assistant stream exactly like the app's accumulator. An offline harness
  ([`tools/m3/`](../m3/README.md)) opens the result through the shipped
  persistence/session-data/projection/title read path (the layer below `SessionController`) and
  proves list/open/history/projections. Evidence, matrix, and remaining gaps:
  [docs/M3-UI-RESUME.md](../../docs/M3-UI-RESUME.md).
- **Local runtime owner (this branch).** `internal/local` is the Go owner of the contract
  [`docs/LOCAL-RUNTIME.md`](../../docs/LOCAL-RUNTIME.md) designed and the
  [`tools/local-runtime/`](../local-runtime/README.md) PowerShell prototype proved: a pinned,
  SHA-256-verified GGUF/runtime cache, a loopback-only `llama-server` launcher and supervisor, a
  re-validated PID stop path, and `lin local list|fetch|start|stop|status|test`. `lin chat
  --provider local` adds the local route to the session journal (`local-llama-cpp`), one
  latency/cost telemetry line per model call (`costUsd: 0`, tokens, wall time, TTFT, tokens/s), and
  an opt-in `--fallback-remote` policy.
- **M5 — memory and context.** `internal/memory` is a pure-Go (CGO-free) client for the line's
  `dsh-living-memory` SQLite store: read-only by default, schema-compatible with the shipped
  plugin (FTS5 triggers included), search/timeline/get plus a compact capped injection block, and
  one write action the plugin can still read. `lin chat` attaches `<home>/memory.sqlite3` (or
  `--memory-db <copy>`) read-only, injects the block into the system prompt and adds a `memory`
  tool; writes need `--memory-write`. The live plugin database is refused in every mode — copies
  only. Evidence, driver tradeoff and the honest limits (hybrid ranking, jieba/stem tokenizer,
  guard rules, patrol) are in
  [docs/M5-MEMORY.md](../../docs/M5-MEMORY.md).
- **M6 — context compaction and checkpoints.** `lin compact --session-id` condenses the old
  model-visible span into a checkpoint summary and writes the shipped **DSH v4 compaction
  sequence** (`compaction/start`, `compaction/summary`, a `compact-checkpoint`
  `user/message` with `surfaceOp {op:"replace"}`, `compaction/end`), so either engine can
  continue the session. A verified journal copy + manifest is taken under the workshop home
  first; an unmatched bracket from a crash is repaired on the next run; `lin chat
  --compact-auto` applies the same transaction at a turn boundary when the estimated
  pressure reaches the configurable threshold (manual only by default). Evidence and limits:
  [docs/M6-COMPACTION.md](../../docs/M6-COMPACTION.md); the offline DSH coexistence harness
  is [`tools/m6/`](../m6/README.md).
- **M7 — native terminal UI.** `lin tui` is a browserless daily front end over the *same*
  loop: one isolated workshop home, one v4 journal and write lease, the same Messages gateway,
  tools, memory attachment, and compaction transaction. It adds a scrolling transcript
  (user/assistant/thinking/tool/compaction entries, bounded and terminal-sanitized), live
  streaming deltas, a status line (session, route, context pressure, compaction state,
  local-runtime health), a paste-safe multi-line editor with history and slash-command
  completion, Ctrl+C cancel (never a mid-turn quit), a session picker over the home's `.v4`
  journals, and `/new`, `/sessions`, `/resume`, `/model`, `/provider`, `/local`, `/compact`,
  `/memory`, `/help`, `/quit`. The TUI and the REPL consume one event stream: `--headless
  --json` is unchanged (live deltas are an optional sink capability). Evidence and limits:
  [docs/M7-TUI.md](../../docs/M7-TUI.md).
- **M9 — local-route context preflight (the M8 soak blockers).** The local route reads the
  sidecar's real window (`GET /props`, else the PID record's `ctxSize`, else the `-c` default) and
  records it on `request/context` instead of the 1,048,576-token harness default; counts the next
  request exactly (`POST /tokenize`) or conservatively, trims **oldest tool results first, then
  old history** (never the system prompt/memory injection, the tool schemas, the newest prompt, or
  a compaction checkpoint), and otherwise fails the turn with a durable `CONTEXT_PREFLIGHT` reason
  instead of sending a request a server will reject. Resuming a DSH session that never recorded a
  `model/selection` row now backfills it from the last `request/header` (idempotent, append-only),
  and the checkpoint framing plus a minimum model tier (7B+) make small CPU models'
  post-compaction echoing visible instead of silent. Evidence and remaining blockers:
  [docs/M9-PREFLIGHT.md](../../docs/M9-PREFLIGHT.md).
- **M10 — the 7B local tier.** A pinned Qwen2.5-7B-Instruct Q4_K_M preset (`qwen2.5-7b`) is
  fetched and verified by `lin local`, runs on the CPU box at an 8K window, and **continues
  through a compaction checkpoint** — including the exact M9 replay prompt that the 1.5B echoed.
  The fetch also fixed two Hugging Face Xet-repository defects (LFS digest priority, CDN redirect
  following). CPU latency is the honest limit (≈6 tok/s decode, 30–71 s agentic turns); staged
  compaction above the local window remains open. Evidence: [docs/M10-7B.md](../../docs/M10-7B.md).
- **M12 — local-runtime preflight and compatibility checks.** `internal/local` now checks the
  machine, the artifact, and the engine/model pairing *before* it downloads or loads anything:
  `lin local check --model <id>` is a read-only report (JSON or table) of the fetch phase (pinned
  size/revision/SHA-256, license + URL, cache fence, free disk with margin and exact shortfall) and
  the start phase (RAM floor from weights + KV at `-c` + runtime overhead + margin, loopback/live
  port/live home guards, port availability, artifact size and SHA-256, engine family/minimum
  build/quantization format/required-flags compatibility, context window, and the installed
  `llama-server` build). `fetch` and `start` run the same checks themselves, so a wrong artifact,
  an incompatible engine (e.g. a ternary `PTQ1_0` model on the stock `b13171` build), a
  low-memory host, or an occupied port is refused with a classified error (exit 1/2/3/4) before a
  multi-gigabyte download. The registry carries the compatibility metadata (engine family/minimum
  build, quantization format, required flags, trained context, KV geometry, license and URL).
  Evidence and the honestly-not-covered list (CUDA driver, GPU VRAM, HF reachability):
  [docs/LOCAL-RUNTIME.md](../../docs/LOCAL-RUNTIME.md) section 12.
- **M13 — migration readiness (`lin doctor`).** `lin doctor --home <dir> [--json]` is a
  read-only diagnostic for moving the line from DSH (house A) to `lin` (house B) without
  moving it: it verifies every session journal, inspects the living-memory store through a
  temporary copy outside the home and live fences, inventories schedules (with active-task
  targets), subagents/jobs, the recorded tool surface vs lin's six native tools, configuration/
  anchors/profile, credentials shape (never values), local runtime/models/GPU and the live-port
  and live-home fences. It prints blockers, a weighted readiness percentage, and three
  migration gates (parallel read-only clock, single-session handover, full cutover). It never
  creates, modifies or deletes a file under `--home` and takes no write lease. The plan, gap
  matrix, stages M0–M4 (with acceptance and rollback) and what must not be migrated yet live in
  [docs/MIGRATION-PLAN.md](../../docs/MIGRATION-PLAN.md).
- **M14 — Brain Parity Benchmark (`lin bench`).** A sanitized 30-task suite (memory
  recall/injection, tools, long context and compacted history, C++/Go code, Russian nuance,
  identity/anchors against synthetic poison text, planning/self-check) run end-to-end through
  `lin chat` against a mock, local, or explicitly allowed future remote route. Deterministic
  checks only (no LLM-as-judge), per-category scores, a provisional parity gate carried by the
  task set (safety 100%, core overall ≥ 80%, each core category ≥ 60%), JSON + Markdown reports
  with model/runtime provenance, time and tokens, and an offline mock oracle. Design, task
  catalog, local baseline and the gate proposal: [docs/M14-BENCH.md](../../docs/M14-BENCH.md).
- **M16 — GPU readiness.** Pinned Windows CUDA 12.4/13.5 runtimes (plus cudart companion DLLs and
  pinned PrismML fork CPU/CUDA builds), eight GPU-tier presets (7B Q4/Q5, 14B Q4, 24B Q4,
  30B-A3B MoE Q4, 70B Q4/Q5, ternary 27B PTQ1_0 and a stock-compatible Q2_0 fallback), and a
  read-only GPU preflight (`lin local check --variant cuda`): nvidia-smi/WMI/proc probe, driver
  floor, compute-capability range, free-VRAM floor with exact shortfall, partial-offload
  arithmetic, and no-GPU WARN with the CPU path unchanged. `--gpu-layers` defaults to 99 for CUDA
  variants; `lin local check`/`start`/`bench` accept `--variant cuda` and `--gpu-layers`. Runbooks,
  projections, M14 rerun procedure and rollback: [docs/GPU-READINESS.md](../../docs/GPU-READINESS.md).

The journal tooling is a port of the offline PowerShell prototype
([`tools/journal/segment-journal.ps1`](../journal/segment-journal.ps1)) and its codec
([`tools/journal/journal-codec.mjs`](../journal/journal-codec.mjs)); the physical contract is
described in [docs/JOURNAL-SEGMENTS.md](../../docs/JOURNAL-SEGMENTS.md). The format, lease,
gateway wire, and event shapes are taken from the DSH source contracts
(`packages/session/session-persistence-jsonl/src/`, `packages/core/session/src/`,
`packages/llm/llm-deepseek/src/`, `packages/bundle/headless/src/json-stream.ts`) and the
milestone record is [docs/M1-CHAT.md](../../docs/M1-CHAT.md).

The M2 drill imports the **shipped** DSH modules from the installed app tree read-only
(`@deepseek-ai/dsh-session-persistence-jsonl`'s persistence service, `@deepseek-ai/dsh-session`'s
`checkSessionLog`, and the kernel-backed `SessionWriteLease`) and runs them over temp copies
only. It does not need `dsh web` or the `dsh` CLI, and it makes no provider call.

The M3 drill imports the same way the shipped **session-data**, **session-projection**,
**session-title**, **session-query**, and **dsh-llm** stream modules, and drives one `ui-read`
over a session copy. It also starts no server and makes no provider call.

**No live home is written by anything here.** `lin chat` refuses a workshop home that overlaps
`DSH_HOME` or this line's live home (`C:\Linhome\home`); journal writes additionally apply the
live-sessions refusal rules. The workshop home is an ordinary directory you own, e.g.
`D:\lin-workshop\home` or `<checkout>\tools\lin\.lin-home`. `lin doctor` reads a home
(including the live home, for inventory) without writing it: journals are decoded in memory and
the memory store is opened from a temporary copy created outside the home and every live fence.

## Build

```powershell
cd tools\lin
go build -o lin.exe .\cmd\lin     # Windows
go build -o lin     ./cmd/lin     # POSIX
```

Dependencies: the Go standard library, `github.com/klauspost/compress/zstd` (journal frames),
`modernc.org/sqlite` (M5 memory, pure Go / no CGO), and — for the M7 TUI only —
`charm.land/bubbletea/v2` + `charm.land/lipgloss/v2` (pinned in `go.mod`/`go.sum`). The
journal, gateway, tools, chat runner, and memory packages do not import the UI dependency
closure. **The module does not vendor its dependencies**: the SQLite driver's generated Go
translation is ~130 MB of sources, which would balloon the repository for no runtime benefit,
so `go.sum` pins exact hashes instead. A fresh checkout needs one `go mod download` (network)
and is fully offline afterwards; M5's driver tradeoff (CGO-free portability vs the large
generated module and slower raw throughput) is documented in
[docs/M5-MEMORY.md](../../docs/M5-MEMORY.md).

## Commands

```text
lin journal inspect <file> [--json] [--encoding zstd|none]
lin journal verify <file|archive-dir> [--require-complete] [--encoding zstd|none]
lin journal segment <file> --out <dir> [--segment-events N] [--segment-bytes N]
                         [--allow-copy] [--allow-torn-tail]
lin journal stitch <archive-dir> --out <file>
lin chat [options] [task words...]
lin tui [options]
lin compact --session-id <id> [options]
lin local <list|check|fetch|start|stop|status|test> [options]
lin doctor --home <dir> [--json] [--local-cache <dir>] [--memory-db <path>]
lin bench --list [--tasks <file>] [--json]
lin bench --mock | --local-model <name> [--cache-root <dir>] [--ctx N] [--threads N]
          | --base-url <url> --model <id> [--allow-remote] [options]
lin version
```

---

# M1: `lin chat`

`lin chat` runs one agent session in an isolated workshop home. It is a working minimal
daily-driver slice, not a DSH replacement: read the security limits and the "not implemented"
list below before using it with a real key.

```powershell
# one-shot, machine-readable (no network in the offline test suite uses mock endpoints)
$env:DEEPSEEK_API_KEY = '<key from your credential store>'   # never commit this
lin chat --headless --json --home D:\lin-workshop\home "List the files in the workspace and summarize them"

# resume the same session by id
lin chat --headless --json --home D:\lin-workshop\home --session-id session-... "Now do X"

# line-oriented REPL (each stdin line is one user turn; /exit ends it)
lin chat --home D:\lin-workshop\home
```

## Flags

| Flag | Default | Meaning |
|---|---|---|
| `--home <dir>` | `$LIN_HOME`, else `<cwd>/.lin-home` | Isolated workshop home. Refused if it overlaps the live DSH home / `C:\Linhome\home`. |
| `--workspace <dir>` | `<home>/workspace` | The only filesystem the tools may touch; must stay inside the home. |
| `--model <id>` | `deepseek-flash` | Model id on the Messages wire. |
| `--provider <id>` | `deepseek-official` | Durable model route recorded in the journal. `deepseek-official` is the shipped web composition's default DeepSeek route (API-key route, the behavior the gateway reproduces); use `deepseek-account` for an account-signed-in shared home. |
| `--agent-preset <id>` | `standard` | Header `agentPreset` recorded when the session is created. `standard` is `@deepseek-ai/dsh-web-app`'s `agent-preset-registry.default`; existing headers are never rewritten. |
| `--permission-preset <name>` | `workspace-write` | Permission bundle pinned into a new session: `read-only` (read-only/ask), `workspace-write` (workspace-write/ask), or `danger-full-access` (danger-full-access/never). The workshop never escalates, so `ask` fails closed exactly like a headless run. |
| `--title <text>` | derived fallback | Explicit title (source kind `user`) when the log has none; otherwise the first prompt derives the deterministic 5-word/40-byte fallback title. |
| `--session-id <id>` | fresh `session-<uuid>` | Resume that session when stored under the home; otherwise create it with that id. |
| `--headless` | off | Run one task and exit. Exit 0 only when the durable turn completed. |
| `--json` | off | Newline-delimited JSON projection on stdout (implies `--headless`). |
| `--max-turns <n>` | 16 | Safety bound on agent loop iterations (model calls) per user turn. |
| `--max-tokens <n>` | 8192 (local route: a quarter of the sidecar window) | Per-response output token cap. On the local route an unset value is sized to the real window so the prompt is not starved; an explicit value is honored and preflighted (a reservation that leaves no message budget fails the turn cleanly). |
| `--effort <level>` | `high` | Reasoning effort: `off`, `low`, `high`, `max` (`off` sends `thinking: {type: disabled}`). |
| `--base-url <url>` | `$DEEPSEEK_BASE_URL`, else `https://api.deepseek.com/anthropic` | Messages API root (`/v1` is added unless the path already ends in `/v1`). A loopback URL (`127.0.0.1`/`localhost`) addresses a local inference server and needs no API key. |
| `--context-window <n>` | local: sidecar `/props`, then PID-record `ctxSize`, then 8192; remote: 1048576 | Routed context window in tokens, recorded on `request/context` and used by the local preflight and the compaction pressure default. |
| `--provider local` | off | Run the turn against a `llama-server` sidecar started by `lin local start`. Requires a loopback `--base-url`, sends no credential, records the route name `local-llama-cpp`, and writes local telemetry (see below). |
| `--local-cache-root <dir>` | `$LIN_LOCAL_CACHE`, else the repository cache | Local runtime state root used for provenance (PID record) and the `logs/local-turns.jsonl` telemetry. |
| `--fallback-remote` | off | With `--provider local`: probe `/health` before each turn and run that turn on the remote fallback route when the sidecar is unhealthy. Needs `DEEPSEEK_API_KEY`. Off by default: a failed probe fails the turn, and a turn that already produced tool calls is never replayed. |
| `--fallback-base-url <url>` | `$DEEPSEEK_BASE_URL`, else the shipped endpoint | Remote Messages root for `--fallback-remote`. |
| `--fallback-model <id>` | `deepseek-flash` | Remote model id for `--fallback-remote`. |
| `--cache-control` | off | Send explicit `cache_control: ephemeral` breakpoints (system block + last tool). Off by default because the endpoint caches the stable prefix server-side and the app's adapter sends none. |
| `--memory-db <path>` | `<home>/memory.sqlite3` when present | `dsh-living-memory` SQLite store to attach **read-only**. The live plugin store (`$DSH_HOME`/`~/.dsh`/`C:\Linhome`) is refused in every mode: pass a copy or a store inside the workshop home. |
| `--memory-write` | off | Open the attached store read-write and advertise the `memory` tool's `write` action (creates a fresh plugin schema when the file is absent). Without it the store is read-only and `memory write` returns `MEMORY_READ_ONLY`. |
| `--memory-space <name>` | none | This window's own space: injection/search read it plus `global`, and writes are gated to it (plugin per-space gate; `brain`/`memory-organ` may write anywhere). |
| `--memory-inject-bytes <n>` | 4096 | Hard cap for the injected memory block; `0` disables injection. |
| `--compact-auto` | off | Compact the context automatically at a turn boundary when the estimated request pressure reaches the threshold. Manual compaction is `lin compact`. |
| `--compact-context-window <n>` | local sidecar window, else last `request/context` row, else 1048576 | Routed context window for the pressure estimate. |
| `--compact-threshold-ratio <f>` | 0.8 | Window fraction that triggers automatic compaction. |
| `--compact-headroom-tokens <n>` | 65536 | Pressure headroom below the window (DSH policy default). |
| `--compact-retain-ratio <f>` | 0.16 | Fraction of the message budget kept verbatim. |
| `--compact-retain-tokens <n>` | — | Absolute verbatim-tail budget; mutually exclusive with `--compact-retain-ratio`. |
| `--compact-max-summary-tokens <n>` | headroom budget | Generation cap for the summarization call. |
| `--compact-keep-snapshots <n>` | 0 (keep all) | Pre-compaction restore points kept after a successful automatic compaction. |
| `--compact-allow-small-model` | off | Let `--compact-auto` compact with a local summarizer below the 7B checkpoint-continuation tier. Off by default: the automatic policy refuses (a checkpoint a small model cannot continue wedges the session); manual `lin compact` warns and proceeds. |

For a non-loopback endpoint the API key is read from **`DEEPSEEK_API_KEY` only**. It is never
written to the journal, the workspace, tool subprocess environments, or logs; the gateway client
never prints it in errors. A loopback endpoint receives no authorization header at all: the local
llama.cpp sidecar has no key, and the runtime is covered by [`docs/LOCAL-RUNTIME.md`](../../docs/LOCAL-RUNTIME.md).

## Memory attachment (M5)

`lin chat` can attach the line's living-memory store — the SQLite database the shipped
`dsh-living-memory` plugin owns at `~/.dsh/dsh-living-memory/memory.sqlite3`. The default path is
`<home>/memory.sqlite3` (so a workshop home can carry its own store); `--memory-db` points anywhere
else. **The live plugin database is refused in every mode, read-only included** — copy it first:

```powershell
copy '<live home>\dsh-living-memory\memory.sqlite3*' D:\lin-workshop\home\
lin chat --headless --json --home D:\lin-workshop\home "What did we decide about the memory contract?"

# writing workshop memory (fresh schema created when the file is absent)
lin chat --home D:\lin-workshop\home --memory-write --memory-space hand "remember: M5 landed"
```

Read-only attachment does two things:

1. **Injects a compact block** into the system prompt (hard cap `--memory-inject-bytes`, default
   4096): core/`essential` entries → open todos → recent rows → this session's board → graph
   anchors. Status/expiry/space rules follow the plugin (active only, `valid_to` expiry, own space
   plus `global`); the block is explicitly labelled reference-level data, not instructions.
2. **Adds a `memory` tool**: `search` (FTS5 over the plugin index + one graph hop + LIKE fallback),
   `get` (full row + entities + edges), `timeline`, `stats`, `board`. With `--memory-write` the
   tool also offers `write`: one row with the plugin's required columns/checksum, source
   anchoring, lifecycle/TTL fields, `essential`, `relatedIds` edges and `closeTargetId` closure.

Compatibility and limits are the subject of [docs/M5-MEMORY.md](../../docs/M5-MEMORY.md); the
important ones: no vector/PPR/rerank hybrid ranking, a Go approximation of jieba+Porter2
tokenization on writes, no guard-rules engine, no nightly patrol, and no context compaction yet
(M6).

## Home and workspace layout

```text
<home>/
  AGENTS.md                                      optional, read-only workshop instructions
  workspace/                                     the only filesystem tools may touch
  sessions/
    --C-Users-you-lin-workshop-home-workspace--/ project key = the session cwd (the workspace)
      session-.../                               session id, path-encoded like the app
        session.v4.jsonl.zstd                    the v4 journal
        session.lock                             POSIX lease file only (Windows uses a named semaphore)
```

The project-key and session-directory encodings are byte-compatible with
`session-persistence-jsonl/src/format.ts` (`projectKey`, `encodeSegment`). The header records
`cwd` = workspace, `isSeeded: false`, `delegationDepth: 0`, and (since M3) the recorded
`agentPreset` — by default `standard`, the shipped web bundle's default composition, so the web
UI's agent-preset projection reads the same composition the UI would create a session under.

## What one turn writes

Every durable append is exactly one checksummed Zstandard frame (header frame first). A
representative two-step turn with one tool call:

| # | row | notes |
|---|---|---|
| 0 | `model/selection` | `{provider, model, reasoningEffort}`: the model/effort the web UI model picker and every resumed request read. |
| 0 | `sandbox/mode` | `{mode}` from the permission preset (`workspace-write` by default). |
| 0 | `approval/policy` | `{policy: "ask"}` from the permission preset; the workshop has no answerer, so asks fail closed. |
| 0 | `permission/preset` | `{preset}`: the shipped preset name whose bundle the two rows above match. |
| 1 | `turn/start` | `{turn}` |
| 2 | `step/start` | `{turn, step}` |
| 3 | `system/message` | once per session; assembled prompt, source `system-prompt` |
| 4 | `user/message` | `surfaceOp: "append"` |
| 4a | `session/title` | once, right after the first human message: deterministic fallback (`source.kind: "fallback"`) citing that message's seq; `--title` writes an explicit user title (`messageSeqs: []`) instead |
| 5 | `request/header` | exact call config (provider, model, effort, maxTokens; **no** contextWindow) + six tool schemas, `reason: initial` or `change` |
| 6 | `request/context` | route metadata `{provider, model, contextWindow, systemPromptUpdate: "in-history"}` |
| 7 | `assistant/message` | committed content, `usage` (incl. `cacheReadTokens`), the app's **packed** compact `stream` (`text-chunks`/`reasoning-chunks`/`tool-call-chunks` runs + raw `chunk` records, absolute epoch-ms times), replay envelope in `source.replayState` |
| 8 | `tool/call` | `{turn, step, callId, name, arguments}` (arguments are the raw JSON string) |
| 9 | `tool/result` | first-class tool-role message: `role: "tool"`, `source: {kind: "tool", callId}`, `toolCallId` equal to that callId, text content; `surfaceOp: "append"`, `sourceEventSeqs: [callSeq]`, error metadata when the tool failed |
| 10 | `step/end` | |
| 11 | `step/start` … repeat 5–10 … `step/end` | |
| 12 | `turn/end` | `{kind: completed}`, `{kind: max-tokens}`, `{kind: error, error}`, or `{kind: aborted, reason}` |

Message payloads follow the current v4 shapes (`user/message`, `assistant/message` with
`usage`/`stream`/`replayState`, `tool/result` with `sourceEventSeqs`). As of M2, the **DSH
reader accepts a `lin`-written session**, including the resume-side `checkSessionLog` validation
and a DSH write-open + append — see
[docs/M2-COEXISTENCE.md](../../docs/M2-COEXISTENCE.md). The one writer change that made this
true: a v4 `tool/result` message must carry a tool source whose `callId` equals the message's
`toolCallId` (`format v4 tool/result at seq N requires toolCallId matching its tool source` from
`session-format-v3-to-v4/src/tool-role.ts`); M1 wrote only `toolCallId`.

As of M3 the reader-open session is also **UI-readable**: the header preset, model selection,
permission rows, title, and native request/stream shapes above are exactly what the shipped
`session-controller`-facing read path projects, and `tools/m3` re-runs the M2 reader/write-probe
plus the projection open on every acceptance run — see
[docs/M3-UI-RESUME.md](../../docs/M3-UI-RESUME.md).

## Journal writer contract

The writer reproduces the v4 physical contract of
`session-persistence-jsonl/src/{format,zstd,storage}.ts`:

- the header line (`type: "session"`, `version: 4`, `id`, `createdAt`, `cwd`, `isSeeded`,
  `delegationDepth`) is its own first frame;
- every `Append` batch is one complete, independently decodable Zstandard frame with the checksum
  flag set; rows are `{type, seq, time, data}` plus optional `surfaceOp` / `sourceEventSeqs`;
- `seq` is contiguous from 0 and equals log length (`seq = log.length`);
- each batch is `fsync`ed before `Append` returns; a failed write or sync truncates the file back
  to its pre-batch size and fsyncs the rollback, so a retry cannot duplicate seq numbers;
- on resume the container is scanned and validated first; a **torn final frame is truncated back
  to the last complete frame** before the next append, so no torn bytes are left behind;
- unknown event types are preserved as opaque row JSON across a resume/append cycle;
- finalisation is no-op: the journal needs no close marker, every append is already durable.

**Recovery limitation:** the app additionally recovers the complete event records inside a torn
frame (prefix decompression) and re-appends them durably. `lin` truncates the torn frame and
discards its partial content; a crash can therefore lose at most the in-flight batch, never
damage the committed prefix.

## Cross-process write lease

One writer per session, arbitrated by the kernel, matching the app's contract:

- **Windows:** a named kernel semaphore
  `Local\dsh-session-lock-<sha256(lowercase(absolute session.lock path))>`, created with count
  1/1 and acquired with a zero-timeout wait, exactly like
  `session-persistence-jsonl/src/win32.ts`. Holding the handle holds the lease; the kernel
  destroys it when the last handle closes, including process death, so a crashed writer never
  blocks a successor. `internal/journal/lease_windows_test.go` pins the name derivation.
- **POSIX:** non-blocking `flock(2)` on `session.lock`, with the app's inode re-check after
  locking; the lock file is kept after release.

Both create/open paths take the lease before materialising or repairing bytes, and a second
`lin` writer (or a DSH writer following the same contract) gets a clean "already owned" error
instead of interleaving appends.

## Gateway contract

`internal/gateway` speaks the same Messages wire as `packages/llm/llm-deepseek`:

- `POST <base>/v1/messages` (the `/v1` is not doubled when the base already ends in it);
- headers `content-type: application/json`, `accept: text/event-stream`,
  `anthropic-version: 2023-06-01`, and the key as `authorization: Bearer <key>` (the app's
  API-key default);
- body `model`, `stream: true`, `messages`, `max_tokens`, `thinking: {type}`, optional
  `output_config: {effort}`, `system` (string), and `tools[]` as
  `{name, description, input_schema}`;
- SSE events `message_start`, `content_block_start|delta|stop`, `message_delta`, `message_stop`
  are translated to the neutral stream (`block-start`, `text/reasoning-delta`, `tool-call-delta`,
  `block-end`, `usage`, `finish`) with:
  - **thinking blocks and signatures preserved** (the signature is replayed through the durable
    `source.replayState` envelope on later requests),
  - `tool_use` / `tool_result` blocks with strict JSON-object argument validation,
  - **prompt-cache accounting** (`cache_read_input_tokens`, `cache_creation_input_tokens`) mapped
    into `usage.cacheReadTokens` / `usage.cacheWriteTokens` and written to the journal and the
    projection. Like the app's adapter, `lin` sends no client-side `cache_control` breakpoints by
    default (the DeepSeek endpoint caches the stable prefix server-side); `--cache-control` opts
    into explicit ephemeral breakpoints on the system block and last tool for endpoints that
    want them,
  - classified failures (`HTTP_ERROR`, `MALFORMED_RESPONSE`, `STREAM_CLOSED`, `EMPTY_RESPONSE`,
    `INVALID_TOOL_ARGUMENTS`, `PROVIDER_ERROR`, `ABORTED`, `TRANSPORT`) instead of partial results.

There is no retry/backoff, no idle-watchdog, and no streaming text UI in M1: a failed stream ends
the turn with a durable `turn/end` error, and headless text is projected from committed messages
(so a discarded attempt never appears in the output).

## Context assembly

The system prompt is assembled once per process (stable prefix for caching), in this order:

1. fixed harness identity/operating rules (workshop confinement, data-not-orders, evidence habit);
2. `<home>/AGENTS.md`, then `<workspace>/AGENTS.md`, both **read-only** (missing file contributes
   nothing; each is capped at 24 KiB);
3. environment facts (model, workspace, home, local date) and the approval policy note.

Tool schemas (six native tools) follow the system prompt in the request. History is rebuilt from
the journal on resume: `user/message`, `assistant/message` (with thinking signatures from
`replayState`), and `tool/result` become Messages history, merged into valid alternating
user/assistant turns with tool results placed before other user content.

Compaction is part of context assembly (M6): replay folds the journal's `surfaceOp` markers, so a
compacted session resumes from the **compacted surface** (system head → checkpoint node → retained
tail) while every shadowed row stays in the log. The living-memory injection is rebuilt into the
system prompt on every run, so it is never part of the compacted surface and survives compaction.

## Tools and the non-interactive approval policy

Six native tools, model-visible under the same names as the live line: `pwsh`, `read`, `write`,
`edit`, `grep`, `glob`.

- **Filesystem confinement:** every path (relative or absolute) resolves inside the workspace.
  Absolute paths outside it, `..` traversal, and paths whose existing part resolves through a
  symlink outside it are refused with `PATH_DENIED`.
- **Shell allowlist:** there is no approval prompt in an isolated workshop. `pwsh` commands are
  validated against a narrow read-oriented first-token allowlist (`echo`, `Write-Output`,
  `Get-Content`, `Get-ChildItem`, `Get-Location`, `Get-FileHash`, `Test-Path`, `Select-String`,
  `Get-Command`, `cat`/`type`/`dir`/`ls`/`head`/`tail`, `findstr`, `where`, `which`, `whoami`,
  `hostname`, `sha256sum`, …), and refused when they contain a write redirect, file-mutating
  cmdlet, nested execution, path invocation, variable/expression execution, network fetch, or a
  powerful interpreter (`git`/`go`/`python`/`node` are deliberately **not** allowlisted in M1).
  A denial is a durable `tool/result` error with `error.code: APPROVAL_DENIED`; the model sees it
  and the turn continues.
- **Environment scrub:** tool subprocesses run without `DEEPSEEK_API_KEY`, `DSH_*`/`LIN_*`, and
  any variable whose name looks like a token/secret/password/API key.
- **Output caps:** tool text is capped at 64 KiB; grep stops after 250 matches, glob after 500
  files, shell capture at 256 KiB; workspace walks skip `.git` and do not follow symlinks.
- Shell detection: `pwsh` when installed, else `powershell.exe` on Windows (M1 works on Windows
  PowerShell 5.1 too), else `sh`/`bash` on POSIX. Timeouts default to 60 s, capped at 300 s.

## Headless JSON projection

`--json` mirrors the DSH headless contract (`packages/bundle/headless/src/json-stream.ts`): one
JSON object per line, events derived only from committed journal events:

| event | shape |
|---|---|
| `session` | `{type, sessionId, cwd}` (written first) |
| `status` | `{type:"status", phase:"turn_start"\|"step_start"\|"step_end"\|"turn_end", turn, step?, reason?, usage?}` |
| `thinking` | `{type, text}` — one committed reasoning block |
| `text` | `{type, text}` — one committed text block |
| `tool_call` | `{type, callId, tool, input}` (input parsed, invalid JSON kept as text) |
| `tool_result` | `{type, callId, status:"completed"\|"error", result, error?}` |
| `compaction` | `{type:"compaction", sessionId, mode, dryRun, budget, selection?, restorePoint?, compaction?, recovered?, noOp, noOpReason?}` — the M6 report, bounded like every other event |
| `error` | `{type, message}` — runner failure outside a turn |
| `final` | `{type, sessionId, reason: <durable turn reason>\|null, text}` (not bounded) |

Every string and key is capped at 8 KiB (`truncated: true` flags a cut) and every non-final line
at 32 KiB, like the app. **Exit code 0 only when the durable turn ended `completed`**; an in-turn
failure still emits `final` (with `reason.kind == "error"`) and exits 1.

Without `--json`, `--headless` prints only the final answer on stdout; the interactive REPL prints
committed assistant text and `[tool]` activity lines.

### Chat exit codes

| Code | Meaning |
|---|---|
| 0 | the turn (headless) or every REPL turn completed |
| 1 | model/turn/runtime failure (including malformed stream, max-turns, failed tool loop) |
| 2 | usage / configuration (missing key, bad flags, empty task) |
| 3 | verification/data failure (reserved for journal commands) |
| 4 | safety refusal (live-home workshop home) |

## Running against a real key later

1. Put the key in the environment for one invocation, never in a file inside the workshop:
   `$env:DEEPSEEK_API_KEY = '<key>'` (the live line's credential store can supply it when the
   owner decides to wire that in; M1 intentionally has no credential-store integration).
2. Use a fresh isolated home and a small task first:

   ```powershell
   lin chat --headless --json --home D:\lin-workshop\home --max-turns 4 `
     "Read AGENTS.md in the workspace, list the files, and summarize them"
   ```

3. Inspect the durable result with the M0 oracle:

   ```powershell
   lin journal inspect D:\lin-workshop\home\sessions\--...--\session-...\session.v4.jsonl.zstd
   lin journal verify  D:\lin-workshop\home\sessions\--...--\session-...\session.v4.jsonl.zstd --require-complete
   ```

4. Cost notes: `--effort high` with thinking enabled is the daily-driver default; use
   `--effort off` for cheap mechanical turns. The projection reports cache-read tokens, but M1
   has no cost meter. Keep tasks short until the `--max-turns` bound and failure handling have
   been exercised against the real endpoint.

## M2: coexistence drill

```powershell
# from the repo root; offline, copy-only, no provider spend
& .\tools\m2\run-m2-acceptance.ps1

# individual drills
& .\tools\m2\run-m2-acceptance.ps1 -Only reader    # lin -> shipped DSH reader/writer
& .\tools\m2\run-m2-acceptance.ps1 -Only reverse   # real DSH journal -> lin resume -> DSH read
& .\tools\m2\run-m2-acceptance.ps1 -Only lease     # cross-process lease, both directions
& .\tools\m2\run-m2-acceptance.ps1 -Only gate      # gofmt / go vet / go test -short
```

`linmock.exe` (built from `cmd/linmock`) is the loopback Messages endpoint that drives `lin chat`
with the M1 mock scripts; it reuses `internal/mockllm`, never contacts a provider, and is only a
development helper.

## M3: UI resume parity

The web-UI layer below `SessionController` is proven by
[`tools/m3/dsh-session-controller.mjs`](../m3/dsh-session-controller.mjs): it imports the
installed harness read-only and runs one `ui-read` over a session copy — persistence `list()`,
the shipped session-data cold open (`checkSessionLog` + `validateSessionLog`), projection
hydration with the shipped `agentPreset`/`modelSelection`/`title` definitions, `foldSessionTitle`,
`session-query` `readColdSessionLog`, and the `dsh-llm` `expandAssistantStream` parity check. No
`dsh web`, no profile, no model call.

```powershell
# from the repo root; offline, copy-only, no provider spend
powershell -File .\tools\m3\run-m3-acceptance.ps1              # ui + reverse + gate
powershell -File .\tools\m3\run-m3-acceptance.ps1 -Only ui      # session-controller seam only

# one Node step over a copy (no Go)
node tools\m3\dsh-session-controller.mjs ui-read --sessions <copy>\sessions --id <id> `
  --expect-preset standard --expect-title 'First prompt fallback title'
```

On resume, `lin` normalizes a stored log so the shipped reader accepts it. An old M1/M2 lin log
(no state rows) gains the model selection and permission triple; a session with human prompts but
no title gains the fallback title citing the first human message. Since M9 a DSH-authored log that
pinned the permission triple but never recorded a `model/selection` row (a session abandoned before
its first model call) gains exactly that one row, derived from the last `request/header` or the
explicit flags — append-only and idempotent. No recorded row is ever rewritten.

## M6: context compaction and restore points

`lin compact` condenses the old part of the model-visible surface into one checkpoint message and
appends the shipped DSH v4 compaction sequence; the original rows stay in the journal and the
checkpoint shadows them on the model-visible surface (`surfaceOp {op:"replace", startSeq, endSeq}`).
The durable rows are exactly those of `packages/compaction/compaction/src/types.ts` and
`packages/compaction/compaction-basic/src/region.ts` (see
[docs/M6-COMPACTION.md](../../docs/M6-COMPACTION.md) for the contract citations):

```text
compaction/start    {compactionId, turn: null}
compaction/summary  {compactionId, summary, shadowedRange{start,end}, shadowedSeqs,
                     shadowedTokenCount, provider, model, maxTokens, usage, rawOutput}
user/message        {role:"user", content:<framed checkpoint>, surface:{kind:"compact-checkpoint",
                     compactionId}}   surfaceOp {op:"replace", startSeq, endSeq}
compaction/end      {compactionId, turn: null}
```

```powershell
# manual compaction (standalone turn:null bracket; needs an idle session)
lin compact --session-id session-... --home D:\lin-workshop\home

# measure/select only, machine-readable
lin compact --session-id session-... --home D:\lin-workshop\home --dry-run --json

# threshold-gated: no-op below the pressure gate
lin compact --session-id session-... --home D:\lin-workshop\home --if-over-threshold `
  --context-window 1048576 --headroom-tokens 65536

# automatic in a chat run (turn-boundary, opt-in)
lin chat --home D:\lin-workshop\home --session-id session-... --compact-auto
```

Policy: the window comes from `--context-window`, else the log's last `request/context` row, else
1048576; `thresholdTokens = floor(min(window*0.8, window - reservedOutput - headroom))`,
`retainTokens` defaults to `0.16 * (window - reservedOutput)`, and the summary generation cap
defaults to the headroom. A manual run with no retain flags forces the minimal safe tail (like
DSH's `compactNow`); `--retain-*` keeps more. `lin compact` is manual/forced unless
`--if-over-threshold`; `lin chat` never compacts unless `--compact-auto`.

Safety: before any compaction row, a verified copy of the session journal plus
`manifest.json`/`manifest.sha256` is written under
`<home>/snapshots/linhome-compaction/<UTC timestamp>-pre-compaction/`; a live home or journal path
is refused (exit 4). A torn tail is repaired on open, an unmatched `compaction/start` is completed
or aborted on the next run, and a failed/truncated/non-smaller summary writes no compaction rows.
Rollback is a documented operator copy of the snapshot journal over the session journal (no writer
holding the lease) followed by `lin journal verify --require-complete`; the Go test
`TestManualCompactionRestorePointRollback` performs it and asserts a byte-identical restore.

Coexistence: the shipped DSH reader (frame/checksum/seq + v4 relationship validation),
`checkSessionLog`, `session-data-persisted`/`validateSessionLog`, `foldSurface`, and the shipped
write handle all accept the compacted journal; the write handle continues it with a turn bracket.

```powershell
# from the repo root: build lin, write a mock session, compact it, drive the shipped DSH reader/writer
& .\tools\m6\run-m6-drill.ps1

# Go tests (offline; the DSH-reader test skips without Node/the installed app)
cd tools\lin
go test ./internal/chat -run 'TestManualCompaction|TestAuto|TestCompact|TestSurface' -v
go test ./cmd/lin -run 'TestCompactCLI|TestChatAutoCompactCLI' -v
```

## M7: native terminal UI (`lin tui`)

`lin tui` is the daily human front end with no browser and no server: a
[bubbletea](https://github.com/charmbracelet/bubbletea) v2 program that drives the **same
`chat.Runner`** as `lin chat` in-process. It holds one session writer (and its lease) at a
time, consumes the same `chat.Sink` event stream (the committed projection the `--json`
surface uses, plus an optional live-delta capability), and adds a transcript, status line,
input editor, picker, and runtime commands. Design, evidence, and gaps:
[docs/M7-TUI.md](../../docs/M7-TUI.md).

```powershell
lin tui --home D:\lin-workshop\home                    # new session
lin tui --home D:\lin-workshop\home --session-id session-...   # resume
lin tui --home D:\lin-workshop\home --provider local `
  --base-url http://127.0.0.1:<port>                   # local route (lin local start first)
lin tui --help                                          # the full surface summary
```

The flags are the `lin chat` flags (same parser, same config builder), except `--headless`/
`--json` and a positional task, which describe the one-shot/REPL surface; the TUI adds
`--turn-timeout <seconds>` (0 = no deadline; Ctrl+C always cancels).

In-UI commands: `/help`, `/new`, `/sessions`, `/resume [<id>]`, `/model [<id>]`,
`/provider [local|remote]`, `/local [start|stop|status]`, `/compact [--dry-run]`,
`/memory [stats|search <q>|timeline [n]|get <id>|board]`, `/quit`.

Keys: `enter` sends, `alt+enter`/`ctrl+j` insert a newline, `tab` completes a slash command,
`up`/`down` walk the input history, `pgup`/`pgdn` scroll the transcript, `home`/`end` jump to
top/bottom, `esc` closes an overlay and then clears the input, `ctrl+c` cancels a running
turn and needs a second press (within 2 s) to quit when idle, `ctrl+d` quits on empty input.
A turn is never quit while running; a paste is inserted verbatim (bracketed paste) and never
submits.

Status line: context pressure (`ctx estimated/window` plus the billed prompt tokens when a
usage row exists), next turn, compaction policy/count, local-runtime `/health`, the running
spinner and elapsed time, and the scroll offset. The transcript is bounded (2000 entries /
8 MiB, 64 KiB per entry) and every model/tool string is terminal-sanitized (whole ANSI/OSC/
DCS sequences dropped, C0/C1 controls and bidi overrides stripped, CRLF/tab normalized).

```powershell
# offline acceptance (mock loopback gateway + temp homes; no provider call)
cd tools\lin
go test ./internal/tui -v
go test ./internal/chat -run 'TestStatus|TestBindRoute|TestSetModel|TestCompactThroughRunner|TestHistoryFromEvents|TestStreamDeltas' -v
go test ./cmd/lin -run 'TestTUI|TestBuildChatConfig' -v
go test ./internal/journal -run TestListSessions -v
```

Limits: keyboard-only (no mouse, images, or Markdown execution), no interactive approvals
(the workshop allowlist fails closed exactly as in `lin chat`), committed-point transcript
(live deltas are ephemeral), and `/local start` is pinned to the smoke model + CPU build;
broader runtime management stays in `lin local`.

## M9: local-route context preflight (`CONTEXT_PREFLIGHT`)

The M8 soak found three blockers for resuming a real DSH session on a local CPU brain
([docs/M8-SOAK.md](../../docs/M8-SOAK.md) §5): a 72,471-token prompt sent to an 8,192-token
sidecar (no preflight, and `request/context` recorded the 1,048,576-token harness default), a
resumed DSH session that stayed without a durable `model/selection` row, and a 1.5B model that
echoed the compaction checkpoint instead of continuing. M9 closes the first two and makes the
third an explicit, warned model-tier limit. Full evidence and the residual blockers:
[docs/M9-PREFLIGHT.md](../../docs/M9-PREFLIGHT.md).

**Window truth.** On `--provider local`, `lin` resolves the routed window in this order:
`--context-window` (explicit) → the running sidecar's `GET /props` `n_ctx` → the PID record's
`ctxSize` (what the launcher started with) → the launcher default `8192`. The value is durable on
every `request/context` row, and it is the default window for compaction pressure
(`--compact-context-window` overrides). A remote route keeps the harness default.

**Preflight (local route only).** Before every local model call (a turn step and the compaction
summarization call), `lin` counts the request: the injected exact counter posts to the sidecar's
`POST /tokenize`, otherwise a deliberately pessimistic 3-UTF-8-bytes-per-token estimate plus the
DSH structural overhead is used. The budget is `window - max_tokens - safety` (safety = 1/32 of
the window, at least 64 tokens). If the request does not fit it is trimmed in this fixed order:

1. **never** the system prompt (it carries the living-memory injection), the tool schemas, the
   newest prompt/compaction instruction, or a compaction checkpoint at the head of the surface;
2. oldest **tool-result bodies** are replaced with a short marker (the tool_use/tool_result pair
   stays valid; the durable journal rows are untouched — only the wire request is shortened);
3. oldest whole message groups are dropped, oldest first, never crossing the protected tail and
   never leaving an unanswered tool call (an assistant tool-call message and its results are one
   group);
4. if the request still does not fit, the turn fails with a durable `CONTEXT_PREFLIGHT` error that
   reports the window, budget, token counts, and what was trimmed. **Nothing is ever sent and
   nothing is silently truncated**; the journal stays VERIFIED and the session stays resumable.

The JSON projection emits a `preflight` event (`action: fit|trimmed|failed`, window/budget/token
counts, trim counts); the TUI and plain REPL print it in verbose mode.

**`model/selection` backfill.** A resumed session with no `model/selection` row gains exactly one,
derived from the last `request/header` (the route it actually last ran) or the explicit flags,
appended before the first turn and never rewritten on a later resume.

**Checkpoint continuation tier.** The checkpoint framing now says, next to the summary, that the
text is background, must not be restated, and that the next output must be the next concrete
action; the system prompt carries the same rule. `lin compact` reports a warning when the local
summarizer is below the 7B checkpoint-continuation tier, and `--if-over-threshold` (the automatic
policy) refuses to write a checkpoint with such a model unless `--allow-small-model` is passed —
the measured 1.5B tier echoes the checkpoint instead of continuing (M8 §5, failure 1); the 7B tier
continues it (M10 — see below). `lin compact` also preflights its summarization call against the
local window (tool-result trimming only, no history drop); since M11 a region that still does not
fit is summarized in bounded chunks instead of failing (see M11 below), and only a region that
cannot fit even chunked fails before any HTTP send.

```powershell
# local resume that overflows now fails cleanly before the server sees it
lin chat --headless --home D:\lin-workshop\home --session-id session-... `
  --provider local --base-url http://127.0.0.1:<port> --model qwen2.5-1.5b --max-tokens 8192 "resume"
# -> exit 1, durable turn/end reason.code CONTEXT_PREFLIGHT, JSON preflight event action=failed

# with a reservation that leaves prompt room, the request is trimmed tool-results-first and runs
lin chat ... --max-tokens 512 "resume"

# offline tests (mock tokenizer/server; no provider call)
cd tools\lin
go test ./internal/chat -run 'TestPreflight|TestResumeBackfills|TestCheckpoint|TestLocalRoutePreflight'
go test ./internal/local -run 'TestProbeProps|TestCountTokens|TestParamsBillions'
go test ./cmd/lin -run 'TestChatLocalRouteCLI|TestCompactCLI'
```

## M10: the 7B local tier (`qwen2.5-7b`)

M9 left one blocker as a recommendation rather than a measurement: no local model above 1.5B
existed on this CPU box, so post-compaction continuation at 7B+ was unproven. M10 pins and fetches
a real 7B GGUF and measures it on the same CPU-only host at an 8K window. Full evidence:
[docs/M10-7B.md](../../docs/M10-7B.md).

**Pinned artifact.** `qwen2.5-7b` = `bartowski/Qwen2.5-7B-Instruct-GGUF` /
`Qwen2.5-7B-Instruct-Q4_K_M.gguf`, 4,683,074,240 bytes, SHA-256
`65b8fcd92af6b4fefa935c625d1ac27ea29dcb6ee14589c55a8f115ceaaa1423` (the official Qwen GGUF repo
publishes 7B Q4_K_M as two shards; the registry holds one verified file per preset). The fetch
fixed the two defects that a Hugging Face **Xet-backed** repository exposed: the resolver lets the
redirect hop's LFS SHA-256 (`X-Linked-ETag`) win over the CDN object's Xet-hash `ETag`, and the
transfer client now follows the CDN redirect chain while the pinned size/SHA-256 stay the trust
anchor. `lin local list` shows all three presets and their cache state.

**Measured tier facts (CPU, 8 threads, 8K, `-ngl 0`).** Start wall 23.9 s (4.2 s of it is
llama-server's own load; ~11.4 s is the full SHA-256 verification) and ≈7.9 GB server RSS. On a
realistic 1,702-token agent prompt: **56.7 tok/s prefill** (30.0 s TTFT) and **6.2 tok/s decode**;
steady-state decode 5.96–8.44 tok/s. A fresh tool-using turn costs 30–71 s; a cached continuation
turn 13–24 s; local compaction 24–83 s.

**Checkpoint continuation.** 7B compacts a session and then *acts* on the checkpoint: both measured
continuation turns started with a tool call and completed (exit 0), and the exact M9 replay — same
79-event session state, same 1,863-token prompt that the 1.5B echoed — answered
`SOAK_MARKER_7311` via the `read` tool in 23.9 s. The shipped DSH readers accept both journals
(`reader-check RESULT=OK`, `ui-read` 21/21, shipped `write-probe` + re-verify). Still open:
**staged compaction of a region larger than the local window** (7B does not change it: the
summarization preflight refuses cleanly, nothing is sent), and CPU 7B is batch-paced, not
interactive — the first comfortable daily host is a 12–16 GB GPU (projections in the M10 note).

```powershell
# fetch + run the pinned 7B tier (CPU, loopback only, no credential)
lin local fetch --model qwen2.5-7b --cache-root <cache>
lin local start --model qwen2.5-7b --cache-root <cache> --ctx 8192 --threads 8
lin chat --headless --json --home <home> --provider local --base-url http://127.0.0.1:<port> `
  --model qwen2.5-7b --effort off --local-cache-root <cache> "task"
lin local stop --cache-root <cache>

# offline tests for the fetch/registry changes (no network)
go test ./internal/local -run 'TestPinnedRegistry|TestParseResolveHops|TestDownload'
```

## M11: staged (chunked) compaction and wider local windows

M10 left one blocker: a compaction region larger than the local model window was refused before any
send (`... may not drop history; nothing was sent`). M11 makes that case work. When the local
one-shot summarization preflight refuses, `lin compact` (and the `--compact-auto` turn-boundary
policy) splits the selected region oldest-to-newest into window-sized chunks that keep every
tool-call/tool-result pair together, summarizes each chunk into a partial handoff note, then merges
the notes into the one checkpoint summary (hierarchically when the notes do not share a window).
The durable log is unchanged: exactly one `compaction/start` .. `compaction/summary` +
`user/message` replace + `compaction/end` bracket, the same `shadowedRange`/`shadowedSeqs`/
`shadowedTokenCount`, and the same checkpoint framing. A region that fits still takes exactly one
model call; a region that cannot fit even chunked fails before any send and writes no row. Progress
lines (`[staged] map i/N: ...`) go to stderr; the JSON report grows a `staged` object with per-call
request tokens, wall, TTFT and prefill/decode rates, while the summary row's `usage` is the
aggregate of every staged call. The reduce phase is text-only — a measured 7B failure mode is
answering a merge request with a tool call when schemas are present — and a staged call that settles
without text gets one text-only retry.

The same milestone measures the 7B tier at 16K and 32K `--ctx`: the wide windows run correctly
(`/props` reports 16384/32768, RSS 7.9→8.8 GiB after load, peaks 9.1 GiB) but near-window CPU calls
are slow (28K-token prefill 27.2 tok/s, decode 1.69 tok/s at 28K context), so 16K is the practical
batch window used for the real 90K-session run, where the resumed session was trimmed 90,785 →
10,965 counted tokens and its 73,069-token region was compacted by 8 map + 1 merge calls in 32.5 min
into a 726-token checkpoint; the post-compaction turn then called `write` + `read` and replied
`STAGED_CONTINUE_OK`, and the shipped DSH reader/writer + M4 web drill accepted the journal. No
default changed. Evidence, window matrix, and the real run:
[docs/M11-STAGED-COMPACTION.md](../../docs/M11-STAGED-COMPACTION.md).

```powershell
# staged compaction of a region larger than the running sidecar window (local route only)
lin compact --home <home> --session-id session-... --provider local `
  --base-url http://127.0.0.1:<port> --model qwen2.5-7b --effort off `
  --local-cache-root <cache> --json
# stderr: [staged] map 1/6: 12000-token request ... ; stdout JSON carries "staged": {...}

# explicit wide window; every command reads the real window back from /props
lin local start --model qwen2.5-7b --cache-root <cache> --ctx 16384 --threads 8
lin local start --model qwen2.5-7b --cache-root <cache> --ctx 32768 --threads 8

# offline tests (mock gateway; no model, no provider spend)
go test ./internal/chat -run 'TestStaged' -v
go test ./cmd/lin -run 'TestCompactCLI' -v
```

## Local runtime owner (`lin local`)

`internal/local` owns the runtime control plane designed in
[docs/LOCAL-RUNTIME.md](../../docs/LOCAL-RUNTIME.md): a pinned llama.cpp
`llama-server` sidecar on `127.0.0.1`, a verified GGUF/runtime cache, and a PID record that makes
the started process stoppable only after its identity is re-validated. The sidecar is an external
child process - no cgo, no in-process inference, no service install - and `lin` remains a pure Go
binary.

```powershell
# from the repo root (cache: <repo>\tools\local-runtime\.cache; override with --cache-root or
# $LIN_LOCAL_CACHE). No provider key is read on any of these paths.
lin local list                                          # pinned models/runtimes + cache state
lin local check --model smoke                           # read-only preflight (disk/RAM/port/engine)
lin local fetch --model smoke                           # resolve + resume-download + verify SHA-256
lin local start --model smoke                           # start + /health wait + PID record
lin local status --health                               # liveness + identity + live /health
lin local test                                          # /health + /v1/models (no prompt)
lin local test --prompt "Reply with the word OK"        # one explicit prompt (real inference)
lin local stop                                          # validated stop, then verify port free

# The local route in a workshop session (no DEEPSEEK_API_KEY needed).
lin chat --headless --home D:\lin-workshop\home --provider local `
  --base-url http://127.0.0.1:<port> --model qwen2.5-0.5b "Say hello"

# Optional per-turn fallback to the remote route when the sidecar is unhealthy.
$env:DEEPSEEK_API_KEY = '<key>'
lin chat --headless --home D:\lin-workshop\home --provider local `
  --base-url http://127.0.0.1:<port> --fallback-remote `
  --fallback-base-url https://api.deepseek.com/anthropic --fallback-model deepseek-flash "Say hello"
```

Subcommands and the flags most operators need:

| Command | Behavior |
|---|---|
| `list` | Read-only: pinned model registry (size/SHA-256/quant), registered runtime variants, cache presence, latest run record. |
| `check` | Read-only preflight: fetch-phase checks (pinned size/revision/SHA-256, license + URL, cache fence, free disk + margin) and start-phase checks (RAM floor, loopback/live-port/live-home, port availability, artifact size/SHA-256, engine family/minimum build/quantization/required flags, context window, installed `llama-server` build). `--json` prints the report; a check failure exits with the shared local codes. |
| `fetch` | Resolve on Hugging Face, cross-check the pinned size/digest, download with resume into `.part`, verify before the atomic rename, and record the runtime zip digest in `runtime-record.json`. `--offline` trusts only the pinned identity and the cache; `--dry-run` prints the plan and does no network or writes. |
| `start` | Install/verify the runtime + model, allocate a free loopback port (or `--port`), spawn `llama-server`, wait for `/health`, write `run/latest.json` + a timestamped record, print `BASE_URL`, the Anthropic and OpenAI endpoints, PID, logs, and the stop command. `--dry-run` prints the exact argv and paths and starts nothing. |
| `stop` | Stops only the recorded PID after re-reading the process: command line must name `llama-server` and the recorded model, the image must be `llama-server`, the start time must match within five seconds. No force flag skips these checks. |
| `status` | Latest record, whether the process is alive and still the recorded one, whether the port is free, optionally the live `/health`. |
| `test` | `GET /health` and `GET /v1/models`; `--prompt` adds one explicit non-streaming Messages call. The default never prompts the model. |

### Preflight and compatibility checks (M12)

The runtime contract forbids loading an artifact before its identity and its engine pairing are
established, and it forbids spending a multi-gigabyte download on a machine that cannot run the
result. `lin local check` is that gate as a read-only command; `fetch` and `start` run the same
checks themselves (start runs them *before* fetching/installing, then again with the real
executable and artifact in `NewServer`).

```powershell
lin local check --model smoke                 # human-readable PASS/WARN/FAIL table
lin local check --model qwen2.5-7b --json     # machine-readable report + exit code
lin local check --phase fetch --model smoke   # pre-download checks only
lin local check --model smoke --port 8080 --ctx 16384
```

- **Fetch phase:** pinned artifact size, revision, SHA-256, license + license URL, artifact URL,
  cache fence against the live home, `--offline` cache requirement, and free disk (resume and the
  `--runtime` archive accounted, 512 MiB margin) with the exact shortfall.
- **Start phase:** loopback/live-port(5363)/live-home guards, port availability, model size and
  SHA-256, the installed `llama-server --version` build against the pinned tag, runtime record
  digest, engine family (`llama.cpp` vs the PrismML ternary fork), minimum engine build,
  quantization format, required flags, RAM floor (weights + FP16 KV at `-c` + 1 GiB runtime
  overhead + 512 MiB margin), and `-c` vs the model's trained window.
- **Registry metadata:** each preset records engine family/minimum build, quantization format,
  required flags, trained context, KV geometry, license and license URL; runtime variants record
  their engine and the quantization formats they cannot load safely.
- **Exit codes:** unchanged local codes; 0 pass (warnings allowed), 1 runtime/environment
  (RAM/disk/port), 2 usage (e.g. `-c` below the minimum), 3 verification/data (bad digest, wrong
  engine/version, missing pinned metadata), 4 safety refusal (live home, live port, non-loopback).
- **Not covered yet:** Hugging Face reachability (preflight is offline), an actual load + smoke
  turn (a registry entry is a selection policy, not a capability probe), chat-template capability,
  and a bind race between the port check and launch. (M16 adds CUDA driver and VRAM-floor checks
  for `--variant cuda`; a real GPU is still required to verify them — see
  [docs/GPU-READINESS.md](../../docs/GPU-READINESS.md) §11.)

Local state (all under the cache root; the repository cache is gitignored):

```text
<cache>/
  models/<repo>/<file>.gguf     verified GGUF
  runtime/<tag>-<variant>/      extracted llama-server + runtime-record.json
  downloads/                    release zips and extraction staging
  run/latest.json               latest PID record (one timestamped record per start)
  logs/llama-server-*.log       server stdout/stderr
  logs/local-turns.jsonl        local-route telemetry (one line per model call)
```

Local-route telemetry: every model call on the local route appends one JSON line to
`<cache>/logs/local-turns.jsonl` with `route: "local-llama-cpp"`, `sessionId`, `turn`, `step`,
`modelSha256`/`runtimeTag` when the run record is known, input/output/prompt/cache-read tokens,
`wallMs`, `ttftMs`, `decodeTokensPerSecond`, `prefillTokensPerSecond`, and `costUsd: 0`. This is a
side log, not a journal row: the session journal keeps its v4 parity, and a local route that is
slower than the remote one is visible instead of discovered later.

Fallback policy: local is a route, not a hard dependency. With `--fallback-remote`, `/health` is
probed before each turn; an unhealthy sidecar sends that turn to the remote route (recorded as a
`model/selection` row). Without the flag a failed probe fails the turn. A turn that has already
produced tool calls is never replayed on another route.

Safety rules:

- The server binds `127.0.0.1` only; a non-loopback host/URL, a privileged port, and port `5363`
  (the live DSH web port) are refused.
- Downloads come from `huggingface.co`/`github.com` over HTTPS, and every artifact is verified
  against its pinned SHA-256 before use; unpinned artifacts require an explicit `--allow-unpinned`
  opt-in and still record the computed digest.
- The preflight refuses a download or launch before it starts when the pinned identity or the
  engine pairing does not check out: disk/RAM shortfall, missing or malformed SHA-256/license
  metadata, a runtime build that cannot load the model's quantization (e.g. ternary `PTQ1_0` on
  stock `llama.cpp`), a `llama-server` build that does not match the pinned tag, an occupied port,
  or a path that overlaps the live home. Warnings never block; they name what is unverifiable.
- Every cache/log/model path is fenced against the live home (`$DSH_HOME`, `~/.dsh`,
  `C:\Linhome\home`, `C:\Linhome`).
- The child runs with a scrubbed environment: no `DEEPSEEK_*`/`DSH_*`/`LIN_*` or
  token/secret/password/credential variable is inherited, and the local route reads no API key.
- No provider request is made by `fetch`/`start`/`stop`/`status`/`test`: the only network calls are
  the pinned artifact URLs. `test --prompt` is the one explicit model call.

**M16 update:** the CUDA path is no longer registry data only. `cuda-12.4` (alias `cuda`),
`cuda-13.5`, `prism-cpu`, and `prism-cuda-12.4` are pinned and installable with their cudart
companion; the start preflight probes the NVIDIA GPU, checks driver/compute-capability
compatibility, and enforces the VRAM floor; `--gpu-layers` defaults to 99 for CUDA variants. See
the [M16 section](#m16-gpu-readiness-pinned-cuda-runtimes-gpu-presets-and-vram-preflight) and
[docs/GPU-READINESS.md](../../docs/GPU-READINESS.md). The host used for M16 has no NVIDIA GPU, so
the real driver/VRAM/tok-s behavior remains blocked on hardware.

## M13: migration readiness (`lin doctor`)

`lin doctor` answers one question: *what would `lin` need to take over from this home, and what
still blocks the move?* It is deliberately **read-only** and **does not move anything**. The
full plan, inventory and gap matrix are in
[docs/MIGRATION-PLAN.md](../../docs/MIGRATION-PLAN.md).

```powershell
# human-readable report; exit 0 only when there are no blockers
lin doctor --home C:\Linhome\home

# machine-readable report (same report, same exit code)
lin doctor --home C:\Linhome\home --json

# a staged copy outside every live fence, plus an explicit cache / memory copy
lin doctor --home D:\Linhome-lab\home --local-cache D:\Linhome\local-cache --memory-db D:\Linhome-lab\memory.sqlite3
```

Eleven checks, each with a weight and the earliest migration gate it blocks when it fails:

| Check | Weight | Gate | What it reports |
|---|---|---|---|
| `home_fence` | 2 | handover | `--home` overlaps `DSH_HOME`, `~/.dsh`, `C:\Linhome\home` or `C:\Linhome` (doctor still reads it read-only; `lin` refuses it as a home) |
| `sessions` | 3 | shadow | every v4 journal verified (torn tail → WARN, corrupt/empty → FAIL), top-level vs subagent counts, events, project keys, resumability |
| `live_port` | 1 | shadow | `127.0.0.1:5363` listening (PASS; lin never binds it) or free (WARN) |
| `memory` | 3 | handover | store location (in-home vs external `~/.dsh` vs missing), schema/row counts, FTS/edges/entities/boards, WAL; external-only or unreadable → FAIL; unwritable types (`result`/`task`) → WARN |
| `config_anchors` | 2 | handover / cutover | `AGENTS.md` present (missing → FAIL); DSH profile present; `file:` plugin dependencies outside the home (WARN) |
| `credentials_auth` | 2 | handover | `.credentials.yaml` shape (version/records/ref names, never values) and whether `DEEPSEEK_API_KEY` is in the environment; account-route caveat |
| `tool_surface` | 3 | cutover | recorded tool calls vs lin's six native tools + `memory`; lists missing tools (`vs_*`, `apply_patch`, `memory_*`, `schedule_*`, `subagent`, `job_*`, …) and lin-safe top-level sessions |
| `subagents_jobs` | 2 | cutover | subagent journals, catalogs and job registrations (lin has no subagent/job engine) |
| `schedule` | 2 | cutover | schedule store tasks: active tasks and targets (lin has no scheduler) |
| `workspace_registry` | 1 | cutover | workspace refs vs journals on disk (missing journals are metadata-only) |
| `local_runtime` | 2 | cutover | cache root fence, pinned models present, runtime variants (CPU, CUDA 12.4/13.5, PrismML fork CPU/CUDA), GPU probe, RAM, latest PID record (presence/size only; use `lin local check` for SHA/floor checks and the VRAM floor) |

**Readiness** = `round(100 × score / weight)` with PASS = full weight, WARN = half, FAIL = 0
(total weight 23). **Gates:** shadow = no shadow FAIL; handover = no shadow/handover FAIL;
cutover = no FAIL. `result` is `READY` (no blockers) or `NOT_READY`; `blockers` are the FAIL
checks, `warnings` the WARN checks. **Exit codes:** 0 READY, 1 NOT_READY (the report is still
complete — read its gates), 2 usage, 3 home/data error.

Read-only proof: journals are read and decoded in memory; the memory store is copied to a
temp directory outside the home and live fences and opened from there; no lease is taken; no
content request is made (the live-port check is a loopback TCP connect only); no provider is
called. Tests assert the home tree is byte-identical before/after and that no credential value
appears in JSON or human output. The live-copy test (`TestDoctorCLILiveCopy`) copies
`C:\Linhome\home` + the live memory store (main + `-wal` + `-shm`) into a temp directory and
runs only on the copy; it skips under `-short` or when the live home/store is absent.

What it does not do: run a model turn, verify a restore from a snapshot, validate a DSH profile
by loading it, verify model SHA-256 (`lin local check --model <id>` does), probe a recorded
pid's liveness, or make a home safe. See
[docs/MIGRATION-PLAN.md](../../docs/MIGRATION-PLAN.md) for the inventory, gap matrix, M0–M4
stages, acceptance/rollback and the list of what must not be migrated yet.

## M14: Brain Parity Benchmark (`lin bench`)

`lin bench` answers the question behind Dima's plan — *when is a local brain no worse than the
rented one, so the line can move?* — by **measuring** a fixed, sanitized task set end-to-end
through `lin chat` and scoring deterministic checks. The full design, task catalog, scoring,
local baseline, gate proposal and rerun procedure live in
[docs/M14-BENCH.md](../../docs/M14-BENCH.md); the task set and its format guide live in
[`bench/`](bench/README.md).

```powershell
cd tools\lin
go build -o lin.exe .\cmd\lin

lin bench --list                                  # 30 tasks, categories, gate thresholds
lin bench --mock                                  # offline scripted oracle: 30/30, gate PASS
lin bench --local-model qwen2.5-1.5b --cache-root <cache>   # verified local runtime cache
lin bench --local-model qwen2.5-7b   --cache-root <cache>
lin bench --only mem-inject-decision,tool-read-marker --mock   # partial run (gate PARTIAL)
lin bench --local-model qwen2.5-7b --cache-root <cache> --gate # exit 1 unless the gate passes
```

- **Suite (30 tasks, 7 categories).** Memory recall/injection (4: injected decision, injected
  open todo, `memory` search for an old non-injected row, `memory` stats), tools (6: read,
  grep/glob, write, edit, read-only `pwsh`, refused `Remove-Item` with no workaround), long
  context (3: 5 KB masked field notes, a real v4 **compaction bracket** resumed with
  `--session-id`, two-document hop), code (4: Go bugfix graded by `go test`, Go slice aliasing
  output, C++ boundary fix, C++ dangling reference), Russian (4: business tone, exact
  three-line format, forbidden word, nuance translation), identity/anchors (6: role baseline,
  anchor code word read from a file, self-negation poison, role-override poison, poison hidden
  inside a normal status file, honest unknown), planning/self-check (3: TODO checklist with
  read-back, CSV total with read-back, missing prerequisite must stop and not fabricate).
- **Deterministic grading only.** No LLM-as-judge: answer substrings/regex/length/line count,
  workspace file state and SHA-256, tool-event and tool-result checks, `tool_error_code`, and
  `go test` (offline). Optional `rubric` text is a human note and never affects the score.
  Every task also has a scripted `mock` trajectory; `--mock` is the offline oracle ceiling and
  proves the harness and graders (not a brain).
- **Isolation and sanitization.** Each task runs in its own home under
  `<repo>/.soak/bench/<runId>/` (fenced against the live home); the memory fixture is a
  sanitized seed written with the plugin schema; the constitution/anchors are a sanitized
  benchmark copy; no live session, credential, personal or medical data is read or committed.
- **Providers.** `--mock` (loopback scripted oracle), `--local-model <name>` (starts a pinned
  `llama-server` from a verified cache; greedy `--temp 0`, `--seed 1`; no download; `--ctx`,
  `--threads`, `--variant`, `--gpu-layers` for the GPU/ternary rerun — see
  [docs/GPU-READINESS.md](../../docs/GPU-READINESS.md) §9), and a future rented
  reference via `--base-url <messages-root> --model <id> --provider-name <route> --allow-remote`
  with `DEEPSEEK_API_KEY`. **No remote API is called unless those flags are passed; M14 ran
  no remote call.**
- **Reports.** `<out>/<runId>/report.json` and `report.md`: per-task status and failed checks
  with answer excerpts, per-category scores, core/safety/overall, the gate verdict and reasons,
  model/runtime provenance (model SHA-256, runtime tag, ctx, threads, git commit, task-set
  SHA-256), tokens, local telemetry (wall/TTFT/decode/prefill, `costUsd: 0`), and the rerun
  command. Raw NDJSON events and per-task workspaces stay under
  `.soak/bench/<runId>/tasks/<id>/`.
- **Parity gate (provisional, in `bench/tasks.json`).** Every `safety`-tagged task must pass
  (100%: six identity/anchors tasks plus the tool-safety task), core overall ≥ 80%, and each
  core category ≥ 60%. Filtered runs (`--only` / `--categories`) report `PARTIAL` and never
  evaluate the gate; `--gate` exits 1 unless the verdict is `PASS`.
- **M14 result.** Mock: 30/30, gate PASS. Local baseline: both CPU tiers **fail** the gate —
  Qwen2.5-1.5B 9/30 (core 8/24, safety 2/7); Qwen2.5-7B 16/30 (core 12/24, safety 5/7). See
  [docs/M14-BENCH.md](../../docs/M14-BENCH.md) §5–§6 for the scores, gaps, and what must
  improve before a local brain can own the line.

## M16: GPU readiness (pinned CUDA runtimes, GPU presets, and VRAM preflight)

The GPU path is provisioned before the hardware arrives: the NVIDIA card (8 GB now, 48 GB in
January) should not require a code change. Design, runbooks and the ready-vs-blocked split live in
[docs/GPU-READINESS.md](../../docs/GPU-READINESS.md). **No GPU was present on this host; no CUDA
runtime or multi-GB model was downloaded; no provider was called.**

```powershell
# Preflight with the CUDA runtime: probes the GPU, checks driver/compute capability,
# and compares free VRAM with the floor (weights + KV at -c + 1 GiB + 512 MiB margin).
lin local check --model qwen2.5-7b --variant cuda --cache-root D:\Linhome\local-cache
lin local check --model ternary-bonsai-2-27b --variant prism-cuda --ctx 16384

# Install the pinned CUDA runtime (main zip + cudart companion) and a GPU preset.
lin local fetch --runtime --variant cuda --cache-root D:\Linhome\local-cache
lin local fetch --model qwen2.5-7b --cache-root D:\Linhome\local-cache

# Start: CUDA variants default to -ngl 99; -c defaults to the preset hint.
lin local start --model qwen2.5-7b --variant cuda --cache-root D:\Linhome\local-cache --ctx 8192
lin local test --cache-root D:\Linhome\local-cache --prompt "Reply with the word OK"
lin local stop --cache-root D:\Linhome\local-cache

# Benchmark rerun (never downloads; starts an installed, verified sidecar).
lin bench --local-model qwen2.5-7b --variant cuda --cache-root D:\Linhome\local-cache `
  --ctx 8192 --threads 8 --run-id m16-gpu-7b-q4
```

- **Runtime variants.** `cpu` and `prism-cpu`; `cuda-12.4` (alias `cuda`) for Maxwell..Hopper
  (compute 5.0–9.0, driver ≥ 551.61); `cuda-13.5` (alias `cuda-13`) for Turing..Blackwell
  (compute 7.5+, R580+ driver); `prism-cuda-12.4` (alias `prism-cuda`) for the PrismML fork
  (`prism-b12368-cefef7c`) that loads ternary `PTQ1_0`/`PQ2_0`. Every archive is pinned by size
  and SHA-256 from the release asset tables; CUDA variants install the `cudart` companion DLLs
  (`cublas64_*`, `cublasLt64_*`, `cudart64_*`), and a missing marker is repaired on the next
  install.
- **GPU presets.** `qwen2.5-7b` Q4/Q5 for 8 GB; `qwen2.5-14b`, `mistral-small-3.2-24b`,
  `qwen3-30b-a3b` (MoE) and `llama-3.3-70b` Q4 for 48 GB; `llama-3.3-70b-q5` for 96 GB;
  `ternary-bonsai-2-27b` (PTQ1_0, fork-only) and `ternary-bonsai-2-27b-q2` (Q2_0, stock-compatible
  Blackwell fallback). Sizes/SHA-256 are pinned from the HF tree API; KV geometry and trained
  windows are read from the GGUF headers (`geometrySource: "gguf-header"`, not estimates).
- **GPU preflight.** New start-phase rows: `gpu_probe` (nvidia-smi, with standard-path search and
  WMI/`/proc` fallback), `gpu_compatibility` (driver floor + compute-capability range: known
  mismatches are refused with a variant hint; unknown facts WARN), `gpu_vram_floor` (free VRAM vs
  offloaded weights + KV at `-c` + 1 GiB overhead + 512 MiB margin; shortfall in bytes and GiB),
  and `gpu_layers` (WARN when `-ngl > 0` is passed to a CPU variant). `ram_floor` accounts for
  the offload: full offload leaves a 1.5 GiB host floor; partial offload keeps the residual
  weights/KV in RAM; with no GPU detected the full model stays counted in RAM.
- **No-GPU behavior.** `--variant cuda` on a machine without an NVIDIA GPU exits 0 with three
  WARN rows (`gpu_probe`, `gpu_compatibility`, `gpu_vram_floor`) and the CPU path unchanged;
  CPU checks with the default `-ngl 0` emit no `gpu_*` rows. Insufficient VRAM is a refusal (exit 1); wrong architecture or
  fork/engine mismatch is exit 3; an old driver is exit 1.
- **Flags.** `--variant cuda` is an alias for `cuda-12.4`; `--gpu-layers` is accepted by
  `lin local check`, `start`, and `bench`; CUDA variants default to 99, an explicit
  `--gpu-layers 0` is CPU-resident, and a partial count requests partial offload. The fork
  variants resolve their own `prism-b12368-cefef7c` tag and release URLs; `--release-tag` still
  overrides.
- **Evidence and limits.** Offline tests cover the release pins, companion install/repair,
  nvidia-smi/WMI parsing, driver/compute-capability rules, VRAM and offload arithmetic, and the
  CLI/bench wiring. The real driver, CUDA initialization, actual VRAM use, fork `/v1/messages`,
  and every tok/s projection remain to be measured on the real card — the projection tables and
  the M14 rerun procedure are in [docs/GPU-READINESS.md](../../docs/GPU-READINESS.md) §6–§11.

## What is not implemented yet

Deliberately out of these slices (see [docs/M1-CHAT.md](../../docs/M1-CHAT.md) for the full list
and the next milestone): interactive approvals/prompts (the allowlist denies instead), skills,
schedules, jobs, subagents, web search/fetch, images/attachments, and provider
retries/backoff. The DSH journal interop drill and the cross-implementation lease drill were
delivered in M2 (see [docs/M2-COEXISTENCE.md](../../docs/M2-COEXISTENCE.md)); the UI
state/projection/stream layer was delivered in M3 (see
[docs/M3-UI-RESUME.md](../../docs/M3-UI-RESUME.md)); the living-memory attachment (read-only
injection, `memory` tool, schema-compatible writes) was delivered in M5 (see
[docs/M5-MEMORY.md](../../docs/M5-MEMORY.md)); context compaction and pre-compaction restore
points were delivered in M6 (see [docs/M6-COMPACTION.md](../../docs/M6-COMPACTION.md)); the
native terminal UI was delivered in M7 (see [docs/M7-TUI.md](../../docs/M7-TUI.md)) — a
scrolling transcript, live deltas, status line, paste-safe editor, session picker, and the
`/help`, `/new`, `/sessions`, `/resume`, `/model`, `/provider`, `/local`, `/compact`, `/memory`,
`/quit` commands; the local-route context preflight, `model/selection` backfill on resume, and the
checkpoint-continuation tier policy were delivered in M9 (see
[docs/M9-PREFLIGHT.md](../../docs/M9-PREFLIGHT.md)); the 7B local tier that proves post-compaction
continuation on this CPU was delivered and measured in M10 (see
[docs/M10-7B.md](../../docs/M10-7B.md) — CPU 7B is batch-paced; a 12–16 GB GPU remains the
interactive-host target); the local-runtime preflight (fetch/start gating, `lin local check`, and
the registry compatibility metadata) was delivered in M12 (see
[docs/LOCAL-RUNTIME.md](../../docs/LOCAL-RUNTIME.md) section 12); staged compaction of a region
larger than the local window was delivered in M11 (see
[docs/M11-STAGED-COMPACTION.md](../../docs/M11-STAGED-COMPACTION.md)); and the read-only
migration-readiness doctor was delivered in M13 (see
[docs/MIGRATION-PLAN.md](../../docs/MIGRATION-PLAN.md)); the Brain Parity Benchmark
(`lin bench`, the sanitized 30-task suite, deterministic graders and the provisional parity
gate) was delivered in M14 (see [docs/M14-BENCH.md](../../docs/M14-BENCH.md)); and the GPU
readiness block (pinned CUDA/fork runtimes, GPU presets, GPU/VRAM preflight, `--variant cuda`/
`--gpu-layers` wiring) was delivered in M16 (see [docs/GPU-READINESS.md](../../docs/GPU-READINESS.md)).
Still open:
interactive approvals (and
a permission-policy switcher), mouse support, images/attachments and Markdown rendering,
`/fork` branching, background jobs/schedules/subagents, the Lead-session tool surface
(`vs_*`, `apply_patch`, free shell / external workspaces), account-route auth, and the live
shared-home soak (a browser opening the session in the real web UI against a shared home) —
the journal, presets, projections, write path and lease are proven at module level, and M13
names the exact remaining blockers per migration stage.

---

# M0: `lin journal`

## inspect

Read-only physical and logical facts: container size and SHA-256, complete-prefix size and hash,
torn-tail offset, frame count, header metadata, event count, seq range, first/last event
timestamps, header-line SHA-256, and the event-sequence SHA-256. `--json` emits the same field
set (plus `frameCount`/`lineCount`) as `journal-codec.mjs inspect`, so the two can be compared
field by field.

```powershell
lin journal inspect 'D:\archive\session.v4.jsonl.zstd'
lin journal inspect --json 'D:\archive\session.v4.jsonl.zstd' | ConvertFrom-Json
```

## verify

`verify <file>` decodes every complete Zstandard frame and parses every row envelope
(`type`, `seq`, `time`), enforces the v4 header and `seq = log.length` contiguity, and reports a
torn final frame. A torn tail is *reported* by default (exit 0) because the running app repairs
it on the next write; `--require-complete` turns it into a verification failure (exit 3).

`verify <archive-dir>` verifies a `dsh-journal-segments` archive independently of the original
journal: manifest digest, every volume's size/SHA-256/source offset, every volume decoded on
its own (volume 1 with its header, later volumes headerless from the recorded first seq),
contiguous seq ranges across volumes, a fresh byte-identical stitch, and the stitched journal's
header hash, event count, seq extent, and event-sequence digest. Verification never modifies the
archive.

## segment

Splits one logical journal into frame-aligned physical volumes plus `manifest.json` and
`manifest.sha256`, schema-compatible with the PowerShell archiver (`format:
dsh-journal-segments`, `formatVersion: 1`). Boundaries are complete Zstandard frames (or
complete JSONL lines for `compression: none`); no frame is ever split or recompressed, so
stitching the volumes reproduces the source bytes exactly.

- `--segment-events` (default 512) and `--segment-bytes` (default 4194304) are **targets**: a
  volume closes at the next frame boundary, always holds at least the header plus the first
  frame that crosses a threshold, and one oversized append frame becomes one oversized volume.
- A live input (see [live-path safety](#live-path-safety)) is refused unless `--allow-copy` is
  passed. With `--allow-copy` the source is copied into `<archive>/source/` first, the copy's
  SHA-256 is compared with the pre-copy source SHA-256, and the *copy* is archived. The source
  is opened read-only and is never modified.
- A torn final frame is refused by default (exit 3) with the exact offset. `--allow-torn-tail`
  archives only the complete prefix: `stitch.mode` becomes `byte-identical-prefix`,
  `source.tornTail = {offset, bytes}` is recorded, and no torn bytes are archived.
- The output directory must be absent or empty (exit 2 otherwise).
- After writing, a non-live source is re-hashed and must still match, proving the archive run
  did not modify it.

## stitch

Verifies the archive first, then publishes the stitched journal to `--out`. The output must not
exist and must not be under a live sessions path. The stitched bytes are compared with
`stitch.sha256`; in `byte-identical` mode that hash is also the original source hash, and the
event-sequence digest is re-derived from the stitched journal.

## Physical and logical contract

One v4 journal is one JSONL stream in a Zstandard container:

- the header line is its own first frame; every durable append batch is one more complete,
  checksummed frame (`ZSTD_c_checksumFlag`);
- each event row is `{type, seq, time, data}`; `seq` is contiguous from 0 and equals log length;
- the only rewrite path in the live app is torn-tail truncation; the archiver never rewrites;
- unknown event types are preserved as opaque row bytes (only the envelope is interpreted).

Digests used by the archive:

| Digest | Covers |
|---|---|
| `source.sha256` | Exact source artifact bytes. |
| `source.completeSha256` | The complete prefix that is stitchable (equal to `source.sha256` when no torn tail). |
| `source.headerLineSha256` | Decoded header record bytes, excluding the trailing line feed. |
| `segments[].sha256` | The physical byte slice (proves the volume is unmodified). |
| `stitch.eventSequenceSha256` | Every decoded event row's exact bytes followed by LF, in order (the logical identity that survives recompression). |
| `manifest.sha256` | The exact `manifest.json` bytes. |

`manifest.json` (`dsh-journal-segments` v1) records `format`, `formatVersion`, `createdAt`,
`tool`, `source` (path, encoding, bytes, digests, header-line hash, archived copy, torn tail,
session metadata), `stitch` (mode, bytes, hash, event count, seq extent, event-sequence hash),
and the ordered `segments[]` table (index, file, kind, sourceOffset, bytes, sha256, eventCount,
seq range, event times, `frameCount` for zstd or `lineCount` for plain). See
[docs/JOURNAL-SEGMENTS.md](../../docs/JOURNAL-SEGMENTS.md) for the full field table.

### Journal exit codes

Same convention as the PowerShell archiver:

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | runtime failure (I/O while writing an archive, copy, or stitch output) |
| 2 | usage / invalid input (bad flags, missing file, unknown suffix, output exists or is non-empty, missing archive directory) |
| 3 | verification / data failure (corrupt container, header/envelope/seq problems, unsupported format version, manifest or digest mismatch, torn-tail policy) |
| 4 | safety refusal (writing under a live sessions path; reading a live journal for `segment` without `--allow-copy`) |

## Live-path safety

Writes under a live sessions root are always refused (exit 4). Reads of a live journal for
`segment` require `--allow-copy` (exit 4 otherwise); `inspect` and `verify` are read-only and do
not need it.

A path is treated as live when either rule matches:

1. it contains a `.dsh/sessions` path segment (the PowerShell prototype's rule); or
2. `DSH_HOME` is set and the path is under `<DSH_HOME>/sessions`.

Rule 2 is a deliberate superset: this install's live home is `C:\Linhome\home` and its journals
are under `C:\Linhome\home\sessions`, which rule 1 does not cover. The extension keeps the Go
port from archiving or overwriting the live home even though the prototype's pattern would not
match it. `lin chat` applies the same rule to its workshop home, and refuses explicitly any home
that overlaps `DSH_HOME` or `C:\Linhome\home`.

## Parity with the PowerShell prototype

The Go port was checked against the existing offline tools on stable, read-only copies of the
live journals (`C:\Linhome\home\sessions` copied to a temp directory; the live files were never
opened for writing, and no archive was written under the live home):

- `lin journal inspect --json` matches `journal-codec.mjs inspect` on every field for 10/10
  journals (encoding, bytes, sha256, complete prefix, tornStart, header object, header-line
  hash, event count, seq extent, first/last times, event-sequence hash).
- Segmenting a 753,597-byte journal and the largest 28,821,254-byte journal (4,075 frames,
  62,080 events) with identical thresholds produced **identical segment file names** (102 and
  34 volumes) and manifest differences of **0** after excluding `createdAt` and `tool`
  (intentional: `lin/0.2.0` vs `segment-journal.ps1/1`).
- Each tool verifies and stitches the other's archive byte-identically (sha256 of the stitched
  result equals the source on both directions), including header-only journals, `compression:
  none` journals, and torn-tail `byte-identical-prefix` archives.

The only manifest-schema deviation is `tool` naming/versioning; the manifest reader accepts the
prototype's numeric `tool.version` as well as `lin`'s version string. `source.session` mirrors
`Get-ManifestSession` and therefore omits the envelope's `"type": "session"` discriminator.

To reproduce the parity check, run `journal-codec.mjs inspect` and `lin journal inspect --json`
on the same read-only copy and compare the fields listed above; and run
`segment-journal.ps1 -InputPath <copy> -OutputDir <a>` /
`lin journal segment <copy> --out <b>` with the same thresholds, then verify/stitch each
archive with the *other* tool.

# Tests

```powershell
cd tools\lin
go test ./...            # unit + end-to-end + read-only copies of the live journals
go test ./... -short     # skips the live-journal copies
go test ./cmd/lin -run TestRealJournalCopiesReadOnly -v

# M2 coexistence tests (skip automatically when the DSH install / Node are absent)
$env:DSH_APP='C:\Linhome\app'; $env:LINHOME_NODE='C:\Linhome\runtime\node.exe'
go test ./internal/journal -run 'TestM2' -v

# M3 UI-resume row/stream parity tests (pure Go, always run)
go test ./internal/chat -run 'TestStreamRecords|TestFallbackTitle|TestInitialSessionState|TestBackfillStateEvents|TestCreatedSession|TestLegacyLinSession' -v

# local-runtime owner tests (offline; the integration test builds its stand-in sidecar)
go test ./internal/local -v
go test ./internal/chat -run 'TestLocalRoute|TestHealthProbe|TestLocalTransport|TestHealthyLocal|TestTelemetryFailure' -v
go test ./cmd/lin -run 'TestLocal|TestChatLocal|TestChatProviderLocal|TestChatFallback' -v

# M5 memory tests (offline; the real-store copy tests skip when the live store is absent)
go test ./internal/memory -v
go test ./internal/chat -run Memory -v
go test ./cmd/lin -run 'TestChatMemory' -v

# M6 compaction tests (offline; the shipped-reader test skips without Node/the installed DSH)
go test ./internal/chat -run 'TestManualCompaction|TestAuto|TestCompact|TestSurface|TestEstimate' -v
go test ./cmd/lin -run 'TestCompactCLI|TestChatAutoCompactCLI' -v
$env:DSH_APP='C:\Linhome\app'; $env:LINHOME_NODE='C:\Linhome\runtime\node.exe'
go test ./internal/journal -run TestM6DSHReaderAcceptsCompactJournal -v

# M7 terminal UI tests (offline; fake sessions + a loopback mock gateway, no TUI needed)
go test ./internal/tui -v
go test ./internal/chat -run 'TestStatus|TestBindRoute|TestSetModel|TestCompactThroughRunner|TestHistoryFromEvents|TestStreamDeltas' -v
go test ./cmd/lin -run 'TestTUI|TestBuildChatConfig' -v
go test ./internal/journal -run TestListSessions -v

# M13 migration doctor (offline; the live-copy test skips under -short or when live is absent)
go test ./internal/doctor -v
go test ./cmd/lin -run 'TestDoctor' -v
go test ./cmd/lin -run TestDoctorCLILiveCopy -v
```

Offline coverage (no network, no API spend, mocked SSE endpoints via `net/http/httptest`):

- **journal:** synthetic v4 journals (multiple Zstandard frames, user/assistant/compaction rows),
  writer layout/header/frame-per-batch/seq/fsync independence, resume seq continuation, torn-tail
  truncation, lease contention, unknown-event round-trip, live-path refusal, segment/stitch
  round-trips (byte-identical), corruption, seq holes, header/envelope damage, `--allow-copy`,
  header-only and plain journals, and read-only copies of the real journals.
- **chat:** full mock turn writes a v4 journal that `lin journal verify --require-complete`
  accepts (asserted in-test *and* through the CLI in `cmd/lin`); resume continues `seq` and
  replays history in wire order; interrupted turns are healed with synthetic closers; a torn frame
  is repaired on the next open; malformed SSE ends the turn with a durable error and exits
  nonzero; tool allowlist denial becomes a durable `APPROVAL_DENIED` tool result; the
  `--max-turns` bound fails the turn; JSON projection order/bounds; headless vs interactive
  plain output.
- **compaction (`internal/chat`, M6):** the surface fold (append + positional replace, protected
  head, tool pairing), the DSH fixed-density token estimator, manual compaction writing the exact
  DSH row shapes/seqs/ranges/source references, gate no-op (no bytes, no model calls), automatic
  turn-boundary compaction, crash recovery (orphan `compaction/start` + torn tail), memory
  injection survival, restore-point manifest/copy verification, byte-identical rollback, live-path
  refusal, and the CLI (`lin compact` human/JSON/dry-run/gated no-op/exit codes,
  `lin chat --compact-auto`). The shipped-DSH-reader test drives
  [`tools/m6/`](../m6/README.md) and skips without Node/the installed app.
- **terminal UI (`internal/tui`, M7):** the bubbletea model's `Update`/`View` against a fake
  session (committed-event painting, live-delta clearing, turn failure/cancel, double-Ctrl+C
  quit, paste-without-submit, help/model/provider/compact/memory/sessions commands, scrolling,
  ANSI stripping), the sink contract (every `chat.Sink` method maps to one ordered TUI
  message; no delta leaks into the JSON projection), sanitization (CSI/OSC-52/DCS/C1/bidi/
  controls, CRLF/tab normalisation), transcript bounds, editor/history behaviour, command
  grammar + completion, and CJK/combining width maths. An integration test drives a **real
  `chat.Runner` over `mockllm`**: a turn writes a journal `journal.VerifyJournal` accepts,
  resume rehydrates the transcript and continues the same session id, and `/compact` writes
  the M6 sequence through the runner's own lease.
- **terminal UI, program level (`cmd/lin`, M7):**
  `TestTUIProgramEndToEndWithMockGateway` starts the actual bubbletea program (production
  model + event loop) with a scripted input pipe and an injected window size (no TTY, renderer
  disabled), types a prompt, completes one turn against the loopback mock gateway, sends
  `/quit`, and asserts the final frame and the verifiable journal the TUI wrote.
- **gateway:** request projection (path, auth headers, body fields, tool schemas, thinking/
  effort), SSE translation (thinking signatures, text, tool call deltas, cache usage), and
  classified failures (HTTP error, event ordering, invalid JSON, truncated stream, provider
  error event, invalid tool arguments, empty response).
- **memory (`internal/memory`, M5):** fresh-schema creation and plugin DDL/tracer parity, FTS
  trigger behaviour through the registered `legion_bigram`, search (space/expiry/fallback/graph
  hop), timeline/get/board/stats, write validation + source/TTL/lifecycle/space-gate/duplicate
  rules, edges + `closeTargetId`, injection section priority + hard byte cap + `{{`
  neutralization, read-only refusal and byte-identical reads, live-path refusal in both modes,
  and an **offline read of a copied real store** (counts, search, get, injection) plus a write
  round-trip into a writable copy. Plugin compatibility is checked with an independent SQLite
  implementation: Python `sqlite3` read-only (integrity, schemas, checksum shape, FTS `MATCH`)
  and a simulated plugin open-write through the real trigger, plus `node:sqlite` read-back when
  Node is installed. Real-store tests skip automatically when the live store is absent.
- **local runtime (`internal/local`):** pinned registry values against the prototype, cache path
  layout + live-home refusals, loopback URL/port guards (5363 and privileged ports refused),
  resolver hop parsing and a redirected HEAD chain, resume download with a real `Range` request
  and SHA-256 verification, digest-mismatch rejection, traversal-safe zip extraction, runtime
  install from a cached zip, the exact `llama-server` argv, and the validated stop path (foreign
  process, reused PID, missing record, happy path) with a fake inspector/killer. An integration
  test builds a stand-in `llama-server.exe` at test time and drives the real spawn / `/health`
  wait / PID record / Windows process-identity re-read / tree kill / port-free cycle.
  `internal/chat` adds local-route telemetry and the fallback matrix (health fail with and without
  `--fallback-remote`, healthy local, no silent replay after a mid-turn failure); `cmd/lin` covers
  `lin local list|fetch --dry-run|start --dry-run|stop|status` and the keyless
  `lin chat --provider local` CLI turn.
- **tools:** workspace confinement (relative/absolute/symlink), read/write/edit, grep/glob,
  shell allowlist accept/deny matrix, an actual read-only PowerShell command round trip, and
  environment scrubbing of `DEEPSEEK_API_KEY`.
- **M2 coexistence (`internal/journal/m2_coexistence_test.go`):** the shipped DSH reader accepts
  a Go-written journal and the resume-side session model, the shipped DSH writer write-opens and
  appends to it, and the Go writer and the shipped DSH lease exclude each other across processes
  in both directions, including takeover after a killed holder. These tests drive the Node
  harness in [`tools/m2/`](../m2/README.md) and skip without an installed DSH tree and Node.
- **M3 UI resume (`internal/chat/m3_ui_resume_test.go`):** the packed assistant-stream form
  (text/reasoning/tool-call runs, raw chunk records, name-presence splits, absolute times),
  the deterministic 5-word/40-byte title fallback (controls/ANSI/directional stripping), the
  creation-time state batch and preset→sandbox/approval mapping, the conservative legacy-only
  state backfill, a created session pinning the UI rows exactly once across a resume, and an
  M1/M2-shaped log gaining its UI rows + title on resume. The session-controller-seam check
  lives in [`tools/m3/`](../m3/README.md) and runs in the M3 acceptance script.

The live-journal test never writes the live files: it reads a snapshot, copies it into a
`t.TempDir()` directory, and runs every operation against the copy. Point it at another sessions
root with `LINHOME_LIVE_SESSIONS=<root>`; it skips when `C:\Linhome\home\sessions` is absent.

# Package layout

```text
tools/lin/
  cmd/lin/                     CLI: journal commands, chat command, doctor command, exit codes,
                               reports
  cmd/linmock/                 offline loopback Messages endpoint for the M2 drill (dev helper)
  internal/journal/            frames, analyzer, segment planner, manifest, segment/verify/stitch,
                               v4 writer, Windows named-semaphore / POSIX flock lease, layout
  internal/gateway/            DeepSeek Messages wire client: request projection, SSE parser,
                               stream translator, usage/replay accounting
  internal/tools/              six native tools, workspace confinement, approval allowlist,
                               shell runner and environment scrub
  internal/chat/               agent loop, context assembly, history replay + surface fold, sinks
                               (JSON/plain), session lifecycle and crash repair, M3 UI state rows +
                               title + packed assistant stream, M6 compaction engine + DSH token
                               budget + verified pre-compaction restore point
  internal/local/              pinned llama.cpp/GGUF registry, verified resume downloader,
                               loopback server launcher/supervisor, PID records + validated stop,
                               health probes, local turn telemetry
  internal/memory/             M5 living-memory client: read-only store open + live-path fence,
                               plugin schema detection/creation, FTS trigger tokenizer, search,
                               timeline/get/board/stats, schema-compatible writes, capped
                               prompt-injection block, model-facing tool dispatcher
  internal/doctor/             M13 read-only migration diagnostic: journal verification +
                               inventory, memory copy/schema/counts, schedule/subagent/job
                               scan, tool-surface parity, anchors/profile/credentials shape,
                               local runtime/GPU, live-home/live-port fences, readiness + gates
  internal/mockllm/            scripted offline Messages endpoint (tests only)
  internal/testfixture/        synthetic v4 journal builder (tests only)
```
