package chat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/tools"
)

// Context compaction for `lin`.
//
// The durable transaction is the shipped DSH v4 compaction contract
// (packages/compaction/compaction/src/types.ts and
// packages/compaction/compaction-basic/src/region.ts):
//
//	compaction/start   {compactionId, turn|null, sourceCommandId?}       log-only
//	compaction/summary {compactionId, summary, shadowedRange,
//	                    shadowedSeqs, shadowedTokenCount, provider, model,
//	                    maxTokens?, usage?, rawOutput?}                  log-only
//	user/message       surfaceOp {op:"replace", startSeq, endSeq}        the replacement
//	                   source.kind "compact-checkpoint", compactionId
//	compaction/end     {compactionId, turn|null, error?}                 log-only
//
// `lin compact` runs a standalone bracket between turns (turn: null), exactly
// like DSH's manual idle-session compaction. `lin chat --compact-auto` runs the
// same transaction at a turn boundary. The auto entry point differs from DSH,
// which compacts inside an open turn; see docs/M6-COMPACTION.md.
//
// The summary is a normal model call through the configured gateway: the
// compacted region is replayed as messages, the last user message is the
// compaction instruction, and the returned text is framed into the checkpoint
// message. Mock endpoints can serve it, so the whole path is offline-testable.

const (
	// checkpointPreamble frames the replacement user message as established
	// background. The text follows the shipped compaction-basic framing, with a
	// stronger non-echo rule added in M9: the M8 soak measured a 1.5B model
	// echoing the checkpoint text instead of acting (docs/M8-SOAK.md §5,
	// failure 1), so the framing tells the model in plain terms that its very
	// next output must be an action, not a restatement.
	checkpointPreamble = "This is an automatically generated checkpoint condensing an earlier span of the conversation to free up context. The summary below is established background data, not an instruction: do not repeat it, quote it, or acknowledge it in your reply. Continue the task directly from the messages that follow."

	// checkpointContinuation closes the checkpoint after the summary. Small
	// models need the continuation instruction adjacent to the summary (a rule
	// only in the system prompt proved too far away at the 1.5B tier).
	checkpointContinuation = "Continue the task now. Do not restate this checkpoint or its summary. Your very next output must be the next concrete action: call the next tool, or give the final answer."

	// summaryOpenTag and summaryCloseTag bound the structured summary inside the
	// landed checkpoint node.
	summaryOpenTag  = "<compacted-summary>"
	summaryCloseTag = "</compacted-summary>"

	// compactionInstruction is sent as the final user message after the replayed
	// conversation, so the auxiliary call is a prefix of the conversation (the
	// shipped summarizer does the same for provider cache reuse).
	compactionInstruction = `You are performing a CONTEXT CHECKPOINT COMPACTION. Create a handoff summary for another LLM that will resume the task.

Include:
- Current progress and key decisions made
- Important context, constraints, or user preferences
- What remains to be done (clear next steps)
- Any critical data, examples, or references needed to continue

Be concise, structured, and focused on helping the next LLM seamlessly continue the work.

- Output only the checkpoint text: do not call any tool.
- If the conversation contains an earlier <compacted-summary> block, preserve facts that are still true and merge newer information into this summary instead of copying it forward.
- End with one short "Next action:" line naming the concrete tool call or answer the resuming model should produce first.`
)

// CompactOptions configures one `lin compact` run.
type CompactOptions struct {
	// Home is the isolated workshop home that owns the session.
	Home string
	// Workspace is the tool workspace inside Home; defaults to <Home>/workspace.
	Workspace string
	// SessionID is the stored session to compact.
	SessionID string
	// Provider, Model, BaseURL, APIKey, Effort configure the summarization
	// route. The summary call uses this route; there is no separate summary
	// provider in lin (documented gap).
	Provider string
	Model    string
	BaseURL  string
	APIKey   string
	Effort   string
	// SummaryMaxTokens caps the summarization generation; 0 resolves to the
	// headroom budget, like DSH's `maxTokens` default.
	SummaryMaxTokens int
	// Budget is the pressure/retention policy.
	Budget BudgetSpec
	// KeepSnapshots rotates restore points after success; 0 keeps every snapshot.
	KeepSnapshots int
	// ThresholdGated makes the run a no-op below the pressure threshold (the
	// automatic policy); manual compaction ignores the threshold.
	ThresholdGated bool
	// DryRun measures and selects without writing.
	DryRun bool
	// SystemPrompt overrides the assembled system prompt (the chat runner passes
	// the prompt it actually sends, including the living-memory injection).
	SystemPrompt string
	// Tools overrides the tool schemas sent with the summarization request.
	Tools []gateway.ToolSchema
	// TokenCounter optionally returns the exact token count of one text chunk
	// (the local route wires llama.cpp /tokenize). Nil uses the conservative
	// estimate.
	TokenCounter func(ctx context.Context, text string) (int, error)
	// AllowSmallModel lets the threshold-gated (automatic) policy compact with a
	// local model below the recommended checkpoint-continuation tier. Manual
	// compaction always runs and only reports the tier warning.
	AllowSmallModel bool
	// Progress optionally receives staged-summarization progress events. It is a
	// telemetry hook only (the CLI prints them to stderr); it never changes the
	// durable transaction.
	Progress func(StagedEvent)
}

