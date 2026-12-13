# M2 — Coexistence: `lin` (Go) and the DeepSeek Harness on the v4 journal

Status: milestone note for M2 on branch `lin/m2-coexistence` (base `lin/m1-chat`), tool version
`0.3.0`. M1 built `lin chat` and the v4 journal writer; this milestone proves the other half of
the coexistence seam: **each implementation can read, resume, and append the other's v4 session
journal, and the two writers contend on the same kernel write lease.** The offline harness is
[`tools/m2/`](../tools/m2/README.md); the acceptance evidence below was produced on 2026-12-13
against the installed harness `0.2.3-alpha.4` at `C:\Linhome\app` with Node `v24.21.0`.

Safety record for every run in this note: the live home `C:\Linhome\home` was only **read**
(one journal copied to a temp directory); every write happened under a temp work root; no DSH
process was started, attached, or restarted; `dsh web` was not touched; no provider API was
called (a loopback mock served the Messages wire with a dummy key that never left the process);
nothing was pushed; no file under `C:\Linhome` or `C:\Users\DmSh\.dsh` was modified.

---

## 0. TL;DR

| # | Claim | Result |
|---|---|---|
| 1 | The **shipped DSH reader** loads a session written by `lin chat` (16 events, zstd frames, all lin event shapes), including the resume-side `checkSessionLog` validation used by `session-data-persisted` | **proven** |
| 2 | The **shipped DSH writer** write-opens that lin journal (acquiring the same kernel lease, re-validating the whole log) and appends a turn bracket; `lin journal verify` accepts the result | **proven** |
| 3 | `lin journal verify` + `lin chat --resume` load a **real DSH-written journal** (297 events, 43 tool calls, 33 steps), replay its history, append one mock turn (297 → 305 events), and the **shipped DSH reader** accepts the mixed journal | **proven** |
| 4 | `lin` and DSH **exclude each other's writers** on the same session in both directions via the kernel lease, and a killed holder never wedges the session (kernel release) | **proven** (Windows named semaphore; POSIX flock code is ported but not drilled on this host) |
| 5 | The DSH **web UI** can resume a `lin` session in a shared live home | **not claimed in M2** — journal/read/write/lease layers are proven; the UI preset/state layer was the remaining last mile (§6). **M3** ([docs/M3-UI-RESUME.md](M3-UI-RESUME.md)) later closed the row/state/projection layer at module level and left only the live browser/soak step. |

One writer change was required for (1): M1 wrote `tool/result` messages with only
`message.toolCallId`; the current install's v4 admission also requires
`message.source.callId === message.toolCallId`. M2 writes the first-class v4 tool-role message.

---

## 1. The one writer fix M2 needed

Before the fix, the shipped reader rejected the `lin` journal with a hard format error (the
first probe run):

```text
SessionPersistenceCorruptionError: session "session-m2-probe": stored log is corrupt:
  SessionFormatError: format v4 tool/result at seq 8 requires toolCallId matching its tool source
```

The rule comes from the installed `@deepseek-ai/dsh-session-format-v3-to-v4` package
(`assertV4ToolResultMessage`, source at
`packages/session/session-format-v3-to-v4/src/tool-role.ts`): a v4 `tool/result` row carries a
**first-class tool-role message** whose `role` is `"tool"`, whose `source` is
`{kind: "tool", callId: <id>}`, whose `toolCallId` equals that `callId`, and whose `content` is
an array of ordinary blocks (no legacy `tool-result` wrapper). `lin` M1 already wrote `role`,
`toolCallId`, `content`, and `surfaceOp: "append"`, but its source object was only
`{kind: "tool"}`.

The fix is small:

- `internal/chat/replay.go`: `messageSource` gains `callId` (omitempty) so the durable source is
  `{kind: "tool", callId: "call_…"}`.
- `internal/chat/chat.go`: `executeTools` sets `Source = messageSource{Kind: "tool", CallID: call.ID}`.
- `internal/journal/util.go`: tool version `0.2.0` → `0.3.0` (the wire bytes changed).

After that change every other lin row shape was already admitted by the current v4 reader: the
header fields, system/user/assistant messages, `tool/call`, `request/header`, `request/context`,
`turn/*`, `step/*`, the surface markers, and the zstd container. That is the useful M2 finding:
**M1 was one missing `callId` away from journal-level coexistence**, and the physical container,
lease identity, and event vocabulary had been designed correctly from the DSH source contracts.

