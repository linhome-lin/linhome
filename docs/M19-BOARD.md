# M19 — the minimal line board (`lin board`)

Status: implemented, offline-verified. Branch `lin/m19-board` (worktree
`D:\Lin_projects\worktrees\lin-m19-board`), base `lin/m18-worker` (`c980c28a`), tool version
`0.15.0`, 2026-12-15. **Nothing here is deployed; the live server remains the only bearer of the
line.** The main clone was not switched to this branch and nothing was pushed.

**M23 integration (2026-12-18).** The board line (M19 + M20 + M22) is merged with the M21
adapter factory on `lin/m23-integration` at tool version `0.18.0`; the M19 state/notes/board
contract, `schemaVersion` 1, snapshot-only default and live-home fences are unchanged. M21
(`lin adapters ...`) shares the binary but not the state file, and neither writes the other's
state or the live home. See [`M23-INTEGRATION.md`](M23-INTEGRATION.md).

**Safety record.** Every state file, home, sentinel and demo directory used by the M19 tests and
the manual run is a temp directory under `t.TempDir()` or `%TEMP%`; no file under
`C:\Linhome\home`, `C:\Linhome` or `C:\Users\DmSh\.dsh` was read or written by the board, and the
live DSH process and port 5363 were never signalled, bound or contacted. No network call was made
by the M19 tests or the manual run, no provider API was called and no credential was read: the
board code does not call any gateway, provider or credential code, and its only inputs are the
state file and terminal keystrokes. The live-home fence tests use a sentinel `DSH_HOME` and assert
the sentinel is byte-untouched. Nothing was pushed.

Companion: [`tools/lin/README.md`](../tools/lin/README.md) § M19, code under
[`tools/lin/internal/board/`](../tools/lin/internal/board/state.go),
[`tools/lin/cmd/lin/board.go`](../tools/lin/cmd/lin/board.go), golden frames under
`tools/lin/internal/board/testdata/` (e.g.
[`side_by_side_100x24.txt`](../tools/lin/internal/board/testdata/side_by_side_100x24.txt)).
M20 adds read-only live observation to this screen and status (`lin board --live`,
`lin board status --live`); see [`M20-BOARD-LIVE.md`](M20-BOARD-LIVE.md). This document
remains the snapshot-only board contract (the default without `--live`). M22 adds the optional
`"self"` block and the `Лин: …` / `! issue` header line ("Состояние Лина" — see
[`M22-STATE-INDICATOR.md`](M22-STATE-INDICATOR.md)); it is additive (`schemaVersion` stays 1),
the M19 state/notes/availability/task/worklog/context/brain contracts and keys are unchanged,
and the M19 golden frames carry `lin 0.17.0` at M22 and `lin 0.18.0` on the M23 integration, plus
the `Лин: состояние не сообщалось` line when no self data exists. The M19 snapshot-only screen and
CLI (without `self`) behave as described here. M21 adds the adapter factory (`lin adapters ...`)
on the same integrated branch without changing the board contract — see
[`M21-ADAPTER-FACTORY.md`](M21-ADAPTER-FACTORY.md) and
[`M23-INTEGRATION.md`](M23-INTEGRATION.md).
Related: [`docs/M7-TUI.md`](M7-TUI.md) (the sibling native terminal UI whose bubbletea/lipgloss
closure, terminal sanitization and width/editor helpers the board reuses),
[`docs/M18-WORKER.md`](M18-WORKER.md) (the home/worker boundary; the board uses no worker and no
process spawn).

---

## 0. Verdict for Dima

The ask: the minimal interface sketched for Dima — **one screen** with a status header and two
panes, no Electron, no WebView2, no browser, no database for this screen — where Dima can see
what Lin is doing and leave a note, and the home/agent can update its state from the CLI.