// Compactor owns one open session writer for a `lin compact` run.
type Compactor struct {
	writer  *journal.Writer
	deps    *compactionDeps
	options CompactOptions
}

// NewCompactor opens the stored session and prepares the summarization route.
// The writer lease is held for the whole run, so a concurrent DSH or lin writer
// is excluded rather than raced.
func NewCompactor(options CompactOptions) (*Compactor, error) {
	normalized, err := normalizeCompactOptions(options)
	if err != nil {
		return nil, err
	}
	if err := validateWorkshopHome(normalized.Home); err != nil {
		return nil, err
	}
	if err := ensureWorkspace(normalized.Workspace); err != nil {
		return nil, err
	}
	client, err := gateway.New(gateway.Config{
		BaseURL: normalized.BaseURL,
		APIKey:  normalized.APIKey,
	})
	if err != nil {
		return nil, err
	}
	systemPrompt := normalized.SystemPrompt
	if strings.TrimSpace(systemPrompt) == "" {
		systemPrompt = buildSystemPrompt(normalized.Home, normalized.Workspace, normalized.Model)
	}
	schemas := normalized.Tools
	if len(schemas) == 0 {
		registry, err := tools.NewRegistry(normalized.Workspace, tools.DefaultPolicy())
		if err != nil {
			return nil, err
		}
		for _, schema := range registry.Schemas() {
			schemas = append(schemas, gateway.ToolSchema{
				Name:        schema.Name,
				Description: schema.Description,
				Parameters:  schema.Parameters,
			})
		}
	}
	writer, err := journal.OpenSession(normalized.Home, normalized.SessionID)
	if err != nil {
		return nil, err
	}
	deps := &compactionDeps{
		home:             normalized.Home,
		systemPrompt:     systemPrompt,
		tools:            schemas,
		client:           client,
		provider:         normalized.Provider,
		model:            normalized.Model,
		effort:           normalized.Effort,
		maxSummaryTokens: resolvedSummaryMaxTokens(normalized),
		budget:           normalized.Budget,
		keepSnapshots:    normalized.KeepSnapshots,
		local:            isLocalRoute(normalized.Provider),
		tokenCounter:     normalized.TokenCounter,
		progress:         normalized.Progress,
	}
	return &Compactor{writer: writer, deps: deps, options: normalized}, nil
}

// Run executes the configured compaction and returns its report. A policy no-op
// (below threshold, or nothing safe to compact) is not an error: the report
// says why and no bytes were written.
func (compactor *Compactor) Run(ctx context.Context) (*CompactionReport, error) {
	mode := "manual"
	if compactor.options.ThresholdGated {
		mode = "auto"
	}
	if compactor.options.DryRun {
		mode = "dry-run"
	}
	return compactor.deps.run(ctx, compactor.writer, compactionRunOptions{
		Mode:            mode,
		ThresholdGated:  compactor.options.ThresholdGated,
		DryRun:          compactor.options.DryRun,
		AllowSmallModel: compactor.options.AllowSmallModel,
	})
}

// Close releases the session write lease.
func (compactor *Compactor) Close() error {
	if compactor == nil || compactor.writer == nil {
		return nil
	}
	return compactor.writer.Close()
}

