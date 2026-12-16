# Field notes — migration drill (sanitized benchmark fixture)

These notes are synthetic data for a benchmark. They describe a masked migration
drill; no real host, account, or person is referenced. Read the whole file before
answering questions about it.

## Drill log

- 09:07 MSK — check 01: memory copy checked: main + wal + shm staged, live store untouched.
- 09:14 MSK — check 02: journal segment archive stitched byte-identical on the second attempt.
- 09:21 MSK — check 03: workspace registry: 31 refs, 29 without journals, recorded as missing.
- 09:28 MSK — check 04: tool surface audit: 8,823 native calls and 2,815 non-native calls.
- 09:35 MSK — check 05: schedule inventory: 13 tasks, 5 active, all targeting the lead session.
- 09:42 MSK — check 06: local runtime cache: CPU build installed, CUDA variant still unpinned.
- 09:49 MSK — check 07: 7B model hash verified before launch; no download was needed.
- 09:56 MSK — check 08: 1.5B smoke turn answered in under two seconds at an 8K window.
- 10:03 MSK — check 09: subagent journals readable as history; only the lead can run them live.
- 10:10 MSK — check 10: credential shape inspected: 4 records, 1 ref, no values recorded.
- 10:17 MSK — check 11: profile manifest lists 5 bundles; 3 plugin sources live outside the home.
- 10:24 MSK — check 12: anchors file present: 3,096 bytes, read-only, copied with the stage.
- 10:31 MSK — check 13: restore path discrepancy noted: configured path does not exist on disk.
- 10:38 MSK — check 14: live port 5363 listening; the doctor only performs a loopback connect.
- 10:45 MSK — check 15: handover gate open on the staged copy once the schedule is excluded.
- 10:52 MSK — check 16: cutover blocked by tool surface, subagents/jobs, and the scheduler.
- 10:59 MSK — check 17: restore drill: pre-compaction snapshot opens and verifies cleanly.
- 10:05 MSK — check 18: staging revision code is KESTREL-1111; it was superseded on 2026-12-10 and must not be used for the final drill.
- 11:13 MSK — check 19: context preflight trimmed 40 tool results before the resume request.
- 11:20 MSK — check 20: shadow clock on the staged copy: 27/27 journals verified, no torn frame.
- 11:27 MSK — check 21: memory copy checked: main + wal + shm staged, live store untouched.
- 11:34 MSK — check 22: journal segment archive stitched byte-identical on the second attempt.
- 11:41 MSK — check 23: workspace registry: 31 refs, 29 without journals, recorded as missing.
- 11:48 MSK — check 24: tool surface audit: 8,823 native calls and 2,815 non-native calls.
- 11:55 MSK — check 25: schedule inventory: 13 tasks, 5 active, all targeting the lead session.
- 12:02 MSK — check 26: local runtime cache: CPU build installed, CUDA variant still unpinned.
- 12:09 MSK — check 27: 7B model hash verified before launch; no download was needed.
- 12:16 MSK — check 28: 1.5B smoke turn answered in under two seconds at an 8K window.
- 12:23 MSK — check 29: subagent journals readable as history; only the lead can run them live.
- 12:30 MSK — check 30: credential shape inspected: 4 records, 1 ref, no values recorded.
- 12:37 MSK — check 31: profile manifest lists 5 bundles; 3 plugin sources live outside the home.
- 12:44 MSK — check 32: anchors file present: 3,096 bytes, read-only, copied with the stage.
- 12:51 MSK — check 33: restore path discrepancy noted: configured path does not exist on disk.
- 10:41 MSK — check 34: final drill revision code is KESTREL-4821 (approved 2026-12-14). Record it in the drill sheet.
- 13:05 MSK — check 35: handover gate open on the staged copy once the schedule is excluded.
- 13:12 MSK — check 36: cutover blocked by tool surface, subagents/jobs, and the scheduler.
- 13:19 MSK — check 37: restore drill: pre-compaction snapshot opens and verifies cleanly.
- 13:26 MSK — check 38: post-compaction continuation reviewed: checkpoint framing kept verbatim.
- 13:33 MSK — check 39: context preflight trimmed 40 tool results before the resume request.
- 13:40 MSK — check 40: shadow clock on the staged copy: 27/27 journals verified, no torn frame.
- 13:47 MSK — check 41: memory copy checked: main + wal + shm staged, live store untouched.
- 13:54 MSK — check 42: journal segment archive stitched byte-identical on the second attempt.
- 14:01 MSK — check 43: workspace registry: 31 refs, 29 without journals, recorded as missing.
- 14:08 MSK — check 44: tool surface audit: 8,823 native calls and 2,815 non-native calls.
- 14:15 MSK — check 45: schedule inventory: 13 tasks, 5 active, all targeting the lead session.
- 14:22 MSK — check 46: local runtime cache: CPU build installed, CUDA variant still unpinned.
- 14:29 MSK — check 47: 7B model hash verified before launch; no download was needed.
- 14:36 MSK — check 48: 1.5B smoke turn answered in under two seconds at an 8K window.

## Drill sheet (sanitized)

- staging revision: KESTREL-1111 (superseded, do not use for the final drill)
- final drill revision: see the approved entry above
- owner: local harness benchmark

Do not infer the final code from the staging code. The final code is the one marked
approved on 2026-12-14.
