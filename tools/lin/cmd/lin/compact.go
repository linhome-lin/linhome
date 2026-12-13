package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
)

const compactUsage = `lin compact — context compaction checkpoint for one stored session

usage:
  lin compact --session-id <id> [options]

Runs one standalone compaction transaction over a stored workshop session:
selects the old part of the model-visible surface, keeps a verified journal
restore point, asks the configured model for a handoff summary, and appends the
shipped DSH v4 compaction sequence:

  compaction/start   {compactionId, turn: null}
  compaction/summary {compactionId, summary, shadowedRange, shadowedSeqs, ...}
  user/message       surfaceOp {op:"replace", startSeq, endSeq},
                     source {kind:"compact-checkpoint", compactionId}
  compaction/end     {compactionId, turn: null}

The original rows stay in the journal; the checkpoint node shadows them on the
model-visible surface, so a later "lin chat --session-id" (or a DSH resume of a
copied session) continues from the compacted surface. An interrupted bracket is
repaired on the next run. A run below the threshold with --if-over-threshold,
or with no safely compactable range, writes nothing and reports a no-op.

options:
  --home <dir>              isolated workshop home (default: $LIN_HOME, else <cwd>/.lin-home)
  --session-id <id>         stored session to compact (required)
  --workspace <dir>         tool workspace inside the home (default: <home>/workspace)
  --provider <id>           durable model route that writes the summary
                            (default: deepseek-official)
  --model <id>              model id for the summarization call (default: deepseek-flash)
  --base-url <url>          Messages API root (default: $DEEPSEEK_BASE_URL, else
                            https://api.deepseek.com/anthropic)
  --effort <level>          reasoning effort for the summary call (off|low|high|max)
  --summary-max-tokens <n>  generation cap for the summarization call (default: headroom)
  --context-window <n>      routed model context window in tokens (default: the local
                            sidecar's /props window, else the log's request/context
                            row, else 1048576)
  --local-cache-root <dir>  local runtime state root used to find the sidecar window
                            and its /tokenize endpoint (default: $LIN_LOCAL_CACHE,
                            else the repository cache)
  --allow-small-model       let --if-over-threshold (the automatic policy) compact
                            with a local summarizer below the recommended 7B+
                            checkpoint-continuation tier; manual runs always warn
                            and proceed
  --threshold-ratio <f>     pressure fraction of the window (default 0.8)
  --headroom-tokens <n>     pressure headroom below the window (default 65536)
  --retain-ratio <f>        fraction of the message budget kept verbatim (default 0.16)
  --retain-tokens <n>       absolute verbatim-tail budget (mutually exclusive with --retain-ratio)
  --if-over-threshold       no-op unless the estimated context reaches the threshold
                            (the automatic policy; manual compaction ignores the threshold)
  --dry-run                 measure and select only; write nothing
  --snapshot-keep <n>       keep this many restore points after success (0 keeps all)
  --json                    machine-readable report on stdout

The restore point is written under <home>/snapshots/linhome-compaction/<id>/ as
a verified copy of the session journal plus manifest.json / manifest.sha256;
a live DSH home or journal path is refused in every mode.

A local summarizer below the 7B checkpoint-continuation tier is warned about in
the report: the M8 soak measured a 1.5B model echoing the checkpoint instead of
continuing the task (docs/M9-PREFLIGHT.md §3). A summarization call is
preflighted against the local window before it is sent. When the selected region
does not fit the window in one request, the summary is produced in bounded
stages instead: the region is split oldest-to-newest into window-sized chunks,
each chunk becomes a partial handoff note, and the notes are merged
(hierarchically when needed) into the single summary. The durable rows are
unchanged -- one compaction bracket, one summary row, one checkpoint
replacement -- and the JSON report gains a "staged" object with per-call
tokens, wall, TTFT, prefill and decode rates. Progress lines are written to
stderr. If even the chunked form cannot fit, nothing is sent and nothing is
written.

exit codes: 0 ok or policy no-op; 1 runtime/model failure; 2 usage/configuration;
            3 data/busy state (session not found, open turn, foreign bracket);
            4 safety refusal
`

