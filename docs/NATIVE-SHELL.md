# Native shell for Linhome

Linhome's home does not need the web. The DeepSeek Harness core — sessions, persistence, tools, model routes, and safety policy — is surface-neutral: the browser GUI is one composed profile among several, and the same home directory, session store, and launcher serve non-web surfaces today. This page answers Dima's question "why does the home need the web at all" with the current non-web interfaces, compares the client options, and records the prototype a native shell now uses.

The prototype is [`tools/native-shell/`](../tools/native-shell/README.md): a Go program that drives the shipped headless profile over its newline-delimited JSON stream, renders assistant text and tool activity, resumes a conversation through `--session-id`, and answers Ctrl+C by killing the child process tree. It opens no port and renders no HTML. The build and test commands, flags, and limits are in that README; this page owns the design, the comparison, and the migration path.

## The home is not the web

`docs/architecture.md` defines a **profile** as a named composition in the Harness home that stacks plugin-bundle patch layers, and it lists `web`, `headless`, `sdk`, `sdk-minimal`, and `acp` as the shipped profiles (`docs/architecture.md:17`). Every one of them composes the same core; `web` adds the browser application, `headless` adds a one-shot runner with no server, `sdk` adds the SDK JSON-RPC server, and `acp` adds the automation-only ACP server (`docs/architecture.md:23`). The launcher is the only supported entry point for these applications, and the repository gate `verify-application-entrypoints` rejects a Node application path that bypasses `dsh` (`docs/architecture.md:43`-`45`). A native client therefore launches `dsh`; it does not embed the runtime or reimplement it.

The data a user cares about is home data, not browser data. `$DSH_HOME` keeps profiles, settings, and the durable session log; its precedence is an explicit configuration path, then `$DSH_HOME`, then `~/.dsh`, and a blank override is treated as unset (`packages/util/home-paths/src/index.ts:124`-`137`). The headless profile persists sessions through the same Session store and adopts a persisted Session by id, which is exactly what a terminal client needs to continue a conversation (`packages/bundle/headless/README.md:75`-`79`). The browser-only part is the transport and presentation layer, not the home.

That transport is genuinely browser-shaped, which is the strongest argument against rebuilding it in a native client. The Web client calls Host methods with HTTP POST and opens `/api/remote.mux` as a WebSocket for logical streams (`packages/client/connection/README.md:34`); every Host RPC and WebSocket stream requires an authenticated peer (`packages/client/connection/README.md:41`); the browser-trust fence checks `Host`, `Origin`, and `sec-fetch-site`, and rejects a cross-site request even on anonymous assets (`packages/client/connection/README.md:49`); and the token plugin owns the launch-token exchange, signed cookie, and authority binding (`packages/client/connection/README.md:53`). A Go client that reimplements this stack inherits the browser trust model and an internal, pre-stable generated protocol, for no gain over a stdio interface.

## Non-web interfaces a native client can use

| Surface | Transport and lifecycle | What a client gets | Evidence |
|---|---|---|---|
| Headless JSON | One child process per task over stdin/stdout, exits after the task, opens no port | `session`, `status`, `thinking`, `text`, `tool_call`, `tool_result`, `error`, `final`; final answer on stdout; session resume through `--session-id` | `packages/bundle/headless/README.md:12`, `:102`-`114`; `packages/bundle/headless/src/json-stream.ts:244`-`334` |
| SDK JSON-RPC | A persistent child over newline-delimited JSON-RPC 2.0 on stdio | `initialize`, `session/prompt`, `session/query`, `session/resume`, `session/wait`, `shutdown`; server notifications `session.event` for every session, `session.status`, `subagent.*`; opt-in `approval/request` and `user-question/ask` requests | `packages/sdk/protocol/README.md:12`, `:30`-`34`, `:41`-`57`, `:78`; `packages/sdk/server/README.md:12` |
| ACP | A persistent child over ACP v1 JSON-RPC on stdio | `initialize`, `session/new`, `session/list`, `session/resume`, `session/close`, `session/prompt`, `session/cancel`, `session/set_config_option`; `session/update` notifications; `session/request_permission` | `packages/acp/acp/README.md:12`, `:62`-`76`; stdio framing in `packages/acp/acp/src/index.ts:374`-`377` |
| Local HTTP and WebSocket | The `web` profile's loopback listener; persistent server process | Host Remote methods over the `/api` bridge and `/api/remote.mux`; the transport the browser GUI uses | `packages/client/connection/README.md:34`; `docs/api-gateway.md:60` |
| Session controller | Host `ctx.sessionController` plus generated Client namespaces, reached through the API Gateway | Session create, resume, prompt, history pages, following, projections, rename, fork, model selection, attachment reads | `packages/api/session-controller/README.md:13`, `:42`-`44` |

