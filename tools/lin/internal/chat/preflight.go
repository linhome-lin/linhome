package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/linhome/lin/internal/gateway"
)

// Context preflight for the local route.
//
// A local llama-server enforces its own `-c` window: a longer prompt is rejected
// with HTTP 400 `exceed_context_size_error` (or, in other runtimes, silently
// truncated). The M8 soak sent 72,471 tokens to an 8,192-token sidecar and only
// the server stopped it (docs/M8-SOAK.md §5, failure 2). The preflight below
// counts the next request before it is sent, trims the model-visible history in
// a fixed order when it does not fit, and otherwise fails the turn with a
// durable CONTEXT_PREFLIGHT reason instead of sending a request the server will
// reject.
//
// Trim order (documented; docs/M9-PREFLIGHT.md §2):
//  1. never trim the system prompt or the tool schemas — the system prompt
//     carries the living-memory injection and is an anchor, and the tool schemas
//     are what make the turn an agent turn;
//  2. trim the content of the oldest tool results first (replace the result
//     text with a short marker that keeps the matching tool_use/tool_result pair
//     valid; the durable journal rows are untouched);
//  3. then drop the oldest whole message groups (an assistant tool-call message
//     together with the tool results that answer it is one group, so a tool call
//     is never left unanswered), never the newest message (or, when the newest
//     row is an in-flight tool result, its call and the latest human prompt),
//     never a compaction checkpoint at the head of a resumed surface, and never
//     the system prompt/tool schemas;
//  4. if the request still does not fit, fail cleanly with a CONTEXT_PREFLIGHT
//     error that reports the window, the budget, the token counts, and what was
//     trimmed — nothing is sent to the server.

const (
	// preflightSafetyRatio keeps 1/32 of the window free for the chat template,
	// BOS/EOS and tokenizer differences between the counted text and the real
	// templated prompt.
	preflightSafetyRatio = 0.03125
	// preflightMinSafetyTokens is the floor of that reserve.
	preflightMinSafetyTokens = 64
	// preflightTrimMinBytes skips tool results too small to be worth replacing.
	preflightTrimMinBytes = 64
)

// trimmedToolResultMarker is the model-facing replacement for a trimmed tool
// result: it keeps the pair valid and tells the model the content is gone.
func trimmedToolResultMarker(bytes int) string {
	return fmt.Sprintf("[lin context preflight trimmed this tool result: %d bytes removed to fit the local model window; call the tool again if the content is still needed]", bytes)
}

// PreflightReport is the machine-readable outcome of one local-route preflight.
// It is projected through the optional PreflightSink, never written to the
// journal (the journal geometry stays the DSH contract).
type PreflightReport struct {
	Window                 int    `json:"window"`
	ReservedOutput         int    `json:"reservedOutput"`
	SafetyTokens           int    `json:"safetyTokens"`
	BudgetTokens           int    `json:"budgetTokens"`
	RequestTokens          int    `json:"requestTokens"`
	Source                 string `json:"source"`
	TrimmedToolResults     int    `json:"trimmedToolResults"`
	TrimmedToolResultBytes int    `json:"trimmedToolResultBytes"`
	TrimmedMessages        int    `json:"trimmedMessages"`
	TrimmedMessageBytes    int    `json:"trimmedMessageBytes"`
	FinalTokens            int    `json:"finalTokens"`
	Action                 string `json:"action"` // "fit" | "trimmed"
}

// preflightSink optionally receives local-route preflight reports.
type preflightSink interface {
	Preflight(report PreflightReport)
}

// tokenCounterFunc counts the tokens of one text chunk. Nil (or an error)
// selects the conservative heuristic.
type tokenCounterFunc func(ctx context.Context, text string) (int, error)

// preflightPolicy controls what the trim may touch.
type preflightPolicy struct {
	// keepFirstMessage protects the first message: on a resumed compacted
	// surface it is the checkpoint that carries the surviving task state.
	keepFirstMessage bool
	// keepLastMessage protects the newest message (the current prompt or the
	// compaction instruction).
	keepLastMessage bool
	// trimHistory allows dropping whole old message groups after tool results
	// have been trimmed. A summarization request keeps false: its input is the
	// content that must be summarized, so dropping it would lose information
	// rather than free context.
	trimHistory bool
}

