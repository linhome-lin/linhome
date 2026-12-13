package chat

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/mockllm"
)

// Context-preflight tests (M9). They are offline: the exact tokenizer is the
// mock /tokenize endpoint, the model is mockllm, and every trim assertion is on
// the recorded wire request.

// preflightWireText returns the request body as text, for trim assertions.
func preflightWireText(request mockllm.RecordedRequest) string {
	return string(request.Body)
}

func TestPreflightFitsWithoutTrimming(t *testing.T) {
	request := &gateway.Request{
		Model:     "local-model",
		System:    "system prompt",
		Messages:  []gateway.Message{{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "hello"}}}},
		MaxTokens: 128,
	}
	prepared, report, err := prepareLocalRequest(context.Background(), request, 4096, nil, preflightPolicy{keepLastMessage: true, trimHistory: true})
	if err != nil {
		t.Fatalf("prepareLocalRequest: %v", err)
	}
	if prepared != request {
		t.Fatal("a fitting request was cloned")
	}
	if report.Action != "fit" || report.TrimmedToolResults != 0 || report.TrimmedMessages != 0 {
		t.Fatalf("report = %+v", report)
	}
	if report.BudgetTokens != 4096-128-128 {
		t.Fatalf("budget = %d, want %d", report.BudgetTokens, 4096-128-128)
	}
}

func TestPreflightTrimsToolResultsBeforeHistory(t *testing.T) {
	bigResult := strings.Repeat("tool output line\n", 2000)
	request := &gateway.Request{
		Model:  "local-model",
		System: "immutable system prompt",
		Messages: []gateway.Message{
			{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "an old human prompt that should survive the first pass"}}},
			{Role: "assistant", Content: []gateway.ContentBlock{{Type: "tool_use", ID: "call_1", Name: "read", Input: json.RawMessage(`{"file_path":"big.txt"}`)}}},
			{Role: "user", Content: []gateway.ContentBlock{{Type: "tool_result", ToolUseID: "call_1", Content: []gateway.ContentBlock{{Type: "text", Text: bigResult}}}}},
			{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "newest prompt"}}},
		},
		MaxTokens: 128,
	}
	prepared, report, err := prepareLocalRequest(context.Background(), request, 2048, nil, preflightPolicy{keepLastMessage: true, trimHistory: true})
	if err != nil {
		t.Fatalf("prepareLocalRequest: %v", err)
	}
	if report.Action != "trimmed" {
		t.Fatalf("report action = %q, want trimmed (%+v)", report.Action, report)
	}
	if report.TrimmedToolResults != 1 || report.TrimmedMessages != 0 {
		t.Fatalf("trim counts = %d tool results, %d messages", report.TrimmedToolResults, report.TrimmedMessages)
	}
	if prepared.System != request.System {
		t.Fatal("the system prompt was modified")
	}
	if len(prepared.Messages) != 4 {
		t.Fatalf("messages = %d, want 4 (only the result body is trimmed)", len(prepared.Messages))
	}
	resultText := ""
	for _, block := range prepared.Messages[2].Content {
		if block.Type == "tool_result" {
			for _, inner := range block.Content {
				resultText += inner.Text
			}
		}
	}
	if !strings.Contains(resultText, "preflight trimmed this tool result") {
		t.Fatalf("tool result content = %q, want the trim marker", resultText)
	}
	if prepared.Messages[2].Content[0].ToolUseID != "call_1" {
		t.Fatalf("tool result pairing lost: %+v", prepared.Messages[2].Content[0])
	}
}

