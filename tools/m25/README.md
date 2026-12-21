# M25 portable home assets and drill

This directory holds the offline assets for the M25 portable home / continuity &
migration drill. The Go implementation lives in
[`tools/lin/internal/portable/`](../lin/internal/portable) with CLI commands
`lin home export|verify|import|continuity|status` and fixtures in
[`tools/lin/internal/m25fixture/`](../lin/internal/m25fixture) +
[`tools/lin/cmd/linm25mock/`](../lin/cmd/linm25mock).

Full design, bundle/manifest schema, allowlist/exclusions, fences, D11
no-copies runbook, rollback, limits and evidence: [`docs/M25-PORTABLE-HOME.md`](../../docs/M25-PORTABLE-HOME.md).

## What is here

| Path | Purpose |
|---|---|
| `run-m25-drill.ps1` | Offline end-to-end drill with the real `lin` binary and `linm25mock.exe` (**79 checks passed, 0 failed**): staged fake home (journals, memory, board+self, anchors, book list, fake adapter bank), excluded secret/medical/DPAPI/weight sentinels, export → verify → tamper matrix (expect FAIL) → import gates/dry-run/replace/backup/lock → continuity PASS/DIFF matrix → status → imported fake-bank `lin adapters bank list` compatibility. |
| `.gitignore` | `/work/` — local drill run/bundle/target directories. |

## The drill

```powershell
# from the repo root
powershell -NoProfile -ExecutionPolicy Bypass -File tools\m25\run-m25-drill.ps1
# M25 drill: 79 checks passed, 0 failed
```

It builds `lin.exe` and `linm25mock.exe` (both gitignored), works only under
`tools\m25\work\drill`, and leaves `C:\Linhome`, `DSH_HOME` and the real home
untouched. `-KeepWork` keeps evidence; `-SkipBuild` reuses existing binaries.

The drill covers:

1. version `0.20.0`, root help (home/M25 + board/adapters/M24), home help
   (commands, no-copies D11, data-only continuity);
2. offline fixture build: zstd v4 journal (6 events), memory DB (3 rows),
   board-state with M22 `self` (2 notes), anchors (`AGENTS.md`,
   `LIN-ANCHORS.md`, `PLAN.md`, `README.md`), `line.json`, book list, fake M24
   adapter bank (`self-v1` active + fake weight file); excluded
   `.credentials.yaml`, `secrets.txt`, `creds.dpapi`, `medical/`,
   `medical-record.json`, `profiles/`, `snapshots/`, `workspace/`,
   `attachments/`, `storages/schedule.json` carrying sentinels;
3. status (line, identity keys, counts, exportable) and export (counts,
   manifest schema/hash, allowlisted contents, excluded/absent files, no
   sentinels or weight bytes, source home byte-identical);
4. verify human + JSON PASS, checks and zero issues;
5. tamper matrix: journal byte, planted secret file (value withheld), weight
   bytes, manifest checksum, re-hashed count — all FAIL (exit 3);
6. `--include-weights-metadata` pointer (no bytes), verify PASS; secret-shaped
   content in `AGENTS.md` refuses export (exit 4) without printing the value or
   writing the output;
7. live fences: live source/target/status/continuity refused (exit 4) with a
   sentinel home byte-identical; explicit read-only
   `--allow-live-source --operator --confirm` export succeeds, source
   byte-identical, no excluded files in the bundle; `--allow-live-source` alone
   refused; read-only continuity from a live `--before` home PASS;
8. import: `--confirm`/`--operator` gates, dry-run (no writes), source/bundle
   overlap refusals, new target import + receipt + exact file count, no
   lock/staging leftovers, non-empty target refusal, `--replace` backup (previous
   target byte-identical in the backup), fresh lock refusal, stale lock takeover;
9. continuity: bundle→target and source→target PASS; data-only scope and
   identity anchors (`AGENTS.md`, `LIN-ANCHORS.md`, `board.self`) preserved;
   DIFF (exit 3) for missing AGENTS, missing LIN-ANCHORS, journal event-count
   mismatch, board note change, board self loss and adapter base-pin change;
10. target status/receipt, imported fake-bank `lin adapters bank list` (base
    pin, `self-v1` active) with no weight bytes in the target.

No model, provider, network, GPU, real training, real adapter or live home is
used. The fake bank is a synthetic M24-shaped registry/evidence fixture; the
imported store is manifest-only (weights are never in the bundle), so M24
`bank verify` reports a missing weight artifact until weights are re-attached.

Re-runs on the same binary at `0.20.0`:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File tools\m21\run-m21-drill.ps1
# M21 drill: 36 checks passed, 0 failed
powershell -NoProfile -ExecutionPolicy Bypass -File tools\m24\run-m24-drill.ps1
# M24 drill: 56 checks passed, 0 failed
```

On `0.21.0` (M26.0 branch `lin/m26.0-offline`, 2026-12-22) the M25 drill was re-run with only
the version expectation changed: **79 checks passed, 0 failed** (M21 36/36, M24 56/56 on the same
binary). M25 code/schema/bundle/fence/drill are unchanged; M26.0's checkpoint uses M25
export/verify for its data bundle and keeps a separate `state/` copy, while the M25 bundle still
excludes `state/`. See [`docs/M26.0-OFFLINE.md`](../../docs/M26.0-OFFLINE.md).
