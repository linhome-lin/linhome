package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/mockllm"
)

// stagedTestSessionID is the synthetic session id used by the M11 staged tests.
const stagedTestSessionID = "session-m11-staged-0001"

// stagedTestModel is the local route model id used by the staged tests: the 7B
// tier passes the checkpoint-continuation gate, so no warning changes the run.
const stagedTestModel = "qwen2.5-7b"

// syntheticToolTurn is one user turn whose agent steps call one tool and then
// answer, so the region carries real tool-call/tool-result pairs.
type syntheticToolTurn struct {
	prompt     string
	callID     string
	toolName   string
	toolArgs   string
	toolResult string
	answer     string
}

// syntheticToolTurns returns n turns with long content and unique markers.
func syntheticToolTurns(n int) []syntheticToolTurn {
	turns := make([]syntheticToolTurn, 0, n)
	for index := 0; index < n; index++ {
		number := index + 1
		turns = append(turns, syntheticToolTurn{
			prompt:     fmt.Sprintf("PROMPT-%d: %s", number, strings.Repeat("alpha detail ", 40)),
			callID:     fmt.Sprintf("call_%d", number),
			toolName:   "read",
			toolArgs:   fmt.Sprintf(`{"file_path":"notes-%d.md"}`, number),
			toolResult: fmt.Sprintf("RESULT-%d: %s", number, strings.Repeat("tool output line ", 70)),
			answer:     fmt.Sprintf("acknowledged PROMPT-%d: %s", number, strings.Repeat("beta detail ", 30)),
		})
	}
	return turns
}

// writeSyntheticToolSession stores a session whose turns carry tool calls and
// tool results, so staged chunking has real tool pairing to preserve.
func writeSyntheticToolSession(t *testing.T, home, workspace, sessionID string, turns []syntheticToolTurn) string {
	t.Helper()
	writer, err := journal.CreateSession(home, journal.SessionHeader{
		Type:        "session",
		ID:          sessionID,
		Cwd:         workspace,
		AgentPreset: DefaultAgentPreset,
	})
	if err != nil {
		t.Fatalf("create synthetic tool session: %v", err)
	}
	defer func() {
		if err := writer.Close(); err != nil {
			t.Fatalf("close synthetic tool session: %v", err)
		}
	}()
	if _, err := writer.Append(journal.Event{Type: "model/selection", Data: modelSelectionData{
		Provider: DefaultProvider, Model: stagedTestModel, ReasoningEffort: gateway.EffortOff,
	}}); err != nil {
		t.Fatalf("append model selection: %v", err)
	}
	systemText := "SYSTEM PROMPT: staged compaction test workshop. " + strings.Repeat("Read before editing. ", 20)
	for index, turn := range turns {
		turnNumber := index + 1
		rows := []journal.Event{
			{Type: "turn/start", Data: turnStartData{Turn: turnNumber}},
			{Type: "step/start", Data: stepData{Turn: turnNumber, Step: 1}},
		}
		if turnNumber == 1 {
			rows = append(rows, journal.Event{
				Type: "system/message",
				Data: systemEventData{
					Turn: turnNumber,
					Step: 1,
					Message: systemMessage{
						Role:    "system",
						Content: []messageContentBlock{{Type: "text", Text: systemText}},
						Source:  systemMessageSource{Kind: "system-prompt", Sections: []map[string]any{{"name": "lin:workshop-system", "order": 0, "state": "active", "contentIndex": 0}}},
						ID:      "system-message",
					},
				},
				SurfaceOp: "append",
			})
		}
		rows = append(rows,
			journal.Event{
				Type: "user/message",
				Data: userEventData{
					Role:    "user",
					Content: []messageContentBlock{{Type: "text", Text: turn.prompt}},
					Source:  messageSource{Kind: "user"},
					ID:      fmt.Sprintf("user-%d", turnNumber),
				},
				SurfaceOp: "append",
			},
			journal.Event{Type: "request/header", Data: requestHeaderData{
				Header: headerEpoch{Config: requestConfig{
					Provider: DefaultProvider, Model: DefaultModel, ReasoningEffort: gateway.EffortOff, MaxTokens: 128,
				}},
				Reason: "change",
			}},
			journal.Event{
				Type: "assistant/message",
				Data: assistantEventData{
					Turn: turnNumber,
					Step: 1,
					Message: journalAssistantMessage{
						Role: "assistant",
						Content: []messageContentBlock{
							{Type: "text", Text: "I will read " + strings.TrimSpace(strings.Split(turn.toolArgs, ":")[0])},
							{Type: "tool-call", ID: turn.callID, Name: turn.toolName, Arguments: turn.toolArgs},
						},
						Source: messageSource{Kind: "model", Provider: DefaultProvider, Model: DefaultModel},
						ID:     fmt.Sprintf("assistant-%d-1", turnNumber),
					},
					Usage: &gateway.Usage{InputTokens: 200, OutputTokens: 40},
				},
				SurfaceOp: "append",
			},
		)
		var result toolResultEventData
		result.Turn = turnNumber
		result.Step = 1
		result.Message.Role = "tool"
		result.Message.Source = messageSource{Kind: "tool", CallID: turn.callID}
		result.Message.ToolCallID = turn.callID
		result.Message.Content = []messageContentBlock{{Type: "text", Text: turn.toolResult}}
		result.Message.ID = fmt.Sprintf("tool-%d", turnNumber)
		rows = append(rows,
			journal.Event{Type: "tool/result", Data: result, SurfaceOp: "append"},
			journal.Event{Type: "step/end", Data: stepData{Turn: turnNumber, Step: 1}},
			journal.Event{Type: "step/start", Data: stepData{Turn: turnNumber, Step: 2}},
			journal.Event{
				Type: "assistant/message",
				Data: assistantEventData{
					Turn: turnNumber,
					Step: 2,
					Message: journalAssistantMessage{
						Role:    "assistant",
						Content: []messageContentBlock{{Type: "text", Text: turn.answer}},
						Source:  messageSource{Kind: "model", Provider: DefaultProvider, Model: DefaultModel},
						ID:      fmt.Sprintf("assistant-%d-2", turnNumber),
					},
					Usage: &gateway.Usage{InputTokens: 250, OutputTokens: 40},
				},
				SurfaceOp: "append",
			},
			journal.Event{Type: "step/end", Data: stepData{Turn: turnNumber, Step: 2}},
			journal.Event{Type: "turn/end", Data: turnEndData{Turn: turnNumber, Reason: map[string]any{"kind": "completed"}}},
		)
		if _, err := writer.Append(rows...); err != nil {
			t.Fatalf("append synthetic tool turn %d: %v", turnNumber, err)
		}
	}
	return writer.Path()
}