Two practical facts narrow the choice. First, the headless surface is the smallest one: one run per task, no server, nothing left running, and an exit code that maps a completed turn to zero (`packages/bundle/headless/README.md:110`-`114`, `packages/bundle/headless/src/index.ts:423`-`428`). Second, the headless JSON stream is a projection, not the Session log: text and reasoning arrive when a message commits, every string is capped at 8 KiB and every event line at 32 KiB, and the terminal `final` event is the one lossless field (`packages/bundle/headless/src/json-stream.ts:16`-`19`, `:320`-`328`; `packages/bundle/headless/README.md:104`). In `--json` mode the runner also disables the live stderr reasoning stream, so the event stream is the only text channel (`packages/bundle/headless/src/index.ts:381`-`382`).

## Decision table

Effort and risk are for the client work only; all options keep the DSH core, tools, and safety policy in the child.

| Option | Shape | Effort | Dependencies and platforms | Main risk | Lost versus the Web GUI |
|---|---|---|---|---|---|
| **a. Go TUI over headless NDJSON** (chosen first) | Spawn `dsh --profile headless --json -` per turn; keep the session id; stream committed events; Ctrl+C kills the tree | Small: about 1,000 lines of shell and 700 lines of tests in this branch, with no third-party Go modules | Go 1.22+; Windows, Linux, and macOS; needs an installed or built `dsh`; no ports | One process per turn adds startup latency; text is commit-point, not token-level; no interactive approvals | Rich tool cards, inline images and attachments, plans, todos, terminals, session browser and search, model and settings management, remote pairing, live token streaming |
| b. Go client over the SDK JSON-RPC stdio surface | One persistent `dsh --profile sdk` child; JSON-RPC requests, notifications, and server-to-client approval and question requests | Medium: the protocol is documented and has a Python implementation to mirror, but it is pre-stable and has to be tracked | Same platforms; standard JSON-RPC 2.0 framing; no shell dependency beyond a Go JSON encoder | Protocol changes; still no DSH-specific presentation data; session commands and permissions need explicit handling | Same presentation losses as (a), but gains live session events, approvals, user questions, session resume, and commands |
| c. Go client over ACP stdio | One persistent `dsh --profile acp` child; standard Agent Client Protocol v1 | Medium to high: a full ACP client is more surface than this home needs, but it buys editor interoperability | Same platforms; ACP framing over stdio | The ACP surface is deliberately automation-only: no transcript replay, no presentation data, no plans, terminals, or additional directories (`packages/acp/acp/README.md:84`, `:179`) | The same DSH-specific UI as (a); also editor integration with Zed, Neovim, and other ACP hosts |
| d. Embedded native webview around the Web GUI | A thin window plus a browser engine loading the Web assets | Medium; the GUI already exists | WebView2 on Windows, WebKit on macOS, WebKitGTK on Linux; the full web dependency closure | Dima rejects it; it keeps the browser engine, the browser trust model, and the web attack surface while adding a host | Nothing visually, but it is not a native shell |
| e. Go client over the local HTTP and WebSocket API | Reimplement the browser connection: `POST /api` Remote calls, `/api/remote.mux` streams, token-to-cookie exchange, Host/Origin fence | High: the wire is generated TypeScript-facing Remote contracts and an internal connection protocol | Same platforms; must track generated Remote descriptors and authentication changes | Internal protocol churn; duplicates the browser trust fence; large divergence risk | Same as the Web GUI minus the DOM; no benefit over (a) or (b) |
| f. Full native reimplementation of the agent loop | A new Go runtime with its own sessions, tools, sandbox, and providers | Very high | Reimplements the whole harness on every platform | Diverges from DSH sessions, policy, and compatibility; breaks the one-launcher rule (`docs/architecture.md:43`-`45`) | Everything DSH owns, and it must be maintained forever |

