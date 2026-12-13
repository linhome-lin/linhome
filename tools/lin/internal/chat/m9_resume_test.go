package chat

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/mockllm"
)

// M9 tests: the model/selection backfill on resume, the checkpoint-continuation
// framing, and the small-local-model tier policy for compaction.

// writeDSHStyleSession writes a session shaped like a real DSH journal: header,
// the permission triple, and (when withHeader) the last request header of an
// abandoned route. It deliberately carries no `model/selection` row, which is
// the M8 failure 3 shape.
func writeDSHStyleSession(t *testing.T, home, workspace, sessionID string, withHeader bool) string {
	t.Helper()
	writer, err := journal.CreateSession(home, journal.SessionHeader{
		Type:        "session",
		ID:          sessionID,
		Cwd:         workspace,
		AgentPreset: DefaultAgentPreset,
	})
	if err != nil {
		t.Fatalf("create DSH-style session: %v", err)
	}
	rows := []journal.Event{
		{Type: "permission/preset", Data: permissionPresetData{Preset: "workspace-write"}},
		{Type: "sandbox/mode", Data: sandboxModeData{Mode: "workspace-write"}},
		{Type: "approval/policy", Data: approvalPolicyData{Policy: "ask"}},
		{Type: "turn/start", Data: turnStartData{Turn: 1}},
		{Type: "step/start", Data: stepData{Turn: 1, Step: 1}},
	}
	if withHeader {
		rows = append(rows,
			journal.Event{Type: "request/header", Data: requestHeaderData{
				Header: headerEpoch{Config: requestConfig{
					Provider: local.LocalRouteName, Model: "qwen2.5-1.5b", ReasoningEffort: gateway.EffortOff, MaxTokens: 1024,
				}},
				Reason: "initial",
			}},
			journal.Event{Type: "request/context", Data: requestContextData{
				Provider: local.LocalRouteName, Model: "qwen2.5-1.5b", ContextWindow: 8192,
			}},
		)
	}
	rows = append(rows,
		journal.Event{Type: "step/end", Data: stepData{Turn: 1, Step: 1}},
		journal.Event{Type: "turn/end", Data: turnEndData{Turn: 1, Reason: map[string]any{"kind": "completed"}}},
	)
	if _, err := writer.Append(rows...); err != nil {
		t.Fatalf("append DSH-style rows: %v", err)
	}
	path := writer.Path()
	if err := writer.Close(); err != nil {
		t.Fatalf("close DSH-style session: %v", err)
	}
	return path
}

// selectionRows decodes every model/selection row.
func selectionRows(t *testing.T, path string) []modelSelectionData {
	t.Helper()
	var selections []modelSelectionData
	for _, event := range readJournalEvents(t, path) {
		if event.Type != "model/selection" {
			continue
		}
		var data modelSelectionData
		if err := json.Unmarshal(event.Data, &data); err != nil {
			t.Fatalf("decode model/selection: %v", err)
		}
		selections = append(selections, data)
	}
	return selections
}

// TestResumeBackfillsModelSelectionFromRequestHeader pins M8 failure 3: a
// resumed DSH session that recorded a route only in request/header gains the
// durable model/selection row, derived from that header, exactly once.
func TestResumeBackfillsModelSelectionFromRequestHeader(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("ok", mockllm.Usage{Input: 1, Output: 1}))
	defer server.Close()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("workspace: %v", err)
	}
	sessionPath := writeDSHStyleSession(t, home, workspace, testSessionID, true)

	config := baseConfig(t, server.URL(), nil)
	config.Home = home
	config.Workspace = workspace
	config.SessionID = testSessionID
	first, err := New(config)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	selections := selectionRows(t, sessionPath)
	if len(selections) != 1 {
		t.Fatalf("model/selection rows after resume = %d, want 1: %+v", len(selections), selections)
	}
	if selections[0].Provider != local.LocalRouteName || selections[0].Model != "qwen2.5-1.5b" || selections[0].ReasoningEffort != gateway.EffortOff {
		t.Fatalf("backfilled selection = %+v, want the last request/header route", selections[0])
	}

	// A second resume is idempotent: the row is not appended again.
	second, err := New(config)
	if err != nil {
		t.Fatalf("second resume: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close second: %v", err)
	}
	if again := selectionRows(t, sessionPath); len(again) != 1 {
		t.Fatalf("model/selection rows after the second resume = %d, want 1 (idempotent)", len(again))
	}
	verifyJournalComplete(t, sessionPath)
}

