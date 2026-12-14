package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/linhome/lin/internal/worker"
)

const workerUsage = `lin worker — untrusted worker side of the M18 home/worker boundary

The home process is the trusted core (line, memory, journals, keys). A worker
is a disposable hand: it runs one bounded task in a fresh temporary work
directory and returns an outbox that the home validates and never trusts.

commands:
  run   read <work>/task.json, run the allowlisted harness, and write
        outbox/result.json + outbox/manifest.json with hashes

Workers are normally started by "lin dispatch", which supplies the clean
environment and the per-task token. "lin worker run" refuses to start in a
home-like environment (DSH_HOME, provider keys, a real USERPROFILE/HOME, host
temp), outside a work directory, or with a task whose token or paths do not
belong to it.

exit codes: 0 task ok, 1 task failed, 2 usage/invalid input,
            3 data/verification, 4 safety refusal
`

const workerRunUsage = `usage: lin worker run --work <work-dir> [--allow <name=path>]... [--json]

Reads <work-dir>/task.json, verifies the per-task token in LIN_WORKER_TOKEN
and the home-copied inputs, runs the allowlisted harness with cwd
<work-dir>/work and a clean environment (fake HOME/TEMP inside the work dir,
no token, no DSH_HOME, no provider keys), captures stdout/stderr and artifacts
under the task budgets, and writes outbox/result.json + outbox/manifest.json.

options:
  --work <dir>           work directory prepared by "lin dispatch" (required)
  --allow <name=path>    allowlist a harness executable by name (repeatable);
                         harness exec resolves task.program through this list
                         and harness dsh-headless requires the name
                         "dsh-headless"
  --json                 also write the result document to stdout

The harness environment is rebuilt from scratch: allowlisted system variables,
a system-only PATH, a disposable HOME/USERPROFILE/TEMP inside the work dir,
LIN_WORKER_* paths, and (for dsh-headless) a disposable DSH_HOME. The
per-task token stays in the worker process only; it is never passed to a
harness. A worker never writes memory, journals, keys or home paths.
`

const dispatchUsage = `usage: lin dispatch [options]

Runs one task across the home/worker boundary. The home creates a fresh work
directory under the work root (never inside a live home), writes task.json,
copies explicit inputs, spawns the worker with a scrubbed environment and a
per-task token, enforces the wall-clock timeout (killing the process tree on
expiry) and the size budgets, then validates the outbox manifest, every file
hash/size and the task/token binding. The worker result is untrusted data:
home prints only validated fields (sanitized for human output) and writes
nothing the worker produced into memory, journals, keys or the workspace.
With --adopt, named verified artifacts are copied into a reviewed inbox and
marked pending review; nothing is adopted automatically.

task options:
  --task <text>              task instruction passed to the worker (prompt)
  --harness <name>           mock (default) | exec | dsh-headless
  --mock-op <op>             mock harness op: echo (default), artifact, sleep,
                             fail, env-probe, oversize
  --mock-sleep-ms <n>        sleep duration for --mock-op sleep
  --mock-bytes <n>           artifact size for --mock-op oversize
  --program <name>           allowlisted program name for --harness exec
  --arg <value>              argument for the harness program (repeatable;
                             use --arg=--flag for values that start with -)
  --profile <name>           DSH profile for --harness dsh-headless (default headless)
  --dsh-bin <path>           allowlist <path> as "dsh-headless" (sugar for
                             --allow dsh-headless=<path>)
  --allow <name=path>        allowlist a harness executable (repeatable)
  --input <path>             copy a regular file outside live homes into the
                             worker's input/ directory (repeatable)

budget options:
  --timeout <duration>       hard wall-clock timeout (default 30s, 100ms..10m)
  --max-stdout <bytes>       captured stdout cap (default 262144)
  --max-stderr <bytes>       captured stderr cap (default 65536)
  --max-artifact <bytes>     per-artifact cap (default 4194304)
  --max-total <bytes>        stdout+stderr+artifacts cap (default 16777216)
  --max-artifacts <n>        artifact count cap (default 32)

selector / runtime options:
  --work-root <dir>          parent for the fresh work dir (default OS temp;
                             must not overlap a live home)
  --worker-bin <path>        worker executable (default: this lin binary)
  --worker-arg <arg>         extra argument appended to the worker command
                             (repeatable; testing/advanced)
  --cleanup                  remove the work dir after a successful dispatch
                             (evidence is kept on failure)
  --adopt <artifact>         after validation, copy this artifact (exact path
                             as printed, e.g. artifacts/report.txt) into the
                             reviewed inbox (repeatable; requires --inbox)
  --inbox <dir>              reviewed inbox for --adopt; never overwritten
  --json                     machine-readable dispatch outcome

exit codes: 0 ok, 1 worker failed/timed out/crashed, 2 usage/invalid input,
            3 untrusted result rejected (malformed, hash/size/extra-file
              mismatch, oversize), 4 safety refusal (home fence, wrong
              task/token binding, worker refusal, path escape)
`

