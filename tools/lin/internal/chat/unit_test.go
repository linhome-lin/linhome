package chat

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
)

func TestMergeWireMessages(t *testing.T) {
	messages := []gateway.Message{
		{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "a"}}},
		{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "b"}}},
		{Role: "assistant", Content: []gateway.ContentBlock{{Type: "text", Text: "c"}}},
		{Role: "assistant", Content: []gateway.ContentBlock{{Type: "text", Text: "d"}}},
		{Role: "user", Content: []gateway.ContentBlock{{Type: "tool_result", ToolUseID: "call"}}},
		{Role: "user", Content: []gateway.ContentBlock{{Type: "text", Text: "follow up"}}},
	}
	merged := mergeWireMessages(messages)
	if len(merged) != 3 {
		t.Fatalf("merged = %d messages, want 3", len(merged))
	}
	if len(merged[0].Content) != 2 || merged[0].Content[1].Text != "b" {
		t.Fatalf("merged user = %+v", merged[0])
	}
	if len(merged[1].Content) != 2 || merged[1].Content[1].Text != "d" {
		t.Fatalf("merged assistant = %+v", merged[1])
	}
	// Tool results are placed before other user content.
	if merged[2].Content[0].Type != "tool_result" || merged[2].Content[1].Text != "follow up" {
		t.Fatalf("tool result ordering = %+v", merged[2])
	}
}

func TestReplayRecoversHistoryAndSignatures(t *testing.T) {
	assistant := assistantEventData{
		Turn: 1,
		Step: 1,
		Message: journalAssistantMessage{
			Role: "assistant",
			Content: []messageContentBlock{
				{Type: "reasoning", Text: "think"},
				{Type: "text", Text: "calling"},
				{Type: "tool-call", ID: "call_1", Name: "read", Arguments: `{"file_path":"a.txt"}`},
			},
			Source: messageSource{Kind: "model", ReplayState: map[string]any{
				"blocks": []any{
					map[string]any{"type": "reasoning", "signature": "sig-1"},
					map[string]any{"type": "text"},
					map[string]any{"type": "tool-call"},
				},
			}},
			ID: "msg-1",
		},
	}
	assistantJSON, _ := json.Marshal(assistant)
	result := toolResultEventData{Turn: 1, Step: 1}
	result.Message.Role = "tool"
	result.Message.Source = messageSource{Kind: "tool"}
	result.Message.ToolCallID = "call_1"
	result.Message.Content = []messageContentBlock{{Type: "text", Text: "file text"}}
	result.Message.ID = "msg-2"
	resultJSON, _ := json.Marshal(result)
	userJSON, _ := json.Marshal(userEventData{
		Role:    "user",
		Content: []messageContentBlock{{Type: "text", Text: "hello"}},
		Source:  messageSource{Kind: "user"},
		ID:      "msg-0",
	})
	events := []journal.RawEvent{
		{Type: "turn/start", Seq: 0, Data: json.RawMessage(`{"turn":1}`)},
		{Type: "step/start", Seq: 1, Data: json.RawMessage(`{"turn":1,"step":1}`)},
		{Type: "system/message", Seq: 2, Data: json.RawMessage(`{"turn":1,"step":1}`)},
		{Type: "user/message", Seq: 3, Data: userJSON},
		{Type: "assistant/message", Seq: 4, Data: assistantJSON},
		{Type: "tool/result", Seq: 5, Data: resultJSON},
		{Type: "turn/end", Seq: 6, Data: json.RawMessage(`{"turn":1,"reason":{"kind":"completed"}}`)},
		{Type: "turn/start", Seq: 7, Data: json.RawMessage(`{"turn":2}`)},
	}
	state, err := replayEvents(events)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if state.nextTurn != 3 {
		t.Fatalf("next turn = %d, want 3", state.nextTurn)
	}
	if !state.openTurn || state.openStep != 0 {
		t.Fatalf("open turn state = %+v", state)
	}
	if !state.systemSent {
		t.Fatal("system message not replayed")
	}
	if len(state.messages) != 3 {
		t.Fatalf("history = %d messages, want 3: %+v", len(state.messages), state.messages)
	}
	replayed := state.messages[1]
	if replayed.Role != "assistant" || len(replayed.Content) != 3 {
		t.Fatalf("assistant replay = %+v", replayed)
	}
	if replayed.Content[0].Type != "thinking" || replayed.Content[0].Signature != "sig-1" {
		t.Fatalf("thinking replay = %+v", replayed.Content[0])
	}
	if replayed.Content[2].Type != "tool_use" || replayed.Content[2].ID != "call_1" || string(replayed.Content[2].Input) != `{"file_path":"a.txt"}` {
		t.Fatalf("tool call replay = %+v", replayed.Content[2])
	}
	toolMessage := state.messages[2]
	if toolMessage.Role != "user" || toolMessage.Content[0].Type != "tool_result" {
		t.Fatalf("tool result replay = %+v", toolMessage)
	}
}

