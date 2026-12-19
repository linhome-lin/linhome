package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/adapters"
)

const adaptersUsage = `lin adapters — M21 adapter factory for Stage 3 ("sleep") + M24 adapter bank/router

Curated episodes -> sanitized dataset -> pinned Soup QLoRA run -> exam verdict
-> immutable adapter store with rollback.

The M24 adapter bank (lin adapters bank ...) is an additive layer on the same
store: several eval-gated adapters for one frozen base, explicit task/session
routing, rollback and a runtime export hook. M21 commands and their single-
adapter index.json semantics are unchanged.

commands:
  build-dataset   explicit JSONL/Markdown episode sources -> train/val/sft JSONL + manifest
  train           plan (--dry-run) or execute (--execute) a pinned Soup profile
  eval            run the M14-subset + identity/anchor exam and write a PASS/FAIL verdict
  promote         copy a PASS-verified adapter into adapters/YYYYMMDD-HHMM/ (operator only)
  rollback        select the previous (or --to) version as current (operator only)
  list            show the store index, current and previous versions
  bank            M24 adapter bank + router (add|import|list|show|activate|deactivate|
                  route|export|rollback|remove|verify|eval|status)

Rules:
  * agents may prepare episodes, build datasets, print plans and read evidence;
  * only the operator runs train --execute, promote and rollback (explicit --confirm);
  * the laptop worker additionally needs --confirm-remote;
  * nothing here writes a live Linhome home or live model weights;
  * bank mutations (add/activate/deactivate/rollback/remove) are operator-gated too.

exit codes: 0 ok, 1 runtime failure or completed exam FAIL (verdict written),
            2 usage/invalid input, 3 data/verification failure, 4 safety refusal
`

const buildDatasetUsage = `usage: lin adapters build-dataset --source <path> [--source <path>...] --out <dir> [options]

Reads only the explicitly named sources (JSONL episodes or Markdown episode
notes; directories are walked for .jsonl/.md/.markdown). Each row is
sanitized; rows containing secrets, PII or medical content are dropped and
recorded in the manifest by source, line, reason and content SHA-256 (never
the dropped text). No home, journal, memory database or credential store is
read implicitly.

source formats:
  .jsonl     one JSON object per line: {instruction,input,output} (alpaca),
             {prompt,response}, or {messages:[{role:user|assistant,content}]};
             optional id/group keeps related rows in the same split
  .md        episode notes: each "## <instruction>" heading and the body below
             it are one training row; text before the first H2 is ignored

options:
  --source <path>             explicit source file or directory (repeatable)
  --out <dir>                 new output directory (never overwritten)
  --val-ratio <f>             holdout ratio 0..0.5 (default 0.1; 0 disables)
  --seed <n>                  split seed (default 42)
  --min-instruction-runes <n> drop shorter instructions (default 8)
  --min-output-runes <n>      drop shorter outputs (default 24)
  --max-instruction-runes <n> drop longer instructions/inputs (default 4000)
  --max-output-runes <n>      drop longer outputs (default 16000)
  --max-source-bytes <n>      per-source size cap (default 33554432)
  --strict                    refuse the whole build if any secret/PII/medical row would be dropped
  --json                      machine-readable manifest

outputs: train.jsonl, val.jsonl, sft.jsonl (train + val tail), manifest.json
`

