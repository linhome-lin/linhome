# M4 — the shipped DSH web server on an isolated home: a `lin` session listed and opened over HTTP

Status: milestone note for M4 on branch `lin/m4-web-drill` (base `lin/m3-ui-resume` @ `962eeeba`),
tool version `0.4.0` (no Go writer change in this milestone). This closes the first hop of M3 gap 1 /
M3 §7 step 2 — **the shipped `dsh web` server started against a throwaway home, with the browser auth
and SessionController read API exercised over HTTP for a session written by `lin`** — while keeping the
browser render, an actual credentialed resume turn, and shared-home coexistence explicitly out of scope.
The drill harness is [`tools/m4/run-m4-web-drill.ps1`](../tools/m4/run-m4-web-drill.ps1) (see
[`tools/m4/README.md`](../tools/m4/README.md)); acceptance evidence below was produced on 2026-12-13
against the installed harness `0.2.3-alpha.4` at `C:\Linhome\app` with Node `v24.21.0`
(`C:\Linhome\runtime\node.exe`).

Safety record for the acceptance run in this note: the live home `C:\Linhome\home` was only **read**
(listings and hashes; one journal copied out). Every write happened under the gitignored temp root
`D:\Lin_projects\worktrees\lin-m4\tmp-home\run-20261213-154601`. No live DSH process was started,
attached, signalled, or restarted; port **5363 was never used** (the test server bound an OS-assigned
loopback port); no provider API was contacted — `lin`'s mock turn served the Messages wire on loopback,
the isolated home carries no provider credential, and the read API never activated an Agent. The test
server tree was killed by PID and its port verified closed. The live `5363` listener (pid 21468), the
live profile, and the hashed live-home files were identical before and after the drill.

---

## 0. TL;DR

| # | Claim | Result |
|---|---|---|
| 1 | The shipped `dsh web` boots on a **brand-new isolated home** (temp `DSH_HOME`, no live profile, no credentials, all inherited `DSH_*`/provider env scrubbed) | **proven** — token URL in 2.6 s, stderr clean, every composition entry activated |
| 2 | The browser-auth contract works over plain HTTP: root token exchange (`303` + v1 Cookie) and `/connect` API exchange (`302` + v2 Cookie); unauthenticated / bad-token requests are refused | **proven** — `303`/`302` with `dsh-auth-*` cookies; `401` for no Cookie, wrong token, unauthenticated `/api`; `403` for a non-loopback `Host` |
| 3 | The shipped SessionController lists a **`lin`-written session** from that home: `POST /api/session/list` returns its row with the recorded cwd/format | **proven** — row `session-m4-web-drill`, `formatStatus: current`, cold (`agentAvailable:false`, `running:false`) |
| 4 | The session **opens read-only**: `session/projections`, `session/state`, `session/events` return the UI-facing metadata and the full transcript, cut at the journal end | **proven** — title `"Run the read-only shell smoke"`, preset `standard`, model `deepseek-official/deepseek-flash/high`, permission `workspace-write`, cwd; state cursor 20/idle; 21/21 events |
| 5 | The same read drill works for a **native DSH-written journal copy** (control) | **proven** — continuable subagent session `2821cfef-…`, 297/297 events through the durable subagent address, preset `standard` |
| 6 | No model turn, no provider call, no Agent activation happened | **proven** — no `session/prompt`, cold/idle state, `agentAvailable:false`, no provider traffic in the isolated log; the isolated home has no provider credential |
| 7 | A second DSH can run beside the live one without touching it | **proven for the read window** — separate PID, separate loopback port, temp profile from the shipped template, live 5363 pid unchanged; shared-home writes/soak are still §11 |
| 8 | Browser UI render / live resume turn / WebSocket follow stream | **not claimed** — see §11 |

Result: `90 passed, 0 failed`, exit 0, 8.3 s wall clock for the whole drill.

---

## 1. Why this drill

M3 proved the layers **below** `SessionController` on copies: the shipped reader/open/validation path,
the projection registry with the shipped `agentPreset`/`modelSelection`/`title` definitions, packed
assistant streams, and balanced history. The remaining M3 gap was exactly the one hop M3 could not take
offline: *the shipped web engine itself* — its profile composition, auth endpoints, Remote transport,
and `SessionController` service graph — reading a `lin` journal from a home it actually launched on.