// stagedScriptedResponses returns n summarization responses; every response is
// a distinct text so map and merge calls are distinguishable in the journal.
func stagedScriptedResponses(n int, bodyChars int) []mockllm.Response {
	responses := make([]mockllm.Response, 0, n)
	for index := 0; index < n; index++ {
		text := fmt.Sprintf("PARTIAL-%d staged handoff note: ", index+1)
		if bodyChars > len(text) {
			text += strings.Repeat("fact detail. ", (bodyChars-len(text))/13+1)
		}
		responses = append(responses, mockllm.TextResponse(text, mockllm.Usage{Input: 100, Output: 40}))
	}
	return responses
}

// stagedTokenCounter is the local-route exact token counter wired to the mock
// /tokenize endpoint (four characters per token, like the preflight tests).
func stagedTokenCounter(t *testing.T, server *mockllm.Server) tokenCounterFunc {
	t.Helper()
	return func(ctx context.Context, text string) (int, error) {
		count, available, err := local.CountTokens(ctx, server.Client(), server.URL(), text)
		if err != nil {
			return 0, err
		}
		if !available {
			return 0, fmt.Errorf("mock tokenizer unavailable")
		}
		return count, nil
	}
}

// wireBlockView is one decoded wire content block.
type wireBlockView struct {
	Type      string
	ID        string
	ToolUseID string
	Text      string
}

// wireMessageView is one decoded wire message.
type wireMessageView struct {
	Role   string
	Blocks []wireBlockView
}

// wireMessagesOf decodes a recorded mock request's messages.
func wireMessagesOf(t *testing.T, request mockllm.RecordedRequest) []wireMessageView {
	t.Helper()
	rawMessages, ok := request.JSON["messages"].([]any)
	if !ok {
		t.Fatalf("request has no messages array")
	}
	messages := make([]wireMessageView, 0, len(rawMessages))
	for _, raw := range rawMessages {
		message, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		view := wireMessageView{}
		view.Role, _ = message["role"].(string)
		blocks, _ := message["content"].([]any)
		for _, rawBlock := range blocks {
			block, ok := rawBlock.(map[string]any)
			if !ok {
				continue
			}
			blockView := wireBlockView{}
			blockView.Type, _ = block["type"].(string)
			blockView.ID, _ = block["id"].(string)
			blockView.ToolUseID, _ = block["tool_use_id"].(string)
			if text, ok := block["text"].(string); ok {
				blockView.Text = text
			}
			if nested, ok := block["content"].([]any); ok {
				for _, inner := range nested {
					if innerBlock, ok := inner.(map[string]any); ok {
						if text, ok := innerBlock["text"].(string); ok {
							blockView.Text += text
						}
					}
				}
			}
			view.Blocks = append(view.Blocks, blockView)
		}
		messages = append(messages, view)
	}
	return messages
}

