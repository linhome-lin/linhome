//go:build windows || linux || darwin

// M6 compaction acceptance: the SHIPPED DSH reader, resume validation, surface
// fold, and writer all accept a journal that `lin compact` compacted.
//
// The drill builds a real lin session against a loopback mock Messages endpoint
// (no network, no provider spend), compacts it with the mock summary, and then
// runs tools/m6/dsh-compaction-reader.mjs over the copied sessions root. The
// Node harness imports the installed harness modules from DSH_APP read-only:
// session-persistence-jsonl, dsh-session checkSessionLog, session-data-persisted,
// session-store validateSessionLog/foldSurface, and the write handle.
//
// Skips (never fails) when Node or the installed DSH tree is absent.
package journal_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/gateway"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/mockllm"
)

// m6Harness locates the Node runtime, the shipped DSH install, and tools/m6.
func m6Harness(t *testing.T) (nodePath, m6Dir, dshApp string) {
	t.Helper()
	_, testFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Skip("cannot locate the test file for the tools/m6 harness")
	}
	m6Dir = filepath.Clean(filepath.Join(filepath.Dir(testFile), "..", "..", "..", "m6"))
	if _, err := os.Stat(filepath.Join(m6Dir, "dsh-compaction-reader.mjs")); err != nil {
		t.Skipf("tools/m6 harness is incomplete (%v)", err)
	}
	nodePath = os.Getenv("LINHOME_NODE")
	if nodePath == "" {
		candidates := []string{"node"}
		if runtime.GOOS == "windows" {
			candidates = append([]string{`C:\Linhome\runtime\node.exe`}, candidates...)
		}
		for _, candidate := range candidates {
			if resolved, err := exec.LookPath(candidate); err == nil {
				nodePath = resolved
				break
			}
		}
	}
	if nodePath == "" {
		t.Skip("node runtime not found; set LINHOME_NODE")
	}
	dshApp = os.Getenv("DSH_APP")
	if dshApp == "" && runtime.GOOS == "windows" {
		dshApp = `C:\Linhome\app`
	}
	if dshApp == "" {
		t.Skip("set DSH_APP to the installed DeepSeek Harness tree")
	}
	for _, required := range [][]string{
		{"packages", "session", "session-persistence-jsonl", "lib", "index.js"},
		{"packages", "session", "session-data-persisted", "lib", "index.js"},
		{"packages", "core", "session-store", "lib", "index.js"},
		{"packages", "session", "session-format-v3-to-v4", "lib", "index.js"},
	} {
		if _, err := os.Stat(filepath.Join(append([]string{dshApp}, required...)...)); err != nil {
			t.Skipf("installed DSH modules are incomplete under %s: %v", dshApp, err)
		}
	}
	t.Setenv("DSH_APP", dshApp)
	return nodePath, m6Dir, dshApp
}

// m6HarnessPrompt is one long user prompt so a few turns exceed the test
// compaction budget.
func m6HarnessPrompt(turn int) string {
	return "REQUEST-" + strings.Repeat("x", turn) + " " + strings.Repeat("alpha detail ", 110)
}

