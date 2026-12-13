package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/linhome/lin/internal/gateway"
)

// Staged (chunked, map-reduce) summarization for large compaction regions.
//
// The one-shot summarizer replays the whole shadowed region as one model request
// (docs/M6-COMPACTION.md §1.3). That is fine for a provider with a large window,
// but a local llama.cpp sidecar runs an 8K-32K window while a real DSH session
// can carry ~90K tokens of surface (docs/M10-7B.md §7): the summarization
// preflight refuses the request cleanly and nothing is written.
//
// This file adds the bounded alternative. When the one-shot request does not fit
// the local window, the selected region is split, oldest to newest, into the
// largest contiguous chunks that fit one window-sized request. Each chunk is
// summarized into a partial handoff note (map), then the partial notes are
// merged -- hierarchically when they do not fit together -- into the single
// summary the durable checkpoint stores (reduce). The durable transaction is
// unchanged: exactly one compaction/start .. compaction/summary +
// user/message replace + compaction/end bracket, with the same shadowedRange,
// shadowedSeqs, shadowedTokenCount and framed checkpoint content the one-shot
// path writes. Only the model calls behind the one summary differ, and the
// report records every call (stage, request tokens, wall, TTFT, prefill/decode).
//
// Rules the planner keeps:
//   - a tool-use message and the tool-result messages answering it stay in one
//     chunk, so no request ever carries a tool result without its call and no
//     request starts with an orphaned tool result;
//   - the newest message is never dropped (the region comes from
//     selectCompactableRange, which already keeps the tail and balances the
//     cut);
//   - the system prompt and tool schemas are sent with every call, exactly like
//     the one-shot summarizer, so the checkpoint is written by the same route
//     and the first call reuses the sidecar's cached prefix;
//   - a message too large for one chunk is bounded for the summarization input
//     (tool-result bodies first, then text/tool-argument excerpts); the durable
//     journal rows are never touched;
//   - if the fixed prompt (system + tools + instructions) plus the minimal
//     chunk cannot fit the window, the run fails before any model call and
//     before any journal write, with the window and budget in the error.

const (
	// stagedMergeMaxRounds bounds the reduce tree so a planner bug or a
	// pathological model output cannot loop forever.
	stagedMergeMaxRounds = 8
	// stagedMaxCalls bounds the whole staged run.
	stagedMaxCalls = 96
	// stagedTruncateMinBytes is the smallest oversized text/argument payload the
	// shrinking fallback rewrites; below it the payload is cheap enough to send.
	stagedTruncateMinBytes = 1024
	// stagedTextOnlyRetryNote is appended to the final instruction of a retried
	// staged call that answered without text; it restates the text-only contract.
	stagedTextOnlyRetryNote = "This is a text-only auxiliary call: you cannot call a tool here. Answer with the summary text itself, in plain text."
)

// stagedMergeInstruction is the reduce-phase directive. It restates the one-shot
// compaction requirements (docs/M6-COMPACTION.md §1.3) so the landed checkpoint
// asks the resuming model for the same handoff content as a one-shot summary.
const stagedMergeInstruction = `You are performing a STAGED CONTEXT CHECKPOINT COMPACTION merge. The messages above are numbered partial handoff notes, oldest to newest, covering one long span of an earlier conversation that was compacted in bounded chunks. Merge them into ONE coherent checkpoint for another LLM that will resume the task.

Include:
- Current progress and key decisions made
- Important context, constraints, or user preferences
- What remains to be done (clear next steps)
- Any critical data, examples, or references needed to continue

Keep facts from the earliest notes unless a later note corrects them; merge duplicate facts instead of repeating them. Be concise, structured, and focused on helping the next LLM seamlessly continue the work.

- Output only the checkpoint text: do not call any tool.
- End with one short "Next action:" line naming the concrete tool call or answer the resuming model should produce first.`

