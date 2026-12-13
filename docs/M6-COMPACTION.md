# M6 — context compaction and checkpoints for `lin`

**Status: implemented, offline-verified against the shipped DSH v4 reader and
writer.** Branch `lin/m6-compaction` (worktree
`D:\Lin_projects\worktrees\lin-m6-compaction`), base `lin/m5-memory`
(`3e205b85`), tool version `0.6.0`.

**Goal.** Give the own harness `lin` the second half of the context story M5
started: when a workshop conversation outgrows the routed window, compact the
old model-visible span into a checkpoint summary — using **the shipped DSH
durable contract**, so either engine can continue the session — and take a
verified pre-compaction restore point first.

The contract of record is the DSH source, not prose: every rule below was read
from `C:\Linhome\app` (configured as `DSH_APP`) and then verified by replaying
`lin`-written rows through the shipped `session-persistence-jsonl`,
`checkSessionLog`, `session-data-persisted`, `validateSessionLog`,
`foldSurface`, and the shipped write handle. M2/M3 built the same way; see
[`docs/M2-COEXISTENCE.md`](M2-COEXISTENCE.md) and
[`docs/M3-UI-RESUME.md`](M3-UI-RESUME.md).

Safety record for every run in this note: the live home `C:\Linhome\home` was
only read (M0 copies); every write happened under temp workshops; no DSH process
was started or restarted; the web UI was not touched; no provider API was called
(a loopback mock served the Messages wire with a dummy in-process key); nothing
was pushed.

---

## 0. TL;DR

| # | Claim | Result |
|---|---|---|
| 1 | `lin compact --session-id` writes the shipped v4 compaction sequence: `compaction/start`, `compaction/summary`, a `compact-checkpoint` `user/message` with `surfaceOp {op:"replace"}`, `compaction/end` | **proven** |
| 2 | Replaying the journal folds the replacement: the model-visible surface is system head → checkpoint → retained tail; the shadowed rows stay in the log | **proven** (Go replay + shipped `foldSurface`) |
| 3 | The **shipped DSH reader** loads the compacted journal, and `checkSessionLog` + `validateSessionLog` accept it as a resume seed | **proven** (`tools/m6/dsh-compaction-reader.mjs`) |
| 4 | The **shipped DSH writer** write-opens the compacted journal (lease + full re-validation) and continues it with a turn bracket | **proven** (write-probe, 34 → 36 events) |
| 5 | Resume after compaction: `lin chat --session-id` assembles context from the compacted surface only, without duplicating the compaction or losing log rows | **proven** (Go tests) |
| 6 | A verified journal copy + manifest is written under `<home>/snapshots/linhome-compaction/` before any compaction row; a live path is refused | **proven** (drill, rollback test) |
| 7 | Threshold-gated auto mode (off by default) compacts at a turn boundary when the estimated pressure reaches the threshold; below it nothing is written and no model call is made | **proven** (Go tests) |
| 8 | Crash/torn-tail safety: a torn final frame is repaired on open; an unmatched `compaction/start` is completed or aborted on the next run; a failed summary writes no compaction rows | **proven** (Go tests) |
| 9 | The living-memory injection block survives compaction (it lives in the rebuilt system prompt, never in the shadowed surface) | **proven** (Go test with a real plugin-schema store) |

---

## 1. The DSH v4 compaction contract (source research)

All paths below are relative to the installed harness root (`C:\Linhome\app`).

### 1.1 Row types

Declared in `packages/compaction/compaction/src/types.ts`:

| Row | Payload | Notes |
|---|---|---|
| `compaction/start` | `{compactionId, sourceCommandId?, turn: number\|null}` (`types.ts:24`) | log-only; durable compaction lock until one `compaction/end`; `turn: null` is a standalone bracket between turns |
| `compaction/summary` | `{compactionId, sourceCommandId?, summary: ContentBlock[], shadowedRange: {start, end}, shadowedSeqs, shadowedTokenCount, provider, model, maxTokens?, usage?, rawOutput?, llmStreamCall?}` (`types.ts:34-67`) | log-only, **no** `surfaceOp`; the actual surface replacement is the immediately following `user/message` (`types.ts:2-8`, `25-33`) |
| `compaction/end` | `{compactionId, sourceCommandId?, turn: number\|null, error?}` (`types.ts:72`) | log-only; successful end requires exactly one summary |
| `compaction/prune` | `{shadowedRange, shadowedSeqs, shadowedTokenCount}` (`types.ts:82-89`) | model-free tool-result pruning; `lin` does not write it |

`CompactionResult.shadowedRange` is a **surface-position** span, not a numeric
interval: after a prior replacement has landed a high-seq checkpoint at an older
position, `start` can be greater than `end`; `shadowedSeqs` is the authoritative
set (`types.ts:107-119`).

The replacement checkpoint source is `{kind:"compact-checkpoint", compactionId,
sourceCommandId?}` (`packages/compaction/compaction/src/checkpoint.ts:18`,
`32-40`). The replacement message content is framed text
(`packages/compaction/compaction-basic/src/summarizer.ts:24-27`, `52-53`,
`160-171`): preamble + `<compacted-summary>` + summary blocks +
`</compacted-summary>`.

### 1.2 Surface semantics

- A message-producing event carries `surfaceOp` (`packages/core/session/src/types.ts:441-456`):
  `"append"`, or `{op:"replace", startSeq, endSeq}` where both endpoints must be
  **current surface nodes** and `sourceEventSeqs` must include every shadowed node
  (`types.ts:447-456`, `458-470`).
- The canonical fold splices the replacement node into the **start** of the
  shadowed range (`packages/core/session-store/src/surface.ts:91-112`, `247-269`);
  the log itself is never rewritten.
- Node 0 holding the system prompt is protected: only a `system/message` over
  exactly that node may rewrite it (`surface.ts:169-182`; the format validator
  applies the same rule at `packages/session/session-format-v3-to-v4/src/relationships.ts:135-157`).
- The summary row prices its own replacement: `shadowedTokenCount` is the fixed
  heuristic price of the shadowed nodes and is the shadow price the token meter
  subtracts on the next event (`packages/llm/token-meter/src/surface-projection.ts:46-95`).

### 1.3 The transaction (compaction-basic)

- `compactSurfaceRegion` appends `compaction/start` **before** summarization
  yields (that marker is the lock), then on success appends the summary record
  and the replacement `user/message` in one synchronous commit, then
  `compaction/end`; every later failure makes exactly one close attempt, and a
  failed close leaves the unmatched start detectable
  (`packages/compaction/compaction-basic/src/region.ts:158-277`).
- The commit body is `region.ts:477-528`: summary append (`497-511`), replacement
  `session.append('user/message', checkpointMessage, {surfaceOp:{op:'replace',…},
  sourceEventSeqs:[startSeq, summarySeq, ...shadowedSeqs]})` (`512-515`).
- Range selection never shadows the protected head and never splits a
  tool-call/result pair (`region.ts:118-156`; `packages/compaction/compaction/src/tool-pairing.ts:112-126`).
- Summarization replays the system head + the shadowed region in surface order,
  then appends the compaction instruction as the final user message, so the
  auxiliary call is a prefix of the routed request for provider cache reuse
  (`region.ts:550-569`; `summarizer.ts:28-49`, `103-158`). A max-tokens or error
  finish fails closed; a framed summary must price smaller than the shadowed
  span (`region.ts:392-434`).
- Manual idle compaction (`compactNow`, `packages/compaction/compaction-basic/src/index.ts:490-556`)
  requires an idle agent, selects a range with `retainTokens = 0` (minimal safe
  tail), takes the restore point, then runs the transaction with `owner: null`.
- Policy defaults (`packages/compaction/compaction-basic/src/config.ts:20-24,101-106,180-240`):
  `thresholdRatio` 0.8, `retainRatio` 0.16, `headroomTokens` 65536;
  `thresholdTokens = floor(min(window*ratio, window - reservedOutput - headroom))`
  and `retainTokens` must stay below it. `maxTokens` (the summary generation cap)
  defaults to the headroom.
