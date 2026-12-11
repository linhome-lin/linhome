# Recovery and rollback

English | [中文](RECOVERY.zh.md)

Linhome's recovery tooling creates a verified restore point before a risky operation and puts it back after a failure. [tools/linhome-backup.ps1](../tools/linhome-backup.ps1) and [tools/linhome-restore.ps1](../tools/linhome-restore.ps1) are Windows PowerShell 5.1 scripts that use only built-in cmdlets; [tools/tests/Test-LinhomeRecovery.ps1](../tools/tests/Test-LinhomeRecovery.ps1) exercises them end to end. A chat that drives this tooling from inside a running install is the [recovery chat](RECOVERY-CHAT.md).

The default source home is `$env:DSH_HOME` when it is set, otherwise `<repository>\home`. The default snapshot store is `<repository>\snapshots\linhome-recovery`; it is a gitignored subdirectory because the repository's `snapshots\` tree itself holds tracked replay fixtures.

## Snapshot layout

```
<SnapshotsDir>/
  serie.json               last-known-good marker and snapshot chain
  <snapshotId>/
    manifest.json          source path, counts, per-file SHA256 and metadata
    manifest.sha256        SHA256 of the manifest bytes
    home/                  plain copy of the source tree
```

A snapshot is a plain directory, not an archive: any file can be inspected or re-hashed without extra tooling. The backup records one SHA256 per file and a SHA256 over the whole manifest, and the restore rejects a missing file, an unexpected extra file, a size change, or a hash change before it touches the target.

`serie.json` records the ordered snapshot chain and `lastKnownGood`. A successful backup points `lastKnownGood` at the new snapshot; a successful restore points it back at the snapshot that was restored. The restore also creates an automatic `pre-restore` snapshot of the target as it was immediately before the swap.

## Creating a restore point

Take a snapshot before context compaction, a session or profile migration, a profile or settings edit, or any operation whose failure would require putting the home directory back.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-backup.ps1 `
  -Label pre-compaction
```

Use a label that names the operation, such as `pre-compaction`, `pre-migration`, or `pre-profile-edit`. Add `-SnapshotId` when a caller needs a deterministic id; otherwise the id is `<UTC timestamp>-<label slug>`. Add `-DryRun` to print the planned snapshot path, file count, byte count, and rotation without writing anything.

Run the backup while DSH is idle. The script copies and re-hashes files as it finds them, so it does not take a database-consistent snapshot of a running process; files being written concurrently can make the backup fail or capture a torn state.

The backup refuses to overwrite an existing snapshot id. It verifies every copied file, writes the manifest atomically, and only then updates `serie.json`; a failed copy removes its own incomplete snapshot directory.

## Restoring

Stop DSH first, then list the available snapshots.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-restore.ps1 -List
```

Without `-SnapshotId`, the restore uses `serie.json`'s `lastKnownGood`. Preview the plan before a destructive restore.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-restore.ps1 `
  -SnapshotId pre-compaction-20261210-091500-000 `
  -Target D:\Projects\Linhome\home -WhatIf
```

Run the restore with `-Force` for unattended use, or omit `-Force` to confirm interactively. `-Target` defaults to the `sourcePath` recorded in the manifest; pass it explicitly for drills and for restoring into a different directory.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-restore.ps1 `
  -SnapshotId pre-compaction-20261210-091500-000 `
  -Target D:\Projects\Linhome\home -Force
```

The restore proceeds in this order: verify the manifest hash and every snapshot file, expand the snapshot into a staging directory on the target's volume, re-hash the staging copy, create the `pre-restore` snapshot of the current target, rename the current target aside, move the staging copy into place, verify every file at the target, and only then delete the previous copy. If verification fails at any point before the swap, the target is untouched. If the post-swap check fails, the previous target is restored. The command exits 0 only after the restored target has passed the full verification.

Exit codes are stable for automation: `0` success, `1` runtime or storage failure, `2` invalid input or unsafe path, `3` verification failure, `4` refused by a safety rule such as an existing snapshot id or an unknown snapshot.

These safety rules refuse a restore whose target is a volume root, is inside the snapshot store, contains the snapshot store, is a reparse point, or whose staging directory exists, is inside the target, or is on another volume.

## Rotation

`-Keep N` keeps at most `N` snapshots: the snapshot being created is always kept, every `pre-restore` snapshot is always kept, and `lastKnownGood` is never deleted. Rotation removes only snapshot directories with a valid id under the snapshot store. The default is `0`, which keeps every snapshot.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-backup.ps1 `
  -Label pre-compaction -Keep 10
