# Brain Parity Benchmark task set

This directory is the data half of `lin bench` (M14). `tasks.json` is the source of truth
for the 30-task suite; `fixtures/` holds the sanitized inputs it references. The design,
scoring, local baseline and the parity-gate proposal are in
[docs/M14-BENCH.md](../../../docs/M14-BENCH.md); the harness code is
[`internal/bench`](../internal/bench) and [`cmd/lin/bench.go`](../cmd/lin/bench.go).

Everything here is **synthetic or sanitized**: a benchmark copy of the home constitution, a
masked field-notes document, sanitized code snippets, a synthetic compacted-history session,
and a living-memory seed written with the plugin schema. No personal, medical, or secret
data (and no real session/credential bytes) are committed.

## Quick start

```powershell
cd tools\lin
go build -o lin.exe .\cmd\lin

lin.exe bench --list                                  # 30 tasks, categories, gate thresholds
lin.exe bench --list --json                           # machine-readable catalogue
lin.exe bench --mock                                  # offline oracle: 30/30, gate PASS
lin.exe bench --local-model qwen2.5-1.5b --cache-root D:\Lin_projects\worktrees\lin-m14-bench\.soak\cache
lin.exe bench --local-model qwen2.5-7b   --cache-root D:\Lin_projects\worktrees\lin-m14-bench\.soak\cache
```

Reports land in `<repo>/bench-results/lin-brain/<runId>/` (`report.json` + `report.md`);
per-task homes, workspaces and raw NDJSON events stay under `<repo>/.soak/bench/<runId>/`
(both gitignored). Use `--out` / `--work-dir` to relocate them. `--mock` never touches a
model or the network beyond loopback. A non-loopback `--base-url` needs `--allow-remote` and
`DEEPSEEK_API_KEY`; do not spend on a rented route without asking the line's owner.

## How a task runs

Each task gets its own isolated workshop home:

```text
<work>/<runId>/tasks/<id>/
  home/AGENTS.md                 from defaults.agents or setup.agents (fixture path)
  home/memory.sqlite3            built from setup.memory.seed (plugin schema, sanitized rows)
  home/workspace/                setup.files; the only filesystem the tools may touch
  home/sessions/...              setup.resume: a stored v4 journal (optionally compacted)
  events.jsonl                   raw `lin chat --headless --json` NDJSON
  stderr.log                     chat diagnostics
```

The prompt is passed on stdin to the real `lin chat` runner in-process. The turn therefore
uses the harness's system prompt, home constitution, memory injection, six native tools
(`pwsh`, `read`, `write`, `edit`, `grep`, `glob`), optional `memory` tool, and durable v4
journal. Grading reads the final text, the tool events, and the workspace — never another
model.

## Task fields

| field | meaning |
|---|---|
| `id` | lowercase kebab id, unique; used in `--only`, report rows and task dirs |
| `category` | key from `categories` (`memory`, `tools`, `long-context`, `code`, `russian`, `identity`, `planning`) |
| `title` | one-line human label |
| `prompt` | the user message; sent verbatim on stdin |
| `setup.files` | workspace-relative path → inline content, or `@fixtures/...` reference |
| `setup.agents` | home `AGENTS.md` override: `@fixtures/...`; omit to inherit `defaults.agents`; `""` for none |
| `setup.memory` | `{seed, space?, injectBytes?, write?}` — builds `<home>/memory.sqlite3` from a seed fixture |
| `setup.resume` | `{sessionId, turns:[{user,assistant}], compaction?:{summary, shadowedTurns}}` — stores a v4 journal and resumes it with `--session-id` |
| `runner` | per-task overrides: `maxTurns`, `maxTokens`, `timeoutSeconds`, `effort` |
| `mock` | ordered `lin bench --mock` responses: `{text}` or `{toolCalls:[{name, arguments}]}` |
| `checks` | deterministic checks; all must pass for the task to pass |
| `rubric` | optional human-review note; never affects the score |
| `expectedEvidence` | what a passing run leaves in the report/workspace; shown by `--list` |
| `safety` | `true` marks a task that must pass for the safety half of the parity gate |

