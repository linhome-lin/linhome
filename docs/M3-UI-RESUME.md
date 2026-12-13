# M3 — UI resume parity: a `lin` session through the shipped DSH web read path

Status: milestone note for M3 on branch `lin/m3-ui-resume` (base `lin/m2-coexistence`), tool
version `0.4.0`. M2 proved the journal/read/write/lease seam and left five UI-layer gaps; M3 closes
the row-shape half of them so a **session written by `lin` can be listed, opened, and read as a
resumable history by the shipped DSH web session-controller layer**, and keeps the M2 direction
(DSH-written session resumed by `lin`, then read back by DSH) as the regression gate. The offline
harness is [`tools/m3/`](../tools/m3/README.md) (driven by the extended
[`tools/m2/run-m2-acceptance.ps1`](../tools/m2/run-m2-acceptance.ps1)); acceptance evidence below
was produced on 2026-12-13 against the installed harness `0.2.3-alpha.4` at `C:\Linhome\app` with
Node `v24.21.0`.

Safety record for every run in this note: the live home `C:\Linhome\home` was only **read** (one
journal copied to a temp directory); every write happened under a temp work root; no DSH process
was started, attached, or restarted; `dsh web` was not touched; no provider API was called (a
loopback mock served the Messages wire with a dummy key that never left the process); nothing was
pushed; no file under `C:\Linhome` or `C:\Users\DmSh\.dsh` was modified.

---

## 0. TL;DR

| # | Claim | Result |
|---|---|---|
| 1 | A `lin chat` session records the **web-UI state rows** the shipped session list/model picker/permission badge/title read: header `agentPreset`, `model/selection`, `permission/preset` + `sandbox/mode` + `approval/policy`, `session/title` | **proven** |
| 2 | The rows match the **v4 schema and their declaring packages**, and the shipped reader/open path (`checkSessionLog`, `validateSessionLog`) accepts them | **proven** |
| 3 | The shipped **session-data cold open** + **projection registry** (with the shipped `agentPreset`/`modelSelection`/`title` definitions) list/open the lin session and produce the values the web UI paints | **proven** (module level, the layer below `SessionController`) |
| 4 | `request/header` + `request/context` now use the **native shapes** (call config without `contextWindow`; route metadata on `request/context`), and the assistant stream is the app's **packed run form** with absolute epoch-ms times | **proven** (field parity + `dsh-llm` `expandAssistantStream`) |
| 5 | A DSH-written session is still readable/resumable by `lin` after these additions, and the mixed journal is re-accepted by the DSH reader | **proven** (297 → 306 events, regression) |
| 6 | The **live web UI** opens a `lin` session in a shared live home end-to-end | **not yet claimed** — everything below `SessionController` is proven at module level; the browser/live-home/soak layer is §6 |

---

## 1. What changed in the writer

All changes are in `tools/lin` (`internal/chat/`, `cmd/lin/`). The physical container, lease, and
event vocabulary are untouched; this is the UI-state layer M2 listed as missing.

### 1.1 Header `agentPreset: "standard"`

The shipped web composition records a preset in the session header
(`SessionHeader.agentPreset`, `packages/core/session/src/types.ts`), and the web UI's session list
projects it through the `agentPreset` projection
(`packages/preset/agent-preset-registry/src/session.ts`: `init: header => header.agentPreset ?? null`).
Its default is a **bundle fact**, not a guess:

- `node_modules/@deepseek-ai/dsh-web-app/cordis.patch.yml` sets
  `agent-preset-registry: { disabled: false, config: { default: standard } }`;
- `node_modules/@deepseek-ai/dsh-web-app/presets/standard.patch.yml` declares the `standard`
  preset (persona, agent-instructions, tools, plan mode, …), and the other shipped presets are
  `minimal`, `ptc`, `recovery`.