| Question from the sketch | Answer today |
|---|---|
| One screen with a status header and two panes? | **Yes.** `lin board` is a bubbletea v2 terminal program (same stack and style as `lin tui`): identity line, `brain:` line, availability line, a rule, and two bordered panes side by side at width >= 80 (stacked below 80), plus a footer. No port, no HTML, no WebView2, no browser, no Electron. |
| If the brain is rented, which provider/model and how much is left? | **`brain: remote · <provider>/<model> · balance: <remaining> <currency>`**, read from the state file's `brain` object (e.g. `brain: remote · deepseek/deepseek-flash · balance: 12.50 USD`). A remote brain with no recorded balance shows `balance: unknown`. There is **no paid balance API**: `lin board brain set --balance ...` writes the snapshot the home/agent supplies; the board makes no network call. |
| If the brain is local, say nothing about balance? | **Yes.** `brain: local · <model>` (or just `brain: local`); the balance field is not rendered at all, even if a hand-edited state file contains one, and `lin board brain set --mode local --balance ...` is a usage error. With no state file the header says `brain: unknown` (and no balance). |
| Availability as "Занят до 14:30 — …" or "Свободен"? | **Yes.** `Свободен` when free; `Занят до HH:MM — <note>` when busy until a future deadline (e.g. `Занят до 14:30 — Работаю. Можешь писать`); `Занят — <note>` when busy without a deadline. A busy state whose deadline has passed renders as `Свободен` (the header shows effective availability at the current time). A deadline on another local day shows the date: `Занят до 16.12 14:30 — <note>`. |
| Pane "Окно для тебя": messages/notes/tasks from Dima, may be written while busy, they wait? | **Yes.** `lin board note add` (or the TUI composer: `n` or `Enter`) appends a note; there is no busy check. Notes are stored oldest-first and shown newest-first with `●` unread / `○` read markers and an unread count in the pane title. "They wait" means they stay in the state file and on the board until Lin acknowledges them with `lin board note read <id>` or `--all`; there is no wake/push/schedule. |
| Pane "Окно для меня": what Lin is doing now, work log, context/compaction status, route, current task? | **Yes.** `Сейчас:` (task), `Маршрут:` (local/remote, provider/model), `Контекст:` (phase, percent, note — e.g. `working · 34% · 12k/32k`), and `Журнал работы:` (timestamped entries, newest first). All are updated by `lin board task set`, `worklog add`, `context set`, `brain set`; they are snapshots, not readings from a live runner. |
| Can the home/agent update it without the TUI? | **Yes.** `lin board status [--json]`, `note add|read`, `task set|clear`, `busy|free`, `worklog add`, `context set`, `brain set` read and write the same JSON file the TUI reads; the TUI re-reads it every second, so CLI updates appear live. |
| Is state a DB? | **No.** One JSON document, `board-state.json` (schemaVersion 1), written atomically (same-directory temp file + fsync + rename). No SQLite, no C SQLite, no WAL; the M5 living-memory database is not touched. |
| Read-only TUI? | **Rendering is read-only except for one write path:** Dima's note composer. The TUI never changes task/worklog/context/brain/availability; those are CLI writes. It never writes on quit. A malformed state file shows an error screen and is not overwritten. |
| Small key set? | **Yes.** `q` or `ctrl+c` quit (while not typing); `r` reload; `n` or `Enter` opens the one-line composer; `Enter` saves the note; `Esc` cancels; while typing, `ctrl+c` cancels the composer. There is no mouse, no paging, no modal help. |
| Is it safe with live homes? | The board refuses any `--state`/`--home`-derived path that overlaps a live home (`DSH_HOME`, `~/.dsh`, `C:\Linhome\home`, `C:\Linhome`) or a live journal path (exit 4) before reading, writing, or starting the TUI. It reads no journal, memory DB, key or credential. |
| Auth? | **None, by scope.** This is a local TTY screen over a local file. Anyone who can type at the TTY or write the state file can change what it shows; the state file is created 0600 on POSIX but there is no Windows ACL hardening, no lock and no authentication. |

**What M19 does not claim:** that the header reflects a live `lin tui`/runner route, context
pressure or compaction event (it does not — the home/agent must write those snapshots); that a
balance is fetched from a provider (it is not — there is no paid API call); that a Dima note wakes
Lin (it does not); that notes or state are private from other local users/processes; that two
concurrent writers cannot lose an update (last-write-wins); or that this is a browser/Electron
replacement beyond the one screen in the sketch.

---

## 1. What was added

| Surface | M19 addition |
|---|---|
| TUI | `lin board [--state <file>\|--home <dir>]` — bubbletea v2 screen: status header (identity, brain route/provider/model/balance, availability), two panes ("Окно для тебя" notes, "Окно для меня" task/route/context/worklog), note composer, transient notice line, error screen, 1 s auto-reload. Side-by-side at width >= 80, stacked below. |
| State model | [`internal/board`](../tools/lin/internal/board/state.go): `State` schema v1, load/normalize/validate, atomic `Save`, mutators (`AddNote`, `MarkRead`, `SetTask`, `ClearTask`, `SetBusy`, `SetFree`, `AddWorklog`, `SetContext`, `SetBrain`), bounded lists/text, note-id generation, UTC canonical timestamps. |
| Formatting | Availability parsing/formatting (`ParseUntil`, `FormatAvailability`, `FormatUntil`, `FormatWhen`), brain/route/balance/context formatting (`FormatBrain`, `FormatRoute`, `FormatBalance`, `FormatContext`), status projection (`BuildStatus`). |
| CLI | [`cmd/lin/board.go`](../tools/lin/cmd/lin/board.go): `lin board status [--json]`, `note add|read`, `task set|clear`, `busy|free`, `worklog add`, `context set`, `brain set`; state path resolution (`--state` > `$LIN_BOARD_STATE` > `<home>/board-state.json`); live-home/live-journal fence; shared exit codes. |
| Tests | `internal/board`: state roundtrip/validation/bounds/mutators, availability parsing/formatting, brain/context/status formatting, six golden renders, frame-shape/sanitization/truncation/composer-window tests, key/composer/tick/error-recovery model tests, one real bubbletea program test. `cmd/lin`: CLI subcommands, path/env precedence, missing-state read-only, corrupt-state exit 3, live-home refusal exit 4. |
| Docs | This document; `tools/lin/README.md` § M19, intro, commands, deps note, "not implemented yet". |
| Version | `lin 0.15.0`. No v4 session-journal format change, no node event-log change, no new dependency, no database. |

