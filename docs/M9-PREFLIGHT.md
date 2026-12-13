# M9 — local-route context preflight (the M8 soak blockers)

Status: milestone note for M9 on branch `lin/m9-preflight` (base `lin/m8-soak` @ `178b6473`), tool
version `0.8.0`. The [M8 soak](M8-SOAK.md) proved the whole own-harness loop end to end on a real
local CPU brain and named three blockers for a live move: the local route recorded the harness
default 1,048,576-token window and sent a 72,471-token prompt to an 8,192-token sidecar, a resumed
DSH session stayed without a durable `model/selection` row, and a 1.5B model echoed the compaction
checkpoint instead of continuing. M9 closes the first two, makes the third an explicit and warned
model-tier limit, fixes the M4 drill's `-LinJournal` gap, and re-runs the soak against a real
medium DSH journal. It does not fix the hardware/model limit itself: **no local model above 1.5B
exists on this CPU box, so post-compaction continuation at 7B+ remains unmeasured here**. That
last gap is now closed by [M10-7B.md](M10-7B.md): the pinned Qwen2.5-7B-Instruct Q4_K_M runs on
this same CPU box and continues through a checkpoint on the exact M9 continuation prompt that the
1.5B echoed (§3.6); M9's tier warning/refusal policy is unchanged and remains correct.

Everything below was produced on 2026-12-13 from
`D:\Lin_projects\worktrees\lin-m9-preflight` (worktree of `D:\Lin_projects\Linhome`, branch
`lin/m9-preflight`). Host: the same Intel i9-9900K / 64 GB RAM / CPU-only desktop as
[LOCAL-RUNTIME.md](LOCAL-RUNTIME.md) §2, Go 1.27.1, Node `v26.13.0`, the installed harness at
`C:\Linhome\app`, and a **copied** verified cache (`qwen2.5-1.5b` Q4_K_M + llama.cpp `b13171` CPU
build) under `<work>\.soak\cache`. No provider key was set, no remote request was made, and
`costUsd: 0` on every local telemetry line.

## 0. TL;DR

| # | M8 blocker | M9 result |
|---|---|---|
| 1 | Local route records the 1M harness default window and has no preflight; a 72K-token prompt hit an 8K server as HTTP 400 | **Fixed.** The routed window is read from the running sidecar (`GET /props` `n_ctx` = 8192), else the PID record's `ctxSize`, else the launcher default; every `request/context` row records it. Every local call is counted (`POST /tokenize`, else a conservative estimate), trimmed (oldest tool-result bodies → oldest message groups → clean refusal) and never silently truncated. M8's medium session replayed to **90,710 tokens**; the preflight trimmed it to **1,293 tokens** and a real turn **completed in 7.31 s**. |
| 2 | A resumed DSH session without a `model/selection` row stayed without one; the shipped `ui-read` failed 1 check | **Fixed.** On resume, a session with no `model/selection` row gains exactly one, derived from its last `request/header` (or the explicit flags), append-only and idempotent. The M8 failing session (`session-51c8ebbc…`, 70 events, no selection row) now passes the shipped check: **21/21 ui-read checks, RESULT=OK**. |
| 3 | 1.5B echoes the compaction checkpoint instead of continuing | **Not fixable at this model tier; now explicit.** The checkpoint preamble/continuation instruction and the system prompt were strengthened, but the measured 1.5B model **still echoed the checkpoint verbatim** after a fresh M9-compacted checkpoint (see §4.6). `lin compact` now warns for local models below the 7B checkpoint-continuation tier, `--if-over-threshold` (the automatic policy) refuses unless `--allow-small-model` is passed, and the minimum tier is documented (7B+, 8B Q5 / 14B Q4 recommended). **M10 update: measured at 7B — the checkpoint echo is gone** ([M10-7B.md](M10-7B.md) §5). |
| 4 | M4 `-LinJournal` aborts on a title check derived from the drill's own prompt | **Fixed.** The drill accepts `-ExpectedTitle`, `-ExpectedAgentPreset`, `-ExpectedProvider`, `-ExpectedModel`, `-ExpectedEffort` and prints `EVIDENCE_ROOT`/`EVIDENCE_DIR`/`EVIDENCE_FILE`. Default drill: **90 passed, 0 failed**; supplied soaked journal: **84 passed, 0 failed**, exit 0. |

