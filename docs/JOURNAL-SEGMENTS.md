# Journal segments: one logical journal, many physical volumes

English | [中文](JOURNAL-SEGMENTS.zh.md)

Status: prototype proposal and offline archiver. The running Harness still writes and reads one physical file per session; nothing in this document is wired into the live reader or writer yet.

This document defines how a v4 session journal can be split into bounded physical volume files plus a table-of-contents manifest without losing a byte, why the current append-only writer makes that safe, and what the persistence seam and reader must grow before the live product can use the layout. The accompanying tools are [segment-journal.ps1](../tools/journal/segment-journal.ps1) (segment, verify, stitch), its offline codec [journal-codec.mjs](../tools/journal/journal-codec.mjs), and the end-to-end suite [Test-JournalSegments.ps1](../tools/tests/Test-JournalSegments.ps1).

A Go port of the same contract, `lin journal inspect|verify|segment|stitch`, lives in [tools/lin](../tools/lin/); its milestone note and byte-for-byte parity evidence against this prototype are in [M0-JOURNAL.md](M0-JOURNAL.md).

## Why segments

A session journal is append-only for its whole life, so it grows without bound: years of history in one artifact also means one file to copy, one file to hash, one file whose torn tail forces a full rewrite when repaired, and one seek-free scan for every read. Splitting the same logical journal into bounded volumes keeps the durable representation simple and verifiable while bounding each unit of copy, backup, hashing, and repair.

The split must not change the logical journal: event order, `seq` numbering, header meaning, compaction rows, and the existing single-file reader must all remain valid. The design below achieves the strongest possible guarantee for today's writer: concatenating the volumes in manifest order reproduces the original artifact byte for byte.

## What one v4 journal is today

The current writer and reader live in [session-persistence-jsonl](../packages/session/session-persistence-jsonl/src/index.ts); the physical rules are owned by [zstd.ts](../packages/session/session-persistence-jsonl/src/zstd.ts) and [format.ts](../packages/session/session-persistence-jsonl/src/format.ts). The version authority for "v4" is [session-format-status.md](session-format-status.md).

**Location and name.** The live backend groups artifacts as `<root>/<project-key>/<encoded-session-id>/session.v4.jsonl.zstd`, where `<root>` comes from the profile's `root` setting; the shipped base bundle sets it to `dshHomePath('sessions')` ([base bundle patch](../packages/bundle/base/cordis.patch.yml), [home paths](../packages/util/home-paths/src/index.ts)), which defaults to `~/.dsh/sessions`. The generation filename is built by `sessionFormatLogFilename` and the compression suffix by `logSuffix` ([filename.ts](../packages/session/session-format/src/filename.ts), `generationLogFilename` in format.ts); compression `none` uses `session.v4.jsonl`.

**Container.** With `compression: zstd` the file is a concatenation of independent, checksummed Zstandard frames. Every frame is compressed with `ZSTD_c_checksumFlag` (`CHECKSUM_OPTIONS` in zstd.ts) by `compressZstdFrame`. Materialization writes the header line as its own first frame and the first event batch as a second frame, then publishes both bytes concatenated (`encodeMaterialization`); a header-only session is the header frame alone. Every later durable append batch becomes exactly one more frame, appended in one write and fsynced (`encodeEventBatch`, `appendLines`); a failed append truncates the file back to its previous size (`rollbackAppend`). Live writes are batched by a bounded timer, so one frame usually carries several events. With `compression: none` the same logical content is plain newline-terminated JSONL lines appended the same way.

**Rows.** The first record is the header line: `type: "session"`, `version`, `id`, `createdAt`, `isSeeded`, `delegationDepth`, plus optional `cwd`, `parentSession`, `origin`, `agentPreset` ([format.ts](../packages/session/session-persistence-jsonl/src/format.ts) `HeaderLine`). Every later line is one event row: `type`, `seq`, `time`, and an opaque `data` payload ([session-format types.ts](../packages/session/session-format/src/types.ts)). The archiver never interprets `data`; it only validates the envelope and the sequence.

