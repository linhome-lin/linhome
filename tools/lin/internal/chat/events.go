package chat

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/linhome/lin/internal/gateway"
)

// The structs in this file are the durable row payload shapes this harness
// writes for the model-visible surface and for the UI-facing session state. They
// follow the app's v4 shapes (the headless-profile session fixture and real DSH
// journals): user/assistant/tool-result messages carry surfaceOp "append",
// assistant messages carry usage, the compact raw stream (packed runs, not one
// raw chunk per delta), and an app-shaped replay envelope for thinking
// signatures. The state rows (`model/selection`, `permission/preset`,
// `sandbox/mode`, `approval/policy`, `session/title`) follow their declaring
// packages exactly; see docs/M3-UI-RESUME.md.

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

// headerEpoch is the logged request state outside derived history. The shape is
// `EpochHeader` from packages/core/session/src/types.ts: the call config, the
// effective adapter defaults when a value was materialized rather than proposed,
// and the assembled tool schemas. `lin` proposes every config scalar itself, so
// it omits `adapterDefaults`; it never writes `header.system` (the system prompt
// is a system/message event).
type headerEpoch struct {
	Config requestConfig `json:"config"`
	Tools  []headerTool  `json:"tools,omitempty"`
}

// requestConfig projects gateway.Config onto the durable LlmCallConfig. The
// context window is route metadata, not call config: it belongs to
// `request/context` (M2 wrote it here, which the reader tolerated but native
// journals do not do).
type requestConfig struct {
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	MaxTokens       int    `json:"maxTokens,omitempty"`
}

type headerTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// requestContextData is the durable RequestContext row (`request/context`):
// registration-bound route metadata, logged when the route, capacity, or system
// prompt update mode changes.
type requestContextData struct {
	Provider           string `json:"provider"`
	Model              string `json:"model"`
	ContextWindow      int    `json:"contextWindow,omitempty"`
	SystemPromptUpdate string `json:"systemPromptUpdate,omitempty"`
}

// modelSelectionData is one `model/selection` row: the durable model choice
// folded by the app's `modelSelection` projection (packages/core/agent
// model-selection.ts). The last row is the pending selection; a matching
// request/header retires it as last-used.
type modelSelectionData struct {
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
}

// permissionPresetData is one `permission/preset` row: the selected permission
// preset name. The shipped web bundle configures read-only, workspace-write, and
// danger-full-access, each bundling a sandbox mode and an approval policy.
type permissionPresetData struct {
	Preset string `json:"preset"`
}

// sandboxModeData is one `sandbox/mode` row (packages/sandbox/sandbox-policy
// session-mode.ts). Values are read-only | workspace-write | danger-full-access;
// an absent `source` means a runtime switch, `delegation` a seeded child.
type sandboxModeData struct {
	Mode string `json:"mode"`
}

// approvalPolicyData is one `approval/policy` row (packages/interaction/
// user-approval index.ts). Values are ask | never.
type approvalPolicyData struct {
	Policy string `json:"policy"`
}

// sessionTitleSource is the durable title ownership record (session-title
// types.ts): fallback, provider, or an explicit user rename.
type sessionTitleSource struct {
	Kind string `json:"kind"`
}

// sessionTitleData is one `session/title` row: a latest-wins full title plus
// the exact earlier human user/message seqs used to derive it (empty for an
// explicit user rename, which the v4 relationships validator enforces).
type sessionTitleData struct {
	Title       string             `json:"title"`
	MessageSeqs []int64            `json:"messageSeqs"`
	Source      sessionTitleSource `json:"source"`
}

// journalTextStreamRun is the app's packed `text-chunks`/`reasoning-chunks`
// record: one run of same-block deltas with the original inter-delta gaps.
type journalTextStreamRun struct {
	Type  string   `json:"type"`
	Time0 int64    `json:"time0"`
	Index int      `json:"index"`
	DT    []int64  `json:"dt"`
	Texts []string `json:"texts"`

	lastTime int64
}

// journalToolCallStreamRun is the app's packed `tool-call-chunks` record: one
// run of argument deltas for the same call id/index/name presence.
type journalToolCallStreamRun struct {
	Type  string   `json:"type"`
	Time0 int64    `json:"time0"`
	Index int      `json:"index"`
	DT    []int64  `json:"dt"`
	ID    string   `json:"id"`
	Name  string   `json:"name,omitempty"`
	Args  []string `json:"args"`

	lastTime int64
}

// journalStreamChunk is one raw `chunk` record: a non-delta stream event
// (block-start, block-end, usage, finish), preserved exactly.
type journalStreamChunk struct {
	Type  string         `json:"type"`
	Time  int64          `json:"time"`
	Chunk map[string]any `json:"chunk"`
}