---

## 2. The state model

### 2.1 File and schema

The state is one UTF-8 JSON document at `board-state.json` (or `--state <file>` /
`$LIN_BOARD_STATE`). `schemaVersion` is `1`; a missing/zero version is normalized to 1; any other
version is rejected with a data error (exit 3). Unknown JSON fields are ignored (forward-tolerant
within a schema version); malformed JSON, unknown enum values, invalid timestamps, out-of-range
percentages, duplicate note ids and empty note/worklog text are data errors. A malformed file is
never rewritten by a read, by the TUI, or by a refused write.

```json
{
  "schemaVersion": 1,
  "updatedAt": "2026-12-15T08:16:27Z",
  "brain": {
    "mode": "remote",
    "provider": "deepseek",
    "model": "deepseek-flash",
    "balance": { "remaining": 12.5, "currency": "USD" }
  },
  "availability": {
    "state": "busy",
    "until": "2026-12-15T11:30:00Z",
    "note": "Работаю. Можешь писать"
  },
  "notes": [
    {
      "id": "n-1",
      "from": "Dima",
      "text": "Не забудь про тесты.",
      "createdAt": "2026-12-15T08:16:27Z",
      "read": false
    }
  ],
  "task": "M19 board: минимальный интерфейс",
  "worklog": [
    { "at": "2026-12-15T08:16:27Z", "text": "Прочитал M7-TUI и M18-WORKER" },
    { "at": "2026-12-15T08:16:27Z", "text": "Пишу internal/board" }
  ],
  "context": {
    "phase": "working",
    "percent": 34,
    "note": "12k/32k",
    "updatedAt": "2026-12-15T08:16:27Z"
  }
}
```

### 2.2 Fields and semantics

| Field | Meaning |
|---|---|
| `schemaVersion` | `1`. Readers reject an unsupported version; writers write the current version. |
| `updatedAt` | UTC RFC3339 time of the last mutating command (absent on default/missing state). All timestamps in the file are canonicalized to UTC RFC3339 on load; other RFC3339 offsets are accepted and converted. |
| `brain.mode` | `local`, `remote`, or absent/`unknown`. Default is absent (`brain: unknown`). |
| `brain.provider`, `brain.model` | Display strings for the route. Remote: `provider/model`; local: the model (a literal `local` provider is not repeated, so `local · qwen2.5-7b`); unknown: `provider/model` if a stale route was recorded. |
| `brain.balance` | Only for `remote`: `remaining` (finite, non-negative number) and optional `currency` (e.g. `USD`). Rendered with two decimals: `12.50 USD`. A remote brain with no balance renders `balance: unknown`; a local/unknown brain never renders a balance, and `SetBrain` rejects a balance for them. |
| `availability.state` | `free` or `busy`; absent is normalized to `free`. |
| `availability.until` | Optional deadline. Stored as a UTC RFC3339 instant; a hand-edited bare `HH:MM` is accepted and resolves to the next local occurrence (today if still ahead, else tomorrow). A busy state whose instant is not after `now` renders as `Свободен`. |
| `availability.note` | Optional short reason after `—` in the header. It is single-lined and terminal-sanitized when rendered. |
| `notes[]` | Stored oldest-first, shown newest-first. `id` (`n-1`, `n-2`, …; missing ids are normalized deterministically on load), `from` (default `Dima`), `text`, `createdAt`, `read`. `read: false` means Lin has not acknowledged the note; `lin board note read` flips it. A note is accepted whether the line is busy or free. |
| `task` | Current task, shown as `Сейчас:` in "Окно для меня". Empty → `—`. |
| `worklog[]` | Stored oldest-first, shown newest-first as `HH:MM  text` (or `02.01 15:04` on another local day). |
| `context.phase` | Free-form short label for context/compaction status: `ok`, `working`, `compacting`, `compacted`, `high`, whatever the home/agent reports. |
| `context.percent` | Optional integer 0..100 (context pressure). |
| `context.note` | Optional free text, e.g. `12k/32k`. |
| `context.updatedAt` | UTC RFC3339 time of the last `context set`. |

