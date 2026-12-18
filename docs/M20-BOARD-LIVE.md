# M20 — the live board (`lin board --live`)

Status: implemented, offline-verified. Branch `lin/m20-board-live` (worktree
`D:\Lin_projects\worktrees\lin-m20-board-live`), base `lin/m19-board` (`197762c7`), tool version
`0.16.0`, 2026-12-15. **Nothing here is deployed; the live server remains the only bearer of the
line.** The main clone was not switched to this branch and nothing was pushed.

**M23 integration (2026-12-18).** The board line (M19 + M20 + M22) is merged with the M21
adapter factory on `lin/m23-integration` at tool version `0.18.0`; the M20 read-only
observation, derivation/precedence contract, mtime cache and fences are unchanged. M21
(`lin adapters ...`) shares the binary but not the state file, reads no board state and never
writes a live home or journal. See [`M23-INTEGRATION.md`](M23-INTEGRATION.md).

M20 makes the M19 minimal board show **real data from a running/copied home** without adding a
browser, daemon, plugin, database, network call or provider spend: `lin board --live` and
`lin board status --live` observe one v4 session journal read-only and derive what Lin is doing.
The M19 state file stays authoritative for Dima's notes, availability, task, worklog and explicit
overrides; the journal supplies the live facts. This document is the M20 contract; the M19
snapshot-only screen is still described in [`M19-BOARD.md`](M19-BOARD.md), whose §5 "no live
wiring" limit is now supplemented (not rewritten) by the read-only observation here.

**Safety record.** Every home, journal, state file and sentinel used by the M20 tests and the
manual demo is a temp directory (`t.TempDir()` or `%TEMP%`); **no file under `C:\Linhome\home`,
`C:\Linhome` or `C:\Users\DmSh\.dsh` was read or written by the live board**, and the live DSH
process and port 5363 were never signalled, bound or contacted. Live mode is read-only: it opens
the journal with `os.ReadFile` only — no write, no append, no truncate, no rename, no lock/lease,
no `mkdir`, no state-file creation on a read. The live-home fence tests use a sentinel `DSH_HOME`
and a `.dsh/sessions` path and assert the sentinel is byte-untouched; a copied/staged temp home is
the only live input exercised. No network call was made and no provider API, credential, gateway
or memory store was touched: the board live code imports no gateway/credential code, and its only
inputs are the state file and the discovered journal bytes. Nothing was pushed.

Companion: [`tools/lin/README.md`](../tools/lin/README.md) § M20, code under
[`tools/lin/internal/board/live.go`](../tools/lin/internal/board/live.go),
[`tools/lin/cmd/lin/board.go`](../tools/lin/cmd/lin/board.go), the live golden frame
[`live_120x24.txt`](../tools/lin/internal/board/testdata/live_120x24.txt), and
[`M19-BOARD.md`](M19-BOARD.md) (state schema, atomic writes, note composer, base rendering).
**M22 companion:** [`M22-STATE-INDICATOR.md`](M22-STATE-INDICATOR.md) adds the optional
`"self"` block and the `Лин: …` / `! issue` header line to this same board, and
`lin board self auto --live` reuses this document's read-only journal view as one of its local
metric sources. M22 keeps `schemaVersion` 1 and does **not** change the derivation, precedence,
read-only or fence contract described here; the live golden frame carries `lin 0.17.0` at M22
and `lin 0.18.0` on the M23 integration, plus the `Лин: состояние не сообщалось` header line (no
self data in that fixture). M21 adapters are merged on the integrated branch without touching
the live-board contract — see [`M21-ADAPTER-FACTORY.md`](M21-ADAPTER-FACTORY.md) and
[`M23-INTEGRATION.md`](M23-INTEGRATION.md).

---

## 0. Verdict for Dima

