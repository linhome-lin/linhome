package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/memory"
	"github.com/linhome/lin/internal/mockllm"
)

// copyMemoryFixture creates a small plugin-schema store at path.
func copyMemoryFixture(t *testing.T, path string, entries []memory.WriteOptions) {
	t.Helper()
	store, err := memory.Open(memory.Options{Path: path, ReadWrite: true, SessionID: "session-cli-fixture"})
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	for _, entry := range entries {
		if _, err := store.Write(context.Background(), entry); err != nil {
			store.Close()
			t.Fatalf("write fixture: %v", err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
}

// requestToolNames returns the model-visible tool names of one request.
func requestToolNames(t *testing.T, body map[string]any) []string {
	t.Helper()
	tools, ok := body["tools"].([]any)
	if !ok {
		t.Fatalf("request has no tools: %+v", body)
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		if object, ok := tool.(map[string]any); ok {
			if name, ok := object["name"].(string); ok {
				names = append(names, name)
			}
		}
	}
	return names
}

func TestChatMemoryFlagValidation(t *testing.T) {
	requireWorkshopKey(t)
	home := t.TempDir()
	code, _, stderr := runChatCLI(t, "", "chat", "--headless", "--home", home, "--memory-inject-bytes", "-1", "task")
	if code != exitUsage {
		t.Fatalf("negative inject bytes: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runChatCLI(t, "", "chat", "--headless", "--home", home, "--memory-space", "hand", "task")
	if code != exitUsage || !strings.Contains(stderr, "--memory-db") {
		t.Fatalf("memory-space without store: code=%d stderr=%q", code, stderr)
	}
	// A read-only attach to a missing database fails before the model call.
	missing := filepath.Join(t.TempDir(), "missing.sqlite3")
	code, _, stderr = runChatCLI(t, "", "chat", "--headless", "--json", "--home", home, "--memory-db", missing, "task")
	if code != exitRuntime || !strings.Contains(stderr, "memory") {
		t.Fatalf("missing memory db: code=%d stderr=%q", code, stderr)
	}
}

func TestChatMemoryDefaultPathAndInjection(t *testing.T) {
	requireWorkshopKey(t)
	home := t.TempDir()
	// The default attachment is <home>/memory.sqlite3; create it read-write, then
	// run chat without --memory-db or --memory-write.
	copyMemoryFixture(t, filepath.Join(home, "memory.sqlite3"), []memory.WriteOptions{{
		Type: "fact", Title: "cli injected memory title", Content: "read through the default home path", Space: "hand",
	}})
	server := mockllm.NewServer(mockllm.TextResponse("memory CLI answer", mockllm.Usage{Input: 10, Output: 3}))
	defer server.Close()
	code, stdout, stderr := runChatCLI(t, "", "chat", "--headless", "--json",
		"--home", home, "--base-url", server.URL(), "say hi")
	if code != exitOK {
		t.Fatalf("memory chat: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	events := parseChatEvents(t, stdout)
	last := events[len(events)-1]
	if last["type"] != "final" || last["text"] != "memory CLI answer" {
		t.Fatalf("final = %+v", last)
	}
	request := server.Request(0)
	system, _ := request.JSON["system"].(string)
	if !strings.Contains(system, "## Living memory (read-only injection)") || !strings.Contains(system, "cli injected memory title") {
		t.Fatalf("system prompt has no injected memory:\n%s", system)
	}
	names := requestToolNames(t, request.JSON)
	hasMemory := false
	for _, name := range names {
		if name == "memory" {
			hasMemory = true
		}
	}
	if !hasMemory {
		t.Fatalf("tools = %v, want memory", names)
	}
}

func TestChatMemoryWriteCreatesFreshStore(t *testing.T) {
	requireWorkshopKey(t)
	home := t.TempDir()
	server := mockllm.NewServer(mockllm.TextResponse("wrote nothing yet", mockllm.Usage{Input: 8, Output: 3}))
	defer server.Close()
	code, _, stderr := runChatCLI(t, "", "chat", "--headless", "--json",
		"--home", home, "--base-url", server.URL(), "--memory-write", "hello")
	if code != exitOK {
		t.Fatalf("memory-write chat: code=%d stderr=%q", code, stderr)
	}
	// --memory-write created <home>/memory.sqlite3 with the plugin schema.
	path := filepath.Join(home, "memory.sqlite3")
	store, err := memory.Open(memory.Options{Path: path})
	if err != nil {
		t.Fatalf("open created store read-only: %v", err)
	}
	defer store.Close()
	caps := store.Caps()
	if !caps.FTS || !caps.Edges || !caps.Boards {
		t.Fatalf("created store capabilities = %+v", caps)
	}
	counts, err := store.Stats(context.Background())
	if err != nil {
		t.Fatalf("created store stats: %v", err)
	}
	if counts.Active != 0 {
		t.Fatalf("created store has %d active rows, want 0", counts.Active)
	}
}

func TestChatMemoryRefusesLiveDatabase(t *testing.T) {
	requireWorkshopKey(t)
	liveHome := t.TempDir()
	t.Setenv("DSH_HOME", liveHome)
	liveDir := filepath.Join(liveHome, "dsh-living-memory")
	if err := os.MkdirAll(liveDir, 0o755); err != nil {
		t.Fatalf("create live dir: %v", err)
	}
	code, _, stderr := runChatCLI(t, "", "chat", "--headless", "--json",
		"--home", t.TempDir(), "--memory-db", filepath.Join(liveDir, "memory.sqlite3"), "task")
	if code == exitOK {
		t.Fatalf("chat accepted the live memory path: %q", stderr)
	}
	if !strings.Contains(stderr, "live") {
		t.Fatalf("stderr = %q, want a live-path refusal", stderr)
	}
}

// findLiveMemoryDatabase returns the line's plugin store path, or "".
func findLiveMemoryDatabase() string {
	candidates := make([]string, 0, 3)
	if override := os.Getenv("LIN_LIVE_MEMORY_DB"); override != "" {
		candidates = append(candidates, override)
	}
	if dshHome := os.Getenv("DSH_HOME"); dshHome != "" {
		candidates = append(candidates, filepath.Join(dshHome, "dsh-living-memory", "memory.sqlite3"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".dsh", "dsh-living-memory", "memory.sqlite3"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

// copyMemoryDatabaseFiles copies the main file and WAL side files into dir.
func copyMemoryDatabaseFiles(t *testing.T, source, dir string) string {
	t.Helper()
	target := filepath.Join(dir, "memory.sqlite3")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		contents, err := os.ReadFile(source + suffix)
		if err != nil {
			continue
		}
		if err := os.WriteFile(target+suffix, contents, 0o600); err != nil {
			t.Fatalf("copy %s: %v", source+suffix, err)
		}
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("copied database missing: %v", err)
	}
	return target
}

// TestChatMemoryWritesIntoRealCopy is the end-to-end M5 acceptance turn: a real
// plugin database copy is attached writable to the CLI, the scripted model calls
// the memory write tool, and the row lands through the plugin's real schema. The
// live store itself is never opened.
func TestChatMemoryWritesIntoRealCopy(t *testing.T) {
	requireWorkshopKey(t)
	live := findLiveMemoryDatabase()
	if live == "" {
		t.Skip("no live dsh-living-memory database on this machine; real-copy CLI drill skipped")
	}
	home := t.TempDir()
	copied := copyMemoryDatabaseFiles(t, live, home)
	server := mockllm.NewServer(
		mockllm.ToolCallResponse("Writing into the copied store.", []mockllm.ToolCall{{
			ID:        "call_real_copy_write",
			Name:      "memory",
			Arguments: `{"action":"write","type":"fact","title":"M5 CLI round trip on a real copy","content":"written by lin chat into a copy of the plugin database","space":"global"}`,
		}}, mockllm.Usage{Input: 12, Output: 5}),
		mockllm.TextResponse("The copy round trip completed.", mockllm.Usage{Input: 20, Output: 6}),
	)
	defer server.Close()
	code, stdout, stderr := runChatCLI(t, "", "chat", "--headless", "--json",
		"--home", home, "--base-url", server.URL(), "--memory-db", copied, "--memory-write", "write a memory")
	if code != exitOK {
		t.Fatalf("real-copy chat: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	// Reopen the copy read-only and find the row the tool wrote.
	store, err := memory.Open(memory.Options{Path: copied})
	if err != nil {
		t.Fatalf("reopen copied store: %v", err)
	}
	defer store.Close()
	search, err := store.Search(context.Background(), memory.SearchOptions{Query: "M5 CLI round trip", Limit: 5})
	if err != nil {
		t.Fatalf("search real copy: %v", err)
	}
	found := false
	for _, hit := range search.Hits {
		if hit.Title == "M5 CLI round trip on a real copy" && hit.Space == "global" {
			found = true
		}
	}
	if !found {
		t.Fatalf("CLI-written row not found in the real copy: %+v", search.Hits)
	}
	// The live store path is refused by the same CLI wiring.
	code, _, stderr = runChatCLI(t, "", "chat", "--headless", "--json",
		"--home", t.TempDir(), "--memory-db", live, "task")
	if code == exitOK || !strings.Contains(stderr, "live") {
		t.Fatalf("live path was not refused: code=%d stderr=%q", code, stderr)
	}
}