// TestResumeBackfillsModelSelectionFromExplicitFlags covers a DSH session with
// the permission triple but no request/header at all: the backfill falls back to
// the explicit flags of the resuming run.
func TestResumeBackfillsModelSelectionFromExplicitFlags(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("ok", mockllm.Usage{Input: 1, Output: 1}))
	defer server.Close()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("workspace: %v", err)
	}
	sessionPath := writeDSHStyleSession(t, home, workspace, testSessionID, false)

	config := baseConfig(t, server.URL(), nil)
	config.Home = home
	config.Workspace = workspace
	config.SessionID = testSessionID
	config.Provider = local.LocalRouteName
	config.Model = "qwen2.5-1.5b"
	config.Effort = gateway.EffortOff
	runner, err := New(config)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	selections := selectionRows(t, sessionPath)
	if len(selections) != 1 {
		t.Fatalf("model/selection rows = %d, want 1", len(selections))
	}
	if selections[0].Provider != local.LocalRouteName || selections[0].Model != "qwen2.5-1.5b" || selections[0].ReasoningEffort != gateway.EffortOff {
		t.Fatalf("flag-derived selection = %+v", selections[0])
	}
	// The DSH-authored permission triple is never rewritten.
	counts := eventTypeCounts(readJournalEvents(t, sessionPath))
	for _, eventType := range []string{"permission/preset", "sandbox/mode", "approval/policy"} {
		if counts[eventType] != 1 {
			t.Fatalf("%s rows = %d, want the original 1 (append-only backfill)", eventType, counts[eventType])
		}
	}
	verifyJournalComplete(t, sessionPath)
}

// TestCheckpointFramingCarriesContinuationInstruction pins the M9 checkpoint
// text: one checkpoint, a non-echo preamble, and the adjacent continuation
// instruction that the small-model tier needs.
func TestCheckpointFramingCarriesContinuationInstruction(t *testing.T) {
	framed := frameSummary([]messageContentBlock{{Type: "text", Text: "the earlier work summary"}})
	var joined strings.Builder
	for _, block := range framed {
		joined.WriteString(block.Text)
		joined.WriteString("\n")
	}
	text := joined.String()
	if strings.Count(text, "<compacted-summary>") != 1 || strings.Count(text, "</compacted-summary>") != 1 {
		t.Fatalf("framing carries %d open / %d close tags, want 1/1", strings.Count(text, "<compacted-summary>"), strings.Count(text, "</compacted-summary>"))
	}
	if !strings.Contains(text, "do not repeat it, quote it, or acknowledge it") {
		t.Fatalf("framing lost the non-echo rule: %q", text)
	}
	if !strings.Contains(text, checkpointContinuation) {
		t.Fatalf("framing lost the continuation instruction: %q", text)
	}
	if !strings.Contains(text, "the earlier work summary") {
		t.Fatalf("framing lost the summary: %q", text)
	}
}

// TestCheckpointModelTierWarning pins the tier estimate: sub-7B local models warn,
// 7B+ and unknown models do not.
func TestCheckpointModelTierWarning(t *testing.T) {
	for _, model := range []string{"qwen2.5-1.5b", "qwen2.5-0.5b-instruct-q4_k_m.gguf"} {
		warning := checkpointModelWarning(model)
		if warning == "" || !strings.Contains(warning, "checkpoint-continuation tier") {
			t.Fatalf("warning for %q = %q", model, warning)
		}
	}
	for _, model := range []string{"qwen2.5-7b-instruct", "deepseek-flash", ""} {
		if warning := checkpointModelWarning(model); warning != "" {
			t.Fatalf("warning for %q = %q, want none", model, warning)
		}
	}
}

// smallLocalCompactor builds a compactor whose summary route is a small local
// model served by a mock endpoint.
func smallLocalCompactor(t *testing.T, serverURL, home, workspace, sessionID string, thresholdGated, allowSmallModel bool) *Compactor {
	t.Helper()
	compactor, err := NewCompactor(CompactOptions{
		Home:            home,
		Workspace:       workspace,
		SessionID:       sessionID,
		Provider:        local.LocalRouteName,
		Model:           "qwen2.5-1.5b",
		BaseURL:         serverURL,
		Effort:          gateway.EffortOff,
		ThresholdGated:  thresholdGated,
		AllowSmallModel: allowSmallModel,
		Budget: BudgetSpec{
			Window:         2048,
			ReservedOutput: 128,
			HeadroomTokens: 64,
			RetainTokens:   80,
		},
		SummaryMaxTokens: 256,
	})
	if err != nil {
		t.Fatalf("new compactor: %v", err)
	}
	return compactor
}

// TestAutoCompactionRefusesSmallLocalModelWithoutOptIn proves the automatic
// policy neither writes a checkpoint nor calls the small model's summary route.
func TestAutoCompactionRefusesSmallLocalModelWithoutOptIn(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("must not summarize", mockllm.Usage{Input: 1, Output: 1}))
	defer server.Close()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	sessionID := "session-m9-small-auto"
	sessionPath := writeSyntheticSession(t, home, workspace, sessionID, longTurns(5, "MARKER"))
	before := len(readJournalEvents(t, sessionPath))

	compactor := smallLocalCompactor(t, server.URL(), home, workspace, sessionID, true, false)
	report, err := compactor.Run(context.Background())
	closeErr := compactor.Close()
	if err != nil {
		t.Fatalf("auto compaction run: %v", err)
	}
	if closeErr != nil {
		t.Fatalf("close compactor: %v", closeErr)
	}
	if !report.NoOp {
		t.Fatalf("auto compaction ran with a 1.5B local summarizer: %+v", report)
	}
	if len(report.Warnings) == 0 || !strings.Contains(strings.Join(report.Warnings, " "), "1.5B") {
		t.Fatalf("missing small-model warning: %+v", report.Warnings)
	}
	if !strings.Contains(report.NoOpReason, "allow-small-model") {
		t.Fatalf("no-op reason = %q, want the opt-in hint", report.NoOpReason)
	}
	if server.RequestCount() != 0 {
		t.Fatalf("summary requests = %d, want 0", server.RequestCount())
	}
	if after := len(readJournalEvents(t, sessionPath)); after != before {
		t.Fatalf("a refused automatic compaction wrote rows: %d -> %d", before, after)
	}
	verifyJournalComplete(t, sessionPath)
}