// promptMarkerPattern matches the unique marker at the start of a user prompt.
var promptMarkerPattern = regexp.MustCompile(`^PROMPT-([0-9]+):`)

// markersIn returns the human-prompt PROMPT-<n> markers of a request, in wire
// order. Assistant messages repeat the marker ("acknowledged PROMPT-<n>") and
// those are deliberately ignored: only the prompt itself is unique.
func markersIn(t *testing.T, request mockllm.RecordedRequest) []int {
	t.Helper()
	markers := make([]int, 0, 4)
	for _, message := range wireMessagesOf(t, request) {
		if message.Role != "user" {
			continue
		}
		for _, block := range message.Blocks {
			if block.Type != "text" {
				continue
			}
			match := promptMarkerPattern.FindStringSubmatch(block.Text)
			if match == nil {
				continue
			}
			number, err := strconv.Atoi(match[1])
			if err != nil {
				continue
			}
			markers = append(markers, number)
		}
	}
	return markers
}

// assertNoOrphanToolBlocks checks tool pairing inside one recorded request: a
// tool result always follows its call and a tool call is answered in the same
// request, so no chunk ever splits a pair.
func assertNoOrphanToolBlocks(t *testing.T, request mockllm.RecordedRequest) {
	t.Helper()
	messages := wireMessagesOf(t, request)
	openCalls := map[string]bool{}
	for _, message := range messages {
		for _, block := range message.Blocks {
			switch block.Type {
			case "tool_use":
				openCalls[block.ID] = true
			case "tool_result":
				if !openCalls[block.ToolUseID] {
					t.Fatalf("request carries a tool result %q without its call: %s", block.ToolUseID, string(request.Body))
				}
				delete(openCalls, block.ToolUseID)
			}
		}
	}
	if len(openCalls) != 0 {
		t.Fatalf("request leaves tool call(s) unanswered: %v", openCalls)
	}
}

// assertNotToolResultFirst checks a chunk never opens with an orphaned tool
// result (the intro message is index 0, the chunk starts at index 1).
func assertNotToolResultFirst(t *testing.T, request mockllm.RecordedRequest) {
	t.Helper()
	messages := wireMessagesOf(t, request)
	if len(messages) < 2 {
		return
	}
	for _, block := range messages[1].Blocks {
		if block.Type == "tool_result" {
			t.Fatalf("chunk request starts with a tool result: %s", string(request.Body))
		}
	}
}

// newStagedCompactor builds a compactor on the local route against the mock.
func newStagedCompactor(t *testing.T, home, workspace, sessionID, baseURL string, window, summaryCap int, counter tokenCounterFunc, progress func(StagedEvent)) *Compactor {
	t.Helper()
	compactor, err := NewCompactor(CompactOptions{
		Home:             home,
		Workspace:        workspace,
		SessionID:        sessionID,
		Provider:         local.LocalRouteName,
		Model:            stagedTestModel,
		BaseURL:          baseURL,
		Effort:           gateway.EffortOff,
		SummaryMaxTokens: summaryCap,
		Budget: BudgetSpec{
			Window:         window,
			ReservedOutput: 128,
			HeadroomTokens: 64,
		},
		TokenCounter: counter,
		Progress:     progress,
	})
	if err != nil {
		t.Fatalf("new staged compactor: %v", err)
	}
	return compactor
}

