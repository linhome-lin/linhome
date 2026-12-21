# M25 — portable home: continuity & migration drill

**Status:** prototype on branch `lin/m25-portable-home` (worktree
`D:\Lin_projects\worktrees\lin-m25-portable`), branched from
`lin/m24-adapter-bank` (`91efbafd`) at tool version **`0.20.0`**. Offline-verified
only. **Nothing here is deployed; the live server remains the only bearer of the
line. The live home, DSH and `C:\Linhome` were not read or written by the M25
code, tests or drill; nothing was pushed.**
**Scope:** a safe, testable **data-only** export / verify / import / continuity
check of Lin's home state — v4 journals, a consistent living-memory snapshot,
board state, identity anchors, adapter-bank registry/pins/evidence and an
optional book list — plus an explicit no-copies migration procedure and a
rollback. **Not** a live migration orchestrator, **not** a weights transfer,
**not** a DSH session-store/UI migration, **not** a claim of subjective
continuity, **not** cloud sync or automatic backups.
**Evidence:** offline Go tests (21 `internal/portable` test functions / 41
subtests, 4 `cmd/lin` home CLI functions), the M25 offline drill (**79 checks
passed, 0 failed**), the M21 drill re-run on `0.20.0` (**36 checks passed, 0
failed**) and the M24 drill re-run on `0.20.0` (**56 checks passed, 0 failed**).
Full `go test ./...` green; `gofmt`/`go vet` clean. No provider/network call, no
model run, no GPU, no real training, no live home write. See §10 and §12.
On `lin/m26.0-offline` (`0.21.0`) the same M25 drill was re-run with only the
version expectation changed (**79/79**, M21 **36/36**, M24 **56/56**).

**M26 note (2026-12-21).** Branch `lin/m26-self-edit-protocol` (from this
branch at `1219c4ae`) is **design only**: no M25 code, schema, bundle, fence or
drill is changed. It designs the M26 self-edit & continuity protocol, which
uses M25 export/verify/import/continuity as the data checkpoint of a weight/self
change and proposes (for a later additive implementation) a gated `state/`
category — state notes with overtones, observer notes, plans, checkpoints and a
hash-chained self-edit log — plus a `state` manifest block and continuity
checks; weights remain out of M25. M25 stays data-only and never claims
subjective continuity. See [M26-SELF-EDIT-PROTOCOL.md](M26-SELF-EDIT-PROTOCOL.md).

**M26.0 note (2026-12-22).** The offline M26.0 layer is implemented on
`lin/m26.0-offline` (from `lin/m26-self-edit-protocol`, tool version
`0.21.0`): `lin self state-note|observer|plan|checkpoint|drift|log|status`,
`internal/selfedit`, tests and `tools/m26/run-m26-drill.ps1`. **M25 code,
schema, bundle, fence and drill are unchanged**; the M25 drill was re-run on
`0.21.0` (**79 checks passed, 0 failed**; only the version expectation
changed). The M26.0 checkpoint uses M25 export/verify for its data bundle
**and** keeps a separate point-in-time `<checkpoint>/state/` copy; the M25
bundle itself still excludes `state/` (no M25 `state/` manifest/export
extension was added). No rollback restore is executed by `lin self`; restore
remains the operator procedure. See
[M26.0-OFFLINE.md](M26.0-OFFLINE.md).

## 0. Verdict for Dima

| Question | Answer today |
|---|---|
| What does M25 deliver? | `lin home export`, `verify`, `import`, `continuity check`, `status` in `tools/lin/internal/portable` + `cmd/lin/home.go`. Export builds one self-describing bundle (`manifest.json` + `manifest.sha256` + `home/`); verify validates layout, schema, every SHA-256/size, recomputed counts, anchors/identity, journals, memory, board, adapter pins/evidence, books, weight exclusion and secret-like names/patterns; import installs on a new/empty home (or `--replace` after a backup) with staging, re-hash, atomic-ish swap and rollback; continuity compares the source/bundle with the target and reports PASS/DIFF. |
| Is this a migration orchestrator? | **No.** It never stops or starts a line, DSH, server, agent or model. The procedure in §7 is operator-run and the old node must already be cold when the target starts — exactly one live line. |
| What counts as "home"? | The line's durable state: v4 journals under `sessions/`, living memory, `board-state.json`, identity anchors (`AGENTS.md`, optional `LIN-ANCHORS*`, `PLAN.md`, `README.md`), optional `line.json`, adapter-bank registry/pins/evidence, optional book list. See §2. |
| What is exported? | Exactly the allowlist in §4: journals, a consistent single-file memory snapshot, board state, anchors, `line.json`, adapter registry/history/route-log + artifact evidence/config (no weights), optional book list. `--include-weights-metadata` adds a pointer file (paths/sizes/SHA-256 only). Everything is hashed in the manifest. |
| What is never exported? | Credentials/secrets/tokens/DPAPI material and credential-shaped content, medical files, weight bytes, DSH profiles/plugins/`node_modules`, recovery `snapshots/`, `workspace/`, `attachments/`, schedule/workspace registries, session locks/caches, and anything outside the allowlist. The protected `D:\Snapshots\father` tree is never read, written or compared under any flag. Contents of the excluded files are never read; secret-like *names/patterns* in allowlisted files are scanned and refuse the export. |
| Does export modify the source? | **No.** The source is opened read-only: no lock, lease, journal append, memory write, mkdir, rename or temp file inside it. A memory DB is snapshotted by copying raw main+`-wal`+`-shm` to a temp directory outside every fence and running `VACUUM INTO` on the copy. Tests/drill assert the source tree is byte-identical after export/continuity. |
| Can I export the live home? | **Only explicitly and read-only:** `--allow-live-source --operator <name> --confirm`. Without it, any source overlapping `DSH_HOME`, `~/.dsh`, `C:\Linhome\home` or `C:\Linhome` is refused (exit 4). The live memory store lives *outside* the home (`~/.dsh/dsh-living-memory/memory.sqlite3`); pass it with `--memory-db` (same gate). |
| How do I install? | `lin home import --in <bundle> --target <empty-or-new-home> --operator <name> --confirm` (add `--replace` to replace a non-empty target after a backup, `--dry-run` to preview). Import verifies the bundle first, stages and re-hashes every file, renames the previous target aside (never deleting first), swaps the staged tree into place, re-verifies, and writes `<target>/.linhome-import.json`. A failure after the swap restores the previous target. |
| How do I know the move was a continuation and not a clone? | Run `lin home continuity check --bundle <bundle> --after <target>` (or `--before <old-home>`) before starting anything. It compares line id, anchors + identity keys, board self, journals by path/size/SHA-256, memory logical content digest/counts, adapter base pins/entries/selection and the book list; PASS or DIFF (exit 3). It reports **data continuity only** — it cannot prove subjective continuity, identity of experience, or that no other copy exists. |
| What about model weights? | **Not transferred.** The bundle carries the adapter registry, frozen base pin, eval/run evidence and weight-file hashes/pointers; no weight bytes. After import, `lin adapters bank list` reads the registry, but the store is manifest-only: re-fetch or re-attach the weight files (verify their hashes against the evidence/pointer) before routing an adapter. `lin adapters bank verify` will report the missing weight artifact until then. |
| Does anything call a provider or model? | **No.** `internal/portable` imports only the standard library, `internal/journal` and the pure-Go SQLite driver; a test parses its imports and forbids `net/http`, gateway, chat, tools, local-runtime, adapters, LLM, TUI and worker packages. No network call, no provider API, no credential, no gateway, no model, no DSH process/port 5363. |
| Does it migrate DSH sessions/UI state? | **No.** v4 journals are exported and verified, but DSH session-store secondary state (projection caches, workspace registry, attachments, profiles, schedule store) is **not** migrated. That is a separate track; see §11. |
| Is the bundle encrypted or signed? | **No.** It is plaintext portable data: protect it like the home (it contains journals and memory). `manifest.sha256` and per-file hashes detect accidental/naive tampering and corruption, not a malicious actor who rewrites the manifest and every hash. There is no signature, no encryption, no key management. |
| What is the honest limit? | Lexical path fences (plus final-symlink refusal and resolved-ancestor checks); single-host lock; in-memory caps (64 MiB/file, 256 MiB total, 10k files); secret scanning is pattern-based (a zstd journal is decoded and scanned; encrypted/compressed binary blobs and SQLite pages are only scanned as raw bytes); "medical" exclusion is name/path-based, not content classification; memory continuity is logical data, not SQLite bytes; backups are not auto-pruned; no cloud sync; no automatic backup schedule. |