---

## 2. What "the real DSH reader" means in this drill

The harness imports the **shipped modules of the installed harness** (never a copy, never
`packages/.../src` re-implementations) from `C:\Linhome\app` by absolute file path, read-only:

| Shipped module | What the drill uses it for |
|---|---|
| `packages/session/session-persistence-jsonl/lib/index.js` (`JsonlSessionPersistence`) | The production `ctx.sessionPersistence` service: `list()` discovery, `open(id, 'read')` (frame scan, per-frame checksum decode, header/seq/event validation), `open(id, 'write')` (lease + full log re-validation + append). |
| `node_modules/@deepseek-ai/dsh-session/lib/index.js` (`checkSessionLog`) | The same stored-log → Session-data validation `session-data-persisted` runs on resume; a failure here is exactly what a resuming DSH would hit. |
| `packages/session/session-persistence-jsonl/lib/types/lease.js` (`SessionWriteLease`) | The production cross-process write lock: Windows named kernel semaphore derived from `session.lock`, POSIX non-blocking `flock` with inode re-check. |
| `node_modules/@deepseek-ai/cordis/lib/index.js` (`Context`) | Mounts the persistence service in a standalone Node process. |

No `dsh web` server and no `dsh` CLI invocations were used. That is deliberate: the CLI would
boot the profile composition (and any resume turn would call a model), while the persistence
service and lease are precisely the shipped code path a CLI/web resume runs *below* the UI. The
trade-off is stated in §6.

The reverse direction uses the same `lin` binary and CLI as M1 (`lin journal verify`,
`lin chat --session-id … --headless --json`) against a copied session directory, with the model
endpoint replaced by `linmock` (a loopback DeepSeek Messages SSE server reusing the M1
`internal/mockllm` scripted responses). The dummy `DEEPSEEK_API_KEY` is never a real credential.

---

## 3. Results matrix

Legend: **✓** proven by the offline drill; **~** admitted but with a shape divergence noted in
§6; **—** not exercised by this milestone.

