package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/mockllm"
)

// compactCLILongPrompt is long enough that a few turns exceed a small test
// pressure threshold.
func compactCLILongPrompt(turn int) string {
	return "REQUEST-" + string(rune('0'+turn)) + " " + strings.Repeat("alpha detail ", 110)
}

// chatTurn runs one headless `lin chat` turn against the mock endpoint.
func chatTurn(t *testing.T, home, baseURL, sessionID, task string, extra ...string) (int, string, string) {
	t.Helper()
	args := []string{
		"chat",
		"--home", home,
		"--base-url", baseURL,
		"--max-tokens", "64",
		"--headless",
		"--session-id", sessionID,
	}
	args = append(args, extra...)
	args = append(args, task)
	return runCLI(t, args...)
}

// compactionRowCounts returns the compaction row counts of a stored journal.
func compactionRowCounts(t *testing.T, path string) map[string]int {
	t.Helper()
	_, events, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	counts := map[string]int{}
	for _, event := range events {
		counts[event.Type]++
	}
	return counts
}

// latestRestorePointDir returns the newest snapshot directory, failing when none exists.
func latestRestorePointDir(t *testing.T, home string) string {
	t.Helper()
	root := filepath.Join(home, "snapshots", "linhome-compaction")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read restore point root %s: %v", root, err)
	}
	var newest string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if newest == "" || entry.Name() > newest {
			newest = entry.Name()
		}
	}
	if newest == "" {
		t.Fatalf("no restore point was written under %s", root)
	}
	return filepath.Join(root, newest)
}

