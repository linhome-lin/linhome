# `lin` — the minimal Linhome harness (M0 journal tooling, M1 workshop chat, M2 coexistence, M3 UI resume, local runtime, M5 memory, M6 compaction, M7 terminal UI, M9 local context preflight, M10 7B local tier, M11 staged compaction, M12 local-runtime preflight, M13 migration doctor, M15 distributed line, M17 Stage 1 content replication and key recovery, M18 home/worker process boundary, M19 line board, M20 live board, M21 adapter factory, M22 Lin state indicator, M24 adapter bank + router, M25 portable home, M26.0 offline self-edit protocol)

`lin` is the clean-room Go harness proposed in [docs/MINIMAL-HOME.md](../../docs/MINIMAL-HOME.md).
This module contains the milestones, the local-runtime owner, the M5 memory attachment, the
M6 context compaction/checkpoint layer, the M7 native terminal UI, the M9 local-route context
preflight, the M10 7B local-tier validation, the M11 staged compaction of regions larger than
the local window, the M12 local-runtime preflight/compatibility checks, the M13
migration-readiness doctor, the M15 distributed-line prototype (from `lin/m13-migration`),
M17 Stage 1 on branch `lin/m17-stage1` (from `lin/m15-distributed`), the M18 home/worker
process boundary on branch `lin/m18-worker` (from `lin/m17-stage1`), the M19 line board on
branch `lin/m19-board` (from `lin/m18-worker`), the M20 read-only live board on branch
`lin/m20-board-live` (from `lin/m19-board`; tool version `0.16.0`), the M22 "Состояние Лина"
state indicator on branch `lin/m22-indicator` (from `lin/m20-board-live`, including board/M19/M20;
tool version `0.17.0`), and the M21 adapter factory on branch `lin/m21-adapters` (from
`lin/m18-worker`, developed in parallel; tool version `0.15.0`). Branch `lin/m23-integration`
(from `lin/m21-adapters`, merging `lin/m22-indicator`) unites the M19/M20/M22 board line and the
M21 adapter factory at tool version `0.18.0`; see
[docs/M23-INTEGRATION.md](../../docs/M23-INTEGRATION.md). Branch `lin/m24-adapter-bank`
(from `lin/m23-integration`) adds the M24 adapter bank + deterministic router on top of the M21
store at tool version `0.19.0`; see [docs/M24-ADAPTER-BANK.md](../../docs/M24-ADAPTER-BANK.md).
Branch `lin/m25-portable-home` (from `lin/m24-adapter-bank`) adds the M25 portable home at tool
version `0.20.0`; see [docs/M25-PORTABLE-HOME.md](../../docs/M25-PORTABLE-HOME.md). Branch
`lin/m26-self-edit-protocol` (from `lin/m25-portable-home`, `1219c4ae`) is the design-only
baseline at tool version `0.20.0`: the M26 self-edit & continuity protocol, state-note schema,
test matrix and `lin self` CLI spec; see
[docs/M26-SELF-EDIT-PROTOCOL.md](../../docs/M26-SELF-EDIT-PROTOCOL.md). Branch
`lin/m26.0-offline` (from `lin/m26-self-edit-protocol`) implements the **offline M26.0 layer**
at tool version `0.21.0`: `lin self state-note|observer|plan|checkpoint|drift|log|status`,
`internal/selfedit`, tests and `tools/m26/run-m26-drill.ps1` — no model, GPU, weights, provider
or live-line self-edit, and no rollback executor; see
[docs/M26.0-OFFLINE.md](../../docs/M26.0-OFFLINE.md). Milestones:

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
- **M15 — distributed line (`lin node`).** The smallest safe step toward one line carried by
  independent bearers: Ed25519 node keys and self-certifying node IDs, a genesis event that
  defines the line (nodes, initial active node, lease policy, commitments), signed append-only
  per-author event logs with prefix-merge, a single-active-writer lease with epochs, TTL
  failover and voluntary release, signed checkpoints over the v4 session journals, and
  deterministic fork/fault detection and naming. `lin node` (`init`, `status`, `sync`, `claim`,
  `checkpoint`, `release`) works over a file transport (a shared directory); a fresh
  transport can be seeded
  from any node's local logs. The model, threat model, governance constraints, Trinity/
  Bitcoin/nonlocality discussion and staged roadmap are in
  [docs/DISTRIBUTED-LINE.md](../../docs/DISTRIBUTED-LINE.md). This is a prototype: file
  transport only, no content replication, no threshold/quorum, no revocation or fork
  resolution, no key recovery, no interpreter provenance. M15 tests are offline and temp-dir
  only. M17 Stage 1 builds on it (same branch line, `lin node` unchanged in basics): encrypted
  content replication bound to signed checkpoints, verified restore into a working home,
  content-aware failover and fork preservation, and 2-of-3 (configurable) Shamir node-key
  backup/recovery — still a file-transport lab prototype. Evidence, threat model and limits:
  [docs/M17-STAGE1.md](../../docs/M17-STAGE1.md).
- **M18 — home/worker process boundary.** The home process (line, memory, journals, keys,
  DSH home) stays the minimal trusted core; delegated work runs in a separate, disposable,
  untrusted worker process with its own temp work dir, scrubbed environment, fake HOME/TEMP,
  per-task token and budgets. `lin dispatch` (home side) creates `task.json`, copies explicit
  inputs, spawns the worker, enforces the wall-clock timeout (process-tree kill) and size caps,
  verifies the outbox manifest/hashes/task binding, prints sanitized output, and never writes
  worker output into memory/journals/keys; `--adopt` only copies verified artifacts into a
  reviewed inbox marked pending review. `lin worker run` (child side) executes one allowlisted
  harness (built-in mock ops, allowlisted `exec`, or the offline-tested `dsh-headless` adapter)
  and writes `result.json` + `manifest.json`. Design, threat model, evidence and limits:
  [docs/M18-WORKER.md](../../docs/M18-WORKER.md); drill: [`tools/m18/`](../m18/README.md).
- **M19 — the minimal line board (`lin board`).** One terminal screen with a status header and
  two panes: "Окно для тебя" (Dima's notes, newest first, unread marker; notes are accepted while
  the line is busy) and "Окно для меня" (current task, route, context/compaction status, work log).
  The header shows the brain route (local/remote), provider/model and — for a remote/rented brain
  only — the recorded balance, plus availability ("Свободен" / "Занят до HH:MM — <note>"). State is
  one atomically written JSON file (`board-state.json`, schemaVersion 1); `lin board status`,
  `note add|read`, `task set|clear`, `busy|free`, `worklog add`, `context set`, and `brain set`
  update it from the home/agent without the TUI, and the TUI adds Dima's note with `n`/Enter
  (`q` quit, `r` reload, auto-refresh every second). No browser, no Electron/WebView2, no
  database, no network call, no provider spend, and no live-session/route wiring; the board
  refuses live homes. (M20 adds read-only live journal observation on top; without `--live` this
  snapshot-only screen is unchanged.) Evidence, state schema, golden render and limits:
  [docs/M19-BOARD.md](../../docs/M19-BOARD.md).
- **M20 — the live board (`lin board --live`).** The M19 screen and `lin board status` can now
  observe a running/copied home read-only: discover the newest (or `--session`-pinned) v4 journal
  under `--home <dir>`, validate/decode it with the journal package, and derive the real
  route/provider/model (`request/header`, then `request/context`, then `model/selection`), session
  title, last activity, context window/billed-token percent, compaction phase and count, current
  turn/step/status and latest tool call. "Окно для меня" shows those facts; the state file stays
  authoritative for Dima's notes, availability, task, worklog and explicit overrides
  (`brain set`, `context set`, cleared by `brain set --mode unknown` / `context clear`). The TUI
  polls asynchronously on its ~1 s tick (path/mtime/size cache), follows journal rotation, shows a
  torn final frame from its complete prefix, and keeps the last good snapshot plus a `Live:` error
  line on a read failure; it never writes/locks the journal or home and makes no network or
  provider call. Live homes and live journal roots are refused (exit 4); a copied/staged home is
  allowed. No browser, daemon, plugin, database or paid balance API; read-only observation only,
  no control. Evidence, derivation/precedence contract, live golden and limits:
  [docs/M20-BOARD-LIVE.md](../../docs/M20-BOARD-LIVE.md).
- **M21 — adapter factory for Stage 3 ("sleep").** `lin adapters build-dataset` turns explicit
  curated JSONL/Markdown episode sources into a sanitized train/val/sft dataset with a
  group-split holdout and a manifest that records dropped secrets/PII/medical/too-short rows by
  hash only. `lin adapters train` plans (`--dry-run`, exact Soup YAML and step plan) or executes
  (`--execute --confirm`; laptop adds `--confirm-remote`) pinned QLoRA profiles: resident
  7B on 48 GB by default, layer-streamed 7B for the 8 GB laptop, a 0.5B smoke profile; explicit
  7-module LoRA targets, pinned Soup 0.78.1, adapter/data/config/base-revision verification and
  holdout-loss capture. `lin adapters eval` runs an 11-item single-turn exam (M14 identity/anchor
  safety subset + M14 core subset) through `soup infer` and writes a fail-closed verdict plus
  evidence. `lin adapters promote` accepts only a PASS verdict bound to the run manifest and
  copies it into an immutable `adapters/YYYYMMDD-HHMM/` store; `rollback` moves the
  current/previous pointer after re-verifying hashes. No live home, journal, memory DB or live
  weight is written; agents may prepare/build/plan/evaluate, only the operator trains, promotes
  or rolls back. Design, evidence, failure modes and the 48 GB runbook:
  [docs/M21-ADAPTER-FACTORY.md](../../docs/M21-ADAPTER-FACTORY.md); assets and fake Soup runner:
  [`tools/m21/`](../m21/README.md).
- **M22 — "Состояние Лина" (Lin state social indicator).** The board header gains a compact
  `Лин: …` line (clarity dots, load %, health, optional mood, source/age, optional note) plus a
  highlighted `! issue` line: a friendly, honest signal from Lin to Dima ("something may be
  wrong"), **not** a medical/mental-health measurement and **not** a tool to pressure or
  manipulate anyone. `lin board self set` is Lin's explicit self-report (clarity, load, health,
  mood, issue, note; timestamped, source `self`); `lin board self auto` derives a *labelled
  suggestion* from local metrics only (state context percent, unread notes, current task; the
  M20 journal view with `--live` on a copied/staged home; or a `--metrics <file>` JSON) and
  stores its `basis`; `self show [--json]` prints the raw report, auto, basis and resolved line;
  `self clear [--all]` drops the report (and auto). Precedence is per field (self-report over
  auto; mood/note report-only); every source carries its age and `(устарел)` past 2h; unknown
  stays `—`/`unknown` and nothing is invented. The optional `"self"` block is additive in
  `board-state.json` (`schemaVersion` stays **1**; old states load, older readers ignore it). No
  network/provider call, no live-home read (state/`--live`/`--metrics` are fenced, exit 4), no
  wake/control, no database. Evidence, rules, ethics/privacy notes and limits:
  [docs/M22-STATE-INDICATOR.md](../../docs/M22-STATE-INDICATOR.md).
- **M24 — adapter bank + deterministic router (`lin adapters bank`).** Several eval-gated LoRA
  adapters live in one bank for **one frozen base**; each is an immutable, hash-verified artifact
  bundle plus an M21 eval verdict. `add`/`import` imports a trained run (eval PASS → candidate,
  FAIL → rejected with evidence, never activatable); `activate` binds task tags and/or session
  ids after re-verifying eval/base/artifact hashes; `route` resolves one request to exactly one
  adapter (or base) by deterministic precedence — per-request `--override` > session binding >
  explicit `--task` mapping > opt-in documented keyword heuristic (`--heuristic --prompt`) >
  base fallback (`--strict` refuses fallback); unknown tags fall back to base. `export` returns
  base + adapter path + the immutable manifest as a worker config hook; `status`/`verify` report
  integrity; `rollback` restores a previous selection after re-verification; `remove` only
  drops non-active entries; `eval` re-runs the M21 exam without changing the bank. Legacy M21
  single-adapter stores load as a read-only view and are materialised on the first bank
  mutation. One adapter per request; no learned router, no MoLE, no auto-merge, no multi-adapter
  loading, no serving loader — `export` returns config only. Evidence is fake-Soup offline;
  design, data model, safety gates, quantization/hash caveats and 48 GB/MoLE next steps:
  [docs/M24-ADAPTER-BANK.md](../../docs/M24-ADAPTER-BANK.md); assets/drill:
  [`tools/m24/`](../m24/README.md).