This drill takes that hop in the safest possible order from M3 §7: a **separate isolated `dsh web`**, a
temp `DSH_HOME`, an OS-assigned loopback port, no credential, no model turn, then kill and discard. It
stops at the HTTP response — the rendered browser page, the live WebSocket `session/follow` stream, and
a credentialed continuation are the next drills (§11).

---

## 2. Isolation contract

| Surface | Value in the drill | Why it is safe |
|---|---|---|
| `DSH_HOME` | `<worktree>\tmp-home\run-<timestamp>\home` (gitignored `/tmp-home/`) | brand-new home; no live session, profile, cache, or credential is read |
| `DSH_PROFILE_DIR` | `<temp-home>\profiles\web` | the boot **initializes** it from the shipped `web` template (`@deepseek-ai/dsh-base`, `@deepseek-ai/dsh-web-app`); the live profile's local plugins are not read |
| credentials | every inherited `DSH_*` and provider-credential env var scrubbed; temp home gets its own `.credentials.yaml` (a new signing record) | no live key, no account token; model routes have nothing to call |
| sessions | a fresh `lin chat` journal copied in, plus one native DSH journal copied **read-only** from the live sessions root | copies only; the copies' SHA-256 is asserted unchanged after the reads |
| port | `--host 127.0.0.1 --port 0`, OS-assigned; parsed from the printed URL | 5363 is refused if requested and asserted not bound |
| browser | `--no-open` | no window, no browser automation |
| lifetime | one owned process tree, killed by `taskkill /PID x /T /F`; port close and process death asserted | no second home is left running |

The boot itself materializes the isolation: `home\profiles\web\package.json` in the temp root lists only
the two shipped bundles, and the temp `.credentials.yaml` hash differs from the live one (both asserted).

---

## 3. Exact commands

### 3.1 Prerequisites

Go 1.27+ (only to `go build` the existing `lin` writer), Node 24+ (`C:\Linhome\runtime\node.exe`),
`curl.exe` on `PATH`, and an installed DSH tree (`C:\Linhome\app`, override `-DshApp`/`DSH_APP`).
A live DSH on 5363 is *not* required, but when present the drill proves it untouched.
No network and no spend.

### 3.2 One-command rerun

```powershell
# from the worktree root
powershell -File tools/m4/run-m4-web-drill.ps1                     # temp root: .\tmp-home\run-<timestamp>
powershell -File tools/m4/run-m4-web-drill.ps1 -CleanWorkRoot      # remove the temp root after the run
powershell -File tools/m4/run-m4-web-drill.ps1 -WorkRoot D:\Lin_projects\worktrees\lin-m4\tmp-home\run-manual
powershell -File tools/m4/run-m4-web-drill.ps1 -LinJournal <session.v4.jsonl.zstd> `
                                               -ControlJournal <session.v4.jsonl.zstd>   # reuse evidence journals