| Question from the sketch | Answer today |
|---|---|
| Does the board show what Lin is really doing, not a CLI snapshot? | **Yes, read-only.** With `--live`, `lin board` discovers the newest v4 journal under a home (or the session pinned by `--session`), validates/decodes it with the existing journal package, and paints the real route/model, session title, last activity, context pressure, current turn/step/status, latest tool call and compaction phase in "Окно для меня". No runner hook, plugin or daemon is needed: the journal is already the durable record. |
| What is the "active/latest" session? | The most recently modified v4 journal artifact under `<home>/sessions/<project>/<session>/` (current `session.v4.jsonl.zstd`, older `session.v4.jsonl` accepted), or an exact `--session <id>` (matched by the app's encoded session directory). No lease is probed, nothing is locked, and a subagent journal is not filtered out (pin `--session` if you need the main one). |
| Which provider/model and route is it on? | The last `request/header` row's `header.config` (provider, model, reasoningEffort, maxTokens), with `request/context` as the fallback and `model/selection` as the durable fallback. `remote · deepseek-official/deepseek-flash` / `local · qwen2.5-7b`; the `routeSource` field names which row won. |
| Is there a live balance? | **No paid balance API.** A live-derived remote route shows `balance: unknown`; a local route never shows a balance. The only balance the board paints is the number the home/agent recorded with `lin board brain set --balance ...` (an explicit state brain wins, including its balance). The board makes no network call. |
| Context/compaction and percent? | **Derived when the journal makes it derivable.** Window from the last `request/context.contextWindow` (legacy `request/header` config fallback); billed prompt tokens from the last `assistant/message` usage (`inputTokens + cacheReadTokens + cacheWriteTokens`); `percent = round(100 * tokens / window)` clamped 0..100 and a compact `21k/49k` note. If either side is missing the percent is omitted and the screen says `unknown`. Compaction phase comes from `compaction/start|summary|end` (compacting / compacted / error / ok), with count and last time. |
| Current step/status and latest tool? | Turn/step open flags from `turn/start`, `step/start`, `step/end`, `turn/end`; status is `working` (turn or compaction open), `compacting`, `idle` (last turn completed), or the turn-end kind (`error`, `aborted`, `max-tokens`, …). The latest `tool/call` name is shown while the turn is open and always carried in JSON (`latestTool`). |
| Do Dima's notes / availability / task / worklog still work? | **Yes, unchanged.** They remain state-file-only. The composer still writes one note to the state file; live observation never writes the home or the journal. |
| Can state override live values? | **Where it makes sense.** An explicit state `brain` (any of mode/provider/model set, e.g. a balance snapshot) wins the header and `Маршрут:`; an explicit `context` wins `Контекст:`. `lin board context clear` and `lin board brain set --mode unknown` remove those overrides and the live values return. Live-only lines (`Сессия:`, `Активность:`, `Статус:`, `Компакция:`) have no state override. The raw journal route/context always stay available in `status --json` under `live`. |
| Does it poll and survive a live writer? | **Yes.** The TUI schedules one asynchronous read per ~1 s tick (and on `r`); the reader caches by `(path, mtime, size)` so an unchanged journal is not re-decoded. A new session file becomes the target (rotation); a torn final frame is shown from its complete prefix with `torn`; a corrupt/unreadable journal keeps the last good snapshot on screen and paints `Live: ошибка — …`; no read error crashes the board or blocks the event loop. |
| Is a live home safe? | The state path, the live home, and `<home>/sessions` are fenced before any read: `DSH_HOME`, `~/.dsh`, `C:\Linhome\home`, `C:\Linhome`, `*/.dsh/sessions`, `<DSH_HOME>/sessions` are refused with exit 4. A copied/staged home (e.g. under `%TEMP%`) is allowed. The fence is lexical on the resolved absolute path (it does not resolve symlinks/8.3 names). |
| Does it control Lin? | **No.** Read-only observation only: no send, abort/cancel, model switch, compaction, task/kill or journal write. There is no lease, so the board can never become the second writer. |

**What M20 does not claim:** that it sees uncommitted streaming output (only durable rows); that
the journal is atomically consistent with a concurrent writer's in-flight batch (a torn frame is
handled as a complete prefix); that `--session`/auto-discovery filters subagent sessions; that the
balance is fetched; that a live home is observed (it is refused — copy/stage a home to inspect
it); that percent is exact (it is the last billed prompt against the last recorded window and the
note is rounded); or that state and live data are transactionally consistent (state overrides are
last-write-wins, live data is a point-in-time journal read).

---

## 1. What was added

| Surface | M20 addition |
|---|---|
| Live derivation | [`internal/board/live.go`](../tools/lin/internal/board/live.go): `LiveOptions`, `LiveSnapshot` (session/title/route/status/tool/activity/context/compaction), `LiveReader` with `(path, mtime, size)` cache + cached error, `ReadLive`, `DiscoverLiveJournal`, journal discovery, tolerant event fold, `FormatLive*` helpers, state/live precedence helpers. |
| Screen | `lin board --live [--session <id>]`: identity line gains `· live`; header brain/route and `Контекст:` become effective (state override → live); "Окно для меня" gains `Сессия:`, `Активность:`, `Статус:` (status · turn · step · tool) and `Компакция:`; a `Live:` line appears only for a read error or a home with no session yet. TUI polls asynchronously on the existing 1 s tick. |
| Status | `lin board status --live [--json] [--session <id>]`: effective top-level `brainText`/`routeText`/`contextText` plus the raw `live` snapshot (session id, title, provider, model, route, routeSource, status, turn, step, latestTool, activity, context, compaction). |
| State | `lin board context clear` (clears the explicit context override so live context returns); `lin board brain set --mode unknown` already clears the brain override. No state schema change (`schemaVersion` stays 1). |
| Fence | Live home and `<home>/sessions` are fenced with the same rules as the state path (exit 4 before any read); `--session` requires `--live`; `--live` is refused on mutating subcommands as an unknown option. |
| Version | `lin 0.16.0`; no new dependency, no v4 journal format change, no node event-log change, no database. Existing M19 goldens differ only in the version line; one new golden (`live_120x24.txt`). |

---

## 2. Live observation contract

### 2.1 Discovery

`--live` observes one home:

| Input | Source |
|---|---|
| `--home <dir>` | observed home (and default state base) |
| `$LIN_HOME` | observed home when `--home` is absent |
| `<cwd>/.lin-home` | observed home when both are absent |
| `--session <id>` | pin one session (requires `--live`); the directory name is `EncodeSegment(id)` in whatever project folder holds it |
| `--state <file>` | state file (independent of the observed home; default `<home>/board-state.json`) |

Discovery walks `<home>/sessions/*/*/` and accepts the current artifact
`session.v4.jsonl.zstd` first, else the older plain `session.v4.jsonl`. It sorts candidates by
mtime (newest first; ties by size then path). With `--session`, the candidate whose session
directory equals the encoded id wins; a pinned-but-missing session is a data error (exit 3).
With no candidates, auto-discovery yields a `Found=false` snapshot with a reason and does **not**
fail `status` or the TUI (a home may simply have no session yet). No write, lock or lease is used;
`journal.FindSessionLog` is not called because it only knows the zstd name and the board reads both
artifact names.