// buildStreamRecords projects the neutral stream chunks into the app's compact
// durable record form (packages/llm/llm/src/assistant-stream.ts
// `AssistantStreamAccumulator`): consecutive same-block text/reasoning deltas
// pack into one run with their gaps, consecutive same-call tool deltas pack into
// one tool-call run, and every non-delta chunk stays a raw `chunk` record. M2
// wrote one raw chunk record per delta; the app's readers accept both, but the
// web transcript replays the packed form, so parity matters.
func buildStreamRecords(chunks []gateway.StreamChunk, times []int64) []any {
	records := make([]any, 0, len(chunks))
	for index, chunk := range chunks {
		at := int64(0)
		if index < len(times) {
			at = times[index]
		}
		switch chunk.Type {
		case "text-delta":
			records = appendTextDelta(records, "text-chunks", chunk, at)
		case "reasoning-delta":
			records = appendTextDelta(records, "reasoning-chunks", chunk, at)
		case "tool-call-delta":
			records = appendToolCallDelta(records, chunk, at)
		case "block-start":
			records = append(records, journalStreamChunk{
				Type: "chunk", Time: at,
				Chunk: map[string]any{"type": "block-start", "index": chunk.Index, "blockType": journalBlockType(chunk.BlockType)},
			})
		case "block-end":
			if chunk.Block == nil {
				continue
			}
			records = append(records, journalStreamChunk{
				Type: "chunk", Time: at,
				Chunk: map[string]any{"type": "block-end", "index": chunk.Index, "block": journalBlock(*chunk.Block)},
			})
		case "usage":
			if chunk.Usage == nil {
				continue
			}
			records = append(records, journalStreamChunk{
				Type: "chunk", Time: at,
				Chunk: map[string]any{"type": "usage", "usage": chunk.Usage},
			})
		case "finish":
			if chunk.Finish == nil {
				continue
			}
			records = append(records, journalStreamChunk{
				Type: "chunk", Time: at,
				Chunk: map[string]any{"type": "finish", "reason": chunk.Finish},
			})
		}
	}
	return records
}

// appendTextDelta extends the trailing run when it is the same record kind and
// block index with a representable gap, as the app's accumulator does.
func appendTextDelta(records []any, kind string, chunk gateway.StreamChunk, at int64) []any {
	if previous, ok := lastRecord(records).(*journalTextStreamRun); ok && previous.Type == kind && previous.Index == chunk.Index {
		if gap, safe := streamGap(previous.lastTime, at); safe {
			previous.DT = append(previous.DT, gap)
			previous.Texts = append(previous.Texts, chunk.Text)
			previous.lastTime = at
			return records
		}
	}
	return append(records, &journalTextStreamRun{
		Type: kind, Time0: at, Index: chunk.Index, DT: []int64{}, Texts: []string{chunk.Text}, lastTime: at,
	})
}

// appendToolCallDelta extends the trailing tool-call run only while the id,
// index, and name presence all match, exactly like the app's accumulator. The
// neutral chunk cannot distinguish an omitted name from an empty one, so an
// empty name is treated as omitted.
func appendToolCallDelta(records []any, chunk gateway.StreamChunk, at int64) []any {
	// The app's accumulator keeps a delta without an id as a raw chunk: a run
	// record's identity is the call id.
	if chunk.ID == "" {
		emitted := map[string]any{"type": "tool-call-delta", "index": chunk.Index, "id": chunk.ID, "argumentsDelta": chunk.ArgumentsDelta}
		if chunk.Name != "" {
			emitted["name"] = chunk.Name
		}
		return append(records, journalStreamChunk{Type: "chunk", Time: at, Chunk: emitted})
	}
	hasName := chunk.Name != ""
	if previous, ok := lastRecord(records).(*journalToolCallStreamRun); ok && previous.ID == chunk.ID && previous.Index == chunk.Index {
		if (previous.Name != "") == hasName && previous.Name == chunk.Name {
			if gap, safe := streamGap(previous.lastTime, at); safe {
				previous.DT = append(previous.DT, gap)
				previous.Args = append(previous.Args, chunk.ArgumentsDelta)
				previous.lastTime = at
				return records
			}
		}
	}
	run := &journalToolCallStreamRun{
		Type: "tool-call-chunks", Time0: at, Index: chunk.Index, DT: []int64{}, ID: chunk.ID,
		Args: []string{chunk.ArgumentsDelta}, lastTime: at,
	}
	if hasName {
		run.Name = chunk.Name
	}
	return append(records, run)
}

// lastRecord returns the trailing record, or nil.
func lastRecord(records []any) any {
	if len(records) == 0 {
		return nil
	}
	return records[len(records)-1]
}

// streamGap mirrors the app's `safeGap`: the next timestamp minus the previous
// one must be an exactly representable gap.
func streamGap(previous, next int64) (int64, bool) {
	gap := next - previous
	if (next >= previous && gap < 0) || (next < previous && gap >= 0) {
		return 0, false
	}
	return gap, true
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