### 2.3 Bounds and normalization

- Notes keep the latest **200**; worklog entries keep the latest **100**; adding past the bound
  drops the oldest. Note/worklog text caps at **4096 bytes**, task at **1024**, phase at **64**,
  note author at **64**, availability note at **512**, provider/model at **128**, currency at
  **16**; oversize input is a usage error rather than a silent truncation.
- Note ids are `n-<highest numeric suffix + 1>`; pruning never reuses an id. Missing ids in a
  hand-edited file are assigned deterministically on load; duplicate ids are a data error.
- `from`/`mode`/`availability.state` are trimmed and lowercased where appropriate; timestamps are
  canonicalized to UTC RFC3339; text fields are trimmed.
- Rendered deadlines and timestamps use the local timezone (`time.Local`); `--until` accepts
  `HH:MM` (the next local occurrence: today if still ahead, else tomorrow) or an RFC3339 instant,
  and an explicit past RFC3339 instant is rejected by `lin board busy` as not in the future (while
  a stored busy state whose deadline later passes simply renders free).

### 2.4 Writes are atomic and local

`Save` encodes the whole document, creates a temp file in the state directory
(`.board-state-*.tmp`), writes, `fsync`s, closes, sets mode 0600 (POSIX; best effort on Windows),
and renames it over the target; a failure removes the temp file and leaves the old state intact.
A reader therefore opens either the old or the new document: the temp file always has a different
name and is complete before the rename (POSIX rename is atomic; on Windows the complete temp file
replaces the target via a rename that Go does not document as atomic, but no partially written
file ever carries the target name). The parent directory is created when missing. There is no
directory fsync, no lock and no transaction across processes: two concurrent writers are
**last-write-wins**. The TUI's note submit re-reads the
state immediately before appending, so a concurrent CLI update between ticks is not clobbered
unless it lands in the same read-modify-write window.

The board has no database, opens no SQLite file, reads no memory store, journal, key,
credential, DSH profile or session, and makes no network or provider call. It imports no SQLite
driver and adds no CGO: the M19 scope keeps the board state in JSON, and the module's CGO-free
`modernc.org/sqlite` surface remains the M5 living-memory store (a separate feature the board
never touches).

### 2.5 State path and live-home fence

| Priority | Source |
|---|---|
| 1 | `--state <file>` |
| 2 | `$LIN_BOARD_STATE` |
| 3 | `<home>/board-state.json`, where home is `--home <dir>`, else `$LIN_HOME`, else `<cwd>/.lin-home` |

The resolved path is made absolute and refused (exit 4, "refusing state path ... overlaps the live
home ...") when it overlaps `DSH_HOME`, `~/.dsh`, `C:\Linhome\home` or `C:\Linhome` (the same
`local.LiveHomes()` fence the local runtime and worker use), or is a live journal path
(`.dsh/sessions`, `<DSH_HOME>/sessions`). The fence runs before any read, write, or terminal
handover, and only the resolved state path is checked: an explicit `--state` elsewhere means a
live `--home` is never consulted, while a `--home`-derived state path under a live home is
refused. The state file may live inside an isolated workshop home (e.g.
`D:\lin-workshop\home\board-state.json`).

---

## 3. CLI

```text
lin board [state flags]                              open the TUI
lin board status [--json] [state flags]              print state + computed header text
lin board note add <text...> [--from <name>]         add an unread note from Dima
lin board note read <id> | --all                     mark note(s) read by Lin
lin board task set <text...> | task clear            set/clear "Сейчас:"
lin board busy [--until <when>] [--note <text>]      set availability "Занят ..."
lin board free                                       set availability "Свободен"
lin board worklog add <text...>                      append to "Журнал работы"
lin board context set --phase <p> [--percent <n>] [--note <text>]   context/compaction status
lin board brain set --mode local|remote|unknown [--provider <id>] [--model <id>]
                  [--balance <n> [--currency <code>]]                route/account snapshot
lin board help | --help
```

Examples:

```powershell
lin board --state D:\lin-workshop\home\board-state.json
lin board brain set --mode remote --provider deepseek --model deepseek-flash `
  --balance 12.50 --currency USD --state <state>