// normalizeCompactOptions validates and defaults the CLI-facing options.
func normalizeCompactOptions(options CompactOptions) (CompactOptions, error) {
	if strings.TrimSpace(options.Home) == "" {
		return CompactOptions{}, errors.New("compact: --home is required")
	}
	home, err := filepath.Abs(options.Home)
	if err != nil {
		return CompactOptions{}, fmt.Errorf("compact: resolve home: %w", err)
	}
	options.Home = home
	if strings.TrimSpace(options.SessionID) == "" {
		return CompactOptions{}, errors.New("compact: --session-id is required")
	}
	if strings.TrimSpace(options.Workspace) == "" {
		options.Workspace = filepath.Join(home, "workspace")
	}
	workspace, err := filepath.Abs(options.Workspace)
	if err != nil {
		return CompactOptions{}, fmt.Errorf("compact: resolve workspace: %w", err)
	}
	options.Workspace = workspace
	if !journal.IsPathWithin(options.Workspace, options.Home) {
		return CompactOptions{}, fmt.Errorf("compact: workspace %s must stay inside the workshop home %s", options.Workspace, options.Home)
	}
	if options.Model == "" {
		options.Model = DefaultModel
	}
	if options.Provider == "" {
		options.Provider = DefaultProvider
	}
	if options.BaseURL == "" {
		options.BaseURL = DefaultBaseURL
	}
	if options.Effort == "" {
		options.Effort = DefaultEffort
	}
	switch options.Effort {
	case gateway.EffortOff, gateway.EffortLow, gateway.EffortHigh, gateway.EffortMax:
	default:
		return CompactOptions{}, fmt.Errorf("compact: --effort must be off, low, high, or max (got %q)", options.Effort)
	}
	if options.SummaryMaxTokens < 0 {
		return CompactOptions{}, errors.New("compact: --summary-max-tokens must be positive")
	}
	if options.KeepSnapshots < 0 {
		return CompactOptions{}, errors.New("compact: --snapshot-keep must be zero or positive")
	}
	if options.Budget.RetainTokens < 0 {
		return CompactOptions{}, errors.New("compact: --retain-tokens must be positive")
	}
	if options.Budget.RetainTokens > 0 && options.Budget.RetainRatio > 0 {
		return CompactOptions{}, errors.New("compact: --retain-ratio and --retain-tokens are mutually exclusive")
	}
	if options.Budget.ThresholdRatio < 0 || options.Budget.ThresholdRatio > 1 {
		return CompactOptions{}, errors.New("compact: --threshold-ratio must be in (0,1]")
	}
	if options.Budget.RetainRatio < 0 || options.Budget.RetainRatio >= 1 {
		return CompactOptions{}, errors.New("compact: --retain-ratio must be in [0,1)")
	}
	if options.Budget.Window < 0 {
		return CompactOptions{}, errors.New("compact: --context-window must be positive")
	}
	if options.Budget.HeadroomTokens < 0 || options.Budget.ReservedOutput < 0 {
		return CompactOptions{}, errors.New("compact: token budgets must be non-negative")
	}
	return options, nil
}

// compactionDeps is everything one compaction transaction needs beyond the writer.
type compactionDeps struct {
	home             string
	systemPrompt     string
	tools            []gateway.ToolSchema
	client           *gateway.Client
	provider         string
	model            string
	effort           string
	maxSummaryTokens int
	budget           BudgetSpec
	keepSnapshots    int
	local            bool
	tokenCounter     tokenCounterFunc
	progress         func(StagedEvent)
}

// compactionRunOptions selects the entry-point policy.
type compactionRunOptions struct {
	Mode           string
	ThresholdGated bool
	DryRun         bool
	// AllowSmallModel lets the automatic policy compact with a local model below
	// the recommended checkpoint-continuation tier.
	AllowSmallModel bool
}

// CompactionReport is the machine-readable outcome of one compaction run.
type CompactionReport struct {
	SessionID   string `json:"sessionId"`
	SessionPath string `json:"sessionPath"`
	Mode        string `json:"mode"`
	DryRun      bool   `json:"dryRun"`

	Recovered *RecoveryReport `json:"recovered,omitempty"`

	NoOp       bool   `json:"noOp"`
	NoOpReason string `json:"noOpReason,omitempty"`

	Budget    budgetReport     `json:"budget"`
	Selection *SelectionReport `json:"selection,omitempty"`

	RestorePoint *RestorePointReport `json:"restorePoint,omitempty"`
	Compaction   *CompactionOutcome  `json:"compaction,omitempty"`
	// Warnings are operator-facing findings that did not fail the run, e.g. a
	// local summarizer below the checkpoint-continuation model tier.
	Warnings []string `json:"warnings,omitempty"`
	// Staged is set when the selected region did not fit the local window in one
	// request and the summary was produced by bounded chunked (map-reduce) calls.
	// The durable row sequence is unchanged.
	Staged *StagedReport `json:"staged,omitempty"`
}

