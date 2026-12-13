package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/memory"
	"github.com/linhome/lin/internal/mockllm"
)

// compactionTestSessionID is the synthetic session id used by the M6 tests.
const compactionTestSessionID = "session-m6-compaction-0001"

// syntheticTurn is one user/assistant exchange written by writeSyntheticSession.
type syntheticTurn struct {
	user      string
	assistant string
}

// writeSyntheticSession creates a stored session with the given turns and
// returns its journal path. Every row is a shape `lin chat` writes, so the
// replay and compaction paths run on realistic durable input.
func writeSyntheticSession(t *testing.T, home, workspace, sessionID string, turns []syntheticTurn) string {
	t.Helper()
	writer, err := journal.CreateSession(home, journal.SessionHeader{
		Type:        "session",
		ID:          sessionID,
		Cwd:         workspace,
		AgentPreset: DefaultAgentPreset,
	})
	if err != nil {
		t.Fatalf("create synthetic session: %v", err)
	}
	defer func() {
		if err := writer.Close(); err != nil {
			t.Fatalf("close synthetic session: %v", err)
		}
	}()
	if _, err := writer.Append(journal.Event{Type: "model/selection", Data: modelSelectionData{
		Provider: DefaultProvider, Model: DefaultModel, ReasoningEffort: gateway.EffortOff,
	}}); err != nil {
		t.Fatalf("append model selection: %v", err)
	}
	systemText := "SYSTEM PROMPT: workshop policy. " + strings.Repeat("Read before editing. ", 20)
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
					Content: []messageContentBlock{{Type: "text", Text: turn.user}},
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
						Role:    "assistant",
						Content: []messageContentBlock{{Type: "text", Text: turn.assistant}},
						Source:  messageSource{Kind: "model", Provider: DefaultProvider, Model: DefaultModel},
						ID:      fmt.Sprintf("assistant-%d", turnNumber),
					},
					Usage: &gateway.Usage{InputTokens: 200, OutputTokens: 40},
				},
				SurfaceOp: "append",
			},
			journal.Event{Type: "step/end", Data: stepData{Turn: turnNumber, Step: 1}},
			journal.Event{Type: "turn/end", Data: turnEndData{Turn: turnNumber, Reason: map[string]any{"kind": "completed"}}},
		)
		if _, err := writer.Append(rows...); err != nil {
			t.Fatalf("append synthetic turn %d: %v", turnNumber, err)
		}
	}
	return writer.Path()
}

// longTurns returns n turns with long text so compaction has a real span to
// shadow and the framed summary is genuinely smaller.
func longTurns(n int, marker string) []syntheticTurn {
	turns := make([]syntheticTurn, 0, n)
	for index := 0; index < n; index++ {
		prefix := fmt.Sprintf("TURN-%d-%s", index+1, marker)
		turns = append(turns, syntheticTurn{
			user:      prefix + ": " + strings.Repeat("alpha detail ", 60),
			assistant: fmt.Sprintf("acknowledged %s: ", prefix) + strings.Repeat("beta detail ", 60),
		})
	}
	return turns
}

// readJournalEvents loads every event row from a stored journal.
func readJournalEvents(t *testing.T, path string) []journal.RawEvent {
	t.Helper()
	_, events, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	return events
}

// eventTypeCounts counts rows by type.
func eventTypeCounts(events []journal.RawEvent) map[string]int {
	counts := make(map[string]int, len(events))
	for _, event := range events {
		counts[event.Type]++
	}
	return counts
}

// decodeEventData unmarshals one row's data into a generic map.
func decodeEventData(t *testing.T, event journal.RawEvent) map[string]any {
	t.Helper()
	var data map[string]any
	if err := json.Unmarshal(event.Data, &data); err != nil {
		t.Fatalf("decode %s data: %v", event.Type, err)
	}
	return data
}

// verifyJournalComplete asserts the journal passes the complete-journal gate.
func verifyJournalComplete(t *testing.T, path string) *journal.Journal {
	t.Helper()
	decoded, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true)
	if err != nil {
		t.Fatalf("journal verify failed: %v", err)
	}
	if decoded.TornStart != nil {
		t.Fatalf("journal has a torn tail at %d", *decoded.TornStart)
	}
	return decoded
}

// compactionIDs returns the compaction/start ids in order.
func compactionIDs(t *testing.T, events []journal.RawEvent) []string {
	t.Helper()
	ids := make([]string, 0, 2)
	for _, event := range events {
		if event.Type != "compaction/start" {
			continue
		}
		data := decodeEventData(t, event)
		id, _ := data["compactionId"].(string)
		ids = append(ids, id)
	}
	return ids
}

// requestMessages flattens one recorded model request's messages to text.
func requestMessages(t *testing.T, request mockllm.RecordedRequest) []string {
	t.Helper()
	rawMessages, ok := request.JSON["messages"].([]any)
	if !ok {
		t.Fatalf("request has no messages array: %+v", request.JSON)
	}
	messages := make([]string, 0, len(rawMessages))
	for _, raw := range rawMessages {
		message, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		var builder strings.Builder
		blocks, _ := message["content"].([]any)
		for _, rawBlock := range blocks {
			block, ok := rawBlock.(map[string]any)
			if !ok {
				continue
			}
			if text, ok := block["text"].(string); ok {
				builder.WriteString(text)
			}
			if content, ok := block["content"].([]any); ok {
				for _, nested := range content {
					if nestedBlock, ok := nested.(map[string]any); ok {
						if text, ok := nestedBlock["text"].(string); ok {
							builder.WriteString(text)
						}
					}
				}
			}
		}
		messages = append(messages, builder.String())
	}
	return messages
}

