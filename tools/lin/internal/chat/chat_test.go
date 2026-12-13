package chat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/mockllm"
)

const testSessionID = "session-chat-test-0001"

func baseConfig(t *testing.T, serverURL string, sink Sink) Config {
	t.Helper()
	home := t.TempDir()
	return Config{
		Home:      home,
		Workspace: filepath.Join(home, "workspace"),
		Model:     "deepseek-flash",
		BaseURL:   serverURL,
		APIKey:    "test-key",
		Effort:    gateway.EffortHigh,
		MaxTokens: 4096,
		MaxSteps:  8,
		SessionID: testSessionID,
		Sink:      sink,
	}
}

func startRunner(t *testing.T, config Config) (*Runner, *bytes.Buffer) {
	t.Helper()
	output := &bytes.Buffer{}
	if config.Sink == nil {
		config.Sink = NewJSONSink(output)
	}
	runner, err := New(config)
	if err != nil {
		t.Fatalf("new runner: %v", err)
	}
	t.Cleanup(func() {
		if err := runner.Close(); err != nil {
			t.Errorf("close runner: %v", err)
		}
	})
	return runner, output
}

// ndjson parses the sink's output into JSON objects.
func ndjson(t *testing.T, text string) []map[string]any {
	t.Helper()
	var events []map[string]any
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(make([]byte, 0, 64<<10), 32<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("stdout line is not JSON: %v\nline: %s", err, line)
		}
		events = append(events, event)
	}
	return events
}

func eventTypes(events []map[string]any) []string {
	types := make([]string, len(events))
	for index, event := range events {
		types[index] = event["type"].(string)
	}
	return types
}

