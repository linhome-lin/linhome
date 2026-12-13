package chat

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/mockllm"
)

// deltaCaptureSink records the committed event stream plus the live deltas the
// TUI reads. It proves the optional StreamSink capability without changing the
// committed Sink contract.
type deltaCaptureSink struct {
	*JSONSink
	buffer *bytes.Buffer
	deltas []struct {
		Kind string
		Text string
	}
}

func newDeltaCaptureSink() *deltaCaptureSink {
	buffer := &bytes.Buffer{}
	return &deltaCaptureSink{JSONSink: NewJSONSink(buffer), buffer: buffer}
}

func (sink *deltaCaptureSink) StreamDelta(kind, text string) {
	sink.deltas = append(sink.deltas, struct {
		Kind string
		Text string
	}{Kind: kind, Text: text})
}

func TestStatusTracksDurableState(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("answer", mockllm.Usage{Input: 12, Output: 3, CacheRead: 40, CacheWrite: 2}))
	defer server.Close()
	runner, _ := startRunner(t, baseConfig(t, server.URL(), nil))

	before := runner.Status()
	if before.SessionID != testSessionID {
		t.Fatalf("status session = %q", before.SessionID)
	}
	if before.Provider != DefaultProvider || before.Model != DefaultModel {
		t.Fatalf("status route = %s/%s", before.Provider, before.Model)
	}
	if before.NextTurn != 1 || before.CompactionCount != 0 {
		t.Fatalf("status lifecycle = turn %d compactions %d", before.NextTurn, before.CompactionCount)
	}
	if before.ContextWindow <= 0 || before.EstimatedTokens <= 0 {
		t.Fatalf("status budget = window %d estimated %d", before.ContextWindow, before.EstimatedTokens)
	}
	if before.SessionPath == "" || before.Workspace == "" || before.Home == "" {
		t.Fatalf("status paths = %+v", before)
	}
	if before.Local || before.AutoCompact {
		t.Fatalf("status route flags = local %v auto %v", before.Local, before.AutoCompact)
	}

	outcome := runner.RunTurn(context.Background(), "say answer")
	if outcome.Err != nil || !outcome.Completed {
		t.Fatalf("turn = %+v", outcome)
	}
	after := runner.Status()
	if after.NextTurn != 2 {
		t.Fatalf("status next turn = %d, want 2", after.NextTurn)
	}
	if after.LastUsage == nil || after.LastUsage.InputTokens != 12 {
		t.Fatalf("status last usage = %+v", after.LastUsage)
	}
	// The billed prompt size counts cache reads and writes, like the DSH surface
	// token projection: 12 + 40 + 2.
	if after.PromptTokens != 54 {
		t.Fatalf("status prompt tokens = %d, want 54", after.PromptTokens)
	}
	if after.EstimatedTokens <= before.EstimatedTokens {
		t.Fatalf("status estimate did not grow: %d -> %d", before.EstimatedTokens, after.EstimatedTokens)
	}
}

func TestStatusReportsCompactionPolicyAndMemory(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("answer", mockllm.Usage{Input: 3, Output: 2}))
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	config.Compact = &CompactConfig{Auto: true, ThresholdRatio: 0.75}
	runner, _ := startRunner(t, config)
	status := runner.Status()
	if !status.AutoCompact || status.CompactRatio != 0.75 {
		t.Fatalf("status compaction policy = auto %v ratio %v", status.AutoCompact, status.CompactRatio)
	}
	if status.MemoryAttached {
		t.Fatalf("status memory attached without a store")
	}
}

