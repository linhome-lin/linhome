# M7 — native terminal UI for `lin`

**Status: implemented, offline-verified.** Branch `lin/m7-tui` (worktree
`D:\Lin_projects\worktrees\lin-m7-tui`), base `lin/m6-compaction`
(`56fb8774`), tool version `0.7.0`.

**Goal.** Make the own harness a usable daily *human* front end without a browser:
a native terminal UI, `lin tui`, over the **same loop** as `lin chat` — one
isolated workshop home, one v4 journal, one write lease, the same gateway and
tools, the same compaction transaction — plus a scrolling transcript, streaming
updates, a status line, a paste-safe editor, a session picker, and runtime
commands.

The contract is the existing code, not new prose: the TUI drives
`chat.Runner.RunTurn` and consumes the same `chat.Sink` event stream the
`--headless --json` projection and the REPL consume. No durable row shape was
added for the TUI; `lin journal verify` accepts every session it writes.

Safety record: every write in the acceptance runs happened under temp workshop
homes or a loopback `mockllm` endpoint. The live home `C:\Linhome\home` was never
opened for writing, no DSH process was started, and no provider API was called.

---

## 0. TL;DR

| # | Claim | Evidence |
|---|---|---|
| 1 | `lin tui` is a native terminal application (bubbletea v2 + lipgloss v2, pinned); it opens no port, loads no HTML, embeds no browser | `go build`, manual run, `cmd/lin/tui.go` |
| 2 | The TUI and the REPL share one runner and one event stream: both call `chat.Runner.RunTurn` and consume `chat.Sink` | `internal/tui/sink.go`, `internal/tui/tui_integration_test.go` |
| 3 | Live model deltas reach the UI without changing the `--headless --json` contract (`StreamSink` is optional and structural) | `internal/chat/chat.go` `emitStreamDelta`, `internal/chat/tui_api_test.go` |
| 4 | The transcript shows user, assistant, thinking, tool call/result, compaction, notice, and error entries; it is bounded (2000 entries / 8 MiB) and sanitized | `internal/tui/transcript.go`, `tui_core_test.go` |
| 5 | The status line reports session, route/model, context pressure, compaction policy/count, local-runtime health, turn state, scroll state | `internal/chat/tui_api.go` `Status`, `internal/tui/view.go` |
| 6 | The editor is paste-safe: bracketed paste inserts verbatim (newlines included) and never submits; control characters are stripped | `internal/tui/editor.go`, `tui_model_test.go` |
| 7 | Ctrl+C cancels a running turn and needs a second press to quit when idle; it never quits mid-turn; `/quit` exits deterministically | `internal/tui/update.go`, `TestModelCtrlC*` |
| 8 | `/new`, `/sessions`, `/resume`, `/model`, `/provider`, `/local`, `/compact`, `/memory`, `/help`, `/quit` all work; the session picker lists `.v4` journals under the home | `internal/tui/commands.go`, `internal/journal/sessions.go`, `internal/tui/tui_model_test.go` |
| 9 | Resume rehydrates the committed transcript from the journal and continues the same session id | `internal/tui/tui_integration_test.go` |
| 10 | `/compact` runs through the runner's own write lease (no second `Compactor`), writes the M6 sequence, and paints a compaction marker | `internal/chat/tui_api.go` `Compact`, `TestIntegrationCompactionCommand` |
| 11 | `lin chat` behavior is unchanged: the flag→config projection was extracted, not rewritten, and the existing CLI/chat/journal tests are green | `cmd/lin/chat_config.go`, `go test ./...` |

---

## 1. Why a TUI (and not the web)

The home does not need the browser. M0–M6 already prove the durable core (v4
journal writer/lease, DeepSeek Messages wire, tools, UI state rows, memory,
compaction) works from a pure-Go binary at `tools/lin`. M7 adds the human surface
that makes that binary a daily front end: a terminal application that starts
instantly, needs no port, no token URL, and no DOM, and that leaves the same
journal the web UI and `lin chat` can open.