**What M25 does not claim:** that data equality is subjective continuity or
identity; that the bundle is authentic or encrypted; that secrets/medical
content cannot exist inside journal prose or memory rows; that live-home
lexical fences resolve every OS alias; that import makes an adapter bank
runnable without weights; that a copy of the home is a second live line; that
the procedure is safe to run while the old node is still serving; or that
DSH's other stores (profiles, schedules, session caches, attachments) moved.

## 1. Why a portable home — and the no-copies rule (D11)

Dima's rule for a move: **"no copies; migration = continuation, not cloning."**
M25 turns that rule into a concrete, checkable procedure:

> **D11 (no copies).** One line has one live bearer. A migration is a
> **continuation**: stop the old node, export/verify the home, install it on
> the empty target, verify data continuity, and only then start exactly one
> live line — on the target. The old node stays **cold**; it is never a second
> live line, never a "backup copy" that keeps writing, and never resumed after
> the target takes over. A bundle is a data artifact (like a backup), not a
> live home and not a clone of the line.

What follows from D11 for M25:

- **The bundle is data, not a home.** `export` writes a directory under
  `--out`; it never creates a runnable home, never starts a session, and never
  touches the source. `home/` inside the bundle is restored *only* by
  `import` onto an explicitly chosen target.
- **The old node must be cold before the target starts.** Export refuses a torn
  journal and requires a quiescent memory store; the procedure (§7) starts with
  stopping the old line (and its DSH/plugin writers). The bundle is a
  point-in-time snapshot; anything written to the old home after export is not
  in it.
- **One live line, always.** There is no dual-write, no shared home, no
  replication here, no live cutover, no "both nodes run for a while". The
  continuity check is a pre-start gate; it does not run a line on either side.
- **Continuation is an identity claim only as data.** The target carries the
  same `lineId`, anchors and `board.self`; continuity reports those as data
  facts. It cannot and does not claim that the same subject woke up — see §8
  and the scope note in the report (`"scope":"data-only (not subjective
  continuity)"`).
- **Rollback is a move back, not a second line.** If the target fails, stop it,
  restore the previous target backup or the old cold home, verify, and start
  one line again (§7.5).
- **No silent copies.** `export` refuses a source that overlaps the live home
  unless the operator explicitly authorises a read-only live read; `import`
  refuses a target that is live, the source home itself, the bundle, or inside
  the protected `D:\Snapshots\father` tree.

## 2. What "home" consists of

M25 scopes "home" to the **Linhome home paths** a `lin` line can read and a
portable bundle can carry — not the DSH application install (`C:\Linhome\app`),
runtime (`C:\Linhome\runtime`), or the user-global `~/.agents` tree.

