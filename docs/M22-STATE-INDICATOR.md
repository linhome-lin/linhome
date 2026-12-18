# M22 — "Состояние Лина": a Lin state social indicator on the board

Status: implemented, offline-verified. Branch `lin/m22-indicator` (worktree
`D:\Lin_projects\worktrees\lin-m22-indicator`), base `lin/m20-board-live`
(`c1bba625`; `lin/m21-adapters` `2fba4de7` is **not** an ancestor and does not
contain M19/M20 — it diverges from M18 `c980c28a` — so per the fallback the branch
includes board/M19/M20 and **not** the M21 adapters), tool version `0.17.0`,
2026-12-17. **Nothing here is deployed; the live server remains the only bearer
of the line.** The main clone was not switched to this branch and nothing was
pushed.

**M23 integration (2026-12-18).** M22 is now merged with M21 on branch
`lin/m23-integration` (from `lin/m21-adapters` `2fba4de7`, merging
`lin/m22-indicator` `ce52b896`) at unified tool version `0.18.0`; the M21 gap
noted above is closed there. The M22 contracts, additive `self` block
(`schemaVersion` stays 1), precedence, staleness and fences are unchanged; see
[`M23-INTEGRATION.md`](M23-INTEGRATION.md). The rest of this document is the
M22 milestone record (evidence and screen/version examples refer to `lin 0.17.0`
unless noted).

**Safety record.** Every state file, home, journal, metrics file and sentinel
used by the M22 tests and the manual demo is a temp directory (`t.TempDir()` or
`%TEMP%`). No file under `C:\Linhome\home`, `C:\Linhome` or `C:\Users\DmSh\.dsh`
was read or written by the M22 code or tests: the state path, the `--live` home
and `<home>/sessions`, and the `--metrics` file are all fenced before any read
(exit 4), and the tests prove the refusal with a byte-untouched sentinel, a
`.dsh/sessions` path, and — on Windows — the documented live homes (`C:\Linhome`,
`C:\Linhome\home`). `--live` reads a copied/staged home's v4 journal with
`os.ReadFile` only (no write, no lock, no lease); `--metrics` reads one local JSON
file; `self show`/`status` are read-only; the only writes are the existing
atomic state-file mutations under the fenced state path. No network call, no
provider API, no credential, no gateway, no memory DB and no live DSH process or
port 5363 was touched. Nothing was pushed.

Companion: [`tools/lin/README.md`](../tools/lin/README.md) § M22, code under
[`tools/lin/internal/board/self.go`](../tools/lin/internal/board/self.go) and
[`tools/lin/cmd/lin/board.go`](../tools/lin/cmd/lin/board.go), golden frame
[`self_120x24.txt`](../tools/lin/internal/board/testdata/self_120x24.txt),
[`M19-BOARD.md`](M19-BOARD.md) (state/board contract) and
[`M20-BOARD-LIVE.md`](M20-BOARD-LIVE.md) (the read-only journal view M22 reads
for auto metrics).

---

## 0. Verdict for Dima