lin board busy --until 14:30 --note "Работаю. Можешь писать" --state <state>
lin board note add "Не забудь про тесты." --state <state>
lin board task set "M19 board" --state <state>
lin board worklog add "Пишу internal/board" --state <state>
lin board context set --phase working --percent 34 --note "12k/32k" --state <state>
lin board status --state <state>
lin board note read --all --state <state>
```

- `note read <id>` fails (exit 2) for an unknown id; re-reading an already read note is a
  successful no-op (`marked-read: 0`) that does not rewrite the file. `--all` with nothing unread
  is also a no-op. `--all` and an id together are a usage error.
- `task set`, `note add`, `worklog add` join their positional words with single spaces; use `--`
  before text that starts with `-`.
- `context set` is a full replace: a missing `--percent` or `--note` clears that field.
- `brain set` is a full replace: switching to `local`/`unknown` drops any previous balance;
  `--balance` is rejected for non-remote modes; `--currency` requires `--balance`.
- `busy` without `--until` is busy with no end time; `free` clears the note and deadline.
- Human output uses the existing `printField` columns; `status --json` emits the raw state plus
  computed text: `statePath`, `stateExists`, `schemaVersion`, `updatedAt`, `brain`, `brainText`,
  `availability`, `availabilityText`, `task`, `context`, `contextText`, `notes`, `unread`,
  `worklog`. `--json` is read-only (`status`).

Exit codes follow the shared contract: `0` ok; `1` runtime failure (I/O, TUI error); `2`
usage/invalid input (bad flags/values, unknown note id, missing text, past `--until`); `3` state
data error (malformed JSON, unsupported schema, invalid enum/timestamp/percent/duplicate id); `4`
safety refusal (live home/journal fence). Unknown `lin board <command>` and unknown options are
usage errors; `lin board <word>` that is not a command prints the board help.

---

## 4. The screen

A rendered frame at 100x24 (plain text, fixed clock and location; pinned by
`TestRenderGoldenSideBySide` in [`internal/board/testdata/side_by_side_100x24.txt`](../tools/lin/internal/board/testdata/side_by_side_100x24.txt)):

```text
 lin 0.15.0  ·  board
 brain: remote · deepseek/deepseek-flash · balance: 12.50 USD
 Занят до 14:30 — Работаю. Можешь писать
────────────────────────────────────────────────────────────────────────────────────────────────────
┌─ Окно для тебя · непрочитано: 1 ───────────────┐ ┌─ Окно для меня ───────────────────────────────┐
│ ● 11:20  Dima                                  │ │ Сейчас: M19 board: минимальный интерфейс      │
│   Не забудь про тесты.                         │ │ Маршрут: remote · deepseek/deepseek-flash     │
│ ○ 10:05  Dima                                  │ │ Контекст: working · 34% · 12k/32k             │
│   Сделай board.                                │ │ Журнал работы:                                │
│                                                │ │ 11:20  Пишу internal/board                    │
│                                                │ │ 10:50  Прочитал M7-TUI и M18-WORKER           │
│                                                │ │                                               │
│                                                │ │                                               │
│                                                │ │                                               │
│                                                │ │                                               │
│                                                │ │                                               │
│                                                │ │                                               │
│                                                │ │                                               │
│                                                │ │                                               │
│                                                │ │                                               │
│                                                │ │                                               │
│                                                │ │                                               │
└────────────────────────────────────────────────┘ └───────────────────────────────────────────────┘
 state: board-state.json  ·  r обновить  ·  n/enter заметка  ·  q выход