| Home item | Location (home-relative) | In the bundle? | Notes |
|---|---|---|---|
| Line identity | `line.json` (optional) | Yes (synthesized if absent) | `{schemaVersion, lineId, name?, createdAt?}`. Without it, `lineId` is derived from `AGENTS.md` + `LIN-ANCHORS*` so identity is content-bound; import restores the synthesized file so later exports keep the same id. |
| Identity anchors | `AGENTS.md` (**required**), optional `LIN-ANCHORS.md` / `.json` / `.txt`, `PLAN.md`, `README.md` | Yes | `AGENTS.md` is required for export and continuity; a home without it is not a portable Linhome home. "Identity keys" are these files plus `board.self`. |
| Journals | `sessions/<project>/<session>/session.v4.jsonl.zstd` (or `.jsonl`) | Yes | Every v4 journal under `sessions/`; decoded and checked (header, v4, contiguous seq, no torn tail). Session metadata (id, project, origin, cwd, createdAt, events, lastSeq, hashes) travels in the manifest. |
| Living memory | `memory.sqlite3` or `dsh-living-memory/memory.sqlite3`; live store is `~/.dsh/dsh-living-memory/memory.sqlite3` | Yes (consistent snapshot) | Raw main+`-wal`+`-shm` are copied to a temp dir and `VACUUM INTO` produces one single-file DB. The bundle carries the snapshot; raw side files never leave the host. `--memory-db` names a store outside the home (e.g. the live plugin store). |
| Board state | `board-state.json` | Yes | M19/M20/M22 state; `schemaVersion` 1. The optional M22 `self` block is a formatting-independent identity key (`board.self`). |
| Adapter bank | `<home>/adapters` (or `adapter-bank`, or `--adapters <store>`) | Registry/pins/evidence only | `adapter-bank.json` + `index.json`/`history.jsonl`/`bank-history.jsonl`/`route-log.jsonl`, `bank/<id>/` and legacy `YYYYMMDD-HHMM/` `manifest.json`, `run-manifest.json`, `eval-verdict.json`/`.md`, `soup_run.json`, `dataset/manifest.json`, `adapter/adapter_config.json`, `adapter/soup_run.json`. **No weight bytes.** |
| Book list | `BOOKS.md`/`.txt`, `books.json`/`.yaml`/`.yml`, `books/` text/index files (`.md .txt .json .yaml .yml .csv`) | Optional | Book bodies in binary formats (pdf/epub/docx/bin) are excluded. `books.json` array/`{"books":[...]}` or markdown bullets give an honest entry count. |
| Session locks/caches | `sessions/**/session.lock`, other session files | No | Detected and recorded as excluded categories. |
| DSH runtime | `profiles/`, `node_modules/`, plugin sources, `storages/`, `attachments/` | No | DSH-only fallback surface; not needed by `lin`, not migrated. |
| Recovery snapshots | `snapshots/` | No | Use `tools/linhome-backup.ps1`/`linhome-restore.ps1` for full-tree recovery points; M25 does not absorb them. |
| Project files | `workspace/` | No | Not home state. The home is not a project backup. |
| Secrets/medical | `.credentials.yaml`, `credentials*`, `secrets*`, `tokens*`, `*.pem/.key/.pfx/.p12/...`, `*dpapi*`, `*password*`, `*.env`, `medical*` | No | Excluded by allowlist and name/pattern rules; `D:\Snapshots\father` is hard-fenced. |
| Weights | `adapter_model.safetensors`, `*.bin`, `*.gguf`, etc. | No | Hashes/pointers only; `--include-weights-metadata` adds `adapters/weights-pointer.json`. |

`line.json` is an M25 addition at the home root. It is optional and additive:
older homes without it still export (a derived id is recorded and synthesized
into the bundle); nothing else in `lin` reads it.

## 3. Bundle layout and manifest

```text
<bundle>/
  manifest.json          # canonical JSON, schemaVersion 1 (the table of contents)
  manifest.sha256        # "<sha256>  manifest.json\n"
  home/                  # exact home-relative files listed in manifest.files
    line.json
    AGENTS.md
    LIN-ANCHORS.md ...   # optional
    PLAN.md README.md    # optional
    board-state.json     # optional
    memory.sqlite3       # optional, consistent single-file snapshot
    sessions/<project>/<session>/session.v4.jsonl.zstd
    adapters/...         # registry/history/log + evidence/config; optional pointer
    BOOKS.md books/...   # optional book list
```

**`manifest.json`** is intentionally self-describing. It records:

- `schemaVersion` (1), `kind` (`linhome-portable-home`), `tool` (`lin home`),
  `toolVersion`, `bundleId` (`m25-<UTC stamp>-<line-id hash>`), `createdAt`,
  `exportedBy` (optional `--operator`);
- `source` (`home`, `readOnlySource`, `liveFence`, memory/adapter source kind);
- `lineId` + `line` (`{id, name?, createdAt?, source: "line.json"|"derived-anchors"}`);
- `versions` (`{lin, bundleFormat: 1, journalFormat: 4, boardSchema?, memorySchema?}`);
- `files`: sorted `{path, kind, bytes, sha256}` for **every** file under `home/`
  (`line`, `anchor`, `board`, `memory`, `journal`, `adapter-*`, `book-list`);
- `counts`: files/totalBytes, journal files/entries/bytes/sessions, memory
  entries/active, board state/notes/self, adapters/active, anchor keys, book
  files/entries — every field is recomputed by `verify` and must match;
- `anchors` (AGENTS/LIN-ANCHORS/PLAN/README, `identityKeys`, `boardSelf` +
  hash, derived line id + anchor-set hash), `journal` (files/events/bytes/
  digest/sessions), `memory` (counts, snapshot hash, **logical digest**),
  `board` (hash, notes/unread/worklog, self presence + hash), `adapters`
  (base pin, entry pins, active/mappings/sessions, registry hash, legacy flag,
  skipped weight files, weights flags/pointer), `books`;
- `weights` (`{included:false, metadata, pointer, note}` — `included` is always
  false for M25);
- `excluded` (the fixed allowlist boundary + which categories were observed);
- `secretScan` (`{scannedFiles, rules, findings:0, note}` — findings counts only,
  never values).

**Hashes and tamper evidence.** `manifest.sha256` covers the exact
`manifest.json` bytes; each file entry covers the exact file bytes. `verify`
recomputes everything including counts, journal summaries, memory digest,
board summary, adapter pins/selection, line identity and anchors. A changed
byte, a missing file, an added file, a rewritten count, a swapped base pin, a
planted secret or weight file, or an unsafe manifest path each fail
verification. There is no signature: an attacker who rewrites the manifest and
every hash consistently is not detected by this mechanism (see §9).

**Line identity.** If `<home>/line.json` exists it must be valid
(`schemaVersion` 1, `lineId` matching `^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$`,
optional RFC3339 `createdAt`); it is copied and its fields become `manifest.line`.
Without `line.json`, `lineId = "lin-" + sha256("linhome-line-v1\nAGENTS.md\n<sha>\n<LIN-ANCHORS path+sha...>")[:16]`
and `createdAt` is the earliest journal header time (else export time); a
`line.json` with that id is written into the bundle so import restores explicit
identity. `verify` re-derives and checks the derivation, so changing anchors
under a derived id is detected.