// journalContainsText reports whether any event payload contains needle.
func journalContainsText(events []journal.RawEvent, needle string) bool {
	for _, event := range events {
		if bytes.Contains(event.Data, []byte(needle)) {
			return true
		}
	}
	return false
}

// compactionTestServer scripts small generic model responses for auto runs.
func compactionTestServer(responses int) *mockllm.Server {
	scripted := make([]mockllm.Response, 0, responses)
	for index := 0; index < responses; index++ {
		scripted = append(scripted, mockllm.TextResponse(
			fmt.Sprintf("mock answer %d: %s", index+1, strings.Repeat("gamma note ", 6)),
			mockllm.Usage{Input: 100, Output: 10},
		))
	}
	return mockllm.NewServer(scripted...)
}

// TestSurfaceFoldShadowsReplacedRange proves the replay fold applies a
// compaction replacement: the checkpoint node takes the range's position, the
// retained tail follows it, and the shadowed rows stay in the log.
func TestSurfaceFoldShadowsReplacedRange(t *testing.T) {
	events := []journal.RawEvent{
		{Type: "turn/start", Seq: 0, Data: json.RawMessage(`{"turn":1}`)},
		{Type: "system/message", Seq: 1, Data: json.RawMessage(`{"turn":1,"step":1,"message":{"role":"system","content":[{"type":"text","text":"prompt"}],"source":{"kind":"system-prompt","sections":[]},"id":"s"}}`)},
		{Type: "user/message", Seq: 2, Data: json.RawMessage(`{"role":"user","content":[{"type":"text","text":"old question"}],"source":{"kind":"user"},"id":"u1"}`), SurfaceOp: json.RawMessage(`"append"`)},
		{Type: "assistant/message", Seq: 3, Data: json.RawMessage(`{"turn":1,"step":1,"message":{"role":"assistant","content":[{"type":"text","text":"old answer"}],"source":{"kind":"model","provider":"p","model":"m"},"id":"a1"}}`), SurfaceOp: json.RawMessage(`"append"`)},
		{Type: "user/message", Seq: 4, Data: json.RawMessage(`{"role":"user","content":[{"type":"text","text":"retained question"}],"source":{"kind":"user"},"id":"u2"}`), SurfaceOp: json.RawMessage(`"append"`)},
		{Type: "compaction/start", Seq: 5, Data: json.RawMessage(`{"compactionId":"c1","turn":null}`)},
		{Type: "compaction/summary", Seq: 6, Data: json.RawMessage(`{"compactionId":"c1","summary":[{"type":"text","text":"digest"}],"shadowedRange":{"start":2,"end":3},"shadowedSeqs":[2,3],"shadowedTokenCount":10,"provider":"p","model":"m"}`)},
		{Type: "user/message", Seq: 7, Data: json.RawMessage(`{"role":"user","content":[{"type":"text","text":"checkpoint text"}],"source":{"kind":"compact-checkpoint","compactionId":"c1"},"id":"cp"}`), SurfaceOp: json.RawMessage(`{"op":"replace","startSeq":2,"endSeq":3}`), SourceEventSeqs: []int64{5, 6, 2, 3}},
		{Type: "compaction/end", Seq: 8, Data: json.RawMessage(`{"compactionId":"c1","turn":null}`)},
	}
	state, err := replayEvents(events)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if state.openCompaction != nil {
		t.Fatalf("compaction bracket left open")
	}
	if state.compactionCount != 1 {
		t.Fatalf("compaction count = %d, want 1", state.compactionCount)
	}
	if len(state.surface) != 3 {
		t.Fatalf("surface nodes = %d, want 3 (system, checkpoint, retained): %+v", len(state.surface), state.surface)
	}
	if state.surface[0].Seq != 1 || state.surface[1].Seq != 7 || state.surface[2].Seq != 4 {
		t.Fatalf("surface order = %d,%d,%d; want 1,7,4", state.surface[0].Seq, state.surface[1].Seq, state.surface[2].Seq)
	}
	if len(state.messages) != 2 {
		t.Fatalf("messages = %d, want 2 (checkpoint + retained)", len(state.messages))
	}
	if state.messages[0].Content[0].Text != "checkpoint text" || state.messages[1].Content[0].Text != "retained question" {
		t.Fatalf("projected messages = %+v", state.messages)
	}
}

