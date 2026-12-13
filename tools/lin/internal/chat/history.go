package chat

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// HistoryKind is the display class of one committed session row. The TUI
// transcript paints the same classes live and on resume, so a resumed session
// reads exactly like the session that wrote it.
type HistoryKind string

const (
	// HistoryUser is one human prompt.
	HistoryUser HistoryKind = "user"
	// HistoryAssistant is one committed assistant text block.
	HistoryAssistant HistoryKind = "assistant"
	// HistoryThinking is one committed reasoning block.
	HistoryThinking HistoryKind = "thinking"
	// HistoryToolCall is one committed tool/call row.
	HistoryToolCall HistoryKind = "tool_call"
	// HistoryToolResult is one committed tool/result row.
	HistoryToolResult HistoryKind = "tool_result"
	// HistoryCompaction is one committed compaction summary marker.
	HistoryCompaction HistoryKind = "compaction"
	// HistoryError is a committed failure marker the session logged.
	HistoryError HistoryKind = "error"
)

// HistoryEvent is one committed row projected for display. It is read-only: a
// resumed transcript is rebuilt from the journal, never from the display cache.
type HistoryEvent struct {
	Kind HistoryKind
	// Text is the display text: prompt, answer, reasoning, tool output, or the
	// compaction summary body.
	Text string
	// Name is the tool name for tool events.
	Name string
	// Arguments is the raw tool call arguments JSON for tool calls.
	Arguments string
	// CallID pairs a tool result with its call.
	CallID string
	// IsError marks a failed tool result or a failed compaction.
	IsError bool
	// Detail is the one-line marker for a compaction row (for example
	// "shadowed 12 nodes / 812 tokens"); Text keeps the summary body.
	Detail string
	// At is the durable event time in epoch milliseconds.
	At int64
}

// HistoryFromEvents projects a stored session's committed rows into ordered
// display events. It understands the shapes this harness writes plus the
// compaction rows any v4 writer can land; an unknown row is skipped (forward
// compatibility), and a malformed known row is skipped rather than failing the
// whole transcript.
//
// The projection shows every row, including rows a compaction shadowed: the
// transcript is the record of the conversation, while the compaction marker tells
// the reader where the model-visible surface was replaced.
func HistoryFromEvents(events []journal.RawEvent) []HistoryEvent {
	history := make([]HistoryEvent, 0, len(events))
	callNames := make(map[string]string)
	for _, event := range events {
		switch event.Type {
		case "user/message":
			var data userEventData
			if err := json.Unmarshal(event.Data, &data); err != nil {
				continue
			}
			// Only a human prompt is transcript text; a compaction checkpoint or
			// an injected context row is represented by its own marker.
			if data.Source.Kind != "user" {
				continue
			}
			text := textOfDurableBlocks(data.Content)
			if strings.TrimSpace(text) == "" {
				continue
			}
			history = append(history, HistoryEvent{Kind: HistoryUser, Text: text, At: event.Time})
		case "assistant/message":
			var data assistantEventData
			if err := json.Unmarshal(event.Data, &data); err != nil {
				continue
			}
			for _, block := range data.Message.Content {
				switch block.Type {
				case "reasoning":
					if block.Text != "" {
						history = append(history, HistoryEvent{Kind: HistoryThinking, Text: block.Text, At: event.Time})
					}
				case "text":
					if block.Text != "" {
						history = append(history, HistoryEvent{Kind: HistoryAssistant, Text: block.Text, At: event.Time})
					}
				}
			}
		case "tool/call":
			var data toolCallData
			if err := json.Unmarshal(event.Data, &data); err != nil {
				continue
			}
			callNames[data.CallID] = data.Name
			history = append(history, HistoryEvent{
				Kind:      HistoryToolCall,
				Name:      data.Name,
				Arguments: data.Arguments,
				CallID:    data.CallID,
				At:        event.Time,
			})
		case "tool/result":
			var data toolResultEventData
			if err := json.Unmarshal(event.Data, &data); err != nil {
				continue
			}
			text := textOfDurableBlocks(data.Message.Content)
			history = append(history, HistoryEvent{
				Kind:    HistoryToolResult,
				Name:    callNames[data.Message.ToolCallID],
				CallID:  data.Message.ToolCallID,
				Text:    text,
				IsError: data.Message.IsError,
				At:      event.Time,
			})
		case "compaction/summary":
			var data struct {
				Summary            []messageContentBlock `json:"summary"`
				ShadowedSeqs       []int64               `json:"shadowedSeqs"`
				ShadowedTokenCount int                   `json:"shadowedTokenCount"`
			}
			if err := json.Unmarshal(event.Data, &data); err != nil {
				continue
			}
			history = append(history, HistoryEvent{
				Kind:   HistoryCompaction,
				Text:   textOfDurableBlocks(data.Summary),
				Detail: fmt.Sprintf("shadowed %d nodes / %d tokens", len(data.ShadowedSeqs), data.ShadowedTokenCount),
				At:     event.Time,
			})
		case "compaction/end":
			var data struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(event.Data, &data); err == nil && strings.TrimSpace(data.Error) != "" {
				history = append(history, HistoryEvent{Kind: HistoryError, Text: "compaction failed: " + data.Error, IsError: true, At: event.Time})
			}
		}
	}
	return history
}