```

More golden frames live beside it in `internal/board/testdata/`: `stacked_60x24.txt` (stacked
layout at 60 columns; [file](../tools/lin/internal/board/testdata/stacked_60x24.txt)),
`local_free_80x18.txt` (local brain, free, no balance; [file](../tools/lin/internal/board/testdata/local_free_80x18.txt)),
`missing_100x20.txt` (no state file: `brain: unknown`, `Свободен`, `пока пусто`,
`state: board-state.json (не создан)`), `error_80x14.txt` (state error screen), and
`composer_100x24.txt` (note composer open; [file](../tools/lin/internal/board/testdata/composer_100x24.txt)).

Layout rules:

- **Header.** Identity ` lin <version>  ·  board`; the `brain:` segment breaks before a segment
  that does not fit (so a narrow terminal puts `balance: 12.50 USD` on an indented continuation
  line instead of splitting the amount); availability is word-wrapped (both header values cap at
  two lines with `…` when longer). A local brain shows `brain: local · <model>` with no balance;
  missing state shows `brain: unknown` / `Свободен`.
- **Panes.** Width >= 80: "Окно для тебя" left, "Окно для меня" right, one-column gap, equal
  boxes (left 50/right 49 at width 100). Width < 80: stacked (notes on top). When the terminal is
  too narrow, the footer first drops the `enter` alias, then the state name, so the keys are
  never cut off. Frames are always exactly `Height` lines (clamped to at least 40x14) and no line
  exceeds `Width` cells; every state string is terminal-sanitized before it reaches the screen.
- **Notes.** Newest first (later-appended first on equal timestamps; notes with no timestamp
  last). `●` unread / `○` read; unread count in the title only when > 0. Note text wraps under
  the header. If the pane is too short: whole notes are dropped and the last row says
  `… ещё: N`; if even the newest note is taller than the pane, its prefix is shown and cut with
  `…`. A read note is dimmed.
- **"Окно для меня".** `Сейчас:` task, `Маршрут:` route, `Контекст:` phase/percent/note, then
  `Журнал работы:` with entries newest-first (`HH:MM  text`, continuation aligned). Empty
  task/context render `—`; empty panes render `пока пусто`. When the pane is short the bottom is
  cut with a `…` row; task/route/context stay at the top.
- **Composer.** `n` or `Enter` opens `заметка > ` with a block cursor `▌`; typing/paste edits one
  line (pasted newlines become spaces, ANSI/OSC controls stripped); the visible window scrolls
  left so the cursor stays on screen; `Enter` saves, `Esc` cancels, `ctrl+c` cancels the composer
  (not the program). An empty submit shows `заметка пустая`; an oversize note keeps the draft and
  shows the limit error; a load error switches to the error screen. After a successful save the
  footer shows `заметка добавлена: n-N` for six seconds (the tick clears it), and the pane/title
  update immediately.
- **Footer.** Normal: `state: <name>[ (не создан)]  ·  r обновить  ·  n/enter заметка  ·  q выход`
  (or the shorter variants on a narrow terminal). Composer: `enter сохранить  ·  esc отмена`.
  Notice: the sanitized notice replaces the hints. Error screen: `r повторить  ·  q выход`.
- **Refresh and clock.** A one-second tick advances the clock (so an expired `Занят до` becomes
  `Свободен` without a keypress) and re-reads the state file (so `lin board task set ...` appears
  within a second). `r` reloads immediately and clears the notice. Ticks keep re-reading the
  file, so once a corrupt state is fixed the normal screen returns on the next tick or `r`.
- **Error screen.** A malformed or unsupported state file replaces the panes with
  `состояние: ошибка`, the sanitized error text, and the retry/quit hints; keys other than `r`,
  `q`, `ctrl+c` are ignored; a composer that was open is cancelled and the corrupt file is left
  untouched. Once the file is fixed, the next tick or `r` returns to the normal screen.
- **Colors/sanitization.** `NO_COLOR` (or `NoColor` in `RenderOptions`) renders plain text; the
  palette matches the M7 TUI (accent `#7aa2f7`, green `#9ece6a`, yellow `#e0af68`, red `#f7768e`,
  cyan `#7dcfff`). All state strings pass the M7 `SanitizeTerminal`/`SanitizeTerminalLine` filter:
  whole CSI/OSC/DCS sequences (including OSC 52 clipboard writes) are dropped, C0/C1 controls and
  bidi overrides stripped, CRLF/tab normalized. State text is bounded and never interpreted or
  executed.

Keys: `q` or `ctrl+c` quit (normal mode; while composing, `q` types and `ctrl+c` cancels the
composer); `r` reload; `n` or `Enter` open the composer; `Enter` saves; `Esc` cancels; while
composing: `Backspace`/`Delete`/`Left`/`Right`/`Home`/`End`, `ctrl+a`/`ctrl+e`/`ctrl+u`/`ctrl+k`/
`ctrl+w`, and bracketed paste (never submits).

---

## 5. What is not covered

- **No live session/route wiring.** The header and "Окно для меня" render the state file's
  snapshot; they do not observe `lin tui`/`lin chat`/a runner, read a journal, or derive route,
  task, context pressure or compaction phase automatically. The home/agent must call
  `lin board ...` (or a future wiring layer must) to update them. `lin board` starts no gateway,
  no local runtime and no session. **M20 update:** `lin board --live` and
  `lin board status --live` now add a read-only observation of one v4 session journal (route,
  title, activity, turn/step/status, latest tool, context pressure and compaction phase) — see
  [`M20-BOARD-LIVE.md`](M20-BOARD-LIVE.md). The runner still does not write the board state, the
  composer still writes only the state file, and there is still no control path or paid balance
  API; without `--live` this M19 snapshot-only behavior is unchanged.
- **No paid balance API.** The board makes no network call. `--balance` is whatever number the
  home/agent records; there is no account/balance endpoint, no currency conversion, no refresh
  from provider metadata. "unknown" means exactly that.
- **No authentication.** Local TTY only: any local user/process that can write the state file or
  type at the terminal can change what the board shows (there is no login, token, per-user
  identity or signature). File mode 0600 is set on creation but is best-effort on Windows; notes
  are stored in plaintext.
- **No multi-writer transactions or locking.** Atomic rename prevents torn reads; concurrent
  writers are last-write-wins. The TUI re-reads before adding a note, but two simultaneous
  read-modify-write writers can still lose one update. There is no file lock, no queue and no
  conflict detection.