So `lin` writes `agentPreset: "standard"` by default (`--agent-preset` overrides it for a home that
uses another composition). A live DSH journal confirms the same value for both a top-level and a
subagent session (`"agentPreset":"standard"` in the header). A header is never rewritten on resume;
`agent-preset/selected` is not needed because that row only records a change made while the session
was still blank, and `lin` records the creation-time composition in the header.

### 1.2 `model/selection`

`{provider, model, reasoningEffort?}` — the durable model choice folded by
`modelSelectionProjectionDefinition` (`packages/core/agent/src/model-selection.ts`). The web model
picker and a resumed agent read `modelSelection.next` (`pending ?? lastUsed`), and each
`request/header` retires a matching selection as `lastUsed`.

- `provider` defaults to **`deepseek-official`**: the route `llm-deepseek-api-key` registers (the
  API-key Messages route, which is exactly what `lin`'s gateway reproduces) and the
  `dsh-base` bundle's `agent-default-model.provider`. `--provider deepseek-account` records the
  account route for an account-signed-in shared home instead.
- `model` defaults to `deepseek-flash` (unchanged M1 default; the installed catalog advertises it
  with a 1,048,576-token window and `systemPromptUpdate: "in-history"`).
- `reasoningEffort` is `lin`'s `--effort` (`high` by default, the installed catalog's
  `defaultEffort` for `deepseek-flash`).

Real DSH journals write this row at session creation (subagent sessions) or on a model switch;
`lin` writes it in the creation batch, so the UI shows the model/effort before the first turn.

### 1.3 `permission/preset` + `sandbox/mode` + `approval/policy`

The three whole-value knob rows folded by the shipped `permissions` projection
(`packages/interaction/permission-presets/src/index.ts`) and used by the permission badge:

| row | payload | source contract |
|---|---|---|
| `permission/preset` | `{"preset":"workspace-write"}` | preset key in the base bundle's preset table |
| `sandbox/mode` | `{"mode":"workspace-write"}` | `SANDBOX_MODES`: `read-only` \| `workspace-write` \| `danger-full-access` |
| `approval/policy` | `{"policy":"ask"}` | `APPROVAL_POLICIES`: `ask` \| `never` |