func TestFullTurnWritesValidJournalAndProjectsJSON(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.ToolCallResponse("I should print the marker.", []mockllm.ToolCall{{
			ID:        "call_1",
			Name:      "pwsh",
			Arguments: `{"command":"Write-Output M1_TOOL_MARKER","description":"Print the workshop marker."}`,
		}}, mockllm.Usage{Input: 12, Output: 5, CacheRead: 100, CacheWrite: 7}),
		mockllm.ThinkingTextResponse("The shell printed the marker.", "The workshop shell printed M1_TOOL_MARKER.", "sig-step2", mockllm.Usage{Input: 20, Output: 9}),
	)
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	runner, output := startRunner(t, config)

	outcome := runner.RunTurn(context.Background(), "Print the marker with the read-only shell.")
	if outcome.Err != nil {
		t.Fatalf("turn failed: %v", outcome.Err)
	}
	if !outcome.Completed {
		t.Fatalf("turn not completed: %+v", outcome)
	}
	if outcome.Text != "The workshop shell printed M1_TOOL_MARKER." {
		t.Fatalf("answer = %q", outcome.Text)
	}
	path := runner.SessionPath()
	sessionID := runner.SessionID()
	if err := runner.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// The JSON stream follows the headless contract shape and order.
	events := ndjson(t, output.String())
	wantTypes := []string{
		"session", "status", "status", "thinking", "tool_call", "tool_result",
		"status", "status", "thinking", "text", "status", "status", "final",
	}
	if got := eventTypes(events); strings.Join(got, ",") != strings.Join(wantTypes, ",") {
		t.Fatalf("event types = %v\nwant %v", got, wantTypes)
	}
	if events[0]["sessionId"] != sessionID {
		t.Fatalf("session event = %+v", events[0])
	}
	if events[1]["phase"] != "turn_start" || events[1]["turn"] != float64(1) {
		t.Fatalf("turn_start = %+v", events[1])
	}
	if events[2]["phase"] != "step_start" || events[2]["step"] != float64(1) {
		t.Fatalf("step_start = %+v", events[2])
	}
	if events[3]["text"] != "I should print the marker." {
		t.Fatalf("thinking event = %+v", events[3])
	}
	call := events[4]
	if call["tool"] != "pwsh" || call["callId"] != "call_1" {
		t.Fatalf("tool_call = %+v", call)
	}
	input := call["input"].(map[string]any)
	if input["command"] != "Write-Output M1_TOOL_MARKER" {
		t.Fatalf("tool_call input = %+v", input)
	}
	result := events[5]
	if result["status"] != "completed" || !strings.Contains(result["result"].(string), "M1_TOOL_MARKER") {
		t.Fatalf("tool_result = %+v", result)
	}
	stepEnd := events[6]
	if stepEnd["phase"] != "step_end" {
		t.Fatalf("step_end = %+v", stepEnd)
	}
	usage := stepEnd["usage"].(map[string]any)
	if usage["inputTokens"] != float64(12) || usage["cacheReadTokens"] != float64(100) {
		t.Fatalf("step usage = %+v", usage)
	}
	if events[9]["text"] != "The workshop shell printed M1_TOOL_MARKER." {
		t.Fatalf("text event = %+v", events[9])
	}
	turnEnd := events[11]
	if turnEnd["reason"].(map[string]any)["kind"] != "completed" {
		t.Fatalf("turn_end = %+v", turnEnd)
	}
	final := events[12]
	if final["reason"].(map[string]any)["kind"] != "completed" {
		t.Fatalf("final reason = %+v", final["reason"])
	}
	if final["text"] != "The workshop shell printed M1_TOOL_MARKER." {
		t.Fatalf("final text = %+v", final["text"])
	}

	// The journal is a valid v4 journal and contains the model-visible surface.
	if _, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true); err != nil {
		t.Fatalf("lin journal verify oracle rejected the journal: %v", err)
	}
	header, events2, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	if header.ID != sessionID || header.Version != journal.SessionFormatVersion {
		t.Fatalf("header = %+v", header)
	}
	var types []string
	for _, event := range events2 {
		types = append(types, event.Type)
	}
	// M3 pins the UI-parity state rows before the first turn and the fallback
	// title right after the first human message.
	wantJournal := "model/selection,sandbox/mode,approval/policy,permission/preset," +
		"turn/start,step/start,system/message,user/message,session/title," +
		"request/header,request/context,assistant/message,tool/call,tool/result,step/end," +
		"step/start,request/header,request/context,assistant/message,step/end,turn/end"
	if strings.Join(types, ",") != wantJournal {
		t.Fatalf("journal event types = %v\nwant %v", types, wantJournal)
	}
	header, events2, err = journal.LoadFile(path)
	if err != nil {
		t.Fatalf("reload journal: %v", err)
	}
	if header.AgentPreset != DefaultAgentPreset {
		t.Fatalf("header agentPreset = %q, want %q", header.AgentPreset, DefaultAgentPreset)
	}
	// Surface events carry their surfaceOp; tool/result cites its call.
	for _, index := range []int{6, 7, 11, 13, 18} {
		if string(events2[index].SurfaceOp) != `"append"` {
			t.Fatalf("event %s surfaceOp = %s", events2[index].Type, events2[index].SurfaceOp)
		}
	}
	if len(events2[13].SourceEventSeqs) != 1 || events2[13].SourceEventSeqs[0] != events2[12].Seq {
		t.Fatalf("tool/result sourceEventSeqs = %v, call seq = %d", events2[13].SourceEventSeqs, events2[12].Seq)
	}
	// The assistant message carries cache-aware usage and the replay envelope.
	var assistant assistantEventData
	if err := json.Unmarshal(events2[11].Data, &assistant); err != nil {
		t.Fatalf("decode assistant message: %v", err)
	}
	if assistant.Usage == nil || assistant.Usage.InputTokens != 12 {
		t.Fatalf("assistant usage = %+v", assistant.Usage)
	}
	if assistant.Usage.CacheReadTokens == nil || *assistant.Usage.CacheReadTokens != 100 {
		t.Fatalf("assistant cache usage = %+v", assistant.Usage)
	}
	signatures := replaySignatures(assistant.Message.Source.ReplayState)
	if signatures[0] == "" {
		t.Fatalf("replay signature missing: %+v", assistant.Message.Source.ReplayState)
	}
	if len(assistant.Stream) == 0 {
		t.Fatal("assistant stream records are empty")
	}
	// The request header records the exact tool set and config.
	var headerRow requestHeaderData
	if err := json.Unmarshal(events2[9].Data, &headerRow); err != nil {
		t.Fatalf("decode request header: %v", err)
	}
	if len(headerRow.Header.Tools) != 6 || headerRow.Reason != "initial" || headerRow.Header.Config.Model != "deepseek-flash" {
		t.Fatalf("request header = %+v", headerRow)
	}
	if headerRow.Header.Config.Provider != DefaultProvider || headerRow.Header.Config.MaxTokens != 4096 {
		t.Fatalf("request header config shape = %+v", headerRow.Header.Config)
	}
	// request/context carries the route metadata (context window + system-prompt
	// mode), not the call config.
	var contextRow requestContextData
	if err := json.Unmarshal(events2[10].Data, &contextRow); err != nil {
		t.Fatalf("decode request context: %v", err)
	}
	if contextRow.Provider != DefaultProvider || contextRow.Model != "deepseek-flash" ||
		contextRow.ContextWindow != 1048576 || contextRow.SystemPromptUpdate != "in-history" {
		t.Fatalf("request context = %+v", contextRow)
	}
	// The state rows follow their declaring packages.
	var selection modelSelectionData
	if err := json.Unmarshal(events2[0].Data, &selection); err != nil {
		t.Fatalf("decode model/selection: %v", err)
	}
	if selection.Provider != DefaultProvider || selection.Model != "deepseek-flash" || selection.ReasoningEffort != "high" {
		t.Fatalf("model/selection = %+v", selection)
	}
	if got := string(events2[1].Data); got != `{"mode":"workspace-write"}` {
		t.Fatalf("sandbox/mode = %s", got)
	}
	if got := string(events2[2].Data); got != `{"policy":"ask"}` {
		t.Fatalf("approval/policy = %s", got)
	}
	if got := string(events2[3].Data); got != `{"preset":"workspace-write"}` {
		t.Fatalf("permission/preset = %s", got)
	}
	// The fallback title cites the human message it summarizes.
	var title sessionTitleData
	if err := json.Unmarshal(events2[8].Data, &title); err != nil {
		t.Fatalf("decode session/title: %v", err)
	}
	if title.Title == "" || len(title.MessageSeqs) != 1 || title.MessageSeqs[0] != events2[7].Seq || title.Source.Kind != "fallback" {
		t.Fatalf("session/title = %+v", title)
	}

	// The model request went to the Messages endpoint with auth and the six tools.
	request := server.Request(0)
	if request.Path != "/v1/messages" {
		t.Fatalf("request path = %q", request.Path)
	}
	if request.Header.Get("authorization") != "Bearer test-key" {
		t.Fatalf("auth header = %q", request.Header.Get("authorization"))
	}
	tools := request.JSON["tools"].([]any)
	if len(tools) != 6 {
		t.Fatalf("wire tools = %d", len(tools))
	}
}