## 1. Setup (exact commands)

All state lives under the gitignored `<work>\.soak\`; the live home `C:\Linhome\home` and
`C:\Users\DmSh\.dsh` were only read.

```powershell
# 1) worktree (never switch branches in the main clone)
git -C D:\Lin_projects\Linhome worktree add D:\Lin_projects\worktrees\lin-m9-preflight -b lin/m9-preflight lin/m8-soak
cd D:\Lin_projects\worktrees\lin-m9-preflight\tools\lin
go build -o lin.exe .\cmd\lin                            # lin 0.8.0

# 2) verified runtime cache: a copy of the M8 worktree's already-verified cache
robocopy D:\Lin_projects\worktrees\lin-m8-soak\.soak\cache\models  <work>\.soak\cache\models  /E
robocopy D:\Lin_projects\worktrees\lin-m8-soak\.soak\cache\runtime <work>\.soak\cache\runtime /E

# 3) a REAL medium DSH session, copied read-only into an isolated workshop home
#    (2821cfef-c30b-402f-8897-dee41d2de7bf: 297-event subagent session, 314,711 B, VERIFIED)
New-Item -ItemType Directory -Force -Path <work>\.soak\home\sessions\--D-Projects-LLM-Hardness-dsh-vs--\2821cfef-c30b-402f-8897-dee41d2de7bf, <work>\.soak\home\workspace | Out-Null
Copy-Item C:\Linhome\home\sessions\--D-Projects-LLM-Hardness-dsh-vs--\2821cfef-c30b-402f-8897-dee41d2de7bf\session.v4.jsonl.zstd `
          <work>\.soak\home\sessions\--D-Projects-LLM-Hardness-dsh-vs--\2821cfef-c30b-402f-8897-dee41d2de7bf\session.v4.jsonl.zstd

# 4) pinned 1.5B CPU sidecar at an 8K window (loopback only, no credential)
lin.exe local start --model qwen2.5-1.5b --cache-root <work>\.soak\cache --ctx 8192 --threads 8 --json
#  -> pid 9864, port 4446, health OK, ctxSize 8192
(Invoke-RestMethod http://127.0.0.1:4446/props).default_generation_settings.n_ctx   # 8192
```

Why this journal: it is a real DSH-written medium session (297 events, 171 frames), the same
session M8 used for its 72,471-token negative result, so the M8 failure and the M9 fix are measured
on the same input. It is a subagent-origin session (`origin: "subagent"`,
`delegationDepth: 1`), which both shipped readers also accept.

## 2. What changed

### 2.1 The routed window is the sidecar's real window

`lin chat --provider local` (and `lin tui` after a local `/provider` switch) resolves the routed
window in this order:

1. `--context-window <n>` — explicit operator override;
2. `GET /props` on the running sidecar — its `default_generation_settings.n_ctx` (the b13171 build
   reports `8192`; older top-level `n_ctx` / nested `params.n_ctx` shapes are tolerated);
3. the PID record's `ctxSize` — what `lin local start -c` actually launched;
4. `8192`, the launcher default.

The resolved value is recorded on every `request/context` row (and omitted rather than lied about
when truly unknown). M8 recorded `contextWindow: 1048576` on the local route; the M9 soak's
`request/context` rows record `8192`, which the shipped `ui-read` check independently confirms. The
window is also the default for compaction pressure and for `lin compact`, so an 8K session no
longer pressures as if it were 1M.

The local route also sizes its **output reservation** from the real window: an unset `--max-tokens`
becomes `window / 4` (2,048 on an 8K window) instead of the harness default 8,192, which by itself
exceeds an 8K context. An explicit `--max-tokens` always wins and is preflighted — a reservation
that leaves no message budget is a clean refusal, not an HTTP 400.

### 2.2 Preflight: count, trim in a fixed order, or refuse cleanly

Before every local model call (each turn step **and** the compaction summarization call):

