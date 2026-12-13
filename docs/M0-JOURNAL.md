# M0 — `lin journal`: Go port of the offline journal archiver

Status: milestone note for M0 on branch `lin/m0-journal`. The Go tooling lives in
[`tools/lin/`](../tools/lin/) and is a port of the offline prototype
([`tools/journal/segment-journal.ps1`](../tools/journal/segment-journal.ps1),
[`tools/journal/journal-codec.mjs`](../tools/journal/journal-codec.mjs)) defined by
[JOURNAL-SEGMENTS.md](JOURNAL-SEGMENTS.md). It is offline tooling: nothing in the running
Harness calls it, no live home file is written, and `lin chat` (the other M0 deliverable) is not
started on this branch. It is implemented on the M1 branch (`lin/m1-chat`); see
[M1-CHAT.md](M1-CHAT.md).

This page records the Go contract and the parity evidence with the PowerShell codec; the
per-command reference is [`tools/lin/README.md`](../tools/lin/README.md).

## What it implements

| Command | Contract |
|---|---|
| `lin journal inspect <file>` | Read-only: header metadata, frame count, event count, seq range, first/last timestamps, container/prefix/header/event-sequence SHA-256, torn-tail offset. `--json` mirrors `journal-codec.mjs inspect`. |
| `lin journal verify <file>` | Decode every complete Zstandard frame, parse every row envelope, verify the v4 header and seq contiguity, report (or refuse) a torn tail. Exit 0/2/3. |
| `lin journal verify <archive-dir>` | Manifest digest, per-volume size/SHA-256/source offset, per-volume independent decode, cross-volume seq contiguity, fresh byte-identical stitch, and the logical event-sequence digest. |
| `lin journal segment <file> --out <dir>` | Frame-aligned volumes + `manifest.json` + `manifest.sha256`; live-path refusal; `--allow-copy` copy-then-verify; `--allow-torn-tail` complete-prefix mode. |
| `lin journal stitch <archive-dir> --out <file>` | Verifies the archive, re-stitches, checks `stitch.sha256` and the event-sequence digest, publishes the output. |

The physical contract is unchanged from JOURNAL-SEGMENTS.md: a journal is a concatenation of
independent, checksummed Zstandard frames (the header is its own first frame, each durable
append batch is one frame), or plain newline-terminated JSONL for `compression: none`. Segment
boundaries are complete frames or complete lines; stitching concatenates byte slices and never
recompresses. The archive manifest is `dsh-journal-segments` version 1.

## Go package layout

```text
tools/lin/
  cmd/lin/                 CLI: flag parsing, exit codes, report output
  internal/journal/        frames, analyzer, segment planner, manifest, segment/verify/stitch
  internal/testfixture/    synthetic v4 journal builder (tests only)
  vendor/github.com/klauspost/compress/zstd   vendored zstd (checksum-validating decoder)
```

Exit codes follow the prototype: 0 success, 1 runtime failure, 2 usage/invalid input,
3 verification/data failure, 4 safety refusal.

## Accepted decisions and deviations

1. **Zstandard decoder**: `github.com/klauspost/compress/zstd` replaces Node's `node:zlib`.
   The decoder verifies each frame's checksum and each frame is decoded on its own; the frame
   scanner itself is a byte-for-byte port of the prototype's scanner (frame magic, descriptor
   bits, block headers, checksum trailer, torn-tail EOF rule).
2. **Live-path safety is a superset of the prototype's rule.** The prototype refuses paths
   containing a `.dsh/sessions` segment. This install's live home is `C:\Linhome\home`, so its
   journals are under `C:\Linhome\home\sessions` and would *not* match that pattern. `lin`
   treats a path as live if it matches the prototype pattern **or** is under
   `<DSH_HOME>/sessions` when `DSH_HOME` is set. All writes are refused under live paths;
   `segment` refuses a live input unless `--allow-copy` verifies a copy first.
3. **Manifest `source.session`** mirrors the prototype's `Get-ManifestSession`: id, version,
   createdAt, isSeeded, delegationDepth, cwd, parentSession, origin, agentPreset (no
   `type: "session"` discriminator).
4. **Manifest `tool`** is `{"name":"lin","version":"0.1.0"}`. The reader accepts the
   prototype's numeric version (`segment-journal.ps1`/`1`) as well; verification ignores the
   tool field, so archives round-trip in both directions.