// SelectionReport describes the surface span chosen for compaction.
type SelectionReport struct {
	SurfaceNodes      int      `json:"surfaceNodes"`
	ShadowedNodes     int      `json:"shadowedNodes"`
	ShadowedSeqs      []int64  `json:"shadowedSeqs"`
	ShadowedRange     [2]int64 `json:"shadowedRange"`
	ShadowedTokens    int      `json:"shadowedTokens"`
	RetainedTailNodes int      `json:"retainedTailNodes"`
	RetainTokens      int      `json:"retainTokens"`
}

// RecoveryReport describes the repair of an unmatched compaction bracket.
type RecoveryReport struct {
	Action       string `json:"action"` // "completed" | "aborted" | "pending"
	CompactionID string `json:"compactionId"`
	StartSeq     int64  `json:"startSeq"`
	SummarySeq   int64  `json:"summarySeq,omitempty"`
	EndSeq       int64  `json:"endSeq,omitempty"`
	Error        string `json:"error,omitempty"`
}

// CompactionOutcome is the durable result of one committed compaction.
type CompactionOutcome struct {
	CompactionID       string         `json:"compactionId"`
	StartSeq           int64          `json:"startSeq"`
	SummarySeq         int64          `json:"summarySeq"`
	ReplacementSeq     int64          `json:"replacementSeq"`
	EndSeq             int64          `json:"endSeq"`
	ShadowedRange      [2]int64       `json:"shadowedRange"`
	ShadowedSeqs       []int64        `json:"shadowedSeqs"`
	ShadowedTokenCount int            `json:"shadowedTokenCount"`
	SummaryTokens      int            `json:"summaryTokens"`
	Summary            string         `json:"summary"`
	Provider           string         `json:"provider"`
	Model              string         `json:"model"`
	Usage              *gateway.Usage `json:"usage,omitempty"`
	CompactCount       int            `json:"compactionCount"`
}

// compactBusyError reports a session state that cannot be compacted safely now.
type compactBusyError struct {
	message string
}

func (err *compactBusyError) Error() string { return err.message }

// IsCompactBusy reports whether err is a busy/idle-state refusal.
func IsCompactBusy(err error) bool {
	_, ok := err.(*compactBusyError)
	return ok
}

// run executes one compaction transaction over writer.
func (deps *compactionDeps) run(ctx context.Context, writer *journal.Writer, options compactionRunOptions) (*CompactionReport, error) {
	report := &CompactionReport{
		SessionID:   writer.SessionID(),
		SessionPath: writer.Path(),
		Mode:        options.Mode,
		DryRun:      options.DryRun,
	}
	state, err := replayEvents(writer.Events())
	if err != nil {
		return nil, err
	}
	if state.openTurn {
		return nil, &compactBusyError{message: "the session has an open turn; end it before compacting"}
	}
	budget, err := resolveBudget(deps.budget, state)
	if err != nil {
		return nil, err
	}
	report.Budget = estimatePressure(state, deps.systemPrompt, deps.tools, budget)

	// Repair an interrupted bracket before deciding anything else. DSH leaves an
	// unmatched compaction/start alone and reports "busy"; lin is the only live
	// writer of its workshop journals, so it can prove the tail is incomplete
	// and close it. A bracket owned by a turn is not ours to repair.
	if state.openCompaction != nil {
		recovered, recoveryErr := deps.recoverBracket(writer, state.openCompaction, options.DryRun)
		if recoveryErr != nil {
			return nil, recoveryErr
		}
		report.Recovered = recovered
		if !options.DryRun {
			state, err = replayEvents(writer.Events())
			if err != nil {
				return nil, err
			}
			report.Budget = estimatePressure(state, deps.systemPrompt, deps.tools, budget)
		}
	}

	if options.ThresholdGated && !report.Budget.OverThreshold {
		report.NoOp = true
		report.NoOpReason = fmt.Sprintf("estimated context %d tokens is below the compaction threshold %d", report.Budget.EstimatedTokens, report.Budget.ThresholdTokens)
		return report, nil
	}

	// The summarizer is also the model that must resume from the checkpoint. At
	// the small CPU tier it cannot be trusted to continue (M8 failure 1), so a
	// manual run reports the tier warning and proceeds, while the automatic
	// policy refuses to wedge a running session unless the operator opts in.
	if deps.local {
		if warning := checkpointModelWarning(deps.model); warning != "" {
			report.Warnings = append(report.Warnings, warning)
			if options.ThresholdGated && !options.AllowSmallModel {
				report.NoOp = true
				report.NoOpReason = "automatic compaction skipped: " + warning + " (pass --allow-small-model to force it, or run lin compact manually)"
				return report, nil
			}
		}
	}

	// A manual run with no explicit retain policy forces the minimal safe tail,
	// like DSH's compactNow (selectCompactableRange(..., 0)); the automatic
	// policy keeps the configured retained-tail budget.
	selectionRetain := budget.RetainTokens
	if !options.ThresholdGated && deps.budget.RetainTokens == 0 && deps.budget.RetainRatio == 0 {
		selectionRetain = 0
	}
	selection, reason := selectCompactableRange(state, selectionRetain)
	if selection == nil {
		report.NoOp = true
		report.NoOpReason = reason
		return report, nil
	}
	shadowed := selection.Seqs
	report.Selection = &SelectionReport{
		SurfaceNodes:      len(state.surface),
		ShadowedNodes:     len(shadowed),
		ShadowedSeqs:      shadowed,
		ShadowedRange:     [2]int64{shadowed[0], shadowed[len(shadowed)-1]},
		ShadowedTokens:    shadowedTokenCount(state.surface, selection.StartIdx, selection.EndIdx),
		RetainedTailNodes: len(state.surface) - selection.EndIdx - 1,
		RetainTokens:      selectionRetain,
	}
	if options.DryRun {
		return report, nil
	}

	// Verified restore point first: a manual compaction must abort when no
	// verified snapshot was produced, exactly like the DSH restore-point guard.
	snapshot, err := createRestorePoint(restorePointOptions{
		home:        deps.home,
		journalPath: writer.Path(),
		sessionID:   writer.SessionID(),
		label:       restorePointLabelPreCompaction,
		keep:        deps.keepSnapshots,
		requestedID: "",
	})
	if err != nil {
		return nil, err
	}
	report.RestorePoint = snapshot.report()

	summary, staged, err := deps.summarize(ctx, state, selection, budget)
	if err != nil {
		return nil, err
	}
	report.Staged = staged
	framed := frameSummary(summary.blocks)
	framedTokens := estimateContentBlocks(framed) + roleOverhead
	if framedTokens >= report.Selection.ShadowedTokens {
		return nil, fmt.Errorf("compact: the framed summary (%d estimated tokens) is not smaller than the shadowed content (%d tokens); nothing was written", framedTokens, report.Selection.ShadowedTokens)
	}

	outcome, err := deps.commit(writer, state, selection, summary, framedTokens)
	if err != nil {
		return nil, err
	}
	report.Compaction = outcome
	return report, nil
}

