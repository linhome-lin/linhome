package chat

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/mockllm"
)

// M3 UI-resume tests: the durable rows the shipped DSH web UI/session-controller
// reads to list, open, and resume a lin session, plus the app's packed assistant
// stream representation.

func decodeJSONValue(t *testing.T, raw string) any {
	t.Helper()
	var value any
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode expected JSON: %v", err)
	}
	return value
}

func recordsAsJSON(t *testing.T, records []any) any {
	t.Helper()
	encoded, err := json.Marshal(records)
	if err != nil {
		t.Fatalf("encode stream records: %v", err)
	}
	return decodeJSONValue(t, string(encoded))
}

// TestStreamRecordsPackLikeTheApp pins the durable compact stream shape against
// packages/llm/llm/src/assistant-stream.ts AssistantStreamAccumulator: same-kind
// adjacent deltas pack into one run with their gaps, tool deltas pack per
// id/index/name presence, and every non-delta chunk stays a raw chunk record.
func TestStreamRecordsPackLikeTheApp(t *testing.T) {
	reasoningBlock := gateway.ContentBlock{Type: "thinking", Text: "ab"}
	textBlock := gateway.ContentBlock{Type: "text", Text: "hello world"}
	chunks := []gateway.StreamChunk{
		{Type: "block-start", Index: 0, BlockType: "thinking"},
		{Type: "reasoning-delta", Index: 0, Text: "a"},
		{Type: "reasoning-delta", Index: 0, Text: "b"},
		{Type: "block-end", Index: 0, Block: &reasoningBlock},
		{Type: "block-start", Index: 1, BlockType: "text"},
		{Type: "text-delta", Index: 1, Text: "hello"},
		{Type: "text-delta", Index: 1, Text: " world"},
		{Type: "block-end", Index: 1, Block: &textBlock},
		{Type: "block-start", Index: 2, BlockType: "tool_use"},
		{Type: "tool-call-delta", Index: 2, ID: "call_1", Name: "read", ArgumentsDelta: ""},
		{Type: "tool-call-delta", Index: 2, ID: "call_1", ArgumentsDelta: `{"file"`},
		{Type: "tool-call-delta", Index: 2, ID: "call_1", ArgumentsDelta: `:"a"}`},
		{Type: "usage", Usage: &gateway.Usage{InputTokens: 10, OutputTokens: 2}},
		{Type: "finish", Finish: &gateway.FinishReason{Kind: "tool-calls"}},
	}
	times := []int64{1000, 1010, 1020, 1025, 1030, 1040, 1050, 1055, 1060, 1065, 1075, 1085, 1090, 1095}
	got := recordsAsJSON(t, buildStreamRecords(chunks, times))
	want := decodeJSONValue(t, `[
		{"type":"chunk","time":1000,"chunk":{"type":"block-start","index":0,"blockType":"reasoning"}},
		{"type":"reasoning-chunks","time0":1010,"index":0,"dt":[10],"texts":["a","b"]},
		{"type":"chunk","time":1025,"chunk":{"type":"block-end","index":0,"block":{"type":"reasoning","text":"ab"}}},
		{"type":"chunk","time":1030,"chunk":{"type":"block-start","index":1,"blockType":"text"}},
		{"type":"text-chunks","time0":1040,"index":1,"dt":[10],"texts":["hello"," world"]},
		{"type":"chunk","time":1055,"chunk":{"type":"block-end","index":1,"block":{"type":"text","text":"hello world"}}},
		{"type":"chunk","time":1060,"chunk":{"type":"block-start","index":2,"blockType":"tool-call"}},
		{"type":"tool-call-chunks","time0":1065,"index":2,"dt":[],"id":"call_1","name":"read","args":[""]},
		{"type":"tool-call-chunks","time0":1075,"index":2,"dt":[10],"id":"call_1","args":["{\"file\"",":\"a\"}"]},
		{"type":"chunk","time":1090,"chunk":{"type":"usage","usage":{"inputTokens":10,"outputTokens":2}}},
		{"type":"chunk","time":1095,"chunk":{"type":"finish","reason":{"kind":"tool-calls"}}}
	]`)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("packed stream records differ from the app's form:\n got: %s\nwant: %s",
			mustJSON(t, got), mustJSON(t, want))
	}
}