// TestCompactCLIEndToEnd runs the real CLI: a stored conversation is compacted
// by `lin compact`, the journal verifies, the DSH row sequence is present, and
// the restore point manifest is written and hash-addressed.
func TestCompactCLIEndToEnd(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("answer one", mockllm.Usage{Input: 100, Output: 5}),
		mockllm.TextResponse("answer two", mockllm.Usage{Input: 100, Output: 5}),
		mockllm.TextResponse("answer three", mockllm.Usage{Input: 100, Output: 5}),
		mockllm.TextResponse("EARLIER WORK: the user asked for alpha detail three times; decisions: keep the request markers; next: continue.", mockllm.Usage{Input: 300, Output: 40}),
	)
	defer server.Close()
	home := t.TempDir()
	sessionID := "session-m6-cli-0001"
	for turn := 1; turn <= 3; turn++ {
		code, _, stderr := chatTurn(t, home, server.URL(), sessionID, compactCLILongPrompt(turn))
		if code != exitOK {
			t.Fatalf("seed turn %d failed: code=%d stderr=%s", turn, code, stderr)
		}
	}
	sessionPath, err := journal.FindSessionLog(home, sessionID)
	if err != nil {
		t.Fatalf("find session log: %v", err)
	}
	before, events := mustLoadJournal(t, sessionPath)
	beforeCount := len(events)

	code, stdout, stderr := runCLI(t,
		"compact",
		"--home", home,
		"--session-id", sessionID,
		"--base-url", server.URL(),
		"--context-window", "4096",
		"--headroom-tokens", "64",
		"--retain-tokens", "100",
		"--summary-max-tokens", "256",
	)
	if code != exitOK {
		t.Fatalf("lin compact failed: code=%d stderr=%s", code, stderr)
	}
	for _, want := range []string{"RESULT:", "COMPACTED", "restore-point:", "compaction-id:", "rows:"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("compact output does not contain %q:\n%s", want, stdout)
		}
	}
	if server.RequestCount() != 4 {
		t.Fatalf("model requests = %d, want 4 (3 turns + summary)", server.RequestCount())
	}
	if _, _, verifyErr := journal.VerifyJournal(sessionPath, journal.EncodingZstd, true); verifyErr != nil {
		t.Fatalf("compacted journal does not verify: %v", verifyErr)
	}
	_, after := mustLoadJournal(t, sessionPath)
	if len(after) != beforeCount+4 {
		t.Fatalf("journal rows = %d, want %d (four compaction rows)", len(after), beforeCount+4)
	}
	for _, eventType := range []string{"compaction/start", "compaction/summary", "compaction/end"} {
		if got := countType(after, eventType); got != 1 {
			t.Fatalf("%s rows = %d, want 1", eventType, got)
		}
	}
	var checkpoint userMessageRow
	for _, event := range after {
		if event.Type != "user/message" {
			continue
		}
		var row struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Source struct {
				Kind         string `json:"kind"`
				CompactionID string `json:"compactionId"`
			} `json:"source"`
		}
		if err := json.Unmarshal(event.Data, &row); err != nil {
			continue
		}
		if row.Source.Kind != "compact-checkpoint" {
			continue
		}
		var builder strings.Builder
		for _, block := range row.Content {
			builder.WriteString(block.Text)
		}
		checkpoint.Text = builder.String()
		checkpoint.CompactionID = row.Source.CompactionID
	}
	if !strings.Contains(checkpoint.Text, "<compacted-summary>") || !strings.Contains(checkpoint.Text, "EARLIER WORK") {
		t.Fatalf("checkpoint row framing = %q", checkpoint.Text)
	}
	if checkpoint.CompactionID == "" {
		t.Fatalf("checkpoint row has no compactionId")
	}

	pointDir := latestRestorePointDir(t, home)
	manifestBytes, err := os.ReadFile(filepath.Join(pointDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	manifestHashBytes, err := os.ReadFile(filepath.Join(pointDir, "manifest.sha256"))
	if err != nil {
		t.Fatalf("read manifest hash: %v", err)
	}
	manifestHash := shaHex(manifestBytes)
	if !strings.HasPrefix(string(manifestHashBytes), manifestHash) {
		t.Fatalf("manifest.sha256 does not pin manifest.json")
	}
	var manifest struct {
		FormatVersion int    `json:"formatVersion"`
		SnapshotID    string `json:"snapshotId"`
		Label         string `json:"label"`
		SessionID     string `json:"sessionId"`
		SourcePath    string `json:"sourcePath"`
		Files         []struct {
			Path   string `json:"path"`
			Size   int64  `json:"size"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
		Journal struct {
			EventCount int64 `json:"eventCount"`
		} `json:"journal"`
		Tool struct {
			Name string `json:"name"`
		} `json:"tool"`
	}
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	if manifest.FormatVersion != 1 || manifest.Label != "pre-compaction" || manifest.SessionID != sessionID {
		t.Fatalf("manifest = %+v", manifest)
	}
	if len(manifest.Files) != 1 || manifest.Files[0].SHA256 == "" || manifest.Files[0].Size != before.Bytes {
		t.Fatalf("manifest files = %+v (pre bytes %d)", manifest.Files, before.Bytes)
	}
	if manifest.Journal.EventCount != int64(beforeCount) {
		t.Fatalf("manifest event count = %d, want %d", manifest.Journal.EventCount, beforeCount)
	}
	if manifest.Tool.Name != "lin" {
		t.Fatalf("manifest tool = %+v", manifest.Tool)
	}
}

// TestCompactCLIJSONDryRunAndNoOp covers the machine-readable surface, the
// dry-run mode, and the threshold-gated no-op.
func TestCompactCLIJSONDryRunAndNoOp(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("answer one", mockllm.Usage{Input: 100, Output: 5}),
		mockllm.TextResponse("answer two", mockllm.Usage{Input: 100, Output: 5}),
		mockllm.TextResponse("answer three", mockllm.Usage{Input: 100, Output: 5}),
		mockllm.TextResponse("JSON SUMMARY of the earlier requests, long enough to shrink the span.", mockllm.Usage{Input: 300, Output: 40}),
	)
	defer server.Close()
	home := t.TempDir()
	sessionID := "session-m6-cli-json"
	for turn := 1; turn <= 3; turn++ {
		if code, _, stderr := chatTurn(t, home, server.URL(), sessionID, compactCLILongPrompt(turn)); code != exitOK {
			t.Fatalf("seed turn %d failed: %s", turn, stderr)
		}
	}
	sessionPath, err := journal.FindSessionLog(home, sessionID)
	if err != nil {
		t.Fatalf("find session log: %v", err)
	}
	_, before := mustLoadJournal(t, sessionPath)

	// Dry run: measures and selects, writes nothing.
	code, stdout, stderr := runCLI(t,
		"compact", "--home", home, "--session-id", sessionID, "--base-url", server.URL(),
		"--context-window", "4096", "--headroom-tokens", "64", "--retain-tokens", "100",
		"--dry-run", "--json",
	)
	if code != exitOK {
		t.Fatalf("dry run failed: code=%d stderr=%s", code, stderr)
	}
	var dryReport map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &dryReport); err != nil {
		t.Fatalf("dry-run report is not JSON: %v\n%s", err, stdout)
	}
	if dryReport["mode"] != "dry-run" {
		t.Fatalf("dry-run mode = %v", dryReport["mode"])
	}
	if _, present := dryReport["selection"]; !present {
		t.Fatalf("dry-run report has no selection: %v", dryReport)
	}
	if _, present := dryReport["compaction"]; present {
		t.Fatalf("dry-run report claims a compaction")
	}
	if server.RequestCount() != 3 {
		t.Fatalf("dry run made %d model calls, want 0 after the 3 seeding turns", server.RequestCount()-3)
	}
	if _, after := mustLoadJournal(t, sessionPath); len(after) != len(before) {
		t.Fatalf("dry run wrote %d journal rows", len(after)-len(before))
	}

	// Real compaction with JSON output.
	code, stdout, stderr = runCLI(t,
		"compact", "--home", home, "--session-id", sessionID, "--base-url", server.URL(),
		"--context-window", "4096", "--headroom-tokens", "64", "--retain-tokens", "100",
		"--summary-max-tokens", "256", "--json",
	)
	if code != exitOK {
		t.Fatalf("compact --json failed: code=%d stderr=%s", code, stderr)
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &report); err != nil {
		t.Fatalf("compact report is not JSON: %v\n%s", err, stdout)
	}
	if report["mode"] != "manual" || report["noOp"] != false {
		t.Fatalf("compact report = %v", report)
	}
	if _, present := report["restorePoint"]; !present {
		t.Fatalf("compact report has no restorePoint")
	}
	compaction, ok := report["compaction"].(map[string]any)
	if !ok {
		t.Fatalf("compact report has no compaction")
	}
	for _, field := range []string{"compactionId", "startSeq", "summarySeq", "replacementSeq", "endSeq", "shadowedSeqs", "shadowedTokenCount"} {
		if _, present := compaction[field]; !present {
			t.Fatalf("compaction report missing %q", field)
		}
	}

	// Threshold-gated no-op: a huge window writes nothing.
	countsBefore := compactionRowCounts(t, sessionPath)
	code, stdout, stderr = runCLI(t,
		"compact", "--home", home, "--session-id", sessionID, "--base-url", server.URL(),
		"--if-over-threshold", "--context-window", "1048576", "--headroom-tokens", "1000", "--json",
	)
	if code != exitOK {
		t.Fatalf("gated no-op failed: code=%d stderr=%s", code, stderr)
	}
	var noOpReport map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &noOpReport); err != nil {
		t.Fatalf("no-op report is not JSON: %v", err)
	}
	if noOpReport["noOp"] != true {
		t.Fatalf("gated run was not a no-op: %v", noOpReport)
	}
	if after := compactionRowCounts(t, sessionPath); after["compaction/start"] != countsBefore["compaction/start"] {
		t.Fatalf("no-op added compaction rows")
	}
	if server.RequestCount() != 4 {
		t.Fatalf("no-op made a model call (requests=%d)", server.RequestCount())
	}
}

// TestCompactCLIUsageAndRefusals covers the exit-code contract.
func TestCompactCLIUsageAndRefusals(t *testing.T) {
	home := t.TempDir()
	code, _, stderr := runCLI(t, "compact", "--home", home)
	if code != exitUsage || !strings.Contains(stderr, "--session-id is required") {
		t.Fatalf("missing session id: code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runCLI(t, "compact", "--home", home, "--session-id", "x", "--bogus")
	if code != exitUsage {
		t.Fatalf("unknown flag: code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runCLI(t, "compact", "--home", home, "--session-id", "missing-session", "--base-url", "http://127.0.0.1:9")
	if code != exitVerification || !strings.Contains(stderr, "session not found") {
		t.Fatalf("missing session: code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runCLI(t, "compact", "--home", `C:\Linhome\home`, "--session-id", "x", "--base-url", "http://127.0.0.1:9")
	if code != exitRefusal {
		t.Fatalf("live home: code=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(home, "sessions")); err == nil {
		t.Fatalf("refused run wrote a sessions directory")
	}
}

// TestChatAutoCompactCLI proves the `lin chat --compact-auto` flag wiring: after
// two seeded turns, the third invocation compacts before its own turn.
func TestChatAutoCompactCLI(t *testing.T) {
	server := mockllm.NewServer(
		mockllm.TextResponse("answer one", mockllm.Usage{Input: 100, Output: 5}),
		mockllm.TextResponse("answer two", mockllm.Usage{Input: 100, Output: 5}),
		mockllm.TextResponse("AUTO CLI SUMMARY of the earlier requests, long enough to shrink the span.", mockllm.Usage{Input: 300, Output: 40}),
		mockllm.TextResponse("answer three", mockllm.Usage{Input: 100, Output: 5}),
	)
	defer server.Close()
	home := t.TempDir()
	sessionID := "session-m6-cli-auto"
	for turn := 1; turn <= 2; turn++ {
		if code, _, stderr := chatTurn(t, home, server.URL(), sessionID, compactCLILongPrompt(turn)); code != exitOK {
			t.Fatalf("seed turn %d failed: %s", turn, stderr)
		}
	}
	code, stdout, stderr := runCLI(t,
		"chat",
		"--home", home,
		"--base-url", server.URL(),
		"--max-tokens", "64",
		"--headless", "--json",
		"--session-id", sessionID,
		"--compact-auto",
		"--compact-context-window", "1200",
		"--compact-headroom-tokens", "32",
		"--compact-retain-ratio", "0.05",
		"--compact-max-summary-tokens", "256",
		compactCLILongPrompt(3),
	)
	if code != exitOK {
		t.Fatalf("auto-compacting chat failed: code=%d stderr=%s stdout=%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, `"type":"compaction"`) {
		t.Fatalf("JSON projection has no compaction event:\n%s", stdout)
	}
	sessionPath, err := journal.FindSessionLog(home, sessionID)
	if err != nil {
		t.Fatalf("find session log: %v", err)
	}
	counts := compactionRowCounts(t, sessionPath)
	if counts["compaction/start"] != 1 || counts["compaction/end"] != 1 {
		t.Fatalf("auto compaction rows = %v", counts)
	}
	if _, _, verifyErr := journal.VerifyJournal(sessionPath, journal.EncodingZstd, true); verifyErr != nil {
		t.Fatalf("auto-compacted journal does not verify: %v", verifyErr)
	}
	lastRequest := server.Request(server.RequestCount() - 1)
	messageTexts := recordedMessageTexts(t, lastRequest.JSON)
	if len(messageTexts) == 0 {
		t.Fatalf("last request has no messages")
	}
	if !strings.Contains(strings.Join(messageTexts, "\n"), "<compacted-summary>") {
		t.Fatalf("post-compaction turn request has no checkpoint: %v", messageTexts)
	}
}

// userMessageRow is the narrowed checkpoint row used by the CLI test.
type userMessageRow struct {
	Text         string
	CompactionID string
}

// TestCompactCLIStagedFallback proves the CLI wiring of the M11 staged path on a
// real loopback mock: the region does not fit the requested window, the summary
// is produced by chunked map/merge calls, progress lines are written to stderr,
// the JSON report carries the staged object, and the durable sequence is the
// normal four-row DSH bracket.
func TestCompactCLIStagedFallback(t *testing.T) {
	responses := make([]mockllm.Response, 0, 40)
	for index := 0; index < 40; index++ {
		responses = append(responses, mockllm.TextResponse(
			fmt.Sprintf("STAGED-PARTIAL-%d: earlier requests recorded; next: continue the task.", index+1),
			mockllm.Usage{Input: 100, Output: 20},
		))
	}
	server := mockllm.NewServer(responses...)
	defer server.Close()
	server.SetTokenize(func(content string) int { return len(content) / 4 })
	home := t.TempDir()
	sessionID := "session-m11-cli-staged"
	for turn := 1; turn <= 6; turn++ {
		if code, _, stderr := chatTurn(t, home, server.URL(), sessionID, compactCLILongPrompt(turn)); code != exitOK {
			t.Fatalf("seed turn %d failed: %s", turn, stderr)
		}
	}
	seedRequests := server.RequestCount()
	sessionPath, err := journal.FindSessionLog(home, sessionID)
	if err != nil {
		t.Fatalf("find session log: %v", err)
	}
	_, before := mustLoadJournal(t, sessionPath)

	code, stdout, stderr := runCLI(t,
		"compact",
		"--home", home,
		"--session-id", sessionID,
		"--provider", "local",
		"--base-url", server.URL(),
		"--model", "qwen2.5-7b",
		"--context-window", "4096",
		"--summary-max-tokens", "256",
		"--headroom-tokens", "64",
		"--json",
	)
	if code != exitOK {
		t.Fatalf("staged compact failed: code=%d stderr=%s stdout=%s", code, stderr, stdout)
	}
	if !strings.Contains(stderr, "[staged] map 1/") {
		t.Fatalf("no staged map progress on stderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "[staged] merge 1/") {
		t.Fatalf("no staged merge progress on stderr:\n%s", stderr)
	}
	var report struct {
		Staged *struct {
			MapCalls      int `json:"mapCalls"`
			MergeCalls    int `json:"mergeCalls"`
			Window        int `json:"window"`
			GenerationCap int `json:"generationCap"`
			Calls         []struct {
				Stage string `json:"stage"`
			} `json:"calls"`
		} `json:"staged"`
		Compaction *struct {
			CompactionID string `json:"compactionId"`
		} `json:"compaction"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &report); err != nil {
		t.Fatalf("compact --json stdout is not one JSON report: %v\n%s", err, stdout)
	}
	if report.Staged == nil || report.Compaction == nil {
		t.Fatalf("JSON report lacks staged/compaction: %s", stdout)
	}
	if report.Staged.MapCalls < 2 || report.Staged.MergeCalls < 1 {
		t.Fatalf("staged calls = %d map / %d merge", report.Staged.MapCalls, report.Staged.MergeCalls)
	}
	if report.Staged.Window != 4096 || report.Staged.GenerationCap != 256 {
		t.Fatalf("window/cap = %d/%d", report.Staged.Window, report.Staged.GenerationCap)
	}
	if got, want := server.RequestCount()-seedRequests, len(report.Staged.Calls); got != want {
		t.Fatalf("staged model calls = %d, report says %d", got, want)
	}
	for index, call := range report.Staged.Calls {
		if call.Stage != "map" && call.Stage != "merge" {
			t.Fatalf("call %d has stage %q", index, call.Stage)
		}
	}
	if _, after := mustLoadJournal(t, sessionPath); len(after) != len(before)+4 {
		t.Fatalf("journal rows = %d, want %d", len(after), len(before)+4)
	}
	for _, eventType := range []string{"compaction/start", "compaction/summary", "compaction/end"} {
		if got := countType(mustEvents(t, sessionPath), eventType); got != 1 {
			t.Fatalf("%s rows = %d, want 1", eventType, got)
		}
	}
}

// mustEvents loads a journal's rows only.
func mustEvents(t *testing.T, path string) []journal.RawEvent {
	t.Helper()
	_, events, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	return events
}

// mustLoadJournal loads a journal and returns its decoded facts and rows.
func mustLoadJournal(t *testing.T, path string) (*journal.Journal, []journal.RawEvent) {
	t.Helper()
	_, events, err := journal.LoadFile(path)
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	decoded, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true)
	if err != nil {
		t.Fatalf("verify journal: %v", err)
	}
	return decoded, events
}

// countType counts journal rows of one type.
func countType(events []journal.RawEvent, eventType string) int {
	count := 0
	for _, event := range events {
		if event.Type == eventType {
			count++
		}
	}
	return count
}

// recordedMessageTexts flattens a mock-recorded request's messages to text.
func recordedMessageTexts(t *testing.T, requestJSON map[string]any) []string {
	t.Helper()
	rawMessages, ok := requestJSON["messages"].([]any)
	if !ok {
		return nil
	}
	texts := make([]string, 0, len(rawMessages))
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
		}
		texts = append(texts, builder.String())
	}
	return texts
}
