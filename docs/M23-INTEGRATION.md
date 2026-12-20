# M23 — integration of M21 adapters and the M19/M20/M22 board line

**Status:** integration branch, offline-verified, 2026-12-18. Branch `lin/m23-integration`
(worktree `D:\Lin_projects\worktrees\lin-m23-integration`), created from `lin/m21-adapters`
(`2fba4de7`) and merged with `lin/m22-indicator` (`ce52b896`, itself from
`lin/m20-board-live` `c1bba625` ← `lin/m19-board` `197762c7` ← `lin/m18-worker` `c980c28a`).
**Tool version `0.18.0`** — one coherent `lin` branch carrying both feature sets.
**Nothing here is deployed or pushed; the main clone stays on `lin/minimal-home` and the live
DSH home/server (`C:\Linhome`) was not touched.**

**M24 note:** branch `lin/m24-adapter-bank` (from this branch at `6661c459`) keeps every M23
behaviour, board/self rule and M21 command unchanged and adds the M24 adapter bank +
deterministic router at tool version `0.19.0` (shared changes are the version bump/identity
lines, an extra root-usage line for the bank, and version assertions/goldens; M23's board/self
behaviour is unchanged and its history below is kept as written). M24's additive files
(`adapter-bank.json`, `bank/<id>/`, `bank-history.jsonl`, `route-log.jsonl`,
`lin adapters bank ...`) are ignored by M21/M23 commands. See
[`M24-ADAPTER-BANK.md`](M24-ADAPTER-BANK.md) and [`tools/lin/README.md`](../tools/lin/README.md);
the M21 drill re-run on `0.19.0` still passes **36 checks** and the new M24 drill passes **56
checks**.

**M25 note:** branch `lin/m25-portable-home` (from `lin/m24-adapter-bank` at `91efbafd`) keeps
every M23 behaviour, board/self rule, M21 command and M24 bank rule unchanged and adds the M25
portable home (`lin home export|verify|import|continuity|status`) at tool version `0.20.0`; the
shared changes are the version bump/identity lines, an extra root-usage line for `lin home`, and
version assertions/goldens. M23's board/self behaviour is unchanged and its history below is
kept as written. On `0.20.0` the M21 drill passes **36 checks**, the M24 drill **56 checks** and
the new M25 drill **79 checks**. See [`M25-PORTABLE-HOME.md`](M25-PORTABLE-HOME.md) and
[`tools/lin/README.md`](../tools/lin/README.md).

**Safety record.** No provider spend, no credential read, no real laptop/GPU training, no
`train --execute`, `promote` or `rollback` against real artifacts, and no push. All Go tests use
temp dirs and the offline fake Soup runner; the M21 offline drill uses a sentinel fake `DSH_HOME`
(verified byte-identical before/after), temp work dirs and the offline `linm21mock` runner, and
removed its work dir on success. The worktree is isolated from `C:\Linhome`; nothing under the
live home, live journals, memory DB, live model weights or the running DSH process was read or
written. The merge, tests, golden review, drill and docs were done in the worktree only.

**Branches and commits:**

| Ref | Commit | Contains |
|---|---|---|
| `lin/m18-worker` | `c980c28a` | merge base: M18 worker boundary |
| `lin/m21-adapters` | `2fba4de7` | M18 + M21 adapter factory (version `0.15.0`) |
| `lin/m19-board` | `197762c7` | M18 + M19 board (`0.15.0`) |
| `lin/m20-board-live` | `c1bba625` | M19 + M20 live board (`0.16.0`) |
| `lin/m22-indicator` | `ce52b896` | M19 + M20 + M22 state indicator (`0.17.0`) |
| `lin/m23-integration` | merge commit on this branch | M21 + M19/M20/M22 (`0.18.0`) |

---

## 0. Verdict for Dima

