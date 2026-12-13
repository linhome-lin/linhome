package main

import (
	"io"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/mockllm"
)

// TestTUIProgramEndToEndWithMockGateway runs the real bubbletea program (same
// model, same event loop, same runner) with a scripted input pipe instead of a
// terminal: it opens a session under a temp home, runs one turn against the
// loopback mock gateway, quits, and then asserts the final frame and the durable
// journal. No TTY, no provider call.
func TestTUIProgramEndToEndWithMockGateway(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("DEEPSEEK_BASE_URL", "")
	server := mockllm.NewServer(mockllm.TextResponse("mock tui answer", mockllm.Usage{Input: 5, Output: 3}))
	defer server.Close()
	home := t.TempDir()
	flags, err := parseFlags([]string{
		"--home", home,
		"--base-url", server.URL(),
		"--effort", "off",
	}, chatFlagSpecs())
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	config, setup, err := buildChatConfig(flags)
	if err != nil {
		t.Fatalf("build config: %v", err)
	}
	model := newTUIModel(config, setup, 0)

	inputReader, inputWriter := io.Pipe()
	t.Cleanup(func() { inputWriter.Close() })
	program := tea.NewProgram(model,
		tea.WithInput(inputReader),
		tea.WithOutput(io.Discard),
		tea.WithoutRenderer(),
		tea.WithWindowSize(100, 30),
	)
	finished := make(chan tea.Model, 1)
	runErrors := make(chan error, 1)
	go func() {
		final, runErr := program.Run()
		finished <- final
		runErrors <- runErr
	}()

	// The opening cost is a journal create + replay under a temp home; the
	// scripted delays are generous so a slow disk cannot race the input.
	time.Sleep(600 * time.Millisecond)
	if _, err := io.WriteString(inputWriter, "hello from the program test\r"); err != nil {
		t.Fatalf("write prompt: %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := io.WriteString(inputWriter, "/quit\r"); err != nil {
		t.Fatalf("write quit: %v", err)
	}

	var final tea.Model
	select {
	case final = <-finished:
	case <-time.After(30 * time.Second):
		t.Fatal("the TUI program did not exit after /quit")
	}
	if runErr := <-runErrors; runErr != nil {
		t.Fatalf("program run: %v", runErr)
	}
	frame := strings.TrimSpace(final.View().Content)
	if !strings.Contains(frame, "mock tui answer") || !strings.Contains(frame, "hello from the program test") {
		t.Fatalf("final frame does not contain the committed turn:\n%s", frame)
	}
	if !strings.Contains(frame, "lin "+journal.Version) {
		t.Fatalf("final frame does not show the version header:\n%s", frame)
	}

	// The durable evidence: the TUI wrote a real v4 journal for one turn.
	summaries, err := journal.ListSessions(home, 0)
	if err != nil || len(summaries) != 1 {
		t.Fatalf("session listing = %+v err=%v", summaries, err)
	}
	if _, _, err := journal.VerifyJournal(summaries[0].Path, journal.EncodingZstd, true); err != nil {
		t.Fatalf("journal written by the TUI program: %v", err)
	}
	if server.RequestCount() != 1 {
		t.Fatalf("mock gateway calls = %d, want 1", server.RequestCount())
	}
}
