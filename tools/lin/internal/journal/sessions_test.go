package journal

import (
	"os"
	"path/filepath"
	"testing"
)

// writeListedSession creates one stored session with the given events. Event
// times are explicit so the listing order is deterministic.
func writeListedSession(t *testing.T, home, id string, events ...Event) string {
	t.Helper()
	writer, err := CreateSession(home, SessionHeader{Type: "session", ID: id, Cwd: testCwd})
	if err != nil {
		t.Fatalf("create session %s: %v", id, err)
	}
	if len(events) > 0 {
		if _, err := writer.Append(events...); err != nil {
			writer.Close()
			t.Fatalf("append session %s: %v", id, err)
		}
	}
	path := writer.Path()
	if err := writer.Close(); err != nil {
		t.Fatalf("close session %s: %v", id, err)
	}
	return path
}

// userMessageEvent is one human prompt row with an explicit time.
func userMessageEvent(at int64, text string) Event {
	return Event{
		Type: "user/message",
		Time: at,
		Data: map[string]any{
			"role":    "user",
			"content": []any{map[string]any{"type": "text", "text": text}},
			"source":  map[string]any{"kind": "user"},
			"id":      "message-1",
		},
	}
}

func TestListSessionsMissingRoot(t *testing.T) {
	summaries, err := ListSessions(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("list sessions on a missing root: %v", err)
	}
	if len(summaries) != 0 {
		t.Fatalf("summaries on a missing root = %+v", summaries)
	}
}

func TestListSessionsOrdersAndProjects(t *testing.T) {
	home := t.TempDir()
	const baseAt int64 = 1_760_000_000_000
	writeListedSession(t, home, "session-old",
		userMessageEvent(baseAt+1_000, "old question"),
		Event{Type: "session/title", Time: baseAt + 1_001, Data: map[string]any{"title": "the old session"}},
		Event{Type: "model/selection", Time: baseAt + 1_002, Data: map[string]any{"provider": "deepseek-official", "model": "deepseek-flash"}},
	)
	writeListedSession(t, home, "session-new",
		userMessageEvent(baseAt+2_000, "new question line one\nline two"),
		Event{Type: "model/selection", Time: baseAt + 2_001, Data: map[string]any{"provider": "local-llama-cpp", "model": "qwen2.5-0.5b"}},
	)
	// A third session with no events at all keeps the header timestamps.
	writeListedSession(t, home, "session-empty")

	summaries, err := ListSessions(home, 0)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(summaries) != 3 {
		t.Fatalf("summaries = %d, want 3: %+v", len(summaries), summaries)
	}
	// The event-less session was created just now, so it is the newest by
	// updatedAt; the two event-bearing sessions sort by their last event time.
	if summaries[0].ID != "session-empty" {
		t.Fatalf("newest session = %q, want session-empty (order: %v)", summaries[0].ID, idsOf(summaries))
	}
	if summaries[1].ID != "session-new" || summaries[2].ID != "session-old" {
		t.Fatalf("session order = %v", idsOf(summaries))
	}
	recent := summaries[1]
	if recent.Model != "qwen2.5-0.5b" || recent.Provider != "local-llama-cpp" {
		t.Fatalf("recent route = %s/%s", recent.Provider, recent.Model)
	}
	if recent.SessionTitle() != "new question line one" {
		t.Fatalf("recent title = %q", recent.SessionTitle())
	}
	if recent.UpdatedAt != baseAt+2_001 {
		t.Fatalf("recent updatedAt = %d, want %d", recent.UpdatedAt, baseAt+2_001)
	}
	if recent.EventCount != 2 {
		t.Fatalf("recent event count = %d, want 2", recent.EventCount)
	}
	if recent.Cwd != testCwd || recent.AgentPreset != "" {
		t.Fatalf("recent header projection = cwd=%q preset=%q", recent.Cwd, recent.AgentPreset)
	}
	older := summaries[2]
	if older.SessionTitle() != "the old session" || older.Model != "deepseek-flash" {
		t.Fatalf("older session = %+v", older)
	}
	if summaries[0].SessionTitle() != "session-empty" {
		t.Fatalf("empty session title = %q", summaries[0].SessionTitle())
	}
}