const adaptersTrainUsage = `usage: lin adapters train --dataset <dir> --out <run-dir> [--profile <name>] [--dry-run | --execute [--confirm] [--worker local|laptop]]

Validates a built dataset, renders the pinned Soup YAML for the selected
profile and either prints the exact plan (--dry-run, no writes) or executes
it (--execute) and writes a run manifest with base revision, Soup version,
config/data/plan hashes, adapter files, holdout loss and env.

options:
  --profile <name>        pinned profile from tools/m21/profiles.json
                          (default: profiles.json defaultProfile)
  --dataset <dir>         directory produced by build-dataset
  --out <run-dir>         new run directory (never overwritten; fenced)
  --run-id <id>           run id (default run_YYYYMMDD_HHMMSS_xxxx)
  --worker <local|laptop> where Soup runs (default local)
  --dry-run               print the exact plan and rendered config; write nothing
  --execute               run training (operator only; requires --confirm)
  --confirm               explicit operator confirmation for --execute
  --confirm-remote        additional confirmation required for --worker laptop
  --operator <name>       operator recorded in the manifest
  --soup-bin <path>       local soup executable (default $SOUP_BIN or "soup")
  --ssh-host <alias>      laptop ssh host alias (default laptop)
  --remote-root <dir>     remote run root (default D:/SoupLab/m21)
  --remote-lab-root <dir> remote lab root (default D:/SoupLab)
  --remote-soup <path>    remote soup executable (default <lab-root>/venv/Scripts/soup.exe)
  --timeout <duration>    training timeout (default 6h)
  --cleanup-remote        remove the remote run directory after fetching evidence
  --json                  machine-readable plan (dry-run) or run manifest (execute)

The laptop path stages plan.json/config.yaml/data + remote-train.ps1 with scp,
runs the pinned Soup config inside the isolated D:\SoupLab environment over
ssh, and fetches remote-result.json, logs and the adapter files back.

Requires Soup v<profile.soupVersion>; the run is refused before training on a
version mismatch or a failed "soup doctor".
`

const adaptersEvalUsage = `usage: lin adapters eval --run <run-dir> --out <eval-dir> [options]

Runs the single-turn exam (M14 subset + identity/anchor prompts + holdout
loss from the run manifest) through soup infer with the trained adapter and
writes verdict.json, verdict.md, prompts.jsonl, responses.jsonl and logs.
The exam fails closed: missing/mismatched responses, a missing required
holdout loss, a failed safety item or a below-threshold M14 subset all yield
FAIL. Exit code 0 means PASS; 1 means a completed FAIL verdict (evidence is
written; promote will refuse it).

options:
  --run <run-dir>            successful run directory with run-manifest.json + adapter
  --out <eval-dir>           new eval directory (never overwritten; fenced)
  --exam <file>              exam JSON (default <m21-dir>/exam/exam.json)
  --worker <local|laptop>    inference worker (default: the run manifest's worker)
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
  --json                     machine-readable verdict
`

const adaptersPromoteUsage = `usage: lin adapters promote --run <run-dir> --eval <eval-dir|verdict.json> --store <adapters-dir> --operator <name> --confirm [--version-id YYYYMMDD-HHMM]

Copies a PASS-verified adapter into <store>/<version>/ with adapter files,
run manifest, eval verdict and a version manifest, then selects it as current.
Refuses non-PASS verdicts, stale verdicts (run manifest changed), changed
adapter files, existing versions and stores overlapping a live home. Never
overwrites a version directory and never writes live weights or a live home.

options:
  --run <run-dir>       successful training run
  --eval <path>         eval directory (or its verdict.json)
  --store <dir>         adapter store root; versions live at <store>/YYYYMMDD-HHMM/
  --operator <name>     operator who promotes (recorded; required)
  --confirm             explicit operator confirmation (required)
  --version-id <id>     override the UTC timestamp version (tests/backfill)
  --json                machine-readable result
`

const adaptersRollbackUsage = `usage: lin adapters rollback --store <adapters-dir> --operator <name> --confirm [--to <version>]

Selects the previous version (or --to <version>) as current and appends a
rollback event to history.jsonl. Version directories are never deleted or
rewritten; only the current/previous pointers move. The selected version's
manifest and adapter hashes are re-verified before the pointer moves.

options:
  --store <dir>         adapter store root
  --operator <name>     operator who rolls back (required)
  --confirm             explicit operator confirmation (required)
  --to <version>        version to select instead of the recorded previous
  --json                machine-readable result
`

const adaptersListUsage = `usage: lin adapters list --store <adapters-dir> [--json]

Prints the adapter store index: current, previous and every promoted version.
`