// prepareLocalRequest counts one request against a local window and trims it to
// fit. It returns the request to send (the original when it fits), the report,
// and a CONTEXT_PREFLIGHT error when the request cannot be made to fit without
// dropping an anchor.
func prepareLocalRequest(
	ctx context.Context,
	request *gateway.Request,
	window int,
	counter tokenCounterFunc,
	policy preflightPolicy,
) (*gateway.Request, PreflightReport, error) {
	reserved := request.MaxTokens
	safety := preflightSafetyTokens(window)
	budget := window - reserved - safety
	report := PreflightReport{
		Window:         window,
		ReservedOutput: reserved,
		SafetyTokens:   safety,
		BudgetTokens:   budget,
		Action:         "fit",
	}
	if budget <= 0 {
		report.Action = "failed"
		return nil, report, contextPreflightError(
			"context preflight: a %d-token local window minus the %d-token output reservation and the %d-token safety reserve leaves no message budget (raise the local --ctx or lower --max-tokens); nothing was sent",
			window, reserved, safety)
	}
	tokens, source := countRequestTokens(ctx, request, counter)
	report.RequestTokens = tokens
	report.Source = source
	report.FinalTokens = tokens
	if tokens <= budget {
		return request, report, nil
	}

	// Stage 1: replace the content of the oldest tool results with a marker.
	messages := cloneWireMessages(request.Messages)
	protected := protectedMessageIndexes(messages, policy)
	// Planning uses the conservative heuristic, which over-prices the request
	// relative to the exact tokenizer; trimming to the heuristic therefore never
	// leaves the exact count over budget. Trim counts and the final report are
	// always re-measured with the injected counter.
	projected := estimateWireRequestTokens(request)
	changed := false
	stageOneDone := false
	for index := range messages {
		// Stage 1 only replaces tool-result bodies: deleting a message is stage
		// 2's business, so a protected message (the newest one, or the current
		// in-flight result) may still have its body shortened.
		if stageOneDone || messages[index].Role != "user" {
			continue
		}
		for blockIndex := range messages[index].Content {
			block := &messages[index].Content[blockIndex]
			if block.Type != "tool_result" {
				continue
			}
			oldBytes := toolResultBytes(*block)
			if oldBytes < preflightTrimMinBytes {
				continue
			}
			oldTokens := estimateWireBlockTokens(*block)
			marker := trimmedToolResultMarker(oldBytes)
			block.Content = []gateway.ContentBlock{{Type: "text", Text: marker}}
			newTokens := estimateWireBlockTokens(*block)
			report.TrimmedToolResults++
			report.TrimmedToolResultBytes += oldBytes
			if saved := oldTokens - newTokens; saved > 0 {
				projected -= saved
			}
			changed = true
			if projected <= budget {
				stageOneDone = true
				break
			}
		}
	}
	if changed {
		trimmed := *request
		trimmed.Messages = messages
		final, finalSource := countRequestTokens(ctx, &trimmed, counter)
		if finalSource != "" {
			report.Source = finalSource
		}
		if final <= budget {
			report.FinalTokens = final
			report.Action = "trimmed"
			return &trimmed, report, nil
		}
		projected = estimateWireRequestTokens(&trimmed)
	}

	// Stage 2: drop whole old message groups, oldest first.
	if !policy.trimHistory {
		report.FinalTokens = projected
		report.Action = "failed"
		return nil, report, contextPreflightError(
			"context preflight: the local %d-token window cannot fit this request: %d tokens before trimming, %d after trimming %d tool results (%d bytes), and this request may not drop history; raise --ctx, lower --max-tokens, or use a larger-context runtime; nothing was sent",
			window, tokens, projected, report.TrimmedToolResults, report.TrimmedToolResultBytes)
	}
	// Keep the stage 1 tool-result trims: stage 2 drops groups from the already
	// shortened request, not from the original message bodies (resetting here
	// made the planner under-count the surviving content).
	messages = compactWireMessages(messages)
	protected = protectedMessageIndexes(messages, policy)
	units := messageTrimUnits(messages)
	for _, unit := range units {
		if projected <= budget {
			break
		}
		if unitIsProtected(unit, protected) {
			continue
		}
		unitBytes, unitTokens := unitSize(messages, unit)
		for index := unit[0]; index <= unit[1]; index++ {
			messages[index] = gateway.Message{}
		}
		report.TrimmedMessages += unit[1] - unit[0] + 1
		report.TrimmedMessageBytes += unitBytes
		projected -= unitTokens
	}
	trimmedMessages := compactWireMessages(messages)
	// A trim that dropped the old first human prompt must not leave an assistant
	// message first: the Messages wire expects the history to open with a user
	// message (or the checkpoint that replaced one).
	for len(trimmedMessages) > 0 && trimmedMessages[0].Role == "assistant" {
		trimmedMessages = trimmedMessages[1:]
		report.TrimmedMessages++
	}
	if len(trimmedMessages) == 0 {
		report.Action = "failed"
		return nil, report, contextPreflightError(
			"context preflight: the local %d-token window cannot fit this request even after trimming all history; nothing was sent", window)
	}
	trimmed := *request
	trimmed.Messages = mergeWireMessages(trimmedMessages)
	if final, finalSource := countRequestTokens(ctx, &trimmed, counter); finalSource != "" {
		projected = final
		report.Source = finalSource
	}
	report.FinalTokens = projected
	if projected > budget {
		report.Action = "failed"
		floor := estimateWireRequestTokens(&gateway.Request{
			Model:     request.Model,
			System:    request.System,
			Messages:  trimmed.Messages,
			Tools:     request.Tools,
			MaxTokens: request.MaxTokens,
		})
		if final, finalSource := countRequestTokens(ctx, &gateway.Request{System: request.System, Messages: trimmed.Messages, Tools: request.Tools}, counter); finalSource == "tokenize" {
			floor = final
		}
		return nil, report, contextPreflightError(
			"context preflight: the local %d-token window cannot fit this request: %d tokens before trimming, %d after trimming %d tool results and %d history messages (%d bytes); the non-trimmable floor is %d tokens (system prompt including living memory, tool schemas, reserved output, and the message tail). Raise --ctx, lower --max-tokens, or compact the session; nothing was sent",
			window, tokens, projected, report.TrimmedToolResults, report.TrimmedMessages, report.TrimmedToolResultBytes+report.TrimmedMessageBytes, floor)
	}
	report.Action = "trimmed"
	return &trimmed, report, nil
}

