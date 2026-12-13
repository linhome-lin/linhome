# M11 — staged (chunked) compaction, and the 16K/32K local window

Status: milestone note for M11 on branch `lin/m11-staged` (base `lin/m10-7b` @ `8153ca4f`),
tool version `0.9.0`, 2026-12-13. [M9](M9-PREFLIGHT.md) added the local-route context preflight
and [M10](M10-7B.md) proved the 7B checkpoint-continuation tier, but both left the same third
blocker open: **a compaction region larger than the local model window cannot be summarized**.
The M10 acceptance run refused the 90K medium DSH session cleanly ("... may not drop history;
nothing was sent", §7 there) because the one summarization request had to hold the whole region.
This milestone adds **staged/chunked compaction**: the region is split oldest-to-newest into
window-sized chunks, each chunk becomes a partial handoff note, and the notes are merged —
hierarchically when they do not share a window — into the **one** DSH-v4-compatible checkpoint
summary the durable transaction writes. It also measures the 7B tier at 16K and 32K context
(`-c`) on the same CPU host so the wider-window claim is a measurement, not a projection.

Everything below was produced on 2026-12-13 from
`D:\Lin_projects\worktrees\lin-m11-staged` (worktree of `D:\Lin_projects\Linhome`, branch
`lin/m11-staged`). Host: the same Intel i9-9900K (8 cores / 16 threads) / 63.9 GB RAM /
CPU-only desktop as [LOCAL-RUNTIME.md](LOCAL-RUNTIME.md) §2, Go 1.27.1, Node `v26.13.0`, the
installed harness at `C:\Linhome\app` (read-only), llama.cpp `b13171` CPU build, and a
local-runtime cache whose `models/` and `runtime/` directories are **directory junctions** to
the M10 worktree's already-verified cache (the 4.68 GB 7B GGUF was not downloaded again;
`lin local list` resolves and verifies it through the new root, §1). No provider key was set,
no remote request was made, and `costUsd: 0` on every local telemetry line.

## 0. TL;DR

| # | Question | M11 result |
|---|---|---|
| 1 | Does staged (chunked map-reduce) compaction work? | **Yes.** A region larger than the local window is planned into tool-pairing-safe chunks, summarized oldest-to-newest, and merged into one checkpoint. The durable log still receives exactly the DSH v4 four-row bracket with the same shadow pricing and framing; a region that fits still takes exactly one model call; a region that cannot fit even chunked fails before any send and writes no journal row. |
| 2 | Real 7B run on the 90K-token medium DSH session? | **Yes, end to end.** At a 16K window the resumed 90K session was trimmed by the preflight (90,785 → 10,965 counted tokens), then **staged-compacted in 8 map + 1 merge calls (32.5 min wall)** into a 726-token checkpoint shadowing 73,069 tokens (81 nodes, seq 10–308). The 7B summary is a real handoff (it names the DictShelf branches, the `host-filter` share-links WIP commit and its files, and the next action). The four-row v4 bracket landed; the post-compaction continuation turn opened with the checkpoint, called `write` + `read`, replied `STAGED_CONTINUE_OK` (27.3 s), and the journal grew 314 → 318 → 335 events, VERIFIED at each step. |
| 3 | 16K and 32K windows on CPU — practical? | **16K: practical batch window.** 32K: it runs correctly (`/props` 32768, RSS 8.8→9.1 GiB) but near-window calls are slow (28K-token prefill 27.2 tok/s ≈ 17 min; decode 1.69 tok/s). Measured: 8K/16K/32K start wall stays 23.5–23.7 s, RSS 7.5/7.9/8.8 GiB after load, 2K-token prompt prefill 57.6/55.5/56.2 tok/s, decode 5.91/5.88/5.86 tok/s. Decode and prefill degrade sharply with *context length* (not with `-c` itself): 4.24 tok/s decode at 7K, 2.74 at 14K, 1.69 at 28K. No default was changed. |
| 4 | Shipped DSH reader/writer and M4 web-drill acceptance? | **Yes.** Final journal 335 events / 329,822 B / sha256 `e2244612…` VERIFIED; `reader-check` RESULT=OK (`checkSessionLog accepted`); `ui-read` **22/22 checks, RESULT=OK** (including `request/context` window 16384 and the preserved durable `model/selection`); shipped `write-probe` 335 → 337 events RESULT=OK then VERIFIED; M4 web drill **85 passed, 0 failed** on the compacted journal (live 5363 listener and live-home hashes unchanged). The drill needed three generalizations for a real supplied journal (§5). |
| 5 | What stays open? | GPU (the CPU numbers are batch pacing, not interactive), 7B summary accuracy under map-reduce (measured in §4, read-back discipline still required), approvals/subagent semantics unchanged, and per-chunk parallelism is not implemented. |