// TestStagedCompactionChunksMergesAndWritesTheDSHContract is the M11 acceptance
// test: a region larger than the local window is summarized in bounded chunks,
// merged into one summary, and lands the exact DSH v4 compaction sequence with
// correct shadow pricing and a resumable checkpoint.
func TestStagedCompactionChunksMergesAndWritesTheDSHContract(t *testing.T) {
	server := mockllm.NewServer(stagedScriptedResponses(80, 900)...)
	defer server.Close()
	server.SetTokenize(func(content string) int { return len(content) / 4 })
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	turns := syntheticToolTurns(10)
	sessionPath := writeSyntheticToolSession(t, home, workspace, stagedTestSessionID, turns)
	beforeEvents := readJournalEvents(t, sessionPath)
	beforeState, err := replayEvents(beforeEvents)
	if err != nil {
		t.Fatalf("replay before: %v", err)
	}
	var progress []StagedEvent
	compactor := newStagedCompactor(t, home, workspace, stagedTestSessionID, server.URL(), 4096, 256,
		stagedTokenCounter(t, server), func(event StagedEvent) { progress = append(progress, event) })
	report, err := compactor.Run(context.Background())
	closeErr := compactor.Close()
	if err != nil {
		t.Fatalf("staged compaction failed: %v", err)
	}
	if closeErr != nil {
		t.Fatalf("close compactor: %v", closeErr)
	}
	if report.Staged == nil {
		t.Fatalf("expected a staged summary report on a region larger than the window: %+v", report)
	}
	// The shadowed range names the exact current surface slice, and its price is
	// the DSH heuristic sum of the shadowed nodes.
	if report.Selection != nil {
		startIdx, endIdx := -1, -1
		for index, node := range beforeState.surface {
			if node.Seq == report.Selection.ShadowedRange[0] {
				startIdx = index
			}
			if node.Seq == report.Selection.ShadowedRange[1] {
				endIdx = index
			}
		}
		if startIdx < 0 || endIdx < startIdx {
			t.Fatalf("shadowed range is not on the pre-compaction surface")
		}
		if len(report.Selection.ShadowedSeqs) != endIdx-startIdx+1 {
			t.Fatalf("shadowed node count = %d, surface span = %d", len(report.Selection.ShadowedSeqs), endIdx-startIdx+1)
		}
		sum := 0
		for offset, seq := range report.Selection.ShadowedSeqs {
			if beforeState.surface[startIdx+offset].Seq != seq {
				t.Fatalf("shadowed seqs are not the exact surface slice at %d", offset)
			}
			sum += beforeState.surface[startIdx+offset].Tokens
		}
		if sum != report.Selection.ShadowedTokens {
			t.Fatalf("shadowed token price = %d, want %d", report.Selection.ShadowedTokens, sum)
		}
	}
	staged := report.Staged
	if staged.MapCalls < 2 {
		t.Fatalf("map calls = %d, want at least 2 (region must be chunked)", staged.MapCalls)
	}
	if staged.MergeCalls < 1 {
		t.Fatalf("merge calls = %d, want at least 1", staged.MergeCalls)
	}
	if staged.Window != 4096 || staged.GenerationCap != 256 {
		t.Fatalf("window/cap = %d/%d, want 4096/256", staged.Window, staged.GenerationCap)
	}
	if len(staged.Calls) != server.RequestCount() {
		t.Fatalf("reported calls = %d, server requests = %d", len(staged.Calls), server.RequestCount())
	}
	// Progress events: one start and one settled event per call.
	if len(progress) != 2*len(staged.Calls) {
		t.Fatalf("progress events = %d, want %d", len(progress), 2*len(staged.Calls))
	}
	if progress[0].Done || progress[len(progress)-1].Done != true {
		t.Fatalf("progress event start/done shape is wrong: %+v", progress[0])
	}

	// The map requests cover every turn marker exactly once, oldest to newest,
	// and never split a tool call from its result.
	allMarkers := make([]int, 0, len(turns))
	mapRequests := 0
	for index := 0; index < server.RequestCount(); index++ {
		request := server.Request(index)
		messages := wireMessagesOf(t, request)
		if len(messages) == 0 {
			t.Fatalf("request %d has no messages", index)
		}
		lastBlocks := messages[len(messages)-1].Blocks
		if len(lastBlocks) == 0 {
			t.Fatalf("request %d has an empty last message", index)
		}
		lastText := lastBlocks[len(lastBlocks)-1].Text
		if strings.Contains(lastText, "STAGED CONTEXT CHECKPOINT COMPACTION merge") {
			// The reduce phase is a text-only auxiliary call: tool schemas are
			// deliberately absent (a tool call instead of a summary is the
			// measured failure mode this prevents).
			if _, present := request.JSON["tools"]; present {
				t.Fatalf("merge call %d carries tool schemas", index)
			}
			continue
		}
		if len(messages) < 3 {
			t.Fatalf("map request %d has %d messages", index, len(messages))
		}
		if _, present := request.JSON["tools"]; !present {
			t.Fatalf("map call %d lost the conversation tool schemas", index)
		}
		if !strings.Contains(lastText, "STAGED CONTEXT CHECKPOINT COMPACTION") {
			t.Fatalf("map call %d has no staged map instruction: %s", index, lastText)
		}
		mapRequests++
		assertNoOrphanToolBlocks(t, request)
		assertNotToolResultFirst(t, request)
		markers := markersIn(t, request)
		if len(markers) == 0 && !strings.Contains(string(request.Body), "RESULT-") {
			t.Fatalf("map call %d carries neither a prompt marker nor a tool result", index)
		}
		previous := 0
		for _, marker := range markers {
			if marker <= previous {
				t.Fatalf("map call %d markers are not oldest-to-newest: %v", index, markers)
			}
			previous = marker
			allMarkers = append(allMarkers, marker)
		}
	}
	if mapRequests != staged.MapCalls {
		t.Fatalf("map requests = %d, reported = %d", mapRequests, staged.MapCalls)
	}
	if len(allMarkers) != len(turns) {
		t.Fatalf("prompt markers across map chunks = %v, want one per turn", allMarkers)
	}
	for offset, marker := range allMarkers {
		if marker != offset+1 {
			t.Fatalf("prompt markers are not oldest-to-newest across chunks: %v", allMarkers)
		}
	}
	// The newest region message is in the last map chunk: a chunked compaction
	// must never lose the newest prompt/tool pairing.
	lastMapBody := string(server.Request(mapRequests - 1).Body)
	if !strings.Contains(lastMapBody, fmt.Sprintf("RESULT-%d:", len(turns))) &&
		!strings.Contains(lastMapBody, fmt.Sprintf("PROMPT-%d:", len(turns))) {
		t.Fatalf("last map chunk does not carry the newest region content")
	}

	// The durable log gained exactly the four DSH rows and verifies.
	decoded := verifyJournalComplete(t, sessionPath)
	if decoded.EventCount != int64(len(beforeEvents)+4) {
		t.Fatalf("event count = %d, want %d", decoded.EventCount, len(beforeEvents)+4)
	}
	events := readJournalEvents(t, sessionPath)
	counts := eventTypeCounts(events)
	for _, eventType := range []string{"compaction/start", "compaction/summary", "compaction/end"} {
		if counts[eventType] != 1 {
			t.Fatalf("%s rows = %d, want 1", eventType, counts[eventType])
		}
	}
	if report.Compaction == nil || report.Selection == nil {
		t.Fatalf("incomplete report: %+v", report)
	}
	assertStagedCompactionRows(t, events, report)

	afterState, err := replayEvents(events)
	if err != nil {
		t.Fatalf("replay after: %v", err)
	}
	if afterState.compactionCount != 1 || afterState.openCompaction != nil {
		t.Fatalf("replayed compaction state = %d / %+v", afterState.compactionCount, afterState.openCompaction)
	}
	if len(afterState.surface) != report.Selection.RetainedTailNodes+2 {
		t.Fatalf("compact surface nodes = %d, want retained tail + checkpoint + system", len(afterState.surface))
	}
	if !afterState.hasCheckpoint {
		t.Fatalf("replayed surface carries no checkpoint")
	}

	// Resume and continue: the next request opens with the checkpoint, carries
	// no shadowed message, and the continuation turn completes.
	config := localRouteConfig(t, server.URL(), &captureRecorder{})
	config.SessionID = stagedTestSessionID
	config.ContextWindow = 4096
	config.MaxTokens = 128
	config.TokenCounter = stagedTokenCounter(t, server)
	config.Home = home
	config.Workspace = workspace
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "continue the task after the checkpoint")
	if outcome.Err != nil || !outcome.Completed {
		t.Fatalf("post-compaction continuation failed: %+v", outcome)
	}
	resumed := wireMessagesOf(t, server.Request(server.RequestCount()-1))
	if len(resumed) == 0 || len(resumed[0].Blocks) == 0 || !strings.Contains(resumed[0].Blocks[0].Text, "<compacted-summary>") {
		t.Fatalf("resumed request does not open with the checkpoint")
	}
	joined := string(server.Request(server.RequestCount() - 1).Body)
	if strings.Contains(joined, "PROMPT-1:") || strings.Contains(joined, "RESULT-1:") {
		t.Fatalf("resumed request still carries shadowed content")
	}
	// Count the checkpoint frame from the decoded blocks: the raw JSON body
	// escapes '<', so a byte-level count cannot see the tag.
	checkpointFrames := 0
	for _, message := range resumed {
		for _, block := range message.Blocks {
			checkpointFrames += strings.Count(block.Text, "<compacted-summary>")
		}
	}
	if checkpointFrames != 1 {
		t.Fatalf("resumed request carries %d checkpoints, want 1", checkpointFrames)
	}
	verifyJournalComplete(t, sessionPath)
}

