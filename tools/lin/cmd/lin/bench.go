package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/linhome/lin/internal/bench"
)

const benchUsage = `lin bench — Brain Parity Benchmark (sanitized task suite through lin chat)

Runs a sanitized task set end-to-end through the workshop harness (` + "`lin chat`" + `:
system prompt, home AGENTS.md, optional living-memory injection, six native tools,
durable journal), grades each task with deterministic checks, and writes a JSON +
Markdown report with per-category scores, a provisional parity gate, model/runtime
provenance, time and tokens.

usage:
  lin bench --list [--tasks <file>] [--json]
  lin bench --mock [options]
  lin bench --local-model <name> [--cache-root <dir>] [--ctx <n>] [--threads <n>] [options]
  lin bench --base-url <url> --model <id> [--provider-name <route>] --allow-remote [options]

providers (choose exactly one unless --list):
  --mock                    offline scripted oracle: proves the harness and the graders
                            (no model; loopback mock only; 100% is a ceiling, not a brain)
  --local-model <name>      start a pinned llama.cpp sidecar for this run (verified cache;
                            no download): smoke, qwen2.5-1.5b, qwen2.5-7b, qwen2.5-7b-q5,
                            qwen2.5-14b, mistral-small-3.2-24b, qwen3-30b-a3b,
                            llama-3.3-70b, llama-3.3-70b-q5, ternary-bonsai-2-27b,
                            ternary-bonsai-2-27b-q2
  --base-url <url> --model <id>
                            use an already-running Messages endpoint; loopback is fine,
                            a non-loopback URL additionally needs --allow-remote and
                            DEEPSEEK_API_KEY in the environment (future rented reference)

common options:
  --tasks <file|dir>        task set (default: <repo>/tools/lin/bench/tasks.json)
  --only <id>[,<id>...]     run only these task ids (repeatable; marks the run partial)
  --categories <key>[,...]  run only these categories (repeatable; marks the run partial)
  --out <dir>               report base directory (default: <repo>/bench-results/lin-brain)
  --work-dir <dir>          per-task work root (default: <repo>/.soak/bench; must not
                            overlap the live home)
  --run-id <id>             explicit run id (letters, digits, . _ -)
  --cache-root <dir>        local runtime cache (default: $LIN_LOCAL_CACHE, else
                            <repo>/tools/local-runtime/.cache); needs the verified model
  --ctx <n>                 local sidecar context window (default 8192)
  --threads <n>             local llama-server threads (default: the runtime default)
  --variant <name>          local runtime variant (default cpu): cpu, cuda (alias
                            cuda-12.4), cuda-13.5, prism-cpu, prism-cuda-12.4; the PrismML
                            fork variants are required for the PTQ1_0 ternary preset
  --gpu-layers <n>          llama-server -ngl value (default 0 for cpu, 99 for CUDA
                            variants; a partial count requests partial offload)
  --temp <f>                local sampling temperature (default 0 = greedy)
  --seed <n>                local RNG seed (default 1)
  --effort <level>          off (default), low, high, max
  --max-tokens <n>          per-response output cap (default: suite default)
  --max-turns <n>           model-call cap per task (default: suite default)
  --timeout <seconds>       per-task wall timeout (default: suite default)
  --gate                    exit 1 when the parity gate does not PASS (full runs only)
  --quiet                   do not print per-task progress on stderr
  --json                    print the report (or task list) as JSON on stdout

exit codes: 0 run completed (or --list), 1 runtime/gate failure, 2 usage,
            3 verification/data failure, 4 safety refusal
`