func TestJSONSinkBoundsStringsAndLines(t *testing.T) {
	output := &bytes.Buffer{}
	sink := NewJSONSink(output)
	long := strings.Repeat("x", 100<<10)
	sink.Text(long)
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("lines = %d", len(lines))
	}
	if len(lines[0]) >= maxProjectedEventBytes {
		t.Fatalf("bounded line = %d bytes, cap %d", len(lines[0]), maxProjectedEventBytes)
	}
	var event map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &event); err != nil {
		t.Fatalf("decode bounded event: %v", err)
	}
	if event["truncated"] != true {
		t.Fatalf("bounded event has no truncated flag: %+v", event)
	}

	// The terminal final event is exempt from the line cap.
	output.Reset()
	sink.Final("session-x", map[string]any{"kind": "completed"}, long)
	if output.Len() < 100<<10 {
		t.Fatalf("final event was truncated: %d bytes", output.Len())
	}
}

func TestPlainSinkHeadlessPrintsOnlyTheAnswer(t *testing.T) {
	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	sink := &PlainSink{Out: out, Err: errOut}
	sink.Thinking("hidden reasoning")
	sink.Text("intermediate text")
	sink.ToolCall("call", "pwsh", map[string]any{"command": "echo hi"})
	sink.ToolResult("call", "completed", "hi", nil)
	sink.Final("session", map[string]any{"kind": "completed"}, "final answer")
	if strings.Contains(out.String(), "intermediate") || strings.Contains(errOut.String(), "hidden") {
		t.Fatalf("headless plain sink leaked non-final output: out=%q err=%q", out.String(), errOut.String())
	}
	if strings.TrimSpace(out.String()) != "final answer" {
		t.Fatalf("headless plain sink output = %q", out.String())
	}
}

func TestSystemPromptIncludesWorkshopInstructions(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, "AGENTS.md"), []byte("HOME RULE: stay inside the workshop."), 0o600); err != nil {
		t.Fatalf("write home AGENTS.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "AGENTS.md"), []byte("WORKSPACE RULE: answer briefly."), 0o600); err != nil {
		t.Fatalf("write workspace AGENTS.md: %v", err)
	}
	prompt := buildSystemPrompt(home, workspace, "deepseek-flash")
	for _, want := range []string{"HOME RULE: stay inside the workshop.", "WORKSPACE RULE: answer briefly.", workspace, "deepseek-flash", "pwsh, read, write, edit, grep, glob"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("system prompt missing %q", want)
		}
	}
	if prompt == "" || len(prompt) > 64<<10 {
		t.Fatalf("system prompt size = %d", len(prompt))
	}
	// A missing AGENTS.md contributes nothing and does not fail.
	empty := buildSystemPrompt(t.TempDir(), t.TempDir(), "deepseek-flash")
	if !strings.Contains(empty, "no AGENTS.md") {
		t.Fatalf("empty prompt = %s", empty)
	}
}

func TestValidateWorkshopHomeRefusesLivePaths(t *testing.T) {
	if err := validateWorkshopHome(`C:\Linhome\home`); err == nil {
		t.Fatal("live home was accepted as a workshop home")
	}
	if err := validateWorkshopHome(`C:\Linhome\home\workshop`); err == nil {
		t.Fatal("path under the live home was accepted")
	}
	dshHome := t.TempDir()
	t.Setenv("DSH_HOME", dshHome)
	if err := validateWorkshopHome(filepath.Join(dshHome, "workshop")); err == nil {
		t.Fatal("path under DSH_HOME was accepted")
	}
	if err := validateWorkshopHome(t.TempDir()); err != nil {
		t.Fatalf("isolated temp home rejected: %v", err)
	}
}

func TestConfigRejectsWorkspaceOutsideHome(t *testing.T) {
	home := t.TempDir()
	config := Config{
		Home:      home,
		Workspace: t.TempDir(),
		APIKey:    "test-key",
		BaseURL:   "http://127.0.0.1:1",
	}
	if _, err := New(config); err == nil {
		t.Fatal("workspace outside the workshop home was accepted")
	}
}

func TestNewSessionIDShape(t *testing.T) {
	first, err := newSessionID()
	if err != nil {
		t.Fatalf("new session id: %v", err)
	}
	second, err := newSessionID()
	if err != nil {
		t.Fatalf("new session id: %v", err)
	}
	if !strings.HasPrefix(first, "session-") || len(first) != len("session-")+36 {
		t.Fatalf("session id = %q", first)
	}
	if first == second {
		t.Fatal("session ids are not unique")
	}
}
