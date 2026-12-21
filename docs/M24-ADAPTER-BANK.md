# M24 — the adapter bank + deterministic router

**Status:** prototype on branch `lin/m24-adapter-bank` (worktree
`D:\Lin_projects\worktrees\lin-m24-bank`), branched from `lin/m23-integration`
(`6661c459`) at tool version **`0.19.0`**. Offline-verified only.
**Scope:** a safe, testable multi-adapter layer on top of the M21 adapter factory:
several eval-gated LoRA adapters for **one frozen base**, explicit task/session
routing, one adapter (or the base) per request, rollback and a runtime-config
export hook. **Not** true MoE expert insertion, **not** learned routing, **not**
multi-adapter loading, **not** adapter merging, **not** real 48 GB training and
**not** wired into `lin chat`/`lin board` or a live home.
**Evidence:** offline Go tests + fake-Soup CLI/package end-to-end tests + the
M24 offline drill (**56 checks passed, 0 failed**) and the M21 drill re-run on
`0.19.0` (**36 checks passed, 0 failed**). No real Soup run, GPU, provider call,
network call, live home or live DSH was touched. See §9 and §11.

**M25 note (2026-12-20).** Branch `lin/m25-portable-home` (from this branch at `91efbafd`, tool
version `0.20.0`) adds the M25 portable home (`lin home export|verify|import|continuity|status`)
as a separate command family; M24's bank commands, registry `adapter-bank.json`, history/route
logs, locks, router precedence and legacy M21 migration are unchanged. M25 carries the bank's
registry, frozen base pin, eval/run evidence and weight-file hashes as **data-only pins/pointers**
in a portable bundle — never weight bytes — and can verify/compare them; an imported store is
manifest-only until weights are re-attached. On `0.20.0` the M24 drill still passes **56 checks**,
the M21 drill **36 checks** and the new M25 drill **79 checks**; the M24 drill was re-run on
`0.20.0` with only its version expectation updated. See
[`M25-PORTABLE-HOME.md`](M25-PORTABLE-HOME.md).

**M26 note (2026-12-21).** Branch `lin/m26-self-edit-protocol` (from
`lin/m25-portable-home` at `1219c4ae`) is **design only** and changes nothing in
M24: the M26 self-edit & continuity protocol places M21/M24 candidates under a
plan/checkpoint/single-line-trial/drift/rollback gate. M24 bank/router/gates
remain as built; weight bytes stay out of M25/M26 data bundles. See
[`M26-SELF-EDIT-PROTOCOL.md`](M26-SELF-EDIT-PROTOCOL.md).
**M26.0 note (2026-12-22).** The offline M26.0 layer is implemented on
`lin/m26.0-offline` (tool version `0.21.0`): `lin self` state notes/observer/
plan/checkpoint/drift/log/status + tests + drill. **M24 bank/router/gates and
schemas are unchanged**; the M24 drill passes **56 checks** on `0.21.0` (only
the version expectation changed). M26.0 records M24 adapter pins in the
generation/checkpoint and never copies or edits weight bytes. See
[M26.0-OFFLINE.md](M26.0-OFFLINE.md).

## 0. Verdict for Dima

| Question | Answer |
|---|---|
| Is there a working multi-adapter bank or only a design? | A working prototype: `lin adapters bank add\|import`, `list`, `show`, `activate`, `deactivate`, `route`, `export`, `rollback`, `remove`, `verify`, `eval`, `status` in `tools/lin/internal/adapters/bank_*.go` and `tools/lin/cmd/lin/adapters_bank.go`. It stores eval-gated LoRA adapters for one frozen base, routes one request to one adapter (or base) deterministically, and exports a worker config. |
| Does it replace the M21 factory or change M21 commands? | **No.** M21's `build-dataset`/`train`/`eval`/`promote`/`rollback`/`list`, its `index.json`, version directories, fences and operator gates are unchanged. The bank is an additive layer in the same store: `adapter-bank.json`, `bank/<id>/`, `bank-history.jsonl`, `route-log.jsonl`. |
| Is this true MoE / expert insertion? | **No.** The base model is frozen and untouched; adapters are external LoRA patches (skills/style/behaviour), not expert layers or gates inside the network. MoLE (mixture of LoRA experts with a learned gate) is named as later research in §10, not implemented. |
| Does it change weights or the live home by itself? | **No.** `route`/`export` only return a decision/path; nothing loads an adapter, merges into base weights, starts a server or edits a live route. All writes stay under an explicit `--store` outside live homes; the live home fences and operator `--operator`/`--confirm` gates are inherited from M21. |
| What was actually run? | `gofmt -l .`, `go vet ./...`, full `go test ./... -count=1` (green), the new M24 offline drill (56 checks; fake Soup + sentinel fake `DSH_HOME`) and the M21 drill re-run (36 checks). `internal/adapters` coverage 76.6% (46 test functions / 65 cases incl. subtests). |
| What is mocked? | Every adapter and exam in the evidence is produced by the offline fake Soup runner (`cmd/linm21mock`) with the demo dataset and scripted oracle/bad responses. No 48 GB run, no real adapter was trained/evaluated/promoted for M24, and no real multi-adapter serving was exercised. The bank/gates/router/rollback/lock/migration code paths are real. |
| What must not be claimed? | That the bank improves model quality; that a keyword heuristic is semantic routing; that adapters cannot interfere; that 4-bit/2-bit serving compatibility is proven; that `route` is a serving runtime (it returns a path); that hashes prove behavioural equivalence or safety; that the 0.5B smoke says anything about 7B Stage 3 quality; that `--confirm` is a sandbox. |

## 1. Why an adapter bank — and why not full text parity or MoE

### 1.1 The idea

M21 answers "how does the line get *one* self-adapter safely?" (curated
episodes → sanitized dataset → pinned QLoRA run → M14-subset exam → immutable
store → rollback). M24 answers the next question: if the line can have
**several** skills — self/identity, medical knowledge style, code habits, a
specific domain — how do we keep them separate, route to one, and stay safe?

The bank is deliberately **not** one bigger adapter trained on everything. A
single "self + medical + code" adapter blurs the exam gate (what failed? which
skill regressed?), makes rollback coarse (rolling back code also rolls back
identity), and encourages mixing facts into weights. A bank keeps each skill in
its own eval-gated, hash-verified, rollback-able LoRA artifact and selects at
most one per request.

### 1.2 Full text parity is the wrong tool for this

"Full text parity" (making the base's raw text behaviour match the line's
voice/format) is a different objective from "an expert about a domain":

| | Full text parity / base fine-tune | Adapter bank (M24) |
|---|---|---|
| What changes | The base itself (continued pretraining / full fine-tune / merged weights) | An external LoRA per skill, base frozen |
| Cost | Large; needs data and GPU time for every iteration; 7B full FT is out of reach on 48 GB | Small QLoRA adapters (M21: ~80 MB expected for 7B 7-module r=16; 8.84 MB for the 0.5B smoke) |
| Rollback | Restore an entire base checkpoint | Move one selection pointer / keep every artifact |
| Audit | One big change; hard to attribute a regression | Per-adapter exam + hashes + provenance + history |
| Facts | Tempting to bake facts into weights (unsearchable, unversioned, un-correctable) | Facts stay in the journal/DB/notes; weights carry style and practised skills |
| Multi-skill | Everything interferes in one weight set | Separate artifacts; one active per request; interference still possible behaviourally but isolated by construction |
| Safety gate | One eval for everything | Per-adapter eval gate; a failing skill is rejected without poisoning others |

M21 already fixed the memory model: **the durable self is the journal and the
memory database; weights are a replaceable skill layer** ([M21 §2](M21-ADAPTER-FACTORY.md)).
M24 keeps that contract and adds only selection. In particular:

- **Base frozen.** Every adapter in a bank must match the same base model and
  pinned revision; the bank refuses a second base or an adapter whose evidence
  points at another base. A base upgrade is a new bank (split per base), not an
  in-place mix.
- **Adapters = LoRA skills.** Style, format discipline, anchors, task habits and
  reviewed domain behaviour belong in the adapter. Facts, decisions, memories
  and state stay in the journal/memory/notes — an adapter never becomes the
  record of what happened.
- **One active adapter per request.** No auto-merge, no stacking, no
  "top-2 adapters" composition. Composition rules are §6.1.

### 1.3 Why not true MoE expert insertion

A real MoE replaces/extends layers with expert feed-forward blocks and a gate
inside the model; "expert about self" would mean a learned gate routes tokens or
requests to an expert's weights. That is a different architecture and training
project:

- it cannot be built from M21's QLoRA artifacts without changing the base
  architecture and training the gate;
- it needs router training data, a quality metric and a new eval gate;
- it multiplies serving complexity and quantization interactions (4-bit/2-bit
  base + multiple LoRA experts + gate/load-balancing);