| Question | Answer |
|---|---|
| Is there one branch with both M21 adapters and M22 board? | **Yes.** `lin/m23-integration` merges `lin/m22-indicator` into `lin/m21-adapters`, preserving both histories (a merge commit, not a squash). |
| Do both command groups work in one binary? | **Yes.** `lin adapters ...` (M21) and `lin board ...` / `lin board self ...` (M19/M20/M22) are both registered; `lin --help` lists both and `lin --version` prints `lin 0.18.0`. |
| Which version? | **`0.18.0`** — above every prior tool version (`0.17.0` is the highest existing, M22; M21's parallel `0.15.0` and M19's `0.15.0` were separate-branch collisions). See §2. |
| Did anything break or get dropped? | **Nothing intentional was lost.** All M21 commands/fences/operator gates and all M19/M20/M22 board features/fences/staleness/precedence are kept; only the recorded tool version and the version-line goldens changed. See §5. |
| Is the version change safe for existing M21 artifacts? | **Metadata-only.** `adapters.ToolVersion = journal.Version` is recorded in manifests; no code compares `toolVersion` when loading a dataset/run/eval/store, so artifacts written under `0.15.0` still load. New artifacts written on the integrated branch record `0.18.0`. |
| What was actually re-run? | `gofmt -l .`, `go vet ./...`, full `go test ./... -count=1`, board/adapters coverage, golden diff review, the offline M21 drill (`36 checks passed, 0 failed`) and `lin --version`/`--help`/`board --help`/`adapters --help`. See §6. |
| What was not re-run? | The real laptop soup smoke (last run 2026-12-16 on M21's `0.15.0` binary) and any 48 GB run; no real adapter was trained/evaluated/promoted on the integrated binary. No serving/merge/export path exists. See §7. |

---

## 1. Integration topology

```text
c980c28a (M18 worker) ──┬── 2fba4de7 (M21 adapters, 0.15.0) ──┐
                        │                                      ├── merge commit (M23, 0.18.0) = lin/m23-integration
                        └── 197762c7 (M19) ── c1bba625 (M20) ── ce52b896 (M22, 0.17.0)
```

- **M21 side:** `internal/adapters` (dataset, profiles, train/remote, exam, eval, store, util),
  `cmd/lin/adapters.go`, `cmd/linm21mock`, `tools/m21/` assets/drill, `docs/M21-ADAPTER-FACTORY.md`,
  README § M21, version `0.15.0`.
- **M22 side:** `internal/board` (state, render, format, live/self), `cmd/lin/board.go`,
  `internal/tui/export.go`, board goldens, `docs/M19-BOARD.md`, `docs/M20-BOARD-LIVE.md`,
  `docs/M22-STATE-INDICATOR.md`, README § M19/M20/M22, version `0.17.0`.
- **Shared files that had to be reconciled:** `tools/lin/internal/journal/util.go` (version and
  history comment), `tools/lin/cmd/lin/main.go` (root usage + dispatch), `tools/lin/README.md`,
  `tools/lin/.gitignore`, and version assertions in `cmd/lin` tests. The two feature packages
  (`internal/adapters`, `internal/board`) touch disjoint files and did not conflict.
- **Shared dependencies:** `internal/journal` (tool version, v4 journal reader),
  `internal/tui` display helpers reused by the board, `cmd/lin` CLI/exit-code contract. No new
  Go module dependency was introduced by either side.

---

## 2. Versioning

| Milestone | Branch | Tool version | Note |
|---|---|---|---|
| M18 | `lin/m18-worker` | `0.14.0` | home/worker boundary |
| M19 | `lin/m19-board` | `0.15.0` | minimal board |
| M21 | `lin/m21-adapters` | `0.15.0` | adapter factory, developed in parallel from M18 |
| M20 | `lin/m20-board-live` | `0.16.0` | read-only live board |
| M22 | `lin/m22-indicator` | `0.17.0` | "Состояние Лина" (includes M19/M20) |
| **M23** | **`lin/m23-integration`** | **`0.18.0`** | M21 + M19/M20/M22 unified |

Why `0.18.0`: both source branches independently bumped the version from different bases, so
neither number identifies the union (choosing `0.17.0` would hide M21; choosing `0.15.0` would
regress M20/M22). `0.18.0` is the next monotonic version after the highest existing one and
explicitly marks the integration. The version lives in one place —
`tools/lin/internal/journal/util.go` `const Version = "0.18.0"` — and is derived by
`adapters.ToolVersion`, `doctor.Report.Version`, the board identity line and `lin version`.

Historical milestone documents keep their own version numbers as history; each now carries a
short M23 integration note (see [`M18-WORKER.md`](M18-WORKER.md), [`M19-BOARD.md`](M19-BOARD.md),
[`M20-BOARD-LIVE.md`](M20-BOARD-LIVE.md), [`M21-ADAPTER-FACTORY.md`](M21-ADAPTER-FACTORY.md),
[`M22-STATE-INDICATOR.md`](M22-STATE-INDICATOR.md)).

All assertions and recorded strings updated for `0.18.0`:

- `cmd/lin/doctor_test.go` (`Report.Version`), `worker_cli_test.go`, `board_test.go`,
  `adapters_cli_test.go` (version and root-help assertions);
- `internal/board/{render,model}_test.go` fixture `Version`, all eight
  `internal/board/testdata/*.txt` identity lines (`lin 0.17.0` → `lin 0.18.0`; nothing else
  changed — see §6);
- `tools/m21/run-m21-drill.ps1` version check;
- README, M21/M22 docs and the new cross-references.

Note: the M21 branch's own test/README said `lin 0.15.0`; those assertions are now `0.18.0` on
the integrated branch. M21 manifests written earlier keep `0.15.0`; nothing migrates or rejects
them.

---

## 3. Merge conflicts and resolution

`git merge lin/m22-indicator` auto-merged the new files and `.gitignore`, and reported five
content conflicts:

| File | Conflict | Resolution |
|---|---|---|
| `tools/lin/internal/journal/util.go` | M21 history (`0.15.0`) vs M18/M19/M20/M22 history (`0.14.0`/`0.15.0`/`0.16.0`/`0.17.0`) | Kept every milestone note in one ordered history (M18, M19, M21-parallel, M20, M22), added the M23 note, set `Version = "0.18.0"`. |
| `tools/lin/cmd/lin/main.go` | `rootUsage` line listed M21 on one side and M19/M20/M22 on the other; usage lines and dispatch cases auto-merged with both | Combined root usage: `… M19/M20 line board, M21 adapter factory, M22 Lin state indicator`; kept both `lin board …` and `lin adapters …` usage lines and both `case "board"` / `case "adapters"` dispatch entries. Verified via `lin --help` and the CLI tests. |
| `tools/lin/README.md` | Title, intro, feature list, M21 section vs M19/M20/M22 sections, commands, tests | Used the M22 README structure as the base, then re-inserted the M21 title/intro/feature bullet/§ M21/commands/dependency note/tests/package-layout entries and added § M23; updated version references and test counts. |
| `tools/lin/cmd/lin/doctor_test.go` | `0.15.0` vs `0.17.0` | `0.18.0`. |
| `tools/lin/cmd/lin/worker_cli_test.go` | `0.15.0` vs `0.17.0` | `0.18.0`. |

Additional integration edits made after the merge (not conflict files):

- `tools/lin/cmd/lin/board_test.go`: version `0.18.0`; root-help assertion now also requires
  `lin adapters <build-dataset|train|eval|promote|rollback|list>` and `M21 adapter factory`.
- `tools/lin/cmd/lin/adapters_cli_test.go`: version `0.18.0`; root-usage assertion now also
  requires `lin board [status|…]` and `M22 Lin state indicator`.
- `tools/lin/internal/board/{render,model}_test.go`: fixture version `0.18.0` (no layout/behaviour
  change).
- `tools/lin/internal/board/testdata/*.txt`: regenerated with
  `UPDATE_GOLDENS=1 go test ./internal/board -run TestRenderGolden`; diff is exactly eight
  one-line identity changes (`0.17.0` → `0.18.0`), no layout drift.
- `tools/m21/run-m21-drill.ps1`: version check `0.18.0` plus two integration checks (root help
  advertises both groups; `lin board --help` works in the same binary); count is now
  **36 checks** (34 M21 + 2 M23).
- `.gitignore` auto-merge kept both `/linm21mock*` (M21) and `/board-state.json` (M19/M22).
- Docs: `docs/M23-INTEGRATION.md` (this file); M18/M19/M20/M21/M22 cross-reference and version
  notes; corrected the M22 doc's test count (see §5).

No merge conflict involved `internal/adapters/*`, `internal/board/*` production files,
`cmd/lin/board.go`, `cmd/lin/adapters.go` or any M21/M22 asset; both sides' packages were
preserved byte-identically from their branches.

---

## 4. Coexistence: state vs adapters

The board and the adapter factory are deliberately separate surfaces with separate durable state,
so they coexist on one binary without a shared writer or schema migration:

| Concern | M19/M20/M22 board line | M21 adapter factory |
|---|---|---|
| Commands | `lin board`, `lin board status\|note\|task\|busy\|free\|worklog\|context\|brain\|self`, `lin board self set\|show\|auto\|clear` | `lin adapters build-dataset\|train\|eval\|promote\|rollback\|list` |
| Durable state | `board-state.json` (`schemaVersion` **1**; optional additive `self` block with `report`/`auto`/`basis`) | dataset/run/eval directories + immutable `adapters/YYYYMMDD-HHMM/` store + index/history |
| Inputs | state file; M20 read-only v4 journal on a copied/staged home; optional `--metrics` JSON | explicit curated JSONL/Markdown sources, dataset, run dir, store, Soup binaries/profiles |
| External I/O | none (no paid balance API, no provider) | Soup QLoRA train/infer locally, or laptop via ssh/scp (operator only) |
| Fences | live state path / live home / `<home>/sessions` / `--metrics` file fenced before reads (exit 4); lexical fence | live home/sessions, symlink, overwrite fences; confirmation flags (`--confirm`, `--confirm-remote`) for operator actions |
| Write to live | never writes a live home, journal, memory DB, or model weights | never writes a live home, journal, memory DB, or live weights |
| Phase | daily observability + honest self-report | offline Stage 3 ("sleep") dataset → train → exam → promote/rollback |

Coexistence invariants:

1. **No cross-write.** The board never reads or writes dataset/run/store directories; M21 never
   reads or writes `board-state.json`. The two only share the `lin` binary, version, journal
   package and display helpers (`internal/tui`).
2. **No cross-feature wiring was added.** M21 does not drive `lin board self auto`; the board
   does not display adapter version/run/rollback state. This keeps M22's additive `self` block
   and M21's store schema unchanged and avoids inventing a contract neither milestone designed.
3. **Fences are both preserved.** Board/self tests still prove state/live-home/sessions/metrics
   refusals with byte-untouched sentinels; M21 tests still prove live-home/symlink/overwrite
   refusals and confirmation gates.
4. **Operator gate unchanged.** Agents may prepare episodes, build datasets, print plans and read
   evidence; only the operator runs `train --execute`, `promote` or `rollback` (explicit
   `--confirm`; laptop adds `--confirm-remote`). This is a human gate, not a sandbox.
5. **M22 semantics unchanged.** Self-report over auto per field, mood/note report-only, 2 h
   staleness with `(устарел)`, unknown stays `—`/`unknown`, schemaVersion stays 1; old states
   load and older readers ignore `self`.
6. **M21 semantics unchanged.** Sanitization/holdout/Soup alignment, pinned profiles and explicit
   LoRA targets, verified training manifest, fail-closed exam with holdout gate, immutable store
   and rollback re-verification; schema unchanged except the recorded `toolVersion` (`0.18.0`).
7. **Exit codes unchanged.** 0 ok, 1 runtime failure or completed exam FAIL, 2 usage/invalid
   input, 3 verification/data failure, 4 safety refusal — shared across both groups.

---

## 5. What was kept, changed, and lost

**Kept (verified by the existing tests, all passing on the integrated tree):**

- M21: `build-dataset` sanitization, drop accounting, `--strict`, implicit-home/canary and
  overwrite/symlink fences, grouped holdout + Soup `valSplit`, pinned profiles/YAML and explicit
  7-module targets, dry-run plan with no writes, verified local fake-Soup training and
  simulated-laptop ssh/scp transport, confirmation refusals, fail-closed exam (M14 identity/anchor
  subset + holdout gate + baseline delta), immutable promote/rollback, store overwrite/hash
  refusals.
- M22: `Лин: …` header line and `! issue`, self set/show/auto/clear, additive `self`
  (`schemaVersion` 1) and old-state compatibility, per-field precedence, 2 h staleness, auto
  metrics (state + M20 live + `--metrics`), state/live-home/sessions/metrics fences, status/JSON
  projections, no-color and severity color.
- M19/M20: one-screen two-pane board with atomic `board-state.json` and note composer; read-only
  journal observation, mtime polling, rotation, torn-tail handling, state-vs-live precedence and
  explicit overrides.
- M18 and earlier commands (journal, chat, tui, compact, local, doctor, node, worker, dispatch)
  untouched; root help lists the old and new commands together.

**Changed:**

- Tool version `0.18.0` and the recorded `toolVersion` in new M21 manifests; version assertions,
  README/docs, eight golden identity lines, and the M21 drill expectation/checks.
- README reorganized to document all milestones and an M23 integration section; M18/M19/M20/M21/
  M22 docs gained short M23 notes (historical milestone numbers kept).
- Test-count accuracy fix: the M22 doc/README had counted three lowercase helpers (`testHexSum`,
  `testInstant`, `testZone`) as tests and reported 96 top-level board functions; the actual count
  is **93** (30 render + 16 state + 15 live + 20 model + 12 self, 90.8% statement coverage). No
  test was removed; the integrated README/M22 doc now state 93.

**Lost:** nothing from either feature set. The only change to M21 behaviour is that new manifests
record `0.18.0` instead of `0.15.0`; existing `0.15.0` artifacts remain readable because no code
compares `toolVersion`. No M22 field, precedence rule, staleness rule or fence was weakened, and
no M21 fence or gate was weakened.

---

## 6. Verification evidence (integrated tree, `tools/lin`)

| Check | Result |
|---|---|
| `gofmt -l .` | clean (no output; exit 0) |
| `go vet ./...` | clean (exit 0) |
| `go test ./... -count=1` | **all non-empty packages `ok`** (exit 0). From the recorded run: `cmd/lin` 96.751 s, `internal/chat` 23.888 s, `internal/journal` 21.836 s, `internal/node` 21.620 s, `internal/worker` 19.219 s, `internal/local` 18.790 s, `internal/adapters` 11.639 s, `internal/memory` 11.209 s, `internal/board` 7.244 s, `internal/doctor` 6.747 s, `internal/tui` 2.612 s, `internal/tools` 2.050 s, `internal/gateway` 1.413 s; `cmd/linmock`, `cmd/linworkermock`, `cmd/linm21mock`, `internal/mockllm`, `internal/testfixture` have no test files. |
| `go test ./internal/board -count=1` | `ok`; **90.8% statement coverage**; 93 top-level test functions (30 render + 16 state + 15 live + 20 model + 12 self) |
| `go test ./internal/board -run TestRenderGolden -count=1` | `ok`; diff of eight goldens is exactly one line each (`lin 0.17.0` → `lin 0.18.0`), no layout change |
| `go test ./cmd/lin -run 'TestBoard' -count=1` | `ok`; 13 top-level board CLI functions (including self, live, fences) |
| `go test ./internal/adapters -count=1` | `ok`; **76.0% statement coverage**; 29 top-level test functions (36 cases incl. subtests) |
| `go test ./cmd/lin -run 'TestAdapters' -count=1` | `ok`; 3 top-level adapters CLI functions |
| M21 offline drill (`tools/m21/run-m21-drill.ps1`) | **36 checks passed, 0 failed** (34 M21 + 2 M23 integration checks); sentinel home byte-identical |
| `lin --version` / `lin version` | `lin 0.18.0` |
| `lin --help` | lists `lin board [status\|…\|self] …`, `lin adapters <build-dataset\|train\|eval\|promote\|rollback\|list>`, and the identity line names `M19/M20 line board, M21 adapter factory, M22 Lin state indicator` |
| `lin board --help`, `lin adapters --help` | exit 0; M22 self commands and the six M21 commands present in the same binary |

Tests that require an installed DSH tree/Node or live-journal copies skip themselves as designed
(unchanged from earlier milestones); no test in the run failed or errored. The M21 drill built
`tools/lin/lin.exe` and `tools/lin/linm21mock.exe` (both gitignored) and wrote only under the
drill's temp work dir (removed on success).

---

## 7. Remaining risks and not covered

1. **No real training/eval/promotion on `0.18.0`.** The only real Soup smoke is the 2026-12-16
   laptop run under M21 `0.15.0`; on the integrated branch only the offline tests and the
   fake-Soup drill ran. The code path is unchanged except `toolVersion`, but a 48 GB run and a
   real operator promotion remain unproven on this branch. Do not cite the 0.5B smoke as Stage 3
   quality.
2. **Version collision in history.** M19 and M21 both used `0.15.0` on parallel branches; the
   unified `0.18.0` resolves the head, but old artifacts/notes may say `0.15.0` for either line.
   Tool version is informational in M21 manifests (not a compatibility gate).
3. **README resolution was manual.** Both READMEs were rewritten differently; the merged README
   was rebuilt from M22's structure plus M21's sections and checked against headings, commands
   and links, not machine-diffed. Remaining doc drift is possible in narrative test counts from
   earlier milestones (historical M19/M20 paragraphs keep their original wording; the M22 count
   was corrected).
4. **No new cross-feature integration.** The board does not show adapter state, and M21 does not
   feed `self auto`; a future milestone could add a read-only adapter line/status, but that would
   be a new contract (and would need its own fences/tests).
5. **Fences remain lexical.** Both M19/M20/M22 and M21 fences do not resolve symlinks/8.3 names;
   same-user compromise is out of scope, as before.
6. **Operator gates are not a sandbox.** M21's `--confirm` flags remain human gates; agents are
   not technically prevented from running them. `promote`/`rollback` still require `--confirm`.
7. **No serving/merge/export.** M21 `current` is a selection pointer only; nothing loads an
   adapter into a route. M22's limits are unchanged (no runner self-report hook, no TUI
   auto-refresh, staleness is age-only, no clinical meaning).