// TestEstimateMatchesDSHFixedHeuristic pins the token estimator to the shipped
// fixed-density rules (four characters per token, four tokens per block and per
// role, tool-call by name plus arguments).
func TestEstimateMatchesDSHFixedHeuristic(t *testing.T) {
	cases := []struct {
		name   string
		tokens int
		want   int
	}{
		{"text 8 chars", estimateTextBlock("abcdefgh"), 2 + 4},
		{"text 9 chars rounds up", estimateTextBlock("abcdefghi"), 3 + 4},
		{"cjk is one js unit per rune", estimateTextBlock("上下文压缩"), 2 + 4},
		{"tool call prices name and arguments", estimateContentBlocks([]messageContentBlock{{Type: "tool-call", Name: "read", Arguments: "{}"}}), 1 + 1 + 4},
		{"role framing", estimateContentBlocks([]messageContentBlock{{Type: "text", Text: "abcd"}}) + roleOverhead, 1 + 4 + 4},
	}
	for _, testCase := range cases {
		if testCase.tokens != testCase.want {
			t.Fatalf("%s: %d, want %d", testCase.name, testCase.tokens, testCase.want)
		}
	}
	if got := estimateSystemPrompt(""); got != 0 {
		t.Fatalf("empty system prompt = %d, want 0", got)
	}
}

// TestManualCompactionWritesDSHContract is the M6 acceptance test: a stored
// long session is compacted through the gateway with a mock summary; the
// journal gains the full DSH compaction sequence; the journal still verifies;
// the resumed request carries the checkpoint plus the retained tail exactly
// once; and a resume adds no duplicate compaction.
func TestManualCompactionWritesDSHContract(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("Earlier turns: the user asked for alpha detail and the assistant acknowledged beta detail. Decisions: keep the workshop marker. Next: continue the task.", mockllm.Usage{Input: 400, Output: 60}),
		mockllm.TextResponse("continuing after compaction", mockllm.Usage{Input: 120, Output: 10}),
	)
	defer server.Close()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	turns := longTurns(6, "MARKER")
	sessionPath := writeSyntheticSession(t, home, workspace, compactionTestSessionID, turns)
	beforeState, err := replayEvents(readJournalEvents(t, sessionPath))
	if err != nil {
		t.Fatalf("replay before: %v", err)
	}
	beforeRowCount := len(readJournalEvents(t, sessionPath))

	compactor, err := NewCompactor(CompactOptions{
		Home:      home,
		Workspace: workspace,
		SessionID: compactionTestSessionID,
		Provider:  DefaultProvider,
		Model:     DefaultModel,
		BaseURL:   server.URL(),
		APIKey:    "test-key",
		Effort:    gateway.EffortOff,
		Budget: BudgetSpec{
			Window:         4096,
			ReservedOutput: 128,
			HeadroomTokens: 64,
			RetainTokens:   120,
		},
		SummaryMaxTokens: 256,
	})
	if err != nil {
		t.Fatalf("new compactor: %v", err)
	}
	report, err := compactor.Run(context.Background())
	closeErr := compactor.Close()
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if closeErr != nil {
		t.Fatalf("close compactor: %v", closeErr)
	}
	if report.NoOp {
		t.Fatalf("manual compaction no-oped: %s", report.NoOpReason)
	}
	if report.Compaction == nil || report.RestorePoint == nil || report.Selection == nil {
		t.Fatalf("incomplete report: %+v", report)
	}
	if len(beforeState.surface) < 10 {
		t.Fatalf("synthetic session too small to compact: %d surface nodes", len(beforeState.surface))
	}
	if server.RequestCount() != 1 {
		t.Fatalf("summarization requests = %d, want 1", server.RequestCount())
	}
	summaryRequest := server.Request(0)
	if requestSystem(t, summaryRequest) == "" {
		t.Fatalf("summarization request has no system prompt")
	}
	wireMessages := requestMessages(t, summaryRequest)
	if len(wireMessages) == 0 {
		t.Fatalf("summarization request has no messages")
	}
	if last := wireMessages[len(wireMessages)-1]; !strings.Contains(last, "CONTEXT CHECKPOINT COMPACTION") {
		t.Fatalf("summarization instruction missing from the last message: %s", last)
	}

	decoded := verifyJournalComplete(t, sessionPath)
	if decoded.EventCount != int64(beforeRowCount+4) {
		t.Fatalf("event count = %d, want %d", decoded.EventCount, beforeRowCount+4)
	}
	events := readJournalEvents(t, sessionPath)
	counts := eventTypeCounts(events)
	for _, eventType := range []string{"compaction/start", "compaction/summary", "compaction/end"} {
		if counts[eventType] != 1 {
			t.Fatalf("%s rows = %d, want 1", eventType, counts[eventType])
		}
	}
	if counts["user/message"] != len(turns)+1 {
		t.Fatalf("user/message rows = %d, want %d (one checkpoint)", counts["user/message"], len(turns)+1)
	}
	assertCompactionRowShapes(t, events, report.Compaction)
	if !journalContainsText(events, "TURN-1-MARKER") {
		t.Fatalf("shadowed original turn row was lost from the log")
	}

	// Resume: the next request carries the compacted surface exactly once.
	runner, err := New(Config{
		Home:      home,
		Workspace: workspace,
		Model:     DefaultModel,
		Provider:  DefaultProvider,
		BaseURL:   server.URL(),
		APIKey:    "test-key",
		Effort:    gateway.EffortOff,
		MaxTokens: 128,
		MaxSteps:  4,
		SessionID: compactionTestSessionID,
		Sink:      NewJSONSink(&bytes.Buffer{}),
	})
	if err != nil {
		t.Fatalf("resume runner: %v", err)
	}
	wantSurface := report.Selection.RetainedTailNodes + 2
	if len(runner.state.surface) != wantSurface {
		t.Fatalf("resumed surface nodes = %d, want %d", len(runner.state.surface), wantSurface)
	}
	if runner.state.compactionCount != 1 {
		t.Fatalf("resumed compaction count = %d, want 1", runner.state.compactionCount)
	}
	outcome := runner.RunTurn(context.Background(), "continue the task")
	if outcome.Err != nil || !outcome.Completed {
		t.Fatalf("resumed turn failed: %+v", outcome)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("close runner: %v", err)
	}
	if server.RequestCount() != 2 {
		t.Fatalf("requests = %d, want 2 (summary + resumed turn)", server.RequestCount())
	}
	resumedMessages := requestMessages(t, server.Request(1))
	if len(resumedMessages) == 0 || !strings.Contains(resumedMessages[0], "<compacted-summary>") {
		t.Fatalf("resumed request does not start with the checkpoint: %+v", resumedMessages)
	}
	joined := strings.Join(resumedMessages, "\n")
	if strings.Contains(joined, "TURN-1-MARKER") {
		t.Fatalf("resumed request still carries a shadowed message")
	}
	if strings.Count(joined, "<compacted-summary>") != 1 {
		t.Fatalf("resumed request carries %d checkpoints, want 1", strings.Count(joined, "<compacted-summary>"))
	}
	afterResumeEvents := readJournalEvents(t, sessionPath)
	if ids := compactionIDs(t, afterResumeEvents); len(ids) != 1 {
		t.Fatalf("compaction brackets after resume = %d, want 1", len(ids))
	}
	if len(afterResumeEvents) <= len(events) {
		t.Fatalf("resume did not append its turn rows (%d -> %d)", len(events), len(afterResumeEvents))
	}
	verifyJournalComplete(t, sessionPath)
}