Subagent caveat: DSH writes subagent sessions as ordinary journals under the same tree, so the
newest file can be a subagent's. M20 does not filter them; pass `--session <id>` to pin the main
session. Filtering by header `parentSession`/`delegationDepth` is listed in §8.

### 2.2 Derivation

The physical container is validated by the existing `journal.Analyze` (zstd frame scan/CRC,
header, seq contiguity, event count, torn offset, event times). Events are then decoded from the
complete prefix (`journal.ScanZstdFrames` + `journal.DecodeFrame` for zstd, line split for plain)
and folded latest-wins. Known row payloads are parsed tolerantly: an unknown event type or a row
whose `data` does not match the expected shape is ignored rather than breaking the screen (the
container and row envelopes remain strictly validated).

| Journal row | Derived field(s) |
|---|---|
| header | `sessionId`, `createdAt`/`createdAtMs`, `cwd`, `agentPreset`; header `version` must be 4 |
| `session/title` `{title}` | `title` (last non-empty), `titleSource: "session/title"` |
| first human `user/message` (`source.kind == "user"`) | fallback `title` (first line, ≤ 80 runes), `titleSource: "firstPrompt"`; neither → session id (`"sessionId"`) |
| `request/header` `header.config` `{provider, model, reasoningEffort, maxTokens}` | `provider`, `model`, `effort`, `maxTokens`, `routeSource: "request/header"`; legacy `config.contextWindow` is kept as a window fallback |
| `request/context` `{provider, model, contextWindow}` | route fallback (`routeSource: "request/context"`), `context.window` |
| `model/selection` `{provider, model, reasoningEffort}` | route fallback (`routeSource: "model/selection"`) |
| `assistant/message` `usage` | `context.tokens` = `inputTokens + cacheReadTokens + cacheWriteTokens`, `context.source: "usage"`, `context.updatedAt` |
| `turn/start`, `step/start`, `step/end`, `turn/end` | `status`, `turn`, `step`, `turnOpen`, `stepOpen`, `lastTurnReason` |
| `tool/call` `{turn, step, callId, name}` | `latestTool {name, callId, turn, step, at, atMs}` |
| `compaction/start`, `compaction/summary`, `compaction/end`, `session/end-seed` | `compaction {phase, active, count, id, lastAt, error}`, and `status: "compacting"` while a bracket is open |
| last event row | `activity.lastAt/lastAtMs/lastEventType/lastSeq`; `eventCount`; header `createdAt` is the fallback when there are no events |
| container facts | `activity.bytes`, `activity.mtime/mtimeMs`, `activity.torn/tornAt` (torn final frame offset) |

Precise rules:

- **Route precedence:** `model/selection` is the base; `request/context` fills provider/model;
  `request/header` overrides any non-empty provider/model/effort (and supplies `maxTokens`).
  `routeSource` is the source of the winning provider/model (`request/header` when a header
  carried a route), or `none`. Mode is `local` when the provider is `local`/`local-llama-cpp`,
  else `remote` when a provider or model exists, else unknown. `route` is
  `FormatRoute(liveBrain)` (`remote · provider/model`, `local · model`, `unknown`).
- **Status:** `compacting` while a compaction bracket is open; else `working` while a turn is
  open (a `step/start` also opens the turn); else the mapped last `turn/end` reason
  (`completed` → `idle`; `error`/`aborted`/`max-tokens`/other → that kind); else `idle` when
  there is at least one event; else `unknown` (header-only). `turnOpen`/`stepOpen` are reported
  separately. `step/end` closes the step but keeps the last step number; the screen shows the step
  only while it is open.
- **Context:** `phase` is `working` while a turn or compaction is open, `ok` otherwise (empty for a
  header-only journal). `window` is the last `request/context.contextWindow`, falling back to
  `request/header` `config.contextWindow`. `tokens` is the last `assistant/message` usage sum.
  `percent` exists only when both `window > 0` and a usage row exists:
  `round(100 * tokens / window)`, clamped to 0..100. `note` is an approximate rounded pair
  (`950/4.1k`, `21k/49k`; exact below 1000, one decimal below 10k, whole thousands at/above 10k).
  `source` is `usage` when a usage row exists. `updatedAt` is the latest contributing
  usage/context/header time.
- **Compaction:** a `compaction/start` opens a bracket (`compacting`, `active: true`, id and last
  time from the latest start/summary); a matching `compaction/end` with no/empty `error` closes
  it successfully (`count++`, `compacted`); an `end` with a string/object error records `error`
  (and keeps the prior successful `count`); `session/end-seed` discards a historical unmatched
  start. With no compaction rows the phase is `ok`; a home with no session reports `unknown`.
- **Activity:** `lastAt` is the last complete event's `time` (RFC3339 UTC + epoch ms), falling
  back to the header `createdAt` for a header-only journal; `ageSeconds` is computed at read time
  (and refreshed on cached reads) and rendered in Russian (`только что`, `N мин назад`,
  `N ч назад`, `N дн назад`). `torn: true` + `tornAt` mean the final Zstandard frame (or final
  plain line) was incomplete and only the complete prefix was observed; the torn row is **not**
  applied.
