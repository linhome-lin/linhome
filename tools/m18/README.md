# M18 drill harness (home vs worker process boundary)

Offline, temp-directory drills for the M18 home/worker boundary. The design,
trust model, protocol, threat model, evidence and honest limits are in
[docs/M18-WORKER.md](../../docs/M18-WORKER.md); the tool documentation is in
[tools/lin/README.md](../lin/README.md) § M18.

`run-m18-drill.ps1` builds the real `lin.exe` and the mock worker
`linworkermock.exe`, creates a **sentinel fake home** (with `AGENTS.md`, a
memory-store sentinel, `.credentials.yaml`, a session-journal sentinel and a
secret), points `DSH_HOME` at it for the drill process only, removes inherited
`DSH_*`/provider key variables, and proves the boundary through the built CLI:

1. **Home paths are fenced.** A direct `lin worker run` in a home-like
   environment is refused; tasks, work roots, inputs and inboxes naming the
   sentinel home (or the documented live tree) are refused before any work dir
   exists; the sentinel home stays byte-identical.
2. **The home runs a separate worker.** `lin dispatch` executes the real
   `lin worker run` in a fresh work dir, captures stdout into the outbox, hashes
   the result/manifest, and prints sanitized human output plus the untrusted
   marker. `lin worker run` in a normal home shell refuses; `--json` returns the
   structured outcome.
3. **Only verified artifacts reach the reviewed inbox.** `--adopt` copies
   `artifacts/report.txt` to `<inbox>/<task-id>/report.txt` + `adoption.json`
   (`pending-review`, `untrusted-worker-artifact`, hashes bound to the outcome);
   the inbox holds only those two files and no memory store/journal.
4. **The environment is rebuilt, not filtered.** A real worker `env-probe` and
   an external fake-worker `env-dump` show no `DSH_HOME`, no provider key, no
   `DSH_INSTALL_DIR`, no value naming the home/live tree/secrets, a redacted
   per-task token, fake HOME/TEMP inside the work dir, and cwd = work dir. An
   external `home-read` worker reports `leaked=false`, no `DSH_HOME`/provider
   key, and every read attempt failing; the home secret appears nowhere in the
   work dir.
5. **Runaway work is killed.** A fake worker that spawns a sleep child records
   both PIDs and sleeps; `--timeout 1500ms` yields exit 1 / `TIMEOUT`, keeps the
   work dir as evidence, accepts no result, and both worker and grandchild are
   dead. The real worker's `mock sleep` also times out promptly.
6. **Untrusted outboxes are rejected.** Malformed result JSON, missing manifest,
   hash/result mismatch, unlisted extra file, manifest path traversal, wrong
   token, wrong task, worker exit mismatch, worker refusal (exit 4), worker usage
   error (exit 2) and worker crash (exit 1) each return the documented exit
   code/status (`3`/`4`/`1`) with evidence kept and nothing adopted. An external
   oversized artifact (1 MiB vs 64 KiB cap) is rejected by the home.
7. **Budgets are enforced on both sides.** Real-worker oversize, stdout cap
   (captured stdout is exactly 512 bytes) and total-payload cap (over-budget
   artifact removed, failed result still verifiable) produce clean failures.
8. **Allowlisted harnesses and the offline DSH adapter work.** An allowlisted
   `exec` mock harness receives the prompt on stdin and writes an artifact; an
   unallowlisted program is a usage error. `--harness dsh-headless --dsh-bin
   linworkermock` runs the fake `dsh --profile headless --json -`, gets a
   disposable `DSH_HOME` inside the work dir, emits JSON lines that are captured
   as `artifacts/dsh-output.jsonl`, and leaves the home's `DSH_HOME` untouched.
   No live DSH is used or required.
9. **Inputs are explicit copies.** An `--input` file is hashed in `task.json`
   and copied into the work dir.
10. **Final audit.** The sentinel home is unchanged; no memory store or session
    journal exists under the work root or inbox; work dirs are kept as evidence.

The recorded run reported **109 checks passed, 0 failed**.

## Prerequisites

| Tool | Needed for | Default |
|---|---|---|
| Go 1.27+ | building `lin.exe` and `linworkermock.exe` | `go` on `PATH` |
| PowerShell 5.1 or 7 | running the drill | `powershell` |

No Node, no installed DSH, no network and no provider key are needed: the
DSH-headless adapter is exercised against `linworkermock` acting as a fake
`dsh`.

## Run

```powershell
# all drills + evidence (about 20 seconds)
powershell -File tools\m18\run-m18-drill.ps1

# explicit, inspectable work root; reuse binaries from a previous run
powershell -File tools\m18\run-m18-drill.ps1 -WorkRoot tmp-home/m18-manual
powershell -File tools\m18\run-m18-drill.ps1 -SkipBuild -WorkRoot tmp-home/m18-manual

# remove a previous run's work root first
powershell -File tools\m18\run-m18-drill.ps1 -CleanWorkRoot
```

The default work root is `tmp-home\m18-run-<UTC timestamp>` under the checkout
(`/tmp-home/` is gitignored). The script refuses a non-empty work root unless
`-CleanWorkRoot` is passed. It keeps the work root for inspection and prints
`EVIDENCE_ROOT=…` and `EVIDENCE_FILE=…`. Exit code 0 only when every requested
check passed.

## What is in the work root

```text
<WorkRoot>/
  evidence.txt                  combined human-readable log + PASS/FAIL lines
  bin/lin.exe                   built harness binary (real worker by default)
  bin/linworkermock.exe         built mock worker/harness/fake-dsh
  fake-home/                    sentinel DSH_HOME: AGENTS.md, secret.txt, memory.sqlite3,
                                .credentials.yaml, sessions/demo/session.v4.jsonl.zstd,
                                workspace/note.txt  (snapshotted before/after)
  inputs/notes.txt              explicit input copied for the input check
  work/                         work root: lin-dispatch-*/ work dirs kept as evidence
  inbox/                        reviewed inbox: <task-id>/{report.txt,adoption.json}
  tree-pids.json                worker/child pid record from the timeout drill
```

A work dir contains `task.json`, `input/`, `work/` (scratch + disposable fake
home/temp + `dsh-home/` for the adapter) and `outbox/` (`stdout.txt`,
`stderr.txt`, `artifacts/`, `result.json`, `manifest.json`).

## Safety

- The live home (`C:\Linhome\home`), live DSH process and port 5363 are never
  read, written, signalled or bound. `DSH_HOME` is pointed at the sentinel
  `fake-home` only for the drill process and restored in `finally`; inherited
  `DSH_*` and provider-key variables are restored after the run.
- No provider API is called. The only provider-looking value is a dummy string
  (`offline-m18-drill-dummy-key`) used to prove the worker environment scrub.
- No live DSH is executed: `linworkermock` provides the fake `dsh` for the
  adapter check.
- Nothing is pushed; the drill writes only under its work root.

## Limits

The drill and tests prove the protocol, the environment rebuild, the fences and
the directory/process behaviour on this Windows host. They do not prove OS-level
isolation: a worker runs as the same user and could read a home path it already
knows; resource limits (CPU/RAM/PIDs/disk/network), detached-process escape and
DSH profile/credential provisioning are out of scope. See
[docs/M18-WORKER.md](../../docs/M18-WORKER.md) §5 for the full list.