// TestStreamRecordsSplitOnNamePresence pins the accumulator's name-presence rule:
// a same-id delta whose name presence differs starts a new run, and an empty id
// stays a raw chunk.
func TestStreamRecordsSplitOnNamePresence(t *testing.T) {
	chunks := []gateway.StreamChunk{
		{Type: "tool-call-delta", Index: 0, ID: "call_1", Name: "read", ArgumentsDelta: `{"a"`},
		{Type: "tool-call-delta", Index: 0, ID: "call_1", ArgumentsDelta: `:1}`},
		{Type: "tool-call-delta", Index: 1, ID: "", ArgumentsDelta: "raw"},
	}
	times := []int64{10, 20, 30}
	got := recordsAsJSON(t, buildStreamRecords(chunks, times))
	want := decodeJSONValue(t, `[
		{"type":"tool-call-chunks","time0":10,"index":0,"dt":[],"id":"call_1","name":"read","args":["{\"a\""]},
		{"type":"tool-call-chunks","time0":20,"index":0,"dt":[],"id":"call_1","args":[":1}"]},
		{"type":"chunk","time":30,"chunk":{"type":"tool-call-delta","index":1,"id":"","argumentsDelta":"raw"}}
	]`)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("name-presence split differs:\n got: %s\nwant: %s", mustJSON(t, got), mustJSON(t, want))
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode value: %v", err)
	}
	return string(encoded)
}

// TestFallbackTitleMirrorsShippedLimits pins the deterministic first-prompt
// fallback against session-title's base-bundle configuration (5 words, 40 UTF-8
// bytes, cleaned of terminal controls).
func TestFallbackTitleMirrorsShippedLimits(t *testing.T) {
	cases := map[string]string{
		"  one   two\tthree\nfour five six seven ": "one two three four five",
		"\x1b[31mRed\x1b[0m title here":            "Red title here",
		"hello \u202eevil\u202c world":             "hello evil world",
		"a\u0000b\u0007c":                          "abc",
		"":                                         "",
		"   ":                                      "",
	}
	for input, want := range cases {
		if got := fallbackTitle(input); got != want {
			t.Fatalf("fallbackTitle(%q) = %q, want %q", input, got, want)
		}
	}
	// A long multi-byte prompt truncates on a code-point boundary to 40 bytes.
	got := fallbackTitle(strings.Repeat("я", 30))
	if len([]byte(got)) != fallbackTitleMaxBytes {
		t.Fatalf("truncated title = %q (%d bytes), want %d bytes", got, len([]byte(got)), fallbackTitleMaxBytes)
	}
	if !strings.HasPrefix(strings.Repeat("я", 30), got) {
		t.Fatalf("truncated title %q is not a prefix of the input", got)
	}
}

// TestInitialSessionStateRows pins the creation-time UI state batch: the shipped
// web defaults and the preset→(sandbox, approval) bundle mapping.
func TestInitialSessionStateRows(t *testing.T) {
	config := Config{Model: "deepseek-flash", Provider: DefaultProvider, Effort: "high", PermissionPreset: "danger-full-access"}
	events := initialSessionStateEvents(config)
	wantTypes := []string{"model/selection", "sandbox/mode", "approval/policy", "permission/preset"}
	if len(events) != len(wantTypes) {
		t.Fatalf("state rows = %d, want %d", len(events), len(wantTypes))
	}
	for index, want := range wantTypes {
		if events[index].Type != want {
			t.Fatalf("state row %d = %q, want %q", index, events[index].Type, want)
		}
		if events[index].SurfaceOp != nil || len(events[index].SourceEventSeqs) != 0 {
			t.Fatalf("state row %s carries surface metadata", events[index].Type)
		}
	}
	payload := func(index int) string {
		encoded, err := json.Marshal(events[index].Data)
		if err != nil {
			t.Fatalf("encode row %d: %v", index, err)
		}
		return string(encoded)
	}
	if payload(1) != `{"mode":"danger-full-access"}` || payload(2) != `{"policy":"never"}` || payload(3) != `{"preset":"danger-full-access"}` {
		t.Fatalf("danger-full-access bundle = %s | %s | %s", payload(1), payload(2), payload(3))
	}
	if err := validatePermissionPreset("custom"); err == nil {
		t.Fatal("unknown permission preset was accepted")
	}
	for _, name := range []string{"read-only", "workspace-write", "danger-full-access"} {
		if err := validatePermissionPreset(name); err != nil {
			t.Fatalf("shipped preset %q rejected: %v", name, err)
		}
	}
}