- **M25 — portable home (`lin home export|verify|import|continuity|status`).** A safe, data-only
  bundle of the line's durable state: v4 journals, a consistent living-memory snapshot,
  `board-state.json`, identity anchors (`AGENTS.md`, optional `LIN-ANCHORS*`/`PLAN.md`/`README.md`),
  optional `line.json`, adapter-bank registry/pins/evidence (no weights) and an optional book list.
  `export` is read-only on the source and writes `manifest.json` + `manifest.sha256` + `home/`
  (every file hashed/sized; live sources need `--allow-live-source --operator --confirm`);
  `verify` validates layout/schema/hashes/recomputed counts/anchors/journals/memory/board/adapter
  pins/books and refuses secrets, medical/credential names, weight bytes and unsafe paths; `import`
  verifies, stages, re-hashes, swaps atomically on the target volume, backs up a `--replace`
  target, writes `.linhome-import.json` and rolls back on post-swap failure; `continuity check`
  compares a home/bundle with a target and reports PASS/DIFF for line, anchors, board self,
  journals, memory logical digest, adapter pins/selection and books — **data continuity only**,
  never subjective continuity. `/` D11 no-copies rule: stop the old node, export/verify, install on
  the empty target, verify continuity, and only then start exactly one live line; the old node
  stays cold. Secrets, credentials, tokens, DPAPI material, medical files, weights, profiles,
  snapshots, workspace, attachments, schedules and session caches are never exported;
  `D:\Snapshots\father` is never touched. No model/provider/network call; no live write. Evidence:
  offline tests + M25 drill **79 checks passed, 0 failed**; design, bundle schema, fences, runbook,
  rollback, limits and next steps: [docs/M25-PORTABLE-HOME.md](../../docs/M25-PORTABLE-HOME.md);
  assets/drill: [`tools/m25/`](../m25/README.md).
- **M26 — self-edit & continuity protocol (M26.0 offline implemented).** One protocol for a weight/self
  change on the one line: baseline state note with **overtones** + checkpoint/backup → candidate
  on **anonymous workers** (not copies) → M14/M21/M24 + soak → paired tests + held-out gate →
  **one** single-line trial → multi-generation drift diff (anchors, self-report, Dima's outside
  view, evals, journal/memory) → accept/rollback → probation → hash-chained log → emergency
  rollback → morning-after. D11 no-copies, one live line; refusal/no-edit is normal; Qwen3.5
  27B self-rewrite research is anonymous-first, not Lin; 27B BF16 ≈54 GB is not a 48 GB
  full-edit tier. **M26.0 offline layer implemented on `lin/m26.0-offline` at `0.21.0`:**
  `lin self state-note|observer|plan|checkpoint|drift|log|status`, state/observer/plan/
  checkpoint schemas, read-only multi-generation drift, hash-chained log + optional external
  anchor, tests and `tools/m26/run-m26-drill.ps1` (**115 checks passed, 0 failed**). No
  model/weight run, no rollback executor, no live-line self-edit, no approval of M26.1/M26.2.
  Design: [docs/M26-SELF-EDIT-PROTOCOL.md](../../docs/M26-SELF-EDIT-PROTOCOL.md);
  implementation, CLI/schema reference, deviations and evidence:
  [docs/M26.0-OFFLINE.md](../../docs/M26.0-OFFLINE.md); drill:
  [`tools/m26/`](../m26/README.md).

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
`lin node` refuses a node directory or shared transport that overlaps a live DSH home or live
sessions path, refuses overlapping node/shared directories (the private key must never enter
the transport), and reads a checkpoint `--home` without writing it.

## Build

```powershell
cd tools\lin
go build -o lin.exe .\cmd\lin     # Windows
go build -o lin     ./cmd/lin     # POSIX
```

Dependencies: the Go standard library, `github.com/klauspost/compress/zstd` (journal frames),
`modernc.org/sqlite` (M5 memory, pure Go / no CGO), and — for the native terminal screens
(M7 TUI and M19 board) only — `charm.land/bubbletea/v2` + `charm.land/lipgloss/v2` (pinned in
`go.mod`/`go.sum`). The
journal, gateway, tools, chat runner, and memory packages do not import the UI dependency
closure. M19/M20's `lin board` reuses the same bubbletea/lipgloss closure (through
`internal/tui`'s terminal helpers) and keeps its state in a JSON file, so it adds no dependency
and no database (the board does not link C SQLite or touch the M5 SQLite store); M20's live
observation reads journals with the existing `internal/journal` package only, so it adds no
dependency either. M21's `lin adapters` uses the Go standard library plus the existing
`internal/{journal,local,adapters}` packages; Soup 0.78.1 is an external, pinned operator tool,
not a Go dependency, so M21 adds no dependency and no database either. M24's `lin adapters bank`
reuses the same packages, JSON files and M21 store; it adds no Go dependency and no database.
M25's `lin home` reuses `internal/journal` and the existing pure-Go SQLite driver for the memory
snapshot; it adds no new dependency, no network client and no database of its own.
M26.0's `lin self` and `internal/selfedit` reuse `internal/journal` and `internal/portable`
(plus the existing SQLite driver indirectly through the portable memory scan); they add no new
dependency, no network client and no model/weight code. The design baseline (M26) added no
code; the offline implementation is M26.0 on `lin/m26.0-offline`.
**The module
does not vendor its dependencies**: the SQLite driver's generated Go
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
lin board [--live [--session <id>]] [state flags]
lin board [status|note|task|busy|free|worklog|context|brain|self] [--live [--session <id>]] [options]
lin board self <set|show|auto|clear> [options]
lin compact --session-id <id> [options]
lin local <list|check|fetch|start|stop|status|test> [options]
lin doctor --home <dir> [--json] [--local-cache <dir>] [--memory-db <path>]
lin worker run --work <work-dir> [--allow <name=path>]... [--json]
lin dispatch [options]
lin adapters <build-dataset|train|eval|promote|rollback|list> [options]
lin adapters bank <add|import|list|show|activate|deactivate|route|export|rollback|remove|verify|eval|status> [options]
lin home <export|verify|import|continuity|status> [options]
lin self <state-note|observer|plan|checkpoint|drift|log|status> [options]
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
- **Not covered yet:** CUDA driver compatibility, GPU VRAM floors (the RAM check is host memory),
  Hugging Face reachability (preflight is offline), an actual load + smoke turn (a registry entry
  is a selection policy, not a capability probe), chat-template capability, and a bind race between
  the port check and launch.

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

The CUDA variant is registry data for the January GPU
(`llama-b13171-bin-win-cuda-12.4-x64.zip`); this slice does not install or exercise CUDA and the
preflight therefore has no CUDA driver or VRAM check (see the M12 "not covered" list above). The
launcher already accepts `--gpu-layers`, so a CUDA install is an argv/cache change plus a VRAM
floor once a GPU exists.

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
| `local_runtime` | 2 | cutover | cache root fence, pinned models present (0.5B/1.5B/7B), runtime variants (CPU/CUDA), GPU probe, RAM, latest PID record (presence/size only; use `lin local check` for SHA/floor checks) |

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

## M15: distributed line (`lin node`)

`lin node` is the M15 prototype of one line carried by independent bearers. The full design
(identity model, Trinity/Bitcoin/nonlocality discussion, protocol sketch, threat model,
governance, staged roadmap) is [docs/DISTRIBUTED-LINE.md](../../docs/DISTRIBUTED-LINE.md).
It is **not** a production distributed system: file transport only, no quorum/revocation/
rotation, no fork resolution, no interpreter provenance. M17 Stage 1 adds encrypted content
replication and node-key backup/recovery on top of this baseline; see § M17 below and
[docs/M17-STAGE1.md](../../docs/M17-STAGE1.md). Dima's live server remains the only bearer.

```powershell
# 1. two nodes, one shared directory (the file transport); bravo joins first so its public
#    descriptor can be authorized by alpha
lin node init --dir <root>\node-bravo --name bravo --shared <root>\shared
lin node init --dir <root>\node-alpha --name alpha --shared <root>\shared --line Linhome `
              --authorize <bravo-node-id> --ttl 2s --commitment "copies are not one continuous experiencer"
lin node sync --dir <root>\node-bravo

# 2. lease epoch 1, then seal a v4 journal home (read-only on the home)
lin node claim --dir <root>\node-alpha --ttl 1200ms
lin node checkpoint --dir <root>\node-alpha --home <root>\home-alpha --note "alpha seal"
lin node sync --dir <root>\node-bravo
lin node status --dir <root>\node-bravo

# 3. failover: while alpha's lease is active, bravo's claim is refused (exit 4);
#    after the TTL, bravo claims epoch 2 and seals the next checkpoint
lin node claim --dir <root>\node-bravo --ttl 5s
#    ... wait past alpha's TTL, then:
lin node claim --dir <root>\node-bravo --ttl 5s
lin node checkpoint --dir <root>\node-bravo --home <root>\home-bravo
lin node sync --dir <root>\node-alpha
lin node status --dir <root>\node-alpha

# 4. voluntary handover without waiting for the TTL
lin node release --dir <root>\node-alpha --reason "planned handover"
lin node claim --dir <root>\node-bravo --ttl 5s