## 1. Setup (exact commands)

All state lives under the gitignored `<work>\.soak\`; the live home `C:\Linhome\home` and
`C:\Users\DmSh\.dsh` were only read.

```powershell
# 1) worktree (never switch branches in the main clone)
git -C D:\Lin_projects\Linhome worktree add D:\Lin_projects\worktrees\lin-m11-staged `
  -b lin/m11-staged lin/m10-7b
cd D:\Lin_projects\worktrees\lin-m11-staged\tools\lin
go build -o lin.exe .\cmd\lin                            # lin 0.9.0

# 2) reuse the M10 verified cache without duplicating the 4.68 GB GGUF:
#    models/ and runtime/ are directory junctions to the M10 worktree cache;
#    run/, logs/ and downloads/ are this worktree's own directories.
New-Item -ItemType Junction .soak\cache\models  -Target D:\Lin_projects\worktrees\lin-m10-7b\.soak\cache\models
New-Item -ItemType Junction .soak\cache\runtime -Target D:\Lin_projects\worktrees\lin-m10-7b\.soak\cache\runtime
lin.exe local list --cache-root <work>\.soak\cache --json     # all three presets PRESENT

# 3) a copy of the real 90K medium DSH session (306 events, sha256 5aa34d12..., VERIFIED),
#    copied read-only out of the M10 home into this worktree's isolated workshop home
robocopy <m10-work>\.soak\m10\home-medium <work>\.soak\m11\home-medium /E

# 4) start the 7B CPU sidecar at a 16K window (loopback only, no credential):
lin.exe local start --model qwen2.5-7b --cache-root <work>\.soak\cache `
  --ctx 16384 --threads 8 --offline --json
