# M1 — `lin chat`: Go workshop chat on the v4 journal

Status: milestone note for M1 on branch `lin/m1-chat` (base `lin/m0-journal`), tool version
`0.2.0`. The implementation lives in [`tools/lin/`](../tools/lin/); the per-command reference is
[`tools/lin/README.md`](../tools/lin/README.md). Nothing here calls the live home: `lin chat` runs
in an isolated workshop home that is explicitly refused if it overlaps `DSH_HOME` or
`C:\Linhome\home`, no real API call is made by the tests, and nothing was pushed.

M0 delivered the offline journal tooling. M1 delivers the other half of the M0 acceptance
criteria: a **v4 journal writer**, a **DeepSeek Messages gateway**, an **agent loop with six
native tools**, **session resume with crash repair**, and the **headless NDJSON projection** —
all in Go, with an offline test suite that uses a mock HTTP endpoint.

## Scope delivered

| # | Scope item | Delivered |
|---|---|---|
| 1 | `lin chat` with `--home`, `--model`, `--session-id`, `--headless --json`, `--max-turns` | yes (plus `--workspace`, `--effort`, `--max-tokens`, `--base-url`) |
| 2 | v4 journal writer: header frame + one zstd frame per append batch, envelope `{type,seq,time,data}`, `seq = log.length`, fsync, torn-tail rollback, cross-process lease, resume | yes; Windows named semaphore / POSIX flock; resume truncates torn tail, heals interrupted turns |
| 3 | Gateway: DeepSeek Anthropic wire `/v1/messages`, SSE, thinking/text/tool_call/tool_result, prompt-caching fields, key from `DEEPSEEK_API_KEY`, flag/env base URL | yes; no client-side `cache_control` (the app's adapter sends none either — cache accounting read from SSE usage), no retry/backoff |
| 4 | Agent loop + context: workshop `AGENTS.md` read-only, user turn, six native tools confined to the workspace, isolated-mode approve/deny allowlist | yes; line-oriented REPL, allowlist denials are model-facing `APPROVAL_DENIED` results |
| 5 | Headless JSON projection: `session`, `status`, `thinking`, `text`, `tool_call`, `tool_result`, `error`, `final`; exit 0 only on a completed turn | yes; event shape follows `packages/bundle/headless/src/json-stream.ts` |
| 6 | Offline tests: mock HTTP server, valid journal accepted by `lin journal verify`, resume seq, read-only shell tool call, malformed SSE, torn-tail recovery; gofmt/vet/test green | yes; `go test ./...` green with no network and no spend |
| 7 | Docs `tools/lin/README.md` update + this document | yes |

## Architecture

```text
cmd/lin/chat.go                     flags, home safety, task input, REPL, exit codes
        │
internal/chat/                      Runner: one isolated home, one session, one turn at a time
  chat.go                           agent loop, journal appends, sink emission, crash repair
  prompt.go                         system prompt: identity + AGENTS.md (read-only) + environment
  replay.go                         history reconstruction from durable rows + wire merging
  events.go                         durable row payload shapes (v4 message/stream/replay envelopes)
  sinks.go                          JSON projection (bounded) and plain/REPL sink
        │                │                          │
internal/gateway/     internal/tools/        internal/journal/
  client.go             six tools + policy      writer.go   v4 writer + lease + repair
  sse.go                workspace fence         layout.go   projectKey/encodeSegment/paths
  translate.go          shell allowlist         lease_windows.go / lease_posix.go
  types.go              env scrub               (M0 reader/verifier reused as the oracle)
```

One process, no listening port, no Node, no DSH package import. `lin chat` writes a journal that
the same binary's `lin journal verify` reads back.

## Journal writer and the coexistence contract

The physical contract is the one in [JOURNAL-SEGMENTS.md](JOURNAL-SEGMENTS.md) and
`packages/session/session-persistence-jsonl/src/`: the header line is its own checksummed
Zstandard frame, every `Append` batch is exactly one independently decodable checksummed frame,
rows are newline-terminated `{type, seq, time, data}` JSON, and `seq = log.length`.

Durability path for one append: encode rows → compress one CRC-checked frame → append → `fsync` →
advance `nextSeq`. Any write/sync failure truncates the file back to its pre-batch size, fsyncs
the rollback, and returns an error, so a retried batch cannot duplicate seqs. Resume scans and
validates the container first (reusing the M0 `Analyze` reader as the oracle), then takes the
lease, re-reads (another writer may have appended or crashed between read and lease), truncates
a torn final frame to the last complete frame, and continues from the stored seq.

Known deviation, stated honestly: the app additionally salvages complete events from a torn
frame via prefix decompression; `lin` truncates the torn frame and loses the in-flight batch.
The committed prefix is never rewritten, and `lin journal verify --require-complete` proves the
post-repair journal is clean.

**Lease:** Windows uses the app's named kernel semaphore
`Local\dsh-session-lock-<sha256(lowercase(absolute session.lock path))>` created count 1/1 and
acquired with a zero-timeout wait (`session-persistence-jsonl/src/win32.ts`); POSIX uses
non-blocking `flock` on `session.lock` with the same inode re-check. Creating or opening a
session takes the lease before touching bytes; a second writer receives "already owned". A test
pins the Windows name derivation. **Not yet drilled:** contention between a real DSH process and
`lin` on the same session (M1 coexistence criterion, deferred to M2 as planned).

**Message shapes:** `user/message`, `assistant/message` (with `usage`, compact raw `stream`, and
the app's `source.replayState` envelope carrying thinking signatures), `tool/call`, `tool/result`
(with `sourceEventSeqs`), plus `turn/*`, `step/*`, `system/message`, `request/header`,
`request/context`. These follow the v4 shapes in the app's headless-profile session fixture.
Full DSH-reader acceptance of a `lin`-written session is **not claimed**; the current acceptance
oracle is `lin journal verify --require-complete` (which is itself the M0 port of the app's
reader contract).

## Gateway

`internal/gateway` implements the same Messages wire as
`packages/llm/llm-deepseek/src/{adapter,serialize,sse,translate}.ts` for the fields this slice
needs:

- `POST <base>/v1/messages`; `authorization: Bearer <key>` (API-key default), `accept:
  text/event-stream`, `anthropic-version: 2023-06-01`;
- body: `model`, `stream: true`, `messages`, `max_tokens`, `thinking: {type: enabled|disabled}`,
  `output_config: {effort}` for non-`off` efforts, `system` (string), and `tools[]` with
  `input_schema`;
- SSE: `message_start` → `content_block_start|delta|stop` → `message_delta` → `message_stop`,
  translated to `block-start`, `text-delta`, `reasoning-delta`, `tool-call-delta`, `block-end`,
  `usage`, `finish`;
- thinking blocks keep their `signature` (replayed from `source.replayState` on later turns);
  `tool_use` arguments must settle as one JSON object; `refusal` maps to `CONTENT_REFUSED`;
  truncated streams and malformed events are classified errors, never partial results;
- usage maps `input_tokens`, `output_tokens`, `cache_read_input_tokens`,
  `cache_creation_input_tokens` (cache tokens are also written to the journal and shown in
  projection `step_end` usage).

**Prompt caching:** the app's adapter does not send `cache_control` breakpoints; the endpoint
caches the stable prefix server-side. `lin` follows that: the system prompt is assembled once per
process (fixed harness rules → home/workspace `AGENTS.md` → environment facts), tool schemas are
stable, and history grows only at the tail, so the cacheable prefix stays byte-stable. Cache
accounting is reported through usage, and `--cache-control` opts into explicit
`cache_control: ephemeral` breakpoints (system block + last tool) for endpoints that want them.
The README's cost note applies: `--effort off` is available for cheap mechanical turns.

## Agent loop and projection

One user turn writes `turn/start`; then per step `step/start`, `system/message` (first step of the
session only), `user/message` (first step of the turn), `request/header`, `request/context`,
`assistant/message`, then for each requested call `tool/call` + executed `tool/result`, then
`step/end`. When the model stops without tool calls the turn closes with `turn/end`
(`completed` / `max-tokens`) and the terminal `final` projection event. A model/stream failure
closes the step and turn with `{kind: "error", error: {message, code}}`; `--max-turns` closes with
`code: MAX_TURNS`; cancellation maps to `{kind: "aborted", reason: {kind: "user"}}`.

Projection events are emitted **after** the corresponding journal append succeeds, so the stream
never shows content the log does not contain. Headless JSON mirrors the app's projection: bounded
events (8 KiB string cap, 32 KiB line cap, `truncated` flag), unbounded terminal `final`, and
exit 0 only when the durable turn reason is `completed`.

Resume reconstructs history from the journal: `assistant/message` content (reasoning + text +
tool calls, with signatures from `replayState`) and `tool/result` rows are merged into valid
alternating Messages history; a turn that never ended is closed with a synthetic `step/end` and
`turn/end {kind: interrupted}` before the next turn starts (an interrupted-turn closer, as the
app does on resume).

## Security limits (workshop only)

- **Live-home fence:** a workshop home is refused (exit 4) when it is under, or contains,
  `DSH_HOME` or `C:\Linhome\home`; the journal writer independently refuses live sessions roots.
  `--workspace` must stay inside the home.
- **Filesystem confinement:** all six tools resolve paths inside the workspace; absolute escapes,
  `..` traversal, and symlinked escapes are refused (`PATH_DENIED`).
- **No approval prompt / allowlist:** commands must pass a narrow read-oriented first-token
  allowlist and a deny list for redirects, file mutation, nested execution, network access,
  path invocation, and variable/expression execution. `git`, `go`, `python`, and `node` are not
  allowlisted in M1. Denials become durable `APPROVAL_DENIED` tool results. This is a policy
  boundary inside an isolated workspace, not a sandbox in the DSH sense.
- **Secret handling:** `DEEPSEEK_API_KEY` is read from the environment only, never journaled or
  prompted, and scrubbed (with `DSH_*`/`LIN_*` and token/secret/password/API-key names) from tool
  subprocess environments.
- **Untrusted data:** tool output, files, and model output are treated as data; the system prompt
  states the data-not-orders rule and tools never evaluate model text or shell-construct argv arrays
  (`pwsh` is a separate intentional shell surface behind the allowlist).
- **No network except the gateway:** no web tools, no ports, no telemetry.

## What is not implemented (next milestones)

- Interactive approval prompts and a real TUI; only the line REPL and the non-interactive
  allowlist exist.
- Compaction/checkpoint tools, context map/budget meter, memory SQLite injection, skills catalog,
  schedules, background jobs, subagents, `todo`, `present`, web search/fetch, images.
- DSH interop drill: DSH reading/resuming a `lin`-written session (and vice versa), and
  cross-implementation lease contention against a live DSH writer.
- Provider retries/backoff/idle timeout; cost meter; credential-store integration; model catalog.
- Torn-frame salvage of complete events; session segment volumes for chat sessions.

## How to run against a real key later

```powershell
cd tools\lin
go build -o lin.exe .\cmd\lin
$env:DEEPSEEK_API_KEY = '<key>'               # never write it into the workshop
lin chat --headless --json --home D:\lin-workshop\home --max-turns 4 `
  "Read AGENTS.md, list the files in the workspace, and summarize them"
# acceptance oracle on the journal just written:
lin journal inspect D:\lin-workshop\home\sessions\...\session.v4.jsonl.zstd
lin journal verify  D:\lin-workshop\home\sessions\...\session.v4.jsonl.zstd --require-complete
```

Start with `--effort off` for cheap smoke turns, then `--effort high` (the default) for real work.
Keep the workshop home separate from the live home; the fence refuses overlap before anything is
created.

## Acceptance evidence (this milestone branch)

### Gates

```text
gofmt -l .            # no output (excluding vendored code)
go vet ./...          # ok
go test ./...         # all packages ok:
  cmd/lin             ok (acceptance CLI tests + M0 live-journal read-only copies)
  internal/chat       ok
  internal/gateway    ok
  internal/journal    ok
  internal/tools      ok
```

No test opens a socket beyond `net/http/httptest` loopback; no `DEEPSEEK_API_KEY` real value is
used (tests set a dummy), so there is no API spend in the suite.

### A real CLI turn, verified by the M0 oracle

A mock Messages endpoint (loopback) served one thinking + `tool_use` response and one text
response; the built binary ran for real:

```text
lin chat --headless --json --home <temp>\home --base-url http://127.0.0.1:<port> \
         --session-id session-smoke-1 --max-turns 4 "Print the smoke marker with the read-only shell."
```

Projection (13 events; excerpt):

```json
{"cwd":"...\\home\\workspace","sessionId":"session-smoke-1","type":"session"}
{"phase":"turn_start","turn":1,"type":"status"}
{"phase":"step_start","step":1,"turn":1,"type":"status"}
{"text":"Use the read-only shell.","type":"thinking"}
{"callId":"call_smoke","input":{"command":"Write-Output LIN_SMOKE_MARKER",...},"tool":"pwsh","type":"tool_call"}
{"callId":"call_smoke","result":"exit code: 0\n...\nLIN_SMOKE_MARKER\r\n...","status":"completed","type":"tool_result"}
{"phase":"step_end","step":1,"turn":1,"type":"status","usage":{"inputTokens":15,"outputTokens":20,"totalTokens":99,"cacheReadTokens":64}}
{"text":"Smoke test complete: LIN_SMOKE_MARKER","type":"text"}
{"phase":"turn_end","reason":{"kind":"completed"},"turn":1,"type":"status"}
{"reason":{"kind":"completed"},"sessionId":"session-smoke-1","text":"Smoke test complete: LIN_SMOKE_MARKER","type":"final"}
```

The journal it wrote:

```text
lin journal verify <home>\sessions\--C-Users-...-home-workspace--\session-smoke-1\session.v4.jsonl.zstd --require-complete
file:                  ...\session.v4.jsonl.zstd
encoding:              zstd
bytes:                 6680
frames:                17 complete
torn-tail:             none
header:                type=session version=4 id=session-smoke-1 createdAt=... isSeeded=false delegationDepth=0
seq-contiguity:        ok 0..15 (16 events)
RESULT:                VERIFIED
```

(The 17th frame is the header frame; one frame per append batch, all checksum-validated. The
session had two steps and one `pwsh` call, so 16 rows: 1 turn/start + 2 steps × (step/start,
request/header, request/context, assistant/message, [tool call/result], step/end) + system/user
rows + turn/end.)

### Test-level acceptance

- `cmd/lin` `TestChatHeadlessEndToEndAndJournalVerify`: a full mock turn, `final.reason.kind ==
  completed`, the projection carries the shell marker in `tool_result`, the journal passes
  `lin journal verify --require-complete` *through the CLI*, then a second invocation with the
  same `--session-id` resumes: seq stays contiguous, the second request replays the durable
  history (`user,assistant,user,assistant,user`), and verify still passes.
- `internal/chat` tests cover: resume seq continuation, interrupted-turn healing, torn-tail
  repair, malformed SSE → durable turn error + nonzero exit, `APPROVAL_DENIED` tool round trip,
  `--max-turns` failure, JSON projection order and bounding, plain headless vs REPL output.
- `internal/journal` `writer_test.go`: frame-per-batch and checksum validity, resume seq,
  torn-tail truncation, lease contention, case-folding semaphore-name contract, live-path
  refusal, unknown-event round trip.
- `internal/gateway` tests: wire projection, SSE translation with thinking signatures and cache
  usage, and eight classified failure cases.

## Remaining work (recommended order)

1. DSH interop drill: write with `lin`, read/resume with `dsh --profile headless` in the
   workshop home, then the reverse; prove the lease excludes a live DSH writer.
2. Interactive approvals + TUI v1 (streaming text, tool lines, session picker).
3. Compaction checkpoint tools and a token budget meter, then read-only living-memory injection.
4. Jobs and subagents, then schedule/skills/todo, then the memory/VS sidecars (M2 plan).
5. If the journal writer is to replace M0 single-file archives later, adopt the segment layout
   for chat sessions too (manifest + frame-aligned volumes).

## M2 update (branch `lin/m2-coexistence`)

Item 1 above was delivered in M2: the installed Harness reader/writer accept a `lin`-written v4
journal (including the resume-side `checkSessionLog` validation), `lin journal verify` +
`lin chat --resume` load and append to a real DSH journal, and a two-process drill proves the two
writers exclude each other on the same kernel lease in both directions. One writer change was
required: a v4 `tool/result` message must carry `source.callId` equal to `message.toolCallId`
(M1 wrote only `toolCallId`). The tool version is `0.3.0` on that branch. Evidence, the results
matrix, and the remaining gaps before a shared live home are in
[M2-COEXISTENCE.md](M2-COEXISTENCE.md).