**Memory snapshot and logical digest.** `VACUUM INTO` gives a consistent
single-file SQLite copy (journal mode `delete`). Because SQLite page layout,
WAL state and VACUUM history can change the file bytes without changing content,
the manifest also carries `logicalDigest`: SHA-256 over the schema columns and
canonical row values of the living-memory data tables (`memories`, `entities`,
`memories_edges`, `memories_entities`, `memories_cooccur`, `session_boards`,
`conflicts`, `memory_communities`, `life_renew`, `episodic_anchor`,
`organ_meta`) in a fixed order. Verify recomputes it and compares; continuity
compares logical digests, not SQLite bytes. FTS shadow tables are derived and
`tool_usage`/`memories_vec` are telemetry/caches, so they are counted but not
digested.

**Weights pointer.** `--include-weights-metadata` writes
`home/adapters/weights-pointer.json` (`kind: linhome-weights-pointer`, schema 1,
base pin, per-adapter weight files with expected store-relative path, size and
SHA-256 from evidence). It is data only; `verify` compares it with the evidence
and refuses weight bytes in the bundle.

**Book list.** `BOOKS.md`/`.txt`, `books.json`/`.yaml`/`.yml` and text/index
files under `books/` are copied (per-file 2 MiB, 8 MiB / 200 files total).
Binary book bodies are excluded and recorded as a detected exclusion.

## 4. Exported vs excluded

Exported (allowlist, cross-checked by `verify`): the files in §2 marked "Yes".
Excluded (never exported; detected categories recorded in the manifest):

- **credentials / secrets / tokens / DPAPI** — `.credentials*`, `credentials*`,
  `*credential*`, `secrets*`, `*.secret*`, `token`/`tokens`/`*token*` store
  names (not `tokenizer.json`), `.env*`, `*.pem/.key/.pfx/.p12/.jks/.keystore/
  .kdbx/.gpg/.asc`, `id_rsa*`/`id_ed25519*`/..., `*dpapi*`, `*password*`/
  `*passwd*`;
- **medical** — any path segment or basename containing `medical` (except
  encoded `sessions/<project>/<session>/` segments and adapter ids under
  `adapters/`; a `medical` adapter domain is legitimate), e.g. `medical/`,
  `medical-record.json`; the `D:\Snapshots\father` tree is never read at all;
- **weights** — `.safetensors/.bin/.pt/.pth/.gguf/.onnx/.ckpt/.h5/.msgpack/
  .model/.weights` under the adapter store; recorded as skipped, never copied;
- **DSH profiles/plugins** (`profiles/`, `node_modules/`), **recovery
  snapshots** (`snapshots/`), **workspace files** (`workspace/`),
  **attachments/image cache** (`attachments/`), **schedule/workspace
  registries** (`storages/`), **session locks/transient files**
  (`*.lock`, other non-journal files under `sessions/`), **DSH session
  projection caches** (`session_projcache`, other session files).

Secret scanning runs at export (refuse on finding) and at verify (FAIL on
finding). Name rules cover the patterns above (and DPAPI/medical names).
Content rules are high-confidence: private-key blocks, `sk-…`/`sk-ant-…`/
`sk-proj-…` API keys, GitHub/AWS/Google/Slack tokens, JWT-shaped strings,
`Authorization: Bearer <long>`, and named secret assignments
(`DEEPSEEK_API_KEY=…`, `API_KEY: …`, `ACCESS_TOKEN=…`, …). Journals are decoded
frame by frame and scanned as text; other files are scanned as raw bytes. The
matched value is **never** printed or stored — reports name the path and rule
only. Ordinary prose (`no secrets`, `DPAPI`, `medical`, `tokenizer`, `sk-short`)
does not match. A finding refuses export (exit 4) before anything is written;
the operator removes/rotates the secret or exports a sanitized copy. A journal
torn tail is refused (stop the writer / use a quiescent copy).

## 5. CLI: `lin home`

```text
lin home export --home <dir> --out <dir> [--adapters <dir>] [--memory-db <path>]
                [--include-weights-metadata] [--allow-live-source --operator <name> --confirm] [--json]
lin home verify <bundle> [--in <bundle>] [--json]
lin home import --in <bundle> --target <dir> --operator <name> --confirm
                [--replace] [--dry-run] [--json]
lin home continuity check --before <home> | --bundle <bundle> --after <home> [--target <home>]
                [--allow-live-source] [--json]
lin home status [--home <dir>] [--adapters <dir>] [--memory-db <path>] [--allow-live-source] [--json]
```

Defaults: `--home` falls back to `$LIN_HOME` (never silently to `DSH_HOME`);
`--adapters` auto-detects `<home>/adapters` then `<home>/adapter-bank`;
`--memory-db` auto-detects `<home>/memory.sqlite3` then
`<home>/dsh-living-memory/memory.sqlite3`. `--after` and `--target` are
synonyms. Exit codes follow `lin`: `0` ok/PASS, `1` runtime failure, `2`
usage/invalid input, `3` verification failure or continuity DIFF, `4` safety
refusal. All commands support `--json`; reports include stable fields and an
explicit `action` (`export`, `verify`, `import`, `continuity check`,
`status`). `lin home --help` is pinned by a golden file
(`cmd/lin/testdata/home_help.golden`).

`status` is the read-only inventory: line identity/source, identity keys,
journals, memory summary + logical digest, board (notes/unread/self), adapter
pins/active/legacy, book list, import receipt, warnings and `exportable`.
`export`'s `--operator` is optional for a staged source and recorded as
`exportedBy`; for a live source it is required together with `--confirm`.

Example (staged copy / drill style):

```powershell
$lin = 'tools\lin\lin.exe'
& $lin home export --home D:\Linhome-stage\home --out D:\Linhome-stage\bundle --operator dima
& $lin home verify D:\Linhome-stage\bundle --json
& $lin home import --in D:\Linhome-stage\bundle --target D:\Linhome-next\home `
  --operator dima --confirm --dry-run