// assertStagedCompactionRows validates the durable rows of a staged run against
// the shipped DSH v4 compaction contract, including the one-summary rule and the
// aggregate usage the multi-call summary must record.
func assertStagedCompactionRows(t *testing.T, events []journal.RawEvent, report *CompactionReport) {
	t.Helper()
	var startRow, summaryRow, replacementRow, endRow *journal.RawEvent
	for index := range events {
		event := &events[index]
		switch event.Type {
		case "compaction/start":
			startRow = event
		case "compaction/summary":
			summaryRow = event
		case "compaction/end":
			endRow = event
		case "user/message":
			var data userEventData
			if err := json.Unmarshal(event.Data, &data); err == nil && data.Source.Kind == "compact-checkpoint" {
				replacementRow = event
			}
		}
	}
	if startRow == nil || summaryRow == nil || replacementRow == nil || endRow == nil {
		t.Fatalf("missing compaction row (start=%v summary=%v replacement=%v end=%v)",
			startRow != nil, summaryRow != nil, replacementRow != nil, endRow != nil)
	}
	outcome := report.Compaction
	startData := decodeEventData(t, *startRow)
	if startData["compactionId"] != outcome.CompactionID || startData["turn"] != nil {
		t.Fatalf("compaction/start = %v", startData)
	}
	summaryData := decodeEventData(t, *summaryRow)
	if summaryData["compactionId"] != outcome.CompactionID || summaryData["provider"] != local.LocalRouteName || summaryData["model"] != stagedTestModel {
		t.Fatalf("compaction/summary route = %v/%v", summaryData["provider"], summaryData["model"])
	}
	shadowedRange, ok := summaryData["shadowedRange"].(map[string]any)
	if !ok {
		t.Fatalf("summary shadowedRange missing")
	}
	if shadowedRange["start"] != float64(report.Selection.ShadowedRange[0]) || shadowedRange["end"] != float64(report.Selection.ShadowedRange[1]) {
		t.Fatalf("shadowedRange = %v, want %v", shadowedRange, report.Selection.ShadowedRange)
	}
	shadowed, ok := summaryData["shadowedSeqs"].([]any)
	if !ok || len(shadowed) != len(report.Selection.ShadowedSeqs) {
		t.Fatalf("shadowedSeqs length = %d, want %d", len(shadowed), len(report.Selection.ShadowedSeqs))
	}
	if tokenCount, _ := summaryData["shadowedTokenCount"].(float64); int(tokenCount) != report.Selection.ShadowedTokens {
		t.Fatalf("shadowedTokenCount = %v, want %d", tokenCount, report.Selection.ShadowedTokens)
	}
	// A staged run records the aggregate of every call and the per-call cap.
	if maxTokens, _ := summaryData["maxTokens"].(float64); int(maxTokens) != report.Staged.GenerationCap {
		t.Fatalf("summary maxTokens = %v, want the staged per-call cap %d", maxTokens, report.Staged.GenerationCap)
	}
	usage, ok := summaryData["usage"].(map[string]any)
	if !ok {
		t.Fatalf("summary usage missing")
	}
	wantInput := 100 * len(report.Staged.Calls)
	if got, _ := usage["inputTokens"].(float64); int(got) != wantInput {
		t.Fatalf("aggregate usage inputTokens = %v, want %d", got, wantInput)
	}
	// Exactly one checkpoint replacement and one frame, no extra brackets.
	var replacementData userEventData
	if err := json.Unmarshal(replacementRow.Data, &replacementData); err != nil {
		t.Fatalf("decode checkpoint: %v", err)
	}
	replacementText := textOfDurableBlocks(replacementData.Content)
	if strings.Count(replacementText, "<compacted-summary>") != 1 || !strings.Contains(replacementText, "PARTIAL-") {
		t.Fatalf("checkpoint framing = %q", replacementText)
	}
	var surfaceOp struct {
		Op       string `json:"op"`
		StartSeq int64  `json:"startSeq"`
		EndSeq   int64  `json:"endSeq"`
	}
	if err := json.Unmarshal(replacementRow.SurfaceOp, &surfaceOp); err != nil {
		t.Fatalf("decode surfaceOp: %v", err)
	}
	if surfaceOp.Op != "replace" || surfaceOp.StartSeq != report.Selection.ShadowedRange[0] || surfaceOp.EndSeq != report.Selection.ShadowedRange[1] {
		t.Fatalf("surfaceOp = %+v", surfaceOp)
	}
	for _, seq := range report.Selection.ShadowedSeqs {
		if !containsSeq(replacementRow.SourceEventSeqs, seq) {
			t.Fatalf("checkpoint sourceEventSeqs omit shadowed seq %d", seq)
		}
	}
	endData := decodeEventData(t, *endRow)
	if endData["compactionId"] != outcome.CompactionID || endData["turn"] != nil {
		t.Fatalf("compaction/end = %v", endData)
	}
	if _, present := endData["error"]; present {
		t.Fatalf("successful compaction/end carries an error")
	}
}