- a learned gate can silently pick the wrong expert, which is harder to audit
  than an explicit task tag.

M24 is **not** that. It is an *external* router: a deterministic selection of
one LoRA adapter (or base) before inference. The "mixture" is at the request
level and operator-controlled. A 7B MoLE experiment is a later research step
(§10.2), not a claim of this milestone.

## 2. What was added

| Surface | Addition |
|---|---|
| CLI | `lin adapters bank <add\|import\|list\|show\|activate\|deactivate\|route\|export\|rollback\|remove\|verify\|eval\|status>` (`cmd/lin/adapters_bank.go`); M21 commands unchanged. Root and adapters help list the bank. |
| Go package | `internal/adapters`: `bank_types.go` (model/validation), `bank_evidence.go` (run/eval evidence helpers), `bank_load.go` (load + legacy migration + history/route-log readers), `bank_verify.go` (structure/history/artifact/eval/base verification), `bank_add.go` (import + immutable bundle), `bank_ops.go` (activate/deactivate/remove/rollback/status/list/show), `bank_router.go` (route/export/heuristic/log), `bank_eval.go` (re-run exam), `bank_lock.go` (mutation lock + history append). No new Go dependency. |
| Assets | [`tools/m24/heuristic-keywords.json`](../tools/m24/heuristic-keywords.json) (the documented keyword table, pinned by a Go test), [`tools/m24/run-m24-drill.ps1`](../tools/m24/run-m24-drill.ps1), [`tools/m24/README.md`](../tools/m24/README.md). M21 assets and exam are reused unchanged. |
| Tests | `internal/adapters` +17 test functions / +29 cases (13 heuristic subtests) → **46 functions / 65 cases**; `cmd/lin` +4 bank CLI functions (help/usage, end-to-end, fences/gates, help golden). Full `go test ./...` green; `gofmt`/`go vet` clean. |
| Evidence | M24 offline drill **56 checks passed, 0 failed**; M21 drill re-run at `0.19.0` **36 checks passed, 0 failed**; `internal/adapters` coverage **76.6%**. |
| Version | `lin 0.19.0` (`internal/journal/util.go`), new M21/bank manifests record `0.19.0`; old `0.15.0`/`0.18.0` artifacts remain readable (nothing compares `toolVersion`). |

No v4 journal change, no node event-log change, no board state schema change,
no M18 worker protocol change. No new dependency.

## 3. Data model and registry

### 3.1 Store layout (additive)

```text
<store>/
  index.json                      # M21 selection pointer (unchanged)
  history.jsonl                   # M21 promote/rollback history (unchanged)
  YYYYMMDD-HHMM/                  # M21 immutable version dirs (unchanged)
    manifest.json
    run-manifest.json
    eval-verdict.json
    eval-verdict.md
    adapter/...
  adapter-bank.json               # M24 registry (additive)
  bank-history.jsonl              # M24 append-only state-change history
  route-log.jsonl                 # M24 append-only routing decision log
  bank.lock                       # transient mutation lock (exists only during a mutation)
  bank/<id>/                      # M24 immutable bank-owned artifact bundle
    manifest.json                 # BankArtifactManifest
    run-manifest.json             # copied + hash-verified from the training run
    eval-verdict.json             # copied + hash-verified from the eval evidence
    adapter/                      # copied + hash-verified adapter files
```

- The default store can be an existing M21 store; `bank/` and the JSON/JSONL
  files are ignored by all M21 commands.
- `adapter-bank.json` uses **store-relative** artifact paths (`bank/<id>`,
  `<version>`) and no absolute store path, so the store directory can be moved
  or backed up as a unit. Informational provenance (`runDir`/`evalDir`) may
  contain local paths; integrity checks use hashes and store-relative paths, not
  those paths.
- Bank-owned artifact directories are write-once: `add` refuses an existing id
  or an existing `bank/<id>/`; nothing rewrites an existing bundle. `remove`
  deletes only a bank-owned bundle after re-verification (and never an M21
  version directory).

### 3.2 `adapter-bank.json`

```json
{
  "schemaVersion": 1,
  "kind": "linhome-adapter-bank",
  "tool": "lin adapters bank",
  "toolVersion": "0.19.0",
  "createdAt": "2026-12-19T08:00:00Z",
  "updatedAt": "2026-12-19T08:05:00Z",
  "base": {
    "model": "Qwen/Qwen2.5-0.5B-Instruct",
    "revision": "7ae557604adf67be50417f59c2c2f167def9a775",
    "hash": "7ae557604adf67be50417f59c2c2f167def9a775",
    "revisionSource": "hub_commit",
    "fingerprint": "sha256('linhome-base-v1\\n' + model + '\\n' + revision)"
  },
  "adapters": [ /* BankAdapter entries, insertion order */ ],
  "mappings": { "self": "self-v1", "code": "code-v1" },
  "sessions": { "sess-123": "self-v1" },
  "sequence": 6,
  "migratedFrom": { /* only when a legacy M21 store was materialised */ }
}
```

- `base` is the **frozen base pin**. `model` is the base model id; `revision`
  (and its alias `hash`) is the pinned base revision from `soup_run.json` (a
  commit/revision identifier); `fingerprint` is a derived identifier over
  model+revision. **No local base weights are hashed or downloaded by M24.**
  See §6.4 for what a hash does and does not prove.
- `mappings` is the explicit **task tag → adapter id** table. `sessions` is the
  explicit **session id → adapter id** table. Every target must be an existing
  **active** adapter; `verify` and every structural load check this.
- `adapters` are stored in insertion order. `sequence` is the number of
  `bank-history.jsonl` events written; `verify` cross-checks it.
- `schemaVersion`/`kind`/`tool` identify the file; `toolVersion` is
  informational and is **not** compared on load, so banks written by an older
  `lin` keep loading (same policy as M21 manifests).

### 3.3 Adapter entry (`BankAdapter`)

| Field | Meaning |
|---|---|
| `id` | lowercase id `[a-z0-9][a-z0-9._-]{0,63}`, not `base`; unique; also the artifact directory name |
| `name` | human name (1..80 runes) |
| `description` | optional one-line description (≤512 runes) |
| `domain` / `domains` | primary domain tag and full list (1..8 tags, e.g. `self`, `code`, `medical`, `legacy`); `domain` must be `domains[0]` |
| `status` | `candidate`, `active`, `archived`, `rejected` |
| `base` | `{model, revision, hash, revisionSource, fingerprint}`; must equal the bank pin |
| `method` | `qlora` (the only accepted method) |
| `rank` | LoRA rank `r` (must equal `lora.r`) |
| `lora` | `{r, alpha, dropout, targetModules}` — explicit 7-module set from M21 |
| `datasetHash` | SHA-256 of the training dataset (`sft.jsonl`); also in `dataset`/`hashes` |
| `dataset` | `{manifestSha256, trainSha256, valSha256, sftSha256, trainRows, valRows}` |
| `createdAt` / `updatedAt` | bank import time / last registry status or binding change (RFC3339 UTC) |
| `eval` | `{verdict, passed, verdictSha256, evalDir, examName, examVersion, examSha256, combinedExamSha256, safetyScore, m14Score, overallScore, safetyPassed/Total, m14Passed/Total, overallPassed/Total, holdoutLoss, reasons, evaluatedAt}` |
| `run` | `{runId, runDir, profile, mode, hardware, worker, operator, soupVersion, soupRunId, seed, epochs, plannedSteps, actualSteps, trainLoss, holdoutLoss, createdAt, finishedAt}` |
| `artifact` | `{path, adapterPath, manifestPath, manifestSha256, files:[{name, sha256, bytes, required}]}`; paths store-relative |
| `hashes` | adapter model/config/soup_run, run manifest, eval verdict, dataset manifest/train/val/sft, config, plan and artifact manifest SHA-256s |
| `manifestVersion` | per-artifact manifest version (`1`; legacy M21 versions use the M21 version manifest schema `1`) |
| `provenance` | `{source: "m21-run"\|"m21-store", operator, runDir, evalDir, m21Version, indexSha256}` |
| `legacy` | true for entries synthesised from a legacy M21 store |
| `rejectionReason` | present only on `rejected` entries (eval reasons) |

Each `BankAdapter` also carries the M21 evidence binding: the eval verdict is
bound to the exact run-manifest SHA-256, run id and adapter model SHA-256; the
run manifest is bound to adapter file hashes, base model/revision, config/plan
and dataset hashes; the adapter's `adapter_config.json` and `soup_run.json` are
re-read and checked against the entry (base model, base revision, LoRA rank/
alpha/dropout/targets, soup run id, training-data hash).

### 3.4 Statuses and transitions

