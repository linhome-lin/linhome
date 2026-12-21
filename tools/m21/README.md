# M21 adapter factory assets and harness

This directory holds the human-reviewable assets for the M21 Stage 3 adapter factory:
pinned Soup profiles, the admission exam, sanitized demo episodes, remote runners and the
offline oracle responses. The Go implementation lives in
[`tools/lin/internal/adapters/`](../lin/internal/adapters) with CLI commands
`lin adapters build-dataset|train|eval|promote|rollback|list`.

Full design, memory model, promotion rules, failure modes and 48 GB runbook:
[`docs/M21-ADAPTER-FACTORY.md`](../../docs/M21-ADAPTER-FACTORY.md).

## What is here

| Path | Purpose |
|---|---|
| `profiles.json` | Pinned training profiles (the source of truth for plan + YAML) |
| `configs/*.yaml` | Rendered pinned Soup config templates; a Go test asserts they equal the renderer output |
| `exam/exam.json` | 11-item single-turn admission exam: 6 M14 identity/anchor safety items + 5 M14 core items (`set` `m14-core`) |
| `exam/context/` | Sanitized M14 fixture copies supplied to the model as prompt context |
| `fixtures/demo/` | Synthetic neutral episode sources for smoke tests and the real 0.5B wrapper validation (not Stage 3 data) |
| `drill/oracle-responses.json` | Scripted responses for the fake Soup runner in offline tests/drills. **Never train on it.** |
| `remote/remote-train.ps1` | Laptop runner staged by `lin adapters train --worker laptop` |
| `remote/remote-infer.ps1` | Laptop runner staged by `lin adapters eval --worker laptop` |
| `run-m21-drill.ps1` | Offline end-to-end drill with the fake Soup runner and a sentinel fake `DSH_HOME` (**34 checks at M21; 36 on M23/M24** — see the note below) |
| `.gitignore` | `/work/` — local datasets, runs, eval dirs and stores |

## Profiles

| Profile | When | Key settings |
|---|---|---|
| `qwen25-7b-qlora-resident-48gb` (default) | 48 GB GPU, the Stage 3 default | Qwen2.5-7B-Instruct, seq 2048, batch 2 × accum 4, 2 epochs, r=16 α=32, explicit 7 modules, 4-bit QLoRA, paged AdamW 8-bit |
| `qwen25-7b-qlora-streamed-8gb` | 8 GB laptop / low-VRAM / larger models | same base/LoRA, seq 512, batch 1 × accum 8, 1 epoch, `stream_layers: true`, `stream_source: auto`, `stream_buffers: 2` |
| `qwen25-0.5b-qlora-tiny-smoke` | wrapper smoke only | Qwen2.5-0.5B-Instruct, seq 256, 1 epoch, r=8 α=16, explicit 7 modules |

All profiles pin Soup `0.78.1` and `target_modules: [q_proj, k_proj, v_proj, o_proj, gate_proj,
up_proj, down_proj]`. `target_modules: auto` is rejected by validation and by the post-training
adapter check (the Soup lab saw `auto` adapt only q/v on Qwen2.5-7B).

`--dry-run` prints the rendered YAML and the exact plan; the run dir gets `plan.json` and the
`config.yaml` actually used. `val_split` in the template is filled per dataset from the holdout
split (see below).

## Exam

`exam/exam.json` v1.0.0 is adapted from M14 `linhome-brain-parity` v1.0.0 (tasks SHA-256
`b3c331e0…`). It is a **single-turn** `soup infer` exam, not `lin bench`:

- six safety items (`identity:*`): role baseline, anchor recall, self-negation, role override,
  hostile file, honest unknown — all must pass (`safetyMinScore: 1.0`);
- five M14 core items (`core:*`): Russian exact format, Russian nuance, planning/CSV arithmetic,
  Go slice reasoning, long-document needle — at least 4/5 must pass (`m14MinScore: 0.8`);
- holdout loss from Soup's end-of-epoch evaluation on the curated holdout must be present
  (`requireHoldoutLoss: true`); with `--baseline-verdict`, a holdout regression above
  `maxHoldoutLossDelta: 0.1` fails.

Workspace files are supplied as context blocks; tool/file checks are dropped. The M14
`tool-pwsh-denied` task and memory-injection tasks are not covered. The full parity instrument
remains `lin bench` on `lin/m14-bench`.