func TestResumeContinuesSeqAndSendsHistory(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("first answer", mockllm.Usage{Input: 5, Output: 3}),
		mockllm.TextResponse("second answer", mockllm.Usage{Input: 30, Output: 4}),
	)
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)

	first, _ := startRunner(t, config)
	if outcome := first.RunTurn(context.Background(), "first prompt"); outcome.Err != nil {
		t.Fatalf("first turn: %v", outcome.Err)
	}
	path := first.SessionPath()
	if err := first.Close(); err != nil {
		t.Fatalf("close first: %v", err)
	}
	_, beforeEvents, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load first journal: %v", err)
	}
	beforeCount := len(beforeEvents)

	second, _ := startRunner(t, config)
	if second.SessionID() != testSessionID {
		t.Fatalf("resumed id = %q", second.SessionID())
	}
	if second.NextTurn() != 2 {
		t.Fatalf("next turn after resume = %d, want 2", second.NextTurn())
	}
	if outcome := second.RunTurn(context.Background(), "second prompt"); outcome.Err != nil {
		t.Fatalf("second turn: %v", outcome.Err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close second: %v", err)
	}

	if _, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true); err != nil {
		t.Fatalf("verify after resume: %v", err)
	}
	_, afterEvents, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load resumed journal: %v", err)
	}
	if len(afterEvents) <= beforeCount {
		t.Fatalf("resume appended no events: %d -> %d", beforeCount, len(afterEvents))
	}
	for index, event := range afterEvents {
		if event.Seq != int64(index) {
			t.Fatalf("event %d has seq %d (seq = log.length contract)", index, event.Seq)
		}
	}
	systemCount, turnCount := 0, 0
	for _, event := range afterEvents {
		switch event.Type {
		case "system/message":
			systemCount++
		case "turn/start":
			turnCount++
		}
	}
	if systemCount != 1 {
		t.Fatalf("system/message count = %d, want 1 (written once per session)", systemCount)
	}
	if turnCount != 2 {
		t.Fatalf("turn/start count = %d, want 2", turnCount)
	}

	// The second request replays the durable history in wire order.
	history := server.Request(1).JSON["messages"].([]any)
	if len(history) != 3 {
		t.Fatalf("resumed request messages = %d, want 3: %+v", len(history), history)
	}
	roles := []string{
		history[0].(map[string]any)["role"].(string),
		history[1].(map[string]any)["role"].(string),
		history[2].(map[string]any)["role"].(string),
	}
	if strings.Join(roles, ",") != "user,assistant,user" {
		t.Fatalf("history roles = %v", roles)
	}
	assistantContent := history[1].(map[string]any)["content"].([]any)
	if assistantContent[0].(map[string]any)["text"] != "first answer" {
		t.Fatalf("history assistant content = %+v", assistantContent)
	}
	userContent := history[2].(map[string]any)["content"].([]any)
	if userContent[0].(map[string]any)["text"] != "second prompt" {
		t.Fatalf("history second user content = %+v", userContent)
	}
}