// TestManualCompactionWarnsButProceedsForSmallLocalModel proves a manual run is
// never silently blocked: it warns, summarizes, and lands the transaction.
func TestManualCompactionWarnsButProceedsForSmallLocalModel(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("Earlier turns: alpha detail with beta detail. Next action: continue the task.", mockllm.Usage{Input: 400, Output: 40}),
	)
	defer server.Close()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	sessionID := "session-m9-small-manual"
	sessionPath := writeSyntheticSession(t, home, workspace, sessionID, longTurns(5, "MARKER"))

	compactor, err := NewCompactor(CompactOptions{
		Home:      home,
		Workspace: workspace,
		SessionID: sessionID,
		Provider:  local.LocalRouteName,
		Model:     "qwen2.5-1.5b",
		BaseURL:   server.URL(),
		Effort:    gateway.EffortOff,
		Budget: BudgetSpec{
			Window:         8192,
			ReservedOutput: 128,
			HeadroomTokens: 64,
			RetainTokens:   80,
		},
		SummaryMaxTokens: 256,
	})
	if err != nil {
		t.Fatalf("new compactor: %v", err)
	}
	report, err := compactor.Run(context.Background())
	closeErr := compactor.Close()
	if err != nil {
		t.Fatalf("manual compaction: %v", err)
	}
	if closeErr != nil {
		t.Fatalf("close compactor: %v", closeErr)
	}
	if report.NoOp || report.Compaction == nil {
		t.Fatalf("manual compaction no-oped: %+v", report)
	}
	if len(report.Warnings) == 0 {
		t.Fatal("manual compaction with a 1.5B summarizer did not warn")
	}
	if server.RequestCount() != 1 {
		t.Fatalf("summary requests = %d, want 1", server.RequestCount())
	}
	verifyJournalComplete(t, sessionPath)
}

// TestSummarizationPreflightFailsCleanlyWhenRegionExceedsWindow proves a local
// compaction whose selected region cannot fit the sidecar window fails before
// any summarization HTTP call.
func TestSummarizationPreflightFailsCleanlyWhenRegionExceedsWindow(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("must not summarize", mockllm.Usage{Input: 1, Output: 1}))
	defer server.Close()
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	sessionID := "session-m9-region-too-big"
	sessionPath := writeSyntheticSession(t, home, workspace, sessionID, longTurns(10, "MARKER"))
	before := len(readJournalEvents(t, sessionPath))

	compactor, err := NewCompactor(CompactOptions{
		Home:      home,
		Workspace: workspace,
		SessionID: sessionID,
		Provider:  local.LocalRouteName,
		Model:     "qwen2.5-1.5b",
		BaseURL:   server.URL(),
		Effort:    gateway.EffortOff,
		Budget: BudgetSpec{
			Window:         1024,
			ReservedOutput: 128,
			HeadroomTokens: 64,
			RetainTokens:   80,
		},
		SummaryMaxTokens: 128,
	})
	if err != nil {
		t.Fatalf("new compactor: %v", err)
	}
	_, runErr := compactor.Run(context.Background())
	closeErr := compactor.Close()
	if runErr == nil {
		t.Fatal("compaction with a region larger than the local window succeeded")
	}
	if closeErr != nil {
		t.Fatalf("close compactor: %v", closeErr)
	}
	if !strings.Contains(runErr.Error(), "context preflight") {
		t.Fatalf("error = %q, want a context preflight failure", runErr.Error())
	}
	if server.RequestCount() != 0 {
		t.Fatalf("summary requests = %d, want 0 (nothing may be sent)", server.RequestCount())
	}
	events := readJournalEvents(t, sessionPath)
	// A restore point is written before the summary; the durable compaction
	// transaction (start/summary/end) must not have landed.
	counts := eventTypeCounts(events)
	if counts["compaction/start"] != 0 || counts["compaction/summary"] != 0 || counts["compaction/end"] != 0 {
		t.Fatalf("a failed summarization preflight wrote compaction rows: %+v", counts)
	}
	if len(events) < before {
		t.Fatalf("failed compaction truncated the journal: %d -> %d", before, len(events))
	}
	verifyJournalComplete(t, sessionPath)
}