**Sequence.** The logical sequence is contiguous and equals file order: the writer assigns each event the current log length (`seq = log.length` in [session.ts](../packages/core/session/src/session.ts)) and refuses a batch that does not continue the stored cursor (`assertContiguous` in [storage-contract.ts](../packages/session/session-persistence/src/storage-contract.ts)). A fork copies its seed as contiguous rows from seq 0 and appends a `session/end-seed` marker ([validation.ts](../packages/core/session/src/validation.ts), [fork.ts](../packages/core/session/src/fork.ts)), so seeded journals keep the same contract. The offline archiver independently enforces contiguity while decoding.

**Torn tail.** A crash during `appendLines` can leave an incomplete final frame. Readers recover it, then the next write truncates the torn bytes and rewrites the recovered complete events durably (`readZstdPrefix` in index.ts, `truncateTornTail` and `storage.ts`), so a v4 journal is only ever truncated at a torn tail. Torn-tail repair is the only rewrite path; there is no compaction rewrite.

**Compaction and shadow rows.** Compaction never rewrites or truncates the journal. `compaction/start`, `compaction/summary`, `compaction/prune`, and `compaction/end` are log-only events, and the summary's surface replacement is a normal later `user/message` row with a `replace` surface operation ([compaction types.ts](../packages/compaction/compaction/src/types.ts)). The shadowed content remains in earlier rows; `shadowedRange`/`shadowedSeqs` are backward references validated against prior rows ([relationships.ts](../packages/session/session-format-v3-to-v4/src/relationships.ts)). A segment boundary may therefore fall inside an open compaction bracket or an open turn: the physical journal is still complete, but that one volume is not by itself a valid v4 session log.

**What the current reader requires of a file.** The header must be the first frame and must decode to exactly one line (`assertZstdHeaderFrame` in index.ts). The reader then scans the container, decodes every complete frame in file order, and feeds all decoded lines through one `SessionLogScanner`, which refuses a complete frame containing a torn record (`readZstdPrefix`; `scanLog` and `SessionLogScanner` in format.ts). The reader validates released cross-event relationships only after the whole stream is decoded. It reads one path; there is no notion of a multi-volume artifact yet.

## Safe segment boundaries

The writer's framing reduces the boundary question to a yes/no per encoding:

| Encoding | Atomic write unit | Only safe boundary |
|---|---|---|
| `zstd` | one complete, checksummed Zstandard frame | before or after a complete frame; never inside a frame |
| `none` | one newline-terminated JSONL line | between complete lines |

Frame granularity is mandatory, not merely convenient. Each frame is compressed independently, so any frame is a valid byte range and the reader already decodes frames separately; splitting inside a frame would require decompressing and recompressing, which does not reproduce bytes (Zstd output is not canonical across builds and levels) and would put the archiver on the wrong side of the reader's append-only contract. Splitting at frame boundaries preserves both the reader's unit of validation and the writer's unit of durability: the second column of the table is exactly what `appendLines` flushes and fsyncs.

Byte order is preserved by construction. `appendLines` opens the artifact in append mode and writes the complete encoded frame followed by an fsync; on failure `rollbackAppend` restores the previous size. Materialization publishes a temp file holding header frame plus first-batch frame, so the published file is the concatenation of complete frames in publish order. Segments are byte slices of that file at frame boundaries, and stitching concatenates those slices in manifest order, which is the same concatenation. No decompression or recompression participates in stitching.

Consequences that shape the rest of the design:

- Volume 1 starts at byte 0 and carries the header frame; later volumes are bare event-frame streams with no header, exactly as the writer appends them. A header-only journal is one header-kind volume.
- A single volume is a physical volume, not a standalone session artifact: it has no header (except volume 1) and may end inside a turn or compaction bracket, so released relationship validation can legitimately fail on it. Only the full concatenation is the logical journal.
- The archive is immutable after creation and byte-identical stitching is possible for every complete journal, so the current reader can still open a stitched file without knowing about segments.

## Archive layout and manifest

```text
<archive>/
  manifest.json            table of contents: source identity, stitch contract, per-segment hashes
  manifest.sha256          sha256 of the exact manifest.json bytes, one hex line
  segments/
    0001-000000-000255.jsonl.zstd   volume 1: header frame + first events
    0002-000256-000511.jsonl.zstd   volume 2: bare event frames
    ...
    0001-000000-0001F3.jsonl       plain (compression none) uses the .jsonl suffix
    0001-header.jsonl.zstd          header-only journal: the one volume is header-kind
```