- **Bounds/formatting:** provider/model/effort/tool/callId ≤ 128 runes, title ≤ 200 runes,
  first-prompt fallback ≤ 80 runes, errors ≤ 256 runes; all journal-derived strings pass the M7
  terminal sanitizer before display (`FormatLive*`/render), and `--json` escapes controls. The raw
  snapshot carries the bounded strings; the renderer still sanitizes every cell.

### 2.3 State vs live precedence (live mode)

| Display / JSON | Source | Clear / override |
|---|---|---|
| `Окно для тебя` notes, `availability`, `task` (`Сейчас:`), `worklog` | **state only** | normal M19 CLI |
| `brain:` header and `Маршрут:` | explicit state `brain` when any of mode/provider/model is set (balance included); otherwise live route (remote → `balance: unknown`; local → no balance) | `brain set ...` / `brain set --mode unknown` |
| `Контекст:` / `contextText` | explicit state `context` when phase/percent/note is set; otherwise live context; live mode with neither → `unknown` | `context set ...` / `context clear` |
| `Сессия:`, `Активность:`, `Статус:`, `Компакция:` | **live only** | none (no state override; read-only observation) |
| `live.*` in `status --json` | **always raw journal-derived** (even when state overrides the effective text) | none |
| `context` / `brain` raw fields in `status --json` | raw state document | — |

There is no state override for live-only facts by design: the journal is the record of what
happened. `lin board context clear` and `lin board brain set --mode unknown` were the missing
"return to live" switches and are the only new state mutation; the state schema is unchanged.

### 2.4 Refresh, cache, torn tails, rotation and errors

- **TUI:** the existing 1 s tick (configurable in tests) reloads the state file (small, sync) and
  schedules one **asynchronous** journal read as a bubbletea command. A sequence number discards a
  stale result if reads complete out of order. `r` reloads the state and schedules a read
  immediately. The event loop never runs `Analyze` itself, so a large or momentarily corrupt
  journal cannot block keys, the clock, or the note composer.
- **CLI:** `lin board status --live` performs one synchronous read (one-shot process).
- **Cache:** `LiveReader` keys its cache by `(path, mtime-ns, size)`. An unchanged journal returns
  the cached snapshot (with `ageSeconds` refreshed); a changed path (newest session rotated,
  file replaced) or changed mtime/size re-decodes. A decode error is cached for that same
  signature so a corrupt journal is not re-parsed every tick; the next mtime/size change retries.
- **Torn tail:** `journal.Analyze` reports the torn offset and the complete prefix; the board
  folds only the prefix (`activity.torn=true`, `tornAt`), so the last complete batch is shown and
  the partial row is ignored. When the writer repairs/extends the journal, the next read clears
  `torn`. A plain JSONL journal with a partial final line is handled the same way.
- **Rotation:** discovery runs on every read. A newer journal becomes the target; if the current
  newest disappears, the next candidate (or `Found=false` for auto, or a pinned-missing data error
  for `--session`) is used. The reader retries discovery once if a file vanishes between discovery
  and read.
- **Errors:** a corrupt container/header, wrong header version, unreadable file, or unreadable
  sessions root is a classified data error for `status` (exit 3, except a real I/O failure which
  is exit 1) and an `error` for the TUI. The TUI **keeps the last good snapshot** and paints
  `Live: ошибка — <sanitized error>`; with no good snapshot it paints dashes/`unknown` plus the
  error. A `Found=false` snapshot (no session yet) paints the same dashes plus
  `Live: no session journal found under …` but is not an error. A malformed **state** file keeps
  the M19 error screen; when the state is fixed the live block returns.
- **No long blocking:** the only synchronous work per tick is the bounded state read; journal
  decode happens in the command goroutine. Full validation via `journal.Analyze` still costs one
  pass over the changed file (O(bytes)); the mtime cache ensures an idle journal costs no decode,
  and M20 does not implement incremental tail-only decoding (§8).

### 2.5 Read-only and the fence

The live path performs only `os.ReadDir`, `os.Stat` and `os.ReadFile`; it never opens a journal or
home file for writing, never takes the session write lease, never creates/locks a file, and never
calls a gateway, credential, memory or network path. `lin board status --live` never creates the
state file either (the mutating commands do, as in M19).

Before any read, the CLI fences both:

1. the resolved state path (`--state` > `$LIN_BOARD_STATE` > `<home>/board-state.json`);
2. the resolved live home and `<home>/sessions`.

A path is refused (exit 4) when it is a live journal path (`*/.dsh/sessions`, `<DSH_HOME>/sessions`)
or overlaps a live home from the shared `local.LiveHomes()` fence (`DSH_HOME`, `~/.dsh`,
`C:\Linhome\home`, `C:\Linhome`) in either direction. The fence runs before discovery/read, is
lexical on the resolved absolute path (symlinks/8.3 names are not resolved — the same caveat as
M19), and allows a copied/staged home under `%TEMP%` or any non-live directory. A pinned missing
session is checked after the fence, so a live-home path is a refusal (4), not a data error (3).
Mutating subcommands do not accept `--live` (unknown option = usage); `--session` without `--live`
is a usage error.

---

## 3. CLI

```text
lin board [--live [--session <id>]] [--state <file>|--home <dir>]              open the TUI
lin board status [--live] [--session <id>] [--json] [--state <file>|--home <dir>]
lin board context clear [state flags]                                          clear the context override
```