Recommendation: **Go, TUI, headless first, then SDK**. The shell must launch `dsh`, not reimplement it; Go is the simplest way to get a single static binary on the three platforms this home cares about, and the language choice does not affect the wire contract. Headless is the smallest correct surface and settles the client architecture with the least code. The SDK stdio surface is the right second milestone because it removes the two limits that matter for daily use — process-per-turn and no interactive approvals — while staying non-web and documented. ACP is worth adding when editor integration matters; it is not a better home shell than the SDK surface because it intentionally omits DSH-specific presentation. The webview and HTTP options are rejected: the first contradicts the requirement, and the second rebuilds the browser transport to win nothing over stdio.

## The prototype

The prototype lives in [`tools/native-shell/`](../tools/native-shell/README.md) and is a Go module with no third-party dependencies. Its layout is deliberately small:

| File | Role |
|---|---|
| `main.go` | Flags, one-shot mode, interactive loop, slash commands, signal and exit handling |
| `headless.go` | One headless run: argv construction, child process, stdin task, stdout event loop, stderr forwarding, exit mapping |
| `events.go` | The projected event decoder, the terminal renderer, the control-character filter, and the lossless-final rule |
| `proc_windows.go`, `proc_unix.go` | Process-tree termination: `taskkill /T` on Windows, a process group on Unix |
| `events_test.go`, `native_test.go` | Offline unit tests plus end-to-end runs against a fake launcher that is the test binary itself |

The program builds with `go build` and passes `go vet ./...` and `go test ./... -count=1` without network access or a model call. The tests prove the argv contract (`--profile headless --json`, task on stdin), session reuse across turns, the timeout and process-tree kill path, malformed-line tolerance, ANSI escape stripping, the lossless-final fallback for a truncated text event, child stderr forwarding, and the Windows `.cmd` launcher wrapping. Against a fake launcher that emits the documented projection, the built shell rendered the expected activity on stderr and the assistant answer on stdout, with exit code 0 for a completed run and exit code 1 for a missing launcher.

## Process model

```text
terminal (dsh-shell)
  |
  | user line (stdin)             assistant text (stdout)
  | activity and prompts (stderr)
  v
  spawn per turn: dsh --profile headless --json [--session-id <id>] -
      child stdin  <- the turn as one user message (always via "-")
      child stdout -> NDJSON projection: session, status, thinking, text,
                      tool_call, tool_result, error, final
      child stderr -> dsh diagnostics, forwarded prefixed with "!"
      exit 0 = completed turn; exit 1 = aborted or errored
  |
  +-- next turn: reuse the sessionId from the opening session event
```

Each turn is one child process, one task, one durable turn interval. The shell reads the opening `session` event, keeps the id, and passes `--session-id` on every later turn; the final event reports the durable turn reason, and the shell requires a completed reason as well as exit code zero, the same rule the headless documentation gives a supervisor (`packages/bundle/headless/README.md:96`). Cancellation is process-tree termination: a Windows launcher is usually a `.cmd` shim that starts `node.exe`, so killing the shim alone would leave the runtime holding the pipes.