- Automatic pressure compaction runs **between steps inside the open turn**
  (`index.ts:207-260`, `344-458`).

### 1.4 Format/reader validation the rows must satisfy

`packages/session/session-format-v3-to-v4/src/relationships.ts`:

- `compaction/start` overlaps no open bracket; its `turn` must equal the open
  turn or be `null` (`251-256`).
- `compaction/summary`/`end` must match the open bracket id **and**
  `sourceCommandId` (`270-275`); one summary per bracket (`260-262`); a
  successful end requires the summary (`263-267`); a later `turn/*` event while
  a bracket is open is rejected unless the bracket is inherited before an
  end-seed (`288-295`, `349`).
- `compaction/summary` `shadowedRange.start/end` must be earlier seqs that are
  **current surface positions**, and `shadowedSeqs` must equal that exact
  surface slice; the protected head cannot be shadowed (`277-286`).
- The replacement `user/message` with a `compact-checkpoint` source must have
  its `compactionId`/`sourceCommandId` correlated with the open bracket
  (`344-347`), and the replacement range/source-reference rules above
  (`foldSurface`, `135-157`).

The resume-side validator `checkSessionLog`
(`packages/core/session/src/validation.ts:496-519`) and the surface replay
validator `validateSessionLog` (`packages/core/session-store/src/validation.ts`)
then accept the log on a cold open. The `compaction/*` types are in
`KNOWN_SESSION_EVENT_TYPES` (`packages/core/session/src/known-event-types.ts:33-36`).

### 1.5 Token estimator (shadow-price compatibility)

`packages/llm/token-meter/src/estimate.ts`: four UTF-16 characters per token
(`13`), four tokens per content block (`15-19`), text/reasoning by text density,
tool-call by name + arguments, four tokens of role framing per message
(`42-63`, `73-93`). `lin` reimplements exactly this estimator so its
`shadowedTokenCount` agrees with the DSH token-meter projection.

### 1.6 Restore point (what DSH does)

Manual compaction requires a verified filesystem restore point before the
transaction (`packages/compaction/compaction-basic/src/restore-point.ts:1-17`):
on Windows it runs `tools/linhome-backup.ps1`, which copies the **whole harness
home**, re-hashes every file, writes `manifest.json`/`manifest.sha256`, and only
then advances `serie.json`; the guard is enabled by `restorePoint.enabled`
(default `false`) and can be turned off with `LINHOME_DISABLE_RESTORE_POINT`
(`restore-point.ts:26`, `335-369`; config surface at
`packages/compaction/compaction-basic/src/types.ts:45-72`). Automatic compaction
is a safety net and takes no snapshot (`types.ts:45-54`).

---

## 2. What `lin` implements

New/changed code in [`tools/lin`](../tools/lin):

| File | Role |
|---|---|
| `internal/chat/surface.go` | Surface fold over the durable log: `append`, positional `replace`, protected system head, tool-pairing balance, current model-visible messages. `replayEvents` now resumes from this fold, so a compacted session loads its compacted surface. |
| `internal/chat/budget.go` | DSH-compatible fixed-heuristic token estimator + context budget resolution (`window`, `reservedOutput`, `headroom`, `thresholdTokens`, `retainTokens`), pressure estimate from the surface heuristic and the gateway-observed usage (whichever is larger). |
| `internal/chat/compact.go` | The compaction engine: range selection, summarization call, shrink check, durable row sequence, replay simulation before write, orphan recovery, manual/auto policy. |
| `internal/chat/restorepoint.go` | Verified pre-compaction journal copy + manifest + rotation + rollback helper, live-path refusals. |
| `internal/chat/chatcompact.go` | Chat wiring: automatic turn-boundary entry point, manual entry point, NDJSON/plain sink projection (`{"type":"compaction",…}`). |
| `cmd/lin/compact.go` | `lin compact --session-id` CLI, exit codes, human/JSON report. |
| `cmd/lin/chat.go` | `--compact-auto` + policy flags. |

