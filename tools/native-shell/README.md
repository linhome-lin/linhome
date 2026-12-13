# dsh-shell

`dsh-shell` is a native terminal client for Linhome (DeepSeek Harness). It runs the composed `headless` profile as a child process, sends each user turn as that run's task, and renders the run's newline-delimited JSON events in the terminal. It is not a browser client: the shell opens no listening port, loads no web assets, and does not depend on Electron, WebView2, a browser engine, or the Web GUI.

The design, the alternative surfaces, and the migration path from the Web GUI are in [docs/NATIVE-SHELL.md](../../docs/NATIVE-SHELL.md). This README covers only building, running, and testing this tool.

## Requirements

- Go 1.22 or newer to build the shell. The shell itself has no third-party Go dependencies.
- A `dsh` launcher and a composed `headless` profile. A checkout needs a build first (`pnpm install` and `pnpm run build`); a packaged installation and a portable kit already carry both. The headless profile initializes from its shipped template on first use, like every shipped profile.
- Model access for the child: an API key in the launch environment, or the project `.env` the headless profile reads. The shell never reads, stores, or prints credentials; the child resolves them exactly as any other headless run does.

## Build

```sh
go build -o dsh-shell .          # Linux and macOS
go build -o dsh-shell.exe .      # Windows
```

## Run

```sh
# interactive chat loop; each turn reuses the session id of the previous turn
dsh-shell

# one turn, then exit
dsh-shell -once "run the tests"

# continue a session created by an earlier dsh-shell run; the working directory
# must match the one recorded on the session
dsh-shell -session session-1f0c… -cwd /repo

# point the shell at a portable kit, which has no dsh on PATH
dsh-shell -dsh D:\Linhome-kit\runtime\node.exe ^
          -dsh-arg D:\Linhome-kit\app\apps\cli\lib\bin.js ^
          -home D:\Linhome-kit\home -cwd D:\work
```

Assistant text goes to stdout so the shell stays pipe-friendly; session identity, tool activity, prompts, and diagnostics go to stderr. In the interactive loop `/quit` and `/exit` end the shell, `/session` prints the current session id, and `/help` lists the commands. Ctrl+C cancels the running turn (first press) or exits when no turn is running.

| Flag | Default | Meaning |
|---|---|---|
| `-dsh <path>` | `DSH_BIN`, else `dsh` | Launcher executable. A `.cmd` or `.bat` path is wrapped in the command interpreter on Windows. |
| `-dsh-arg <arg>` | — | Extra argument placed before the app arguments, repeatable; use it when the launcher is `node.exe` and the script path is `apps/cli/lib/bin.js`. |
| `-home <path>` | inherited `DSH_HOME` | `DSH_HOME` for the child, so sessions and profiles stay in one home. |
| `-profile <name>` | `headless` | Only `headless` is implemented; another profile is rejected. |
| `-cwd <path>` | process working directory | Working directory for the run and for session adoption. |
| `-session <id>` | — | Resume an existing session id. |
| `-once <task>` | interactive loop | Run one task and exit. |
| `-permission-mode <preset>` | child default | Forwarded to the headless app on every run, including resumes. |
| `-approval-policy <ask\|never>` | child default | Forwarded to the headless app; the headless surface has no live approval channel, so `never` rejects calls that need a human. |
| `-add-dir <path>` | — | Forwarded as an additional writable root, repeatable and required again on every resume. |
| `-timeout <duration>` | `0` (none) | Per-turn deadline; expiry kills the child process tree and reports a timeout. |
| `-thinking` | off | Print committed reasoning text. |
| `-verbose` | off | Print status events and unknown event kinds. |
| `-raw` | off | Echo raw NDJSON event lines to stderr. |

## Output contract

The child is `dsh --profile headless --json -`, and the task travels on the child's stdin. That keeps arbitrary prompt text out of launcher and app argument parsing. The shell consumes the projection the headless runner documents: `session` opens the stream and reports the session id; `status` carries turn and step phases; `thinking` and `text` carry committed reasoning and assistant content; `tool_call` and `tool_result` carry tool activity; `error` reports a run the runner could not start; `final` closes the stream with the exact session id, the durable turn reason, and the lossless answer.

Text events are commit points, not token deltas: the runner emits `text` when an assistant message commits, and it caps every string at 8 KiB and every event line at 32 KiB. The `final` event is exempt from those caps, so the shell prints the final answer instead when no text event arrived or a text event was truncated.

Every string the shell writes to the terminal passes a control-character filter, because model and tool output is untrusted input to a terminal. C0 controls other than tab and newline, DEL, and C1 controls are removed; this blocks escape-sequence injection such as clipboard or title manipulation. The shell does not render Markdown, images, or tool-specific cards.

## Limits

- One child process per turn. The headless profile answers one task per invocation by design, so a new turn pays launcher and profile startup again; the session continues through `--session-id`.
- No interactive approvals and no user questions. The headless profile has no live approval-response channel; a call that needs one fails or is rejected by policy. A client that must answer approvals needs the SDK or ACP surface.
- No live assistant token stream. In `--json` mode the runner replaces the stderr reasoning stream with the event projection, and assistant text arrives when a message commits.
- Session adoption is bounded. The session must exist, must not be live in another process, must have been recorded in the same working directory, must not be a subagent session, and must not record an agent preset. Web-GUI sessions record a preset, so this client cannot resume them.
- The shell inherits the caller's user rights and DSH home. It is not a sandbox and does not add approval or filesystem policy; the child applies the composed headless policy.
- A Windows `.cmd` launcher runs through `cmd.exe`, so a forwarded argument containing `%` is subject to environment expansion; keep session ids and directory paths free of `%`.

## Development

```sh
go vet ./...
go test ./... -count=1
```

The tests are fully offline and spend no API budget: the test binary doubles as a fake `dsh` launcher selected through `DSH_SHELL_TEST_HELPER=1`. The fake emits the documented projection, records its arguments, can hang so the timeout and process-tree kill path runs, and covers malformed lines, truncated text, ANSI injection, child stderr forwarding, and the Windows `.cmd` wrapping. No test starts a real DSH runtime or calls a model.

The next step for this tool is a real TUI framework (for example the Charm stack) once the protocol loop is settled; this prototype deliberately uses only the standard library so the wire contract is verified before a UI dependency is added.