- `--live` is accepted only by the TUI and `status`; `--session <id>` requires `--live`.
  `--home` is the observed home in live mode and the default state base; `--state` may point
  elsewhere (both are fenced independently).
- `status --live` output is the M19 status plus the live fields; `--json` carries the full raw
  `live` object. In live mode the top-level `brainText`, `routeText` and `contextText` are the
  **effective** (state-override or live-derived) values; the raw `brain` and `context` objects
  remain the state snapshot, and `live.*` is always the raw journal-derived view.
- With no journal under the home, `status --live` exits 0 and prints `session: <none>` /
  `live-note: no session journal found under …` (`live.found=false`); it is not an error.
- A pinned missing session, corrupt journal/container, wrong header version or malformed state is
  exit 3; a fence is exit 4; bad flags/values are exit 2; an I/O error is exit 1; the TUI quits
  cleanly on `q`/`ctrl+c`.

Example (manual temp demo; the journal is a plain `session.v4.jsonl` copied home):

```text
$ lin board status --live --home %TEMP%\lin-m20-demo\home
lin board status
state:                   %TEMP%\lin-m20-demo\home\board-state.json
exists:                  yes
schema:                  1
updated:                 2026-12-15T10:45:33Z
brain:                   remote · deepseek-official/deepseek-flash · balance: unknown
availability:            Занят — Работаю
task:                    M20 live board
context:                 working · 43% · 21k/49k
notes:                   1 (1 unread: n-1)
worklog:                 1 entry
live:                    yes (read-only journal observation; no control, no network)
live-home:               %TEMP%\lin-m20-demo\home
session:                 session-m20-demo
journal:                 %TEMP%\lin-m20-demo\home\sessions\--D-demo-workspace--\session-m20-demo\session.v4.jsonl
title:                   M20 live board
live-route:              remote · deepseek-official/deepseek-flash (request/header)
live-context:            working · 43% · 21k/49k
activity:                13:45 · только что
status:                  working · turn 2 · step 3 · tool read
compaction:              compacted · 1 · 13:35
```

`status --live --json` emits one JSON document: the M19 `Status` fields plus
`routeText`, `live` (and, for `--live`, effective `brainText`/`contextText`). The `live` object:

| Field | Meaning |
|---|---|
| `found`, `error` | whether a journal was discovered; reason when not |
| `home`, `sessionsRoot`, `journalPath`, `project` | observed paths and project key |
| `sessionId`, `title`, `titleSource`, `cwd`, `agentPreset`, `createdAt`, `createdAtMs` | session identity (title fallback: `session/title`, `firstPrompt`, or `sessionId`) |
| `provider`, `model`, `effort`, `mode`, `route`, `routeSource`, `maxTokens` | derived route; `mode` local/remote; source `request/header` / `request/context` / `model/selection` / `none` |
| `status`, `turn`, `step`, `turnOpen`, `stepOpen`, `lastTurnReason` | current status and turn/step derivation |
| `latestTool` | `{name, callId, turn, step, at, atMs}` when a `tool/call` exists |
| `activity` | `{lastAt, lastAtMs, lastEventType, lastSeq, eventCount, ageSeconds, torn, tornAt, bytes, mtime, mtimeMs}` |
| `context` | `{phase, percent, note, window, tokens, source, updatedAt}` (percent/note only when window + usage are known) |
| `compaction` | `{phase, active, count, id, lastAt, lastAtMs, error}` (`ok` / `compacting` / `compacted` / `error` / `unknown`) |

JSON excerpt from the manual demo (paths and timestamps abbreviated; the full object is emitted):

```json
{"statePath":"...board-state.json","stateExists":true,"schemaVersion":1,
 "updatedAt":"2026-12-15T10:45:33Z","brain":{},
 "brainText":"brain: remote · deepseek-official/deepseek-flash · balance: unknown",
 "routeText":"remote · deepseek-official/deepseek-flash",
 "availability":{"state":"busy","note":"Работаю"},
 "availabilityText":"Занят — Работаю","task":"M20 live board","context":{},
 "contextText":"working · 43% · 21k/49k","notes":[...],"unread":1,"worklog":[...],
 "live":{"found":true,"sessionId":"session-m20-demo","title":"M20 live board",
   "provider":"deepseek-official","model":"deepseek-flash","effort":"high","mode":"remote",
   "route":"remote · deepseek-official/deepseek-flash","routeSource":"request/header",
   "status":"working","turn":2,"step":3,"turnOpen":true,"stepOpen":true,
   "latestTool":{"name":"read","callId":"call-1","turn":2,"step":3,...},
   "activity":{"lastAt":"...","lastEventType":"tool/call","lastSeq":11,"eventCount":12,
     "ageSeconds":30,"bytes":1915,"mtime":"..."},
   "context":{"phase":"working","percent":43,"note":"21k/49k","window":49152,
     "tokens":21100,"source":"usage","updatedAt":"..."},
   "compaction":{"phase":"compacted","active":false,"count":1,"id":"c-1","lastAt":"..."}}}
```

---

## 4. The screen

A live frame at 120x24 (plain text, fixed clock and UTC; pinned by `TestRenderGoldenLive` in
[`internal/board/testdata/live_120x24.txt`](../tools/lin/internal/board/testdata/live_120x24.txt)):