// StagedReport is the machine-readable record of one map-reduce summary run.
// It is an operator/evidence projection only: the durable log still receives
// the standard four-row DSH compaction sequence.
type StagedReport struct {
	Window         int `json:"window"`
	RegionMessages int `json:"regionMessages"`
	// RegionTokens is the DSH heuristic price of the shadowed region (the same
	// price the one-shot selector and shadowedTokenCount use).
	RegionTokens int `json:"regionTokens"`
	// GenerationCap is the per-call output cap the staged calls reserved.
	GenerationCap int `json:"generationCap"`
	MapCalls      int `json:"mapCalls"`
	MergeCalls    int `json:"mergeCalls"`
	MergeRounds   int `json:"mergeRounds"`

	// Usage is the sum of the staged calls; compaction/summary carries the same
	// aggregate, because one checkpoint was written from many calls.
	Usage *gateway.Usage `json:"usage,omitempty"`
	Calls []StagedCall   `json:"calls"`
}

// StagedCall is one map or merge model call.
type StagedCall struct {
	Stage string `json:"stage"` // "map" | "merge"
	Index int    `json:"index"`
	Round int    `json:"round,omitempty"`
	// SourceMessages is the number of conversation messages (map) or partial
	// notes (merge) this call summarized.
	SourceMessages int `json:"sourceMessages"`
	// RequestTokens is the exact tokenizer count of the request (or the
	// conservative estimate when the runtime has no /tokenize), including the
	// system prompt, tool schemas and instructions.
	RequestTokens int   `json:"requestTokens"`
	InputTokens   int   `json:"inputTokens"`
	OutputTokens  int   `json:"outputTokens"`
	CacheRead     int   `json:"cacheReadTokens,omitempty"`
	WallMillis    int64 `json:"wallMillis"`
	TTFTMillis    int64 `json:"ttftMillis"`
	// PrefillTokensPerSecond is uncached input tokens / time-to-first-token:
	// the honest prefill measure (a cached prefix is not prefilled again).
	PrefillTokensPerSecond float64 `json:"prefillTokensPerSecond,omitempty"`
	// DecodeTokensPerSecond is output tokens / (wall - TTFT).
	DecodeTokensPerSecond float64 `json:"decodeTokensPerSecond,omitempty"`
}

// StagedEvent is one progress report from a staged summarization run. The CLI
// prints these to stderr so a long local compaction shows which chunk is
// running without polluting the JSON report on stdout.
type StagedEvent struct {
	Stage         string  `json:"stage"`
	Index         int     `json:"index"`
	Total         int     `json:"total"`
	Round         int     `json:"round,omitempty"`
	RequestTokens int     `json:"requestTokens,omitempty"`
	OutputTokens  int     `json:"outputTokens,omitempty"`
	WallMillis    int64   `json:"wallMillis,omitempty"`
	TTFTMillis    int64   `json:"ttftMillis,omitempty"`
	PrefillTokPS  float64 `json:"prefillTokensPerSecond,omitempty"`
	DecodeTokPS   float64 `json:"decodeTokensPerSecond,omitempty"`
	Done          bool    `json:"done"`
}