// TestCompactThresholdGate proves the threshold-gated policy writes nothing
// below the pressure threshold and compacts above it.
func TestCompactThresholdGate(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("threshold summary of the tested span, long enough to be smaller than the shadowed content", mockllm.Usage{Input: 100, Output: 20}),
	)
	defer server.Close()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	sessionPath := writeSyntheticSession(t, home, workspace, compactionTestSessionID, longTurns(4, "GATE"))
	beforeRows := len(readJournalEvents(t, sessionPath))
	baseOptions := CompactOptions{
		Home:             home,
		Workspace:        workspace,
		SessionID:        compactionTestSessionID,
		Provider:         DefaultProvider,
		Model:            DefaultModel,
		BaseURL:          server.URL(),
		APIKey:           "test-key",
		Effort:           gateway.EffortOff,
		ThresholdGated:   true,
		SummaryMaxTokens: 256,
	}
	// Below threshold: a huge window means the estimate never reaches the gate.
	below := baseOptions
	below.Budget = BudgetSpec{Window: 1048576, ReservedOutput: 128, HeadroomTokens: 1000}
	compactor, err := NewCompactor(below)
	if err != nil {
		t.Fatalf("new compactor (below): %v", err)
	}
	report, err := compactor.Run(context.Background())
	if err != nil {
		t.Fatalf("gated compact (below): %v", err)
	}
	if err := compactor.Close(); err != nil {
		t.Fatalf("close (below): %v", err)
	}
	if !report.NoOp {
		t.Fatalf("expected a no-op below threshold, got %+v", report)
	}
	if server.RequestCount() != 0 {
		t.Fatalf("no-op made %d model calls", server.RequestCount())
	}
	if after := len(readJournalEvents(t, sessionPath)); after != beforeRows {
		t.Fatalf("no-op wrote %d rows", after-beforeRows)
	}
	// Above threshold: a small window makes the estimate exceed the gate.
	above := baseOptions
	above.Budget = BudgetSpec{Window: 600, ReservedOutput: 64, HeadroomTokens: 0, ThresholdRatio: 0.5, RetainRatio: 0.05}
	compactor, err = NewCompactor(above)
	if err != nil {
		t.Fatalf("new compactor (above): %v", err)
	}
	report, err = compactor.Run(context.Background())
	if err != nil {
		t.Fatalf("gated compact (above): %v", err)
	}
	if err := compactor.Close(); err != nil {
		t.Fatalf("close (above): %v", err)
	}
	if report.NoOp || report.Compaction == nil {
		t.Fatalf("expected a compaction above threshold, got %+v", report)
	}
	if server.RequestCount() != 1 {
		t.Fatalf("summarization requests = %d, want 1", server.RequestCount())
	}
	verifyJournalComplete(t, sessionPath)
}