- **No mouse, paging, or scrolling.** Notes and worklog are capped by what fits; long lists are
  truncated with `…` / `… ещё: N`; `lin board status --json` or the file has the full list. There
  is no help overlay, no modal picker, no image/Markdown rendering.
- **No notifications / wake / schedule.** A Dima note "waits" in the state file and on the board;
  it does not wake Lin, open a session, emit an event, or send anything. `lin board` is not a
  daemon; when it is not running nothing is polled.
- **No database / SQLite.** Per the M19 scope the board state is JSON, not a DB; the board does
  not use C SQLite (or the M5 modernc SQLite store) at all. The living-memory `/memory board`
  (`session_boards`) is a different feature and is not read or written here.
- **No live-home bridge.** A state path inside a live home is refused rather than read
  read-only; if a future board must display live-home data, it needs an explicit read-only design
  and fence decision. The fence is lexical on the resolved absolute path (it does not resolve
  symlinks or Windows 8.3 short names), so it stops the board from being *pointed* at a live home
  by path; it is not a defense against a local user deliberately creating a symlink.
- **Smaller gaps:** no `--json` for mutating commands, no note edit/delete or note/worklog
  clear, no `task get`, no relative-date or timezone flag (uses `time.Local`), no versioned
  migration beyond rejecting unknown `schemaVersion`, no config file, no cross-machine
  replication, and no integration with M15/M17/M18. **M22 update:** the optional `self` object
  (explicit self-report + auto suggestion, `lin board self set|show|auto|clear`) and the
  `Лин: …` header line + highlighted `! issue` were added on top without a schema-version bump;
  auto metrics read local state or the M20 journal view (`--live` on a copied/staged home) and
  never a live home. Everything in this M19 §5 list about auth, locking, plaintext, fencing and
  no notifications still applies to the M22 indicator; see
  [`M22-STATE-INDICATOR.md`](M22-STATE-INDICATOR.md) §6–§7.

---

## 6. Evidence and verification

All commands were run from `tools\lin` in the M19 worktree with `NO_COLOR=1`; no provider call,
no external network and no live home were touched (the full suite's pre-existing tests use their
own loopback mock endpoints and temp dirs only).

| Check | Result |
|---|---|
| `gofmt -l .` (new/changed files) | clean (no output) |
| `go vet ./...` | clean |
| `go test ./internal/board -count=1` | `ok`; **85.7% statement coverage**; 47 test functions (16 state, 18 render, 13 model) |
| `go test ./cmd/lin -run TestBoard -count=1` | `ok`; 6 test functions |
| `go test ./internal/tui ./internal/journal -count=1` | `ok` (M7 helpers and v4 journal unchanged; version bump covered) |
| `go test ./... -count=1` | **all packages `ok`** (final run: cmd/lin 76.4 s, chat 21.2 s, node 18.8 s, journal 18.3 s, worker 16.5 s, local 15.5 s, memory 8.0 s, doctor 5.8 s, tui 2.5 s, board 1.6 s, gateway 1.1 s, tools 1.6 s; cmd/linmock, cmd/linworkermock, mockllm, testfixture have no test files) |
| Manual CLI demo (`%TEMP%\lin-m19-demo`, state file only) | all subcommands worked; `status`/`--json` matched the state; no live path touched |

Test inventory (offline; temp dirs only):

- `internal/board/state_test.go` (16 functions): JSON roundtrip (schema, fields, no temp
  leftovers, overwrite), missing-file default, hand-edited normalization (schema 0→1, case,
  offsets, missing ids/authors), 18 malformed-state cases (all data errors naming the file and
  never rewritten), save/load path errors, note add/prune/ids, mark-read/idempotence, task and
  worklog bounds, context bounds/replace, brain rules (local rejects balance, unknown, negative,
  NaN), `ParseUntil` (9 clock/instant cases + 9 rejected), availability formatting
  (11 cases + passed-bare-clock), when/until formatting, brain/route table (12 cases), context
  table, status projection.
- `internal/board/render_test.go` (18 functions): six golden frames (100x24 side-by-side, 60x24
  stacked, 80x18 local/free, 100x20 missing state, 80x14 error screen, 100x24 composer), 79/80
  breakpoint, local-never-balance, remote unknown/zero balance, expired/indefinite availability,
  notes newest-first/unread markers, untrusted-text sanitization (CSI/OSC 52/hyperlink/bidi),
  note/worklog truncation and oversize-first-note cut, composer window/cursor, notices,
  width/height invariants across 6 widths x 4 heights x composer on/off, plain `NoColor`.
- `internal/board/model_test.go` (13 functions): q/ctrl+c/Interrupt quit, Enter+n composer, Esc,
  ctrl+c-in-composer cancel, reload key and tick, note submit + saved state + mark-read reload,
  empty/oversize submit, corrupt-state submit → error screen → recovery (both `r` and a tick),
  paste sanitization and never-submit, availability expiry on tick, notice expiry, error-screen
  ignored keys, program chrome, and `TestProgramComposerAndQuit` (real bubbletea program with a
  scripted input pipe: `n`, text, Enter, durable note, `q`; final frame and state asserted).