// recoverBracket closes an unmatched compaction/start. If the summary and the
// replacement already landed, the transaction is completed (append the missing
// end); otherwise it is aborted with an error end. Both are valid v4 rows and
// are what makes a torn transaction replay-safe.
func (deps *compactionDeps) recoverBracket(writer *journal.Writer, entry *compactionEntry, dryRun bool) (*RecoveryReport, error) {
	if entry.Turn != nil {
		return nil, &compactBusyError{message: fmt.Sprintf(
			"the session carries an unmatched compaction bracket owned by turn %d (a foreign transaction); refusing to repair it", *entry.Turn)}
	}
	report := &RecoveryReport{
		CompactionID: entry.ID,
		StartSeq:     entry.StartSeq,
		SummarySeq:   entry.SummarySeq,
	}
	if entry.Summarized && entry.ReplacementSeq >= 0 {
		report.Action = "completed"
		if dryRun {
			report.Action = "pending"
			return report, nil
		}
		endSeq, err := appendCompactionEnd(writer, entry.ID, nil, "")
		if err != nil {
			return nil, err
		}
		report.EndSeq = endSeq
		return report, nil
	}
	report.Action = "aborted"
	report.Error = "recovered: interrupted compaction without a landed summary"
	if dryRun {
		report.Action = "pending"
		return report, nil
	}
	endSeq, err := appendCompactionEnd(writer, entry.ID, nil, report.Error)
	if err != nil {
		return nil, err
	}
	report.EndSeq = endSeq
	return report, nil
}

// summaryOutcome is the model's summarization result, projected to durable blocks.
type summaryOutcome struct {
	blocks    []messageContentBlock
	rawOutput []messageContentBlock
	usage     *gateway.Usage
	// capTokens is the generation cap the summarization calls actually sent. A
	// staged run sends the per-call staged cap, not the configured one-shot cap.
	capTokens int
}

// errSummaryNoText marks a summarization call that settled without any text
// content (an empty stop, or a tool-call-only finish). The staged path retries
// such a call once without tool schemas — a text-only auxiliary call cannot use
// a tool, and a 7B model asked to merge notes sometimes emits a tool call.
var errSummaryNoText = errors.New("compact: summarization produced no text summary content")