8. **Not pushed / not deployed.** The branch exists only in the worktree; the main clone is
   untouched. Integrating into a deployment branch and merging into the live line remain operator
   actions.

---

## 8. Files changed by M23

Code/tests/config:

- `tools/lin/internal/journal/util.go` — unified version `0.18.0` + M18/M19/M21/M20/M22/M23 history.
- `tools/lin/cmd/lin/main.go` — root usage and both command groups; `board`/`adapters` dispatch.
- `tools/lin/.gitignore` — both `/linm21mock*` and `/board-state.json` kept.
- `tools/lin/cmd/lin/{adapters_cli_test,board_test,doctor_test,worker_cli_test}.go` — version and
  cross-group help/usage assertions.
- `tools/lin/internal/board/{render_test,model_test}.go` — fixture version `0.18.0`.
- `tools/lin/internal/board/testdata/*.txt` — eight identity lines `lin 0.18.0`.
- `tools/m21/run-m21-drill.ps1` — `0.18.0` check + two integration checks.

Docs:

- `docs/M23-INTEGRATION.md` — this document.
- `tools/lin/README.md` — title/intro/feature list/M19/M20/M21/M22/M23 sections, commands,
  dependency note, tests, offline coverage, not-implemented and package layout.
- `docs/M18-WORKER.md`, `docs/M19-BOARD.md`, `docs/M20-BOARD-LIVE.md`,
  `docs/M21-ADAPTER-FACTORY.md`, `docs/M22-STATE-INDICATOR.md` — short M23 integration notes and
  updated version/cross-reference lines (historical milestone records kept).