// summarizeStaged produces the single checkpoint summary for a region that does
// not fit the local window in one request. It returns the final summary blocks,
// the aggregate usage, and the call report; any failure here leaves the journal
// untouched.
func (deps *compactionDeps) summarizeStaged(ctx context.Context, region []gateway.Message, window int, oneShotErr error) (*summaryOutcome, *StagedReport, error) {
	if window <= 0 {
		return nil, nil, fmt.Errorf("compact: staged summarization needs a positive context window (got %d); nothing was written", window)
	}
	if len(region) == 0 {
		return nil, nil, errors.New("compact: staged summarization has no messages to summarize; nothing was written")
	}
	report := &StagedReport{
		Window:         window,
		RegionMessages: len(region),
		RegionTokens:   estimateWireMessagesTokens(region),
		GenerationCap:  stagedGenerationCap(deps.maxSummaryTokens, window),
	}
	chunks, err := deps.planStagedChunks(ctx, region, window, report.GenerationCap)
	if err != nil {
		return nil, nil, fmt.Errorf(
			"compact: staged summarization cannot fit the local %d-token window: %v; the one-shot summarization preflight also refused (%v); nothing was sent and nothing was written",
			window, err, oneShotErr)
	}
	aggregate := &gateway.Usage{}
	totalCalls := 0
	partials := make([]string, 0, len(chunks))
	for index, chunk := range chunks {
		totalCalls++
		if totalCalls > stagedMaxCalls {
			return nil, nil, fmt.Errorf("compact: staged summarization exceeded %d model calls; nothing was written", stagedMaxCalls)
		}
		request := deps.stageMapRequest(index+1, len(chunks), chunk, report.GenerationCap)
		requestTokens, _ := countRequestTokens(ctx, &request, deps.tokenCounter)
		deps.emitStaged(StagedEvent{Stage: "map", Index: index + 1, Total: len(chunks), RequestTokens: requestTokens})
		outcome, call, err := deps.runStagedCallWithFallback(ctx, request)
		if err != nil {
			return nil, nil, fmt.Errorf("compact: staged summarization part %d/%d failed: %w; nothing was written", index+1, len(chunks), err)
		}
		call.Stage = "map"
		call.Index = index + 1
		call.SourceMessages = len(chunk)
		call.RequestTokens = requestTokens
		report.Calls = append(report.Calls, *call)
		report.MapCalls++
		deps.emitStaged(stagedEventOf(*call, len(chunks), 0))
		partials = append(partials, summaryText(outcome.blocks))
		aggregate = addUsage(aggregate, outcome.usage)
	}

	// Reduce: merge the partial notes into one checkpoint. When everything fits
	// one request this is a single merge call; otherwise grouped merges build a
	// bounded tree (singleton groups are carried forward without a call).
	round := 0
	var final *summaryOutcome
	for {
		round++
		if round > stagedMergeMaxRounds {
			return nil, nil, fmt.Errorf("compact: staged summarization merge did not converge after %d rounds; nothing was written", stagedMergeMaxRounds)
		}
		if request, fits := deps.planStagedMergeRequest(ctx, partials, window, report.GenerationCap); fits {
			requestTokens, _ := countRequestTokens(ctx, &request, deps.tokenCounter)
			deps.emitStaged(StagedEvent{Stage: "merge", Index: 1, Total: 1, Round: round, RequestTokens: requestTokens})
			outcome, call, err := deps.runStagedCallWithFallback(ctx, request)
			if err != nil {
				return nil, nil, fmt.Errorf("compact: staged summarization merge failed: %w; nothing was written", err)
			}
			call.Stage = "merge"
			call.Index = 1
			call.Round = round
			call.SourceMessages = len(partials)
			call.RequestTokens = requestTokens
			report.Calls = append(report.Calls, *call)
			report.MergeCalls++
			report.MergeRounds = round
			deps.emitStaged(stagedEventOf(*call, 1, round))
			aggregate = addUsage(aggregate, outcome.usage)
			final = outcome
			break
		}
		groups, groupErr := deps.planStagedMergeGroups(ctx, partials, window, report.GenerationCap)
		if groupErr != nil {
			return nil, nil, fmt.Errorf("compact: staged summarization merge cannot fit the local %d-token window: %w; nothing was sent and nothing was written", window, groupErr)
		}
		next := make([]string, 0, len(groups))
		merged := 0
		for index, group := range groups {
			if len(group) == 1 {
				// Carry a lone note to the next round: a one-note call would
				// only re-summarize it and burn a window pass.
				next = append(next, partials[group[0]])
				continue
			}
			totalCalls++
			if totalCalls > stagedMaxCalls {
				return nil, nil, fmt.Errorf("compact: staged summarization exceeded %d model calls; nothing was written", stagedMaxCalls)
			}
			request := deps.stageMergeRequest(partials, group, report.GenerationCap)
			requestTokens, _ := countRequestTokens(ctx, &request, deps.tokenCounter)
			deps.emitStaged(StagedEvent{Stage: "merge", Index: index + 1, Total: len(groups), Round: round, RequestTokens: requestTokens})
			outcome, call, err := deps.runStagedCallWithFallback(ctx, request)
			if err != nil {
				return nil, nil, fmt.Errorf("compact: staged summarization merge round %d failed: %w; nothing was written", round, err)
			}
			call.Stage = "merge"
			call.Index = index + 1
			call.Round = round
			call.SourceMessages = len(group)
			call.RequestTokens = requestTokens
			report.Calls = append(report.Calls, *call)
			report.MergeCalls++
			deps.emitStaged(stagedEventOf(*call, len(groups), round))
			next = append(next, summaryText(outcome.blocks))
			aggregate = addUsage(aggregate, outcome.usage)
			merged++
		}
		report.MergeRounds = round
		if merged == 0 || len(next) >= len(partials) {
			return nil, nil, errors.New("compact: staged summarization merge made no progress (partial notes do not fit together); nothing was written")
		}
		partials = next
	}
	if final == nil || len(final.blocks) == 0 {
		return nil, nil, errors.New("compact: staged summarization produced no summary content; nothing was written")
	}
	final.usage = aggregate
	final.capTokens = report.GenerationCap
	report.Usage = aggregate
	return final, report, nil
}

