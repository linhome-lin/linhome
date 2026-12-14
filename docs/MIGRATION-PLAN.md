# M13 — migration readiness: moving the line from DSH (house A) to `lin` (house B)

Status: milestone note for M13 on branch `lin/m13-migration` (base
`lin/m12-preflight` @ `a87b0358`), tool version `0.11.0`, 2026-12-14.
Worktree: `D:\Lin_projects\worktrees\lin-m13-migration`. **No move was performed.**

**Safety record.** The live home `C:\Linhome\home`, the live memory store
`C:\Users\DmSh\.dsh\dsh-living-memory`, the live profile and the live web listener
`127.0.0.1:5363` (node pid 21468) were only **read**. Every test and every staged copy ran
under a temp directory or the gitignored `.soak/`; no file under `C:\Linhome` or
`C:\Users\DmSh\.dsh` was written by `lin` or by the test suite; no provider API was called and
no key was exported. `lin doctor` has no write path into the home it inspects: journals are
decoded in memory, and the SQLite store is inspected through a temporary copy created outside
the home and every live fence. A pre/post hash manifest of the live files read by the doctor
showed **33 hashed files (27 journals + schedule/workspace/AGENTS/credentials/profile manifest/
patch), 0 changed**; the three SQLite files are held open by the live plugin, so PowerShell
`Get-FileHash` cannot open them — the doctor read their bytes with shared access and copied
main + `-wal` + `-shm`.

---

## 0. Verdict for Dima

**Do not move the line today.** Keep DSH as the live owner. `lin` can already read the line's
journals and memory and run a real session on a copy; it is not yet a daily driver for this
line, and the gap is specific rather than mysterious.

| Question | Answer |
|---|---|
| Can we run a parallel read-only clock on a copy now? | **Yes** — `lin doctor` shadow gate is OPEN on the live home and on the staged copies; 27/27 journals verify. |
| Can we do a mechanical single-session handover under the lease now? | **Yes, on a staged copy and a lin-safe session** (or a new lin session); handover gate OPEN after staging. Do **not** hand over the Lead session. |
| Can we hand over the Lead session? | **No** — 2,151 of its 8,149 tool calls name tools `lin` lacks (`vs_*` 1,198, `apply_patch` 503, `memory_*`, `plugin_manager`, `subagent`, `job_*`, …); it runs `danger-full-access`, while `lin`'s shell is a read-only allowlist and its workspace must live inside the home. |
| Can we cut over the home? | **No** — cutover gate is blocked by: tool surface; subagent/job engines (25 subagent journals, 4,621 job registrations); 5 active scheduled tasks; plus memory-write and account-auth gaps. |
| What would happen if we copied `C:\Linhome\home` only? | **Memory would be missing.** The store lives outside the home at `C:\Users\DmSh\.dsh\dsh-living-memory\memory.sqlite3`; `lin` refuses the live path in every mode. Stage a copy of main + `-wal` + `-shm`. |
| What is the first step? | Copy the home **and** the memory store into a path outside every live fence (suggested `D:\Linhome-lab\home`), run `lin doctor --home D:\Linhome-lab\home`, then run the M1 read-only clock. Nothing in this document requires a commitment today. |

`lin doctor` snapshot (2026-12-14 12:49 MSK; live numbers grow while the line works — a
12:50 regeneration saw 86,800 events / 11,649 tool calls with the same readiness and gates):

| Home | Result | Readiness | Gates |
|---|---|---|---|
| live `C:\Linhome\home` | NOT_READY | **33%** (7.5/23) | shadow **OPEN**; handover **BLOCKED** (`home_fence`, `memory`); cutover **BLOCKED** (`home_fence`, `memory`, `tool_surface`, `subagents_jobs`, `schedule`) |
| staged copy, full (`.soak/stage/home`) | NOT_READY | **48%** (11/23) | shadow **OPEN**; handover **OPEN**; cutover **BLOCKED** (`tool_surface`, `subagents_jobs`, `schedule`) |
| staged copy, schedule excluded from the lin home (`.soak/stage-handover/home`) | NOT_READY | **57%** (13/23) | shadow **OPEN**; handover **OPEN**; cutover **BLOCKED** (`tool_surface`, `subagents_jobs`) |

The staged copies copied all 27 journals, `AGENTS.md`, `.credentials.yaml`, the `profiles/web`
manifest, `storages/workspace.json` and the memory store (main + WAL + SHM); the second copy
omits `storages/schedule.json` because schedules stay with DSH. Readiness is weighted: PASS =
full weight, WARN = half, FAIL = zero; warnings are capability gaps or optional-fallback
limitations, FAILs are blockers. See §5 for the check table and formula.

**First step (small, safe, reversible):** stage the copy, run `lin doctor` on it, then run
M1 (§3). Do not change the live launcher, do not stop DSH, do not export a key for the read-only
clock (the local route needs none), do not copy `schedule.json` into a lin-owned home.

---

## 1. Read-only inventory (what `lin` would have to take over)

All paths and counts below are from the live home at the 2026-12-14 12:49 MSK snapshot unless
stated otherwise. The Lead session was idle (64,010 events); the current subagent session
`d53b3ff8…` grows on every step, so total events/tool calls rise between snapshots.

### 1.1 Sessions and journals

| Fact | Value | Evidence |
|---|---|---|
| Journals | **27** files, **55,152,878 B** (52.6 MiB), **86,718 events** | `C:\Linhome\home\sessions\--D-Projects-LLM-Hardness-dsh-vs--\*\session.v4.jsonl.zstd`; `lin doctor` |
| Top-level vs subagent | **2 top-level**, **25 subagent** (delegationDepth 1, `origin: "subagent"`, parent = Lead) | headers; `lin doctor inventory.sessions.topLevelSessions` |
| Verification | **27/27 verified, 0 torn, 0 corrupt** (Zstandard frames, checksums, v4 header, contiguous `seq`) | `lin journal verify` over all 27; doctor |
| Resumable | All 27 are structurally readable/resumable; 2 top-level sessions are runnable as a session; the 25 subagent journals are readable **history** only (lin cannot spawn or continue them as delegation) | `docs/M2-COEXISTENCE.md`, `docs/M3-UI-RESUME.md`, `docs/M9-PREFLIGHT.md`; §2 |
| Project keys | **1**: `--D-Projects-LLM-Hardness-dsh-vs--`, `cwd = D:\Projects\LLM\Hardness\dsh-vs`; every journal shares it | headers; doctor |
| Agent preset | **standard** on all 27 | headers |
| Lead session | `session-2ddaf627-61ed-4035-b1d2-50339b9de82c`: **64,010 events**, 30,138,846 B (28.7 MiB), 8,149 tool calls, 2,151 non-native, title **"Lin"**, permission `danger-full-access`, latest model `deepseek-flash` / provider `deepseek-account`; 25 subagent children | doctor; journal rows |
| Second top-level | `session-51c8ebbc-f99f-459c-bd71-d00c51a33bc7`: **3 events**, 330 B, 0 tool calls, permission `workspace-write`, no title/model row — the only journal that is **lin-safe** by tool usage today | doctor |
| Permission history | 26 sessions last pin `danger-full-access`; 1 pins `workspace-write`. The Lead started at `workspace-write`/`ask` and was switched by a user command (`command/run` + `permission/preset`) to `danger-full-access`/`never` early in its life | Lead rows seq 0–9; doctor `permissions` |
| Provider history | 26 sessions record `deepseek-account` (the account-signed-in DSH route); historical `deepseek-official` rows exist in the Lead; model `deepseek-flash`, effort `max` | `model/selection`, `request/header` rows |
| Compactions / catalogs / jobs | 26 `compaction/start`, 65 `subagent/catalog`, 4,621 `job/registered` rows | journal event scan; doctor |
| Workspace registry | 12 workspaces, 31 top-level session refs, **only 2 have journals here; 29 refs have no journal** in this home (`session_projcache` has 46 metadata files) | `storages/workspace.json`; doctor `workspace_registry` |

