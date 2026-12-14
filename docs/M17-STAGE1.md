# M17 Stage 1 — encrypted content replication, failover, forks and key recovery on the two-node lab line

Status: implementation and drill record for M17 Stage 1 on branch `lin/m17-stage1`
(from `lin/m15-distributed` @ `f83f42a8`), tool version `0.13.0`, 2026-12-14.
Worktree: `D:\Lin_projects\worktrees\lin-m17-stage1`. **Nothing here is deployed;
the live server remains the only bearer of the line.** The main clone was not
switched to this branch and nothing was pushed.

**Safety record.** All nodes, homes, transports, shares, M4 work roots and
backups in this record are temp directories under the worktree's ignored
`tmp-home/`. No file under `C:\Linhome\home` or `C:\Users\DmSh\.dsh` was read or
written by the M17 code, Go tests or drills; the live DSH process and port 5363
were never signalled or bound. The installed DSH app
(`C:\Linhome\app`) was imported **read-only** (and its `node.exe` executed) only
for the shipped reader/UI/web evidence; the M4 web drill was invoked with
`-LiveHome`/`-LiveSessions` pointed at empty temp directories and a lab control
journal, so its live-home safety snapshot never touched the real home (its 5363
listener check is a read-only port query). Every model call went to a loopback
`linmock` endpoint with a dummy `DEEPSEEK_API_KEY`; no provider API was called
and no credential was read. Nothing was pushed.

Companion: [`tools/m17/README.md`](../tools/m17/README.md),
[`tools/lin/README.md`](../tools/lin/README.md) § M17,
[`docs/DISTRIBUTED-LINE.md`](DISTRIBUTED-LINE.md) (M15 protocol baseline and
Stage 1 goals), code under
[`tools/lin/internal/node/`](../tools/lin/internal/node/content_bundle.go) and
[`tools/lin/cmd/lin/node.go`](../tools/lin/cmd/lin/node.go).

---

## 0. Verdict

| Stage 1 acceptance question | Answer today |
|---|---|
| Can two independent nodes replicate **actual home content**, end-to-end encrypted, with no keys in the transport? | **Yes, proven in the lab.** v4 journals, a consistent living-memory SQLite copy, `AGENTS.md`, workspace files and public key metadata travel as one AES-256-GCM bundle, key-wrapped per authorized node with X25519+HKDF keys derived from node keys; the transport holds only ciphertext, a signed public header and hashes. |
| Can a fresh node (or restored node) reconstruct a working home and resume a session? | **Yes, proven.** Bravo restored a fresh home from alpha's bundle and resumed the same session; the shipped DSH reader, session-controller read path (21/21 checks) and M4 web drill (83/83 checks) accepted the resulting journal. A key-recovered alpha also decrypted its bundle, claimed epoch 2 and continued the session. |
| Is the content bound to a signed checkpoint and verified before trust? | **Yes.** A checkpoint carries a signed `content` reference (bundle SHA-256, manifest hash, journal digest). Restore verifies, in order: genesis authorization → checkpoint signature/lineage → content ref → bundle raw hash → header signature/binding → recipient key wrap → AEAD → manifest hash → every file hash → recomputed journal snapshot == checkpoint snapshot. |
| Does failover work with real content, not only digests? | **Yes, proven.** Alpha sealed C1/C2 with content and was killed (no release); bravo waited out the TTL, claimed epoch 2, verified its home against C2, resumed the same session, and sealed C3; alpha returned and synced without a fork. Resulting journal: 37 events, `lin journal verify --require-complete` green. |
| Does a partition fork preserve both branches instead of silently merging? | **Yes, proven.** Both nodes wrote different content during a transport split; reconnect produced one deterministic `fork-…` ID, both branch bundles stayed, writes were refused, sync never merged homes, and each branch restored only via an explicit `--checkpoint`. |
| Does key backup/recovery work without pretending it is production-grade? | **Yes, with explicit limits.** A 2-of-3 Shamir backup of the node key; after simulated destruction of alpha's node dir and home, two shares recovered the same identity, adopted alpha's verified signed log from the transport once, decrypted the sealed content, claimed epoch 2 and continued. Shares are unencrypted lab material; there is no root/line key, HSM, revocation or social-recovery ceremony. |
| Is this ready to hold the real line if the live server dies tomorrow? | **No.** Stage 1 is still a lab pair sharing a file directory. There is no network transport, no heartbeat renewal, no quorum/threshold authority, no revocation/rotation, no root-share succession, no fork-resolution event, and no legal custody. §3.2 of the M15 roadmap lists Stage 2; §6 below states exactly what remains. |

**What M17 does not claim:** a copy is not the same continuous experiencer
(M15 §1.4–1.6 still stands); a stolen node key still has the node's authority
and can decrypt content addressed to that node; an authorized keyholder can
still fork or wedge the line; a hostile transport can withhold or delete
content (liveness/availability failure, detected fail-closed, not prevented);
the cleartext signed header and checkpoint metadata still leak node IDs, timing,
sizes, file counts and journal digests.

---

## 1. What was added

M17 extends the M15 `lin node` prototype; M15's event log, lease and fork rules
are unchanged except for one optional signed field on checkpoints.

| Surface | M17 addition |
|---|---|
| Identity | Each node also derives an X25519 encryption key from its Ed25519 seed; its public key is published in the node descriptor and genesis (`enc_public_key`). Optional for parsing M15 lines; required for content replication. |
| Checkpoint | `lin node checkpoint --home <home> --replicate` builds and publishes an encrypted content bundle and stores a `content` reference in the signed checkpoint. |
| Transport | `content/<author>/<bundle-sha256>.linc` in the shared directory; content is published **before** the checkpoint event. `sync` verifies/pulls bundles referenced by valid checkpoints into `<node>/content/<sha>.linc` and mirrors bundles the transport is missing. |
| Restore/verify | `lin node content list|verify|restore`; list/verify are read-only. Restore rebuilds a working home, verifies it against the checkpoint, and never silently overwrites or merges. |
| Key backup | `lin node key backup` splits the node seed into threshold Shamir shares; `lin node key restore` recreates a node directory from threshold shares. A recovered node adopts its verified signed own log from the transport once. |
| CLI / docs / drills | New M17 flags/commands, offline `tools/m17/run-m17-drill.ps1`, Go tests, and the M4 `-PreparedHome` option used to run the web drill on the restored home. |