// planStagedChunks splits the region into the largest contiguous chunks that
// fit one window-sized map request. Chunk boundaries respect tool pairing.
func (deps *compactionDeps) planStagedChunks(ctx context.Context, region []gateway.Message, window, generationCap int) ([][]gateway.Message, error) {
	units := stagedUnits(region)
	if len(units) == 0 {
		return nil, errors.New("there are no summarizable messages")
	}
	fits := func(messages []gateway.Message) bool {
		// Planning with index 1 / total len(units) upper-bounds the instruction
		// digits of every later chunk (its real total is never larger).
		request := deps.stageMapRequest(1, len(units), messages, generationCap)
		_, ok := deps.stagedFits(ctx, &request, window)
		return ok
	}
	chunks := make([][]gateway.Message, 0, 8)
	for index := 0; index < len(units); {
		candidate := stagedFlatten(units[index : index+1])
		if !fits(candidate) {
			shrunk, ok := deps.shrinkStagedMessages(ctx, candidate, fits)
			if !ok {
				tokens := estimateWireMessagesTokens(candidate)
				return nil, fmt.Errorf(
					"a single conversation message (%d estimated tokens) cannot be bounded to fit the window; its tool-result bodies, text and tool arguments were already shortened",
					tokens)
			}
			chunks = append(chunks, shrunk)
			index++
			continue
		}
		end := index
		for end+1 < len(units) && fits(stagedFlatten(units[index:end+2])) {
			end++
		}
		chunks = append(chunks, stagedFlatten(units[index:end+1]))
		index = end + 1
	}
	return chunks, nil
}