// TestBackfillStateEventsOnlyForMissingRows pins the append-only backfill: a
// legacy lin log missing the whole permission triple gains it, a DSH-authored
// log keeps its recorded triple and gains only the missing model selection, and
// nothing is appended when every row the UI reads already exists.
func TestBackfillStateEventsOnlyForMissingRows(t *testing.T) {
	config := Config{Model: "deepseek-flash", Provider: DefaultProvider, Effort: "high", PermissionPreset: "workspace-write"}
	legacy := []journal.RawEvent{
		{Type: "turn/start"},
		{Type: "user/message"},
	}
	rows := backfillStateEvents(config, nil, legacy)
	if len(rows) != 4 || rows[0].Type != "model/selection" {
		t.Fatalf("legacy backfill rows = %v", rows)
	}

	// A DSH-authored log pins the permission triple: the triple is never
	// rewritten, but a session that recorded only a request/header still gains
	// the durable model/selection row the shipped ui-read check requires
	// (docs/M8-SOAK.md §5, failure 3).
	dshAuthored := []journal.RawEvent{
		{Type: "permission/preset"},
		{Type: "sandbox/mode"},
		{Type: "approval/policy"},
		{Type: "request/header"},
	}
	rows = backfillStateEvents(config, nil, dshAuthored)
	if len(rows) != 1 || rows[0].Type != "model/selection" {
		t.Fatalf("DSH-authored log rows = %v, want one model/selection", rows)
	}

	// A legacy log that already recorded a model selection gains only the triple.
	partial := append([]journal.RawEvent{{Type: "model/selection"}}, legacy...)
	rows = backfillStateEvents(config, nil, partial)
	if len(rows) != 3 || rows[0].Type != "sandbox/mode" {
		t.Fatalf("partial backfill rows = %v", rows)
	}

	// A log that already carries every UI row gains nothing (idempotent).
	complete := []journal.RawEvent{
		{Type: "model/selection"}, {Type: "sandbox/mode"}, {Type: "approval/policy"},
		{Type: "permission/preset"}, {Type: "request/header"},
	}
	if rows := backfillStateEvents(config, nil, complete); len(rows) != 0 {
		t.Fatalf("complete log gained state rows: %v", rows)
	}
}

// TestCreatedSessionPinsUIStateAndResumeDoesNotDuplicate proves a lin session is
// born with the web-UI state rows and that resuming it appends no second copy.
func TestCreatedSessionPinsUIStateAndResumeDoesNotDuplicate(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("first answer", mockllm.Usage{Input: 5, Output: 3}),
		mockllm.TextResponse("second answer", mockllm.Usage{Input: 30, Output: 4}),
	)
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)

	first, _ := startRunner(t, config)
	if outcome := first.RunTurn(context.Background(), "first prompt about widgets"); outcome.Err != nil {
		t.Fatalf("first turn: %v", outcome.Err)
	}
	path := first.SessionPath()
	if err := first.Close(); err != nil {
		t.Fatalf("close first: %v", err)
	}

	header, events, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	if header.AgentPreset != DefaultAgentPreset {
		t.Fatalf("header agentPreset = %q, want %q", header.AgentPreset, DefaultAgentPreset)
	}
	if types := journalTypes(events, "model/selection", "sandbox/mode", "approval/policy", "permission/preset", "session/title"); types != "1,1,1,1,1" {
		t.Fatalf("creation state rows = %s, want 1,1,1,1,1", types)
	}
	var title sessionTitleData
	for _, event := range events {
		if event.Type != "session/title" {
			continue
		}
		if err := json.Unmarshal(event.Data, &title); err != nil {
			t.Fatalf("decode title: %v", err)
		}
	}
	if title.Title != "first prompt about widgets" || len(title.MessageSeqs) != 1 || title.Source.Kind != "fallback" {
		t.Fatalf("fallback title = %+v", title)
	}
	if humanSeq := title.MessageSeqs[0]; events[humanSeq].Type != "user/message" {
		t.Fatalf("title cites seq %d (%s), want the human user message", humanSeq, events[humanSeq].Type)
	}

	second, _ := startRunner(t, config)
	if outcome := second.RunTurn(context.Background(), "second prompt"); outcome.Err != nil {
		t.Fatalf("second turn: %v", outcome.Err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close second: %v", err)
	}
	_, after, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load resumed journal: %v", err)
	}
	if types := journalTypes(after, "model/selection", "sandbox/mode", "approval/policy", "permission/preset", "session/title"); types != "1,1,1,1,1" {
		t.Fatalf("resume duplicated state rows: %s, want 1,1,1,1,1", types)
	}
	if len(after) <= len(events) {
		t.Fatalf("resume appended no events: %d -> %d", len(events), len(after))
	}
}