**What `lin` needs for sessions:** the v4 file layout under `<home>/sessions/<project-key>/<id>/`
is byte-compatible (`internal/journal/layout.go`); `lin` can verify/list/resume journals
(`journal`, `chat`, `tui`). Two caveats matter for a handover:

1. `lin` confines tools to `<home>/workspace` and refuses a workspace outside the home
   (`internal/chat/chat.go:418`), while the Lead works on `D:\Projects\LLM\Hardness\dsh-vs` under
   `danger-full-access`. A resumed Lead journal can be replayed, but its tools cannot touch the
   real project unless the home layout changes (home as a parent of the project or an explicit
   external-workspace feature).
2. Subagent journals are readable but not runnable as subagents; `lin` has no delegation engine.

**Resumability definition.** "Resumable" here means the physical/logical journal verifies and
`lin` can replay it; it does not mean the session's tools or delegation semantics are available.

### 1.2 Living-memory database

| Fact | Value | Evidence |
|---|---|---|
| Location | `C:\Users\DmSh\.dsh\dsh-living-memory\memory.sqlite3` — **outside `$DSH_HOME`**, hardcoded by the plugin; `~/.dsh/AGENTS.md` is only a pointer file | `docs/MINIMAL-HOME.md` §7; `~/.dsh/AGENTS.md` |
| Files | main **1,806,336 B** + `-wal` **4,548,512 B** + `-shm` 32,768 B; WAL mode; snapshots `memory-20261213.sqlite3` (1.29 MB), `memory-20261214.sqlite3` (1.77 MB) | stat; doctor |
| Schema | 20 table/view objects incl. FTS5 shadow tables; `memories` has 22 columns; `memories_fts` populated (35 rows); `entities` 74, `memories_edges` 103, `session_boards` 26, `memories_cooccur`, `memories_vec`, `organ_meta`, `conflicts`, `memory_communities`, `life_renew`, `tool_usage`, `episodic_anchor` | `memory.Caps`/doctor; `docs/M5-MEMORY.md` |
| Rows | **35 active / 35 total** (0 aged/merged/done/deleted); types: **fact 12, result 11, task 4, decision 3, todo 3, lesson 2**; spaces: maintain 20, global 9, memory-organ 3, hand 3; open todos 3; essential 0; ts range 2026-12-11T19:02 → 2026-12-14T02:28 (+08:00) | doctor; python read-only copy |
| Write path | DSH plugin (`dsh-living-memory`) writes at `~/.dsh/...`; `lin` writes only via `--memory-db <copy>`/`--memory-write`, default `<home>/memory.sqlite3`; `lin` **refuses** the live path in every mode | `internal/memory/memory.go:299-320`; `docs/M5-MEMORY.md` |
| Backups | 4 `D:\Snapshots\memory-backup-20261212-*` dirs (~0.8 MB each) plus `.dsh` daily snapshots | `D:\Snapshots`; `~/.dsh/dsh-living-memory/snapshots` |

**M5 coverage vs gaps (honest):**

- Covered: read-only attach, FTS5 search + one graph hop + LIKE fallback, timeline/get/stats,
  board read, capped prompt injection labelled as data, one schema-compatible write action
  (`fact`/`decision`/`todo`/`lesson`), TTL/validity/space/close-todo/edges, plugin schema
  detection, FTS triggers and a pure-Go driver (no CGO). Tested against a copy of the live
  store (`docs/M5-MEMORY.md`).
- Gaps: **11 `result` + 4 `task` active rows are readable and injectable but not writable** by
  `lin` (`internal/memory/write.go:80` accepts four types only); no `memory_extract`; no
  separate `board_write`; no vector/PPR/rerank hybrid ranking; Go approximation of the plugin's
  jieba+Porter tokenizer; no guard-rules engine; no nightly patrol. The live `memory_write` tool
  (293 calls) is a different tool name from `lin`'s action-dispatched `memory` tool
  (`internal/memory/tool.go:31-36`), so an existing session's tool habit has to change.
- Migration consequence: the memory store is **not in the home**; a home-only copy silently
  loses memory. The live plugin holds the store open (PowerShell `Get-FileHash` gets a sharing
  violation); a proper stage should copy main + `-wal` + `-shm` together while DSH is idle or
  use a SQLite checkpoint/backup. Keep DSH as the **single writer** until lin's write gate and
  extraction parity are decided.

### 1.3 Scheduled tasks — what would be lost

`C:\Linhome\home\storages\schedule.json` (unit `schedule` v2): **13 tasks, 5 active, 8 ended**.
Every active task targets the Lead session `session-2ddaf627…`; all targets exist on disk; the
last delivery landed as a `[SCHEDULE REMINDER BATCH]` inbox splice in the Lead journal
(seq 63985, 2026-12-14T09:30Z).

| Active task | Cadence | Next (as stored) | Last delivery |
|---|---|---|---|
| `schedule-19dd0feb…` — "Лин: связь (раз в час, watcher основной)" (mail watcher) | hourly, `COUNT=24` | 2026-12-14T10:30Z | 2026-12-14T09:30Z |
| `schedule-24755fdc…` — "Лин: дом — одно дело 11:00" (one home task) | daily 11:00 MSK | 2026-12-15T08:00Z | 2026-12-14T08:00Z |
| `schedule-cbc0d1e4…` — "Лин: внешняя копия (вс 18:00)" (external copy) | weekly Sun 18:00 MSK | 2026-12-20T15:00Z | 2026-12-13T15:00Z |
| `schedule-5622f60e…` — "Лин: drill восстановления (1-е число)" (restore drill) | monthly 1st 12:00 MSK | 2027-01-01T09:00Z | — |
| `schedule-ed673b99…` — "Лин: ревизия двух дорог (1-е, 13:00)" (two-roads review) | monthly 1st 13:00 MSK | 2027-01-01T10:00Z | — |

**What would be lost:** all delivery, because `lin` has no scheduler/store/ticker (the command
list is in `tools/lin/cmd/lin/main.go`; "schedules" is in the not-implemented list). The tasks
are operational habits and their ids/targets matter; copying `schedule.json` into a lin-owned
home does not make them run. **Keep DSH as the only deliverer**; exclude `schedule.json` from
a lin-owned home, or park the tasks explicitly, until lin can own the store and prove single
delivery.

### 1.4 Subagents and jobs — what would be lost

- **25 subagent journals** (22,705 events at the 12:49 snapshot), all depth 1 under the Lead;
  64 `subagent` + 1 `subagent_fork` calls; 65 `subagent/catalog` events; `list_agents`,
  `wait_agent`, `send_message` in use.
- **4,621 `job/registered` rows** (every `pwsh` call registers a job; 74 `job_output`, 17
  `job_kill`, 6 `job_list` calls). Jobs are ephemeral: a process restart loses live jobs; the
  journal keeps only their registration/settlement rows.
- **What would be lost at handover/cutover:** spawning or continuing delegation, agent-team
  coordination, background job supervision/output/kill. Existing subagent journals stay
  readable history; they cannot be spawned, continued as delegation, or listed through `lin`
  (no subagent/job engine in `tools/lin/internal`).
- **Interim:** keep delegation and background work on DSH; do not hand over the Lead session.

### 1.5 Approvals, permissions, and tools

