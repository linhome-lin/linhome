# M5 — memory and context for `lin`

**Status: implemented, offline-verified against a copy of the line's real store.**
Branch `lin/m5-memory`, worktree `D:\Lin_projects\worktrees\lin-m5-memory`, base
`lin/local-go` (`ca09dd48`).

**Goal.** Let the own harness `lin` live with the same memory the line already has:
read the shipped `dsh-living-memory` SQLite store for prompt injection and search,
write entries the plugin can still read, and keep the plugin's schema contract intact
— without writing the live home and without provider spend.

The plugin itself is the source of record for the contract. Its data lives in
`~/.dsh/dsh-living-memory/memory.sqlite3` (WAL, FTS5, `memories_fts` + triggers) and
its behavior is implemented in `D:\Lin_projects\_plugins\dsh-living-memory`
(`core.cjs`, `read.cjs`, `inject.cjs`, `tools.cjs`). Everything below was derived from
those files and from a read-only copy of the real database, not from prose.

---

## 1. What was built

New package [`tools/lin/internal/memory`](../tools/lin/internal/memory) (pure Go
over SQLite) and its wiring into `lin chat`:

| Area | Implementation |
|---|---|
| Driver | `modernc.org/sqlite` (pure-Go translation of SQLite 3, FTS5 enabled), no CGO |
| Default open | **read-only** (`file:...?mode=ro`); writes need an explicit read-write open |
| Live-path fence | `Open` refuses the live plugin database (`$DSH_HOME`, `~/.dsh`, `C:\Linhome`) in every mode — read *copies* only |
| Schema handling | detects tables/columns, tolerates older/newer plugin schema generations, never rewrites an opened store |
| Fresh schema | writable open of a missing file creates the plugin's current DDL (tables, indexes, FTS table, all three triggers) verbatim |
| Tokenizer | registers the plugin's SQL function `legion_bigram` on the Go connection, so the plugin's FTS triggers fire; Go approximation = CJK bigrams + lowercased ASCII words (see limits) |
| Reading | `Stats`, `List`/timeline, `Get` (+entities, +edges in both directions), `Board`, `Search`, `BuildInjection` |
| Search | FTS5 `bm25` over the plugin index + one graph hop (`memories_edges`) + `LIKE` fallback, fused by score; space/type/status/expiry filters |
| Writing | one `memories` row with the plugin's required columns and `checksum = sha1(ts+title+content)[:12]`; `source` anchoring; `event_at`/`valid_to` format gates; `ttl_days`→`valid_to` + `stale_state='ttl'`; fact `+30d` lifecycle default; `essential` flag; `relatedIds` edges (weight 1.0, `manual:` group, upsert); `closeTargetId` todo closure; same-space write gate; same-text 24h duplicate gate; minimal credential-shape reject |
| Injection | compact block (default cap 4096 bytes): core/essential → open todos → recent → this session's board → graph anchors; hard byte cap with truncation marker; `{{` neutralized |
| Tool | `memory` action tool: `search`, `get`, `timeline`, `stats`, `board`, and `write` **only when `--memory-write`** |
| CLI | `--memory-db`, `--memory-write`, `--memory-space`, `--memory-inject-bytes`; default store = `<home>/memory.sqlite3` when present |

The plugin's own `memory`/`memory_write` tools are untouched: both implementations
share the same database file contract, not the same code.

How the pieces fit in one turn:

```text
lin chat --memory-db <copy.sqlite3>
  └─ memory.Open(read-only) ── Stats/List/Board ── BuildInjection ──┐
                                                                    ▼
                                       system prompt: … ## Living memory (read-only injection) …
  └─ tools.Registry + memory tool ── model calls ── memory search/get/timeline
```

---

## 2. Contract compatibility

### Schema

The schema lin creates for a fresh writable store is the current plugin schema:
`memories` (22 columns), `entities`, `memories_entities`, `memories_edges`
(+2 partial indexes), `memories_cooccur`, `organ_meta`, `session_boards`,
`conflicts`, `memory_communities`, `life_renew`, `memories_vec`, `tool_usage`,
`episodic_anchor`, the `memories_fts` FTS5 virtual table and the three
`memories_fts_*` triggers. Parity is asserted by tests:

- `TestCopiedSchemaMatchesRealStore` — every table, trigger, index and `memories`
  column in a real copied store exists in the lin-created store;
- `TestTriggerSQLMatchesPlugin` — trigger bodies are identical after whitespace
  normalization.

A writable open of an existing plugin store only INSERTs rows. Lin does not run
`ALTER` migrations on someone else's database; missing optional columns are
projected as constants on read and omitted from the INSERT on write. A plugin opening
a lin-created store still runs its own `ensureFts` migration path (idempotent).

### Status, expiry, space (documented rules, as implemented)

- **Status**: retrieval uses `status = 'active'` (the plugin's main path). Timeline
  can select `active|aged|merged|deleted|done`. `essential` entries are the core seat.
- **Expiry (event axis)**: an active row with `valid_to <= now` is excluded from
  search/injection (the plugin's hard filter). `now` is the line's fixed
  **+08:00** wall clock (`YYYY-MM-DDTHH:mm+08:00`), compared as a string — so a
  date-only `valid_to` on the current day already counts as expired, exactly like the
  plugin. `lin` therefore uses the same clock even when the host runs in another
  timezone.
- **Space**: with `--memory-space <own>`, injection and search read
  `<own> + global`; without it, all spaces (each line tagged with its space). Writes
  are gated like the plugin when `--memory-space` is set: own space only, `brain` /
  `memory-organ` anywhere, plus the documented `global` dispatch-todo exception
  (`交办：`/`呈裁：`). Known spaces = the 9 built-ins ∪ spaces already present in the
  store.
- **Timestamps**: `ts` is the plugin's minute stamp `YYYY-MM-DDTHH:mm+08:00`;
  `event_at`/`valid_to` accept `YYYY-MM-DD[THH:mm]`.

### Write shape (what a plugin reader will see)

`ts`, `type` ∈ {fact, decision, todo, lesson}, `title`, `content`, `space`,
`source` (system-prefix whitelist or `session:<sid>`/`handwrite`), `status=active`,
`checksum`, `event_at`, `valid_to`, optional `stale_state='ttl'`, optional
`essential=1`. `promptSafe` breaks `{{`/`}}` template references on write (the plugin
does the same). FTS is filled by the plugin's own trigger.

---

## 3. Driver choice: `modernc.org/sqlite` vs C SQLite

The task asked to prefer the pure-Go driver to keep `lin` CGO-free and portable.
That choice is implemented and documented here with its cost:

| | `modernc.org/sqlite` (chosen) | `mattn/go-sqlite3` (rejected) |
|---|---|---|
| CGO | no | yes (mingw on Windows, gcc elsewhere) |
| Cross-build | `CGO_ENABLED=0` works for every target | needs a per-target C toolchain |
| Artifact | one Go binary | one Go binary + C runtime link |
| Cost | generated Go translation of SQLite is large: ~130 MB of sources / 2,087 vendored files if vendored; ~84 MB module zip downloads; `lin.exe` grows to ~18 MB; slower raw throughput than C SQLite | small module, faster, but breaks the "one portable binary" property |
| SQLite version | 3.5x with FTS5, JSON1, RTREE etc. enabled | configurable via build tags |

Measured on this host (offline, no provider spend):

```
CGO_ENABLED=0 go build ./cmd/lin
  windows/amd64  18.41 MB
  linux/amd64    18.26 MB
  darwin/arm64   17.34 MB
```

**Vendoring decision.** `tools/lin` used to vendor `klauspost/compress` so the build
worked without network. Vendoring the memory driver would add ~130 MB of generated
sources (≈6× the current tracked vendor tree) to the repository, so the module no
longer vendors: `tools/lin/go.sum` pins exact hashes and a fresh checkout needs one
`go mod download` (network) before going offline. Runtime and tests make no network
call; after the download the suite is fully offline.

---

## 4. Evidence (offline, copy-only)

All commands run in `D:\Lin_projects\worktrees\lin-m5-memory\tools\lin`; the live
home and the live DSH port were never touched.

### 4.1 Read of a copied real database

`TestReadRealCopiedDatabase` copies
`C:\Users\DmSh\.dsh\dsh-living-memory\memory.sqlite3(+ -wal, -shm)` into `t.TempDir()`,
opens it read-only and exercises every read path. Observed on the acceptance run:

```
real copy: 31 active / 31 total FTS rows / 55 entities / 60 edges / 4 spaces
search "lin": 5 hits, mode fts+edge, first #25 "上下文压缩锚：2ddaf627 第 3 次压缩"
get #31: 0 entities, 1 edges
injection: 1162 bytes, 4 items, truncated=true   (cap 1200)
```

Also proven: the copy's bytes are unchanged after the read-only session
(SHA-256 compare), `Write` on it returns `ErrReadOnly`, and `Open` on the live path
returns `ErrLivePath` for both read-only and read-write modes
(`TestRefusesRealLivePath`, `TestWritableCopyRejectsLiveStore`).

### 4.2 Write round-trip on a copy of the real store

`TestWritableCopyRoundTrip`: open a writable copy, insert one fact, read it back via
`Get` and `Search`, reopen read-only, and confirm all original plugin rows are still
present plus exactly one new row. The write goes through the plugin's real triggers
and FTS index.

### 4.3 The shipped plugin's stack can still open a lin-written store

`TestPythonCanOpenAndWriteLinDatabase` uses an independent SQLite implementation
(Python's `sqlite3`, the same file format as the plugin's `node:sqlite`):

```text
python opened the lin store: 20 tables, 3 triggers, 2 FTS rows; plugin-sim insert id 3 indexed
```

It checks: `PRAGMA integrity_check == ok`, all three FTS triggers present,
`journal_mode == wal`, every inserted row has non-empty required columns,
`checksum == sha1(ts+title+content)[:12]` for every row, `memories_fts` row count,
`MATCH` on a lin-written row, then simulates the plugin's open path on a throwaway
copy (`PRAGMA journal_mode=WAL` + `ensureFts` migrations + trigger recreation +
`legion_bigram` registration) and INSERTs a row through the real trigger.

`TestNodeCanOpenLinDatabase` does the same read-only open through Node's own
`node:sqlite` (the module the plugin uses):

```text
node:sqlite opened the lin store: 1 memory rows, 1 FTS rows, first #1 "node can read this row"
```

### 4.4 `lin chat` wiring

- `TestChatInjectsMemoryBlockAndRegistersTool` — the injected block reaches the
  system prompt, the wire request, the durable `system/message` row, and the `memory`
  tool appears in the request tools.
- `TestMemoryToolSearchReachesTheModel` — a scripted `memory search` tool call
  returns hits in the durable `tool/result` and the model receives it next step.
- `TestMemoryWriteDisabledUnlessFlag` — write is a model-facing
  `MEMORY_READ_ONLY` error without `--memory-write`, and the store is unchanged.
- `TestMemoryWriteEnabledRoundTrip` — with `--memory-write`, one `memory write`
  call lands a plugin-schema row readable through search after reopen.
- `TestMemoryInjectionCapHoldsInSystemPrompt` — a 300-byte cap holds, with the
  truncation marker, in the assembled system prompt.
- `TestChatRefusesLiveMemoryPath` — the live path is refused at `New` with a clear
  error.
- `TestChatMemoryWritesIntoRealCopy` (CLI, `cmd/lin`) — the full acceptance turn:
  copy the real plugin store into a temp home, run `lin chat --memory-db <copy>
  --memory-write` with a scripted model that calls `memory write`, then reopen the
  copy read-only and find the row; the same CLI refuses the live path.
- CLI tests (`cmd/lin/memory_cli_test.go`) cover flag validation, the default
  `<home>/memory.sqlite3` attachment, `--memory-write` creating a fresh schema, and
  the live-path refusal through the real `lin chat` entry point.

### 4.5 Gate

```powershell
cd tools\lin
gofmt -l .        # empty
go vet ./...      # clean
go test -count=1 ./...
```

Result on the acceptance run: `cmd/lin`, `internal/chat`, `internal/gateway`,
`internal/journal`, `internal/local`, `internal/memory`, `internal/tools` all `ok`
(0 failures). The real-database tests skip automatically when the live store is not
present, like the M0/M2 real-journal drills.

---

## 5. Limits (honest)

**Retrieval quality**
- No vector channel, no online rerank, no co-occurrence statistics, no
  Personalized PageRank, no decay/reinforcement curves. Search is
  FTS5(bm25) + one-hop graph edges + `LIKE` fallback — a useful subset, not the
  plugin's seven-signal hybrid rank. Ranking numbers are not comparable to the
  plugin's.
- The Go tokenizer approximates the plugin's jieba+Porter2 tokenizer: CJK bigrams and
  lowercased ASCII words are reproduced, jieba words longer than two characters and
  English stems are not. Consequences: lin-written rows are slightly easier to miss
  for plugin queries that only match a stem/jieba token, and plugin-written rows can
  be slightly harder for lin to hit with a stem query (raw tokens still hit). Never
  rebuild a plugin FTS index from lin; only append.
- FTS matching is literal token overlap; there is no query expansion, no spoken
  prefix generation, no entity hop injection beyond the one edge hop.

**Write-side behavior not ported**
- No extraction, no nightly patrol, no dedupe/merge/conflict detection, no
  decay/aging, no snapshots, no telemetry rows, no `organ_meta` bookkeeping, no
  source-space gate resolution from a working directory (lin takes an explicit
  `--memory-space`).
- No plugin guard-rules engine: lin only rejects obvious credential shapes; the
  plugin's layered rules, closure gate and topic-duplicate soft warnings are not
  reproduced. The 24h same-text reject and space gate are implemented.
- No `read_episodic`/`read_evolution`/`stats` parity, no `renewTargetId`, no
  board writes.

**Storage behavior**
- A read-only open of a WAL-mode store may create `<db>-wal`/`<db>-shm` next to the
  file it reads (SQLite behavior). For copies that is harmless; the live home is
  never touched because the live path is refused. A copy on truly read-only media
  needs the WAL side files absent/checkpointed.
- `valid_to` uses the plugin's string-compare semantics; a date-only stamp expires at
  the start of its day (documented quirk kept for compatibility).
- Schema upgrades are the plugin's job. Lin adapts reads to missing columns and omits
  them from writes; it does not migrate.
- `lin` does not detect new plugin spaces registered as empty module directories
  (no rows); spaces with rows are discovered.

**Compaction (M6)**
`lin chat` currently has no context compaction at all; the memory block is a fixed
cap (4096 bytes by default) and the rest of the context is the raw transcript. M6
must add: a compaction policy (when to trigger by token pressure), a summary
turn/record format compatible with the journal, preservation anchors (facts that
survive compaction — the plugin's `LEGION_COMPACT_BRIDGE` idea), and the handover
between compacted summary + injected memory + fresh turns. The injection block
built here is the natural place to carry those anchors; nothing about it assumes the
transcript is unbounded.

**Delivered by M6** on branch `lin/m6-compaction`: see
[docs/M6-COMPACTION.md](M6-COMPACTION.md). The policy, the DSH-compatible compaction row
sequence, the verified pre-compaction restore point, and the compacted-surface resume are
implemented; the memory injection block stays in the rebuilt system prompt and therefore
survives compaction (covered by `TestAutoCompactionKeepsMemoryInjection`).

---

## 6. How to rerun

```powershell
cd D:\Lin_projects\worktrees\lin-m5-memory\tools\lin
go test -count=1 ./internal/memory/ -v      # schema, search, injection, real-copy, plugin-compat
go test -count=1 ./internal/chat/ -run Memory -v
go test -count=1 ./cmd/lin/ -run "TestChatMemory" -v
go test -count=1 ./...                      # full M0–M5 gate
```

Useful environment variables:
- `LIN_LIVE_MEMORY_DB` — override the real-store path used by the conditional tests
  (defaults: `$DSH_HOME/dsh-living-memory/memory.sqlite3`, then
  `~/.dsh/dsh-living-memory/memory.sqlite3`; tests skip when absent).
- Tests never write the live path: `Open` refuses it, and every real-store test
  copies the file into `t.TempDir()` first.

---

## 7. Safety summary

- live home: never written, never opened; the safety fence is test-enforced
  (`TestOpenRefusesLivePaths`, `TestRefusesRealLivePath`,
  `TestWritableCopyRejectsLiveStore`, `TestChatRefusesLiveDatabase`).
- provider spend: none; the whole M5 suite is offline (mock Messages endpoint, no
  embedding/rerank/extraction calls).
- copies only: every real-store interaction reads a temp copy and asserts the copy's
  hash is unchanged after read-only use.
- no schema rewrites of an existing store: lin only appends rows.
