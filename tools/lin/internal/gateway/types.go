// Package gateway is the minimal DeepSeek model gateway: it speaks the
// Anthropic-compatible Messages wire used by the line (POST <base>/v1/messages,
// SSE streaming, thinking/text/tool_use blocks, cache-aware usage) and exposes
// a small provider-neutral stream of content blocks and token accounting.
//
// It is a clean-room port of the contract implemented by the app's
// packages/llm/llm-deepseek adapter (serialize.ts, sse.ts, translate.ts); it is
// not a wrapper around DSH, Node, or any DSH package.
package gateway

import (
	"encoding/json"
	"fmt"
)

// AuthHeader selects how the API key is sent. The app's API-key default is
// `authorization: Bearer <key>`; `x-api-key` carries the bare key.
const (
	AuthBearer = "authorization"
	AuthAPIKey = "x-api-key"
)

// Effort values the Messages wire accepts.
const (
	EffortOff  = "off"
	EffortLow  = "low"
	EffortHigh = "high"
	EffortMax  = "max"
)

// ContentBlock is one wire content block. Type is one of "text", "thinking",
// "tool_use", "tool_result"; MarshalJSON projects the Messages field names.
type ContentBlock struct {
	Type string
	// Text is the text of a "text" block or the thinking text of a "thinking"
	// block.
	Text string
	// Signature replays native thinking metadata.
	Signature string
	// ID and Name identify a tool call.
	ID   string
	Name string
	// Input is the tool call arguments as a JSON object.
	Input json.RawMessage
	// ToolUseID pairs a tool result with its call.
	ToolUseID string
	// Content is the model-facing content of a tool result.
	Content []ContentBlock
	// IsError marks a failed tool result.
	IsError bool
}

// MarshalJSON renders the Messages wire representation of one block.
func (block ContentBlock) MarshalJSON() ([]byte, error) {
	switch block.Type {
	case "text":
		return json.Marshal(struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}{Type: "text", Text: block.Text})
	case "thinking":
		return json.Marshal(struct {
			Type      string `json:"type"`
			Thinking  string `json:"thinking"`
			Signature string `json:"signature,omitempty"`
		}{Type: "thinking", Thinking: block.Text, Signature: block.Signature})
	case "tool_use":
		input := block.Input
		if len(input) == 0 {
			input = json.RawMessage(`{}`)
		}
		return json.Marshal(struct {
			Type  string          `json:"type"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}{Type: "tool_use", ID: block.ID, Name: block.Name, Input: input})
	case "tool_result":
		content := block.Content
		if content == nil {
			content = []ContentBlock{}
		}
		return json.Marshal(struct {
			Type      string         `json:"type"`
			ToolUseID string         `json:"tool_use_id"`
			Content   []ContentBlock `json:"content"`
			IsError   bool           `json:"is_error,omitempty"`
		}{Type: "tool_result", ToolUseID: block.ToolUseID, Content: content, IsError: block.IsError})
	default:
		return nil, fmt.Errorf("gateway: unsupported content block type %q", block.Type)
	}
}

// Message is one role-tagged Messages history entry.
type Message struct {
	Role    string         `json:"role"`
	Content []ContentBlock `json:"content"`
}

// ToolSchema is one tool declaration as sent to the model. The Messages wire
// spells the JSON Schema field `input_schema`; the journal request header
// spells it `parameters` (the app's ToolSchema), so the wire projection is done
// where the request body is built.
type ToolSchema struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// Usage is provider token accounting for one model call. Counts are disjoint:
// inputTokens is uncached input only, cached input travels in the cache fields.
type Usage struct {
	InputTokens      int  `json:"inputTokens"`
	OutputTokens     int  `json:"outputTokens"`
	TotalTokens      *int `json:"totalTokens,omitempty"`
	CacheReadTokens  *int `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens *int `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens  *int `json:"reasoningTokens,omitempty"`
}

// FinishReason is why a stream ended.
type FinishReason struct {
	Kind string `json:"kind"` // stop | tool-calls | max-tokens
}

// Request is one Messages call.
type Request struct {
	Model     string
	System    string
	Messages  []Message
	Tools     []ToolSchema
	MaxTokens int
	Effort    string
	// CacheControl requests explicit client-side prompt-cache breakpoints
	// (cache_control: ephemeral on the system block and the last tool). The
	// app's adapter does not send them and relies on the endpoint's automatic
	// prefix cache, so this is off by default.
	CacheControl bool
}

// StreamChunk is one provider stream event in the app's neutral stream
// vocabulary. Type is one of "block-start", "block-end", "text-delta",
// "reasoning-delta", "tool-call-delta", "usage", "finish".
type StreamChunk struct {
	Type           string
	Index          int
	BlockType      string
	Block          *ContentBlock
	Text           string
	ID             string
	Name           string
	ArgumentsDelta string
	Usage          *Usage
	Finish         *FinishReason
}

// Result is the settled outcome of one streamed call.
type Result struct {
	Blocks []ContentBlock
	Usage  Usage
	Finish FinishReason
	// ReplayState is the app-shaped native replay envelope
	// ({response:{kind:"deepseek-messages",version:1,model},blocks:[...]}) that
	// preserves thinking signatures across turns.
	ReplayState map[string]any
}

// Error codes carried by gateway failures.
const (
	CodeMissingCredential    = "MISSING_CREDENTIAL"
	CodeInvalidRequest       = "INVALID_REQUEST"
	CodeHTTPError            = "HTTP_ERROR"
	CodeMalformedResponse    = "MALFORMED_RESPONSE"
	CodeStreamClosed         = "STREAM_CLOSED"
	CodeEmptyResponse        = "EMPTY_RESPONSE"
	CodeInvalidToolArguments = "INVALID_TOOL_ARGUMENTS"
	CodeContentRefused       = "CONTENT_REFUSED"
	CodeProviderError        = "PROVIDER_ERROR"
	CodeAborted              = "ABORTED"
	CodeTransport            = "TRANSPORT"
	// CodeContextPreflight is a harness-side failure: the local route refused to
	// send a request that its own context window cannot hold. It is classified
	// like a runtime failure and never reaches the provider.
	CodeContextPreflight = "CONTEXT_PREFLIGHT"
)

// Error is a classified gateway failure.
type Error struct {
	Code    string
	Message string
	Cause   error
}

func (err *Error) Error() string { return err.Message }

// Unwrap exposes the underlying transport or provider error.
func (err *Error) Unwrap() error { return err.Cause }

func newError(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func wrapError(code string, cause error, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Cause: cause}
}

// IsCode reports whether err is a gateway error with the given code.
func IsCode(err error, code string) bool {
	for err != nil {
		if gatewayError, ok := err.(*Error); ok {
			return gatewayError.Code == code
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}

// ErrorCode returns err's gateway code, or "" when err is not a gateway error.
func ErrorCode(err error) string {
	for err != nil {
		if gatewayError, ok := err.(*Error); ok {
			return gatewayError.Code
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return ""
		}
		err = unwrapper.Unwrap()
	}
	return ""
}
