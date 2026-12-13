package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/mockllm"
)

// realOptions builds TUI options over the real chat.Runner and a loopback mock
// gateway: the TUI drives the same loop the REPL drives, with no provider call.
func realOptions(t *testing.T, home, serverURL, sessionID string) Options {
	t.Helper()
	config := chat.Config{
		Home:      home,
		Workspace: home + "/workspace",
		Model:     chat.DefaultModel,
		Provider:  chat.DefaultProvider,
		BaseURL:   serverURL,
		APIKey:    "test-key",
		Effort:    "off",
		MaxTokens: 1024,
		MaxSteps:  4,
		SessionID: sessionID,
	}
	return Options{
		Version:        "test",
		Config:         config,
		Factory:        func(cfg chat.Config) (Session, error) { return chat.New(cfg) },
		LocalCacheRoot: home + "/local-cache",
		NoticeLifetime: time.Millisecond,
	}
}

// newRealDriver builds a TUI over the real runner and waits for the session to
// open.
func newRealDriver(t *testing.T, options Options) *driver {
	t.Helper()
	t.Setenv("NO_COLOR", "1")
	m := NewModel(options)
	drive := &driver{t: t, m: m}
	drive.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.creating = true
	drive.send(m.startSessionCmd(m.baseConfig, options.Config.SessionID != "")())
	if m.session == nil {
		t.Fatalf("session did not open: id=%q", m.sessionID)
	}
	t.Cleanup(func() {
		if m.session != nil {
			_ = m.session.Close()
			m.session = nil
		}
	})
	return drive
}

// TestIntegrationTurnOverMockGateway proves the TUI drives the real runner over
// the Messages wire (mock loopback), paints the committed transcript, refreshes
// the status line, and writes a verifiable v4 journal - no real provider call.
func TestIntegrationTurnOverMockGateway(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("hello from the mock gateway", mockllm.Usage{Input: 21, Output: 7, CacheRead: 100}))
	defer server.Close()
	home := t.TempDir()
	drive := newRealDriver(t, realOptions(t, home, server.URL(), ""))
	sessionID := drive.m.sessionID
	if sessionID == "" {
		t.Fatal("no session id")
	}
	drive.submit("hello there")
	drive.drainQueue()
	text := drive.transcriptText()
	if !containsAll(text, "user||you|hello there", "assistant||lin|hello from the mock gateway") {
		t.Fatalf("transcript = %s", text)
	}
	if !drive.m.statusKnown {
		t.Fatal("status was never refreshed")
	}
	if drive.m.status.PromptTokens != 121 {
		t.Fatalf("status prompt tokens = %d, want 21+100=121", drive.m.status.PromptTokens)
	}
	if server.RequestCount() != 1 {
		t.Fatalf("gateway calls = %d, want 1", server.RequestCount())
	}
	// The durable evidence: the same journal verifier `lin journal verify` uses.
	path, err := journal.FindSessionLog(home, sessionID)
	if err != nil {
		t.Fatalf("session journal: %v", err)
	}
	decoded, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true)
	if err != nil {
		t.Fatalf("journal verify: %v", err)
	}
	if decoded.EventCount < 10 {
		t.Fatalf("journal events = %d, want a full turn", decoded.EventCount)
	}
	if view := drive.view(); !containsAll(view, "hello from the mock gateway") {
		t.Fatalf("view = %s", view)
	}
}

// TestIntegrationResumeHydratesJournal resumes a stored session in a new TUI and
// paints its committed history from the journal.
func TestIntegrationResumeHydratesJournal(t *testing.T) {
	server := mockllm.NewServer(mockllm.TextResponse("first answer", mockllm.Usage{Input: 5, Output: 3}))
	defer server.Close()
	home := t.TempDir()
	first := newRealDriver(t, realOptions(t, home, server.URL(), ""))
	sessionID := first.m.sessionID
	first.submit("remember the marker")
	first.drainQueue()
	// Quitting releases the write lease so the next TUI can resume the session.
	first.submit("/quit")
	if first.m.session != nil {
		t.Fatal("quit did not release the session")
	}

	server.Append(mockllm.TextResponse("resumed answer", mockllm.Usage{Input: 9, Output: 3}))
	second := newRealDriver(t, realOptions(t, home, server.URL(), sessionID))
	if second.m.sessionID != sessionID {
		t.Fatalf("resumed session id = %q, want %q", second.m.sessionID, sessionID)
	}
	text := second.transcriptText()
	if !containsAll(text, "user||you|remember the marker", "assistant||lin|first answer", "resumed session "+sessionID) {
		t.Fatalf("resumed transcript = %s", text)
	}
	second.submit("follow up")
	second.drainQueue()
	if !containsAll(second.transcriptText(), "assistant||lin|resumed answer") {
		t.Fatalf("resumed turn transcript = %s", second.transcriptText())
	}
}

// TestIntegrationCompactionCommand proves `/compact` runs through the runner's
// own lease (not a second Compactor) and paints the checkpoint marker.
func TestIntegrationCompactionCommand(t *testing.T) {
	longAnswer := strings.Repeat("alpha detail ", 120)
	server := mockllm.NewServer(
		mockllm.TextResponse(longAnswer, mockllm.Usage{Input: 200, Output: 60}),
		mockllm.TextResponse(longAnswer, mockllm.Usage{Input: 200, Output: 60}),
		mockllm.TextResponse(longAnswer, mockllm.Usage{Input: 200, Output: 60}),
		mockllm.TextResponse("compacted summary of the earlier turns", mockllm.Usage{Input: 300, Output: 40}),
	)
	defer server.Close()
	home := t.TempDir()
	options := realOptions(t, home, server.URL(), "")
	options.Config.Compact = &chat.CompactConfig{
		Window:         4096,
		HeadroomTokens: 64,
		RetainTokens:   150,
	}
	drive := newRealDriver(t, options)
	for _, prompt := range []string{"turn one", "turn two", "turn three"} {
		drive.submit(prompt)
		drive.drainQueue()
	}
	drive.submit("/compact")
	drive.drainQueue()
	text := drive.transcriptText()
	if !containsAll(text, "compaction||", "compacted summary of the earlier turns") {
		t.Fatalf("compaction marker missing from transcript: %s", text)
	}
	if drive.m.status.CompactionCount != 1 {
		t.Fatalf("status compaction count = %d, want 1", drive.m.status.CompactionCount)
	}
	path, err := journal.FindSessionLog(home, drive.m.sessionID)
	if err != nil {
		t.Fatalf("journal path: %v", err)
	}
	if _, _, err := journal.VerifyJournal(path, journal.EncodingZstd, true); err != nil {
		t.Fatalf("journal after compaction: %v", err)
	}
}

// containsAll reports whether haystack contains every needle.
func containsAll(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if !strings.Contains(haystack, needle) {
			return false
		}
	}
	return true
}