The comparison of non-web surfaces — headless NDJSON, SDK JSON-RPC, ACP, local
HTTP — is in the `lin/native-shell` branch (`docs/NATIVE-SHELL.md`, commit
`4e6c6546`), which recommended a Go terminal client over the headless surface.
The M7 choice follows that recommendation in the strongest form: instead of
spawning a separate `dsh` child, the TUI *is* the harness process. The runner is
in-process, so the event stream is direct (no NDJSON re-decode), the write lease
is held exactly once, and Ctrl+C cancellation goes through the runner's
`context.Context` instead of a process-tree kill.

---

## 2. Architecture: one loop, one stream

```text
┌───────────────────────────── lin tui process ─────────────────────────────┐
│                                                                           │
│  bubbletea program                    chat.Runner (the same loop as chat) │
│  ┌───────────────────┐  tea.Cmd       ┌───────────────────────────────┐   │
│  │ Model (internal/  │ ──────────────▶ │ RunTurn(ctx, prompt)          │   │
│  │ tui)              │                │   ├─ turn/start  step/start   │   │
│  │  transcript       │  Msg ◀──────── │   ├─ gateway.Stream(deltas)    │   │
│  │  editor/history   │  (one queue)   │   ├─ tool calls/results       │   │
│  │  status line      │                │   ├─ assistant/message        │   │
│  │  picker/help      │ ◀── Sink ───── │   └─ turn/end                 │   │
│  └───────────────────┘                │  journal.Writer (v4, lease)   │   │
│          │                            └───────────────────────────────┘   │
│          ▼                                                                 │
│  terminal (alt screen, lipgloss styles)                                    │
└───────────────────────────────────────────────────────────────────────────┘
```

Points that matter:

- **One runner per session.** `chat.New(config)` opens/creates the session,
  repairs an interrupted turn, backfills the M3 UI state, and takes the write
  lease. The TUI holds that runner for the session's life; `/new`, `/sessions`,
  and `/resume` close it (releasing the lease) before opening the next one.
- **One event stream.** The TUI implements the same `chat.Sink` methods as the
  JSON and plain sinks (`internal/tui/sink.go`). Committed events are posted into
  one buffered queue; a single bubbletea `Cmd` pump drains it. The model only
  ever paints committed events (plus an optional live delta buffer that is
  cleared when the committed block arrives).
- **Live deltas are additive.** `chat.StreamSink` is an *optional* interface the
  runner detects structurally; `JSONSink`/`PlainSink` do not implement it, so
  `--headless --json` output is byte-for-byte what it was before M7.
- **No second writer.** Manual compaction from the TUI calls the runner's
  `CompactionOnce`, not a new `chat.Compactor`, so it cannot contend with the
  TUI's own lease.
- **Route switching is a runner method.** `/model` and `/provider` call
  `chat.Runner.SetModel` / `BindRoute`, which swap the gateway client and append
  the durable `model/selection` row the web UI reads. The session, journal, and
  replayed history stay the same object.

---

## 3. Running it

```powershell
cd tools\lin
go build -o lin.exe .\cmd\lin

# a fresh isolated workshop home (never the live DSH home)
.\lin.exe tui --home D:\lin-workshop\home

# resume a stored session
.\lin.exe tui --home D:\lin-workshop\home --session-id session-...

# local runtime route: start the sidecar first, then the TUI
.\lin.exe local start --model smoke
.\lin.exe tui --home D:\lin-workshop\home --provider local --base-url http://127.0.0.1:<port>

# documents the surface
.\lin.exe tui --help
```

`lin tui` accepts the `lin chat` flags (see the README table) plus
`--turn-timeout <seconds>`; it has no `--headless`/`--json` (use `lin chat` for
one-shot or machine-readable runs) and no positional task (type the prompt in the
UI). The home safety fence is checked before the UI starts: a home that overlaps
`DSH_HOME` or `C:\Linhome\home` exits 4.

---

## 4. The screen

A representative frame (80x24, ASCII; the real screen uses 4-bit ANSI colors and
the alternate screen buffer):

