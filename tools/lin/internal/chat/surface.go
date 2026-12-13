package chat

import (
	"encoding/json"
	"fmt"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
)

// The surface fold reconstructs the model-visible conversation from the durable
// log. It is a port of the app's surface contract
// (packages/core/session-store/src/surface.ts): message-producing events join an
// ordered surface, `surfaceOp: "append"` adds a node at the tail, and a
// replacement operation (`surfaceOp: {op:"replace", startSeq, endSeq}`) splices
// one node over the positional range it shadows. Compaction lands exactly such a
// replacement, so resume must fold it to see the compacted surface; the original
// rows stay in the log and remain the authoritative record.

// surfaceNode is one entry of the current model-visible surface.
type surfaceNode struct {
	// Seq is the durable event sequence of the node.
	Seq int64
	// Kind is the event type that produced the node.
	Kind string
	// Message is the derived model message; zero for a system node (the prompt
	// travels in the request's system field) and for rows this harness cannot
	// derive.
	Message gateway.Message
	// Tokens is the DSH fixed-heuristic price of the node.
	Tokens int
	// BalanceDelta changes the in-progress tool-call count across this node.
	BalanceDelta int
}

// compactionEntry is the durable state of an open (unmatched) compaction bracket.
type compactionEntry struct {
	ID         string
	Turn       *int
	StartSeq   int64
	Summarized bool
	SummarySeq int64
	// ReplacementSeq is the seq of the checkpoint `user/message` that landed the
	// surface replacement, or -1 before one exists.
	ReplacementSeq int64
}

// sessionState is the reconstructed conversation state of a resumed journal.
type sessionState struct {
	nextTurn   int
	systemSent bool
	messages   []gateway.Message
	openTurn   bool
	openStep   int
	lastTurn   int
	// hasTitle reports that the log already carries a session/title row; the
	// first turn then appends none.
	hasTitle bool
	// firstHumanSeq is the seq of the first human-authored user/message row
	// (source.kind "user"), or -1 before one exists. A fallback title must cite it.
	firstHumanSeq int64
	// firstHumanText is the text of that first human row, used for the title fallback.
	firstHumanText string
	// surface is the current model-visible surface in order.
	surface []surfaceNode
	// openCompaction is the latest unmatched compaction/start bracket, if any.
	openCompaction *compactionEntry
	// lastUsage is the token accounting of the last settled assistant model call.
	lastUsage *gateway.Usage
	// lastRequest is the latest logged request header.
	lastRequest *requestHeaderData
	// lastRequestContext is the latest logged route metadata.
	lastRequestContext *requestContextData
	// compactionCount is the number of compaction brackets that reached a
	// successful close, so `lin compact` can report history and tests can assert
	// a resume did not duplicate a transaction.
	compactionCount int
	// hasCheckpoint reports that the current surface carries a compaction
	// checkpoint node; a context preflight must never trim it (it holds the only
	// surviving task state after a compaction).
	hasCheckpoint bool
}