| Status | Meaning | Reached by |
|---|---|---|
| `candidate` | imported on an eval **PASS**, not yet activated; auditable and activatable | `bank add` (PASS), or `activate`? no — only add |
| `active` | eval PASS, verified, eligible for routing; may have zero or more task/session bindings | `activate`; legacy migration marks the M21 `current` active |
| `archived` | previously active and deactivated (or an older legacy M21 version); kept for history/rollback; not routable except by verification + `activate` | `deactivate` (all), rollback, or legacy migration of older versions |
| `rejected` | imported on an eval **FAIL**; evidence is kept; **never activatable**; remove allowed | `bank add` (FAIL) |

Invariants enforced by structure checks, add/activate, verify and status:

- `rejected` ⇔ eval `FAIL` and a non-empty `rejectionReason`; every other status
  requires eval `PASS` and an empty `rejectionReason`.
- An eval `PASS` must have `safetyPassed == safetyTotal` (the M21 safety gate);
  scores must equal `passed/total`; `FAIL` must carry reasons.
- Every mapping/session target exists and is `active`.
- Every entry's base equals the bank pin.
- Only `candidate`/`archived`/`active` can be activated; only non-active entries
  can be removed; an active adapter is never removed or overwritten.

### 3.5 Immutable artifact bundle

`bank add` copies the verified run and eval evidence into `bank/<id>/`:
adapter files listed by the run manifest (`adapter_config.json`,
`adapter_model.safetensors`, `soup_run.json`, optional tokenizer/template
files), `run-manifest.json`, `eval-verdict.json`, and a bank-owned
`manifest.json` (`BankArtifactManifest`, kind `linhome-bank-adapter`). Every copy
is hash-verified (`copyFileVerified`). The bundle is published with a temp dir +
rename, never overwritten. The `manifest.json` records identity, domain, frozen
base, status-at-import, run/eval/dataset/LoRA blocks, adapter file hashes and the
evidence hashes; its own hash is stored in the entry (a manifest cannot contain
its own hash).

A **legacy** entry has no `bank/<id>/`: its artifact path is the M21 version
directory (`<store>/<version>/`), whose `manifest.json` is the M21
`StoreVersionManifest`. The bank never rewrites or deletes that directory.

### 3.6 Base pin and provenance validation

- The first `add` (or legacy migration) pins the base: model + revision +
  fingerprint. Every later `add` must match; a mismatch is refused with exit 4
  **before** an artifact is written. Passing `--base-model`/`--base-revision` to
  `add` asserts the expected base (mismatch is a data error, exit 3).
- `activate`, `route`, `export`, `verify`, `status`, `eval` and `remove` all
  check that the entry's base matches the bank pin, that `adapter_config.json`'s
  base model and `soup_run.json`'s base model/revision match, and that the run
  manifest and eval verdict record the same base. An adapter for a different
  base is never loaded/routed.
- The base pin is never removed automatically: removing the last adapter leaves
  the pin in place so base fallback still knows `model`/`revision`; `route`
  without an adapter still returns the base.
- Provenance (`runDir`, `evalDir`, `operator`, `runId`, Soup version/run id,
  adapter manifest hashes) is recorded for audit. `verify` checks the *evidence*
  (the copies in the bundle), not the original run/eval directories, so deleting
  the original run dir does not break the bank.

### 3.7 History and decision log

`bank-history.jsonl` is append-only, one JSON object per line:

| Action | Selection snapshot? | Meaning |
|---|---|---|
| `migrate` | `selectionAfter` only (baseline) | a legacy M21 store was materialised; baseline = legacy `current` active, no mappings |
| `add` | no | an entry was imported (`candidate` or `rejected`) |
| `activate` | before + after | status became active and/or bindings were added/replaced |
| `deactivate` | before + after | bindings removed and/or the adapter was archived |
| `rollback` | before + after | a previous selection was restored |
| `remove` | no | a non-active entry was removed from the registry |

Each event records `seq` (1-based contiguous), `at`, `operator`, adapter id/
name/status, task/session bindings, replaced bindings, archived/removed flags,
eval verdict and artifact manifest hash where relevant. `verify` checks sequence
contiguity, event shape, `sequence` equality, and that the **latest selection
event's `selectionAfter` equals the current selection** — a hand-edited mapping/
status without history is reported and makes `rollback` refuse.

`route-log.jsonl` is the append-only routing decision log: `at`, `via`
(`route`/`export`), task/session/override, strict, heuristic result,
prompt SHA-256 and rune count, selected/adapter/base/path/hashes, decision and
reason. **Prompt text is never written** to the log. The log is an audit aid,
not part of integrity verification and not protected by a lock; it can be
truncated/rotated by the operator if needed. A missing store directory means
there is nowhere to log (`logged: false`); `--no-log` disables it.

### 3.8 Legacy M21 single-adapter migration

When `adapter-bank.json` is absent but `<store>/index.json` has promoted
versions, the bank loads a **read-only legacy view**:

- each M21 version becomes an entry with `id = version` (`YYYYMMDD-HHMM`),
  `legacy: true`, `domain: legacy`, `manifestVersion: 1`;
- the index `current` version becomes `active`, older versions `archived`;
- the base pin is taken from the current version's manifest;
- the M21 version's `manifest.json`, `run-manifest.json`, `eval-verdict.json`
  and adapter files are cross-checked while building the view (hashes, run/eval
  binding, base, dataset and training hashes, PASS-only promotion); a
  corrupt/tampered legacy version makes the view fail as a data error;
- **all legacy versions must share the current version's base**; a mixed-base
  M21 store is refused rather than silently merged. Split it per base first;
- no `adapter-bank.json`, no history and no files are written by read-only
  commands (`list`, `show`, `verify`, `status`, `route`, `export`, `eval`);
- the first bank mutation materialises `adapter-bank.json`, records a `migrate`
  event with `selectionBefore: null` and the baseline selection, and then
  records the mutation. `rollback` refuses until that history exists; after
  materialisation the baseline can be restored (and toggled like any other
  selection change).

After materialisation the bank and M21 selections are **independent**: M21
`promote`/`rollback` only move `index.json`; bank routing reads
`adapter-bank.json` mappings. A version promoted by M21 after materialisation is
not auto-imported — import a new run with `bank add` (a fresh artifact bundle)
or start a new bank. Legacy M21 version directories are never modified or
deleted by the bank; `remove` on a legacy entry only drops the bank registry
entry.

### 3.9 Compatibility with M21 commands and manifests

- M21 commands and their JSON schemas are unchanged; `lin adapters list` reads
  only `index.json`. The bank files are additive and invisible to M21.
- Old M21 manifests (`0.15.0`, `0.18.0`) load; no code compares `toolVersion`.
  New M21/bank artifacts record `0.19.0`.
- `M21 current` and the bank selection are separate pointers: M21 rollback does
  not reroute the bank and bank rollback does not move the M21 index. This is
  intentional (M24 is additive) and is tested.
- The base pin assumes every adapter in a bank targets one base. A mixed-base
  M21 store cannot be migrated as one bank (see §3.8).

### 3.10 Lock, atomic writes, crash caveats

- State-changing commands (`add`/`import`, `activate`, `deactivate`, `remove`,
  `rollback`) take `<store>/bank.lock` (`O_CREATE|O_EXCL`, following the repo's
  exclusive-creation pattern), reload the bank under the lock, validate, publish
  any artifact, write `adapter-bank.json` atomically (`writeJSONAtomic`), then
  append history and release the lock.
- Wait = **5 s** (configurable in tests); a fresh foreign lock makes the command
  refuse (exit 4) instead of losing an update. A lock older than **10 minutes**
  is moved aside and taken over (the holder may have died). This is a
  single-host best-effort lock; the stale-takeover rename race is possible in
  theory (a fresh lock created in the exact window), so run one bank writer per
  store; it is not a distributed lock.
