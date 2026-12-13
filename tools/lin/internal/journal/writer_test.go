package journal

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testCwd = `D:\worktrees\lin-chat\tools\lin`

func newTestHeader(id string) SessionHeader {
	return SessionHeader{
		Type:      "session",
		ID:        id,
		CreatedAt: 1_760_000_000_000,
		Cwd:       testCwd,
	}
}

func mustCreate(t *testing.T, home, id string) *Writer {
	t.Helper()
	writer, err := CreateSession(home, newTestHeader(id))
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	t.Cleanup(func() { writer.Close() })
	return writer
}

func testEvent(eventType string, data any) Event {
	return Event{Type: eventType, Data: data}
}

func TestCreateSessionLayoutAndHeader(t *testing.T) {
	home := t.TempDir()
	writer := mustCreate(t, home, "session-test-1")

	expected, err := LogPath(home, testCwd, "session-test-1")
	if err != nil {
		t.Fatalf("log path: %v", err)
	}
	if writer.Path() != expected {
		t.Fatalf("path = %q, want %q", writer.Path(), expected)
	}
	if _, err := os.Stat(expected); err != nil {
		t.Fatalf("journal artifact missing: %v", err)
	}
	if writer.NextSeq() != 0 {
		t.Fatalf("next seq = %d, want 0", writer.NextSeq())
	}

	decoded, err := Analyze(readJournalFile(t, expected), EncodingZstd, AnalyzeOptions{})
	if err != nil {
		t.Fatalf("analyze fresh journal: %v", err)
	}
	if decoded.FrameCount != 1 {
		t.Fatalf("fresh journal frames = %d, want 1 (header is its own frame)", decoded.FrameCount)
	}
	if decoded.Header == nil || decoded.Header.ID != "session-test-1" || decoded.Header.Version != 4 {
		t.Fatalf("header = %+v", decoded.Header)
	}
	if decoded.Header.Cwd == nil || *decoded.Header.Cwd != testCwd {
		t.Fatalf("header cwd = %v, want %q", decoded.Header.Cwd, testCwd)
	}
	if decoded.EventCount != 0 {
		t.Fatalf("fresh journal events = %d, want 0", decoded.EventCount)
	}
	// Optional header fields are omitted, not null.
	raw := readJournalFile(t, expected)
	headerLines := decodeAllFrames(t, raw)
	if strings.Contains(headerLines[0], "null") {
		t.Fatalf("header line contains null optional fields: %s", headerLines[0])
	}
}