#  -> pid 2240, port 9173, /props n_ctx 16384, n_slots 4, kv_unified true, health OK
```

The window probes in §3 repeat step 4 with `--ctx 8192`, `--ctx 16384` and `--ctx 32768`; every
start validates the full 4.68 GB SHA-256 first (≈11.4 s of the 23.5 s start wall), fetches and
installs nothing (`--offline`), and is stopped by `lin local stop` (validated PID; port free).

## 2. How staged compaction works

### 2.1 The blocker

`lin compact` replays the selected region as **one** summarization request
([M6](M6-COMPACTION.md) §1.3). On the local route that request is preflighted against the sidecar
window and may trim tool-result bodies but **may not drop history** (the summarization input is the
content that must be summarized), so a 73K–91K-token region against an 8K–32K window is refused
before any HTTP send. Raising `-c` alone is not a general fix: real DSH sessions can outgrow any
local window, and §3 shows the CPU cost of near-window calls.

### 2.2 Algorithm

`internal/chat/staged.go`, entered from `compactionDeps.summarize` when the local one-shot
preflight refuses:

1. **Plan.** The region is grouped into units that must not be split: an assistant message that
   calls tools plus every following tool-result-only user message is one unit; every other message
   is its own unit. Units are packed greedily, oldest to newest, into chunks that fit one
   window-sized request. The budget is measured with the **same** tokenizer the preflight uses
   (`POST /tokenize` when available, else the conservative 3-bytes/token estimate) against
   `window - generationCap - safety`, where `safety = max(64, window/32)` and
   `generationCap = min(configured summary cap, window/8, at least 256)`. Chunk boundaries therefore
   never split a tool call from its result and no map request starts with an orphaned tool result.
   An oversized single message is bounded rather than dropped: tool-result bodies are replaced by
   the same marker the preflight uses, then text is excerpted (head 2/3 + truncation marker + tail)
   and oversized tool-call arguments replaced by a marker object, with the excerpt budget halved up
   to six times.
2. **Map.** Each chunk is sent as its own request: the same system prompt and tool schemas as the
   one-shot summarized request, an intro user message ("part i of N … background data"), the chunk
   messages, and a map instruction as the final user message. The model returns a partial handoff
   note (bounded by `generationCap`), oldest to newest.
3. **Reduce.** The partial notes are merged into the single checkpoint summary. If every note fits
   one window, that is one merge call. Otherwise the notes are grouped greedily into merge calls
   (notes that cannot share a window with any other note are carried to the next round unchanged),
   producing a bounded tree; the last call's output is the checkpoint summary. The reduce phase is
   **text-only**: merge requests deliberately carry no tool schemas, and a staged call that settles
   without text (the measured failure mode: the model answers with a tool call) is retried once
   without tools and with a restated text-only contract.
4. **Commit.** The standard M6 commit runs unchanged: verified pre-compaction restore point, then the
   four durable rows:
   `compaction/start` → `compaction/summary` (the whole region's `shadowedRange`, `shadowedSeqs`,
   `shadowedTokenCount`, the routed `provider`/`model`, `maxTokens` = the per-call staged cap,
   `usage` = the sum of every staged call, `rawOutput` = the final merge output) →
   `user/message` with `surfaceOp {op:"replace", startSeq, endSeq}` and the same
   preamble/`<compacted-summary>`/continuation framing → `compaction/end`.
   One compaction bracket, one summary row, one replacement: the exact v4 sequence and surface
   semantics are preserved; only the number of model calls behind the one summary changes.

**Clean failure.** Any staged call that fails, truncates at the cap, or (after its one retry) returns
no text aborts the run with the stage/index in the error and **writes no journal row** (the verified
pre-compaction restore point is the only artifact, exactly like the M10 refusal). If the fixed
prompt plus the minimal chunk cannot fit the window, the run fails *before the first model call*
with the window, the budget and the reason in the error.

### 2.3 Preserved invariants

- **Exact durable sequence and shapes.** Same four rows, same order, same payload fields; the
  summary row keeps the DSH shadow price of the *whole* shadowed range and the replacement keeps
  `source {kind:"compact-checkpoint", compactionId}` plus the complete `sourceEventSeqs`.
- **Selection is unchanged.** `selectCompactableRange` still chooses the range (never the protected
  system head, never a split tool pair, minimal/manual or retained-tail policy exactly as M6).
  Staging changes how the range is summarized, never which rows are shadowed.
- **Newest content survives.** The selector keeps the tail; the chunker keeps the newest region unit
  in the last chunk (tested), so a chunked compaction cannot lose the newest prompt/tool pairing.
- **Route/framing parity.** The checkpoint is written by the same routed provider/model and framed
  by the same constants as a one-shot summary; a one-shot region still produces exactly one call.

### 2.4 The reduce phase is text-only (a measured fix)

The first real staged run (3 map calls at an 8K budget against the live 16K sidecar) failed in the
merge: the 7B model answered the 1,724-token merge request with a **tool call** instead of text
(`finish "tool-calls", blocks [tool_use]`), and the run failed cleanly with no rows written. The
merge request had inherited the conversation's tool schemas ("do not call any tool" is an
instruction, not a constraint). Fix: merge requests carry no tool schemas, and any staged call that
still settles without text is retried once with the schemas removed and the text-only contract
restated. The rerun of the same smoke completed in 121 s with 3 map + 1 merge calls. This is
recorded because it is a real model-tier behavior, not a test artifact.

### 2.5 Report and progress

The compaction report gains a `staged` object (`window`, `regionMessages`, `regionTokens`,
`generationCap`, `mapCalls`, `mergeCalls`, `mergeRounds`, aggregate `usage`, and `calls[]` with
`stage/index/round/sourceMessages/requestTokens/inputTokens/outputTokens/cacheReadTokens/wallMillis/
ttftMillis/prefillTokensPerSecond/decodeTokensPerSecond`). Per-call prefill is
**uncached input tokens / TTFT** — a cached prefix is not prefilled again (the sidecar's slot cache
is real: a repeated identical prompt shows `cacheReadTokens` near the request size with ~0.3 s
TTFT). The CLI prints one `[staged]` line per call to **stderr** (`map i/N: <tokens>-token request`
then `<tokens> out in <wall> (TTFT …, prefill … tok/s, decode … tok/s)`), so a long CPU compaction
is observable without polluting the JSON report on stdout. The durable summary row's `usage` is the
aggregate of every staged call, the honest cost of the one checkpoint.

## 3. Wider local context: 7B at 8K / 16K / 32K (`-c`)

Same model, threads (`-t 8`), host and runtime; each row is a fresh `lin local start --ctx N`.
Load is measured from the `lin local start` wall (which includes the full model SHA-256
verification), the server's own `model loaded` line, and the process working set. Probe prompts are
the repository's own docs tokenized to an exact target with the sidecar's `POST /tokenize`; each
probe is a non-streaming `/v1/chat/completions` call with `max_tokens: 64`, so llama-server reports
its own `timings` (prompt/predicted counts and rates).

| `-c` | `/props` `n_ctx` per slot | start wall | `model loaded` at | RSS after load | peak RSS | 2,029-token prompt | near-window prompt |
|---|---|---|---|---|---|---|---|
| 8192 | 8192 | 23,630 ms | 3.84 s | 7.50 GiB | 7.66 GiB | prefill **57.6 tok/s**, decode **5.91 tok/s** | 7,029 total / 2,024 cached / 5,005 new: prefill **43.3 tok/s**, decode **4.24 tok/s** |
| 16384 | 16384 | 23,542 ms | 3.84 s | 7.94 GiB | 8.11 GiB | prefill **55.5 tok/s**, decode **5.88 tok/s** | 14,029 total / 2,024 cached / 12,005 new: prefill **35.3 tok/s**, decode **2.74 tok/s** |
| 32768 | 32768 | 23,734 ms | 4.08 s | 8.81 GiB | 9.12 GiB | prefill **56.2 tok/s**, decode **5.86 tok/s** | 28,029 new / 0 cached: prefill **27.2 tok/s** (1,029 s), decode **1.69 tok/s** |

Findings:

1. **The wide window is real.** `/props` reports the per-slot `n_ctx` the launcher passed
   (`n_slots 4`, `kv_unified true`), so the M9 window resolution (`/props` → PID record → default)
   feeds the preflight and the staged chunker the correct 8192/16384/32768 with no code change.
   `request/context` rows record the same value (the real-run resume in §4 records `contextWindow
   16384`).
2. **Load and memory scale gracefully.** The start wall is unchanged (23.5–23.7 s; 11.4 s of it is
   the full model SHA-256 verification, and the server logs `model loaded` at 3.8–4.1 s of its own
   life). RSS grows 7.50 → 7.94 → 8.81 GiB after load and peaks at 9.12 GiB at 32K — comfortable
   on the 63.9 GB host.
3. **Speed scales badly with context length, not with `-c`.** At the same 2K prompt all three
   windows prefill/decode identically (~56 tok/s / ~5.9 tok/s); the rate then drops with the
   *prompt/context length in use*: prefill 43.3 tok/s at 7K, 35.3 at 14K, 27.2 at 28K; decode 4.24,
   2.74, 1.69 tok/s. A near-full 32K call therefore costs ≈17 min of prefill — the wide window is
   usable for batch work, not for interactive turns.
4. **Verdict.** 16K is the practical batch window for this CPU tier and is the window used for the
   real run in §4 (it lets the largest single region message — a 9,750-token tool result — fit one
   chunk without the shrink fallback). 32K loads and runs correctly and is documented as
   usable-but-slow; no default was changed.

## 4. The real run: resume → trim → staged compact → continue

Input: the real medium DSH session `2821cfef-c30b-402f-8897-dee41d2de7bf` — a 297-event
subagent session (`delegationDepth 1`, `origin: subagent`, cwd `D:\Projects\LLM\Hardness\dsh-vs`)
written by the shipped harness — copied read-only into the isolated workshop home. The M11 copy
started from the M10 state (306 events / 317,916 B / sha256 `5aa34d12…`, VERIFIED). All model calls
went to the local 16K sidecar on `127.0.0.1:9173`; the workstation was otherwise idle, so the
per-call numbers are comparable with §3.

### 4.1 Resume + context trim at 16K

`lin chat --headless --json … --max-tokens 512` with the resume prompt; the JSON preflight event:

```text
action=trimmed window=16384 reservedOutput=512 safetyTokens=512 budgetTokens=15360
requestTokens=90785 finalTokens=10965 source=tokenize
trimmedToolResults=40 trimmedToolResultBytes=173986 trimmedMessages=52 trimmedMessageBytes=85821
```

The 90,785-token request was trimmed tool-results-first (40 result bodies) and then by dropping 52
old whole message groups, down to a 10,965-token counted request; the model call billed 5,284 prompt
tokens. The turn completed in 121.0 s (exit 0). Journal: **314 events / 321,019 B / sha256
`5d50df69…` VERIFIED**. This is the M9/M10 trimmed-resume behavior at the wide window (and a check
that the preflight really budgets against the `/props` 16384 it recorded on every
`request/context` row).

### 4.2 Staged compaction

`lin compact` on the same home with the same local route (no special flags: the staged path is the
automatic fallback when the one-shot summarization preflight refuses):

- budget: window 16384, routed output reservation 512, headroom 4096, threshold 11,776
- selection: 81 surface nodes, seq 10–308, **73,069 shadowed tokens** (DSH heuristic)
- staged plan: 8 map chunks + 1 merge call; per-call generation cap 2,048
- **wall 1,950,389 ms (32.5 min)**; the sum of the nine call walls is 1,949 s, so ~100% of the wall
  is model time (the journal/restore-point work is negligible)

| call | source | request tok | input tok (uncached) | cache read | output tok | wall | TTFT | prefill tok/s | decode tok/s |
|---|---|---|---|---|---|---|---|---|---|
| map 1 | 19 messages | 9,217 | 7,097 | 1,481 | 568 | 328.9 s | 172.3 s | 41.2 | 3.63 |
| map 2 | 3 messages | 1,634 | 379 | 1,486 | 114 | 26.5 s | 7.5 s | 50.5 | 5.99 |
| map 3 | 10 messages | 12,516 | 8,968 | 1,486 | 199 | 288.9 s | 227.9 s | 39.4 | 3.26 |
| map 4 | 6 messages | 12,371 | 10,930 | 1,486 | 169 | 350.0 s | 292.3 s | 37.4 | 2.93 |
| map 5 | 9 messages | 12,887 | 9,289 | 1,486 | 258 | 318.1 s | 236.5 s | 39.3 | 3.16 |
| map 6 | 20 messages | 13,697 | 6,399 | 1,486 | 346 | 240.9 s | 151.8 s | 42.1 | 3.89 |
| map 7 | 10 messages | 9,071 | 4,152 | 1,486 | 197 | 136.7 s | 94.0 s | 44.2 | 4.61 |
| map 8 | 4 messages | 7,096 | 3,020 | 1,486 | 272 | 117.0 s | 63.9 s | 47.3 | 5.12 |
| merge 1 | 8 notes | 2,809 | 2,361 | 439 | 535 | 142.4 s | 45.6 s | 51.8 | 5.53 |

Aggregate usage (also recorded on the `compaction/summary` row): **52,595 uncached input / 12,322
cache-read / 2,658 output tokens** — i.e. the whole 73K-token region was read once by the model.
Every map chunk kept the conversation's tool-call/result pairs together (the planner groups them);
the last chunk carried the newest region content. The nine calls split into ~66% prefill/TTFT
(1,291 s) and ~34% decode (657 s); decode at ~12K context runs at 2.9–3.9 tok/s, matching §3.

Durable outcome: `compaction/start` seq 314 → `compaction/summary` 315 (shadowedRange `{start:10,
end:308}`, 81 shadowed seqs, shadowedTokenCount 73,069, provider `local-llama-cpp`, model
`qwen2.5-7b`, maxTokens 2,048 — the staged per-call cap, usage = the aggregate above) →
`user/message` 316 with `surfaceOp {op:"replace", startSeq:10, endSeq:308}` and the framed
`<compacted-summary>` checkpoint → `compaction/end` 317. **Journal: 318 events / 323,451 B / sha256
`d5e37724…` VERIFIED.**

The checkpoint summary is a real handoff (726 framed tokens), not a generic restatement. Its
durable content includes, verbatim: the DictShelf `dev` branch state, the `host-filter` worktree's
`share-links` WIP commit `8f27e9f4` and the touched files (`AndroidManifest.xml`, `collection.go`,
`setup.js`, `docs/share.md`, `i18n/*.json`, `folders-dialog.html`), the note that `make check`
passed except 5 `[no test files]` packages, the open build-output failures, and a concrete
`Next action:` line. Each named identifier was then checked against the shadowed rows themselves
(`DictShelf` in 140 rows, `host-filter` 73, `share-links` 37, `collection.go` 23,
`folders-dialog.html` 20, `make check` 17, `AndroidManifest.xml` 16, `8f27e9f4` 10) — the map-reduce
summary recombined session facts rather than inventing them. The 7B tier therefore compacts a
region ~4.5× its window into a usable checkpoint (quality caveat: map-reduce still compresses; the
same read-back discipline as M10 applies for anything safety-critical).

### 4.3 Post-compaction continuation

`lin chat --headless --json … --max-tokens 512` with "Continue the task from the checkpoint … write
`continue.txt` … read it back":

- preflight `action=fit`, window 16384, budget 15,360, **request 2,028 tokens, zero trims** — the
  compacted surface is small;
- first model output: `write` tool call (`continue.txt`, 18 bytes) → tool result → `read` tool call →
  result (`STAGED_CONTINUE_OK`) — **no checkpoint echo**, the M10 failure mode stays gone at the
  staged checkpoint;
- final text `STAGED_CONTINUE_OK`; **wall 27.3 s**, exit 0; the workspace file exists
  (`continue.txt`, 18 B);
- journal: **335 events / 329,822 B / sha256 `e2244612…` VERIFIED**.

The sequence the milestone was asked for — resume, trim, compact staged, continue — is complete on
the real line session copy, and every step VERIFIED.

## 5. Shipped DSH acceptance and M4 web drill

The final journal (335 events / 329,822 B / sha256 `e2244612…`) was copied — never shared — into
isolated reader/writer roots under `.soak\m11\`, and the installed app at `C:\Linhome\app` was
imported read-only:

| check | result |
|---|---|
| `lin journal verify --require-complete` before | 335 events, `e2244612…`, VERIFIED |
| `node tools/m2/dsh-reader.mjs reader-check` | `RESULT=OK`; persistence listed the session, frames/checksums/seqs decoded, `checkSessionLog accepted`; event histogram includes `compaction/start` 1, `compaction/summary` 1, `compaction/end` 1, 44 tool calls / 44 tool results, 4 turns |
| `node tools/m3/dsh-session-controller.mjs ui-read` | **RESULT=OK, 22 checks 0 failed**: cold open + `validateSessionLog`, balanced history (no closers), projections (title, agent preset `standard`, permission badge `danger-full-access`), `modelSelection.lastUsed = local-llama-cpp/qwen2.5-7b/off` while the **durable `model/selection` row stays `deepseek-account/deepseek-flash/max`** (M9's never-rewrite rule), `request/header` `maxTokens 512`, `request/context` **`contextWindow 16384`**, packed assistant streams (35 messages → 29,008 expanded chunks) |
| `node tools/m2/dsh-reader.mjs write-probe` | `RESULT=OK`, 335 → **337** events (appended seq 335–336) through the shipped write handle |
| `lin journal verify` after the DSH write | 337 events, **VERIFIED** |
| M4 web drill (`tools/m4/run-m4-web-drill.ps1` on this journal) | **85 checks passed, 0 failed**, exit 0: shipped `dsh web` booted on an isolated temp home (ephemeral port 5746, never 5363), browser-token → Cookie auth (401/303/302/403 Host-trust), `session/list` + `session/projections` + `session/state` + `session/events` for the lin session through its **durable subagent address**, the same reads for a native DSH control, cold/idle rows (no Agent activated, no model call), and the safety roll-up (live 5363 listener survived, live-home hashes byte-identical, copied journals unmutated, no provider traffic) |

Three M4 harness generalizations were needed to make the drill accept a **real supplied DSH journal**
— each is a drill expectation, not a writer/reader contract violation, and each is now part of the
harness:

1. `-ExpectedPermission` (new): the drill hardcoded the `workspace-write` badge for its own generated
   lin session; a supplied real DSH session legitimately ran with `danger-full-access` and its
   durable `permission/preset` row must not be rewritten. The default behavior for generated
   sessions is unchanged; a supplied journal now pins the observed preset explicitly.
2. `session/events` for a supplied subagent child opens through its durable parent address
   (`{kind:'subagent', parentSessionId, childSessionId}`) — the same address the drill already used
   for the control journal; the real medium session is a subagent child.
3. Control-journal auto-pick skips a candidate whose header id equals the supplied lin journal id —
   otherwise a copy of the same live session lands twice in one temp home (the first M4 attempt
   failed with `asOfSeq=296 lastSeq=334` for exactly this reason). The auto-picked control remains a
   *different* native DSH session, as the drill intends.

Earlier M4 runs on generated lin sessions are unaffected (the generated-session path still pins
`workspace-write`, `session/events` uses a plain session address, and the fresh journal has no matching
live candidate).

## 6. Tests and gates

Offline (mock gateway, no network, no provider spend):

```powershell
cd tools\lin
gofmt -l .            # empty
go vet ./...
go test ./...         # all packages green
go test ./internal/chat -run 'TestStaged' -v
go test ./cmd/lin -run 'TestCompactCLI' -v
```

The staged tests (all mock-gateway, no model) pin:

| test | what it proves |
|---|---|
| `TestStagedCompactionChunksMergesAndWritesTheDSHContract` | a >window region is split and merged; the map requests cover every prompt marker exactly once, oldest to newest, with tool calls and results never split and no chunk starting with an orphan result; the last chunk carries the newest region content; the journal gains exactly 4 rows and verifies; `compaction/summary` carries the exact shadow range/seqs/token price, the local route, the per-call cap and the aggregate usage; the checkpoint frame appears once; a resumed request opens with the checkpoint, carries no shadowed content, and the continuation turn completes |
| `TestStagedCompactionOneShotStillUsedWhenTheRegionFits` | a fitting region stays one model call, no staged report |
| `TestStagedCompactionFailsCleanlyWhenEvenChunksCannotFit` | a window too small for fixed prompt + minimal chunk fails before any HTTP send, message names "nothing was sent", server request count 0, journal byte count unchanged |
| `TestStagedCompactionHierarchicalMerge` | partial notes that do not share a window are merged in ≥2 rounds / ≥2 merge calls (measured shape: 7 map, 6 merge, 3 rounds), still one compaction |
| `TestStagedCallRetriesWhenTheModelCallsATool` | a scripted tool-call-instead-of-summary answer is retried once without tool schemas and the run still lands one clean compaction |
| `TestStagedUnitsKeepToolPairsInOneUnit` | the chunk-boundary unit rule (assistant tool call + its results) |
| `TestCompactCLIStagedFallback` (cmd) | end-to-end CLI: `--json` report has `staged`, stderr has the progress lines, model-call count matches the reported calls, journal has exactly one four-row bracket |

Non-offline gates used for this milestone: `gofmt -l`, `go vet ./...`, `go test ./...`, plus the
real-run/acceptance evidence in §4–§5.

## 7. Findings

1. **The M10 staged-compaction blocker is closed on the real line session.** A 73,069-token region
   against a 16K window was summarized by 8 bounded chunks + 1 merge into the one DSH checkpoint in
   32.5 min, landed the exact four-row v4 bracket, and continued a post-compaction turn (27.3 s,
   write + read, no echo). The region/window ratio was ~4.5×; M10's equivalent one-shot request was
   refused before any send.
2. **The reduce phase must be text-only.** The first real staged smoke failed because the 7B model
   answered the merge request with a *tool call* (the request still carried the conversation's tool
   schemas). Merge calls now drop tool schemas and a text-less staged call is retried once; the
   rerun completed. This is a model-tier behavior worth knowing: an instruction not to call a tool
   is weaker than not offering one.
3. **The summary is faithful enough to resume from.** Concrete identifiers and decisions from the
   shadowed span all appear in the checkpoint (checked against the rows, §4.2), and the resuming
   model used the checkpoint to act. Map-reduce compression is real, though: ~73K tokens became
   726 framed tokens; details not salient to a handoff are lost by construction.
4. **The measured wide-window envelope is now explicit.** 16K is the practical CPU batch window
   (7.9 GiB RSS, 35.3 tok/s prefill at 14K prompt, 2.74 tok/s decode at 14K context); 32K runs and
   reports its true window (`/props` 32768, 8.8→9.1 GiB) but near-window calls are ~17 min of
   prefill. Prefill and decode are functions of the context *in use*, not of the configured `-c`.
5. **CPU time is the staged-compaction cost.** 52.6K uncached input + 2.7K output tokens = 32.5 min;
   the nine calls' walls sum to 99.9% of the run. That is batch work, and the reason the 16 GB-GPU
   tier (M10 projection) remains the plan for daily use.
6. **The shipped readers accept the result without any writer change.** `reader-check`, `ui-read`,
   `write-probe` and the M4 web drill all pass on the staged-compaction journal; the only changes
   needed were in the M4 *drill*'s expectations for a supplied real (subagent, danger-full-access)
   session (§5), not in the durable format.
7. **A real 90K DSH session now fits the local workflow end to end**: copy → resume with preflight
   trim → staged compact → continue → journal verify → shipped DSH read/write → isolated web drill,
   with no remote request and no provider key on any step.

## 8. Remaining gaps and limits

1. **GPU is still the unlock for daily use.** Staged compaction on CPU works but the total prefill
   of a 73K-token region at 27–51 tok/s is ~30–45 min of model time; decode at long contexts is
   1.7–4.2 tok/s. The M10 16 GB-GPU projection (7–25× prefill, ~55–80 tok/s decode) applies; a
   staged CPU run is batch work, not interactive compaction.
2. **Map-reduce loses detail by construction.** Partial notes are bounded (`window/8`), so a very
   large region is summarized with more compression than a one-shot fitting window would allow.
   The final merge restores structure, not every fact. The 7B summaries remain handoff-shaped, and
   the M10 read-back discipline still applies to 7B content.
3. **No per-chunk parallelism.** Chunks run sequentially on one sidecar slot. Running several
   llama-server slots or several servers in parallel would multiply memory and is not implemented.
4. **The staged path is local-only.** A remote provider keeps the one-shot summarizer (its window
   is large); staged compaction is entered only after the local preflight refuses. `lin compact`
   exposes no forced-staging flag, and the automatic `--compact-auto` path uses the same fallback.
5. **Per-call timings are client-side, not server-side.** Prefill/decode rates in the report derive
   from TTFT and usage; the sidecar's `message_delta.timings` are still not parsed (unchanged from
   M8/M9/M10), and the aggregate `usage` on the summary row is a sum across calls by design.
6. **Approvals, subagent semantics, and the remote route are unchanged** in this milestone; the
   medium DSH session is itself a subagent child (`delegationDepth 1`, `origin: subagent`), and the
   readers accept it as such.
7. **No defaults changed.** 8K stays the preset hint; 16K/32K are explicit `--ctx` values with a
   measured envelope. The local `--max-tokens`/headroom sizing is unchanged.

## 9. Evidence and rerun recipe

State is gitignored under `<work>\.soak\`. Evidence lives in `<work>\.soak\m11\evidence\`:

```text
start-8k/16k/32k.json + .wall.txt, stop-8k/16k/32k.json   window starts/stops (ctx, pid, argv, /props)
measure-8k/16k/32k.json                                    per-window load/RSS/props/probes (llama-server timings)
start-active-16k.json / props-active-16k.json              the real-run sidecar (pid 2240, port 9173, n_ctx 16384)
resume-medium-16k.ndjson                                   resume + trim turn: preflight event + final text
staged-medium-16k.json                                     staged compaction report (staged.calls[], usage, outcome)
staged-medium-16k.err                                      the 18 [staged] progress lines (per map/merge call)
staged-medium-16k.wall.txt                                 STAGED_MEDIUM_16K_EXIT=0 WALL_MS=1950389
continue-after-staged.ndjson                               post-compaction turn: preflight fit, write+read, final text
reader-check.txt / ui-read.txt / write-probe.txt           shipped DSH reader + session-controller + writer results
write-probe-verify.txt                                     lin journal verify after the DSH write
m4-web-drill-evidence.txt                                  M4 web drill full log: "checks: 85 passed, 0 failed"
                                                           (m4-web-drill.txt is only the tail line capture)
smoke2-staged.*                                            the measured reduce-phase failure (tool call, no text)
smoke3-staged.*                                             the fixed 3 map + 1 merge smoke on the 7B sidecar
smoke-staged-16k.*                                         first smoke: the region fit one call (one-shot preserved)
stop-final.json                                            validated stop: pid 2240, portFree true
```

The final journal is `<home-medium>\sessions\--D-Projects-LLM-Hardness-dsh-vs--\
2821cfef-c30b-402f-8897-dee41d2de7bf\session.v4.jsonl.zstd` (335 events / 329,822 B / sha256
`e2244612…`; the pre-compaction state was 314 events / 321,019 B / sha256 `5d50df69…`, the M11 input
copy 306 events / 317,916 B / sha256 `5aa34d12…`). All copies used for the shipped DSH readers are
under `.soak\m11\dsh-read\sessions` and `.soak\m11\dsh-write\sessions`; nothing was written under
the live home.

Rerun (the order that produced §3–§5):

```powershell
cd tools\lin; go build -o lin.exe .\cmd\lin
# §3: for each window: local start --ctx N, probe prompts via /props + /tokenize +
# /v1/chat/completions (scripts under .soak\m11\scripts), local stop
lin.exe local start --model qwen2.5-7b --cache-root <cache> --ctx 16384 --threads 8 --offline
lin.exe chat --headless --json --home <home> --workspace <ws> --provider local `
  --base-url <base> --model qwen2.5-7b --effort off --max-tokens 512 --max-turns 8 `
  --local-cache-root <cache> --session-id 2821cfef-... < resume.txt        # prompt on stdin
lin.exe compact --home <home> --session-id 2821cfef-... --provider local `
  --base-url <base> --model qwen2.5-7b --effort off --local-cache-root <cache> --json
lin.exe chat --headless --json ... --session-id 2821cfef-... < continue.txt  # post-compaction turn
lin.exe local stop --cache-root <cache>
Get-Process llama-server                                     # must be empty
```

Offline gates used for this milestone (no provider call):

```powershell
cd tools\lin
gofmt -l . ; go vet ./... ; go test ./...
go test ./internal/chat -run 'TestStaged' -v
go test ./cmd/lin -run 'TestCompactCLI' -v
go test ./internal/local -run 'TestProbeProps|TestCountTokens'
```

## Sources and contracts

- The v4 compaction rows, surface replacement and shadow-price protocol:
  [M6-COMPACTION.md](M6-COMPACTION.md) §1, `packages/compaction/compaction/src/types.ts`,
  `packages/compaction/compaction-basic/src/{region,summarizer}.ts`,
  `packages/session/session-format-v3-to-v4/src/relationships.ts`.
- The local-route preflight, window resolution and checkpoint tier:
  [M9-PREFLIGHT.md](M9-PREFLIGHT.md), `internal/chat/preflight.go`.
- The 7B tier, its pinned artifact and the one-shot refusal this milestone replaces:
  [M10-7B.md](M10-7B.md) §1, §7.
- Local model/quant/projection context: [LOCAL-RUNTIME.md](LOCAL-RUNTIME.md) §2, §8.
- Shipped-reader/UI harnesses: [`tools/m2`](../m2/README.md), [`tools/m3`](../m3/README.md),
  [`tools/m4`](../m4/README.md).