func runCompact(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprint(stdout, compactUsage)
		return exitOK
	}
	jsonRequested := hasChatFlag(args, "json")
	flags, err := parseFlags(args, map[string]flagSpec{
		"home":               {kind: flagValue},
		"session-id":         {kind: flagValue},
		"workspace":          {kind: flagValue},
		"provider":           {kind: flagValue},
		"model":              {kind: flagValue},
		"base-url":           {kind: flagValue},
		"effort":             {kind: flagValue},
		"summary-max-tokens": {kind: flagValue},
		"context-window":     {kind: flagValue},
		"local-cache-root":   {kind: flagValue},
		"threshold-ratio":    {kind: flagValue},
		"headroom-tokens":    {kind: flagValue},
		"retain-ratio":       {kind: flagValue},
		"retain-tokens":      {kind: flagValue},
		"if-over-threshold":  {kind: flagBool},
		"dry-run":            {kind: flagBool},
		"snapshot-keep":      {kind: flagValue},
		"allow-small-model":  {kind: flagBool},
		"json":               {kind: flagBool},
	})
	if err != nil {
		return compactUsageFailure(stdout, stderr, jsonRequested, err)
	}
	jsonMode := flags.bools["json"]
	fail := func(code int, message string) int {
		fmt.Fprintf(stderr, "lin compact: %s\n", message)
		if jsonMode {
			writeStreamError(stdout, message)
		}
		return code
	}
	if len(flags.positional) != 0 {
		return fail(exitUsage, "compact takes no positional arguments; pass --session-id")
	}
	if strings.TrimSpace(flags.values["session-id"]) == "" {
		return fail(exitUsage, "--session-id is required")
	}

	home := strings.TrimSpace(flags.values["home"])
	if home == "" {
		home = strings.TrimSpace(os.Getenv("LIN_HOME"))
	}
	if home == "" {
		workingDirectory, err := os.Getwd()
		if err != nil {
			return fail(exitRuntime, fmt.Sprintf("resolve current directory: %v", err))
		}
		home = filepath.Join(workingDirectory, ".lin-home")
	}
	baseURL := strings.TrimSpace(flags.values["base-url"])
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("DEEPSEEK_BASE_URL"))
	}
	if baseURL == "" {
		baseURL = chat.DefaultBaseURL
	}
	provider := strings.TrimSpace(flags.values["provider"])
	apiKey := os.Getenv("DEEPSEEK_API_KEY")
	if strings.EqualFold(provider, "local") {
		if !gateway.IsLoopbackBaseURL(baseURL) {
			return fail(exitUsage, fmt.Sprintf("--provider local needs a loopback --base-url (127.0.0.1 or localhost); got %q", baseURL))
		}
		provider = "local-llama-cpp"
		apiKey = ""
	} else if strings.TrimSpace(apiKey) == "" && !gateway.IsLoopbackBaseURL(baseURL) {
		return fail(exitUsage, "DEEPSEEK_API_KEY is not set; the compaction gateway reads the key from that environment variable only")
	}

	options := chat.CompactOptions{
		Home:           home,
		Workspace:      flags.values["workspace"],
		SessionID:      strings.TrimSpace(flags.values["session-id"]),
		Provider:       provider,
		Model:          strings.TrimSpace(flags.values["model"]),
		BaseURL:        baseURL,
		APIKey:         apiKey,
		Effort:         strings.TrimSpace(flags.values["effort"]),
		ThresholdGated: flags.bools["if-over-threshold"],
		DryRun:         flags.bools["dry-run"],
	}
	// Unset headroom means the DSH policy default; an explicit
	// --headroom-tokens value (including 0) overrides it below.
	options.Budget.HeadroomTokens = chat.DefaultHeadroomTokens
	if value, present := flags.values["summary-max-tokens"]; present {
		parsed, parseErr := parsePositiveInteger("--summary-max-tokens", value)
		if parseErr != nil {
			return fail(exitUsage, parseErr.Error())
		}
		options.SummaryMaxTokens = int(parsed)
	}
	if value, present := flags.values["context-window"]; present {
		parsed, parseErr := parsePositiveInteger("--context-window", value)
		if parseErr != nil {
			return fail(exitUsage, parseErr.Error())
		}
		options.Budget.Window = int(parsed)
	}
	_, headroomExplicit := flags.values["headroom-tokens"]
	if value, present := flags.values["headroom-tokens"]; present {
		parsed, parseErr := parseNonNegativeInteger("--headroom-tokens", value)
		if parseErr != nil {
			return fail(exitUsage, parseErr.Error())
		}
		options.Budget.HeadroomTokens = int(parsed)
	}
	if value, present := flags.values["retain-tokens"]; present {
		parsed, parseErr := parsePositiveInteger("--retain-tokens", value)
		if parseErr != nil {
			return fail(exitUsage, parseErr.Error())
		}
		options.Budget.RetainTokens = int(parsed)
	}
	if value, present := flags.values["threshold-ratio"]; present {
		parsed, parseErr := parseRatio("--threshold-ratio", value)
		if parseErr != nil {
			return fail(exitUsage, parseErr.Error())
		}
		options.Budget.ThresholdRatio = parsed
	}
	if value, present := flags.values["retain-ratio"]; present {
		parsed, parseErr := parseRatio("--retain-ratio", value)
		if parseErr != nil {
			return fail(exitUsage, parseErr.Error())
		}
		options.Budget.RetainRatio = parsed
	}
	if value, present := flags.values["snapshot-keep"]; present {
		parsed, parseErr := parseNonNegativeInteger("--snapshot-keep", value)
		if parseErr != nil {
			return fail(exitUsage, parseErr.Error())
		}
		options.KeepSnapshots = int(parsed)
	}
	options.AllowSmallModel = flags.bools["allow-small-model"]
	options.Progress = func(event chat.StagedEvent) {
		if event.Done {
			fmt.Fprintf(stderr, "[staged] %s %d/%d: %d tokens out in %.1f s (TTFT %.1f s, prefill %.1f tok/s, decode %.1f tok/s)\n",
				event.Stage, event.Index, event.Total, event.OutputTokens,
				float64(event.WallMillis)/1000, float64(event.TTFTMillis)/1000,
				event.PrefillTokPS, event.DecodeTokPS)
			return
		}
		fmt.Fprintf(stderr, "[staged] %s %d/%d: %d-token request\n",
			event.Stage, event.Index, event.Total, event.RequestTokens)
	}
	if provider == local.LocalRouteName {
		// The local summarization call runs against the same sidecar, so the
		// pressure policy and the summarization preflight must use its real
		// window, not the 1,048,576-token harness default.
		if options.Budget.Window == 0 {
			cacheRoot := strings.TrimSpace(flags.values["local-cache-root"])
			if cacheRoot == "" {
				cacheRoot = local.DefaultCacheRoot()
			}
			cache, cacheErr := local.NewCache(cacheRoot)
			if cacheErr != nil {
				return fail(exitUsage, cacheErr.Error())
			}
			window, _ := resolveLocalContextWindow(0, cache, baseURL)
			options.Budget.Window = window
		}
		options.Budget.HeadroomTokens = resolveLocalHeadroom(options.Budget.HeadroomTokens, options.Budget.Window, headroomExplicit)
		options.TokenCounter = localTokenCounter(baseURL)
	}

	compactor, err := chat.NewCompactor(options)
	if err != nil {
		return fail(classifyCompactError(err), err.Error())
	}
	defer func() {
		if closeErr := compactor.Close(); closeErr != nil {
			fmt.Fprintf(stderr, "lin compact: close session: %v\n", closeErr)
		}
	}()
	ctx, stop := signalContext()
	defer stop()
	report, err := compactor.Run(ctx)
	if err != nil {
		return fail(classifyCompactError(err), err.Error())
	}
	if jsonMode {
		if code := writeJSON(stdout, stderr, report); code != exitOK {
			return code
		}
	} else {
		printCompactionReport(stdout, report)
	}
	return exitOK
}