// replayEvents reconstructs the model-visible history and lifecycle counters
// from the durable rows. It understands the shapes this harness writes; an
// unrecognized row is skipped (forward compatibility), but a malformed known
// row fails loudly rather than silently truncating history. Replacement
// operations are folded, so a compacted session resumes from its compacted
// surface while the shadowed rows stay in the log.
func replayEvents(events []journal.RawEvent) (*sessionState, error) {
	state := &sessionState{nextTurn: 1, firstHumanSeq: -1}
	for _, event := range events {
		switch event.Type {
		case "turn/start":
			var data turnStartData
			if err := json.Unmarshal(event.Data, &data); err != nil {
				return nil, fmt.Errorf("resume: corrupt turn/start row: %w", err)
			}
			state.openTurn = true
			state.lastTurn = data.Turn
			if data.Turn >= state.nextTurn {
				state.nextTurn = data.Turn + 1
			}
		case "step/start":
			var data stepData
			if err := json.Unmarshal(event.Data, &data); err != nil {
				return nil, fmt.Errorf("resume: corrupt step/start row: %w", err)
			}
			state.openStep = data.Step
		case "step/end":
			state.openStep = 0
		case "turn/end":
			state.openTurn = false
			state.openStep = 0
		case "session/title":
			state.hasTitle = true
		case "request/header":
			var data requestHeaderData
			if err := json.Unmarshal(event.Data, &data); err == nil {
				state.lastRequest = &data
			}
		case "request/context":
			var data requestContextData
			if err := json.Unmarshal(event.Data, &data); err == nil {
				state.lastRequestContext = &data
			}
		case "compaction/start":
			var data struct {
				CompactionID string `json:"compactionId"`
				Turn         *int   `json:"turn"`
			}
			if err := json.Unmarshal(event.Data, &data); err != nil {
				return nil, fmt.Errorf("resume: corrupt compaction/start row: %w", err)
			}
			state.openCompaction = &compactionEntry{
				ID:             data.CompactionID,
				Turn:           data.Turn,
				StartSeq:       event.Seq,
				ReplacementSeq: -1,
			}
		case "compaction/summary":
			var data struct {
				CompactionID string `json:"compactionId"`
			}
			if err := json.Unmarshal(event.Data, &data); err != nil {
				return nil, fmt.Errorf("resume: corrupt compaction/summary row: %w", err)
			}
			if state.openCompaction != nil && state.openCompaction.ID == data.CompactionID {
				state.openCompaction.Summarized = true
				state.openCompaction.SummarySeq = event.Seq
			}
		case "compaction/end":
			var data struct {
				CompactionID string `json:"compactionId"`
				Error        string `json:"error"`
			}
			if err := json.Unmarshal(event.Data, &data); err != nil {
				return nil, fmt.Errorf("resume: corrupt compaction/end row: %w", err)
			}
			if state.openCompaction != nil && state.openCompaction.ID == data.CompactionID {
				if data.Error == "" {
					state.compactionCount++
				}
				state.openCompaction = nil
			}
		case "session/end-seed":
			// A constructor-seed boundary ends an earlier session lifecycle; an
			// unmatched opening marker before it is historical, not live (the
			// DSH region.ts rule).
			state.openCompaction = nil
		case "system/message":
			state.systemSent = true
			node := systemSurfaceNode(event)
			state.appendSurface(node)
		case "user/message":
			node, err := userSurfaceNode(event)
			if err != nil {
				return nil, err
			}
			if node.Message.Role != "" {
				var data userEventData
				if err := json.Unmarshal(event.Data, &data); err == nil {
					if data.Source.Kind == "user" && state.firstHumanSeq < 0 {
						state.firstHumanSeq = event.Seq
						state.firstHumanText = textOfDurableBlocks(data.Content)
					}
					if data.Source.Kind == "compact-checkpoint" && state.openCompaction != nil &&
						state.openCompaction.ID == data.Source.CompactionID {
						state.openCompaction.ReplacementSeq = event.Seq
					}
					if data.Source.Kind == "compact-checkpoint" {
						state.hasCheckpoint = true
					}
				}
			}
			state.appendSurfaceReplacing(node, event.SurfaceOp)
		case "assistant/message":
			node, err := assistantSurfaceNode(event)
			if err != nil {
				return nil, err
			}
			var data assistantEventData
			if err := json.Unmarshal(event.Data, &data); err == nil && data.Usage != nil {
				state.lastUsage = data.Usage
			}
			state.appendSurface(node)
		case "tool/result":
			node, err := toolResultSurfaceNode(event)
			if err != nil {
				return nil, err
			}
			state.appendSurface(node)
		case "developer/message":
			node := developerSurfaceNode(event)
			state.appendSurface(node)
		}
	}
	state.messages = make([]gateway.Message, 0, len(state.surface))
	for _, node := range state.surface {
		if node.Kind == "system/message" {
			continue
		}
		if len(node.Message.Content) == 0 {
			continue
		}
		state.messages = append(state.messages, node.Message)
	}
	return state, nil
}

// appendSurface appends one node at the surface tail.
func (state *sessionState) appendSurface(node surfaceNode) {
	if node.Kind == "" {
		return
	}
	state.surface = append(state.surface, node)
}

