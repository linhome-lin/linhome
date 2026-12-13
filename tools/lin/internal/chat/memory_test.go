package chat

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/memory"
	"github.com/linhome/lin/internal/mockllm"
)

// createMemoryFixture writes a small living-memory store into a temp dir and
// returns its path. Writes happen through the memory package, so the fixture is
// a real plugin-schema database (schema, FTS triggers and checksums included).
func createMemoryFixture(t *testing.T, entries []memory.WriteOptions) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "memory.sqlite3")
	store, err := memory.Open(memory.Options{Path: path, ReadWrite: true, SessionID: testSessionID})
	if err != nil {
		t.Fatalf("open memory fixture: %v", err)
	}
	for _, entry := range entries {
		if _, err := store.Write(context.Background(), entry); err != nil {
			store.Close()
			t.Fatalf("write memory fixture %q: %v", entry.Title, err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close memory fixture: %v", err)
	}
	return path
}

// requestTools returns the tool names of one recorded model request.
func requestTools(t *testing.T, request mockllm.RecordedRequest) []string {
	t.Helper()
	tools, ok := request.JSON["tools"].([]any)
	if !ok {
		t.Fatalf("request has no tools array: %+v", request.JSON)
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		object, ok := tool.(map[string]any)
		if !ok {
			continue
		}
		if name, ok := object["name"].(string); ok {
			names = append(names, name)
		}
	}
	return names
}

// requestSystem returns the system prompt of one recorded model request.
func requestSystem(t *testing.T, request mockllm.RecordedRequest) string {
	t.Helper()
	system, _ := request.JSON["system"].(string)
	return system
}

// journalToolResults returns every tool/result payload in a stored journal.
func journalToolResults(t *testing.T, path string) []toolResultEventData {
	t.Helper()
	_, events, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	results := make([]toolResultEventData, 0, 2)
	for _, event := range events {
		if event.Type != "tool/result" {
			continue
		}
		var data toolResultEventData
		if err := json.Unmarshal(event.Data, &data); err != nil {
			t.Fatalf("decode tool/result: %v", err)
		}
		results = append(results, data)
	}
	return results
}

func TestChatInjectsMemoryBlockAndRegistersTool(t *testing.T) {
	path := createMemoryFixture(t, []memory.WriteOptions{{
		Type: "fact", Title: "injected anchor entry for the line",
		Content: "lin chat reads this row from the attached living-memory store",
		Space:   "hand",
	}})
	server := mockllm.NewServer(mockllm.TextResponse("memory attached", mockllm.Usage{Input: 10, Output: 3}))
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	config.Memory = &MemoryConfig{Path: path, InjectMaxBytes: 4096}
	runner, _ := startRunner(t, config)

	outcome := runner.RunTurn(context.Background(), "hello with memory")
	if outcome.Err != nil || !outcome.Completed {
		t.Fatalf("turn = %+v", outcome)
	}
	if !strings.Contains(runner.systemPrompt, "## Living memory (read-only injection)") {
		t.Fatalf("system prompt has no memory block:\n%s", runner.systemPrompt)
	}
	if !strings.Contains(runner.systemPrompt, "injected anchor entry for the line") {
		t.Fatalf("system prompt does not carry the injected memory title:\n%s", runner.systemPrompt)
	}
	request := server.Request(0)
	if system := requestSystem(t, request); !strings.Contains(system, "## Living memory") {
		t.Fatalf("request system prompt lost the memory block")
	}
	names := requestTools(t, request)
	hasMemory := false
	for _, name := range names {
		if name == "memory" {
			hasMemory = true
		}
	}
	if !hasMemory {
		t.Fatalf("request tools = %v, want a memory tool", names)
	}
	// The durable system/message row matches the wire prompt.
	_, events, err := journal.LoadFile(runner.SessionPath())
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	foundSystem := false
	for _, event := range events {
		if event.Type != "system/message" {
			continue
		}
		if strings.Contains(string(event.Data), "injected anchor entry for the line") {
			foundSystem = true
		}
	}
	if !foundSystem {
		t.Fatalf("journal system/message does not carry the injected block")
	}
}

func TestMemoryToolSearchReachesTheModel(t *testing.T) {
	path := createMemoryFixture(t, []memory.WriteOptions{{
		Type: "fact", Title: "searchable memory contract entry",
		Content: "the plugin schema and FTS triggers are unchanged",
		Space:   "hand",
	}})
	server := mockllm.NewServer(
		mockllm.ToolCallResponse("Looking in memory.", []mockllm.ToolCall{{
			ID:        "call_mem_1",
			Name:      "memory",
			Arguments: `{"action":"search","query":"searchable memory","limit":5}`,
		}}, mockllm.Usage{Input: 12, Output: 5}),
		mockllm.TextResponse("The memory search found the contract entry.", mockllm.Usage{Input: 20, Output: 9}),
	)
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	config.Memory = &MemoryConfig{Path: path, InjectMaxBytes: 4096}
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "search memory for the contract entry")
	if outcome.Err != nil || !outcome.Completed {
		t.Fatalf("turn = %+v", outcome)
	}
	results := journalToolResults(t, runner.SessionPath())
	if len(results) != 1 {
		t.Fatalf("tool results = %d, want 1", len(results))
	}
	result := results[0]
	if result.Message.IsError {
		t.Fatalf("memory tool returned an error: %+v", result)
	}
	text := result.Message.Content[0].Text
	if !strings.Contains(text, `"action":"search"`) || !strings.Contains(text, "searchable memory contract entry") {
		t.Fatalf("memory tool result = %s", text)
	}
	// The second request must carry the tool result back to the model.
	if server.RequestCount() != 2 {
		t.Fatalf("model requests = %d, want 2", server.RequestCount())
	}
}

