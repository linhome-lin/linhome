# `tools/m6` — compaction coexistence drill (lin ↔ shipped DSH)

M6 acceptance harness: prove the **shipped DSH reader, resume validation, surface
fold, and writer** accept a session that `lin compact` compacted, and that the
two implementations see the same compacted conversation.

Nothing here is mounted by the harness. The Node script imports the installed
DeepSeek Harness modules **read-only by absolute path** (default `C:\Linhome\app`,
override `DSH_APP`), so the evidence comes from the real reader/writer code, not
from a reimplementation. The PowerShell drill builds `lin`, writes a session
against a loopback mock Messages endpoint (`cmd/linmock`), compacts it, and then
runs the Node check. No live home is opened, no DSH process is started, and no
provider API is contacted.

## Quick start (offline, copy-only)

```powershell
# from the repo root
& .\tools\m6\run-m6-drill.ps1                  # builds, drills, prints PASS/FAIL and evidence
& .\tools\m6\run-m6-drill.ps1 -Keep            # keep the temp work root (artifacts + mock logs)
& .\tools\m6\run-m6-drill.ps1 -SkipBuild       # reuse the binaries already in -WorkRoot
```

The Go test suite runs the same Node check directly (it skips when Node or the
DSH install is absent):

```powershell
cd tools\lin
$env:DSH_APP='C:\Linhome\app'; $env:LINHOME_NODE='C:\Linhome\runtime\node.exe'
go test ./internal/journal -run TestM6DSHReaderAcceptsCompactJournal -v -count=1
```

## Node harness: `dsh-compaction-reader.mjs`

```text
node dsh-compaction-reader.mjs compaction-check --sessions <root> --id <sessionId> [--write-probe]
```

`--sessions` must be a **copy** (a temp/workshop sessions root); the harness
refuses paths under the live home or a `.dsh/sessions` segment.

What it drives:

| Shipped module | What the drill uses it for |
|---|---|
| `packages/session/session-persistence-jsonl` (`JsonlSessionPersistence`) | `list()` discovery and `open(id, 'read')`: frame scan, per-frame checksum, header/seq validation **and the v4 format relationship validation** (compaction bracket ownership, shadowed-span exactness, checkpoint source correlation). |
| `node_modules/@deepseek-ai/dsh-session` (`checkSessionLog`) | The resume-side Session-data construction a resuming DSH runs. |
| `packages/session/session-data-persisted` | The shipped cold open (`ctx.sessionData.open(id, {mode:'read'})`). |
| `packages/core/session-store` (`validateSessionLog`, `foldSurface`) | Surface replay validation and the canonical fold: checkpoint position, shadowed nodes gone, summary text leading the conversation. |
| `dsh-session` (`deriveEventMessage`) | Projecting the folded surface back to model-visible messages. |
| `--write-probe` | `open(id, 'write')`: takes the kernel lease, re-validates the whole log, appends one `turn/start`/`turn/end` bracket — DSH continuing a lin-compacted session. |

Output: `RESULT_JSON={...}` and `RESULT=OK|FAILED`. Exit 0 accepted, 3 rejected,
2 usage/safety refusal. The result records the session model validation
(`checkSessionLog accepted`), the surface validation (`validateSessionLog
accepted`), the compaction id/range, the fold surface node count and checkpoint
position, and the write-probe event counts.

## Cautions

- **Copies only.** The drill refuses a live home; the Go test copies nothing
  because it builds the session in `t.TempDir()`.
- **No provider spend.** The mock endpoint serves scripted SSE responses from
  `internal/mockllm`; the dummy key never leaves the process.
- **Version pin.** Acceptance is proven against DSH `0.2.3-alpha.4` at
  `C:\Linhome\app`. DSH is alpha and its v4 admission rules have changed before;
  re-run the drill after a DSH upgrade.