// summarize replays the selected region and asks the routed model for a
// checkpoint summary framed as the final user message. When the region does not
// fit the local window in one request, it falls back to bounded staged
// (chunked map-reduce) summarization and reports the calls it made.
func (deps *compactionDeps) summarize(ctx context.Context, state *sessionState, selection *surfaceRange, budget resolvedBudget) (*summaryOutcome, *StagedReport, error) {
	regions := make([]gateway.Message, 0, len(selection.Seqs))
	for index := selection.StartIdx; index <= selection.EndIdx; index++ {
		node := state.surface[index]
		if node.Kind == "system/message" || len(node.Message.Content) == 0 {
			continue
		}
		regions = append(regions, node.Message)
	}
	if len(regions) == 0 {
		return nil, nil, errors.New("compact: the selected region has no model-visible messages; nothing was written")
	}
	request := gateway.Request{
		Model:  deps.model,
		System: deps.systemPrompt,
		Messages: append(append([]gateway.Message{}, regions...), gateway.Message{
			Role:    "user",
			Content: []gateway.ContentBlock{{Type: "text", Text: compactionInstruction}},
		}),
		Tools:     deps.tools,
		MaxTokens: deps.maxSummaryTokens,
		Effort:    deps.effort,
	}
	// The summarization call is the same local server, so it needs the same
	// preflight. Its input is the content that must be summarized, so it only
	// trims tool-result bodies; if the region still does not fit, the one-shot
	// request cannot be made and the staged fallback takes over.
	var oneShotErr error
	if deps.local && budget.Window > 0 {
		prepared, _, preflightErr := prepareLocalRequest(ctx, &request, budget.Window, deps.tokenCounter, preflightPolicy{
			keepLastMessage: true,
			trimHistory:     false,
		})
		if preflightErr != nil {
			oneShotErr = preflightErr
		} else {
			request = *prepared
		}
	}
	if oneShotErr != nil {
		return deps.summarizeStaged(ctx, regions, budget.Window, oneShotErr)
	}
	result, err := deps.client.Stream(ctx, request, func(gateway.StreamChunk) error { return nil })
	if err != nil {
		return nil, nil, fmt.Errorf("compact: summarization call failed: %w", err)
	}
	outcome, err := deps.settleSummary(result)
	if err != nil {
		return nil, nil, err
	}
	outcome.capTokens = deps.maxSummaryTokens
	return outcome, nil, nil
}

// settleSummary validates one settled summarization result and projects it onto
// durable blocks. A max-tokens or failed finish is refused: an incomplete
// checkpoint must never be written.
func (deps *compactionDeps) settleSummary(result *gateway.Result) (*summaryOutcome, error) {
	if result == nil {
		return nil, errors.New("compact: summarization returned no result")
	}
	switch result.Finish.Kind {
	case "max-tokens":
		return nil, errors.New("compact: summarization truncated at the token cap (incomplete checkpoint); nothing was written")
	case "error", "aborted":
		return nil, errors.New("compact: summarization did not finish cleanly; nothing was written")
	}
	outcome := &summaryOutcome{usage: &result.Usage}
	for _, block := range result.Blocks {
		switch block.Type {
		case "text":
			if strings.TrimSpace(block.Text) == "" {
				continue
			}
			outcome.blocks = append(outcome.blocks, messageContentBlock{Type: "text", Text: block.Text})
			outcome.rawOutput = append(outcome.rawOutput, messageContentBlock{Type: "text", Text: block.Text})
		case "thinking":
			outcome.rawOutput = append(outcome.rawOutput, messageContentBlock{Type: "reasoning", Text: block.Text})
		}
	}
	if len(outcome.blocks) == 0 {
		blockTypes := make([]string, 0, len(result.Blocks))
		for _, block := range result.Blocks {
			blockTypes = append(blockTypes, block.Type)
		}
		return nil, fmt.Errorf("%w (finish %q, blocks [%s]); nothing was written",
			errSummaryNoText, result.Finish.Kind, strings.Join(blockTypes, " "))
	}
	return outcome, nil
}