- **Approvals/permissions today:** the Lead runs `danger-full-access` + `approval/policy:
  never` (changed from `workspace-write`/`ask` by an explicit command, Lead rows seq 0–9); 26
  sessions pin `danger-full-access`, 1 pins `workspace-write`. `lin` defaults to
  `workspace-write`/`ask` (`internal/chat/sessionstate.go`), has no interactive answerer (asks
  fail closed), and its `--permission-preset danger-full-access` only records the UI rows; the
  actual filesystem/shell confinement stays hard (`internal/tools/paths.go:23-45`,
  `internal/tools/policy.go:71-103`).
- **Model-visible tool surface today:** the latest `request/header` (session `d53b3ff8…`) and the
  Lead's latest header (seq 62879) both carry **54 tools**: the tool array is **55,221 B** as
  compact JSON, while the recorded rows serialise it at ≈58 KB (`doctor` measures 58,126 B raw
  because DSH's row carries whitespace; the earlier MINIMAL-HOME study's 55,221 B is the compact
  figure). The recorded habit over all journals is **11,638 calls**:
  **8,823 (75.8%)** name lin's six native tools or `memory`; **2,815 (24.2%)** name **55 tools
  lin does not provide**:

| Missing group | Calls | Notes |
|---|---|---|
| `vs_*` (C++ toolset) | 1,198 | build 502, run 444, debug 193, nav 15, info 12, doctor 6, projects 3; plus historical `mcp__vs__*` |
| `apply_patch` | 503 | lin has `edit`/`write`, no patch tool |
| `memory_*` / `board_*` | 344 | `memory_write` 293 is the big one; lin exposes one action-dispatched `memory` tool |
| `plugin_manager` | 137 | lin has no Cordis plugin manager |
| `subagent`/delegation | 122 | see §1.4 |
| `job_*` | 99 | see §1.4 |
| `web_*` | 95 | search 46 + fetch 49 |
| compaction/context helpers | 81 | `compact_checkpoint`, `context_map`, `context_status`, … |
| `schedule_*` | 68 | see §1.3 |
| mail (`gmail_*`/`gws_*`, historical) | 41 | no MCP server configured today |
| other | 127 | `todo_write` 65, `skill` 23, `read_image` 16, `ask_user_question`, `present`, … |

- **Native six + memory:** `pwsh` 4,597, `edit` 1,683, `read` 1,674, `grep` 435, `write` 388,
  `glob` 15. `pwsh` under `lin` is a **read-oriented allowlist** (echo/Get-Content/Get-ChildItem/
  Select-String/…; no `git`, `go`, `python`, `node`, file mutation, nested execution, or
  network), so even the largest covered tool is narrower than the live one.
- **What `lin` has:** six native tools + the `memory` tool (when attached); `local` is a CLI
  command, not a model tool. Everything else in the 54-tool surface is absent.
- **Consequence:** the Lead session is **not** lin-safe (2,151 non-native calls out of 8,149);
  the only lin-safe top-level journal is the 3-event `session-51c8…`. A mechanical handover
  must use that session or a new lin session, not the Lead.

### 1.6 Plugins, profile, anchors, notes

| Fact | Value | Evidence |
|---|---|---|
| Profile | `profiles/web`; 5 bundles: `@deepseek-ai/dsh-base`, `@deepseek-ai/dsh-web-app`, `@local/dsh-compaction-control`, `@local/dsh-vs`, `dsh-living-memory` | `C:\Linhome\home\profiles\web\package.json:11-17` |
| External plugin sources | 3 `file:` dependencies under `D:/Lin_projects/_plugins/...` (compaction-control, dsh-vs ≈7k JS+Python, living-memory ≈21k JS) — **outside the home** | `package.json:5-7` |
| Compaction policy | manual only, threshold 72%, retain 50%, warn 60%, guard 72%; restore point enabled, keep 5; `backupScript C:/Linhome/app/tools/linhome-backup.ps1`; `snapshotsDir D:/Snapshots/linhome-recovery`; `sourceHome C:/Linhome/home` | `profiles/web/cordis.patch.yml:9-33` |
| Snapshots (real) | `C:\Linhome\snapshots\linhome-recovery`: 3 pre-compaction snapshots (53.8 + 65.0 + 26.2 MB; 821 files; lastKnownGood `20261213-151035-290-pre-compaction`); `serie.json` | stat; `serie.json` |
| External backups | `D:\Snapshots`: 193.4 MB / 74 files — cold 47.2 MB (2026-12-12), daily 66.2 MB (12-13) + 69.8 MB (12-14), 4 memory backups, `cloud-backup.ps1`, mail watcher scripts | stat |
| Path discrepancy | `cordis.patch.yml:32` points restore points at `D:/Snapshots/linhome-recovery`, which **does not exist**; the recovery snapshots are under `C:/Linhome/snapshots/linhome-recovery` (`serie.json`). Verify which path the backup script used before relying on restore points | `Test-Path`; `serie.json` |
| Anchors | `C:\Linhome\home\AGENTS.md` (3,096 B, the home constitution); `~/.dsh/AGENTS.md` is a 398-byte pointer, not a second constitution | files; this session's system reminder |
| Notes | `C:\Linhome\notes\` is **empty**; the line's anchors are in `AGENTS.md`, memory rows and snapshots | `Get-ChildItem`; doctor `config_anchors` |
| Attachments | 53 objects under `attachments/v1/objects` (≈8.25 MB) + 9 request-image cache files (≈2.83 MB); `read_image` 16 calls | stat; doctor does not inspect attachment content |
| Kit | `C:\Linhome` is a portable 0.2.3-alpha.4 kit (commit `1fba83e1`, Node v24.21.0, app 4.64 GB / 189,983 files); `C:\Linhome\notes` is empty | `C:\Linhome\kit.json` |
| `lin` today | no Cordis/plugin loader; reads `<home>/AGENTS.md` + `<workspace>/AGENTS.md` read-only, up to 24 KiB each | `internal/chat/prompt.go`, `README` |

**Consequence:** keep the live profile, `D:/Lin_projects/_plugins` and `node_modules` reachable
while the DSH web UI is the fallback; `lin` does not need any of them. Copy `AGENTS.md` with
any staged home — without it `lin` would not load the constitution/anchors.

### 1.7 Credentials and auth

- `C:\Linhome\home\.credentials.yaml` (688 B, version 1): **4 records** — two browser-session
  grants (`client-remote-connection/browser-session`, `client-connection/browser-session`), an
  account device grant (`deepseek-account-platform/device`) and the account token
  (`deepseek-account-platform/default`, issuer `https://platform.deepseek.com`); **1 ref**
  `DEEPSEEK_API_KEY`. Secret values were never copied into this document, the report or the
  tests (the doctor parses only version/record count/ref names; a secret-hygiene check against
  the live file found **0 leaked values** in JSON and human output).
- The line's live provider is `deepseek-account`; the credential store exists so DSH keeps
  working without a re-login. `lin`'s gateway reads **only `DEEPSEEK_API_KEY` from the
  environment** (`cmd/lin/chat_config.go:103-115`) and sends `authorization: Bearer <key>` to a
  non-loopback route; it never reads `.credentials.yaml` and does not implement the account
  route. The shell environment for this session did **not** have `DEEPSEEK_API_KEY` set.
- **Interim:** keep the credential file for the DSH fallback; export `DEEPSEEK_API_KEY` (the
  store already carries that ref) only for the `lin` process, or use the local route (no key
  needed). Never write the key into the home, the journal, or a staged copy's workspace.
- **Account-route option:** `--provider deepseek-account` on a lin session records the route
  name for the web UI/state, but the wire auth is still the API key; use
  `--provider deepseek-official` for new API-key lin sessions to avoid pretending the account
  route is active.

