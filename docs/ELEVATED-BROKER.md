# Elevated broker

The elevated broker is a small, fixed-operation helper that lets the normal Linhome user perform a narrow allowlist of privileged actions without a UAC prompt for every action. It is deliberately not a general administrator shell: it accepts one JSON job on a named pipe, checks the job against an administrator-owned policy, and runs exactly one built-in implementation for the requested operation.

The implementation is the `tools/elevated/` directory: `Start-Broker.ps1` (the SYSTEM host), `BrokerCommon.ps1` (shared policy, validation, audit and pipe code), `Invoke-Elevated.ps1` (the normal-user client), `Install-Broker.ps1` (the administrator installer) and `Test-Broker.ps1` (the unprivileged test suite). This page is the threat model, the allowlist contract, the install and audit procedure, and the residual-risk statement.

## Why not a general admin shell

A general shell under a privileged broker turns any same-user code into SYSTEM, which is a complete local privilege escalation: the broker would be an always-running, always-available sudo. The allowlist removes the free-form parts of the problem. There is no command string, no script path, no wildcard and no arbitrary argument that reaches an interpreter or a command line: every operation is a PowerShell function that builds its own fixed command line or calls a fixed cmdlet, and every target comes from an administrator-owned policy file rather than from the request.

The broker is still a privilege boundary that a normal-user process can invoke. Its value is that the reachable vocabulary is small, auditable and policy-gated, not that same-user malware is stopped. [Residual risks](#residual-risks) states that limit plainly.

## Architecture

```
normal user (PowerShell)
  Invoke-Elevated.ps1
    |  build JSON job (operation + arguments + client SID/PID)
    |  verify pipe owner is SYSTEM                 <-- anti pipe-squatting check
    v
\\.\pipe\LinhomeElevated  (DACL: SYSTEM + allowedCaller SIDs only)
    v
Start-Broker.ps1  running as NT AUTHORITY\SYSTEM from the LinhomeElevatedBroker scheduled task
    |  measure connecting PID -> process token SID
    |  validate job against policy.json (strict allowlist)
    |  append audit.jsonl
    v
BrokerCommon.ps1 fixed implementation (Format-Volume / VeraCrypt / powercfg / Restart-Service / audit tail)
    v
one JSON response back on the same pipe
```

The host is a SYSTEM scheduled task at startup instead of a Windows service on purpose: the stub has no compiled service binary, no service control handler and no service install step, and the task can be replaced or removed with `Register-ScheduledTask`/`Unregister-ScheduledTask`. The tradeoff is that it is a long-running `powershell.exe -File` process rather than a signed service image; the policy and install-directory ACL checks below are what keep the code path administrator-only.

## Threat model

Assets in scope:

- SYSTEM privilege on the machine (the broker's own token).
- The VeraCrypt password supplied by the user for a mount request, and the data of the mounted volume.
- Integrity of the administrator-owned policy and broker code.
- The audit log as evidence of who requested what.
- The content of any volume named in the `FormatVolume` policy.

Actors:

- The normal user (Dima/Linhome): allowed to call the allowlisted operations.
- Same-user malware running with the normal user's rights: outside the broker's defense boundary, but constrained to the allowlist if it does call the broker.
- Another local non-administrator user: blocked by the pipe DACL and by the measured caller-SID check.
- An administrator: can always edit the policy, replace the task and stop the broker; the broker does not attempt to defend against administrators.
- A process that squats the pipe name before the broker starts: addressed by the client's pipe-owner check; see [Residual risks](#residual-risks).

Trust boundary: the pipe is the boundary. Everything on the user side of it is untrusted input; everything on the broker side of it is fixed code plus the administrator-owned policy. The broker re-measures the caller instead of trusting the SID/PID in the JSON body, and it refuses to execute when it cannot prove a caller identity or cannot write the audit record.

## Allowlist

The operation set is closed. `BrokerCommon.ps1` holds the canonical names and the argument key sets; any other name is rejected before an implementation can run.

| Operation | Arguments | Policy gate | Confirmation | Implementation |
|---|---|---|---|---|
| `FormatVolume` | `letter`, `fileSystem`, `label` (optional), `confirm` | `formatVolume.allowedLetters`, `formatVolume.allowedFileSystems`; volume must exist, be fixed (3) or removable (2), and not be the system/boot volume | `confirm` must be exactly `FORMAT <letter>:` (for example `FORMAT E:`); a missing or different value is a distinct denial | `Format-Volume -DriveLetter <letter> -FileSystem <fs>` with the system-volume check repeated immediately before the call |
| `MountVeraCrypt` | `slot`, `password` (or the slot's policy keyfile) | `veraCrypt.slots.<id>` fixes container, drive letter, optional keyfile; `veraCrypt.exePath` must exist | the slot id must be in policy; the password never appears in audited fields | fixed `VeraCrypt.exe /volume <container> /letter <letter> /quit /silent`, then wait for the drive letter |
| `DismountVeraCrypt` | `slot` | `veraCrypt.slots.<id>` fixes the drive letter | slot must be in policy | fixed `VeraCrypt.exe /dismount <letter> /quit /silent` |
| `SetPowerSetting` | `setting` in `sleep-ac`, `sleep-dc`, `lid-ac`, `lid-dc`; `value` (minutes for sleep, `sleep`/`do-nothing` for lid) | `power.allowedSettings`, `power.sleepMinutesMin/Max`, `power.lidActions` | setting and range must be in policy | fixed `powercfg.exe` argument arrays built from the setting enum and validated integers |
| `RestartService` | `name` | `services.allowedNames` (exact, case-insensitive match to the canonical policy entry) | name must match the policy entry, not a wildcard or prefix | `Get-Service` then `Restart-Service -Force`, then wait for `Running` |
| `ReadAudit` | `tail` (optional, 1..maxAuditTail) | policy limits | none | read the last `tail` JSON lines of `audit.jsonl` through the same broker |

The broker accepts no arbitrary command, no script path, no URL, no environment variable, no wildcard and no shell metacharacter. Operation names are matched case-sensitively against the canonical list. Argument names are an exact per-operation set; unknown keys are rejected rather than ignored, so a client cannot smuggle an unused field into a later version.

## Protocol

One request line and one response line per pipe connection, UTF-8, JSON object, maximum job size from `limits.maxJobBytes` (default 64 KiB). The server reads with a timeout (`limits.readTimeoutSeconds`, default 10 s), and a client that connects but sends nothing receives a `request-timeout` response and an audit line.

Request:

```json
{"protocol":1,"id":"3f6f0b3e-3f5a-4f5f-9a4e-1f0d5c0f7b11","operation":"ReadAudit","arguments":{"tail":20},"client":{"sid":"S-1-5-21-...-1001","pid":12345,"user":"shepe","machine":"DMSHL6","requestedAtUtc":"2026-12-12T00:00:00.0000000Z"}}
```

Response:

```json
{"protocol":1,"id":"3f6f0b3e-3f5a-4f5f-9a4e-1f0d5c0f7b11","ok":true,"operation":"ReadAudit","code":"ok","error":"","data":{"path":"C:\\ProgramData\\Linhome\\elevated\\audit.jsonl","requestedTail":20,"returned":3,"lines":["..."]},"auditId":"...","broker":{"pid":4242,"version":"1.0.0","startedAtUtc":"..."}}
```

Error codes are stable and are what the client exit codes map from:

| Code | Meaning | Client exit |
|---|---|---|
| `ok` | operation executed | 0 |
| `protocol-malformed`, `protocol-too-large` | the request line is not a JSON object or is oversized | 1 |
| `denied-invalid-job` | protocol/id/client/arguments envelope is invalid | 4 |
| `denied-unknown-operation` | operation not in the allowlist (including case variants and injection strings) | 4 |
| `denied-invalid-arguments` | argument name/type/format/range policy violated | 4 |
| `denied-confirm-required`, `denied-confirm-mismatch` | `FormatVolume` confirmation token missing or wrong | 4 |
| `denied-volume-not-allowed`, `denied-volume-unavailable`, `denied-system-volume` | volume not in policy, not present, or system/boot | 4 |
| `denied-slot-not-allowed`, `denied-filesystem-not-allowed`, `denied-service-not-allowed`, `denied-setting-not-allowed` | target not in the policy allowlist | 4 |
| `caller-mismatch`, `caller-not-allowed`, `caller-unverifiable` | pipe client identity does not match the job, the policy, or could not be measured | 3/4 |
| `audit-unavailable` | the audit record could not be written; the operation was not executed | 1 |
| `execution-failed` | an allowed operation attempted and failed | 5 |
| `internal-error` | unexpected broker failure | 1 |

## Files and installed layout

Source files in the repository:

| File | Role |
|---|---|
| [`../tools/elevated/BrokerCommon.ps1`](../tools/elevated/BrokerCommon.ps1) | Policy reader, JSON and job validator, audit writer, fixed implementations, native pipe/process helpers |
| [`../tools/elevated/Start-Broker.ps1`](../tools/elevated/Start-Broker.ps1) | SYSTEM host: ACL checks, pipe DACL, caller measurement, one job per connection |
| [`../tools/elevated/Invoke-Elevated.ps1`](../tools/elevated/Invoke-Elevated.ps1) | Normal-user client: local shape validation, pipe-owner check, dry run, result printing |
| [`../tools/elevated/Install-Broker.ps1`](../tools/elevated/Install-Broker.ps1) | Administrator installer/uninstaller: ACLs, code copy, policy, scheduled task |
| [`../tools/elevated/Test-Broker.ps1`](../tools/elevated/Test-Broker.ps1) | Unprivileged suite: policy/validator/audit units, real named-pipe host, installer plans and refusals |

Installed layout, created by the installer and readable/writable only by SYSTEM and Administrators (inheritance removed):

```
C:\ProgramData\Linhome\elevated\
  policy.json        administrator-owned allowlist and caller SIDs
  audit.jsonl        append-only JSON lines written by the broker
  BrokerCommon.ps1   copied from tools\elevated
  Start-Broker.ps1   copied from tools\elevated
```

The client stays in the repository checkout because the installed directory is intentionally unreadable to the normal user: the client only needs the pipe, not the policy. Updating the broker means re-running the installer from the updated checkout, which refreshes both copied scripts and keeps the existing policy unless `-ResetPolicy` is passed.

## Policy file

`policy.json` is the whole allowlist. The broker refuses to start when the file is missing, invalid, has an unknown top-level field, or contains a broad caller group (`Everyone`, `Users`, `Authenticated Users`, `Guests`, ...). A representative file:

```json
{
  "schemaVersion": 1,
  "pipeName": "LinhomeElevated",
  "auditPath": "C:\\ProgramData\\Linhome\\elevated\\audit.jsonl",
  "allowedCallers": ["S-1-5-21-...-1001"],
  "limits": { "maxJobBytes": 65536, "readTimeoutSeconds": 10, "maxAuditTail": 500 },
  "enforceAcl": true,
  "formatVolume": { "allowedLetters": ["E", "F"], "allowedFileSystems": ["NTFS", "exFAT"] },
  "veraCrypt": {
    "exePath": "C:\\Program Files\\VeraCrypt\\VeraCrypt.exe",
    "slots": { "vault": { "container": "D:\\vaults\\vault.hc", "letter": "V" } }
  },
  "power": {
    "allowedSettings": ["sleep-ac", "sleep-dc", "lid-ac", "lid-dc"],
    "sleepMinutesMin": 1, "sleepMinutesMax": 180,
    "lidActions": ["sleep", "do-nothing"]
  },
  "services": { "allowedNames": ["Spooler"] }
}
```

`enforceAcl: true` makes the broker verify at startup that the policy file, its directory and every installed `.ps1` are owned by SYSTEM/Administrators and grant write access only to trusted identities. If any check fails the broker exits with code 3 instead of serving as SYSTEM. The installer writes `enforceAcl: true`; the test suite uses a throwaway policy with `enforceAcl: false` and the test-only `-DevelopmentMode` host flag.

VeraCrypt slots fix the container path, drive letter and optional keyfile. A mount request supplies only the slot id and (unless the slot has a keyfile) the password; the client sends the password over the local pipe, the broker passes it to `VeraCrypt.exe` as a fixed argument and never writes it to the audit log.

## Install

Install once from an **elevated** PowerShell. The default `-AllowedUser` is the account running the elevated installer, which is the normal user's SID when elevation is a UAC consent of the same account; pass `-AllowedUser` explicitly when installing from a separate administrator account.

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File D:\Projects\Linhome\tools\elevated\Install-Broker.ps1
```

To pre-set a first policy in the same step (choose only what you actually need):

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File D:\Projects\Linhome\tools\elevated\Install-Broker.ps1 `
  -AllowedUser 'DMSHL6\shepe' `
  -AllowedService 'Spooler' `
  -FormatLetter 'E','F' `
  -VeraCryptExe 'C:\Program Files\VeraCrypt\VeraCrypt.exe'
```

The installer prints each step before doing it, requires administrator rights for the real install, and is idempotent: re-running re-applies the protected ACL, refreshes the copied broker code, keeps a valid existing policy (backing it up only when `-ResetPolicy` is used) and re-registers the scheduled task with `Register-ScheduledTask -Force`. It refuses to continue if the install root would be user-writable or if a post-install ACL verification fails.

It performs these steps: create `C:\ProgramData\Linhome\elevated` and set a protected administrators-only ACL; copy `Start-Broker.ps1` and `BrokerCommon.ps1` there; write `policy.json` with `enforceAcl: true` and the resolved caller SIDs (temporary file is validated before it replaces a live policy); register `LinhomeElevatedBroker` as `NT AUTHORITY\SYSTEM`, at startup, run level highest, no execution time limit, restart-on-failure; start the task and wait for `\\.\pipe\LinhomeElevated`; print the task state and last result.

`-DryRun`/`-WhatIf` prints the plan (including the generated policy JSON on a `POLICY_JSON ` line) and changes nothing; it works without administrator rights. This is also what the unprivileged test suite exercises.

After install, verify from the normal user session:

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File D:\Projects\Linhome\tools\elevated\Invoke-Elevated.ps1 -Operation ReadAudit -Arguments @{ tail = 20 }
powershell.exe -NoProfile -ExecutionPolicy Bypass -File D:\Projects\Linhome\tools\elevated\Invoke-Elevated.ps1 -Operation FormatVolume -Arguments @{ letter = 'E'; fileSystem = 'exFAT'; confirm = 'FORMAT E:' } -DryRun
powershell.exe -NoProfile -ExecutionPolicy Bypass -File D:\Projects\Linhome\tools\elevated\Invoke-Elevated.ps1 -Operation FormatVolume -Arguments @{ letter = 'C'; fileSystem = 'NTFS'; confirm = 'FORMAT C:' }
```

The first command must print the audit tail; the second must print the redacted job and `Local shape validation: PASS` without formatting anything; the third must be denied with `denied-volume-not-allowed` (or `denied-system-volume` if the policy were misconfigured to allow the system letter) and leave the system volume untouched.

## Uninstall

From an elevated PowerShell:

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File D:\Projects\Linhome\tools\elevated\Install-Broker.ps1 -Uninstall
```

Uninstall stops the task and any matching broker process, unregisters `LinhomeElevatedBroker`, removes the copied scripts and the policy, and deletes the directory when it becomes empty. The audit log is preserved by default; `-PurgeAudit` deletes it. `-Uninstall -DryRun` prints the plan without changing anything.

## Client usage

```powershell
# Execute an allowlisted operation. Exit 0 means the broker executed it.
.\tools\elevated\Invoke-Elevated.ps1 -Operation ReadAudit -Arguments @{ tail = 50 }
.\tools\elevated\Invoke-Elevated.ps1 -Operation RestartService -Arguments @{ name = 'Spooler' }
.\tools\elevated\Invoke-Elevated.ps1 -Operation SetPowerSetting -Arguments @{ setting = 'sleep-ac'; value = 30 }
.\tools\elevated\Invoke-Elevated.ps1 -Operation SetPowerSetting -Arguments @{ setting = 'lid-ac'; value = 'do-nothing' }

# Plan only; never contacts the broker and never runs anything.
.\tools\elevated\Invoke-Elevated.ps1 -Operation FormatVolume -Arguments @{ letter = 'E'; fileSystem = 'exFAT'; confirm = 'FORMAT E:' } -DryRun

# VeraCrypt: pass the password as a SecureString, not on the command line.
$pw = Read-Host -AsSecureString 'VeraCrypt password'
.\tools\elevated\Invoke-Elevated.ps1 -Operation MountVeraCrypt -Arguments @{ slot = 'vault' } -VeraCryptPassword $pw
.\tools\elevated\Invoke-Elevated.ps1 -Operation DismountVeraCrypt -Arguments @{ slot = 'vault' }
```

The client first runs the same shape validator as the broker without the policy (so wildcards, unknown arguments, bad key names and wrong confirm tokens fail before any pipe call), then connects with a short connect deadline, verifies the pipe object owner is `SYSTEM`, sends exactly one job and prints either the audit lines (`ReadAudit`) or the result fields. `-Json` prints the raw response. It never starts an elevated process and never falls back to UAC; when the broker is unavailable it exits 3 with the installer command.

Client exit codes: `0` success, `1` runtime/protocol failure, `2` usage error, `3` broker unavailable or server identity mismatch, `4` denied by the broker allowlist, `5` the allowed operation failed.

## Audit

Every request writes append-only JSON lines to `audit.jsonl` before any side effect. An allowed operation writes an `allowed` line before execution and a `result` line after it; `ReadAudit` reads the same file. If the pre-execution audit write fails, the operation does not run and the client receives `audit-unavailable`.

Each line carries `schema`, `tsUtc`, `auditId`, `requestId`, `operation`, `decision` (`info`/`allowed`/`denied`/`result`/`error`), `code`, `callerSid`, `callerUser`, `callerPid`, `params`, `result`, `detail`, `durationMs` and `brokerPid`. The `params` preview is JSON truncated to 240 characters and redacts keys named `password`, `passphrase`, `secret`, `token`, `keyfile` and `key`; the VeraCrypt password therefore never appears in the audit log.

The audit log is not a tamper-proof system log: it is an append-only JSON file in the administrator-only directory. A SYSTEM-level compromise can edit or delete it, and the broker can be stopped by an administrator at any time. Treat it as evidence and troubleshooting data, not as a legal audit trail.

## Testing

Run the unprivileged suite from the repository (no administrator rights, no changes to the installed broker or the live DSH profile):

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File D:\Projects\Linhome\tools\elevated\Test-Broker.ps1
```

It creates a unique temporary tree, starts a real `Start-Broker.ps1` host as the current user in `-DevelopmentMode`, drives it over the real named pipe with raw JSON and with the real client, and removes the tree afterwards. It checks:

- policy reader acceptance and every rejection class (schema version, caller list, broad group SID, paths, limits, unknown fields, malformed JSON);
- the ACL self-check refusal for a policy file with an explicit Everyone write ACE;
- every operation's allow/deny paths, including wildcards, injection strings, case-variant and unknown operations, unknown argument keys, system/network/missing volumes, confirm-token checks, range checks and callers not in policy;
- malformed JSON, oversized jobs, duplicate JSON keys, caller SID/PID mismatch and missing client identity;
- audit append, JSON shape, tail read, and password redaction;
- real pipe responses, audit growth, request timeouts, the client's non-SYSTEM pipe-owner refusal, dry-run behavior, exit codes 0/2/3/4 and the broker-absent message;
- installer dry-run plan and generated policy, refusal without elevation before any change, and uninstall dry-run/refusal;
- static checks: Windows PowerShell 5.1 parsing, ASCII sources, a closed six-operation allowlist, no `Invoke-Expression` in the privileged code, and Windows argument quoting.

`-SkipPipeTests` runs only the offline validator/audit/installer-plan cases. The suite's skipped case is listed at the end of its output.

What the unprivileged suite cannot verify, and must be confirmed once on the real machine after install: applying the protected ACL, registering and starting the SYSTEM scheduled task, a TRUE cross-user pipe-DACL denial (requires a second user token), the SYSTEM caller-measurement path, actual `FormatVolume` (do not test it on a real volume), `RestartService`, `SetPowerSetting`, and VeraCrypt mounting. The e2e policy intentionally names only nonexistent volume letters, so a validator bug cannot turn a test into a real format.

## Residual risks

1. **Same-user malware is inside the trust boundary.** Any process running as the allowed user can call the broker, pass the caller-SID check and invoke any allowed operation. The allowlist limits the damage to those operations; it does not stop malware that already has the user's rights.
2. **VeraCrypt passwords transit and may be visible.** The password crosses the local pipe (ACL-protected) and is passed to `VeraCrypt.exe` as a command-line argument, so it can be observed by a same-user process that can read command lines or by an administrator. Prefer keyfile-only slots where possible; the broker never writes the password to the audit log or policy.
3. **Pipe squatting is mitigated, not eliminated.** The client requires the pipe object owner to be `SYSTEM`, so a normal-user process that creates the pipe first is refused. A same-user attacker can still apply denial of service (create the pipe first, or hold the single connection) and an administrator can replace everything. The client `-AllowNonSystemServer` switch exists for the test host and must not be used with an installed broker.
4. **The real boundary is the policy and install-directory ACL.** If the policy or the copied scripts become user-writable, a normal user could redirect the SYSTEM broker. The broker therefore refuses to start when `enforceAcl` fails and the installer re-applies the ACL on every run.
5. **Allowed operations are still destructive in their own scope.** `FormatVolume` destroys the data of the selected volume, `RestartService` may interrupt dependent services and `SetPowerSetting` changes the active power scheme globally. The confirm token is an anti-mistake check, not an authorization check: the policy is the authorization, and any process with the caller's identity can produce the confirm phrase.
6. **No rate limiting.** The broker handles one connection at a time and has no request quota; the allowed user can serialize operations or keep the broker busy. This is availability noise for a single-user machine, not privilege escalation.
7. **VeraCrypt under SYSTEM is unvalidated.** The host runs in session 0 with no interactive desktop. The implementation uses `/silent`, but whether the mounted drive letter appears in the user's explorer session depends on VeraCrypt's driver and the machine's configuration; verify the first mount manually. If it does not appear, the next step is a per-session helper rather than broadening the broker.
8. **JSON duplicate keys are last-wins.** Windows PowerShell 5.1 ignores earlier duplicate keys when parsing JSON. This cannot bypass the allowlist (the surviving value is validated), but it is a protocol wart, not a supported feature.
9. **Administrators are exempt by design.** Anyone who can run elevated code can edit the policy, replace the task or stop the broker. The broker reduces accidental and same-user risk; it does not defend the machine from its administrators.

## Non-goals

The broker is not remote administration, not a task scheduler, not a file copy service, not a package manager and not an interactive shell. It does not accept scripts, command lines, URLs, environment variables, external process paths outside the policy, or new operation names without a code change to `BrokerCommon.ps1`, a review of this page and a deliberate administrator re-install.