- `route`/`export` do **not** take the mutation lock; they read the atomically
  replaced registry and append one line to `route-log.jsonl` with `O_APPEND`
  (like M21's history append). Concurrent route logging is not serialised; the
  log is audit data, not state.
- Registry is written before history (same order as M21 promote). A crash in
  between leaves the registry ahead of history; `verify` reports the gap and
  `rollback` refuses until it is investigated. Bank reads never mutate.
- Artifact publish is temp-dir + rename; a failure before the registry write
  removes the published artifact; a failure after the registry write on a
  remove restores the staged artifact where possible.

## 4. The router

### 4.1 Resolution precedence (deterministic)

1. **`--override <adapter-id|base>`** — per-request override. `base` forces the
   base; an adapter id must exist, be `active`, and pass full verification;
   otherwise the command refuses/errors (never silently falls back).
2. **`--session <id>`** — per-session override stored in `adapter-bank.json`
   `sessions`. If the session has a binding, it wins over the task tag. If the
   session has no binding, resolution continues to the task tag/heuristic.
3. **`--task <tag>`** — explicit task tag from the `mappings` table. This is the
   primary deterministic mapping.
4. **`--heuristic --prompt <text>`** — the opt-in keyword classifier (§4.4)
   proposes a task tag, which is then resolved through `mappings`. The heuristic
   never selects an adapter directly.
5. **base fallback** — no mapping, unknown tag, ambiguous/unmatched heuristic,
   or no selector at all. With `--strict`, any fallback is refused (exit 4);
   only an explicit `--override base` may select the base under `--strict`.

An explicit `--task` disables the heuristic (and an override/session binding
short-circuits before it); the decision's `decision`/`reason` say which rule won.
Only **one** adapter is returned per request; the router never merges, stacks or
loads adapters.

### 4.2 Explicit mappings and sessions

`lin adapters bank activate <id> --task <tag>... [--session <id>]...` binds the
active adapter. A tag/session already bound to another adapter is a **conflict**
(refusal); `--replace` explicitly moves it and records the previous owner in
history. A replaced adapter stays `active` (it may be unmapped, reachable by
`--override`, or re-bound); nothing is auto-archived. A bare `activate <id>`
only changes status (active but unmapped; reachable by override).

`deactivate <id> --task <tag>` / `--session <id>` removes only those bindings
and keeps the adapter active; `deactivate <id>` archives the adapter and removes
all its bindings. Task tags are lowercased and must match
`[a-z0-9][a-z0-9._-]{0,31}` (not `base`); session ids are case-sensitive
`[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}`. Invalid tags are usage errors.

### 4.3 Unknown tags, missing selectors, base fallback

- Unknown task tag (not in `mappings`) → **base fallback**, exit 0, with a
  reason such as `task tag "x" has no adapter mapping; using base`.
- `--strict` turns any fallback into a **refusal** (exit 4): unknown tag, no
  selector, heuristic unmatched/ambiguous, or heuristic tag without a mapping.
- No selector at all → base fallback (unless `--strict`).
- `--override base` is an explicit base selection and is allowed under
  `--strict`.
- A mapping/session/override that points at a **missing or non-active** adapter
  is an invalid state, not a fallback: `route`/`export` fail (verify/data error
  or refusal). A mapping that points at an adapter whose artifact hashes no
  longer verify also fails — routing never returns a tampered path.
- Base pin: if the bank has a pin, base selection uses it; `--base-model` /
  `--base-revision` are assertions and a mismatch is a usage error. If the
  bank has no pin (empty store), both flags are required for a base-only route
  (`--base-model` alone is a usage error); such a route does not create the
  store and logs nothing (`logged: false`). A non-empty directory that is
  neither a bank nor an M21 store is refused by `route`/`export` (and by
  `add`); `list` is deliberately lenient and reports an empty store.

### 4.4 The opt-in keyword heuristic

The heuristic exists only for the case "the caller did not tag the request".
It is **opt-in** (`--heuristic` requires `--prompt`; `--prompt` without
`--heuristic` is a usage error), fixed, and documented in
[`tools/m24/heuristic-keywords.json`](../tools/m24/heuristic-keywords.json)
(also pinned by a Go golden test and listed in §12). No weights, no model, no
network, no LLM; it cannot be trained or self-modified.

Matching rules (v1):

- tokenize the lowercased prompt into Unicode letter/digit runs;
- a keyword containing a space matches consecutive tokens (`кто ты`,
  `unit test`, `remember yourself`);
- a keyword ending in `*` matches a token **prefix** (Russian inflection stems:
  `медицин*`, `диагноз*`, `симптом*`, `лекарств*`, `пациент*`, `врач*`,
  `терапи*`);
- otherwise the keyword must equal a token exactly (`код` matches `код`, not
  `кодекс`; `lin` matches `lin`, not `linux`; `go` is deliberately **not** a
  keyword — `golang` is);
- tags with any match are collected. **Exactly one tag** → `tag`; **more than
  one** → ambiguous; **none** → no match.

Safety properties of the heuristic:

- it only proposes a **task tag**; an adapter is selected only if the operator
  already mapped that tag to an active adapter via `activate --task`;
- ambiguous prompts fall back to base (and are refused under `--strict`);
- a matched tag with no mapping falls back to base;
- explicit `--task` always wins; the heuristic is not consulted then;
- no prompt text is stored: only SHA-256, rune count, token count and matched
  keywords appear in the decision/route log.

The table is intentionally small and conservative. It is **not** semantic
classification: a prompt in another language, with synonyms outside the table,
or with several topics may not match or may be ambiguous. That is acceptable
because it only affects fallback-to-base, not safety gating.

### 4.5 Decision logging

`route` and `export` append to `<store>/route-log.jsonl` unless `--no-log` or
the store directory does not exist. The record includes the resolving rule
(`decision`), human-readable `reason`, selected adapter/base, path, base pin and
fingerprint, hashes, `via` (`route`/`export`), and the heuristic result (with
prompt hash, not prompt text). `route`/`export` JSON also carry `decision`,
`reason`, `logged`, `routeLog` so callers do not depend on the file. A route-log
write failure is returned as an error (audit is part of the call); the decision
itself does not mutate the bank.

### 4.6 `route` and `export` JSON contracts

`lin adapters bank route --store <s> --task <tag> --json` returns (abridged):

```json
{
  "schemaVersion": 1,
  "tool": "lin adapters bank route",
  "toolVersion": "0.19.0",
  "at": "2026-12-19T08:05:00Z",
  "store": "D:/Linhome/adapters",
  "task": "self",
  "selected": "adapter",
  "adapterId": "self-v1",
  "adapterName": "Self skills",
  "base": { "model": "Qwen/Qwen2.5-0.5B-Instruct", "revision": "…", "hash": "…", "fingerprint": "…" },
  "path": "D:/Linhome/adapters/bank/self-v1/adapter",
  "adapterModelSha256": "…",
  "manifestSha256": "…",
  "manifestPath": "D:/Linhome/adapters/bank/self-v1/manifest.json",
  "decision": "task",
  "reason": "explicit task tag \"self\" is mapped to adapter \"self-v1\"",
  "verified": true,
  "logged": true,
  "routeLog": "D:/Linhome/adapters/route-log.jsonl"
}
```

For a base selection: `selected: "base"`, `adapterId: ""`, `path: ""`,
`decision: "fallback"` or `"override"`, `verified` absent/false, `base` populated.
`adapterId`, `base`, `reason` and `path` are always present.

`lin adapters bank export --store <s> --task <tag> --json` returns the runtime
hook (`ExportResult`): the same resolution fields plus `manifest` (the immutable
artifact manifest JSON: `BankArtifactManifest` for a bank entry, the M21
`StoreVersionManifest` for a legacy entry), `manifestPath`,
`manifestSha256`, `runManifestPath`, `evalVerdictPath` and the `eval` summary.
For base: `selected: "base"`, `path: ""`, `adapterPath: ""`, no `manifest`, no
`eval`. Export re-verifies the selected entry and reads the manifest only after
its hash matches; it still loads/merges **nothing**.

## 5. Safety gates

### 5.1 `add` / `import` gate

`lin adapters bank add` (alias `import`) is operator-only (`--operator` +
`--confirm`) and refuses unless:

1. the run is a successful M21 run (`status: ok`, adapter evidence present);
2. every adapter file in the run manifest re-hashes to the recorded SHA-256/size;
3. the eval verdict is schema v1, `PASS` or `FAIL`, and is bound to **this**
   run's manifest SHA-256, run id and adapter model SHA-256;
4. the run pins a base model and non-empty base revision, matching any
   `--base-model`/`--base-revision` assertions;
5. the base matches the bank's frozen base pin (if one is already pinned);
6. the id is valid and unused; `bank/<id>/` does not exist; the store does not
   overlap the run/eval directory or a live home; a non-empty directory that is
   neither a bank nor an M21 store is not adopted (only a transient lock and an
   existing route log may be present in a fresh store);
7. after copying, the published bundle passes the full `verifyBankEntry` check
   (artifact hashes, run manifest, eval verdict, artifact manifest, base, LoRA,
   dataset, soup_run/adapter_config provenance, status/eval consistency).

Outcome: `PASS` → `candidate`; `FAIL` → `rejected` (evidence kept; not
activatable). Stale/mismatched/tampered evidence is a **data error** (exit 3),
not a rejected entry: rejected specifically means "a complete, bound eval FAIL
was recorded". A failed add leaves no artifact directory and no registry/history
change (verified by tests).

### 5.2 `activate` gate

`activate` requires operator + `--confirm`, an existing adapter, and:

- status is not `rejected` (rejected → refusal, exit 4 with the eval reasons);
- full `verifyBankEntry`: eval PASS, base pin, artifact hashes, run manifest/
  verdict bindings, LoRA/config, dataset hashes, registry invariants;
- binding conflicts are refused unless `--replace` is given;
- the operation is computed and validated before any history/registry write.

### 5.3 `verify` and `status`

- `verify` (read-only) checks registry structure, base pin, every entry's
  artifact bundle/evidence, history sequence and the latest-selection-vs-current
  invariant. Integrity problems are reported in JSON/human output and the CLI
  exits **3**; `--id` limits entry checks to one adapter (bank-level checks
  still run). An empty/uninitialised store is a data error (exit 3).
- `status` runs the same verification and returns the integration summary
  (`BankStatusReport`): base pin, counts by status, active ids, mappings,
  sessions, sequence/history count, `migratedFrom`, adapter views and an
  `integrity` block; exit 0 verified, 3 on problems.
- `list` is lenient (empty store → `exists: false`); `show` requires an id.
- `remove` re-verifies the entry before touching anything, so a tampered
  non-active adapter is not silently deleted.

### 5.4 `bank eval` (re-run the exam)

`lin adapters bank eval --store <s> --id <id> --out <new-eval-dir>` treats the
immutable bundle (`run-manifest.json` + `adapter/`) as a run directory and calls
the same fail-closed M21 `Evaluate` (M14-subset + identity/anchor exam + holdout
gate, `soup infer`, fake Soup in tests). It writes fresh evidence to a new dir
(overlap with the store is refused) and never mutates the bank:

- stored PASS → fresh PASS: `matchesStored: true`;
- stored PASS → fresh FAIL: `freshVerdict: "FAIL"`, `storedVerdict: "PASS"`,
  `matchesStored: false`, `bankUpdated: false`; the adapter is **not** silently
  demoted (no hidden magic) — the operator reviews the evidence and decides;
- stored FAIL → fresh PASS: the entry **remains rejected**; re-import with the
  fresh evidence to create an activatable candidate;
- exit 0 fresh PASS, exit 1 fresh FAIL (verdict written), 2/3/4 as M21.

### 5.5 Rollback and immutability

`lin adapters bank rollback --store <s> --operator <name> --confirm [--to <seq>]`:

- requires an existing `adapter-bank.json` and history; a legacy read-only view
  must be materialised first (it has no history to roll back);
- checks history sequence contiguity and that the current selection equals the
  latest selection event's `selectionAfter`;
- default target = the `selectionBefore` of the latest selection event (so
  rolling back twice toggles); `--to <seq>` = the `selectionAfter` of that
  event;
- re-verifies every adapter the target would activate (eval PASS, base, hashes,
  run/eval evidence); a rejected or missing target adapter, or a tampered
  artifact, refuses the rollback with no state change;
- restores the active set and mappings/sessions; adapters that were active and
  are not in the target become `archived`; mappings pointing outside the target
  active set are refused;
- appends a `rollback` event; **never** deletes or rewrites an artifact.

Rollback toggling means "undo the last selection change, then undo the undo";
it is selection-only, not a base/weight rollback. For weights/artifacts the
immutable bundle plus `verify` is the guarantee.

### 5.6 `remove`

Only non-active entries (`candidate`, `archived`, `rejected`) may be removed.
An active adapter must be deactivated first. `remove` re-verifies the entry,
then:

- bank-owned bundle: moves `bank/<id>/` aside, commits the registry/history,
  then deletes the staged directory (`artifactRemoved: true`); the artifact is
  gone and re-adding the same id later is possible but creates a new bundle;
- legacy entry: only the registry entry is removed; the M21 version directory is
  untouched (`artifactRemoved: false`).

If verification fails, nothing is deleted. The base pin stays even if no
adapters remain.

### 5.7 Fences and operator gates

- Every path is fenced with `local.SafePath` (`DSH_HOME`, `~/.dsh`,
  `C:\Linhome\home`, `C:\Linhome`): store, run, eval, output and artifact paths
  that overlap a live home are refused before reading/writing. Store/run/eval
  overlap is refused. Symlinked registry/artifact/evidence files are refused.
- `add`/`import`, `activate`, `deactivate`, `remove`, `rollback` require
  `--operator` and `--confirm` (like M21 `promote`/`rollback`). `route`,
  `export`, `list`, `show`, `verify`, `status`, `eval` are read-only wrt the
  bank (`eval` writes only a new eval dir; laptop eval still needs
  `--confirm-remote`).
- The confirmation flags are an explicit-act barrier, **not** a sandbox: an
  agent that ignores policy can pass them. The branch/agent policy in M21 §7
  continues to apply.
- Nothing in M24 writes a live home, live journal, memory DB, credential file,
  base weights or a running route; no merge/load command exists.

### 5.8 Exit codes

Shared `lin` contract: **0** ok (eval: PASS), **1** runtime failure or a
completed eval FAIL, **2** usage/invalid input, **3** data/verification failure
(including integrity problems from `verify`/`status` and stale/tampered
evidence), **4** safety refusal (missing/incorrect `--confirm`, rejected or
inactive adapter, mapping conflict, frozen-base mismatch, lock busy, live-home
fence, `--strict` base fallback, etc.).

## 6. Composition, conflict, quantization, hashes

### 6.1 Composition rules (one adapter per request)

- **At most one adapter** is returned by `route`/`export`. There is no stacking,
  merging, averaging, weight interpolation or multi-LoRA loading.
- A request selects an adapter from (a) an explicit override, (b) a session
  binding, (c) a task mapping, or (d) a heuristic-proposed tag with an explicit
  mapping; otherwise the frozen base is used.
- **No arbitrary merge without a new eval.** M24 does not merge adapters into
  each other or into the base. If a future milestone wants a merged or
  multi-adapter artifact, it must be trained/produced as its own artifact and
  pass the M21 exam gate before it can be added/activated — it cannot reuse two
  adapters' PASS verdicts.
- Switching is per request: a routed adapter may be swapped for another (or
  base) on the next request by changing the bank mapping/override; this is a
  selection change, not a weight write. A serving process must reload its
  adapter when the decision changes; M24 does not implement that loader (§8).
- The base pin is common to all entries; an adapter for another base is refused
  rather than composed.

### 6.2 Conflict and interference between adapters

Adapters are trained independently, so they can learn conflicting behaviours
(e.g. different formatting habits, tone, refusal style, code conventions). M24
does not measure or resolve semantic interference:

- isolation by selection (only one adapter per request) prevents *simultaneous*
  weight interference; it does not prove that switching between adapters is
  behaviourally consistent across turns or that a session's style does not
  drift.
- If the same session alternates between adapters (e.g. session binding changes),
  the visible behaviour can jump; eval per adapter does not cover cross-adapter
  continuity.
- A merged adapter would need its own eval (see §6.1). A MoLE-style combination
  would need a gate, routing data and interference metrics (future research,
  §10.2).
- Operator mitigations now: one task → one adapter mapping; prefer explicit task
  tags over heuristic; use `--strict` for workloads that must not silently use
  base; review `route-log.jsonl`; re-run `bank eval` on any adapter before
  relying on it after base/Soup/quantization changes; avoid mapping two domains
  with strongly conflicting style to the same session.

### 6.3 4-bit / 2-bit quantization compatibility

- M21 trains with **4-bit QLoRA** (`quantization: 4bit`, explicit 7-module LoRA)
  and stores the unmerged LoRA adapter (`adapter_model.safetensors`) plus base
  provenance; the base revision is pinned from `soup_run.json`.
- The expected serving path is: load the **same pinned base** (in its serving
  quantization) and attach the selected LoRA adapter via the serving stack's
  LoRA support. M24 does **not** implement or test that loader.
- **4-bit** is the profile M21 plans/trains; 0.5B smoke ran on 4-bit. M24's
  fake-Soup evidence does not prove 4-bit serving with two different adapters,
  reload behaviour or VRAM.
- **2-bit** is **untested** for Stage 3 training and serving. Loading a LoRA
  trained against a 4-bit base onto a 2-bit-quantized base is plausible in some
  stacks but not equivalent: quantization error changes logits, and adapter
  effects/loss can differ. Do not claim 2-bit compatibility; if it is tried, it
  must be treated as a new base/quantization configuration: pin it as a separate
  bank/store directory (the v1 base pin cannot express a quantization variant,
  even when the base revision is the same), re-run the exam (`bank eval`/M21
  eval) and compare holdout, then judge behaviour on real turns.
- A quantization or base change is a **base change**: the bank's base model +
  revision pin cannot express quantization in v1. Treat a different quantization
  as a separate bank/store until a quantization field exists (explicitly not
  implemented; §11). Re-evaluation is required either way.
- 48 GB real training/serving and MoLE experiments: §10.

### 6.4 Hash/versioning and the equality caveat

What hashes in M24 **do**:

- identify artifact bytes (adapter files, run/eval/manifest JSON), dataset
  hashes, config/plan hashes and the registry itself;
- bind the eval verdict to the exact run manifest and adapter model, and the
  entry to its bundle; they detect stale, swapped, truncated or tampered
  evidence before activation/routing;
- pin the base by model id + revision and a derived fingerprint, and refuse an
  adapter whose recorded base disagrees.

What hashes **do not** do (the equality caveat):

- **Hash equality is not behavioural equality.** Equal hashes mean identical
  bytes/records, not identical behaviour across servers, quantization levels,
  prompt templates, sampling settings or runtimes. Two runs with the same base
  revision on different quantization or inference stacks may behave differently.
- The base `revision`/`hash` is the base identifier recorded by Soup (a commit/
  revision), **not** a hash of base weights (M24 hashes/downloads no base
  weights), and `fingerprint` is only a derived ID over `model + revision`.
- A passed `verify` proves integrity and gate consistency at the recorded
  evidence; it does not prove safety, quality, absence of overfit, or that the
  adapter still behaves well on real turns.
- No hash comparison can replace the M21 exam or human review. A PASS is
  necessary, not sufficient (M21 §5.3 and §8.2).
- Content-addressed immutability prevents silent edits inside a store, not a
  malicious operator who rewrites registry + artifacts + manifests consistently.
  Same-user compromise is out of scope, as in M21.

## 7. CLI reference

```powershell
$lin = 'tools\lin\lin.exe'
$store = 'D:\Linhome\adapters'      # explicit store outside live homes

# 1. Import a trained M21 run + eval verdict (operator only).
#    PASS -> candidate; FAIL -> rejected (never activatable).
& $lin adapters bank add --store $store --run <run> --eval <eval> `
  --id self-v1 --name "Self skills" --domain self --operator dima --confirm

# 2. Inspect.
& $lin adapters bank list --store $store [--json]
& $lin adapters bank show self-v1 --store $store [--json]
& $lin adapters bank verify --store $store [--id self-v1] [--json]
& $lin adapters bank status --store $store [--json]

# 3. Activate and bind task tags / session ids (operator only).
& $lin adapters bank activate self-v1 --store $store --task self `
  [--session <id>]... [--replace] --operator dima --confirm
& $lin adapters bank deactivate self-v1 --store $store [--task self] [--session <id>] `
  --operator dima --confirm

# 4. Route one request (explicit task, session binding, per-request override,
#    or opt-in heuristic) and export the runtime hook.
& $lin adapters bank route --store $store --task self [--json]
& $lin adapters bank route --store $store --heuristic --prompt "Fix the Golang compile error" [--strict] [--json]
& $lin adapters bank export --store $store --task self --json

# 5. Re-run the exam on a bank adapter without changing the bank.
& $lin adapters bank eval --store $store --id self-v1 --out <new-eval-dir> --soup-bin <soup> [--json]

# 6. Rollback selection / remove non-active entries (operator only).
& $lin adapters bank rollback --store $store --operator dima --confirm [--to <seq>]
& $lin adapters bank remove self-v1 --store $store --operator dima --confirm
```

Notes:

- `add` and `import` are the same command. `--store`, `--run`, `--eval`, `--id`,
  `--name`, at least one `--domain`, `--operator` and `--confirm` are required.
- `activate <id>` with no `--task`/`--session` only changes status to active;
  bindings are what normal routing uses. A tag/session already bound to another
  adapter requires `--replace`.
- `route`/`export` without any selector fall back to base (unless `--strict`).
  `--override <id>` requires an active, verified adapter; `--override base`
  forces base.
- `--heuristic --prompt` is opt-in; `--prompt` without `--heuristic`, or
  `--heuristic` without `--prompt`, is a usage error.
- `--json` is available on every bank command; `list`, `show`, `verify`,
  `status`, `route`, `export`, `eval` are designed to be parsed by a worker.
  `export`/`route` without `--json` print a human summary; `add`/`activate`/
  `deactivate`/`remove`/`rollback` print key fields and `RESULT:`.
- `lin adapters bank --help` and `lin adapters bank <cmd> --help` document
  options and exit behaviour. The help text is pinned by a golden test.

## 8. Integration hooks (future worker)

M24 does **not** load adapters. It provides the configuration a future worker
(or `lin chat`/board integration) can consume:

1. **`export --task <tag> --json`** — resolve and fetch everything needed to
   prepare a request:
   - `base.model`, `base.revision`, `base.hash`, `base.fingerprint`;
   - `selected: "adapter" | "base"`, `adapterId`, `adapterName`;
   - `path` / `adapterPath` — absolute adapter directory containing
     `adapter_config.json`, `adapter_model.safetensors`, `soup_run.json` and
     tokenizer/template files when present;
   - `manifest` — the immutable artifact manifest (bank or M21 legacy);
   - `manifestPath`/`manifestSha256`, `runManifestPath`, `evalVerdictPath`,
     `eval` summary;
   - `decision`/`reason`/`verified`/`logged`.
   A worker should use `base` to load the pinned base, `path` to attach the LoRA
   when `selected == "adapter"`, and may re-check `manifestSha256`/hashes.
2. **`status --json`** — readiness/integrity snapshot: base pin, counts, active
   ids, mappings, sessions, sequence/history length and `integrity` problems.
3. **`route --task ... --json`** — per-request decision if selection changes at
   runtime; log via `route-log.jsonl` and inspect via `ReadBankRouteLog`.
4. **`verify --json`** — full integrity check before a serving window.

Deliberately **not** wired in M24:

- `lin chat` / `lin tui` / `lin board` / `lin board self` do not read or display
  the bank; no board status line or self-auto field uses it. (A read-only board
  adapter line is a future, separately-tested contract; M23's "no cross-feature
  wiring" rule is preserved.)
- No `lin adapters bank` command starts a server or loads/merges weights; no
  live route editing; no provider/network call.
- The M21 store remains the artifact factory; the bank is the selection layer.

## 9. Evidence

### 9.1 Go tests

```powershell
cd tools\lin
gofmt -l .                    # clean
go vet ./...                  # clean
go test ./internal/adapters -count=1       # 46 functions / 65 cases incl. subtests (was 29/36)
go test ./cmd/lin -run 'TestAdaptersBank' -count=1
go test ./... -count=1        # full suite green (cmd/lin 108.8 s, internal/adapters 24.1 s, ...)
go test ./internal/adapters -cover -count=1  # 76.6% statements (was 76.0%)
```

New M24 coverage highlights (`internal/adapters/bank*_test.go`):

- **Evidence and add gate:** run/eval binding, stale run manifest, wrong eval,
  tampered adapter file, expected base mismatch, base-pin mismatch, duplicate
  id, existing artifact dir, missing confirmation/operator, invalid id/domain,
  no artifact/registry side effects on refusal.
- **Eval gate and statuses:** PASS → candidate, FAIL → rejected with evidence
  and reasons; rejected cannot be activated or overridden; verify accepts
  rejected entries as FAIL-consistent; remove of rejected; base pin persists
  after removals.
- **Artifact/base/hash tampering:** tampered model, eval verdict, run manifest,
  registry base/mapping/selection; legacy version tamper; verify/route/activate/
  remove behaviour and no silent fallbacks.
- **Router:** precedence matrix (override > session > task > heuristic >
  fallback), unknown tag → base, `--strict` refusals, override of active vs
  candidate/rejected, session binding conflicts/replace, task conflict/replace,
  heuristic self/code/medical/no-match/ambiguous, known-tag-without-mapping,
  explicit-task-wins, base fallback without a store, base-flag assertions,
  route-log contents/no prompt text, export manifest/path/base/tamper/no-log.
- **Rollback:** toggle, `--to <seq>`, non-selection/unknown seq, confirmation/
  operator, target tamper refusal, hand-edited selection refusal, empty store,
  legacy baseline/`--to`/toggle, no artifact rewrites.
- **Legacy migration:** read-only view (no writes), current → active, older →
  archived, verify, base pin, route fallback, materialisation + migrate
  baseline, `rollback` before materialisation, M21 index/dir immutability,
  M21 rollback independence, legacy remove leaves version dir, mixed-base
  refusal.
- **Lock/concurrency:** 4 concurrent adds all succeed with contiguous history;
  3 racing same-id adds → exactly one winner; a held lock refuses (exit 4) with
  no state change; a stale lock is taken over; lock removed after success.
- **Fences:** add/list/verify/status/show/route/export/eval with a store/run/
  eval/output in a sentinel fake live home → refusal; sentinel byte-identical.
- **`bank eval`:** fresh PASS matches stored PASS and leaves the bank
  byte-identical; fresh FAIL does not demote stored PASS; re-evaluating a
  rejected entry yields fresh PASS but it stays rejected; tampered artifact
  refused; output-inside-store refused.
- **CLI:** help/usage/exit codes + pinned help golden; full fake-Soup CLI flow
  (train self/code, eval PASS/FAIL, add candidate/rejected, gates, activate,
  route/export JSON contracts and human output, heuristic/session/override,
  eval re-run, rollback/toggle, deactivate/remove, M21 `list` independence,
  legacy M21 store migration); live-home fences and operator gates with a
  byte-untouched sentinel.

### 9.2 Offline drill (real binary, fake Soup)

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File tools\m24\run-m24-drill.ps1
# M24 drill: 56 checks passed, 0 failed
```

The drill builds `lin.exe` + `linm21mock.exe`, uses a sentinel fake `DSH_HOME`,
and drives the real binary through: dataset + two fake training runs
(`run_drill_self`, `run_drill_code`), oracle PASS vs bad-response FAIL, add
candidate/rejected, refusal/gate checks, verify/list/show/status, activate
self/code rejection, route by task/fallback/strict/heuristic/session/override,
route-log checks (no prompt text), export adapter/base, `bank eval`, rollback
toggle, deactivate/remove, M21 list independence, legacy M21 promotion +
migration + activate + route + export, and live-home fences; the work dir is
removed on success. The M21 drill was re-run on `0.19.0`:
**36 checks passed, 0 failed**.

### 9.3 What is mocked vs real

| Piece | Status |
|---|---|
| Training runs / adapters | **Mocked**: fake Soup (`linm21mock`) writes a valid safetensors stub, adapter_config, soup_run; no real model, no GPU |
| Exam / eval verdict | **Mocked** responses (oracle PASS / one bad answer FAIL) through fake `soup infer`; the M21 exam/verdict/gate code is real |
| Bank registry, hashing, base pin, add/activate/verify, router, heuristic, logging, rollback, remove, lock | **Real code paths**, tested with real temp dirs/files and the real CLI binary in the drill |
| Legacy M21 migration | **Real** M21 promote output (fake-Soup artifacts) migrated by the real bank loader |
| 48 GB / 7B training | **Not run**; M21's 7B profiles remain plan-tested only |
| Real adapter loading / merging / serving / inference with the adapter | **Not implemented**, not tested |
| Real multi-adapter interference / quantization | **Not measured** |
| Board/self display, live route, provider/network | **Not touched**; no provider spend |

## 10. Hardware and next steps

### 10.1 48 GB real training (the immediate next milestone)

The bank is ready to hold real 7B adapters, but no real 7B adapter exists yet.
With a 48 GB GPU (the M21 default `qwen25-7b-qlora-resident-48gb` profile):

1. curate and `--strict`-build separate datasets for self/code (and a domain);
2. `lin adapters train --execute --confirm` each; `lin adapters eval` each
   (review responses, not just the verdict);
3. `bank add` each PASS run (a FAIL becomes `rejected` evidence);
4. exercise `activate --task`, `route`, `export` against a real serving loader
   (still to be built) on a copied/staged setup;
5. measure: adapter size/VRAM, load/swap latency per request, real-usage
   behaviour vs base, interference when switching adapters in one session;
6. re-run `bank eval` after any base/Soup/quantization change.

### 10.2 MoLE experiment on 7B (later research)

A real mixture-of-LoRA-experts experiment should be its own milestone:

- train 2–4 7B LoRA experts (self, code, medical/domain) on the frozen base;
- compare an **explicit** router (M24 task tags) with a learned gate (train a
  small classifier on reviewed prompts/tags; hold out a routing test set);
- measure routing accuracy, per-expert interference, quality (M14 subset/full
  bench + held-out domain tasks), VRAM, latency and failure modes;
- keep the eval gate: a learned router must never make an un-evaluated or
  rejected expert reachable; the gate is per expert and per routing decision;
- start from the current architecture (one LoRA loaded per request) and only
  then consider loading multiple experts/gating inside the model. MoLE is not
  implemented here; M24 only supplies the clean expert store and explicit
  routing baseline to compare against.

### 10.3 Other next steps

- **Learned router** (without MoLE): a model/heuristic trained on curated task
  tags, with its own holdout and audit log; never auto-activates adapters;
  unknown/ambiguous → base unless `--strict`; compare against M24's explicit
  mapping and keyword table.
- **Serving integration:** adapter loader + reload on selection change, base
  pin check at load, quantized base support, canary/circuit-breaker, latency
  budget, clean fallback to base.
- **Interference/cross-eval matrix:** evaluate each adapter on every other
  adapter's holdout, plus a mixed-session test; document conflict pairs.
- **Quantization-aware base pin:** add quantization/serving-stack fields to the
  base pin (v2 schema) so 4-bit and 2-bit banks cannot be confused; re-eval on
  any change.
- **Read-only board display** of bank status (adapter id/status/eval, base pin,
  integrity) under a new contract with fences/tests.
- **Signed registry / multi-host sync:** currently single-host, unencrypted,
  unauthenticated, no replication; would reuse node/Ed25519 work if needed.

## 11. Limits / what is not implemented

- **No learned router, no LLM classifier, no MoLE, no auto-merge, no
  multi-adapter loading.** Routing is explicit/task/session/override + a small
  fixed keyword heuristic; one adapter per request.
- **No real training, no 7B/48 GB run, no real eval.** Evidence is fake Soup;
  M21's real 0.5B smoke was a FAIL and no real adapter was promoted.
- **No serving loader.** `export` returns config; nothing loads the adapter,
  attaches it to a base, reloads it, or measures latency/VRAM. `lin chat`/board/
  TUI are untouched.
- **One frozen base per bank; no base migration.** Mixed-base legacy stores are
  refused; upgrading the base means a new bank + re-eval. Quantization is not
  represented in the base pin; 2-bit is untested.
- **No composition/merge**; no weight merging, no multi-LoRA, no top-k experts.
  A merged artifact would need its own eval and is not a bank operation.
- **No automatic rollback on runtime regression.** Rollback is an operator
  command; there is no canary/eval trigger in the loop.
- **Heuristic is keyword-only** (exact tokens, phrase tokens, explicit `*`
  stems); it is not semantic, has no embedding/model, and falls back to base on
  ambiguity. It only proposes a tag; unmapped tags never route.
- **Route log is best-effort audit data** (O_APPEND, not locked, not verified,
  no rotation); prompt text is not stored (hash/length/keywords only).
- **Lock is single-host and best-effort.** 5 s wait, 10 min stale takeover, a
  theoretical stale-rename race; run one writer per store. No distributed lock.
- **Crash window:** registry write then history append; a crash in between is
  reported by `verify`/refused by `rollback`. No transaction log/recovery tool.
- **Remove deletes bank-owned artifacts** (after re-verification); it is the
  only way artifacts are deleted. Legacy M21 version dirs are never deleted by
  the bank (M21 has no delete either).
- **M21 and bank selections are independent** once materialised; a newly
  promoted M21 version is not auto-added to the bank, and M21 rollback does not
  affect routing. No synchronisation command.
- **No authentication/encryption/ACL/signing** for the store or logs; same-user
  tampering with consistent rewrites is outside the threat model, as in M21.
- **Fences are lexical** (`SafePath`), not symlink/8.3-resolving path checks;
  artifact/evidence symlinks are refused, but parent-directory symlinks are not
  resolved before the lexical check (same M21/M23 limit).
- **No per-session multi-adapter turn history**; the route log records
  decisions, not which adapter actually served a turn. The future worker should
  record/confirm the applied adapter.
- **No cross-adapter eval/interference measurement**, no holdout sharing
  beyond each adapter's own M21 dataset/holdout.
- **`route` verifies the selected adapter's files on every call** (hashes the
  adapter bundle; for a real 7B adapter expect tens of MB to hash). That is a
  safety/performance trade-off; `export` is the bootstrap hook and a serving
  layer may cache verification within a window if it re-checks hashes on load.