```

Exit 0 only when every check passed. The full log is written to `<WorkRoot>\evidence.txt` and raw
request/response traces to `<WorkRoot>\evidence\`; the run prints `EVIDENCE_FILE=...` last.

| Parameter | Default | Meaning |
|---|---|---|
| `-WorkRoot` | `<repo>\tmp-home\run-<yyyyMMdd-HHmmss>` | temp root under the checkout (asserted) |
| `-DshApp` / `-NodePath` | `C:\Linhome\app` / `C:\Linhome\runtime\node.exe` | installed tree / runtime |
| `-LiveHome` | `C:\Linhome\home` | live home; read-only |
| `-LinJournal` | *(generate)* | reuse a fine `lin` journal instead of a fresh mock turn |
| `-ControlJournal` | *(pick)* | override the native DSH control journal |
| `-Port` | `0` | 5363 is rejected |
| `-TimeoutSeconds` | `180` | URL-line deadline |
| `-CleanWorkRoot` | off | replace a non-empty `-WorkRoot` at the start and remove the temp root after the evidence path is printed (default `run-*` dirs; an explicit `-WorkRoot` is removed too) |

### 3.3 What the script does, in order

1. **safe snapshot** — live `5363` listener pid, SHA-256 of live `.credentials.yaml`, `AGENTS.md`,
   `profiles\web\package.json`, `profiles\web\cordis.patch.yml`, session-tree fingerprint, live `bin.js web`
   node processes. Refuses a work root under the live home or port 5363.
2. **build** — `go build -o lin.exe ./cmd/lin`, `go build -o linmock.exe ./cmd/linmock` in `tools/lin`.
3. **lin session** — `lin chat` against the loopback mock; `lin journal verify --require-complete` and
   `lin journal inspect --json` validate the fresh journal (21 events, header preset `standard`).
4. **temp home** — copies the lin journal into `<temp-home>\sessions\<project-key>\<session-id>\` and one
   complete native DSH journal from the live sessions root into the same layout (**never a flat file** —
   see §10.1), then hashes both copies.
5. **server** — starts the shipped `dsh web` with the isolated env (below), parses the printed token URL,
   asserts the listener/pid/port, and asserts the temp profile/credential are the shipped ones.
6. **HTTP drill** — browser auth (§5) and the SessionController Remote API (§6) for both sessions (§7);
   serves the authenticated index; checks request trust negative.
7. **kill** — process-tree kill, process-gone and port-closed assertions, live-listener equality.
8. **post-safety** — live hashes unchanged, copied journals unchanged, no provider traffic, live session
   tree fingerprint recorded (the live DSH may keep writing its *own* sessions; see §9.2).

### 3.4 The server command the drill runs

```powershell
$env:DSH_HOME         = '<temp-root>\home'
$env:DSH_PROFILE_DIR  = '<temp-root>\home\profiles\web'
$env:DSH_TELEMETRY_DISABLED = '1'
# (all inherited DSH_*/provider-credential variables removed for the child)

C:\Linhome\runtime\node.exe C:\Linhome\app\apps\cli\lib\bin.js web `
    --host 127.0.0.1 --port 0 --no-open
```

stdout carries exactly the startup entry line:

```text
dsh web: http://127.0.0.1:9464/?token=<43-char base64url launch token>
```

---

## 4. Boot evidence (the isolated home is a real, healthy composition)

From the acceptance run (`tmp-home\run-20261213-154601`):

```text
env: scrubbed 8 inherited DSH_*/credential variable(s) for the test subject
DSH_HOME=D:\Lin_projects\worktrees\lin-m4\tmp-home\run-20261213-154601\home
DSH_PROFILE_DIR=D:\Lin_projects\worktrees\lin-m4\tmp-home\run-20261213-154601\home\profiles\web
started shipped web server pid=19328 (port requested 0)
server URL line reached after 2,9s: http://127.0.0.1:9464/?token=<redacted>
temp profile bundles: @deepseek-ai/dsh-base, @deepseek-ai/dsh-web-app
server stderr: (empty)
PASS  the shipped composition activated every entry (no "did not activate")
```

The temp home the boot created:

```text
home\
  .credentials.yaml                 # fresh signing record, different hash from the live one
  profiles\web\                     # initialized from the shipped web template
    package.json                    # dsh.profile.bundles = [base, web-app]
    cordis.patch.yml, cordis.yml, pnpm-workspace.yaml
  sessions\<project-key>\<session-id>\session.v4.jsonl.zstd
  storages\workspace.json
```

Whole drill wall clock: **8.3 s** (Go build cached, mock turn, boot, 13 HTTP exchanges, kill).

---

## 5. HTTP contract 1 — browser authentication

The launch token is printed once by the server on stdout (the drill parses it from the URL line and
never writes it to human-readable evidence). Two exchanges are exercised.

### 5.1 Unauthenticated requests are closed

```text
GET /                              -> 401 text/html      "Connect to this Host" page (12,130 B)
GET /?token=<wrong-token>          -> 401 text/plain      "dsh web authentication required; reopen the URL printed by dsh web."
POST /api/session/list (no Cookie) -> 401 text/plain      "unauthorized"
```

### 5.2 Root exchange — the browser contract (`303` + v1 Cookie)

```http
GET /?token=<launch-token> HTTP/1.1
Host: 127.0.0.1:9464

HTTP/1.1 303 See Other
cache-control: no-store
location: ./
referrer-policy: no-referrer
set-cookie: dsh-auth-<authority-hash>=v1.<payload>.<signature>; Max-Age=2592000; Path=/; Expires=...; HttpOnly; SameSite=Strict
```

