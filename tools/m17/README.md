# M17 Stage 1 drill harness (`lin node` content replication, failover, forks, key recovery)

Offline, temp-directory drills for the M17 Stage 1 distributed-line lab. The
design, threat model, key derivation, evidence and honest limits are in
[docs/M17-STAGE1.md](../../docs/M17-STAGE1.md); the M15 protocol baseline is
[docs/DISTRIBUTED-LINE.md](../../docs/DISTRIBUTED-LINE.md).

`run-m17-drill.ps1` proves four things on a two-node lab line:

1. **Encrypted content replication** — actual home content (v4 journals, a
   consistent living-memory SQLite copy, `AGENTS.md`, workspace files and public
   key metadata) is encrypted once per authorized node, published in the shared
   transport as one signed bundle, bound into a signed checkpoint, and
   reconstructed on a fresh node into a working home that resumes the session.
2. **Checkpoint + failover** — alpha writes/continues a session, seals C1 and
   C2 with content, bravo syncs and restores; alpha is killed; bravo claims
   epoch 2, verifies its home against C2, continues the same session and seals
   C3; alpha returns and syncs/merges without a fork, sees its stale home and
   catches up from C3. The resulting home's journals pass
   `lin journal verify --require-complete`, the shipped DSH reader (`m2`) and
   session-controller read path (`m3`), and the M4 web drill.
3. **Partition/fork** — both nodes write different content while the transport
   is split; reconnect produces one deterministic `fork-…` ID, both branches
   and both encrypted bundles stay, writes refuse, sync does not merge homes,
   and restoring a branch requires an explicit `--checkpoint`.
4. **Key backup/recovery** — a 2-of-3 Shamir backup of alpha's node key; alpha's
   node directory and home are destroyed; two shares recover the same node
   identity, adopt alpha's verified signed log from the transport once, decrypt
   the sealed content, claim epoch 2, continue the session and seal C2.

## Prerequisites

| Tool | Needed for | Default |
|---|---|---|
| Go 1.27+ | building `lin.exe` / `linmock.exe` | `go` on `PATH` |
| Node 24+ | the shipped DSH reader/UI/web drills | `C:\Linhome\runtime\node.exe` (`-NodePath`, `LINHOME_NODE`) |
| installed DSH tree | the shipped reader/UI/web modules | `C:\Linhome\app` (`-DshApp`, `DSH_APP`) |
| PowerShell 5.1 or 7 | running the drill | `powershell` |

The installed DSH app is imported **read-only** and its `node.exe` is executed
for the reader/UI/web drills. The live DSH home (`C:\Linhome\home`), the live
server/port 5363 and the live processes are never read, written or signalled.
The M4 web drill is invoked with `-LiveHome`/`-LiveSessions` pointed at empty
temp directories and a lab control journal, so it does not probe the live home
(the 5363 listener check is a read-only port query only).

## Run

```powershell
# all three drills + DSH reader/UI + M4 web drill (about 2 minutes)
powershell -File tools\m17\run-m17-drill.ps1

# one or two drills; skip the slower DSH/M4 evidence for a quick pass
powershell -File tools\m17\run-m17-drill.ps1 -Only failover -SkipWeb -SkipDshHarness
powershell -File tools\m17\run-m17-drill.ps1 -Only partition
powershell -File tools\m17\run-m17-drill.ps1 -Only keyrecovery
powershell -File tools\m17\run-m17-drill.ps1 -Only failover,partition -SkipWeb

# explicit, inspectable work root
powershell -File tools\m17\run-m17-drill.ps1 -WorkRoot tmp-home/m17-manual
```

The default work root is `tmp-home\m17-run-<UTC timestamp>` under the checkout
(`/tmp-home/` is gitignored). The script refuses a non-empty work root unless
`-CleanWorkRoot` is passed. It keeps the work root for inspection and prints
`EVIDENCE_ROOT=…`, `EVIDENCE_FILE=…` (combined) and per-drill files:
`evidence\<drill>.txt`, nodes, homes, bundles, backups and the M4 evidence tree.

Exit code 0 only when every requested check passed; the full run used for the
M17 record reported **121 passed, 0 failed**.

## What is in the work root

```text
<WorkRoot>/
  evidence.txt                 combined human-readable log + checks
  evidence/<drill>.txt         per-drill log
  evidence/linmock-*.log       loopback mock request logs
  failover/
    shared/                    file transport: logs/, nodes/, content/<author>/<bundle>.linc
    node-alpha/, node-bravo/   private node dirs (node.key + own/replica logs + content cache)
    home-alpha/, home-bravo/   the lab homes (bravo's home is the resulting home)
    home-bravo.pre-restore-*   bravo's older C1 home, preserved by --replace
    home-alpha.pre-restore-*   alpha's stale C2 home, preserved on catch-up
    m4-web/                    M4 web drill evidence (83 checks, 0 failed)
    fake-live/                 empty fake live home/sessions for the M4 drill
  partition/
    shared-alpha/, shared-bravo/   the two split transports
    home-branch-alpha/, home-branch-bravo/   explicit branch restores
  keyrecovery/
    key-backup/                public backup.json + 3 share files
    holder-1..3/               shares distributed to separate "holders"
    lost-alpha-node/, lost-alpha-home/   simulated destroyed primary
    node-alpha-recovered/, home-alpha-recovered/   recovered node + home
```

Everything is a temp directory; no provider call is made (`linmock` is loopback
only and the dummy `DEEPSEEK_API_KEY` is never sent off-host). No live home is
touched and nothing is pushed.

## Negative cases covered

The script also asserts the failure side, not only the happy path:

- `lin node key backup --out <shared>/…` is refused (shares are secrets);
- one share cannot restore (exit 4); a tampered share fails its checksum
  (exit 3); shares from two different nodes cannot be mixed (exit 3);
- a forked line refuses `claim`, `checkpoint` and `sync` (exit 3/4); default
  `content restore` on a fork is refused (exit 4) — `--checkpoint` is required;
- the shared transport contains no private `node.key` seed, no share file and
  no plaintext marker from `AGENTS.md`, the workspace or the memory row;
- the two live homes are never silently merged by sync.

Additional Go tests (offline, `t.TempDir()` only) cover the crypto, bundle
tamper/missing/cache-repair paths, no-silent-overwrite restore, the legacy
line-without-encryption-keys refusal, key-share math, and the CLI surfaces:

```powershell
cd tools\lin
go test ./internal/node -run 'TestContent|TestKey|TestMemorySnapshot' -v
go test ./cmd/lin -run 'TestNodeCLIContent|TestNodeCLIKey|TestNodeCLIUsage' -v
```

See [docs/M17-STAGE1.md](../../docs/M17-STAGE1.md) for results, exact IDs and
the honest limit list.