```text
 lin 0.7.0  ·  session-9f2c1d7a-4b3e  ·  deepseek-official/deepseek-flash  ·  remote
 you > read the journal contract and summarize the lease rules
 think | The question is about the cross-process writer lease...
 lin > The lease is a named kernel semaphore on Windows and flock(2) on POSIX;
       the writer takes it before materialising or repairing bytes.
 tool > read {"path":"docs/JOURNAL-SEGMENTS.md"}
   ok | completed ## Cross-process write lease ...
 -- compact | shadowed 12 nodes / 812 tokens
       The earlier turns covered the v4 frame contract...
 -- info | resumed | resumed session session-9f2c1d7a-4b3e
 ctx 12.4k/1.0M 1%  ·  turn 4  ·  compact: auto 80%  ·  memory
 ─────────────────────────────────────────────────────────────────────────────────
 lin> ask a follow-up_
 enter send   alt+enter newline   /help   ctrl+c twice quits   pgup/pgdn scroll
```

The header always names the version, session id, provider/model, and route. The
status line (above the rule) is the compact operational readout.

### Status line fields

| Field | Source | Notes |
|---|---|---|
| `ctx A/B P%` | `chat.Runner.Status` | A = billed prompt tokens of the last call when available, else the DSH fixed-density estimate; B = routed context window; P = rounded percentage. |
| `turn N` | replayed `turn/start` rows | next turn number. |
| `compact: manual` / `compact: auto 80%` | runner compaction config | appended `xN` after N successful compactions. |
| `over threshold` | pressure estimate | present only when the estimate crosses the compaction threshold. |
| `memory` | attached living-memory store | read-only or writable both count as attached. |
| `local: up/down/probing/not started` | `local.ProbeHealth` on the loopback route | probed at most every 5 s while the local route is active. |
| `working 0:12` | TUI clock | spinner + elapsed time while a turn is running. |
| `scrolled N` | TUI scroll state | shows how far you scrolled away from the tail. |

### Header fields

`lin <version> · <session id> · <provider>/<model> · remote|local`. While the
first session is opening, `opening session...` replaces the id.

---

## 5. Keys

| Key | Action |
|---|---|
| `enter` | send the prompt (or execute the slash command) |
| `alt+enter`, `ctrl+j` | insert a newline instead of sending |
| `tab` | complete a slash command name (`/prov` → `/provider `) |
| `up` / `down` | input history (multi-line: move between editor rows first) |
| `ctrl+a` / `ctrl+e` | start / end of the current line |
| `ctrl+u` / `ctrl+k` | delete to start / end |
| `ctrl+w` | delete the word before the cursor |
| `left` / `right` (`ctrl`/`alt` for words) | move the cursor |
| `backspace` / `delete` | delete before / after the cursor |
| `pgup` / `pgdn` | scroll the transcript one page |
| `home` / `end` | transcript top / follow the tail |
| `ctrl+l` | clear the transcript view (the journal is unchanged) |
| `esc` | close an overlay, else clear the input |
| `ctrl+c` | cancel a running turn; when idle: first press arms quit, second within 2 s quits |
| `ctrl+d` | quit when the input is empty (delete-forward otherwise) |

Two deliberate rules: **Ctrl+C never quits while a turn is running** (the
journal would be left mid-turn), and **paste never submits**. In a terminal
without bracketed paste, a multi-line paste arrives as separate Enter presses; the
transcript stays append-only and no data is lost, but the lines become separate
turns — use a bracketed-paste terminal (Windows Terminal, most xterm-compatible
emulators) for the intended behaviour.

Overlays: `/help` shows the key/command reference (scrollable); `/sessions`
shows the picker (`up`/`down`, `enter` resume, `r` refresh, `esc` close).

---

## 6. Commands