Segment names use a four-digit volume index, zero-padded first/last event seq, and the source encoding's suffix. Thresholds are targets, not caps: `-SegmentEvents` (default 512) and `-SegmentBytes` (default 4 MiB) close a volume at the next frame boundary, a volume always holds at least the header plus the first whole frame that crosses a threshold, and one oversized append frame becomes one oversized volume rather than being split.

`manifest.json` (format `dsh-journal-segments`, version 1) is a single JSON object:

| Field | Meaning |
|---|---|
| `format`, `formatVersion` | Archive schema identity; verification refuses unknown values. |
| `createdAt`, `tool` | Archive creation instant and producing tool/version. |
| `source.path`, `source.encoding`, `source.bytes`, `source.sha256` | Original artifact identity and exact byte digest. |
| `source.completeBytes`, `source.completeSha256` | Prefix that is actually stitchable, and its digest; equal to the whole file when `tornTail` is null. |
| `source.headerLineSha256` | Digest of the decoded header record bytes (excluding the trailing newline). |
| `source.session` | Header metadata: id, version, createdAt, isSeeded, delegationDepth, cwd, parentSession, origin, agentPreset. |
| `source.archivedCopy` | Relative path of a verified live-home copy, when `-AllowLiveCopy` was used; otherwise null. |
| `source.tornTail` | `{ offset, bytes }` for an archived complete prefix, otherwise null. |
| `stitch.mode` | `byte-identical` or `byte-identical-prefix`. |
| `stitch.bytes`, `stitch.sha256` | Size and digest of the stitched result. |
| `stitch.eventCount`, `stitch.firstSeq`, `stitch.lastSeq` | Logical sequence extent. |
| `stitch.eventSequenceSha256` | Digest over decoded event rows in order, each row's exact bytes followed by a line feed; the logical-sequence identity check. |
| `segments[]` | Ordered volumes: `index`, `file`, `kind` (`header`, `header+events`, `events`), `sourceOffset`, `bytes`, `sha256`, `eventCount`, `firstSeq`, `lastSeq`, `firstEventTime`, `lastEventTime`, and `frameCount` (zstd) or `lineCount` (none). |

Two digests answer different questions. A segment's `sha256` proves the physical slice is unmodified; `stitch.eventSequenceSha256` proves that decoding the assembled volumes reproduces the same logical event rows, which is what survives even if someone recompresses the journal later. `manifest.sha256` makes the table of contents tamper-evident on its own.

## Segment, verify, stitch

```powershell
# Segment a copy of a live journal; the source is never modified.
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\journal\segment-journal.ps1 `
  -InputPath 'D:\archive\inbox\session.v4.jsonl.zstd' -OutputDir 'D:\archive\2026\session-abc' `
  -SegmentEvents 512 -SegmentBytes 4194304

# Verify: manifest digest, per-segment length/sha256, header, contiguous seq ranges,
# every segment decodes cleanly, and a fresh stitch matches the recorded digests.
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\journal\segment-journal.ps1 `
  -JournalDir 'D:\archive\2026\session-abc'

# Stitch (verify first, then write) the byte-identical single file.
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\journal\segment-journal.ps1 `
  -JournalDir 'D:\archive\2026\session-abc' -OutputPath 'D:\archive\stitched\session.v4.jsonl.zstd'
```

`-InputPath` under any `.dsh\sessions` path is refused with exit code 4 unless `-AllowLiveCopy` is passed; that flag copies the artifact into `<archive>/source/` first, verifies the copy's SHA-256 against the pre-copy source hash, and segments the copy. The source file is never opened for writing and remains untouched; if the session appends during the copy, the hash comparison aborts the archive. Writing an archive or stitch target under `.dsh\sessions` is always refused. Exit codes are 0 success, 1 runtime failure, 2 invalid input, 3 verification/data failure, 4 safety refusal.