// TestManualCompactionKeepsMinimalTailByDefault pins the manual/default policy:
// like DSH compactNow, a manual run with no retain policy keeps only the
// minimal safe tail (one node), while the configured policy still validates.
func TestManualCompactionKeepsMinimalTailByDefault(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("minimal-tail summary of the compacted span, long enough to be smaller", mockllm.Usage{Input: 100, Output: 20}),
	)
	defer server.Close()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	sessionPath := writeSyntheticSession(t, home, workspace, compactionTestSessionID, longTurns(5, "TAIL"))
	compactor, err := NewCompactor(CompactOptions{
		Home:      home,
		Workspace: workspace,
		SessionID: compactionTestSessionID,
		Provider:  DefaultProvider,
		Model:     DefaultModel,
		BaseURL:   server.URL(),
		APIKey:    "test-key",
		Effort:    gateway.EffortOff,
		Budget: BudgetSpec{
			Window: 4096, ReservedOutput: 128, HeadroomTokens: 64,
		},
		SummaryMaxTokens: 256,
	})
	if err != nil {
		t.Fatalf("new compactor: %v", err)
	}
	report, err := compactor.Run(context.Background())
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if err := compactor.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if report.Selection == nil {
		t.Fatalf("no selection in report")
	}
	if report.Selection.RetainTokens != 0 {
		t.Fatalf("manual selection retain tokens = %d, want 0", report.Selection.RetainTokens)
	}
	if report.Selection.RetainedTailNodes != 1 {
		t.Fatalf("manual selection retained %d nodes, want the minimal safe tail (1)", report.Selection.RetainedTailNodes)
	}
	verifyJournalComplete(t, sessionPath)
}

// TestCompactionRecoversTornTransaction proves a crash between the start marker
// and the replacement is repaired on the next run and a torn tail still leaves
// the journal complete.
func TestCompactionRecoversTornTransaction(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("recovered summary of the earlier compacted span, long enough to be smaller than the span", mockllm.Usage{Input: 100, Output: 20}),
	)
	defer server.Close()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	sessionPath := writeSyntheticSession(t, home, workspace, compactionTestSessionID, longTurns(6, "CRASH"))

	// Crash simulation: the opening marker landed, then the process died.
	writer, err := journal.OpenSession(home, compactionTestSessionID)
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	if _, err := writer.Append(journal.Event{
		Type: "compaction/start",
		Data: map[string]any{"compactionId": "orphan-0001", "turn": nil},
	}); err != nil {
		t.Fatalf("append orphan start: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close orphan writer: %v", err)
	}
	// A torn final frame as well: the reader repairs it on open.
	appendBytes(t, sessionPath, []byte{0x28, 0xb5, 0x2f, 0xfd, 0x00, 0x01, 0x02})

	compactor, err := NewCompactor(CompactOptions{
		Home:      home,
		Workspace: workspace,
		SessionID: compactionTestSessionID,
		Provider:  DefaultProvider,
		Model:     DefaultModel,
		BaseURL:   server.URL(),
		APIKey:    "test-key",
		Effort:    gateway.EffortOff,
		Budget: BudgetSpec{
			Window: 4096, ReservedOutput: 128, HeadroomTokens: 64, RetainTokens: 120,
		},
		SummaryMaxTokens: 256,
	})
	if err != nil {
		t.Fatalf("new compactor: %v", err)
	}
	report, err := compactor.Run(context.Background())
	if err != nil {
		t.Fatalf("compact after crash: %v", err)
	}
	if err := compactor.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if report.Recovered == nil || report.Recovered.CompactionID != "orphan-0001" {
		t.Fatalf("interrupted bracket not recovered: %+v", report.Recovered)
	}
	if report.Recovered.Action != "aborted" {
		t.Fatalf("recovery action = %q, want aborted", report.Recovered.Action)
	}
	if report.Compaction == nil {
		t.Fatalf("run did not compact after recovery")
	}
	decoded := verifyJournalComplete(t, sessionPath)
	events := readJournalEvents(t, sessionPath)
	counts := eventTypeCounts(events)
	if counts["compaction/start"] != 2 {
		t.Fatalf("start rows = %d, want 2 (orphan + new)", counts["compaction/start"])
	}
	if counts["compaction/end"] != 2 {
		t.Fatalf("end rows = %d, want 2 (failed orphan + successful)", counts["compaction/end"])
	}
	var endErrors int
	for _, event := range events {
		if event.Type != "compaction/end" {
			continue
		}
		if _, present := decodeEventData(t, event)["error"]; present {
			endErrors++
		}
	}
	if endErrors != 1 {
		t.Fatalf("failed close rows = %d, want 1", endErrors)
	}
	if decoded.EventCount != int64(len(events)) {
		t.Fatalf("verified event count mismatch")
	}
}