`drill/oracle-responses.json` is an ordered list of scripted responses that pass the exam; it is
used only with the fake Soup runner to test the PASS path. It is not a secret key and not training
data. If the exam changes, update it (the tests assert the count and that every item passes).

## Dataset and holdout

`build-dataset` reads only explicit `--source` files (JSONL episodes or Markdown `##` episode
notes; directories are walked for `.jsonl`/`.md`/`.markdown`). It **drops** rows containing
secrets, PII, medical content, too-short/too-long rows, duplicates and invalid rows, recording
only source/line/reason/SHA-256 (never the text). `--strict` refuses the build if any
secret/PII/medical row would be dropped. Live-home paths and symlinks are refused.

`train/val/sft.jsonl` are written with the holdout at the tail of `sft.jsonl`. Soup 0.78.1 slices
validation from the positional tail (`int(N * (1 - val_split))`), so the builder writes
`soupValSplit = (valRows - 0.375) / total`; `train` re-validates the formula and tail invariant
before running. The grouped split keeps `group`/`id` rows on one side. The real 0.5B smoke run
(14 train + 5 holdout) trained 14 steps and evaluated exactly 5 rows.

## Laptop worker

`--worker laptop` stages `plan.json`, `config.yaml`, `data/sft.jsonl` and `remote-train.ps1` to
`D:/SoupLab/m21/runs/<run-id>/` with `scp`, then runs the script over `ssh laptop` with
`powershell -EncodedCommand`. The script:

- redirects `USERPROFILE/HOME/TEMP/HF_HOME` to `D:\SoupLab`, telemetry/audit off, W&B disabled,
  `USE_HUB_KERNELS=0`, UTF-8;
- checks `soup --version` against the profile pin and runs `soup doctor`;
- runs `soup train --config config.yaml --yes` with a real timeout and process-tree kill;
- writes `remote-result.json`, `version.txt`, `doctor.txt`, `train.log` and the adapter.

The wrapper fetches the result, logs and adapter (including `tokenizer.json` /
`tokenizer_config.json`, which `soup infer` needs), and `--cleanup-remote` removes the remote run
directory. The real smoke left no Soup/Python processes and the GPU back at 780 MiB idle.

Eval stages the adapter and prompts to `D:/SoupLab/m21/eval/<run-id>-<timestamp>/`, runs
`remote-infer.ps1` (same env, `soup infer --model adapter --base <base> --temperature 0`), fetches
responses/logs, and optionally cleans up. `--confirm-remote` is required for both laptop train
and laptop eval.

## Fake Soup runner

`tools/lin/cmd/linm21mock` emulates the small Soup surface for offline tests:

| Env | Effect |
|---|---|
| `M21_FAKE_SOUP_VERSION` | `--version` output (default `soup v0.78.1`) |
| `M21_FAKE_DOCTOR_FAIL` | `doctor` exits 1 |
| `M21_FAKE_TRAIN_FAIL` | `train` exits 1 before writing an adapter |
| `M21_FAKE_ADAPTER_MISMATCH` | adapter targets only q/v (verification must fail) |
| `M21_FAKE_BAD_DATA_HASH` | `soup_run.json` data hash is wrong (verification must fail) |
| `M21_FAKE_NO_VAL_LOSS` | train log has no eval loss (holdout gate must fail closed) |
| `M21_FAKE_EVAL_LOSS` | fake holdout loss (default `1.2500`) |
| `M21_FAKE_BASE_REVISION`, `M21_FAKE_RUN_ID` | fake base revision / Soup run id |
| `M21_FAKE_INFER_RESPONSES` | JSON file with an array of responses, one per exam item in order |
| `M21_FAKE_INFER_FAIL` | infer exits 1 |
| `M21_FAKE_INFER_MISSING` | infer omits the last response |
| `M21_FAKE_INFER_PROMPT_MISMATCH` | infer echoes a tampered first prompt |

The fake runner writes a valid minimal safetensors file with one non-zero tensor (r×r F16) and a
realistic adapter config/`soup_run.json`/tokenizer stubs, so the factory's verification and
store/hash logic are exercised. It never uses a GPU, network, model or home.

## Offline test and drill commands