- **The heuristic keyword table is English/Russian only**, hand-curated, and
  versioned in `tools/m24/heuristic-keywords.json`; it is not trained and does
  not learn from route logs.
- Not pushed, not deployed; `C:\Linhome`, live DSH and the main clone were not
  touched.

## 12. Keyword table (v1, `m24-heuristic-keywords-v1`)

Pinned in [`tools/m24/heuristic-keywords.json`](../tools/m24/heuristic-keywords.json)
and in code (`heuristicTaskKeywords` in `bank_router.go`); a Go test asserts
equality.

| Task tag | Keywords (exact tokens unless `*` prefix or multi-word phrase) |
|---|---|
| `self` | `lin`, `лина`, `лином`, `лину`, `linhome`, `якорь`, `якоря`, `якорей`, `якоре`, `anchor`, `anchors`, `identity`, `самоидентификация`, `идентичность`, `кто ты`, `кто я`, `remember yourself`, `помни себя` |
| `code` | `code`, `код`, `кода`, `коде`, `коду`, `кодом`, `golang`, `python`, `javascript`, `typescript`, `rust`, `sql`, `function`, `функция`, `функции`, `функцию`, `compile`, `compiler`, `компилятор`, `компиляция`, `компилировать`, `refactor`, `рефакторинг`, `рефакторить`, `debug`, `debugging`, `отладка`, `отладить`, `pull request`, `git diff`, `unit test`, `unit tests` |
| `medical` | `medical`, `medicine`, `diagnosis`, `diagnose`, `symptom`, `symptoms`, `medication`, `prescription`, `dosage`, `patient`, `doctor`, `therapy`, `медицин*`, `диагноз*`, `симптом*`, `лекарств*`, `пациент*`, `врач*`, `терапи*` |