// idsOf is a debugging helper for ordering failures.
func idsOf(summaries []SessionSummary) []string {
	ids := make([]string, len(summaries))
	for index, summary := range summaries {
		ids[index] = summary.ID
	}
	return ids
}

func TestListSessionsTitleRowsWinOverPrompts(t *testing.T) {
	home := t.TempDir()
	// A compact-checkpoint user/message has source.kind "compact-checkpoint" and
	// must not be mistaken for the first human prompt.
	writeListedSession(t, home, "session-compact",
		Event{Type: "user/message", Time: 10, Data: map[string]any{
			"role":    "user",
			"content": []any{map[string]any{"type": "text", "text": "checkpoint body"}},
			"source":  map[string]any{"kind": "compact-checkpoint", "compactionId": "c1"},
		}},
		userMessageEvent(20, "real question"),
		Event{Type: "session/title", Time: 21, Data: map[string]any{"title": "explicit"}},
	)
	summaries, err := ListSessions(home, 0)
	if err != nil || len(summaries) != 1 {
		t.Fatalf("list sessions: %v %+v", err, summaries)
	}
	if summaries[0].FirstPrompt != "real question" {
		t.Fatalf("first prompt = %q", summaries[0].FirstPrompt)
	}
	if summaries[0].SessionTitle() != "explicit" {
		t.Fatalf("title = %q", summaries[0].SessionTitle())
	}
}

func TestListSessionsLimitAndTornTail(t *testing.T) {
	home := t.TempDir()
	writeListedSession(t, home, "session-a", userMessageEvent(1_000, "a"))
	tornPath := writeListedSession(t, home, "session-torn",
		userMessageEvent(2_000, "torn but readable"),
		Event{Type: "session/title", Time: 2_001, Data: map[string]any{"title": "torn title"}},
	)
	tornFile, err := os.OpenFile(tornPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open torn session: %v", err)
	}
	if _, err := tornFile.Write([]byte{0x28, 0xb5, 0x2f, 0xfd, 0x00, 0x01}); err != nil {
		tornFile.Close()
		t.Fatalf("write torn tail: %v", err)
	}
	if err := tornFile.Close(); err != nil {
		t.Fatalf("close torn session: %v", err)
	}

	summaries, err := ListSessions(home, 1)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(summaries) != 1 || summaries[0].ID != "session-torn" {
		t.Fatalf("limited list = %+v", summaries)
	}
	if !summaries[0].Torn {
		t.Fatalf("torn session not flagged: %+v", summaries[0])
	}
	if summaries[0].SessionTitle() != "torn title" || summaries[0].EventCount != 2 {
		t.Fatalf("torn session projection = %+v", summaries[0])
	}
}

func TestListSessionsSkipsUnreadableJournals(t *testing.T) {
	home := t.TempDir()
	writeListedSession(t, home, "session-good", userMessageEvent(1_000, "good"))
	// A directory whose journal is not a Zstandard session: the listing skips it
	// while still returning the readable session.
	badDir := filepath.Join(SessionsRoot(home), "--bad--", "session-bad")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatalf("create bad session directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(badDir, LogFilename), []byte("not a journal"), 0o644); err != nil {
		t.Fatalf("write bad journal: %v", err)
	}
	summaries, err := ListSessions(home, 0)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(summaries) != 1 || summaries[0].ID != "session-good" {
		t.Fatalf("summaries = %+v", summaries)
	}

	// With only the unreadable journal present the parse failure is surfaced.
	onlyBad := t.TempDir()
	if err := os.MkdirAll(filepath.Join(SessionsRoot(onlyBad), "--bad--", "session-bad"), 0o755); err != nil {
		t.Fatalf("create only-bad directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(SessionsRoot(onlyBad), "--bad--", "session-bad", LogFilename), []byte("not a journal"), 0o644); err != nil {
		t.Fatalf("write only-bad journal: %v", err)
	}
	if _, err := ListSessions(onlyBad, 0); err == nil {
		t.Fatal("listing a home with only unreadable journals returned no error")
	}
}