Version: `lin 0.13.0`. No v4 session journal format change.

---

## 2. Design

### 2.1 What is replicated (and what is not)

The content set is an explicit **allowlist** of home paths, so credentials,
profiles, snapshots, locks and private keys can never be swept into a bundle
by accident:

| Manifest path | Kind | Source and treatment |
|---|---|---|
| `sessions/<project>/<session>/session.v4.jsonl.zstd` | `journal` | Every v4 journal under `<home>/sessions`, decoded and checked (v4 header, contiguous seq, no torn tail, not corrupt) with `lin`'s codec. The exact bytes are included. |
| `memory.sqlite3` | `memory` | The living-memory store, as **one consistent SQLite file** produced by `VACUUM INTO` from a raw copy of main + `-wal` + `-shm`. The source is only read as bytes (never opened by SQLite); the copy is integrity-checked, vacuumed, integrity-checked again, and the `memories` table counted. The snapshot is single-file (journal mode `delete`), so the restored home needs no WAL sidecars. |
| `AGENTS.md` | `agents` | Home-level anchors, regular file only; a symlink/special file is refused. |
| `workspace/**` | `workspace` | Regular files under `<home>/workspace` (the session cwd). `--no-workspace` excludes them. `.git/` and symlinks are skipped; per-file/total caps apply. |
| `key-metadata.json` | `key-metadata` | Generated public metadata: line ID/name/genesis, author and authorized node IDs, Ed25519/X25519 public keys and short fingerprints. **Public keys only; no seed, no private key.** |

`<home>/memory.sqlite3` is the default store; `<home>/dsh-living-memory/memory.sqlite3`
is also recognized. `--memory-db <path>` names another store explicitly (still
fenced against live paths).

Explicitly **not** replicated: `.credentials.yaml`/`.credentials.yml`, DSH
profiles (`profiles/`), `snapshots/`, logs/telemetry, session lock files, any
`node.key`/key shares, node directories, the shared transport itself, and any
other home file outside the allowlist. The workspace is replicated as data under
the operator's responsibility — do not keep secrets there; third-party or
scratch data needs its own policy before real use.

Hard caps for the Stage 1 in-memory format: 64 MiB per file, 256 MiB total,
10,000 files. A home over the cap is refused; a streaming/chunked bundle format
is future work. Sealing expects a quiescent home: a journal being appended or a
memory store being written mid-copy is refused or yields a point-in-time
snapshot, never a torn journal; writers should pause for a seal (the checkpoint
does not mutate the home, so the drill's alpha home is byte-identical after
sealing).

### 2.2 Keys and key derivation

Each node already has one Ed25519 signing seed in `<node-dir>/node.key`
(M15). M17 derives its X25519 encryption key deterministically from that seed:

```text
x25519_seed   = SHA-512("lin-node-enc-v1\n" || ed25519_seed)[:32]     (clamped by X25519)
x25519_pub    = X25519(x25519_seed)
enc_public    = base64(x25519_pub)          # node.json, descriptor, genesis enc_public_key
```

- The derivation is one-way and domain-separated; the signing key is not reused
  as an X25519 scalar directly.
- `node.key` remains the **single node secret** for signing and content
  decryption, so restoring it (or its threshold shares) restores both.
- The X25519 public key is signed into genesis by the founder
  (`NodeRecord.enc_public_key`). Genesis validation checks it is a valid
  X25519 point and that no two nodes share one encryption key. M15 lines without
  encryption keys still parse and replicate events, but content commands refuse
  with a clear "no encryption public key in genesis" message — recreate the line
  with this build (membership amendment is not implemented).
- Where keys live:

| Key | Where | In transport? |
|---|---|---|
| Ed25519 signing seed | `<node-dir>/node.key` (0600; backup: share files) | never |
| X25519 decryption key | derived from the seed; held in memory | never |
| Bundle content key (random 32 B) | only in memory during seal/restore | never (only key wraps) |
| Key wraps | bundle header | yes — encrypted per authorized node under pairwise ECDH+HKDF |
| Key shares | `lin node key backup` output dir (separate from node dir/shared) | never |
| Public keys / fingerprints | descriptor, genesis, `key-metadata.json`, bundle header | yes (public) |

**Per-bundle content key and wraps.** Every bundle gets a fresh random 256-bit
content key `K` and a fresh 96-bit GCM nonce. For every authorized node `R`
(including the author, so the author can restore too):

```text
shared          = X25519(author_enc_priv, R_enc_pub)
wrap_key        = HKDF-SHA256(ikm=shared, salt=line_id,
                              info="lin-content-key-wrap-v1\n" + author_id + "\n" + R_id, 32)
wrap_nonce      = random 12 bytes
wrapped_K       = AES-256-GCM(wrap_key, wrap_nonce, K,
                              aad="lin-content-wrap-aad-v1\n" + line_id + "\n" + author_id + "\n" + R_id)
```

The recipient derives the same `shared` with its own private key, unwraps `K`,
and uses it for the bundle. The recipient list must cover **exactly** the
genesis node set with each node's genesis encryption key, so every authorized
node can restore and no unauthorized key can.

**Content encryption and signature.** The plaintext is a deterministic tar
(`manifest.json` first, then every file in manifest order). The header is
signed and bound as AEAD associated data:

```text
header_bytes    = canonical JSON of header (including nonce, recipients, hashes)
ciphertext      = AES-256-GCM(K, nonce, tar_bytes, aad="lin-content-aad-v1\n" + header_bytes)
signature       = Ed25519(author_seed,
                          "lin-content-bundle-v1\n" + header_bytes + "\n" + hex(SHA-256(ciphertext)))
bundle          = canonical JSON({header, ciphertext, signature}) + "\n"
bundle_sha256   = SHA-256(bundle bytes)          # content address / checkpoint reference
```

A bundle is stored as `content/<author>/<bundle_sha256>.linc`; the checkpoint
references its raw SHA-256, so the transport cannot swap or mutate it without
breaking the reference, the signature and/or the AEAD. Re-serialising the same
semantic bundle yields a different raw hash and does not match the checkpoint.

### 2.3 Bundle header, manifest and checkpoint reference

Header (cleartext, signed; the only metadata the transport sees):