func TestMemoryWriteDisabledUnlessFlag(t *testing.T) {
	path := createMemoryFixture(t, []memory.WriteOptions{{
		Type: "fact", Title: "existing memory entry", Content: "still here", Space: "hand",
	}})
	server := mockllm.NewServer(
		mockllm.ToolCallResponse("Trying to write.", []mockllm.ToolCall{{
			ID:        "call_mem_write_denied",
			Name:      "memory",
			Arguments: `{"action":"write","type":"fact","title":"should not be written","content":"denied","space":"hand"}`,
		}}, mockllm.Usage{Input: 9, Output: 4}),
		mockllm.TextResponse("The write was refused.", mockllm.Usage{Input: 15, Output: 6}),
	)
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	config.Memory = &MemoryConfig{Path: path, InjectMaxBytes: 2048}
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "write a memory")
	if outcome.Err != nil || !outcome.Completed {
		t.Fatalf("turn = %+v", outcome)
	}
	results := journalToolResults(t, runner.SessionPath())
	if len(results) != 1 || !results[0].Message.IsError {
		t.Fatalf("write result = %+v, want one model-facing error", results)
	}
	text := results[0].Message.Content[0].Text
	if !strings.Contains(text, "read-only") && !strings.Contains(text, "--memory-write") {
		t.Fatalf("write refusal text = %q", text)
	}
	if results[0].Error == nil || results[0].Error.Code != "MEMORY_READ_ONLY" {
		t.Fatalf("write refusal error meta = %+v", results[0].Error)
	}
	// The store is unchanged.
	store, err := memory.Open(memory.Options{Path: path})
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer store.Close()
	search, err := store.Search(context.Background(), memory.SearchOptions{Query: "should not be written", Limit: 5})
	if err != nil {
		t.Fatalf("search after refused write: %v", err)
	}
	if len(search.Hits) != 0 {
		t.Fatalf("refused write landed: %+v", search.Hits)
	}
}