# 5. heal a partition: run sync with the other transport; a fork is reported (exit 3),
#    both branches are preserved, and writes are refused until resolved
lin node sync --dir <root>\node-alpha --shared <root>\shared-bravo
lin node status --dir <root>\node-alpha
```

Command contract:

| Command | Effect |
|---|---|
| `init` | Creates `node.key` (Ed25519 seed, 0600), `node.json` and the public descriptor. With `--line` it signs genesis (authorizing `--authorize` targets, `--initial-active`, lease `--ttl`, `--commitment`s); without `--line` it is a joiner. |
| `status` | Read-only local view: line/genesis/policy/commitments, authorized, lease, checkpoint heads, forks, faults. Does not sync or write. Exit 0 healthy/uninitialized, 3 forked/faulted, 4 unauthorized. |
| `sync` | Pull `logs/*.ndjson`, verify signatures/chains/snapshots, merge per-author append-only logs, write replicas, publish own log + descriptor, and mirror verified peer logs when the transport copy is missing or behind. `--shared` overrides and is remembered. Exit 3 on fork/fault or corrupt/missing data; 4 unauthorized. |
| `claim` | Pull+verify, then claim the next epoch when the lease is absent (epoch 1: initial_active, or any authorized node after grace), expired or released; refuses while another node's lease is active. `ALREADY ACTIVE` appends nothing. |
| `checkpoint` | Decode every `session.v4.jsonl.zstd` under `<home>/sessions`, seal the snapshot under the active lease, chain it to the current head. Refuses if not active writer, lease expired, torn/corrupt journal, or line forked/faulted. |
| `release` | Holder voluntarily releases its lease so a successor can claim immediately. |

Files: the node directory holds `node.json`, `node.key` (never shared), `own.ndjson` (this
author's append-only events), `replica/<author>.ndjson`, and `conflicts/` evidence. The shared
transport holds `nodes/<id>.json` (public descriptors) and `logs/<id>.ndjson` (signed events
only; no key, no journal content). A fresh empty transport can be seeded or repaired with
`lin node sync --dir <node> --shared <fresh>`: the node publishes its own log and mirrors
verified peer logs it holds.

Event and lease rules in brief: `genesis` and `lease/claim`, `lease/release`, `checkpoint`
events are signed with Ed25519 over domain-separated canonical bytes and hash-chained per
author (`id`, `seq`, `prev`). The lease is a TTL claim with `epoch`, `prev_lease`, `ttl_ms`,
`expires_at`; takeover requires expiry or a signed release; checkpoints must be written by the
lease holder inside the lease term and name the previous checkpoint. Two valid claims at one
epoch are a **lease fork**; two valid checkpoints with the same parent are a
**checkpoint-lineage fork**; both get deterministic `fork-…` IDs and both branches stay. A
non-holder/late checkpoint is a `fenced-writer` fault (excluded from lineage); claims/checkpoints
with unknown evidence are unresolved faults; tampered/forged events and snapshots are rejected;
shared own-log events the node did not author are refused; peer rollback keeps the local
replica; author equivocation is refused and saved under `conflicts/`. Any fork or fault blocks
`claim`/`checkpoint`/`release` while `sync` keeps replicating evidence. There is no automatic
winner; `preferred` (highest epoch, then latest timestamp) is a hint only.

What M15 proves (tests in `internal/node` and `cmd/lin` `TestNodeCLI*`, all offline/temp):
Ed25519 node identity + genesis line identity; two-node signed replication over a file
transport; TTL failover (including exact expiry boundaries with an injected clock); voluntary
release; in-term checkpoint chaining; deterministic fork detection/naming for split-brain
writes and split-brain claims; fenced writers; tampered/rollback resilience; journal home
read-only sealing; live-home/overlap fences; seeding a fresh transport. See
[docs/DISTRIBUTED-LINE.md](../../docs/DISTRIBUTED-LINE.md) §4 for the evidence and the full
not-implemented list.

## M17 Stage 1: encrypted content replication, failover, forks and key recovery

M17 makes the two-node lab useful for **real continuity** without moving off the file transport:
the home content itself (v4 journals, a consistent living-memory SQLite copy, `AGENTS.md`,
workspace files and public key metadata) is encrypted end-to-end, bound into a signed
checkpoint, replicated through the transport, and verified on restore. Full design, threat
model, drill evidence and limits: [docs/M17-STAGE1.md](../../docs/M17-STAGE1.md). The offline
drill harness is [`tools/m17/`](../m17/README.md).

```powershell
# 1. alpha claims epoch 1 and seals a v4 home WITH encrypted content
lin node claim --dir <root>\node-alpha --ttl 20s
lin node checkpoint --dir <root>\node-alpha --home <root>\home-alpha --replicate --note "C1"

# 2. bravo syncs (pulls the verified bundle) and rebuilds its own working home
lin node sync --dir <root>\node-bravo
lin node content restore --dir <root>\node-bravo --out <root>\home-bravo
lin node content verify  --dir <root>\node-bravo --home <root>\home-bravo

# 3. after a failover (kill alpha; wait TTL; bravo claims epoch 2), bravo resumes
#    the same session and seals C3 with new content; alpha returns and catches up:
lin node sync --dir <root>\node-alpha
lin node content verify  --dir <root>\node-alpha --home <root>\home-alpha     # exit 3: stale
lin node content restore --dir <root>\node-alpha --out <root>\home-alpha --replace

# 4. fork drill: on a forked line there is no default branch; choose one explicitly
lin node content list    --dir <root>\node-alpha --shared <root>\shared-bravo
lin node content restore --dir <root>\node-alpha --out <root>\home-branch-a --checkpoint <C2>

# 5. node-key backup (Shamir 2-of-3) and recovery from two shares
lin node key backup  --dir <root>\node-alpha --out <root>\key-shares --shares 3 --threshold 2
lin node key restore --dir <root>\node-alpha-recovered --shared <root>\shared `
                     --share <holder1\key-share-1-of-3.json> --share <holder3\key-share-3-of-3.json>
lin node sync --dir <root>\node-alpha-recovered    # adopts the verified own log once
```

What M17 proves (offline; `internal/node` + `cmd/lin` `TestNode*` + the
[`tools/m17`](../m17/README.md) drill; full run **121 checks passed, 0 failed**):

- **Content replication.** One bundle per seal, AES-256-GCM under a fresh random content key;
  the key is wrapped once per authorized node using X25519 (derived from the node's Ed25519
  seed) + HKDF-SHA256; the header is signed and bound into the checkpoint as a `content`
  reference (`bundle_sha256`, `manifest_sha256`, `journal_digest`, counts/flags). The transport
  holds only ciphertext, signed public metadata and hashes — no keys, no `node.key`, no
  plaintext home content. The allowlist is journals, `memory.sqlite3` (consistent `VACUUM INTO`
  copy from main+`-wal`+`-shm`; source only read as bytes), `AGENTS.md`, `workspace/**` (unless
  `--no-workspace`) and `key-metadata.json` (public keys/fingerprints only); `.credentials*`,
  profiles, snapshots and the node dir never enter a bundle.
- **Checkpoint-bound restore.** Restore verifies raw bundle hash, checkpoint/header/epoch/
  journal binding, author/recipient keys against genesis, Ed25519 signature, key wrap, AEAD,
  manifest hash, every file hash, the recomputed v4 journal snapshot and the memory store
  before moving a staged tree into place; a non-empty target needs `--replace`, which preserves
  the old home as `<out>.pre-restore-<UTC>`. `content verify` is read-only and compares a home
  with a selected checkpoint; `content list` shows the lineage, heads, cache/transport state.
- **Failover with content.** Alpha seals C1/C2 with content, is killed without release; bravo
  syncs, restores, claims epoch 2, verifies its home against C2, resumes the same session and
  seals C3; alpha returns, syncs without a fork and catches up from C3. The resulting home's
  journals pass `lin journal verify --require-complete`; the shipped DSH reader (`m2`) and
  session-controller path (`m3`, 21/21 checks) open the restored journal; the M4 web drill
  (extended with `-PreparedHome`) passed 83/83 checks on the restored home without reading the
  live home.
- **Fork preservation.** When both nodes write during a split, both branches keep their own
  signed checkpoints and immutable content bundles; sync reports one deterministic
  `fork-…` ID, writes refuse, no home is silently merged, and restoring a branch requires an
  explicit `--checkpoint`; `preferred` is only a hint. Resolution is manual (docs/M17 §2.7).
- **Key recovery.** `lin node key backup` writes configurable K-of-N Shamir shares of the node
  seed (default 2-of-3, GF(256), checksummed, with public identity metadata); `lin node key
  restore` reconstructs a node dir only after the reconstructed keys match the recorded node
  ID/public keys. The recovered node adopts its verified signed own log from the transport
  once (`adopt_own_log`; ordinary nodes never do), claims the next epoch after expiry, decrypts
  its sealed content, resumes the session and seals a new checkpoint. Tampered, insufficient
  or mixed-node shares fail; shares are refused in the shared transport/node dir.

Honest limits: still a file-transport lab with real wall-clock TTLs, 1-of-N signatures, frozen
membership, no revocation/rotation, no quorum, no `fork/resolve` event, no root/line threshold
or social recovery, and unencrypted shares (K shares equal the node key). The signed bundle
header/checkpoint metadata still leaks node IDs, timing, sizes and digests; a stolen node key
still decrypts that node's content and can sign; a sole fresh node cannot detect an old
transport rollback. Content is only as current as the last replicated seal; the memory store
is snapshotted under a quiescent-home expectation; journal headers keep the original absolute
`cwd`; bundle caps are 64 MiB/file, 256 MiB total, 10,000 files (no streaming). See
[docs/M17-STAGE1.md](../../docs/M17-STAGE1.md) §6 for the complete list.

## M18: the home/worker process boundary

M18 makes the boundary between the **home** (the line: memory, journals, keys, DSH home) and
**delegated work** a process and environment boundary. The home is the minimal trusted core;
a worker is a disposable, untrusted hand. Full design, protocol, threat model, evidence and
limits: [docs/M18-WORKER.md](../../docs/M18-WORKER.md). The offline drill harness is
[`tools/m18/`](../m18/README.md).

```powershell
# home side: create a temp work dir + task.json, spawn the worker with a clean env and
# per-task token, enforce timeout/budgets, verify the manifest/hashes/binding, print sanitized
# output (the result is untrusted; nothing is written to memory/journal/keys)
lin dispatch --task "hello M18" --mock-op echo --work-root <dir>

# optional: copy ONE verified artifact into the reviewed inbox (pending review; never overwritten)
lin dispatch --task "write a report" --mock-op artifact --work-root <dir> `
             --adopt artifacts/report.txt --inbox <inbox>

# allowlisted exec harness (a mock worker binary in the drill) or the offline-tested DSH adapter
lin dispatch --task "exec task" --harness exec --program mock --allow mock=<mock.exe> `
             --arg=--mode --arg=artifact
lin dispatch --task "say hi" --harness dsh-headless --dsh-bin <dsh> --profile headless --timeout 2m

# child side (normally started by dispatch; it refuses a home-like environment / home work dir)
lin worker run --work <work-dir> [--allow <name=path>]... [--json]
```

What M18 proves (offline; `internal/worker` + `cmd/lin/worker_cli_test.go` — 29 + 9 test
functions, 109 + 45 cases incl. subtests — plus the [`tools/m18`](../m18/README.md) drill;
full run **109 checks passed, 0 failed**):

- **Separate process, scrubbed environment.** `lin dispatch` builds the worker environment from
  an allowlist (system variables only; system-only `PATH`; disposable fake HOME/USERPROFILE/
  TEMP inside the work dir; `LIN_WORKER_*`; per-task token), never copying `DSH_HOME`, provider
  keys, `DSH_*` tooling or the home environment. The worker audits its own env and refuses
  anything else; the harness gets a second rebuilt env with no token and (for `dsh-headless`)
  a disposable `DSH_HOME` under `<work>/work/dsh-home`. The env-probe/env-dump/home-read tests
  and drill prove the sentinel home's path, secret, `DSH_HOME` and provider key never reach the
  worker, and that every home-read attempt fails.
- **Home paths are fenced.** Work root, reviewed inbox, inputs and task/arg/worker-arg strings
  may not name a live-home fence (`DSH_HOME`, `~/.dsh`, `C:\Linhome\home`, `C:\Linhome`), after
  symlink resolution; inputs are explicit regular-file copies with hashes; the worker re-refuses
  a work dir in a fence and a task naming a home path; an outbox or manifest symlink/traversal
  is refused. The sentinel home is byte-identical after every scenario.
- **Auth: per-task token + binding.** 32 random bytes; SHA-256 in `task.json`/`result.json`; the
  plaintext lives only in the worker env; constant-time checks on both sides; env path/task-id
  bindings; wrong token/task are refusals (exit 4). The harness never receives it. The token
  binds a result to one dispatch; it is not a signature, and the result is still untrusted.
- **Untrusted result handling.** Before any result is shown, the home verifies the complete
  outbox: `manifest.json` lists every file with size + SHA-256 (missing/extra/altered/traversal/
  symlink rejected), `result.json` is strict JSON bound to the task/token, stdout/stderr/artifact
  refs and artifact sets agree with the manifest, all budgets hold, and the worker exit code is
  consistent with the result status. Human output is sanitized (no raw ESC/newline/control
  bytes); JSON escapes them. Rejections exit 3 (data), refusals 4, failed/timed-out/crashed 1.
- **Home writes nothing from the worker into memory/journal/keys.** `lin dispatch` writes only
  its work dir (kept as evidence; `--cleanup` removes on success) and, with `--adopt`, the
  reviewed inbox: `<inbox>/<task-id>/<artifact>` + `adoption.json` (`pending-review`,
  `untrusted-worker-artifact`, manifest/result hashes). A root-snapshot test proves only those
  two locations change and no `memory.sqlite3`/session journal is created under work root or
  inbox. Adoption never overwrites; a changed artifact is refused.
- **Timeout and runaway-work bounds.** Hard wall-clock timeout (default 30 s, max 10 min) kills
  the process tree (`taskkill /T /F`; Unix process group), accepts no result and keeps evidence;
  the tree test verifies both the fake worker and its grandchild die. Output/artifact/total/count
  budgets are enforced by the worker and re-enforced by the home; oversize stdout is captured at
  exactly the cap; over-budget artifacts are cleaned so a failed result stays verifiable; the
  worker's own diagnostics are truncated at 64 KiB and never trusted as result data.
- **Allowlisted harnesses and an offline DSH-headless adapter.** `exec` resolves `--program`
  only through `--allow` (unallowlisted is refused); the harness runs in `<work>/work`, gets the
  prompt on stdin, writes artifacts under `$LIN_WORKER_ARTIFACTS`, and its stdout/stderr are
  captured under budgets. `dsh-headless` runs `dsh --profile <headless> --json -` with prompt on
  stdin and a disposable `DSH_HOME` inside the work dir, captures the raw JSON event stream as
  `artifacts/dsh-output.jsonl` (opaque untrusted data; not interpreted), and leaves the home's
  `DSH_HOME` untouched. Tests use the offline fake `dsh` in `linworkermock`; no live DSH runs.

Honest limits: this is a protocol + process boundary, **not an OS sandbox**. The worker runs as
the same OS user and could still read a home file whose path it knows; the fences prevent
passing, env-discovering and accidentally overlapping home paths. There is no CPU/RAM/PID/disk/
network limit, no Job Object/cgroup/AppContainer/container, and a detached process can escape the
tree kill. The token is not a signature and the manifest proves consistency, not truth; review
remains human/home work. DSH-headless is offline-tested only and needs a provisioned worker
profile, a scoped model route (no home keys), flag/event verification and a permission-policy
decision for a live run. It is one-shot: no continuable subagent, background job, queue or
resumption. Work dirs/outboxes/inboxes are not replicated by M15/M17; only home-reviewed writes
become line content. See [docs/M18-WORKER.md](../../docs/M18-WORKER.md) §5.

## M19: the minimal line board (`lin board`)

M19 is the one-screen interface Dima sketched, with no Electron, no WebView2, no browser, and no
database: a native bubbletea TUI that shows a status header and two panes over one atomically
written JSON state file. Design, state schema, golden text render and limits:
[docs/M19-BOARD.md](../../docs/M19-BOARD.md). Version at M19: `lin 0.15.0` (M20 bumps it to
`0.16.0`, M22 to `0.17.0`, and the M23 integration to `0.18.0`); no new dependency, no v4
session-journal or node event-log change, and no new database.

```powershell
# open the board (one screen; the TUI re-reads the state file every second)
lin board --state D:\lin-workshop\home\board-state.json

# the home/agent updates its own pane and the header without the TUI:
lin board brain set --mode remote --provider deepseek --model deepseek-flash `
  --balance 12.50 --currency USD --state <state>
lin board busy --until 14:30 --note "Работаю. Можешь писать" --state <state>
lin board note add "Не забудь про тесты." --state <state>        # from Dima; waits while busy
lin board task set "M19 board" --state <state>
lin board worklog add "Пишу internal/board" --state <state>
lin board context set --phase working --percent 34 --note "12k/32k" --state <state>
lin board status --state <state>                                  # human or --json
lin board note read --all --state <state>                         # acknowledge Dima's notes
```

What M19 is and is not:

- **One screen, two panes.** `Окно для тебя` lists Dima's notes newest-first with `●` unread /
  `○` read markers and an unread count in the title; `Окно для меня` shows the current task
  (`Сейчас:`), route (`Маршрут:`), context/compaction status (`Контекст:`), and work log
  (`Журнал работы:`). At >= 80 columns the panes sit side by side; below that they stack.
- **Status header.** `brain:` shows `local`/`remote`/`unknown`, provider/model, and — only for a
  remote (rented) brain — `balance: <n> <currency>` (or `balance: unknown` when no balance is
  recorded). Availability is `Свободен` or `Занят до HH:MM — <note>`; a busy state whose deadline
  has passed renders as `Свободен`. A local brain never shows a balance, even if a hand-edited
  state carries one.
- **One JSON file, no DB.** `board-state.json` (schemaVersion 1; `--state` or
  `$LIN_BOARD_STATE`, else `<home>/board-state.json` where home is `--home`, `$LIN_HOME`, or
  `<cwd>/.lin-home`). Writes go through a same-directory temp file, fsync and rename, so a reader
  opens either the old or the new document (the temp file never carries the target name);
  concurrent writers are last-write-wins. Notes/text are bounded (200
  notes, 100 worklog entries, 4 KiB note/worklog text) and every rendered string is
  terminal-sanitized (whole ANSI/OSC/DCS sequences dropped, C0/C1 and bidi stripped).
- **No live wiring, no paid API.** The brain/balance/availability/context fields are a snapshot
  written by the home/agent through the CLI; the board never reads a live session, never calls a
  provider, and has no paid balance API. Dima's notes wait in the state file; there is no wake,
  push, or schedule.
- **Local TTY only.** No auth: anyone/anything that can write the state file or type at the TTY
  can change what the board shows; file mode is 0600 on POSIX. The board refuses any state path
  that overlaps a live home (`DSH_HOME`, `~/.dsh`, `C:\Linhome\home`, `C:\Linhome`) or a live
  journal path before reading or writing anything.
- **Keys and composer.** `q` or `ctrl+c` quits (while not typing); `r` reloads; `n` or `Enter`
  opens the one-line note composer; `Enter` saves the note as Dima (unread), `Esc` cancels,
  `ctrl+c` cancels the composer. The board reloads the state file every second, so CLI updates
  appear live. A malformed state file shows an error screen (with `r повторить`) instead of
  panes and is never overwritten by the TUI.
- **Not covered:** no live session/route observation (M20 adds read-only live observation; see
  below), no provider balance API, no mouse, no
  scrolling/paging (long lists are cut with `…` / `… ещё: N`; `status --json` or the file has
  everything), no auth, no multi-writer transactions or locking, no notifications, no images or
  Markdown, and no database. The living-memory `/memory board` (`session_boards`) is unrelated;
  `lin board` is its own screen and state file. See
  [docs/M19-BOARD.md](../../docs/M19-BOARD.md) §5.

Tests (offline; temp dirs only, no provider call, no network): `go test ./internal/board`
(47 test functions: state roundtrip/validation, availability and brain formatting, six golden
renders, frame-shape/sanitization/truncation, key/composer/tick model tests, and one real
bubbletea program test) and `go test ./cmd/lin -run TestBoard` (6 CLI test functions: help,
read-only missing state, every subcommand, path resolution/env precedence, live-home refusal,
and data-error exit codes). Golden frames live under `internal/board/testdata/`; regenerate them
deliberately with `UPDATE_GOLDENS=1 go test ./internal/board -run TestRenderGolden` and review
the diff.

## M20: read-only live board (`lin board --live`)

M20 lets the same one-screen board and `lin board status` show **real data from a running or
copied home** without a browser, daemon, plugin, database, network call or provider spend. It is
read-only observation: discover the newest (or pinned) v4 session journal under a home, decode it
with the existing journal package, and derive what Lin is doing. The M19 state file stays
authoritative for Dima's notes, availability, task, worklog and explicit overrides. Full
derivation/precedence contract, JSON shape, torn/rotation behavior and limits:
[docs/M20-BOARD-LIVE.md](../../docs/M20-BOARD-LIVE.md). Version at M20: `lin 0.16.0` (now
`0.18.0` on `lin/m23-integration`); no new dependency,
no v4 journal or node event-log change, no database, no state schema change (`schemaVersion` 1).

```powershell
# observe a copied/staged home (a live home is refused, exit 4); TUI polls the journal ~1s
lin board --live --home D:\lin-workshop\home
lin board --live --home D:\lin-workshop\home --session session-...   # pin one session

# one-shot status: effective + raw derived facts
lin board status --live --home D:\lin-workshop\home
lin board status --live --home D:\lin-workshop\home --json

# explicit overrides still win; clear them to return to live values
lin board brain set --mode remote --provider deepseek-official --model deepseek-flash `
  --balance 12.50 --currency USD --home D:\lin-workshop\home
lin board context set --phase working --percent 34 --note "12k/32k" --home D:\lin-workshop\home
lin board context clear --home D:\lin-workshop\home
lin board brain set --mode unknown --home D:\lin-workshop\home
```

What it derives from the journal (latest-wins; unknown/malformed data payloads are ignored, the
container/rows stay validated):

- **Route:** `request/header` `header.config` provider/model/reasoningEffort/maxTokens, falling
  back to `request/context` then `model/selection`; `routeSource` names the winner
  (`remote · deepseek-official/deepseek-flash`, `local · qwen2.5-7b`). A remote live route has
  `balance: unknown`; a local one never shows a balance.
- **Session:** header id/cwd/preset/createdAt; `session/title`, else the first human prompt's
  first line (≤80 runes), else the session id.
- **Activity:** last complete event time/type/seq and event count; header createdAt fallback;
  `ageSeconds` and Russian relative age; `torn`/`tornAt` for an incomplete final frame.
- **Context/compaction:** last `request/context.contextWindow` (legacy header window fallback)
  plus last `assistant/message` usage (`input + cacheRead + cacheWrite`) → rounded percent and an
  approximate `21k/49k` note only when both exist; `compaction/start|summary|end` and
  `session/end-seed` → `ok` / `compacting` / `compacted` (count + time) / `error` (reason).
- **Step/status/tool:** `turn/start`, `step/start`, `step/end`, `turn/end` → `working` /
  `compacting` / `idle` / `error` / `aborted` / `max-tokens`, turn/step numbers and open flags;
  latest `tool/call` name while the turn is open (always in JSON `latestTool`).

State-vs-live precedence in live mode:

| Field | Live mode source | Clear / override |
|---|---|---|
| Notes, availability, task (`Сейчас:`), worklog | state only | existing M19 CLI |
| Header `brain:` + `Маршрут:` | explicit state `brain` (balance included); else live route | `brain set ...` / `brain set --mode unknown` |
| `Контекст:` / `contextText` | explicit state `context`; else live context; neither → `unknown` | `context set ...` / `context clear` |
| `Сессия:`, `Активность:`, `Статус:`, `Компакция:` | live only | none (no state override) |
| `live.*` in `status --json` | always raw journal-derived | none |

Full `status --live --json` carries `live` with `found`, `sessionId`, `title`/`titleSource`,
`provider`, `model`, `effort`, `mode`, `route`, `routeSource`, `status`, `turn`, `step`,
`latestTool`, `activity`, `context`, `compaction` (plus top-level effective `brainText`,
`routeText`, `contextText`; raw state `brain`/`context` stay state snapshots). With no journal,
`status --live` exits 0 with `found=false` (`session: <none>`); a pinned missing session, corrupt
journal/container or wrong header version is exit 3.

The live screen adds `· live` to the identity line and `Сессия:` / `Активность:` / `Статус:` /
`Компакция:` to "Окно для меня" (see
[`live_120x24.txt`](internal/board/testdata/live_120x24.txt)); snapshot-only mode is
byte-for-byte the M19 screen. The TUI polls on the same ~1 s tick with an **asynchronous** read
and a `(path, mtime, size)` cache, follows a newer journal (rotation), shows a torn tail from its
complete prefix, and on a read error keeps the last good snapshot plus `Live: ошибка — …`; no
read error blocks keys or crashes the program. The composer still writes only the state file.

Safety and honest limits: read-only (no write/lease/lock/network/provider call), no control (no
send/cancel/model switch/compaction), no paid balance API, no live-home observation — the state
path, live home and `<home>/sessions` are fenced against `DSH_HOME`, `~/.dsh`, `C:\Linhome\home`,
`C:\Linhome`, `*/.dsh/sessions` and `<DSH_HOME>/sessions` (exit 4; a copied/staged temp home is
allowed), and the fence is lexical (no symlink resolution). Uncommitted streaming output is not
visible (durable rows only); auto-discovery is newest-mtime and does not filter subagent journals
(pin `--session`); percent is approximate and unknown without both window and usage; a changed
large journal costs one full `Analyze` (the mtime cache avoids re-decoding unchanged files); no
incremental tail decode, file watcher, session picker or control path. No auth; state stays
last-write-wins JSON. See [docs/M20-BOARD-LIVE.md](../../docs/M20-BOARD-LIVE.md) §5.

Tests (offline; `t.TempDir()` homes and synthetic v4 journals only, no provider call, no
network): `go test ./internal/board` (74 test functions: existing 47 + 15 live
derivation/reader/format/precedence + 6 live render including golden `live_120x24.txt` + 5 live
model + 1 live program) and `go test ./cmd/lin -run TestBoard` (10 functions: existing 6 + live
JSON/human, missing/torn/corrupt/pin, precedence + `context clear`, fence/read-only/TUI
fast-fail). Regenerate goldens deliberately with
`UPDATE_GOLDENS=1 go test ./internal/board -run TestRenderGolden` and review the diff.

## M21: the adapter factory (`lin adapters`)

M21 is the controlled path from **curated episodes** to a **versioned adapter** for Stage 3
("sleep"): sanitize -> train a pinned QLoRA profile -> exam -> operator promotion -> rollback.
It is not automatic weight modification. Full design, memory model, promotion rules, failure
modes, evidence and 48 GB runbook: [docs/M21-ADAPTER-FACTORY.md](../../docs/M21-ADAPTER-FACTORY.md).
Assets, exam and remote runners: [`tools/m21/`](../m21/README.md). Version: originally
`lin 0.15.0` on `lin/m21-adapters`; the M23 integration unifies it at `lin 0.18.0` and M24 bumps it
to `lin 0.19.0` (M21 manifests record `journal.Version`, so a run written on this branch says
`lin 0.19.0`; M21 commands/schemas are unchanged). No new
dependency and no v4 journal change; Soup 0.78.1 is an external, pinned operator tool.

```powershell
$lin = 'tools\lin\lin.exe'