func runWorker(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, workerUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, workerUsage)
		return exitOK
	case "run":
		return runWorkerRun(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin worker: unknown command %q\n\n%s", args[0], workerUsage)
		return exitUsage
	}
}

func workerFail(stderr io.Writer, err error) int {
	code := classifyExitCode(err)
	fmt.Fprintf(stderr, "lin worker: %s\n", strings.TrimPrefix(err.Error(), "worker: "))
	return code
}

func dispatchFail(stderr io.Writer, err error) int {
	code := classifyExitCode(err)
	message := strings.TrimPrefix(err.Error(), "dispatch: ")
	message = strings.TrimPrefix(message, "worker: ")
	fmt.Fprintf(stderr, "lin dispatch: %s\n", message)
	return code
}

func parseWorkerAllowList(raw []string) ([]worker.AllowEntry, error) {
	entries := make([]worker.AllowEntry, 0, len(raw))
	for _, item := range raw {
		entry, err := worker.ParseAllowEntry(item)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	if err := worker.ValidateAllowEntries(entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func runWorkerRun(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, workerRunUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"work":  {kind: flagValue},
		"allow": {kind: flagValue},
		"json":  {kind: flagBool},
	})
	if err != nil {
		return workerFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return workerFail(stderr, usagef("worker run takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	workDir := strings.TrimSpace(flags.values["work"])
	if workDir == "" {
		return workerFail(stderr, usagef("worker run: missing required option --work"))
	}
	allow, err := parseWorkerAllowList(flags.multi["allow"])
	if err != nil {
		return workerFail(stderr, err)
	}
	result, err := worker.RunWorker(worker.RunOptions{
		WorkDir: workDir,
		Env:     os.Environ(),
		Allow:   allow,
	})
	if err != nil {
		return workerFail(stderr, err)
	}
	if result == nil {
		return workerFail(stderr, fmt.Errorf("worker: run returned no result and no error"))
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, result); code != exitOK {
			return code
		}
	} else {
		fmt.Fprintln(stdout, "lin worker run")
		printField(stdout, "task", result.TaskID)
		printField(stdout, "harness", result.Harness)
		printField(stdout, "status", result.Status)
		printField(stdout, "exit-code", fmt.Sprintf("%d", result.ExitCode))
		printField(stdout, "summary", worker.SanitizeForDisplay(result.Summary, 160))
		printField(stdout, "stdout", fmt.Sprintf("%s (%d bytes, sha256 %s)", result.Stdout.Path, result.Stdout.Bytes, result.Stdout.SHA256))
		printField(stdout, "stderr", fmt.Sprintf("%s (%d bytes, sha256 %s)", result.Stderr.Path, result.Stderr.Bytes, result.Stderr.SHA256))
		printField(stdout, "artifacts", fmt.Sprintf("%d", len(result.Artifacts)))
		for _, artifact := range result.Artifacts {
			printField(stdout, "  artifact", fmt.Sprintf("%s (%d bytes, sha256 %s)", worker.SanitizeForDisplay(artifact.Path, 120), artifact.Bytes, artifact.SHA256))
		}
		if result.Error != "" {
			printField(stdout, "error", worker.SanitizeForDisplay(result.Error, 240))
		}
		printField(stdout, "result", "written (outbox/result.json + outbox/manifest.json)")
	}
	if result.Status != worker.StatusOK {
		fmt.Fprintf(stderr, "lin worker: task %s failed (exit %d): %s\n", result.TaskID, result.ExitCode, worker.SanitizeForDisplay(result.Error, 300))
		return exitRuntime
	}
	return exitOK
}

func runDispatch(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, dispatchUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"task":          {kind: flagValue},
		"harness":       {kind: flagValue},
		"mock-op":       {kind: flagValue},
		"mock-sleep-ms": {kind: flagValue},
		"mock-bytes":    {kind: flagValue},
		"program":       {kind: flagValue},
		"arg":           {kind: flagValue},
		"profile":       {kind: flagValue},
		"dsh-bin":       {kind: flagValue},
		"allow":         {kind: flagValue},
		"input":         {kind: flagValue},
		"timeout":       {kind: flagValue},
		"max-stdout":    {kind: flagValue},
		"max-stderr":    {kind: flagValue},
		"max-artifact":  {kind: flagValue},
		"max-total":     {kind: flagValue},
		"max-artifacts": {kind: flagValue},
		"work-root":     {kind: flagValue},
		"worker-bin":    {kind: flagValue},
		"worker-arg":    {kind: flagValue},
		"cleanup":       {kind: flagBool},
		"adopt":         {kind: flagValue},
		"inbox":         {kind: flagValue},
		"json":          {kind: flagBool},
	})
	if err != nil {
		return dispatchFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return dispatchFail(stderr, usagef("dispatch takes no positional arguments (use --task <text>; got %q)", strings.Join(flags.positional, " ")))
	}
	opts := worker.DispatchOptions{
		TaskPrompt: flags.values["task"],
		Harness:    flags.values["harness"],
		MockOp:     flags.values["mock-op"],
		Program:    flags.values["program"],
		Args:       flags.multi["arg"],
		Profile:    flags.values["profile"],
		Inputs:     flags.multi["input"],
		WorkRoot:   flags.values["work-root"],
		WorkerBin:  flags.values["worker-bin"],
		WorkerArgs: flags.multi["worker-arg"],
		Adopt:      flags.multi["adopt"],
		Inbox:      flags.values["inbox"],
		Cleanup:    flags.bools["cleanup"],
		Timeout:    0,
	}
	allow, err := parseWorkerAllowList(flags.multi["allow"])
	if err != nil {
		return dispatchFail(stderr, err)
	}
	if dshBin := strings.TrimSpace(flags.values["dsh-bin"]); dshBin != "" {
		entry, err := worker.ParseAllowEntry(worker.HarnessDSHHeadless + "=" + dshBin)
		if err != nil {
			return dispatchFail(stderr, err)
		}
		allow = append(allow, entry)
	}
	opts.Allow = allow
	if value, present := flags.values["timeout"]; present {
		duration, err := time.ParseDuration(strings.TrimSpace(value))
		if err != nil {
			return dispatchFail(stderr, usagef("option --timeout must be a duration such as 30s or 500ms (got %q)", value))
		}
		opts.Timeout = duration
	}
	integerLimits := []struct {
		flag   string
		target *int64
	}{
		{"mock-sleep-ms", &opts.MockSleepMS},
		{"mock-bytes", &opts.MockBytes},
		{"max-stdout", &opts.Limits.MaxStdoutBytes},
		{"max-stderr", &opts.Limits.MaxStderrBytes},
		{"max-artifact", &opts.Limits.MaxArtifactBytes},
		{"max-total", &opts.Limits.MaxTotalBytes},
	}
	for _, item := range integerLimits {
		if value, present := flags.values[item.flag]; present {
			number, err := parsePositiveInteger("--"+item.flag, value)
			if err != nil {
				return dispatchFail(stderr, err)
			}
			*item.target = number
		}
	}
	if value, present := flags.values["max-artifacts"]; present {
		number, err := parsePositiveInteger("--max-artifacts", value)
		if err != nil {
			return dispatchFail(stderr, err)
		}
		opts.Limits.MaxArtifacts = int(number)
	}

	result, dispatchErr := worker.Dispatch(opts)
	if result != nil {
		if flags.bools["json"] {
			if code := writeJSON(stdout, stderr, result); code != exitOK {
				return code
			}
		} else {
			printDispatchResult(stdout, result)
		}
	}
	if dispatchErr != nil {
		return dispatchFail(stderr, dispatchErr)
	}
	return exitOK
}

func printDispatchResult(writer io.Writer, result *worker.DispatchResult) {
	fmt.Fprintln(writer, "lin dispatch")
	printField(writer, "task", result.TaskID)
	printField(writer, "status", result.Status)
	printField(writer, "harness", result.Harness)
	printField(writer, "exit-code", fmt.Sprintf("%d", result.ExitCode))
	printField(writer, "worker-exit", fmt.Sprintf("%d", result.WorkerExitCode))
	printField(writer, "work-dir", result.WorkDir)
	if result.Result != nil {
		printField(writer, "result", fmt.Sprintf("%s (%s, exit %d)", result.ResultPath, result.Result.Status, result.Result.ExitCode))
		printField(writer, "manifest-sha256", result.ManifestSHA256)
		printField(writer, "result-sha256", result.ResultSHA256)
		printField(writer, "summary", worker.SanitizeForDisplay(result.Result.Summary, 200))
		if result.Result.Error != "" {
			printField(writer, "worker-error", worker.SanitizeForDisplay(result.Result.Error, 240))
		}
		printField(writer, "stdout", fmt.Sprintf("%s (%d bytes, sha256 %s)", result.Result.Stdout.Path, result.Result.Stdout.Bytes, result.Result.Stdout.SHA256))
		printField(writer, "stderr", fmt.Sprintf("%s (%d bytes, sha256 %s)", result.Result.Stderr.Path, result.Result.Stderr.Bytes, result.Result.Stderr.SHA256))
		printField(writer, "artifacts", fmt.Sprintf("%d", len(result.Result.Artifacts)))
		for _, artifact := range result.Result.Artifacts {
			printField(writer, "  artifact", fmt.Sprintf("%s (%d bytes, sha256 %s)", worker.SanitizeForDisplay(artifact.Path, 120), artifact.Bytes, artifact.SHA256))
		}
	} else if result.ResultPath != "" && result.ExitCode != 0 {
		printField(writer, "result", "none accepted (evidence preserved under the work dir)")
	}
	if result.WorkerStderr != "" {
		printField(writer, "worker-stderr", worker.SanitizeForDisplay(result.WorkerStderr, 240))
	}
	if result.Error != "" {
		printField(writer, "error", worker.SanitizeForDisplay(result.Error, 300))
	}
	for _, adopted := range result.Adopted {
		printField(writer, "adopted", fmt.Sprintf("%s -> %s (%s, sha256 %s)", worker.SanitizeForDisplay(adopted.Path, 120), worker.SanitizeForDisplay(adopted.Name, 80), result.Inbox, adopted.SHA256))
	}
	if result.Inbox != "" {
		printField(writer, "inbox", result.Inbox)
	}
	switch result.Status {
	case worker.DispatchOK:
		printField(writer, "RESULT", "OK — verified manifest/hashes; untrusted worker output, review before use")
		if len(result.Adopted) > 0 {
			printField(writer, "review", "adopted artifacts are pending review; not written to memory, journals or keys")
		}
	default:
		printField(writer, "RESULT", strings.ToUpper(result.Status)+" — evidence kept; no worker output accepted as home state")
	}
}
