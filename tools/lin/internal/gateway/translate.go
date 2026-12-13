package gateway

import (
	"encoding/json"
	"fmt"
	"strings"
)

// translator turns decoded Messages SSE events into the neutral stream
// vocabulary, mirroring packages/llm/llm-deepseek/src/translate.ts: block order
// is preserved, usage accumulates, thinking signatures are retained, and tool
// arguments must settle as one JSON object.
type translator struct {
	model   string
	blocks  map[int]*blockState
	order   []int
	usage   Usage
	started bool
	finish  *FinishReason
	stopped bool
}

type blockState struct {
	index     int
	block     ContentBlock
	signature strings.Builder
	arguments strings.Builder
	closed    bool
}

func newTranslator(model string) *translator {
	return &translator{model: model, blocks: make(map[int]*blockState)}
}

func (t *translator) handle(raw []byte, emit func(StreamChunk) error) error {
	var event map[string]json.RawMessage
	if err := json.Unmarshal(raw, &event); err != nil {
		return wrapError(CodeMalformedResponse, err, "gateway: SSE data is not a JSON object: %v", err)
	}
	eventType, err := stringField(event, "type")
	if err != nil {
		return newError(CodeMalformedResponse, "gateway: SSE data has no type")
	}
	switch eventType {
	case "message_start":
		if t.started {
			return newError(CodeMalformedResponse, "gateway: duplicate message_start")
		}
		message, err := objectField(event, "message")
		if err != nil {
			return err
		}
		if usageRaw, ok := message["usage"]; ok {
			if err := t.updateUsage(usageRaw); err != nil {
				return err
			}
		}
		t.started = true
		return nil
	case "content_block_start":
		if !t.started {
			return newError(CodeMalformedResponse, "gateway: event precedes message_start")
		}
		index, err := t.indexField(event)
		if err != nil {
			return err
		}
		if _, exists := t.blocks[index]; exists || t.finish != nil {
			return newError(CodeMalformedResponse, "gateway: block starts after settlement or repeats an index")
		}
		native, err := objectField(event, "content_block")
		if err != nil {
			return err
		}
		state, initial, err := t.startBlock(index, native)
		if err != nil {
			return err
		}
		t.blocks[index] = state
		t.order = append(t.order, index)
		if err := emit(StreamChunk{Type: "block-start", Index: index, BlockType: state.block.Type}); err != nil {
			return err
		}
		if initial != nil {
			if err := emit(*initial); err != nil {
				return err
			}
		}
		return nil
	case "content_block_delta", "content_block_stop":
		if !t.started {
			return newError(CodeMalformedResponse, "gateway: event precedes message_start")
		}
		index, err := t.indexField(event)
		if err != nil {
			return err
		}
		state, exists := t.blocks[index]
		if !exists || state.closed {
			return newError(CodeMalformedResponse, "gateway: delta/stop without an open block")
		}
		if eventType == "content_block_stop" {
			state.closed = true
			if state.block.Type == "tool_use" && state.arguments.Len() > 0 {
				state.block.Input = json.RawMessage(state.arguments.String())
			}
			block := state.block
			return emit(StreamChunk{Type: "block-end", Index: index, Block: &block})
		}
		delta, err := objectField(event, "delta")
		if err != nil {
			return err
		}
		chunk, err := t.delta(state, delta)
		if err != nil {
			return err
		}
		if chunk != nil {
			if err := emit(*chunk); err != nil {
				return err
			}
		}
		return nil
	case "message_delta":
		if !t.started {
			return newError(CodeMalformedResponse, "gateway: event precedes message_start")
		}
		delta, err := objectField(event, "delta")
		if err != nil {
			return err
		}
		if stopRaw, ok := delta["stop_reason"]; ok && !isJSONNull(stopRaw) {
			reason, err := t.stopReason(stopRaw)
			if err != nil {
				return err
			}
			t.finish = reason
		}
		if usageRaw, ok := event["usage"]; ok {
			if err := t.updateUsage(usageRaw); err != nil {
				return err
			}
		}
		return nil
	case "message_stop":
		if !t.started {
			return newError(CodeMalformedResponse, "gateway: event precedes message_start")
		}
		if t.stopped {
			return nil
		}
		if t.finish == nil {
			return newError(CodeMalformedResponse, "gateway: message_stop without a stop reason")
		}
		for _, state := range t.blocks {
			if !state.closed {
				return newError(CodeMalformedResponse, "gateway: message_stop with unsettled blocks")
			}
		}
		blocks := t.resultBlocks()
		if len(blocks) == 0 && t.finish.Kind == "stop" {
			return newError(CodeEmptyResponse, "gateway: DeepSeek Messages returned no content")
		}
		if t.finish.Kind != "max-tokens" {
			for _, state := range t.blocks {
				if state.block.Type != "tool_use" {
					continue
				}
				if err := validateToolArguments(state.block); err != nil {
					return err
				}
			}
		}
		t.usage.TotalTokens = intPointer(totalTokens(t.usage))
		t.stopped = true
		usage := t.usage
		finish := *t.finish
		if err := emit(StreamChunk{Type: "usage", Usage: &usage}); err != nil {
			return err
		}
		return emit(StreamChunk{Type: "finish", Finish: &finish})
	case "error":
		return t.providerError(event)
	default:
		// Anthropic permits additional event types; content-bearing events are
		// validated above, and unknown ones are ignored like the app does.
		return nil
	}
}