| Command | Behaviour |
|---|---|
| `/help` | help overlay: keys, commands, limits. |
| `/new` | close the current session (release the lease) and open a fresh one under the same home. |
| `/sessions` | list stored `.v4` sessions under the home, newest first (bounded read: the 50 newest journals). |
| `/resume [<id>]` | resume the given session id, or open the picker when no id is given. The transcript is rehydrated from the journal. |
| `/model [<id>]` | show the current provider/model, or set the model id for subsequent turns (appends `model/selection`). |
| `/provider [local\|remote]` | show or switch the model route. `local` requires a live PID record (`/local start`) or a configured loopback base URL; `remote` rebinds the configured remote route. |
| `/local [start\|stop\|status]` | `status` is read-only (record identity + `/health`); `start` fetches/verifies the pinned smoke model and CPU `llama-server`, starts it on a free loopback port, waits for `/health`, and records the PID; `stop` stops only the recorded, re-validated process. |
| `/compact [--dry-run]` | run one M6 compaction transaction on the open session (same durable `compaction/*` sequence as `lin compact`), paint the marker, refresh the status. `--dry-run` measures and selects without writing. |
| `/memory [stats\|search <q>\|timeline [n]\|get <id>\|board]` | read the attached living-memory store; with no store attached it reports the `--memory-db` requirement. Reads only. |
| `/quit` | close the session deterministically and exit (also `/exit`). |

Command parsing is strict: unknown commands, wrong arity, and unknown subcommands
are rejected as a notice and never sent to the model.

---

## 7. Transcript and sanitization

Entries: `user`, `assistant`, `thinking`, `tool_call`, `tool_result`,
`compaction`, `notice`, `error`. On resume, `chat.HistoryFromEvents` replays the
committed rows into the same entry kinds — including the compaction summary row —
so a resumed session reads like the session that wrote it. A failed turn appends
an `error` entry; a cancelled turn appends a `cancelled` notice.

**Sanitization** (`internal/tui/sanitize.go`). Model and tool text is untrusted
input to a terminal, so every string passes one filter before display:

- ESC-introduced sequences are removed whole: CSI (`ESC [` … final byte), OSC
  (`ESC ]` … BEL/ST, which also neutralises OSC 52 clipboard writes), DCS/SOS/
  PM/APC (`ESC P/X/^/_` … ST), and two-character escapes. C1 equivalents
  (`0x9b`, `0x9d`, `0x90`…) get the same treatment.
- C0 controls other than `\n` and `\t` (including BEL, BS, DEL) are dropped;
  remaining C1 controls are dropped.
- Bidirectional/invisible controls (`U+202A`–`U+202E`, `U+2066`–`U+206F`,
  zero-width space/non-joiner, BOM) are dropped, matching the shipped title
  normalizer's strip set.
- CRLF and lone CR become LF; tabs expand to four spaces so width maths is
  deterministic.
- Each entry's text is capped at 64 KiB (with an `[output truncated]` marker),
  and the transcript retains at most 2000 entries / 8 MiB, evicting oldest
  first. The journal is the durable record; the transcript is only the view.

The view never measures styled text: wrapping, truncation, and padding run on
plain strings, and styles are applied last (so ANSI bytes never corrupt layout).

---

## 8. Local runtime control

`/local status` is read-only and prints the recorded PID, base URL, alias,
runtime tag, and the live `/health` result. `/local start` is the same pinned
pipeline as `lin local start --model smoke`: SHA-256-verified GGUF fetch,
SHA-256-verified CPU `llama-server` install, loopback spawn, `/health` wait, PID
record. Progress lines update the transient notice line (not the transcript).
`/local stop` uses the validated stop path: the recorded PID's command line must
name `llama-server` and the recorded model, the image must be `llama-server`, and
the start time must match within tolerance. No provider key is read or sent by
any local path.

Limits: `/local start` covers the pinned `smoke` model and the CPU variant; other
models/variants and advanced flags remain `lin local start|fetch` CLI work.

---

## 9. Testing and evidence

All commands run offline, with `mockllm` (`net/http/httptest` SSE) as the only
gateway; no provider call is made.