func TestPreflightDropsOldHistoryKeepsProtectedCheckpoint(t *testing.T) {
	request := &gateway.Request{
		Model:  "local-model",
		System: "immutable system prompt",
		Messages: []gateway.Message{
			{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "This is an automatically generated checkpoint <compacted-summary>" + strings.Repeat("checkpoint background ", 60) + "</compacted-summary>"}}},
			{Role: "assistant", Content: []gateway.ContentBlock{{Type: "text", Text: strings.Repeat("old answer ", 400)}}},
			{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "old follow-up " + strings.Repeat("detail ", 200)}}},
			{Role: "assistant", Content: []gateway.ContentBlock{{Type: "text", Text: "recent answer"}}},
			{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "newest prompt"}}},
		},
		MaxTokens: 64,
	}
	prepared, report, err := prepareLocalRequest(context.Background(), request, 2048, nil, preflightPolicy{
		keepFirstMessage: true,
		keepLastMessage:  true,
		trimHistory:      true,
	})
	if err != nil {
		t.Fatalf("prepareLocalRequest: %v", err)
	}
	if report.Action != "trimmed" || report.TrimmedMessages == 0 {
		t.Fatalf("report = %+v, want a history trim", report)
	}
	if first := prepared.Messages[0].Content[0].Text; !strings.Contains(first, "generated checkpoint") {
		t.Fatalf("the checkpoint was dropped: %q", first)
	}
	last := prepared.Messages[len(prepared.Messages)-1]
	if last.Content[0].Text != "newest prompt" {
		t.Fatalf("the newest prompt was dropped: %+v", last)
	}
}

func TestPreflightDropsToolPairsTogether(t *testing.T) {
	request := &gateway.Request{
		Model:  "local-model",
		System: "system",
		Messages: []gateway.Message{
			{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "start"}}},
			{Role: "assistant", Content: []gateway.ContentBlock{{Type: "tool_use", ID: "call_old", Name: "read", Input: json.RawMessage(`{"file_path":"a.txt"}`)}}},
			{Role: "user", Content: []gateway.ContentBlock{{Type: "tool_result", ToolUseID: "call_old", Content: []gateway.ContentBlock{{Type: "text", Text: strings.Repeat("result ", 400)}}}}},
			{Role: "assistant", Content: []gateway.ContentBlock{{Type: "text", Text: "did the old thing"}}},
			{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "newest prompt"}}},
		},
		MaxTokens: 64,
	}
	prepared, _, err := prepareLocalRequest(context.Background(), request, 1600, nil, preflightPolicy{keepLastMessage: true, trimHistory: true})
	if err != nil {
		t.Fatalf("prepareLocalRequest: %v", err)
	}
	// Whatever survives must be paired: no tool_use without its result and no
	// tool_result without its call.
	openCalls := map[string]bool{}
	for _, message := range prepared.Messages {
		for _, block := range message.Content {
			switch block.Type {
			case "tool_use":
				openCalls[block.ID] = true
			case "tool_result":
				if !openCalls[block.ToolUseID] {
					t.Fatalf("a surviving tool_result has no matching call: %+v", block)
				}
				delete(openCalls, block.ToolUseID)
			}
		}
	}
	if len(openCalls) != 0 {
		t.Fatalf("a surviving tool_use has no result: %v", openCalls)
	}
}

func TestPreflightRefusesWhenTightWindowLeavesNoBudget(t *testing.T) {
	request := &gateway.Request{Model: "m", System: "s", Messages: []gateway.Message{{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "hi"}}}}, MaxTokens: 1024}
	_, report, err := prepareLocalRequest(context.Background(), request, 1024, nil, preflightPolicy{keepLastMessage: true, trimHistory: true})
	if err == nil {
		t.Fatal("a reservation larger than the window was accepted")
	}
	if gateway.ErrorCode(err) != gateway.CodeContextPreflight {
		t.Fatalf("error code = %q, want %q", gateway.ErrorCode(err), gateway.CodeContextPreflight)
	}
	if report.Action != "failed" {
		t.Fatalf("report action = %q, want failed", report.Action)
	}
}

func TestPreflightRefusesWhenSummaryMayNotDropHistory(t *testing.T) {
	request := &gateway.Request{
		Model:     "m",
		System:    "system",
		Messages:  []gateway.Message{{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: strings.Repeat("summarize me ", 2000)}}}},
		MaxTokens: 128,
	}
	_, report, err := prepareLocalRequest(context.Background(), request, 800, nil, preflightPolicy{keepLastMessage: true, trimHistory: false})
	if err == nil {
		t.Fatal("a summarization request that cannot fit was accepted")
	}
	if gateway.ErrorCode(err) != gateway.CodeContextPreflight {
		t.Fatalf("error code = %q", gateway.ErrorCode(err))
	}
	if !strings.Contains(err.Error(), "may not drop history") {
		t.Fatalf("error = %q", err.Error())
	}
	if report.Action != "failed" {
		t.Fatalf("report action = %q", report.Action)
	}
}