// TestAutoCompactionFiresAtTurnBoundary proves the automatic policy runs the
// same transaction at a turn boundary once the threshold is reached, and the
// next request carries the compacted surface.
func TestAutoCompactionFiresAtTurnBoundary(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	server := compactionTestServer(12)
	defer server.Close()
	runner, err := New(Config{
		Home:      home,
		Workspace: workspace,
		Model:     DefaultModel,
		Provider:  DefaultProvider,
		BaseURL:   server.URL(),
		APIKey:    "test-key",
		Effort:    gateway.EffortOff,
		MaxTokens: 128,
		MaxSteps:  4,
		Compact: &CompactConfig{
			Auto:             true,
			Window:           1200,
			HeadroomTokens:   32,
			RetainRatio:      0.05,
			MaxSummaryTokens: 256,
		},
		Sink: NewJSONSink(&bytes.Buffer{}),
	})
	if err != nil {
		t.Fatalf("new runner: %v", err)
	}
	defer runner.Close()
	prompt := strings.Repeat("alpha detail ", 110)
	fired := false
	for turn := 1; turn <= 8; turn++ {
		if outcome := runner.RunTurn(context.Background(), fmt.Sprintf("REQUEST-%d %s", turn, prompt)); outcome.Err != nil {
			t.Fatalf("turn %d: %v", turn, outcome.Err)
		}
		if runner.state.compactionCount > 0 {
			fired = true
			break
		}
	}
	if !fired {
		t.Fatalf("auto compaction never fired")
	}
	events := readJournalEvents(t, runner.SessionPath())
	counts := eventTypeCounts(events)
	if counts["compaction/start"] != 1 || counts["compaction/end"] != 1 || counts["compaction/summary"] != 1 {
		t.Fatalf("auto compaction rows = %v, want exactly one bracket", counts)
	}
	if runner.state.compactionCount != 1 {
		t.Fatalf("state compaction count = %d, want 1", runner.state.compactionCount)
	}
	requests := server.Requests()
	summaryIndex := -1
	for index, request := range requests {
		messages := requestMessages(t, request)
		if len(messages) > 0 && strings.Contains(messages[len(messages)-1], "CONTEXT CHECKPOINT COMPACTION") {
			summaryIndex = index
			break
		}
	}
	if summaryIndex < 0 {
		t.Fatalf("no summarization request was made")
	}
	if summaryIndex+1 >= len(requests) {
		t.Fatalf("no request followed the summarization call")
	}
	afterMessages := requestMessages(t, requests[summaryIndex+1])
	if len(afterMessages) == 0 || !strings.Contains(afterMessages[0], "<compacted-summary>") {
		t.Fatalf("post-compaction request has no checkpoint: %+v", afterMessages)
	}
	verifyJournalComplete(t, runner.SessionPath())
}

// TestAutoCompactionAboveThresholdOnly proves the threshold controls the policy:
// the same conversation with a huge window never compacts on its own.
func TestAutoCompactionAboveThresholdOnly(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	server := compactionTestServer(6)
	defer server.Close()
	runner, err := New(Config{
		Home:      home,
		Workspace: workspace,
		Model:     DefaultModel,
		Provider:  DefaultProvider,
		BaseURL:   server.URL(),
		APIKey:    "test-key",
		Effort:    gateway.EffortOff,
		MaxTokens: 128,
		MaxSteps:  4,
		Compact: &CompactConfig{
			Auto:           true,
			Window:         1048576,
			HeadroomTokens: 65536,
		},
		Sink: NewJSONSink(&bytes.Buffer{}),
	})
	if err != nil {
		t.Fatalf("new runner: %v", err)
	}
	defer runner.Close()
	prompt := strings.Repeat("alpha detail ", 110)
	for turn := 1; turn <= 3; turn++ {
		if outcome := runner.RunTurn(context.Background(), fmt.Sprintf("REQUEST-%d %s", turn, prompt)); outcome.Err != nil {
			t.Fatalf("turn %d: %v", turn, outcome.Err)
		}
	}
	events := readJournalEvents(t, runner.SessionPath())
	if counts := eventTypeCounts(events); counts["compaction/start"] != 0 {
		t.Fatalf("compaction fired below the threshold: %v", counts)
	}
	if runner.state.compactionCount != 0 {
		t.Fatalf("state compaction count = %d, want 0", runner.state.compactionCount)
	}
}

// TestAutoCompactionKeepsMemoryInjection proves the living-memory block survives
// compaction: it is part of the system prompt in the summarization call and in
// every later turn request, and it never leaks into the compacted surface.
func TestAutoCompactionKeepsMemoryInjection(t *testing.T) {
	memoryPath := createMemoryFixture(t, []memory.WriteOptions{{
		Type:      "fact",
		Title:     "lin memory anchor",
		Content:   "MEMORY-ANCHOR-MARKER: the workshop keeps this fact across compaction.",
		Space:     "global",
		Essential: true,
	}})
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	server := compactionTestServer(12)
	defer server.Close()
	runner, err := New(Config{
		Home:      home,
		Workspace: workspace,
		Model:     DefaultModel,
		Provider:  DefaultProvider,
		BaseURL:   server.URL(),
		APIKey:    "test-key",
		Effort:    gateway.EffortOff,
		MaxTokens: 128,
		MaxSteps:  4,
		Memory: &MemoryConfig{
			Path:           memoryPath,
			InjectMaxBytes: 4096,
		},
		Compact: &CompactConfig{
			Auto:             true,
			Window:           1200,
			HeadroomTokens:   32,
			RetainRatio:      0.05,
			MaxSummaryTokens: 256,
		},
		Sink: NewJSONSink(&bytes.Buffer{}),
	})
	if err != nil {
		t.Fatalf("new runner: %v", err)
	}
	defer runner.Close()
	prompt := strings.Repeat("gamma detail ", 110)
	fired := false
	for turn := 1; turn <= 8; turn++ {
		if outcome := runner.RunTurn(context.Background(), fmt.Sprintf("MEM-REQUEST-%d %s", turn, prompt)); outcome.Err != nil {
			t.Fatalf("turn %d: %v", turn, outcome.Err)
		}
		if runner.state.compactionCount > 0 {
			fired = true
			break
		}
	}
	if !fired {
		t.Fatalf("auto compaction never fired")
	}
	requests := server.Requests()
	summaryIndex := -1
	for index, request := range requests {
		messages := requestMessages(t, request)
		if len(messages) > 0 && strings.Contains(messages[len(messages)-1], "CONTEXT CHECKPOINT COMPACTION") {
			summaryIndex = index
			break
		}
	}
	if summaryIndex < 0 {
		t.Fatalf("no summarization request was made")
	}
	for index := 1; index < len(requests); index++ {
		if system := requestSystem(t, requests[index]); !strings.Contains(system, "MEMORY-ANCHOR-MARKER") {
			t.Fatalf("request %d lost the living-memory injection", index)
		}
	}
	state, err := replayEvents(readJournalEvents(t, runner.SessionPath()))
	if err != nil {
		t.Fatalf("replay after auto compaction: %v", err)
	}
	for _, node := range state.surface {
		if len(node.Message.Content) == 0 {
			continue
		}
		if strings.Contains(node.Message.Content[0].Text, "MEMORY-ANCHOR-MARKER") {
			t.Fatalf("memory injection leaked into the compacted surface")
		}
	}
}