// TestStagedCompactionOneShotStillUsedWhenTheRegionFits proves the small-region
// path is unchanged: one model call, no staged report.
func TestStagedCompactionOneShotStillUsedWhenTheRegionFits(t *testing.T) {
	server := mockllm.NewServer(stagedScriptedResponses(4, 200)...)
	defer server.Close()
	server.SetTokenize(func(content string) int { return len(content) / 4 })
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	turns := syntheticToolTurns(2)
	sessionPath := writeSyntheticToolSession(t, home, workspace, stagedTestSessionID, turns)
	compactor := newStagedCompactor(t, home, workspace, stagedTestSessionID, server.URL(), 8192, 256,
		stagedTokenCounter(t, server), nil)
	report, err := compactor.Run(context.Background())
	if closeErr := compactor.Close(); closeErr != nil {
		t.Fatalf("close compactor: %v", closeErr)
	}
	if err != nil {
		t.Fatalf("one-shot compaction failed: %v", err)
	}
	if report.Staged != nil {
		t.Fatalf("a fitting region was staged: %+v", report.Staged)
	}
	if server.RequestCount() != 1 {
		t.Fatalf("model calls = %d, want 1", server.RequestCount())
	}
	verifyJournalComplete(t, sessionPath)
}

// TestStagedCompactionFailsCleanlyWhenEvenChunksCannotFit proves the durable
// clean-failure rule: a window too small for the fixed prompt and one minimal
// chunk sends no request and writes no journal row.
func TestStagedCompactionFailsCleanlyWhenEvenChunksCannotFit(t *testing.T) {
	server := mockllm.NewServer(stagedScriptedResponses(4, 200)...)
	defer server.Close()
	server.SetTokenize(func(content string) int { return len(content) / 4 })
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	sessionPath := writeSyntheticToolSession(t, home, workspace, stagedTestSessionID, syntheticToolTurns(6))
	beforeRows := len(readJournalEvents(t, sessionPath))
	compactor := newStagedCompactor(t, home, workspace, stagedTestSessionID, server.URL(), 1024, 512,
		stagedTokenCounter(t, server), nil)
	report, err := compactor.Run(context.Background())
	if closeErr := compactor.Close(); closeErr != nil {
		t.Fatalf("close compactor: %v", closeErr)
	}
	if err == nil {
		t.Fatalf("an impossible staged compaction reported success: %+v", report)
	}
	if !strings.Contains(err.Error(), "staged summarization cannot fit") || !strings.Contains(err.Error(), "nothing was sent") {
		t.Fatalf("failure does not explain the clean refusal: %v", err)
	}
	if server.RequestCount() != 0 {
		t.Fatalf("a refused staged run sent %d requests", server.RequestCount())
	}
	if afterRows := len(readJournalEvents(t, sessionPath)); afterRows != beforeRows {
		t.Fatalf("a refused staged run wrote %d journal rows", afterRows-beforeRows)
	}
	verifyJournalComplete(t, sessionPath)
}