func TestStreamDeltasReachStreamSinkOnly(t *testing.T) {
	server := mockllm.NewServer(mockllm.ThinkingTextResponse("because", "the answer", "sig-1", mockllm.Usage{Input: 5, Output: 3}))
	defer server.Close()
	sink := newDeltaCaptureSink()
	runner, _ := startRunner(t, baseConfig(t, server.URL(), sink))
	outcome := runner.RunTurn(context.Background(), "think and answer")
	if outcome.Err != nil {
		t.Fatalf("turn: %v", outcome.Err)
	}
	if len(sink.deltas) == 0 {
		t.Fatal("stream sink received no live deltas")
	}
	var textDeltas, reasoningDeltas strings.Builder
	for _, delta := range sink.deltas {
		switch delta.Kind {
		case DeltaText:
			textDeltas.WriteString(delta.Text)
		case DeltaReasoning:
			reasoningDeltas.WriteString(delta.Text)
		default:
			t.Fatalf("unknown delta kind %q", delta.Kind)
		}
	}
	if textDeltas.String() != "the answer" {
		t.Fatalf("text deltas = %q", textDeltas.String())
	}
	if reasoningDeltas.String() != "because" {
		t.Fatalf("reasoning deltas = %q", reasoningDeltas.String())
	}
	// The committed stream is unchanged: only the documented projection events.
	for _, event := range ndjson(t, sink.buffer.String()) {
		if event["type"] == "delta" {
			t.Fatalf("delta leaked into the committed projection: %+v", event)
		}
	}
}

func TestBindRouteRecordsModelSelection(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("bound", mockllm.Usage{Input: 4, Output: 2}))
	defer server.Close()
	runner, _ := startRunner(t, baseConfig(t, server.URL(), nil))

	if err := runner.BindRoute(RouteSpec{
		Provider: "deepseek-account",
		Model:    "deepseek-pro",
		BaseURL:  server.URL(),
		APIKey:   "test-key",
	}); err != nil {
		t.Fatalf("bind route: %v", err)
	}
	status := runner.Status()
	if status.Provider != "deepseek-account" || status.Model != "deepseek-pro" {
		t.Fatalf("bound status route = %s/%s", status.Provider, status.Model)
	}
	var lastSelection map[string]any
	for _, event := range runner.Events() {
		if event.Type != "model/selection" {
			continue
		}
		lastSelection = decodeEventData(t, event)
	}
	if lastSelection == nil || lastSelection["provider"] != "deepseek-account" || lastSelection["model"] != "deepseek-pro" {
		t.Fatalf("durable model selection = %+v", lastSelection)
	}

	// A remote route without a key is refused; a local route needs loopback.
	if err := runner.BindRoute(RouteSpec{Provider: "deepseek-official", Model: "deepseek-flash", BaseURL: "https://api.deepseek.com/anthropic"}); err == nil {
		t.Fatal("binding a keyless remote route was accepted")
	}
	if err := runner.BindRoute(RouteSpec{Provider: "local", Model: "qwen2.5-0.5b", BaseURL: "https://api.deepseek.com/anthropic"}); err == nil {
		t.Fatal("binding a non-loopback local route was accepted")
	}

	// A loopback local route needs no key and records the local route name.
	if err := runner.BindRoute(RouteSpec{Provider: "local", Model: "qwen2.5-0.5b", BaseURL: server.URL()}); err != nil {
		t.Fatalf("bind local route: %v", err)
	}
	status = runner.Status()
	if !status.Local || status.Provider != "local-llama-cpp" {
		t.Fatalf("local status = local %v provider %q", status.Local, status.Provider)
	}
}

func TestSetModelRecordsSelection(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("ok", mockllm.Usage{Input: 2, Output: 1}))
	defer server.Close()
	runner, _ := startRunner(t, baseConfig(t, server.URL(), nil))
	if err := runner.SetModel("deepseek-reasoner"); err != nil {
		t.Fatalf("set model: %v", err)
	}
	if status := runner.Status(); status.Model != "deepseek-reasoner" {
		t.Fatalf("status model = %q", status.Model)
	}
	if err := runner.SetModel("  "); err == nil {
		t.Fatal("empty model id was accepted")
	}
}