// appendSurfaceReplacing applies one event's surface operation: an append marker
// (or a missing marker on a log this harness did not write) extends the tail; a
// replace operation splices the node over the positional range it shadows.
func (state *sessionState) appendSurfaceReplacing(node surfaceNode, rawSurfaceOp json.RawMessage) {
	if len(rawSurfaceOp) == 0 {
		state.appendSurface(node)
		return
	}
	var marker any
	if err := json.Unmarshal(rawSurfaceOp, &marker); err != nil {
		state.appendSurface(node)
		return
	}
	if text, ok := marker.(string); ok {
		// "append" is the only string form; a missing or unexpected marker is
		// treated as an append so a malformed replacement never silently
		// truncates history.
		_ = text
		state.appendSurface(node)
		return
	}
	operation, ok := marker.(map[string]any)
	if !ok || operation["op"] != "replace" {
		state.appendSurface(node)
		return
	}
	startSeq, startOK := jsonNumber(operation["startSeq"])
	endSeq, endOK := jsonNumber(operation["endSeq"])
	if !startOK || !endOK {
		state.appendSurface(node)
		return
	}
	startIdx := state.surfaceIndex(startSeq)
	endIdx := state.surfaceIndex(endSeq)
	if startIdx < 0 || endIdx < startIdx {
		// The durable log claims a replacement range that is not on this
		// surface; keep the replacement at the tail rather than drop it.
		state.appendSurface(node)
		return
	}
	next := make([]surfaceNode, 0, len(state.surface)-(endIdx-startIdx))
	next = append(next, state.surface[:startIdx]...)
	next = append(next, node)
	next = append(next, state.surface[endIdx+1:]...)
	state.surface = next
}

// surfaceIndex returns the current surface position of one event seq, or -1.
func (state *sessionState) surfaceIndex(seq int64) int {
	for index, node := range state.surface {
		if node.Seq == seq {
			return index
		}
	}
	return -1
}

// jsonNumber converts one decoded JSON number to int64.
func jsonNumber(value any) (int64, bool) {
	number, ok := value.(float64)
	if !ok || number != float64(int64(number)) {
		return 0, false
	}
	return int64(number), true
}

// systemSurfaceNode derives a system node. The exact prompt text is resent from
// the runner's assembled system prompt, but the node must stay on the surface
// for positional replacement rules (node 0 is protected).
func systemSurfaceNode(event journal.RawEvent) surfaceNode {
	node := surfaceNode{Seq: event.Seq, Kind: "system/message"}
	var data systemEventData
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return node
	}
	node.Tokens = estimateSystemMessageBlocks(data.Message.Content)
	return node
}

// userSurfaceNode derives a user-role node (human prompt, injected context, or a
// compaction checkpoint).
func userSurfaceNode(event journal.RawEvent) (surfaceNode, error) {
	var data userEventData
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return surfaceNode{}, fmt.Errorf("resume: corrupt user/message row: %w", err)
	}
	message, err := deriveUserMessage(data)
	if err != nil {
		return surfaceNode{}, err
	}
	return surfaceNode{
		Seq:     event.Seq,
		Kind:    "user/message",
		Message: message,
		Tokens:  estimateContentBlocks(data.Content) + roleOverhead,
	}, nil
}

// assistantSurfaceNode derives an assistant-role node.
func assistantSurfaceNode(event journal.RawEvent) (surfaceNode, error) {
	var data assistantEventData
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return surfaceNode{}, fmt.Errorf("resume: corrupt assistant/message row: %w", err)
	}
	message, err := deriveAssistantMessage(data)
	if err != nil {
		return surfaceNode{}, err
	}
	toolCalls := 0
	for _, block := range data.Message.Content {
		if block.Type == "tool-call" {
			toolCalls++
		}
	}
	return surfaceNode{
		Seq:          event.Seq,
		Kind:         "assistant/message",
		Message:      message,
		Tokens:       estimateContentBlocks(data.Message.Content) + roleOverhead,
		BalanceDelta: toolCalls,
	}, nil
}

// toolResultSurfaceNode derives a tool-result node.
func toolResultSurfaceNode(event journal.RawEvent) (surfaceNode, error) {
	var data toolResultEventData
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return surfaceNode{}, fmt.Errorf("resume: corrupt tool/result row: %w", err)
	}
	message, err := deriveToolResultMessage(data)
	if err != nil {
		return surfaceNode{}, err
	}
	return surfaceNode{
		Seq:          event.Seq,
		Kind:         "tool/result",
		Message:      message,
		Tokens:       estimateContentBlocks(data.Message.Content) + roleOverhead,
		BalanceDelta: -1,
	}, nil
}

// developerMessage is the durable developer/message payload: an incremental
// agent change. This harness writes none, but a DSH journal may carry them and
// they are surface nodes, so they are folded for positional correctness.
type developerMessage struct {
	Turn    int `json:"turn"`
	Step    int `json:"step"`
	Message struct {
		Role    string                `json:"role"`
		Content []messageContentBlock `json:"content"`
		Source  messageSource         `json:"source"`
		ID      string                `json:"id"`
	} `json:"message"`
}