### 1.8 Local runtime and GPU

| Fact | Value |
|---|---|
| Cache root | `D:\Lin_projects\worktrees\local-runtime\tools\local-runtime\.cache` — **inside a worktree**, not a stable home; 1,702,064,837 B (≈1.6 GiB) at the doctor run; `LIN_LOCAL_CACHE` was not set |
| Models | `smoke` (Qwen2.5-0.5B Q4_K_M) PRESENT 468.6 MiB; `qwen2.5-1.5b` PRESENT 1.04 GiB; **`qwen2.5-7b` MISSING** (4.36 GiB pinned). The 7B GGUF is verified in the M10/M11 soak caches (`lin-m10-7b/.soak/cache`, `lin-m11-staged/.soak/cache`, 4,466.1 MB), not in the production cache |
| Runtime | `b13171-cpu` INSTALLED (llama.cpp CPU build); `cuda-12.4` MISSING and unpinned (registry data for the January GPU; no CUDA work exercised) |
| Latest run | pid 28740, `http://127.0.0.1:11354`, ctx 4096, started 2026-12-13T13:09Z; record is stale (no llama-server process is running); doctor does not probe process state |
| Host | Intel i9-9900K, 8 cores / 16 threads, 64 GB RAM (43,774,070,784 B ≈ 40.8 GiB available at the run), Intel UHD Graphics 630, **no NVIDIA GPU** (`nvidia-smi` absent) |
| Model reality | CPU 7B measured ≈6 tok/s decode; M11 staged compaction handles regions larger than the local window (90K-token session at 16K: 8 map + 1 merge = 32.5 min; continuation turn 27.3 s); M8/M9 show an 8K CPU window cannot replay the real 70K+ token sessions without preflight trimming/compaction. GPU is January work (`docs/LOCAL-RUNTIME.md`, `docs/M10-7B.md`, `docs/M11-STAGED-COMPACTION.md`) |
| Fences | `lin local` refuses the live home, `~/.dsh` and `C:\Linhome`, and port 5363 (`internal/local/cache.go:190-205`, `internal/local/registry.go:40-42`) |

**Consequence:** the local route is an optional fallback, not the cutover path. Keep the remote
route primary; set `LIN_LOCAL_CACHE` to a stable directory outside worktrees; copy/fetch 7B
into it only if the local route is wanted; GPU/CUDA is not available on this box today.

### 1.9 Fences and live port

- The live DSH web is listening on `127.0.0.1:5363` (node pid 21468,
  `C:\Linhome\runtime\node.exe C:\Linhome\app\apps\cli\lib\bin.js web --host 127.0.0.1 --port 5363`,
  started 2026-12-12 19:28). `lin` never binds or calls 5363 (`internal/local/registry.go:40-42`,
  `internal/local/guards.go:65-70`); doctor only performs a loopback TCP connect to report it.
- `lin` refuses the live home as `--home` (`internal/chat/chat.go:512-531`), refuses live
  journal roots (`internal/journal/paths.go:23-35`), refuses the live memory path
  (`internal/memory/memory.go:299-320`) and refuses live local-runtime paths
  (`internal/local/cache.go:190-205`). The doctor honours all four fences and reports them as
  checks; it **reads** the live home only for inventory.
- Do not point `lin` at `C:\Linhome\home`; stage a copy outside `C:\Linhome`, `DSH_HOME` and
  `~/.dsh`. Do not run a second DSH web against a home lin is writing.

---

## 2. Gap matrix

Severity: **blocker** = stops the relevant migration stage; **high** = daily-driver capability
missing; **medium** = real gap with a workaround; **low** = cosmetic/edge; **good** = already
proven. Work estimates are engineering ranges, not commitments; they assume the existing Go
codebase and the live line's actual habits (64k-event Lead, 54-tool surface).

| Capability | DSH today (evidence) | `lin` today (evidence) | Severity | Work estimate | Safe interim workaround |
|---|---|---|---|---|---|
| v4 journal read/verify/lease/resume | 27 journals / 86,718 events / 55.2 MB; 0 torn; M2 proved DSH↔lin read/write and mutual lease | `lin journal inspect/verify/segment/stitch`; M2/M3/M6/M9/M11 proven; live copy test verifies all 27 | **good** | done (M0–M3, M6) | Use `lin` on copies; hand over only under the lease |
| Tool workspace / cwd | `danger-full-access`; Lead cwd `D:\Projects\LLM\Hardness\dsh-vs`; `vs_*` builds real projects | workspace must stay inside `<home>` and tools are confined (`internal/chat/chat.go:418`, `internal/tools/paths.go:23-45`) | **blocker** (Lead handover) | 1–2 d for explicit external-workspace allowlist + tests; 2–4 d with per-workspace policy | Use a copied workspace under the staged home for the clock/rehearsal; keep real project on DSH |
| Shell & approval policy | `danger-full-access`/`never`; 4,597 `pwsh` calls including build/test/git/network; no effective approval prompt | read-only shell allowlist (`internal/tools/policy.go:13-103`); no interactive approver, asks fail closed; `--permission-preset danger-full-access` records rows only | **blocker** | 1–2 w for permission profiles + approvals (or explicit trusted mode) + audit | Keep build/run/git/network work on DSH; lin only reads/analyzes |
| VS toolset (`vs_*`) | 1,198 calls: build 502, run 444, debug 193, nav 15, info 12, doctor 6, projects 3; `dsh-vs` ≈7k JS + Python engines; mcp__vs__* historical | none | **blocker** | 1–3 w for a sidecar wrapping the existing plugin/CLI; 3–5 w for full parity | Keep the C++ loop on DSH; do not hand over the Lead |
| `apply_patch` | 503 calls | absent; `edit`/`write` only | high | 2–4 d (tool + tests) | Use `edit`/`write` in lin sessions; keep patching on DSH |
| Memory read/inject | 35 active rows, FTS5, graph 103 edges/74 entities, 26 boards, injection every turn; plugin 21k JS | M5 read-only attach, FTS+graph+LIKE search, injection, stats/timeline/get/board read; tested on copy (`docs/M5-MEMORY.md`) | **good** with gaps | done; residual 3–5 d for extraction/board write/hybrid ranking (optional) | Attach a refreshed copy at `<home>/memory.sqlite3`; keep DSH writing |
| Memory write | `memory_write` 293 calls + plugin; 35 active rows incl. type `result`/`task` | write action for `fact`/`decision`/`todo`/`lesson` only (`internal/memory/write.go:80`); no `memory_extract`/`board_write`; live path refused (`memory.go:299-320`) | **blocker** (write ownership) | 3–5 d for type gate + board write; 1–2 w for extraction/patrol | DSH remains the single memory writer; lin reads a copy; no dual writers |
| Schedules | 13 tasks (5 active, 8 ended), unit schedule v2, delivery + `[SCHEDULE REMINDER BATCH]` inbox splice; all target Lead | no scheduler/store/ticker; not implemented (`cmd/lin/main.go` commands) | **blocker** | 1–2 w (rrule store, ticker/delivery, inbox splice, single-owner import/export, crash tests) | Keep DSH schedule owner; exclude `schedule.json` from lin-owned home; manual checklist |
| Subagents & jobs | 25 subagent journals, 64+1 delegation calls, 65 catalogs, 4,621 job registrations, job output/kill | no subagent/delegation/job engine | **blocker** | 2–4 w (continuable subagent, catalog/inbox, job registry/output/kill, crash semantics) | Keep delegation/background work on DSH; subagent journals stay readable history |
| Compaction/checkpoints | manual policy 72/50; 26 compactions; restore points + snapshots | M6 transaction + restore point; M11 staged compaction; 7B checkpoint continuation measured; local CPU latency high | **low/medium** | done; residual: local window/GPU, map-reduce quality | Use remote route for compaction of long sessions; M11 on 7B for local; keep snapshots |
| Credentials & auth | `.credentials.yaml` 4 records + 1 ref; `deepseek-account` route; DSH keeps login | reads only `DEEPSEEK_API_KEY` env (`cmd/lin/chat_config.go:103-115`); no credential store, no account auth | **high** | 2–4 d env-key path; 1–2 w account route/credential store integration | Export `DEEPSEEK_API_KEY` for lin; keep `.credentials.yaml` for DSH fallback; local route needs no key |
| Web UI / fallback | DSH web on 5363; 93k-line web stack; session list/open | TUI only; no web UI; M3/M4 proved DSH web can read lin sessions on isolated home (HTTP read; browser/shared-home not proven) | **medium** (fallback) | keep DSH; not needed for lin | Keep DSH web running on the live home as fallback; never share a home between two writers |
| Local runtime/GPU | CPU: 0.5B/1.5B present, 7B missing in production cache; CUDA unpinned; no NVIDIA GPU; 7B in soak caches | `lin local list/check/fetch/start/stop/status/test`; M12 preflight; 8K CPU window; M10/M11 measured | **medium** (optional) | hours to provision stable cache/7B; GPU January; context work M11 done | Remote route primary; `LIN_LOCAL_CACHE` to stable path; copy verified 7B only if needed |
| Plugin/profile | 5 bundles; 3 `file:` plugins outside home; `node_modules`; Cordis patches | no Cordis/plugin loader; reads AGENTS only | **low** for lin, **medium** for fallback | n/a (keep DSH for fallback) | Keep `profiles/web` + `D:/Lin_projects/_plugins` intact while fallback is needed |
| Anchors/notes/registry | AGENTS.md 3,096 B; notes dir empty; workspace registry 12/31 refs, 29 missing; projcache 46 | reads `<home>/AGENTS.md` + workspace AGENTS; ignores registry/projcache | **low/medium** | 1–2 d to write a canonical migration/identity note if wanted | Copy AGENTS.md; treat 29 refs without journals as missing; do not promise them |
| Attachments/images | 53 objects + 9 cache files; `read_image` 16 calls | no image/attachment support | **low** | 1–2 w if needed | Archive `attachments/` with the home; keep image tasks on DSH |
| Skills/todo/web/ask/present | `skill` 23, `todo_write` 65, `web_search` 46, `web_fetch` 49, `ask_user_question` 4, `present` 4 | none (only six tools + memory) | **low/medium** | days each (todo/skills cheap; web needs route; ask/present TUI) | Defer; DSH for those tasks |
| Backup/restore | 3 recovery snapshots + `serie.json` (145 MB); `D:\Snapshots` 193 MB cold/daily; backup/restore scripts; path discrepancy noted | M6 restore points under `<home>/snapshots/linhome-compaction`; `linhome-backup.ps1` available | **low** | verify path + drill (hours) | Test a restore from `C:\Linhome\snapshots` before any cutover; reconcile `snapshotsDir` |
| Live fences/port | live home + 5363 (node 21468); memory locked by plugin | refuses live home, journal roots, memory path, local paths, port 5363; doctor checks them | **good** | done | Stage outside fences; never point lin at live home |