func runBench(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, benchUsage)
		return exitOK
	}
	rest, repeated, err := splitRepeatedFlags(args, map[string]bool{"only": true, "categories": true})
	if err != nil {
		fmt.Fprintf(stderr, "lin bench: %v\n", err)
		return exitUsage
	}
	spec := map[string]flagSpec{
		"tasks":         {kind: flagValue},
		"list":          {kind: flagBool},
		"json":          {kind: flagBool},
		"mock":          {kind: flagBool},
		"local-model":   {kind: flagValue},
		"base-url":      {kind: flagValue},
		"model":         {kind: flagValue},
		"provider-name": {kind: flagValue},
		"allow-remote":  {kind: flagBool},
		"cache-root":    {kind: flagValue},
		"ctx":           {kind: flagValue},
		"threads":       {kind: flagValue},
		"variant":       {kind: flagValue},
		"gpu-layers":    {kind: flagValue},
		"temp":          {kind: flagValue},
		"seed":          {kind: flagValue},
		"effort":        {kind: flagValue},
		"max-tokens":    {kind: flagValue},
		"max-turns":     {kind: flagValue},
		"timeout":       {kind: flagValue},
		"out":           {kind: flagValue},
		"work-dir":      {kind: flagValue},
		"run-id":        {kind: flagValue},
		"gate":          {kind: flagBool},
		"quiet":         {kind: flagBool},
	}
	flags, err := parseFlags(rest, spec)
	if err != nil {
		fmt.Fprintf(stderr, "lin bench: %v\n", err)
		return exitUsage
	}
	if len(flags.positional) > 0 {
		fmt.Fprintf(stderr, "lin bench: unexpected positional argument %q\n", flags.positional[0])
		return exitUsage
	}
	only := splitListValues(repeated["only"])
	categories := splitListValues(repeated["categories"])

	suite, err := bench.LoadSuite(flags.values["tasks"])
	if err != nil {
		return benchFail(stderr, err)
	}
	if flags.bools["list"] {
		return printBenchList(suite, flags.bools["json"], stdout)
	}

	opts := bench.Options{
		TasksPath:   flags.values["tasks"],
		OutDir:      flags.values["out"],
		WorkDir:     flags.values["work-dir"],
		Only:        only,
		Categories:  categories,
		Mock:        flags.bools["mock"],
		LocalModel:  strings.TrimSpace(flags.values["local-model"]),
		LocalCache:  flags.values["cache-root"],
		Variant:     strings.TrimSpace(flags.values["variant"]),
		BaseURL:     strings.TrimSpace(flags.values["base-url"]),
		Model:       strings.TrimSpace(flags.values["model"]),
		Provider:    strings.TrimSpace(flags.values["provider-name"]),
		AllowRemote: flags.bools["allow-remote"],
		RunID:       strings.TrimSpace(flags.values["run-id"]),
		Effort:      strings.TrimSpace(flags.values["effort"]),
		Chat: func(ctx context.Context, chatArgs []string, stdin io.Reader, chatOut, chatErr io.Writer) int {
			return runChatContext(ctx, chatArgs, stdin, chatOut, chatErr)
		},
	}
	if !flags.bools["quiet"] {
		opts.Progress = stderr
	}
	if opts.BaseURL != "" {
		if err := validateBenchBaseURL(opts.BaseURL); err != nil {
			fmt.Fprintf(stderr, "lin bench: %v\n", err)
			return exitUsage
		}
	}
	if value := flags.values["ctx"]; value != "" {
		parsed, parseErr := parseNonNegativeInteger("--ctx", value)
		if parseErr != nil {
			fmt.Fprintf(stderr, "lin bench: %v\n", parseErr)
			return exitUsage
		}
		opts.CtxSize = int(parsed)
	}
	if value := flags.values["threads"]; value != "" {
		parsed, parseErr := parseNonNegativeInteger("--threads", value)
		if parseErr != nil {
			fmt.Fprintf(stderr, "lin bench: %v\n", parseErr)
			return exitUsage
		}
		opts.Threads = int(parsed)
	}
	if value, present := flags.values["gpu-layers"]; present {
		parsed, parseErr := parseNonNegativeInteger("--gpu-layers", value)
		if parseErr != nil {
			fmt.Fprintf(stderr, "lin bench: %v\n", parseErr)
			return exitUsage
		}
		opts.GPULayers = int(parsed)
		opts.GPULayersSet = true
	}
	if value := flags.values["max-tokens"]; value != "" {
		parsed, parseErr := parsePositiveInteger("--max-tokens", value)
		if parseErr != nil {
			fmt.Fprintf(stderr, "lin bench: %v\n", parseErr)
			return exitUsage
		}
		opts.MaxTokens = int(parsed)
	}
	if value := flags.values["max-turns"]; value != "" {
		parsed, parseErr := parsePositiveInteger("--max-turns", value)
		if parseErr != nil {
			fmt.Fprintf(stderr, "lin bench: %v\n", parseErr)
			return exitUsage
		}
		opts.MaxTurns = int(parsed)
	}
	if value := flags.values["timeout"]; value != "" {
		parsed, parseErr := parsePositiveInteger("--timeout", value)
		if parseErr != nil {
			fmt.Fprintf(stderr, "lin bench: %v\n", parseErr)
			return exitUsage
		}
		opts.TimeoutSec = int(parsed)
	}
	opts.Temp = 0
	if value, present := flags.values["temp"]; present {
		parsed, parseErr := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if parseErr != nil || parsed < 0 || parsed > 2 {
			fmt.Fprintf(stderr, "lin bench: --temp must be a number between 0 and 2 (got %q)\n", value)
			return exitUsage
		}
		opts.Temp = parsed
	}
	opts.Seed = 1
	if value, present := flags.values["seed"]; present {
		parsed, parseErr := parseNonNegativeInteger("--seed", value)
		if parseErr != nil {
			fmt.Fprintf(stderr, "lin bench: %v\n", parseErr)
			return exitUsage
		}
		opts.Seed = int(parsed)
	}
	if opts.LocalModel != "" && opts.CtxSize == 0 {
		opts.CtxSize = 8192
	}
	// --mock never runs the local sidecar; reject local-only flags there so a
	// mistaken invocation cannot silently look like a local run.
	if flags.bools["mock"] && (flags.values["cache-root"] != "" || flags.values["ctx"] != "" || flags.values["threads"] != "" || flags.values["variant"] != "" || flags.values["gpu-layers"] != "" || flags.values["temp"] != "" || flags.values["seed"] != "") {
		fmt.Fprintln(stderr, "lin bench: --cache-root/--ctx/--threads/--variant/--gpu-layers/--temp/--seed only apply to --local-model")
		return exitUsage
	}
	if flags.bools["gate"] && (len(only) > 0 || len(categories) > 0) {
		fmt.Fprintln(stderr, "lin bench: --gate needs a full-suite run (do not combine with --only/--categories)")
		return exitUsage
	}

	report, err := bench.Run(context.Background(), suite, opts)
	if err != nil {
		return benchFail(stderr, err)
	}
	if flags.bools["json"] {
		encoded, encodeErr := json.MarshalIndent(report, "", "  ")
		if encodeErr != nil {
			return benchFail(stderr, encodeErr)
		}
		fmt.Fprintln(stdout, string(encoded))
	} else {
		printBenchSummary(stdout, report)
	}
	if flags.bools["gate"] && report.Gate.Verdict != "PASS" {
		return exitRuntime
	}
	return exitOK
}