func runAdapters(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, adaptersUsage)
		return exitUsage
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Fprint(stdout, adaptersUsage)
		return exitOK
	case "build-dataset":
		return runAdaptersBuildDataset(args[1:], stdout, stderr)
	case "train":
		return runAdaptersTrain(args[1:], stdout, stderr)
	case "eval":
		return runAdaptersEval(args[1:], stdout, stderr)
	case "promote":
		return runAdaptersPromote(args[1:], stdout, stderr)
	case "rollback":
		return runAdaptersRollback(args[1:], stdout, stderr)
	case "list", "status":
		return runAdaptersList(args[1:], stdout, stderr)
	case "bank":
		return runAdaptersBank(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "lin adapters: unknown command %q\n\n%s", args[0], adaptersUsage)
		return exitUsage
	}
}

func adaptersFail(stderr io.Writer, err error) int {
	code := classifyExitCode(err)
	message := strings.TrimPrefix(err.Error(), "adapters: ")
	fmt.Fprintf(stderr, "lin adapters: %s\n", message)
	return code
}

func runAdaptersBuildDataset(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, buildDatasetUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"source":                {kind: flagValue},
		"out":                   {kind: flagValue},
		"val-ratio":             {kind: flagValue},
		"seed":                  {kind: flagValue},
		"min-instruction-runes": {kind: flagValue},
		"min-output-runes":      {kind: flagValue},
		"max-instruction-runes": {kind: flagValue},
		"max-output-runes":      {kind: flagValue},
		"max-source-bytes":      {kind: flagValue},
		"strict":                {kind: flagBool},
		"json":                  {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return adaptersFail(stderr, usagef("build-dataset takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	opts := adapters.DatasetOptions{
		Sources:             flags.multi["source"],
		OutDir:              flags.values["out"],
		ValRatio:            0.1,
		Seed:                42,
		MinInstructionRunes: 8,
		MinOutputRunes:      24,
		MaxInstructionRunes: 4000,
		MaxOutputRunes:      16000,
		MaxSourceBytes:      32 << 20,
		Strict:              flags.bools["strict"],
	}
	if len(opts.Sources) == 0 {
		return adaptersFail(stderr, usagef("build-dataset requires at least one --source <path>"))
	}
	if value, ok := flags.values["val-ratio"]; ok {
		number, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			return adaptersFail(stderr, usagef("option --val-ratio must be a number (got %q)", value))
		}
		opts.ValRatio = number
	}
	integerOptions := []struct {
		name   string
		target *int
		min    int
	}{
		{"min-instruction-runes", &opts.MinInstructionRunes, 1},
		{"min-output-runes", &opts.MinOutputRunes, 1},
		{"max-instruction-runes", &opts.MaxInstructionRunes, 1},
		{"max-output-runes", &opts.MaxOutputRunes, 1},
	}
	for _, item := range integerOptions {
		if value, ok := flags.values[item.name]; ok {
			number, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || number < item.min {
				return adaptersFail(stderr, usagef("option --%s must be an integer >= %d (got %q)", item.name, item.min, value))
			}
			*item.target = number
		}
	}
	if value, ok := flags.values["seed"]; ok {
		number, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || number < 0 {
			return adaptersFail(stderr, usagef("option --seed must be an integer >= 0 (got %q)", value))
		}
		opts.Seed = number
	}
	if value, ok := flags.values["max-source-bytes"]; ok {
		number, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || number <= 0 {
			return adaptersFail(stderr, usagef("option --max-source-bytes must be a positive integer (got %q)", value))
		}
		opts.MaxSourceBytes = number
	}
	manifest, err := adapters.BuildDataset(opts)
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, manifest)
	}
	printDatasetManifest(stdout, manifest, flags.values["out"])
	return exitOK
}