// developerSurfaceNode derives a developer node as user-role text (the Messages
// wire has no developer role; tool-change blocks are presentation metadata).
func developerSurfaceNode(event journal.RawEvent) surfaceNode {
	node := surfaceNode{Seq: event.Seq, Kind: "developer/message"}
	var data developerMessage
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return node
	}
	message := gateway.Message{Role: "user"}
	for _, block := range data.Message.Content {
		if block.Type == "text" {
			message.Content = append(message.Content, gateway.ContentBlock{Type: "text", Text: block.Text})
		}
	}
	if len(message.Content) > 0 {
		node.Message = message
	}
	node.Tokens = estimateContentBlocks(data.Message.Content) + roleOverhead
	return node
}

// estimateSystemMessageBlocks prices one surface system message with the DSH
// system rule (joined text plus role framing, no per-block overhead).
func estimateSystemMessageBlocks(blocks []messageContentBlock) int {
	characters := 0
	for _, block := range blocks {
		text := block.Text
		if block.Type != "text" {
			encoded, err := json.Marshal(block)
			if err != nil {
				continue
			}
			text = string(encoded)
		}
		if text == "" {
			continue
		}
		if characters > 0 {
			characters += 2
		}
		characters += utf16Length(text)
	}
	if characters == 0 {
		return 0
	}
	return (characters+charsPerToken-1)/charsPerToken + roleOverhead
}

// replaceSurfaceOp returns the durable surfaceOp marker for a positional
// replacement, the shape `Session.append` projects for compaction.
func replaceSurfaceOp(startSeq, endSeq int64) map[string]any {
	return map[string]any{"op": "replace", "startSeq": startSeq, "endSeq": endSeq}
}

// surfaceRange is one validated inclusive span of current surface positions.
type surfaceRange struct {
	StartIdx int
	EndIdx   int
	Seqs     []int64
}

// selectCompactableRange resolves the range to compact: everything from the
// first node after the protected system head up to a tool-pairing-balanced cut
// that keeps the most recent retainTokens verbatim. It is the lin port of
// selectCompactableRange in packages/compaction/compaction-basic/src/region.ts,
// including its two invariants: never shadow the protected head, never split a
// tool-call/tool-result pair.
func selectCompactableRange(state *sessionState, retainTokens int) (*surfaceRange, string) {
	nodes := state.surface
	if len(nodes) == 0 {
		return nil, "the surface is empty"
	}
	firstIdx := 0
	if nodes[0].Kind == "system/message" {
		firstIdx = 1
	}
	accumulated := 0
	keepFromIdx := len(nodes)
	for index := len(nodes) - 1; index >= 0; index-- {
		accumulated += nodes[index].Tokens
		keepFromIdx = index
		if accumulated >= retainTokens {
			break
		}
	}
	if keepFromIdx <= firstIdx {
		return nil, "the history is smaller than the retained tail budget"
	}
	for keepFromIdx > firstIdx && !cutBalancedBefore(nodes, keepFromIdx) {
		keepFromIdx--
	}
	if keepFromIdx <= firstIdx {
		return nil, "no tool-pairing-balanced cut keeps a retained tail"
	}
	endIdx := keepFromIdx - 1
	if !cutBalancedAfter(nodes, endIdx) {
		return nil, "the selected range end splits a step's tool-call/result pair"
	}
	colorSeq := make([]int64, 0, endIdx-firstIdx+1)
	for index := firstIdx; index <= endIdx; index++ {
		colorSeq = append(colorSeq, nodes[index].Seq)
	}
	return &surfaceRange{StartIdx: firstIdx, EndIdx: endIdx, Seqs: colorSeq}, ""
}

// cutBalance returns the in-progress tool-call count after the node at index.
func cutBalance(nodes []surfaceNode, index int) int {
	inProgress := 0
	for position := 0; position <= index && position < len(nodes); position++ {
		inProgress += nodes[position].BalanceDelta
	}
	return inProgress
}

// cutBalancedBefore reports whether no unanswered tool call crosses the cut
// immediately before the node at index.
func cutBalancedBefore(nodes []surfaceNode, index int) bool {
	if index <= 0 {
		return true
	}
	return cutBalance(nodes, index-1) == 0
}

// cutBalancedAfter reports whether no unanswered tool call crosses the cut
// immediately after the node at index.
func cutBalancedAfter(nodes []surfaceNode, index int) bool {
	return cutBalance(nodes, index) == 0
}

// shadowedTokenCount sums the fixed-heuristic price of the range.
func shadowedTokenCount(nodes []surfaceNode, startIdx, endIdx int) int {
	total := 0
	for index := startIdx; index <= endIdx; index++ {
		total += nodes[index].Tokens
	}
	return total
}