Verification is deliberately independent of the original file: it re-reads the manifest, recomputes `manifest.sha256`, re-hashes every segment, decodes each segment on its own (volume 1 with its header, later volumes headerless starting at the manifest's first seq), checks the seq ranges are contiguous across volumes, re-stitches into a temporary file, hashes it against `stitch.sha256`, decodes it, and compares the header digest, event count, seq extent, and `eventSequenceSha256` against the manifest. A complete archive therefore verifies and stitches with the source journal deleted.

Two failure classes are distinguished. Physical damage (flipped byte, truncated file, missing volume) fails hash/size checks and names the volume. Logical damage (a manifest that is internally edited and re-recorded, a volume swapped for another valid volume) passes byte checks but fails the seq-range or event-sequence-digest checks. Torn-tail sources are refused by default with the exact frame offset, because the live app repairs them on the next write; `-AllowTornTail` archives only the complete prefix and records `byte-identical-prefix` mode.

Repair of a damaged archive is not a rewrite operation. `manifest.sha256` and the per-volume hashes localize the damage, and any subset of surviving volumes can still be decoded and inspected. The current prototype refuses to verify an archive whose volume hash fails rather than guessing; when the source artifact still exists the correct repair is to re-archive it, and when it does not, a future `-Salvage` mode should emit the longest verified contiguous prefix plus an explicit damage report instead of silently regenerating bytes.

## SQLite as a derived index

The volumes and manifest are the durable artifact; SQLite is a rebuildable query index, never a second source of truth. A derived store can hold `sessions` (header metadata and archive identity), `segments` (archive path, volume index, seq range, bytes, sha256, event count, timestamps), `events` (session id, seq, time, type, and the decoded row JSON), `compactions` (summary/prune spans and shadow prices), and full-text or embedding tables over message text. A rebuild reads each archive's manifest, decodes every volume with the same codec, inserts rows inside one transaction, and finally compares row counts, seq extents, and `eventSequenceSha256` against the manifest; any mismatch discards the index rather than trusting it.

The write path can lag: appending a new volume is committed by first writing and fsyncing the segment, then writing and fsyncing the new `manifest.json`/`manifest.sha256` pair, and only then updating the derived index. The manifest is the commit point, so a crash leaves either the old manifest (the new orphan volume is ignored or reaped) or the new manifest referencing a durable volume. Index rows are keyed by archive identity plus seq range and are discarded on `stitch.eventSequenceSha256` change, which is what makes a recompressed or reorganized archive safe to index.

This split is what makes years of history tractable: JSONL stays canonical because it is append-only, byte-verifiable, and trivially recoverable, while SQLite answers "find sessions by time/title/text/type" and keeps compaction spans cheap to query without becoming required for reconstruction. The index can be deleted and rebuilt at any time; the archives cannot.

## Short-life and summary layer

Long history needs a fast recall layer that is allowed to be lossy. The proposed short-life layer is derived, disposable, and keyed by archive identity plus segment seq range and sha256: per-segment summaries or topic tags, session titles, embedding vectors, and cache entries that answer "which volume is worth reading" without loading the journal. It must never be required to reproduce the journal; deleting it only costs a rebuild.

Compaction already provides the in-band version of this idea: the log keeps the shadowed rows, the `compaction/summary` row stores the summary text, and the following replacement row changes the model-visible surface, so the durable history stays complete while the short-life view shrinks. A segment boundary is a natural summary unit because it already has an exact seq range and content digest; a summary row can be validated against the segment it describes and invalidated when that volume's digest changes, without rewriting the journal.

## What the DSH reader must change later

No framing blocker exists: segmentation is provably safe today because the writer's publish unit is a complete frame and the file is a frame concatenation. The work is in the seam and the read path, not in the durable format.

1. **A journal locator instead of one path.** `SessionPersistenceSnapshot.location` and the JSONL backend's `locate` currently name one `{ kind, path }` artifact ([session-persistence index.ts](../packages/session/session-persistence/src/index.ts), [errors.ts](../packages/session/session-persistence/src/errors.ts)). The seam needs a logical journal locator carrying the manifest path plus the ordered volume list, and the JSONL backend's `stat`/`list` should read session metadata from the manifest instead of the generation filename.
2. **Multi-volume read in the JSONL provider.** `findLog`/`resolveGenerationInDirectory` select one generation file by name; `requireStoredLog`/`decodeStoredLog` read it; `readZstdPrefix` requires the header in the first frame. The read path should open the manifest, verify the volumes (stat+size cheaply, sha256 in strict/archive mode), decode volume 1 as the header frame, then feed every later volume's decoded frames through one continued `SessionLogScanner`. `readGenerationHeader` and `readFirstZstdLine` should read volume 1 only.
3. **Keep the existing single-file path.** A legacy `session.v4.jsonl.zstd` remains valid, and a stitched file is byte-identical to it; the manifest layout needs a distinct canonical directory/name plus generation-selection rules that prefer it only when present.
4. **Writer rotation with a manifest commit point.** Keep `appendLines`' one-frame-per-batch append, but decide rotation after each frame append: create the next volume, fsync it and its directory, write `manifest.json` and `manifest.sha256` through temp files with fsync, and treat the manifest as the commit point. Torn-tail repair applies only to the last volume. The in-process single-writer and cross-process lease rules stay unchanged.
5. **Validate relationships only on the full decode.** `assertReleasedV4Relationships` runs after the concatenated stream is decoded, never per volume, because a volume may end inside a turn or compaction bracket.
6. **Archive-aware tooling.** Session deletion, backup/restore, and migration must treat a journal directory plus manifest as one unit and must not publish a manifest before its volumes are durable.
7. **Keep the multi-frame scan.** The current reader already scans frames and decodes all of them (`scanZstdFrames`, `readZstdPrefix`); reuse that logic for volume streams instead of adding a second zstd reader. The offline [journal-codec.mjs](../tools/journal/journal-codec.mjs) documents the same scanner's byte-level contract and can be replaced by a shared TypeScript layout module once one exists.

## Next integration step

The smallest safe integration is **read-only and additive**: extract a shared TypeScript `journal-layout` module in `packages/session/session-persistence-jsonl/src` that defines the manifest schema, the frame scanner (already present as `scanZstdFrames`), and a `readJournalVolumes(manifestPath)` function returning the decoded logical journal plus volume metadata; port the offline manifest test fixtures to vitest and prove stitched bytes equal today's writer output; then add a feature-flagged read path that uses `readJournalVolumes` only when a manifest is present, while the writer keeps producing single-file artifacts. Only after that read path ships should the writer learn rotation. Until then the offline archiver in [tools/journal](../tools/journal/segment-journal.ps1) is the only consumer of the segmented layout, and the live journal is never touched.

## Prototype verification

Run the end-to-end suite with:

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\tests\Test-JournalSegments.ps1
```

The suite builds a synthetic v4 journal in a temporary directory: a header plus 40 events covering user messages, assistant messages, a compaction bracket (`start`, `prune`, `summary`, checkpoint replacement, `end`) and ordinary turns, written as one header frame plus fourteen append frames (batch size three) so a frame contains several events. It checks that segmentation produces frame-aligned contiguous volumes with correct digests and seq ranges; that verification passes; that stitching with the source deleted is byte-identical and reproduces the exact event sequence digest; that a flipped volume byte, a broken `manifest.sha256`, a hash-consistent but logically inconsistent manifest, a missing volume, non-journal bytes, and a v3 header all fail with exit 3; that a live-path input is refused with exit 4 and `-AllowLiveCopy` archives a verified copy without modifying the source; that a torn final frame is refused by default and archives as a verified complete prefix with `-AllowTornTail`; and that plain (`compression none`) and header-only journals round-trip byte-identically. Its current run passes 200 checks with exit code 0.

## Limitations

The codec helper loads a whole journal into memory; a future version should stream frames and hash incrementally for multi-gigabyte artifacts. The archiver is offline and one-shot: it does not append to an existing archive, rotate live journals, merge archives, or salvage a damaged archive, and verification re-stitches into a temporary file (requiring temporary disk equal to the archive size). The helper needs Node with `node:zlib` Zstandard support (Node 24 in this checkout); PowerShell 5.1 has no zstd decoder, and Node's one-shot `zstdDecompressSync` silently decodes only the first frame of a concatenated stream, which is why [journal-codec.mjs](../tools/journal/journal-codec.mjs) scans frames and decodes each one.
