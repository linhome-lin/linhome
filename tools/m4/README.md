# M4 web drill harness (`lin` journal ↔ the SHIPPED DSH web server, isolated home)

One offline, copy-only drill that proves the **installed `dsh web` server** can boot on a
throwaway home (no live profile, no credentials, no model call) and serve the shipped
**SessionController** read API over HTTP for a session written by `lin`, with a native
DSH-written journal copy as the control. The milestone record with the contract, traces,
results matrix, and remaining gaps is
[docs/M4-WEB-DRILL.md](../../docs/M4-WEB-DRILL.md).

It is the first hop of the M3 roadmap item "live web UI end-to-end": it stops **below the
browser render** (the authenticated index is served and the boot payload is present, but no
page JavaScript runs) and **before any resume turn** (the read API is passive; no Agent is
activated, no model is called).

### Supplied real journals (M11)

`-LinJournal` also accepts a real DSH-written session (M11 runs the drill on a staged-compaction
result copied out of the line's live home). Three supplied-journal paths matter: a subagent child
(`header.parentSession` set) opens its transcript through the durable parent address
(`{kind:'subagent', parentSessionId, childSessionId}`), like the control journal; the durable
permission rows belong to the session (`danger-full-access` is a valid shipped preset), so pass
`-ExpectedPermission` to pin the observed badge instead of expecting the generated-session default
`workspace-write`; and the control-journal auto-pick skips a live candidate whose session id equals
the supplied journal's id, so one session is never copied into the temp home twice.

### Prepared home (M17)

`-PreparedHome <dir>` copies an existing home (for example an M17 content-restored home) into the
throwaway temp home before the server boots, excluding `profiles/`, `.credentials.yaml` and
`node.key`; the boot still creates a fresh isolated profile/credential record. It requires
`-LinJournal` (the restored session to open). M17 uses this to run the M4 web drill on a
checkpoint-restored home; combine it with `-LiveHome`/`-LiveSessions` pointed at empty temp
directories and a lab `-ControlJournal` to avoid reading the live home at all (the 5363 check is
then a read-only listener query only). See [docs/M17-STAGE1.md](../../docs/M17-STAGE1.md) §4.3.

## Run

Prerequisites: Go 1.27+ (to build the existing `lin` writer), Node 24+ (`C:\Linhome\runtime\node.exe`),
`curl.exe`, and an installed DSH tree (`C:\Linhome\app`, override `-DshApp`/`DSH_APP`). No network,
no spend.

```powershell
# from the repo root
powershell -File tools/m4/run-m4-web-drill.ps1                  # temp root: .\tmp-home\run-<timestamp>
powershell -File tools/m4/run-m4-web-drill.ps1 -CleanWorkRoot   # delete the temp root after the run
powershell -File tools/m4/run-m4-web-drill.ps1 -WorkRoot D:\Lin_projects\worktrees\lin-m4\tmp-home\run-manual
powershell -File tools/m4/run-m4-web-drill.ps1 -LinJournal <session.v4.jsonl.zstd> `
                                               -ControlJournal <session.v4.jsonl.zstd>
```

Exit 0 only when every check passed (the acceptance run: `90 passed, 0 failed`, 8.3 s).
`<WorkRoot>\evidence.txt` is the full log; `<WorkRoot>\evidence\` holds every raw
request/response trace (`rpc-*.req/resp.json`, `http-*.headers.txt`, `index.html`, cookie jars,
mock/server logs) plus `session-list.json`. The run prints `EVIDENCE_FILE=...` last.

| Parameter | Default | Meaning |
|---|---|---|
| `-WorkRoot` | `<repo>\tmp-home\run-<yyyyMMdd-HHmmss>` | temp root under the checkout (asserted) |
| `-DshApp` / `-NodePath` | `C:\Linhome\app` / `C:\Linhome\runtime\node.exe` | installed tree / runtime |
| `-LiveHome` / `-LiveSessions` | `C:\Linhome\home` / `<LiveHome>\sessions` | live tree, read-only |
| `-LinJournal` | *(generate)* | reuse a `lin` journal instead of a fresh loopback-mock turn |
| `-PreparedHome` | *(none)* | copy a prepared home into the throwaway home before boot (profiles/credentials excluded); requires `-LinJournal` |
| `-ExpectedTitle` | *(prompt-derived)* | projection title to require with `-LinJournal`; empty = presence-only check |
| `-ExpectedAgentPreset` | `standard` for a generated session | header agentPreset to require |
| `-ExpectedProvider` / `-ExpectedModel` / `-ExpectedEffort` | `deepseek-official` / `deepseek-flash` / `high` for a generated session | model picker projection to require |
| `-ExpectedPermission` | *(generated: `workspace-write`; supplied journal: any shipped preset)* | permission-badge projection to require; a supplied real DSH session may legitimately carry `danger-full-access`, so pin it explicitly instead of rewriting the session's durable rows |
| `-ControlJournal` | *(auto-pick)* | override the native DSH control journal |
| `-Port` | `0` | `5363` (the live port) is rejected |
| `-TimeoutSeconds` | `180` | startup URL-line deadline |
| `-CleanWorkRoot` | off | replace a non-empty `-WorkRoot` at the start and remove the temp root after the evidence path is printed |

## What it does

1. records a read-only safety snapshot of the live install (5363 listener pid, hashes of
   `.credentials.yaml` / `AGENTS.md` / `profiles\web\package.json` / `profiles\web\cordis.patch.yml`,
   live sessions fingerprint, live `bin.js web` node processes);
2. `go build` the existing `lin`/`linmock` writer binaries;
3. runs `lin chat` against the loopback mock to write a fresh v4 journal and validates it with
   `lin journal verify --require-complete` + `lin journal inspect --json`;
4. copies the lin journal and one complete native DSH journal (read-only from the live
   sessions root) into a **brand-new temp home** in the
   `sessions\<project-key>\<session-id>\session.v4.jsonl.zstd` layout;
5. starts the shipped server:

   ```powershell
   $env:DSH_HOME='<temp-home>'; $env:DSH_PROFILE_DIR='<temp-home>\profiles\web'
   $env:DSH_TELEMETRY_DISABLED='1'
   C:\Linhome\runtime\node.exe C:\Linhome\app\apps\cli\lib\bin.js web --host 127.0.0.1 --port 0 --no-open
   ```

   (every inherited `DSH_*`/provider-credential variable is scrubbed; the boot initializes the
   shipped `web` template profile in the temp home);
6. drills the HTTP contracts:
   - `GET /?token=…` → `303` + v1 browser Cookie; `GET /connect?token=…` → `302 ./api/remote.mux`
     + v2 API Cookie; `401` without a Cookie / with a wrong token; `403` for a foreign `Host`;
   - `POST /api/session/list` (`payload.args._request`), then `session/projections`,
     `session/state`, `session/events` for the lin session and the native control
     (`session/events` for a subagent child uses its durable parent address);
   - the authenticated index is served with the DSH boot payload markers;
7. kills the owned process tree, asserts the process is gone and its port closed, then re-checks
   the live 5363 listener, the hashed live files, the untouched copied journals, and that the
   isolated log shows no provider traffic.

## Safety

- The live home `C:\Linhome\home` is **only read** (listings/hashes/one journal copy). The drill
  refuses a work root inside it.
- The test server is a different process from the live DSH; port 5363 is never requested or bound
  and `Stop-ProcessTree` hard-refuses to kill pid 21468 (the live server) even if seen.
- Every write lands under `<work tree>\tmp-home\...` (gitignored `/tmp-home/`); the temp home gets
  its own profile and credential record.
- No provider API is contacted: the `lin` turn talks to a loopback `linmock` with a dummy key,
  and the isolated DSH home has no provider credential; the drill sends no `session/prompt`.
- The launch token and signed Cookies exist only in the temp evidence directory for a process
  that is killed before the run ends; scrub the evidence directory before archiving it anywhere.

## What it deliberately does not do

- No browser automation: the page JavaScript/render is not executed (M4 doc §11.1).
- No resume/model turn (no `session/prompt`; the read API activates no Agent) — M4 doc §11.2.
- No WebSocket `/api/remote.mux` attach, so `session/follow`/`session/control` are not drilled.
- No writes into the live home and no shared-home coexistence soak.

## Bad-layout failure mode the drill guards against

A flat `sessions\<session-id>\session.v4.jsonl.zstd` file (instead of
`sessions\<project-key>\<session-id>\…`) makes the shipped `dsh-workspace` scanner refuse the
artifact; dependent plugins (`session-controller`, `workspace-controller`) stay pending, the
server still prints a token URL, and `session/list` returns
`gateway/service-unavailable: active Service "sessionController" is unavailable`. The drill
therefore asserts full activation and a working list call, not just a printed URL. Keep the
project/session layout when adding sessions to a home (M4 doc §10.1).