- `cmd/lin/board_test.go` (6 functions): root help/version, board help and usage errors, missing
  state is read-only, every subcommand end-to-end (brain/busy/note/task/worklog/context/free/
  `--until HH:MM`/local brain/remote unknown/unknown), corrupt state exit 3 and never rewritten,
  state-path precedence (`--state` > `$LIN_BOARD_STATE` > `--home` > `$LIN_HOME` > cwd/.lin-home),
  live-home/live-journal refusals exit 4 with a byte-untouched sentinel, and TUI-start help/args.

Golden frames are regenerated only deliberately:
`UPDATE_GOLDENS=1 go test ./internal/board -run TestRenderGolden` (diff review required). The
manual demo built `lin.exe` into `%TEMP%\lin-m19-demo` and ran the subcommand sequence; the state
file was the only file written there.

Manual CLI excerpt (host clock 2026-12-15 ~11:16 MSK; state path `%TEMP%\lin-m19-demo\board-state.json`):

```text
$ lin board brain set --mode remote --provider deepseek --model deepseek-flash --balance 12.50 --currency USD --state <state>
brain:                   remote · deepseek/deepseek-flash · balance: 12.50 USD
$ lin board busy --until 14:30 --note "Работаю. Можешь писать" --state <state>
availability:            Занят до 14:30 — Работаю. Можешь писать
until:                   2026-12-15T11:30:00Z
$ lin board note add "Не забудь про тесты." --state <state>
note:                    n-1
from:                    Dima
unread:                  1
$ lin board status --state <state>
lin board status
state:                   %TEMP%\lin-m19-demo\board-state.json
exists:                  yes
schema:                  1
updated:                 2026-12-15T08:16:27Z
brain:                   remote · deepseek/deepseek-flash · balance: 12.50 USD
availability:            Занят до 14:30 — Работаю. Можешь писать
task:                    M19 board: минимальный интерфейс
context:                 working · 34% · 12k/32k
notes:                   1 (1 unread: n-1)
worklog:                 2 entries
```

---

## 7. Files

| Path | Status |
|---|---|
| `tools/lin/internal/board/state.go` | new — schema, load/normalize/validate, atomic save, mutators, `ParseUntil`, bounds |
| `tools/lin/internal/board/format.go` | new — brain/route/balance/context/availability/when formatting and `Status` |
| `tools/lin/internal/board/render.go` | new — pure frame renderer (header, panes, composer, footer, error screen) |
| `tools/lin/internal/board/styles.go` | new — lipgloss palette matching the M7 TUI |
| `tools/lin/internal/board/model.go` | new — bubbletea model (keys, composer, tick, reload, error screen) |
| `tools/lin/internal/board/{state,render,model}_test.go` | new — 47 test functions |
| `tools/lin/internal/board/testdata/*.txt` | new — six golden frames |
| `tools/lin/cmd/lin/board.go` | new — `lin board` CLI family, path resolution, fence |
| `tools/lin/cmd/lin/board_test.go` | new — 6 CLI test functions |
| `tools/lin/cmd/lin/main.go` | dispatch `board`, root usage |
| `tools/lin/internal/tui/export.go` | new — exported wrappers for the M7 sanitizer/width helpers reused by the board |
| `tools/lin/internal/journal/util.go` | version 0.15.0 |
| `tools/lin/cmd/lin/doctor_test.go`, `worker_cli_test.go` | version assertion 0.15.0 |
| `tools/lin/README.md` | M19 intro, bullet, commands, deps note, § M19, not-implemented note |
| `docs/M19-BOARD.md` | this document |

---

## 8. Next steps (not in M19)

1. **Wire the snapshot to the live loop.** Have `lin tui`/the runner write task, route, context
   pressure and compaction phase to the board state at turn/step boundaries (or expose a read-only
   runner snapshot the board reads), so "Окно для меня" needs no manual CLI calls.
2. **Balance source without paid calls.** When an account/provider metadata source exists that
   does not spend tokens, populate `brain.balance` from it; keep "unknown" honest when it is
   absent.
3. **Optional interaction:** paging/scrolling for long notes/worklog, a read-only `note list`
   / `worklog clear`, and mouse scrolling if the TTY supports it.
4. **If multi-writer loss matters:** add a lock (the M2 kernel-lease pattern) or an append-only
   note journal; today's single-writer-note + atomic-rename design is deliberately minimal.
5. **If more panes/state are added:** keep the one-screen rule and extend the schema with a
   versioned migration rather than a second state file.