// TestLegacyLinSessionBackfillsUIStateOnResume proves an M1/M2-style lin journal
// (no state rows, no title) becomes UI-readable after one resume, with no
// duplication of the rows it already has.
func TestLegacyLinSessionBackfillsUIStateOnResume(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("answer", mockllm.Usage{Input: 1, Output: 1}))
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)

	// Build an M1/M2-shaped log by hand: header only, then a turn bracket and a
	// human prompt. No state rows, no title, no request rows.
	writer, err := journal.CreateSession(config.Home, journal.SessionHeader{
		ID:  testSessionID,
		Cwd: config.Workspace,
	})
	if err != nil {
		t.Fatalf("create legacy session: %v", err)
	}
	userMessage := userEventData{
		Role:    "user",
		Content: []messageContentBlock{{Type: "text", Text: "legacy prompt"}},
		Source:  messageSource{Kind: "user"},
		ID:      "legacy-msg",
	}
	if _, err := writer.Append(
		journal.Event{Type: "turn/start", Data: turnStartData{Turn: 1}},
		journal.Event{Type: "step/start", Data: stepData{Turn: 1, Step: 1}},
		journal.Event{Type: "system/message", Data: systemEventData{Turn: 1, Step: 1, Message: systemMessage{
			Role: "system", Content: []messageContentBlock{{Type: "text", Text: "system"}},
			Source: systemMessageSource{Kind: "system-prompt", Sections: []map[string]any{}}, ID: "legacy-system",
		}}, SurfaceOp: "append"},
		journal.Event{Type: "user/message", Data: userMessage, SurfaceOp: "append"},
	); err != nil {
		t.Fatalf("append legacy turn: %v", err)
	}
	legacyPath := writer.Path()
	if err := writer.Close(); err != nil {
		t.Fatalf("close legacy writer: %v", err)
	}

	runner, _ := startRunner(t, config)
	if runner.SessionID() != testSessionID {
		t.Fatalf("resumed id = %q", runner.SessionID())
	}
	if outcome := runner.RunTurn(context.Background(), "continue"); outcome.Err != nil {
		t.Fatalf("resume turn: %v", outcome.Err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("close resumed runner: %v", err)
	}
	_, events, err := journal.LoadFile(legacyPath)
	if err != nil {
		t.Fatalf("load normalized journal: %v", err)
	}
	if types := journalTypes(events, "model/selection", "sandbox/mode", "approval/policy", "permission/preset", "session/title"); types != "1,1,1,1,1" {
		t.Fatalf("backfilled state rows = %s, want 1,1,1,1,1", types)
	}
	var title sessionTitleData
	for _, event := range events {
		if event.Type == "session/title" {
			if err := json.Unmarshal(event.Data, &title); err != nil {
				t.Fatalf("decode title: %v", err)
			}
			break
		}
	}
	if title.Source.Kind != "fallback" || len(title.MessageSeqs) != 1 || events[title.MessageSeqs[0]].Type != "user/message" {
		t.Fatalf("backfilled title = %+v", title)
	}
}

// journalTypes returns the counts of the named event types, comma separated, in
// the order the names were given.
func journalTypes(events []journal.RawEvent, names ...string) string {
	counts := make(map[string]int, len(names))
	for _, event := range events {
		counts[event.Type]++
	}
	values := make([]string, len(names))
	for index, name := range names {
		values[index] = strconv.Itoa(counts[name])
	}
	return strings.Join(values, ",")
}