// providerError maps an inline SSE error event to a classified failure.
func (t *translator) providerError(event map[string]json.RawMessage) error {
	detail := "unknown provider error"
	if errorObject, err := objectField(event, "error"); err == nil {
		if messageRaw, ok := errorObject["message"]; ok {
			if message, err := decodeString(messageRaw); err == nil && message != "" {
				detail = message
			}
		}
	}
	return newError(CodeProviderError, "gateway: provider stream error: %s", detail)
}

func (t *translator) startBlock(index int, native map[string]json.RawMessage) (*blockState, *StreamChunk, error) {
	nativeType, err := stringField(native, "type")
	if err != nil {
		return nil, nil, newError(CodeMalformedResponse, "gateway: content block has no type")
	}
	state := &blockState{index: index}
	switch nativeType {
	case "text":
		text, err := stringField(native, "text")
		if err != nil {
			return nil, nil, newError(CodeMalformedResponse, "gateway: text block has no text")
		}
		state.block = ContentBlock{Type: "text", Text: text}
		if text != "" {
			// The first text arrived with the start; the caller receives it as a
			// delta, exactly like the app's translator.
			state.block.Text = ""
			return state, &StreamChunk{Type: "text-delta", Index: index, Text: text}, nil
		}
		return state, nil, nil
	case "thinking":
		text, err := stringField(native, "thinking")
		if err != nil {
			return nil, nil, newError(CodeMalformedResponse, "gateway: thinking block has no thinking text")
		}
		if signature, ok := native["signature"]; ok && !isJSONNull(signature) {
			value, err := decodeString(signature)
			if err != nil {
				return nil, nil, wrapError(CodeMalformedResponse, err, "gateway: invalid thinking signature")
			}
			state.signature.WriteString(value)
		}
		state.block = ContentBlock{Type: "thinking", Text: text}
		if text != "" {
			state.block.Text = ""
			return state, &StreamChunk{Type: "reasoning-delta", Index: index, Text: text}, nil
		}
		return state, nil, nil
	case "tool_use":
		id, err := stringField(native, "id")
		if err != nil || id == "" {
			return nil, nil, newError(CodeMalformedResponse, "gateway: tool_use block has no id")
		}
		name, err := stringField(native, "name")
		if err != nil || name == "" {
			return nil, nil, newError(CodeMalformedResponse, "gateway: tool_use block has no name")
		}
		inputJSON := json.RawMessage(`{}`)
		if inputRaw, ok := native["input"]; ok && !isJSONNull(inputRaw) {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(inputRaw, &fields); err == nil && len(fields) > 0 {
				inputJSON = append(json.RawMessage(nil), inputRaw...)
			}
		}
		state.block = ContentBlock{Type: "tool_use", ID: id, Name: name, Input: inputJSON}
		return state, &StreamChunk{Type: "tool-call-delta", Index: index, ID: id, Name: name}, nil
	default:
		return nil, nil, newError(CodeMalformedResponse, "gateway: does not support response block %q", nativeType)
	}
}

