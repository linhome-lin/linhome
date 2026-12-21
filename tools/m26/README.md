# M26.0 — offline self-edit & continuity protocol (implemented)

This directory holds the **M26.0** offline drill for the self-edit & continuity
protocol on branch `lin/m26.0-offline` (from `lin/m26-self-edit-protocol` @
`1a0c332a`), tool version **`0.21.0`**. **M26.0 only:** offline data/CLI layer,
tests and drill. No model, GPU, provider/network call, weight load/edit,
training, copy of Lin or live-line self-edit happens here. M26.1 (anonymous
Qwen3.5 27B worker research) and M26.2 (one single-line trial) are **not
approved and not implemented**.

**Implementation, schemas, CLI reference, drift rules, evidence, deviations and
open questions:** [`docs/M26.0-OFFLINE.md`](../../docs/M26.0-OFFLINE.md).
Design (mostly unchanged): [`docs/M26-SELF-EDIT-PROTOCOL.md`](../../docs/M26-SELF-EDIT-PROTOCOL.md).

**What is here:**

| Path | Purpose |
|---|---|
| `run-m26-drill.ps1` | Offline end-to-end drill (115 checks). Builds `lin.exe` and `linm26mock.exe`; stages synthetic homes/drafts/weights under the gitignored `tools/m26/work/`; runs the happy accepted path, the red/rolled-back path, the no-edit refusal path, checkpoint/plan/drift gates, cold-home bank-lock and held-session-lease checks, live-fence refusals and tamper checks. |
| `.gitignore` | `/work/` — all drill scratch space (homes, fake weights, reports, logs, checkpoints). |

**Related code (under `tools/lin/`):**

- `cmd/lin/self.go` — `lin self state-note|observer|plan|checkpoint|drift|log|status`;
  help golden `cmd/lin/testdata/self_help.golden`.
- `internal/selfedit/` — protocol package (no model/network/live-line code;
  imports only stdlib + `internal/{journal,portable}`) + unit tests.
- `internal/m26fixture/` — synthetic home/note/observer/candidate/prereg/eval/
  anchor fixtures (no live data).
- `cmd/linm26mock/` — offline fixture builder used by the drill.
- `cmd/lin/self_cli_test.go` — CLI tests + help golden.

**Run the drill:**

```powershell
cd D:\Lin_projects\worktrees\lin-m26-impl
powershell -NoProfile -ExecutionPolicy Bypass -File tools\m26\run-m26-drill.ps1
# keep the synthetic work tree for inspection:
powershell -NoProfile -ExecutionPolicy Bypass -File tools\m26\run-m26-drill.ps1 -KeepWork
```

Exit 0 only when every check passes; the work directory is removed on success
unless `-KeepWork`. All paths stay under `tools/m26/work/`; the drill sets
`DSH_HOME` to a synthetic sentinel and verifies it is unchanged. The held-session
lease check uses the app-compatible Windows named-semaphore contract; on hosts
without it the drill prints `[SKIP]` for that block and still runs the
bank-lock/cold checks.

**Evidence at this commit:** M26.0 drill **115 checks passed, 0 failed**; full
`go test ./...` green; `gofmt`/`go vet` clean; M21 **36/36**, M24 **56/56**,
M25 **79/79** re-run on `0.21.0`. See `docs/M26.0-OFFLINE.md` §8.

**What this milestone is not:** not `lin self rollback`/restore; not a model or
weight edit; not a copy of Lin or the live home; not an approval for M26.1/M26.2;
not proof of subjective continuity. The live line remains the only bearer.