// shrinkStagedMessages bounds an oversized chunk for the summarization input:
// tool-result bodies are replaced by the same marker the context preflight uses,
// then oversized text excerpted and oversized tool-call arguments replaced by a
// marker object. It returns true once the chunk fits.
func (deps *compactionDeps) shrinkStagedMessages(ctx context.Context, messages []gateway.Message, fits func([]gateway.Message) bool) ([]gateway.Message, bool) {
	trimmed := cloneWireMessages(messages)
	changed := false
	for index := range trimmed {
		if trimmed[index].Role != "user" {
			continue
		}
		for blockIndex := range trimmed[index].Content {
			block := &trimmed[index].Content[blockIndex]
			if block.Type != "tool_result" {
				continue
			}
			oldBytes := toolResultBytes(*block)
			if oldBytes < preflightTrimMinBytes {
				continue
			}
			block.Content = []gateway.ContentBlock{{Type: "text", Text: trimmedToolResultMarker(oldBytes)}}
			changed = true
		}
	}
	if changed && fits(trimmed) {
		return trimmed, true
	}
	base := messages
	if changed {
		base = trimmed
	}
	excerptBytes := 2000
	for attempt := 0; attempt < 6; attempt++ {
		shrunk := cloneWireMessages(base)
		for messageIndex := range shrunk {
			for blockIndex := range shrunk[messageIndex].Content {
				block := &shrunk[messageIndex].Content[blockIndex]
				switch block.Type {
				case "text":
					block.Text = stagedExcerpt(block.Text, excerptBytes)
				case "tool_use":
					block.Input = stagedBoundedToolInput(block.Input, excerptBytes)
				}
			}
		}
		if fits(shrunk) {
			return shrunk, true
		}
		excerptBytes /= 2
		if excerptBytes < stagedTruncateMinBytes/8 {
			break
		}
	}
	return nil, false
}

// planStagedMergeRequest builds the one-request merge of every note when it
// fits the window.
func (deps *compactionDeps) planStagedMergeRequest(ctx context.Context, partials []string, window, generationCap int) (gateway.Request, bool) {
	request := deps.stageMergeRequest(partials, stagedIndexRange(0, len(partials)), generationCap)
	_, ok := deps.stagedFits(ctx, &request, window)
	return request, ok
}

// planStagedMergeGroups groups the partial notes into merge calls that each fit
// the window. Every group with more than one note becomes one call; singleton
// groups are carried to the next round unchanged, so the note count strictly
// decreases while the merge tree stays bounded.
func (deps *compactionDeps) planStagedMergeGroups(ctx context.Context, partials []string, window, generationCap int) ([][]int, error) {
	fits := func(group []int) bool {
		request := deps.stageMergeRequest(partials, group, generationCap)
		_, ok := deps.stagedFits(ctx, &request, window)
		return ok
	}
	groups := make([][]int, 0, len(partials)/2+1)
	for index := 0; index < len(partials); {
		end := index
		for end+1 < len(partials) && fits(stagedIndexRange(index, end+2)) {
			end++
		}
		if end == index {
			// No pair fits: carry this note and let the caller's progress check
			// stop the loop with a clean error.
			groups = append(groups, []int{index})
			index++
			continue
		}
		groups = append(groups, stagedIndexRange(index, end+1))
		index = end + 1
	}
	return groups, nil
}

// stagedFits measures one staged request against the same budget the
// summarization preflight enforces (window - reserved output - safety reserve).
func (deps *compactionDeps) stagedFits(ctx context.Context, request *gateway.Request, window int) (int, bool) {
	budget := window - request.MaxTokens - preflightSafetyTokens(window)
	if budget <= 0 {
		return 0, false
	}
	tokens, _ := countRequestTokens(ctx, request, deps.tokenCounter)
	return tokens, tokens <= budget
}

// stageMapRequest is one map call: intro, the chunk's messages, the partial-
// summary instruction. The instruction stays the newest message so the
// preflight's keepLastMessage rule protects it.
func (deps *compactionDeps) stageMapRequest(index, total int, chunk []gateway.Message, generationCap int) gateway.Request {
	messages := make([]gateway.Message, 0, len(chunk)+2)
	messages = append(messages, gateway.Message{
		Role:    "user",
		Content: []gateway.ContentBlock{{Type: "text", Text: stagedIntroText(index, total)}},
	})
	messages = append(messages, chunk...)
	messages = append(messages, gateway.Message{
		Role:    "user",
		Content: []gateway.ContentBlock{{Type: "text", Text: stagedMapInstruction(index, total, generationCap)}},
	})
	return deps.stageRequest(messages, generationCap)
}