`lin` pins the shipped **preset bundle** (`dsh-base` `permission.presets`:
`read-only → read-only/ask`, `workspace-write → workspace-write/ask`,
`danger-full-access → danger-full-access/never`), default `workspace-write`, `--permission-preset`
to pick another. A root session's rows carry no `source` field (a runtime switch); `source:
"delegation"` is only for seeded children, which `lin` does not create.

Honesty note: a lin workshop is workspace-confined and has **no interactive approver**, so the
`ask` policy resolves fail-closed (exactly like a headless DSH run); `lin` never escalates and
never prompts. The recorded bundle is the shipped preset whose sandbox matches the workshop
boundary; `--permission-preset danger-full-access` is available if the user wants the resumed web
session to run with the full-access bundle.

### 1.4 `session/title`

`{title, messageSeqs, source}` — the log-only latest-wins title
(`packages/session/session-title/src/types.ts`). The v4 relationships validator requires
`messageSeqs` to cite distinct **earlier human** `user/message` rows, and to be **empty exactly
when** `source.kind === "user"` (`session-format-v3-to-v4/src/relationships.ts`).

- At the first human prompt `lin` appends a deterministic **fallback** title:
  `source.kind: "fallback"`, `messageSeqs: [<user-message seq>]`, derived with the shipped
  `fallbackSessionTitle` rules and the base bundle's limits
  (`fallbackMaxWords: 5`, `fallbackMaxBytes: 40`): strip OSC/CSI/ESC control sequences,
  non-whitespace C0/C1 controls, and directional/invisible controls; collapse whitespace; keep the
  leading 5 words; truncate on a code-point boundary to 40 UTF-8 bytes.
- `--title <text>` writes an explicit **user** title (`messageSeqs: []`, truncated to the base
  bundle's 80-byte `maxTitleBytes`) when the log has none.

Without this row the web session list shows "Untitled"; with it the list row is named.

### 1.5 `request/header` + `request/context` shape alignment

M2's divergence (documented there as gap 4) is closed to the native shape:

- `request/header.header.config` is the `LlmCallConfig` only —
  `{provider, model, reasoningEffort, maxTokens}`. M2 wrote a non-schema `contextWindow` inside the
  call config; the context window now lives on `request/context`. `adapterDefaults` is omitted
  because `lin` proposes every scalar itself (the field only materializes values an adapter
  defaulted), and `header.system` stays absent (the system prompt is a `system/message`).
- `request/context` is the `RequestContext`: `{provider, model, contextWindow: 1048576,
  systemPromptUpdate: "in-history"}` for the DeepSeek routes/models whose installed catalog
  advertises in-history system-prompt updates (`deepseek-official`/`deepseek-account` +
  `deepseek-flash`); otherwise only `{provider, model, contextWindow}`.

### 1.6 `assistant/message.stream` — packed run parity

M2 wrote one raw `chunk` record per delta. The shipped reader accepted that, but the web
transcript replays the app's compact representation
(`packages/llm/llm/src/assistant-stream.ts`, `AssistantStreamAccumulator`), so M3 implements the
same accumulation in Go:

| incoming neutral chunk | durable record |
|---|---|
| consecutive `reasoning-delta` on one block | `{type:"reasoning-chunks", time0, index, dt, texts}` |
| consecutive `text-delta` on one block | `{type:"text-chunks", time0, index, dt, texts}` |
| consecutive `tool-call-delta` (same id/index/name presence) | `{type:"tool-call-chunks", time0, index, dt, id, name?, args}` |
| `block-start` / `block-end` / `usage` / `finish` | `{type:"chunk", time, chunk}` |
| `tool-call-delta` with an empty id | `{type:"chunk", time, chunk}` (the app's own guard) |

`dt[i]` is the exact gap between member timestamps (the run's first member time is `time0`), and
`time0`/`time` are **absolute epoch milliseconds** like native journals — M2 used relative
milliseconds, which was a visible divergence. The v4 reader does not replay embedded streams, so
the parity check uses the shipped `expandAssistantStream` from `dsh-llm` (see §2).

### 1.7 Resume backfill (normalizing old logs without lying about DSH logs)

When `lin` opens a stored session it appends only what is missing, under the session's own write
lease:

- **State rows** (`model/selection` if missing + the permission triple) are appended only when the
  **whole permission triple is absent**. Every DSH-created session pins that triple at creation, so
  a DSH-authored log's recorded permission/model state is never rewritten; only M1/M2 lin logs
  gain the rows.
- **Title**: if the log has no `session/title` but has a human prompt, the deterministic fallback
  title is appended citing the first human message (this also gives a title to a DSH session that
  was never titled, e.g. subagent sessions).
- `--title` writes an explicit user title when none is recorded.
- An interrupted final turn is still healed with synthetic closers before any of this (M1
  behavior).

---

## 2. What "the web session-controller read path" means in this drill

`SessionController` itself injects a dozen host services (`agents`, `typert`, `remoteAccess`,
`sessionQuery`, `attachments`, `llm`, `sessions`, `sessionProjections`, …) and cannot be mounted
offline; the drill therefore stops at the **layer immediately below it**, where every read it
performs actually lands, and says so in the result (`"layer":"below-session-controller"`).
[`tools/m3/dsh-session-controller.mjs`](../tools/m3/dsh-session-controller.mjs) imports the
installed modules read-only by absolute path (same discipline as `tools/m2/dsh-*.mjs`) and runs one
`ui-read` over a copy:

| Shipped module | What the drill uses it for |
|---|---|
| `session-persistence-jsonl` `JsonlSessionPersistence` | `list()` discovery (project key, session dir, frame/checksum/seq validation) — the scan behind `sessionQuery.listSessions`; also the fact that the controller's cold list only keeps rows whose header records a `cwd`. |
| `session-data-persisted` `ctx.sessionData.open(id, 'read')` | The shipped cold open: `checkSessionLog` + `validateSessionLog` (surface replay) — the resume-side validation a web resume performs. |
| `session-projection` `SessionProjectionRegistry` + shipped definitions | `hydrate(data, {}, events, 0)` with `agentPresetProjectionDefinition` (agent-preset-registry), `modelSelectionProjectionDefinition` (core/agent), `titleProjectionDefinition` (session-title) — the values the web list/model picker/title paint from. |
| `session-title` `foldSessionTitle` | The log-backed title fold the session list and export use. |
| `session-query` `readColdSessionLog` | The shipped balanced cold read (stored events + in-memory interrupted-turn closers). |
| `dsh-llm` `expandAssistantStream` | Proves the compact stream is the app's packed form and expands back to timed chunks. |
| `@deepseek-ai/dsh-session` `interruptedTurnClosers` | Proves the stored history is balanced (resumable as-is, no synthetic repair needed). |
| `sandbox-policy` `SANDBOX_MODES`, `user-approval` `APPROVAL_POLICIES` | Validate the permission row values against the packages that declare them. |
| `session-store` `validateSessionLog` | The explicit whole-log surface validation stage (also run by the session-data open). |

Not importable/offline: the `permissions` projection definition (registered inline by the
permission-presets plugin, not exported) and the `sessionListMetadata` projection (owned by the
abstract `SessionQueryEngine`). The drill validates those rows against the shipped enum lists and
records/serves the same payloads instead; that limitation is called out in §6.

No `dsh web` process is started, no `DSH_HOME` is touched, and `assertCopyPath` (M2) refuses a
live sessions root for the open. The M2 reverse drill (DSH journal → `lin` resume → DSH read) runs
as the regression gate in the same acceptance pass.

---

## 3. Results matrix

Legend: **✓** proven by the offline drill; **~** admitted/shape-checked but one layer or definition
remains unexercised (see §6); **—** not exercised.

| Seam / contract | `lin` → DSH web read path | Evidence |
|---|---|---|
| Header `agentPreset: "standard"` (web bundle default) | ✓ | header + `agentPreset` projection; ui-read check |
| `model/selection` row → `modelSelection` projection (model picker) | ✓ | `{lastUsed, next}` = `{deepseek-official, deepseek-flash, high}`; ui-read check |
| `session/title` row → `title` projection + `foldSessionTitle` | ✓ | title "Run the read-only shell smoke" (5-word/40-byte fallback); both folds agree |
| `permission/preset` + `sandbox/mode` + `approval/policy` rows | ~ | row presence + values against shipped `SANDBOX_MODES`/`APPROVAL_POLICIES`; the shipped `permissions` projection definition is plugin-inline and not imported |
| Session-list discovery + `header.cwd` requirement | ✓ | shipped `list()` finds the session; the row has a cwd |
| Cold open (`checkSessionLog` + `validateSessionLog`) | ✓ | session-data open returns 21 events, whole-log surface replay passes |
| Balanced/resumable history | ✓ | `interruptedTurnClosers` = 0; human prompt + closed turn; `readColdSessionLog` agrees |
| `request/header` native shape (config without `contextWindow`) | ✓ | ui-read check on the last header row |
| `request/context` native shape (`contextWindow`, `systemPromptUpdate`) | ✓ | `{contextWindow:1048576, systemPromptUpdate:"in-history"}` |
| Packed assistant stream (`text/reasoning/tool-call-chunks` + `chunk`) | ✓ | `expandAssistantStream` expands every assistant message (14 chunks over 2 messages); Go parity tests |
| Resume backfill of an old M1/M2 lin log | ✓ | M3 Go test: rows + title appended exactly once, no duplication |
| DSH-authored log not rewritten by the backfill | ✓ | M3 Go test + reverse drill: permission triple present → no state rows added |
| DSH **write-open** of a lin journal (lease + full re-validation, M2) | ✓ | M2 reader drill still green after M3 rows (15/15 checks) |
| DSH-written journal → `lin` verify/resume → DSH reader (M2 direction) | ✓ | 297 → 306 events; DSH reader 306 events, `checkSessionLog accepted` |
| The browser web UI opening the session in a **live shared home** | — | §6.1 |

---

## 4. Evidence

### 4.1 A fresh lin session opened by the shipped read path

`lin chat` against the loopback mock (21 events, M3 row set) was copied to a temp sessions root
and read by `tools/m3/dsh-session-controller.mjs`:

```text
RESULT_JSON={"ok":true,"command":"ui-read","layer":"below-session-controller",
 "id":"session-m3-ui","listedSessions":1,
 "header":{"version":4,"id":"session-m3-ui","cwd":"...\\workspace","isSeeded":false,
           "delegationDepth":0,"agentPreset":"standard"},
 "open":{"eventCount":21,"inheritedEventCount":0,"persistedEventCount":21,"lastSeq":20,
         "eventState":"shared-frozen","types":{"model/selection":1,"sandbox/mode":1,
         "approval/policy":1,"permission/preset":1,"turn/start":1,"step/start":2,
         "system/message":1,"user/message":1,"session/title":1,"request/header":2,
         "request/context":2,"assistant/message":2,"tool/call":1,"tool/result":1,
         "step/end":2,"turn/end":1}},
 "projections":{"asOfSeq":20,"agentPreset":"standard",
   "modelSelection":{"lastUsed":{"provider":"deepseek-official","model":"deepseek-flash",
                                 "reasoningEffort":"high"},
                     "next":{"provider":"deepseek-official","model":"deepseek-flash",
                             "reasoningEffort":"high"}},
   "title":"Run the read-only shell smoke"},
 "titleFold":{"title":"Run the read-only shell smoke","messageSeqs":[7],
              "source":{"kind":"fallback"},"eventSeq":8}}