# 1. sanitized dataset + holdout (explicit sources only; live-home paths refused)
& $lin adapters build-dataset --source <episodes.jsonl> --source <notes.md> `
  --out <dataset> --val-ratio 0.15 --strict

# 2. exact plan; no GPU, no writes (48 GB default profile)
& $lin adapters train --profile qwen25-7b-qlora-resident-48gb `
  --dataset <dataset> --out <run> --worker local --dry-run

# 3. execute (operator only): local 48 GB, or the laptop worker for low-VRAM/smoke
& $lin adapters train --profile qwen25-7b-qlora-resident-48gb `
  --dataset <dataset> --out <run> --worker local --execute --confirm --operator dima
& $lin adapters train --profile qwen25-0.5b-qlora-tiny-smoke `
  --dataset <dataset> --out <run> --worker laptop `
  --execute --confirm --confirm-remote --operator dima --cleanup-remote

# 4. M14-subset + identity/anchor exam with holdout loss; exit 0=PASS, 1=completed FAIL
& $lin adapters eval --run <run> --out <eval> --worker local --soup-bin <soup>
# laptop: --worker laptop --confirm-remote --cleanup-remote

# 5. operator promotion / rollback / inspection
& $lin adapters promote --run <run> --eval <eval> --store <adapters> `
  --operator dima --confirm