func (t *translator) delta(state *blockState, delta map[string]json.RawMessage) (*StreamChunk, error) {
	deltaType, err := stringField(delta, "type")
	if err != nil {
		return nil, wrapError(CodeMalformedResponse, err, "gateway: content delta has no type")
	}
	switch {
	case deltaType == "text_delta" && state.block.Type == "text":
		text, err := stringField(delta, "text")
		if err != nil {
			return nil, err
		}
		state.block.Text += text
		return &StreamChunk{Type: "text-delta", Index: state.index, Text: text}, nil
	case deltaType == "thinking_delta" && state.block.Type == "thinking":
		text, err := stringField(delta, "thinking")
		if err != nil {
			return nil, err
		}
		state.block.Text += text
		return &StreamChunk{Type: "reasoning-delta", Index: state.index, Text: text}, nil
	case deltaType == "signature_delta" && state.block.Type == "thinking":
		signature, err := stringField(delta, "signature")
		if err != nil {
			return nil, err
		}
		state.signature.WriteString(signature)
		return nil, nil
	case deltaType == "input_json_delta" && state.block.Type == "tool_use":
		partial, err := stringField(delta, "partial_json")
		if err != nil {
			return nil, err
		}
		state.arguments.WriteString(partial)
		return &StreamChunk{Type: "tool-call-delta", Index: state.index, ID: state.block.ID, ArgumentsDelta: partial}, nil
	default:
		return nil, newError(CodeMalformedResponse, "gateway: unsupported delta %q for %s block", deltaType, state.block.Type)
	}
}

func (t *translator) updateUsage(raw json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return wrapError(CodeMalformedResponse, err, "gateway: usage is not a JSON object")
	}
	update := func(wire string, destination *int) error {
		value, ok := fields[wire]
		if !ok || isJSONNull(value) {
			return nil
		}
		number, ok := decodeNonNegativeInt(value)
		if !ok {
			return newError(CodeMalformedResponse, "gateway: invalid %s", wire)
		}
		*destination = number
		return nil
	}
	for _, field := range []struct {
		wire  string
		local *int
	}{
		{"input_tokens", &t.usage.InputTokens},
		{"output_tokens", &t.usage.OutputTokens},
	} {
		if err := update(field.wire, field.local); err != nil {
			return err
		}
	}
	cacheRead := 0
	if t.usage.CacheReadTokens != nil {
		cacheRead = *t.usage.CacheReadTokens
	}
	if err := update("cache_read_input_tokens", &cacheRead); err != nil {
		return err
	}
	if _, ok := fields["cache_read_input_tokens"]; ok {
		t.usage.CacheReadTokens = &cacheRead
	}
	cacheWrite := 0
	if t.usage.CacheWriteTokens != nil {
		cacheWrite = *t.usage.CacheWriteTokens
	}
	if err := update("cache_creation_input_tokens", &cacheWrite); err != nil {
		return err
	}
	if _, ok := fields["cache_creation_input_tokens"]; ok {
		t.usage.CacheWriteTokens = &cacheWrite
	}
	return nil
}

func (t *translator) stopReason(raw json.RawMessage) (*FinishReason, error) {
	reason, err := decodeString(raw)
	if err != nil {
		return nil, wrapError(CodeMalformedResponse, err, "gateway: invalid stop_reason")
	}
	switch reason {
	case "end_turn", "stop_sequence":
		return &FinishReason{Kind: "stop"}, nil
	case "tool_use":
		return &FinishReason{Kind: "tool-calls"}, nil
	case "max_tokens":
		return &FinishReason{Kind: "max-tokens"}, nil
	case "refusal":
		return nil, newError(CodeContentRefused, "gateway: DeepSeek refused to answer under its content safety review")
	default:
		return nil, newError(CodeMalformedResponse, "gateway: unsupported stop reason %q", reason)
	}
}