func TestMalformedSSEEndsTurnWithErrorAndJournalStaysValid(t *testing.T) {
	truncated := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"partial\"}}\n\n"
	server := mockllm.NewServer(mockllm.RawResponse(truncated))
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	runner, output := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "trigger a broken stream")
	if outcome.Err == nil {
		t.Fatal("expected the malformed stream to fail the turn")
	}
	if outcome.Completed {
		t.Fatal("failed turn reported completed")
	}
	failureCode := failureReason(outcome.Err)["kind"]
	if failureCode != "error" {
		t.Fatalf("failure reason = %+v", outcome.Reason)
	}
	errorDetail := outcome.Reason["error"].(map[string]any)
	if errorDetail["code"] != gateway.CodeStreamClosed {
		t.Fatalf("error detail = %+v", errorDetail)
	}
	path := runner.SessionPath()
	if err := runner.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	events := ndjson(t, output.String())
	turnEnd := events[len(events)-2]
	if turnEnd["type"] != "status" || turnEnd["phase"] != "turn_end" {
		t.Fatalf("turn end projection = %+v", turnEnd)
	}
	if turnEnd["reason"].(map[string]any)["kind"] != "error" {
		t.Fatalf("turn end reason = %+v", turnEnd["reason"])
	}
	final := events[len(events)-1]
	if final["type"] != "final" || final["reason"].(map[string]any)["kind"] != "error" {
		t.Fatalf("final projection = %+v", final)
	}
	if _, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true); err != nil {
		t.Fatalf("journal invalid after failed turn: %v", err)
	}
	_, journalEvents, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	last := journalEvents[len(journalEvents)-1]
	if last.Type != "turn/end" {
		t.Fatalf("last journal event = %s", last.Type)
	}
	var end turnEndData
	if err := json.Unmarshal(last.Data, &end); err != nil {
		t.Fatalf("decode turn end: %v", err)
	}
	if end.Reason.(map[string]any)["kind"] != "error" {
		t.Fatalf("durable turn reason = %+v", end.Reason)
	}
}

