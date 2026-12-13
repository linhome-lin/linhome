package chat

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/linhome/lin/internal/gateway"
)

// The structs in this file are the durable row payload shapes this harness
// writes for the model-visible surface. They follow the app's v4 shapes (the
// headless-profile session fixture): user/assistant/tool-result messages carry
// surfaceOp "append", assistant messages carry usage, the compact raw stream,
// and an app-shaped replay envelope for thinking signatures.

type systemEventData struct {
	Turn    int           `json:"turn"`
	Step    int           `json:"step"`
	Message systemMessage `json:"message"`
}

type systemMessage struct {
	Role    string                `json:"role"`
	Content []messageContentBlock `json:"content"`
	Source  systemMessageSource   `json:"source"`
	ID      string                `json:"id"`
}

type systemMessageSource struct {
	Kind     string           `json:"kind"`
	Sections []map[string]any `json:"sections"`
}

type turnStartData struct {
	Turn int `json:"turn"`
}

type stepData struct {
	Turn int `json:"turn"`
	Step int `json:"step"`
}

type turnEndData struct {
	Turn   int `json:"turn"`
	Reason any `json:"reason"`
}

type toolCallData struct {
	Turn      int    `json:"turn"`
	Step      int    `json:"step"`
	CallID    string `json:"callId"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type requestHeaderData struct {
	Header headerEpoch `json:"header"`
	Reason string      `json:"reason"`
}

type headerEpoch struct {
	Config requestConfig `json:"config"`
	Tools  []headerTool  `json:"tools,omitempty"`
}

type requestConfig struct {
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoningEffort"`
	MaxTokens       int    `json:"maxTokens"`
	ContextWindow   int    `json:"contextWindow"`
}

type headerTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type requestContextData struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// journalStreamRecord is one raw compact assistant-stream record: a timed
// chunk. It is deliberately a plain chunk record rather than the app's packed
// run form, which is an efficiency detail of its accumulator.
type journalStreamRecord struct {
	Type  string         `json:"type"`
	Time  int64          `json:"time"`
	Chunk map[string]any `json:"chunk"`
}

// buildStreamRecords projects the neutral stream chunks into durable records.
func buildStreamRecords(chunks []gateway.StreamChunk, times []int64) []any {
	records := make([]any, 0, len(chunks))
	for index, chunk := range chunks {
		var emitted map[string]any
		switch chunk.Type {
		case "block-start":
			emitted = map[string]any{"type": "block-start", "index": chunk.Index, "blockType": journalBlockType(chunk.BlockType)}
		case "block-end":
			if chunk.Block == nil {
				continue
			}
			emitted = map[string]any{"type": "block-end", "index": chunk.Index, "block": journalBlock(*chunk.Block)}
		case "text-delta":
			emitted = map[string]any{"type": "text-delta", "index": chunk.Index, "text": chunk.Text}
		case "reasoning-delta":
			emitted = map[string]any{"type": "reasoning-delta", "index": chunk.Index, "text": chunk.Text}
		case "tool-call-delta":
			emitted = map[string]any{"type": "tool-call-delta", "index": chunk.Index, "id": chunk.ID, "argumentsDelta": chunk.ArgumentsDelta}
			if chunk.Name != "" {
				emitted["name"] = chunk.Name
			}
		case "usage":
			if chunk.Usage == nil {
				continue
			}
			emitted = map[string]any{"type": "usage", "usage": chunk.Usage}
		case "finish":
			if chunk.Finish == nil {
				continue
			}
			emitted = map[string]any{"type": "finish", "reason": chunk.Finish}
		default:
			continue
		}
		at := int64(0)
		if index < len(times) {
			at = times[index]
		}
		records = append(records, journalStreamRecord{Type: "chunk", Time: at, Chunk: emitted})
	}
	return records
}

func journalBlockType(blockType string) string {
	switch blockType {
	case "thinking":
		return "reasoning"
	case "tool_use":
		return "tool-call"
	default:
		return blockType
	}
}

func journalBlock(block gateway.ContentBlock) map[string]any {
	switch block.Type {
	case "text":
		return map[string]any{"type": "text", "text": block.Text}
	case "thinking":
		return map[string]any{"type": "reasoning", "text": block.Text}
	case "tool_use":
		return map[string]any{"type": "tool-call", "id": block.ID, "name": block.Name, "arguments": string(block.Input)}
	default:
		return map[string]any{"type": block.Type}
	}
}

// assistantContent projects gateway blocks onto durable assistant content.
func assistantContent(blocks []gateway.ContentBlock) []messageContentBlock {
	content := make([]messageContentBlock, 0, len(blocks))
	for _, block := range blocks {
		switch block.Type {
		case "text":
			content = append(content, messageContentBlock{Type: "text", Text: block.Text})
		case "thinking":
			content = append(content, messageContentBlock{Type: "reasoning", Text: block.Text})
		case "tool_use":
			arguments := string(block.Input)
			if arguments == "" {
				arguments = "{}"
			}
			content = append(content, messageContentBlock{Type: "tool-call", ID: block.ID, Name: block.Name, Arguments: arguments})
		}
	}
	return content
}

// modelMessageID builds a deterministic durable message identity.
func modelMessageID(sessionID string, sequence int64) string {
	return fmt.Sprintf("%s-msg-%d", sessionID, sequence)
}

// relativeMillis is a helper for tested stream timing.
func relativeMillis(start time.Time) int64 {
	return time.Since(start).Milliseconds()
}

// rawJSONObject parses a tool argument JSON string for headless projection.
func rawJSONObject(raw json.RawMessage) any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return string(raw)
	}
	return value
}