// TestCompactThroughRunnerAndHistory is the TUI compaction seam: the open runner
// compacts through its own lease, its status reflects the transaction, and the
// resumed transcript shows the compaction marker plus the conversation.
func TestCompactThroughRunnerAndHistory(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("Earlier turns: the user asked for alpha detail and the assistant acknowledged beta detail. Decisions: keep the workshop marker. Next: continue the task.", mockllm.Usage{Input: 400, Output: 60}),
	)
	defer server.Close()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	writeSyntheticSession(t, home, workspace, compactionTestSessionID, longTurns(6, "TUI"))
	config := Config{
		Home:      home,
		Workspace: workspace,
		Model:     DefaultModel,
		BaseURL:   server.URL(),
		APIKey:    "test-key",
		Effort:    gateway.EffortOff,
		MaxTokens: 128,
		MaxSteps:  4,
		SessionID: compactionTestSessionID,
		Compact: &CompactConfig{
			Window:         4096,
			HeadroomTokens: 64,
			RetainTokens:   120,
		},
	}
	runner, _ := startRunner(t, config)
	report, err := runner.Compact(context.Background(), CompactRunOptions{})
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if report == nil || report.Compaction == nil {
		t.Fatalf("compaction report = %+v", report)
	}
	if report.Compaction.CompactionID == "" {
		t.Fatalf("compaction id is empty")
	}
	status := runner.Status()
	if status.CompactionCount != 1 {
		t.Fatalf("status compaction count = %d, want 1", status.CompactionCount)
	}
	history := HistoryFromEvents(runner.Events())
	var sawCompaction, sawUser, sawAssistant bool
	for _, event := range history {
		switch event.Kind {
		case HistoryCompaction:
			sawCompaction = true
			if !strings.Contains(event.Detail, "shadowed") || event.Text == "" {
				t.Fatalf("compaction history marker = %+v", event)
			}
		case HistoryUser:
			sawUser = true
		case HistoryAssistant:
			sawAssistant = true
		}
	}
	if !sawCompaction || !sawUser || !sawAssistant {
		t.Fatalf("history missing rows: compaction=%v user=%v assistant=%v (%d events)", sawCompaction, sawUser, sawAssistant, len(history))
	}
	// The checkpoint user/message is represented by the compaction marker, not as
	// a second human prompt.
	userRows := 0
	for _, event := range history {
		if event.Kind == HistoryUser {
			userRows++
		}
	}
	if userRows != 6 {
		t.Fatalf("human rows after compaction = %d, want 6", userRows)
	}
}

func TestHistoryFromEventsToolPairing(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.ToolCallResponse("I should print the marker.", []mockllm.ToolCall{{
			ID:        "call_tui",
			Name:      "pwsh",
			Arguments: `{"command":"Write-Output TUI_MARKER","description":"Print the TUI marker."}`,
		}}, mockllm.Usage{Input: 12, Output: 5}),
		mockllm.ThinkingTextResponse("The marker printed.", "printed TUI_MARKER", "sig-tui", mockllm.Usage{Input: 20, Output: 9}),
	)
	defer server.Close()
	runner, _ := startRunner(t, baseConfig(t, server.URL(), nil))
	outcome := runner.RunTurn(context.Background(), "print the marker")
	if outcome.Err != nil {
		t.Fatalf("turn: %v", outcome.Err)
	}
	history := HistoryFromEvents(runner.Events())
	var callIndex = -1
	for index, event := range history {
		switch event.Kind {
		case HistoryToolCall:
			callIndex = index
			if event.Name != "pwsh" || event.CallID != "call_tui" || event.Arguments == "" {
				t.Fatalf("tool call history = %+v", event)
			}
		case HistoryToolResult:
			if callIndex < 0 {
				t.Fatalf("tool result before its call: %+v", event)
			}
			if event.Name != "pwsh" || event.CallID != "call_tui" || !strings.Contains(event.Text, "TUI_MARKER") {
				t.Fatalf("tool result history = %+v", event)
			}
		}
	}
	if callIndex < 0 {
		t.Fatalf("no tool call in history: %+v", history)
	}
	var sawThinking, sawAnswer bool
	for _, event := range history {
		if event.Kind == HistoryThinking && strings.Contains(event.Text, "print the marker") {
			sawThinking = true
		}
		if event.Kind == HistoryAssistant && strings.Contains(event.Text, "printed TUI_MARKER") {
			sawAnswer = true
		}
	}
	if !sawThinking || !sawAnswer {
		t.Fatalf("history missing thinking/answer: %+v", history)
	}
}