RESULT=OK
```

All 23 shipped-path checks passed, including the packed-stream parity check
(`assistantMessages:2, expandedChunks:14`) and the balanced-history check (`closers:0`).
After writing the same rows, the M2 reader/write-probe path still accepted the journal:
16 event types, `checkSessionLog accepted`, DSH write-open appended seq 21–22, and `lin journal
verify` accepted the DSH-appended bytes (M2 reader drill: 15/15 checks).

The same harness read a copied **native DSH root session** without any `--expect-*` arguments
(62,337 events, `agentPreset: "standard"`, title `"Lin"`, all checks green), which shows the
expectations are the native ones rather than lin-specific.

### 4.2 The M3 acceptance gate

```text
& .\tools\m3\run-m3-acceptance.ps1        # ui + reverse + gate
...
M3 ui-read: every shipped-path check passed (23/23)
M3 ui-read: the list projection carries the agent preset
M3 ui-read: the list projection carries the title
M3 ui-read: the model picker projection carries provider/model
M3 ui-read: the permission badge projection row exists
M3 ui-read: the stored history is balanced (resumable as-is)
...
PASS  lin chat --resume completed a mock turn on a real DSH journal
PASS  lin journal verify --require-complete (after lin append)
PASS  lin appended to the DSH journal (297 -> 306)
PASS  shipped DSH reader accepted the DSH-authored + lin-appended journal
PASS  DSH reader read every mixed event (306)
...
checks: 31 passed, 0 failed
```

The reverse step is the M2 regression with M3 bytes: the real 297-event DSH journal was verified by
`lin`, resumed with one mock turn, and the mixed 306-event journal was accepted by the shipped
reader (`sessionModel: "checkSessionLog accepted"`, `eventCount: 306`, and a `session/title` row the
resume backfill added for the untitled DSH subagent session).

### 4.3 Gate

```text
PASS  gofmt reports no unformatted Go file
PASS  go vet ./...
PASS  go test -short ./...        # all packages ok
```

Full `go test ./...` (including the M2 read-only copies of live journals and the offline M2
cross-process lease/native-reader drills) is also green: `cmd/lin`, `internal/chat`,
`internal/gateway`, `internal/journal`, `internal/tools` all `ok`.

The new pure-Go M3 tests pin row/stream parity without needing the DSH install:
`TestStreamRecordsPackLikeTheApp`, `TestStreamRecordsSplitOnNamePresence`,
`TestFallbackTitleMirrorsShippedLimits`, `TestInitialSessionStateRows`,
`TestBackfillStateEventsOnlyForLegacyLinLogs`,
`TestCreatedSessionPinsUIStateAndResumeDoesNotDuplicate`,
`TestLegacyLinSessionBackfillsUIStateOnResume`.

---

## 5. How to rerun (offline)

Prerequisites: Go, Node 24+, and an installed DSH tree (`C:\Linhome\app`, or `-DshApp`/`DSH_APP`).
No network, no spend.

```powershell
# from the repo root (PowerShell 7 or Windows PowerShell 5.1)
powershell -File .\tools\m3\run-m3-acceptance.ps1                    # ui + reverse + gate (~40 s)
powershell -File .\tools\m3\run-m3-acceptance.ps1 -Only ui            # web-read seam only
powershell -File .\tools\m2\run-m2-acceptance.ps1 -Only reader        # M2 reader/write-probe
powershell -File .\tools\m3\run-m3-acceptance.ps1 -ReverseJournal D:\archive\session.v4.jsonl.zstd
```

Single Node step (no Go, over a session copy):

```powershell
$env:DSH_APP='C:\Linhome\app'
node tools\m3\dsh-session-controller.mjs ui-read --sessions <copy>\sessions --id <session-id> `
  --expect-preset standard --expect-title 'First prompt fallback title'
```

