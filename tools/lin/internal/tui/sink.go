package tui

import (
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/gateway"
)

// EventSink translates the runner's committed event stream (chat.Sink) into TUI
// messages, and additionally consumes the optional live delta stream
// (chat.StreamSink) and compaction reports. It is the single seam through which
// the TUI and the line-oriented REPL see the same run: both drive
// chat.Runner.RunTurn and both receive this one ordered stream.
//
// The sink never blocks the runner: messages are offered to the program's queue
// without waiting. Live deltas may be dropped under extreme back-pressure (they
// are ephemeral), and committed events that cannot be queued are counted so the
// status line can warn that the view is behind.
type EventSink struct {
	queue   chan<- tea.Msg
	dropped atomic.Int64
}

// NewEventSink returns a sink that posts messages to queue.
func NewEventSink(queue chan<- tea.Msg) *EventSink {
	return &EventSink{queue: queue}
}

// Dropped returns how many messages could not be queued since the last read and
// resets the counter.
func (sink *EventSink) Dropped() int64 {
	return sink.dropped.Swap(0)
}

// offer posts one message without blocking.
func (sink *EventSink) offer(message tea.Msg) {
	select {
	case sink.queue <- message:
	default:
		sink.dropped.Add(1)
	}
}

// Session emits the opening identity.
func (sink *EventSink) Session(sessionID, cwd string) {
	sink.offer(sessionEventMsg{SessionID: sessionID, Cwd: cwd})
}

// TurnStart emits turn/start.
func (sink *EventSink) TurnStart(turn int) {
	sink.offer(turnStartMsg{Turn: turn})
}

// StepStart emits step/start.
func (sink *EventSink) StepStart(turn, step int) {
	sink.offer(stepStartMsg{Turn: turn, Step: step})
}

// StepEnd emits step/end with usage when reported.
func (sink *EventSink) StepEnd(turn, step int, usage *gateway.Usage) {
	sink.offer(stepEndMsg{Turn: turn, Step: step, Usage: usage})
}

// TurnEnd emits turn/end with the durable reason.
func (sink *EventSink) TurnEnd(turn int, reason any) {
	sink.offer(turnEndMsg{Turn: turn, Reason: reason})
}

// Thinking emits one committed reasoning block.
func (sink *EventSink) Thinking(text string) {
	sink.offer(thinkingMsg{Text: text})
}

// Text emits one committed assistant text block.
func (sink *EventSink) Text(text string) {
	sink.offer(textMsg{Text: text})
}

// ToolCall emits one tool request.
func (sink *EventSink) ToolCall(callID, tool string, input any) {
	sink.offer(toolCallMsg{CallID: callID, Tool: tool, Input: input})
}

// ToolResult emits one settled tool result.
func (sink *EventSink) ToolResult(callID, status, result string, errorMeta any) {
	sink.offer(toolResultMsg{CallID: callID, Status: status, Result: result, Error: errorMeta})
}

// Final emits the terminal turn event.
func (sink *EventSink) Final(sessionID string, reason any, text string) {
	sink.offer(finalMsg{SessionID: sessionID, Reason: reason, Text: text})
}

// Error emits a runner failure outside a turn.
func (sink *EventSink) Error(message string) {
	sink.offer(sinkErrorMsg{Message: message})
}

// StreamDelta consumes one live model delta (chat.StreamSink).
func (sink *EventSink) StreamDelta(kind, text string) {
	if text == "" {
		return
	}
	sink.offer(streamDeltaMsg{Kind: kind, Text: text})
}

// Compaction consumes one committed compaction report. It satisfies the
// runner's optional compaction projection without changing chat.Sink.
func (sink *EventSink) Compaction(report *chat.CompactionReport) {
	if report == nil {
		return
	}
	sink.offer(compactionEventMsg{Report: report})
}

// compile-time assertions: the TUI sink is the committed stream, plus the two
// optional capabilities the runner detects structurally.
var (
	_ chat.Sink       = (*EventSink)(nil)
	_ chat.StreamSink = (*EventSink)(nil)
)

// compactionReporter mirrors the runner's optional compaction projection. It is
// declared here (rather than exported by chat) because the runner detects it
// structurally.
type compactionReporter interface {
	Compaction(report *chat.CompactionReport)
}

var _ compactionReporter = (*EventSink)(nil)