// classifyCompactError maps compaction failures onto the CLI exit contract.
func classifyCompactError(err error) int {
	switch {
	case journal.IsRefusal(err):
		return exitRefusal
	case journal.IsUsage(err):
		return exitUsage
	case chat.IsCompactPolicyError(err):
		return exitUsage
	case chat.IsCompactBusy(err), errors.Is(err, journal.ErrSessionNotFound):
		return exitVerification
	case journal.IsData(err):
		return exitVerification
	case gateway.IsCode(err, gateway.CodeMissingCredential), gateway.IsCode(err, gateway.CodeInvalidRequest):
		return exitUsage
	default:
		return exitRuntime
	}
}

// compactUsageFailure reports a flag-parsing failure, honoring --json.
func compactUsageFailure(stdout, stderr io.Writer, jsonMode bool, err error) int {
	fmt.Fprintf(stderr, "lin compact: %v\n\n%s", err, compactUsage)
	if jsonMode {
		writeStreamError(stdout, err.Error())
	}
	return exitUsage
}

// printCompactionReport renders one report for a human reader.
func printCompactionReport(stdout io.Writer, report *chat.CompactionReport) {
	printField(stdout, "session", report.SessionID)
	printField(stdout, "journal", report.SessionPath)
	printField(stdout, "mode", report.Mode)
	budget := report.Budget
	printField(stdout, "context-window", strconv.Itoa(budget.Window))
	printField(stdout, "pressure", fmt.Sprintf("%d / threshold %d estimated tokens (%s; headroom %d, reserve %d)",
		budget.EstimatedTokens, budget.ThresholdTokens, budget.Source, budget.HeadroomTokens, budget.ReservedOutput))
	printField(stdout, "retain-tail", fmt.Sprintf("%d tokens", budget.RetainTokens))
	for _, warning := range report.Warnings {
		printField(stdout, "warning", warning)
	}
	if report.Recovered != nil {
		printField(stdout, "recovered-bracket", fmt.Sprintf("%s id=%s start=%d end=%d",
			report.Recovered.Action, report.Recovered.CompactionID, report.Recovered.StartSeq, report.Recovered.EndSeq))
	}
	if report.Selection != nil {
		selection := report.Selection
		printField(stdout, "selection", fmt.Sprintf("%d of %d surface nodes, seq %d..%d, %d shadowed tokens, %d retained nodes",
			selection.ShadowedNodes, selection.SurfaceNodes, selection.ShadowedRange[0], selection.ShadowedRange[1],
			selection.ShadowedTokens, selection.RetainedTailNodes))
	}
	if report.RestorePoint != nil {
		printField(stdout, "restore-point", report.RestorePoint.Dir)
		printField(stdout, "restore-manifest", "sha256 "+report.RestorePoint.ManifestSHA256)
		printField(stdout, "restore-journal", fmt.Sprintf("%s (sha256 %s, %d events, %d bytes)",
			report.RestorePoint.JournalPath, report.RestorePoint.JournalSHA256, report.RestorePoint.EventCount, report.RestorePoint.JournalBytes))
	}
	if report.Staged != nil {
		staged := report.Staged
		printField(stdout, "staged", fmt.Sprintf("%d map + %d merge calls, %d merge round(s); region %d messages / %d tokens; window %d, per-call generation cap %d",
			staged.MapCalls, staged.MergeCalls, staged.MergeRounds, staged.RegionMessages, staged.RegionTokens,
			staged.Window, staged.GenerationCap))
		if staged.Usage != nil {
			printField(stdout, "staged-usage", fmt.Sprintf("%d input / %d output tokens aggregated over %d calls",
				staged.Usage.InputTokens, staged.Usage.OutputTokens, len(staged.Calls)))
		}
	}
	if report.Compaction != nil {
		compaction := report.Compaction
		printField(stdout, "compaction-id", compaction.CompactionID)
		printField(stdout, "rows", fmt.Sprintf("start=%d summary=%d replacement=%d end=%d",
			compaction.StartSeq, compaction.SummarySeq, compaction.ReplacementSeq, compaction.EndSeq))
		printField(stdout, "shadowed-range", fmt.Sprintf("%d..%d (%d nodes, %d heuristic tokens)",
			compaction.ShadowedRange[0], compaction.ShadowedRange[1], len(compaction.ShadowedSeqs), compaction.ShadowedTokenCount))
		printField(stdout, "summary", fmt.Sprintf("%d framed tokens (%s/%s)", compaction.SummaryTokens, compaction.Provider, compaction.Model))
		printField(stdout, "RESULT", "COMPACTED (original rows preserved; the checkpoint shadows them on the surface)")
		return
	}
	printField(stdout, "no-op", report.NoOpReason)
	printField(stdout, "RESULT", "NO-OP (nothing was written)")
}

// signalContext cancels the run on an interrupt, like `lin chat`.
func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

// parseRatio parses a probability option in (0,1].
func parseRatio(name, value string) (float64, error) {
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || parsed <= 0 || parsed > 1 {
		return 0, usagef("option %s must be a number in (0,1] (got %q)", name, value)
	}
	return parsed, nil
}