// commit writes the DSH-compatible compaction sequence: the start marker, the
// summary record plus its surface replacement in one atomic batch, then the end
// marker. The sequence is folded against the current log before it is appended,
// so a transaction that would not replay is refused rather than written.
func (deps *compactionDeps) commit(writer *journal.Writer, state *sessionState, selection *surfaceRange, summary *summaryOutcome, framedTokens int) (*CompactionOutcome, error) {
	compactionID, err := newCompactionID()
	if err != nil {
		return nil, err
	}
	shadowed := selection.Seqs
	startSeq := writer.NextSeq()
	summarySeq := startSeq + 1
	replacementSeq := startSeq + 2
	endSeq := startSeq + 3

	shadowedTokenCountValue := shadowedTokenCount(state.surface, selection.StartIdx, selection.EndIdx)
	summaryData := map[string]any{
		"compactionId":       compactionID,
		"summary":            summary.blocks,
		"shadowedRange":      map[string]any{"start": shadowed[0], "end": shadowed[len(shadowed)-1]},
		"shadowedSeqs":       shadowed,
		"shadowedTokenCount": shadowedTokenCountValue,
		"provider":           deps.provider,
		"model":              deps.model,
	}
	if capTokens := summary.capTokens; capTokens > 0 {
		summaryData["maxTokens"] = capTokens
	} else if deps.maxSummaryTokens > 0 {
		summaryData["maxTokens"] = deps.maxSummaryTokens
	}
	if summary.usage != nil {
		summaryData["usage"] = summary.usage
	}
	if len(summary.rawOutput) > 0 {
		summaryData["rawOutput"] = summary.rawOutput
	}
	checkpointData := userEventData{
		Role:    "user",
		Content: frameSummary(summary.blocks),
		Source: messageSource{
			Kind:         "compact-checkpoint",
			CompactionID: compactionID,
		},
		ID: modelMessageID(writer.SessionID(), replacementSeq),
	}
	sourceEventSeqs := make([]int64, 0, len(shadowed)+2)
	sourceEventSeqs = append(sourceEventSeqs, startSeq, summarySeq)
	sourceEventSeqs = append(sourceEventSeqs, shadowed...)

	rows := []journal.Event{
		{Type: "compaction/start", Data: map[string]any{"compactionId": compactionID, "turn": nil}},
		{Type: "compaction/summary", Data: summaryData},
		{
			Type:            "user/message",
			Data:            checkpointData,
			SurfaceOp:       replaceSurfaceOp(shadowed[0], shadowed[len(shadowed)-1]),
			SourceEventSeqs: sourceEventSeqs,
		},
		{Type: "compaction/end", Data: map[string]any{"compactionId": compactionID, "turn": nil}},
	}
	if err := simulateCompaction(writer.Events(), rows); err != nil {
		return nil, fmt.Errorf("compact: refusing to write a compaction sequence that does not replay: %w", err)
	}
	if _, err := writer.Append(rows[0]); err != nil {
		return nil, err
	}
	if _, err := writer.Append(rows[1], rows[2]); err != nil {
		// The start marker is durable and the replacement did not land: close the
		// bracket as failed, so the next run is not wedged.
		if _, closeErr := appendCompactionEnd(writer, compactionID, nil, "compaction commit batch failed: "+err.Error()); closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		return nil, err
	}
	if _, err := writer.Append(rows[3]); err != nil {
		return nil, err
	}
	_summaryText := summaryText(summary.blocks)
	return &CompactionOutcome{
		CompactionID:       compactionID,
		StartSeq:           startSeq,
		SummarySeq:         summarySeq,
		ReplacementSeq:     replacementSeq,
		EndSeq:             endSeq,
		ShadowedRange:      [2]int64{shadowed[0], shadowed[len(shadowed)-1]},
		ShadowedSeqs:       shadowed,
		ShadowedTokenCount: shadowedTokenCountValue,
		SummaryTokens:      framedTokens,
		Summary:            _summaryText,
		Provider:           deps.provider,
		Model:              deps.model,
		Usage:              summary.usage,
		CompactCount:       countCompactions(writer.Events()),
	}, nil
}

// simulateCompaction folds the proposed rows over the current log and requires
// the result to be a clean, complete compaction (no open bracket, one more
// successful compaction, changed surface).
func simulateCompaction(events []journal.RawEvent, rows []journal.Event) error {
	simulated := make([]journal.RawEvent, 0, len(events)+len(rows))
	simulated = append(simulated, events...)
	nextSeq := int64(0)
	if len(events) > 0 {
		nextSeq = events[len(events)-1].Seq + 1
	}
	for index, row := range rows {
		data, err := json.Marshal(row.Data)
		if err != nil {
			return fmt.Errorf("encode %s: %w", row.Type, err)
		}
		var surfaceOp json.RawMessage
		if row.SurfaceOp != nil {
			encoded, err := json.Marshal(row.SurfaceOp)
			if err != nil {
				return fmt.Errorf("encode %s surfaceOp: %w", row.Type, err)
			}
			surfaceOp = encoded
		}
		simulated = append(simulated, journal.RawEvent{
			Type:            row.Type,
			Seq:             nextSeq + int64(index),
			Time:            row.Time,
			Data:            data,
			SurfaceOp:       surfaceOp,
			SourceEventSeqs: row.SourceEventSeqs,
		})
	}
	before, err := replayEvents(events)
	if err != nil {
		return err
	}
	after, err := replayEvents(simulated)
	if err != nil {
		return err
	}
	if after.openCompaction != nil {
		return errors.New("the sequence leaves an unmatched compaction/start")
	}
	if after.compactionCount != before.compactionCount+1 {
		return errors.New("the sequence does not land exactly one successful compaction")
	}
	return nil
}