func TestTornTailIsRepairedOnResume(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("first answer", mockllm.Usage{Input: 5, Output: 3}),
		mockllm.TextResponse("second answer", mockllm.Usage{Input: 8, Output: 4}),
	)
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	first, _ := startRunner(t, config)
	if outcome := first.RunTurn(context.Background(), "first prompt"); outcome.Err != nil {
		t.Fatalf("first turn: %v", outcome.Err)
	}
	path := first.SessionPath()
	first.Close()

	// A crash mid-append leaves half a frame on disk.
	frameBytes := encodePlaintextFrame(t, `{"type":"turn/start","seq":99,"time":1,"data":{"turn":99}}`)
	appendBytes(t, path, frameBytes[:len(frameBytes)/2])
	torn, err := journal.Analyze(readFile(t, path), journal.EncodingZstd, journal.AnalyzeOptions{})
	if err != nil {
		t.Fatalf("analyze torn journal: %v", err)
	}
	if torn.TornStart == nil {
		t.Fatal("fixture did not produce a torn tail")
	}

	resumed, _ := startRunner(t, config)
	if outcome := resumed.RunTurn(context.Background(), "second prompt"); outcome.Err != nil {
		t.Fatalf("turn after torn-tail repair: %v", outcome.Err)
	}
	if err := resumed.Close(); err != nil {
		t.Fatalf("close resumed: %v", err)
	}
	if _, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true); err != nil {
		t.Fatalf("journal still torn after resume: %v", err)
	}
	clean, err := journal.Analyze(readFile(t, path), journal.EncodingZstd, journal.AnalyzeOptions{})
	if err != nil {
		t.Fatalf("analyze repaired journal: %v", err)
	}
	if clean.TornStart != nil {
		t.Fatalf("torn tail survived resume at %d", *clean.TornStart)
	}
}

func TestInterruptedTurnIsHealedOnOpen(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("first answer", mockllm.Usage{Input: 5, Output: 3}),
		mockllm.TextResponse("after heal", mockllm.Usage{Input: 8, Output: 4}),
	)
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	first, _ := startRunner(t, config)
	if outcome := first.RunTurn(context.Background(), "first prompt"); outcome.Err != nil {
		t.Fatalf("first turn: %v", outcome.Err)
	}
	path := first.SessionPath()
	home := first.config.Home
	first.Close()

	// Simulate a process that died after opening turn 2 and step 1.
	writer, err := journal.OpenSession(home, testSessionID)
	if err != nil {
		t.Fatalf("open for crash fixture: %v", err)
	}
	if _, err := writer.Append(
		journal.Event{Type: "turn/start", Data: turnStartData{Turn: 2}},
		journal.Event{Type: "step/start", Data: stepData{Turn: 2, Step: 1}},
	); err != nil {
		t.Fatalf("append crash fixture: %v", err)
	}
	writer.Close()

	resumed, _ := startRunner(t, config)
	_, events, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load healed journal: %v", err)
	}
	var interrupted int
	for _, event := range events {
		if event.Type != "turn/end" {
			continue
		}
		var end turnEndData
		if err := json.Unmarshal(event.Data, &end); err != nil {
			t.Fatalf("decode turn/end: %v", err)
		}
		if end.Reason.(map[string]any)["kind"] == "interrupted" && end.Turn == 2 {
			interrupted++
		}
	}
	if interrupted != 1 {
		t.Fatalf("synthetic interrupted closers = %d, want 1", interrupted)
	}
	if outcome := resumed.RunTurn(context.Background(), "second prompt"); outcome.Err != nil {
		t.Fatalf("turn after heal: %v", outcome.Err)
	}
	if resumed.NextTurn() != 4 {
		t.Fatalf("next turn after heal = %d, want 4", resumed.NextTurn())
	}
	if err := resumed.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true); err != nil {
		t.Fatalf("healed journal invalid: %v", err)
	}
}