---

## 3. Migration stages (M0–M4)

The stages are ordered so that **each one is reversible and none moves the live owner**. A
stage may be skipped or parked; skipping forward without its gate is how a line loses data.
`lin doctor` gates are the mechanical check: shadow (read-only clock), handover (one session
under the lease), cutover (full home).

### M0 — Read-only preflight (this milestone; done)

- **Deliverables:** this plan; the read-only inventory §1; the gap matrix §2; `lin doctor
  --home <dir> [--json]` with tests (`internal/doctor`, `cmd/lin`) and README updates; the
  live/staged evidence in §6.
- **Run it:** `lin doctor --home C:\Linhome\home` (read-only; exit 1 while blockers remain),
  then on the staged copy.
- **Acceptance:** doctor exits with a complete report; 27/27 journals verify; read-only hash
  manifest unchanged; `go test ./...`, `go vet ./...`, `gofmt` green; no provider spend.
- **Rollback:** none needed (read-only). Delete the worktree/stage if desired.

### M1 — Parallel read-only clock

**Goal:** prove `lin` can live beside the live line on **copies** without touching it.

**Preconditions:** M0 green; a copy path outside `C:\Linhome`, `DSH_HOME`, `~/.dsh`
(suggested `D:\Linhome-lab\home`); enough disk (~100 MB + project workspace copy).

**Steps:**

1. Hash the live files you will copy (`sessions/`, `AGENTS.md`, `.credentials.yaml`, memory
   main+wal+shm); keep the manifest so you can prove the live side was read-only.
2. Copy the home into the stage: `sessions/`, `AGENTS.md`, `.credentials.yaml` (for fallback),
   `profiles/web` manifest if the fallback is wanted, `storages/workspace.json` (for fallback
   display), and the **memory store main + `-wal` + `-shm`** at `<stage>/memory.sqlite3`.
   Do **not** copy `schedule.json` into a lin-owned home (it cannot deliver it); leave it with
   DSH or record the active tasks as a manual checklist.
3. Copy the workspace the session needs into `<stage>/workspace` (or start with an empty
   workspace). For the Lead this is a project copy; never point the tools at the live project
   from a lin home yet.
4. Run `lin doctor --home <stage> --json`; record readiness/gates. Expect shadow **OPEN**,
   handover **OPEN**, cutover **BLOCKED** (`tool_surface`, `subagents_jobs`; `schedule` too if
   it was copied).
5. Run read-only `lin` on the copy: `lin journal verify` every copied journal; open a copied
   session in `lin tui` or `lin chat --headless --json --session-id <id>` with the **local
   route** (`lin local start --model qwen2.5-1.5b` + `--provider local`, no key, no spend) or a
   loopback mock; use a small/lin-safe session or a new session, not the Lead.
6. Compare what `lin` injects (AGENTS + memory block) and what it writes; keep DSH continuing
   on the live home. No session is shared; no home is shared.

**Acceptance:** live manifest unchanged; doctor on copy shows 27/27 verified and memory active
count equal to the live snapshot; at least one durable lin turn/journals verified and readable
by the DSH reader (m2/m3 checks or an isolated-home dr); DSH live still serves 5363 and appends
normally; no key written anywhere; no provider call for the local route.

**Rollback:** stop any `lin local` sidecar (`lin local stop`), delete the stage; DSH was never
stopped or modified. No data restore is needed.

### M2 — Shadow turn and single-session handover under the lease

**Goal:** prove one real session can change writer safely, then rehearse the rollback.

**Shadow turn (first, on a copy):** run one real turn on a copied journal with real tools and
(if desired) the copied memory store; then run the shipped DSH harnesses on the resulting
journal: reader (`tools/m2`), UI-read (`tools/m3`), and isolated-home web drill (`tools/m4`);
record the result. This retires the "lin writes bytes DSH rejects" risk for the chosen path
without touching a live session.

**Single-session handover under the lease (second):**

1. Choose a **lin-safe** session — `session-51c8…` (3 events, 0 tool calls) or a new lin session
   in the same project key; do **not** use the Lead.
2. Confirm DSH has no open writer for that session (no active turn/resume in the web UI;
   quiesce or stop DSH on that home for the drill) and copy the latest journal into the stage.