// preflightSafetyTokens is the window reserve the local preflight holds back for
// the chat template, BOS/EOS, and tokenizer differences. The staged compaction
// planner budgets every chunk against the same reserve.
func preflightSafetyTokens(window int) int {
	safety := int(float64(window) * preflightSafetyRatio)
	if safety < preflightMinSafetyTokens {
		safety = preflightMinSafetyTokens
	}
	return safety
}

// countRequestTokens returns the request's token count and the estimator source:
// the injected exact counter (llama.cpp /tokenize) when it answers, else the
// conservative UTF-8 heuristic. The exact counter is asked to tokenize one text
// blob that includes the system prompt, every message body, and the tool
// schemas; the structural overhead of the chat template is added on top.
func countRequestTokens(ctx context.Context, request *gateway.Request, counter tokenCounterFunc) (int, string) {
	if request == nil {
		return 0, "estimate"
	}
	if counter != nil {
		if count, err := counter(ctx, requestCountingText(request)); err == nil && count > 0 {
			return count + requestStructuralOverhead(request), "tokenize"
		}
	}
	return estimateWireRequestTokens(request), "estimate"
}

// requestCountingText renders the request content as the tokenizer's input.
func requestCountingText(request *gateway.Request) string {
	var builder strings.Builder
	builder.WriteString(request.System)
	for _, message := range request.Messages {
		builder.WriteString("\n<|")
		builder.WriteString(message.Role)
		builder.WriteString("|>\n")
		for _, block := range message.Content {
			switch block.Type {
			case "text", "thinking":
				builder.WriteString(block.Text)
			case "tool_use":
				builder.WriteString(block.Name)
				builder.WriteString(" ")
				builder.Write(block.Input)
			case "tool_result":
				builder.WriteString(block.ToolUseID)
				builder.WriteString(" ")
				for _, inner := range block.Content {
					builder.WriteString(inner.Text)
				}
			}
			builder.WriteString("\n")
		}
	}
	if encoded, err := json.Marshal(request.Tools); err == nil {
		builder.Write(encoded)
	}
	return builder.String()
}