- **count** the request: the injected exact counter posts the request text (system prompt, message
  bodies, tool schemas) to the sidecar's `POST /tokenize` and adds the chat-template structural
  overhead. When the runtime does not expose `/tokenize` (or the call fails), a deliberately
  pessimistic estimate — 3 UTF-8 bytes/token plus the DSH structural overhead — is used. The
  estimator source is reported on every preflight event (`tokenize` | `estimate`).
- **budget**: `window - max_tokens - safety`, where safety is 1/32 of the window (at least 64
  tokens). If the reservation leaves no message budget, the turn fails cleanly before anything is
  sent.
- **trim, in this fixed order** (the wire request only; the durable journal is never rewritten):
  1. **never** the system prompt (it carries the living-memory injection), the tool schemas, the
     newest prompt / compaction instruction, or a compaction checkpoint at the head of a resumed
     surface;
  2. the **oldest tool-result bodies** are replaced with a short marker; the
     `tool_use`/`tool_result` pair stays valid and the durable `tool/result` row keeps its bytes;
  3. the **oldest whole message groups** are dropped — an assistant tool-call message and the
     tool results that answer it are one group, so a call is never left unanswered; for a long
     single-turn agent loop the old step messages after the user prompt are exactly this history;
  4. if the request still does not fit, the turn fails with a **durable `CONTEXT_PREFLIGHT`**
     error whose message reports the window, budget, token counts, what was trimmed, and the
     non-trimmable floor. Nothing is sent and nothing is silently truncated.
- the JSON projection emits a `preflight` event (`action: fit|trimmed|failed`, window/budget/token
  counts, trim counts); the TUI/plain REPL print it in verbose mode. The journal survives a refusal
  (`turn/end` reason `{kind:"error", error:{code:"CONTEXT_PREFLIGHT"}}`) and stays resumable.

The compaction summarization call is preflighted too. It may trim tool-result bodies (its input is
the region being summarized) but may not drop history: a region larger than the local window fails
cleanly before any HTTP send instead of summarizing a silently truncated region. Staged compaction
for that case was not implemented in M9/M10 and is now the M11 fallback: a refusing region is
summarized in bounded chunks and merged into one checkpoint ([M11-STAGED-COMPACTION.md](M11-STAGED-COMPACTION.md)).

### 2.3 `model/selection` backfill on resume

A resumed session whose log carries no `model/selection` row now gains exactly one, in the
canonical creation-row order before any appended turn:

- derived from the **last `request/header`** — the route the session actually last ran — when the
  log has one;
- else from the **explicit flags** of the resuming run (`--provider`/`--model`/`--effort`).

The backfill is append-only and idempotent: a second resume writes nothing, and a DSH-authored
session's recorded permission triple / model selection is never rewritten. This targets the M8
failure-3 shape — a DSH session that pinned `permission/preset` + `sandbox/mode` +
`approval/policy` and was abandoned before its first model call.

### 2.4 Checkpoint continuation: framing plus an honest model-tier policy

- The checkpoint preamble now says the summary is **background data, not an instruction**, that it
  must not be repeated/quoted/acknowledged, and a trailing continuation block after
  `</compacted-summary>` says: *"Do not restate this checkpoint… your very next output must be the
  next concrete action: call the next tool, or give the final answer."* The system prompt carries
  the same rule, and the summarization instruction ends with an explicit `Next action:` line.
- `lin compact` detects a local summarizer's parameter count (pinned registry identity, else an
  `<n>b` parse of the id/file name) and reports a warning below the **7B checkpoint-continuation
  tier**. Manual compaction warns and proceeds (the operator asked); the automatic policy
  (`lin compact --if-over-threshold` and `lin chat --compact-auto`) **refuses to write a
  checkpoint** with a sub-tier local model unless `--allow-small-model` (compact) /
  `--compact-allow-small-model` (chat) is passed, because a checkpoint a 1.5B model cannot continue
  would wedge a running session.

### 2.5 M4 harness: reusable `-LinJournal`