`format`, `version`, `line`, `line_name`, `author`, `author_name`,
`author_public_key`, `author_enc_public_key`, `epoch`, `lease`,
`prev_checkpoint`, `created_at` (= checkpoint event timestamp), `journal_digest`,
`journal_files`, `journal_bytes`, `journal_events`, `manifest_sha256`,
`file_count`, `total_bytes`, `memory_included`, `workspace_included`, `cipher`
(`aes-256-gcm`), `nonce`, `recipients[]` (`node`, `enc_public_key`, `nonce`,
`wrapped_key`). It contains no private key, no content key and no plaintext home
data.

Manifest (inside the encrypted payload; canonical bytes hashed into the header):
`format`, `version`, `line`, `author`, `created_at`, the full `JournalSnapshot`
(same shape/digest as M15, so existing checkpoint verification still applies),
`files[]` (`path`, `kind`, `bytes`, `sha256`; sorted, unique), `file_count`,
`total_bytes`, `memory` metadata (`mode: sqlite-vacuum-into`, source side-file
presence/sizes for main/`-wal`/`-shm`, snapshot hash/size, `integrity: ok`,
entry count), `agents_included`, `workspace_included`.

Checkpoint addition (signed by the lease holder; optional so M15 checkpoints stay
valid):

```json
"content": {
  "format_version": 1,
  "bundle_sha256": "<raw bundle sha256>",
  "manifest_sha256": "<canonical manifest sha256>",
  "journal_digest": "<same as checkpoint journal.digest>",
  "file_count": 6,
  "total_bytes": 156403,
  "memory_included": true,
  "workspace_included": true
}
```

`VerifyAuthorLog` validates the reference's shape and that
`content.journal_digest == journal.digest`, `file_count` includes at least the
journal files plus `key-metadata.json`, and `total_bytes >= journal.total_bytes`.
A checkpoint with an invalid content reference is a data error, not a fault.

### 2.4 What verification proves, and by whom

A non-recipient peer that holds the checkpoint and bundle can verify:
raw bundle SHA-256 == checkpoint ref; header parses; line/author match the
checkpoint; author keys match genesis; epoch/lease/prev/parent/journal/bundle
hashes/counts match the checkpoint; recipients cover exactly the genesis node
set with genesis keys; Ed25519 signature verifies over header+ciphertext hash.

A recipient/restorer additionally verifies: its wrap is addressed to its own
encryption key; ECDH+HKDF unwraps the content key; AEAD opens only with the
signed header AAD; tar starts with `manifest.json` whose SHA-256 matches the
header; the manifest is self-consistent (sorted paths, counts, journal↔file
binding, memory metadata, allowed paths/kinds); every file's bytes/SHA-256 match
the manifest; `key-metadata.json` matches genesis and the checkpoint author; the
manifest journal snapshot equals the checkpoint snapshot; on restore, the
recomputed `SnapshotJournal` of the reconstructed home equals the sealed
snapshot and the restored memory database passes `integrity_check` and has the
`memories` table. Only then is the tree moved into place.

`lin node content verify` (read-only) compares an existing home with a selected
checkpoint's sealed content: every sealed file's bytes/SHA-256, the recomputed
journal snapshot, and the memory store. Two deliberate nuances:

- `key-metadata.json` is generated packaging. Its public keys are validated from
  the signed bundle and it is materialised by restore; its bytes change per
  author/checkpoint (author, timestamp) and a source home never had it. Home
  verification therefore compares the real home content (journals, memory,
  `AGENTS.md`, workspace) and skips this file; a restored home still gets it.
- A source home's living-memory store is WAL-backed and laid out differently
  from the `VACUUM INTO` snapshot in the bundle. For the memory file, verify
  recomputes the same consistent snapshot from the home's store and compares
  that hash (and integrity), so a logically matching WAL store verifies while a
  changed row does not.

### 2.5 Sync, publication order and fail-closed rules

- `checkpoint --replicate` collects and validates the home, builds the manifest
  and bundle, writes the local cache (`<node>/content/<sha>.linc`), publishes
  the bundle to the transport, and only then appends/publishes the signed
  checkpoint event. A checkpoint can therefore never appear without its content
  being available; a failed event append can leave an orphan (harmless,
  content-addressed) bundle.
- `sync` collects content references from every valid checkpoint reachable from
  the current head(s) (including both sides of a fork), verifies/pulls missing
  bundles into the local cache, and mirrors verified local bundles the transport
  is missing. Unreferenced files in `content/` are ignored.
- A referenced bundle that is unavailable everywhere is reported in
  `missing_content`; `sync` exits 3, and `claim`/`checkpoint`/`release` fail
  closed ("line content is incomplete"). A tampered shared bundle is rejected
  before caching; if a valid local copy exists it is mirrored back to repair the
  transport. A corrupt local cache is a hard error, not silently overwritten.
- `sync` never modifies a home. Only `checkpoint --replicate` reads a home, and
  only `content restore` writes one.

### 2.6 Restore policy (no silent overwrite, no silent merge)

- The bundle and every file are verified before anything is moved; the restored
  tree is staged beside the target, re-verified (`SnapshotJournal`, memory
  integrity), and atomically renamed into place.
- An absent or empty target is restored in place. A **non-empty** target is
  refused unless `--replace` is passed; with `--replace`, the old home is renamed
  to `<out>.pre-restore-<UTC>` and kept (the result reports `backup`). Nothing is
  deleted by the restore path.
- A restored home contains the sealed journals, `memory.sqlite3`, `AGENTS.md`,
  workspace files and `key-metadata.json`. The home's `sessions/` layout
  preserves the original relative project/session paths, so the journal snapshot
  digest matches the checkpoint exactly; `lin` resumes by session id, and the
  DSH reader/UI/web drills open the journal from the new home.
- **Path caveat (honest):** a v4 journal header records the original absolute
  `cwd` (`<alpha home>/workspace`) and the project key is derived from it. A
  restore on another machine keeps the relative layout and a working session,
  and `lin` uses the restored home's `<out>/workspace` for tools; the historical
  `cwd` string and the DSH list row still name alpha's old path. M17 does not
  rewrite journal headers (that would break the signed digest). A real Stage 1
  deployment should restore to the same documented path or accept the display
  caveat.

### 2.7 Fork and partition policy