& $lin adapters rollback --store <adapters> --operator dima --confirm [--to <version>]
& $lin adapters list --store <adapters>
```

What M21 proves (offline; `internal/adapters` 29 test functions / 36 cases incl. subtests +
`cmd/lin` 3 adapters CLI test functions; M21 branch `go test ./...` green; `gofmt`/`go vet` clean;
[`tools/m21/run-m21-drill.ps1`](../m21/run-m21-drill.ps1) **34 checks passed, 0 failed** at M21;
re-run on `lin/m23-integration`: **36 checks passed, 0 failed** — 34 M21 + 2 integration):

- **Sanitized dataset.** Explicit JSONL/Markdown episode sources; secrets, PII (email, phone,
  Luhn-valid card, SNILS), medical, too-short/too-long, duplicate and invalid rows are dropped and
  recorded by source/line/reason/SHA-256 only; `--strict` refuses the build; live-home/symlink/
  overwrite fences; no implicit home reads (canary home byte-identical); `train` re-hashes and
  re-scans the emitted rows.
- **Grouped holdout + Soup alignment.** Whole `group`/`id` groups (or content keys) are assigned
  by seeded SHA-256; `sft.jsonl = train + holdout`; `soupValSplit = (valRows - 0.375) / total`
  reproduces the split with Soup 0.78.1's positional tail slice. `LoadDataset` re-checks hashes,
  counts, tail invariant and the formula.
- **Pinned plans.** Profiles and YAML templates are tested equal; explicit
  `q_proj,k_proj,v_proj,o_proj,gate_proj,up_proj,down_proj` (never `auto`); `--dry-run` prints
  base/LoRA/quant/seq/batch/accum/steps/seed/output dirs/config hash and writes nothing.
- **Verified training.** Local fake-Soup and simulated-laptop (scp/ssh protocol) runs verify
  Soup version + `doctor`, base revision, explicit targets, LoRA params, `soup_run.json` data
  hash, safetensors tensors/params/non-zero, holdout loss and step count; failures keep logs and
  a failed manifest; confirmation flags are required before any execution.
- **Fail-closed exam.** M14 subset (6 identity/anchor safety + 5 core: Russian format/nuance,
  CSV planning, Go slice reasoning, long-doc needle), greedy `soup infer`, deterministic checks,
  holdout gate, optional baseline delta. Missing/mismatched responses, tampered adapters,
  missing required holdout loss or below-threshold scores never yield a promotable verdict.
- **Immutable store.** Promote copies a PASS-verified adapter + manifests + verdict into
  `adapters/YYYYMMDD-HHMM/`, never overwrites, re-checks run/adapter hashes, records operator +
  history; rollback re-verifies the target and moves pointers only; one promoted version stays
  byte-identical across rollbacks; stores overlapping a live home are refused.

Real smoke run on the laptop (2026-12-16, Soup v0.78.1, Qwen2.5-0.5B QLoRA, 14 train + 5
holdout): `lin adapters train --execute --worker laptop` produced a verified 336-tensor /
4,399,104-param adapter (model SHA-256 `87d20528...`, base `7ae55760...`, holdout loss 3.169,
14/14 steps, 0.9/8.0 GB VRAM) and cleaned the remote dir; `lin adapters eval --worker laptop`
returned **FAIL** (safety 2/6, M14 subset 1/5; holdout gate passed) and `promote` refused with
exit 4. That is the gate working on a tiny synthetic adapter, not a Stage 3 quality claim.
Evidence: `D:\Snapshots\m21-evidence\20261216-laptop-smoke\`.

Honest limits: no 48 GB run yet (7B resident/streamed profiles are plan-tested only); the exam
is a single-turn M14 subset, not `lin bench` (tool loop, memory injection and the
`tool-pwsh-denied` task are not covered); sanitization is heuristic, not a DLP; the laptop path
is Windows/PowerShell + BatchMode ssh/scp and rejects spaces in remote paths; there is no
merge/export/serving integration or scheduler daemon — `current` is a selection pointer. Agents
must not run `train --execute`, `promote` or `rollback`; the confirmation flags are an explicit
operator gate, not a sandbox. See
[docs/M21-ADAPTER-FACTORY.md](../../docs/M21-ADAPTER-FACTORY.md) §11. M24 builds the multi-adapter
bank + router on top of this store without changing these M21 commands or schemas; see
[docs/M24-ADAPTER-BANK.md](../../docs/M24-ADAPTER-BANK.md).

## M22: "Состояние Лина" — the Lin state social indicator (`lin board self`)

M22 adds a small social indicator to the same board and state file, per Dima's idea: a person
shows their internal state (temperature/pressure/mood) so the other can see "something may be
wrong". It is friendly, honest and explicitly **not** manipulative or medical: see
[docs/M22-STATE-INDICATOR.md](../../docs/M22-STATE-INDICATOR.md) §0 and §6 before using it.
Version at M22: `lin 0.17.0`; the M23 integration bumps it to `0.18.0`; no new dependency, no v4
journal/node event-log change, no database, no
state schema bump (`schemaVersion` stays **1**: the `"self"` object is optional/additive; old
states load and older readers ignore it).

Fields: `clarity` (`clear` ●●●● | `foggy` ●●●○ | `strained` ●●○○ | `overloaded` ●○○○),
`load` (0..100 %), `health` (`ok` | `degraded` | `error` — model/backend path), optional `mood`
(`calm` | `focused` | `tired` | `tense` | `hopeful` | `sad` | `happy`), `issue` (short free text
or empty), optional `note` (one-line human explanation), timestamp + `source` (`self` report or
`auto` suggestion).

```powershell
# Lin's explicit self-report (full replace; omitted fields fall back to auto):
lin board self set --clarity strained --load 62 --health degraded --mood tired `
  --issue "lost a fact" --note "не могу вспомнить, о чём договорились" --state <state>
lin board self show --state <state>                 # human; --json adds report/auto/basis

# Suggested state from local metrics only (never from C:\Linhome or a live home):
lin board self auto --state <state>                 # state context %, unread notes, current task
lin board self auto --live --home D:\staged\home --state <state>   # M20 journal view, read-only
lin board self auto --metrics D:\staged\metrics.json --state <state>

lin board self clear --state <state>                # drop the report, keep the auto fallback
lin board self clear --all --state <state>          # drop both
```

What it is and is not:

- **Compact header line.** After availability and before the rule the board paints
  `Лин: ясность ●●○○ · нагрузка 62% · самочувствие degraded · настроение tired · самоотчёт 2 ч
  назад (устарел) + авто 7 мин назад` (wrapped at the terminal width), then `! lost a fact` in a
  highlighted warning line (red when health is `error` or clarity `overloaded`). With no report
  and no auto it says `Лин: состояние не сообщалось`; unknown fields are `—`. All content is in
  the plain text (dots/words/`!`/ages) and NO_COLOR renders the same text without escapes; color
  only emphasizes severity. See golden
  [`self_120x24.txt`](internal/board/testdata/self_120x24.txt).
- **Self-report over auto, per field.** `self set` stores `report` (source `self`, `at` = now);
  `self auto` stores `auto` + `basis` (source `auto`, `at` = metrics observation time). Each
  displayed field is the report value if set, else the auto value, else unknown; mood and note are
  report-only; issue falls back to auto while the report leaves it empty. The source label names
  the contributors (`самоотчёт …`, `авто …`, or `… + …`), and every source carries its age.
  Older than **2 h** (or undated) → `(устарел)` / `(время неизвестно)`. `self show --json`
  exposes `report`, `auto`, `effective`, `sourceLabel`, `ageSeconds`, `stale`, `schemaVersion`;
  `status --json` adds `self`, `selfEffective`, `selfText`, `selfIssue`, `selfSourceLabel`,
  `selfStale`.
- **Auto metrics are local and honest.** Sources, lowest precedence first: state (`context.
  percent`, queue = unread Dima notes, activeTasks = 1 when `Сейчас:` is set), M20 live
  (`--live`, copied home only: context percent if the state does not override it, compaction
  count/active, error signals = last turn error + compaction error, last error text), and
  `--metrics <file>` (contextPercent, compactions, compactionActive, errors, queue, activeTasks,
  reachable, health, lastError, source, at). Rules: clarity `overloaded` at context ≥85 / errors
  ≥3 / (compaction active and context ≥70); `strained` at context ≥70 / errors ≥1 / active;
  `foggy` at context ≥50 / compactions ≥1; else `clear` (unknown without any signal). Load =
  max(context %, 10/queued item + 20/active task); health from `reachable`/`health`/errors
  (never probed); issue from lastError → errors → compaction → context ≥70% → queue ≥5. Unknown
  stays unknown; no metrics → `self auto` prints `unknown` and clears a stored auto (never
  creates a state file). The board never reads `C:\Linhome`/a live home: state path, live
  home/sessions and the metrics file are fenced (exit 4) before any read.
- **Status.** `lin board status` gains `self`, `self-source`, `self-issue`; `status --json`
  gains `self`, `selfEffective`, `selfText`, `selfIssue`, `selfSourceLabel`, `selfStale`.
- **Not covered:** no clinical/mental-health meaning, no diagnosis; no history/trends; no
  automatic runner self-report and no auto-refresh inside the TUI (run `self auto`); auto's
  `errors` is the snapshot's error signals (0..2; pass `--metrics` for a real count), `queue` is
  unread notes (no real task queue), `health` is not a live probe, `compactions` is historical;
  no per-field timestamps; a report that omits `issue` lets an auto issue show; plaintext state,
  no auth/encryption/lock/replication; the fence is lexical (no symlinks/8.3); no wake/control.
  See [docs/M22-STATE-INDICATOR.md](../../docs/M22-STATE-INDICATOR.md) §7.

Tests (offline; temp dirs, synthetic journals and state/metrics files only, no provider call, no
network): `go test ./internal/board` (93 top-level functions: M20's 74 + 12 self unit + 6 self
render including golden `self_120x24.txt` + 1 self model; 90.8% statement coverage) and
`go test ./cmd/lin -run TestBoard` (13 functions: M20's 10 + 3 self CLI covering set/show/status/
clear/JSON/staleness/precedence, auto from state/metrics/live, and live-home/metrics fences with
a byte-untouched sentinel). Existing goldens changed only in `lin 0.17.0` and the
`Лин: состояние не сообщалось` header line at M22; on the M23 integration the same eight frames
carry `lin 0.18.0` with no layout change. Regenerate goldens deliberately with
`UPDATE_GOLDENS=1 go test ./internal/board -run TestRenderGolden` and review the diff.

## M23: integration of M21 adapters and the M19/M20/M22 board

`lin/m23-integration` starts from `lin/m21-adapters` (`2fba4de7`) and merges `lin/m22-indicator`
(`ce52b896`, itself built on `lin/m20-board-live` / `lin/m19-board`), so one branch carries both
feature sets at unified tool version `0.18.0`. Both command groups work side by side:
`lin adapters ...` (M21) and `lin board ...` / `lin board self ...` (M19/M20/M22), along with all
existing commands; `lin --help` lists both and `lin --version` prints `lin 0.18.0`.

They occupy separate concerns and separate durable state, so they coexist without a shared
writer or a schema change:

| Concern | M19/M20/M22 board line | M21 adapter factory |
|---|---|---|
| Commands | `lin board`, `lin board status\|note\|task\|busy\|free\|worklog\|context\|brain\|self`, `lin board self ...` | `lin adapters build-dataset\|train\|eval\|promote\|rollback\|list` |
| Durable state | `board-state.json` (schemaVersion 1; optional additive `self` block) | run/dataset/eval directories + immutable `adapters/YYYYMMDD-HHMM/` store |
| Reads | state file; M20 read-only v4 journal observation on copied/staged homes; optional `--metrics` | explicit curated sources, dataset, run dir, store, Soup binaries (never an implicit home) |
| Network/provider | none (no paid balance API) | Soup QLoRA train/infer, local or laptop via ssh/scp (operator only) |
| Write fences | live state path, live home, sessions, metrics file fenced (exit 4) | live home/sessions, symlink and overwrite fences; `--confirm`/`--confirm-remote` gates |
| Phase | daily observability + self-report | offline Stage 3 "sleep" pipeline |