// TestM6DSHReaderAcceptsCompactJournal is the M6 coexistence proof.
func TestM6DSHReaderAcceptsCompactJournal(t *testing.T) {
	nodePath, m6Dir, _ := m6Harness(t)
	server := mockllm.NewServer(
		mockllm.TextResponse("answer one", mockllm.Usage{Input: 100, Output: 5}),
		mockllm.TextResponse("answer two", mockllm.Usage{Input: 100, Output: 5}),
		mockllm.TextResponse("answer three", mockllm.Usage{Input: 100, Output: 5}),
		mockllm.TextResponse("M6 READER SUMMARY: the user asked for alpha detail three times; keep the request markers and continue.", mockllm.Usage{Input: 300, Output: 40}),
	)
	defer server.Close()
	home := t.TempDir()
	sessionID := "session-m6-reader-0001"
	runner, err := chat.New(chat.Config{
		Home:      home,
		Model:     chat.DefaultModel,
		Provider:  chat.DefaultProvider,
		BaseURL:   server.URL(),
		APIKey:    "test-key",
		Effort:    gateway.EffortOff,
		MaxTokens: 128,
		MaxSteps:  4,
		SessionID: sessionID,
		Sink:      chat.NewJSONSink(io.Discard),
	})
	if err != nil {
		t.Fatalf("new runner: %v", err)
	}
	for turn := 1; turn <= 3; turn++ {
		if outcome := runner.RunTurn(context.Background(), m6HarnessPrompt(turn)); outcome.Err != nil {
			t.Fatalf("seed turn %d: %v", turn, outcome.Err)
		}
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("close runner: %v", err)
	}
	sessionPath, err := journal.FindSessionLog(home, sessionID)
	if err != nil {
		t.Fatalf("find session log: %v", err)
	}

	compactor, err := chat.NewCompactor(chat.CompactOptions{
		Home:      home,
		SessionID: sessionID,
		Provider:  chat.DefaultProvider,
		Model:     chat.DefaultModel,
		BaseURL:   server.URL(),
		APIKey:    "test-key",
		Effort:    gateway.EffortOff,
		Budget: chat.BudgetSpec{
			Window:         4096,
			ReservedOutput: 128,
			HeadroomTokens: 64,
			RetainTokens:   100,
		},
		SummaryMaxTokens: 256,
	})
	if err != nil {
		t.Fatalf("new compactor: %v", err)
	}
	report, err := compactor.Run(context.Background())
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if err := compactor.Close(); err != nil {
		t.Fatalf("close compactor: %v", err)
	}
	if report.Compaction == nil {
		t.Fatalf("compaction did not run: %+v", report)
	}
	decoded, _, err := journal.VerifyJournal(sessionPath, journal.EncodingZstd, true)
	if err != nil {
		t.Fatalf("lin journal verify rejected the compacted journal: %v", err)
	}

	sessionsRoot := filepath.Join(home, "sessions")
	output, err := runNode(t, nodePath, filepath.Join(m6Dir, "dsh-compaction-reader.mjs"),
		"compaction-check", "--sessions", sessionsRoot, "--id", sessionID, "--write-probe")
	if err != nil {
		t.Fatalf("shipped DSH reader rejected the compacted journal: %v\n--- output ---\n%s", err, output)
	}
	result := resultJSON(t, "m6 compaction-check", output)
	if result["ok"] != true {
		t.Fatalf("compaction-check did not pass: %v", result)
	}
	if result["sessionModel"] != "checkSessionLog accepted" {
		t.Fatalf("checkSessionLog acceptance missing: %v", result["sessionModel"])
	}
	if result["surfaceValidation"] != "validateSessionLog accepted" {
		t.Fatalf("surface validation acceptance missing: %v", result["surfaceValidation"])
	}
	eventCount, _ := result["eventCount"].(float64)
	writeProbe, ok := result["writeProbe"].(map[string]any)
	if !ok {
		t.Fatalf("write probe missing from result: %v", result)
	}
	afterCount, _ := writeProbe["afterEventCount"].(float64)
	if afterCount != eventCount+2 {
		t.Fatalf("DSH write-open append did not land: %v", writeProbe)
	}
	if compactionID, _ := result["compactionId"].(string); compactionID != report.Compaction.CompactionID {
		t.Fatalf("reader saw compactionId %q, want %q", compactionID, report.Compaction.CompactionID)
	}
	if nodes, _ := result["surfaceNodes"].(float64); nodes < 2 {
		t.Fatalf("reader surface has %v nodes", result["surfaceNodes"])
	}
	// The DSH-appended journal must still pass lin's complete-journal gate.
	afterAppend, _, err := journal.VerifyJournal(sessionPath, journal.EncodingZstd, true)
	if err != nil {
		t.Fatalf("junction verify after the DSH append: %v", err)
	}
	if afterAppend.EventCount != decoded.EventCount+2 {
		t.Fatalf("event count after DSH append = %d, want %d", afterAppend.EventCount, decoded.EventCount+2)
	}
}
