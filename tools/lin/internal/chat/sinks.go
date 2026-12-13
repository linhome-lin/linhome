package chat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/linhome/lin/internal/gateway"
)

// Sink receives the committed events of a run. The JSON sink is the
// `--headless --json` projection; the plain sink is the line-oriented UI.
// Events are emitted only after the corresponding journal append succeeded, so
// the projection never shows content the durable log does not contain.
type Sink interface {
	Session(sessionID, cwd string)
	TurnStart(turn int)
	StepStart(turn, step int)
	StepEnd(turn, step int, usage *gateway.Usage)
	TurnEnd(turn int, reason any)
	Thinking(text string)
	Text(text string)
	ToolCall(callID, tool string, input any)
	ToolResult(callID, status, result string, errorMeta any)
	Final(sessionID string, reason any, text string)
	Error(message string)
}

// headless bounds, mirroring the app's --json projection: every string and key
// is capped, every line is capped, and only the terminal final event is
// unbounded.
const (
	maxProjectedStringBytes = 8 * 1024
	maxProjectedEventBytes  = 32 * 1024
	maxProjectedDepth       = 64
)

// JSONSink writes newline-delimited JSON events, one per line.
type JSONSink struct {
	mu     sync.Mutex
	writer io.Writer
}

// NewJSONSink writes NDJSON events to writer.
func NewJSONSink(writer io.Writer) *JSONSink {
	return &JSONSink{writer: writer}
}

// Session emits the opening session event.
func (sink *JSONSink) Session(sessionID, cwd string) {
	sink.emit(map[string]any{"type": "session", "sessionId": sessionID, "cwd": cwd})
}

// TurnStart emits status[turn_start].
func (sink *JSONSink) TurnStart(turn int) {
	sink.emit(map[string]any{"type": "status", "phase": "turn_start", "turn": turn})
}

// StepStart emits status[step_start].
func (sink *JSONSink) StepStart(turn, step int) {
	sink.emit(map[string]any{"type": "status", "phase": "step_start", "turn": turn, "step": step})
}

// StepEnd emits status[step_end] with the step's usage when reported.
func (sink *JSONSink) StepEnd(turn, step int, usage *gateway.Usage) {
	event := map[string]any{"type": "status", "phase": "step_end", "turn": turn, "step": step}
	if usage != nil {
		event["usage"] = usage
	}
	sink.emit(event)
}

// TurnEnd emits status[turn_end] with the durable turn reason.
func (sink *JSONSink) TurnEnd(turn int, reason any) {
	sink.emit(map[string]any{"type": "status", "phase": "turn_end", "turn": turn, "reason": reason})
}

// Thinking emits one committed reasoning block.
func (sink *JSONSink) Thinking(text string) {
	sink.emit(map[string]any{"type": "thinking", "text": text})
}

// Text emits one committed text block.
func (sink *JSONSink) Text(text string) {
	sink.emit(map[string]any{"type": "text", "text": text})
}

// ToolCall emits the model's request to call one tool.
func (sink *JSONSink) ToolCall(callID, tool string, input any) {
	sink.emit(map[string]any{"type": "tool_call", "callId": callID, "tool": tool, "input": input})
}

// ToolResult emits the model-facing tool result.
func (sink *JSONSink) ToolResult(callID, status, result string, errorMeta any) {
	event := map[string]any{"type": "tool_result", "callId": callID, "status": status, "result": result}
	if errorMeta != nil {
		event["error"] = errorMeta
	}
	sink.emit(event)
}

// Final emits the terminal event; by contract it is not bounded.
func (sink *JSONSink) Final(sessionID string, reason any, text string) {
	sink.writeRaw(map[string]any{"type": "final", "sessionId": sessionID, "reason": reason, "text": text})
}

// Error emits a runner failure that happened outside a turn.
func (sink *JSONSink) Error(message string) {
	sink.emit(map[string]any{"type": "error", "message": message})
}

// Preflight emits one local-route context-preflight report: the measure of the
// request before it was sent and, when it did not fit, what the trim removed.
func (sink *JSONSink) Preflight(report PreflightReport) {
	event := map[string]any{
		"type":                   "preflight",
		"window":                 report.Window,
		"reservedOutput":         report.ReservedOutput,
		"safetyTokens":           report.SafetyTokens,
		"budgetTokens":           report.BudgetTokens,
		"requestTokens":          report.RequestTokens,
		"source":                 report.Source,
		"trimmedToolResults":     report.TrimmedToolResults,
		"trimmedToolResultBytes": report.TrimmedToolResultBytes,
		"trimmedMessages":        report.TrimmedMessages,
		"trimmedMessageBytes":    report.TrimmedMessageBytes,
		"finalTokens":            report.FinalTokens,
		"action":                 report.Action,
	}
	sink.emit(event)
}

func (sink *JSONSink) emit(event map[string]any) {
	sink.writeRaw(boundProjectedEvent(event))
}

func (sink *JSONSink) writeRaw(event map[string]any) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(event); err != nil {
		return
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	_, _ = sink.writer.Write(buffer.Bytes())
}