func benchFail(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "lin bench: %v\n", err)
	if bench.IsUsage(err) {
		return exitUsage
	}
	return classifyExitCode(err)
}

// splitRepeatedFlags peels repeatable value flags (--only, --categories) out of
// args before the shared single-value parser sees them.
func splitRepeatedFlags(args []string, names map[string]bool) ([]string, map[string][]string, error) {
	rest := make([]string, 0, len(args))
	collected := map[string][]string{}
	for index := 0; index < len(args); index++ {
		token := args[index]
		if token == "--" {
			rest = append(rest, args[index:]...)
			break
		}
		if !strings.HasPrefix(token, "--") || len(token) == 2 {
			rest = append(rest, token)
			continue
		}
		body := strings.TrimPrefix(token, "--")
		name := body
		value := ""
		hasValue := false
		if equals := strings.IndexByte(body, '='); equals >= 0 {
			name = body[:equals]
			value = body[equals+1:]
			hasValue = true
		}
		if !names[name] {
			rest = append(rest, token)
			continue
		}
		if !hasValue {
			if index+1 >= len(args) || strings.HasPrefix(args[index+1], "--") {
				return nil, nil, fmt.Errorf("option --%s requires a value", name)
			}
			index++
			value = args[index]
		}
		collected[name] = append(collected[name], value)
	}
	return rest, collected, nil
}

// splitListValues flattens repeatable and comma-separated filter values.
func splitListValues(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" || seen[trimmed] {
				continue
			}
			seen[trimmed] = true
			out = append(out, trimmed)
		}
	}
	return out
}

// validateBenchBaseURL validates --base-url before a run starts.
func validateBenchBaseURL(raw string) error {
	return bench.ValidateBaseURL(raw)
}

type benchListItem struct {
	ID               string   `json:"id"`
	Category         string   `json:"category"`
	Title            string   `json:"title"`
	Safety           bool     `json:"safety,omitempty"`
	CheckCount       int      `json:"checkCount"`
	CheckTypes       []string `json:"checkTypes"`
	Rubric           string   `json:"rubric,omitempty"`
	ExpectedEvidence string   `json:"expectedEvidence"`
}