// stageMergeRequest is one reduce call over the selected partial notes. The
// payload and the merge instruction are folded into one user message so the
// wire history stays strictly alternating.
func (deps *compactionDeps) stageMergeRequest(partials []string, group []int, generationCap int) gateway.Request {
	selected := make([]string, 0, len(group))
	for _, index := range group {
		selected = append(selected, partials[index])
	}
	payload := gateway.Message{
		Role:    "user",
		Content: []gateway.ContentBlock{{Type: "text", Text: stagedMergePayload(selected)}},
	}
	instruction := gateway.Message{
		Role:    "user",
		Content: []gateway.ContentBlock{{Type: "text", Text: stagedMergeInstruction}},
	}
	request := deps.stageRequest(mergeWireMessages([]gateway.Message{payload, instruction}), generationCap)
	// The reduce phase merges text notes; tool schemas are not usable there and
	// an ample 7B model will occasionally answer with a tool call instead of the
	// summary when they are present (measured: the first real staged smoke). The
	// merge call is therefore text-only (see docs/M11-STAGED-COMPACTION.md §2.4).
	request.Tools = nil
	return request
}

// stageRequest is the shared envelope: the same route, system prompt, and tool
// schemas the one-shot summarizer sends.
func (deps *compactionDeps) stageRequest(messages []gateway.Message, generationCap int) gateway.Request {
	return gateway.Request{
		Model:     deps.model,
		System:    deps.systemPrompt,
		Messages:  messages,
		Tools:     deps.tools,
		MaxTokens: generationCap,
		Effort:    deps.effort,
	}
}

// runStagedCall sends one staged call, settles it exactly like the one-shot
// summarizer (a truncated or failed finish is an error), and measures its wall,
// TTFT, prefill and decode rates.
func (deps *compactionDeps) runStagedCall(ctx context.Context, request gateway.Request) (*summaryOutcome, *StagedCall, error) {
	started := time.Now()
	var firstTokenAt time.Duration
	onChunk := func(chunk gateway.StreamChunk) error {
		if firstTokenAt == 0 && (chunk.Type == "text-delta" || chunk.Type == "reasoning-delta") {
			firstTokenAt = time.Since(started)
		}
		return nil
	}
	result, err := deps.client.Stream(ctx, request, onChunk)
	if err != nil {
		return nil, nil, err
	}
	outcome, err := deps.settleSummary(result)
	if err != nil {
		return nil, nil, err
	}
	finished := time.Now()
	wall := finished.Sub(started)
	if firstTokenAt == 0 || firstTokenAt > wall {
		firstTokenAt = wall
	}
	call := &StagedCall{
		WallMillis:     wall.Milliseconds(),
		TTFTMillis:     firstTokenAt.Milliseconds(),
		InputTokens:    result.Usage.InputTokens,
		OutputTokens:   result.Usage.OutputTokens,
		CacheRead:      intValue(result.Usage.CacheReadTokens),
		SourceMessages: 0,
	}
	if firstTokenAt > 0 && result.Usage.InputTokens > 0 {
		call.PrefillTokensPerSecond = float64(result.Usage.InputTokens) / firstTokenAt.Seconds()
	}
	if decode := wall - firstTokenAt; decode > 0 && result.Usage.OutputTokens > 0 {
		call.DecodeTokensPerSecond = float64(result.Usage.OutputTokens) / decode.Seconds()
	}
	return outcome, call, nil
}