3. Take the lease implicitly by opening the session with `lin` (`journal.OpenSession` /
   `lin chat --session-id`); in a second process verify the lease rejects a second writer
   (`tools/lin/internal/journal` lease tests; `tools/m2` cross-process drill).
4. Run a turn; verify `lin journal verify --require-complete`; run the shipped DSH reader and
   writer on the copy; prove the DSH reader accepts the mixed journal and the DSH writer can
   still append after lin releases.
5. Rehearse rollback: discard the lin-written copy and restore the pre-handover journal copy
   in the target home; DSH opens the original session unchanged.

**Acceptance:** lease rejects the second writer in both directions; the handover turn is
durable and verified; DSH reader/writer accept the result; rollback rehearsal restores the
pre-handover state byte-for-byte; the live Lead and live home are untouched.

**Rollback:** restore the pre-handover journal copy/snapshot in the target home; DSH continues
from the live original (nothing live changed). If a shared home is used, restore the whole
home from the pre-handover snapshot and restart DSH.

### M3 — Web-UI fallback and shared-home soak

**Goal:** keep a known-good surface and run a bounded coexistence period before any cutover.

**Web-UI fallback:** DSH stays installed and its web UI stays on `127.0.0.1:5363` against the
live home (or a separate fallback home on a different port). A `lin`-written journal is v4 and
the shipped web read path can list/open it (M3 module-level; M4 HTTP read on an isolated home;
the **live browser/shared-home** step is not claimed yet). The fallback drill is: copy a
lin-written session into a DSH-readable home, open it in DSH web, check listing/transcript, and
never resume the same session from both engines.

**Shared-home soak (owner decision required):** `lin` cannot use `C:\Linhome\home` (fence) and
its workspace must live inside its home, so a shared home today means a **staged** shared home
(e.g. `D:\Linhome-soak\home`) that both engines open deliberately: DSH web on a non-5363 port
with `DSH_HOME` pointed there and a copied workspace, `lin` with its own home/workspace view.
Rules while shared:

- one writer per session (the kernel lease is the arbiter; never resume the same session in
  both engines);
- memory: **DSH is the single writer**; `lin` reads a refreshed copy (no dual write);
- schedule: **DSH is the single deliverer**; `schedule.json` stays with DSH;
- `lin` handles read/analysis/new small sessions; DSH handles `vs_*`, `apply_patch`, schedules,
  subagents/jobs, memory writes, images, web, approvals;
- daily `lin journal verify` + `lin doctor`; weekly hash audit of the shared home; incident log.

Keep it small given Dima's load: one small session per day for a week is enough to find journal
or lease surprises; do not build new infrastructure for the soak.

**Acceptance:** 7 days with no journal damage and no dual-writer incident; every lin-written
journal verifies and is readable by DSH; DSH web fallback opens both DSH- and lin-written
sessions; memory counts remain consistent with the single writer; rollback is one decision
(stop using lin; no restore needed).

**Rollback:** stop lin usage; DSH remains the default and intact. If the shared home is
abandoned, restore it from its pre-soak snapshot and restart DSH on 5363.

### M4 — Final cut

**Do not start M4 until the cutover gate is open or Dima explicitly accepts each remaining
FAIL with a written owner decision.** Minimum preconditions:

1. **Tools:** either a `vs_*` + `apply_patch` + broader shell/approval path exists and the Lead
   can do its real work, or the Lead stays on DSH and `lin` is explicitly a second surface only.
2. **Schedules:** lin scheduler exists with single-owner import/export and delivery tests, or
   the active tasks are exported as a manual checklist and `schedule.json` stays with DSH.
3. **Subagents/jobs:** continuable subagent + job engine exists, or the capability is explicitly
   dropped and no active delegation/workflow depends on it.
4. **Memory write:** lin owns the write gate (types, extraction, board write) and is the single
   writer, or DSH keeps memory writes (which means DSH is still in the loop).
5. **Auth:** the API-key route is confirmed (or account auth is implemented); no re-login for
   the fallback.
6. **Restore:** a restore from `C:\Linhome\snapshots`/`D:\Snapshots` is rehearsed and the
   `snapshotsDir` path discrepancy is resolved; rollback is one command.
7. **Fallback:** the DSH web fallback is installed and tested against a lin-written journal.
8. M1–M3 acceptance met, including a shared-home soak or an explicit decision to skip it.

**Cut procedure (high level):**

1. Quiesce DSH: finish/stop active turns, remove/close any web session on the Lead, pause
   schedule delivery and record the active task list. Confirm no DSH writer holds a session.
2. Checkpoint memory: stop the plugin writer (or use SQLite backup/checkpoint) and take a
   consistent copy of main + `-wal` + `-shm`; verify counts (expect 35 active at the current
   snapshot, or the then-current count).
3. Snapshot the whole home + memory + schedule; record hashes; verify the snapshot opens.
4. Stage the final lin home (outside live fences; workspace mapped correctly), copy the
   checked state, run `lin doctor`; require the cutover gate OPEN or accepted exceptions.
5. Switch the default surface to `lin` (launcher/docs/anchors); keep DSH installed read-only as
   the fallback on a separate port/home.
6. First real day: verify journals, memory writes, schedule accounting, backup job; keep the
   pre-cut snapshot untouched for at least 7 days.

**Acceptance:** all journals verify; memory counts match; active schedules are either delivered
by lin or explicitly parked with DSH; first real day completes on lin (or agreed split); restore
drill succeeds; no dual writer; fallback opens lin sessions.

**Rollback (one command/script):** stop lin/local sidecars → restore home + memory + schedule
from the pre-cut snapshot (C:\Linhome\snapshots or D:\Snapshots; verify hashes) → start DSH web
on `127.0.0.1:5363` → verify the 27+ journals and schedule delivery → record the incident.
Lin-written sessions are v4 journals readable by DSH (M2/M3/M4), so they need not be discarded;
preserve them for the next attempt.

---

## 4. What must NOT be migrated until ready, and what can be dropped

### Do not migrate yet

| Item | Why | Keep instead |
|---|---|---|
| **The live home itself** | `lin` refuses it as `--home`; two writers on one home is unsafe | Keep `C:\Linhome\home` on DSH; stage copies outside fences |
| **Schedules** (5 active tasks) | `lin` has no scheduler; `schedule.json` in a lin home would silently not deliver | DSH remains sole deliverer; exclude `schedule.json` from lin home or park tasks explicitly |
| **Subagents / jobs** (25 subagent journals; 4,621 job rows) | no delegation/job engine in lin; history readable only | DSH for delegation/background; do not hand over Lead |
| **The Lead session** | 2,151/8,149 tool calls non-native; `danger-full-access` + free shell; workspace confinement; vs_* needed | Keep Lead on DSH until tools + workspace policy are solved; hand over only lin-safe/new sessions |
| **`vs_*` C++ work, `apply_patch`, `plugin_manager`, web, images** | absent in lin | DSH |
| **Memory writes** (and `result`/`task` rows) | lin writes four types only; live store is outside home; single-writer rule | DSH writes; lin reads a copy; no dual writers |
| **Account auth / DSH login** | lin reads only `DEEPSEEK_API_KEY` env; no `.credentials.yaml` reader/account route | Keep `.credentials.yaml` for DSH fallback; export env key for lin or use local route |
| **Local route as the only brain** | no NVIDIA GPU; 7B missing from production cache; 8K CPU window cannot carry long live sessions without compaction; CPU 7B slow | Remote route primary; 7B/GPU only when provisioned; M11 for local |
| **Web UI as a lin feature** | lin has TUI only; M4 read drill isolated-home only | DSH web stays the fallback; never share a home between writers |
| **Attachments/images** | no image pipeline in lin | Keep `attachments/` archived; DSH for image tasks |
| **`D:\Snapshots` / recovery snapshots as-is** | `snapshotsDir` points at a nonexistent `D:/Snapshots/linhome-recovery`; actual recovery snapshots are under `C:/Linhome/snapshots/linhome-recovery`; test a real restore before relying on it | Keep both stores; reconcile and drill restore |