// requestStructuralOverhead prices the chat-template framing the tokenizer blob
// does not include: role markers and per-block delimiters at the DSH heuristic's
// fixed prices.
func requestStructuralOverhead(request *gateway.Request) int {
	overhead := roleOverhead
	for _, message := range request.Messages {
		overhead += roleOverhead
		for range message.Content {
			overhead += blockOverhead
		}
	}
	return overhead
}

// conservativeTextTokens prices plain text at 3 UTF-8 bytes per token, the
// deliberately pessimistic direction for the DSH 4-characters heuristic: English
// prose is ~4 bytes/token and code/JSON ~3, so the estimate never promises more
// room than the tokenizer will actually need.
func conservativeTextTokens(text string) int {
	if text == "" {
		return 0
	}
	return (len(text) + 2) / 3
}

// estimateWireBlockTokens prices one wire content block conservatively.
func estimateWireBlockTokens(block gateway.ContentBlock) int {
	switch block.Type {
	case "text", "thinking":
		return conservativeTextTokens(block.Text) + blockOverhead
	case "tool_use":
		return conservativeTextTokens(block.Name) + conservativeTextTokens(string(block.Input)) + blockOverhead
	case "tool_result":
		tokens := conservativeTextTokens(block.ToolUseID) + blockOverhead
		for _, inner := range block.Content {
			tokens += conservativeTextTokens(inner.Text) + blockOverhead
		}
		return tokens
	default:
		return blockOverhead
	}
}

// estimateWireMessageTokens prices one wire message conservatively.
func estimateWireMessageTokens(message gateway.Message) int {
	tokens := roleOverhead
	for _, block := range message.Content {
		tokens += estimateWireBlockTokens(block)
	}
	return tokens
}

// estimateWireRequestTokens prices a whole request conservatively.
func estimateWireRequestTokens(request *gateway.Request) int {
	tokens := conservativeTextTokens(request.System) + roleOverhead
	for _, message := range request.Messages {
		tokens += estimateWireMessageTokens(message)
	}
	if len(request.Tools) > 0 {
		if encoded, err := json.Marshal(request.Tools); err == nil {
			tokens += conservativeTextTokens(string(encoded)) + blockOverhead
		}
	}
	return tokens
}

// toolResultBytes is the model-facing payload size of one tool result.
func toolResultBytes(block gateway.ContentBlock) int {
	total := 0
	for _, inner := range block.Content {
		total += len(inner.Text)
	}
	return total
}

// cloneWireMessages deep-copies the message list so a trim never mutates the
// runner's replayed history.
func cloneWireMessages(messages []gateway.Message) []gateway.Message {
	cloned := make([]gateway.Message, len(messages))
	for index, message := range messages {
		content := make([]gateway.ContentBlock, len(message.Content))
		copy(content, message.Content)
		for blockIndex := range content {
			if len(content[blockIndex].Content) == 0 {
				continue
			}
			inner := make([]gateway.ContentBlock, len(content[blockIndex].Content))
			copy(inner, content[blockIndex].Content)
			content[blockIndex].Content = inner
		}
		cloned[index] = gateway.Message{Role: message.Role, Content: content}
	}
	return cloned
}