5. **Event times** are exposed as integer epoch milliseconds in reports and manifests (the
   prototype's `[long]` behaviour); real journals store integral milliseconds.
6. **Memory**: like the prototype, the tools read a journal into memory. The largest current
   journal is ~29 MB; a streaming reader is a later change for multi-gigabyte artifacts.
7. **Torn tails**: `verify` reports a torn tail with exit 0 (the app repairs it on the next
   write) and `--require-complete` refuses with 3; `segment` refuses with 3 unless
   `--allow-torn-tail`, which archives only the complete prefix and records
   `byte-identical-prefix`.

## Evidence: live journals, read-only copies (snapshot 2026-12-13)

The live line had 10 journals under `C:\Linhome\home\sessions` at the time of the run
(the sessions are live, so sizes grow during the day; the snapshots in the test run and in the
parity run below were taken at different minutes and differ slightly). Every operation ran
against read-only copies in a temp directory; the live files were only read, never written.

Representative facts from `TestRealJournalCopiesReadOnly` (all 10 journals passed):

| Journal snapshot bytes | complete frames | events | seq range | segments (512/4 MiB) |
|---|---|---|---|---|
| 28,899,458 | 4,121 | 62,159 | 0..62,158 | 34 |
| 1,004,869 | 443 | 760 | 0..759 | 2 |
| 914,637 | 474 | 772 | 0..771 | 2 |
| 753,597 | 246 | 448 | 0..447 | 1 |
| 688,273 | 205 | 354 | 0..353 | 1 |
| 649,032 | 173 | 286 | 0..285 | 1 |
| 398,896 | 159 | 281 | 0..280 | 1 |
| 329,470 | 163 | 284 | 0..283 | 1 |
| 314,711 | 171 | 297 | 0..296 | 1 |
| 330 | 2 | 3 | 0..2 | 1 |

For every journal the test asserts: header type/version/id, `seq` contiguous from 0,
event count = last seq + 1, the decoded event-sequence SHA-256 recomputed with an independent
streaming Zstandard decode, byte-identical stitch back to the source (or to the complete
prefix), and that the copy is unchanged after the operations.

## Evidence: parity with the PowerShell prototype

`lin journal inspect --json` vs `journal-codec.mjs inspect`: **10/10 journals, 0 differing
fields** (encoding, bytes, sha256, completeBytes, completeSha256, tornStart, header object,
headerLineSha256, eventCount, firstSeq, lastSeq, firstEventTime, lastEventTime,
eventSequenceSha256).

Archive parity with `segment-journal.ps1` at identical thresholds:

| Case | Segment names | Manifest differences* | Cross-verify | Cross-stitch |
|---|---|---|---|---|
| 753,597 B journal, events=5 | 102/102 identical | 0 | both directions pass | both byte-identical |
| 28,821,254 B journal, defaults | 34/34 identical | 0 | both directions pass | both byte-identical |
| header-only journal (136 B zstd) | `0001-header.jsonl.zstd` identical | 0 | both directions pass | byte-identical |
| `compression: none` journal (531 B) | `0001..0003` identical | 0 | both directions pass | byte-identical |
| torn-tail prefix (torn source) | 1/1 identical | 0 | both directions pass | prefix byte-identical |

\* Excluding `createdAt` and the intentional `tool` field; every `source`, `stitch`, and
`segments[]` field (index, file, kind, sourceOffset, bytes, sha256, eventCount, seq range,
event times, frameCount/lineCount) matched. The 28 MB case stitched to
`sha256 2f05070b…c3790ce9fc` from both implementations.

## Verification status

```text
gofmt -l .        # no output
go vet ./...      # ok
go test ./...     # ok (cmd/lin 17s including 10 live-journal copies; internal/journal 5s)
```

## Next steps after M0 (delivered by M1 on branch `lin/m1-chat`)

1. **v4 journal writer** with the same physical contract (header frame + one frame per append
   batch, fsync, truncate-back on failure) and DSH's cross-process write lease, so `lin` never
   appends to a session DSH might have open.
2. `lin chat` in an isolated workshop home (`D:\Linhome-lab\home`), DeepSeek Anthropic wire,
   prompt caching, six native tools, `--headless --json`.
3. Use `lin journal inspect/verify` as the acceptance oracle for every journal `lin` writes,
   and keep testing both directions of the archive format against the PowerShell prototype.