func TestPreflightUsesExactTokenizerWhenInjected(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("must not be called", mockllm.Usage{Input: 1, Output: 1}))
	defer server.Close()
	server.SetTokenize(func(content string) int { return len(content) / 4 })
	counter := func(ctx context.Context, text string) (int, error) {
		count, available, err := local.CountTokens(ctx, server.Client(), server.URL(), text)
		if err != nil {
			return 0, err
		}
		if !available {
			return 0, os.ErrNotExist
		}
		return count, nil
	}
	request := &gateway.Request{
		Model:     "m",
		System:    "system",
		Messages:  []gateway.Message{{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "hello"}}}},
		MaxTokens: 64,
	}
	_, report, err := prepareLocalRequest(context.Background(), request, 4096, counter, preflightPolicy{keepLastMessage: true, trimHistory: true})
	if err != nil {
		t.Fatalf("prepareLocalRequest: %v", err)
	}
	if report.Source != "tokenize" {
		t.Fatalf("counter source = %q, want tokenize", report.Source)
	}
	if len(server.TokenizeRequests()) == 0 {
		t.Fatal("the injected tokenizer was never called")
	}
}

// TestLocalRoutePreflightTrimsTheSecondRequestAndRecordsTheTrueWindow proves the
// end-to-end local behavior: request/context records the sidecar's window (not
// the 1M harness default), the first request fits, and the second request (which
// carries a large tool result) is trimmed tool-results-first before it is sent.
func TestLocalRoutePreflightTrimsTheSecondRequestAndRecordsTheTrueWindow(t *testing.T) {
	bigFile := strings.Repeat("big tool output line with plenty of detail\n", 700)
	server := mockllm.NewServer(
		mockllm.ToolCallResponse("reading the file", []mockllm.ToolCall{{
			ID: "call_big", Name: "read", Arguments: `{"file_path":"big.txt"}`,
		}}, mockllm.Usage{Input: 10, Output: 5}),
		mockllm.TextResponse("read the big file", mockllm.Usage{Input: 10, Output: 2}),
		mockllm.TextResponse("second answer", mockllm.Usage{Input: 10, Output: 2}),
	)
	defer server.Close()
	server.SetTokenize(func(content string) int { return len(content) / 4 })
	tokenCounter := func(ctx context.Context, text string) (int, error) {
		count, available, err := local.CountTokens(ctx, server.Client(), server.URL(), text)
		if err != nil {
			return 0, err
		}
		if !available {
			return 0, os.ErrNotExist
		}
		return count, nil
	}
	recorder := &captureRecorder{}
	config := localRouteConfig(t, server.URL(), recorder)
	config.ContextWindow = 4096
	config.MaxTokens = 256
	config.TokenCounter = tokenCounter
	if err := os.MkdirAll(config.Workspace, 0o755); err != nil {
		t.Fatalf("workspace: %v", err)
	}
	if err := os.WriteFile(filepath.Join(config.Workspace, "big.txt"), []byte(bigFile), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	runner, output := startRunner(t, config)
	if outcome := runner.RunTurn(context.Background(), "read big.txt and report"); outcome.Err != nil {
		t.Fatalf("first turn: %v", outcome.Err)
	}
	if outcome := runner.RunTurn(context.Background(), "now summarize what you read"); outcome.Err != nil {
		t.Fatalf("second turn: %v", outcome.Err)
	}
	if server.RequestCount() != 3 {
		t.Fatalf("model requests = %d, want 3", server.RequestCount())
	}

	// Every request/context row records the sidecar's real 4096-token window.
	events := readJournalEvents(t, runner.SessionPath())
	windows := make([]int, 0, 2)
	for _, event := range events {
		if event.Type != "request/context" {
			continue
		}
		var data requestContextData
		if err := json.Unmarshal(event.Data, &data); err != nil {
			t.Fatalf("decode request/context: %v", err)
		}
		windows = append(windows, data.ContextWindow)
	}
	if len(windows) < 2 {
		t.Fatalf("request/context rows = %d, want at least 2", len(windows))
	}
	for _, window := range windows {
		if window != 4096 {
			t.Fatalf("request/context window = %d, want the sidecar's 4096 (not the 1M harness default)", window)
		}
	}

	// The 30KB tool result cannot fit the 4K window, so the step that follows it
	// (request 1) and the next turn (request 2) carry the trim marker instead of
	// the body.
	trimmedRequest := preflightWireText(server.Request(1))
	if !strings.Contains(trimmedRequest, "preflight trimmed this tool result") {
		t.Fatalf("the request after the large tool result was not trimmed:\n%s", trimmedRequest)
	}
	if strings.Contains(trimmedRequest, "big tool output line with plenty of detail") {
		t.Fatal("the trimmed tool result body was still sent")
	}
	if !strings.Contains(trimmedRequest, "lin, the minimal Linhome workshop harness") {
		t.Fatal("the system prompt (with the memory anchor) was trimmed")
	}

	// The durable log keeps the full tool result row; only the wire request is
	// trimmed.
	foundFullResult := false
	for _, event := range events {
		if event.Type == "tool/result" && strings.Contains(string(event.Data), "big tool output line") {
			foundFullResult = true
		}
	}
	if !foundFullResult {
		t.Fatal("the durable tool/result row lost its content")
	}

	// The JSON projection carries the preflight report with the trim counts.
	foundPreflight := false
	for _, event := range ndjson(t, output.String()) {
		if event["type"] != "preflight" {
			continue
		}
		if event["action"] == "trimmed" && int(event["trimmedToolResults"].(float64)) >= 1 {
			foundPreflight = true
		}
	}
	if !foundPreflight {
		t.Fatalf("no trimmed preflight event in the JSON projection:\n%s", output.String())
	}
	if len(recorder.entries) != 3 {
		t.Fatalf("local telemetry entries = %d, want 3", len(recorder.entries))
	}
}

// TestLocalRoutePreflightFailsCleanlyAndDurably proves a request the window
// cannot hold is refused before any HTTP send, with a durable CONTEXT_PREFLIGHT
// turn reason and a still-verifiable journal.
func TestLocalRoutePreflightFailsCleanlyAndDurably(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("must not be called", mockllm.Usage{Input: 1, Output: 1}))
	defer server.Close()
	recorder := &captureRecorder{}
	config := localRouteConfig(t, server.URL(), recorder)
	config.ContextWindow = 1024
	config.MaxTokens = 1024 // the whole window: no message budget
	runner, output := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "hello")
	if outcome.Err == nil {
		t.Fatal("RunTurn succeeded without a message budget")
	}
	if gateway.ErrorCode(outcome.Err) != gateway.CodeContextPreflight {
		t.Fatalf("error code = %q, want %q", gateway.ErrorCode(outcome.Err), gateway.CodeContextPreflight)
	}
	if server.RequestCount() != 0 {
		t.Fatalf("the mock provider received %d requests; a preflight failure must send nothing", server.RequestCount())
	}
	if len(recorder.entries) != 0 {
		t.Fatalf("a failed preflight wrote telemetry: %+v", recorder.entries)
	}
	events := readJournalEvents(t, runner.SessionPath())
	last := events[len(events)-1]
	if last.Type != "turn/end" {
		t.Fatalf("last row = %q, want turn/end", last.Type)
	}
	var end turnEndData
	if err := json.Unmarshal(last.Data, &end); err != nil {
		t.Fatalf("decode turn/end: %v", err)
	}
	reason, _ := end.Reason.(map[string]any)
	code := ""
	if errorReason, ok := reason["error"].(map[string]any); ok {
		code, _ = errorReason["code"].(string)
	}
	if code != gateway.CodeContextPreflight {
		t.Fatalf("durable turn/end code = %q, want %q (reason %+v)", code, gateway.CodeContextPreflight, end.Reason)
	}
	verifyJournalComplete(t, runner.SessionPath())
	foundFailure := false
	for _, event := range ndjson(t, output.String()) {
		if event["type"] == "preflight" && event["action"] == "failed" {
			foundFailure = true
		}
	}
	if !foundFailure {
		t.Fatalf("no failed preflight event in the JSON projection:\n%s", output.String())
	}
}
