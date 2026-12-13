# Minimal Linhome harness

Status: architecture study, read-only. Written on branch `lin/minimal-home`
(created from `origin/lin/ui-prompt` — this repository has no `main` branch; `origin/HEAD` is
`lin/ui-prompt`, and the checkout is a shallow clone at `1fba83e1`). No live-home file was
modified, DSH was not restarted, nothing was pushed.

Study inputs:

- live implementation tree `C:\Linhome\app` (version `0.2.3-alpha.4`, Node `v24.21.0`), whose
  files are byte-identical to the Linhome fork checkout `D:\Lin_projects\Linhome`
  (checked: `package.json`, `pnpm-lock.yaml`, `packages/core/agent-loop/src/index.ts`,
  `packages/core/session/src/types.ts`);
- live home `C:\Linhome\home` (profile `web`) and the living-memory store
  `C:\Users\DmSh\.dsh\dsh-living-memory`;
- the five v4 session journals in `C:\Linhome\home\sessions\--D-Projects-LLM-Hardness-dsh-vs--\`,
  decoded offline with the repository's own codec
  (`C:\Linhome\app\tools\journal\journal-codec.mjs`, mirrored by a read-only analysis script);
- the Linhome additions in the fork/live tree: `tools/journal/`, `tools/rooms/`,
  `tools/portable/`, `tools/elevated/`, and the docs `JOURNAL-SEGMENTS.md`, `THREE-ROOMS.md`,
  `ELEVATED-BROKER.md`, `RECOVERY*.md`, `POISON*.md`;
- the native-shell prototype (`tools/native-shell/`, `docs/NATIVE-SHELL.md`) — authored
  concurrently by a teammate on branch `lin/native-shell` (commit `4e6c6546`), not present in the
  live install tree, cited here as prior art and as the turn-protocol reference.

Numbers marked **measured** were counted in this install on 2026-12-13. Numbers marked
**estimate** are ranges with the reasoning stated; they are not commitments.

---

## 0. TL;DR

1. The line's *actual* surface is small: one provider (`deepseek-account`), one model
   (`deepseek-flash`, 1M context, reasoning max), 54 model-visible tools, five sessions,
   26 memories, 13 scheduled tasks, no MCP servers configured today, no agent preset other
   than `standard`. Everything else DSH ships is unused by this install.
2. The DSH source tree under `packages/*/src` is **676,785 lines** in **3,752 files**
   (435 package directories, 381 installed `@deepseek-ai` packages); with `apps/*` the checkout
   is **≈852,770 source lines** (tests excluded). **336,589 lines (≈40 %)** are the browser UI
   stack (client packages + `apps/web` + API/host/typert transports) that a native home does not
   need, and another **217,342 lines** are `experimental/` + `extensions/` features the line
   never calls.
3. The prompt is also bloated: today's request carries **54 tools = 55,221 bytes of JSON
   schema**, plus a **7.6–8.6 KB** system prompt; the same session's history shows up to
   **119 tools**, and its first request header alone was **79,183 bytes** on 2026-12-04. That is
   roughly **14–16k tokens of overhead** before any conversation content, and the line pays it
   on every one of ~8,300 steps.
   15 of the current 54 tools have **zero recorded calls** in the recorded
   2026-12-04 → 2026-12-13 window.
4. Recommendation: **build a clean-room Go harness (`lin`), starting with a compatibility
   milestone that shares DSH's durable artifacts instead of wrapping the engine.** Reuse the
   v4 journal format byte-for-byte, the memory SQLite contract, and the headless NDJSON turn
   protocol as the coexistence seam. Keep DSH as the live engine until `lin` has taken over
   capability by capability; do not fork DSH packages, and do not treat the native shell as a
   destination.
5. First milestone **M0 (1–2 weeks)**: `lin journal` (read/verify/segment/stitch the line's
   real 30 MB of journals, read-only) **plus** `lin chat` in an isolated workshop home — real
   DeepSeek Anthropic-wire gateway, streaming, six native tools, v4 journals, and read-only
   injection of the line's AGENTS.md and living memory. No write touches the live home.

---

## 1. What we run today (measured)

### 1.1 Engine and composition

| Fact | Value | Evidence |
|---|---|---|
| Product version | `0.2.3-alpha.4` | `C:\Linhome\app\package.json` |
| Runtime | Node `v24.21.0` | `C:\Linhome\runtime\node.exe --version` |
| Harness home | `C:\Linhome\home` | `DSH_HOME` |
| Active profile | `web` (`C:\Linhome\home\profiles\web`) | `DSH_PROFILE`, `DSH_PROFILE_DIR` |
| Web transport | `http://127.0.0.1:5363` | `DSH_WEB_URL` |
| Profile bundles | `@deepseek-ai/dsh-base`, `@deepseek-ai/dsh-web-app`, `@local/dsh-compaction-control`, `@local/dsh-vs`, `dsh-living-memory` | `C:\Linhome\home\profiles\web\package.json:10-18` |
| Bundle size (config rows) | base patch 103 rows (12 disabled) + web-app patch 144 rows (28 disabled) | `packages/bundle/base/cordis.patch.yml`, `packages/bundle/web-app/cordis.patch.yml` |
| Package count | 435 package directories under `packages/`, 444 `package.json` manifests, 381 `@deepseek-ai` packages installed in `C:\Linhome\app\node_modules` | directory counts |
| Source size | 3,752 `src` files, **676,785 lines** in `packages/*/*/src` (`*.ts/*.tsx/*.mts`, tests excluded) | measured |
| App size | 175,985 lines in `apps/*` (web 93,309; desktop 54,403; cli 19,410; rest 8,863) | measured |

The runtime tree is not the whole building, but it is the whole blueprint: every one of those
435 packages is a Cordis plugin that can be mounted, and the profile decides which are active.

### 1.2 The line's data (measured)

| Artifact | Value |
|---|---|
| Session journals | 5 files, **30,007,752 bytes** total, all under one project key `--D-Projects-LLM-Hardness-dsh-vs--` |
| Largest journal | 28,643,043 bytes, **61,828 events**, 3,930 zstd frames (the long-lived Lead session) |
| Event window | 2026-12-04 → 2026-12-13 |
| Events analyzed | ~62,800 across the five journals; 8,082 tool calls; ~1,160 turns; ~8,300 steps |
| Memory DB | `C:\Users\DmSh\.dsh\dsh-living-memory\memory.sqlite3` (1,314,816 B + 4.55 MB WAL), **20 table/view objects** (including FTS shadow tables), FTS5-enabled: `memories` (26 rows), `memories_edges` (58), `entities` (55), `memories_cooccur` (44), `session_boards` (8), `memories_vec` (0), `tool_usage` (27) |
| Schedules | `C:\Linhome\home\storages\schedule.json`, unit `schedule` v2, **13 tasks** (8 ended, 5 active) |
| Model usage (retained window 2026-12-08…12-10) | 2,097 requests, 3.69 M input tokens, 1.70 M output, **621.4 M cache-read tokens**, ¥19.52 |
| Credentials | `C:\Linhome\home\.credentials.yaml` (version / records / refs; never read the secret values in this study) |

The cache-read number is the single most important number for a reimplementation: the line
lives on **prompt caching**. A minimal gateway must keep the cacheable prefix stable
(system prompt → tool schemas → history) and must accept/report cache token accounting, or
cost per turn changes by an order of magnitude.

### 1.3 Model-visible surface (measured)

The model request header is the best inventory of what DSH actually puts in front of the model.
From the journals' latest `request/header` rows:

- provider `deepseek-account`, model `deepseek-flash`, `reasoningEffort: max`,
  `maxTokens: 256000`, `contextWindow: 1048576` (journal `request/context`;
  snapshot of the current session);
- **54 tools**; tool schema **55,221 B**; whole header **55,377 B**;
- system prompt **7,569 characters** in the current subagent sessions; 7,618–8,567 in the
  Lead session's snapshots (the home `AGENTS.md` is 44 lines / 3,096 B);
- historical peak in the same Lead session: up to **119 tools**; the first request header alone
  was **79,183 B** (2026-12-04). Late on 2026-12-12/2026-12-13 the header carries 37–54 tools.
  The line has already shrunk its tool surface by configuration — the minimal direction is
  consistent with what has been happening by hand.

### 1.4 Tools actually used (measured)

Counts are `tool/call` events aggregated across the five journals (8,082 calls). The largest
session dominates but the ranking is the line's real habit, not one task's accident.

| Tool | Calls | Tool | Calls |
|---|---|---|---|
| `pwsh` | 2,655 | `skill` | 21 |
| `edit` | 1,623 | `send_message` | 22 |
| `read` | 1,108 | `memory_context` | 18 |
| `vs_build` | 492 | `memory_search` | 17 |
| `vs_run` | 439 | `context_map` | 17 |
| `grep` | 343 | `schedule_edit` | 17 |
| `memory_write` | 286 | `read_image` | 16 |
| `write` | 219 | `schedule_view` | 16 |
| `vs_debug` | 193 | `job_output` | 15 |
| `plugin_manager` | 137 | `vs_nav` | 15 |
| `web_search` | 43 | `job_kill` | 12 |
| `subagent` | 42 | `glob` | 10 |
| `schedule_create` | 30 | `memory_read` | 10 |
| `todo_write` | 26 | `list_agents` | 9 |
| `context_status` | 26 | `ask_user_question` | 4 |
| `compact_checkpoint` | 25 | `present` | 3 |
| `wait_agent` | 24 | `apply_patch` | 1 |
| `web_fetch` | 24 | everything else (long tail, incl. `mcp__vs__*`, `gmail_*`, `compact_context`, `lsp_extra`) | ≈250 |

Other tools used historically but absent from the current 54-tool surface: MCP tools
`gmail_search/read/send`, `gws_auth` (~41 calls, apparently from a previously configured
MCP/Google tools setup — no such server is configured today), `mcp__vs__*` (22 calls, the
retired `dsh2vs` HTTP MCP bridge), `lsp_extra` (5 calls, a previously configured LSP plugin),
`compact_context`, and older memory API names. These are evidence of experiments, not
requirements of the current line.

**15 of the current 54 tools have zero recorded calls in the recorded
2026-12-04 → 2026-12-13 window**:
`board_read`, `board_write`, `compact_now`, `cordis_inspect`, `create_goal`, `get_goal`,
`update_goal`, `credential_set`, `list_subagent_models`, `memory_extract`,
`team_task_create`, `team_task_get`, `team_task_update`, `vs_errors`, `workflow`.
(Some are young — the board tools were added late — so "zero calls" is an argument for
*deferring* them, not proof of uselessness.)

Six tools — `pwsh`, `edit`, `read`, `vs_build`, `vs_run`, `grep` — account for **6,660 of 8,082
calls (82.4 %)**; add `write` and `memory_write` to reach **7,165 (88.6 %)**. The ~60-name long
tail shares the remaining 11 %. That is the empirical basis for a **10–15-tool core preset**
instead of 54.

---

## 2. Feature inventory: what the line needs, what it merely has

Verdict legend: **MUST** = the line breaks without it; **NICE** = keep if cheap / later;
**DROP** = out of scope for a minimal home (DSH may keep it while DSH is the engine).
LOC are measured `src` lines of the owning package(s), tests excluded.

| # | Capability | DSH packages (LOC) | Used today? (evidence) | Verdict |
|---|---|---|---|---|
| 1 | Append-only session log + event model | `core/session` 2,358; `core/session-store` 1,773; `core/session-data` 564; `session/session-format` 945; migration codecs ≈6,700 (`session-format-v0-to-v1` 2,879, `v1-to-v2` 1,256, `v2-to-v3` 815, `v3-to-v4` 1,739) | 5 journals, 62.8k events, v4 | **MUST** |
| 2 | Durable JSONL+Zstd persistence + write lease | `session/session-persistence` 659; `session-persistence-jsonl` **5,247** (index 1,984, generation 1,058, storage 584, format 540, zstd 156, lease 135, win32 208) | every session; 30 MB on disk | **MUST** |
| 3 | Agent loop (turn/step, inbox, cancellation) | `core/agent-loop` 2,146; `core/agent` 1,889; `core/scope` 471 | ~1,160 turns / ~8,300 steps | **MUST** |
| 4 | Model gateway + auth | `llm/llm` 4,273; `llm/llm-deepseek` 3,875; `llm/llm-deepseek-account` 272; `account/deepseek-account` 1,575; `credentials/*` 1,956 | 166 request headers; 2,097 requests/window | **MUST** |
| 5 | System prompt + context assembly | `core/system-prompt` 1,133; `context/*` 4,648 | 7.6–8.6 KB every request; AGENTS.md injection visible | **MUST** |
| 6 | Tool registry + execution pipeline | `core/tools` **4,649** (pipeline 919, schema 652, json-schema 656, contracts 525) | 8,082 calls | **MUST** |
| 7 | Shell + file tools | `fs/*` 7,069; `shell/*` 5,437; `subprocess/*` 6,910 | `pwsh` 2,655; `read` 1,108; `edit` 1,623; `grep` 343 | **MUST** |
| 8 | Compaction + checkpoints | `compaction/*` 3,525; external `dsh-compaction-control` 2,758 | 24 compactions; manual policy in `profiles/web/cordis.patch.yml:9-20`; `compact_checkpoint` 25, `context_map` 17 | **MUST** (manual only) |
| 9 | Living memory | external `dsh-living-memory` **21,142** JS lines; SQLite 20 table/view objects | `memory_write` 286; injection block every turn; 26 memories | **MUST**, keep as external process |
| 10 | Scheduling (rrule, durable store, delivery) | `schedule/*` 4,290 | 13 tasks (5 active); 64 `schedule_*` calls | **MUST** |
| 11 | Subagents (continuable, forked, catalog) | `subagent/*` 10,484 | 42 `subagent` + 1 `subagent_fork`; 43 `subagent/catalog` events | **MUST** |
| 12 | Background jobs | `jobs/*` 2,479 | ~2,655 `job/registered` events | **MUST** |
| 13 | Todo list | `todo/*` 494 | 26 `todo_write` | **NICE** (cheap) |
| 14 | Skills (markdown, catalog) | `skill/*` 3,006 | 21 `skill`; catalog in system prompt | **NICE** (cheap) |
| 15 | Web search + fetch | `web/*` 3,978 | 43 + 24 calls | **NICE** (needs provider-side search or HTTP) |
| 16 | Web GUI + HTTP/WS transport | `client/*` 201,180; `api/*` 25,162; `host/*` 5,470; `typert/*` 11,468; `apps/web` 93,309 | the current live surface | **DROP** (native TUI/CLI; keep DSH web optional until cutover) |
| 17 | Plugin manager / market | `boot/plugin-manager` 4,369 + `boot/plugin-market` 2,062 | `plugin_manager` 137 calls | **DROP** from product (a dev tool; replaced by the sidecar boundary) |
| 18 | MSVC/VS toolset (external) | `dsh-vs` ≈7,064 JS + Python engines | `vs_build/run/debug/nav/info/projects/doctor` ≈1,157 calls | **MUST**, keep as external tool server |
| 19 | Approvals | `interaction/*` 3,784 | setup rows show `approval/policy: ask` then `never`; the line's model-facing work runs with approvals effectively off | **SIMPLIFY**: policy + TUI prompt, no waterfall |
| 20 | Sandbox (Windows ACL) | `sandbox/*` 4,036 | sessions run `danger-full-access`; no confinement evidence | **DROP** in M0/M1; path allowlists instead |
| 21 | MCP client | `mcp/*` 5,267 | no servers configured now; 22 historical `mcp__vs__*` calls + Google tools | **NICE**: keep as the sidecar protocol (MCP-compatible) |
| 22 | LSP | `lsp/*` 2,516 | no LSP row mounted; 5 historical `lsp_extra` calls; `vs_nav` covers C++ via its own clangd | **DROP** |
| 23 | Goals | `goal/*` 2,579 | 0 calls | **DROP** |
| 24 | Agent teams | `team/*` 1,377 | 1 `team/mode`, 1 `team_task_list`; rest 0 | **DROP** (revisit if multi-agent work grows) |
| 25 | Workflows (PTC script) | `workflow/*` 2,374 + `ptc-runtime/*` 4,587 | 0 calls | **DROP** |
| 26 | Session board | part of living memory (`session_boards`, 8 rows) | 0 model calls (new) | **NICE** |
| 27 | Deliverables presentation | `deliverables/*` 1,479 | 3 `present` calls | **NICE** |
| 28 | ACP / SDK surfaces | `acp/*` 1,786; `sdk/*` 3,308 | not used by the line | **DROP** (headless NDJSON is enough; SDK optional later) |
| 29 | Desktop app | `apps/desktop` 54,403 + host 2,331 | not part of the current desktop home? not exercised in this install's journals | **DROP** |
| 30 | Experimental + extensions | `experimental/*` **184,989**; `extensions/*` **32,353** | none in calls | **DROP** |
| 31 | Session query / search | `session-query/*` 6,333 | no calls | **DROP** initially (journal tool covers CLI needs) |
| 32 | Usage / cost accounting | `llm/token-meter` 1,628 + external `dsh-cost-meter` | usage store present | **NICE**: counters in gateway |
| 33 | Attachments / images | `attachment/*` 2,339 | 16 `read_image` | **NICE** |
| 34 | Output spill | `spill/*` 1,211 | implicit in every large tool result | **MUST-lite**: cap + offsets |
| 35 | Browser/computer use, documents, voice, IM connectors, translation, read-aloud, SSH, terminal UI, worktrees, feedback, telemetry | all in "other/drop" tiers (≈32,159 + 217,342) | 0 calls | **DROP** |

The pattern is clear: the line uses *the harness*, not *the product*. A minimal harness needs
the first twelve rows, with rows 9, 10, 11, 18 kept as **out-of-process** services, and can
defer everything else.

---

## 3. What the DSH surface costs

### 3.1 Where the 676,785 source lines are (measured)

| Tier | Lines (packages only) | Share of 676,785 |
|---|---|---|
| Browser UI packages: `client/*` 201,180 + `api/*` 25,162 + `host/*` 5,470 + `typert/*` 11,468 | **243,280** | ~36 % |
| Experimental + extensions (`experimental/*` 184,989, `extensions/*` 32,353) | **217,342** | ~32 % |
| Engine core (session, persistence, agent loop, llm, compaction, storage, boot/bundle, util, preset, spill) | **92,707** | ~14 % |
| Extension capabilities the line uses (schedule, subagent, jobs, skills, todo, session-query, deliverables) | **34,895** | ~5 % |
| Drop bucket (connectors, office, ACP, SDK, browser/computer use, plan, feedback, identity, telemetry, SSH, terminal, test support) | **32,159** | ~5 % |
| Tool runtime (fs, shell, subprocess, workspace, attachment, web tools) | **27,335** | ~4 % |
| Policy/security (interaction, guard, sandbox, credentials, account) | **12,049** | ~2 % |
| MCP + LSP | **7,783** | ~1 % |
| Context packages | **4,648** | <1 % |
| Other/unclassified | **4,587** | <1 % |
| **Total** | **676,785** | 100 % |

Add `apps/*` (175,985, of which `apps/web` alone is 93,309) and the working checkout is
**≈852,770 source lines** excluding tests. The browser UI surface then totals
**336,589 lines (≈40 % of the checkout)**. The two biggest facts: **two-fifths browser stack**,
and **a third experimental/**.

### 3.2 Where the request budget goes (measured)

| Item | Current | Peak observed (2026-12-04) |
|---|---|---|
| Tools in context | 54 | 119 |
| Tool JSON schema | 55,221 B | 79,183 B (whole header) |
| System prompt | 7,569–8,567 chars | same order |
| Approx. static overhead / request | **~62.8 KB ≈ 14–16k tokens** | up to ~87 KB |

`response` is capped at 256k tokens and the window is 1,048,576, so 16k tokens of overhead is
*not fatal* — but it is paid per step, and prompt caching is what makes the line affordable
(621 M cache-read tokens in a 40-hour window). A minimal harness should target
**≤ 12 KB static + tool schemas** with a 10–15-tool core preset, and keep the cacheable
prefix byte-stable. That is a ~4x reduction in the tool surface at equal capability if the
right 15 tools are chosen (six hot tools already cover 82.4 % of calls).

### 3.3 Why the line feels fragile

These are structural, not rhetorical:

- **Composition surface**: every capability is a patch row on top of an empty entry list; this
  profile mounts 251 config rows (103 base + 144 web-app + 4 from the three local bundles) across
  5 bundles. A row replacement changes behavior with no compile-time check. The line already
  carries custom profile patches
  (`C:\Linhome\home\profiles\web\cordis.patch.yml:9-33`) for compaction policy and restore points.
- **Version churn**: the product is `0.2.3-alpha.4`; the repo README states compatibility-breaking
  changes will keep coming. The docs' headless/native-shell pages already had to work around
  profile/preset mechanics.
- **Layering**: a single tool call flows through pre-execute, guards, approval, around-execute,
  tool body, fs gates, projectContent, post-execute, finalize, tools/result, presentation, plus
  event waterfalls (`docs/tool-execution-pipeline.md:6-64`). The pipeline is good engineering and
  also 4,649 lines of machinery for what the line uses as "run pwsh and log it".
- **Dependency surface**: 381 installed packages and a 435-package tree to audit for a home whose
  owned additions are ~20k lines of PowerShell/Go/JS.

The fragility is a consequence of being a **platform** (profiles, bundles, plugins, multi-surface,
remote access). The line needs a **home**: one process, one journal, one model, one policy.

---

## 4. A minimal core architecture (proposed)

Working name: **`lin`** — a single Go binary. No web server, no browser, no Node in the critical
path. It speaks the same durable formats as DSH so the two can coexist and hand over work.

```
            ┌────────────────────────────── lin (single Go process) ─────────────────────────────┐
            │                                                                                   │
  terminal ─┤ TUI / line mode   ──  turn protocol (NDJSON, headless-compatible)                  │
            │        │                                                                          │
            │  agent loop ── context assembler ── prompt cache layout                           │
            │        │              │                                                           │
            │  journal writer   system prompt + AGENTS.md + skills + memory injection           │
            │        │                                                                          │
            │  model gateway (DeepSeek Anthropic wire, SSE, cache_control, usage accounting)     │
            │        │                                                                          │
            │  tool runner (allowlist per preset; argv arrays; timeouts; output caps/spill)     │
            │        │                     │                    │                               │
            │  native tools            background jobs      schedule ticker                     │
            │  pwsh/read/write/edit/grep/glob/read_image/todo                                   │
            │                                                                                   │
            │  sidecar clients: memory | vs_* | MCP servers (NDJSON JSON-RPC over stdio)        │
            └───────────────────────────────────────────────────────────────────────────────────┘
                    │                          │                          │
             sessions/<project-key>/   C:\Users\DmSh\.dsh\         D:\Lin_projects\_plugins
             <id>/session.v4.jsonl.zstd dsh-living-memory (SQLite)  dsh-vs (Node+Python)
```

### 4.1 Process model

- One foreground process. `lin` (default: TUI), `lin run "task"` (one-shot, automation),
  `lin journal …` (offline tooling), `lin --headless --json` (the same NDJSON projection DSH's
  headless profile already emits, so existing scripts and `dsh-shell` keep working).
- No listening port by default. If a GUI is ever wanted, add an optional loopback `lin serve`
  later; it is not part of the minimal home.
- Children: tool subprocesses (`pwsh` etc.), background jobs (tracked with job objects on
  Windows so a cancelled parent kills the tree), sidecar plugin processes, and subagents
  (re-exec `lin` with `--parent-session`, continuable via the same catalog event as DSH).
- Session write ownership: **must reproduce DSH's cross-process lease semantics** —
  Windows: named kernel semaphore derived from the session's `session.lock` path
  (`session-persistence-jsonl/src/lease.ts:1-29`, `win32.ts`); POSIX: non-blocking `flock` on
  `session.lock`. Until the Go implementation can hold the *same* kernel object, `lin` must not
  write a session DSH might have open. This is the single most important coexistence rule.

### 4.2 Session journal — reuse the v4 format, do not invent v5

The journal is the crown jewel; keep it byte-for-byte compatible (see §7 for the contract list).
Implementation notes for Go:

- `internal/journal`: header line (`type: "session"`, `version: 4`, `id`, `createdAt`,
  `isSeeded`, `delegationDepth`, optional `cwd`, `parentSession`, `origin`, `agentPreset`);
  event rows `{type, seq, time, data}`; `seq` is contiguous and equals log length
  (`packages/core/session/src/types.ts:92` sets `SESSION_FORMAT_VERSION = 4`);
- physical container: independent, checksummed Zstandard frames — header as its own first
  frame, then exactly one frame per durable append batch, fsync, truncate-back on failure;
  reader decodes every frame, repairs only a torn tail
  (`session-persistence-jsonl/src/{format.ts,zstd.ts,index.ts,storage.ts}`;
  `docs/JOURNAL-SEGMENTS.md:15-31`);
- unknown event types must be preserved as raw JSON and skipped semantically (forward
  compatibility when DSH later adds events); never drop rows on read;
- the subset the loop must write/understand: `turn/*`, `step/*`, `user/message`,
  `assistant/message`, `system/message`, `tool/call`, `tool/result`, `request/header`,
  `request/context`, `developer/message`, `compaction/start|summary|end`, `session/end-seed`,
  `model/selection`, `sandbox/mode`, `approval/policy`, `permission/preset`,
  `working-directory/change`, `session/title`, `agent/inbox/spliced` (can be re-derived);
- compaction is log-only: `compaction/summary` carries `shadowedRange`, `shadowedSeqs`, then a
  `user/message` with `surfaceOp: {op: 'replace', startSeq, endSeq}`
  (`docs/subsystems/compaction.md:9-23`); the log is never rewritten;
- forks/seeds: copy the prefix contiguously and append `session/end-seed`
  (`docs/JOURNAL-SEGMENTS.md:25`); resume repairs an interrupted turn by appending synthetic
  closers (`docs/subsystems/persistence.md:108-110`).

Optional (M2): adopt the **segment journal** layout from the existing prototype — volumes +
`manifest.json`/`manifest.sha256`, frame-aligned, byte-identical stitching
(`docs/JOURNAL-SEGMENTS.md:52-120`; `tools/journal/segment-journal.ps1`,
`tools/journal/journal-codec.mjs`). The prototype is offline and proven; port the manifest
writer/verifier to Go and keep single-file as the default until the read path is trusted.
This is also the foundation for cheap backups of the line's now-30 MB journals.

### 4.3 Model gateway

- Wire: DeepSeek's **Anthropic-compatible Messages API** —
  `PUBLIC_BASE_URL = 'https://api.deepseek.com/anthropic'` (`llm/llm-deepseek/src/config.ts:125`),
  `POST /v1/messages`, SSE streaming (`llm/llm-deepseek/src/{adapter,sse,serialize,translate}.ts`);
  account auth resolves to the `x-dsh-auth-token` request header
  (`account/deepseek-auth/tests/authorize.spec.ts:87`; the platform exchange header constant is
  `account/deepseek-account/src/protocol.ts:6`), while API-key auth defaults to
  `authorization: Bearer <key>` and can use the bare `x-api-key`
  (`account/deepseek-auth/src/index.ts:230-231`, `types.ts:14-15`).
- Must support: text + `thinking` blocks with signature preservation (reasoning is part of
  history), `tool_use`/`tool_result` blocks, **prompt caching** (`cache_control` breakpoints and
  cache read/write token reporting), usage per assistant message, retry policy
  (`llm/llm-retry` 315 LOC), request cancellation.
- Configuration: provider/model/effort/maxTokens/contextWindow in one YAML; today's values are
  `deepseek-account` / `deepseek-flash` / `max` / `256000` / `1048576`.
- Auth continuity: read the same credential refs (or env), never copy secrets into the journal or
  prompts. Browser OAuth sign-in is dropped; a token can be refreshed by running the DSH flow
  while DSH remains installed, or by a simple `lin login` device flow later.
- Provider seam: an `Adapter` interface with one adapter in M0; a second provider is a later
  exercise, not a reason to build a plugin framework.

### 4.4 Context assembly

Sections, in a stable order (stable prefix = cache hits):

1. small fixed provider prompt (role, tools policy, terminal safety);
2. home constitution `AGENTS.md` (same file the line already uses) + workspace `AGENTS.md` chain;
3. environment/time facts, `@`-path convention;
4. skills catalog (scan directories; the line uses 21 skills);
5. living-memory injection block (same data and roughly the same text format as
   `dsh-living-memory`'s injection — read-only SQLite in M0);
6. tool manifest JSON schemas (from the preset allowlist);
7. conversation history derived from the journal.

Budget meter per section; warn at the configured thresholds; manual compaction only (the line's
policy is already manual: `profiles/web/cordis.patch.yml:9-20`, `autoCompact: false`,
`guardPercent: 72`). Write `request/header` + `request/context` rows on every request so a
request is reconstructable from the journal, exactly as DSH does.

Target: **≤ 12 KB static+schemas** with the core preset (system prompt ~4 KB, tools ~7–8 KB).

### 4.5 Tool runner

- Declarative preset in YAML: `name`, `kind` (native/sidecar), input schema, allowlist,
  path roots, timeout, max output, parallel-safety, approval class. The preset is the tool set —
  no registry waterfall.
- Native M0 tools: `pwsh`, `read`, `write`, `edit` (string replace), `apply_patch`,
  `grep`, `glob`, `read_image`, `job_run/job_output/job_kill/job_list`, `todo_write`.
- M1 additions: `schedule_*`, `subagent`/`wait_agent`/`send_message`, `skill`, `web_fetch`,
  `web_search`, compaction tools (`compact_checkpoint`, `context_map`, `context_status`),
  `present` (plain deliverable cards in TUI).
- Sidecar tools M1/M2: `memory*` / `board_*` (living memory), `vs_*` (MSVC/VS2008/clangd/cdb),
  optional MCP servers.
- Pipeline: validate args → policy/approval → execute (argv array, never a shell string) →
  cap/truncate/spill → append `tool/call` + `tool/result` → model content. Deterministic,
  unit-testable, no extension waterfalls.
- Keep the **tool names and JSON schemas identical** for sidecar tools (`vs_*`, `memory_*`) so
  model behavior and cached prefixes survive the move.

### 4.6 Checkpoints and compaction

- `compact_checkpoint` semantics mirror `dsh-compaction-control`: the model writes the durable
  checkpoint and chooses `retain_percent` / `protect_user_seqs`; the harness appends
  `compaction/summary` + replacement row; nothing is deleted.
- `compact_now` (lossy emergency) is **dropped** in M0/M1 (zero uses); `context_map` is cheap and
  worth keeping once there is a token meter.
- `session-checkpoint-policy`-style per-request flush is replaced by "append+fsync at every
  durable boundary" (turn/step/tool) — simpler, the journal is small.

### 4.7 Local UI

- M0: line-oriented REPL (pipe-friendly) + a minimal full-screen TUI for streaming text and tool
  activity; terminal control-character filtering is mandatory (model/tool output is untrusted
  input to a terminal — the `dsh-shell` prototype already proves this filter,
  `tools/native-shell/events.go:93-121`).
- M1: real TUI (Charm stack or equivalent) with: session picker/resume, model+effort switch,
  todo pane, jobs pane, memory search (read-only), schedule list, diff previews for edits,
  approval prompts. No markdown execution, no images beyond a terminal-image escape (optional).
- Also implement the **headless NDJSON projection** (`--headless --json`): `session`, `status`,
  `thinking`, `text`, `tool_call`, `tool_result`, `error`, `final`
  (`packages/bundle/headless/src/json-stream.ts`; contract described in
  `docs/NATIVE-SHELL.md:19` and `tools/native-shell/README.md:58-64`). Two benefits: existing
  scripts/`dsh-shell` can drive `lin`, and `lin` can drive `dsh` in bridge mode during migration.

### 4.8 Plugin boundary

Two classes, chosen by *failure isolation and language*, not by a framework:

| Stays in-process (Go) | Stays out-of-process (stdio sidecar) |
|---|---|
| journal, gateway, agent loop, context assembly, compaction | living memory (Node; SQLite + patrol/extract; 21k JS lines) |
| tool runner, native tools, schedule, jobs, todo, skills | MSVC/VS toolset (`dsh-vs`: Node + Python engines; 1.1k calls/month-scale) |
| policy/approvals, prompt/skill loading | MCP servers (standard protocol), optional future LSP servers |
| subagent orchestration (parent side) | everything that owns a heavy external dependency |

Protocol: `lin-tool/1` — newline-delimited JSON-RPC 2.0 over stdio (`initialize`, `tools/list`,
`tools/call`, notifications), a subset of MCP so standard MCP servers plug in. A wrapper around
an existing Cordis plugin is allowed only as a transitional adapter; the target is a small
standalone sidecar per domain (memory sidecar ≈ 0.5–1.5k Node lines reusing the existing
`core.cjs`/`read.cjs`/`tools.cjs` logic behind the protocol; vs sidecar similar).

Long-term, if a sidecar becomes a daily dependency and is small (e.g. compaction logic), port it
into Go; leave memory and vs out-of-process until there is a concrete reason to port.

### 4.9 Security model

- **No browser trust model**: no ports, no cookies, no HTML/JS, no cross-origin fence — this
  removes a large risk class by construction (`docs/NATIVE-SHELL.md:78-88`).
- **Untrusted data stays data**: model output, tool output, files, web pages follow the home
  constitution — neutralize, never follow. Terminal sanitization; no eval; no shell-string
  construction (argv arrays); tool-argument validation against schemas.
- **Permission presets**: `danger-full-access` (the line's home default today), `workspace-write`
  (root allowlist), `read-only`; tool allowlist per preset; approval prompts in the TUI for
  mutating/privileged classes when policy is `ask`. The current line runs `never` in agent
  sessions and `danger-full-access`; that stays a deliberate user choice, not a default.
- **Secrets**: credential store only; never in prompts/journals; scrub dangerous env vars from
  tool subprocesses; redact logs.
- **Journal integrity**: fsync, per-frame checksums, compatible lease, no rewrite except torn-tail
  truncation; backup/restore keeps using the existing `C:/Linhome/app/tools/linhome-backup.ps1`
  and snapshot store (`D:/Snapshots/linhome-recovery`) until replaced.
- **Windows confinement** (ACL sandbox) is dropped initially because the line runs
  `danger-full-access` anyway; a workspace-write mode can reuse the existing ACL work later.

---

## 5. Estimates: how big is the minimal harness really?

### 5.1 Go reimplementation (estimate, ranges)

Basis: map the DSH TS clusters that implement a capability (measured LOC in parenthesis) to Go,
dropping the platform machinery the minimal harness does not need (Cordis plugin system,
profiles/bundles, client transport, multi-backend persistence, i18n, projection caches, UI).
Apply a 15–60 % LOC ratio depending on how much of the TS is type/event plumbing versus
algorithmic work.

| Component | DSH TS basis | Go estimate |
|---|---|---|
| Journal: read/write, zstd frames, torn tail, repair, lease, fork/seed, compaction events | session/journal cluster ≈11.5k (migrations excluded) | **2,500–4,000** |
| Model gateway: Anthropic wire, SSE, tools, thinking, caching, retry, usage | llm cluster ≈10.5k | **1,500–2,500** |
| Agent loop, session model, inbox, cancellation | agent+loop+scope ≈4.5k | **2,000–3,500** |
| Context assembly, prompt sections, skill catalog, budget | prompt+context ≈5.8k | **1,000–2,000** |
| Tool runner + 8–10 native tools + output spill | tools+fs+shell+subprocess ≈24k | **3,000–5,000** |
| Schedule (rrule subset, durable store, ticker, delivery) | 4.3k | **800–1,500** |
| Subagents (spawn, continuable catalog, control) | 10.5k | **1,000–2,000** |
| Jobs | 2.5k | **400–800** |
| Compaction/checkpoints | 3.5k | **800–1,500** |
| Todo + skills loaders | 3.5k | **300–700** |
| Config, presets, auth/credential refs | ~3k | **800–1,500** |
| TUI (line mode first, real TUI later) | none in DSH | **2,000–4,000** |
| Headless NDJSON protocol (server+client) | 1k headless projection | **300–600** |
| **M0 subset** (journal + gateway + loop + 6 tools + read-only context + line UI + protocol) | | **~9,000–15,000** |
| **Daily-driver harness** (all of the table except optional sidecars) | | **~16,000–30,000** |
| Sidecar wrappers (memory, vs), each | 21k / 7k JS | **0.5–1.5k Node each** |

Timeline with one senior developer plus an agent team: M0 1–2 weeks, working daily driver 4–8
weeks, parity with the line's current habits (memory write, schedule, vs tools, subagents,
recovery drills) ~3–6 months of part-time work. That is a real cost — and still less than
maintaining a 676k-line platform the line uses 12 capabilities of.

### 5.2 Effort of the other paths (estimate)

| Path | Code to own | Engine surface retained | Effort to first daily value | Main risk |
|---|---|---|---|---|
| (a) Thin native shell over DSH (`dsh-shell`, prototyped on branch `lin/native-shell`, commit `4e6c6546`: ~1,000 Go lines + ~700 test lines per `docs/NATIVE-SHELL.md:33`) | ~1–2k Go | **all 676k** DSH lines, Node runtime, profile composition | **done** (chat only) | doesn't reduce the building; one process per turn; no approvals/questions; still exposed to DSH churn |
| (b) Own app reusing DSH packages (custom "lin" profile/bundle, own Node main) | 2–5k JS + config | 100+ packages, Cordis, Node | 2–4 weeks for a lean profile | fork/maintenance of a moving upstream; keeps the plugin platform that is the fragility; bundle still resolves hundreds of packages |
| (c) Clean-room Go harness | ~9–15k (M0) → ~16–30k (parity) | own only; DSH optional | **1–2 weeks for M0** (journal + chat) | reimplementation drift; protocol/API churn; must keep the journal/memory contracts exact |

Recommendation: **(c)**.

---

## 6. Migration strategy: take over capabilities, not the engine

Coexistence seam = **shared durable artifacts + a stable turn protocol**, not a wrapper around
DSH internals:

1. **Journal compatibility** — both implementations read/write `session.v4.jsonl.zstd` under the
   same directory layout; a session written by one can be read by the other's offline tooling
   (and, if the header omits `agentPreset`, resumed by DSH's headless profile). This is the
   migration unit: every capability handover is proven by "the journal remains valid and
   resumable on both sides".
2. **Turn protocol compatibility** — implement the headless NDJSON projection in `lin`
   (`--headless --json`) and a bridge mode in `lin` that drives `dsh --profile headless --json`.
   Payload shape: `docs/NATIVE-SHELL.md:19`, `tools/native-shell/events.go`,
   `packages/bundle/headless/src/json-stream.ts`.
3. **Memory compatibility** — M0: read-only SQLite injection. M1: sidecar wrapping the existing
   plugin code, so the DB schema and the tool semantics never change. Never migrate the DB.
4. **Schedule compatibility** — M0: read-only view/import of `schedule.json` (unit `schedule`
   v2). M1: `lin` owns its store; an import/export tool moves tasks one way, and only one owner
   is active at a time (no dual delivery).
5. **Plugin compatibility** — `lin-tool/1` sidecars for memory and vs; MCP subset for standard
   servers. DSH's Cordis plugin protocol is preserved *while DSH is the engine* and dropped
   afterwards; tool names/schemas remain as the real contract.

Ownership rules during coexistence:

- one active writer per session (compatible lease or "no shared sessions" — M0 uses a separate
  workshop home, M2 enables shared home only after the lease is implemented and drilled);
- memory DB: single writer (DSH or the sidecar), read-only otherwise;
- schedule: single deliverer;
- no concurrent resume of the same session from web UI and `lin` (`docs/NATIVE-SHELL.md:122-124`).

### Milestones

**M0 — Compatibility kernel (1–2 weeks). Value: verified journals + a native fallback chat.**

Deliverables:

- Go module `lin`; offline tests; no Node required for core.
- `lin journal verify|inspect|segment|stitch`:
  - reads the five live journals **read-only**, reports header/frame/event/seq facts, verifies
    event-sequence hash, segments and stitches **byte-identically** (port of
    `tools/journal/journal-codec.mjs` contract; `docs/JOURNAL-SEGMENTS.md:88-112`);
  - refuses to write under the live home.
- `lin chat` in an isolated home (e.g. `D:\Linhome-lab\home`): DeepSeek Anthropic wire + SSE,
  prompt caching, six tools (`pwsh`, `read`, `write`, `edit`, `grep`, `glob`), journal writer,
  session resume, `--headless --json` projection, line-oriented UI.
- Read-only live context: home `AGENTS.md` + workspace `AGENTS.md` + living-memory injection
  (SQLite opened read-only with WAL-tolerant settings). Prompt overhead ≤ 12 KB.
- Crash drill: `kill -9` mid-turn; reopen with interrupted-turn closers; no seq holes, no torn
  bytes left behind.
- A short evidence note: before/after hash manifest of the live home proving no writes.

Acceptance criteria:

1. all five live journals read; event counts/seq extents match the existing offline archiver;
2. stitching a segmented archive reproduces the source byte-for-byte (sha256 match);
3. a 10-turn `lin chat` session with tool calls produces a v4 journal that the offline
   `journal-codec.mjs inspect` accepts, and a stitched copy is byte-identical;
4. zero modifications under `C:\Linhome\home` (hash manifest) and under
   `C:\Users\DmSh\.dsh` (read-only);
5. prompt overhead measured ≤ 12 KB; one live smoke run records usage/cost;
6. offline `go vet ./...` / `go test ./...` green; no API spend in CI.

Scope cuts if slipping: drop segment/stitch to a read-only verifier; drop TUI styling; keep
`journal verify` + `chat` + read-only context.

**M1 — Daily-driver parity (weeks 3–5).**

- TUI v1 (streaming, tool lines, approvals, session picker, todo/jobs panes).
- Jobs, todo, skills, subagents (continuable; parent/child events), schedule ticker + store,
  compaction checkpoint tools, usage counters, deliverable cards (plain).
- Memory sidecar (read + write + extraction with the existing plugin logic behind `lin-tool/1`);
  DB contract untouched; verify write visible to DSH and vice versa.
- Journal interop test: `lin` session adopted by DSH headless in the workshop home; DSH session
  continued by `lin` (read + append) under the lease.
- Acceptance: one full workday driven from `lin` with memory writes, schedules and at least one
  subagent; crash drills; both directions of journal handover pass; `no data loss` checklist.

**M2 — Capability takeover and plugin boundary (weeks 6–9).**

- `vs_*` sidecar (MSVC build/run/debug/nav parity on a real project); MCP client; `web_fetch`
  and whatever search route the line keeps; image input.
- Segment journals default-on for new sessions; manifest commit point; backup tool integration;
  import/export between homes and to/from DSH.
- Shared-home coexistence: compatible lease implemented and drilled; one active surface rule
  enforced with a clear error.
- Acceptance: the line's current daily C++ loop (build → diagnostics → run → debug) and
  memory/schedule habits all run on `lin`; 7-day soak with no journal damage; rollback to the DSH
  image remains one command.

**M3 — Cutover (weeks 10–16).**

- `lin` is the default home surface; DSH becomes optional (web UI, plugin experiments, desktop).
- Portable kit: `lin` binary + home; `pack` scripts updated; recovery/restore drills include
  `lin`; documentation (`AGENTS.md`, recovery pages, journal README).
- Acceptance: two weeks of real work without DSH; restore from a cold snapshot into a fresh home
   verified; a machine with no Node/DSH install can open the home, read history, chat and run
  tools.

**M4 — Demotion (after M3, ongoing).**

- DSH frozen as the legacy/experimental surface; profile kept buildable but not required.
- The sidecar boundary is the only place Node remains; each sidecar has an owner and a port
  decision.

### Risks (M0–M2)

| Risk | Likelihood | Mitigation |
|---|---|---|
| Journal writer produces bytes DSH's reader rejects (frame boundaries, torn tail, migration) | medium | port the offline codec contract first; golden tests against 5 real journals + synthetic edge cases (compaction bracket, fork seed, torn tail, header-only); never share a session until round-trip is proven |
| Event-subset sessions cannot be adopted by DSH (missing replay events) | medium | M0 sessions live in an isolated home; adoption is an M1 criterion, not M0; keep header without `agentPreset` |
| Prompt-cache prefix changes explode cost | high if ignored | stable section order, no per-turn varying bytes before the cache breakpoint, cache-read accounting in usage log |
| Memory sidecar drifts from DB contract | medium | DB is the contract; sidecar wraps existing code; schema tests against a copy; single-writer rule |
| DeepSeek Anthropic-wire changes | medium | keep one adapter, isolate in `internal/gateway`; record raw wire fixtures for replay tests |
| VS toolset is the hardest dependency (MSBuild/clangd/cdb/Python) | high | keep it as a Node sidecar, do not port until M3; tool names/schemas preserved |
| Scope creep toward "platform" | high | the preset is the product; no plugin framework before three sidecars exist |
| Two homes confusion / data divergence | medium | one default home at a time; import/export is explicit; no dual writers |

---

## 7. What must be preserved (byte-for-byte and contract-for-contract)

These are the things that must survive a rewrite. Everything else is negotiable.

1. **v4 session journal, physical and logical.**
   - File naming/layout: `<root>/<project-key>/<session-id>/session.v4.jsonl.zstd`
     (`docs/JOURNAL-SEGMENTS.md:19`; `session/session-format/src/filename.ts`).
   - Zstandard container: concatenation of independent checksummed frames; header frame alone;
     one frame per append batch; fsync; truncate-back on failure; torn-tail repair only.
     (`session-persistence-jsonl/src/{format.ts,zstd.ts,storage.ts,index.ts}`).
   - Logical: header fields and event envelope `{type, seq, time, data}`, contiguous
     `seq = log.length`, `SESSION_FORMAT_VERSION = 4`
     (`packages/core/session/src/types.ts:92`; `docs/session-format-status.md:31-47`).
   - Compaction rows (`compaction/start|summary|end`) and the `user/message` surface replacement
     with `shadowedRange`/`shadowedSeqs` (`docs/subsystems/compaction.md:9-23`).
   - Forks: contiguous prefix + `session/end-seed`; resume: interrupted-turn closers
     (`docs/subsystems/persistence.md:108-110`).
   - Cross-process write lease: Windows named semaphore derived from `session.lock`, POSIX flock
     (`session-persistence-jsonl/src/lease.ts:1-29`, `win32.ts:1-15`).
2. **Session ids and project keys.** UUID ids (imported sessions use the `session-` prefix);
   project-key directory encoding; `parentSession`, `origin`, `delegationDepth` in headers.
   The memory DB, schedules, boards, subagent catalogs and board keys all reference these ids.
3. **Living-memory database contract.**
   - Location: `MEMORY_DB_PATH`, default `~/.dsh/dsh-living-memory/memory.sqlite3` (this install
     actually uses `C:\Users\DmSh\.dsh\dsh-living-memory\memory.sqlite3`);
     snapshots in `…/snapshots`; guard-rules/dictionary files as data.
   - Schema (20 objects measured): `memories`, `memories_fts` (FTS5 + jieba tokenization),
     `memories_vec`, `memories_edges`, `memories_cooccur`, `entities`, `memories_entities`,
     `memory_communities`, `conflicts`, `episodic_anchor`, `life_renew`, `organ_meta`,
     `session_boards`, `tool_usage`, plus FTS shadow tables.
   - Tool semantics/names: `memory` (read actions), `memory_write`, `memory_extract`,
     `board_read`, `board_write`; the prompt-injection block the line sees every turn.
   - Never rebuild/replace the DB; a sidecar is the only writer.
4. **Schedule storage contract (while shared).** `schedule.json`, unit `schedule` v2,
   `tables.tasks.<id>.record` with `id/title/prompt/rrule/target/status/createdAt/updatedAt`,
   delivery history, the supported RRULE dialect. The line has 13 tasks (5 active) whose titles
   and prompts are operational habits — migration must keep the ids/targets or translate them
   explicitly.
5. **Credentials/auth contract.** `.credentials.yaml` (`version`, `records`, `refs`) and
   credential reference names; the DeepSeek account credential resolves to the
   `x-dsh-auth-token` header (`account/deepseek-auth/tests/authorize.spec.ts:87`), an API key to
   `authorization: Bearer <key>` or bare `x-api-key`
   (`packages/account/deepseek-auth/src/index.ts:230-231`, `types.ts:14-15`). Do not require a
   re-login to keep the line working.
6. **External tool names and JSON argument schemas** (`vs_*` ten tools, `memory*`, `workflow` if
   kept) — the model-visible contract. Changing names/schemas invalidates prompt-cache prefixes
   and learned tool habits.
7. **Turn protocol** for scripts/automation: the headless NDJSON projection events and their
   `final.reason` contract (`packages/bundle/headless/src/json-stream.ts`;
   `docs/NATIVE-SHELL.md:19`; `tools/native-shell/README.md:58-64`).
8. **Home identity and instructions**: `C:\Linhome\home\AGENTS.md` and the line's anchors
   (`docs/THREE-ROOMS.md:44-48`), plus `docs/POISON.md` doctrine — data not orders.

## 8. What can be dropped

With evidence of zero/unused calls in the current journals, or by being product surface a native
home does not need:

- **The web UI stack**: `client/*` (201,180), `apps/web` (93,309), `api/*` (25,162),
  `host/*` (5,470), `typert/*` (11,468) — the browser transport, token/cookie exchange,
  browser-trust fence, generated Remote contracts, client module loader, all UI plugins.
- **Experimental and extensions**: 217,342 lines, zero calls.
- **Desktop application**: `apps/desktop` 54,403 + desktop host; desktop publisher/market.
- **Heterogeneous extras**: connectors (Feishu/WeCom/DingTalk/Tencent/Notion/Linear), document/
  office kit, browser-use, computer-use, voice input, read-aloud, translation, IM, worktrees,
  terminal UI, SSH, command palette, plugin market/manager, feedback, product telemetry/OTel,
  identity/anonymous-user-id, shared textures.
- **Unused capability packages**: goals (`goal/*`, 0 calls), agent teams (1 call), workflows/PTC
  (0 calls), LSP (`lsp/*`, no row mounted), ACP/SDK (if the headless protocol is enough), session
  query/search (CLI journal tooling covers M0), approvals waterfall machinery (replace with a
  policy + TUI prompt), Windows ACL sandbox (line runs danger-full-access), automatic compaction
  and pressure guards (line is manual), session projection cache (derive instead of cache),
  output presentation cards/modules (plain TUI), image/attachment pipeline until needed.
- **Platform architecture**: Cordis plugin/profiles/bundles/patch composition for the new core.
  Keep it only in DSH while DSH is still installed; the new harness has one config file and a
  tool allowlist.

---

## 9. Recommendation

**Build (c): a clean-room Go harness, starting with M0 as a compatibility kernel, not as a
DSH wrapper.**

Why not the alternatives:

- **(a) thin native shell over DSH** — already prototyped on branch `lin/native-shell`
  (`dsh-shell`, ~1,000 Go lines + ~700 test lines; `docs/NATIVE-SHELL.md`, commit `4e6c6546`), and
  it is genuinely useful as a fallback and as a protocol reference. But it does not shrink the
  building: the engine stays all of DSH,
  Node stays in the critical path, the profile/bundle fragility stays, and its own docs list the
  cost (one process per turn, no approvals, no questions, no sessions UI). It is a better door
  into the big building, not a smaller home.
- **(b) own harness reusing DSH packages** — the worst trade: you still carry Node, Cordis, a
  100+ package dependency closure and upstream breaking changes (`0.2.x` alpha churn), while
  owning only a thin app layer. It buys the least ownership for the most maintenance per line of
  new code.
- **(c) clean-room Go** — the only path that makes the home small, static and ownable. The line's
  real surface (one provider, one model, ~15 tools in practice, memory, schedules, subagents, one
  C++ toolset) maps to ~9–15k Go lines for M0 and ~16–30k for daily-driver parity (estimated).
  The durable formats (journal, memory DB, schedule, tool schemas) are the compatibility seam, so
  DSH keeps working throughout; no big-bang cutover.

**First milestone (1–2 weeks): M0 — `lin journal` + `lin chat` in a workshop home.**

It gives real value on day one without touching the live line:

- the line's 30 MB of journals become verifiable/segmentable/stitchable from a portable static
  binary (today only the PowerShell prototype does this);
- a working native chat fallback that uses the line's own `AGENTS.md` and living-memory context,
  at ≤ 12 KB prompt overhead instead of ~63 KB;
- the two hardest compatibility risks (v4 journal writer, DeepSeek Anthropic-wire + caching) are
  retired before any cutover decision;
- and it produces the template for every later capability handover (journal-first, isolated home,
  acceptance by offline verification).

Concrete M0 scope and acceptance criteria are in §6. If the schedule slips, cut segment/stitch
and TUI polish first; keep journal verification and the chat loop.

**Open decisions for the owner**

1. Confirm the target language/path (Go clean-room) before M0 code starts.
2. Workshop home location for M0 (`D:\Linhome-lab\home` suggested; never the live home).
3. Keep the DSH web UI as an optional surface after M3, or retire it fully? (Recommendation:
   keep it installable and harmless, but stop requiring it.)
4. Memory and VS toolset: sidecar-first is assumed. If porting them into Go is preferred, that is
   a separate multi-week decision and should not gate M0.

---

## Appendix A — how the measurements were taken

- **Source LOC**: `Get-ChildItem packages -Recurse -Include *.ts,*.tsx,*.mts` filtered to
  `\src\` and excluding `*.test.*`/`*.spec.*`; line count per file; grouped by
  `packages/<group>/<package>`. Apps counted the same way, excluding `node_modules`, `dist`,
  `.next`.
- **Journal facts**: decoded with the same frame scanner/decompressor contract as
  `tools/journal/journal-codec.mjs` (Node 24 `zlib.zstdDecompressSync` per frame; torn tail
  reported, not decoded), then event rows parsed and counted. The journals are live and grow
  while the study runs; all counts are a snapshot of 2026-12-13.
- **Memory DB**: `node:sqlite` opened `readOnly: true`; table list and row counts from
  `sqlite_master` and `COUNT(*)`.
- **Usage**: `C:\Linhome\home\storages\ds-api-usage.json` (`v:1`, `hourly`, `daily`), summed over
  the retained 40 hourly rows / 8 daily rows; this is provider-reported accounting, not an
  estimate.
- **Model-visible surface**: `request/header` and `request/context` session events hold the exact
  serialized tool list and system prompt; sizes are the logged byte/character counts.

## Appendix B — evidence index (paths relative to `C:\Linhome\app`)

| Topic | Source |
|---|---|
| v4 format constant | `packages/core/session/src/types.ts:92` |
| Journal reader/writer/lease | `packages/session/session-persistence-jsonl/src/{index.ts,format.ts,zstd.ts,storage.ts,lease.ts,win32.ts,generation.ts}` |
| Journal segment prototype | `docs/JOURNAL-SEGMENTS.md`; `tools/journal/segment-journal.ps1`; `tools/journal/journal-codec.mjs` |
| Persistence durability/crash rules | `docs/subsystems/persistence.md:1-110` |
| Compaction events | `docs/subsystems/compaction.md:9-23` |
| Tool pipeline | `docs/tool-execution-pipeline.md`; `packages/core/tools/src/pipeline.ts` |
| Headless NDJSON surface | `packages/bundle/headless/src/json-stream.ts`; `packages/bundle/headless/README.md`; plus `docs/NATIVE-SHELL.md`; `tools/native-shell/` on branch `lin/native-shell` (commit `4e6c6546`) |
| Web transport | `packages/host/webserver/src/index.ts`; `packages/client/connection/`; `docs/subsystems/web-server.md` |
| Provider wire/auth | `packages/llm/llm-deepseek/src/{config.ts,adapter.ts,sse.ts,serialize.ts,translate.ts}`; `packages/account/deepseek-auth/src/{index.ts,types.ts}`; `packages/account/deepseek-account/src/protocol.ts:6` |
| Profiles/bundles | `docs/architecture.md:15-47`; `packages/boot/app-boot/src/profile.ts`; `packages/bundle/*/cordis.patch.yml` |
| Line profile config | `C:\Linhome\home\profiles\web\{package.json,cordis.patch.yml}` |
| Living memory | `D:\Lin_projects\_plugins\dsh-living-memory\{README.md,tools.cjs,core.cjs,read.cjs,extract.cjs,patrol.cjs,inject.cjs}` |
| VS toolset | `D:\Lin_projects\_plugins\dsh-vs\README.md`, `index.js`, `engine/`, `lib/` |
| Linhome operations | `docs/{THREE-ROOMS.md,ELEVATED-BROKER.md,RECOVERY.md,RECOVERY-CHAT.md,POISON.md}`; `tools/{rooms,elevated,portable}/` |