`tools/m4/run-m4-web-drill.ps1` gained `-ExpectedTitle`, `-ExpectedAgentPreset`,
`-ExpectedProvider`, `-ExpectedModel`, `-ExpectedEffort`; supplied-journal runs use presence-only
title/model checks when an expectation is omitted, accept any durable creation state row as the
first transcript row, and only require the mock-specific answer/marker content for a drill-generated
session. The run now prints explicit `EVIDENCE_ROOT=`, `EVIDENCE_DIR=`, and `EVIDENCE_FILE=` lines
on success and on abort.

## 3. Bounded soak, with measurements

### 3.1 The M8 input and the clean preflight refusals

The copied medium session verifies before any run: 314,711 B / 171 frames / 297 events, seq 0..296,
`RESULT: VERIFIED`.

**Over-reservation (clean refusal, no request sent).** Resuming with the harness default output
reservation against the 8K window:

```powershell
lin.exe chat --headless --json --home <work>\.soak\home --workspace <work>\.soak\home\workspace `
  --provider local --base-url http://127.0.0.1:4446 --model qwen2.5-1.5b --effort off `
  --max-tokens 8192 --max-turns 1 --session-id 2821cfef-… `
  --local-cache-root <work>\.soak\cache "Resume this session. Summarize what you were doing…"
```

```text
exit 1, wall 0.12 s
turn/end reason = {"kind":"error","error":{"code":"CONTEXT_PREFLIGHT","message":
  "context preflight: a 8192-token local window minus the 8192-token output reservation and the
   256-token safety reserve leaves no message budget (raise the local --ctx or lower
   --max-tokens); nothing was sent"}}
```

**Counting refusal (window smaller than the floor).** `--context-window 512 --max-tokens 64` forces
the counting path: the request measured **90,724 tokens**, the trim replaced **40 tool-result
bodies** and dropped **62 history messages**, and the remaining floor (**1,266 tokens**: system
prompt + tool schemas + the protected tail + reservation) still exceeded the 384-token budget:

```text
exit 1, wall 0.41 s
"context preflight: the local 512-token window cannot fit this request: 90724 tokens before
 trimming, 1266 after trimming 40 tool results and 62 history messages (295421 bytes); the
 non-trimmable floor is 1266 tokens …; nothing was sent"
```

Neither attempt made an HTTP request to the model endpoint (the pre-turn `/health` probe is the
only local call), and the journal stayed VERIFIED after each (305 then 306 events).

### 3.2 The trimmed resume completes a real turn

```powershell
lin.exe chat --headless --json … --max-tokens 512 --max-turns 2 --session-id 2821cfef-… `
  "Resume this session. State in one short sentence what the last completed step was, then name the next concrete action."