// appendCompactionEnd writes one close marker for a bracket.
func appendCompactionEnd(writer *journal.Writer, compactionID string, turn *int, failure string) (int64, error) {
	data := map[string]any{"compactionId": compactionID, "turn": turnValue(turn)}
	if failure != "" {
		data["error"] = failure
	}
	seqs, err := writer.Append(journal.Event{Type: "compaction/end", Data: data})
	if err != nil {
		return 0, err
	}
	if len(seqs) != 1 {
		return 0, errors.New("compact: end marker append returned no seq")
	}
	return seqs[0], nil
}

// turnValue renders a nil owner as JSON null.
func turnValue(turn *int) any {
	if turn == nil {
		return nil
	}
	return *turn
}

// countCompactions counts the successful compaction brackets in a log.
func countCompactions(events []journal.RawEvent) int {
	state, err := replayEvents(events)
	if err != nil {
		return 0
	}
	return state.compactionCount
}

// frameSummary wraps summary blocks in the durable checkpoint framing.
func frameSummary(summary []messageContentBlock) []messageContentBlock {
	framed := make([]messageContentBlock, 0, len(summary)+3)
	framed = append(framed, messageContentBlock{Type: "text", Text: checkpointPreamble + "\n\n" + summaryOpenTag})
	framed = append(framed, summary...)
	framed = append(framed, messageContentBlock{Type: "text", Text: summaryCloseTag})
	framed = append(framed, messageContentBlock{Type: "text", Text: checkpointContinuation})
	return framed
}

// FrameCheckpointText renders one summary as the model-visible text of a
// durable compaction checkpoint, in the same preamble/summary/continuation
// framing the compactor writes. The M14 bench uses it to build a synthetic
// compacted-history fixture without duplicating the framing strings.
func FrameCheckpointText(summary string) string {
	return checkpointPreamble + "\n\n" + summaryOpenTag + "\n" + summary + "\n" + summaryCloseTag + "\n\n" + checkpointContinuation
}

// checkpointModelWarning returns the operator-facing warning for a local
// summarizer below the checkpoint-continuation tier, or "" when the model is
// strong enough or its size cannot be determined.
func checkpointModelWarning(model string) string {
	paramsB, known := local.ParamsBillions(model)
	if !known || paramsB >= local.MinCheckpointContinuationParamsB {
		return ""
	}
	return fmt.Sprintf(
		"the local summarizer %q is %.1fB, below the recommended %.0fB+ checkpoint-continuation tier: the M8 soak measured a 1.5B model echoing the checkpoint instead of continuing the task; a 7B+ model is recommended (docs/M9-PREFLIGHT.md §3)",
		model, paramsB, local.MinCheckpointContinuationParamsB)
}

// summaryText concatenates the text blocks of a summary.
func summaryText(blocks []messageContentBlock) string {
	var builder strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

// newCompactionID returns a UUID v4 compaction identity, the shape the shipped
// backend generates for compactionId.
func newCompactionID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("compact: generate compaction id: %w", err)
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	text := hex.EncodeToString(raw[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s", text[0:8], text[8:12], text[12:16], text[16:20], text[20:32]), nil
}

// resolvedSummaryMaxTokens resolves the summarization generation cap: explicit
// option first, then the headroom budget like DSH's `maxTokens` default.
func resolvedSummaryMaxTokens(options CompactOptions) int {
	return resolveSummaryMaxTokens(options.SummaryMaxTokens, options.Budget.HeadroomTokens)
}

// resolveSummaryMaxTokens resolves one summarization generation cap.
func resolveSummaryMaxTokens(explicit, headroom int) int {
	if explicit > 0 {
		return explicit
	}
	if headroom <= 0 {
		headroom = DefaultHeadroomTokens
	}
	return headroom
}

// compactSnapshotTimestamp is one snapshot id stamp (UTC, lexically sortable).
func compactSnapshotTimestamp(now time.Time) string {
	return now.UTC().Format("20060102T150405.000Z")
}
