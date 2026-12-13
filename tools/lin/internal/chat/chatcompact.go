package chat

import (
	"context"
	"encoding/json"
	"fmt"
)

// Chat-side compaction wiring: the automatic turn-boundary entry point, the
// manual entry point used by tests and embedding callers, and the optional sink
// projection.
//
// The Sink interface is deliberately unchanged: compaction is reported through
// an optional `Compaction(*CompactionReport)` interface so a test sink that only
// implements Sink keeps compiling.

// compactionSink optionally receives compaction reports.
type compactionSink interface {
	Compaction(report *CompactionReport)
}

// compactionDeps builds the engine dependencies from the live runner: the route
// that authored the conversation also writes the summary, and the system prompt
// (including the living-memory injection) is the same one the next request
// sends.
func (runner *Runner) compactionDeps() *compactionDeps {
	compact := runner.config.Compact
	spec := runner.budgetSpec()
	var explicitSummary int
	var keep int
	if compact != nil {
		explicitSummary = compact.MaxSummaryTokens
		keep = compact.KeepSnapshots
	}
	return &compactionDeps{
		home:             runner.config.Home,
		systemPrompt:     runner.systemPrompt,
		tools:            runner.toolSchemas(),
		client:           runner.route.client,
		provider:         runner.route.provider,
		model:            runner.route.model,
		effort:           runner.config.Effort,
		maxSummaryTokens: resolveSummaryMaxTokens(explicitSummary, spec.HeadroomTokens),
		budget:           spec,
		keepSnapshots:    keep,
		local:            runner.route.local,
		tokenCounter:     runner.config.TokenCounter,
	}
}

// CompactionOnce runs one compaction transaction over this runner's session and
// reloads the replayed state when the transaction landed. It is the manual
// entry point; the automatic policy passes ThresholdGated=true.
func (runner *Runner) CompactionOnce(ctx context.Context, options compactionRunOptions) (*CompactionReport, error) {
	report, err := runner.compactionDeps().run(ctx, runner.writer, options)
	if err != nil {
		return report, err
	}
	if report.Compaction != nil {
		state, replayErr := replayEvents(runner.writer.Events())
		if replayErr != nil {
			return report, replayErr
		}
		runner.state = state
	}
	if report.Compaction != nil || report.Recovered != nil {
		runner.reportCompaction(report)
	}
	return report, nil
}

// autoCompact applies the automatic policy at the turn boundary. A failure or a
// no-op leaves the turn to run normally; the error is reported through the sink
// because the durable log stays consistent regardless.
func (runner *Runner) autoCompact(ctx context.Context) {
	allowSmallModel := runner.config.Compact != nil && runner.config.Compact.AllowSmallModel
	_, err := runner.CompactionOnce(ctx, compactionRunOptions{
		Mode:            "auto",
		ThresholdGated:  true,
		AllowSmallModel: allowSmallModel,
	})
	if err != nil {
		runner.sink.Error("compaction: " + err.Error())
	}
}

// reportCompaction projects one report onto the sink when the sink accepts it.
func (runner *Runner) reportCompaction(report *CompactionReport) {
	reporter, ok := runner.sink.(compactionSink)
	if !ok || report == nil {
		return
	}
	reporter.Compaction(report)
}

// Compaction emits the NDJSON compaction event.
func (sink *JSONSink) Compaction(report *CompactionReport) {
	if report == nil {
		return
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		return
	}
	var event map[string]any
	if err := json.Unmarshal(encoded, &event); err != nil {
		return
	}
	event["type"] = "compaction"
	sink.emit(event)
}

// Compaction reports the transaction on the human surface in verbose mode.
func (sink *PlainSink) Compaction(report *CompactionReport) {
	if report == nil || !sink.Verbose {
		return
	}
	switch {
	case report.Compaction != nil:
		fmt.Fprintf(sink.Err, "[compaction] compacted %d nodes (%d -> %d tokens) id=%s snapshot=%s\n",
			report.Selection.ShadowedNodes,
			report.Selection.ShadowedTokens,
			report.Compaction.SummaryTokens,
			report.Compaction.CompactionID,
			report.RestorePoint.Dir)
	case report.Recovered != nil:
		fmt.Fprintf(sink.Err, "[compaction] recovered interrupted bracket %s (%s)\n", report.Recovered.CompactionID, report.Recovered.Action)
	}
}