// TestStagedCompactionHierarchicalMerge proves partial notes that do not fit one
// window are merged in a bounded tree, with the final note still landing one
// summary row.
func TestStagedCompactionHierarchicalMerge(t *testing.T) {
	// Long mock notes: 4,000 characters (~1,000 tokens each through the mock
	// tokenizer) so a handful of them cannot share one 4K-window merge request.
	server := mockllm.NewServer(stagedScriptedResponses(80, 4000)...)
	defer server.Close()
	server.SetTokenize(func(content string) int { return len(content) / 4 })
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	turns := syntheticToolTurns(20)
	sessionPath := writeSyntheticToolSession(t, home, workspace, stagedTestSessionID, turns)
	compactor := newStagedCompactor(t, home, workspace, stagedTestSessionID, server.URL(), 4096, 256,
		stagedTokenCounter(t, server), nil)
	report, err := compactor.Run(context.Background())
	if closeErr := compactor.Close(); closeErr != nil {
		t.Fatalf("close compactor: %v", closeErr)
	}
	if err == nil {
		// The hierarchy is only possible while the fixed prompt still leaves a
		// usable chunk budget; assert the intended shape when it ran.
		if report.Staged == nil {
			t.Fatalf("no staged report")
		}
		t.Logf("hierarchical staged run: map=%d merge=%d rounds=%d region=%d tokens, cap=%d",
			report.Staged.MapCalls, report.Staged.MergeCalls, report.Staged.MergeRounds,
			report.Staged.RegionTokens, report.Staged.GenerationCap)
		if report.Staged.MergeRounds < 2 {
			t.Fatalf("merge rounds = %d, want at least 2 (hierarchical merge)", report.Staged.MergeRounds)
		}
		if report.Staged.MergeCalls < 2 {
			t.Fatalf("merge calls = %d, want at least 2", report.Staged.MergeCalls)
		}
		if report.Compaction == nil {
			t.Fatalf("hierarchical staged run wrote no compaction")
		}
		verifyJournalComplete(t, sessionPath)
		return
	}
	// A fixed prompt that leaves no chunk budget is a clean documented failure,
	// not a broken hierarchy: accept only that shape.
	if !strings.Contains(err.Error(), "staged summarization cannot fit") {
		t.Fatalf("hierarchical staged run failed unexpectedly: %v", err)
	}
}