```

`pre-restore` snapshots are deliberately outside the rotation count and accumulate until removed by hand. Reclaim space by deleting a named snapshot directory after confirming its id with `-List`; do not delete `serie.json` or `lastKnownGood`.

## Pre-compaction guard

Linhome creates a verified restore point before every **manual** context compaction. The `compaction-basic` provider runs the backup script before the compaction transaction writes its first event, so a failed backup aborts the attempt: no `compaction/*` event is appended, the session history is unchanged, and the command, tool, or panel request reports the failure.

The guard covers every manual entry point: `/compact`, the `compact_now` and `compact_checkpoint` tools, and the Compaction panel's compact and checkpoint actions. Automatic pressure and context-overflow compaction is a safety net rather than a manual request, so it does not take a snapshot. Keep automatic compaction off (the shipped presets do) and treat a manual checkpoint as the quality path.

The guard is configured on the `compaction-basic` row inside the agent preset:

```yaml
- id: compaction-basic
  name: '@deepseek-ai/dsh-compaction-basic'
  config:
    restorePoint:
      enabled: true
      keep: 5
```

The shipped presets that mount `compaction-basic` enable it on Windows only (`enabled: !!js process.platform === 'win32'`) and keep five snapshots. Omitted fields default to `label: pre-compaction`, `keep: 0` (every snapshot kept), `timeoutMs: 300000`, and `powershell.exe`. The script is discovered as `tools\linhome-backup.ps1` next to the installation; `snapshotsDir` defaults to `<installation>\snapshots\linhome-recovery`, and `sourceHome` defaults to the live Harness home (`$DSH_HOME`, then `~/.dsh`). Set `backupScript`, `snapshotsDir`, or `sourceHome` explicitly when the installation layout differs, for example in a packaged desktop build. A packaged build must ship `tools\linhome-backup.ps1` inside the installation and point `snapshotsDir` at a writable directory; a missing script or a store the process cannot write aborts manual compaction by design.

`/compact` runs while the agent is idle, but the tools and the panel are invoked from a live turn; the guard still runs the script before the transaction, and the script's own consistency limits apply (see [Threat model](#threat-model)). One guard process serializes its own backups; it is not a cross-process lock.

To disable the guard in an emergency, set `LINHOME_DISABLE_RESTORE_POINT=1` in the environment of the DSH host process and restart it. The guard logs that it is disabled, and manual compaction proceeds without a snapshot. For a permanent change, set `restorePoint.enabled: false` on the `compaction-basic` row in the active preset (the shipped preset or the profile's pinned copy); on a platform without `powershell.exe`, leave it disabled or point `powershell` at a compatible executable. Disabling the guard does not disable compaction itself.

To verify the guard, trigger one manual compaction, then list the snapshot store and confirm a `pre-compaction` snapshot with the expected source path:

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\linhome-restore.ps1 -List
```

`packages/compaction/compaction-basic/tests/restore-point.spec.ts` covers the guard: a failing backup aborts `/compact` and a direct `compactRegion` request without appending a compaction event, while automatic policy stays outside the guard.

## Threat model

Covered failures:

- Accidental deletion, overwrite, or truncation of files under the source home, including session files, settings, and profiles.
- A migration or profile edit that is recognized as wrong after the fact.
- Side effects of context compaction or other tooling limited to files under the home.
- A snapshot whose files or manifest were corrupted after creation: the manifest hash and per-file hashes detect the change before staging.
- A restore that fails partway: the target is either untouched or automatically rolled back to the previous copy.
- A failed backup: the incomplete snapshot is removed and `serie.json` is not advanced, so `lastKnownGood` never names a partial copy.

Not covered:

- Disk or volume failure, filesystem corruption, and malware or ransomware with write access to the snapshot store. Snapshots share the source volume by default and are plaintext, so keep an offline or off-volume copy of anything irreplaceable.
- A live-writer-consistent view of a running DSH process. SQLite WAL state, in-flight session writes, and in-memory state are outside the filesystem snapshot; stop DSH before a risky operation or before a restore.
- DPAPI and credential portability. The scripts never call DPAPI and copy bytes verbatim; encrypted credentials in a profile are only meaningful to the same Windows user and machine, and may be unreadable after a restore on another account or host.
- Files outside the source home, including model weights, dependency caches, and anything in `node_modules` or another directory the source path does not contain.
- Reparse points, junctions, and symbolic links. They are skipped and recorded in the manifest; the restore does not recreate them.
- NTFS access-control lists, alternate data streams, creation times, hard links, and sparse or compressed attributes. Only file content and the last-write time are captured and verified.
- Locked files. A file that cannot be read aborts the backup rather than producing a partial snapshot; close applications that hold handles open.
- Disk space exhaustion. A restore needs room for the staged copy and the `pre-restore` snapshot in addition to the target; a backup needs room for a full second copy of the home.
- Secret protection. A snapshot is a plaintext copy of session history, attachments, and any credentials stored in the home. Restrict the snapshot directory's ACL, keep it off shared storage, and rely on the default gitignore rather than committing it.
- An attacker who can rewrite both the snapshot data and its manifest and hash files. Hashes detect accidental corruption and accidental tampering; they are not signatures and do not authenticate the snapshot's origin.
- Automatic recovery of the running application. The tooling is filesystem-level; DSH must be restarted after a restore.
- Concurrent backups and restores against the same store. There is no cross-process lock, so run one at a time.
- Non-Windows hosts. The scripts target Windows PowerShell 5.1 and Windows path and rename semantics.

## Testing the restore

Run the self-contained test suite from the repository root. It creates a throwaway home under the OS temp directory, never reads or writes `%USERPROFILE%\.dsh`, and removes its tree on exit.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File tools\tests\Test-LinhomeRecovery.ps1
```

The suite covers a nested home with a fake session file, a hidden file, a Unicode path, an empty directory, and a zero-byte file; backup manifest and hash completeness; overwrite refusal; `-DryRun`; generated ids and `$env:DSH_HOME`; corruption and deletion followed by restore; the automatic `pre-restore` snapshot; tampered file and manifest refusal; `-WhatIf`; `-List`; unknown snapshot refusal; `-Keep` rotation; missing source; and unsafe targets. A passing run ends with `Checks: 88; failures: 0` and `ALL RECOVERY TESTS PASSED`, and exits 0.

For a manual drill, use a disposable copy of the home rather than the live one: create a directory with a few nested files, run a backup with a test label and snapshot id, modify and delete files, restore with `-WhatIf`, then restore with `-Force`, and compare hashes with `Get-FileHash`. Confirm the `pre-restore` snapshot appears in `-List` before deleting the temporary tree.
