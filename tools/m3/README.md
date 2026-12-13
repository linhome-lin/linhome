# M3 UI-resume harness (`lin` Go journal <-> shipped DSH web read path)

Offline, copy-only drills that prove a **session written by `lin` can be listed,
opened, and resumed by the shipped DSH web session-controller layer**, and that
the M2 direction (DSH-written session resumed by `lin`, then read back by DSH)
still holds after the M3 writer additions. The milestone record with the results
matrix, evidence, and remaining gaps is
[docs/M3-UI-RESUME.md](../../docs/M3-UI-RESUME.md).

The drills are driven by the extended M2 acceptance script; this directory adds
the session-controller-level Node harness:

- [`dsh-session-controller.mjs`](./dsh-session-controller.mjs) — imports the
  installed harness modules **read-only by absolute path** (shared helpers:
  [`../m2/dsh-shared.mjs`](../m2/dsh-shared.mjs)) and runs one `ui-read`:
  - `session-persistence-jsonl` `list()` — session-list discovery (project key,
    session dir, frame/checksum/seq validation), including the
    `header.cwd` requirement a cold session-list row has;
  - `session-data-persisted` `ctx.sessionData.open(id, {mode:'read'})` — the
    shipped cold open; it runs `checkSessionLog` and `validateSessionLog`, the
    same resume-side validation a DSH web resume performs;
  - `session-projection` registry `hydrate` with the shipped
    `agentPresetProjectionDefinition` (agent-preset-registry),
    `modelSelectionProjectionDefinition` (core/agent), and
    `titleProjectionDefinition` (session-title) — the values the web UI paints
    the session list, model picker, and title from;
  - `foldSessionTitle` — the log-backed title fold;
  - `readColdSessionLog` — the shipped balanced cold read (stored events plus
    interrupted-turn repair, none needed here);
  - `expandAssistantStream` — proves the assistant stream is the app's packed
    run form and expands back to timed chunks;
  - the shipped enum lists (`SANDBOX_MODES`, `APPROVAL_POLICIES`) validate the
    permission state rows;
  - `interruptedTurnClosers` proves the stored history is balanced/resumable
    as-is.

  The result prints one `RESULT_JSON=` line (all checks, header, list row,
  projections, title fold, event histogram) and `RESULT=OK|FAILED`.

`SessionController` itself injects a dozen host services (agents, typert,
remoteAccess, sessionQuery, …) and is not mountable without the live profile, so
the drill stops at the layer immediately below it (`layer:
"below-session-controller"`). No `dsh web` process is started and no `DSH_HOME`
is touched; `assertCopyPath` refuses a live sessions root.

## Run everything

Prerequisites: Go 1.27+, Node 24+ (`C:\Linhome\runtime\node.exe` by default),
and the installed DSH tree (`C:\Linhome\app`, override `-DshApp`/`DSH_APP`).

```powershell
# from the repo root
powershell -File tools/m3/run-m3-acceptance.ps1            # ui + reverse + gate
powershell -File tools/m3/run-m3-acceptance.ps1 -Only ui    # session-controller seam only
powershell -File tools/m3/run-m3-acceptance.ps1 -KeepArtifacts -WorkRoot D:\m3-run
```

The full log is written to `<WorkRoot>\evidence.txt`; exit code 0 only when every
requested check passed.

## Single Node step (no Go, over a session copy)

```powershell
$env:DSH_APP = 'C:\Linhome\app'
node tools/m3/dsh-session-controller.mjs ui-read `
  --sessions <copy>\sessions --id <session-id> `
  --expect-preset standard --expect-title 'First prompt fallback title'
```

`--expect-preset` / `--expect-title` are optional; omit them to read any session
(including a native DSH one) and check the row/projection shapes only.