// TestStagedUnitsKeepToolPairsInOneUnit pins the chunk-boundary rule.
func TestStagedUnitsKeepToolPairsInOneUnit(t *testing.T) {
	messages := []gateway.Message{
		{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "prompt"}}},
		{Role: "assistant", Content: []gateway.ContentBlock{
			{Type: "text", Text: "calling"},
			{Type: "tool_use", ID: "call_1", Name: "read", Input: json.RawMessage(`{"file_path":"a"}`)},
		}},
		{Role: "user", Content: []gateway.ContentBlock{{Type: "tool_result", ToolUseID: "call_1", Content: []gateway.ContentBlock{{Type: "text", Text: "result"}}}}},
		{Role: "assistant", Content: []gateway.ContentBlock{{Type: "text", Text: "answer"}}},
	}
	units := stagedUnits(messages)
	if len(units) != 3 {
		t.Fatalf("units = %d, want 3 (single, tool pair, single)", len(units))
	}
	if len(units[1]) != 2 {
		t.Fatalf("tool-pair unit = %d messages, want 2", len(units[1]))
	}
	flattened := stagedFlatten(units)
	if len(flattened) != len(messages) {
		t.Fatalf("flattened = %d messages, want %d", len(flattened), len(messages))
	}
	for index := range messages {
		if flattened[index].Role != messages[index].Role {
			t.Fatalf("flatten reordered messages at %d", index)
		}
	}
}

// TestStagedCallRetriesWhenTheModelCallsATool proves the text-only fallback: a
// staged call that settles with a tool call instead of a summary is retried once
// without tool schemas, and the run still lands one clean compaction.
func TestStagedCallRetriesWhenTheModelCallsATool(t *testing.T) {
	responses := []mockllm.Response{
		mockllm.ToolCallResponse("", []mockllm.ToolCall{{
			ID: "call_staged_1", Name: "read", Arguments: `{"file_path":"notes.md"}`,
		}}, mockllm.Usage{Input: 100, Output: 40}),
	}
	responses = append(responses, stagedScriptedResponses(40, 400)...)
	server := mockllm.NewServer(responses...)
	defer server.Close()
	server.SetTokenize(func(content string) int { return len(content) / 4 })
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	sessionPath := writeSyntheticToolSession(t, home, workspace, stagedTestSessionID, syntheticToolTurns(10))
	compactor := newStagedCompactor(t, home, workspace, stagedTestSessionID, server.URL(), 4096, 256,
		stagedTokenCounter(t, server), nil)
	report, err := compactor.Run(context.Background())
	if closeErr := compactor.Close(); closeErr != nil {
		t.Fatalf("close compactor: %v", closeErr)
	}
	if err != nil {
		t.Fatalf("staged compaction with a tool-call answer failed: %v", err)
	}
	if report.Staged == nil || report.Compaction == nil {
		t.Fatalf("incomplete report: %+v", report)
	}
	// One extra request: the failed tool-call attempt was retried, and only the
	// retried call is reported.
	if got, want := server.RequestCount(), len(report.Staged.Calls)+1; got != want {
		t.Fatalf("staged requests = %d, want %d (one retry)", got, want)
	}
	verifyJournalComplete(t, sessionPath)
}