The `v1` payload binds the authority (`127.0.0.1:9464`) and issue/expiry times; the Cookie is HttpOnly
and SameSite=Strict. `curl -c` stores it and every later `/api` request is authenticated by it.

### 5.3 API exchange — the API caller contract (`302` + v2 Cookie)

```http
GET /connect?token=<launch-token>&interactions=answer HTTP/1.1
Host: 127.0.0.1:9464

HTTP/1.1 302 Found
cache-control: no-store
location: ./api/remote.mux
set-cookie: dsh-auth-<authority-hash>=v2.<payload>.<signature>; Max-Age=2592000; Path=/; HttpOnly; SameSite=Strict
```

The v2 payload names a fresh API Peer id (a Cookie from `/connect` outlives the HTTP call and is revoked
when its API socket closes; the drill never opens the socket). The drill proves **both** Cookies
authenticate unary `/api` calls — the SessionController list below succeeds with the browser v1 Cookie
and, in a separate call, with the `/connect` v2 Cookie.

---

## 6. HTTP contract 2 — the SessionController Remote API

### 6.1 Envelope and endpoint naming

Unary Remote calls are `POST /api/<namespace>/<method>` with a Connection envelope whose `payload` holds
exactly one plain-object `args` field. The argument names are the **Host method's parameter names** (not
the wire type names): `session/list` takes `_request`, every other method here takes `request`. `rpcId`
is echoed in the `server-response` envelope.

```json
{"type":"client-request","rpcId":"<uuid>","method":"session/list","payload":{"args":{"_request":{}}}}
```

The service is `sessionController` (`namespace: "session"`), so `list`, `projections`, `state`, `events`
are the endpoints exercised. Stream methods (`follow`, `control`, `observeState`, …) are WebSocket logical
streams on `/api/remote.mux`, not unary POSTs (§11).

### 6.2 `session/list` — the `lin` session is listed

```json
{"type":"client-request","rpcId":"dac07bc7-…","method":"session/list","payload":{"args":{"_request":{}}}}
```

```json
{"type":"server-response","rpcId":"dac07bc7-…","result":{"ok":true,"value":{"items":[
  {"sessionId":"session-m4-web-drill",
   "updatedAt":1797165963602,
   "agentAvailable":false,"formatStatus":"current","running":false,"blank":false,
   "cwd":"D:\\Lin_projects\\worktrees\\lin-m4\\tmp-home\\run-20261213-154601\\lin-workshop\\workspace"},
  {"sessionId":"2821cfef-c30b-402f-8897-dee41d2de7bf",
   "updatedAt":1797161285200,
   "agentAvailable":false,"formatStatus":"current","running":false,"blank":false,
   "parentSessionId":"session-2ddaf627-61ed-4035-b1d2-50339b9de82c",
   "origin":"subagent",
   "cwd":"D:\\Projects\\LLM\\Hardness\\dsh-vs"}
]}}}
```

Two rows, both cold (`agentAvailable:false`, `running:false`) — the list read activates nothing. The
`lin` row carries the header cwd recorded by the Go writer and `formatStatus:current`; the control row
carries its durable parent and subagent origin. There is **no `projections` hint block on these cold
rows** in a fresh home: the list takes summary hints from the persisted projection cache, which a
throwaway home has not warmed yet (§10.2). The UI-facing values come from `session/projections` below.

### 6.3 `session/projections` — title / preset / model picker / permission badge / cwd

```json
{"type":"client-request","rpcId":"45edf0a0-…","method":"session/projections",
 "payload":{"args":{"request":{"sessionId":"session-m4-web-drill"}}}}
```

Response (`result.value`, `kind` `sequenced`, cut at the journal end):

```json
{"kind":"sequenced","asOfSeq":20,"values":{
  "title":"Run the read-only shell smoke",
  "agentPreset":"standard",
  "modelSelection":{
    "lastUsed":{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"high"},
    "next":{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"high"}},
  "permissions":{"currentValue":"workspace-write"},
  "workingDirectory":"…\\run-20261213-154601\\lin-workshop\\workspace",
  "sessionStats":{"turns":1,"steps":2,"llmMs":15,"toolMs":203,"ttftSteps":2},
  "contextPressure":{"pressureTokens":40,"projectedTokens":56,"contextWindow":1048576},
  "turnOutline":[{"turn":1,"seq":4,"prompt":"Run the read-only shell smoke marker and report i…",
                  "response":"Offline M2 mock turn complete."}]
}}
```