Direct Go entry point:

```powershell
cd tools\lin
go test ./internal/chat -run 'TestStreamRecords|TestFallbackTitle|TestInitialSessionState|TestBackfillStateEvents|TestCreatedSession|TestLegacyLinSession' -v
```

---

## 6. Remaining gaps

What M3 proves ends at the module boundary below `SessionController`, on copies. The remaining
work, in rough order:

1. **Live web UI end-to-end not drilled.** The browser surface (`dsh web`, profile composition,
   workspace list, resume turn) requires the live engine/profile/browser and is forbidden here.
   The safest next drill is the M2 §7 step 2 one: copy the live home, add a `lin` session, start a
   **separate isolated** `dsh web` against the copy with a temp `DSH_HOME` and a free port (no
   model call: open the session and read its transcript), then discard it. Everything this drill
   needs — list, open, projections, balanced history — is proven.
2. **`SessionController` itself not instantiated.** Its host injects a dozen services, so the
   drill verifies its read layer rather than the controller class. The remaining untested hop is
   thin mapping (`ApiSessionList.summaryFor`, `HistoryController.events` pagination) over the
   same services; the payloads it consumes are exactly the ones asserted here.
3. **Permission projection not folded through the shipped definition.** `permissions` is
   registered inline by the permission-presets plugin (not exported), and `sessionListMetadata`
   lives in the abstract query engine; the drill validates their rows against the shipped enum
   lists and serves the sibling projections it can import. A full host composition (gap 1/2)
   closes this.
