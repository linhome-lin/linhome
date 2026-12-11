# Three rooms

English | [中文](THREE-ROOMS.zh.md)

The three rooms are three separate spaces with three separate entrances: **home** is the line, **clinic** is where the line is repaired, and **workshop** is where experiments are allowed to go wrong. Each room owns an isolated DeepSeek Harness home, profile directory, agents root, workspace, loopback port, and PID file, and the tooling under `tools/rooms/` creates and operates them without changing the application. [Recovery and rollback](RECOVERY.md) owns the snapshot format and restore verifier; this page owns the spaces those tools run in. The scripts are Windows PowerShell 5.1 and use built-in cmdlets only.

The rooms exist because one home cannot be two things at once: the place that holds the journal and memory, the place that repairs it, and the place where unproven changes run. Keeping them apart means a broken experiment is deleted instead of repaired, a repair can read everything but write only through an explicit path, and the line's home is never the workshop.

## Layout

A room base is a directory; all rooms are siblings under `<base>\rooms`. The default base is the checkout itself, so the generated lives under `rooms/` beside `tools/` and are ignored by Git; `-Root` selects another base, which is useful for a portable drive or a dedicated data disk.

```text
<base>\
  rooms\
    home\
      home\                 DSH_HOME: sessions, profiles, journal, memory
      anchors\              durable identity and state notes (home room only)
      work\                 session workspace
      agents\               empty DSH_AGENTS_HOME for this room
      run\                  server.log, room.log, room.pid.json, start.lock
      room.json             validated room marker: room, paths, port, policy
    clinic\
      home\                 isolated DSH_HOME; never a copy of the live home
      work\                 repair workspace; holds the snapshot store
      work\snapshots\       explicit-path snapshot store used by Repair-Home.ps1
      agents\  run\  room.json
    workshop\
      home\                 disposable DSH_HOME; no journal, anchors, or credentials
      work\                 lab workspace; put bench homes and results here
      agents\  run\  room.json
```

The marker is the contract every other script validates before it touches a room: the recorded room, base, room root, home, workspace, agents root, profile, port, and permission mode must match the layout, otherwise the command refuses with exit code 3. A moved or hand-copied room directory is therefore refused rather than started.

## The three rooms

| Room | Who lives there | Permission mode | Reset policy |
| --- | --- | --- | --- |
| `home` | The line: journal, profile, memory, anchors | `danger-full-access` | Never reset by this tooling |
| `clinic` | The recovery chat and explicit-path repair tools | `workspace-write` | Discardable only after a repair is finished |
| `workshop` | Model bench runs, test homes, experiments | `workspace-write` | Wipe and recreate at any time |

### home