// TestManualCompactionRestorePointRollback proves the pre-compaction snapshot is
// verified and can roll the session back to its exact pre-compaction artifacts.
func TestManualCompactionRestorePointRollback(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("summary of the compacted span with enough text to be smaller than the shadowed content", mockllm.Usage{Input: 100, Output: 20}),
	)
	defer server.Close()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	sessionPath := writeSyntheticSession(t, home, workspace, compactionTestSessionID, longTurns(5, "ROLLBACK"))
	preCompactionBytes, err := os.ReadFile(sessionPath)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	compactor, err := NewCompactor(CompactOptions{
		Home:      home,
		Workspace: workspace,
		SessionID: compactionTestSessionID,
		Provider:  DefaultProvider,
		Model:     DefaultModel,
		BaseURL:   server.URL(),
		APIKey:    "test-key",
		Effort:    gateway.EffortOff,
		Budget: BudgetSpec{
			Window: 4096, ReservedOutput: 128, HeadroomTokens: 64, RetainTokens: 120,
		},
		SummaryMaxTokens: 256,
	})
	if err != nil {
		t.Fatalf("new compactor: %v", err)
	}
	report, err := compactor.Run(context.Background())
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if err := compactor.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	point := report.RestorePoint
	if point == nil {
		t.Fatalf("no restore point in report")
	}
	if err := verifyRestorePoint(point.Dir); err != nil {
		t.Fatalf("restore point does not verify: %v", err)
	}
	if _, err := os.Stat(filepath.Join(point.Dir, restorePointManifestName)); err != nil {
		t.Fatalf("manifest missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(point.Dir, restorePointManifestHashName)); err != nil {
		t.Fatalf("manifest hash missing: %v", err)
	}
	if snapshotBytes, err := os.ReadFile(point.JournalPath); err != nil || string(snapshotBytes) != string(preCompactionBytes) {
		t.Fatalf("snapshot journal is not the byte-identical pre-compaction journal (err %v)", err)
	}
	postCompactionBytes, err := os.ReadFile(sessionPath)
	if err != nil {
		t.Fatalf("read compacted journal: %v", err)
	}
	if string(postCompactionBytes) == string(preCompactionBytes) {
		t.Fatalf("compaction did not change the journal")
	}
	if err := restorePointRollback(point.Dir, sessionPath, home); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	rolledBack, err := os.ReadFile(sessionPath)
	if err != nil {
		t.Fatalf("read rolled back journal: %v", err)
	}
	if string(rolledBack) != string(preCompactionBytes) {
		t.Fatalf("rolled back journal is not byte-identical to the pre-compaction journal")
	}
	verifyJournalComplete(t, sessionPath)
	state, err := replayEvents(readJournalEvents(t, sessionPath))
	if err != nil {
		t.Fatalf("replay rolled back journal: %v", err)
	}
	if state.compactionCount != 0 || state.openCompaction != nil {
		t.Fatalf("rolled back journal still has compaction state")
	}
}

// TestCompactRefusesLivePaths proves the restore point refuses a journal outside
// the workshop home (the live-path rule at the snapshot boundary).
func TestCompactRefusesLivePaths(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	sessionPath := writeSyntheticSession(t, home, workspace, compactionTestSessionID, longTurns(2, "SAFE"))
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := createRestorePoint(restorePointOptions{
		home: home, journalPath: sessionPath, sessionID: compactionTestSessionID,
		label: restorePointLabelPreCompaction,
	}); err != nil {
		t.Fatalf("restore point for a workshop journal failed: %v", err)
	}
	if _, err := createRestorePoint(restorePointOptions{
		home: outside, journalPath: sessionPath, sessionID: compactionTestSessionID,
		label: restorePointLabelPreCompaction,
	}); err == nil {
		t.Fatalf("restore point accepted a journal outside its home")
	}
}