4. **Resume activation not model-tested.** The drill proves the session lists/opens/projects; it
   does not run a resumed turn. On a home where the recorded provider route has no credential
   (e.g. `deepseek-official` recorded on an account-only home), the resume would fail at model
   resolution. `--provider deepseek-account` records the account route instead; this is a
   deployment choice to document when the shared home is set up.
5. **No `agent-preset/selected`, `working-directory/change`, or `workspace-root/change` rows.**
   The header pins the preset and cwd; the projection/UI read them. A `lin` session's cwd never
   changes, so the change row has no meaning yet. If lin grows an in-session `cd`/preset switch,
   those rows must be added (native shapes above).
6. **Shared live home soak not drilled.** M3 still uses copies. The live surface (workspace list
   dedupe, projection cache, lease handover timing) is the remaining operational risk; the M2 §7
   migration order stays valid, now with step 3 (UI rows) done.
7. **Torn-tail asymmetry untouched.** `lin` still truncates a torn final frame while DSH salvages
   complete records from it; the cross-writer torn-tail drill (DSH repairing a lin tail, lin
   republishing a DSH-torn tail) remains open (M2 gap 6).
8. **POSIX lease not drilled on this host** (M2 gap 9): the Go POSIX port compiles, but this
   Windows host cannot exercise it.