```powershell
cd tools\lin
gofmt -l .            # empty
go vet ./...          # clean
go test ./... -short  # whole module, offline

# TUI surface
go test ./internal/tui -v
go test ./internal/chat -run 'TestStatus|TestBindRoute|TestSetModel|TestCompactThroughRunner|TestHistoryFromEvents|TestStreamDeltas' -v
go test ./cmd/lin -run 'TestTUI|TestBuildChatConfig|TestChat|TestCompactCLI' -v
go test ./internal/journal -run TestListSessions -v
```

The tests pin, among others:

- `Update`/`View` with a **fake session**: turn start/settle, committed-event
  painting, live-delta clearing, error painting, cancellation, double-Ctrl+C
  quit, paste-without-submit, `/help`, `/model`, `/provider`, `/compact`,
  `/memory`, `/sessions`, scrolling, and ANSI stripping.
- A **real `chat.Runner` over `mockllm`**: one full turn writes a journal that
  `journal.VerifyJournal` accepts; resume rehydrates the transcript and continues
  the same session id; `/compact` writes the M6 sequence through the runner's own
  lease and bumps the status compaction count.
- The **actual bubbletea program** (`cmd/lin` `TestTUIProgramEndToEndWithMockGateway`):
  the production model and event loop are started with a scripted input pipe
  (window size injected, renderer disabled), a prompt is typed, one turn runs
  against the loopback mock, `/quit` exits, and the returned final frame plus the
  durable journal are asserted.
- The **sink contract**: every `chat.Sink` method maps to the expected TUI
  message, in order; the JSON projection never sees a delta event.
- **Sanitization/bounds/parsing**: escape families, C1/bidi/controls, CRLF/tab
  normalisation, byte caps, history recall, editor editing, command grammar and
  completion, width math for CJK/combining text.

Manual acceptance (a real terminal is required — bubbletea needs a TTY for input
decoding and the alternate screen):

1. `.\lin.exe tui --help` prints the surface summary.
2. `.\lin.exe tui --home D:\lin-workshop\home` starts, sends a prompt against the
   configured route, shows streaming assistant text, tool activity, and a settled
   turn in the status line.
3. Ctrl+C during a turn cancels it and keeps the UI alive; Ctrl+C twice when idle
   exits; `/quit` exits immediately.
4. `/sessions` lists the home's sessions; selecting one rehydrates its history.
5. `lin journal verify <the session path> --require-complete` accepts the journal
   the TUI wrote (the same oracle the tests use).

---

## 10. Limits and remaining gaps

- **No mouse support** (keyboard only), no image/attachment rendering, no
  Markdown execution: plain text and ANSI styles, deliberately.
- **No interactive approvals**: the workshop's allowlist fails closed exactly as
  in `lin chat`; there is no approval prompt to answer.
- **Committed-point transcript, live deltas are ephemeral**: a dropped delta can
  never lose the answer (the committed `text` event re-paints it), and a saturated
  queue is reported in the status area instead of blocking the model.
- **No token-perfect markdown tables/diffs**; tool results are shown as text with
  a 64 KiB per-entry cap.
- **Not yet covered**: interactive message editing/branching (`/fork`), in-UI
  provider credential setup, a permission-policy switcher, background jobs /
  schedules / subagents, and a multi-session sidebar. Each needs its own slice.
- **`/local start` is pinned to the smoke/CPU combination**; broader runtime
  management stays with `lin local`.
- **Sessions listing is bounded**: the picker decodes the newest 50 journals;
  larger homes should use `lin journal`/`lin chat --session-id` for older ids.
- **Terminal requirement**: a TTY with raw-mode input; a dumb pipe is not a
  supported surface (`lin chat` covers headless and scripted use).
- **Race detector**: the module is CGO-free by design, so `-race` runs are out of
  scope for this workspace; concurrency is covered by the event-queue and
  cancellation tests instead.
- **Dependency growth**: bubbletea v2 and lipgloss v2 pull their rendering
  closure (ultraviolet, x/ansi, x/term, …), pinned in `go.sum`. The core runner
  and journal packages still import only the standard library, zstd, and SQLite.