### Can be dropped / deferred (with evidence)

- **The web UI stack as a lin requirement** (client/apps/api/host/typert, 93k-line web app):
  `lin` has no browser UI; keep DSH web only while it is the fallback.
- **Cordis profile/plugin machinery for lin**: 5 bundles and 3 external plugin sources are
  DSH-only; `lin` needs `AGENTS.md`, its flags, and (optionally) a memory copy.
- **`session_projcache` (46 files)** and the registry's 29 missing session refs: DSH metadata;
  lin derives its list from journals. Do not promise migration of sessions that have no journal.
- **Experimental/extension/desktop/connectors/MCP history** (gmail/mcp__vs__/lsp calls ~70
  calls in history): no active server; not current requirements.
- **Goals, agent teams, workflows/PTC, session search, automatic compaction, ACL sandbox,
  plugin manager, cost meter, anonymous identity**: 0–4 calls or DSH-only product surface.
- **Attachments/cache (~11 MB)** can be archived rather than migrated; no lin reader today.
- **Skills/todo/web/ask/present**: defer until there is demand; DSH keeps them.
- **Old `deepseek-official` rows in the Lead**: historical; the current route is
  `deepseek-account`; do not rewrite history.
- **Live-port/local-runtime work**: not part of the cutover; keep the cache outside worktrees and
  schedule GPU/CUDA only after the January hardware.

---

## 5. `lin doctor` reference

```powershell
lin doctor --home C:\Linhome\home                              # human report; read-only
lin doctor --home D:\Linhome-lab\home --json                    # machine report
lin doctor --home <stage> --local-cache <cache> --memory-db <copy>
```

**What it checks** (11 checks; fixed order):

