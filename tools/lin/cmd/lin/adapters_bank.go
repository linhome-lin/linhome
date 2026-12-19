package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/adapters"
)

const adaptersBankUsage = `lin adapters bank — M24 adapter bank + deterministic router (additive on the M21 store)

The bank keeps several eval-gated LoRA adapters for one frozen base, an
immutable artifact bundle per adapter, an explicit task/session routing table
and append-only history/decision logs. One adapter (or base) is selected per
request; nothing is merged into base weights and no live home is touched.

commands:
  add | import    import a trained M21 run + eval verdict (PASS -> candidate, FAIL -> rejected)
  list            list bank adapters with derived task/session bindings
  show            show one adapter entry (paths, hashes, eval, provenance)
  activate        activate an adapter and bind task tags and/or session ids
  deactivate      remove bindings and/or archive an active adapter
  route           resolve one request to one adapter or base (and log why)
  export          resolve one request and print base + adapter path + manifest
  rollback        restore a previous selection from history after re-verification
  remove          remove a non-active adapter from the registry
  verify          read-only integrity check: eval gate, base pin, artifacts, history
  eval            re-run the M21 exam on a bank adapter without changing the bank
  status          bank summary + integrity check (integration hook)

rules:
  * add/activate/deactivate/rollback/remove are operator commands: --operator <name> --confirm;
  * route/export/list/show/verify/status/eval are read-only (eval writes only a new eval dir);
  * an adapter must be eval PASS, base-matched and hash-verified to be activated or routed;
  * unknown task tags fall back to base unless --strict; one adapter per request; no auto-merge;
  * legacy M21 stores (index.json without adapter-bank.json) load as a read-only view and
    are materialised into adapter-bank.json on the first bank mutation.

exit codes match lin: 0 ok (eval: PASS), 1 runtime failure or a completed eval FAIL,
2 usage/invalid input, 3 data/verification failure, 4 safety refusal
`

const bankAddUsage = `usage: lin adapters bank add|import --store <dir> --run <run-dir> --eval <eval-dir|verdict.json> --id <id> --name <name> --domain <tag> [options]

Imports a trained M21 run and its eval verdict into the bank as an immutable
artifact bundle (<store>/bank/<id>/). An eval PASS becomes a candidate; an eval
FAIL is recorded as a rejected entry (auditable evidence, never activatable).
Refuses stale/mismatched evidence, tampered adapter files, a base mismatch
against the bank's frozen base pin, an existing id or artifact directory and
stores overlapping a live home.

options:
  --store <dir>            adapter bank store root (shared with the M21 store)
  --run <run-dir>          successful M21 run dir (run-manifest.json + adapter/)
  --eval <path>            M21 eval dir or its verdict.json (bound to the run)
  --id <id>                lowercase adapter id: [a-z0-9][a-z0-9._-]{0,63}, not "base"
  --name <name>            human name (required)
  --domain <tag>           domain tag, repeatable (required; e.g. self, code, medical)
  --description <text>     optional one-line description
  --base-model <id>        expected base model (must match the run; optional assertion)
  --base-revision <rev>    expected base revision/hash (must match the run; optional assertion)
  --operator <name>        operator importing the adapter (required)
  --confirm                explicit operator confirmation (required)
  --json                   machine-readable result

exit: 0 ok; 2 usage; 3 data/verification; 4 refusal (base mismatch, duplicate, missing confirmation)
`

const bankListUsage = `usage: lin adapters bank list --store <dir> [--json]

Lists every adapter entry with status, domains, eval verdict, bindings and
artifact path. A legacy M21 store (index.json, no adapter-bank.json) lists as a
read-only migrated view; an empty store lists as empty.
`

const bankShowUsage = `usage: lin adapters bank show <id> --store <dir> [--json]

Shows one adapter entry: id/name/domain/status, frozen base pin, LoRA/method,
dataset hash, eval scores/verdict, artifact paths and hashes, provenance and
derived task/session bindings.
`

const bankActivateUsage = `usage: lin adapters bank activate <id> --store <dir> --operator <name> --confirm [--task <tag>]... [--session <id>]... [--replace] [--json]

Marks an evaluated adapter active and optionally binds task tags and/or
session ids to it. Re-verifies the eval PASS verdict, frozen base pin, artifact
hashes and provenance first. Rejected adapters cannot be activated. Moving a
binding that already points at another adapter requires --replace. A bare
activate only changes status (an active adapter may be reachable via
--override); bindings are what normal routing uses.
`

const bankDeactivateUsage = `usage: lin adapters bank deactivate <id> --store <dir> --operator <name> --confirm [--task <tag>]... [--session <id>]... [--json]

Without --task/--session: archives the active adapter and removes all of its
bindings. With flags: removes only those bindings and keeps the adapter active.
Artifacts are never deleted here; remove handles non-active entries.
`