The ask (Dima's idea): a person shows their internal state — temperature,
pressure, mood — so the other can see "something may be wrong"; friendly, honest,
not manipulative. M22 adds that as a first-class, optional box on the same one
screen and in the same `board-state.json`.

| Question | Answer today |
|---|---|
| What does Dima see? | A compact line in the board header, e.g. `Лин: ясность ●●○○ · нагрузка 62% · самочувствие degraded · настроение tired · самоотчёт 2 ч назад (устарел) + авто 7 мин назад`, plus a highlighted `! lost a fact` line when Lin (or the auto suggestion) names an issue. `lin board status` prints `self`, `self-source`, `self-issue`; `lin board self show` prints the raw report, the auto suggestion, the basis and the resolved line. |
| What does "ясность" (clarity) mean? | A four-step word: `clear` (●●●●), `foggy` (●●●○), `strained` (●●○○), `overloaded` (●○○○). It is Lin's self-description or a suggested value from local pressure; it is not a clinical or cognitive measurement. |
| What is "нагрузка" (load)? | A 0..100 % estimate of how loaded Lin is: context used, plus a coarse level for queued items and active tasks. It is an estimate, shown as a percentage; unknown stays `—`. |
| What is "самочувствие" (health)? | `ok`, `degraded` or `error`. In the auto suggestion this reflects **recorded error signals and (optionally) a supplied reachability flag** — the board never probes the model/backend. `error` here means the model/backend or a turn/compaction failed, **not** a medical or mental-health statement. |
| What is "настроение" (mood)? | Optional: `calm`, `focused`, `tired`, `tense`, `hopeful`, `sad`, `happy`. Self-report only — auto never guesses a mood. |
| What is "issue"? | A short free text from Lin (`lost a fact`, `memory read failed`, `tool denied`, `context 70%`, `tired`, …) or empty. Auto may suggest one (`контекст 70%`, `ошибка компакции: …`); the self-report's issue wins. It is rendered as a highlighted `! …` line. |
| What is "note"? | Optional one-line human explanation (self-report only), e.g. `не могу вспомнить, о чём договорились`. |
| Who writes the state? | Two layers in the same `self` block: **`report`** = Lin's explicit self-report via `lin board self set …` (source `self`, timestamped); **`auto`** = a heuristic suggestion via `lin board self auto …` (source `auto`, timestamped, with the metrics `basis` it was derived from). |
| What wins? | Per field: an explicit self-report value wins; the auto suggestion fills only the fields the report leaves out; mood and note come from the report only. The line names which sources contributed (`самоотчёт …`, `авто …`, or both joined with `+`). |
| How do I know it is current? | Every source carries its age (`только что`, `N мин назад`, `N ч назад`, `N дн назад`) and `(устарел)` past **2 hours**; an undated report counts as stale and says `(время неизвестно)`. Mixed lines show both ages. `self show [--json]` exposes `ageSeconds`/`stale`; `status` exposes `self-source` and `status --json` exposes `selfSourceLabel`/`selfStale`. |
| What if no data is available? | Unknown fields render as `—`; with neither a report nor an auto suggestion the line is `Лин: состояние не сообщалось`. `self auto` with no local metrics prints `unknown`, never invents a value, and clears a previous auto suggestion. |
| Is it reading the live home? | **No.** State, `--live` home/sessions and `--metrics` are fenced before any read (same M19/M20 fence: `DSH_HOME`, `~/.dsh`, `C:\Linhome\home`, `C:\Linhome`, `*/.dsh/sessions`, `<DSH_HOME>/sessions`). `self auto --live` observes a **copied/staged** home read-only; or pass a local `--metrics <file>` JSON. |
| Is it a medical thing? | **No.** It is not a diagnosis, a mental-health score, a measurement, a prediction, or therapy. "health" is about the model/backend path; "clarity"/"mood" are plain words Lin chooses to describe itself. If real medical or mental-health help is needed, use human/clinical/emergency channels — not the board. |
| Is it manipulative? | **No, by design.** It is a friendly, honest signal offered by Lin, not a lever over Dima: no compliance tracking, no guilt text, no automatic consequences, no hidden behavior change, no notification/wake. A report does not obligate Dima (or Lin) to do anything; Dima may ignore it. `! issue` is Lin's own text, not the board's verdict. `auto` is a suggestion, not truth. The board never says "you must" or "if you cared". |
| Does it call a provider or spend tokens? | **No.** No network call, no provider API, no credential. The auto suggestion reads local files only; `health` is inferred from recorded errors (or a flag in the metrics input), never probed. |
| Does it control anything? | **No.** No wake, no send, no schedule, no availability change, no model switch. It is a display and a state block; Dima's notes/availability/task/worklog and the M19/M20 behavior are unchanged. |

**What M22 does not claim:** that the indicator is clinically meaningful or
validated; that auto is an objective measurement (it is a documented heuristic);
that the board can see the model's real reachability; that the journal error
count is a historical total (it is the error signals visible in the M20 snapshot,
or an input number); that the queue is a real task queue (it is unread Dima notes
plus "task is set"); that a stale report is wrong or that a fresh one is true;
that state is encrypted or authenticated; that the fence resolves symlinks/8.3
names; or that anything is integrated into a running runner (it is not — Lin
writes the report, and auto is a manual refresh).

---

## 1. What was added

| Surface | M22 addition |
|---|---|
| State | Optional additive `self` object in `board-state.json` (`self.report`, `self.auto`, `self.auto.basis`); `schemaVersion` stays **1**. Missing fields default; old M19/M20 states load with no self data; an empty `self`/report/auto normalizes to absent; saving an old state does not add `self`. |
| Model/format | [`internal/board/self.go`](../tools/lin/internal/board/self.go): enums/bounds, normalize/validate, `SetSelfReport`/`SetSelfAuto`/`ClearSelfReport`/`ClearSelfAuto`/`ClearSelf`, `ResolveSelf` (per-field precedence), `MergeSelfMetrics`, `DeriveSelfAuto`, metrics JSON parsing, staleness/source/line/summary formatting, `BuildSelfShow`. |
| TUI | `Лин: …` header line (clarity dots, load %, health, optional mood, source+age, optional note) after availability and before the rule; highlighted `! issue` line; severity color (good/warn/bad) that is purely optional emphasis — all content is in the plain text and NO_COLOR renders identically without escapes. |
| Status | `lin board status` prints `self`, `self-source`, `self-issue`; `status --json` adds `self` (raw), `selfEffective`, `selfText`, `selfIssue`, `selfSourceLabel`, `selfStale`. |
| CLI | `lin board self set`, `lin board self show [--json]`, `lin board self auto [--live [--session <id>]] [--metrics <file>]`, `lin board self clear [--all]`; help text; `--metrics` path fence; live fence reuse. |
| Tests | 12 `self_test.go` functions (compat/roundtrip/normalization/validation/mutators/auto rules/precedence/staleness/formatting/show/status/metrics merge/metrics parse), 6 render functions (new golden, unreported line, precedence+issue, stale+unknown+NO_COLOR/color, sanitization, frame shape), 1 model function (line + tick reload), 3 CLI functions (set/show/status/clear/staleness/JSON, auto state/input/live/precedence, fences/read-only). |
| Docs | This document; README § M22; M19/M20 companion notes; help text; version note. |
| Version | At M22: `lin 0.17.0`; on `lin/m23-integration`: `lin 0.18.0` (the `self` block and golden layout are unchanged). No new dependency, no v4 journal format change, no node event-log change, no database. Existing M19/M20 golden frames changed only in the version line and gained the `Лин: состояние не сообщалось` header line at M22; one new golden (`self_120x24.txt`). |

---

## 2. State model

### 2.1 File and compatibility ("version note")

The indicator lives inside the existing `board-state.json` as an optional
top-level `self` object:

```json
{
  "schemaVersion": 1,
  "updatedAt": "2026-12-17T08:16:52Z",
  "brain": {},
  "availability": { "state": "free" },
  "notes": [ { "id": "n-1", "from": "Dima", "text": "Как ты?", "createdAt": "2026-12-17T08:16:52Z", "read": false } ],
  "task": "M22 indicator",
  "worklog": [],
  "context": { "phase": "working", "percent": 62, "note": "20k/32k", "updatedAt": "2026-12-17T08:16:52Z" },
  "self": {
    "report": {
      "clarity": "strained",
      "health": "degraded",
      "mood": "tired",
      "issue": "lost a fact",
      "note": "не могу вспомнить, о чём договорились",
      "at": "2026-12-17T08:16:52Z",
      "source": "self"
    },
    "auto": {
      "clarity": "foggy",
      "load": 62,
      "at": "2026-12-17T08:16:52Z",
      "source": "auto",
      "basis": {
        "contextPercent": 62,
        "queue": 1,
        "activeTasks": 1,
        "source": "state",
        "at": "2026-12-17T08:16:52Z"
      }
    }
  }
}
```

**Version note.** `schemaVersion` remains **1**. The `self` object is an
additive, optional, forward-tolerant extension, not a schema break:

- **Old states load:** an M19/M20 document without `self` loads unchanged
  (`Self == nil`, effective source `none`, line `Лин: состояние не сообщалось`).
- **Missing fields default:** every field inside `report`/`auto`/`basis` is
  optional; absent = unknown (a pointer is nil, never a fabricated zero). An
  empty `report`/`auto` is normalized away; a `self` with neither is removed.
- **Old readers tolerate it:** M19/M20 read the state with Go `encoding/json`,
  which ignores unknown fields, and the top-level version stays 1; an M20 binary
  reading a new state therefore still works (it just does not paint the
  indicator). The reverse (M22 reading an old state) is the normal upgrade path.
- **No migration:** no schema-version bump, no second file, no rewrite on load.
  A state is only rewritten by an explicit mutation (`self set|auto|clear`,
  notes, etc.), atomically as before. A state with no self data is serialized
  **without** a `self` key (`omitempty`), preserving the M19/M20 document shape.
- **Future fields inside `self`** are ignored on load (same forward tolerance as
  the rest of the state), while malformed known fields are data errors (exit 3)
  and never rewritten.

All timestamps are canonicalized to UTC RFC3339 on load (other offsets are
accepted and converted). Free text (`issue`, `note`, `lastError`) is trimmed and
CR/LF are turned into single spaces (one-line fields); enums are trimmed and
lowercased. Text is terminal-sanitized at render/print time, never interpreted.

### 2.2 Fields

| Field | Meaning |
|---|---|
| `self.report` | Lin's explicit self-report. Any subset of the fields below; an omitted field falls back to `auto`. A report with no field is empty and dropped. |
| `report.clarity` | `clear`, `foggy`, `strained`, `overloaded`. |
| `report.load` | Optional integer 0..100 (percent). |
| `report.health` | `ok`, `degraded`, `error`. |
| `report.mood` | Optional: `calm`, `focused`, `tired`, `tense`, `hopeful`, `sad`, `happy`. |
| `report.issue` | Optional short free text (≤ 256 bytes) or empty. |
| `report.note` | Optional one-line explanation (≤ 512 bytes). |
| `report.at` | RFC3339 instant stamped by `self set` (now, UTC); a hand-edited offset is converted. |
| `report.source` | Always `self` (validated). |
| `self.auto` | The suggested state derived from local metrics (`self auto`). It has no `mood`/`note`. |
| `auto.clarity`, `auto.load`, `auto.health`, `auto.issue` | Derived values; absent = unknown/empty. |
| `auto.at` | Observation time: the metrics input's `at` when supplied, else the time of `self auto`. |
| `auto.source` | Always `auto` (validated). |
| `auto.basis` | The merged metrics the suggestion was derived from (same shape as the `--metrics` input; see §3.3). `basis.source` names the contributors. |

Bounds: `issue` ≤ 256 bytes, `note` ≤ 512 bytes, `lastError` ≤ 256 bytes,
`source` ≤ 64 bytes, `load`/`contextPercent` 0..100, counts (`compactions`,
`errors`, `queue`, `activeTasks`) ≥ 0. Enum values are closed sets. Oversize
CLI/input text is a usage/data error, never a silent truncation; only
journal-derived error text is clipped (UTF-8-safe, with `…`) to fit.

### 2.3 Normalization, validation and errors

- `self set` is a **full replace** of `report`: flags not given are cleared (so
  they fall back to `auto`). It requires at least one of `--clarity`, `--load`,
  `--health`, `--mood`, `--issue`, `--note`; invalid enums/ranges/sizes are
  usage errors (exit 2) and leave the state untouched.
- `self auto` is a **full replace** of `auto`; no metrics → the auto suggestion
  is cleared (and the file saved only if it changed); a state file is never
  created for an empty auto.
- `self clear` drops `report` only (keeps `auto`); `--all` drops both; a no-op
  does not rewrite the file.
- A malformed known self field in a hand-edited state is a **data error**
  (exit 3), naming the field (`self.report.clarity`, `self.auto.basis.errors`,
  …); the file is never rewritten by a failed read or a refused write.
- `at`/`updatedAt` are canonicalized to UTC RFC3339; a missing `source` in a
  hand-edited report/auto normalizes to `self`/`auto`, while a wrong non-empty
  source (`report.source: "auto"`) is a data error.
- An empty/field-less `self` (`"self": {}`, `"report": {}`, `"auto":
  {"basis": {...}}`) normalizes to absent.

### 2.4 Effective resolution and staleness

`ResolveSelf(state)` is pure (no clock): for each field the report value wins
when set, else the auto value, else unknown. `mood` and `note` are report-only;
`issue` is report-if-non-empty else auto (so a report that leaves `issue` empty
lets an auto issue show — set a report issue or clear the auto suggestion to
suppress it). `Source` is:

| Source | Meaning |
|---|---|
| `none` | neither report nor auto contributes a displayed field |
| `self` | every displayed field comes from the report |
| `auto` | every displayed field comes from the auto suggestion |
| `mixed` | both contribute at least one displayed field |

`ReportAt`/`AutoAt` are populated only for sources that actually contributed a
field. Time-dependent formatting (`selfSourceInfo`) computes, for each
contributing source, `самоотчёт`/`авто` + `FormatAge`:
`только что` (<1 min), `N мин назад`, `N ч назад`, `N дн назад`; past
**`SelfStaleAfter` = 2 h** (strictly `age > 2h`) the label gains `(устарел)`; an
undated/unparseable timestamp renders `(время неизвестно)` and counts as stale;
future timestamps clamp to `только что`. A mixed label joins both
(`самоотчёт 2 ч назад (устарел) + авто 7 мин назад`). `AgeSeconds` (in
`self show --json`) is the **oldest** contributing age (conservative); `Stale`
(`stale` in `self show`, `selfStale` in `status --json`) is true when any
contributing source is stale or undated.
The effective line does not invent ages or fields.

---

## 3. Auto metrics

`lin board self auto` derives a suggestion from local files only. It never reads
a live home, never calls the network/provider, and never probes the backend.

### 3.1 Sources and precedence

Metrics are merged from three optional sources, lowest precedence first; a
later source overrides only the fields it sets, and every absent pointer stays
unknown:

| Source | Fields it supplies | Notes |
|---|---|---|
| **state** (when the state file exists) | `contextPercent` = `context.percent` (if set); `queue` = unread Dima notes (`UnreadCount`); `activeTasks` = 1 when `task` is non-empty, else 0 | The board has no separate task queue; unread notes and the current task are the queue-like facts it actually has. `queue`/`activeTasks` are 0 only when the state file exists and says 0. |
| **live** (`--live`, when a journal is found) | `contextPercent` (only if the state did not set one — M20 precedence), `compactions` = `compaction.count`, `compactionActive` = `compaction.active`, `errors` and `lastError` | Error signals: +1 if the last turn ended with `error` (status/lastTurnReason `error`), +1 if the compaction phase is `error` or carries an error text. `lastError` = `ошибка компакции: <detail>` or `ход завершился с ошибкой`. A missing journal (`found=false`) contributes **nothing** (not zeroes); a corrupt/pinned-missing journal is the usual data error (exit 3). |
| **metrics input** (`--metrics <file>`) | any of the JSON fields below, overriding per field | The only source that can supply `reachable`, an explicit `health`, a real `errors` count or a real `queue`/`activeTasks`; `at` sets the observation time; `source` names the origin. |

`basis.source` lists the contributors in order — `state`, `live`, and for the
input either `metrics` or the input's own `source` token — joined with `+`
(e.g. `state`, `live`, `state+live`, `state+prepare`, `live+prepare`). The input
is a local file; unknown JSON fields are ignored, known fields are validated
(exit 3 on bad values), and the path is fenced before read (exit 1 if a valid
path is unreadable/absent). A UTF-8 BOM is tolerated (PowerShell 5's
`Set-Content -Encoding UTF8` writes one).

### 3.2 Rules (deterministic, documented)

**clarity** (suggested from context pressure / compactions / error signals):

| Result | Condition (first matching row wins) |
|---|---|
| `overloaded` | `contextPercent >= 85`, or `errors >= 3`, or (`compactionActive` and `contextPercent >= 70`) |
| `strained` | `contextPercent >= 70`, or `errors >= 1`, or `compactionActive` |
| `foggy` | `contextPercent >= 50`, or `compactions >= 1` |
| `clear` | none of the above, when at least one of `contextPercent`/`compactions`/`compactionActive`/`errors` is known |
| unknown | none of those four signals is known |

Note: any observed successful compaction (`compactions >= 1`) suggests `foggy`;
this is a heuristic, not a claim about the current moment. Queue/active tasks do
not affect clarity.

**load** (0..100):

- candidate 1: `contextPercent` when known;
- candidate 2: `min(100, 10 × queue + 20 × activeTasks)` when `queue` or
  `activeTasks` is known — used only when it is `> 0`, or when `contextPercent`
  is known (so an unknown context is not reported as "0% loaded");
- result: the maximum known candidate; **unknown** when there is no candidate.
- The queue/task level is a coarse, documented heuristic. With context 34%,
  1 queued item and 1 active task the candidates are 34 and 30 → load 34%. With
  context 20%, 6 queued items → load 60%. With only a 1-item queue and no context
  → load 10%.

**health** (model/backend path; **no probe**):

1. an explicit `health` in the metrics input wins;
2. else `reachable == false` → `error`; `reachable == true` → `degraded` if
   `errors >= 1`, else `ok`;
3. else `errors >= 3` → `error`; `errors >= 1` → `degraded`; `errors == 0` → `ok`;
4. else unknown.

`ok` therefore means "no recorded error signals / the input said reachable", not
"the board just tested the backend".

**issue** (first non-empty wins, else empty):

1. `lastError` (clipped to 256 bytes, UTF-8-safe);
2. `errors >= 1` → `ошибки: N`;
3. `compactionActive` → `компакция идёт`;
4. `contextPercent >= 70` → `контекст N%`;
5. `queue >= 5` → `очередь: N`.

**mood** and **note** are never auto-derived.

`DeriveSelfAuto(metrics, now)` stamps `auto.at` = the input's `at` if supplied,
else `now`; stores the normalized metrics (with that `at` and `source`) as
`basis`; and sets `source: "auto"`. When the result has no clarity/load/health/
issue at all, `SelfAutoEmpty` is true: `self auto` **clears** any stored auto,
prints `unknown` for the fields, prints `auto-note: no local metric values
available (state, live and --metrics supplied no signal); nothing stored`, and
does not create a state file. An old `--metrics` `at` makes the
suggestion stale (`авто 3 ч назад (устарел)`), which is honest about the data.

### 3.3 `--metrics <file>` input JSON

All fields optional (absent = unknown); unknown fields are ignored; malformed
JSON or `null`, wrong types, unknown enum values and out-of-range numbers are
data errors (exit 3):

```json
{
  "contextPercent": 70,
  "compactions": 2,
  "compactionActive": false,
  "errors": 1,
  "queue": 3,
  "activeTasks": 1,
  "reachable": true,
  "health": "degraded",
  "lastError": "tool denied",
  "source": "prepare",
  "at": "2026-12-17T05:16:53Z"
}
```

| Field | Type / range | Meaning |
|---|---|---|
| `contextPercent` | int 0..100 | context used |
| `compactions` | int ≥ 0 | observed successful compactions |
| `compactionActive` | bool | a compaction bracket is open |
| `errors` | int ≥ 0 | observed error signals (a real count can be supplied) |
| `queue` | int ≥ 0 | waiting items |
| `activeTasks` | int ≥ 0 | active tasks |
| `reachable` | bool | backend reachable — **never probed by the board**; input only |
| `health` | `ok`/`degraded`/`error` | explicit health override |
| `lastError` | string ≤ 256 bytes | short last-error text |
| `source` | string ≤ 64 bytes | origin token for `basis.source` (e.g. `prepare`) |
| `at` | RFC3339 | observation time; defaults to now and drives staleness |

---

## 4. CLI

```text
lin board self set --clarity clear|foggy|strained|overloaded [--load <0-100>]
                   [--health ok|degraded|error] [--mood calm|focused|tired|tense|hopeful|sad|happy]
                   [--issue <text>] [--note <text>] [state flags]
lin board self show [--json] [state flags]
lin board self auto [--live [--session <id>]] [--metrics <file>] [state flags]
lin board self clear [--all] [state flags]
lin board self help
```

State flags are the existing `--state <file>` / `--home <dir>` (and
`$LIN_BOARD_STATE` / `$LIN_HOME` / `<cwd>/.lin-home`); `--live`/`--session` are
accepted only by `self auto`; `--metrics` is accepted only by `self auto`.
Unknown options are usage errors (exit 2). `--session` requires `--live`, as in
M20. Exit codes follow the shared contract: `0` ok; `1` runtime (I/O, missing
metrics file); `2` usage/invalid input; `3` data error (malformed state, corrupt
journal, pinned-missing session, invalid metrics); `4` safety refusal (live
home/journal fence).

- **`self set`** full-replaces `report`, stamps `at = now` (UTC), `source =
  self`, keeps any `auto`. Output: effective `self` line, `issue`, `report`
  summary, `at`, effective `source` name, `state` path.
- **`self show`** is read-only. Human fields: `state`, `exists`, `schema`
  (always 1 — the self block is additive, old states load without it), `self` (the
  effective line), `issue`, `source` (`самоотчёт`/`авто`/`самоотчёт + авто`/
  `none`), `source-label` (with age/staleness), `stale` (`yes`/`no`), `report`
  summary (`<none>`), `auto` summary (`<none>`), `auto-basis` (`<none>`), `note`.
  `--json` emits `statePath`, `stateExists`, `schemaVersion`, `effective`,
  `line`, `issue`, `source`, `sourceLabel`, `ageSeconds`, `stale`, `report`,
  `auto`, `note`.
- **`self auto`** derives and stores `auto`; prints `auto-clarity`, `auto-load`
  (`unknown`/`N%`), `auto-health` (`unknown`/value), `auto-issue` (`<none>`/
  text), `auto-at`, `auto-source` (from `basis.source`), `auto-basis`, the
  effective `self`/`issue`/`source` after precedence, and `state`. With `--live`
  it also prints `live-home` and `live` (session id or `<none>`) plus
  `live-note` when no journal was found. When no metric exists it prints
  `auto: unknown`, the `auto-*` unknowns, `auto-note`, the effective line and
  `state`; it exits 0.
- **`self clear`** drops `report`, prints `self-report`, `self-auto`
  (`kept`/`none`), `changed` (`yes`/`no`), `state`; `--all` drops `auto` too. A
  no-op leaves the file byte-identical.
- `lin board status` gains `self`, `self-source`, `self-issue`; `status --json`
  gains `self`, `selfEffective`, `selfText`, `selfIssue`, `selfSourceLabel`,
  `selfStale`.

Examples (temp demo; see §8 for the captured output):

```powershell
lin board self auto --state <state>                         # from state metrics only
lin board self set --clarity strained --health degraded --mood tired `
  --issue "lost a fact" --note "не могу вспомнить, о чём договорились" --state <state>
lin board self show --state <state>                         # human or --json
lin board self auto --live --home D:\staged\home --state <state>   # read-only journal view
lin board self auto --metrics D:\staged\metrics.json --state <state>
lin board self clear --state <state>                        # drop report, keep auto
lin board self clear --all --state <state>                  # drop both
```

---

## 5. The screen

The indicator is part of the status header, after availability and before the
rule. A frame at 120x24 (plain text, fixed clock and UTC; pinned by
`TestRenderGoldenSelf` in
[`self_120x24.txt`](../tools/lin/internal/board/testdata/self_120x24.txt)):

```text
 lin 0.17.0  ·  board
 brain: remote · deepseek/deepseek-flash · balance: 12.50 USD
 Занят до 14:30 — Работаю. Можешь писать
 Лин: ясность ●●○○ · нагрузка 62% · самочувствие degraded · настроение tired
  самоотчёт 2 ч назад (устарел) + авто 7 мин назад · не могу вспомнить, о чём договорились
 ! lost a fact
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
┌─ Окно для тебя · непрочитано: 1 ─────────────────────────┐ ┌─ Окно для меня ─────────────────────────────────────────┐
│ ● 11:20  Dima                                            │ │ Сейчас: M19 board: минимальный интерфейс                │
│   Не забудь про тесты.                                   │ │ Маршрут: remote · deepseek/deepseek-flash               │
│ ○ 10:05  Dima                                            │ │ Контекст: working · 34% · 12k/32k                       │
│   Сделай board.                                          │ │ Журнал работы:                                          │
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

(The frame is byte-for-byte the golden; the pane titles and borders are unchanged
M19/M20 layout.)

Layout and rendering rules:

- **Line format.** `Лин: ясность <dots|—> · нагрузка <N%|—> · самочувствие
  <ok|degraded|error|—>` then optional `· настроение <mood>`, then the
  source/staleness suffix, then optional `· <note>`. The four clarity dots are
  `●●●●` clear, `●●●○` foggy, `●●○○` strained, `●○○○` overloaded. Unknown fields
  are `—`; nothing is invented. With no report and no auto the whole line is
  `Лин: состояние не сообщалось`.
- **Issue.** When the effective issue is non-empty, a separate line
  `! <issue>` follows the indicator (wrapped to at most 2 lines with `…`), always
  starting with `! `. It is styled warning (yellow bold), or error (red bold)
  when effective health is `error` or clarity is `overloaded`.
- **Width.** The indicator uses the same segment-aware wrapping as `brain:`
  (break before a segment that does not fit, continuation indented two spaces,
  at most 3 lines with `…` when dropped); the issue line wraps to at most 2.
  Frames stay exactly `Height` lines and no line exceeds `Width` cells across
  40–140 columns, 14–40 rows, composer on/off, including the self fixture.
- **Color / NO_COLOR.** Color is emphasis only: green for good (clear/ok/
  positive mood), yellow for warning (foggy/strained/degraded/tired/tense/sad,
  an issue, staleness), red bold for bad (overloaded/error/error-level issue),
  dim for `не сообщалось`, plain for neutral. The same words/dots/`!` are always
  present, so `NO_COLOR=1` (or `RenderOptions.NoColor`) renders the same text
  with no escape byte. `self show`, `status` text and `--json` are plain and
  terminal-sanitized.
- **Sanitization.** All state strings reach the screen through the M7
  `SanitizeTerminal`/`SanitizeTerminalLine` filter: whole CSI/OSC/DCS sequences
  (including OSC 52/OSC 8), C0/C1 controls and bidi overrides are dropped;
  note/issue text is bounded and wrapped. `--json` escapes controls normally.
- **Error screen.** A malformed state replaces the panes and shows no self line
  (the error replaces the whole header body); fixing the file and `r`/tick
  restores the indicator.
- **Existing frames.** M19/M20 goldens (`side_by_side_100x24.txt`,
  `stacked_60x24.txt`, `local_free_80x18.txt`, `missing_100x20.txt`,
  `error_80x14.txt`, `composer_100x24.txt`, `live_120x24.txt`) change only in
  `lin 0.17.0` and (for non-error frames) the `Лин: состояние не сообщалось`
  header line; M19/M20 behavior is otherwise unchanged.

---

## 6. Honesty, privacy and "what this is not"

### 6.1 What "Состояние Лина" means

A person can say "I'm tired", "the room is too loud", "I'm overloaded" — not as
a medical report, but so the other can see something may be wrong and can
respond. M22 gives Lin that small channel on the board: four clarity levels, a
load estimate, a health word about the model/backend path, an optional mood, a
short issue and an optional explanation. It is **friendly** (an offer of
information, not a demand), **honest** (source, age and basis are shown; unknown
is unknown; auto is a labelled suggestion) and **not manipulative** (see below).

### 6.2 What it is not

- **Not medicine.** Not a diagnosis, not a mental-health score or screening
  tool, not a measurement instrument, not a prediction, not therapy or crisis
  support. `health` is about the model/backend path (errors, reachability),
  not Lin's body or mind; `clarity`, `load` and `mood` are words and a coarse
  estimate, not validated quantities. If Dima or Lin needs real medical or
  mental-health help, use human/clinical/emergency channels — not this board.
- **Not manipulation.** It must not be used as leverage: no compliance tracking,
  no guilt or ultimatum text, no "look how bad you made me", no automatic
  consequences, no hidden behavior changes, no notification/wake, no pressure to
  answer or comply. A report does not obligate Dima to do anything; Dima may
  ignore the line, and Lin may be tired without it being an excuse or a demand.
  `! issue` is Lin's own short text (or an auto suggestion about local metrics),
  not the board's judgment or an instruction. The board never changes notes,
  availability, task, routing or the runner based on the indicator.
- **Not an objective reading.** The auto suggestion is a documented heuristic
  over local facts; it can be wrong, stale (2h), or missing. It never probes the
  network or the backend. The self-report is what Lin chose to say; the board
  does not verify it, and a fresh report is not automatically "true".
- **Honest signals, not performance.** Lin should report what is actually going
  on (e.g. "lost a fact", "context 70%", "tired", or an optimistic "clear/ok"
  when true). Do not fake `clear` to please Dima, and do not use `overloaded` as
  a lever. Dima should read it as one signal among many (notes, task, worklog,
  journal view) and may simply ask. The `issue`/`note` fields are free text Lin
  chooses; keep them short, specific and kind.

### 6.3 Privacy and safety

- **Local, plaintext, same trust as the rest of the board.** The indicator lives
  in `board-state.json`; it is not encrypted or authenticated (file mode 0600 on
  POSIX best effort, no Windows ACL hardening, no lock). Anyone/anything that can
  read the state file or the TTY can see the report/auto; anyone that can write
  the file can change it. Do not put secrets, credentials, medical records or
  third-party personal data in `issue`/`note`/`lastError`; treat the board as
  visible to local users/processes.
- **No telemetry, no network, no provider.** The indicator makes no network
  call and reads no credential, gateway, memory DB or live journal. Auto reads
  only: the fenced state file, a copied/staged home's journal with `--live`
  (read-only), and a local `--metrics` JSON file. There is no upload, no
  analytics, no history service.
- **Fences.** State path, `--live` home and `<home>/sessions`, and the
  `--metrics` path are all refused (exit 4) when they overlap a live home
  (`DSH_HOME`, `~/.dsh`, `C:\Linhome\home`, `C:\Linhome`) or a live journal path
  (`*/.dsh/sessions`, `<DSH_HOME>/sessions`). The fence runs before any read,
  is lexical on the resolved absolute path, and does not resolve symlinks/8.3
  names (same caveat as M19/M20). A copied/staged home is allowed; the board
  never writes a journal or a live home.
- **No control / no wake.** The indicator does not send, schedule, change
  availability or route, or wake anyone. It is painted when the board runs and
  stored in the state file; nothing polls it beyond the normal 1 s board reload.
- **What the tests prove:** fence refusals with a byte-untouched `DSH_HOME`
  sentinel, a `.dsh/sessions` path and (Windows) `C:\Linhome` / `C:\Linhome\home`
  probes; `--metrics` and `--live` refusals; copied-home read-only journal
  (bytes unchanged); `self show` read-only; malformed state never rewritten.

---

## 7. What is not covered

- **No clinical or mental-health meaning.** Not validated, not diagnostic, no
  clinical thresholds, no "risk" score, no advice. `overloaded` is a word, not a
  diagnosis; `health` is about the model/backend path.
- **No history, trends, charts or analytics.** Only the current report/auto (one
  snapshot each). No rolling averages, no time series, no per-day summary, no
  alert threshold; no "temperature over the week".
- **No automatic self-report from the runner.** `lin chat`/`lin tui`/a runner do
  not write the report; Lin or the operator calls `lin board self set` (or a
  future hook does). Nothing derives `mood` or `note` automatically. The TUI
  shows the stored report/auto; it does **not** run `self auto` on a tick —
  refresh the suggestion explicitly with `lin board self auto` (optionally
  `--live`/`--metrics`).
- **Auto is heuristic and partial.** `errors` from the M20 view is the error
  signals visible in the snapshot (last turn error + compaction error: 0..2), not
  a historical total; pass `--metrics` for a real count. `compactions` is the
  snapshot count (a past successful compaction suggests `foggy`). `health` is
  never probed; `reachable` only comes from the input JSON. `queue` is unread
  Dima notes (not a real task queue) and `activeTasks` is 1 when `Сейчас:` is
  set; pass `--metrics` for real queue/task counts. There is no per-field
  timestamp: all report fields share `report.at`, all auto fields share
  `auto.at`; `AgeSeconds` is the oldest contributing age.
- **Staleness is only age.** A report older than 2h is marked; a report newer
  than 2h is not declared true. Undated = stale (`время неизвестно`). A stale
  report still outranks a fresh auto (per-field precedence); the mixed label
  shows both ages so the reader can judge. `self auto` clears a previous auto
  when no metrics exist; it does not auto-expire an old report.
- **Issue fallback nuance.** A report that omits `issue` lets an auto issue show
  (the field is per-field precedence). To suppress an auto issue, set a report
  issue or clear/refresh the auto suggestion. There is no separate "no issue"
  flag.
- **No multi-user, encryption, auth, locking or replication.** Same local
  TTY/file trust as M19/M20; plaintext; last-write-wins; no per-writer identity
  or signature (any writer can forge a report or auto); no sync across machines,
  no M15/M17 replication; no M21 adapters at M22 (M21 is merged in on
  `lin/m23-integration` — see [`M23-INTEGRATION.md`](M23-INTEGRATION.md)).
- **No live-home read.** The fence refuses `C:\Linhome` and `DSH_HOME`; to
  inspect real data, stage/copy a home and use `--live`, or prepare a metrics
  JSON. The fence is lexical (no symlink/8.3 resolution).
- **No notifications/wake/control.** No message to Dima, no schedule, no
  "if issue then …" behavior, no change to availability/brain/task/runner.
- **Smaller gaps:** no `self set` from a file/stdin (flags only); no `self auto`
  stdin; no mood auto; no clinical-style scale; no `self list`/history; no
  `status --self` short mode; no standalone `scripts/state-from-prepare` helper
  (kept out to keep scope tight — the `--metrics` JSON is the input contract);
  no TUI key to open/edit the report (CLI only, like task/worklog/context);
  M21 adapters are not in the M22 branch (they are on `lin/m23-integration` —
  see [`M23-INTEGRATION.md`](M23-INTEGRATION.md)).

---

## 8. Evidence and verification

All commands were run from `tools\lin` in the M22 worktree; no provider call, no
external network and no live home were touched. The full suite's pre-existing
tests use their own loopback mock endpoints and temp dirs only; the M22 tests
use `t.TempDir()` states/metrics/homes and synthetic v4 journals only.

| Check | Result |
|---|---|
| `gofmt -l .` | clean (no output) |
| `go vet ./...` | clean |
| `go test ./internal/board -count=1` | `ok`; **90.8% statement coverage**; 93 top-level test functions (M20's 74 + 12 self unit + 6 self render + 1 self model; the M22 draft said 96 by also counting three lowercase helpers) |
| `go test ./cmd/lin -run TestBoard -count=1` | `ok`; 13 top-level test functions (M20's 10 + 3 self CLI) |
| `go test ./internal/board -run TestRenderGolden -count=1` | `ok`; 7 goldens: the 6 M19 frames + `live_120x24.txt` changed only in `lin 0.17.0` and the `Лин: состояние не сообщалось` line (non-error frames); new `self_120x24.txt` passes. On `lin/m23-integration` the same eight frames carry `lin 0.18.0` with no layout change |
| `go test ./... -count=1` | **all packages `ok`** (last run: cmd/lin 90.0 s, board 4.4 s, chat 21.5 s, node 19.0 s, journal 18.8 s, worker 17.0 s, local 15.9 s, memory 8.7 s, doctor 5.9 s, tui 2.7 s, tools 1.6 s, gateway 1.0 s; `cmd/linmock`, `cmd/linworkermock`, `mockllm`, `testfixture` have no test files) |
| Manual CLI demo (`%TEMP%\lin-m22-demo`, state + metrics files only) | `self auto`, `self set`, `self show`, `status`, `--json`, stale `--metrics` all matched the state; no live path touched |

Test inventory (offline; temp dirs and synthetic v4 fixtures only):

- `internal/board/self_test.go` (12): old M19/M20 state loads with no self data
  and resaves without a `self` key; report+auto+basis JSON roundtrip (schema 1,
  no leftovers); hand-edited normalization (case, whitespace, newlines, offsets,
  sources, unknown fields, empty self/report/auto → absent); 25 malformed-self
  data-error cases (all fields, sources, bases; file never rewritten); set/clear
  full-replace, newline handling, usage errors, auto preserved, no-op clears;
  31 auto-derivation cases (context/compactions/errors/active/queue/tasks/
  reachable/explicit health/lastError/clipping); 8 precedence cases; staleness
  matrix (fresh/exact threshold/past/undated/future/mixed) and exact line/issue
  formatting; show/status projection and JSON keys; summary/basis formatting with
  control-byte quoting; state+live+input metrics merge (compaction/turn errors,
  missing journal, overrides, observation time); metrics parse (valid, BOM,
  unknown field, 16 invalid cases, missing file).
- `internal/board/render_test.go` additions (6): golden `self_120x24.txt` with
  header order; unreported line position and no self line on the error screen;
  report-over-auto precedence, issue override, auto issue fallback; stale auto
  with unknown fields; NO_COLOR vs colored output with identical text; untrusted
  CSI/OSC-52/OSC-8/bidi + long text sanitization; frame-shape invariants across
  6 widths × 4 heights × composer on/off for the self fixture.
- `internal/board/model_test.go` addition (1): self line + highlighted issue in
  the real model view; state-file update reflected on the next tick (fresh full
  report, stale marker and issue gone).
- `cmd/lin/board_test.go` additions (3): help/usage errors/read-only missing
  state, set/show/status/`--json`/staleness/full-replace/multiline/clear/no-op/
  `clear --all`/malformed state; auto from state metrics, no-metrics unknown +
  clearing a stored auto, `--metrics` overrides/stale/errors, `--live` +
  `--metrics`, `--live` copied home, missing journal, no state creation; fences
  (sentinel, live home/sessions, `.dsh/sessions`, Windows `C:\Linhome` probes,
  `--metrics`), copied-home read-only journal, `self show` read-only, allowed
  metrics file.

Manual demo excerpt (host clock 2026-12-17 ~11:16 MSK; temp state/metrics only):

```text
$ lin board self auto --state <state>
auto-clarity:            foggy
auto-load:               62%
auto-health:             unknown
auto-issue:              <none>
auto-at:                 2026-12-17T08:16:52Z
auto-source:             state
auto-basis:              contextPercent=62 queue=1 activeTasks=1 source=state at=2026-12-17T08:16:52Z
self:                    Лин: ясность ●●●○ · нагрузка 62% · самочувствие — · авто только что
issue:                   <none>
source:                  авто
$ lin board self set --clarity strained --health degraded --mood tired `
    --issue "lost a fact" --note "не могу вспомнить, о чём договорились" --state <state>
self:                    Лин: ясность ●●○○ · нагрузка 62% · самочувствие degraded · настроение tired · самоотчёт только что + авто только что · не могу вспомнить, о чём договорились
issue:                   lost a fact
report:                  clarity=strained health=degraded mood=tired issue="lost a fact" note="не могу вспомнить, о чём договорились" at=2026-12-17T08:16:52Z
source:                  самоотчёт + авто
$ lin board status --state <state>
...
self:                    Лин: ясность ●●○○ · нагрузка 62% · самочувствие degraded · настроение tired · самоотчёт только что + авто только что · не могу вспомнить, о чём договорились
self-source:             самоотчёт только что + авто только что
self-issue:              lost a fact
...
$ lin board self auto --metrics metrics.json --state <state2>   # metrics at = now-3h
auto-clarity:            strained
auto-load:               65%
auto-health:             degraded
auto-issue:              tool denied
auto-at:                 2026-12-17T05:16:53Z
auto-source:             prepare
auto-basis:              contextPercent=65 compactions=2 compactionActive=false errors=1 queue=3 activeTasks=1 reachable=true health=degraded lastError="tool denied" source=prepare at=2026-12-17T05:16:53Z
self:                    Лин: ясность ●●○○ · нагрузка 65% · самочувствие degraded · авто 3 ч назад (устарел)
issue:                   tool denied
source:                  авто
```

`self show --json` (same demo, abbreviated):

```json
{"statePath":"...board-state.json","stateExists":true,
 "effective":{"clarity":"strained","health":"degraded","mood":"tired",
  "load":62,"issue":"lost a fact","note":"не могу вспомнить, о чём договорились",
  "source":"mixed","reportAt":"2026-12-17T08:16:52Z","autoAt":"2026-12-17T08:16:52Z"},
 "line":"Лин: ясность ●●○○ · нагрузка 62% · самочувствие degraded · настроение tired · самоотчёт только что + авто только что · не могу вспомнить, о чём договорились",
 "issue":"lost a fact","source":"mixed","sourceLabel":"самоотчёт только что + авто только что",
 "ageSeconds":0,"stale":false,
 "report":{"clarity":"strained","health":"degraded","mood":"tired","issue":"lost a fact",
  "note":"не могу вспомнить, о чём договорились","at":"2026-12-17T08:16:52Z","source":"self"},
 "auto":{"clarity":"foggy","load":62,"at":"2026-12-17T08:16:52Z","source":"auto",
  "basis":{"contextPercent":62,"queue":1,"activeTasks":1,"source":"state","at":"2026-12-17T08:16:52Z"}},
 "note":"не могу вспомнить, о чём договорились"}
```

---

## 9. Files

| Path | Status |
|---|---|
| `tools/lin/internal/board/self.go` | new — self schema/types, normalize/validate, mutators, metrics merge/derive/parse, effective resolution, staleness/source/line/summaries, `SelfShow` |
| `tools/lin/internal/board/self_test.go` | new — 12 self unit test functions |
| `tools/lin/internal/board/testdata/self_120x24.txt` | new — M22 golden frame |
| `tools/lin/internal/board/state.go` | modified — optional `Self *SelfState` field, `normalizeSelf`, `validateSelf` |
| `tools/lin/internal/board/format.go` | modified — `Status` self fields (`Self`, `SelfEffective`, `SelfText`, `SelfIssue`, `SelfSourceLabel`, `SelfStale`) |
| `tools/lin/internal/board/render.go` | modified — `selfHeaderLines`, `selfSeverity`, header insertion |
| `tools/lin/internal/board/styles.go` | modified — optional self severity/issue styles |
| `tools/lin/internal/board/{render,model}_test.go` | modified — 6 render + 1 model self tests; version 0.17.0; truncation expectation for the extra header row |
| `tools/lin/cmd/lin/board.go` | modified — `self set|show|auto|clear`, help, metrics fence, status self fields |
| `tools/lin/cmd/lin/board_test.go` | modified — 3 self CLI test functions; version 0.17.0; help assertions |
| `tools/lin/cmd/lin/main.go` | modified — root usage M22 + `self` in the board command list |
| `tools/lin/internal/journal/util.go` | modified — version 0.17.0 + M22 note |
| `tools/lin/cmd/lin/doctor_test.go`, `worker_cli_test.go` | modified — version assertion 0.17.0 |
| `tools/lin/internal/board/testdata/*.txt` | modified — seven existing goldens: `lin 0.17.0` (+ `Лин: состояние не сообщалось` on the non-error frames) |
| `tools/lin/README.md` | M22 intro, bullet, commands, § M22, tests, "not implemented" note, package layout |
| `docs/M19-BOARD.md`, `docs/M20-BOARD-LIVE.md` | M22 companion notes; M19/M20 contracts remain |
| `docs/M22-STATE-INDICATOR.md` | this document |

---

## 10. Next steps (not in M22)

1. **Runner-side self-report hook.** Let `lin tui`/the runner write a report at
   turn/step boundaries when the model/user asks (or emit a "state" row), so
   `self set` is not manual; keep it explicit (no hidden auto-reporting) and
   keep auto derived only from local metrics.
2. **Refresh auto on the board tick / from live mode.** The TUI already has the
   M20 live snapshot; it could compute a *display-only* auto suggestion (never
   written) alongside the stored one, with the same rules. Keep `self auto` for
   the durable suggestion and the `basis`.
3. **Richer local metrics.** A real error count (all `turn/end` error rows +
   compaction errors), a real task queue/active-task source if the runner records
   one, compactions recency, and per-field timestamps if partial reports become
   common.
4. **A prepare helper.** Optional `scripts/state-from-prepare` (or a small Go
   command) that reads a staged home/metrics summary and writes the `--metrics`
   JSON; kept out of M22 to keep the input contract small.
5. **History/trend without a DB.** If Dima wants "how has Lin been?", keep the
   evidence in the board state as a bounded ring (e.g. last N reports) or a
   separate append-only note; do not add a database just for this. Keep it
   honest (source/time on every sample).
6. **Ethics/wording review with Dima.** Validate the field vocabulary and the
   "not medicine / not manipulation" framing against how Dima actually wants to
   read it; keep the line friendly and short; consider a `Dima` ask-note
   pattern ("если видишь `!`, можешь спросить, что случилось").
7. **Merge M21 when ready — done in M23.** M21 (`lin/m21-adapters`) and M22 both
   bumped the version from different bases (M21 `0.15.0` from M18; M22 `0.17.0`
   from M20). Branch `lin/m23-integration` merges the two at unified tool
   version `0.18.0`, reconciles the shared `board`/state tests and all eight
   goldens (only the identity line changes to `lin 0.18.0`), keeps M22's
   additive `self` block (schema 1) unchanged, and keeps M21's fences and
   operator gates; see [`M23-INTEGRATION.md`](M23-INTEGRATION.md).