| ID | Weight | Gate | PASS / WARN / FAIL logic |
|---|---|---|---|
| `home_fence` | 2 | handover | PASS if `--home` is outside `DSH_HOME`, `~/.dsh`, `C:\Linhome\home`, `C:\Linhome`; FAIL if it overlaps (doctor still reads it read-only) |
| `sessions` | 3 | shadow | FAIL if any journal fails verification, or no journals; WARN if a torn final frame; PASS if ≥1 and all verify |
| `live_port` | 1 | shadow | PASS if `127.0.0.1:5363` is listening; WARN if it is free; never a blocker |
| `memory` | 3 | handover | FAIL if only an external store (the plugin's `~/.dsh` location), no store, or an unreadable/invalid store; WARN if in-home/supplied but with unwritable types or missing FTS; PASS if clean and in-home/supplied |
| `config_anchors` | 2 | handover (anchors) / cutover (profile) | FAIL if `<home>/AGENTS.md` is missing; WARN if no profile or profile bundles resolve outside the home; PASS if anchors present and profile self-contained |
| `credentials_auth` | 2 | handover | WARN unless `.credentials.yaml` is valid **and** `DEEPSEEK_API_KEY` env is set; names refs only, never values |
| `tool_surface` | 3 | cutover | FAIL if any recorded tool call names a tool lin lacks; PASS if all calls are native six + memory; reports lin-safe top-level sessions |
| `subagents_jobs` | 2 | cutover | FAIL if subagent journals, catalogs, or job registrations exist; PASS if none |
| `schedule` | 2 | cutover | FAIL if any active task; PASS if none/absent; WARN if unparseable |
| `workspace_registry` | 1 | cutover | WARN if registry refs lack journals; PASS if all refs on disk or absent |
| `local_runtime` | 2 | cutover | FAIL only if the cache root overlaps a live home; WARN if cache absent or 7B/CUDA missing; PASS if pinned models + CPU runtime present (presence/size only) |

**Readiness** = `round(100 × score / weight)`, where PASS earns the full weight, WARN half,
FAIL zero. Total weight = 23. **Gates:** shadow = no FAIL with gate shadow; handover = no FAIL
with gate shadow/handover; cutover = no FAIL at all. `result` is `READY` when there are no
FAILs, else `NOT_READY`. **Exit codes:** `0` READY, `1` NOT_READY (the report is still
complete; read the gates), `2` usage, `3` home/data error.

**Read-only guarantees:** no write to the home; journals decoded in memory; memory inspected
through a temp copy created outside the home and live fences; no write lease; no content
request; no provider call; the only network action is a loopback TCP connect to the live port.
Tests assert a byte-for-byte unchanged home tree (files hashed) in unit and CLI runs, and the
live-copy test runs against a temp copy only.

**What it does not do:** it does not verify model output, run a turn, inspect attachment
contents, verify the live profile by loading it, check the local model SHA-256 (use
`lin local check --model <id>`), probe whether a running pid is truly alive, or replace the
DSH reader/writer harnesses. It cannot make a home migration-safe; it measures the gaps.

---

## 6. Evidence (offline, copy-only)

Environment: worktree `D:\Lin_projects\worktrees\lin-m13-migration`, branch
`lin/m13-migration` (from `lin/m12-preflight` @ `a87b0358`), Go 1.27.1, `lin 0.11.0`.
Live home `C:\Linhome\home` (profile `web`), live memory
`C:\Users\DmSh\.dsh\dsh-living-memory`, live port 5363 (node pid 21468). Evidence files are
under the gitignored `<work>\.soak\evidence\`.

### 6.1 Doctor runs

| Run | Command | Result | Readiness | Gates |
|---|---|---|---|---|
| live (read-only) | `lin.exe doctor --home C:\Linhome\home --local-cache D:\Lin_projects\worktrees\local-runtime\tools\local-runtime\.cache --json` | exit 1, NOT_READY | **33%** (7.5/23) | shadow open; handover blocked (`home_fence`, `memory`); cutover blocked (`home_fence`, `memory`, `tool_surface`, `subagents_jobs`, `schedule`) |
| staged full | `lin.exe doctor --home <work>\.soak\stage\home --local-cache <cache> --json` | exit 1, NOT_READY | **48%** (11/23) | shadow open; handover **open**; cutover blocked (`tool_surface`, `subagents_jobs`, `schedule`) |
| staged, schedule excluded | `lin.exe doctor --home <work>\.soak\stage-handover\home --local-cache <cache> --json` | exit 1, NOT_READY | **57%** (13/23) | shadow open; handover **open**; cutover blocked (`tool_surface`, `subagents_jobs`) |

Live snapshot (`2026-12-14T09:49:15Z` / 12:49 MSK), `doctor-live.json`: sessions 27 (2 top,
25 subagent), 86,718 events, 55,152,878 B (52.6 MiB), 0 torn, 0 corrupt, 26 compactions,
65 catalogs, 4,621 job rows; memory 35 active (fact 12, result 11, task 4, decision 3, todo 3,
lesson 2),
FTS 35, edges 103, entities 74, boards 26, 15 unwritable types, WAL 4,548,512 B; schedules 13
(5 active, 8 ended); tools 11,638 calls, 8,823 native (75.8%), 2,815 non-native; 62 distinct
tool names; 54 tools in the latest header (55,221 B compact tool array / ≈58,126 B raw);
workspace 12/31 refs, 2 on disk, 29 missing;
local cache 1,702,064,837 B, smoke/1.5B present, 7B missing, CPU runtime installed, no NVIDIA
GPU, 40.8 GiB available RAM; live port 5363 listening.
A final regeneration at 09:50:13Z saw 86,800 events / 11,649 calls (same readiness 33 and the
same gates); the evidence JSON in `.soak/evidence/` is that latest run, while the numbers in
this section are the 12:49 snapshot. Live counts drift by design while the line works.

Staged runs (`doctor-staged-full.json`, `doctor-staged-handover.json`): the same 27 journals
and 35 memory rows, copied main+wal+shm; the full copy keeps `schedule.json` (5 active →
`schedule` FAIL); the handover copy omits it (`schedule` PASS). Both stage runs show
`home_fence` PASS and `memory` WARN (15 unwritable rows), so handover opens while the
cutover stays blocked.

Staged copies were created from the live home read-only with a Node copy script
(`<work>\.soak\stage.cjs`): 27 journal files, `AGENTS.md`, `.credentials.yaml`,
`storages/{schedule,workspace}.json`, `profiles/web/{package.json,cordis.patch.yml}` and
memory main + WAL + SHM. The copies live under `.soak/` (gitignored), outside every fence.

### 6.2 Read-only and secret-hygiene checks

- Live files hashed before/after the live doctor run: 33 files (27 journals + schedule/
  workspace/AGENTS/credentials/profile patch + package), **0 changed**. The three SQLite files
  could not be hashed with PowerShell `Get-FileHash` because the live plugin holds them open
  (sharing violation); `lin doctor` read and copied them successfully. The live-copy test
  instead hashes the stable live files it reads (`AGENTS.md`, `.credentials.yaml`,
  `profiles/web/*`) before and after the doctor runs and asserts equality; the copy home is
  hashed before/after and asserted byte-identical.
- Secret hygiene: the live `.credentials.yaml` values (4 values extracted in the test only)
  do not appear in the JSON or human output; the doctor reports only version, counts and ref
  names. Unit and CLI tests repeat this against fixture secrets.
- No provider contact: the local-route runs use loopback only; no `DEEPSEEK_API_KEY` was
  exported in this work; the live gateway was not called.

### 6.3 Tests and build

```powershell
cd D:\Lin_projects\worktrees\lin-m13-migration\tools\lin
gofmt -l .                    # empty
go vet ./...                  # exit 0
go build -o lin.exe .\cmd\lin # lin 0.11.0
go test ./...                 # all packages green (~2 min; includes live-copy doctor test)
go test ./internal/doctor -v  # 18 unit tests: good home, live fence, external/staged memory,
                              # supplied memory + live-path refusal, unknown types, schedule,
                              # tool/subagent gaps, torn/corrupt, missing anchors, profile deps,
                              # credentials/secret leak, local fence, port seam, workspace,
                              # missing home, credential shape, path helpers
go test ./cmd/lin -run 'TestDoctor' -v  # usage/help, human+JSON, blockers exit 1, live copy
go test ./internal/doctor -run TestSuppliedMemoryDBAndLivePathRefusal -v
```

The live-copy test logs:
`live copy: 27 journal files, 27 sessions (2 top-level, 25 subagent), 86,376 events; memory
active=35 unsupported=15; result=NOT_READY readiness=48; handover=true cutover=false`
(the event count is a copy-time snapshot; the live doctor snapshot above was 86,718, and the
number grows as the live session works).
It skips cleanly under `-short` or when `C:\Linhome\home\sessions` / the live memory store is
absent. It runs the shipped copy only; no live file is opened for writing.

---

## 7. Open decisions for Dima

Each row has a safe default if no decision is made: **keep DSH doing that job**.

| # | Decision | Safe default | Why it matters |
|---|---|---|---|
| 1 | Tool path: build a `vs_*`/`apply_patch`/broader-shell path for lin, or keep the Lead on DSH? | Keep Lead on DSH | 2,151/8,149 Lead calls need missing tools; without this the Lead cannot move |
| 2 | Workspace policy: external workspace allowlist vs home-as-parent vs copied workspace? | Copied workspace for the clock; stay on DSH for real projects | lin confines tools to `<home>/workspace` |
| 3 | Schedules: build lin scheduler, or export 5 tasks as manual checklist? | DSH remains deliverer; export a checklist if DSH is ever stopped | 5 active tasks target the Lead |
| 4 | Subagents/jobs: build continuable subagent/job engine, or drop the capability? | Keep on DSH | 25 subagent journals + 4,621 job rows; delegation is core to the line |
| 5 | Memory writer: when does lin own writes? Widen types (`result`/`task`) and board/extraction? | DSH single writer; lin reads a refreshed copy | 15 active rows are unwritable by lin; live store is outside home |
| 6 | Auth route: export `DEEPSEEK_API_KEY` for lin, or implement account/credential-store auth? | Export env key per invocation for remote lin; local route needs none | live provider is `deepseek-account`; lin reads env only |
| 7 | Local route: remote primary, or invest in 7B stable cache + GPU (January)? | Remote primary; provision 7B stable cache only if wanted | no NVIDIA GPU; 7B missing from production cache; CPU slow |
| 8 | Web fallback: keep DSH web/profile/plugins installed? | Yes, keep for fallback | lin has no web UI; 3 plugin sources live outside home |
| 9 | Restore path: reconcile `D:/Snapshots/linhome-recovery` vs `C:/Linhome/snapshots/linhome-recovery` and drill a restore | Drill restore before any cutover | rollback depends on the real snapshot path |
| 10 | First step: approve staging `D:\Linhome-lab\home` + M1 read-only clock? | Yes (small, reversible) | no change to the live line; produces the first real evidence |

If Dima decides nothing else: **keep DSH as the owner, do not move schedules or memory writes,
and let the next session do only M1 (staged copy + doctor + read-only clock).** Nothing in this
plan requires a move to be useful; the doctor and the staged copy make the decision cheap to
revisit when the line has more time.

---

## Appendix A — source of the live numbers

- `C:\Linhome\home\sessions\--D-Projects-LLM-Hardness-dsh-vs--` — 27 journals; headers,
  permission/model rows, titles, tool calls, job/subagent/compaction rows.
- `C:\Linhome\home\storages\schedule.json` — unit `schedule` v2; 13 tasks (5 active).
- `C:\Linhome\home\storages\workspace.json` — 12 workspaces, 31 refs, 29 missing journals.
- `C:\Users\DmSh\.dsh\dsh-living-memory\memory.sqlite3` (+ `-wal`, `-shm`, `snapshots/`) —
  read through a temp copy; 35 active rows.
- `C:\Linhome\home\profiles\web\{package.json,cordis.patch.yml}` — 5 bundles, 3 external
  plugin sources, manual compaction/restore-point policy.
- `C:\Linhome\home\.credentials.yaml` — 4 records, 1 ref; values not recorded.
- `C:\Linhome\snapshots\linhome-recovery\serie.json` and `D:\Snapshots` — restore assets.
- Local runtime cache `D:\Lin_projects\worktrees\local-runtime\tools\local-runtime\.cache`
  and the M10/M11 soak caches; `lin local list/check` output.
- `tools/lin/internal/doctor/` and `tools/lin/cmd/lin/doctor.go` — the diagnostic itself;
  `tools/lin/internal/doctor/doctor_test.go`, `tools/lin/cmd/lin/doctor_test.go` — tests.
- Prior evidence: `docs/M2-COEXISTENCE.md`, `docs/M3-UI-RESUME.md`, `docs/M4-WEB-DRILL.md`,
  `docs/M5-MEMORY.md`, `docs/M8-SOAK.md`, `docs/M9-PREFLIGHT.md`, `docs/M10-7B.md`,
  `docs/M11-STAGED-COMPACTION.md`, `docs/MINIMAL-HOME.md`, `docs/LOCAL-RUNTIME.md`.