func TestAppendWritesOneChecksummedFramePerBatch(t *testing.T) {
	home := t.TempDir()
	writer := mustCreate(t, home, "session-test-2")

	first, err := writer.Append(
		Event{Type: "turn/start", Data: map[string]any{"turn": 1}},
		Event{Type: "user/message", Data: map[string]any{"role": "user"}, SurfaceOp: "append"},
	)
	if err != nil {
		t.Fatalf("append first batch: %v", err)
	}
	if len(first) != 2 || first[0] != 0 || first[1] != 1 {
		t.Fatalf("first batch seqs = %v, want [0 1]", first)
	}
	second, err := writer.Append(Event{Type: "turn/end", Data: map[string]any{"reason": "completed"}})
	if err != nil {
		t.Fatalf("append second batch: %v", err)
	}
	if len(second) != 1 || second[0] != 2 {
		t.Fatalf("second batch seqs = %v, want [2]", second)
	}
	if writer.NextSeq() != 3 {
		t.Fatalf("next seq = %d, want 3", writer.NextSeq())
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	path, err := FindSessionLog(home, "session-test-2")
	if err != nil {
		t.Fatalf("find session log: %v", err)
	}
	raw := readJournalFile(t, path)
	frames, torn, err := ScanZstdFrames(raw)
	if err != nil {
		t.Fatalf("scan frames: %v", err)
	}
	if torn != -1 {
		t.Fatalf("unexpected torn tail at %d", torn)
	}
	if len(frames) != 3 {
		t.Fatalf("frames = %d, want 3 (header + one per append batch)", len(frames))
	}
	for index, frame := range frames {
		if _, err := DecodeFrame(raw, frame); err != nil {
			t.Fatalf("frame %d failed checksum/decode: %v", index, err)
		}
	}
	// The event-sequence digest and seq contiguity are the acceptance oracle.
	if _, _, err := VerifyJournal(path, EncodingZstd, true); err != nil {
		t.Fatalf("verify journal: %v", err)
	}
}

func TestResumeContinuesSeq(t *testing.T) {
	home := t.TempDir()
	writer := mustCreate(t, home, "session-test-3")
	if _, err := writer.Append(
		testEvent("turn/start", map[string]any{"turn": 1}),
		testEvent("user/message", map[string]any{"role": "user"}),
	); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	resumed, err := OpenSession(home, "session-test-3")
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	defer resumed.Close()
	if resumed.NextSeq() != 2 {
		t.Fatalf("resumed next seq = %d, want 2", resumed.NextSeq())
	}
	if events := resumed.Events(); len(events) != 2 || events[1].Seq != 1 {
		t.Fatalf("resumed events = %+v", events)
	}
	seqs, err := resumed.Append(testEvent("step/start", map[string]any{"turn": 1, "step": 1}))
	if err != nil {
		t.Fatalf("append after resume: %v", err)
	}
	if len(seqs) != 1 || seqs[0] != 2 {
		t.Fatalf("resume append seqs = %v, want [2]", seqs)
	}
	if err := resumed.Close(); err != nil {
		t.Fatalf("close resumed: %v", err)
	}

	path, err := FindSessionLog(home, "session-test-3")
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if _, _, err := VerifyJournal(path, EncodingZstd, true); err != nil {
		t.Fatalf("verify after resume: %v", err)
	}
	decoded, err := Analyze(readJournalFile(t, path), EncodingZstd, AnalyzeOptions{})
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	if decoded.EventCount != 3 || decoded.LastSeq == nil || *decoded.LastSeq != 2 {
		t.Fatalf("event count/seq = %d/%v, want 3/2", decoded.EventCount, decoded.LastSeq)
	}
}

func TestTornTailIsTruncatedBeforeNextAppend(t *testing.T) {
	home := t.TempDir()
	id := "session-test-4"
	writer := mustCreate(t, home, id)
	if _, err := writer.Append(testEvent("turn/start", map[string]any{"turn": 1})); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	path, err := FindSessionLog(home, id)
	if err != nil {
		t.Fatalf("find: %v", err)
	}

	// Simulate a crash in the middle of a durable append: half of a valid frame
	// is on disk and fsync never completed.
	fullFrame, err := encodeFrame([]byte("{\"type\":\"step/start\",\"seq\":1,\"time\":1,\"data\":{\"turn\":1}}\n"))
	if err != nil {
		t.Fatalf("encode frame: %v", err)
	}
	partial := fullFrame[:len(fullFrame)/2]
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open append: %v", err)
	}
	if _, err := file.Write(partial); err != nil {
		t.Fatalf("write partial: %v", err)
	}
	file.Close()

	torn, err := Analyze(readJournalFile(t, path), EncodingZstd, AnalyzeOptions{})
	if err != nil {
		t.Fatalf("analyze torn: %v", err)
	}
	if torn.TornStart == nil {
		t.Fatal("expected a torn tail before recovery")
	}

	resumed, err := OpenSession(home, id)
	if err != nil {
		t.Fatalf("open torn journal: %v", err)
	}
	defer resumed.Close()
	if resumed.NextSeq() != 1 {
		t.Fatalf("next seq after torn-tail recovery = %d, want 1", resumed.NextSeq())
	}
	seqs, err := resumed.Append(testEvent("step/start", map[string]any{"turn": 1}))
	if err != nil {
		t.Fatalf("append after repair: %v", err)
	}
	if len(seqs) != 1 || seqs[0] != 1 {
		t.Fatalf("post-repair seqs = %v, want [1]", seqs)
	}
	if err := resumed.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	clean, err := Analyze(readJournalFile(t, path), EncodingZstd, AnalyzeOptions{})
	if err != nil {
		t.Fatalf("analyze repaired: %v", err)
	}
	if clean.TornStart != nil {
		t.Fatalf("torn tail still present at %d after recovery", *clean.TornStart)
	}
	if _, _, err := VerifyJournal(path, EncodingZstd, true); err != nil {
		t.Fatalf("verify repaired journal: %v", err)
	}
}

