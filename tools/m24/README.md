# M24 adapter bank assets and drill

This directory holds the small, human-reviewable assets for the M24 adapter
bank + deterministic router. The Go implementation lives in
[`tools/lin/internal/adapters/`](../lin/internal/adapters) (`bank_*.go`) with CLI
commands `lin adapters bank add|import|list|show|activate|deactivate|route|export|rollback|remove|verify|eval|status`.

Full design, data model, routing rules, safety gates, hash/quantization caveats,
limits and next steps: [`docs/M24-ADAPTER-BANK.md`](../../docs/M24-ADAPTER-BANK.md).
The adapter factory, exam, profiles, oracle responses and fake Soup runner are
M21 assets under [`tools/m21/`](../m21/README.md) and are reused unchanged.

## What is here

| Path | Purpose |
|---|---|
| `heuristic-keywords.json` | The documented opt-in keyword table (`m24-heuristic-keywords-v1`). A Go test pins it to the compiled table; the heuristic only proposes a task tag and never selects an adapter without an explicit mapping. |
| `run-m24-drill.ps1` | Offline end-to-end drill with the real `lin` binary, the fake Soup runner (`cmd/linm21mock`), fake adapters and a sentinel fake `DSH_HOME` (**56 checks passed, 0 failed**). |
| `.gitignore` | `/work/` — local drill run/eval/store directories. |

## The drill

```powershell
# from the repo root
powershell -NoProfile -ExecutionPolicy Bypass -File tools\m24\run-m24-drill.ps1
# M24 drill: 56 checks passed, 0 failed
```

It builds `lin.exe` and `linm21mock.exe` (both gitignored), creates a sentinel
fake `DSH_HOME`, and exercises:

1. version `0.19.0`, root/adapters/bank help;
2. demo dataset + two fake training runs (`run_drill_self`, `run_drill_code`);
3. oracle eval PASS for self and bad-response eval FAIL for code;
4. `bank add` self → `candidate`, code → `rejected`; confirmation, duplicate and
   expected-base refusals; no refused artifact dirs;
5. `verify`/`list`/`show`/`status`;
6. eval gate: rejected code cannot be activated or overridden;
7. `activate self-v1 --task self --session sess-drill`; route by task, unknown-tag
   fallback, `--strict`, heuristic self/code/no-mapping, session precedence,
   per-request `--override base`; route-log content (no prompt text);
8. `export` adapter (base + path + embedded manifest) and base (no path/
   manifest); M21 manifest embedded for a legacy entry;
9. `bank eval` re-run matching stored PASS without changing the bank;
10. rollback + toggle; deactivate/remove rules; M21 `list` independence;
11. legacy M21 `promote` store → read-only bank view → first mutation
    materialises `adapter-bank.json` → route/export → M21 list still works →
    version dir untouched; rollback before materialisation is a data error;
12. live-home fences for add/verify/route and a byte-identical sentinel home.

No GPU, network, provider, real Soup, real model or live home is used; the
adapters are fake Soup artifacts. The work dir is removed on success unless
`-KeepWork` is passed; `-SkipBuild` reuses an existing `lin.exe`/`linm21mock.exe`.

The M21 drill was re-run on the same binary at `0.19.0`:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File tools\m21\run-m21-drill.ps1
# M21 drill: 36 checks passed, 0 failed
```

Re-run on `0.20.0` (M25 branch `lin/m25-portable-home`, 2026-12-20): the M24 drill still passes
**56 checks** and the M21 drill **36 checks** (only the version expectation changed); the new M25
portable-home drill passes **79 checks**. M25 (`lin home export|verify|import|continuity|status`)
transports the bank's registry, frozen base pin, eval/run evidence and weight-file hashes as
data-only bundle pins/pointers — never weight bytes — and leaves all M24 commands and formats
unchanged; an imported store is manifest-only until weights are re-attached. See
[`docs/M25-PORTABLE-HOME.md`](../../docs/M25-PORTABLE-HOME.md) and
[`tools/m25/`](../m25/README.md).

Re-run on `0.21.0` (M26.0 branch `lin/m26.0-offline`, 2026-12-22): the M24 drill still passes
**56 checks** and the M21 drill **36 checks** (only the version expectation changed). M26.0
adds the offline `lin self` self-edit & continuity protocol; M24 commands/schemas/gates are
unchanged and weight bytes stay out of M25/M26 data bundles. See
[`docs/M26.0-OFFLINE.md`](../../docs/M26.0-OFFLINE.md).

`oracle-responses.json` in `tools/m21/drill/` remains scripted test input only;
never train on it and never treat it as an answer key.