The home room is the line: it holds the journal and memory of the Harness home, the web profile, and a short `anchors\` directory for the statements that must survive a context reset, a compaction, or a model change. `New-Room.ps1 -Room home` seeds `home\AGENTS.md` with the portable constitution, an anchors template, and a journal README; everything else in the room is written by the running home itself.

The home room refuses to live under a room: `-Root` may not be a room, may not lie inside a room, and may not have the shape `<base>\rooms\<room>`. It also refuses the live Harness home as a base. New rooms are created empty; the tooling never copies `%USERPROFILE%\.dsh` into any room, so moving a line into a home room is a deliberate backup-and-restore operation, not a side effect.

The home room is the only room that runs with `danger-full-access`, because it is the line's ordinary environment on the person's machine. The clinic and workshop are the confined spaces; do not move their work into the home room to gain access.

### clinic

The clinic room is the recovery/repair entrance: start it, choose the recovery preset, and it can read the profile patches, launcher logs, session files, and snapshot manifests of a home. `Start-Room.ps1 -Room clinic` adds the one-boot overlay `tools/portable/recovery.patch.yml` to the server command, so new tasks default to the recovery preset described in [Recovery chat](RECOVERY-CHAT.md). If the overlay has no effect because a saved default outranks it, choose the preset in the picker.

The clinic's own `DSH_HOME` is the clinic room home; it never receives a copy of a live home. Its tool sandbox runs with `workspace-write`, and the workspace root is this room's `work\` directory, so a program the chat starts can read broadly but can write only inside that workspace. The chat can therefore run diagnostics and take a backup into `<clinic>\work\snapshots`, while a restore into another home is not something the chat performs silently: the chat diagnoses, prepares the exact command, and the person runs `Repair-Home.ps1` from a terminal outside the sandbox with the target home stopped.

[Repair-Home.ps1](../tools/rooms/Repair-Home.ps1) is the only write path the clinic tooling offers: `-Home` and `-SnapshotsDir` are always explicit arguments with no ambient default, a backup refuses while the target's room server is running, and a restore requires `-HomeStopped` plus a named snapshot. The restore itself is the verified swap from [Recovery and rollback](RECOVERY.md): it stages a complete copy, snapshots the current target as `pre-restore`, swaps, verifies every file, and rolls back its own swap if verification fails.

### workshop

The workshop room is disposable: its home carries no journal, no anchors, no home instructions, and no credentials copied from anywhere else. The model bench and its test homes belong here, with room-local paths: `New-TestHome.ps1 -Root <workshop>\work\bench-homes` and `Invoke-ModelProbes.ps1 -ResultsDir <workshop>\work\bench-results`. Bench output stays inside the lab and is deleted with it.

`Start-Room.ps1 -Room workshop` sanitizes the inherited environment for this room: every `DSH_*` and `LINHOME_*` variable is dropped, including the live session id and live profile directory, and credential-shaped variables such as API keys, tokens, secrets, and passwords are dropped without printing their values. To hand the workshop an explicit test key, name it with `-AllowEnv`; the value still comes from the launching process, never from the live credentials store, and a value passed this way is never written to the room by the room tooling.

The workshop is not a security boundary against the same Windows user: a hostile lab process can still read what the user can read. The guarantees are narrower and real: no live data is copied into the room, no live credential is inherited by default, and a room that becomes wrong is deleted and recreated rather than repaired.

## Isolation and threat model

Covered:

- Every room has its own `DSH_HOME`, profile directory, agents root, workspace, port, and PID file; the three rooms of one base have distinct homes and ports.
- `Start-Room.ps1` never inherits `DSH_*` or `LINHOME_*` from the launching shell, so a live desktop session's home, profile directory, session id, and URLs cannot leak into a room.
- The workshop room drops credential-shaped environment variables by default; the clinic keeps model access through its own room home or an explicitly named variable.
- No room copies the live Harness home, the live shared agents root, sessions, journal, anchors, or the credentials file; `New-Room.ps1` refuses a base that equals or lies inside a live home.
- The home room refuses to be created inside another room, and no room can be created inside another room.
- Room markers are validated on every start, stop, reset, and repair, and a marker that names another base, home, profile, port class, or permission mode is refused.
- `Stop-Room.ps1` kills only a process proven by its own PID record: the recorded PID must still exist, its start time must match, its command line must contain the recorded room root marker, and it must not name the live Harness home.
- One room home is served by at most one process: a second start, or a sibling room's record that names the same home, is refused, and the start lock serializes near-simultaneous starts.
- `Reset-Room.ps1` refuses the home room, requires `-Force`, validates the marker and target, refuses a room tree containing a reparse point, and stops the room through its validated PID record before deleting it.
- `Repair-Home.ps1` requires explicit paths, refuses a snapshot store inside the home, refuses a backup or restore while the room server is running, and refuses a restore without `-HomeStopped` or with an unknown snapshot id.
- The default `rooms/` directory is gitignored, so a generated home, log, or snapshot is not committed by accident.

Not covered:

- A person or program with the same Windows account can edit or delete any room directory directly; the tooling is a set of safe defaults, not an operating-system boundary.
- The clinic sandbox confines writes, not reads; a compromised model can read a file the Windows user can read and can say what it saw. Do not point the clinic at data it should not read.
- Model access is not provided: the home and clinic rooms need a reachable provider and a valid key in the room home or the environment before their chats are useful.
- Snapshots are plaintext copies of the home, and a clinic backup copies whatever the target holds, including credentials. Keep the snapshot store private and off shared storage.
- Running non-room DSH instances is not detected. The one-live-instance check covers room PID records; a separately launched desktop or portable DSH process against the same home is outside these scripts.
- A restore is filesystem-level. The target home must be restarted afterwards; the running server is never repaired in place, and the restore tooling cannot restart it.
- System-level failures, disk corruption, and deliberate tampering with both data and hashes are outside the model; the snapshot verifier detects accidental corruption and accidental tampering, not an authenticated attacker.
- Non-Windows hosts are not supported by these scripts; the PowerShell tooling targets Windows PowerShell 5.1 and Windows path and rename semantics.

## Repairing the home from the clinic

The repair order is fixed: back up, stop, restore, verify. Read [Recovery and rollback](RECOVERY.md) for the snapshot format and the restore verifier's safety rules before doing this on real data.

1. Start the clinic room on its own home: `Start-Room.ps1 -Room clinic`. Open the printed token URL and choose the recovery preset for the task.
2. Diagnose the target home without writing it: `Repair-Home.ps1 -Home <home-to-repair> -SnapshotsDir <clinic>\work\snapshots -Diagnose`. It reports counts, top-level entries, presence of profiles/sessions/credentials, the room and running state, and writes nothing.
3. Take a backup while the target is idle: the same command with `-Backup -Label pre-repair`. The target's contents are copied and hashed; the target is not modified.
4. Stop the target home. For a room-managed home that is `Stop-Room.ps1 -Room home`; for the live desktop home, quit the application. Confirm the port is closed and no server process remains before continuing.
5. Preview the restore with `-List`, then run the restore with the explicit snapshot id and `-HomeStopped`. The wrapper re-checks that the room server is not running, the restore script verifies the snapshot, stages a complete copy, creates the `pre-restore` snapshot of the current target, swaps, and verifies every file before exiting 0.
6. Verify the result with `-Diagnose` again, restart the home, and open a fresh task in it. The restored files are on disk at that point, but nothing that was already running has been repaired in memory.

## Why the workshop is disposable

Nothing in the workshop is worth keeping: it has no journal, no anchors, no home instructions, and no copied credentials, and its DSH home is created empty. Bench test homes, provider experiments, and throwaway plugins live under its `work\` directory, so a failed experiment cannot corrupt the line or the repair store.

When something goes wrong, delete the room and make a new one with `Reset-Room.ps1 -Room workshop -Force`. The reset stops the room through its validated PID record, deletes the whole tree, and recreates a fresh room; the clinic room uses the same reset only when its own repair artifacts are no longer needed. The home room has no reset: it is repaired, never discarded.

## Relation to the portable launcher

The [portable launcher](../tools/portable/README.md) is a separate entrance with exactly one portable home (`<portable>\home`), one launcher log, and one foreground server lifecycle. It is not a room and rooms do not wrap it; the launcher does not gain a `-Room` parameter in this change, because a portable kit's single home, PID model, and log ownership are deliberately simpler than a room's. Use the launcher to carry a self-contained Linhome directory, and the rooms to separate home, repair, and lab on one machine; if both are wanted on one disk, give each its own base directory and port range.

## Adding a fourth room

Add the room in two places in [RoomCommon.ps1](../tools/rooms/RoomCommon.ps1): append its name to `$script:RoomNames` and add a `$script:RoomDefinitionTable` entry with its port, profile, permission mode, description, and the `ResetAllowed`, `Disposable`, `SeededIdentity`, `RecoveryPatch`, and `SanitizeCredentials` flags. The layout, marker, start, stop, reset, and repair scripts derive everything else from that definition, so they need no per-room branch except optional seed content in `New-Room.ps1`.

```powershell
# In RoomCommon.ps1: the shape of one room definition.
lab = @{
  Name = 'lab'
  Port = 63703
  Profile = 'web'
  PermissionMode = 'workspace-write'
  Description = 'a fourth confined space'
  SeededIdentity = $false
  SeededJournal = $false
  RecoveryPatch = $false
  SanitizeCredentials = $true
  Disposable = $true
  ResetAllowed = $true
}
```

A fourth room must keep the rules every room already follows: it owns a fresh DSH home and never adopts or copies the live home; it uses a port no other room uses; its permission mode is one of the three sandbox modes; and a disposable room must be safe to delete. Extend `Test-Rooms.ps1` with the new room's isolation checks and update this page, its Chinese pair, and the section-keyed pairing record in the same change.

## Commands

| Script | Job | Typical call |
| --- | --- | --- |
| [New-Room.ps1](../tools/rooms/New-Room.ps1) | Create one room home and print its start commands | `New-Room.ps1 -Room clinic` |
| [Start-Room.ps1](../tools/rooms/Start-Room.ps1) | Start one room server on its own home and port | `Start-Room.ps1 -Room home` |
| [Stop-Room.ps1](../tools/rooms/Stop-Room.ps1) | Stop only the process its validated PID record names | `Stop-Room.ps1 -Room workshop` |
| [Reset-Room.ps1](../tools/rooms/Reset-Room.ps1) | Wipe and recreate a disposable room (refuses home) | `Reset-Room.ps1 -Room workshop -Force` |
| [Repair-Home.ps1](../tools/rooms/Repair-Home.ps1) | Explicit-path diagnose, backup, list, and restore | `Repair-Home.ps1 -Home <dir> -SnapshotsDir <store> -List` |
| [Test-Rooms.ps1](../tools/rooms/Test-Rooms.ps1) | Offline isolation and lifecycle test suite | `Test-Rooms.ps1` |

Every script accepts `-Room`, `-Root`, `-DryRun`, and `-Help` where those make sense; `New-Room.ps1` prints the exact start commands for the base it created, including `-Root` when a non-default base was used. Run room scripts from a normal terminal, not from inside a room's tool sandbox, and keep the launching shell's `DSH_HOME` out of the room paths.

## Ports

| Room | Default port | Notes |
| --- | --- | --- |
| `home` | 63700 | The line's web UI |
| `clinic` | 63701 | Recovery chat entrance |
| `workshop` | 63702 | Disposable lab entrance |

Ports are recorded in the marker and can be overridden at creation with `-Port` or per start with `Start-Room.ps1 -Port`; a busy port is refused before anything is started. The server binds `127.0.0.1` only, prints an auth-fence URL, and writes the token URL to `run\server.log`.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Success, or a dry run that would succeed |
| 1 | Runtime or I/O failure, including verification failure |
| 2 | Usage error: invalid argument or path |
| 3 | Refused by a safety rule: isolation, home reset, unmarked room, forged marker or PID record |
| 4 | Prerequisite missing: room not created, Node or CLI absent, port in use |

## Tests

[Test-Rooms.ps1](../tools/rooms/Test-Rooms.ps1) is the offline suite: it redirects `USERPROFILE`, `DSH_HOME`, `DSH_AGENTS_HOME`, and the inherited DSH session variables to a throwaway fake live home inside its own temp tree, so the real `%USERPROFILE%\.dsh` is never read or written. The fake live home carries a sentinel credentials file, session file, and journal; the suite proves no room file contains the live secret and the fake home is byte-identical at the end.

The suite covers the script surface and help output, command-line validation, the full room layout and marker, seeded home/clinic/workshop content, distinct homes and ports, every isolation refusal, the start environment scrub and workshop credential sanitization, the kill-only-own-PID rules, forged-record refusals, double-start refusal, the reset kill switch, the explicit-path repair drill including `-HomeStopped` and the pre-restore snapshot, and a real `dsh web` start and stop on a free port with an auth-fence check. A passing run ends with `Checks: 289; failures: 0; skips: 0` and `ALL ROOM TESTS PASSED`, and exits 0. Pass `-SkipServerStart` to skip the real web start when the checkout is not built, and `-KeepTemps` to inspect the throwaway tree.

## Related

- [Recovery and rollback](RECOVERY.md) owns snapshots, restore, and the `pre-compaction` guard.
- [Recovery chat](RECOVERY-CHAT.md) owns the `recovery` preset the clinic room selects.
- [Model bench](MODEL-BENCH.md) owns the bench commands the workshop room runs inside its workspace.
- [POISON](POISON.md) owns the safe-reading protocol for text that did not come from the home.