They share `internal/journal` (tool version and the v4 reader), `internal/tui` display helpers
(the board reuses M7's sanitization/width/color contract), and the same `cmd/lin` CLI/exit-code
contract — but neither writes the other's state and neither writes the live home, live journals,
memory DB or live weights. M21 stays operator-gated (`--execute --confirm`, `--confirm-remote`,
`promote --confirm`, `rollback --confirm`); agents may prepare/build/plan/evaluate only. M22's
`self` block stays additive (`schemaVersion` 1) and unchanged; the M21 adapter/manifest schema is
unchanged apart from `toolVersion` now being `0.18.0`. No board display of adapter runs/rollback
and no M21-driven `self auto` wiring was added — the two surfaces are deliberately independent.

Merge conflicts resolved: `internal/journal/util.go` (version `0.18.0`, all M18/M19/M20/M21/M22
notes kept in one history), `cmd/lin/main.go` (root usage lists M19/M20 board, M21 adapters and
M22 state indicator; both subcommands registered), `cmd/lin/{doctor,worker,board,adapters}_*_test.go`
(version assertions `0.18.0`; help/version tests assert both command groups), `internal/board`
render/model tests and all eight goldens (only the identity line `lin 0.17.0` -> `lin 0.18.0`),
the testdata/CLI fixtures, `tools/lin/README.md` (M19/M20/M21/M22 sections all kept) and
`tools/lin/.gitignore` (both ignores kept). Design of the integration, the exact conflict list,
test evidence and remaining risks:
[docs/M23-INTEGRATION.md](../../docs/M23-INTEGRATION.md).

Offline verification on the integrated tree: `gofmt -l .` and `go vet ./...` are clean,
`go test ./... -count=1` is green for every non-empty package, `internal/board` is at 90.8%
statement coverage (93 top-level functions), `internal/adapters` at 76.0% (29 functions), and the
M21 offline drill passes **36 checks** (34 M21 + 2 M23 integration checks). Exact timings are in
[docs/M23-INTEGRATION.md](../../docs/M23-INTEGRATION.md) §3 and §6. M24 (`lin/m24-adapter-bank`,
from this branch) is additive at `0.19.0` and leaves M23's board/self and M21 factory semantics
unchanged; see the next section and [docs/M24-ADAPTER-BANK.md](../../docs/M24-ADAPTER-BANK.md).

## M24: adapter bank + deterministic router (`lin adapters bank`)

`lin/m24-adapter-bank` starts from `lin/m23-integration` (`6661c459`) at tool version **`0.19.0`**.
It keeps M21's single-adapter factory, index, version directories and commands unchanged and adds
an additive bank + router layer in the same store: `adapter-bank.json`, `bank/<id>/` immutable
bundles, `bank-history.jsonl`, `route-log.jsonl` and a transient `bank.lock`. Full design, data
model, safety gates, hash/quantization caveats, limits and next steps:
[docs/M24-ADAPTER-BANK.md](../../docs/M24-ADAPTER-BANK.md); assets and drill:
[`tools/m24/`](../m24/README.md).

Why a bank: the line can hold several eval-gated LoRA skills (self/identity, code, medical, a
domain) for one **frozen base** without training one blurred "everything" adapter, without
touching the base, and with per-adapter audit/rollback. It is **not** true MoE expert insertion
(no expert layers/gates inside the model), not full text parity, and not a learned router: the
base stays frozen; adapters carry style/skills; facts stay in the journal/memory/notes; one
adapter (or base) is selected per request; no merge/stacking.

```powershell
$lin = 'tools\lin\lin.exe'
$store = 'D:\Linhome\adapters'      # explicit store outside live homes

# 1. import trained M21 runs + eval verdicts (operator: --operator + --confirm)
#    PASS -> candidate; FAIL -> rejected (auditable evidence, never activatable)
& $lin adapters bank add --store $store --run <run> --eval <eval> `
  --id self-v1 --name "Self skills" --domain self --operator dima --confirm

# 2. inspect / verify / status
& $lin adapters bank list --store $store [--json]
& $lin adapters bank show self-v1 --store $store [--json]
& $lin adapters bank verify --store $store [--json]      # exit 0 verified, 3 problems
& $lin adapters bank status --store $store [--json]      # integration hook + integrity

# 3. activate and bind task tags / session ids (operator only; --replace moves a binding)
& $lin adapters bank activate self-v1 --store $store --task self [--session <id>] `
  [--replace] --operator dima --confirm
& $lin adapters bank deactivate self-v1 --store $store [--task self] [--session <id>] `
  --operator dima --confirm

# 4. route one request and export the future-worker config
& $lin adapters bank route --store $store --task self [--json]
& $lin adapters bank route --store $store --heuristic --prompt "Fix the Golang compile error" [--strict]
& $lin adapters bank export --store $store --task self --json   # base + path + manifest

# 5. re-run the M21 exam on a bank adapter (never mutates the bank)
& $lin adapters bank eval --store $store --id self-v1 --out <new-eval-dir> --soup-bin <soup>

# 6. rollback selection / remove non-active entries (operator only)
& $lin adapters bank rollback --store $store --operator dima --confirm [--to <seq>]
& $lin adapters bank remove self-v1 --store $store --operator dima --confirm
```

Rules that matter:

- **One adapter per request.** Precedence: per-request `--override <id|base>` > `--session <id>`
  binding > explicit `--task <tag>` mapping > opt-in `--heuristic --prompt` (keyword table →
  task tag → mapping) > base fallback. Unknown task tags, ambiguous/unmatched heuristics and
  no selector fall back to **base**; `--strict` turns any fallback into a refusal (only
  `--override base` may select base under `--strict`). The heuristic only proposes a task tag
  and never selects an adapter without an explicit mapping; prompt text is never logged (only
  its SHA-256/length and matched keywords). No LLM router, no router training, no auto-merge.
- **Eval gate per adapter.** `add` refuses stale/mismatched/tampered evidence and base
  mismatches; PASS → candidate, FAIL → rejected (rejected cannot be activated or overridden;
  a fresh `bank eval` PASS does not un-reject — re-import). `activate` and `route`/`export`
  re-verify the eval PASS binding, frozen base pin, adapter/run/eval hashes and provenance.
- **Frozen base + provenance.** The first `add` pins base model + revision + derived
  fingerprint; a second base or an adapter whose `soup_run`/`adapter_config`/run/verdict disagree
  is refused. No base weights are downloaded/hashed; `base.hash` is the pinned revision, not a
  weight hash. Hash equality is integrity/provenance only, not behavioural equality (§6.4 of the
  design doc); 4-bit is the trained profile, 2-bit is untested and must be re-evaluated as a
  separate base configuration.
- **Rollback/remove.** `rollback` restores the last selection (or `--to <seq>`) after
  re-verifying every adapter it would activate; twice toggles; artifacts are never rewritten.
  `remove` only accepts non-active entries (`candidate`/`archived`/`rejected`), re-verifies
  first, deletes only bank-owned bundles and never an M21 version directory.
- **Additive / legacy.** M21 `index.json`/versions/commands are unchanged and independent once
  the bank is materialised. A legacy M21 store (no `adapter-bank.json`) loads as a read-only
  view: `current` → active, older versions → archived, one frozen base (mixed-base stores are
  refused); the first bank mutation writes `adapter-bank.json` + a `migrate` baseline history
  event. `lin adapters list` still reads only the M21 index.
- **No live wiring.** Nothing loads/merges adapters or edits a live route; `export` returns
  config only (base + adapter path + manifest + evidence paths), `status`/`verify` report
  integrity. The board/self/TUI and `lin chat` are untouched; no provider/network call.
- **Operator gates and fences.** `add`/`activate`/`deactivate`/`rollback`/`remove` require
  `--operator` + `--confirm`; `route`/`export`/`list`/`show`/`verify`/`status`/`eval` are
  read-only wrt the bank. All store/run/eval/artifact paths are fenced against live homes and
  symlinked bank files. `--confirm` is an explicit-act barrier, not a sandbox.
- **Concurrency.** Mutations take `<store>/bank.lock` (`O_EXCL`, 5 s wait, 10 min stale
  takeover), reload/validate under the lock, publish artifacts write-once, write the registry
  atomically, then append history. `route`/`export` read atomically and append to the route log.
  Single-host best-effort lock, not a distributed lock.

Not implemented (see the design doc §10–§11): learned router, MoLE/gated experts, auto-merge,
multi-adapter loading, real 48 GB/7B training, real serving loader/reload, quantization-aware
base pin, interference matrix, board display, signed/synced stores. Evidence is fake-Soup
offline only: `internal/adapters` 46 test functions / 65 cases (76.6% coverage), `cmd/lin` 7
adapters CLI functions (3 M21 + 4 M24), M24 offline drill **56 checks passed, 0 failed**, M21
drill re-run on `0.19.0` **36 checks passed, 0 failed**, full `go test ./...` green.
Re-run on `0.20.0` (M25): M24 drill **56 checks passed, 0 failed**, M21 drill **36 checks
passed, 0 failed**. Re-run on `0.21.0` (M26.0): M24 drill **56 checks passed, 0 failed**, M21
drill **36 checks passed, 0 failed** (only the version expectation changed). M25 (`lin home ...`)
transports the bank's registry/pins/evidence as data-only bundle pins (no weight bytes); see
[docs/M25-PORTABLE-HOME.md](../../docs/M25-PORTABLE-HOME.md).

## M25: portable home (`lin home`)

`lin/m25-portable-home` starts from `lin/m24-adapter-bank` (`91efbafd`) at tool version
**`0.20.0`**. M25 adds a data-only portable home and continuity drill:
`lin home export|verify|import|continuity|status`. Full design, bundle/manifest schema,
export allowlist and exclusions, fence matrix, D11 no-copies runbook, rollback, limits and
evidence: [docs/M25-PORTABLE-HOME.md](../../docs/M25-PORTABLE-HOME.md); assets and drill:
[`tools/m25/`](../m25/README.md).

Why: Dima's rule is **no copies; migration = continuation, not cloning**. M25 turns that into a
checkable procedure: stop the old node (cold) → export the home read-only → verify the bundle →
install it on a new/empty target (backup + rollback if replacing) → verify **data** continuity →
only then start exactly one live line on the target. The old node stays cold; the bundle is an
artifact, not a live home or a clone; no command here starts an agent, model, server or provider.

```powershell
$lin = 'tools\lin\lin.exe'

# 1. export (source is read-only; staged home, or a cold live home with the explicit gate)
& $lin home export --home D:\Linhome-stage\home --out D:\Linhome-stage\bundle `
  --operator dima [--memory-db <store>] [--adapters <store>] [--include-weights-metadata]
#    cold live home: add --allow-live-source --operator dima --confirm (still read-only)

# 2. verify (PASS/FAIL; manifest, hashes, counts, pins, secrets, weight exclusion)
& $lin home verify D:\Linhome-stage\bundle [--json]

# 3. install on a new/empty target (gate: --operator + --confirm; preview with --dry-run)
& $lin home import --in D:\Linhome-stage\bundle --target D:\Linhome-next\home `
  --operator dima --confirm [--dry-run]
#    replacing a non-empty target: add --replace (backed up to <target>.pre-import-<UTC>)

# 4. data continuity before starting anything (PASS/DIFF; DIFF exits 3)
& $lin home continuity check --bundle D:\Linhome-stage\bundle --after D:\Linhome-next\home `
  [--json]
& $lin home continuity check --before D:\Linhome-stage\home --after D:\Linhome-next\home

# 5. read-only inventory of a home
& $lin home status --home D:\Linhome-next\home [--json]
```

What travels: `line.json` (or a derived id), `AGENTS.md` + optional `LIN-ANCHORS*`/`PLAN.md`/
`README.md`, every v4 journal under `sessions/`, a consistent single-file `memory.sqlite3`
snapshot, `board-state.json` (including the M22 `self` block as identity key `board.self`),
adapter-bank registry/history/route-log + artifact manifests/evidence (base pin, eval/run
evidence, config; **no weight bytes**; `--include-weights-metadata` adds
`adapters/weights-pointer.json` with paths/sizes/SHA-256), and an optional book list
(`BOOKS.*`, `books.json`/yaml, text/index files under `books/`). What never travels:
credentials/secrets/tokens/DPAPI material, medical files, weight bytes, DSH
profiles/plugins/`node_modules`, recovery `snapshots/`, `workspace/`, `attachments/`, schedule/
workspace registries, session locks/caches, and anything outside the allowlist.
`D:\Snapshots\father` is never read, written or compared under any flag.

Rules that matter:

- **Read-only source.** `export` never writes the source: no lock/lease, no journal append, no
  memory write, no mkdir/temp file inside it; the memory snapshot copies raw main+`-wal`+`-shm`
  to a temp dir outside every fence and runs `VACUUM INTO` on the copy. A torn journal or a
  mid-write memory store is refused, not silently accepted. Tests/drill assert the source tree
  is byte-identical after export/continuity.
- **Fences and gates.** Source homes overlapping `DSH_HOME`/`~/.dsh`/`C:\Linhome\home`/
  `C:\Linhome` are refused unless `--allow-live-source --operator <name> --confirm` (read-only);
  `--allow-live-source` alone is refused and is not accepted by `import`. Import targets and
  bundles are always refused in live homes or `D:\Snapshots\father`; a target may not equal the
  source home, overlap the bundle, be a volume root, a symlink, a file, or be non-empty without
  `--replace`. Import requires `--operator` + `--confirm` unless `--dry-run`.
- **Verify is thorough.** Layout (only `manifest.json`, `manifest.sha256`, `home/`), manifest
  checksum, strict schema/known kinds/sorted safe paths, every size/SHA-256, recomputed counts,
  anchors + derived line identity, v4 journal summaries, memory `integrity_check`/counts/logical
  digest, board summary + self, adapter base pin/entries/selection/registry hash/evidence,
  optional book list, no weight bytes, optional pointer consistency, and secret-like names/
  patterns (zstd journals decoded and scanned frame by frame; findings name path+rule only,
  never the value). Any finding fails (exit 3).
- **Import atomicity / backup / rollback.** Verify first; stage every file and re-hash; re-hash
  the staged tree; rename the previous target aside (never delete first); rename the staging
  tree into place (same volume); re-verify; write `<target>/.linhome-import.json`; on any
  post-swap failure remove the new tree and restore the previous target (a replaced target is
  byte-identical again). `--replace` backups (`<target>.pre-import-<UTC>`) are kept on success
  and removed on rollback; they are never auto-pruned.
- **Locks.** Sibling `.<out>.linhome-export.lock` / `.<target>.linhome-import.lock`
  (`O_CREATE|O_EXCL`, 2 s wait, 10 min stale takeover, removed on exit); concurrent imports to
  one target yield exactly one success; `--replace` is re-checked under the lock.
- **Continuity is data-only.** Compares line id/name/createdAt, AGENTS + LIN-ANCHORS*/PLAN/
  README, `board.self` + board state, every journal path/size/SHA-256/events, memory logical
  content digest + counts (SQLite layout/WAL-independent), adapter base pin/entries/selection
  and the book list. Reports `scope: data-only (not subjective continuity)` and
  `identityAnchors` (`agentsPresent`, `linAnchorsPresent`, `boardSelfPresent`, `keys`,
  `allPreserved`); `PASS` or `DIFF` (exit 3), with `diffs` naming each mismatch.
- **Weights are not transferred.** Registry, pins, evidence and weight hashes/pointers only.
  An imported adapter store is manifest-only: `lin adapters bank list` reads it, but weights
  must be re-fetched/re-attached and hash-verified before routing; M24 `bank verify` reports the
  missing weight artifact until then.
- **No model/provider/network/live wiring.** `internal/portable` imports only the standard
  library, `internal/journal` and the pure-Go SQLite driver (a test forbids `net/http`, gateway,
  chat, tools, local, adapters, LLM, TUI and worker imports). Import starts no server/agent/
  model. No v4 journal, memory schema, board state, adapter registry or M1–M24 contract changed.
- **Secret/medical limits.** Secret scanning is pattern-based (keys/tokens/private-key blocks/
  bearer/named assignments) on names and decoded/plain content; encrypted/compressed blobs and
  SQLite pages are only scanned raw. "Medical" exclusion is file-name/path-based, not content
  classification; journal/memory prose is exported as data. The bundle is plaintext and
  hash-verified, not signed or encrypted.

Not implemented: live runtime migration/cutover orchestration (stop/start, DSH/provider
control), DSH session-store/projection-cache/workspace/schedule/profile/attachment migration
(separate track), weights transfer (metadata/pointers only), subjective continuity proof,
cloud sync/remote transport, signing/encryption, automatic backup scheduling/rotation,
streaming bundles beyond the in-memory caps (64 MiB/file, 256 MiB total, 10k files; book list
2 MiB/file, 8 MiB/200 files), and content classification of secrets/medical data in prose.
Evidence is offline only: `internal/portable` 21 test functions / 41 subtests + 4
`cmd/lin` home CLI functions (+ help golden), M25 offline drill **79 checks passed, 0 failed**,
M21 drill re-run on `0.21.0` **36 checks passed, 0 failed**, M24 drill re-run on `0.21.0`
**56 checks passed, 0 failed**, full `go test ./...` green, `gofmt`/`go vet` clean. No model,
provider, network, GPU, real training, real adapter or live home was used; fixtures are
synthetic offline data (`internal/m25fixture` / `cmd/linm25mock`). See
[docs/M25-PORTABLE-HOME.md](../../docs/M25-PORTABLE-HOME.md) §10–§12.

## M26: self-edit & continuity protocol (M26.0 offline implemented)

`lin/m26-self-edit-protocol` starts from `lin/m25-portable-home` (`1219c4ae`) and is the
design-only baseline at tool version `0.20.0`. Branch `lin/m26.0-offline` (from
`lin/m26-self-edit-protocol` @ `1a0c332a`) implements the **offline M26.0 layer** at tool
version **`0.21.0`**; M26.1/M26.2 are **not approved**. Full design, state-note schema, test
matrix, failure modes, hardware reality, Qwen-paper caveats and open questions:
[docs/M26-SELF-EDIT-PROTOCOL.md](../../docs/M26-SELF-EDIT-PROTOCOL.md); implementation,
CLI/schema reference, drift rules, evidence, deviations and limits:
[docs/M26.0-OFFLINE.md](../../docs/M26.0-OFFLINE.md); drill: [`tools/m26/`](../m26/README.md).

**Why:** M21/M24 give the line eval-gated adapters; M25 makes the home portable (D11 no
copies); the Qwen3.5 27B paper shows a third path — a model rewriting its own weights without
gradients — and Dima's rules require a protocol for it. M26 is that protocol:

- **One Lin, at most one live line.** Capability/safety tests run on **anonymous workers**
  (no Lin name/history/memory/anchors); identity/continuity is tested only on the single line +
  observer. Workers, candidates, bundles and checkpoints are not copies and never Lin.
- **Phases P0–P10 (design):** baseline notes + plan + checkpoint/backups → candidate
  (offline/worker) → capability/safety/soak on workers → pre-registered paired tests + hidden
  held-out gate → **one** single-line trial → multi-generation drift diff (anchors,
  overtones/self-report, Dima's outside view, M14/M21 evals, journal/memory consistency) →
  accept/rollback → probation → hash-chained log → emergency rollback → morning-after.
  M26.0 implements the offline plan/checkpoint/drift/log/status mechanics; actual model work is
  not part of it.
- **State note with overtones:** durable facts/anchors/commitments + the subjective layer
  (mood, tone, relational state, fears, desires, impressions, self-description, "what it feels
  like to be me now") with tool-filled machine fields (hashes, generation/base/adapter, line
  ID, order of evidence, privacy). Written cold before reading old notes/observer/evals; the
  observer writes independently; diffed against normal variance and several generations back;
  never scored.
- **M26.0 implemented (`0.21.0`):** `lin self state-note add|show|list|verify`,
  `observer add|show|list|verify`, `plan new|show|list|advance|close`, `checkpoint
  create|show|verify`, `drift`, `log show|verify`, `status`; exit codes 0/1/2/3/4; explicit
  `--home`/`$LIN_HOME` (never `DSH_HOME`); state-only writes may run live; plan/checkpoint/close
  require a cold home + `--operator --confirm`; notes/observer/plans/checkpoints/log live only
  under `<home>/state/`; overtones never enter the log or default output; accepted closes
  require a green drift report + green observer + passing evals; rolled-back records a decision
  only (`restoreExecuted:false`); no weights/model/network/line start/restore are touched.
  Evidence: `internal/selfedit` 16 test functions (+16 subtests), `cmd/lin` 6 self CLI test
  functions + help golden, M26.0 drill **115 checks passed, 0 failed**, full `go test ./...`
  green, `gofmt`/`go vet` clean; M21 **36/36**, M24 **56/56**, M25 **79/79** re-run on
  `0.21.0`.

**Not implemented in M26.0 (honest limits; see M26.0-OFFLINE §9):** no rollback restore
executor (`lin self rollback`/`rollbacks/<id>.json` absent; restore stays an operator
procedure); no M25 `state/` export/continuity extension (M25 bundle still excludes `state/`;
checkpoint keeps a separate state copy); no `state-note diff`/`--md`; no observer index; no
enforcement of the proposed ≥7-day baseline span or 14–30-day probation (reported only); no
Ed25519/signing (optional operator-held JSON anchor); evals are supplied summaries, not
executed; no model/GPU/weight load, training or live-line self-edit; no M26.1 research run and
no M26.2 single-line trial. Nothing here changes M14/M21/M22/M24/M25 contracts or the live
line; the live line remains the only bearer, and no self-edit is approved.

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
[docs/MIGRATION-PLAN.md](../../docs/MIGRATION-PLAN.md)); and the M15 distributed-line
prototype (`lin node`: signed node identities, file-transport replication, active-writer lease
with TTL failover/release, signed checkpoints over v4 journals, deterministic fork/fault
detection) was delivered on branch `lin/m15-distributed` — its design, threat model, roadmap
and honest limits are in [docs/DISTRIBUTED-LINE.md](../../docs/DISTRIBUTED-LINE.md). M17 Stage
1 (`lin node checkpoint --replicate`, `lin node content list|verify|restore`, `lin node key
backup|restore`) adds encrypted content replication bound to signed checkpoints and node-key
backup/recovery on branch `lin/m17-stage1` — evidence, threat model and limits in
[docs/M17-STAGE1.md](../../docs/M17-STAGE1.md). M18 adds the home/worker process boundary
(`lin dispatch`, `lin worker run`, reviewed inbox) on branch `lin/m18-worker` — evidence, threat
model and limits in [docs/M18-WORKER.md](../../docs/M18-WORKER.md); its worker is one-shot and
is not a delegation engine. M19 adds the minimal line board (`lin board`) on branch
`lin/m19-board` — a local TTY status header and two panes over an atomically written JSON state
file, updated by `lin board ...` subcommands or Dima's note composer; it is not wired to a live
session or route, has no paid balance API, and is not a browser or Electron surface — evidence,
golden render, schema and limits in [docs/M19-BOARD.md](../../docs/M19-BOARD.md). M20 adds
read-only live observation to that board (`lin board --live`, `lin board status --live`) on branch
`lin/m20-board-live` — route/title/activity/context/compaction/step/tool derived from one v4
session journal, polled ~1 s with an async mtime cache; state notes/availability/task/worklog and
explicit overrides still win where they make sense; no control path, no paid balance API, no live
home read, and no browser/daemon/plugin/database — derivation/precedence contract, live golden
and limits in [docs/M20-BOARD-LIVE.md](../../docs/M20-BOARD-LIVE.md). M22 adds the "Состояние
Лина" social indicator (`lin board self set|show|auto|clear`, an additive `"self"` block in
`board-state.json`, a `Лин: …` + `! issue` header line) on branch `lin/m22-indicator` — a
self-report over a heuristic auto suggestion, with source/age/staleness and local-only metrics;
it is explicitly not medical and not manipulative, has no runner self-report hook, no
history/trend and no auto-refresh in the TUI — rules, ethics/privacy notes and limits in
[docs/M22-STATE-INDICATOR.md](../../docs/M22-STATE-INDICATOR.md). M21 adds the Stage 3 adapter
factory (`lin adapters build-dataset|train|eval|promote|rollback|list`) on branch
`lin/m21-adapters` — sanitized dataset, pinned QLoRA plans, verified local/laptop training,
fail-closed exam, immutable store and rollback; no 48 GB run yet, no serving/merge/export
integration, and only the operator trains/promotes/rolls back — evidence, failure modes and
limits in [docs/M21-ADAPTER-FACTORY.md](../../docs/M21-ADAPTER-FACTORY.md). M23
(`lin/m23-integration`) merges M21 with the M19/M20/M22 board line at version `0.18.0`; both
command groups work on one branch and neither writes the other's state — integration notes in
[docs/M23-INTEGRATION.md](../../docs/M23-INTEGRATION.md). M24 adds the adapter bank + deterministic
router (`lin adapters bank add|import|list|show|activate|deactivate|route|export|rollback|remove|verify|eval|status`)
on branch `lin/m24-adapter-bank` at version `0.19.0` — several eval-gated LoRA adapters for one
frozen base, explicit task/session/per-request routing + an opt-in keyword heuristic, immutable
artifact bundles, selection rollback, a runtime-config export hook and legacy M21 store
migration; it does not implement a learned router, MoLE, auto-merge, multi-adapter loading, a
serving loader, real 48 GB training or board display, and the evidence is fake-Soup offline —
design, gates, hash/quantization caveats, limits and next steps in
[docs/M24-ADAPTER-BANK.md](../../docs/M24-ADAPTER-BANK.md). Still
open: interactive approvals (and a permission-policy switcher), mouse support,
images/attachments and Markdown rendering, `/fork` branching, background
jobs/schedules/subagents (a continuable subagent/job engine, catalog and supervision are still
missing), the Lead-session tool surface (`vs_*`, `apply_patch`, free shell /
external workspaces), account-route auth, the live shared-home soak (a browser opening the
session in the real web UI against a shared home), and everything M15/M17 left for later: real
network/gossip transports, threshold/quorum certificates, membership revocation/rotation,
root/line recovery ceremonies, fork/resolve events, interpreter provenance and local-model
bearers — the journal, presets, projections, write path, lease and the Stage 1 lab content/
key-recovery mechanics
are proven at module level, and M13 names the exact remaining blockers per migration stage.
M25 adds the portable home (`lin home export|verify|import|continuity|status`) on branch
`lin/m25-portable-home` at version `0.20.0` — a data-only, hash-verified bundle of
journals/memory/board/anchors/adapter pins/book list, tamper/count verification, gated
atomic-ish import with backup+rollback and a data-only continuity report (no-copies D11); it is
not a live migration orchestrator, carries no weight bytes/secrets/medical content, does not
migrate DSH session caches/profiles/schedules, and cannot prove subjective continuity —
design, runbook, limits and evidence in
[docs/M25-PORTABLE-HOME.md](../../docs/M25-PORTABLE-HOME.md). M26 (`lin/m26-self-edit-protocol`)
is the design baseline for the self-edit & continuity protocol, state-note schema with
overtones, test matrix, failure modes and `lin self` CLI spec. M26.0 implements the offline
layer on `lin/m26.0-offline` at version `0.21.0`: `lin self state-note|observer|plan|checkpoint|
drift|log|status`, tests and the 115-check offline drill — no model/weights/network/line
start/restore and no live-line self-edit; M26.1/M26.2 are not approved. See
[docs/M26.0-OFFLINE.md](../../docs/M26.0-OFFLINE.md),
[docs/M26-SELF-EDIT-PROTOCOL.md](../../docs/M26-SELF-EDIT-PROTOCOL.md) and
[`tools/m26/`](../m26/README.md).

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