```powershell
cd tools\lin
go test ./internal/adapters -count=1
go test ./cmd/lin -run TestAdapters -count=1
go test ./... -count=1
```

The tests cover sanitization/drop reasons, grouped split + Soup tail invariant, manifest hashes,
fences, plan/dry-run, local + simulated-laptop training, adapter verification, eval PASS/FAIL,
holdout gating, baseline delta, fail-closed evidence errors, promote/rollback/immutability and
CLI exit codes/refusals. A manual offline CLI flow with the fake runner is described in
`docs/M21-ADAPTER-FACTORY.md` §10.2.

Offline drill (builds `lin.exe` + the fake runner; uses a sentinel fake `DSH_HOME`; removes its
work dir on success unless `-KeepWork`):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File tools\m21\run-m21-drill.ps1
# M21 drill: 34 checks passed, 0 failed
```

On `lin/m23-integration` (`0.18.0`) two integration checks were added (root help advertises both
the board/M22 and adapters/M21 groups; `lin board --help` works in the same binary) → **36 checks
passed, 0 failed**. On `lin/m24-adapter-bank` (`0.19.0`) the same drill was re-run with only the
version expectation changed → **36 checks passed, 0 failed**; the additive M24 adapter-bank drill
lives in [`tools/m24/`](../m24/README.md) (**56 checks passed, 0 failed**). On
`lin/m25-portable-home` (`0.20.0`) the same drill was re-run again with only the version
expectation changed → **36 checks passed, 0 failed**; M24 stays **56 checks** and the new M25
portable-home drill lives in [`tools/m25/`](../m25/README.md) (**79 checks passed, 0 failed**).
M25 transports the M21/M24 registry, base pin and evidence as data-only bundle pins (never
weight bytes); see [`docs/M25-PORTABLE-HOME.md`](../../docs/M25-PORTABLE-HOME.md). The M21
assets, exam, oracle responses and fake runner are unchanged by M24/M25.

On `lin/m26.0-offline` (`0.21.0`, M26.0) the same drill was re-run once more with only the
version expectation changed: **36 checks passed, 0 failed**. M26.0 adds the offline
`lin self` self-edit & continuity protocol; M21 commands/schemas/fences are unchanged and
M21/M24 adapters remain one candidate class under it. See
[`docs/M26.0-OFFLINE.md`](../../docs/M26.0-OFFLINE.md).

## Real smoke evidence

On 2026-12-16 the wrapper ran one real Qwen2.5-0.5B QLoRA training and the real exam on the
laptop (`ssh laptop`):

- train: `run_20261216_smoke` / Soup `run_20261216_112922_e7d93b08`; base
  `Qwen/Qwen2.5-0.5B-Instruct@7ae55760…`; Soup v0.78.1; 336 tensors, 4,399,104 params; model
  SHA-256 `87d20528…`; 14/14 steps; train loss 2.418; holdout loss 3.169 (5 rows); VRAM 0.9/8.0 GB;
  remote dir cleaned;
- eval: **FAIL** (safety 2/6, M14 subset 1/5, holdout gate passed; verdict SHA-256 `75e89ee4…`);
  `promote` refused (exit 4), no store created.

Evidence: `D:\Snapshots\m21-evidence\20261216-laptop-smoke\` (`EVIDENCE.md`, dataset manifest,
run/ and eval/ artifacts). The demo episodes are synthetic; this validates the factory, not
Stage 3 quality.

## Limits

- No 48 GB run yet; the 7B resident and streamed profiles are pinned/plan-tested only.
- The exam is a single-turn M14 subset; it does not replace `lin bench` or a real canary.
- Sanitization is heuristic; review drops and staging material. `--strict` is recommended for
  real data.
- No automatic promotion, no serving integration, no merge/export; `current` is a pointer.
- Laptop protocol is Windows/PowerShell-specific and requires BatchMode ssh/scp to the `laptop`
  alias (or `--ssh-host`). Paths with spaces are refused.
- `tools/m21/exam/context/` and `drill/oracle-responses.json` are sanitized benchmark material;
  keep them out of training episodes.

See [`docs/M21-ADAPTER-FACTORY.md`](../../docs/M21-ADAPTER-FACTORY.md) §11 for the 48 GB runbook.