### 2.1 Row sequence written (exact shapes)

```text
compaction/start    {"compactionId":"<uuid4>","turn":null}
compaction/summary  {"compactionId":…,
                     "summary":[{"type":"text","text":…}],
                     "shadowedRange":{"start":<surface seq>,"end":<surface seq>},
                     "shadowedSeqs":[<surface seqs in order>],
                     "shadowedTokenCount":<fixed-heuristic tokens>,
                     "provider":"deepseek-official","model":"deepseek-flash",
                     "maxTokens":<cap>,"usage":{…},"rawOutput":[…]}
user/message        {"role":"user","content":[<framed checkpoint text>],
                     "source":{"kind":"compact-checkpoint","compactionId":…},"id":…}
                    surfaceOp: {"op":"replace","startSeq":…,"endSeq":…}
                    sourceEventSeqs: [startSeq, summarySeq, ...shadowedSeqs]
compaction/end      {"compactionId":…,"turn":null}
```

The summary is written without `llmStreamCall` (the summarize call is `lin`'s
own gateway call, not a call through a DSH context's `ctx.llm.stream()`), with
`rawOutput` present; DSH's format and surface validators accept both marked and
unmarked summaries (`types.ts:54-67`). The checkpoint message id is
`<session-id>-msg-<replacementSeq>`, like every other `lin` message id.

### 2.2 Selection and policy

- Protected node 0 (system prompt) is never shadowed; later `system/message`
  nodes are ordinary surface nodes.
- The retained tail is chosen from the surface tail by the resolved
  `retainTokens`; the cut is moved backwards until the tool-call/result pairing
  is balanced before it, and the range end must leave a balanced cut after it.
- Manual (`lin compact` with no retain flags) forces the minimal safe tail,
  matching DSH `compactNow`; `--retain-tokens`/`--retain-ratio` can keep more.
  Auto mode keeps the configured retained tail.
- Threshold: `thresholdTokens = floor(min(window*0.8, window - reservedOutput -
  headroom))` with `headroom` default 65536 (the CLI default; pass a small value
  to test), `retainTokens` default `0.16 * (window - reservedOutput)`. The window
  comes from `--context-window`, else the log's last `request/context` row, else
  1048576. The pressure estimate is the non-system surface price + current
  system prompt + tool schemas, raised to the last gateway-observed prompt count
  when that is larger.
- Auto mode is off by default. `lin compact` is always manual/forced unless
  `--if-over-threshold` is passed.

### 2.3 Idempotence, crash and replay safety

1. **Simulate before write**: the four proposed rows are folded over the current
   log; the write is refused unless the fold ends with no open bracket and
   exactly one more successful compaction.
2. **Repair on next run**: an unmatched `compaction/start` from a crash is
   repaired before any new transaction. If the summary and replacement already
   landed, `lin` appends the missing successful `compaction/end` (idempotent
   completion); otherwise it closes the bracket with an `error` end (valid v4,
   no summary required). A bracket whose `turn` is non-null (a foreign DSH
   in-turn transaction) is refused, not repaired.
3. **Torn tail**: `journal.OpenSession` already truncates a torn final frame to
   the complete prefix (M1 behavior); the M6 test drills an orphan start plus a
   torn frame and then compacts successfully.
4. **No duplicate on resume**: resuming `lin chat` folds the existing replacement
   exactly once and writes no compaction rows; the original rows stay.
5. **Failure writes no content**: the summary request happens after the restore
   point; a truncated/empty/non-smaller summary returns an error before any
   compaction row is appended.

### 2.4 Restore point and rollback

```
<home>/snapshots/linhome-compaction/<UTC timestamp>-pre-compaction/
  session.v4.jsonl.zstd     byte-identical copy of the pre-compaction journal
  manifest.json             formatVersion 1, snapshotId, label, createdAt,
                            sessionId, sourcePath, sourceHome, journalFile,
                            fileCount/totalBytes/files[path,size,sha256],
                            journal{encoding,bytes,sha256,frames,tornTail,
                            eventCount,firstSeq,lastSeq,eventSequenceSha256},
                            tool{name:"lin",version}
  manifest.sha256           "<sha256>  manifest.json"
  (incomplete.marker only while the snapshot is being written)
```

The snapshot store must stay inside the workshop home and the source journal must
be inside it too; a live DSH home or a live journal path is refused (`Refusalf`,
CLI exit 4). The copy is hashed twice (source and destination), verified with
`journal verify` semantics, and only then is the manifest published and the
incomplete marker removed; a failure deletes the partial snapshot and aborts the
compaction before any compaction row. `--snapshot-keep N` rotates older verified
snapshots (the current one always survives).

**Rollback** (manual, documented rather than a `lin` command — a destructive
restore of a session journal is an operator action): with no writer holding the
session lease, verify the snapshot (`manifest.sha256` + `manifest.json` hashes)
and copy `<snapshot>/session.v4.jsonl.zstd` over the session's
`session.v4.jsonl.zstd`; then `lin journal verify --require-complete` and the
shipped DSH reader (M2/M6 harness) confirm the restored log. The Go test
`TestManualCompactionRestorePointRollback` performs exactly that and asserts the
restored journal is byte-identical to the pre-compaction journal.

### 2.5 Differences from the DSH restore point (honest list)

| | DSH `restorePoint` | `lin` M6 |
|---|---|---|
| Scope | whole harness home (PowerShell `linhome-backup.ps1`) | the one session journal that changes |
| Trigger | manual compaction only; `enabled` defaults `false` | every `lin compact` and every auto compaction (always on) |
| Chain | `serie.json` last-known-good chain + rotation keep | per-snapshot directory chain = lexical `snapshotId` order, `--snapshot-keep` rotation |
| Platform | Windows PowerShell dependency | pure Go, no external process |
| Failure mode | compaction aborted, no rows | compaction aborted, no rows, partial snapshot removed |
| Restore command | `tools/linhome-restore.ps1` | documented manual copy + verify (helper `restorePointRollback` covered by tests) |

---

## 3. Commands

### 3.1 Manual compaction

```powershell
# compact a stored workshop session (standalone turn:null bracket)
lin compact --session-id session-... --home D:\lin-workshop\home

# measure and select only; write nothing
lin compact --session-id session-... --home D:\lin-workshop\home --dry-run --json

# threshold-gated (auto policy) run: no-op below the gate
lin compact --session-id session-... --home D:\lin-workshop\home `
  --if-over-threshold --context-window 120000

# pin the policy explicitly
lin compact --session-id session-... --home D:\lin-workshop\home `
  --context-window 1048576 --threshold-ratio 0.8 --headroom-tokens 65536 `
  --retain-tokens 160000 --summary-max-tokens 8192 --snapshot-keep 5
```

Exit codes: `0` committed or policy no-op, `1` runtime/model failure, `2`
usage/configuration, `3` data/busy state (session not found, open turn, foreign
bracket), `4` safety refusal (live path). `--json` prints the whole
`CompactionReport` (`sessionId`, `mode`, `budget`, `selection`, `restorePoint`,
`compaction`, `recovered`, `noOp`/`noOpReason`).

### 3.2 Automatic compaction in `lin chat`

```powershell
lin chat --home D:\lin-workshop\home --session-id session-... --compact-auto `
  --compact-context-window 1048576 --compact-threshold-ratio 0.8 `
  --compact-headroom-tokens 65536 --compact-retain-ratio 0.16 `
  --compact-max-summary-tokens 8192 --compact-keep-snapshots 5
```

Auto compaction runs at the **turn boundary** (before the turn's `turn/start`),
as a standalone `turn:null` bracket. This differs from DSH, which compact inside
an open turn between steps (`index.ts:207-260`); the standalone form is the
documented manual shape and is accepted by the same validators, and it lets `lin`
prove the session is idle before the transaction. A failed auto compaction is
reported through the sink (`{"type":"compaction",…}` in `--json`, a
`[compaction]` line in the verbose REPL) but never fails the user's turn; the
durable log stays consistent either way. If the estimate is still over the
threshold after one compaction, `lin` does not loop: the next turn proceeds (DSH
retries up to `compactionRetries`, then errors).

---

## 4. Evidence

All commands were run offline in
`D:\Lin_projects\worktrees\lin-m6-compaction`; the live home was never opened for
writing. Full gate:

```text
go test ./...   # cmd/lin, internal/chat, internal/gateway, internal/journal,
                # internal/local, internal/memory, internal/tools all ok
gofmt -l .      # empty
go vet ./...    # clean
```

### 4.1 `lin compact` transcript (real CLI, loopback mock)

```text
$ lin compact --home <temp>\workshop-home --session-id session-m6-drill-0001 \
    --base-url http://127.0.0.1:6611 --context-window 4096 \
    --headroom-tokens 64 --retain-tokens 100 --summary-max-tokens 256
session:                 session-m6-drill-0001
mode:                    manual
context-window:          4096
pressure:                2498 / threshold 3276 estimated tokens (heuristic; headroom 64, reserve 128)
retain-tail:             100 tokens
selection:               4 of 7 surface nodes, seq 7..19, 768 shadowed tokens, 2 retained nodes
restore-point:           …\snapshots\linhome-compaction\20261213T140849.783Z-pre-compaction
restore-manifest:        sha256 f451423d131acc02fb3c3a4b0b7dff2aec28d45a8de58d3b9b5370564647eb11
restore-journal:         …\session.v4.jsonl.zstd (sha256 6ebaf25f…f28973, 30 events, 9261 bytes)
compaction-id:           1f1fd162-2160-4b50-bb04-7beeff1f8693
rows:                    start=30 summary=31 replacement=32 end=33
shadowed-range:          7..19 (4 nodes, 768 heuristic tokens)
summary:                 110 framed tokens (deepseek-official/deepseek-flash)
RESULT:                  COMPACTED (original rows preserved; the checkpoint shadows them on the surface)
```

`lin journal verify <journal> --require-complete`:

```text
bytes:                   10213
frames:                  31 complete
torn-tail:               none
seq-contiguity:          ok 0..33 (34 events)
event-sequence-sha256:   c6d3d764b2b41550507e06d2681152098c09ed8a379a3f1a6f7a7227fab4fa62
RESULT:                  VERIFIED
```

### 4.2 Shipped DSH reader + writer over the compacted journal

`node tools/m6/dsh-compaction-reader.mjs compaction-check --sessions
<home>\sessions --id session-m6-drill-0001 --write-probe`:

```text
RESULT_JSON={"ok":true,"command":"compaction-check","dshApp":"C:\\Linhome\\app",
"id":"session-m6-drill-0001","eventCount":34,"lastSeq":33,
 "header":{"id":"session-m6-drill-0001","version":4,"agentPreset":"standard"},
 "compactionId":"1f1fd162-2160-4b50-bb04-7beeff1f8693",
 "shadowedRange":{"start":7,"end":19},"shadowedSeqs":[7,11,16,19],
 "shadowedTokenCount":768,"surfaceNodes":4,"checkpointSeq":32,
 "checkpointPosition":1,"conversationMessages":4,
 "sessionModel":"checkSessionLog accepted",
 "surfaceValidation":"validateSessionLog accepted",
 "types":{"…","compaction/start":1,"compaction/summary":1,"compaction/end":1},
 "writeProbe":{"beforeEventCount":34,"afterEventCount":36,
               "appendedSeqRange":[34,35],"lastSeq":35}}
RESULT=OK
```

That result is produced by the shipped modules:

- `open(id,'read')` / `open(id,'write')` from `session-persistence-jsonl`
  (frame/checksum/seq + the v4 format relationship validation);
- `checkSessionLog` from `@deepseek-ai/dsh-session`;
- `ctx.sessionData.open` from `session-data-persisted` and `validateSessionLog`
  from `@deepseek-ai/dsh-session-store`;
- `foldSurface` from `@deepseek-ai/dsh-session-store`:
  `surfaceNodes: 4`, `checkpointPosition: 1` (system head at 0, checkpoint where
  the shadowed range was, then the two retained nodes), the shadowed seqs absent
  from the model-visible surface, the checkpoint text leading the derived
  messages;
- the write handle: lease + whole-log re-validation, 34 → 36 events.

`lin journal verify --require-complete` accepts the DSH-appended bytes
(36 events), so both directions close.

The restore point's `manifest.json` records the pre-compaction journal
(30 events, sha256 `6ebaf25f…`), its own manifest hash, and
`tool{name:"lin",version:"0.6.0"}`; the drill re-hashes `manifest.json` and the
copied journal and asserts both against the manifest.

### 4.3 Test coverage (Go, offline, mock endpoints)

| Test | Proves |
|---|---|
| `TestSurfaceFoldShadowsReplacedRange` | replay fold: checkpoint splices into the range position, retained tail follows, shadowed rows stay in the log |
| `TestEstimateMatchesDSHFixedHeuristic` | the estimator matches the DSH fixed-density rules (4 chars/token, 4/block, 4/role, tool-call by name+arguments, UTF-16 length) |
| `TestManualCompactionWritesDSHContract` | full manual transaction; exact row shapes/seqs/ids/ranges/source refs; journal verifies; original rows remain; resume request = checkpoint + retained tail exactly once; no duplicate compaction on resume |
| `TestCompactThresholdGate` | gate below threshold: zero model calls, zero bytes; above threshold: compacts |
| `TestAutoCompactionFiresAtTurnBoundary` | auto policy at a turn boundary; exactly one bracket; post-compaction request carries the checkpoint |
| `TestAutoCompactionAboveThresholdOnly` | a huge window never auto-compacts |
| `TestAutoCompactionKeepsMemoryInjection` | memory injection present in summary and later requests, absent from the compacted surface |
| `TestCompactionRecoversTornTransaction` | orphan `compaction/start` + torn tail → repaired, then compacted; exactly one failed close and one successful bracket |
| `TestManualCompactionRestorePointRollback` | manifest/hash/copy verification; rollback restores the byte-identical pre-compaction journal; replay after rollback has no compaction state |
| `TestCompactRefusesLivePaths` | snapshot refuses a journal outside its workshop home |
| `TestCompactCLIEndToEnd`, `TestCompactCLIJSONDryRunAndNoOp`, `TestCompactCLIUsageAndRefusals`, `TestChatAutoCompactCLI` | the real CLI: human/JSON reports, dry-run, gated no-op, exit codes, live-path refusal, `--compact-auto` end to end |
| `TestM6DSHReaderAcceptsCompactJournal` (skips without Node/DSH) | the shipped reader/resume/surface-fold/writer acceptance above |

### 4.4 How to rerun

```powershell
# from the repo root: full offline drill (build + session + compact + DSH reader/writer)
& .\tools\m6\run-m6-drill.ps1

cd tools\lin
go test -count=1 ./...                                   # full gate
go test -count=1 -run 'TestManualCompaction|TestAuto|TestCompact|TestSurface' ./internal/chat -v
go test -count=1 -run 'TestCompactCLI|TestChatAutoCompactCLI' ./cmd/lin -v
$env:DSH_APP='C:\Linhome\app'; $env:LINHOME_NODE='C:\Linhome\runtime\node.exe'
go test -count=1 -run TestM6DSHReaderAcceptsCompactJournal ./internal/journal -v
```

---

## 5. Limits (what DSH does that `lin` does not yet)

1. **Automatic timing.** DSH compacts between steps inside the open turn and can
   react to provider-confirmed context overflow (`compactIfNeeded` triggers:
   `pressure`, `model-switch`, `overflow`). `lin` only compacts at a turn
   boundary before the turn starts, has no per-step pressure listener, no
   model-switch policy, and no overflow-recovery retry from a provider error.
   When a request would overflow mid-turn, `lin` fails that turn narrowly.
2. **Retention/retry policy.** DSH retries compaction up to `compactionRetries`
   when pressure remains above the threshold and has a separate
   `maxOverflowRetries`. `lin` attempts at most one compaction per turn boundary
   and then proceeds.
3. **Model-free pruning.** No `compaction/prune` (tool-result pruning) and no
   image offload; only the summarizing transaction is implemented.
4. **Separate summary route.** DSH can send summarization to a configured
   provider/model pair (`summarizationProvider`/`summarizationModel`). `lin`
   always summarizes on the conversation's own route (its one configured
   gateway), so a very small routed model also writes the summary.
5. **Prefix-cache parity of the summarization call.** `lin` replays the system
   prompt + the shadowed region + the instruction, matching DSH's message
   construction, but it logs no `llmStreamCall` and makes no attempt to prove
   the call hit the provider's warm cache.
6. **Restore point scope.** No whole-home snapshot, no `serie.json` chain, no
   `linhome-restore.ps1` integration; one session journal per compaction, with
   rotation. On automatic compaction DSH takes no snapshot; `lin` always does.
7. **Busy/inherited bracket handling.** DSH tolerates an unmatched bracket owned
   by an earlier lifecycle after a `session/end-seed` boundary and reports a
   live one as `busy`. `lin` clears it at `session/end-seed` during replay and
   repairs a live *standalone* (`turn:null`) bracket on the next run; a bracket
   owned by a non-null turn (only a DSH in-turn automatic transaction can leave
   one) is refused rather than repaired.
8. **`sourceCommandId`.** DSH manual compaction records the initiating command
   id. `lin` has no command registry, so its brackets carry no
   `sourceCommandId`; the checkpoint correlation is still exact (both fields are
   `undefined`), which the format validator accepts.
9. **UI projection.** The DSH web trajectory renders compaction brackets and
   checkpoints from the same rows `lin` writes; `lin` only proves the journal
   layer and adds one `{"type":"compaction"}` headless event. M3 already left the
   live browser/soak step open.
10. **Right-sizing the retained tail.** `lin` uses the DSH ratio/default but does
    not model per-route pricing; the heuristic estimates are comparable in
    definition, not necessarily in magnitude to a provider's billing.
11. **Compaction of arbitrary DSH sessions.** `lin` can read and resume DSH
    journals; compacting one is supported only when it is idle and carries no
    live in-turn bracket. A DSH session in the middle of a compaction, or one
    with a non-null-turn orphan, is refused (no repair of a foreign
    transaction).

---

## 6. What changed in this branch

| Path | Change |
|---|---|
| `tools/lin/internal/chat/surface.go`, `budget.go`, `compact.go`, `restorepoint.go`, `chatcompact.go` | new M6 compaction implementation (fold, estimator, engine, restore point, chat wiring) |
| `tools/lin/internal/chat/replay.go` | `replayEvents` moved onto the surface fold; durable parsers refactored; checkpoint source fields added |
| `tools/lin/internal/chat/chat.go` | `CompactConfig`, auto entry point at the turn boundary, config validation |
| `tools/lin/internal/chat/compaction_test.go` | M6 Go tests (contract, budget, auto, crash, memory, restore/rollback) |
| `tools/lin/cmd/lin/compact.go`, `cmd/lin/chat.go`, `cmd/lin/main.go` | `lin compact` command; `--compact-*` chat flags; usage/exit codes |
| `tools/lin/cmd/lin/compact_cli_test.go` | CLI acceptance tests |
| `tools/lin/internal/journal/m6_compaction_test.go` | shipped-DSH-reader acceptance test |
| `tools/lin/internal/journal/util.go` | tool version `0.6.0` (journal wire adds the compaction rows) |
| `tools/m6/dsh-compaction-reader.mjs`, `run-m6-drill.ps1`, `README.md` | offline DSH coexistence harness for compacted journals |
| `tools/lin/README.md` | M6 command/flag/capability documentation |
| This file | Milestone record |
