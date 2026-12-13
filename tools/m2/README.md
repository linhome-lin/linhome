# M2 coexistence harness (`lin` Go journal <-> DeepSeek Harness)

Offline, copy-only drills that prove the compatibility seam between the clean-room
Go harness in [`tools/lin/`](../lin/) and the installed DeepSeek Harness: the v4
session journal, the session read/write path, `checkSessionLog` resume validation,
and the cross-process write lease. The milestone record with the results matrix,
evidence tails, gaps, and migration order is
[docs/M2-COEXISTENCE.md](../../docs/M2-COEXISTENCE.md).

The same script carries the **M3 UI-resume** drill (`-Only ui` / `-Only m3`): a
fresh `lin` session is opened through the shipped read path the DSH web
session-controller sits on, by [`tools/m3/dsh-session-controller.mjs`](../m3/README.md),
and the M2 reverse direction is kept as the regression gate. See
[docs/M3-UI-RESUME.md](../../docs/M3-UI-RESUME.md).

Nothing here writes the live home or the installed app:

- the live home (`C:\Linhome\home`) is only **read** to copy one journal for the
  reverse drill (or pass `-ReverseJournal <path>` to use another snapshot);
- every write happens under a temp work root (`-WorkRoot`, default
  `%TEMP%\linhome-m2-<timestamp>`), and the Node harness refuses live paths
  outright (`assertCopyPath` in `dsh-shared.mjs`, mirroring `lin`'s own rule);
- no provider API is called: `linmock` serves the Messages wire on loopback with
  the same scripted SSE bodies as the M1 test suite, and the dummy
  `DEEPSEEK_API_KEY` never leaves the process.

## Prerequisites

| Tool | Needed for | Default |
|---|---|---|
| Go 1.27+ | building `lin.exe` / `linmock.exe` | `go` on `PATH` |
| Node 24+ | running the shipped DSH modules | `C:\Linhome\runtime\node.exe`, else `node` |
| installed DSH tree | the real reader/writer/lease modules | `C:\Linhome\app` (`-DshApp` / `DSH_APP`) |

The Node harness imports the installed modules **by absolute file path** and
never copies or modifies them.

## Run everything

```powershell
# from the repo root; PowerShell 7 or Windows PowerShell 5.1
& .\tools\m2\run-m2-acceptance.ps1

# one drill at a time
& .\tools\m2\run-m2-acceptance.ps1 -Only reader     # lin -> DSH reader
& .\tools\m2\run-m2-acceptance.ps1 -Only reverse    # DSH -> lin resume
& .\tools\m2\run-m2-acceptance.ps1 -Only lease      # cross-process lease, both ways
& .\tools\m2\run-m2-acceptance.ps1 -Only gate       # gofmt / go vet / go test -short
& .\tools\m2\run-m2-acceptance.ps1 -Only ui         # M3: shipped session-controller read path
& .\tools\m2\run-m2-acceptance.ps1 -Only m3         # M3: ui + reverse regression + gate

# self-contained copy of one live journal instead of auto-picking one
& .\tools\m2\run-m2-acceptance.ps1 -Only reverse -ReverseJournal D:\archive\session.v4.jsonl.zstd
```

The script prints `PASS`/`FAIL` per check, a summary, and writes the full run log
to `<WorkRoot>\evidence.txt`. Exit code 0 only when every requested check passed.

## Pieces

| File | Role |
|---|---|
| `run-m2-acceptance.ps1` | Orchestrates the three drills: builds, temp homes, copies, mock endpoint lifecycle, evidence. |
| `dsh-shared.mjs` | Resolves the installed app modules, imports them, opens the shipped persistence service, and refuses live paths for writes. |
| `dsh-reader.mjs` | `reader-check` (list + read + `checkSessionLog`, the resume-side validation) and `write-probe` (DSH write-open/lease + append) over a session copy. |
| `dsh-persistence.mjs` | `hold` (a real DSH persistence writer creates a session and keeps the lease) and `try-write` (write-open/append or `OWNED`). |
| `dsh-lease.mjs` | `hold` / `try` the shipped `SessionWriteLease` directly (kernel semaphore on Windows, flock on POSIX). |
| `../m3/dsh-session-controller.mjs` | M3 `ui-read`: opens a session copy through the shipped persistence + session-data + projection + title + stream read path (no server). |
| `../lin/cmd/linmock` | Loopback-only DeepSeek Messages SSE endpoint reusing the M1 `internal/mockllm` scripts. |

The Go side of the lease/reader drill lives in
[`internal/journal/m2_coexistence_test.go`](../lin/internal/journal/m2_coexistence_test.go)
(`TestM2DSHReaderAcceptsLinJournal`, `TestM2CrossProcessWriteLease`); those tests
skip when the installed DSH tree or Node are absent, so a plain `go test ./...`
stays portable and offline. `run-m2-acceptance.ps1 -Only lease` runs them with
the right environment.

## What the scripts print

Every Node step ends with a machine-readable line:

```text
RESULT_JSON={"ok":true,"command":"reader-check","eventCount":16,...,"sessionModel":"checkSessionLog accepted",...}
RESULT=OK
```

`reader-check` success means: the shipped persistence service listed the session,
decoded and checksum-validated every Zstandard frame, produced the stored events,
and `checkSessionLog` — the function `session-data-persisted` calls on resume —
accepted the header/events as a Session seed. `write-probe` success means the
shipped writer acquired the same kernel write lease `lin` uses, re-validated the
whole log, and durably appended to it.