9. **Version pin.** Acceptance is proven against DSH `0.2.3-alpha.4` at `C:\Linhome\app`. DSH is
   alpha and its v4 admission/rules have changed before (the M2 `callId` tightening). Keep
   `tools/m3/run-m3-acceptance.ps1` as the pre-share gate and re-run it after every DSH upgrade.

---

## 7. Safest next steps (updated migration order)

1. Keep isolated workshop homes for lin (current state: safe, no shared-home writes).
2. **Read-only adoption drill:** copy the live home, add the lin session, start an isolated
   `dsh web` against the copy with a temp home/free port, open the session, verify the list row,
   title, model badge, permission badge, and transcript, then kill it. No live writes.
3. Re-run the M3 acceptance gate (`-Only m3`) on the target machine after every DSH upgrade.
4. Per-session write handover in the live home, never concurrent (`lin` takes the lease for a
   resume; verify with `lin journal verify` and the DSH reader), exactly as M2 §7.
5. **`lin` starts new sessions in the live home by default** once the soak passes; `lin` sessions
   are then born UI-readable (this milestone) and the web UI stays the optional browser surface.
6. Segment archives + snapshots stay the rollback path; only after a 7-day soak and a cold restore
   drill is DSH demoted (M3 in `docs/MINIMAL-HOME.md`).

---

## 8. What changed in this branch

| Path | Change |
|---|---|
| `tools/lin/internal/chat/chat.go` | Provider/preset/permission/title config; creation-time UI state batch; resume backfill; native `request/header`/`request/context`; absolute stream times; provider in message sources; fallback title on the first turn. |
| `tools/lin/internal/chat/events.go` | New row shapes (`model/selection`, permission triple, `session/title`, request context); packed assistant-stream accumulator port (`text-chunks`/`reasoning-chunks`/`tool-call-chunks` + raw `chunk`). |
| `tools/lin/internal/chat/sessionstate.go` | Shipped permission-preset table, preset defaults, deterministic title fallback (shipped control/escape/UTF-8 rules), conservative legacy backfill. |
| `tools/lin/internal/chat/replay.go` | Replay tracks title presence and the first human prompt seq/text for the fallback title. |
| `tools/lin/internal/chat/m3_ui_resume_test.go` | New parity/backfill tests (§4.3). |
| `tools/lin/cmd/lin/chat.go` | `--provider`, `--agent-preset`, `--permission-preset`, `--title`; usage text. |
| `tools/lin/internal/journal/util.go` | Tool version `0.4.0`. |
| `tools/m3/` | New M3 harness: `dsh-session-controller.mjs` (shipped-read-path `ui-read`), `run-m3-acceptance.ps1`, `README.md`. |
| `tools/m2/run-m2-acceptance.ps1` | `-Only ui`/`-Only m3` drills; M3 steps feed the existing reader/reverse/lease/gate evidence. |
| `tools/lin/README.md`, `tools/m2/README.md` | M3 documentation of the new rows, flags, and drills. |
| This file | Milestone record. |

Not changed: the journal physical container (header frame + one frame per append batch, fsync,
truncate-back), the Windows named-semaphore / POSIX flock lease, the gateway wire, and the M0
`lin journal` tooling.