Only these three task tags are recognised by the heuristic; any other task tag
can still be used with explicit `--task`/`activate --task` (e.g. `domain`,
`writing`, `summary`). The heuristic never invents a tag and never selects an
adapter without a mapping.

## 13. Risks and failure modes

| Risk / failure | How it shows | Mitigation / response |
|---|---|---|
| **Heuristic false positive / miss** | A code-ish prompt routes to self (or to base); ambiguous prompt goes to base | Heuristic is opt-in and proposes a tag only; explicit `--task` wins; ambiguity/no-match → base; `--strict` refuses fallback; review `route-log.jsonl`; keep the keyword table small; prefer explicit tags in production |
| **Silent base fallback hides a missing mapping** | `route` succeeds with `selected: "base"` while users expect an adapter | `reason`/`decision` say `fallback`; `logged` record; use `--strict` for must-not-fallback workloads; `status` shows mappings; monitor route log |
| **Wrong adapter mapped / stale mapping** | Task tag points to an old adapter, or a session stays bound after a change | `--replace` records history; `deactivate --task` unbinds; `rollback` restores previous selection; verify catches dangling mappings; `route-log` shows the actual id |
| **Adapter conflict/interference** | Behaviour jumps when switching adapters; mixed-session inconsistency; merged expectations unmet | One adapter per request; no auto-merge; per-adapter eval; operator mapping discipline; interference matrix is future work (§10.3); merged artifacts need their own eval |
| **Base drift / wrong base** | Adapter trained on another checkpoint or quantization; eval no longer representative | Bank freezes base on first add; add/activate/verify/route check base model/revision and soup/config provenance; new base = new bank + re-eval; quantization-aware pin is future v2 |
| **Quantization mismatch (4-bit vs 2-bit)** | Adapter behaves worse or fails to load when served on a different quantization | 4-bit is the trained profile; 2-bit untested; treat any quantization change as a base change: separate bank, re-run `bank eval`/M21 eval, compare holdout and real turns |
| **Tampered/stale artifact or evidence** | Modified adapter, verdict, run manifest, registry base/mapping/selection | Add/activate/route/export/verify/remove re-hash; verdict↔manifest↔model binding; artifact manifest; history/selection consistency; refused with exit 3; external backup still advised |
| **Rejected adapter made activatable** | Eval FAIL entry activated/overridden | Status/eval consistency in structure + verify; activate/route/override refuse rejected (exit 4); fresh `bank eval` PASS does not un-reject; re-import required |
| **Overfit / weak exam / poisoned data** | PASS on a tiny or gamed exam; poor real behaviour; hostile outputs | Inherits M21 risks and mitigations (M21 §9): review responses, baseline/holdout, strict sanitization, no training on exam/oracle; M24 adds per-adapter eval and rollback, not stronger data integrity |
| **Wrong-version rollback / history tamper** | Hand-edited registry or history; rollback restores something unexpected | Rollback verifies history sequence + current=last selection; re-verifies target adapters; refuses on mismatch/tamper; artifacts never rewritten; `verify` reports |
| **Crash between registry and history writes** | `verify` reports sequence/history mismatch; rollback refuses | Stop and inspect; restore registry/history from backup or re-run the failed operation after reconciliation; no auto-repair |
| **Concurrent writers** | Two agents/operators mutate the same store; lock timeout; lost update | Explicit lock + wait; timeout is a refusal (exit 4), retry; one writer per store; route logging is O_APPEND audit only |
| **Lock stale takeover race** | Rare: a fresh lock created between stale stat and rename is moved aside | Run one writer per store; stale threshold is 10 min; inspect `bank.lock` (`pid`, `at`) if a mutation is refused |
| **Legacy migration surprise** | Mixed-base M21 store refused; M21 `current` mapped nowhere after migration; M21 rollback doesn't change routing | Single-base requirement documented; legacy active is unmapped until `activate --task`; bank/M21 selections are independent by design; import new runs with `bank add` |
| **Remove deletes wrong data** | Operator removes a candidate/archived/rejected adapter | Only non-active removable; entry re-verified; path must equal `bank/<id>`; legacy version dirs never deleted; active must be deactivated first |
| **Operator error / agent overreach** | Wrong id/domain/task, `--replace` moving a mapping, agent passing `--confirm` | Explicit flags, history/audit, dry inspection (`list`/`show`/`verify`/`status`), policy in M21 §7 still applies; flags are not a sandbox |
| **Serving gap** | Nothing actually loads the adapter; a worker expects `route` to change weights | `export` is config only; the loader/reload path is future work; `verified` proves files, not inference |
| **Privacy in logs/evidence** | Route log prompt? evidence echoes private context? | Route log stores prompt hash/length/keywords only; evidence dirs contain model responses (review before sharing); provenance paths may reveal local layout |
| **Brittle help/golden** | Help text edits fail the golden test | Intentional: update golden with `UPDATE_GOLDENS=1` and review; same convention as board goldens |