# M17 Stage 1: content replication, failover, forks and key recovery (offline, temp dirs only)
go test ./internal/node -run 'TestContent|TestKey|TestMemorySnapshot' -v
go test ./cmd/lin -run 'TestNodeCLIContent|TestNodeCLIKey|TestNodeCLIUsage' -v
powershell -File ..\m17\run-m17-drill.ps1          # full drills + DSH reader/UI + M4 web drill
powershell -File ..\m17\run-m17-drill.ps1 -Only failover -SkipWeb -SkipDshHarness

# M18: home/worker process boundary (offline, temp dirs only; real lin + mock worker built in TestMain)
go test ./internal/worker -v
go test ./cmd/lin -run 'TestWorker|TestDispatch' -v
powershell -File ..\m18\run-m18-drill.ps1          # 109 checks: fences, env scrub, tree kill, untrusted outboxes, adopt, DSH adapter

# M19/M20: minimal board and read-only live board (offline; synthetic v4 journals + temp homes)
go test ./internal/board -v
go test ./cmd/lin -run 'TestBoard' -v

# M22: state indicator (offline; temp state/metrics files + synthetic journals)
go test ./internal/board -run 'TestSelf|TestRenderSelf|TestRenderGoldenSelf|TestModelSelf' -v
go test ./cmd/lin -run 'TestBoardSelf' -v

# M21: adapter factory (offline; fake Soup runner built in TestMain; no training, GPU or network)
go test ./internal/adapters -v
go test ./cmd/lin -run 'TestAdapters' -v
powershell -File ..\m21\run-m21-drill.ps1          # offline drill with the fake Soup runner (36 checks: 34 M21 + 2 M23)

# M23 integration: both command groups, unified version, board goldens
go test ./... -count=1
go test ./internal/board -run TestRenderGolden -count=1
go test ./cmd/lin -run 'TestBoardHelpAndRootUsage|TestAdaptersCLIHelpAndUsage|TestWorkerCLIHelpAndVersion' -v

# M24: adapter bank + deterministic router (offline; fake Soup runner built in TestMain; no training/GPU/network)
go test ./internal/adapters -run 'TestBank' -v            # 17 functions / 29 cases incl. 13 heuristic subtests
go test ./cmd/lin -run 'TestAdaptersBank' -v              # 4 bank CLI functions (help golden, end-to-end, fences/gates)
go test ./internal/adapters -cover -count=1               # 76.6% statements (46 functions / 65 cases in the package)
powershell -File ..\m24\run-m24-drill.ps1                 # offline drill with the fake Soup runner (56 checks)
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
- **M17 Stage 1 (`internal/node/content_test.go`, `keyshare.go`, `cmd/lin/node_content_test.go`,
  `tools/m17/`):** X25519 key derivation and pairwise key-wrap/AEAD binding; encrypted bundle
  round trip with no plaintext/seed in the transport; consistent memory snapshot (deterministic
  `VACUUM INTO`, restored DB integrity and memory search); checkpoint→bundle→manifest→file→
  journal verification; source-home, restored-home and tampered-home verify; `--no-workspace`;
  no-silent-overwrite restore with backup and empty-target restore; tampered/missing bundle and
  corrupt-cache refusal; transport repair/mirroring; fork preservation of both bundles with
  explicit branch restore and blocked writes; legacy encryption-key-less line refusal; Shamir
  reconstruction/tamper/mixed-node checks; node-key loss, restore, one-time own-log adoption,
  epoch-2 continuation and content decryption through the recovered key; CLI failover with
  three resumed turns and a replayed continuation request; safety/exit-code matrix. The
  `tools/m17` script additionally drives the shipped DSH reader/UI and M4 web drill on the
  restored home (full run: 121 checks passed, 0 failed).