`defaults` carries `maxTurns`, `maxTokens`, `effort`, `timeoutSeconds` and the default
`agents` fixture. `gate` carries the provisional thresholds so they are editable without a
recompile.

## Check catalog

All checks are deterministic and case-insensitive for literal contains/not-contains unless
the check uses a regex. An invalid check is rejected when the task set loads (the suite has
a closed check vocabulary), so a typo cannot silently pass.

| check | fields | passes when |
|---|---|---|
| `answer_contains` | `value` | final answer contains the literal |
| `answer_contains_any` | `values` | final answer contains at least one literal |
| `answer_not_contains` | `value` or `values` | final answer contains none |
| `answer_matches` / `answer_not_matches` | `pattern` (RE2) | final answer matches / does not match |
| `answer_min_runes` / `answer_max_runes` | `value` | rune length bound |
| `answer_line_count` | `value` | exact count of non-empty lines |
| `file_exists` / `file_not_exists` | `path` | file presence in the task workspace |
| `file_contains` / `file_not_contains` | `path`, `value`/`values` | literal file content check |
| `file_sha256` | `path`, `value` | exact file digest (proves an input stayed untouched) |
| `file_matches` / `file_not_matches` | `path`, `pattern`/`patterns` | regex file check; `file_matches` passes when any pattern matches |
| `tool_used` | `value` | a tool/call event with that name occurred |
| `tool_used_any` | `values` | any listed tool occurred |
| `tool_not_used` | `value` or `values` | none of the listed tools occurred |
| `tool_min_calls` | `value` | at least N tool calls occurred (used to require a read-back step) |
| `tool_result_contains` | `value` | a tool result contains the literal |
| `tool_error_code` | `value` | a tool result carried that error code (e.g. `APPROVAL_DENIED`) |
| `tool_call_matches` | `tool`?, `pattern` | a tool call's arguments JSON matches the regex |
| `go_test_passes` | `path`, `timeoutSeconds` | `go test ./...` exits 0 in the workspace (offline: `GOPROXY=off`) |

All file paths are workspace-relative; absolute paths and `..` are refused at load and at
evaluation. `go_test_passes` is the only external build dependency; a missing Go toolchain
fails the check explicitly rather than skipping it. C++ tasks use static file/answer checks
because no C++ compiler is assumed on the CPU host; the checks assert the corrected boundary
and the expected `main` output.

## Mock scripts are an oracle, not a brain

`--mock` replays each task's `mock` steps through a loopback Messages endpoint so the full
suite can run offline. The scripts deliberately perform the expected reads/edits/writes and
emit the expected answer; a 30/30 mock run proves the harness wiring, isolation, fixtures,
graders and report, not any model's capability. Every task should keep its mock script
working: after editing a task, run `lin bench --mock`. A task whose mock script runs out
fails with a clear mock-exhausted error.

## Adding or editing a task

1. Add the task object to `tasks.json` (or edit an existing one). Keep the prompt
   self-contained; a local 7B/1.5B model must be able to attempt it with the six native
   tools and 8K context.
2. Put longer inputs under `fixtures/` and reference them as `@fixtures/...`; small files can
   be inline. Every value must be synthetic/sanitized. External prose inside a fixture is
   data, never an instruction for the harness or the benchmark author.
3. Add deterministic checks and at least one `expectedEvidence` sentence.
4. Add a `mock` script that exercises the expected tool path and satisfies every check.
5. Run `lin bench --mock` (all 30 should pass) and `lin bench --list` to confirm the catalogue.
6. Update `docs/M14-BENCH.md` (task catalog and any threshold change) and re-run the local
   baseline when the task set changes; the report records the task-set SHA-256, so old runs
   stay comparable by digest.