| Seam / contract | `lin` → DSH | DSH → `lin` | Evidence |
|---|---|---|---|
| Project-key + session-dir encoding, `session.v4.jsonl.zstd` filename | ✓ | ✓ | DSH `list()` found the lin session; `lin` found the copied DSH session by id |
| v4 header: `type/version/id/createdAt/isSeeded/delegationDepth/cwd`, optional `parentSession/origin/agentPreset` | ✓ (lin writes the minimal unseeded form) | ✓ (lin preserves the full DSH header) | reader-check header echoes; `lin journal verify` header line |
| Zstd container: header as its own first frame, one checksummed frame per append batch | ✓ | ✓ | DSH reader decoded 17/18 frames; lin verify of DSH journals (171 frames) |
| Dense contiguous `seq = log.length` | ✓ (0..15) | ✓ (0..296 → 0..304) | `seq-contiguity: ok`; reader event counts |
| `system/message` (role `system`, `system-prompt` source, sections) | ✓ | ✓ (lin treats it as session-level prompt presence) | reader-check types; lin resume |
| `user/message` (surface `append`) | ✓ | ✓ (replayed into Messages history) | reader-check; resume projection |
| `assistant/message` (content blocks, `usage`, compact `stream`, `replayState`) | ✓ | ✓ (thinking signatures replayed to the wire) | reader-check; resume succeeded against mock |
| `tool/call` (`turn/step/callId/name/arguments`) | ✓ | ✓ | reader-check; mixed-journal read |
| `tool/result` first-class v4 tool-role message with `source.callId === toolCallId` | ✓ **after the §1 fix** | ✓ (lin reads DSH's tool results into history) | reader-check; mixed-journal read |
| `request/header` + `request/context` rows | ~ accepted | ~ accepted | reader-check; see §6.4 for the field-shape divergence |
| Foreign event types preserved (`subagent/descriptor`, `model/selection`, `sandbox/mode`, `approval/policy`, `permission/preset`, `agent/inbox/spliced`, `session-log-deepseek/delivery-accepted`, `job/registered`, `job/settled`, …) | n/a (lin writes none) | ✓ (19 types in the mixed journal untouched by lin's append) | 305-event mixed read; §4.3 |
| Resume-side `checkSessionLog` (Session data construction) | ✓ | ✓ | `"sessionModel":"checkSessionLog accepted"` in both reader checks |
| DSH **write-open** of a lin journal (lease + full re-validation) | ✓ (16 → 18 events appended by DSH) | n/a | write-probe RESULT_JSON |
| `lin` write-open of a DSH journal + append | n/a | ✓ (297 → 305 events with a mock turn) | resume projection + verify |
| `lin journal verify --require-complete` over DSH-authored and DSH-appended journals | ✓ (DSH-appended copy verified) | ✓ (all copies + post-append) | verify tails |
| Cross-process write lease, Windows named semaphore | ✓ excludes lin while DSH holds | ✓ excludes DSH while lin holds | two-process Go test |
| Lease takeover after a killed holder | ✓ kernel releases the semaphore with the dead process | ✓ same test, Go side takes over | `lin took over the lease after the DSH holder was killed` |
| Cross-process write lease, POSIX `flock` + inode re-check | — | — | ported in `internal/journal/lease_posix.go` (the same code path the cross-process lease tests exercise on a POSIX host); needs a POSIX host to drill |
| DSH **web UI** resume of a lin session in a shared live home | — | — | §6 |

---

## 4. Evidence

Full run output is written by the script to `<WorkRoot>\evidence.txt` (temp). Check count of the
final run:

```text
checks: 28 passed, 0 failed
```

### 4.1 `lin chat` session (mock endpoint) accepted by the shipped DSH reader

`lin chat --headless --json --home <work>\reader\workshop-home --base-url <loopback mock>
--session-id session-m2-reader --max-turns 4 "Run the read-only shell smoke marker and report it."`
wrote a 16-event turn (thinking → `pwsh` tool call → text):

```text
lin chat (reader direction) (exit 0)
{"phase":"turn_end","reason":{"kind":"completed"},"turn":1,"type":"status"}
{"reason":{"kind":"completed"},"sessionId":"session-m2-reader","type":"final"}

lin journal verify --require-complete (lin-written)
bytes:                   6566
frames:                  17 complete
torn-tail:               none
header:                  type=session version=4 id=session-m2-reader createdAt=… isSeeded=false delegationDepth=0
seq-contiguity:          ok 0..15 (16 events)
RESULT:                  VERIFIED
```

The copy was then opened by the shipped reader:

```text
dsh-reader.mjs reader-check
RESULT_JSON={"ok":true,"command":"reader-check","dshApp":"C:\\Linhome\\app",
 "id":"session-m2-reader","listedSessions":1,...,"eventCount":16,"firstSeq":0,"lastSeq":15,
 "eventState":"shared-frozen","sessionModel":"checkSessionLog accepted",
 "types":{"turn/start":1,"step/start":2,"system/message":1,"user/message":1,
          "request/header":2,"request/context":2,"assistant/message":2,
          "tool/call":1,"tool/result":1,"step/end":2,"turn/end":1}}
RESULT=OK

PASS  shipped DSH reader accepted the lin-written session
PASS  DSH checkSessionLog accepted the lin session as a resume seed
PASS  DSH reader read every lin event (16)
```

### 4.2 Shipped DSH writer write-opens and appends to the lin journal

On a second copy of the same session root, the shipped writer's `open(id, 'write')` acquired the
lease and appended one `turn/start` + `turn/end` bracket (seq 16..17):

```text
dsh-reader.mjs write-probe
RESULT_JSON={"ok":true,"command":"write-probe","access":"write","beforeEventCount":16,
 "appendedSeqRange":[16,17],"afterEventCount":18,"lastSeq":17}
RESULT=OK

PASS  shipped DSH writer write-opened and appended to the lin session

lin journal verify --require-complete (DSH-appended)
frames:                  18 complete
torn-tail:               none
seq-contiguity:          ok 0..17 (18 events)
RESULT:                  VERIFIED
PASS  lin journal verify accepts the DSH-appended bytes
```

### 4.3 Real DSH journal → `lin` verify/resume/append → shipped DSH reader

Source snapshot (read-only copy of a live session; 2026-12-13 12:10 local):

```text
reverse candidate: C:\Linhome\home\sessions\--D-Projects-LLM-Hardness-dsh-vs--\
  2821cfef-c30b-402f-8897-dee41d2de7bf\session.v4.jsonl.zstd (314711 bytes)
lin journal verify --require-complete (DSH-written copy)
frames:                  171 complete
header:                  type=session version=4 id=2821cfef-… delegationDepth=1
seq-contiguity:          ok 0..296 (297 events)
RESULT:                  VERIFIED
```

`lin chat --session-id 2821cfef-… --home <work>\reverse\home --base-url <loopback mock>
--max-turns 2 "Continue this session with one short mock turn."` resumed it (next turn 2),
replayed the DSH history, executed the mock turn, and appended 8 events:

```text
{"phase":"turn_start","turn":2,"type":"status"}
{"text":"Offline M2 mock turn complete.","type":"text"}
{"phase":"turn_end","reason":{"kind":"completed"},"turn":2,"type":"status"}
{"reason":{"kind":"completed"},"sessionId":"2821cfef-…","type":"final"}

lin journal verify --require-complete (after lin resume+append)
frames:                  179 complete
torn-tail:               none
seq-contiguity:          ok 0..304 (305 events)
RESULT:                  VERIFIED
PASS  lin appended to the DSH journal (297 -> 305)
```

The shipped reader then loaded the mixed journal — 305 events, 19 distinct event types, including
the DSH-only types `lin` never wrote:

```text
dsh-reader.mjs reader-check (mixed journal)
RESULT_JSON={"ok":true,...,"eventCount":305,"firstSeq":0,"lastSeq":304,
 "eventState":"shared-frozen","sessionModel":"checkSessionLog accepted",
 "types":{"subagent/descriptor":1,"model/selection":1,"sandbox/mode":1,
          "approval/policy":1,"permission/preset":1,"agent/inbox/spliced":2,
          "turn/start":2,"step/start":32,"system/message":1,"user/message":6,
          "request/header":2,"request/context":2,
          "session-log-deepseek/delivery-accepted":31,"assistant/message":32,
          "tool/call":42,"job/registered":36,"job/settled":36,
          "tool/result":42,"step/end":32,"turn/end":2}}
RESULT=OK
PASS  shipped DSH reader accepted the DSH-authored + lin-appended journal
```

### 4.4 Cross-process write-lease contention (both directions, plus crash takeover)

`go test ./internal/journal -run TestM2CrossProcessWriteLease -v` runs two processes: a Node
holder using the shipped persistence/lease modules and the Go writer, over one temp session:

```text
=== RUN   TestM2CrossProcessWriteLease
    DSH writer holds the session lease
    lin writer excluded while DSH holds the lease
    DSH lease excluded while lin holds the lease
    lin took over the lease after the DSH holder was killed
--- PASS: TestM2CrossProcessWriteLease (0.57s)
```

The first two lines prove the same kernel object is derived on both sides: if the Go
`SemaphoreName` derivation differed from `win32.ts`, both sides would have reported ACQUIRED
instead of the second side being excluded. The crash line proves the DSH lease is released by
process death (kernel teardown), not by a file or a hook. The same test then has the shipped DSH
persistence writer append to the journal the Go writer left (seq → 6) and the Go reader reads it
back.

### 4.5 Gate

```text
PASS  gofmt reports no unformatted Go file
PASS  go vet ./...
PASS  go test -short ./...        # all packages ok
```

Full `go test ./...` (including the M0 read-only copies of the live journals) is also green; the
M2 tests are part of the default suite and skip when the DSH install/Node are absent.

---

## 5. How to rerun (offline)

Prerequisites: Go, Node 24+, and an installed DSH tree (`C:\Linhome\app`, or `-DshApp`/`DSH_APP`).
No network, no spend.

```powershell
# from the repo root (PowerShell 7 or Windows PowerShell 5.1)
& .\tools\m2\run-m2-acceptance.ps1                  # reader + reverse + lease + gate (~30 s)
& .\tools\m2\run-m2-acceptance.ps1 -Only reader     #   lin -> shipped DSH reader/writer
& .\tools\m2\run-m2-acceptance.ps1 -Only reverse    #   DSH journal -> lin resume -> DSH read
& .\tools\m2\run-m2-acceptance.ps1 -Only lease      #   two-process lease contention
& .\tools\m2\run-m2-acceptance.ps1 -Only gate       #   gofmt / go vet / go test -short
& .\tools\m2\run-m2-acceptance.ps1 -ReverseJournal D:\archive\session.v4.jsonl.zstd
```

The script builds `lin.exe` and `linmock.exe`, creates temp homes under `-WorkRoot`, runs each
drill on copies, prints one `PASS`/`FAIL` per check, and writes the full log to
`<WorkRoot>\evidence.txt`.

Direct Go entry points:

```powershell
cd tools\lin
$env:DSH_APP='C:\Linhome\app'; $env:LINHOME_NODE='C:\Linhome\runtime\node.exe'
go test ./internal/journal -run 'TestM2' -v -count=1
```

Single Node step (no Go, over a session copy):

```powershell
node tools/m2/dsh-reader.mjs reader-check --sessions <copy>\sessions --id <session-id>
node tools/m2/dsh-reader.mjs write-probe  --sessions <copy>\sessions --id <session-id>   # refuses live paths
node tools/m2/dsh-lease.mjs try --dir <copy>\sessions\<project>\<session-id>
```

---

## 6. Gaps before the DSH web UI resumes a `lin` session

What is proven ends at the persistence/Session-data boundary the UI sits on. The remaining work,
in rough order of importance:

> **M3 follow-up:** the state/preset/projection gaps **2–5** below were closed on branch
> `lin/m3-ui-resume` and proven against the shipped read path below `SessionController`; see
> [docs/M3-UI-RESUME.md](M3-UI-RESUME.md). The list is retained as the M2 record. Gaps **1, 6, 7,
> 8, 9, 10** above the copies/POSIX/version-pin line remain open, with gap 1 (live shared home /
> web UI) still the last mile.

1. **Shared live home not drilled.** The drill always uses a copied sessions root. Putting `lin`
   sessions under the live `C:\Linhome\home\sessions` was deliberately out of scope (live-home
   write ban), so the remaining risk is the live surface, not the journal bytes. The safest next
   drill is: copy the live home, add a `lin` session, start the web UI against the copy.
2. **No `agentPreset` in the lin header.** `lin` deliberately omits it (M1 decision). The web UI's
   session list projects `agentPreset` from the header; when absent, the workspace resume path
   creates the session with the default preset
   (`packages/client/ui-workspace/src/client/navigation.ts`: recorded-preset reuse falls back to
   the caller's/default preset). A lin session therefore resumes under the default composition,
   not a recorded one. Before sharing a home, `lin` should either record a preset (header or the
   `agent-preset/selected` row) or this fallback must be an accepted, documented behavior.
3. **Missing native session-state rows.** DSH native sessions carry `model/selection`,
   `sandbox/mode`, `approval/policy`, `permission/preset`, `working-directory/change`, and
   `session/title*` rows. The reader admits their absence (they are optional), but the UI falls
   back to profile defaults for the model picker, permission badge, title, and cwd display of a
   lin session. `lin` should write at least `model/selection` (and a title) before UI parity.
4. **`request/header` / `request/context` shape divergence.** `lin` writes
   `header.config = {provider, model, reasoningEffort, maxTokens, contextWindow}` and
   `request/context = {provider, model}`. Current DSH journals write
   `header.config = {provider: "deepseek-account", model, reasoningEffort, maxTokens}` and
   `request/context = {provider, model, contextWindow, systemPromptUpdate: "in-history"}`.
   Both are admitted by the v4 reader (it does not validate provider-specific config), and the
   drill proves this, but a resumed DSH request history/replay panel built from lin rows would
   differ from native rows. Align before claiming transcript parity.
5. **`assistant/message.stream` representation.** `lin` writes one `chunk` record per stream
   event; DSH packs token runs (`reasoning-chunks`/`text-chunks`) and only block boundaries as
   `chunk` records. Admitted and readable; replay UI rendering may differ. Not a resume blocker.
6. **Torn-tail asymmetry.** On open, DSH salvages complete events from a torn final frame via
   prefix decompression and re-appends them; `lin` truncates the torn frame (documented M1
   deviation). Both sides accept each other's repaired journals in the drill, but a crash *under
   the other writer* was not cross-drilled: DSH repairing a lin-tail and lin republishing a
   DSH-torn tail are open drill items. The committed prefix is never rewritten on either side.
7. **Web UI resume not exercised end-to-end.** It requires the live engine/profile/browser
   surface (forbidden here) or a fully populated temp `DSH_HOME`. Everything below it — list,
   read, write-open, lease, session-data construction — is proven.
8. **No `dsh` CLI run was made.** Deliberate: the CLI boots the profile composition and any
   resume turn calls a model. An isolated `dsh --profile headless --session-id` smoke against a
   temp `DSH_HOME` copy (no key, so it must fail before/at the model call) remains an optional
   next drill; it would add the profile layer above the proven persistence layer, at the cost of
   a second copy of home state.
9. **POSIX lease not drilled on this host.** The Go POSIX path is a port of
   `session-persistence-jsonl/src/lease.ts` (non-blocking `flock`, inode re-check) and compiles
   clean, but this Windows host cannot exercise it. Run `-Only lease` on a Linux install to
   close it (the same two-process test exercises the POSIX branch automatically).
10. **Version pin.** Acceptance is proven against DSH `0.2.3-alpha.4` at
    `C:\Linhome\app`. DSH is alpha and its v4 admission rules have changed before (the M2
    `callId` requirement is exactly such a tightening). Keep the acceptance script as a
    pre-share gate and re-run it after every DSH upgrade.

---

## 7. Safest migration order to a shared home

1. **Keep isolated workshop homes** (current M1/M2 state). This is proven safe and needs nothing
   further.
2. **Read-only adoption drill:** copy the live home and add `lin`-written sessions to the copy;
   open them with the real DSH reader and with the web UI against the copy. No live writes.
3. **Close the UI-layer gaps:** add `agentPreset`/`model/selection`/title rows, align
   `request/header`+`request/context`, decide the stream representation. Re-run the matrix.
4. **Read-only coexistence in the live home:** `lin journal inspect/verify/segment/stitch` over
   the live sessions root (M0 already does this; write refusal is in place) while DSH keeps
   writing. Zero risk of journal damage.
5. **Per-session write handover, never concurrent:** for one session, drain DSH and close it;
   `lin chat --resume` takes the lease; verify with `lin journal verify` and the DSH reader after
   each turn. The mutually exclusive lease is proven; the ownership rule
   (`docs/MINIMAL-HOME.md` §4.1) stays "one active writer per session".
6. **`lin` starts new sessions in the live home by default**, DSH web UI remains for sessions it
   started and as the optional browser surface; every handover is still verified by both readers.
7. **Soak + rollback:** segment archives (`lin journal segment`) and the existing snapshot store
   stay the rollback path; only after a 7-day soak and a cold restore drill is DSH demoted
   (M3 in `docs/MINIMAL-HOME.md`).

---

## 8. What changed in this branch

| Path | Change |
|---|---|
| `tools/lin/internal/chat/chat.go` | `tool/result` source gains `callId` equal to the tool call id (the one v4 admission fix). |
| `tools/lin/internal/chat/replay.go` | `messageSource.CallID` durable field. |
| `tools/lin/internal/journal/util.go` | tool version `0.3.0`. |
| `tools/lin/internal/journal/m2_coexistence_test.go` | New M2 tests: DSH reader + write-probe over a Go journal; two-process lease contention in both directions with crash takeover. Skip without the DSH install/Node. |
| `tools/lin/cmd/linmock/main.go` | Offline loopback Messages endpoint reusing `internal/mockllm` (dev helper for the M2 script). |
| `tools/lin/README.md`, `tools/lin/.gitignore` | M2 notes, `linmock` artifact ignored. |
| `tools/m2/` | New offline acceptance harness: `run-m2-acceptance.ps1`, `dsh-shared.mjs`, `dsh-reader.mjs`, `dsh-persistence.mjs`, `dsh-lease.mjs`, `README.md`. |
| This file | Milestone record. |

Not changed: the journal physical container (header frame + one frame per append batch, fsync,
truncate-back), the Windows named-semaphore / POSIX flock lease, the gateway wire, and the
`lin journal` tooling — M0/M1 had those contracts right; M2 verified them against the shipped
harness rather than against a description of it.