Session adoption is narrower than "resume any session". The one-shot runner refuses an unknown id, a session that is live in the process, a subagent session, a session with no recorded working directory, a session recorded in a different working directory, and a session whose `agentPreset` projection records an agent preset (`packages/bundle/headless/README.md:77`, `:191`; `packages/bundle/headless/src/index.ts:191`-`277`). The shell therefore keeps one working directory for its lifetime and passes directory grants again on every resume, as the headless documentation requires (`packages/bundle/headless/README.md:92`, `:190`).

## Security without a browser

The shell removes the browser from the trust boundary, and that removes a real risk class: there is no listening socket, no HTML or script execution, no cross-origin request, no cookie store, and no page-level token exchange. The child opens no port and exits after the task (`packages/bundle/headless/README.md:12`). The shell itself has no network code.

What replaces the browser risk is a smaller but non-zero one: terminal escape sequences and misleading rendering. Model and tool output is untrusted input to a terminal, so every string the shell writes passes a filter that removes C0 controls other than tab and newline, DEL, and C1 controls; the tests cover escape-sequence injection. The shell also renders plain text only: there is no Markdown execution, no image decoding, and no tool card with embedded content, which shrinks the rendering surface but loses the Web GUI's presentation.

Credentials stay inside the child. The shell never reads, stores, or prints a key. The shipped headless profile resolves API keys from the launch environment, then `<invocation cwd>/.env`, then `$DSH_HOME/.env`, and ignores sign-ins saved by the GUI unless the profile restores the credential store (`packages/bundle/headless/README.md:56`). A user who only ever signed in through the Web GUI should expect the native shell to fail model access until a key is exported or a `.env` is provided.

Approvals are not a native-shell feature on this surface. Headless has no live approval-response channel (`packages/bundle/headless/README.md:100`); the shell can forward `--permission-mode` and `--approval-policy`, but it cannot answer a request that needs a human. Running with a permissive policy to make the shell work is a policy change, not a shell feature, and must be treated as such.

Authority is inherited, not narrowed. The shell runs as the invoking user with the same `DSH_HOME`; the child applies the composed sandbox and approval policy. The shell adds no confinement, and the terminal is not a sandbox.

## What the native shell cannot show yet

| Area | Web GUI | Headless native shell |
|---|---|---|
| Assistant output | Markdown, code blocks, live token streaming, images, attachments | Plain committed text, control-character filtered; truncated events fall back to the lossless final answer |
| Tool activity | Per-tool cards, diffs, terminal views, deliverables, Office previews | One activity line per call and result |
| Approvals and questions | Interactive approval cards and user questions | No channel; policy only |
| Sessions | History browser, search, titles, rename, fork, delete, todos, plans, jobs, schedules | Current session id only, resume by id |
| Model and settings | Model, reasoning effort, settings, plugins, plugin market, credentials | Child profile configuration only |
| Remote access | Token URL, pairing, trusted hosts, TLS, remote deployments | None; local process only |

## Migration path from the Web GUI

**Step 1, this branch: the browserless shell exists and is tested.** It creates and continues headless sessions under the same `$DSH_HOME` as the Web GUI. It cannot adopt a Web-GUI session, because those sessions record an agent preset (`packages/bundle/web-app/README.md:115`) and the headless runner refuses a preset-recorded session (`packages/bundle/headless/README.md:191`). That is a profile-composition fact, not a bug in the shell: the shipped headless profile declares no preset roster, so continuing such a session would silently run it under different prompts and tools.

**Step 2, persistent native sessions: move the client to the SDK stdio surface.** The SDK profile serves newline-delimited JSON-RPC on stdio with a documented method set, session events, agent status, approvals, and user questions (`packages/sdk/protocol/README.md:12`, `:30`-`:34`, `:41`-`:57`). A client of that surface keeps one child alive, avoids per-turn startup, can answer approvals, and resumes persisted sessions. The same Go program grows a second backend: the interactive loop, renderer, and process management stay, and the transport is replaced.