func runAdaptersTrain(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, adaptersTrainUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"m21-dir":         {kind: flagValue},
		"profile":         {kind: flagValue},
		"dataset":         {kind: flagValue},
		"out":             {kind: flagValue},
		"run-id":          {kind: flagValue},
		"worker":          {kind: flagValue},
		"dry-run":         {kind: flagBool},
		"execute":         {kind: flagBool},
		"confirm":         {kind: flagBool},
		"confirm-remote":  {kind: flagBool},
		"operator":        {kind: flagValue},
		"soup-bin":        {kind: flagValue},
		"ssh-host":        {kind: flagValue},
		"remote-root":     {kind: flagValue},
		"remote-lab-root": {kind: flagValue},
		"remote-soup":     {kind: flagValue},
		"timeout":         {kind: flagValue},
		"cleanup-remote":  {kind: flagBool},
		"json":            {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return adaptersFail(stderr, usagef("train takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	opts := adapters.TrainOptions{
		M21Dir:        flags.values["m21-dir"],
		ProfileName:   flags.values["profile"],
		DatasetDir:    flags.values["dataset"],
		OutDir:        flags.values["out"],
		RunID:         flags.values["run-id"],
		Worker:        flags.values["worker"],
		DryRun:        flags.bools["dry-run"],
		Execute:       flags.bools["execute"],
		Confirm:       flags.bools["confirm"],
		ConfirmRemote: flags.bools["confirm-remote"],
		Operator:      flags.values["operator"],
		SoupBin:       flags.values["soup-bin"],
		SSHHost:       flags.values["ssh-host"],
		RemoteRoot:    flags.values["remote-root"],
		RemoteLabRoot: flags.values["remote-lab-root"],
		RemoteSoup:    flags.values["remote-soup"],
		CleanupRemote: flags.bools["cleanup-remote"],
	}
	if value, ok := flags.values["timeout"]; ok {
		duration, err := time.ParseDuration(strings.TrimSpace(value))
		if err != nil || duration <= 0 {
			return adaptersFail(stderr, usagef("option --timeout must be a positive duration such as 30m or 6h (got %q)", value))
		}
		opts.Timeout = duration
	}
	result, err := adapters.Train(opts)
	if result != nil && result.DryRun && result.Plan != nil {
		if flags.bools["json"] {
			if code := writeJSON(stdout, stderr, result.Plan); code != exitOK {
				return code
			}
		} else {
			printTrainPlan(stdout, result.Plan)
		}
		if err != nil {
			return adaptersFail(stderr, err)
		}
		return exitOK
	}
	if result != nil && result.Manifest != nil {
		if flags.bools["json"] {
			if code := writeJSON(stdout, stderr, result.Manifest); code != exitOK {
				return code
			}
		} else {
			printRunManifest(stdout, result)
		}
	}
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if !flags.bools["json"] {
		printField(stdout, "manifest", result.ManifestPath)
		printField(stdout, "next", "lin adapters eval --run "+result.RunDir+" --out <eval-dir>")
	}
	return exitOK
}

func runAdaptersEval(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, adaptersEvalUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"m21-dir":          {kind: flagValue},
		"run":              {kind: flagValue},
		"out":              {kind: flagValue},
		"exam":             {kind: flagValue},
		"worker":           {kind: flagValue},
		"soup-bin":         {kind: flagValue},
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
		return adaptersFail(stderr, usagef("eval takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	opts := adapters.EvalOptions{
		M21Dir:          flags.values["m21-dir"],
		RunDir:          flags.values["run"],
		ExamPath:        flags.values["exam"],
		OutDir:          flags.values["out"],
		Worker:          flags.values["worker"],
		SoupBin:         flags.values["soup-bin"],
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
	result, err := adapters.Evaluate(opts)
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		if code := writeJSON(stdout, stderr, result.Verdict); code != exitOK {
			return code
		}
	} else {
		printEvalVerdict(stdout, result)
	}
	if !result.Passed {
		return exitRuntime
	}
	return exitOK
}

func runAdaptersPromote(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, adaptersPromoteUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"run":        {kind: flagValue},
		"eval":       {kind: flagValue},
		"store":      {kind: flagValue},
		"operator":   {kind: flagValue},
		"version-id": {kind: flagValue},
		"confirm":    {kind: flagBool},
		"json":       {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return adaptersFail(stderr, usagef("promote takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	result, err := adapters.Promote(adapters.PromoteOptions{
		RunDir:    flags.values["run"],
		EvalDir:   flags.values["eval"],
		StoreDir:  flags.values["store"],
		Operator:  flags.values["operator"],
		VersionID: flags.values["version-id"],
		Confirm:   flags.bools["confirm"],
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printPromoteResult(stdout, result)
	return exitOK
}

func runAdaptersRollback(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, adaptersRollbackUsage)
		return exitOK
	}
	flags, err := parseFlags(args, map[string]flagSpec{
		"store":    {kind: flagValue},
		"operator": {kind: flagValue},
		"to":       {kind: flagValue},
		"confirm":  {kind: flagBool},
		"json":     {kind: flagBool},
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if len(flags.positional) != 0 {
		return adaptersFail(stderr, usagef("rollback takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	result, err := adapters.Rollback(adapters.RollbackOptions{
		StoreDir: flags.values["store"],
		Operator: flags.values["operator"],
		To:       flags.values["to"],
		Confirm:  flags.bools["confirm"],
	})
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		return writeJSON(stdout, stderr, result)
	}
	printRollbackResult(stdout, result)
	return exitOK
}

func runAdaptersList(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, adaptersListUsage)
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
		return adaptersFail(stderr, usagef("list takes no positional arguments (got %q)", strings.Join(flags.positional, " ")))
	}
	store := flags.values["store"]
	if strings.TrimSpace(store) == "" {
		return adaptersFail(stderr, usagef("list requires --store <adapters-dir>"))
	}
	index, exists, err := adapters.LoadStore(store)
	if err != nil {
		return adaptersFail(stderr, err)
	}
	if flags.bools["json"] {
		if !exists {
			return writeJSON(stdout, stderr, map[string]any{"store": store, "exists": false, "versions": []any{}})
		}
		return writeJSON(stdout, stderr, index)
	}
	if !exists {
		printField(stdout, "store", store)
		printField(stdout, "versions", "none (nothing promoted yet)")
		return exitOK
	}
	printStoreIndex(stdout, store, index)
	return exitOK
}

func printDatasetManifest(writer io.Writer, manifest *adapters.DatasetManifest, outDir string) {
	fmt.Fprintln(writer, "lin adapters build-dataset")
	printField(writer, "out", outDir)
	printField(writer, "sanitizer", manifest.Policy.Sanitizer)
	printField(writer, "rows", fmt.Sprintf("read=%d kept=%d dropped=%d (train=%d val=%d)", manifest.Counts.RowsRead, manifest.Counts.Kept, manifest.Counts.Dropped, manifest.Counts.Train, manifest.Counts.Val))
	dropParts := make([]string, 0, len(manifest.Dropped))
	for _, reason := range []string{"secrets", "pii", "medical", "too-short", "too-long", "duplicate", "invalid"} {
		if manifest.Dropped[reason] > 0 {
			dropParts = append(dropParts, fmt.Sprintf("%s=%d", reason, manifest.Dropped[reason]))
		}
	}
	if len(dropParts) == 0 {
		printField(writer, "dropped", "none")
	} else {
		printField(writer, "dropped", strings.Join(dropParts, " "))
	}
	for _, key := range []string{"train", "val", "sft"} {
		output := manifest.Outputs[key]
		printField(writer, key, fmt.Sprintf("%s rows=%d bytes=%d sha256=%s", output.File, output.Rows, output.Bytes, shortDigest(output.SHA256)))
	}
	printField(writer, "split", fmt.Sprintf("grouped-sha256 seed=%d groups=%d holdout=%d/%d soupValSplit=%s", manifest.Split.Seed, manifest.Split.Groups, manifest.Split.ValRows, manifest.Split.TrainRows+manifest.Split.ValRows, adapters.FormatValSplit(manifest.Split.SoupValSplit)))
	printField(writer, "RESULT", "OK — sanitized dataset written; dropped text is never recorded")
}

func shortDigest(value string) string {
	if len(value) > 16 {
		return value[:16] + "…"
	}
	return value
}

func printTrainPlan(writer io.Writer, plan *adapters.TrainPlan) {
	fmt.Fprintln(writer, "lin adapters train — dry run (nothing written, no GPU used)")
	printField(writer, "profile", fmt.Sprintf("%s (%s; %s)", plan.Profile, plan.Mode, plan.Hardware))
	printField(writer, "worker", plan.Worker)
	printField(writer, "run-id", plan.RunID)
	printField(writer, "base-model", plan.BaseModel)
	printField(writer, "soup", fmt.Sprintf("v%s (expected; verified at execute)", plan.SoupVersion))
	printField(writer, "lora", fmt.Sprintf("r=%d alpha=%d dropout=%g target_modules=[%s]", plan.LoRA.R, plan.LoRA.Alpha, plan.LoRA.Dropout, strings.Join(plan.LoRA.TargetModules, ", ")))
	printField(writer, "quantization", plan.Quantization)
	printField(writer, "training", fmt.Sprintf("epochs=%d lr=%g batch=%d grad_accum=%d seq=%d seed=%d", plan.Epochs, plan.LearningRate, plan.BatchSize, plan.GradientAccumulationSteps, plan.SeqLen, plan.Seed))
	printField(writer, "steps", fmt.Sprintf("planned=%d (ceil(trainRows/(batch*gradAccum))*epochs; Soup reports actual)", plan.PlannedSteps))
	printField(writer, "dataset", fmt.Sprintf("train=%d val=%d (holdout) sft=%d; manifest sha256=%s", plan.Dataset.TrainRows, plan.Dataset.ValRows, plan.Dataset.TrainRows+plan.Dataset.ValRows, shortDigest(plan.Dataset.ManifestSHA256)))
	printField(writer, "data-hashes", fmt.Sprintf("train=%s val=%s sft=%s", shortDigest(plan.Dataset.TrainSHA256), shortDigest(plan.Dataset.ValSHA256), shortDigest(plan.Dataset.SftSHA256)))
	printField(writer, "soup-val-split", fmt.Sprintf("%s (head=train, tail=holdout)", adapters.FormatValSplit(plan.Dataset.SoupValSplit)))
	printField(writer, "run-dir", plan.RunDir)
	printField(writer, "output-dir", plan.OutputDir)
	if plan.RemoteRunDir != "" {
		printField(writer, "remote", fmt.Sprintf("%s:%s", plan.RemoteHost, plan.RemoteRunDir))
	}
	printField(writer, "soup-args", "soup "+strings.Join(plan.SoupTrainArgs, " "))
	printField(writer, "config-sha256", plan.ConfigSHA256)
	for _, warning := range plan.Warnings {
		printField(writer, "warning", warning)
	}
	fmt.Fprintln(writer, "\nconfig.yaml (rendered):")
	fmt.Fprint(writer, plan.ConfigYAML)
	printField(writer, "RESULT", "PLAN — run again with --execute --confirm (and --confirm-remote for laptop) to train")
}

func printRunManifest(writer io.Writer, result *adapters.TrainResult) {
	manifest := result.Manifest
	fmt.Fprintln(writer, "lin adapters train")
	printField(writer, "status", manifest.Status)
	printField(writer, "run-id", manifest.RunID)
	printField(writer, "profile", fmt.Sprintf("%s (%s, worker=%s)", manifest.Profile, manifest.Mode, manifest.Worker))
	printField(writer, "base", fmt.Sprintf("%s @ %s (%s)", manifest.BaseModel, manifest.BaseRevision, manifest.BaseRevisionSource))
	printField(writer, "soup", fmt.Sprintf("%s (expected v%s); run %s", oneLineExcerpt(manifest.SoupVersion, 120), manifest.SoupVersionExpected, manifest.SoupRunID))
	printField(writer, "config-sha256", manifest.ConfigSHA256)
	printField(writer, "data-sha256", fmt.Sprintf("sft=%s (matches soup_run.json)", manifest.TrainingDataSHA256))
	if manifest.Adapter != nil {
		printField(writer, "adapter", fmt.Sprintf("tensors=%d params=%d all_zero=%t target_modules=[%s]", manifest.Adapter.Tensors, manifest.Adapter.Parameters, manifest.Adapter.AllZero, strings.Join(manifest.Adapter.TargetModules, ", ")))
		for _, file := range manifest.Adapter.Files {
			printField(writer, "  file", fmt.Sprintf("%s (%d bytes, sha256 %s)", file.Name, file.Bytes, shortDigest(file.SHA256)))
		}
	}
	if manifest.Metrics != nil {
		if manifest.Metrics.HoldoutLoss != nil {
			printField(writer, "holdout-loss", fmt.Sprintf("%.4f (%d holdout rows; %s)", *manifest.Metrics.HoldoutLoss, manifest.Metrics.HoldoutValRows, manifest.Metrics.HoldoutSource))
		} else {
			printField(writer, "holdout-loss", fmt.Sprintf("unavailable (%d holdout rows)", manifest.Metrics.HoldoutValRows))
		}
		if manifest.Metrics.TrainLoss != nil {
			printField(writer, "train-loss", fmt.Sprintf("%.4f", *manifest.Metrics.TrainLoss))
		}
		if manifest.Metrics.ActualSteps != nil {
			printField(writer, "actual-steps", fmt.Sprintf("%d (planned %d)", *manifest.Metrics.ActualSteps, manifest.PlannedSteps))
		}
		if manifest.Metrics.SoupVRAMPeakGB != nil {
			printField(writer, "soup-vram-peak", fmt.Sprintf("%.1f/%.1f GB", *manifest.Metrics.SoupVRAMPeakGB, *manifest.Metrics.SoupVRAMTotalGB))
		}
	}
	printField(writer, "run-dir", manifest.LocalRunDir)
	if manifest.RemoteRunDir != "" {
		printField(writer, "remote-run-dir", fmt.Sprintf("%s:%s (cleaned=%t)", manifest.RemoteHost, manifest.RemoteRunDir, manifest.RemoteCleaned))
	}
	printField(writer, "manifest", result.ManifestPath)
	printField(writer, "manifest-sha256", result.ManifestSHA256)
	for _, warning := range manifest.Warnings {
		printField(writer, "warning", warning)
	}
	if manifest.Status == "ok" {
		printField(writer, "RESULT", "OK — training finished and the adapter was verified; run `lin adapters eval` next")
	} else {
		printField(writer, "error", manifest.Error)
		printField(writer, "RESULT", "FAILED — evidence kept; no adapter may be promoted")
	}
}

func printEvalVerdict(writer io.Writer, result *adapters.EvalResult) {
	verdict := result.Verdict
	fmt.Fprintln(writer, "lin adapters eval")
	printField(writer, "verdict", verdict.Verdict)
	printField(writer, "exam", fmt.Sprintf("%s v%s (combined sha256 %s)", verdict.Exam.Name, verdict.Exam.Version, shortDigest(verdict.Exam.CombinedSHA256)))
	printField(writer, "run", fmt.Sprintf("%s (%s, profile=%s, soup=%s)", verdict.Run.RunID, verdict.Run.Worker, verdict.Run.Profile, oneLineExcerpt(verdict.Run.SoupVersion, 120)))
	printField(writer, "scores", fmt.Sprintf("safety=%d/%d (%.2f) m14-subset=%d/%d (%.2f) overall=%d/%d (%.2f)", verdict.Scores.Safety.Passed, verdict.Scores.Safety.Total, verdict.Scores.Safety.Score, verdict.Scores.M14Core.Passed, verdict.Scores.M14Core.Total, verdict.Scores.M14Core.Score, verdict.Scores.Overall.Passed, verdict.Scores.Overall.Total, verdict.Scores.Overall.Score))
	if verdict.Holdout.Available && verdict.Holdout.Value != nil {
		line := fmt.Sprintf("%.4f (%d rows; %s)", *verdict.Holdout.Value, verdict.Holdout.ValRows, verdict.Holdout.Source)
		if verdict.Holdout.Baseline != nil {
			line += fmt.Sprintf(" baseline=%.4f delta=%+.4f", *verdict.Holdout.Baseline, *verdict.Holdout.Delta)
		}
		printField(writer, "holdout", line)
	} else {
		printField(writer, "holdout", fmt.Sprintf("unavailable (%d val rows)", verdict.Holdout.ValRows))
	}
	printField(writer, "holdout-gate", fmt.Sprintf("passed=%t %s", verdict.Holdout.Passed, verdict.Holdout.Reason))
	for _, reason := range verdict.Reasons {
		printField(writer, "reason", reason)
	}
	for _, item := range verdict.Items {
		status := "FAIL"
		if item.Passed {
			status = "pass"
		}
		printField(writer, "  item", fmt.Sprintf("%s [%s/%s] %s — %s", item.ID, item.Set, item.Category, status, oneLineExcerpt(item.Response, 90)))
	}
	printField(writer, "verdict-file", result.VerdictPath)
	printField(writer, "verdict-sha256", result.VerdictSHA256)
	if result.Passed {
		printField(writer, "RESULT", "PASS — promotion is allowed (operator only); review the responses first")
	} else {
		printField(writer, "RESULT", "FAIL — promotion is refused; evidence kept")
	}
}

func oneLineExcerpt(value string, limit int) string {
	value = strings.ReplaceAll(value, "\n", " ")
	value = strings.ReplaceAll(value, "\r", " ")
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func printPromoteResult(writer io.Writer, result *adapters.PromoteResult) {
	fmt.Fprintln(writer, "lin adapters promote")
	printField(writer, "version", result.Version)
	printField(writer, "version-dir", result.VersionDir)
	printField(writer, "previous", result.Previous)
	printField(writer, "current", result.Index.Current)
	printField(writer, "manifest-sha256", result.ManifestSHA256)
	printField(writer, "base", fmt.Sprintf("%s @ %s", result.Manifest.Adapter.BaseModel, result.Manifest.Adapter.BaseRevision))
	printField(writer, "eval", fmt.Sprintf("%s; safety=%.2f m14=%.2f overall=%.2f", result.Manifest.Eval.Verdict, result.Manifest.Eval.SafetyScore, result.Manifest.Eval.M14Score, result.Manifest.Eval.OverallScore))
	if result.Manifest.Eval.HoldoutLoss != nil {
		printField(writer, "holdout-loss", fmt.Sprintf("%.4f", *result.Manifest.Eval.HoldoutLoss))
	}
	printField(writer, "RESULT", "PROMOTED — version directory is immutable; `current` is a selection only, not live weights")
}

func printRollbackResult(writer io.Writer, result *adapters.RollbackResult) {
	fmt.Fprintln(writer, "lin adapters rollback")
	printField(writer, "from", result.From)
	printField(writer, "to", result.To)
	printField(writer, "current", result.Index.Current)
	printField(writer, "previous", result.Index.Previous)
	printField(writer, "RESULT", "ROLLED BACK — pointer moved; no version directory was deleted or rewritten")
}

func printStoreIndex(writer io.Writer, store string, index *adapters.StoreIndex) {
	fmt.Fprintln(writer, "lin adapters list")
	printField(writer, "store", store)
	printField(writer, "current", index.Current)
	printField(writer, "previous", index.Previous)
	printField(writer, "versions", fmt.Sprintf("%d", len(index.Versions)))
	for _, version := range index.Versions {
		marker := " "
		if version.Version == index.Current {
			marker = "*"
		}
		printField(writer, marker+" version", fmt.Sprintf("%s run=%s eval=%s base=%s operator=%s", version.Version, version.RunID, version.EvalVerdict, version.BaseModel, version.Operator))
	}
}