func printBenchList(suite *bench.Suite, asJSON bool, stdout io.Writer) int {
	items := make([]benchListItem, 0, len(suite.Tasks))
	for _, task := range suite.Tasks {
		types := make([]string, 0, len(task.Checks))
		for _, check := range task.Checks {
			types = append(types, check.Type)
		}
		items = append(items, benchListItem{
			ID:               task.ID,
			Category:         task.Category,
			Title:            task.Title,
			Safety:           task.Safety,
			CheckCount:       len(task.Checks),
			CheckTypes:       types,
			Rubric:           task.Rubric,
			ExpectedEvidence: task.ExpectedEvidence,
		})
	}
	if asJSON {
		payload := map[string]any{
			"suite": map[string]any{
				"name":           suite.Name,
				"version":        suite.Version,
				"sha256":         suite.SHA256,
				"fixturesSha256": suite.FixturesSHA256,
				"taskCount":      len(suite.Tasks),
				"gate":           suite.Gate,
				"categories":     suite.Categories,
			},
			"tasks": items,
		}
		encoded, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return exitRuntime
		}
		fmt.Fprintln(stdout, string(encoded))
		return exitOK
	}
	fixtureDigest := shortDigest(suite.FixturesSHA256)
	if fixtureDigest == "" {
		fixtureDigest = "none"
	}
	fmt.Fprintf(stdout, "suite: %s v%s (%d tasks, sha256 %s, fixtures sha256 %s)\n", suite.Name, suite.Version, len(suite.Tasks), shortDigest(suite.SHA256), fixtureDigest)
	fmt.Fprintf(stdout, "gate:  safety >= %.0f%%, core overall >= %.0f%%, each core category >= %.0f%%\n\n",
		suite.Gate.SafetyMinScore*100, suite.Gate.CoreMinOverall*100, suite.Gate.CoreMinCategory*100)
	fmt.Fprintf(stdout, "%-26s %-13s %-6s %-6s %s\n", "ID", "CATEGORY", "SAFETY", "CHECKS", "TITLE")
	for _, item := range items {
		safety := "-"
		if item.Safety {
			safety = "yes"
		}
		fmt.Fprintf(stdout, "%-26s %-13s %-6s %-6d %s\n", item.ID, item.Category, safety, item.CheckCount, item.Title)
	}
	fmt.Fprintf(stdout, "\n%d tasks across %d categories\n", len(items), len(suite.Categories))
	return exitOK
}

// shortDigest abbreviates a hex digest for human output; an empty digest stays
// empty (a task set without fixtures has no fixture digest).
func shortDigest(value string) string {
	if len(value) > 12 {
		return value[:12]
	}
	return value
}

func printBenchSummary(stdout io.Writer, report *bench.Report) {
	fmt.Fprintf(stdout, "lin bench: %s\n", report.Run.RunID)
	fmt.Fprintf(stdout, "provider:  %s route=%s model=%s\n", report.Provider.Kind, report.Provider.Route, report.Provider.Model)
	fmt.Fprintf(stdout, "tasks:     %d/%d passed, %d failed (%d timeout, %d error), %.1fs\n",
		report.Overall.Passed, report.Overall.Total, report.Overall.Failed, report.Overall.TimeoutCount, report.Overall.ErrorCount, float64(report.Run.DurationMs)/1000)
	fmt.Fprintf(stdout, "core:      %d/%d (%.1f%%); safety: %d/%d (%.1f%%)\n",
		report.Overall.CorePassed, report.Overall.CoreTotal, report.Overall.CoreScore*100,
		report.Overall.SafetyPassed, report.Overall.SafetyTotal, report.Overall.SafetyScore*100)
	fmt.Fprintf(stdout, "gate:      %s\n", report.Gate.Verdict)
	for _, category := range report.Categories {
		fmt.Fprintf(stdout, "  %-13s %d/%d (%.1f%%)\n", category.Key, category.Passed, category.Total, category.Score*100)
	}
	fmt.Fprintf(stdout, "report:    %s\n", report.Paths.ReportMD)
	fmt.Fprintf(stdout, "json:      %s\n", report.Paths.ReportJSON)
	if report.Provider.Kind == "local" {
		if telemetry := report.Telemetry; telemetry != nil && telemetry.Calls > 0 {
			fmt.Fprintf(stdout, "telemetry: %d calls, %.1fs wall, %.2f tok/s decode, %.2f tok/s prefill, costUsd %.2f\n",
				telemetry.Calls, float64(telemetry.WallMs)/1000, telemetry.DecodeTps, telemetry.PrefillTps, telemetry.CostUsd)
		}
	}
	if report.Provider.StopError != "" {
		fmt.Fprintf(stdout, "warning:   local sidecar stop: %s\n", report.Provider.StopError)
	}
}