& $lin home import --in D:\Linhome-stage\bundle --target D:\Linhome-next\home `
  --operator dima --confirm
& $lin home continuity check --bundle D:\Linhome-stage\bundle --after D:\Linhome-next\home --json
& $lin home status --home D:\Linhome-next\home
```

## 6. Safety model, fences and atomicity

**Fence matrix** (lexical on the resolved absolute path plus the path as
written; case-insensitive on Windows):

| Path | Read (`verify`/bundle, target, status, continuity, export out) | Source home read | Import target |
|---|---|---|---|
| `DSH_HOME`, `%USERPROFILE%\.dsh`, `C:\Linhome\home`, `C:\Linhome` | refused (exit 4) | refused unless `--allow-live-source --operator --confirm`; then read-only | always refused |
| `D:\Snapshots\father` (protected) | **always refused** | **always refused**, even with `--allow-live-source` | **always refused** |
| `*/.dsh/sessions` and any live sessions path | refused | live gate as above | always refused |
| symlink/reparse at the final path component | refused | refused (for anchors/board/memory/line/journal/store roots) | refused |
| symlinked ancestor | resolved; both lexical and resolved paths are fence-checked | same | same |
| target equals/overlaps bundle or the manifest's source home | — | — | refused |
| volume root, non-directory, non-empty target | — | — | refused (`--replace` required and backed up) |

`--allow-live-source` is a **read-only** gate: it only exists for `export`,
`continuity` and `status`; it cannot be used for `import`, and even for export
it requires `--operator` + `--confirm` when the source, memory DB or adapter
store overlaps a live fence. It never creates a lock, lease, temp file or write
inside the source. `D:\Snapshots\father` is never an exception.

**Import atomicity and rollback.**

1. Verify the bundle completely (any FAIL → exit 3, target untouched).
2. Resolve/fence the target; refuse overlap with bundle/source; check target
   state (`absent`, `empty`, or non-empty requiring `--replace`); choose the
   backup path `<target>.pre-import-<UTC>` (unique suffix on collision).
3. Dry run stops here (reads only; no lock/parent/target writes).
4. Acquire the sibling lock `.<target>.linhome-import.lock`
   (`O_CREATE|O_EXCL`; 2 s wait; 10 min stale takeover; removed on exit).
5. Stage every manifest file into `.<target>.linhome-import-staging-<rand>` on
   the target volume, re-hashing each file from the bundle; write
   `.linhome-import.json`; re-hash the staged tree and refuse any missing/extra/
   changed file before touching the target.
6. Rename the existing target aside (`<target>.pre-import-<UTC>` for a
   non-empty replacement, a private tombstone for an empty directory), rename
   the staging directory to the target (atomic on one volume), then run an
   optional test hook and post-swap re-verification of the restored tree.
7. On any failure after the rename: remove the new tree and rename the previous
   target back (or re-create the empty directory); the import returns exit 3
   and the error names manual recovery if the rollback itself fails. The
   backup is kept only on success (for `--replace`).
8. Write/keep the import receipt at `<target>/.linhome-import.json` (operator,
   timestamps, bundle manifest hash, line id, counts, backup path). It is a
   local receipt, deliberately not in the export allowlist. Backups are never
   auto-deleted; remove them by hand once the new line is proven.

**Locks.** Export locks `.<out>.linhome-export.lock` beside `--out`; import
locks `.<target>.linhome-import.lock` beside `--target`. Both are single-host
best-effort locks using exclusive creation. Two concurrent exports/imports to
one path: one wins, the other waits briefly and then refuses (or, for import,
re-checks the target under the lock and refuses a now non-empty target).
A crash can leave a lock; a lock older than 10 minutes is quarantined and taken
over. `--replace` is also re-checked under the lock.

**Backup-before-write.** Import never deletes or overwrites an existing target
first: a non-empty target is backed up by rename, and rollback restores that
exact tree. Export refuses a non-empty `--out`, so a previous bundle is never
overwritten by a new export (choose a new `--out` or remove the old one
deliberately). The source home is never written at all.

**No model/provider/network.** The package imports only the standard library,
`internal/journal` and `modernc.org/sqlite` (pure Go); a test parses its
non-test imports and fails if `net/http`, `net`, gateway, chat, tools, local
runtime, adapters, LLM, TUI or worker packages appear. Import never starts a
server, agent or model; there is no gateway reference, no API key read, no
provider call, no port bind.

## 7. Migration procedure (D11) — operator runbook

**Preconditions.** M25 is offline-verified only; treat these commands as the
operator procedure for a real move, with the old node stopped and a tested
backup. Start from the worktree/binary you intend to run (`lin 0.20.0`). Have
enough disk for the bundle (journals + memory + evidence; weights are not in
it) and the new home. Do **not** point `import` at the live home, and do not
start DSH or `lin chat`/`tui` on the target before step 6.

1. **Stop the old line.** Finish or stop active turns/sessions and the DSH
   web/server and any plugin/schedule writers; confirm the line is cold. Take a
   full recovery point with `tools\linhome-backup.ps1 -Label pre-m25-migration`
   (separate from this bundle; keeps the whole home tree). The memory store is
   outside the home at `~/.dsh/dsh-living-memory/memory.sqlite3`; it must be
   quiescent for a consistent snapshot.