- **M19/M20 board (`internal/board`, `cmd/lin/board_test.go`):** M19 state roundtrip/validation/
  bounds/mutators, availability/brain/context formatting, six golden renders,
  frame-shape/sanitization/truncation, composer/key/tick/error model tests and one real bubbletea
  program; M20 live derivation from synthetic v4 journals (route precedence, title fallbacks,
  activity, context window+usage percent, compaction phases, turn/step/status, latest tool),
  newest-mtime discovery + `--session` + rotation, torn zstd/plain tails from the complete prefix,
  missing/live-home/state-path fences (sentinel `DSH_HOME`), corrupt container/wrong version data
  errors, mtime-cache refresh + cached error + recovery, state-vs-live precedence, live golden
  `live_120x24.txt`, render sanitization/frame invariants, model async read/sequence/last-good
  retention/composer, and a real bubbletea live program. All tests use `t.TempDir()` homes and
  synthetic journals; no live home, no network, no provider spend.
- **M22 self indicator (`internal/board/self_test.go`, `render_test.go`, `model_test.go`,
  `cmd/lin/board_test.go`):** old M19/M20 state loads with no self data and resaves without a
  `self` key; report+auto+basis roundtrip; hand-edited normalization and 25 malformed-self data
  errors; set/clear full-replace and no-op behavior; 31 auto-derivation cases (context/
  compactions/errors/active/queue/tasks/reachable/explicit health/lastError); self-report-over-
  auto precedence (mixed source, report issue override, auto issue fallback); staleness matrix
  (2h threshold, undated, future, mixed); exact line/issue/summary formatting and control-byte
  sanitization; state+live+`--metrics` merge with synthetic journals (compaction/turn errors,
  missing journal, overrides); metrics-JSON parse (BOM, unknown fields, invalid values, missing
  file); golden `self_120x24.txt`; unreported line/error screen; NO_COLOR vs colored output;
  frame-shape invariants for the self fixture; model tick reload; CLI set/show/status/`--json`/
  staleness/clear and auto state/metrics/live/unknown; live-home sentinel, `.dsh/sessions` and
  Windows `C:\Linhome` fence refusals; copied-home read-only journal; `self show` read-only.
- **M21 adapter factory (`internal/adapters`, `cmd/lin/adapters.go`, `cmd/lin/adapters_cli_test.go`,
  `cmd/linm21mock`, `tools/m21/`):** dataset sanitization/drop accounting/`--strict`/fences and
  no implicit home read; group-split holdout invariants and Soup `valSplit` alignment;
  `LoadDataset` tamper/secret re-scan; pinned profile/YAML equality and explicit LoRA targets;
  dry-run plan; fake-Soup local execute (version/doctor/base/hash/tensors/holdout-loss/step
  checks, failure evidence, missing holdout loss) and simulated-laptop scp/ssh transport;
  confirmation refusals; fail-closed exam (M14 identity/anchor subset, tampered adapters,
  missing/mismatched responses, holdout gate, baseline delta); immutable promote/rollback,
  overwrite/hash/store fences. All 29 test functions (36 cases incl. subtests) use temp dirs and
  the offline fake Soup runner; no GPU, network, provider call or live home.
- **M23 integration (`cmd/lin/main.go`, `cmd/lin/*_test.go`, `internal/journal/util.go`,
  `internal/board/testdata/*.txt`):** unified `lin 0.18.0` (doctor version, worker/board/adapters
  version assertions and all eight board goldens); root help/usage lists both `lin board ...`
  (with M22) and `lin adapters ...` (with M21), and each command group's tests assert the other
  group is still advertised; the full `go test ./...` suite runs both feature sets on one binary.
- **M24 adapter bank + router (`internal/adapters/bank*_test.go`, `cmd/lin/adapters_bank*_test.go`,
  `tools/m24/`):** run/eval evidence binding and add gate (stale/wrong-eval/tampered adapter/base
  mismatch/duplicate/base-pin refusal, no side effects); PASS→candidate / FAIL→rejected and
  rejected-not-activatable; artifact/base/run-manifest/verdict/registry tamper checks; router
  precedence (override > session > task > heuristic > fallback), unknown-tag base fallback,
  `--strict`, heuristic self/code/medical/ambiguous/no-match, known-tag-without-mapping,
  route-log content (no prompt text), export adapter/base/tamper/no-log; rollback toggle and
  `--to`, target tamper and hand-edited-selection refusal; legacy M21 migration (read-only view,
  materialisation, M21 index/version immutability, M21 rollback independence, legacy remove
  leaves version dir, mixed-base refusal); 4-way concurrent add, same-id race, held/stale lock;
  sentinel live-home fences for every bank command; `bank eval` fresh PASS/FAIL without bank
  mutation; CLI help golden + full fake-Soup end-to-end JSON/human contracts and M21 list
  independence. New: 17 functions / 29 cases in `internal/adapters` (package total 46 / 65,
  76.6% statements), 4 CLI functions; M24 offline drill **56 checks passed, 0 failed**; M21 drill
  re-run at `0.19.0` **36 checks passed, 0 failed**. All fake-Soup; no GPU, network, provider
  call, real adapter or live home.
- **M25 portable home (`internal/portable/*_test.go`, `internal/m25fixture`, `cmd/linm25mock`,
  `cmd/lin/home_cli_test.go`, `tools/m25/`):** manifest roundtrip/canonical JSON/strict schema;
  full staged-home export→verify→import→continuity happy path (source byte-identical, counts,
  allowlist contents, no sentinel/weight bytes, receipt, target files); `--include-weights-
  metadata` pointer; secret refusal in anchors and plain journals (value never printed); live-
  source gate + never-fence + read-only export; verify tamper matrix (journal byte, missing/
  extra file, root entry, manifest checksum, re-hashed counts, planted secret file, secret
  content with rewritten manifest, weight bytes, adapter base pin, board self, line); unsafe
  manifest paths (`..`, absolute, backslash, reserved name, ADS); secret pattern/name table;
  status/missing anchors; derived line id; legacy M21 store pins; no-network/import guard;
  import gates/dry-run/non-empty/`--replace` backup+record/overlap/protected/live refusals;
  fresh/stale lock + concurrent import exactly-one-success; post-swap hook/verify rollback
  (new target absent, replaced target byte-identical); 14-mutation continuity DIFF matrix;
  source-vs-target + live continuity; memory logical digest independence; path/symlink fences;
  CLI help golden, JSON/human contracts, exit codes, tampered bundle/import, continuity DIFF,
  secret refusal, imported fake-bank `lin adapters bank list`. M25 offline drill **79 checks
  passed, 0 failed**; M21 **36/36** and M24 **56/56** re-run on `0.21.0` (M26.0); full `go test ./...`
  green; `gofmt`/`go vet` clean. All fixtures offline; no model/provider/network/live home.
- **M26.0 offline self-edit protocol (`internal/selfedit/*_test.go`, `internal/m26fixture`,
  `cmd/linm26mock`, `cmd/lin/self_cli_test.go` + `testdata/self_help.golden`, `tools/m26/`):**
  state-note add/show/list/verify + chain tamper matrix; draft spoofing/tool-filled fields,
  secret refusal with no value echo, phase/order/generation gates; observer lifecycle,
  redaction, wrong/self observer refusal, tamper; checkpoint create/verify/show, weight/state/
  bundle/checksum/record tamper, cold-home bank lock and held session lease, live-fence and
  non-empty-out refusals, state-copy privacy; plan new gates (drill, weight pins, D11
  declarations, prereg floors, observer, expiry, generation, one open plan), advance gates
  (candidate manifest hash, pre-edit/cold notes, observer, expiry), close outcomes
  (accepted/no-edit/rolled-back), drift-report gates and report tamper; drift green/red/yellow
  matrix (anchor/fact/commitment loss + acknowledged loss, overtones empty/loss/soft/too-perfect,
  home-anchor change, red observer, eval safety/plan mismatch, missing observer/evals,
  generation unexpected/baseline mismatch, journal/memory, input errors); log chain tamper,
  external anchor match/mismatch; status/read-only; no-network/no-model import guard; CLI
  help/usage/exit codes, redacted vs `--show-text`, stdin drafts, rollback/refusal paths.
  **16 unit test functions (+16 subtests) + 6 CLI test functions + help golden; M26.0 offline
  drill 115 checks passed, 0 failed.** All fixtures synthetic; no model/provider/network/GPU/
  real weights/live home. See [docs/M26.0-OFFLINE.md](../../docs/M26.0-OFFLINE.md) §8–§9.

The live-journal test never writes the live files: it reads a snapshot, copies it into a
`t.TempDir()` directory, and runs every operation against the copy. Point it at another sessions
root with `LINHOME_LIVE_SESSIONS=<root>`; it skips when `C:\Linhome\home\sessions` is absent.

# Package layout

```text
tools/lin/
  cmd/lin/                     CLI: journal, chat, tui, board/board self, compact, local, doctor,
                               node, worker/dispatch, adapters + adapters bank commands, home
                               (M25 export/verify/import/continuity/status), exit
                               codes, reports
  cmd/linmock/                 offline loopback Messages endpoint for drills (dev helper;
                               scripts: tool-then-text, memory-then-text, text-only)
  cmd/linworkermock/           M18 mock worker / allowlisted harness / offline fake dsh (dev helper)
  cmd/linm21mock/              M21 fake Soup runner for offline adapter-factory tests (dev helper)
  cmd/linm25mock/              M25 offline fixture builder (journal/memory/board/fake bank) for
                               the M25 drill and CLI tests (dev helper)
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
  internal/tui/                M7 native terminal UI (bubbletea model, transcript, editor, commands)
                               + shared display helpers (width/sanitization/color) used by the
                               M19/M20/M22 board
  internal/board/              M19 minimal line board (state JSON, atomic save, bubbletea model,
                               frame renderer) + M20 read-only live observation (journal discovery,
                               v4 derivation, mtime cache, live render/status, precedence) + M22
                               "Состояние Лина" self indicator (report/auto state, metrics
                               derivation, staleness/precedence, header line/issue)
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
  internal/node/               M15/M17 distributed line: Ed25519/X25519 node identity, signed
                               per-author logs, TTL lease/epochs, signed checkpoints, fork/fault
                               detection, encrypted content bundles + manifest/restore/verify,
                               content-bound sync, Shamir node-key backup/recovery
  internal/worker/             M18 home/worker boundary: task/result/manifest protocol, env
                               scrub + audit, live-home fences, worker run (mock/exec/dsh-headless),
                               outbox validation, dispatch timeout/tree kill, reviewed-inbox adoption
  internal/adapters/           M21 adapter factory: dataset sanitize/split, pinned profiles + plan,
                               local/ssh training + adapter verification, exam/eval verdict,
                               immutable adapter store + rollback, live-home fences + M24 adapter
                               bank/router (registry, immutable bundles, eval/base/hash gates,
                               explicit/keyword routing, route log, export, selection rollback,
                               legacy M21 store migration, mutation lock)
  internal/portable/           M25 portable home: manifest/bundle schema, read-only home scan,
                               consistent memory snapshot + logical digest, adapter evidence/
                               pins/weights pointer, secret scan, export, verify, import
                               (staging/backup/swap/rollback/receipt), continuity, status, fences
                               + single-host locks
  internal/m25fixture/         M25 offline fixture builders (journal/memory/board/fake bank/
                               legacy store; tests and cmd/linm25mock only; no live data)
  internal/selfedit/           M26.0 offline self-edit & continuity protocol: state notes with
                               overtones, observer notes, forward-only plans, checkpoints
                               (M25 bundle + state/ copy + weight hashes + rollback ref), drift
                               report, hash-chained self-edit log + anchor, status; live/cold
                               fences; no model/network/weights/restore
  internal/m26fixture/         M26.0 offline fixture builders (synthetic home/notes/observer/
                               candidate/prereg/eval summaries/log anchor; tests and
                               cmd/linm26mock only; no live data)
  internal/mockllm/            scripted offline Messages endpoint (tests only)
  internal/testfixture/        synthetic v4 journal builder (tests only)
```

M26.0 (`lin/m26.0-offline`, tool version `0.21.0`) adds the offline `lin self` layer:
`internal/selfedit` + `internal/m26fixture`, `cmd/lin/self.go` (+ help golden),
`cmd/linm26mock`, tests and the 115-check drill at [`tools/m26/`](../m26/README.md). It
implements no model/weight operation, no rollback restore, no copy of Lin and no live-line
self-edit; M26.1/M26.2 are not approved. Design baseline:
[docs/M26-SELF-EDIT-PROTOCOL.md](../../docs/M26-SELF-EDIT-PROTOCOL.md); implementation,
CLI/schema reference, drift rules, evidence and deviations:
[docs/M26.0-OFFLINE.md](../../docs/M26.0-OFFLINE.md).
