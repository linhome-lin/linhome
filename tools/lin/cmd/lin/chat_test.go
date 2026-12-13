package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/mockllm"
)

// runChatCLI invokes the whole CLI with an explicit stdin.
func runChatCLI(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runWithInput(args, strings.NewReader(stdin), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// TestCompactConfigFlags pins the automatic-compaction policy wiring, including
// the M9 small-model opt-in: --compact-allow-small-model creates the policy and
// reaches CompactConfig.AllowSmallModel, while an unrelated flag does not.
func TestCompactConfigFlags(t *testing.T) {
	flags, err := parseFlags([]string{"--compact-auto", "--compact-allow-small-model"}, chatFlagSpecs())
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	compact, err := compactConfigFromFlags(flags)
	if err != nil {
		t.Fatalf("compactConfigFromFlags: %v", err)
	}
	if compact == nil || !compact.Auto || !compact.AllowSmallModel {
		t.Fatalf("compact config = %+v, want auto + allow-small-model", compact)
	}
	flags, err = parseFlags([]string{"--compact-allow-small-model"}, chatFlagSpecs())
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	compact, err = compactConfigFromFlags(flags)
	if err != nil {
		t.Fatalf("compactConfigFromFlags: %v", err)
	}
	if compact == nil || compact.Auto || !compact.AllowSmallModel {
		t.Fatalf("compact config = %+v, want the policy with auto off", compact)
	}
	// The local route narrows the 65,536-token DSH headroom default to a quarter
	// of the real window; an explicit value always wins.
	if got := resolveLocalHeadroom(compact.HeadroomTokens, 8192, false); got != 2048 {
		t.Fatalf("local headroom default = %d, want window/4 (2048)", got)
	}
	if got := resolveLocalHeadroom(1024, 8192, true); got != 1024 {
		t.Fatalf("explicit local headroom = %d, want 1024", got)
	}
	if got := resolveLocalHeadroom(65536, 0, false); got != 65536 {
		t.Fatalf("unknown-window headroom = %d, want the shipped default", got)
	}
	// The M11 wide windows keep the same quarter-window rule, so the pressure
	// threshold and the staged chunker both scale with the real /props window.
	if got := resolveLocalHeadroom(65536, 16384, false); got != 4096 {
		t.Fatalf("16K-window headroom = %d, want 4096", got)
	}
	if got := resolveLocalHeadroom(65536, 32768, false); got != 8192 {
		t.Fatalf("32K-window headroom = %d, want 8192", got)
	}
}

func parseChatEvents(t *testing.T, stdout string) []map[string]any {
	t.Helper()
	var events []map[string]any
	scanner := bufio.NewScanner(strings.NewReader(stdout))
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

func requireWorkshopKey(t *testing.T) {
	t.Helper()
	t.Setenv("DEEPSEEK_API_KEY", "test-key")
}

func TestChatUsageSafetyAndConfigurationFailures(t *testing.T) {
	code, stdout, _ := runChatCLI(t, "", "chat", "--help")
	if code != exitOK || !strings.Contains(stdout, "lin chat") {
		t.Fatalf("chat --help: code=%d stdout=%q", code, stdout)
	}

	// A grammar error still honors the --json error-event contract.
	code, stdout, _ = runChatCLI(t, "", "chat", "--headless", "--json", "--bogus")
	if code != exitUsage {
		t.Fatalf("unknown flag: code=%d", code)
	}
	events := parseChatEvents(t, stdout)
	if len(events) != 1 || events[0]["type"] != "error" {
		t.Fatalf("json usage error events = %+v", events)
	}

	// The key is read from DEEPSEEK_API_KEY only.
	t.Setenv("DEEPSEEK_API_KEY", "")
	code, stdout, _ = runChatCLI(t, "", "chat", "--headless", "--json", "--home", t.TempDir(), "task")
	if code != exitUsage {
		t.Fatalf("missing key: code=%d", code)
	}
	events = parseChatEvents(t, stdout)
	if len(events) != 1 || events[0]["type"] != "error" || !strings.Contains(events[0]["message"].(string), "DEEPSEEK_API_KEY") {
		t.Fatalf("missing key error event = %+v", events)
	}

	// The live home is refused before anything is created (exit 4).
	requireWorkshopKey(t)
	code, stdout, stderr := runChatCLI(t, "", "chat", "--headless", "--json", "--home", `C:\Linhome\home`, "task")
	if code != exitRefusal {
		t.Fatalf("live home: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, "refusing") {
		t.Fatalf("live home stderr = %q", stderr)
	}
	if !strings.Contains(stdout, `"type":"error"`) {
		t.Fatalf("live home stdout = %q", stdout)
	}

	// An empty headless task is a usage error, not an empty model call.
	code, _, _ = runChatCLI(t, "", "chat", "--headless", "--json", "--home", t.TempDir())
	if code != exitUsage {
		t.Fatalf("empty task: code=%d", code)
	}
}

// A loopback base URL is a local inference server: it needs no API key and the
// whole `lin chat` turn must complete without DEEPSEEK_API_KEY set.
func TestChatLoopbackBaseURLNeedsNoKey(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("DEEPSEEK_BASE_URL", "")
	server := mockllm.NewServer(mockllm.TextResponse("local hello", mockllm.Usage{Input: 12, Output: 2}))
	defer server.Close()

	home := filepath.Join(t.TempDir(), "home")
	code, stdout, stderr := runChatCLI(t, "", "chat", "--headless", "--json",
		"--home", home, "--effort", "off", "--base-url", server.URL(), "task")
	if code != exitOK {
		t.Fatalf("loopback chat without a key: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "local hello") {
		t.Fatalf("loopback chat stdout = %q, want the model text", stdout)
	}
	if server.RequestCount() == 0 {
		t.Fatal("loopback chat never reached the local endpoint")
	}
}

func TestChatHeadlessEndToEndAndJournalVerify(t *testing.T) {
	requireWorkshopKey(t)
	server := mockllm.NewServer(
		mockllm.ToolCallResponse("I should print the marker.", []mockllm.ToolCall{{
			ID:        "call_cli",
			Name:      "pwsh",
			Arguments: `{"command":"Write-Output M1_CLI_MARKER","description":"Print the CLI marker."}`,
		}}, mockllm.Usage{Input: 11, Output: 4, CacheRead: 40}),
		mockllm.ThinkingTextResponse("The shell printed the marker.", "CLI marker: M1_CLI_MARKER.", "sig-cli", mockllm.Usage{Input: 20, Output: 6}),
	)
	defer server.Close()
	home := t.TempDir()
	sessionID := "session-cli-accept"
	run := func(task string) (int, []map[string]any, string) {
		code, stdout, stderr := runChatCLI(t, "", "chat", "--headless", "--json",
			"--home", home, "--base-url", server.URL(), "--session-id", sessionID,
			"--max-turns", "4", task)
		return code, parseChatEvents(t, stdout), stderr
	}

	code, events, stderr := run("Print the marker with the read-only shell.")
	if code != exitOK {
		t.Fatalf("first chat run: code=%d stderr=%q", code, stderr)
	}
	if len(events) < 5 {
		t.Fatalf("projection events = %d", len(events))
	}
	last := events[len(events)-1]
	if last["type"] != "final" || last["reason"].(map[string]any)["kind"] != "completed" {
		t.Fatalf("final event = %+v", last)
	}
	if !strings.Contains(last["text"].(string), "M1_CLI_MARKER") {
		t.Fatalf("final text = %q", last["text"])
	}
	var sawToolResult bool
	for _, event := range events {
		if event["type"] == "tool_result" && strings.Contains(event["result"].(string), "M1_CLI_MARKER") {
			sawToolResult = true
		}
	}
	if !sawToolResult {
		t.Fatalf("no tool_result carried the shell marker: %+v", events)
	}

	// The acceptance oracle: the offline journal verifier accepts the journal.
	path, err := journal.FindSessionLog(home, sessionID)
	if err != nil {
		t.Fatalf("find chat journal: %v", err)
	}
	code, stdout, stderr := runCLI(t, "journal", "verify", path, "--require-complete")
	if code != exitOK {
		t.Fatalf("journal verify: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "VERIFIED") {
		t.Fatalf("journal verify output = %q", stdout)
	}
	code, stdout, _ = runCLI(t, "journal", "inspect", path, "--json")
	if code != exitOK {
		t.Fatalf("journal inspect: code=%d", code)
	}
	var inspected map[string]any
	if err := json.Unmarshal([]byte(stdout), &inspected); err != nil {
		t.Fatalf("inspect json: %v", err)
	}
	header := inspected["header"].(map[string]any)
	if header["id"] != sessionID || inspected["eventCount"].(float64) < 10 {
		t.Fatalf("inspected journal = %+v", inspected)
	}

	// Resume through the CLI; seq must continue and history must be replayed.
	server.Append(mockllm.TextResponse("CLI resumed answer.", mockllm.Usage{Input: 30, Output: 5}))
	code, events, stderr = run("Follow up.")
	if code != exitOK {
		t.Fatalf("resumed chat run: code=%d stderr=%q", code, stderr)
	}
	last = events[len(events)-1]
	if last["type"] != "final" || last["text"] != "CLI resumed answer." {
		t.Fatalf("resumed final = %+v", last)
	}
	if session := events[0]; session["sessionId"] != sessionID {
		t.Fatalf("resumed session identity = %+v", session)
	}
	if server.RequestCount() != 3 {
		t.Fatalf("model calls = %d, want 3", server.RequestCount())
	}
	history := server.Request(2).JSON["messages"].([]any)
	if len(history) != 5 {
		t.Fatalf("resumed request history = %d messages, want 5: %+v", len(history), history)
	}
	roles := make([]string, len(history))
	for index, message := range history {
		roles[index] = message.(map[string]any)["role"].(string)
	}
	if strings.Join(roles, ",") != "user,assistant,user,assistant,user" {
		t.Fatalf("resumed request roles = %v", roles)
	}
	code, stdout, _ = runCLI(t, "journal", "verify", path, "--require-complete")
	if code != exitOK || !strings.Contains(stdout, "VERIFIED") {
		t.Fatalf("journal verify after resume: code=%d stdout=%q", code, stdout)
	}
}

func TestChatHeadlessFailureExitsNonzero(t *testing.T) {
	requireWorkshopKey(t)
	truncated := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{}}}\n\n"
	server := mockllm.NewServer(mockllm.RawResponse(truncated))
	defer server.Close()
	home := t.TempDir()
	sessionID := "session-cli-broken"
	code, stdout, stderr := runChatCLI(t, "", "chat", "--headless", "--json",
		"--home", home, "--base-url", server.URL(), "--session-id", sessionID, "task")
	if code != exitRuntime {
		t.Fatalf("malformed stream: code=%d stderr=%q", code, stderr)
	}
	events := parseChatEvents(t, stdout)
	last := events[len(events)-1]
	if last["type"] != "final" || last["reason"].(map[string]any)["kind"] != "error" {
		t.Fatalf("failure final event = %+v", last)
	}
	path, err := journal.FindSessionLog(home, sessionID)
	if err != nil {
		t.Fatalf("find journal: %v", err)
	}
	if code, stdout, _ := runCLI(t, "journal", "verify", path, "--require-complete"); code != exitOK {
		t.Fatalf("journal invalid after failed turn: code=%d stdout=%q", code, stdout)
	}
}

func TestChatPlainHeadlessAndInteractive(t *testing.T) {
	requireWorkshopKey(t)
	server := mockllm.NewServer(
		mockllm.TextResponse("plain answer", mockllm.Usage{Input: 4, Output: 2}),
		mockllm.TextResponse("interactive one", mockllm.Usage{Input: 4, Output: 2}),
		mockllm.TextResponse("interactive two", mockllm.Usage{Input: 6, Output: 2}),
	)
	defer server.Close()

	// Headless plain mode prints the final answer on stdout only.
	home := t.TempDir()
	code, stdout, stderr := runChatCLI(t, "", "chat", "--headless",
		"--home", home, "--base-url", server.URL(), "--session-id", "session-cli-plain", "task")
	if code != exitOK {
		t.Fatalf("plain headless: code=%d stderr=%q", code, stderr)
	}
	if strings.TrimSpace(stdout) != "plain answer" {
		t.Fatalf("plain headless stdout = %q", stdout)
	}

	// The line-oriented REPL runs one turn per stdin line.
	code, stdout, stderr = runChatCLI(t, "first\nsecond\n/exit\n", "chat", "--home", t.TempDir(),
		"--base-url", server.URL(), "--session-id", "session-cli-repl")
	if code != exitOK {
		t.Fatalf("interactive: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "interactive one") || !strings.Contains(stdout, "interactive two") {
		t.Fatalf("interactive stdout = %q", stdout)
	}
	if strings.Count(stdout, "interactive one") != 1 || strings.Count(stdout, "interactive two") != 1 {
		t.Fatalf("interactive text duplicated: %q", stdout)
	}
	if !strings.Contains(stderr, "lin> ") {
		t.Fatalf("interactive prompt missing from stderr: %q", stderr)
	}
}

func TestChatAutoSessionIDAppearsInProjection(t *testing.T) {
	requireWorkshopKey(t)
	server := mockllm.NewServer(mockllm.TextResponse("auto id answer", mockllm.Usage{Input: 3, Output: 2}))
	defer server.Close()
	home := t.TempDir()
	code, stdout, stderr := runChatCLI(t, "", "chat", "--headless", "--json",
		"--home", home, "--base-url", server.URL(), "task")
	if code != exitOK {
		t.Fatalf("auto id run: code=%d stderr=%q", code, stderr)
	}
	events := parseChatEvents(t, stdout)
	sessionID, _ := events[0]["sessionId"].(string)
	if !strings.HasPrefix(sessionID, "session-") {
		t.Fatalf("auto session id = %q", sessionID)
	}
	path, err := journal.FindSessionLog(home, sessionID)
	if err != nil {
		t.Fatalf("auto session journal missing: %v", err)
	}
	if filepath.Base(path) != journal.LogFilename {
		t.Fatalf("journal filename = %q", filepath.Base(path))
	}
	if _, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true); err != nil {
		t.Fatalf("auto session journal invalid: %v", err)
	}
}