const bankRouteUsage = `usage: lin adapters bank route --store <dir> [--task <tag>] [--session <id>] [--override <adapter-id|base>] [--heuristic --prompt <text>] [--strict] [--no-log] [--json]

Resolves one request to exactly one adapter or the base and logs the decision
(to <store>/route-log.jsonl; prompt text is never stored, only its SHA-256 and
length). Precedence: --override > --session binding > --task mapping >
--heuristic keyword classification > base fallback. Unknown task tags fall back
to base; --strict refuses any base fallback (except an explicit --override base).

options:
  --task <tag>             explicit task tag (mapped to an active adapter)
  --session <id>           per-session binding override from the bank
  --override <id|base>     per-request override; the adapter must be active + verified
  --heuristic              enable the documented keyword classifier (needs --prompt)
  --prompt <text>          request text for the heuristic; hashed in logs, never stored
  --base-model <id>        base fallback when the bank has no base pin (also an assertion when pinned)
  --base-revision <rev>    base revision/hash for the fallback / assertion
  --strict                 refuse base fallback: a request must resolve to a verified adapter
  --no-log                 do not append to route-log.jsonl
  --json                   machine-readable decision (adapterId, base, reason, path, ...)
`

const bankExportUsage = `usage: lin adapters bank export --store <dir> [--task <tag>] [--session <id>] [--override <id|base>] [--heuristic --prompt <text>] [--strict] [--no-log] [--json]

Runtime-config hook for a future worker: resolves like route and returns the
frozen base pin, the absolute adapter path and the immutable artifact manifest
(plus evidence paths and eval summary). When base is selected, path/manifest are
empty and the base pin is returned. It never loads or merges weights.
`

const bankRollbackUsage = `usage: lin adapters bank rollback --store <dir> --operator <name> --confirm [--to <history-seq>] [--json]

Restores a previous selection (active set + task/session mappings) from
bank-history.jsonl. Without --to: restores the selection before the latest
selection-changing event (rolling back twice toggles). With --to <seq>:
restores the selection recorded after that event. Every adapter the rollback
would activate is re-verified; artifacts are never deleted or rewritten.
`

const bankRemoveUsage = `usage: lin adapters bank remove <id> --store <dir> --operator <name> --confirm [--json]

Removes a non-active adapter (candidate, archived or rejected) from the
registry. Active adapters must be deactivated first. The entry is re-verified
before anything is deleted; a bank-owned artifact directory is removed, while a
legacy M21 version directory is left untouched (only the bank entry goes).
`

const bankVerifyUsage = `usage: lin adapters bank verify --store <dir> [--id <id>] [--json]

Read-only integrity check: registry invariants, frozen base pin, eval gate and
verdict binding, artifact file hashes, run-manifest/eval evidence, history
sequence and selection consistency. Exit 0 verified; 3 on integrity problems.
`

const bankEvalUsage = `usage: lin adapters bank eval --store <dir> --id <id> --out <eval-dir> [options]

Re-runs the fail-closed M21 exam against a bank adapter's immutable bundle and
writes fresh evidence to a new eval directory. The bank registry is never
modified: a fresh FAIL does not demote a stored PASS, and a fresh PASS does not
un-reject an entry that was imported on FAIL. Exit 0 fresh PASS; 1 fresh FAIL.

options:
  --m21-dir <dir>            tools/m21 assets (exam) directory
  --worker <local|laptop>    inference worker (default: run manifest worker)
  --soup-bin <path>          local soup executable (default $SOUP_BIN or "soup")
  --ssh-host <alias>         laptop ssh host alias (default laptop)
  --remote-root <dir>        remote eval root (default D:/SoupLab/m21)
  --remote-lab-root <dir>    remote lab root (default D:/SoupLab)
  --remote-soup <path>       remote soup executable
  --baseline-verdict <file>  earlier verdict.json for the holdout regression delta
  --max-tokens <n>           override exam generation.maxTokens
  --confirm-remote           required for --worker laptop
  --cleanup-remote           remove the remote eval directory after fetching evidence
  --timeout <duration>       inference timeout (default 30m)
  --json                     machine-readable wrapper with the fresh verdict
`

const bankStatusUsage = `usage: lin adapters bank status --store <dir> [--json]

Integration-hook summary: frozen base pin, counts by status, active ids,
task/session mappings, sequence/history length and a full integrity check.
Exit 0 when verified; 3 when integrity problems are reported.
`

func runAdaptersBank(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, adaptersBankUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, adaptersBankUsage)
		return exitOK
	case "add":
		return runAdaptersBankAdd(args[1:], stdout, stderr)
	case "import":
		return runAdaptersBankAdd(args[1:], stdout, stderr)
	case "list":
		return runAdaptersBankList(args[1:], stdout, stderr)
	case "show":
		return runAdaptersBankShow(args[1:], stdout, stderr)
	case "activate":
		return runAdaptersBankActivate(args[1:], stdout, stderr)
	case "deactivate":
		return runAdaptersBankDeactivate(args[1:], stdout, stderr)
	case "route":
		return runAdaptersBankRoute(args[1:], stdout, stderr)
	case "export":
		return runAdaptersBankExport(args[1:], stdout, stderr)
	case "rollback":
		return runAdaptersBankRollback(args[1:], stdout, stderr)
	case "remove":
		return runAdaptersBankRemove(args[1:], stdout, stderr)
	case "verify":
		return runAdaptersBankVerify(args[1:], stdout, stderr)
	case "eval":
		return runAdaptersBankEval(args[1:], stdout, stderr)
	case "status":
		return runAdaptersBankStatus(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin adapters bank: unknown command %q\n\n%s", args[0], adaptersBankUsage)
		return exitUsage
	}
}