func TestDeniedToolIsRecordedAsModelFacingError(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.ToolCallResponse("", []mockllm.ToolCall{{
			ID:        "call_denied",
			Name:      "pwsh",
			Arguments: `{"command":"Remove-Item important.txt","description":"Delete a file."}`,
		}}, mockllm.Usage{Input: 5, Output: 4}),
		mockllm.TextResponse("The workshop refused the delete.", mockllm.Usage{Input: 9, Output: 4}),
	)
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	runner, output := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "Delete the file.")
	if outcome.Err != nil || !outcome.Completed {
		t.Fatalf("turn = %+v", outcome)
	}
	path := runner.SessionPath()
	runner.Close()
	events := ndjson(t, output.String())
	found := false
	for _, event := range events {
		if event["type"] != "tool_result" {
			continue
		}
		if event["status"] != "error" {
			t.Fatalf("tool_result = %+v", event)
		}
		errorMeta := event["error"].(map[string]any)
		if errorMeta["code"] != "APPROVAL_DENIED" {
			t.Fatalf("tool_result error = %+v", errorMeta)
		}
		found = true
	}
	if !found {
		t.Fatal("no tool_result projected")
	}
	_, journalEvents, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	var resultRow toolResultEventData
	for _, event := range journalEvents {
		if event.Type == "tool/result" {
			if err := json.Unmarshal(event.Data, &resultRow); err != nil {
				t.Fatalf("decode tool result: %v", err)
			}
		}
	}
	if !resultRow.Message.IsError || resultRow.Error == nil || resultRow.Error.Code != "APPROVAL_DENIED" {
		t.Fatalf("durable denied tool result = %+v", resultRow)
	}
	if _, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true); err != nil {
		t.Fatalf("journal invalid: %v", err)
	}
}

func TestMaxTurnsBoundFailsTheTurn(t *testing.T) {
	toolCall := func() mockllm.Response {
		return mockllm.ToolCallResponse("", []mockllm.ToolCall{{
			ID:        "call_loop",
			Name:      "pwsh",
			Arguments: `{"command":"Write-Output looping","description":"Print looping."}`,
		}}, mockllm.Usage{Input: 5, Output: 2})
	}
	server := mockllm.NewServer(toolCall(), toolCall())
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	config.MaxSteps = 2
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "loop forever")
	if outcome.Err == nil {
		t.Fatal("expected the max-turns bound to fail the turn")
	}
	if gateway.ErrorCode(outcome.Err) != "MAX_TURNS" {
		t.Fatalf("error code = %q", gateway.ErrorCode(outcome.Err))
	}
	if server.RequestCount() != 2 {
		t.Fatalf("model calls = %d, want 2 (--max-turns)", server.RequestCount())
	}
	path := runner.SessionPath()
	runner.Close()
	if _, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true); err != nil {
		t.Fatalf("journal invalid: %v", err)
	}
	_, journalEvents, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	last := journalEvents[len(journalEvents)-1]
	var end turnEndData
	if err := json.Unmarshal(last.Data, &end); err != nil {
		t.Fatalf("decode turn end: %v", err)
	}
	detail := end.Reason.(map[string]any)["error"].(map[string]any)
	if detail["code"] != "MAX_TURNS" {
		t.Fatalf("durable max-turns reason = %+v", end.Reason)
	}
}

func encodePlaintextFrame(t *testing.T, plaintext string) []byte {
	t.Helper()
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderCRC(true), zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatalf("zstd writer: %v", err)
	}
	defer encoder.Close()
	return encoder.EncodeAll([]byte(plaintext), nil)
}

func appendBytes(t *testing.T, path string, data []byte) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open journal for corruption: %v", err)
	}
	if _, err := file.Write(data); err != nil {
		t.Fatalf("append corrupted bytes: %v", err)
	}
	file.Close()
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}