func TestMemoryWriteEnabledRoundTrip(t *testing.T) {
	path := createMemoryFixture(t, nil)
	server := mockllm.NewServer(
		mockllm.ToolCallResponse("Writing one memory.", []mockllm.ToolCall{{
			ID:        "call_mem_write_ok",
			Name:      "memory",
			Arguments: `{"action":"write","type":"fact","title":"written by the chat agent","content":"chat tool write round trip","space":"hand"}`,
		}}, mockllm.Usage{Input: 9, Output: 4}),
		mockllm.TextResponse("The memory was written.", mockllm.Usage{Input: 15, Output: 6}),
	)
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	config.Memory = &MemoryConfig{Path: path, Write: true, InjectMaxBytes: 2048}
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "write one memory")
	if outcome.Err != nil || !outcome.Completed {
		t.Fatalf("turn = %+v", outcome)
	}
	results := journalToolResults(t, runner.SessionPath())
	if len(results) != 1 || results[0].Message.IsError {
		t.Fatalf("write result = %+v", results)
	}
	text := results[0].Message.Content[0].Text
	if !strings.Contains(text, `"action":"write"`) || !strings.Contains(text, `"id"`) {
		t.Fatalf("write result = %s", text)
	}
	// Reopen read-only and confirm the row is plugin-schema-readable.
	store, err := memory.Open(memory.Options{Path: path})
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer store.Close()
	search, err := store.Search(context.Background(), memory.SearchOptions{Query: "chat tool write round trip", Limit: 5})
	if err != nil {
		t.Fatalf("search written row: %v", err)
	}
	if len(search.Hits) != 1 || search.Hits[0].Title != "written by the chat agent" {
		t.Fatalf("written row search = %+v", search.Hits)
	}
}

func TestChatRefusesLiveMemoryPath(t *testing.T) {
	liveHome := t.TempDir()
	t.Setenv("DSH_HOME", liveHome)
	liveDir := filepath.Join(liveHome, "dsh-living-memory")
	if err := os.MkdirAll(liveDir, 0o755); err != nil {
		t.Fatalf("create live dir: %v", err)
	}
	server := mockllm.NewServer(mockllm.TextResponse("unused", mockllm.Usage{}))
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	config.Memory = &MemoryConfig{Path: filepath.Join(liveDir, "memory.sqlite3"), InjectMaxBytes: 1024}
	_, err := New(config)
	if err == nil {
		t.Fatalf("New accepted the live memory path")
	}
	if !strings.Contains(err.Error(), "live") {
		t.Fatalf("error = %v, want a live-path refusal", err)
	}
}

func TestMemoryInjectionCapHoldsInSystemPrompt(t *testing.T) {
	entries := make([]memory.WriteOptions, 0, 8)
	for index := 0; index < 8; index++ {
		entries = append(entries, memory.WriteOptions{
			Type:    "fact",
			Title:   "capped injection entry number " + string(rune('a'+index)),
			Content: "this content is long enough that the injection block will exceed a tiny cap and have to truncate",
			Space:   "hand",
		})
	}
	path := createMemoryFixture(t, entries)
	server := mockllm.NewServer(mockllm.TextResponse("ok", mockllm.Usage{}))
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	config.Memory = &MemoryConfig{Path: path, InjectMaxBytes: 300}
	runner, _ := startRunner(t, config)
	prompt := runner.systemPrompt
	index := strings.Index(prompt, "## Living memory (read-only injection)")
	if index < 0 {
		t.Fatalf("memory block missing from the prompt")
	}
	block := strings.TrimSpace(prompt[index:])
	if len(block) > 300 {
		t.Fatalf("injected block is %d bytes, cap 300:\n%s", len(block), block)
	}
	if !strings.Contains(block, "capped at 300 bytes") {
		t.Fatalf("capped block lacks the truncation marker:\n%s", block)
	}
}

func TestChatWithoutMemoryAttachesNoTool(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("plain turn", mockllm.Usage{}))
	defer server.Close()
	config := baseConfig(t, server.URL(), nil)
	runner, _ := startRunner(t, config)
	outcome := runner.RunTurn(context.Background(), "no memory configured")
	if outcome.Err != nil {
		t.Fatalf("turn: %v", outcome.Err)
	}
	if strings.Contains(runner.systemPrompt, "## Living memory") {
		t.Fatalf("memory block leaked into a memoryless run")
	}
	for _, name := range requestTools(t, server.Request(0)) {
		if name == "memory" {
			t.Fatalf("memory tool registered without a store")
		}
	}
}