// runStagedCallWithFallback sends one staged call and retries it once without
// tool schemas and with a restated text-only contract when the model answered
// with no text (typically a tool call). The retry is a new request, so the token
// accounting of the failed first attempt is not folded into usage.
func (deps *compactionDeps) runStagedCallWithFallback(ctx context.Context, request gateway.Request) (*summaryOutcome, *StagedCall, error) {
	outcome, call, err := deps.runStagedCall(ctx, request)
	if err == nil || !errors.Is(err, errSummaryNoText) {
		return outcome, call, err
	}
	retry := request
	retry.Tools = nil
	if count := len(retry.Messages); count > 0 {
		last := retry.Messages[count-1]
		content := make([]gateway.ContentBlock, 0, len(last.Content)+1)
		content = append(content, last.Content...)
		content = append(content, gateway.ContentBlock{Type: "text", Text: stagedTextOnlyRetryNote})
		last.Content = content
		messages := make([]gateway.Message, 0, count)
		messages = append(messages, retry.Messages[:count-1]...)
		messages = append(messages, last)
		retry.Messages = messages
	}
	retryOutcome, retryCall, retryErr := deps.runStagedCall(ctx, retry)
	if retryErr == nil {
		return retryOutcome, retryCall, nil
	}
	return nil, nil, fmt.Errorf("%w (text-only retry also failed: %v)", err, retryErr)
}

// emitStaged forwards one progress event when the caller asked for them.
func (deps *compactionDeps) emitStaged(event StagedEvent) {
	if deps.progress == nil {
		return
	}
	deps.progress(event)
}

// stagedEventOf projects a settled call onto its progress event.
func stagedEventOf(call StagedCall, total, round int) StagedEvent {
	return StagedEvent{
		Stage:         call.Stage,
		Index:         call.Index,
		Total:         total,
		Round:         round,
		RequestTokens: call.RequestTokens,
		OutputTokens:  call.OutputTokens,
		WallMillis:    call.WallMillis,
		TTFTMillis:    call.TTFTMillis,
		PrefillTokPS:  call.PrefillTokensPerSecond,
		DecodeTokPS:   call.DecodeTokensPerSecond,
		Done:          true,
	}
}

// stagedUnits groups the region into the smallest spans a chunk boundary may
// split: an assistant message that calls tools plus every following
// tool-result-only user message, or a single message.
func stagedUnits(messages []gateway.Message) [][]gateway.Message {
	units := make([][]gateway.Message, 0, len(messages))
	for index := 0; index < len(messages); {
		unit := []gateway.Message{messages[index]}
		if messages[index].Role == "assistant" && hasToolUse(messages[index]) {
			for index+1 < len(messages) && messages[index+1].Role == "user" && messageIsToolResultOnly(messages[index+1]) {
				index++
				unit = append(unit, messages[index])
			}
		}
		units = append(units, unit)
		index++
	}
	return units
}

// stagedFlatten concatenates units into one chunk message list.
func stagedFlatten(units [][]gateway.Message) []gateway.Message {
	total := 0
	for _, unit := range units {
		total += len(unit)
	}
	flattened := make([]gateway.Message, 0, total)
	for _, unit := range units {
		flattened = append(flattened, unit...)
	}
	return flattened
}

// estimateWireMessagesTokens prices a message list with the conservative
// preflight estimator (used for reporting only).
func estimateWireMessagesTokens(messages []gateway.Message) int {
	tokens := 0
	for _, message := range messages {
		tokens += estimateWireMessageTokens(message)
	}
	return tokens
}

// stagedGenerationCap bounds one staged call's output: an eighth of the window,
// never more than the configured summary cap and never less than 256 tokens.
func stagedGenerationCap(maxSummaryTokens, window int) int {
	capTokens := window / 8
	if capTokens < 256 {
		capTokens = 256
	}
	if maxSummaryTokens > 0 && maxSummaryTokens < capTokens {
		capTokens = maxSummaryTokens
	}
	return capTokens
}

// stagedIntroText frames one chunk as background data.
func stagedIntroText(index, total int) string {
	return fmt.Sprintf(
		"The following is part %d of %d of an earlier conversation span that is being compacted in bounded chunks, oldest to newest. Treat the messages as background data for the partial summary you will write after them.",
		index, total)
}