func TestLeaseExcludesSecondWriter(t *testing.T) {
	home := t.TempDir()
	id := "session-test-5"
	first := mustCreate(t, home, id)

	if _, err := CreateSession(home, newTestHeader(id)); !errors.Is(err, ErrSessionOwned) {
		t.Fatalf("second create error = %v, want ErrSessionOwned", err)
	}
	if _, err := OpenSession(home, id); !errors.Is(err, ErrSessionOwned) {
		t.Fatalf("open while owned error = %v, want ErrSessionOwned", err)
	}

	if err := first.Close(); err != nil {
		t.Fatalf("release first writer: %v", err)
	}
	reopened, err := OpenSession(home, id)
	if err != nil {
		t.Fatalf("open after release: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatalf("close reopened: %v", err)
	}
}

func TestProjectKeyAndSegmentContract(t *testing.T) {
	cases := []struct {
		cwd  string
		want string
	}{
		{`D:\Projects\LLM\Hardness\dsh-vs`, "--D-Projects-LLM-Hardness-dsh-vs--"},
		{`D:\worktrees\lin-chat\tools\lin`, "--D-worktrees-lin-chat-tools-lin--"},
		{"/home/user/project", "--home-user-project--"},
	}
	for _, testCase := range cases {
		got, err := ProjectKey(testCase.cwd)
		if err != nil {
			t.Fatalf("project key %q: %v", testCase.cwd, err)
		}
		if got != testCase.want {
			t.Fatalf("project key %q = %q, want %q", testCase.cwd, got, testCase.want)
		}
	}
	segments := map[string]string{
		"session-1234":    "session-1234",
		"a b":             "a~0020b",
		"..":              "~002E~002E",
		".":               "~002E",
		"sub/dir":         "sub~002Fdir",
		"back\\slash":     "back~005Cslash",
		"tilde~and space": "tilde~007Eand~0020space",
	}
	for raw, want := range segments {
		got, err := EncodeSegment(raw)
		if err != nil {
			t.Fatalf("encode %q: %v", raw, err)
		}
		if got != want {
			t.Fatalf("encode %q = %q, want %q", raw, got, want)
		}
	}
	if _, err := EncodeSegment(""); err == nil {
		t.Fatal("expected empty segment to be refused")
	}
}

func TestLiveHomeIsRefused(t *testing.T) {
	live := filepath.Join(t.TempDir(), ".dsh", "sessions")
	if _, err := CreateSession(live, newTestHeader("session-test-6")); !IsRefusal(err) {
		t.Fatalf("create under .dsh/sessions error = %v, want refusal", err)
	}

	dshHome := t.TempDir()
	t.Setenv("DSH_HOME", dshHome)
	if _, err := CreateSession(dshHome, newTestHeader("session-test-7")); !IsRefusal(err) {
		t.Fatalf("create under a DSH home error = %v, want refusal", err)
	}
}

func TestUnknownEventTypesSurviveRoundTrip(t *testing.T) {
	home := t.TempDir()
	id := "session-test-8"
	writer := mustCreate(t, home, id)
	unknown := json.RawMessage(`{"future":{"nested":[1,2,3]}}`)
	if _, err := writer.Append(Event{Type: "plugin:future/record", Data: unknown, Ignorable: true}); err != nil {
		t.Fatalf("append unknown event: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	resumed, err := OpenSession(home, id)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	events := resumed.Events()
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	if events[0].Type != "plugin:future/record" || !events[0].Ignorable {
		t.Fatalf("unknown event envelope = %+v", events[0])
	}
	var want, got any
	if err := json.Unmarshal(unknown, &want); err != nil {
		t.Fatalf("unmarshal want: %v", err)
	}
	if err := json.Unmarshal(events[0].Data, &got); err != nil {
		t.Fatalf("unmarshal stored data: %v", err)
	}
	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(got)
	if string(wantJSON) != string(gotJSON) {
		t.Fatalf("unknown event data = %s, want %s", gotJSON, wantJSON)
	}
	if _, err := resumed.Append(testEvent("turn/start", map[string]any{"turn": 1})); err != nil {
		t.Fatalf("append after unknown event: %v", err)
	}
	if err := resumed.Close(); err != nil {
		t.Fatalf("close resumed: %v", err)
	}
	path, err := FindSessionLog(home, id)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if _, _, err := VerifyJournal(path, EncodingZstd, true); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestLoadFileRejectsTornJournal(t *testing.T) {
	home := t.TempDir()
	id := "session-test-9"
	writer := mustCreate(t, home, id)
	if _, err := writer.Append(testEvent("turn/start", map[string]any{"turn": 1})); err != nil {
		t.Fatalf("append: %v", err)
	}
	writer.Close()
	path, err := FindSessionLog(home, id)
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	contents := readJournalFile(t, path)
	contents = append(contents, 0x28, 0xB5, 0x2F, 0xFD) // zstd magic, then EOF
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatalf("write torn: %v", err)
	}
	if _, _, err := LoadFile(path); !IsData(err) {
		t.Fatalf("load torn file error = %v, want data error", err)
	}
}

func readJournalFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

// decodeAllFrames returns every frame's decoded plaintext as a string.
func decodeAllFrames(t *testing.T, raw []byte) []string {
	t.Helper()
	frames, torn, err := ScanZstdFrames(raw)
	if err != nil {
		t.Fatalf("scan frames: %v", err)
	}
	if torn != -1 {
		t.Fatalf("torn tail at %d", torn)
	}
	lines := make([]string, 0, len(frames))
	for _, frame := range frames {
		plaintext, err := DecodeFrame(raw, frame)
		if err != nil {
			t.Fatalf("decode frame: %v", err)
		}
		lines = append(lines, string(plaintext))
	}
	return lines
}