```text
 lin 0.16.0  ·  board  ·  live
 brain: remote · deepseek-official/deepseek-flash · balance: unknown
 Занят до 14:30 — Работаю. Можешь писать
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
┌─ Окно для тебя · непрочитано: 1 ─────────────────────────┐ ┌─ Окно для меня ─────────────────────────────────────────┐
│ ● 11:20  Dima                                            │ │ Сейчас: M20 live board                                  │
│   Не забудь про тесты.                                   │ │ Маршрут: remote · deepseek-official/deepseek-flash      │
│ ○ 10:05  Dima                                            │ │ Контекст: working · 43% · 21k/49k                       │
│   Сделай board.                                          │ │ Сессия: M20 live board                                  │
│                                                          │ │ Активность: 11:21 · 1 мин назад                         │
│                                                          │ │ Статус: working · turn 2 · step 3 · tool read           │
│                                                          │ │ Компакция: compacted · 1 · 11:15                        │
│                                                          │ │ Журнал работы:                                          │
│                                                          │ │ 11:20  Пишу internal/board                              │
│                                                          │ │ 10:50  Прочитал M7-TUI и M18-WORKER                     │
│                                                          │ │                                                         │
│                                                          │ │                                                         │
│                                                          │ │                                                         │
│                                                          │ │                                                         │
│                                                          │ │                                                         │
│                                                          │ │                                                         │
│                                                          │ │                                                         │
│                                                          │ │                                                         │
└──────────────────────────────────────────────────────────┘ └─────────────────────────────────────────────────────────┘
 state: board-state.json  ·  r обновить  ·  n/enter заметка  ·  q выход
```

M19 frames (`side_by_side_100x24.txt`, `stacked_60x24.txt`, `local_free_80x18.txt`,
`missing_100x20.txt`, `error_80x14.txt`, `composer_100x24.txt`) are unchanged except the version
line; in snapshot-only mode (no `--live`) the screen is the M19 screen. (**M22 update:** all
non-error frames additionally carry the `Лин: состояние не сообщалось` header line when no self
data exists, and the new `self_120x24.txt` golden shows the indicator; the `· live` identity,
live block, precedence and read-only contract above are unchanged.)

Live layout rules:

- **Identity:** ` lin <version>  ·  board  ·  live` (also on the state error screen).
- **Header:** the `brain:` line uses the effective brain (state override or live route); a
  live-derived remote route shows `balance: unknown`; a live-derived local route shows no balance;
  the M19 availability line and rule are unchanged.
- **"Окно для меня":** `Сейчас:` (state task), `Маршрут:` (effective route), `Контекст:`
  (effective context; `unknown` when neither state nor journal supplies one), then the live block:
  `Сессия:` (title; `—` when not found), `Активность:` (`HH:MM · age`, `… · torn` when the tail
  is incomplete, `—` when unknown), `Статус:` (`status[ · turn N][ · step M]`, `tool <name>` while
  the turn is open, `unknown` when no journal), `Компакция:` (`ok` / `compacting` /
  `compacted · count · HH:MM` / `error · reason` / `unknown`). A `Live:` line appears only for a
  read error (`ошибка — …`, last good snapshot kept above it) or an auto-discovered home with no
  session (`no session journal found under …`). `Журнал работы:` follows the live block.
  Task/route/context and the live facts stay at the top; short panes cut the bottom with `…`.
- **"Окно для тебя" / composer / footer / refresh:** unchanged from M19. The composer still writes
  one note to the state file (never the journal), and the state reload/tick/notice behavior is
  the same. On a narrow terminal the live block wraps via `labeledBlock` and the frame invariants
  (exact height, no line over width, terminal-sanitized text) still hold across 40–140 columns and
  14–40 rows, composer on/off.
- **State error screen:** unchanged (it replaces both panes); the identity line still says
  `· live` in live mode, and a live read error never replaces the panes by itself.

Formatting details: the activity age is `только что` (< 1 min), `N мин назад`, `N ч назад`,
`N дн назад`; `FormatWhen` supplies `HH:MM` or `DD.MM HH:MM` in `time.Local`. `Статус:` prints
`turn N` when a turn is known, `step M` only while the step is open, and `tool <name>` only while
the turn is open (the latest tool stays in JSON after a turn ends). `Контекст:` reuses the M19
`FormatContext` shape (`phase · 43% · 21k/49k`); live mode replaces the empty M19 `—` with
`unknown`. `Компакция:` `compacted` includes the successful count and the local completion time;
`error` includes the sanitized reason. All journal strings (title, route/model, tool, compaction
error, activity) are terminal-sanitized; the golden/live tests inject CSI/OSC-52/OSC-8/bidi
payloads and assert no escape survives.

---

## 5. What is not covered

- **No control, only observation.** The board cannot send a message, cancel/abort a turn, switch
  model/provider, start/stop compaction, take over or release the write lease, write the journal,
  or answer an approval. It is a read-only window; a second writable UI is out of scope.
- **No live-home observation.** `C:\Linhome\home`, `C:\Linhome`, `DSH_HOME`, `~/.dsh` and live
  journal roots are refused (exit 4) rather than read. To inspect a real home, copy/stage it under
  a non-live directory first (the copied home is what the board reads; it never writes it).
- **No paid balance API.** A live-derived remote route reports `balance: unknown`; a balance is
  only whatever the home/agent recorded in the state brain. No account endpoint, currency
  conversion or provider-metadata refresh.