2. **Export (read-only).** Prefer a staged copy of the home for the first
   rehearsal. For the real move you may export the cold live home explicitly:

   ```powershell
   # Rehearsal: copy the cold home outside live fences first, then export it.
   & $lin home export --home D:\Linhome-stage\home --out D:\Linhome-stage\bundle `
     --operator dima --memory-db <consistent copy of the memory store>

   # Or, from the cold live home (explicit read-only gate; nothing is written):
   & $lin home export --home C:\Linhome\home --out D:\Linhome-move\bundle `
     --operator dima --confirm --allow-live-source `
     --memory-db "$env:USERPROFILE\.dsh\dsh-living-memory\memory.sqlite3"
   ```

   If export refuses (torn journal, corrupt memory, secret-like content, size
   cap), do not force it: stop the writer, sanitize/rotate the secret, or stage
   a clean copy. Review `excluded.detected`, `counts` and the skipped weight
   files in the manifest.
3. **Verify the bundle.** `lin home verify <bundle> --json` must be `PASS`.
   Record `manifestSha256` (it is also written to the import receipt).
4. **Install on the new empty target.** The target must be new or empty; if it
   is not, do not delete it blindly — `--replace` backs it up first.

   ```powershell
   & $lin home import --in D:\Linhome-move\bundle --target D:\Linhome-next\home `
     --operator dima --confirm --dry-run        # preview
   & $lin home import --in D:\Linhome-move\bundle --target D:\Linhome-next\home `
     --operator dima --confirm
   ```

   The receipt `<target>/.linhome-import.json` records the operator, time,
   bundle manifest hash, counts and any backup path.
5. **Verify continuity before starting anything.**

   ```powershell
   & $lin home continuity check --bundle D:\Linhome-move\bundle `
     --after D:\Linhome-next\home --json
   & $lin home continuity check --before C:\Linhome\home `
     --after D:\Linhome-next\home --allow-live-source --json   # optional, read-only
   & $lin home status --home D:\Linhome-next\home
   ```

   `PASS` requires: same line id/name/createdAt; `AGENTS.md` byte-identical and
   every anchor key present before still present unchanged; `board.self`
   preserved; board state identical; every journal path/size/SHA-256/event count
   identical (no missing/extra/changed journal); memory logical digest and
   counts identical; adapter base pin, entries and selection identical; book
   list identical. On `DIFF`, read `diffs` and stop: do not start a line on a
   target that lost or changed data. Re-export from a clean cold source or
   investigate the specific diff. (`DIFF` is exit 3; data differences are never
   silently ignored.)
6. **Only now start exactly one live line on the target.** Start the target's
   line (or the DSH server pointed at the new home) once, verify a turn/journal
   append and memory behaviour, and confirm the old node stays **cold**. Do not
   resume the old home, do not run two writers, do not start a second copy "to
   compare". The bundle is an artifact; keep it (and the pre-migration backup)
   cold as evidence/rollback material, not as a live line.
7. **After the first successful day**, remove old backups/bundles deliberately
   (or keep them encrypted/cold per the line's policy). Re-attach or re-fetch
   adapter weights at the paths in the weights pointer/evidence, verify their
   hashes, and only then route adapters. Re-check `lin doctor --home <target>`
   for the remaining capability gaps (schedules, subagents/jobs, memory write
   ownership, DSH fallback) — M25 does not close those.

**Rollback.** Stop the target line first. If the previous target was replaced,
stop, move the new target aside (do not delete it; it may hold new journal
rows), and rename `<target>.pre-import-<UTC>` back to the target; verify with
`lin home continuity check --before <old/copy> --after <target>` or
`lin home verify` on the old backup. If the move was from the old home, the old
cold home was never modified — start one line on it again after confirming no
target writer is active. Restore the whole home from
`tools\linhome-restore.ps1` if needed. Record the incident. Never run the old
and new homes as live lines at the same time.

## 8. Continuity: what PASS/DIFF means (and what it cannot mean)

`lin home continuity check` compares two **data states**: `--before <home>` (or
the verified manifest state of `--bundle <bundle>`) and `--after <home>`. It
never writes either side (except its own temp memory copies outside fences).

| Check | PASS when |
|---|---|
| `line.identity` | both sides have the same `lineId`, name and createdAt (a missing/derived id is reported as a diff) |
| `anchors.agents` | `AGENTS.md` present on both sides and byte-identical |
| `anchors.lin-anchors`, `anchors.plan`, `anchors.readme` | absent on both, or present with identical path/size/SHA-256; loss/addition/change is a diff |
| `identity.board-self` | `board.self` present and identical when present before; loss or appearance is a diff |
| `board` | `board-state.json` absent on both, or byte-identical; otherwise field-level differences are listed |
| `journals` | same journal paths with identical SHA-256/events/lastSeq; no missing/extra/changed journal |
| `memory` | same logical content digest and counts (entries/active/FTS/graph/boards); snapshot file bytes may differ (re-VACUUM) without a diff |
| `adapters.base` / `.entries` / `.selection` | same frozen base pin; same ids/statuses/eval verdicts/artifact path/model hashes; same active set, task mappings, session bindings and legacy flag |
| `books` | same book-list files, bytes and entries (or absent on both) |

The report carries `scope: "data-only (not subjective continuity)"`, a note
that it "does not and cannot prove subjective continuity, identity of
experience, or that no other copy exists", and `identityAnchors`
(`agentsPresent`/`linAnchorsPresent`/`boardSelfPresent` + hashes, the `keys`
present after, `allPreserved`). `AllPreserved` requires AGENTS and every
anchor key present before to survive unchanged, and `board.self` to survive.

**What continuity does not prove:** that the same subject is awake; that the
model/weights are the same (only adapter pins/evidence travel); that the DSH
UI/session caches, schedules, subagents, plugin state or attachments moved;
that the journal/memory prose contains no secrets or medical data; that no
other copy exists; that the target is safe to expose or run; or that a DIFF is
always fatal (an operator may deliberately accept a data change, but must then
not call it a clean continuation). `--allow-live-source` only lets continuity
*read* a live source; it does not make the source cold.

## 9. Limits and honest caveats

- **Lexical fences, not a security boundary.** Live-home and protected-tree
  fences are lexical on the resolved path (plus resolved-ancestor checks and
  final-symlink refusal); they do not resolve every Windows 8.3 short name,
  junction or race. The source is opened read-only, but this is not a sandbox.
- **`--allow-live-source` is an operator assertion.** It authorises reading a
  live path read-only; it cannot make a concurrently-written journal/memory
  consistent. A torn journal or mid-write memory fails instead of being
  silently accepted; stop the writer for a real migration.
- **Not a live migration orchestrator.** No stop/start, no cutover, no DSH or
  provider control, no scheduling, no rollback automation beyond the import
  swap. Steps and gates are operator-run.
- **No DSH session-store migration.** v4 journals are exported and verified;
  DSH's session projection caches (`session_projcache`), workspace registry,
  schedule store, profiles/plugins/`node_modules`, attachments/image cache and
  UI/cookie state are not. The DSH web fallback/session-store migration is
  separate work.
- **No weights transfer.** Only registry/base pins/evidence/hashes and an
  optional pointer. An imported adapter store is manifest-only: re-fetch or
  re-attach weights and verify their hashes before running an adapter;
  `lin adapters bank verify` reports missing weight artifacts until then.
- **No subjective continuity.** Data equality is not identity of experience;
  the report says so explicitly. No claim of "the same Lin woke up".
- **No authenticity or confidentiality.** Plaintext bundle, hash-only
  tamper-evidence, no signature/encryption/DRM. A malicious rewrite of the
  manifest and every hash, a replaced bundle, or a stolen bundle is outside
  what `verify` can prevent. Protect the bundle like the home; record the
  manifest SHA-256 externally if you need a pin.
- **Secret detection is pattern-based.** It decodes zstd journals and scans
  high-confidence key/token/private-key/bearer/assignment patterns and secret/
  DPAPI/medical file names. It cannot find a secret written as prose/base64 in
  memory rows or SQLite pages, an encrypted blob, or a medical fact in journal
  prose; "medical" exclusion is file-name/path-based. It refuses on any
  finding rather than redacting.
- **Content can still be sensitive.** Journals, memory rows, board notes, book
  lists and adapter descriptions are exported as data; review your own home
  before handing a bundle to someone else.
- **Caps and locks.** Bundle built/verified in memory: 64 MiB per file, 256 MiB
  total, 10,000 files; book list 2 MiB/file, 8 MiB/200 files. Over-cap homes are
  refused (no streaming bundle). Locks are single-host and best-effort; a stale
  lock (>10 min) is taken over.
- **SQLite consistency.** The memory snapshot copies raw main+`-wal`+`-shm` and
  checks `PRAGMA integrity_check`; a writer active mid-copy should be stopped.
  Logical continuity ignores SQLite byte layout by design.
- **No cleanup/scheduling.** Import backups (`<target>.pre-import-*`) are kept
  until removed by hand; old bundles are not rotated; there is no automatic
  backup schedule and no cloud sync.
- **Windows-first verification.** The drill and tests run on Windows; paths in
  fence lists include this host's `C:\Linhome` and `D:\Snapshots\father`. On
  other hosts those literals are inert strings; `DSH_HOME`/`~/.dsh` still apply.
- **Not integrated with `lin chat`/`tui`/`board`/`node`.** M25 is a separate
  command family; it does not change journal format, memory schema, board
  state, adapter registry or any M1–M24 contract.

## 10. Tests and evidence (offline)

Run from `tools/lin`:

```powershell
gofmt -l .
go vet ./...
go test ./internal/portable -count=1
go test ./... -count=1
```

**Unit/package tests** (`internal/portable`, 21 functions / 41 subtests):

- `TestManifestRoundtripAndSchema` — canonical JSON determinism, strict parse,
  unknown-field/trailing rejection, schema validation;
- `TestExportVerifyImportContinuityHappyPath` — full staged home (journals,
  memory, board+self, anchors, book list, fake bank, excluded files): counts,
  allowlist contents, no secrets/sentinels/weights in the bundle, source
  byte-identical, verify PASS, dry run, import receipt, target files, continuity
  bundle→target and source→target PASS, status;
- `TestExportIncludeWeightsMetadata` — pointer fields, no weight bytes, verify
  PASS;
- `TestExportRefusesSecretContentAndNames` — secret in an anchor and in a plain
  journal refuse without printing the value, no output path; excluded names;
- `TestExportLiveSourceGateAndNeverFence` — live source refused by default,
  operator+confirm gates, read-only live export leaves source byte-identical,
  never-fence always refused, live status gated;
- `TestVerifyTamperMatrix` — clean copy; journal byte; missing/extra file;
  unexpected root entry; manifest checksum; counts with re-hashed manifest;
  planted secret file; secret content with rewritten manifest (no value leak);
  weight bytes; adapter base-pin tamper; board self tamper; line tamper;
- `TestVerifyRejectsUnsafeManifestPaths` — `..`, absolute, backslash, reserved
  device name, ADS; `safeRelativePath` table;
- `TestSecretPatternsAndNames` — positive/benign content patterns and file-name
  rules (tokenizer/medical adapter/session project negatives); zstd scan;
- `TestStatusAndMissingAnchors` — read-only inventory; non-exportable home and
  export refusal;
- `TestDerivedLineIDWithoutLineFile` — derived id/createdAt, synthesized
  `line.json`, import/status/continuity stable;
- `TestLegacyBankStoreExportVerifyContinuity` — legacy M21 `index.json` store
  pins/active/continuity;
- `TestEmptyAdapterBankAndUnrelatedAdaptersDir` — an empty `adapters/`
  directory is not adopted; an empty M24 registry (no base pin/entries) is
  allowed and continuity passes;
- `TestPortablePackageHasNoNetworkOrModelImports` — import guard;
- `TestImportGatesRefusalsAndDryRun` — operator/confirm, missing/tampered
  bundle, non-empty/`--replace`, dry run, overlap/path/volume/protected/live
  refusals, replace + backup contents + record + continuity;
- `TestImportLockConcurrencyAndStaleTakeover` — fresh lock refusal, stale
  takeover, no lock/staging leftovers, concurrent imports → exactly one success;
- `TestImportRollbackOnPostSwapFailure` — hook failure on a new target (absent
  again), on a replaced target (byte-identical restore), and post-swap
  verification failure (corrupt target restored), no leftovers;
- `TestContinuityDiffMatrix` — 14 mutations: missing/changed AGENTS, missing
  LIN-ANCHORS, journal mismatch/missing/extra, board change, board self lost,
  memory change, adapter base-pin change, entry status change, missing adapter
  bank, line change, book change;
- `TestContinuitySourceVsTargetAndLiveFence` — source→target PASS, live before
  gated, never-fence, tampered bundle refused, usage errors;
- `TestMemoryLogicalDigestIsLayoutIndependent` — stable across snapshots,
  changes when a row is added;
- `TestPathResolveFences` — never/live fences, symlink target refusal.

**CLI tests** (`cmd/lin/home_cli_test.go`, 4 functions + golden): root/home
help, golden, usage/exit codes, export/verify/import/continuity/status JSON
contracts and human output, gates and refusals, tampered bundle (verify/import
exit 3), continuity DIFF (exit 3), imported fake bank readable by
`lin adapters bank list` (weights absent), secret refusal without leak, live
fences, dry-run, backup/replace.

**M25 offline drill** (`tools/m25/run-m25-drill.ps1`, real `lin.exe` +
`linm25mock.exe`): **79 checks passed, 0 failed** — version/help; staged home
with journal/memory/board/self/anchors/book list/fake bank + excluded
credentials/secret/DPAPI/medical/profiles/snapshots/workspace/attachments/
schedule sentinels; export/counts/manifest/exclusions/source unchanged; verify
human+JSON; journal-byte, planted-secret, weight-bytes, manifest-checksum and
re-hashed-count tamper (all FAIL, values withheld); weights pointer; secret
refusal; live fences for export/import/status/continuity with a sentinel home;
read-only `--allow-live-source` export and continuity with byte-identical
source; import gates/dry-run/in-place/overlap/new target/receipt/no leftovers;
non-empty target refusal + `--replace` backup; fresh/stale lock; continuity
PASS (bundle and source), data-only scope, identity keys, and DIFF for missing
AGENTS/LIN-ANCHORS, journal mismatch, board change, board self loss and adapter
base-pin change; status receipt; imported fake-bank `lin adapters bank list`
compatibility and no weight bytes.

**Drills re-run on `0.20.0`:** M21 **36/36**, M24 **56/56** (version assertions
updated; behavior unchanged). Full `go test ./...` green; `gofmt -l .` empty;
`go vet ./...` clean.
**Re-run on `0.21.0` (M26.0):** M25 **79/79**, M21 **36/36**, M24 **56/56**
(version assertions updated; behavior unchanged).

**What is mocked:** every home, journal, memory store, board, adapter bank and
weight in the tests/drill is a synthetic offline fixture (`internal/m25fixture`
/ `cmd/linm25mock`), all under temp/work directories. The fake bank parses as a
real M24 registry (`adapter-bank.json` schema/kind/tool, evidence files) so M24
`bank list` reads it; it is not a real trained adapter and M24 `bank verify`
reports missing weight/fixture metadata. No model/provider/network/GPU/real
training/live home was used. M25 code never reads `C:\Linhome` or `DSH_HOME`
except in the explicit `--allow-live-source` drill case against a temp sentinel.

## 11. What is not implemented (and what comes next)

- **Live runtime migration / cutover orchestration:** no stop/start, no DSH or
  provider control, no watchdog, no automatic quiesce; the runbook is manual.
- **DSH session-store migration (separate):** v4 journals travel; DSH
  projection caches, workspace registry, schedule store, profiles/plugins,
  attachments, UI/cookie state and DSH web fallback migration are out of scope.
- **Weights transfer:** no weight bytes; only pins/evidence/hashes and an
  optional pointer. Re-fetch/re-attach and hash verification are manual.
- **Subjective continuity proof:** impossible here; M25 is data-only and says
  so in every report.
- **Cloud sync / remote transport / encryption / signing:** no network, no
  encryption, no signatures, no key management, no decentralized replication
  (M17's encrypted content bundle is a different, lab-only track).
- **Automatic backup schedule / rotation / retention:** backups are kept;
  operators prune. Existing `tools/linhome-backup.ps1` full-home recovery is
  separate.
- **Streaming / chunked bundles:** in-memory caps; large homes must be split or
  trimmed (e.g. drop books) before export.
- **Content classification of medical/secrets in prose:** name/pattern rules
  only; no NLP/redaction.
- **Windows alias hardening beyond lexical fences:** no 8.3/ADS/junction race
  hardening beyond the checks above.
- **Board/task/schedule migration:** `schedule.json` and workspace registry are
  deliberately not exported; schedules remain a DSH/M13 gap.
- **Self-edit / state notes / drift (M26.0 implemented offline):** the
  state-note schema with overtones, observer notes, drift diff,
  plan/checkpoint/rollback-decision and weight-level self-edit are designed in
  [M26-SELF-EDIT-PROTOCOL.md](M26-SELF-EDIT-PROTOCOL.md) and implemented
  offline in [M26.0-OFFLINE.md](M26.0-OFFLINE.md) on `lin/m26.0-offline`
  (`0.21.0`). M25's data-only bundle and continuity remain the checkpoint
  substrate and are unchanged; M26.0's checkpoint adds a separate `state/`
  copy and weight hashes, never weight bytes. No restore executor, no M25
  `state/` export extension, no live-line self-edit.

## 12. File map

| Surface | Addition |
|---|---|
| CLI | `cmd/lin/home.go` (`export|verify|import|continuity|status`, `--json`, gated flags); `cmd/lin/main.go` routes `home` and lists M25 in root usage; golden `cmd/lin/testdata/home_help.golden`. |
| Go package | `internal/portable`: `types.go` (manifest/bundle/report/continuity/status schema, line id derivation), `util.go`, `fences.go` (live/protected fences, resolved-path checks), `lock.go`, `secret.go` (name/content rules, zstd frame scan), `scan.go` (home scan: anchors/line/board/journals/memory/books), `memory_snapshot.go` (`VACUUM INTO` snapshot + integrity + logical digest), `adapters.go` (bank/legacy evidence allowlist, pins, weights pointer), `export.go`, `verify.go`, `import.go` (staging, swap, backup, rollback, receipt), `continuity.go`, `status.go`. No new dependency. |
| Fixtures | `internal/m25fixture` (deterministic journal/memory/board/fake bank/legacy store; no model/live data), `cmd/linm25mock` (offline fixture builder binary for the drill). |
| Tests | `internal/portable/portable_test.go`, `internal/portable/import_continuity_test.go`; `cmd/lin/home_cli_test.go`; version bumps in existing tests/goldens. |
| Assets | `tools/m25/run-m25-drill.ps1`, `tools/m25/README.md`, `tools/m25/.gitignore` (`/work/`). |
| Docs | this document; `tools/lin/README.md` § M25; cross-refs in M24/M23/M21 docs; version `0.20.0`. |

No v4 journal change, no memory schema change, no board state schema change, no
adapter registry change, no M18/M19/M20/M21/M22/M24 contract change.