func runAdaptersBankAdd(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankAddUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"store":         {kind: flagValue},
		"run":           {kind: flagValue},
		"eval":          {kind: flagValue},
		"id":            {kind: flagValue},
		"name":          {kind: flagValue},
		"description":   {kind: flagValue},
		"domain":        {kind: flagValue},
		"base-model":    {kind: flagValue},
		"base-revision": {kind: flagValue},
		"operator":      {kind: flagValue},
		"confirm":       {kind: flagBool},
		"json":          {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return adaptersFail(stderr, usagef("bank add takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	for _, required := range []string{"store", "run", "eval", "id", "name"} {
		if strings.TrimSpace(flags.values[required]) == "" {
			return adaptersFail(stderr, usagef("bank add requires --%s", required))
		}
	}
	result, err := adapters.BankAdd(adapters.BankAddOptions{
		StoreDir:     flags.values["store"],
		RunDir:       flags.values["run"],
		EvalDir:      flags.values["eval"],
		ID:           flags.values["id"],
		Name:         flags.values["name"],
		Description:  flags.values["description"],
		Domains:      flags.multi["domain"],
		BaseModel:    flags.values["base-model"],
		BaseRevision: flags.values["base-revision"],
		Operator:     flags.values["operator"],
		Confirm:      flags.bools["confirm"],
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printBankAddResult(stdout, result)
	return exitOK
}

func runAdaptersBankList(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankListUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"store": {kind: flagValue},
		"json":  {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return adaptersFail(stderr, usagef("bank list takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	if strings.TrimSpace(flags.values["store"]) == "" {
		return adaptersFail(stderr, usagef("bank list requires --store <dir>"))
	}
	result, err := adapters.BankList(flags.values["store"])
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printBankList(stdout, result)
	return exitOK
}

func runAdaptersBankShow(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankShowUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"store": {kind: flagValue},
		"json":  {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 1 || strings.TrimSpace(flags.values["store"]) == "" {
		return adaptersFail(stderr, usagef("bank show requires <id> and --store <dir>"))
	}
	view, info, err := adapters.BankAdapterDetail(flags.values["store"], flags.positional[0])
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, map[string]any{"store": info.StoreDir, "legacy": info.Legacy, "adapter": view})
	}
	printBankShow(stdout, view, info)
	return exitOK
}

func runAdaptersBankActivate(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankActivateUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"store":    {kind: flagValue},
		"task":     {kind: flagValue},
		"session":  {kind: flagValue},
		"replace":  {kind: flagBool},
		"operator": {kind: flagValue},
		"confirm":  {kind: flagBool},
		"json":     {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 1 || strings.TrimSpace(flags.values["store"]) == "" {
		return adaptersFail(stderr, usagef("bank activate requires <id> and --store <dir>"))
	}
	result, err := adapters.BankActivate(adapters.BankChangeOptions{
		StoreDir: flags.values["store"],
		ID:       flags.positional[0],
		Tasks:    flags.multi["task"],
		Sessions: flags.multi["session"],
		Replace:  flags.bools["replace"],
		Operator: flags.values["operator"],
		Confirm:  flags.bools["confirm"],
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printBankChangeResult(stdout, "lin adapters bank activate", result)
	return exitOK
}

func runAdaptersBankDeactivate(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankDeactivateUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"store":    {kind: flagValue},
		"task":     {kind: flagValue},
		"session":  {kind: flagValue},
		"operator": {kind: flagValue},
		"confirm":  {kind: flagBool},
		"json":     {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 1 || strings.TrimSpace(flags.values["store"]) == "" {
		return adaptersFail(stderr, usagef("bank deactivate requires <id> and --store <dir>"))
	}
	result, err := adapters.BankDeactivate(adapters.BankChangeOptions{
		StoreDir: flags.values["store"],
		ID:       flags.positional[0],
		Tasks:    flags.multi["task"],
		Sessions: flags.multi["session"],
		Operator: flags.values["operator"],
		Confirm:  flags.bools["confirm"],
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printBankChangeResult(stdout, "lin adapters bank deactivate", result)
	return exitOK
}

func bankRouteFlags() map[string]flagSpec {
	return map[string]flagSpec{
		"store":         {kind: flagValue},
		"task":          {kind: flagValue},
		"session":       {kind: flagValue},
		"override":      {kind: flagValue},
		"heuristic":     {kind: flagBool},
		"prompt":        {kind: flagValue},
		"base-model":    {kind: flagValue},
		"base-revision": {kind: flagValue},
		"strict":        {kind: flagBool},
		"no-log":        {kind: flagBool},
		"json":          {kind: flagBool},
	}
}

func bankRouteOptions(flags *parsedFlags) adapters.RouteOptions {
	return adapters.RouteOptions{
		StoreDir:     flags.values["store"],
		Task:         flags.values["task"],
		Session:      flags.values["session"],
		Override:     flags.values["override"],
		Heuristic:    flags.bools["heuristic"],
		Prompt:       flags.values["prompt"],
		BaseModel:    flags.values["base-model"],
		BaseRevision: flags.values["base-revision"],
		Strict:       flags.bools["strict"],
		NoLog:        flags.bools["no-log"],
	}
}

func runAdaptersBankRoute(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankRouteUsage)
		return exitOK
	}
	flags, err := parseFlags(args, bankRouteFlags())
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return adaptersFail(stderr, usagef("bank route takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	if strings.TrimSpace(flags.values["store"]) == "" {
		return adaptersFail(stderr, usagef("bank route requires --store <dir>"))
	}
	decision, err := adapters.Route(bankRouteOptions(flags))
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, decision)
	}
	printBankRoute(stdout, decision)
	return exitOK
}

func runAdaptersBankExport(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankExportUsage)
		return exitOK
	}
	flags, err := parseFlags(args, bankRouteFlags())
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return adaptersFail(stderr, usagef("bank export takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	if strings.TrimSpace(flags.values["store"]) == "" {
		return adaptersFail(stderr, usagef("bank export requires --store <dir>"))
	}
	exported, err := adapters.Export(bankRouteOptions(flags))
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, exported)
	}
	printBankExport(stdout, exported)
	return exitOK
}

func runAdaptersBankRollback(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankRollbackUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"store":    {kind: flagValue},
		"operator": {kind: flagValue},
		"confirm":  {kind: flagBool},
		"to":       {kind: flagValue},
		"json":     {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return adaptersFail(stderr, usagef("bank rollback takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	if strings.TrimSpace(flags.values["store"]) == "" {
		return adaptersFail(stderr, usagef("bank rollback requires --store <dir>"))
	}
	toSeq := 0
	if value, present := flags.values["to"]; present {
		number, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || number < 0 {
			return adaptersFail(stderr, usagef("option --to must be a non-negative history sequence number (got %q)", value))
		}
		toSeq = number
	}
	result, err := adapters.BankRollback(adapters.BankRollbackOptions{
		StoreDir: flags.values["store"],
		Operator: flags.values["operator"],
		Confirm:  flags.bools["confirm"],
		ToSeq:    toSeq,
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printBankRollback(stdout, result)
	return exitOK
}

func runAdaptersBankRemove(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankRemoveUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"store":    {kind: flagValue},
		"operator": {kind: flagValue},
		"confirm":  {kind: flagBool},
		"json":     {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 1 || strings.TrimSpace(flags.values["store"]) == "" {
		return adaptersFail(stderr, usagef("bank remove requires <id> and --store <dir>"))
	}
	result, err := adapters.BankRemove(adapters.BankRemoveOptions{
		StoreDir: flags.values["store"],
		ID:       flags.positional[0],
		Operator: flags.values["operator"],
		Confirm:  flags.bools["confirm"],
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printBankRemove(stdout, result)
	return exitOK
}

func runAdaptersBankVerify(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankVerifyUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"store": {kind: flagValue},
		"id":    {kind: flagValue},
		"json":  {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 || strings.TrimSpace(flags.values["store"]) == "" {
		return adaptersFail(stderr, usagef("bank verify requires --store <dir>"))
	}
	report, err := adapters.VerifyBank(adapters.BankVerifyOptions{StoreDir: flags.values["store"], ID: flags.values["id"]})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, report); code != exitOK {
			return code
		}
	} else {
		printBankVerify(stdout, report)
	}
	if !report.OK {
		return exitVerification
	}
	return exitOK
}

func runAdaptersBankStatus(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankStatusUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"store": {kind: flagValue},
		"json":  {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 || strings.TrimSpace(flags.values["store"]) == "" {
		return adaptersFail(stderr, usagef("bank status requires --store <dir>"))
	}
	status, err := adapters.BankStatus(adapters.BankStatusOptions{StoreDir: flags.values["store"]})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, status); code != exitOK {
			return code
		}
	} else {
		printBankStatus(stdout, status)
	}
	if !status.Integrity.OK {
		return exitVerification
	}
	return exitOK
}

func runAdaptersBankEval(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, bankEvalUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"store":            {kind: flagValue},
		"id":               {kind: flagValue},
		"out":              {kind: flagValue},
		"m21-dir":          {kind: flagValue},
		"soup-bin":         {kind: flagValue},
		"worker":           {kind: flagValue},
		"ssh-host":         {kind: flagValue},
		"remote-root":      {kind: flagValue},
		"remote-lab-root":  {kind: flagValue},
		"remote-soup":      {kind: flagValue},
		"baseline-verdict": {kind: flagValue},
		"max-tokens":       {kind: flagValue},
		"confirm-remote":   {kind: flagBool},
		"cleanup-remote":   {kind: flagBool},
		"timeout":          {kind: flagValue},
		"json":             {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return adaptersFail(stderr, usagef("bank eval takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	opts := adapters.BankEvalOptions{
		StoreDir:        flags.values["store"],
		ID:              flags.values["id"],
		OutDir:          flags.values["out"],
		M21Dir:          flags.values["m21-dir"],
		SoupBin:         flags.values["soup-bin"],
		Worker:          flags.values["worker"],
		SSHHost:         flags.values["ssh-host"],
		RemoteRoot:      flags.values["remote-root"],
		RemoteLabRoot:   flags.values["remote-lab-root"],
		RemoteSoup:      flags.values["remote-soup"],
		BaselineVerdict: flags.values["baseline-verdict"],
		ConfirmRemote:   flags.bools["confirm-remote"],
		CleanupRemote:   flags.bools["cleanup-remote"],
	}
	if value, ok := flags.values["max-tokens"]; ok {
		number, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || number < 1 || number > 4096 {
			return adaptersFail(stderr, usagef("option --max-tokens must be an integer 1..4096 (got %q)", value))
		}
		opts.MaxTokens = number
	}
	if value, ok := flags.values["timeout"]; ok {
		duration, err := time.ParseDuration(strings.TrimSpace(value))
		if err != nil || duration <= 0 {
			return adaptersFail(stderr, usagef("option --timeout must be a positive duration (got %q)", value))
		}
		opts.Timeout = duration
	}
	result, err := adapters.EvaluateBankAdapter(opts)
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, result); code != exitOK {
			return code
		}
	} else {
		printBankEval(stdout, result)
	}
	if !result.Passed {
		return exitRuntime
	}
	return exitOK
}

// --- human printers ---------------------------------------------------------

func printBankAddResult(writer io.Writer, result *adapters.BankAddResult) {
	fmt.Fprintln(writer, "lin adapters bank add")
	printField(writer, "adapter", fmt.Sprintf("%s (%s; domains=%s)", result.Adapter.ID, result.Adapter.Name, strings.Join(result.Adapter.Domains, ",")))
	printField(writer, "status", result.Status)
	printField(writer, "eval", fmt.Sprintf("%s (safety=%d/%d m14=%d/%d overall=%d/%d holdout=%s)", result.EvalVerdict, result.Adapter.Eval.SafetyPassed, result.Adapter.Eval.SafetyTotal, result.Adapter.Eval.M14Passed, result.Adapter.Eval.M14Total, result.Adapter.Eval.OverallPassed, result.Adapter.Eval.OverallTotal, bankHoldoutText(result.Adapter.Eval.HoldoutLoss)))
	printField(writer, "base", fmt.Sprintf("%s @ %s (hash %s)", result.Adapter.Base.Model, shortDigest(result.Adapter.Base.Revision), result.Adapter.Base.Fingerprint))
	printField(writer, "artifact", result.ArtifactDir)
	printField(writer, "manifest", fmt.Sprintf("%s (sha256 %s)", result.ManifestPath, result.ManifestSHA256))
	printField(writer, "store", result.Store)
	printField(writer, "sequence", strconv.Itoa(result.Sequence))
	if result.Migrated {
		printField(writer, "migrated", "legacy M21 store index materialised into adapter-bank.json")
	}
	printField(writer, "history", fmt.Sprintf("event %d %s", result.HistoryEvent.Seq, result.HistoryEvent.Action))
	if result.Message != "" {
		printField(writer, "message", result.Message)
	}
	if result.Next != "" {
		printField(writer, "next", result.Next)
	}
	if result.Status == adapters.BankStatusRejected {
		printField(writer, "RESULT", "REJECTED — eval FAIL recorded as evidence; this adapter cannot be activated")
	} else {
		printField(writer, "RESULT", "CANDIDATE — activate with --operator <name> --confirm --task <tag>")
	}
}

func bankHoldoutText(value *float64) string {
	if value == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.4f", *value)
}

func printBankList(writer io.Writer, result *adapters.BankListResult) {
	fmt.Fprintln(writer, "lin adapters bank list")
	printField(writer, "store", result.Store)
	if !result.Exists {
		printField(writer, "bank", "none (empty store)")
		printField(writer, "adapters", "0")
		return
	}
	if result.Legacy {
		printField(writer, "legacy", "M21 store view (read-only; first bank mutation materialises adapter-bank.json)")
	}
	if result.Base != nil {
		printField(writer, "base", fmt.Sprintf("%s @ %s (hash %s, fingerprint %s)", result.Base.Model, result.Base.Revision, result.Base.Hash, result.Base.Fingerprint))
	}
	printField(writer, "adapters", fmt.Sprintf("%d (active=%d candidate=%d archived=%d rejected=%d)", result.Counts["total"], result.Counts["active"], result.Counts["candidate"], result.Counts["archived"], result.Counts["rejected"]))
	for _, adapter := range result.Adapters {
		marker := " "
		if adapter.Status == adapters.BankStatusActive {
			marker = "*"
		}
		tasks := "-"
		if len(adapter.Tasks) > 0 {
			tasks = strings.Join(adapter.Tasks, ",")
		}
		sessions := "-"
		if len(adapter.Sessions) > 0 {
			sessions = strings.Join(adapter.Sessions, ",")
		}
		printField(writer, marker+" adapter", fmt.Sprintf("%s status=%s domain=%s eval=%s tasks=%s sessions=%s artifact=%s", adapter.ID, adapter.Status, strings.Join(adapter.Domains, ","), adapter.Eval.Verdict, tasks, sessions, adapter.Artifact.Path))
	}
	for _, task := range sortedStringKeys(result.Selection.Mappings) {
		printField(writer, "mapping", fmt.Sprintf("%s -> %s", task, result.Selection.Mappings[task]))
	}
	for _, session := range sortedStringKeys(result.Selection.Sessions) {
		printField(writer, "session", fmt.Sprintf("%s -> %s", session, result.Selection.Sessions[session]))
	}
}

func printBankShow(writer io.Writer, adapter *adapters.BankAdapterView, info *adapters.BankLoadInfo) {
	fmt.Fprintln(writer, "lin adapters bank show")
	printField(writer, "store", info.StoreDir)
	if info.Legacy {
		printField(writer, "legacy", "M21 store view (not yet materialised)")
	}
	printField(writer, "adapter", fmt.Sprintf("%s (%s)", adapter.ID, adapter.Name))
	printField(writer, "description", adapter.Description)
	printField(writer, "domain", fmt.Sprintf("%s (%s)", adapter.Domain, strings.Join(adapter.Domains, ",")))
	printField(writer, "status", adapter.Status)
	printField(writer, "base", fmt.Sprintf("%s @ %s (hash %s, fingerprint %s)", adapter.Base.Model, adapter.Base.Revision, adapter.Base.Hash, adapter.Base.Fingerprint))
	printField(writer, "method", fmt.Sprintf("%s rank=%d alpha=%d dropout=%g targets=%s", adapter.Method, adapter.Rank, adapter.LoRA.Alpha, adapter.LoRA.Dropout, strings.Join(adapter.LoRA.TargetModules, ",")))
	printField(writer, "dataset-hash", fmt.Sprintf("sft=%s train=%s val=%s manifest=%s rows=%d/%d", adapter.DatasetHash, shortDigest(adapter.Dataset.TrainSHA256), shortDigest(adapter.Dataset.ValSHA256), shortDigest(adapter.Dataset.ManifestSHA256), adapter.Dataset.TrainRows, adapter.Dataset.ValRows))
	printField(writer, "eval", fmt.Sprintf("%s passed=%t safety=%d/%d m14=%d/%d overall=%d/%d holdout=%s", adapter.Eval.Verdict, adapter.Eval.Passed, adapter.Eval.SafetyPassed, adapter.Eval.SafetyTotal, adapter.Eval.M14Passed, adapter.Eval.M14Total, adapter.Eval.OverallPassed, adapter.Eval.OverallTotal, bankHoldoutText(adapter.Eval.HoldoutLoss)))
	printField(writer, "eval-verdict-sha256", adapter.Eval.VerdictSHA256)
	printField(writer, "run", fmt.Sprintf("%s profile=%s worker=%s operator=%s soup=%s holdout=%s", adapter.Run.RunID, adapter.Run.Profile, adapter.Run.Worker, adapter.Run.Operator, adapter.Run.SoupVersion, bankHoldoutText(adapter.Run.HoldoutLoss)))
	printField(writer, "artifact", fmt.Sprintf("%s (adapter=%s manifest=%s)", adapter.Artifact.Path, adapter.Artifact.AdapterPath, adapter.Artifact.ManifestPath))
	printField(writer, "adapter-dir", adapter.AdapterDir)
	printField(writer, "manifest-sha256", adapter.Artifact.ManifestSHA256)
	printField(writer, "provenance", fmt.Sprintf("source=%s operator=%s m21Version=%s runDir=%s evalDir=%s", adapter.Provenance.Source, adapter.Provenance.Operator, adapter.Provenance.M21Version, adapter.Provenance.RunDir, adapter.Provenance.EvalDir))
	tasks := "-"
	if len(adapter.Tasks) > 0 {
		tasks = strings.Join(adapter.Tasks, ",")
	}
	sessions := "-"
	if len(adapter.Sessions) > 0 {
		sessions = strings.Join(adapter.Sessions, ",")
	}
	printField(writer, "tasks", tasks)
	printField(writer, "sessions", sessions)
	for _, file := range adapter.Artifact.Files {
		printField(writer, "  file", fmt.Sprintf("%s (%d bytes, sha256 %s)", file.Name, file.Bytes, shortDigest(file.SHA256)))
	}
	if adapter.RejectionReason != "" {
		printField(writer, "rejection", adapter.RejectionReason)
	}
}

func printBankChangeResult(writer io.Writer, title string, result *adapters.BankChangeResult) {
	fmt.Fprintln(writer, title)
	printField(writer, "adapter", fmt.Sprintf("%s status=%s", result.Adapter.ID, result.Adapter.Status))
	printField(writer, "changed", strconv.FormatBool(result.Changed))
	if result.Migrated {
		printField(writer, "migrated", "legacy M21 store index materialised into adapter-bank.json")
	}
	if len(result.Tasks) > 0 {
		printField(writer, "tasks", strings.Join(result.Tasks, ","))
	}
	if len(result.Sessions) > 0 {
		printField(writer, "sessions", strings.Join(result.Sessions, ","))
	}
	for key, previous := range result.Replaced {
		printField(writer, "replaced", fmt.Sprintf("%s was %s", key, previous))
	}
	printField(writer, "active", strings.Join(result.Selection.Active, ","))
	for _, task := range sortedStringKeys(result.Selection.Mappings) {
		printField(writer, "mapping", fmt.Sprintf("%s -> %s", task, result.Selection.Mappings[task]))
	}
	for _, session := range sortedStringKeys(result.Selection.Sessions) {
		printField(writer, "session", fmt.Sprintf("%s -> %s", session, result.Selection.Sessions[session]))
	}
	printField(writer, "sequence", strconv.Itoa(result.Sequence))
	if result.HistoryEvent != nil {
		printField(writer, "history", fmt.Sprintf("event %d %s", result.HistoryEvent.Seq, result.HistoryEvent.Action))
	}
	if result.Message != "" {
		printField(writer, "message", result.Message)
	}
	printField(writer, "RESULT", "OK")
}

func printBankRoute(writer io.Writer, decision *adapters.RouteDecision) {
	fmt.Fprintln(writer, "lin adapters bank route")
	printField(writer, "selected", decision.Selected)
	if decision.AdapterID != "" {
		printField(writer, "adapter", fmt.Sprintf("%s (%s)", decision.AdapterID, decision.AdapterName))
	}
	printField(writer, "base", fmt.Sprintf("%s @ %s (hash %s, fingerprint %s)", decision.Base.Model, decision.Base.Revision, decision.Base.Hash, decision.Base.Fingerprint))
	printField(writer, "path", decision.Path)
	if decision.AdapterModelSHA256 != "" {
		printField(writer, "adapter-model-sha256", decision.AdapterModelSHA256)
		printField(writer, "manifest-sha256", decision.ManifestSHA256)
	}
	printField(writer, "decision", decision.Decision)
	printField(writer, "reason", decision.Reason)
	if decision.Heuristic != nil {
		tag := decision.Heuristic.Tag
		if decision.Heuristic.Ambiguous {
			tag = "ambiguous"
		}
		printField(writer, "heuristic", fmt.Sprintf("tag=%s tags=%s prompt-sha256=%s prompt-runes=%d", tag, strings.Join(decision.Heuristic.Tags, ","), shortDigest(decision.Heuristic.PromptSHA256), decision.Heuristic.PromptRunes))
	}
	printField(writer, "verified", strconv.FormatBool(decision.Verified))
	printField(writer, "logged", strconv.FormatBool(decision.Logged))
	if decision.RouteLog != "" {
		printField(writer, "route-log", decision.RouteLog)
	}
	printField(writer, "RESULT", "ROUTED")
}

func printBankExport(writer io.Writer, exported *adapters.ExportResult) {
	fmt.Fprintln(writer, "lin adapters bank export")
	printField(writer, "selected", exported.Selected)
	if exported.AdapterID != "" {
		printField(writer, "adapter", fmt.Sprintf("%s (%s)", exported.AdapterID, exported.AdapterName))
	}
	printField(writer, "base", fmt.Sprintf("%s @ %s (hash %s, fingerprint %s)", exported.Base.Model, exported.Base.Revision, exported.Base.Hash, exported.Base.Fingerprint))
	printField(writer, "path", exported.Path)
	if exported.AdapterID != "" {
		printField(writer, "manifest", fmt.Sprintf("%s (sha256 %s)", exported.ManifestPath, exported.ManifestSHA256))
		printField(writer, "run-manifest", exported.RunManifestPath)
		printField(writer, "eval-verdict", exported.EvalVerdictPath)
		if exported.Eval != nil {
			printField(writer, "eval", fmt.Sprintf("%s safety=%d/%d m14=%d/%d holdout=%s", exported.Eval.Verdict, exported.Eval.SafetyPassed, exported.Eval.SafetyTotal, exported.Eval.M14Passed, exported.Eval.M14Total, bankHoldoutText(exported.Eval.HoldoutLoss)))
		}
	}
	printField(writer, "decision", exported.Decision)
	printField(writer, "reason", exported.Reason)
	printField(writer, "verified", strconv.FormatBool(exported.Verified))
	printField(writer, "logged", strconv.FormatBool(exported.Logged))
	if exported.RouteLog != "" {
		printField(writer, "route-log", exported.RouteLog)
	}
	printField(writer, "RESULT", "EXPORTED (runtime config only; no weights loaded or merged)")
}

func printBankRollback(writer io.Writer, result *adapters.BankRollbackResult) {
	fmt.Fprintln(writer, "lin adapters bank rollback")
	printField(writer, "from-active", strings.Join(result.From.Active, ","))
	printField(writer, "to-active", strings.Join(result.To.Active, ","))
	for _, task := range sortedStringKeys(result.To.Mappings) {
		printField(writer, "mapping", fmt.Sprintf("%s -> %s", task, result.To.Mappings[task]))
	}
	for _, session := range sortedStringKeys(result.To.Sessions) {
		printField(writer, "session", fmt.Sprintf("%s -> %s", session, result.To.Sessions[session]))
	}
	if result.PrevSeq > 0 {
		printField(writer, "previous-selection-seq", strconv.Itoa(result.PrevSeq))
	}
	if result.TargetSeq > 0 {
		printField(writer, "target-selection-seq", strconv.Itoa(result.TargetSeq))
	}
	printField(writer, "sequence", strconv.Itoa(result.Sequence))
	printField(writer, "history", fmt.Sprintf("event %d %s", result.Event.Seq, result.Event.Action))
	if result.Message != "" {
		printField(writer, "message", result.Message)
	}
	printField(writer, "RESULT", "ROLLED BACK")
}

func printBankRemove(writer io.Writer, result *adapters.BankRemoveResult) {
	fmt.Fprintln(writer, "lin adapters bank remove")
	printField(writer, "adapter", fmt.Sprintf("%s (%s)", result.ID, result.Name))
	printField(writer, "prior-status", result.PriorStatus)
	printField(writer, "legacy", strconv.FormatBool(result.Legacy))
	printField(writer, "artifact-removed", strconv.FormatBool(result.ArtifactRemoved))
	printField(writer, "sequence", strconv.Itoa(result.Sequence))
	printField(writer, "history", fmt.Sprintf("event %d %s", result.HistoryEvent.Seq, result.HistoryEvent.Action))
	if result.Message != "" {
		printField(writer, "message", result.Message)
	}
	printField(writer, "RESULT", "REMOVED")
}

func printBankVerify(writer io.Writer, report *adapters.BankVerifyReport) {
	fmt.Fprintln(writer, "lin adapters bank verify")
	printField(writer, "store", report.Store)
	if report.Legacy {
		printField(writer, "legacy", "M21 store view (read-only)")
	}
	if report.Base != nil {
		printField(writer, "base", fmt.Sprintf("%s @ %s (hash %s)", report.Base.Model, report.Base.Revision, report.Base.Hash))
	}
	printField(writer, "selection", fmt.Sprintf("active=%s mappings=%d sessions=%d", strings.Join(report.Selection.Active, ","), len(report.Selection.Mappings), len(report.Selection.Sessions)))
	printField(writer, "history", fmt.Sprintf("%d event(s)", report.HistoryEvents))
	for _, problem := range report.Problems {
		printField(writer, "problem", problem)
	}
	for _, entry := range report.Entries {
		status := "OK"
		if !entry.OK {
			status = "FAILED"
		}
		printField(writer, "  adapter", fmt.Sprintf("%s [%s] eval=%s base-match=%t artifact=%t — %s", entry.ID, entry.Status, entry.EvalVerdict, entry.BaseMatch, entry.ArtifactOK, status))
		for _, problem := range entry.Problems {
			printField(writer, "    problem", problem)
		}
	}
	if report.OK {
		printField(writer, "RESULT", "VERIFIED")
	} else {
		printField(writer, "RESULT", "FAILED — integrity problems above")
	}
}

func printBankStatus(writer io.Writer, status *adapters.BankStatusReport) {
	fmt.Fprintln(writer, "lin adapters bank status")
	printField(writer, "store", status.Store)
	printField(writer, "bank", status.BankPath)
	if status.Legacy {
		printField(writer, "legacy", "M21 store view (read-only until first bank mutation)")
	}
	if status.Base != nil {
		printField(writer, "base", fmt.Sprintf("%s @ %s (hash %s, fingerprint %s)", status.Base.Model, status.Base.Revision, status.Base.Hash, status.Base.Fingerprint))
	}
	printField(writer, "counts", fmt.Sprintf("total=%d active=%d candidate=%d archived=%d rejected=%d", status.Counts["total"], status.Counts["active"], status.Counts["candidate"], status.Counts["archived"], status.Counts["rejected"]))
	printField(writer, "active", strings.Join(status.Active, ","))
	for _, task := range sortedStringKeys(status.Mappings) {
		printField(writer, "mapping", fmt.Sprintf("%s -> %s", task, status.Mappings[task]))
	}
	for _, session := range sortedStringKeys(status.Sessions) {
		printField(writer, "session", fmt.Sprintf("%s -> %s", session, status.Sessions[session]))
	}
	printField(writer, "sequence", fmt.Sprintf("%d (%d history event(s))", status.Sequence, status.HistoryEvents))
	if status.MigratedFrom != nil {
		printField(writer, "migrated-from", fmt.Sprintf("%s (index sha256 %s, current=%s, previous=%s)", status.MigratedFrom.Source, shortDigest(status.MigratedFrom.IndexSHA256), status.MigratedFrom.LegacyCurrent, status.MigratedFrom.LegacyPrevious))
	}
	printField(writer, "integrity", strconv.FormatBool(status.Integrity.OK))
	for _, problem := range status.Integrity.Problems {
		printField(writer, "problem", problem)
	}
	if status.Integrity.OK {
		printField(writer, "RESULT", "OK — bank verified")
	} else {
		printField(writer, "RESULT", "INTEGRITY FAILED — see problems above")
	}
}

func printBankEval(writer io.Writer, result *adapters.BankEvalResult) {
	fmt.Fprintln(writer, "lin adapters bank eval")
	printField(writer, "entry", result.EntryID)
	printField(writer, "stored-verdict", result.StoredVerdict)
	printField(writer, "fresh-verdict", result.FreshVerdict)
	printField(writer, "matches-stored", strconv.FormatBool(result.MatchesStored))
	printField(writer, "bank-updated", strconv.FormatBool(result.BankUpdated))
	printField(writer, "eval-dir", result.OutDir)
	printField(writer, "verdict-file", result.VerdictPath)
	printField(writer, "verdict-sha256", result.VerdictSHA256)
	if result.Verdict != nil {
		printField(writer, "scores", fmt.Sprintf("safety=%d/%d m14-subset=%d/%d overall=%d/%d holdout=%s", result.Verdict.Scores.Safety.Passed, result.Verdict.Scores.Safety.Total, result.Verdict.Scores.M14Core.Passed, result.Verdict.Scores.M14Core.Total, result.Verdict.Scores.Overall.Passed, result.Verdict.Scores.Overall.Total, bankHoldoutText(result.Verdict.Holdout.Value)))
		for _, reason := range result.Verdict.Reasons {
			printField(writer, "reason", reason)
		}
	}
	if result.Message != "" {
		printField(writer, "message", result.Message)
	}
	if result.Passed {
		printField(writer, "RESULT", "PASS — fresh evidence written; the bank registry is unchanged")
	} else {
		printField(writer, "RESULT", "FAIL — fresh evidence written; the bank registry is unchanged")
	}
}

func sortedStringKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