Preserved unchanged from the source branches: all `internal/adapters/*` files and `tools/m21/`
assets (except the drill version/checks), all `internal/board/*` production files,
`cmd/lin/board.go`, `cmd/lin/adapters.go`, `internal/tui/export.go`, and every M19/M20/M22/M21
asset.

---

## 9. Reproduce

```powershell
# merge (already done on the branch)
git -C D:\Lin_projects\Linhome worktree add D:\Lin_projects\worktrees\lin-m23-integration -b lin/m23-integration lin/m21-adapters
git -C D:\Lin_projects\worktrees\lin-m23-integration merge lin/m22-indicator

# verification (from the worktree's tools\lin)
cd D:\Lin_projects\worktrees\lin-m23-integration\tools\lin
gofmt -l .
go vet ./...
go test ./internal/board -run TestRenderGolden -count=1
go test ./internal/board -cover -count=1
go test ./internal/adapters -cover -count=1
go test ./... -count=1

# offline drill (fake Soup, sentinel DSH_HOME; no GPU, network or live home)
powershell -NoProfile -ExecutionPolicy Bypass -File ..\m21\run-m21-drill.ps1

# command surface
.\lin.exe --version
.\lin.exe --help
.\lin.exe board --help
.\lin.exe adapters --help
```

To regenerate board goldens after an intentional layout change:
`$env:UPDATE_GOLDENS='1'; go test ./internal/board -run TestRenderGolden -count=1; Remove-Item Env:UPDATE_GOLDENS`.