func (t *translator) indexField(event map[string]json.RawMessage) (int, error) {
	raw, ok := event["index"]
	if !ok {
		return 0, newError(CodeMalformedResponse, "gateway: block event has no index")
	}
	index, ok := decodeNonNegativeInt(raw)
	if !ok {
		return 0, newError(CodeMalformedResponse, "gateway: invalid block index")
	}
	return index, nil
}

// resultBlocks returns the settled blocks in wire order, with thinking
// signatures folded back in.
func (t *translator) resultBlocks() []ContentBlock {
	blocks := make([]ContentBlock, 0, len(t.order))
	for _, index := range t.order {
		state := t.blocks[index]
		block := state.block
		if block.Type == "thinking" {
			block.Signature = state.signature.String()
		}
		blocks = append(blocks, block)
	}
	return blocks
}

// result builds the settled Result, including the app-shaped replay envelope.
func (t *translator) result() *Result {
	blocks := t.resultBlocks()
	meta := make([]map[string]any, len(blocks))
	for index, block := range blocks {
		switch block.Type {
		case "text":
			meta[index] = map[string]any{"type": "text"}
		case "thinking":
			entry := map[string]any{"type": "reasoning"}
			if block.Signature != "" {
				entry["signature"] = block.Signature
			}
			meta[index] = entry
		case "tool_use":
			meta[index] = map[string]any{"type": "tool-call"}
		}
	}
	finish := FinishReason{Kind: "stop"}
	if t.finish != nil {
		finish = *t.finish
	}
	usage := t.usage
	return &Result{
		Blocks: blocks,
		Usage:  usage,
		Finish: finish,
		ReplayState: map[string]any{
			"response": map[string]any{
				"kind":    "deepseek-messages",
				"version": 1,
				"model":   t.model,
			},
			"blocks": meta,
		},
	}
}

// validateToolArguments rejects completed model-generated arguments that are
// not one JSON object, like the app's checkToolArguments.
func validateToolArguments(block ContentBlock) error {
	raw := block.Input
	if len(raw) == 0 {
		return newError(CodeInvalidToolArguments, "gateway: tool call %q has no arguments", block.Name)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return wrapError(CodeInvalidToolArguments, err, "gateway: tool call %q: %v", block.Name, err)
	}
	if _, ok := value.(map[string]any); !ok {
		return newError(CodeInvalidToolArguments, "gateway: tool call %q: arguments must be a JSON object", block.Name)
	}
	return nil
}

func totalTokens(usage Usage) int {
	total := usage.InputTokens + usage.OutputTokens
	if usage.CacheReadTokens != nil {
		total += *usage.CacheReadTokens
	}
	if usage.CacheWriteTokens != nil {
		total += *usage.CacheWriteTokens
	}
	return total
}

func intPointer(value int) *int { return &value }

func stringField(object map[string]json.RawMessage, name string) (string, error) {
	raw, ok := object[name]
	if !ok {
		return "", fmt.Errorf("gateway: missing %q", name)
	}
	return decodeString(raw)
}

func decodeString(raw json.RawMessage) (string, error) {
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("gateway: expected a string: %v", err)
	}
	return value, nil
}

func objectField(object map[string]json.RawMessage, name string) (map[string]json.RawMessage, error) {
	raw, ok := object[name]
	if !ok {
		return nil, newError(CodeMalformedResponse, "gateway: event has no %q", name)
	}
	var value map[string]json.RawMessage
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return nil, wrapError(CodeMalformedResponse, err, "gateway: %q is not a JSON object", name)
	}
	return value, nil
}

func decodeNonNegativeInt(raw json.RawMessage) (int, bool) {
	var number int
	if err := json.Unmarshal(raw, &number); err != nil || number < 0 {
		return 0, false
	}
	return number, true
}

func isJSONNull(raw json.RawMessage) bool {
	return string(raw) == "null"
}