// boundProjectedEvent applies the per-string cap and the whole-line cap.
func boundProjectedEvent(event map[string]any) map[string]any {
	state := &boundState{}
	bounded := boundValue(event, state, 0).(map[string]any)
	if state.truncated {
		bounded["truncated"] = true
	}
	line, err := json.Marshal(bounded)
	if err != nil || len(line) < maxProjectedEventBytes {
		return bounded
	}
	// Over the line cap: keep scalar fields, drop structured ones.
	scalars := map[string]any{}
	for key, value := range bounded {
		switch value.(type) {
		case nil, string, bool, float64, int, int64:
			scalars[key] = value
		}
	}
	scalars["type"] = bounded["type"]
	scalars["truncated"] = true
	line, err = json.Marshal(scalars)
	if err != nil || len(line) < maxProjectedEventBytes {
		return scalars
	}
	return map[string]any{"type": bounded["type"], "truncated": true}
}

type boundState struct {
	truncated bool
}

func boundValue(value any, state *boundState, depth int) any {
	if depth >= maxProjectedDepth {
		state.truncated = true
		return "[truncated: depth]"
	}
	switch typed := value.(type) {
	case string:
		if len(typed) <= maxProjectedStringBytes {
			return typed
		}
		state.truncated = true
		truncated := typed[:maxProjectedStringBytes]
		for len(truncated) > 0 && !utf8.ValidString(truncated) {
			truncated = truncated[:len(truncated)-1]
		}
		return truncated
	case []any:
		bounded := make([]any, len(typed))
		for index, item := range typed {
			bounded[index] = boundValue(item, state, depth+1)
		}
		return bounded
	case map[string]any:
		bounded := make(map[string]any, len(typed))
		for key, item := range typed {
			boundedKey := key
			if len(boundedKey) > maxProjectedStringBytes {
				state.truncated = true
				boundedKey = boundedKey[:maxProjectedStringBytes]
			}
			bounded[boundedKey] = boundValue(item, state, depth+1)
		}
		return bounded
	default:
		return value
	}
}

// PlainSink is the line-oriented surface. Verbose mode is the interactive REPL
// (text and tool activity); headless plain mode prints only the final answer.
type PlainSink struct {
	Out     io.Writer
	Err     io.Writer
	Verbose bool
}

// Session is silent on the plain surface.
func (sink *PlainSink) Session(string, string) {}

// TurnStart is silent on the plain surface.
func (sink *PlainSink) TurnStart(int) {}

// StepStart is silent on the plain surface.
func (sink *PlainSink) StepStart(int, int) {}

// StepEnd is silent on the plain surface.
func (sink *PlainSink) StepEnd(int, int, *gateway.Usage) {}

// TurnEnd is silent on the plain surface.
func (sink *PlainSink) TurnEnd(int, any) {}

// Thinking prints reasoning only in verbose mode.
func (sink *PlainSink) Thinking(text string) {
	if sink.Verbose && text != "" {
		fmt.Fprintf(sink.Err, "[thinking] %s\n", oneLine(text))
	}
}

// Text prints committed assistant text in verbose mode; headless plain mode
// prints the final answer only.
func (sink *PlainSink) Text(text string) {
	if sink.Verbose && text != "" {
		fmt.Fprintln(sink.Out, text)
	}
}

// ToolCall reports the call in verbose mode.
func (sink *PlainSink) ToolCall(callID, tool string, input any) {
	if !sink.Verbose {
		return
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		encoded = []byte(fmt.Sprintf("%v", input))
	}
	fmt.Fprintf(sink.Err, "[tool] %s %s\n", tool, compactText(string(encoded), 160))
}

// ToolResult reports the settled result in verbose mode.
func (sink *PlainSink) ToolResult(callID, status, result string, errorMeta any) {
	if !sink.Verbose {
		return
	}
	fmt.Fprintf(sink.Err, "[tool] %s: %s\n", status, oneLine(result))
}

// Final prints the answer.
func (sink *PlainSink) Final(sessionID string, reason any, text string) {
	// In verbose (interactive) mode the committed text blocks were already
	// printed as they arrived; only headless plain mode prints the final answer.
	if !sink.Verbose && text != "" {
		fmt.Fprintln(sink.Out, text)
	}
}

// Error prints a runner failure.
func (sink *PlainSink) Error(message string) {
	fmt.Fprintf(sink.Err, "lin: %s\n", message)
}

// Preflight reports one local-route context preflight in verbose mode.
func (sink *PlainSink) Preflight(report PreflightReport) {
	if !sink.Verbose {
		return
	}
	switch report.Action {
	case "trimmed":
		fmt.Fprintf(sink.Err,
			"[preflight] local %d-token window: %d tokens > %d budget; trimmed %d tool results (%d bytes) and %d messages (%d bytes) -> %d tokens\n",
			report.Window, report.RequestTokens, report.BudgetTokens,
			report.TrimmedToolResults, report.TrimmedToolResultBytes,
			report.TrimmedMessages, report.TrimmedMessageBytes, report.FinalTokens)
	default:
		fmt.Fprintf(sink.Err, "[preflight] local %d-token window: %d tokens fit %d budget (%s)\n",
			report.Window, report.FinalTokens, report.BudgetTokens, report.Source)
	}
}

func oneLine(text string) string {
	trimmed := strings.TrimSpace(text)
	if index := strings.IndexByte(trimmed, '\n'); index >= 0 {
		trimmed = trimmed[:index] + " ..."
	}
	return compactText(trimmed, 240)
}

func compactText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}