// assertCompactionRowShapes validates the durable rows against the shipped DSH
// v4 compaction contract (packages/compaction/compaction/src/types.ts and
// packages/session/session-format-v3-to-v4/src/relationships.ts).
func assertCompactionRowShapes(t *testing.T, events []journal.RawEvent, outcome *CompactionOutcome) {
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
	if startRow.Seq != outcome.StartSeq || summaryRow.Seq != outcome.SummarySeq || replacementRow.Seq != outcome.ReplacementSeq || endRow.Seq != outcome.EndSeq {
		t.Fatalf("row seqs do not match the reported outcome")
	}
	startData := decodeEventData(t, *startRow)
	if startData["compactionId"] != outcome.CompactionID {
		t.Fatalf("start compactionId = %v", startData["compactionId"])
	}
	if value, present := startData["turn"]; !present || value != nil {
		t.Fatalf("standalone compaction/start turn must be null, got %v (present %v)", value, present)
	}
	if startRow.SurfaceOp != nil || startRow.SourceEventSeqs != nil {
		t.Fatalf("compaction/start must be log-only")
	}

	summaryData := decodeEventData(t, *summaryRow)
	if summaryData["compactionId"] != outcome.CompactionID {
		t.Fatalf("summary compactionId mismatch")
	}
	if summaryData["provider"] != DefaultProvider || summaryData["model"] != DefaultModel {
		t.Fatalf("summary route = %v/%v", summaryData["provider"], summaryData["model"])
	}
	shadowedRange, ok := summaryData["shadowedRange"].(map[string]any)
	if !ok {
		t.Fatalf("summary shadowedRange missing")
	}
	startSeq, _ := shadowedRange["start"].(float64)
	endSeq, _ := shadowedRange["end"].(float64)
	if startSeq != float64(outcome.ShadowedRange[0]) || endSeq != float64(outcome.ShadowedRange[1]) {
		t.Fatalf("shadowedRange = %v..%v, want %v", startSeq, endSeq, outcome.ShadowedRange)
	}
	shadowed, ok := summaryData["shadowedSeqs"].([]any)
	if !ok || len(shadowed) != len(outcome.ShadowedSeqs) {
		t.Fatalf("shadowedSeqs = %v", summaryData["shadowedSeqs"])
	}
	tokenCount, _ := summaryData["shadowedTokenCount"].(float64)
	if int(tokenCount) != outcome.ShadowedTokenCount {
		t.Fatalf("shadowedTokenCount = %v, want %d", tokenCount, outcome.ShadowedTokenCount)
	}
	summaryBlocks, ok := summaryData["summary"].([]any)
	if !ok || len(summaryBlocks) == 0 {
		t.Fatalf("summary content missing")
	}
	if _, present := summaryData["rawOutput"]; !present {
		t.Fatalf("rawOutput missing from compaction/summary")
	}
	if _, present := summaryData["usage"]; !present {
		t.Fatalf("usage missing from compaction/summary")
	}
	if summaryRow.SurfaceOp != nil {
		t.Fatalf("compaction/summary must be log-only")
	}

	var replacementData userEventData
	if err := json.Unmarshal(replacementRow.Data, &replacementData); err != nil {
		t.Fatalf("decode checkpoint: %v", err)
	}
	if replacementData.Role != "user" || replacementData.Source.Kind != "compact-checkpoint" {
		t.Fatalf("checkpoint role/source = %q/%q", replacementData.Role, replacementData.Source.Kind)
	}
	if replacementData.Source.CompactionID != outcome.CompactionID {
		t.Fatalf("checkpoint compactionId = %q", replacementData.Source.CompactionID)
	}
	replacementText := textOfDurableBlocks(replacementData.Content)
	if !strings.Contains(replacementText, "<compacted-summary>") || !strings.Contains(replacementText, summaryTextBlockText(t, summaryBlocks)) {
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
	if surfaceOp.Op != "replace" || surfaceOp.StartSeq != outcome.ShadowedRange[0] || surfaceOp.EndSeq != outcome.ShadowedRange[1] {
		t.Fatalf("surfaceOp = %+v", surfaceOp)
	}
	for _, shadowedSeq := range outcome.ShadowedSeqs {
		if !containsSeq(replacementRow.SourceEventSeqs, shadowedSeq) {
			t.Fatalf("checkpoint sourceEventSeqs omit shadowed seq %d", shadowedSeq)
		}
	}
	if !containsSeq(replacementRow.SourceEventSeqs, outcome.StartSeq) || !containsSeq(replacementRow.SourceEventSeqs, outcome.SummarySeq) {
		t.Fatalf("checkpoint sourceEventSeqs omit the bracket rows")
	}

	endData := decodeEventData(t, *endRow)
	if endData["compactionId"] != outcome.CompactionID {
		t.Fatalf("end compactionId mismatch")
	}
	if value, present := endData["turn"]; !present || value != nil {
		t.Fatalf("standalone compaction/end turn must be null")
	}
	if _, present := endData["error"]; present {
		t.Fatalf("successful compaction/end carries an error")
	}
}

// summaryTextBlockText returns the concatenated text of decoded summary blocks.
func summaryTextBlockText(t *testing.T, blocks []any) string {
	t.Helper()
	var builder strings.Builder
	for _, value := range blocks {
		block, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if text, ok := block["text"].(string); ok {
			builder.WriteString(text)
		}
	}
	return builder.String()
}

// containsSeq reports whether seqs contains value.
func containsSeq(seqs []int64, value int64) bool {
	for _, seq := range seqs {
		if seq == value {
			return true
		}
	}
	return false
}