- **No uncommitted output.** Only durable journal rows are observed: streaming text/thinking,
  an in-flight tool call before its `tool/call` row, and a model response before its
  `assistant/message` row are not visible. A turn open with no new rows simply shows `working`
  with the previous activity time.
- **No subagent filtering / multi-session UI.** Auto-discovery is newest-mtime by default; a
  subagent journal can be the target. There is no session picker or side-by-side sessions; pin one
  with `--session`. Deleted/pruned sessions are not recoverable from a missing journal.
- **Context percent is approximate.** It is `round(100 × last billed prompt / last recorded
  window)`; it is not a surface re-estimation, does not include the in-flight prompt, and the
  `21k/49k` note is rounded (exact below 1000). If the journal has no `request/context` window (or
  only an old legacy `request/header` window) or no usage row, percent/note stay unknown. There is
  no auto-compaction threshold/headroom projection here; the M7 TUI/`lin compact` own that.
- **No incremental tail decode.** A changed journal is validated/decoded as a whole
  (`journal.Analyze`); the mtime cache avoids re-decoding unchanged files and the TUI read is
  asynchronous, but a very large journal costs one decode per change. No streaming parser, no tail
  seek, no file watcher/inotify (1 s poll only, like M19's state poll).
- **No fence hardening against symlinks.** The fence is lexical on resolved absolute paths (same
  as M19/`local`); it stops the board being *pointed* at a live home, not a local user
  deliberately creating a symlink. No auth: anyone/anything that can write the state file or type
  at the TTY can change what the board shows; the journal is read as data and never interpreted.
- **No new state schema or DB.** Board state remains `schemaVersion 1` JSON, last-write-wins with
  no lock; live observation takes no lock and does not coordinate with state writers beyond
  atomic rename. Notes/state are plaintext (0600 POSIX best effort on Windows). The living-memory
  `/memory board` (`session_boards`) remains a different feature and is not read. **M22 update:**
  the optional additive `"self"` object (`report`/`auto`/`basis`) and the `Лин: …` header line
  were added without a schema-version bump; `self auto --live` reads the same journal view
  read-only (it still writes only the state file), and the `Live:`, `Контекст:` and `Маршрут:`
  precedence in §2.3 is unchanged. See [`M22-STATE-INDICATOR.md`](M22-STATE-INDICATOR.md).
- **Smaller gaps:** no `--json` for mutating commands; no note/worklog clear; no mouse/paging;
  no notification/wake; no rate/latency/cost telemetry in the board; no `task` derivation (task is
  still a state-owned human/agent statement); no `--follow`/one-shot watch mode; no filtering of
  delegated/child sessions; no Windows 8.3 or symlink resolution; nothing here is replicated by
  M15/M17.

---

## 6. Evidence and verification

All commands were run from `tools\lin` in the M20 worktree; no provider call, no external
network and no live home were touched (the full suite's pre-existing tests use their own loopback
mock endpoints and temp dirs only; the live-board tests use `t.TempDir()` homes and fixture
journals only).

| Check | Result |
|---|---|
| `gofmt -l .` | clean (no output) |
| `go vet ./...` | clean |
| `go test ./internal/board -count=1` | `ok`; **87.6% statement coverage**; 74 top-level test functions (M19's 47 + 15 live derivation/reader/format/precedence + 6 live render + 5 live model + 1 live program) |
| `go test ./cmd/lin -run TestBoard -count=1` | `ok`; 10 top-level test functions (M19's 6 + live JSON/human, missing/torn/corrupt/pin, precedence + `context clear`, fence/read-only/TUI fast-fail) |
| `go test ./internal/board -run TestRenderGolden -count=1` | `ok`; six M19 goldens differ only in `lin 0.16.0`, new `live_120x24.txt` passes |
| `go test ./... -count=1` | **all packages `ok`** (final run: cmd/lin 79.9 s, board 3.5 s, chat 21.7 s, node 19.5 s, journal 18.5 s, worker 17.3 s, local 15.7 s, memory 9.0 s, doctor 6.8 s, tui 3.0 s, gateway 1.0 s, tools 1.4 s; cmd/linmock, cmd/linworkermock, mockllm, testfixture have no test files) |
| Manual CLI demo (`%TEMP%\lin-m20-demo`, copied plain v4 journal + state file only) | `status --live` and `--json` matched the journal-derived route/title/activity/context/status/compaction; `--session session-nope` exited 3; no live path touched; no journal or state write by the reads |

Test inventory (offline; temp dirs and synthetic v4 fixtures only):

- `internal/board/live_test.go` (15 functions): rich-session derivation (route/provider/model/
  effort/maxTokens from `request/header`, title, activity, turn/step/status, latest tool, context
  window/tokens/percent/note, compaction count/time, all `FormatLive*` helpers), torn zstd tail
  (complete prefix shown, torn row not applied, repair clears it), torn plain tail, newest-mtime
  discovery + `--session` pin + rotation + `DiscoverLiveJournal`, missing auto (`Found=false`) /
  pinned missing (data error) / corrupt container / unsupported v3 header, route fallbacks
  (`model/selection` → `request/context` → `request/header`, effort merge, local route), six
  compaction states (none, open, success, error, success-then-error, end-seed), turn/step/status
  matrix (header-only → `unknown`, open, step-end, completed, error, max-tokens, aborted),
  context derivation (no window/no usage/window+usage/legacy header window/clamp/open-turn phase),
  title fallbacks (explicit, first human prompt ignoring injected context, session id), state/live
  precedence + `BuildStatusWithLive` JSON fields + `ClearContext`, `LiveReader` mtime cache (same
  `(path, mtime, size)` returns cached title, newer mtime refreshes, corrupt error cached then
  recovers, rotation to a newer session), read-only tree proof, blank-home usage, formatting/age/
  token helpers, missing/found-false formatting, unknown/malformed payload tolerance.
- `internal/board/render_test.go` additions (6 functions): live golden `live_120x24.txt`, missing
  session (`Сессия: —`, `Live:` reason, no balance), read error with last good snapshot and error
  line (and no-good error), explicit state brain/context override winning while live-only lines
  stay live, untrusted journal text sanitization (CSI/OSC-52/OSC-8/bidi), frame-shape invariants
  for live mode across 6 widths × 4 heights × composer on/off.
- `internal/board/model_test.go` additions (6 functions: five model + one program): live Init/tick read, journal update
  reflected after tick (`working` → `idle`), `r` schedules a live read; corrupt journal keeps last
  good + `Live: ошибка` then recovers; no-session dashes then torn journal appears; rotation +
  out-of-order `liveResultMsg` sequence guard; composer in live mode writes state only; a real
  bubbletea program (`TestProgramLiveRefreshAndQuit`) reaches the live frame and quits on `q`.
- `cmd/lin/board_test.go` additions (4 functions): `status --live --json` (live object keys,
  session/model/route/activity/context/compaction/latestTool, effective text, state+journal
  unchanged, human fields), missing/torn/corrupt/pin (exit 0 for auto-missing, exit 3 for pinned
  missing and corrupt, torn prefix + `activity.torn` + `… · torn`, newest vs `--session`),
  precedence + `context clear` + `brain set --mode unknown`, fence + copied home allowed +
  read-only tree + TUI fast-fail (`--session` without `--live`, pinned missing, `--live --help`).

---

## 7. Files

| Path | Status |
|---|---|
| `tools/lin/internal/board/live.go` | new — discovery, v4 journal read/derive, `LiveReader` cache, `LiveSnapshot`, formatting, precedence helpers |
| `tools/lin/internal/board/live_test.go` | new — 15 live derivation/reader/format/precedence test functions |
| `tools/lin/internal/board/testdata/live_120x24.txt` | new — live golden frame |
| `tools/lin/internal/board/render.go` | modified — live mode in `RenderOptions`, effective header/pane, live block, `· live` identity |
| `tools/lin/internal/board/model.go` | modified — live options, async `liveCmd`/`liveResultMsg`, sequence guard, last-good retention, `r` read |
| `tools/lin/internal/board/format.go` | modified — `Status.Live`, `Status.RouteText`, `BuildStatusWithLive`, effective text |
| `tools/lin/internal/board/state.go` | modified — `ClearContext` |
| `tools/lin/internal/board/{render,model}_test.go` | modified — live golden + render/model tests; version 0.16.0 |
| `tools/lin/cmd/lin/board.go` | modified — `--live`/`--session`, live fence, `status --live` JSON/human, `context clear`, help |
| `tools/lin/cmd/lin/board_test.go` | modified — 4 live CLI test functions; version 0.16.0 |
| `tools/lin/cmd/lin/main.go` | modified — root usage M19/M20 line board, board `--live` line |
| `tools/lin/internal/journal/util.go` | modified — version 0.16.0 + M20 note |
| `tools/lin/cmd/lin/doctor_test.go`, `worker_cli_test.go` | modified — version assertion 0.16.0 |
| `tools/lin/internal/board/testdata/*.txt` | modified — six M19 goldens version line 0.16.0 |
| `tools/lin/README.md` | M20 intro, bullet, commands, § M20, tests, package layout, "not implemented" note |
| `docs/M19-BOARD.md` | M20 companion note; M19 snapshot-only contract remains |
| `docs/M20-BOARD-LIVE.md` | this document |

---

## 8. Next steps (not in M20)

1. **Optional control (separate, explicit):** a tiny action bridge (e.g. `lin board` keys writing
   a command file the runner/agent consumes, or a loopback control socket with auth) so Dima can
   answer/steer; it must not be added to the read-only observer and needs its own threat model.
2. **Filter or pick sessions:** hide subagent/child journals (`parentSession`/`delegationDepth`)
   in auto-discovery, and add a read-only session picker/list in the TUI (`--session` exists
   today).
3. **Cheaper tail reads:** decode only the last frames/rows needed for latest-wins facts (or
   reuse the runner's in-memory snapshot) so a very large active journal does not cost a full
   `Analyze` per change; keep the full validation as an explicit `--verify` mode.
4. **Richer derivation:** an auto-compaction pressure/threshold projection (reusing the M6/M9
   budget rules), per-turn cost/latency from usage+timing rows, and a current-task field if the
   line records a durable task/goal row (today `Сейчас:` stays state-owned).
5. **Balance without paid calls:** when an account/provider metadata source exists that does not
   spend tokens, populate the state `brain.balance` from it; keep `unknown` honest and keep live
   derivation balance-free.
6. **If the screen grows:** keep the one-screen rule and version the state schema rather than
   adding a second state file; the journal remains the single live source of truth.