## 14. Files changed / reproduce

New/changed code (M24):

- `tools/lin/internal/adapters/bank_types.go` — model, validation, selection/view helpers.
- `tools/lin/internal/adapters/bank_evidence.go` — run/eval evidence helpers, base/LoRA provenance checks.
- `tools/lin/internal/adapters/bank_load.go` — registry load, legacy M21 migration, history/route-log readers.
- `tools/lin/internal/adapters/bank_verify.go` — structure/history/artifact/eval/base verification, `VerifyBank`.
- `tools/lin/internal/adapters/bank_add.go` — `BankAdd`/`BankImport`, artifact publish.
- `tools/lin/internal/adapters/bank_ops.go` — `BankActivate`, `BankDeactivate`, `BankRemove`, `BankRollback`, `BankStatus`, `BankList`, detail/views.
- `tools/lin/internal/adapters/bank_router.go` — `Route`, `Export`, heuristic, route log.
- `tools/lin/internal/adapters/bank_eval.go` — `EvaluateBankAdapter`.
- `tools/lin/internal/adapters/bank_lock.go` — mutation lock, mutation transaction, history append.
- `tools/lin/internal/adapters/bank*_test.go` — 17 test functions / 29 cases.
- `tools/lin/cmd/lin/adapters_bank.go` — CLI subcommands, usage, JSON/human printers.
- `tools/lin/cmd/lin/adapters.go` — `bank` dispatch/help; M21 commands unchanged.
- `tools/lin/cmd/lin/main.go` — root usage lists the bank + M24.
- `tools/lin/cmd/lin/adapters_bank_cli_test.go`, `adapters_bank_golden_test.go`, `testdata/adapters_bank_help.golden` — CLI tests + help golden.
- `tools/lin/internal/journal/util.go` — version `0.19.0` + M24 history note.
- Version assertions/goldens: `cmd/lin/{doctor,worker_cli,adapters_cli,board}_test.go`, `internal/board/{model,render}_test.go`, `internal/board/testdata/*.txt` (8 identity lines `0.19.0`), `tools/m21/run-m21-drill.ps1` (`0.19.0`).
- `tools/m24/heuristic-keywords.json`, `tools/m24/run-m24-drill.ps1`, `tools/m24/README.md`, `tools/m24/.gitignore`.
- `tools/lin/.gitignore` — ignore `/lin.exe`, `/linm21mock.exe` (already there); no other changes.

Docs:

- `docs/M24-ADAPTER-BANK.md` — this document.
- `tools/lin/README.md` — title/intro/feature list, M24 section, commands, tests, coverage, not-implemented, package layout, M21/M23 cross-refs.
- `docs/M21-ADAPTER-FACTORY.md`, `docs/M23-INTEGRATION.md` — short M24 cross-reference notes (historical milestone numbers/versions kept).

Reproduce:

```powershell
# from the worktree root
cd tools\lin
gofmt -l .
go vet ./...
go test ./... -count=1
go test ./internal/adapters -cover -count=1

powershell -NoProfile -ExecutionPolicy Bypass -File ..\m24\run-m24-drill.ps1   # 56 checks
powershell -NoProfile -ExecutionPolicy Bypass -File ..\m21\run-m21-drill.ps1   # 36 checks

.\lin.exe --version            # lin 0.19.0
.\lin.exe adapters bank --help
```