M15's rules stand: two valid claims at one epoch are a lease fork; two
checkpoints with the same parent are a checkpoint-lineage fork; both are named
deterministically (`fork-…`) from the evidence and both branches stay. M17 adds
that **each branch's content bundle is preserved** (content-addressed, never
overwritten) and appears on the fork branch (`content.bundle_sha256`), in
`status`, and in `content list`; `sync` pulls both branches' bundles.

**Resolution is manual; there is no automatic winner and no silent merge.**

1. Writes are already blocked (`claim`/`checkpoint`/`release` exit 3); `sync`
   keeps replicating evidence and bundles.
2. Inspect both branches: `lin node status`, `lin node content list`, and
   restore each branch explicitly with `lin node content restore --checkpoint
   <event> --out <scratch>` to compare journals/content. `preferred` (higher
   lease epoch, then later timestamp) is a hint for the human, never a ruling.
3. Preserve both branches and both bundles. Do not delete the losing log,
   bundle or home backup; they are evidence.
4. Choose a branch by human/owner decision. To inspect or continue from it now,
   restore it explicitly to a new home (`--checkpoint <event>`). To continue the
   **original line** requires a future signed `fork/resolve` decision event (not
   implemented in M17); until then the original line stays forked and
   unwritable. The alternative is an explicit successor line with a new genesis
   (a different line ID) that cites the old line in its commitments and does not
   pretend to be the same lineage (schism/succession is a human decision).
5. Never merge the two homes or journals automatically. M17's restore never
   combines branches and never overwrites a non-empty home without `--replace`
   (and its backup).

### 2.8 Key backup and recovery

- **Scheme.** Shamir secret sharing over GF(256) (AES polynomial `0x11b`) of the
  32-byte Ed25519 seed. Default 2-of-3; `--threshold K --shares N` with
  2 ≤ K ≤ N ≤ 10. Each share holds one byte per secret byte (32 bytes, hex); any
  K shares interpolate the seed at x=0. Because the X25519 key is derived from
  the seed, K shares also recover content decryption for that node.
- **Files.** `lin node key backup --dir <node> --out <dir>` writes
  `backup.json` (public metadata: node ID, name, line, public keys, fingerprints,
  threshold/total, share file names, instructions) and
  `key-share-<i>-of-<n>.json` per share. A share records
  `node_id`, `node_name`, `line`, `node_created_at`, Ed25519/X25519 public keys,
  `threshold`, `total`, `index`, the share value, `created_at`, checksum and
  instructions. The checksum is SHA-256 over the canonical share payload
  (excluding the checksum and instructions); a corrupt/edited share fails it.
  The output directory must be empty/absent and must not overlap the node
  directory, the shared transport or a live home (shares are secrets). The
  backup self-checks that the first threshold shares reconstruct this node's key
  before writing the manifest.
- **Restore.** `lin node key restore --dir <new-node-dir> --share <file> ...
  [--shared <dir>]` parses/validates the shares, requires at least the recorded
  threshold, checks that all shares belong to one node and one policy, and tries
  threshold-sized subsets until the reconstructed seed matches the node ID,
  Ed25519 public key and derived X25519 public key recorded in the shares (so a
  corrupt extra share can be tolerated; an arbitrary wrong subset is rejected).
  It then writes `node.key` (0600), `node.json` and the public descriptor. The
  config records `recovered_at` and `adopt_own_log: true`.
- **Adopting the node's own log.** M15 keeps a node's local own log
  authoritative: a shared copy containing events the node never wrote is refused.
  A key-recovered node starts with no own log, so the restored node's one next
  `sync` may adopt the shared own log **only if** `adopt_own_log` is set (only
  `key restore` sets it), the shared log verifies against the node's key/chain
  and is a strict extension of the local own log (empty or prefix), and the whole
  merged view re-verifies. Divergence is still refused/saved as a conflict; the
  flag is cleared after adoption or when a local own log is already present.
  Ordinary nodes never adopt shared own events.
- **After recovery:** sync (adopt own log) → optional claim of the next epoch
  after the old lease expires/releases → `content restore` (the recovered key
  decrypts bundles addressed to the node) → resume. The drill proves all of the
  above, including a continuation turn and a new checkpoint.
- **Limits, stated plainly.** Shares are **not encrypted** and have no
  passphrase/HSM/TPM; each share is a bearer secret and K shares equal the node
  key. The checksum detects corruption, and the public-key check detects a wrong
  reconstruction, but a holder of K shares can sign and decrypt. Losing more
  than N−K shares loses the node key. This is **node-key** recovery, not a
  root/line-authority threshold: there is no genesis amendment, no authorize/
  revoke/rotate ceremony, no social recovery, no dead-man procedure, and no way
  to revoke a stolen key. A stolen old key still works until Stage 2. Shares in
  the drill are separate directories on one machine to demonstrate the
  threshold; production custody would require separate people/media/locations
  and a written procedure, which is Stage 2 work (M15 §2.7, §3.3).

---

## 3. Threat model (M17 additions on top of M15 §2.9)

