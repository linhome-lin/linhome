package chat

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/linhome/lin/internal/gateway"
)

// userEventData is a durable user/message payload.
type userEventData struct {
	Role    string                `json:"role"`
	Content []messageContentBlock `json:"content"`
	Source  messageSource         `json:"source"`
	ID      string                `json:"id"`
}

// messageSource is the durable message source metadata. The v4 reader requires
// a tool-role message's source to carry the callId of its tool/call row
// (session-format-v3-to-v4 `assertV4ToolResultMessage`: source.callId must
// equal message.toolCallId), so CallID participates in the wire shape.
type messageSource struct {
	Kind        string `json:"kind"`
	Provider    string `json:"provider,omitempty"`
	Model       string `json:"model,omitempty"`
	Form        string `json:"form,omitempty"`
	CallID      string `json:"callId,omitempty"`
	ReplayState any    `json:"replayState,omitempty"`
	// CompactionID correlates a compaction checkpoint user message with its
	// compaction/start..compaction/end bracket (the app's
	// `compact-checkpoint` message source).
	CompactionID string `json:"compactionId,omitempty"`
	// SourceCommandID names the manual command that started the compaction,
	// when one did.
	SourceCommandID string `json:"sourceCommandId,omitempty"`
}

// messageContentBlock is one durable model-visible content block.
type messageContentBlock struct {
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

// assistantEventData is a durable assistant/message payload.
type assistantEventData struct {
	Turn    int                     `json:"turn"`
	Step    int                     `json:"step"`
	Message journalAssistantMessage `json:"message"`
	Usage   *gateway.Usage          `json:"usage,omitempty"`
	Stream  []any                   `json:"stream,omitempty"`
}

// journalAssistantMessage is the durable assistant message shape.
type journalAssistantMessage struct {
	Role    string                `json:"role"`
	Content []messageContentBlock `json:"content"`
	Source  messageSource         `json:"source"`
	ID      string                `json:"id"`
}

// toolResultEventData is a durable tool/result payload.
type toolResultEventData struct {
	Turn    int `json:"turn"`
	Step    int `json:"step"`
	Message struct {
		Role       string                `json:"role"`
		Source     messageSource         `json:"source"`
		ToolCallID string                `json:"toolCallId"`
		Content    []messageContentBlock `json:"content"`
		IsError    bool                  `json:"isError"`
		ID         string                `json:"id"`
	} `json:"message"`
	Error *struct {
		Name string `json:"name"`
		Code string `json:"code"`
	} `json:"error,omitempty"`
}

// deriveUserMessage derives the model-visible message of a durable user/message
// payload. Only text blocks reach the wire.
func deriveUserMessage(data userEventData) (gateway.Message, error) {
	message := gateway.Message{Role: "user"}
	for _, block := range data.Content {
		if block.Type == "text" {
			message.Content = append(message.Content, gateway.ContentBlock{Type: "text", Text: block.Text})
		}
	}
	if len(message.Content) == 0 {
		return gateway.Message{}, fmt.Errorf("resume: user/message row has no text content")
	}
	return message, nil
}

// textOfDurableBlocks concatenates the text blocks of a durable message content
// array, as the title fallback and surface projectors do.
func textOfDurableBlocks(blocks []messageContentBlock) string {
	var builder strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			builder.WriteString(block.Text)
		}
	}
	return builder.String()
}

// deriveAssistantMessage derives the model-visible assistant message from one
// durable assistant/message payload.
func deriveAssistantMessage(data assistantEventData) (gateway.Message, error) {
	signatures := replaySignatures(data.Message.Source.ReplayState)
	message := gateway.Message{Role: "assistant"}
	for index, block := range data.Message.Content {
		switch block.Type {
		case "text":
			message.Content = append(message.Content, gateway.ContentBlock{Type: "text", Text: block.Text})
		case "reasoning":
			signature := ""
			if index < len(signatures) {
				signature = signatures[index]
			}
			message.Content = append(message.Content, gateway.ContentBlock{Type: "thinking", Text: block.Text, Signature: signature})
		case "tool-call":
			input := json.RawMessage(`{}`)
			if strings.TrimSpace(block.Arguments) != "" {
				input = json.RawMessage(block.Arguments)
			}
			message.Content = append(message.Content, gateway.ContentBlock{
				Type: "tool_use", ID: block.ID, Name: block.Name, Input: input,
			})
		}
	}
	return message, nil
}

// replaySignatures extracts the index-aligned thinking signatures from the
// app-shaped replay envelope.
func replaySignatures(replayState any) []string {
	envelope, ok := replayState.(map[string]any)
	if !ok {
		return nil
	}
	blocks, ok := envelope["blocks"].([]any)
	if !ok {
		return nil
	}
	signatures := make([]string, len(blocks))
	for index, raw := range blocks {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if signature, ok := entry["signature"].(string); ok {
			signatures[index] = signature
		}
	}
	return signatures
}

// deriveToolResultMessage derives the wire message of one durable tool/result
// payload: a user-role message holding the tool_result block.
func deriveToolResultMessage(data toolResultEventData) (gateway.Message, error) {
	var text strings.Builder
	for _, block := range data.Message.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	result := gateway.ContentBlock{
		Type:      "tool_result",
		ToolUseID: data.Message.ToolCallID,
		Content:   []gateway.ContentBlock{{Type: "text", Text: text.String()}},
		IsError:   data.Message.IsError,
	}
	return gateway.Message{Role: "user", Content: []gateway.ContentBlock{result}}, nil
}

// mergeWireMessages coalesces consecutive same-role messages, which the
// Messages wire represents as one turn, and puts tool results before other
// user content like the app's serializer.
func mergeWireMessages(messages []gateway.Message) []gateway.Message {
	merged := make([]gateway.Message, 0, len(messages))
	for _, message := range messages {
		if len(message.Content) == 0 {
			continue
		}
		if len(merged) > 0 && merged[len(merged)-1].Role == message.Role {
			merged[len(merged)-1].Content = append(merged[len(merged)-1].Content, message.Content...)
			continue
		}
		merged = append(merged, gateway.Message{Role: message.Role, Content: append([]gateway.ContentBlock(nil), message.Content...)})
	}
	for index := range merged {
		if merged[index].Role != "user" {
			continue
		}
		var results, others []gateway.ContentBlock
		for _, block := range merged[index].Content {
			if block.Type == "tool_result" {
				results = append(results, block)
			} else {
				others = append(others, block)
			}
		}
		if len(results) > 0 {
			merged[index].Content = append(results, others...)
		}
	}
	return merged
}