```

```json
{"type":"preflight","action":"trimmed","window":8192,"budgetTokens":7424,
 "requestTokens":90751,"finalTokens":1293,"source":"tokenize","reservedOutput":512,
 "safetyTokens":256,"trimmedToolResults":40,"trimmedToolResultBytes":173986,
 "trimmedMessages":62,"trimmedMessageBytes":121435}
{"type":"text","text":"I was initially inspecting the workshop workspace and reviewing the work log.
 Next, I will review the log and then complete the summary."}
{"type":"status","phase":"turn_end","turn":7,"reason":{"kind":"completed"}}
exit 0, wall 7.31 s
```

- prompt measured by the tokenizer: **90,751 → 1,293 tokens**; the sidecar billed 1,560 input / 28
  output tokens; TTFT 5.94 s, decode **24.9 tok/s**, prefill **262.8 tok/s**.
- every appended `request/context` row records `contextWindow: 8192`; the shipped `ui-read` check
  reads exactly that (`route context window` PASS, was 1048576 in M8).
- the durable `tool/result` rows keep their full content; only the wire request was shortened.

Journal chain (`lin journal verify --require-complete` after every step): copied 314,711 B / 297
events → after the refusals 305/306 events → final **330,456 B / 341 events**, sha256
`04bdde83…0dd9`, `RESULT: VERIFIED`. The final journal is a mixed log: the original DSH rows, the
three M9 refusal turns (`turn/end` error code `CONTEXT_PREFLIGHT`, still balanced) and the completed
turn written by `lin`.

### 3.3 The shipped DSH readers accept the result

```powershell
node tools\m2\dsh-reader.mjs reader-check --sessions <copy>\sessions --id 2821cfef-…
node tools\m2\dsh-reader.mjs write-probe   --sessions <copy>\sessions --id 2821cfef-…
node tools\m3\dsh-session-controller.mjs ui-read --sessions <copy>\sessions --id 2821cfef-…
```

- **reader-check**: 341 events, `checkSessionLog accepted`, `RESULT=OK`.
- **write-probe**: the shipped DSH writer write-opened the M9-resumed journal (lease +
  re-validation) and appended its bracket (`341 → 343` events, seq 341..342); `lin journal verify
  --require-complete` on the result: **VERIFIED**.
- **ui-read**: **21 checks, 0 failed, `RESULT=OK`** — including `model/selection names a provider
  and model`, `request/header call config carries no contextWindow`, `request/context records the
  route context window {contextWindow: 8192}`, the packed assistant-stream check (32 messages,
  28,874 expanded chunks), and the title/model picker projections
  (`local-llama-cpp` / `qwen2.5-1.5b` / `off`).

### 3.4 The M4 drill on a supplied journal (M8 gap 4)

```powershell
powershell -File tools\m4\run-m4-web-drill.ps1 -LinJournal <soaked journal> `
  -ExpectedTitle "Use the read tool with" -ExpectedProvider local-llama-cpp `
  -ExpectedModel qwen2.5-1.5b -ExpectedEffort off -ExpectedAgentPreset standard
```

- supplied-journal run: **84 passed, 0 failed**, exit 0; the shipped server listed the session, its
  projection baseline was cut at the journal end, and the model picker carried the expected
  local route. Evidence: `.soak\m4-small\evidence.txt` (+ 60 raw traces).
- default drill on this branch (fresh mock session + native control): **90 passed, 0 failed** —
  no regression from the new parameters. Evidence: `.soak\m4-default\evidence.txt`.
- the live 5363 listener and the hashed live-home files were unchanged in both runs.

### 3.5 The model/selection backfill on a real DSH session

The M8-failing session `session-51c8ebbc…` was copied (40,656 B / 70 events, permission triple,
no `model/selection` row) and resumed on the local route:

```text
before: 40,656 B / 70 events, VERIFIED
after resume: 44,937 B / 79 events, VERIFIED (+ exactly one model/selection row:
              local-llama-cpp / qwen2.5-1.5b / off, derived from the last request/header)
ui-read: 21 checks, 0 failed, RESULT=OK
         PASS  model/selection names a provider and model
               {provider:"local-llama-cpp", model:"qwen2.5-1.5b", reasoningEffort:"off"}
         PASS  request/context records the route context window {contextWindow: 8192}
```

A second resume appends no second row (idempotent; see the Go test
`TestResumeBackfillsModelSelectionFromRequestHeader`).

### 3.6 Post-compaction continuation at 1.5B — still the honest failure

M9-compacted the small session with the 1.5B model (window 8192 resolved from `/props`):

```text
lin compact --provider local --base-url http://127.0.0.1:4446 --model qwen2.5-1.5b …
  budget   window 8192, reserve 256, headroom 1024, threshold 6553, estimated 2809
  selection 9 surface nodes, 7 shadowed (seq 52..73), 1110 shadowed tokens
  warning  "the local summarizer "qwen2.5-1.5b" is 1.5B, below the recommended 7B+
            checkpoint-continuation tier: the M8 soak measured a 1.5B model echoing the
            checkpoint instead of continuing the task; a 7B+ model is recommended"
  rows     start=79 summary=80 replacement=81 end=82, summary 404 tokens (< 1110 shadowed)
  restore  snapshots/linhome-compaction/20261213T150524.827Z-pre-compaction (journal sha 4920c709…)
  wall     11.72 s, journal after: 83 events VERIFIED
```

The new checkpoint row carries the M9 framing verbatim (preamble with the non-echo rule, the
`<compacted-summary>` block ending in `**Next action:** Call the read tool…`, then the
continuation block). Resuming from it:

```text
lin chat … --max-tokens 256 --max-turns 2 "Continue. Do not restate the checkpoint. Call the read
  tool with file_path notes.md, then reply with the line that starts with SOAK_MARKER."
preflight: action=fit, finalTokens=1863 / budget 7680 (source tokenize)
output:    the checkpoint summary text again, verbatim, no tool call, 256 tokens (max-tokens)
exit 1, wall 14.63 s; journal 91 events VERIFIED
```

So the framing is better placed and the transcript is correct, but **the 1.5B tier still cannot be
trusted to continue through a checkpoint**. That is model capability, not a transaction or
data-shape defect; the fix is the tier warning/refusal (§2.4) and a stronger local brain. The
observed echo makes the default `--compact-auto` refusal the safe behavior.

## 4. Numbers at a glance

Local model calls (from `<cache>\logs\local-turns.jsonl`; `costUsd: 0` on every line):

| call | prompt tokens | new input | cache read | output | wall | TTFT | decode tok/s |
|---|---|---|---|---|---|---|---|
| medium resume (trimmed, turn 7) | 1,560 | 1,560 | 0 | 28 | 7.06 s | 5.94 s | 24.9 |
| small resume (turn 6) | 2,452 | 2,086 | 366 | 256 | 19.73 s | 8.34 s | 22.5 |
| post-compaction resume (turn 7) | 2,121 | 623 | 1,498 | 256 | 14.56 s | 2.78 s | 21.7 |

- Sidecar: start→health, port 4446, `/props` `n_ctx` 8192; validated stop 0.12 s, port closed, no
  `llama-server` process left.
- Journal growth / identity:

| checkpoint | bytes | events | sha256 |
|---|---|---|---|
| medium copy (DSH) | 314,711 | 297 | `508f813e…921dd` |
| medium after refusals + completed turn | 330,456 | 341 | `04bdde83…20dd9` |
| medium after DSH write-probe | ~330,6xx | 343 | — |
| small copy (DSH) | 40,656 | 70 | `77077eb9…4be6` |
| small after resume (backfill) | 44,937 | 79 | `4920c709…675d` |
| small after M9 compaction | 46,540 | 83 | `32109575…d187` |
| small after post-compaction resume | 50,815 | 91 | `211927e3…3c6c0` |

- Preflight numbers: medium request 90,751 tokens → 1,293 (window 8192, budget 7424); the 512-token
  window refusal measured 90,724 → floor 1,266; `--max-tokens 8192` refused in 0.12 s with no HTTP
  call.

## 5. Safety

- No provider key: `DEEPSEEK_API_KEY` was never set in any run (the local route reads none). Every
  model request went to `127.0.0.1:4446`; every telemetry line has `costUsd: 0`.
- The live home and the live DSH web listener were only read: the M4 drill's read-only hashes and
  the 5363 listener pid were unchanged after both runs (its checks passed).
- Every write is under `<work>\.soak\` (gitignored); the test tree was stopped by validated PID,
  the port is free, and no `llama-server` process remains.
- The medium journal was copied, never opened live (hash compared before the run); the live
  sessions root was only read.

## 6. Remaining blockers and limits

1. **Post-compaction continuation needs a 7B+ local model.** The M9 framing helps placement but the
   measured 1.5B model still echoes; this box has no larger GGUF (only 0.5B/1.5B are pinned), so the
   7B+ claim is a recommendation, not a measurement here. `lin compact` warns and the automatic
   policy refuses below the tier unless `--allow-small-model` is passed. **Resolved by
   [M10-7B.md](M10-7B.md): the 7B tier is pinned, fetched, and measured on this CPU box — it
   continues the exact M9 replay prompt with a tool call where the 1.5B echoed; 7B+ is now a
   measurement, and CPU 7B latency is the new honest limit.**
2. **Compaction of a region larger than the local window was not supported in M9.** The
   summarization preflight refuses cleanly instead of sending it; staged/chunked compaction
   (**implemented in M11**, see [M11-STAGED-COMPACTION.md](M11-STAGED-COMPACTION.md)) summarizes
   window-sized slices and merges them into one checkpoint, so a small local model can now compact
   a large session.
3. **The 0.5B tier was not exercised** in this soak; the tier claims are 1.5B claims plus the
   registry/documented matrix.
4. **`/tokenize` availability is a runtime feature**, not a guarantee: when absent the preflight
   falls back to the conservative 3-bytes/token estimate, which can trim more than strictly
   necessary.
5. **The remote route is unchanged**: it keeps the 1,048,576-token harness default and no preflight
   (the provider enforces its own limits). Everything in §2.2 is the local route.
6. **M4 supplied-journal coverage** was exercised with the top-level small session; the drill still
   assumes a `kind:"session"` address for its lin transcript read, so a subagent-origin supplied
   journal (like the medium probe session) would need the control path's subagent address logic.
7. Unchanged from M8: the WAL-active living-memory copy can be torn (use SQLite's backup API for a
   real move), server-side `message_delta.timings` are not parsed, and the empty
   `llama-server` log files on this host remain an observation-source gap (client telemetry is the
   measurement source).
8. The M4 drill still stops below the browser render and before any resume turn; the live
   shared-home soak is unchanged.

## 7. Rerun recipe and evidence

The soak state is gitignored (`<work>\.soak\`). The exact commands are §1–§3; evidence files are
under `<work>\.soak\evidence\`:

```text
medium-inspect.json / medium-verify.txt      copied DSH session facts
props.json / local-start.json                sidecar window + PID record
attempt1-overflow.ndjson                     clean over-reservation refusal
attempt1b-floor.ndjson                       counting refusal (90,724 -> floor 1,266)
attempt2-trim-complete.ndjson                preflight-trimmed completed turn
journal-after-attempt1/2.txt                 VERIFIED journal chain
m2-reader-check.txt / m2-write-probe.txt     shipped DSH reader + writer
m3-ui-read.txt (21/21 PASS)                  shipped UI read path
m4-web-drill-linjournal.txt                  M4 on the supplied journal (84/0)
m4-web-drill-default.txt, -final.txt          M4 default run (90/0, re-run on the final tree)
small-before/after/after-compact/after-resume-verify.txt  small session journal chain
compact-dryrun.json / compact-real.json      local compaction reports + tier warning
checkpoint-rows.json                         M8 vs M9 checkpoint framing (decoded rows)
post-compact-resume.ndjson                   1.5B continuation attempt (echo)
```

To tear down:

```powershell
lin.exe local stop --cache-root <work>\.soak\cache   # validated PID stop; verifies the port free
Get-Process llama-server                              # must be empty
Get-NetTCPConnection -LocalPort 4446                  # must be empty/TimeWait
Remove-Item -Recurse -Force <work>\.soak              # optional; evidence dies with it
```

Offline test gates used for this milestone (no provider call):

```powershell
cd tools\lin
gofmt -l . ; go vet ./... ; go test ./...       # all green
go test ./internal/chat -run 'TestPreflight|TestResumeBackfills|TestCheckpoint|TestLocalRoutePreflight'
go test ./internal/local -run 'TestProbeProps|TestCountTokens|TestParamsBillions'
powershell -File ..\m4\run-m4-web-drill.ps1      # 90 passed, 0 failed
```

## Sources and contracts

- M8 failures and measurements: [M8-SOAK.md](M8-SOAK.md) §5.
- The 7B follow-up that closes remaining blocker 1 (checkpoint continuation, measured on this
  CPU box): [M10-7B.md](M10-7B.md).
- Local runtime design and the original `/props`/count/trim intent: [LOCAL-RUNTIME.md](LOCAL-RUNTIME.md) §6.
- Shipped local runtime API surface used here: llama.cpp `GET /props`
  (`default_generation_settings.n_ctx`) and `POST /tokenize` (`{"content", "add_special"}` →
  `{"tokens":[...]}`), verified against the pinned `b13171` CPU build on this host.
- Journal/state-row contracts: the M2/M3/M6 notes and the DSH source contracts cited in
  `tools/lin/README.md`.