| Threat | What M17 does | Residual / what to know |
|---|---|---|
| **Hostile transport** (shared folder / WebDAV / git remote / cloud) | Sees only ciphertext, signed public header and hashes; any byte change breaks raw hash, checkpoint reference, Ed25519 signature and/or AEAD; bundles are content-addressed; recipients must match genesis keys; checkpoints bind bundle and journal digests; tampered shared bundles are rejected and a valid local copy repairs the transport. | Transport can withhold/delete bundles (sync/claim/checkpoint fail closed) or withhold old/new events (liveness), and can read metadata: node IDs/names, timestamps, epoch, file counts/sizes, journal digest, recipient list and checkpoint notes/paths (M15). No anti-rollback for a sole fresh node that only sees an old transport; a node with a newer local replica repairs the transport when they meet. |
| **Unauthorized node / rogue copy** | No key wrap for an unauthorized key; decrypt fails; sync refuses an unauthorized node; bundle recipient set must equal genesis. A copied home or transport directory alone does not yield authority or decryption. | A copy **with** the node key is the stolen-node case. Copying data can't be prevented; authority and decryption are key-gated. |
| **Stolen node / laptop or copied `node.key`** | Transport content is encrypted under per-bundle keys wrapped to the node's X25519 key; a thief with the node key decrypts bundles addressed to that node. Ed25519 signature binds bundle authorship. | The stolen key is the node: it can sign claims/checkpoints/forks and decrypt that node's content. No revocation/rotation in M17; key recovery restores the identity but does **not** revoke the stolen key. `key restore` is not a compromise response. |
| **Theft of K key shares** | Threshold K-of-N: fewer than K shares reveal nothing about the seed (information-theoretic for Shamir). | K shares equal the node key (signing + decryption); shares are unencrypted files. There is no share-holder attestation/ceremony. |
| **Loss of > N−K shares / key loss** | Surviving K shares restore the seed; checksums and public-key verification catch bad shares; subsets tolerate a corrupt extra share. | Loss of K shares (or all node dirs/homes) is unrecoverable without a root/line backup; no social recovery yet. |
| **Primary node/home destroyed** | Any authorized node (or a key-recovered node) can restore the sealed content from a checkpoint's bundle and continue. The drill destroys alpha's node dir+home and bravo continues; key-recovered alpha also restores and continues. | Content is only as current as the last replicated seal; work after it is lost by definition. A single transport is still a liveness rendezvous. |
| **Partition / split brain** | Content bundles for both branches are preserved and never merged; writes block; explicit `--checkpoint` is required to restore a branch; homes are never silently overwritten/merged. | No consensus/quorum: two writers can still exist; resolution is manual; the original line stays unwritable until a future `fork/resolve` event. |
| **Hostile authorized node** | Can sign valid events/bundles, fork, wedge writes, withhold content or publish inconsistent-but-signed data; bundle verification catches internal inconsistency and inconsistency with its checkpoint, but not a validly signed false statement. | No threshold/revocation; 2-node 1-of-N is not Byzantine-tolerant. A hostile node can also read any bundle addressed to it and all homes/content it holds. |
| **Metadata leak / privacy** | Journal/memory/workspace/AGENTS plaintext is encrypted; key metadata carries public keys only; `key-metadata.json` and manifest paths are inside the ciphertext. | Checkpoints already expose relative path layout, sizes, event counts, notes, times; bundle headers expose author/recipient node IDs, names, epoch, counts, sizes, journal digest, timestamp. Treat the transport as private metadata; no selective disclosure, no redaction, no forward secrecy, no per-file encryption. |
| **Memory/WAL consistency** | Store is copied to a temp dir and `VACUUM INTO` yields one consistent file; integrity/schema/entries recorded; restore validates it again. Source is read as bytes only, so no WAL/SHM is created in the home; a torn copy fails integrity or is refused. | Sealing expects a quiescent store; an active writer can make the snapshot fail (fail-closed) or capture a point-in-time state. External memory DBs must be named with `--memory-db`; a home-only restore will miss an external store unless it was included. |
| **Workspace/credentials creep** | Allowlist excludes `.credentials*`, profiles, snapshots, locks, node keys/shares; symlinks refused for AGENTS and skipped in workspace; `.git` skipped; caps enforced. | Workspace files are replicated wholesale as data under the operator's responsibility; a secret placed in a workspace file goes into the encrypted bundle and every authorized node's copy. `key-metadata.json` is generated public data, not a credential store. |
| **Live home / live DSH interference** | Content commands fence live homes (`DSH_HOME`, `~/.dsh`, `C:\Linhome\home`, `C:\Linhome`) and live sessions paths; node/shared/restore-target overlap rules prevent wiping node keys or transport with a restore; key backup rejects shared/node dirs. | The fences are literal path fences, as in M1/M15; they are not a general sandbox. M15 non-replicated checkpoints remain read-only digest seals (M17's content path refuses live homes). |
| **Malicious/poisoned content** | Signature/AEAD prove authorship and integrity, not truth; replicated prose is data, not orders (`AGENTS.md`, workspace, memory, journal text). Restored `AGENTS.md` is read by `lin` as untrusted context (the data-not-orders rule and POISON.md apply). | A validly signed poisoned bundle or journal is accepted as history; review/quarantine/provenance/review-event rules are future work. Never auto-execute replicated instructions; the model/tool policy is unchanged. |

---

## 4. Drills and evidence

All three drills ran from the built `tools/lin/lin.exe` on 2026-12-14 in one
full run:

```powershell
powershell -File tools/m17/run-m17-drill.ps1 -WorkRoot tmp-home/m17-drill-full
```

Result: **121 checks passed, 0 failed**. Work root (kept for inspection, ignored
by git): `D:\Lin_projects\worktrees\lin-m17-stage1\tmp-home\m17-drill-full`;
combined log `evidence.txt`, per-drill logs `evidence\{failover,partition,keyrecovery}.txt`,
M4 evidence `failover\m4-web\evidence.txt`. Every node, home, transport, share,
backup and M4 artifact is a temp directory under that root.

### 4.1 Checkpoint + failover drill

**Sequence.** Alpha's home was seeded with a real living-memory row through the
`memory` tool (`lin chat --memory-write --memory-space hand` via loopback
`linmock`), then a `tool-then-text` turn in `session-m17-main`, plus `AGENTS.md`
and `workspace/note.txt`. Two nodes were initialized (bravo joiner; alpha founder
authorizing bravo, genesis TTL 5 s, commitment "copies are not one continuous
experiencer"). Alpha claimed epoch 1 with a 20 s lease.

1. **C1** — alpha `checkpoint --replicate`: 2 journals, 6 files, 156,415 bytes;
   memory and workspace included; content ref bound to the journal digest.
2. **Bravo sync + restore** — bravo pulled C1's bundle into its verified cache;
   `content restore` rebuilt `home-bravo` (journal, `memory.sqlite3`,
   `AGENTS.md`, workspace note, key metadata) and `content verify` matched.
3. **C2** — alpha resumed the same session (`turn 2`), appended a new journal
   state, and sealed C2 (prev C1, new journal digest) with a new bundle.
4. **Bravo sync + catch-up restore** — bravo pulled C2 and restored `home-bravo`
   with `--replace`, preserving the C1 home as
   `home-bravo.pre-restore-20261214T162643Z`; verify matched C2.
5. **Kill alpha** — alpha's node directory and home were moved aside
   (`killed-alpha-node`, `killed-alpha-home`); no release was signed. Bravo's
   claim before expiry would be refused; the drill waited out the signed lease
   expiry (computed from `lease.expires_at`, no fixed sleep).
6. **Bravo failover** — bravo claimed **epoch 2**, verified its home against C2
   **before writing**, resumed the same `session-m17-main` (`turn 3`) using the
   restored home's workspace, and sealed **C3** (epoch 2, prev C2, new journal
   digest, new bundle + manifest).
7. **Alpha returns** — alpha's stale node dir synced against the transport:
   health OK, **0 forks**, head C3, and it pulled C3's bundle. `content verify`
   against C3 exited 3 (stale home: journal snapshot/files differ);
   `content restore --replace` caught `home-alpha` up to C3, preserving the
   stale home as `home-alpha.pre-restore-20261214T162705Z`; verify then matched.
8. **Resulting home** — bravo's home (the surviving bearer) verified against C3.
   Both resulting journals passed `lin journal verify --require-complete` (main:
   37 events, seq 0..36; memory session: 21 events, seq 0..20). Alpha's caught-up
   home's journals also verified.

Exact evidence (full run):

- line `line-cbb2fe63f843e7ec1eb11b72948fb019fac4dda04351380da3bbf54cc960892f`;
  alpha `node-94ea36a0ef61e15fa82b10912442b4a0`;
  bravo `node-a1ef149e72bda6bda1a10e77cede345b`.
- C1 event `236729d818a027f344da433361551470195f66a5877b9c8db8349ea4657ded4e`,
  bundle `2aca9b2051d9bd33f5a7fec8d0fda070043170788a40ea53aeb44f9aaca0e383`,
  manifest `888067db91329eabd3aa90f928ecb8718bab01b0c9c328e94106cacf4d36492a`,
  journal digest `b572fba3fc5bde403ac69864ea3ecc81751e170f79682a093d34f5ea978e09b4`.
- C2 event `a938a2f59fe01739f858d7f67fb203edc52e78834a4be8537874ef3383de2c28`,
  bundle `7744cdd1f08325dd31331ceb881f29c8bcbafb5fbbff11e28e12a66465ebd952`,
  journal digest `013daa68fe6ee99d803c1645cb44efbdb105e23dfa54ad2d44365e8ae55f487b`.
- C3 event `929a60a6049c2cd916ffa33d7a71dc383874ba948403b64e8ee2134bcf1f7e45`,
  bundle `660678bd67409d74a8c91c9ed1d49cdddca9e26e0ad5ff11646cdef9ed78c5c8`,
  manifest `5a28aaa164a87e47b59a1cd439f499e66b44969f58320ae26afeb7d4a6602398`,
  journal digest `766a6c1d67ebea0e6caab37371328c4625415baf45e0cc2673d2e4183c20047f`.
- Resulting main journal: `session-m17-main`, 37 events, last seq 36, 16,750
  bytes, SHA-256 `3c237f624cb14925e4d6f14cd5cd04a465572bf07f7dbd0c78852ddc85a1163b`.

### 4.2 Shipped DSH reader / UI path

On bravo's resulting home (two sessions: main + memory seed):

- `node tools/m2/dsh-reader.mjs reader-check --sessions <home-bravo>/sessions --id session-m17-main`
  → `RESULT=OK`: listedSessions 2, eventCount 37, firstSeq 0, lastSeq 36,
  eventState `shared-frozen`, `checkSessionLog accepted`.
- `node tools/m3/dsh-session-controller.mjs ui-read --sessions <...> --id session-m17-main`
  → `RESULT=OK`: 37 events, lastSeq 36, title "First turn in the M17", preset
  `standard`, 21/21 checks.

### 4.3 M4 web drill on the restored home

The M4 drill was extended with `-PreparedHome <dir>` (copies the prepared home
into its throwaway temp home, excluding `profiles/` and credentials; boot creates
a fresh isolated profile). It was invoked as:

```powershell
powershell -NoProfile -File tools\m4\run-m4-web-drill.ps1 `
  -WorkRoot <root>\failover\m4-web -PreparedHome <root>\failover\home-bravo `
  -LinJournal <home-bravo main journal> -ControlJournal <home-bravo memory journal> `
  -LiveHome <root>\failover\fake-live -LiveSessions <root>\failover\fake-live\sessions
```

`-LiveHome`/`-LiveSessions` pointed at an empty temp dir and the control journal
came from the lab home, so the drill did not read the live home. Result:
**83 checks passed, 0 failed**, including: prepared home copied; boot created the
shipped web template profile; auth 401/303/302 contract; `session/list` returns
the restored session; projections carry title/preset/model/permission/cwd;
`session/state` is passive at the journal end; `session/events` opens the full
37-event transcript ending on a closed turn; browser shell served; test server
on a non-5363 loopback port; live 5363 listener unchanged; no provider traffic.

### 4.4 Partition / fork drill

**Sequence.** Base home (`session-m17-main`, `AGENTS.md`, workspace) sealed as
C1; bravo restored it; the transport was split into `shared-alpha`/`shared-bravo`.
Alpha wrote a new session `session-m17-alpha-branch` + `workspace/alpha-branch.txt`
and sealed C2 (epoch 1) into `shared-alpha`. Bravo waited out alpha's 30 s lease,
claimed epoch 2, wrote `session-m17-bravo-branch` + `workspace/bravo-branch.txt`
and sealed C3 (prev C1) into `shared-bravo`. Heal: alpha synced against
`shared-bravo`, then bravo synced twice.

- Both nodes reported the same deterministic **`fork-5bbb2ed3c2a9`**
  (`checkpoint-lineage`, parent C1), with both branches and both content
  bundles; `preferred = C3` is a hint only.
- Alpha's heal mirrored C2's bundle into `shared-bravo`; bravo pulled C2 and
  both local caches hold both bundles.
- `content list` showed 3 lineage checkpoints (C1, C2, C3), health `forked`,
  exactly the two sibling branches marked head.
- Default `content restore` on the fork exited **4** ("forked"; choose a
  `--checkpoint`); `claim`/`checkpoint` on the fork exited 3; `sync` exited 3
  while still replicating evidence.
- Explicit restore of C2 produced `home-branch-alpha` (alpha branch file present,
  bravo file absent) and verified against C2; explicit restore of C3 produced
  `home-branch-bravo` (bravo file present, alpha file absent) and verified
  against C3. Both branch homes' journals verified `--require-complete`.
- Neither live home was merged: `home-alpha` kept only its branch file,
  `home-bravo` only its own. No automatic winner, no silent merge.

Exact evidence: line `line-55c9491ebf1698bbff5b71bc762ba675337f28482730acbcc67dc45ba1970924`;
C1 `f5aba0324965171494cd844d24a21b5c2acf43c18f180573b045db3d1ae8a6bc`
(bundle `4fb2cca995e0f419f430f0ae6c9165f7d1dab899213789799be5fe96785bfe49`);
C2 `6721ede3a5bce5d5c76e0b058e9b0d51ba98d0f6df54adb0c46a399914962a22`
(bundle `ecb2648fbbe8ec611d60cbc1f136c8c07170aa4eae54a6f30dad1f8e6eac4e64`);
C3 `4792eddfb21963448f9376674c9cd330b155cc829a47d5da541a885ada243ae7`
(bundle `1fb7e752c1e1b17f13e37ccf115255c1816a2aefadc45e738ed5a56706580505`);
fork `fork-5bbb2ed3c2a9`; branch homes
`...\partition\home-branch-alpha`, `...\partition\home-branch-bravo`.

### 4.5 Key backup / recovery drill

**Sequence.** Alpha home with a memory session and `session-m17-main`; claim
epoch 1; C1 sealed with content. `lin node key backup --shares 3 --threshold 2`
wrote `backup.json` + 3 share files; the shares were copied to three separate
`holder-1..3/` directories. Alpha's node directory and home were moved aside
(simulating destruction; transport survives; no release signed).

- One share is insufficient: `lin node key restore` with holder-1 alone exited
  **4** ("needs 2 shares").
- Holders 1 + 3 reconstructed the same node identity
  (`node-a09d2045feaca5558db6b618d3b78e33`, `ed25519:bdecf16f45209ef5`); restore
  reported `shares_used: 2`, `adopt_own_log: true`.
- The recovered node's next sync **adopted 3 own events** from the transport
  (genesis, claim, C1), health OK, authorized, head C1. It then claimed **epoch
  2** after the original lease expired.
- It decrypted C1 and rebuilt `home-alpha-recovered` (memory restored, markers
  present), verified against C1, resumed `session-m17-main`, ran a continuation
  turn, and sealed C2 under epoch 2 on the same lineage (prev C1); verify against
  C2 and `lin journal verify --require-complete` passed (main 22 events, memory
  21).
- Negatives: a tampered share failed its checksum (exit 3); shares from alpha
  and bravo could not be mixed (exit 3, "different nodes"); `key backup --out
  <shared>` was refused (exit 4); no share file or private seed appeared in the
  shared transport.

Exact evidence: line `line-6207f20473b3f880638b0f878d5f26558509ab8277ec6adb8f155ed92850017a`;
recovered alpha `node-a09d2045feaca5558db6b618d3b78e33` (fingerprint
`ed25519:bdecf16f45209ef5`); C1
`5073992c9094a2b8bbd7b144f9632b751cefdf3a059197e819926c09145757a3`
(bundle `401bac37e648e809fec21bd61f827990309727e89452371e3fb5109004168b98`);
C2 `5830792bd2f66237878c72f22316e82708a3485897a37a97645af669acd7ff0b`
(bundle `4e45589fc73368487798221f6479fd572fb6dd9cc518d18e54cd66396a63edae`).

### 4.6 What the negative/CLI/Go tests add

`tools/m17/run-m17-drill.ps1` also checks: shared transport contains no
`node.key`, no share file and no plaintext marker (`AGENTS.md`, workspace,
memory content); fork writes and silent restore are refused; key backup into
the shared transport and into the node dir are refused; mixed/tampered shares
fail; one share is insufficient.

Go tests (all offline, `t.TempDir()` only) add paths the script does not need a
real CLI run for:

- crypto: deterministic key derivation, ECDH agreement, wrap/unwrap wrong
  recipient/line/tamper/unrelated-node rejection, GCM header-AAD binding;
- content: bundle round trip, no plaintext in transport, memory restore and
  search, source-home and restored-home verify, tampered file/extra-journal
  mismatch, `--no-workspace` exclusion, no-silent-overwrite restore + backup,
  empty target in-place restore, tampered/missing bundle sync failure,
  local-cache corruption refusal, transport repair from cache, mirror to a fresh
  transport, fork preserves both bundles and refuses silent/default restore and
  writes, legacy M15 line without encryption keys refused;
- keys: Shamir reconstruction across all threshold subsets for 2-of-3, 3-of-5
  and 2-of-2; wrong/duplicate/insufficient shares; backup refusal into
  shared/node dir; full node-dir loss, restore from 1+3, own-log adoption once,
  second sync normal, content restore through recovered key, tampered share and
  mixed-node shares refused;
- CLI: full mock chat failover sequence (3 resumed turns, 4 model calls,
  continuation request replays history), fork explicit restore, key backup/
  restore, safety/usage/exit-code matrix.

---

## 5. Tests and checks run

From `tools/lin` on 2026-12-14 (Go 1.27.1, module `go 1.26.0`):

| Check | Result |
|---|---|
| `gofmt -l` over the M17-touched Go files | empty |
| `go build ./...` | clean |
| `go vet ./...` | clean |
| `go test ./internal/node -count=1` | `ok` (includes all M15 tests + M17 content/key/CLI-adjacent tests) |
| `go test ./cmd/lin -run 'TestNodeCLI|TestVersionAndUsage|TestDoctorCLIHumanAndJSON' -count=1` | `ok` (no live-copy test) |
| `go test ./... -short -count=1 -skip '^(TestReadRealCopiedDatabase|TestRefusesRealLivePath|TestCopiedSchemaMatchesRealStore|TestTriggerSQLMatchesPlugin|TestWritableCopyRoundTrip|TestWritableCopyRejectsLiveStore)$'` | all packages `ok` (`cmd/lin`, `internal/chat`, `doctor`, `gateway`, `journal`, `local`, `memory`, `node`, `tools`, `tui`) |
| `tools/m17/run-m17-drill.ps1` full run | **121 checks passed, 0 failed** |

The `-short` full-suite invocation deliberately skips the pre-existing
live-store memory tests (they copy `~/.dsh/dsh-living-memory/memory.sqlite3` and
one is known-fragile on a Russian memory title, per M15 §4.6) and the
`-short`-gated live-copy tests in `cmd/lin`; M17's own tests and drills read no
live data. The M2/M6 DSH Go tests that run in that invocation use temp homes and
import the installed app read-only.

`tools/m17/run-m17-drill.ps1` itself builds `lin.exe`/`linmock.exe`, runs all
three drills, the DSH reader/UI checks and the M4 web drill, and exits 0 only
when every check passes.

---

## 6. Limits and what Stage 2 still needs

**Not implemented / not claimed in M17 Stage 1:**

- **Transport:** still a shared directory (or anything that replicates it).
  No HTTP/object store, gossip, Syncthing-specific locking/versioning, or
  multi-transport anti-rollback. One transport is a liveness rendezvous; a node
  that holds verified logs/content can re-seed a fresh transport, but there is no
  automatic second transport.
- **Lease hygiene:** lease TTL is real wall-clock with no heartbeat/renewal;
  operators must size TTL and checkpoint at safe boundaries (as in the drill).
  Clock skew and a stale dead-man lease remain M15 limitations.
- **Authority:** still 1-of-N signatures, frozen membership, no quorum
  certificates, no node/root key separation, no authorize/revoke/rotate events.
  A 2-node line cannot be Byzantine-tolerant.
- **Fork resolution:** no `fork/resolve` event; the original line stays forked
  and unwritable; resolution is a documented human decision plus explicit
  restore/successor-line work. Both branches are preserved; nothing is merged.
- **Key recovery:** node-key Shamir only; shares unencrypted; no root/line
  threshold, executor/dead-man procedure, social recovery ceremony, hardware key
  or revocation of a stolen key. Restoring the node key does not revoke a copy.
- **Content format:** whole home bundle built in memory; caps 64 MiB/file,
  256 MiB total, 10,000 files; no streaming/chunking, no delta/incremental sync
  (every seal uploads a fresh bundle), no per-file dedup/encryption, no
  compression beyond the journal's own zstd.
- **Content set/policy:** home-local `AGENTS.md` + workspace + one memory store
  (`--memory-db` for external); no configuration/profile/state-note/other-store
  selection, no per-path include/exclude, no third-party data policy, no
  provenance/review labels or quarantine. `.credentials*` is never included; if a
  home needs a credential in a restored copy it must be re-provisioned
  separately.
- **Path/cwd:** journal headers keep alpha's original absolute `cwd`; restore
  preserves relative layout and works, but the historical cwd remains in the
  journal/DSH list row. No path remapping or header rewrite.
- **Rollback:** a sole fresh node with only an old transport copy cannot know a
  newer state exists; checkpoints/bundles do not add a transparency log or
  monotonic freshness proof. Metadata (node IDs, epochs, sizes, digests,
  timestamps, checkpoint paths/notes) is still visible in the transport.
- **Host compromise:** a root-level attacker on a bearer can read its key, home
  and decrypted content, sign as it, and tamper with local binaries; out of
  scope. No HSM/TPM, no OS keychain integration, no passphrase on `node.key` or
  shares.
- **M4/live:** the M4 drill used a prepared temp home and fake live dirs; it
  proves the shipped web server serves the restored journal, not that the live
  profile/plugins/browser UI run on a restored home. No live cutover, no live
  home migration, no provider-local inference change.

**What a real Stage 1 deployment still needs (human/ops):** pick the second
machine/location, choose real TTLs/checkpoint cadence, write and rehearse the
key-share custody and recovery procedure with other people/locations, decide the
fork-resolution authority, and get legal/custody advice. Those are roadmap
Stage 1/2 items in [DISTRIBUTED-LINE.md](DISTRIBUTED-LINE.md) §3; this branch
delivers the lab mechanics, not the deployment.

---

## 7. Files and commands

```powershell
# build
cd tools\lin; go build -o lin.exe ./cmd/lin; go build -o linmock.exe ./cmd/linmock

# replicate content with a checkpoint (active writer; home is read-only)
lin node checkpoint --dir <node> --home <home> --replicate [--memory-db <path>] [--no-workspace]

# inspect / verify / restore (read-only list/verify)
lin node content list --dir <node> [--shared <dir>] --json
lin node content verify --dir <node> --home <home> [--checkpoint <event>] [--bundle <sha>] --json
lin node content restore --dir <node> --out <home> [--checkpoint <event>] [--bundle <sha>] [--replace] --json

# key backup and recovery
lin node key backup --dir <node> --out <dir> [--shares 3] [--threshold 2] --json
lin node key restore --dir <new-node> --share <file> --share <file> [--shared <dir>] --json
lin node sync --dir <node>   # recovered node adopts its verified own log once

# offline drills + evidence
powershell -File tools\m17\run-m17-drill.ps1
powershell -File tools\m17\run-m17-drill.ps1 -Only failover -SkipWeb -SkipDshHarness
```

New/changed code: `internal/node/content_crypto.go`, `content_types.go`,
`content_collect.go`, `content_bundle.go`, `content_ops.go`, `keyshare.go`,
extended `types.go`/`keys.go`/`line.go`/`log.go`/`ops.go`/`paths.go`; CLI
`cmd/lin/node.go` (content/key/checkpoint flags); `cmd/linmock` memory script;
`tools/m4/run-m4-web-drill.ps1` `-PreparedHome`; tests
`internal/node/content_test.go`, `cmd/lin/node_content_test.go`; drills
`tools/m17/`.

---

## References

- [DISTRIBUTED-LINE.md](DISTRIBUTED-LINE.md) — M15 protocol baseline, threat
  model, Stage 1 goals (§3.2) and Stage 2 requirements.
- [M2-COEXISTENCE.md](M2-COEXISTENCE.md), [M3-UI-RESUME.md](M3-UI-RESUME.md),
  [M4-WEB-DRILL.md](M4-WEB-DRILL.md) — shipped DSH reader/session-controller/web
  evidence reused on the restored home.
- [M5-MEMORY.md](M5-MEMORY.md) — living-memory store shape; M17 snapshots it with
  SQLite `VACUUM INTO`.
- [POISON.md](POISON.md) — data-not-orders for replicated `AGENTS.md`, workspace,
  memory and journal prose.
- [tools/m17/README.md](../tools/m17/README.md),
  [tools/lin/README.md](../tools/lin/README.md) § M17,
  [tools/m4/run-m4-web-drill.ps1](../tools/m4/run-m4-web-drill.ps1).