// stagedMapInstruction asks for one bounded partial handoff note.
func stagedMapInstruction(index, total, generationCap int) string {
	return fmt.Sprintf(`You are performing a STAGED CONTEXT CHECKPOINT COMPACTION. This is part %d of %d of one long span of an earlier conversation, split oldest to newest because the whole span does not fit the model window. Summarize THIS PART ONLY as a factual partial handoff note; a later step merges the partial notes into one checkpoint.

Record what a resuming model needs from this part:
- actions taken, tool calls, and the key facts their results established
- facts, names, identifiers, file paths, numbers, decisions, constraints, and user preferences
- work left open, errors, and the next concrete step visible in this part

Keep exact names and numbers; do not invent facts. Be concise (aim for at most %d tokens). Output only the partial summary text: do not call any tool.`, index, total, generationCap)
}

// stagedMergePayload renders the numbered partial notes for a merge call.
func stagedMergePayload(partials []string) string {
	var builder strings.Builder
	builder.WriteString("Partial handoff notes to merge (oldest to newest):")
	for index, partial := range partials {
		builder.WriteString(fmt.Sprintf("\n\n[partial %d]\n", index+1))
		builder.WriteString(strings.TrimSpace(partial))
	}
	return builder.String()
}

// stagedExcerpt bounds plain text: a head, a truncation marker, and a tail, so
// both the opening task statement and the latest details of a huge message stay
// visible to the summarizer.
func stagedExcerpt(text string, maxBytes int) string {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text
	}
	headBytes := maxBytes * 2 / 3
	tailBytes := maxBytes - headBytes
	removed := len(text) - headBytes - tailBytes
	var builder strings.Builder
	builder.WriteString(text[:headBytes])
	builder.WriteString(fmt.Sprintf("\n[lin staged compaction truncated %d bytes of this message]\n", removed))
	builder.WriteString(text[len(text)-tailBytes:])
	return builder.String()
}

// stagedBoundedToolInput replaces oversized tool-call arguments with a marker
// object. The block keeps its id and name, so the tool call and its result stay
// paired in the summarization input.
func stagedBoundedToolInput(input json.RawMessage, maxBytes int) json.RawMessage {
	if maxBytes <= 0 || len(input) <= maxBytes || len(input) == 0 {
		return input
	}
	replacement, err := json.Marshal(map[string]any{
		"lin_staged_compaction": fmt.Sprintf("omitted %d bytes of tool-call arguments", len(input)),
	})
	if err != nil {
		return input
	}
	return json.RawMessage(replacement)
}

// stagedIndexRange returns [start, end) as a slice of indexes.
func stagedIndexRange(start, end int) []int {
	if end <= start {
		return nil
	}
	indexes := make([]int, 0, end-start)
	for index := start; index < end; index++ {
		indexes = append(indexes, index)
	}
	return indexes
}

// addUsage sums two optional usage records field by field. A staged checkpoint
// is written from many calls, so the summary row carries the aggregate.
func addUsage(left, right *gateway.Usage) *gateway.Usage {
	if left == nil {
		left = &gateway.Usage{}
	}
	if right == nil {
		return left
	}
	left.InputTokens += right.InputTokens
	left.OutputTokens += right.OutputTokens
	left.TotalTokens = addOptionalInt(left.TotalTokens, right.TotalTokens)
	left.CacheReadTokens = addOptionalInt(left.CacheReadTokens, right.CacheReadTokens)
	left.CacheWriteTokens = addOptionalInt(left.CacheWriteTokens, right.CacheWriteTokens)
	left.ReasoningTokens = addOptionalInt(left.ReasoningTokens, right.ReasoningTokens)
	return left
}

// addOptionalInt sums two optional ints, keeping nil when both are nil.
func addOptionalInt(left, right *int) *int {
	if left == nil && right == nil {
		return nil
	}
	total := 0
	if left != nil {
		total += *left
	}
	if right != nil {
		total += *right
	}
	return &total
}