`asOfSeq` equals the lin journal's last seq (20), and title/preset/model/permission/cwd are exactly the
M3 writer's recorded values — this is the read the web list row, model picker, and permission badge
paint from, produced by the **live** shipped projection registry rather than a test registry.

### 6.4 `session/state` — cold and idle at the journal end

```json
{"type":"client-request","rpcId":"626c58eb-…","method":"session/state",
 "payload":{"args":{"request":{"sessionId":"session-m4-web-drill"}}}}

{"type":"server-response","rpcId":"626c58eb-…","result":{"ok":true,
 "value":{"cursor":20,"active":false,"running":false,"queue":null,"pendingInput":[]}}}
```

Cursor 20 = the log end; `active:false`, `running:false`, `queue:null` prove no Agent was resumed and no
model step could have been issued.

### 6.5 `session/events` — the full transcript opens

```json
{"type":"client-request","rpcId":"b235e171-…","method":"session/events","payload":{"args":{"request":
  {"address":{"kind":"session","sessionId":"session-m4-web-drill"}}}}}
```

Response summary: `cursor:20`, `hasMore:false`, **21 records** (all events of the 21-event journal),
`{type:"event", event:{type,seq,time,data}}` each. Event histogram:

```text
model/selection ×1, sandbox/mode ×1, approval/policy ×1, permission/preset ×1,
turn/start ×1, step/start ×2, system/message ×1, user/message ×1, session/title ×1,
request/header ×2, request/context ×2, assistant/message ×2, tool/call ×1,
tool/result ×1, step/end ×2, turn/end ×1
```

The page starts on the creation state row, contains the human prompt and the tool round-trip, and ends on
a closed `turn/end`; the mock answer/tool marker strings are present in the replayed record data. This is
the transcript a web resume would render.

### 6.6 Request trust — a non-loopback Host is refused

```text
GET /  with  Host: evil.example   -> 403 Forbidden  (body "forbidden")
```

The ServerConnection source policy (Host/Origin trust on top of the loopback bind) refuses the request
even though the TCP connection is loopback; the drill also proves the authenticated index is allowed.

### 6.7 The browser shell is served (below the render)

```text
GET /  with the browser v1 Cookie -> 200 text/html, 48,162 bytes
```

The body carries the boot markers `__DSH_BOOT__`, `__DSH_BOOT_READY__`, `__DSH_CONTACT_CONFIG__`,
`__DSH_DIRECTORY_PICKER_BACKEND__`, `__DSH_REMOTE_ACCESS__`. The page is the real web app shell; its
JavaScript render is not executed here (§11).

---

## 7. Control — a native DSH-written journal through the same API

The control is the smallest complete, quiet, non-blank journal the drill found in the live sessions root
(100 KiB–2 MiB, verified with `lin journal verify --require-complete`), copied read-only:
`2821cfef-c30b-402f-8897-dee41d2de7bf`, a **continuable subagent session** (`delegationDepth:1`,
`origin:subagent`, parent `session-2ddaf627-…`, cwd `D:\Projects\LLM\Hardness\dsh-vs`, 297 events,
preset `standard`).

Same read drill, all green:

| Read | Result |
|---|---|
| `session/list` row | listed once, cwd recorded, `formatStatus:current`, cold; `parentSessionId` + `origin:subagent` carried |
| `session/projections` | `kind:sequenced`, `asOfSeq:296`, `agentPreset:"standard"`, `workingDirectory` = recorded cwd, 1 turn / 31 steps; `title:null` because this native log has no `session/title` row (M3's reverse drill wrote one only on its copy) |
| `session/state` | `cursor:296`, `active:false`, `running:false` |
| `session/events` | addressed as a durable child (`{kind:"subagent", parentSessionId:…, childSessionId:…, mode:"unknown"}`) → `cursor:296`, 297/297 records, ends on a completed turn |

The subagent address contract was checked while building the drill: `mode:"one-shot"` against a
continuable session is refused with `subagent/unauthorized` ("subagent mode does not match the supplied
address"), while the truthful `mode:"unknown"`/`continuable` read succeeds. The drill derives the
address from the list row's `parentSessionId`, so it does not hardcode the child mode.

---

## 8. Results matrix

Legend: **✓** proven by this drill; `~` observed and documented but not asserted as a pass condition;
— not exercised.

| Seam / contract | Result | Evidence |
|---|---|---|
| Shipped `dsh web` boots on a fresh temp home, shipped web-template profile only | ✓ | token URL 2.6 s, stderr empty, bundles `[base, web-app]`, temp credentials differ from live |
| Browser root token exchange (`303` + v1 Cookie) | ✓ | §5.2 |
| API token exchange (`/connect`, `302` + v2 Cookie) and unary auth with both Cookies | ✓ | §5.3, §6.2 |
| Unauthenticated / bad-token / no-Cookie refusals | ✓ | `401` ×3 |
| Request trust refuses a foreign Host | ✓ | `403` |
| `session/list` discovers the `lin` session with recorded cwd/format | ✓ | §6.2 |
| `session/projections` yields title `Run the read-only shell smoke` + preset `standard` | ✓ | §6.3 |
| model picker values (`deepseek-official`/`deepseek-flash`/`high`) | ✓ | §6.3 |
| permission badge (`permissions.currentValue = workspace-write`) | ✓ | §6.3 |
| passive state cut at the journal end, idle | ✓ | §6.4 |
| full transcript open (21/21 events, closed turn, packed assistant stream replayed) | ✓ | §6.5 |
| native DSH-written control journal listed/opened (297/297) | ✓ | §7 |
| browser shell served with boot payload markers | ✓ | §6.7 |
| no Agent activation / no model turn / no provider traffic | ✓ | cold rows, idle state, isolated log, no `session/prompt` |
| server tree killed, port closed, live 5363 untouched | ✓ | §9.2 |
| live home files byte-identical (hashes) | ✓ | §9.2 |
| session-list rows carry projection hints in a cache-less home | ~ | absent (documented §10.2); API values read separately |
| browser UI **render** (JS boot, workspace/session switcher, transcript painting) | — | §11.1 |
| actual credentialed resume turn (`session/prompt`) | — | §11.2 |
| WebSocket `session/follow` / `session/control` stream | — | §11.3 |
| shared live home / lease timing soak | — | §11.4 |

---

## 9. Evidence (acceptance run)

### 9.1 Checks, ids, counts

```text
checks: 90 passed, 0 failed          (exit 0; 8.3 s wall clock)
lin session:      session-m4-web-drill, 21 events, header preset standard,
                  cwd <run>\lin-workshop\workspace,
                  copy sha256 A1471EDB… (unchanged after the reads)
control session:  2821cfef-c30b-402f-8897-dee41d2de7bf, 297 events, delegationDepth 1,
                  origin subagent, copy sha256 508F813E… (unchanged after the reads)
server:           pid 19328, 127.0.0.1:9464, boot 2.9 s
kill:             pid tree {19328, 21280}, port 9464 closed, process gone,
                  live 5363 still pid 21468, no extra bin.js web node process
safety:           live hashes identical, live session tree 14 files / 38,852,290 bytes
                  before and after, no provider traffic in the isolated log
evidence:         <work root>\evidence.txt + 60 raw request/response files in <work root>\evidence\
```

The `evidence\` directory holds the exact artifacts quoted in §5–§7: `rpc-*.req.json` /
`rpc-*.resp.json`, `http-*.headers.txt` / `.body`, `index.html`, cookie jars, mock and server logs.
Cookie jars and the raw stdout log contain this dead process's launch token / signed Cookies — they are
temp-only and never committed (the temp root is gitignored; use `-CleanWorkRoot` or delete it).

### 9.2 Safety proof in detail

| Claim | Check |
|---|---|
| live DSH process untouched | `5363` listener pid **21468** before and after; start time unchanged; the test pid (19328) is a different process and the drill never signals 21468 (hard guard in `Stop-ProcessTree`) |
| live home not written | SHA-256 identical before/after for `.credentials.yaml`, `AGENTS.md`, `profiles\web\package.json`, `profiles\web\cordis.patch.yml`; the drill only lists/hashes/copies from the live tree |
| live sessions tree not read beyond a copy | one quiet journal copied; session-tree fingerprint recorded, not asserted, because the live DSH legitimately appends its own attached sessions while it runs (in this 8 s window it did not change: 14 files / 38,852,290 bytes both times) |
| isolated home is separate | temp profile `[base, web-app]` vs live profile's local plugins; temp `.credentials.yaml` hash ≠ live; all inherited `DSH_*`/credential env scrubbed (8 variables) |
| no port collision | requested `--port 0`; parsed 9464 ≠ 5363; listener owned by the test pid |
| no model/provider call | `lin` turn served by loopback `linmock` with a dummy key that never leaves the process; isolated home has no provider credential; list rows `agentAvailable:false`, state `active:false`; no `session/prompt`, no `api.deepseek.com`/`model listing` in the isolated log |
| cleanup | `taskkill /T /F` on the owned tree, process-gone + port-closed asserted, no extra `bin.js web` node remains |

---

## 10. What the drill discovered besides the pass

### 10.1 A flat session file silently degrades the composition — and the URL still prints

While building the drill, one controlled variant copied the lin journal **flat** into
`<temp-home>\sessions\session-m4-web-drill\session.v4.jsonl.zstd` instead of the
`sessions\<project-key>\<session-id>\` layout. The shipped server still booted, still printed a token
URL, and still served auth/index — but stderr showed:

```text
dsh: warning: 3 entries did not activate
workspace (@deepseek-ai/dsh-workspace): Error: session artifact "…\sessions\session-m4-web-drill\session.v4.jsonl.zstd" uses the unsupported flat-file layout; use a separate root or move it into a project/session directory before loading
session-controller (@deepseek-ai/dsh-api-session-controller): pending (waiting for service: workspaceRegistry)
workspace-controller (@deepseek-ai/dsh-api-workspace-controller): pending (waiting for service: workspaceRegistry)
```

and the first `session/list` call returned:

```json
{"ok":false,"error":{"code":"gateway/service-unavailable",
 "message":"typert gateway: session/list: active Service \"sessionController\" is unavailable","details":{}}}
```

Two consequences are baked into the drill: it always copies the `lin` journal into the **project/session
layout** (the `dsh-workspace` scanner treats a flat session file as an unsupported legacy artifact), and
it asserts **full activation** (`no "did not activate"`) plus a working `session/list` rather than
trusting a printed URL as a healthy boot. For anyone adding sessions to a home by hand: keep the
`sessions\<project-key>\<session-id>\session.v4.jsonl.zstd` layout — `lin chat --home <home>` already
writes it correctly.

### 10.2 Cold list rows carry no projection hints in a fresh home

`session/list` serves summary projection hints from the persisted projection cache
(`sessionProjectionCache.cachedSnapshot` / `cachedPredecessorTitle`). A brand-new isolated home has no
cache rows, so the list row is complete for identity/cwd/format but has **no `projections` block** until
a view folds it. The web client then reads `session/projections` per opened session (verified here) and
the hint appears once the cache is warm in a real home. This is a cold-home fact, not an API gap: the
projection endpoint returned the full expected values on the first read.

---

## 11. Remaining gaps

1. **Browser UI render not executed.** The drill proves HTTP/API below the browser: authenticated index
   (200, real shell with `__DSH_BOOT__` payload, 48 KB), auth cookies, request trust, and every read the
   page performs. It does **not** run the page's JavaScript (no browser automation), so workspace list
   rendering, transcript painting, badges, and resume-button wiring remain unverified.
2. **No actual resume turn.** No `session/prompt` is sent and no Agent is activated: the drill proves
   list/open/projections/state/events cold reads and (offline, M3) a balanced closed history. A real
   resume would activate the agent and resolve the recorded provider route, which needs a **credentialed
   isolated home** (e.g. `deepseek-account` or a test key) — that spend is deliberately out of scope here.
   `lin --provider deepseek-account` exists for that deployment choice.
3. **WebSocket streams not attached.** `session/follow` (the actual web resume stream), `session/control`,
   `observeState`, `observeEvent`, `session/follow` assistant-stream frames live on `/api/remote.mux`.
   The drill proves the mux endpoint/cookie contract (`/connect` → `302 ./api/remote.mux` + v2 Cookie) but
   never upgrades a socket. That is the next drill after a render drill.
4. **Shared live home / coexistence not drilled.** This is a copy-only, isolated-read drill. Writing a
   `lin` session into the live home, or a live DSH resuming it under the shared lease, remains M2 §7
   step 4 work (the M2 lease drill covers the primitive offline).
5. **Session-list hints need a warm cache** (§10.2) — expected web behavior, but worth confirming in a
   live-home render drill.
6. **Torn-tail asymmetry and POSIX lease** remain M2/M3 gaps, untouched.
7. **Version pin.** Acceptance is against DSH `0.2.3-alpha.4` (`C:\Linhome\app`, Node v24.21.0). DSH is
   alpha; re-run `tools/m4/run-m4-web-drill.ps1` (and the M2/M3 gates) after every upgrade.
8. **Token hygiene.** The launch token and signed Cookies for the test process are captured in the temp
   evidence directory (dead process, temp home). Do not archive a run's evidence directory to a shared
   place without scrubbing `evidence\*.headers.txt`, `evidence\*.out.log`, and the cookie jars first.

---

## 12. What changed on this branch

| Path | Change |
|---|---|
| `tools/m4/run-m4-web-drill.ps1` | New rerunnable end-to-end drill: safe snapshot → build lin → mock turn → isolated temp home → shipped `dsh web` → HTTP auth/API read drill (lin + native DSH control) → process-tree kill → safety hashes; 89 checks, `evidence.txt` + raw traces. |
| `tools/m4/README.md` | Harness reference (what it proves, how to run, what it deliberately does not touch). |
| `docs/M4-WEB-DRILL.md` | This milestone record. |
| `.gitignore` | Ignore `/tmp-home/` — the drill's temp home, profile, sessions, logs, and evidence. |

Not changed: `tools/lin` (no Go writer change; `gofmt`/`go vet`/`go test` state is the M3-green branch
base), the live home/install, the M3 harness, and the journal format.

---

## 13. Manual reproduction (single steps)

The script is the supported path; these are the exact pieces for a hand drill.

```powershell
# 1) a fresh lin session against the loopback mock (never a provider)
cd tools\lin
go build -o lin.exe ./cmd/lin; go build -o linmock.exe ./cmd/linmock
$mock = Start-Process .\linmock.exe -ArgumentList '-script','tool-then-text' -PassThru -RedirectStandardOutput mock.out
# wait for "MOCK_URL=..." in mock.out, then:
$env:DEEPSEEK_API_KEY = 'offline-m4-mock-key'
.\lin.exe chat --headless --json --home ..\..\tmp-home\run-manual\lin-workshop `
  --base-url $mockUrl --session-id session-m4-web-drill --max-turns 4 `
  "Run the read-only shell smoke marker and report it."
.\lin.exe journal verify <journal> --require-complete

# 2) isolated home: copy <lin-home>\sessions\* into <temp-home>\sessions\ (project/session layout!)

# 3) shipped web server
$env:DSH_HOME = '<temp-home>'
$env:DSH_PROFILE_DIR = '<temp-home>\profiles\web'
$env:DSH_TELEMETRY_DISABLED = '1'
C:\Linhome\runtime\node.exe C:\Linhome\app\apps\cli\lib\bin.js web --host 127.0.0.1 --port 0 --no-open
# parse "dsh web: http://127.0.0.1:<port>/?token=<token>"

# 4) browser auth + one read
curl.exe -s -o NUL -D headers.txt -c cookies.txt "http://127.0.0.1:<port>/?token=<token>"   # 303
curl.exe -s -b cookies.txt -H "content-type: application/json" --data-binary '@list.json' `
  "http://127.0.0.1:<port>/api/session/list"
# list.json: {"type":"client-request","rpcId":"<uuid>","method":"session/list",
#            "payload":{"args":{"_request":{}}}}

# 5) kill only the server PID tree, then re-check port 5363 and the live home
taskkill /PID <server-pid> /T /F
```

---

## 14. Milestone position

With M1 (`lin` writer), M2 (journal/read/write/lease seam), M3 (web-session state rows + below-controller
read path), and now M4 (the shipped web engine on an isolated home over HTTP), the migration path left in
`docs/MINIMAL-HOME.md` is: browser render drill → credentialed resume drill → WebSocket follow drill →
shared-home handover soak → demotion. Nothing in M4 justifies skipping those steps; it removes the
"does the shipped web engine accept a `lin` session at all?" question from the list.