**Step 3, editor interoperability: add ACP.** ACP is a standard protocol with a standard client library ecosystem, so the same home can be driven from Zed, Neovim, or another ACP host without a Linhome-specific client (`packages/acp/acp/README.md:12`). It is not the primary home shell because it deliberately exposes only the standard automation surface.

The Web GUI stays available through this path. It is still the right surface for the plugin market, rich cards, settings, remote access, and anything whose value is the browser presentation; the native shell is the right surface for chat, tool activity, and automation. The first milestone does not remove the Web GUI; it proves the home can run without it.

## Coexisting with the portable home

The portable layer already assembles the pieces a native shell needs: `pack.ps1` builds a kit with `app\` (the checkout and built CLI entry `apps\cli\lib\bin.js`), `runtime\node.exe`, a `home\`, and the launcher tooling, and the launcher forces `DSH_HOME=<portable>\home` for the server (`tools/portable/README.md:5`, `:22`-`36`, `:87`). The native shell takes the same three paths and no server:

```text
dsh-shell.exe -dsh <kit>\runtime\node.exe
              -dsh-arg <kit>\app\apps\cli\lib\bin.js
              -home <kit>\home
              -cwd <work directory>
```

The shell sets only `DSH_HOME` for the child. It does not set `DSH_PROFILE_DIR`: `--profile headless` selects the profile for this child, and that variable is the launcher-provided profile context for the model shell environment (`packages/shell/shell-env/README.md:32`). Copying the kit stays a data move: the `home\` carries the sessions, profiles, and credentials fallback, and the shell binary carries no state.

Two surfaces can point at one home, but not drive one live session at the same time. The one-shot runner refuses a session already live in its process and requires the same recorded working directory; DSH's writer lease protects the durable log. The practical rule is one active surface per session, which for a desktop home means "web GUI or native shell, whichever window is active".

Packaging the shell into the kit is a follow-up, not part of this prototype: `pack.ps1` would copy a prebuilt `dsh-shell.exe` and document the invocation above. The kit keeps the Web GUI and the optional Electron desktop layer; the native shell is an additional way to start the same runtime, not a replacement that removes them.

## Recommended first milestone

The first milestone is the one this branch delivers: a buildable, dependency-free Go client that proves the headless surface is enough for a terminal chat loop — task delivery on stdin, NDJSON consumption, session continuation, tool activity, Ctrl+C termination, and no browser or port — with offline tests and no API spend. Acceptance evidence: `go vet ./...` and `go test ./... -count=1` pass; a run against a fake launcher renders the answer on stdout and activity on stderr; a missing launcher fails with exit code 1; a hung child is killed by the per-turn deadline.

The next milestone is the SDK backend, with its own acceptance criteria: one persistent child, `initialize` handshake, a prompt and its streamed `session.event` notifications, an answered `approval/request`, a persisted-session `session/resume`, and a Ctrl+C that shuts down through `shutdown` rather than killing the tree. That milestone is what makes a true TUI practical; the headless prototype exists to settle the client structure before that work starts.

## References

- [`tools/native-shell/`](../tools/native-shell/README.md) — the prototype, flags, output contract, and tests.
- [Profiles and bundles](architecture.md#profiles-and-bundles) — how shipped profiles compose the shared core.
- [Headless package](../packages/bundle/headless/README.md) — the one-shot surface, its JSON projection, and its limits.
- [SDK protocol](../packages/sdk/protocol/README.md) — the persistent stdio JSON-RPC surface.
- [ACP package](../packages/acp/acp/README.md) — the standard automation surface and its limits.
- [Browser connection](../packages/client/connection/README.md) — the Web GUI transport a native client should not reimplement.
- [Portable Linhome](../tools/portable/README.md) — the kit layout a native shell shares.
