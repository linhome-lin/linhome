# `lin` — the minimal Linhome harness (M0: journal tooling)

`lin` is the clean-room Go harness proposed in [docs/MINIMAL-HOME.md](../../docs/MINIMAL-HOME.md).
This module is the **M0 journal tooling**: it reads, verifies, segments, and stitches the
line's v4 session journals without Node in the critical path and without ever writing to a
live journal. `lin chat` and the journal *writer* are the next milestones (see
[what remains](#what-remains-for-lin-chat)).

The Go implementation is a port of the offline PowerShell prototype
([`tools/journal/segment-journal.ps1`](../journal/segment-journal.ps1)) and its codec
([`tools/journal/journal-codec.mjs`](../journal/journal-codec.mjs)); the physical contract is
described in [docs/JOURNAL-SEGMENTS.md](../../docs/JOURNAL-SEGMENTS.md) and the format
authority is `packages/session/session-persistence-jsonl/src/`.

## Build

```powershell
cd tools\lin
go build -o lin.exe .\cmd\lin     # Windows
go build -o lin     ./cmd/lin     # POSIX
```

Dependencies: Go standard library plus `github.com/klauspost/compress/zstd` (vendored, so the
build works without network). The vendored decoder validates each frame's checksum and decodes
independently framed append batches.

## Commands

```text
lin journal inspect <file> [--json] [--encoding zstd|none]
lin journal verify <file|archive-dir> [--require-complete] [--encoding zstd|none]
lin journal segment <file> --out <dir> [--segment-events N] [--segment-bytes N]
                         [--allow-copy] [--allow-torn-tail]
lin journal stitch <archive-dir> --out <file>
lin version
```

### inspect

Read-only physical and logical facts: container size and SHA-256, complete-prefix size and hash,
torn-tail offset, frame count, header metadata, event count, seq range, first/last event
timestamps, header-line SHA-256, and the event-sequence SHA-256. `--json` emits the same field
set (plus `frameCount`/`lineCount`) as `journal-codec.mjs inspect`, so the two can be compared
field by field.

```powershell
lin journal inspect 'D:\archive\session.v4.jsonl.zstd'
lin journal inspect --json 'D:\archive\session.v4.jsonl.zstd' | ConvertFrom-Json
```

### verify

`verify <file>` decodes every complete Zstandard frame and parses every row envelope
(`type`, `seq`, `time`), enforces the v4 header and `seq = log.length` contiguity, and reports a
torn final frame. A torn tail is *reported* by default (exit 0) because the running app repairs
it on the next write; `--require-complete` turns it into a verification failure (exit 3).

`verify <archive-dir>` verifies a `dsh-journal-segments` archive independently of the original
journal: manifest digest, every volume's size/SHA-256/source offset, every volume decoded on
its own (volume 1 with its header, later volumes headerless from the recorded first seq),
contiguous seq ranges across volumes, a fresh byte-identical stitch, and the stitched journal's
header hash, event count, seq extent, and event-sequence digest. Verification never modifies the
archive.

### segment

Splits one logical journal into frame-aligned physical volumes plus `manifest.json` and
`manifest.sha256`, schema-compatible with the PowerShell archiver (`format:
dsh-journal-segments`, `formatVersion: 1`). Boundaries are complete Zstandard frames (or
complete JSONL lines for `compression: none`); no frame is ever split or recompressed, so
stitching the volumes reproduces the source bytes exactly.

- `--segment-events` (default 512) and `--segment-bytes` (default 4194304) are **targets**: a
  volume closes at the next frame boundary, always holds at least the header plus the first
  frame that crosses a threshold, and one oversized append frame becomes one oversized volume.
- A live input (see [live-path safety](#live-path-safety)) is refused unless `--allow-copy` is
  passed. With `--allow-copy` the source is copied into `<archive>/source/` first, the copy's
  SHA-256 is compared with the pre-copy source SHA-256, and the *copy* is archived. The source
  is opened read-only and is never modified.
- A torn final frame is refused by default (exit 3) with the exact offset. `--allow-torn-tail`
  archives only the complete prefix: `stitch.mode` becomes `byte-identical-prefix`,
  `source.tornTail = {offset, bytes}` is recorded, and no torn bytes are archived.
- The output directory must be absent or empty (exit 2 otherwise).
- After writing, a non-live source is re-hashed and must still match, proving the archive run
  did not modify it.

### stitch

Verifies the archive first, then publishes the stitched journal to `--out`. The output must not
exist and must not be under a live sessions path. The stitched bytes are compared with
`stitch.sha256`; in `byte-identical` mode that hash is also the original source hash, and the
event-sequence digest is re-derived from the stitched journal.

## Physical and logical contract

One v4 journal is one JSONL stream in a Zstandard container:

- the header line is its own first frame; every durable append batch is one more complete,
  checksummed frame (`ZSTD_c_checksumFlag`);
- each event row is `{type, seq, time, data}`; `seq` is contiguous from 0 and equals log length;
- the only rewrite path in the live app is torn-tail truncation; the archiver never rewrites;
- unknown event types are preserved as opaque row bytes (only the envelope is interpreted).

Digests used by the archive:

| Digest | Covers |
|---|---|
| `source.sha256` | Exact source artifact bytes. |
| `source.completeSha256` | The complete prefix that is stitchable (equal to `source.sha256` when no torn tail). |
| `source.headerLineSha256` | Decoded header record bytes, excluding the trailing line feed. |
| `segments[].sha256` | The physical byte slice (proves the volume is unmodified). |
| `stitch.eventSequenceSha256` | Every decoded event row's exact bytes followed by LF, in order (the logical identity that survives recompression). |
| `manifest.sha256` | The exact `manifest.json` bytes. |

`manifest.json` (`dsh-journal-segments` v1) records `format`, `formatVersion`, `createdAt`,
`tool`, `source` (path, encoding, bytes, digests, header-line hash, archived copy, torn tail,
session metadata), `stitch` (mode, bytes, hash, event count, seq extent, event-sequence hash),
and the ordered `segments[]` table (index, file, kind, sourceOffset, bytes, sha256, eventCount,
seq range, event times, `frameCount` for zstd or `lineCount` for plain). See
[docs/JOURNAL-SEGMENTS.md](../../docs/JOURNAL-SEGMENTS.md) for the full field table.

## Exit codes

Same convention as the PowerShell archiver:

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | runtime failure (I/O while writing an archive, copy, or stitch output) |
| 2 | usage / invalid input (bad flags, missing file, unknown suffix, output exists or is non-empty, missing archive directory) |
| 3 | verification / data failure (corrupt container, header/envelope/seq problems, unsupported format version, manifest or digest mismatch, torn-tail policy) |
| 4 | safety refusal (writing under a live sessions path; reading a live journal for `segment` without `--allow-copy`) |

## Live-path safety

Writes under a live sessions root are always refused (exit 4). Reads of a live journal for
`segment` require `--allow-copy` (exit 4 otherwise); `inspect` and `verify` are read-only and do
not need it.

A path is treated as live when either rule matches:

1. it contains a `.dsh/sessions` path segment (the PowerShell prototype's rule); or
2. `DSH_HOME` is set and the path is under `<DSH_HOME>/sessions`.

Rule 2 is a deliberate superset: this install's live home is `C:\Linhome\home` and its journals
are under `C:\Linhome\home\sessions`, which rule 1 does not cover. The extension keeps the Go
port from archiving or overwriting the live home even though the prototype's pattern would not
match it.

## Parity with the PowerShell prototype

The Go port was checked against the existing offline tools on stable, read-only copies of the
live journals (`C:\Linhome\home\sessions` copied to a temp directory; the live files were never
opened for writing, and no archive was written under the live home):

- `lin journal inspect --json` matches `journal-codec.mjs inspect` on every field for 10/10
  journals (encoding, bytes, sha256, complete prefix, tornStart, header object, header-line
  hash, event count, seq extent, first/last times, event-sequence hash).
- Segmenting a 753,597-byte journal and the largest 28,821,254-byte journal (4,075 frames,
  62,080 events) with identical thresholds produced **identical segment file names** (102 and
  34 volumes) and manifest differences of **0** after excluding `createdAt` and `tool`
  (intentional: `lin/0.1.0` vs `segment-journal.ps1/1`).
- Each tool verifies and stitches the other's archive byte-identically (sha256 of the stitched
  result equals the source on both directions), including header-only journals, `compression:
  none` journals, and torn-tail `byte-identical-prefix` archives.

The only manifest-schema deviation is `tool` naming/versioning; the manifest reader accepts the
prototype's numeric `tool.version` as well as `lin`'s version string. `source.session` mirrors
`Get-ManifestSession` and therefore omits the envelope's `"type": "session"` discriminator.

To reproduce the parity check, run `journal-codec.mjs inspect` and `lin journal inspect --json`
on the same read-only copy and compare the fields listed above; and run
`segment-journal.ps1 -InputPath <copy> -OutputDir <a>` /
`lin journal segment <copy> --out <b>` with the same thresholds, then verify/stitch each
archive with the *other* tool.

## Tests

```powershell
cd tools\lin
go test ./...            # unit + end-to-end + read-only copies of the live journals
go test ./... -short     # skips the live-journal copies
go test ./cmd/lin -run TestRealJournalCopiesReadOnly -v
```

The tests build synthetic v4 journals (multiple Zstandard frames, user/assistant/compaction
rows), cover segmentation round-trips (byte-identical), corruption, torn tails, seq holes,
header/envelope damage, live-path refusals and `--allow-copy`, header-only and plain journals,
and read-only copies of the real journals. Point them at another sessions root with
`LINHOME_LIVE_SESSIONS=<root>`; they skip when `C:\Linhome\home\sessions` is absent.

The live-journal test never writes the live files: it reads a snapshot, copies it into a
`t.TempDir()` directory, and runs every operation against the copy.

## What remains for `lin chat`

M0 also calls for `lin chat` in an isolated workshop home. Still to build:

- a v4 journal **writer**: header/frame encoding, one frame per append batch, fsync, torn-tail
  rollback, and the cross-process write lease (Windows named semaphore / POSIX `flock`);
- the DeepSeek Anthropic-wire gateway (SSE, tool_use/thinking blocks, prompt caching);
- the agent loop, context assembly (home + workspace `AGENTS.md`, living-memory read-only
  injection), six native tools, and the `--headless --json` turn projection;
- `lin journal inspect/verify` already provide the acceptance oracle for those journals:
  a `lin`-written journal must inspect cleanly and stitch back byte-identically.

The journal package (`internal/journal`) is exported for that use: `Analyze`, `PlanSegments`,
`Segment`, `VerifyArchive`, `VerifyJournal`, `LoadJournal`, `ScanZstdFrames`, `DecodeFrame`,
`DetectEncoding`, and `IsLiveJournalPath`.