// protectedMessageIndexes returns the message indexes a trim must not touch. The
// newest message is the turn's prompt or the compaction instruction; when the
// newest row is an in-flight tool result, the protected anchors are the latest
// human/instruction text before it and the assistant tool-call message the
// result answers (the tool result body itself may still be shortened by stage 1,
// because a 30KB result simply cannot be sent to a 4K window). Older history
// after the latest prompt remains droppable: a single long agent turn produces
// most of its context after that prompt, and that is exactly the span a local
// window has to shrink.
func protectedMessageIndexes(messages []gateway.Message, policy preflightPolicy) map[int]bool {
	protected := map[int]bool{}
	if len(messages) == 0 {
		return protected
	}
	if policy.keepFirstMessage {
		protected[0] = true
	}
	if policy.keepLastMessage {
		last := len(messages) - 1
		protected[last] = true
		if messageIsToolResultOnly(messages[last]) {
			if last-1 >= 0 && messages[last-1].Role == "assistant" && hasToolUse(messages[last-1]) {
				protected[last-1] = true
			}
			for index := last - 1; index >= 0; index-- {
				if messages[index].Role == "user" && messageHasText(messages[index]) {
					protected[index] = true
					break
				}
			}
		}
	}
	return protected
}

// messageIsToolResultOnly reports a message that only answers tool calls.
func messageIsToolResultOnly(message gateway.Message) bool {
	if message.Role != "user" {
		return false
	}
	hasResult := false
	for _, block := range message.Content {
		if block.Type == "tool_result" {
			hasResult = true
			continue
		}
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			return false
		}
	}
	return hasResult
}

// messageHasText reports whether a message carries model-facing text.
func messageHasText(message gateway.Message) bool {
	for _, block := range message.Content {
		if (block.Type == "text" || block.Type == "thinking") && strings.TrimSpace(block.Text) != "" {
			return true
		}
	}
	return false
}

// messageTrimUnits groups messages into the smallest spans a trim may drop: an
// assistant message that calls a tool plus the user message that answers every
// call, or a single message.
func messageTrimUnits(messages []gateway.Message) [][2]int {
	units := make([][2]int, 0, len(messages))
	for index := 0; index < len(messages); {
		end := index
		if messages[index].Role == "assistant" && hasToolUse(messages[index]) &&
			index+1 < len(messages) && messages[index+1].Role == "user" && hasToolResult(messages[index+1]) {
			end = index + 1
		}
		units = append(units, [2]int{index, end})
		index = end + 1
	}
	return units
}

// unitIsProtected reports whether any message of a unit is protected.
func unitIsProtected(unit [2]int, protected map[int]bool) bool {
	for index := unit[0]; index <= unit[1]; index++ {
		if protected[index] {
			return true
		}
	}
	return false
}

// unitSize prices one trim unit.
func unitSize(messages []gateway.Message, unit [2]int) (bytes int, tokens int) {
	for index := unit[0]; index <= unit[1]; index++ {
		tokens += estimateWireMessageTokens(messages[index])
		for _, block := range messages[index].Content {
			bytes += blockBytes(block)
		}
	}
	return bytes, tokens
}

// blockBytes is the serialized-ish size of one block.
func blockBytes(block gateway.ContentBlock) int {
	total := len(block.Text) + len(block.Name) + len(block.Input)
	for _, inner := range block.Content {
		total += len(inner.Text)
	}
	return total
}

// hasToolUse reports whether an assistant message calls a tool.
func hasToolUse(message gateway.Message) bool {
	for _, block := range message.Content {
		if block.Type == "tool_use" {
			return true
		}
	}
	return false
}

// hasToolResult reports whether a user message answers a tool call.
func hasToolResult(message gateway.Message) bool {
	for _, block := range message.Content {
		if block.Type == "tool_result" {
			return true
		}
	}
	return false
}

// compactWireMessages drops the zero messages left by a trim.
func compactWireMessages(messages []gateway.Message) []gateway.Message {
	compacted := make([]gateway.Message, 0, len(messages))
	for _, message := range messages {
		if message.Role == "" && len(message.Content) == 0 {
			continue
		}
		compacted = append(compacted, message)
	}
	return compacted
}

// contextPreflightError is the classified, durable preflight failure.
func contextPreflightError(format string, args ...any) error {
	return &gateway.Error{Code: gateway.CodeContextPreflight, Message: fmt.Sprintf(format, args...)}
}
