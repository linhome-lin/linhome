package board

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/testfixture"
)

const (
	liveTestProject = "--D-lin-workshop-home-workspace--"
	liveTestSession = "session-m20-live"
)

// liveTestTime is one UTC instant on the fixed 2026-12-15 test day.
func liveTestTime(hour, minute, second int) int64 {
	return time.Date(2026, 12, 15, hour, minute, second, 0, time.UTC).UnixMilli()
}

// liveTestNow is the fixed clock used by the live derivation tests.
func liveTestNow() time.Time {
	return time.Date(2026, 12, 15, 11, 22, 0, 0, time.UTC)
}

// liveTestHeader builds a v4 header for the fixed test day.
func liveTestHeader(id string) map[string]any {
	header := testfixture.HeaderFields(id)
	header["createdAt"] = liveTestTime(10, 0, 0)
	header["cwd"] = `D:\lin-workshop\home\workspace`
	header["agentPreset"] = "standard"
	return header
}

// liveTestEvent builds one fixture event row at a fixed time.
func liveTestEvent(seq int64, eventType string, hour, minute, second int, data string) string {
	return testfixture.EventLine(seq, eventType, liveTestTime(hour, minute, second), data)
}

// writeLiveZstd writes one zstd fixture journal under
// <home>/sessions/<project>/<sessionID>/session.v4.jsonl.zstd.
func writeLiveZstd(t *testing.T, home, project, sessionID string, header map[string]any, events []string) string {
	t.Helper()
	directory := filepath.Join(home, "sessions", project, sessionID)
	return writeLiveZstdFile(t, directory, header, events)
}

// writeLiveZstdFile writes a zstd journal into directory using the standard
// artifact name and returns its path.
func writeLiveZstdFile(t *testing.T, directory string, header map[string]any, events []string) string {
	t.Helper()
	data, err := testfixture.ZstdJournal(testfixture.RawRecord(header), events, 2, 2)
	if err != nil {
		t.Fatalf("build zstd fixture: %v", err)
	}
	return testfixture.WriteFile(t, directory, journal.LogFilename, data)
}

// writeLivePlain writes a plain JSONL fixture journal under the session dir.
func writeLivePlain(t *testing.T, home, project, sessionID string, header map[string]any, events []string) string {
	t.Helper()
	lines := make([]string, 0, len(events)+1)
	lines = append(lines, testfixture.RawRecord(header))
	lines = append(lines, events...)
	data := []byte(strings.Join(lines, "\n") + "\n")
	directory := filepath.Join(home, "sessions", project, sessionID)
	return testfixture.WriteFile(t, directory, livePlainLogFilename, data)
}

// liveRichEvents is the representative live session: one completed compaction
// bracket, a title, an open turn 2 at step 3, a request header/context, billed
// usage (21,100 prompt tokens against a 49,152 window), and a latest tool call.
func liveRichEvents() []string {
	return []string{
		liveTestEvent(0, "compaction/start", 11, 15, 0, `{"compactionId":"c-1","turn":null}`),
		liveTestEvent(1, "compaction/summary", 11, 15, 1, `{"compactionId":"c-1","summary":[{"type":"text","text":"digest"}],"shadowedRange":{"start":0,"end":1},"shadowedSeqs":[0,1],"shadowedTokenCount":100}`),
		liveTestEvent(2, "compaction/end", 11, 15, 2, `{"compactionId":"c-1","turn":null}`),
		liveTestEvent(3, "model/selection", 11, 18, 0, `{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"high"}`),
		liveTestEvent(4, "user/message", 11, 18, 1, `{"role":"user","content":[{"type":"text","text":"Сделай live-борд для M20"}],"source":{"kind":"user"},"id":"u1"}`),
		liveTestEvent(5, "session/title", 11, 18, 2, `{"title":"M20 live board","messageSeqs":[4],"source":{"kind":"fallback"}}`),
		liveTestEvent(6, "turn/start", 11, 18, 3, `{"turn":2}`),
		liveTestEvent(7, "step/start", 11, 18, 4, `{"turn":2,"step":3}`),
		liveTestEvent(8, "request/header", 11, 18, 5, `{"header":{"config":{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"high","maxTokens":8192},"tools":[{"name":"pwsh"}]},"reason":"change"}`),
		liveTestEvent(9, "request/context", 11, 18, 6, `{"provider":"deepseek-official","model":"deepseek-flash","contextWindow":49152,"systemPromptUpdate":"in-history"}`),
		liveTestEvent(10, "assistant/message", 11, 20, 0, `{"turn":2,"step":3,"message":{"role":"assistant","content":[{"type":"text","text":"ok"}]},"usage":{"inputTokens":20000,"outputTokens":1000,"cacheReadTokens":1000,"cacheWriteTokens":100}}`),
		liveTestEvent(11, "tool/call", 11, 21, 0, `{"turn":2,"step":3,"callId":"call-1","name":"read","arguments":"{\"path\":\"README.md\"}"}`),
	}
}

func TestReadLiveDerivesRichSession(t *testing.T) {
	home := t.TempDir()
	path := writeLiveZstd(t, home, liveTestProject, liveTestSession, liveTestHeader(liveTestSession), liveRichEvents())
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture before: %v", err)
	}
	// Snapshot the whole home tree: reading must create/modify nothing.
	beforeEntries := liveTreeSnapshot(t, home)

	snapshot, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive: %v", err)
	}
	if !snapshot.Found || snapshot.SessionID != liveTestSession {
		t.Fatalf("snapshot identity = %+v", snapshot)
	}
	if snapshot.Title != "M20 live board" || snapshot.TitleSource != "session/title" {
		t.Fatalf("title = %q (%s)", snapshot.Title, snapshot.TitleSource)
	}
	if snapshot.Provider != "deepseek-official" || snapshot.Model != "deepseek-flash" || snapshot.Effort != "high" {
		t.Fatalf("route = %q/%q effort=%q", snapshot.Provider, snapshot.Model, snapshot.Effort)
	}
	if snapshot.Mode != ModeRemote || snapshot.Route != "remote · deepseek-official/deepseek-flash" || snapshot.RouteSource != "request/header" {
		t.Fatalf("route projection = mode=%q route=%q source=%q", snapshot.Mode, snapshot.Route, snapshot.RouteSource)
	}
	if snapshot.MaxTokens != 8192 {
		t.Fatalf("maxTokens = %d", snapshot.MaxTokens)
	}
	if snapshot.Status != "working" || snapshot.Turn != 2 || snapshot.Step != 3 || !snapshot.TurnOpen || !snapshot.StepOpen {
		t.Fatalf("status = %+v", snapshot)
	}
	if snapshot.LatestTool == nil || snapshot.LatestTool.Name != "read" || snapshot.LatestTool.CallID != "call-1" || snapshot.LatestTool.Turn != 2 || snapshot.LatestTool.Step != 3 {
		t.Fatalf("latestTool = %+v", snapshot.LatestTool)
	}
	if snapshot.LatestTool.At != "2026-12-15T11:21:00Z" || snapshot.LatestTool.AtMs != liveTestTime(11, 21, 0) {
		t.Fatalf("latestTool time = %q/%d", snapshot.LatestTool.At, snapshot.LatestTool.AtMs)
	}
	if snapshot.Activity.EventCount != 12 || snapshot.Activity.LastEventType != "tool/call" || snapshot.Activity.LastSeq != 11 {
		t.Fatalf("activity = %+v", snapshot.Activity)
	}
	if snapshot.Activity.LastAt != "2026-12-15T11:21:00Z" || snapshot.Activity.LastAtMs != liveTestTime(11, 21, 0) || snapshot.Activity.AgeSeconds != 60 {
		t.Fatalf("activity time = %+v", snapshot.Activity)
	}
	if snapshot.Activity.Torn {
		t.Fatalf("clean journal reported torn: %+v", snapshot.Activity)
	}
	if snapshot.Context.Phase != "working" || snapshot.Context.Window != 49152 || snapshot.Context.Tokens != 21100 || snapshot.Context.Source != "usage" {
		t.Fatalf("context = %+v", snapshot.Context)
	}
	if snapshot.Context.Percent == nil || *snapshot.Context.Percent != 43 || snapshot.Context.Note != "21k/49k" {
		t.Fatalf("context percent/note = %v / %q", snapshot.Context.Percent, snapshot.Context.Note)
	}
	if snapshot.Context.UpdatedAt != "2026-12-15T11:20:00Z" {
		t.Fatalf("context updatedAt = %q", snapshot.Context.UpdatedAt)
	}
	if snapshot.Compaction.Phase != "compacted" || snapshot.Compaction.Count != 1 || snapshot.Compaction.Active {
		t.Fatalf("compaction = %+v", snapshot.Compaction)
	}
	if snapshot.Compaction.LastAt != "2026-12-15T11:15:02Z" || snapshot.Compaction.ID != "c-1" {
		t.Fatalf("compaction last = %+v", snapshot.Compaction)
	}

	// The formatting helpers used by the screen and human status.
	if got := FormatLiveTitle(snapshot); got != "M20 live board" {
		t.Fatalf("FormatLiveTitle = %q", got)
	}
	if got := FormatLiveActivity(snapshot, liveTestNow(), time.UTC); got != "11:21 · 1 мин назад" {
		t.Fatalf("FormatLiveActivity = %q", got)
	}
	if got := FormatLiveStatus(snapshot); got != "working · turn 2 · step 3 · tool read" {
		t.Fatalf("FormatLiveStatus = %q", got)
	}
	if got := FormatLiveCompaction(snapshot, liveTestNow(), time.UTC); got != "compacted · 1 · 11:15" {
		t.Fatalf("FormatLiveCompaction = %q", got)
	}
	if got := FormatLiveContext(snapshot); got != "working · 43% · 21k/49k" {
		t.Fatalf("FormatLiveContext = %q", got)
	}
	if got := FormatLiveRoute(snapshot); got != "remote · deepseek-official/deepseek-flash (request/header)" {
		t.Fatalf("FormatLiveRoute = %q", got)
	}

	// Read-only proof: the journal bytes and the entire home tree are unchanged;
	// no board-state.json or lock/temp file appeared.
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture after: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("ReadLive modified the journal bytes")
	}
	if afterEntries := liveTreeSnapshot(t, home); afterEntries != beforeEntries {
		t.Fatalf("ReadLive changed the home tree:\nbefore:\n%s\nafter:\n%s", beforeEntries, afterEntries)
	}
	if _, err := os.Stat(filepath.Join(home, StateFileName)); !os.IsNotExist(err) {
		t.Fatalf("live read created a state file: %v", err)
	}
}

// liveTreeSnapshot renders the relative path, size and content hash of every
// file under root, for a strict read-only assertion.
func liveTreeSnapshot(t *testing.T, root string) string {
	t.Helper()
	var builder strings.Builder
	err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if info.IsDir() {
			builder.WriteString("dir " + relative + "\n")
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		builder.WriteString("file " + relative + " " + info.ModTime().UTC().Format(time.RFC3339Nano) + " " + testHexSum(data) + "\n")
		return nil
	})
	if err != nil {
		t.Fatalf("walk home %s: %v", root, err)
	}
	return builder.String()
}

// testHexSum returns the SHA-256 of data.
func testHexSum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestReadLiveTornTailShowsCompletePrefix(t *testing.T) {
	home := t.TempDir()
	events := liveRichEvents()
	directory := filepath.Join(home, "sessions", liveTestProject, liveTestSession)
	base, err := testfixture.ZstdJournal(testfixture.RawRecord(liveTestHeader(liveTestSession)), events, 2, 2)
	if err != nil {
		t.Fatalf("build base journal: %v", err)
	}
	// Append the first half of a valid new frame (a turn/end that must not be
	// applied): the final frame is torn and the complete prefix is the base.
	frameData, err := testfixture.EncodeFrame([]byte(testfixture.EventLine(12, "turn/end", liveTestTime(11, 21, 30), `{"turn":2,"reason":{"kind":"completed"}}`) + "\n"))
	if err != nil {
		t.Fatalf("encode torn frame: %v", err)
	}
	path := testfixture.WriteFile(t, directory, journal.LogFilename, append(append([]byte(nil), base...), frameData[:len(frameData)/2]...))

	snapshot, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive torn: %v", err)
	}
	if !snapshot.Activity.Torn {
		t.Fatalf("torn snapshot has Torn=false: %+v", snapshot.Activity)
	}
	if snapshot.Activity.TornAt != int64(len(base)) {
		t.Fatalf("tornAt = %d, want %d", snapshot.Activity.TornAt, len(base))
	}
	if snapshot.Activity.LastEventType != "tool/call" || snapshot.Activity.LastAt != "2026-12-15T11:21:00Z" {
		t.Fatalf("torn prefix activity = %+v", snapshot.Activity)
	}
	// The turn/end in the torn frame was not applied: the turn is still open.
	if snapshot.Status != "working" || !snapshot.TurnOpen || snapshot.StepOpen != true || snapshot.LastTurnReason != "" {
		t.Fatalf("torn frame leaked into derivation: %+v", snapshot)
	}
	if got := FormatLiveActivity(snapshot, liveTestNow(), time.UTC); got != "11:21 · 1 мин назад · torn" {
		t.Fatalf("torn FormatLiveActivity = %q", got)
	}

	// Repairing the journal (new mtime) clears the torn flag and applies the
	// turn/end row on the next read.
	full := append(append([]byte(nil), base...), frameData...)
	if err := os.WriteFile(path, full, 0o644); err != nil {
		t.Fatalf("repair journal: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatalf("touch repaired journal: %v", err)
	}
	repaired, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive repaired: %v", err)
	}
	if repaired.Activity.Torn || repaired.Status != "idle" || repaired.LastTurnReason != "completed" || repaired.TurnOpen {
		t.Fatalf("repaired snapshot = %+v", repaired)
	}
}

func TestReadLivePlainTornTail(t *testing.T) {
	home := t.TempDir()
	header := testfixture.RawRecord(liveTestHeader("session-plain"))
	lines := []string{
		header,
		liveTestEvent(0, "session/title", 10, 1, 0, `{"title":"plain session"}`),
		liveTestEvent(1, "turn/start", 10, 1, 1, `{"turn":1}`),
	}
	// No trailing newline on the second event: the last row is torn.
	data := []byte(strings.Join(lines, "\n") + "\n" + liveTestEvent(2, "turn/end", 10, 1, 2, `{"turn":1,"reason":{"kind":"completed"}}`))
	directory := filepath.Join(home, "sessions", liveTestProject, "session-plain")
	testfixture.WriteFile(t, directory, livePlainLogFilename, data)

	snapshot, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive plain torn: %v", err)
	}
	if !snapshot.Activity.Torn {
		t.Fatalf("plain torn snapshot Torn=false: %+v", snapshot.Activity)
	}
	if snapshot.Title != "plain session" || snapshot.Status != "working" || !snapshot.TurnOpen || snapshot.LastTurnReason != "" {
		t.Fatalf("plain torn derivation = %+v", snapshot)
	}

	// A complete plain journal is read fully.
	complete := []byte(strings.Join(append(lines, liveTestEvent(2, "turn/end", 10, 1, 2, `{"turn":1,"reason":{"kind":"completed"}}`)), "\n") + "\n")
	if err := os.WriteFile(filepath.Join(directory, livePlainLogFilename), complete, 0o644); err != nil {
		t.Fatalf("write complete plain journal: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(filepath.Join(directory, livePlainLogFilename), future, future); err != nil {
		t.Fatalf("touch plain journal: %v", err)
	}
	completeSnapshot, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive plain complete: %v", err)
	}
	if completeSnapshot.Activity.Torn || completeSnapshot.Status != "idle" || completeSnapshot.LastTurnReason != "completed" {
		t.Fatalf("plain complete snapshot = %+v", completeSnapshot)
	}
}

func TestReadLiveDiscoveryNewestAndPinned(t *testing.T) {
	home := t.TempDir()
	older := liveTestTime(10, 0, 0)
	newer := liveTestTime(10, 5, 0)
	pathA := writeLiveZstd(t, home, liveTestProject, "session-a", liveTestHeader("session-a"), []string{
		liveTestEvent(0, "session/title", 10, 1, 0, `{"title":"session A"}`),
	})
	pathB := writeLiveZstd(t, home, liveTestProject, "session-b", liveTestHeader("session-b"), []string{
		liveTestEvent(0, "session/title", 10, 6, 0, `{"title":"session B"}`),
	})
	if err := os.Chtimes(pathA, time.UnixMilli(older), time.UnixMilli(older)); err != nil {
		t.Fatalf("chtimes A: %v", err)
	}
	if err := os.Chtimes(pathB, time.UnixMilli(newer), time.UnixMilli(newer)); err != nil {
		t.Fatalf("chtimes B: %v", err)
	}

	// Auto-discovery follows the newest mtime.
	latest, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive newest: %v", err)
	}
	if latest.SessionID != "session-b" || latest.Title != "session B" {
		t.Fatalf("newest session = %+v", latest)
	}

	// --session pins the older one.
	pinned, err := ReadLive(LiveOptions{Home: home, SessionID: "session-a", Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive pinned: %v", err)
	}
	if pinned.SessionID != "session-a" || pinned.Title != "session A" {
		t.Fatalf("pinned session = %+v", pinned)
	}

	// A newer session becomes the auto target on the next read (rotation).
	pathC := writeLiveZstd(t, home, liveTestProject, "session-c", liveTestHeader("session-c"), []string{
		liveTestEvent(0, "session/title", 10, 7, 0, `{"title":"session C"}`),
	})
	newest := time.UnixMilli(liveTestTime(10, 8, 0))
	if err := os.Chtimes(pathC, newest, newest); err != nil {
		t.Fatalf("chtimes C: %v", err)
	}
	rotated, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive rotated: %v", err)
	}
	if rotated.SessionID != "session-c" || rotated.Title != "session C" {
		t.Fatalf("rotated session = %+v", rotated)
	}

	// Discovery helper agrees and never reads the body.
	discovered, project, found, err := DiscoverLiveJournal(home, "")
	if err != nil || !found || discovered != pathC || project != liveTestProject {
		t.Fatalf("DiscoverLiveJournal = %q, %q, %t, %v", discovered, project, found, err)
	}
	if _, _, _, err := DiscoverLiveJournal(home, "session-missing"); !journal.IsData(err) {
		t.Fatalf("DiscoverLiveJournal missing = %v (want data error)", err)
	}
}

func TestReadLiveMissingAndCorrupt(t *testing.T) {
	// Empty home: live mode has no session yet — a Found=false snapshot, not an error.
	empty := t.TempDir()
	snapshot, err := ReadLive(LiveOptions{Home: empty, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive empty home: %v", err)
	}
	if snapshot.Found || !strings.Contains(snapshot.Error, "no session journal found") {
		t.Fatalf("empty snapshot = %+v", snapshot)
	}
	if snapshot.Status != "unknown" || snapshot.Compaction.Phase != "unknown" || snapshot.Activity.EventCount != 0 {
		t.Fatalf("empty snapshot fields = %+v", snapshot)
	}
	if FormatLiveStatus(snapshot) != "unknown" || FormatLiveCompaction(snapshot, liveTestNow(), time.UTC) != "unknown" || FormatLiveTitle(snapshot) != "" {
		t.Fatalf("empty formatting = %q / %q / %q", FormatLiveStatus(snapshot), FormatLiveCompaction(snapshot, liveTestNow(), time.UTC), FormatLiveTitle(snapshot))
	}

	// Pinned missing session is a data error.
	_, err = ReadLive(LiveOptions{Home: empty, SessionID: "session-nope", Now: liveTestNow()})
	if err == nil || !journal.IsData(err) || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("pinned missing = %v (want data error)", err)
	}

	// A corrupt container is a data error, not a crash.
	home := t.TempDir()
	directory := filepath.Join(home, "sessions", liveTestProject, "session-bad")
	testfixture.WriteFile(t, directory, journal.LogFilename, []byte("not a zstd journal"))
	_, err = ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err == nil || !journal.IsData(err) {
		t.Fatalf("corrupt journal = %v (want data error)", err)
	}

	// A non-v4 header is refused with a version message.
	badVersion := liveTestHeader("session-v3")
	badVersion["version"] = 3
	home2 := t.TempDir()
	writeLiveZstd(t, home2, liveTestProject, "session-v3", badVersion, nil)
	_, err = ReadLive(LiveOptions{Home: home2, Now: liveTestNow()})
	if err == nil || !journal.IsData(err) || !strings.Contains(err.Error(), "v3") {
		t.Fatalf("v3 journal = %v (want data error naming v3)", err)
	}
}

func TestReadLiveRouteFallbacksAndLocalRoute(t *testing.T) {
	home := t.TempDir()
	writeLiveZstd(t, home, liveTestProject, "session-local", liveTestHeader("session-local"), []string{
		liveTestEvent(0, "model/selection", 10, 1, 0, `{"provider":"local-llama-cpp","model":"qwen2.5-7b","reasoningEffort":"off"}`),
		liveTestEvent(1, "request/context", 10, 1, 1, `{"provider":"local-llama-cpp","model":"qwen2.5-7b","contextWindow":8192}`),
	})
	local, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive local: %v", err)
	}
	if local.Mode != ModeLocal || local.Route != "local · qwen2.5-7b" || local.RouteSource != "request/context" {
		t.Fatalf("local route = mode=%q route=%q source=%q", local.Mode, local.Route, local.RouteSource)
	}
	if local.Provider != "local-llama-cpp" || local.Model != "qwen2.5-7b" || local.Effort != "off" {
		t.Fatalf("local route fields = %+v", local)
	}
	if got := FormatLiveRoute(local); got != "local · qwen2.5-7b (request/context)" {
		t.Fatalf("FormatLiveRoute local = %q", got)
	}
	// No wallet/balance field exists in a live snapshot; the derived brain has no balance.
	derived := liveEffectiveBrain(Default(), local)
	if derived.Mode != ModeLocal || derived.Balance != nil || FormatBrain(derived) != "brain: local · qwen2.5-7b" {
		t.Fatalf("derived local brain = %+v / %q", derived, FormatBrain(derived))
	}

	// model/selection only (no request rows) is the fallback route.
	home2 := t.TempDir()
	writeLiveZstd(t, home2, liveTestProject, "session-sel", liveTestHeader("session-sel"), []string{
		liveTestEvent(0, "model/selection", 10, 1, 0, `{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"high"}`),
	})
	fromSelection, err := ReadLive(LiveOptions{Home: home2, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive selection fallback: %v", err)
	}
	if fromSelection.RouteSource != "model/selection" || fromSelection.Route != "remote · deepseek-official/deepseek-flash" || fromSelection.Effort != "high" {
		t.Fatalf("selection fallback = %+v", fromSelection)
	}

	// request/header wins over request/context and model/selection; a request
	// header without effort keeps the selection effort.
	home3 := t.TempDir()
	writeLiveZstd(t, home3, liveTestProject, "session-mix", liveTestHeader("session-mix"), []string{
		liveTestEvent(0, "model/selection", 10, 1, 0, `{"provider":"p-selection","model":"m-selection","reasoningEffort":"low"}`),
		liveTestEvent(1, "request/context", 10, 1, 1, `{"provider":"p-context","model":"m-context","contextWindow":16384}`),
		liveTestEvent(2, "request/header", 10, 1, 2, `{"header":{"config":{"provider":"p-header","model":"m-header"}}}`),
	})
	mixed, err := ReadLive(LiveOptions{Home: home3, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive mixed routes: %v", err)
	}
	if mixed.Provider != "p-header" || mixed.Model != "m-header" || mixed.Effort != "low" || mixed.RouteSource != "request/header" {
		t.Fatalf("mixed route = %+v", mixed)
	}
	if mixed.Context.Window != 16384 {
		t.Fatalf("mixed context window = %d", mixed.Context.Window)
	}
}

func TestReadLiveCompactionStates(t *testing.T) {
	cases := []struct {
		name      string
		events    []string
		phase     string
		active    bool
		count     int
		lastAt    string
		errSubstr string
		status    string
	}{
		{
			name:   "no compaction rows",
			events: []string{liveTestEvent(0, "session/title", 10, 1, 0, `{"title":"plain"}`)},
			phase:  "ok",
			status: "idle",
		},
		{
			name: "open bracket",
			events: []string{
				liveTestEvent(0, "turn/start", 10, 1, 0, `{"turn":1}`),
				liveTestEvent(1, "compaction/start", 10, 1, 1, `{"compactionId":"c-open","turn":null}`),
				liveTestEvent(2, "compaction/summary", 10, 1, 2, `{"compactionId":"c-open"}`),
			},
			phase:  "compacting",
			active: true,
			lastAt: "2026-12-15T10:01:02Z",
			status: "compacting",
		},
		{
			name: "successful close",
			events: []string{
				liveTestEvent(0, "compaction/start", 10, 1, 0, `{"compactionId":"c-1","turn":null}`),
				liveTestEvent(1, "compaction/summary", 10, 1, 1, `{"compactionId":"c-1"}`),
				liveTestEvent(2, "compaction/end", 10, 1, 2, `{"compactionId":"c-1","turn":null}`),
			},
			phase:  "compacted",
			count:  1,
			lastAt: "2026-12-15T10:01:02Z",
			status: "idle",
		},
		{
			name: "error close",
			events: []string{
				liveTestEvent(0, "compaction/start", 10, 1, 0, `{"compactionId":"c-err","turn":null}`),
				liveTestEvent(1, "compaction/end", 10, 1, 2, `{"compactionId":"c-err","turn":null,"error":"summary too short"}`),
			},
			phase:     "error",
			lastAt:    "2026-12-15T10:01:02Z",
			errSubstr: "summary too short",
			status:    "idle",
		},
		{
			name: "success then error",
			events: []string{
				liveTestEvent(0, "compaction/start", 10, 1, 0, `{"compactionId":"c-1","turn":null}`),
				liveTestEvent(1, "compaction/end", 10, 1, 1, `{"compactionId":"c-1","turn":null}`),
				liveTestEvent(2, "compaction/start", 10, 2, 0, `{"compactionId":"c-2","turn":null}`),
				liveTestEvent(3, "compaction/end", 10, 2, 1, `{"compactionId":"c-2","turn":null,"error":{"message":"window unchanged"}}`),
			},
			phase:     "error",
			count:     1,
			lastAt:    "2026-12-15T10:02:01Z",
			errSubstr: "window unchanged",
			status:    "idle",
		},
		{
			name: "end-seed clears a historical open bracket",
			events: []string{
				liveTestEvent(0, "compaction/start", 10, 1, 0, `{"compactionId":"c-old","turn":null}`),
				liveTestEvent(1, "session/end-seed", 10, 1, 1, `{}`),
				liveTestEvent(2, "session/title", 10, 1, 2, `{"title":"continued"}`),
			},
			phase:  "ok",
			status: "idle",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			home := t.TempDir()
			writeLiveZstd(t, home, liveTestProject, "session-compact", liveTestHeader("session-compact"), testCase.events)
			snapshot, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
			if err != nil {
				t.Fatalf("ReadLive: %v", err)
			}
			compaction := snapshot.Compaction
			if compaction.Phase != testCase.phase || compaction.Active != testCase.active || compaction.Count != testCase.count {
				t.Fatalf("compaction = %+v, want phase=%s active=%t count=%d", compaction, testCase.phase, testCase.active, testCase.count)
			}
			if compaction.LastAt != testCase.lastAt {
				t.Fatalf("compaction lastAt = %q, want %q", compaction.LastAt, testCase.lastAt)
			}
			if testCase.errSubstr != "" && !strings.Contains(compaction.Error, testCase.errSubstr) {
				t.Fatalf("compaction error = %q, want substring %q", compaction.Error, testCase.errSubstr)
			}
			if snapshot.Status != testCase.status {
				t.Fatalf("status = %q, want %q", snapshot.Status, testCase.status)
			}
		})
	}
}

func TestReadLiveTurnStepStatus(t *testing.T) {
	cases := []struct {
		name         string
		events       []string
		status       string
		turn         int
		step         int
		turnOpen     bool
		stepOpen     bool
		lastReason   string
		statusFormat string
	}{
		{
			name:   "header only",
			events: nil,
			status: "unknown", statusFormat: "unknown",
		},
		{
			name: "open turn and step",
			events: []string{
				liveTestEvent(0, "turn/start", 10, 1, 0, `{"turn":1}`),
				liveTestEvent(1, "step/start", 10, 1, 1, `{"turn":1,"step":2}`),
			},
			status: "working", turn: 1, step: 2, turnOpen: true, stepOpen: true,
			statusFormat: "working · turn 1 · step 2",
		},
		{
			name: "step ended",
			events: []string{
				liveTestEvent(0, "turn/start", 10, 1, 0, `{"turn":1}`),
				liveTestEvent(1, "step/start", 10, 1, 1, `{"turn":1,"step":2}`),
				liveTestEvent(2, "step/end", 10, 1, 2, `{}`),
			},
			status: "working", turn: 1, step: 2, turnOpen: true, stepOpen: false,
			statusFormat: "working · turn 1",
		},
		{
			name: "completed turn",
			events: []string{
				liveTestEvent(0, "turn/start", 10, 1, 0, `{"turn":1}`),
				liveTestEvent(1, "step/start", 10, 1, 1, `{"turn":1,"step":1}`),
				liveTestEvent(2, "step/end", 10, 1, 2, `{}`),
				liveTestEvent(3, "turn/end", 10, 1, 3, `{"turn":1,"reason":{"kind":"completed"}}`),
			},
			status: "idle", turn: 1, step: 1, lastReason: "completed",
			statusFormat: "idle · turn 1",
		},
		{
			name: "errored turn",
			events: []string{
				liveTestEvent(0, "turn/start", 10, 1, 0, `{"turn":3}`),
				liveTestEvent(1, "turn/end", 10, 1, 1, `{"turn":3,"reason":{"kind":"error","error":"boom"}}`),
			},
			status: "error", turn: 3, lastReason: "error",
			statusFormat: "error · turn 3",
		},
		{
			name: "max tokens turn",
			events: []string{
				liveTestEvent(0, "turn/start", 10, 1, 0, `{"turn":4}`),
				liveTestEvent(1, "turn/end", 10, 1, 1, `{"turn":4,"reason":{"kind":"max-tokens"}}`),
			},
			status: "max-tokens", turn: 4, lastReason: "max-tokens",
			statusFormat: "max-tokens · turn 4",
		},
		{
			name: "aborted turn string reason",
			events: []string{
				liveTestEvent(0, "turn/start", 10, 1, 0, `{"turn":5}`),
				liveTestEvent(1, "turn/end", 10, 1, 1, `{"turn":5,"reason":"aborted"}`),
			},
			status: "aborted", turn: 5, lastReason: "aborted",
			statusFormat: "aborted · turn 5",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			home := t.TempDir()
			writeLiveZstd(t, home, liveTestProject, "session-status", liveTestHeader("session-status"), testCase.events)
			snapshot, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
			if err != nil {
				t.Fatalf("ReadLive: %v", err)
			}
			if snapshot.Status != testCase.status || snapshot.Turn != testCase.turn || snapshot.Step != testCase.step ||
				snapshot.TurnOpen != testCase.turnOpen || snapshot.StepOpen != testCase.stepOpen || snapshot.LastTurnReason != testCase.lastReason {
				t.Fatalf("snapshot = status=%q turn=%d step=%d open=%t/%t reason=%q, want %+v",
					snapshot.Status, snapshot.Turn, snapshot.Step, snapshot.TurnOpen, snapshot.StepOpen, snapshot.LastTurnReason, testCase)
			}
			if got := FormatLiveStatus(snapshot); got != testCase.statusFormat {
				t.Fatalf("FormatLiveStatus = %q, want %q", got, testCase.statusFormat)
			}
		})
	}
}

func TestReadLiveContextDerivation(t *testing.T) {
	cases := []struct {
		name        string
		events      []string
		phase       string
		window      int
		tokens      int
		percent     *int
		note        string
		format      string
		contextText string
	}{
		{
			name:        "no context rows",
			events:      []string{liveTestEvent(0, "session/title", 10, 1, 0, `{"title":"t"}`)},
			phase:       "ok",
			format:      "ok",
			contextText: "ok",
		},
		{
			name: "window without usage is unknown percent",
			events: []string{
				liveTestEvent(0, "request/context", 10, 1, 0, `{"provider":"p","model":"m","contextWindow":8192}`),
			},
			phase:       "ok",
			window:      8192,
			format:      "ok",
			contextText: "ok",
		},
		{
			name: "usage without window is unknown percent",
			events: []string{
				liveTestEvent(0, "assistant/message", 10, 1, 0, `{"usage":{"inputTokens":100,"outputTokens":2}}`),
			},
			phase:       "ok",
			tokens:      100,
			format:      "ok",
			contextText: "ok",
		},
		{
			name: "window and usage produce percent and approximate pair",
			events: []string{
				liveTestEvent(0, "request/context", 10, 1, 0, `{"provider":"p","model":"m","contextWindow":4096}`),
				liveTestEvent(1, "assistant/message", 10, 1, 1, `{"usage":{"inputTokens":700,"outputTokens":2,"cacheReadTokens":250}}`),
			},
			phase:       "ok",
			window:      4096,
			tokens:      950,
			percent:     livePercent(23),
			note:        "950/4.1k",
			format:      "ok · 23% · 950/4.1k",
			contextText: "ok · 23% · 950/4.1k",
		},
		{
			name: "legacy request/header contextWindow and clamp",
			events: []string{
				liveTestEvent(0, "request/header", 10, 1, 0, `{"header":{"config":{"provider":"p","model":"m","contextWindow":8192,"maxTokens":1024}}}`),
				liveTestEvent(1, "assistant/message", 10, 1, 1, `{"usage":{"inputTokens":20000,"outputTokens":2}}`),
			},
			phase:       "ok",
			window:      8192,
			tokens:      20000,
			percent:     livePercent(100),
			note:        "20k/8.2k",
			format:      "ok · 100% · 20k/8.2k",
			contextText: "ok · 100% · 20k/8.2k",
		},
		{
			name: "open turn marks the context phase working",
			events: []string{
				liveTestEvent(0, "request/context", 10, 1, 0, `{"provider":"p","model":"m","contextWindow":1000}`),
				liveTestEvent(1, "turn/start", 10, 1, 1, `{"turn":1}`),
				liveTestEvent(2, "assistant/message", 10, 1, 2, `{"usage":{"inputTokens":500}}`),
			},
			phase:       "working",
			window:      1000,
			tokens:      500,
			percent:     livePercent(50),
			note:        "500/1k",
			format:      "working · 50% · 500/1k",
			contextText: "working · 50% · 500/1k",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			home := t.TempDir()
			writeLiveZstd(t, home, liveTestProject, "session-context", liveTestHeader("session-context"), testCase.events)
			snapshot, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
			if err != nil {
				t.Fatalf("ReadLive: %v", err)
			}
			context := snapshot.Context
			if context.Phase != testCase.phase || context.Window != testCase.window || context.Tokens != testCase.tokens {
				t.Fatalf("context = %+v, want phase=%q window=%d tokens=%d", context, testCase.phase, testCase.window, testCase.tokens)
			}
			if (context.Percent == nil) != (testCase.percent == nil) {
				t.Fatalf("percent = %v, want %v", context.Percent, testCase.percent)
			}
			if context.Percent != nil && *context.Percent != *testCase.percent {
				t.Fatalf("percent = %d, want %d", *context.Percent, *testCase.percent)
			}
			if context.Note != testCase.note {
				t.Fatalf("note = %q, want %q", context.Note, testCase.note)
			}
			if got := FormatLiveContext(snapshot); got != testCase.format {
				t.Fatalf("FormatLiveContext = %q, want %q", got, testCase.format)
			}
			status := BuildStatusWithLive(Default(), "state.json", false, liveTestNow(), time.UTC, snapshot)
			wantText := testCase.contextText
			if testCase.name == "no context rows" {
				// The effective context text is derived from the live context; the
				// status projection always shows the live phase when no state override.
				wantText = "ok"
			}
			if status.ContextText != wantText {
				t.Fatalf("status.ContextText = %q, want %q", status.ContextText, wantText)
			}
		})
	}
}

func livePercent(value int) *int { return &value }

func TestReadLiveTitleFallbacks(t *testing.T) {
	// Explicit title wins over the first prompt.
	home := t.TempDir()
	writeLiveZstd(t, home, liveTestProject, "session-title", liveTestHeader("session-title"), []string{
		liveTestEvent(0, "user/message", 10, 1, 0, `{"role":"user","content":[{"type":"text","text":"first prompt line\nsecond line"}],"source":{"kind":"user"}}`),
		liveTestEvent(1, "session/title", 10, 1, 1, `{"title":"Explicit title"}`),
	})
	snapshot, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive explicit title: %v", err)
	}
	if snapshot.Title != "Explicit title" || snapshot.TitleSource != "session/title" {
		t.Fatalf("explicit title = %q (%s)", snapshot.Title, snapshot.TitleSource)
	}

	// First human prompt fallback takes the first line and ignores non-human rows.
	home2 := t.TempDir()
	writeLiveZstd(t, home2, liveTestProject, "session-prompt", liveTestHeader("session-prompt"), []string{
		liveTestEvent(0, "user/message", 10, 1, 0, `{"role":"user","content":[{"type":"text","text":"injected context"}],"source":{"kind":"context"}}`),
		liveTestEvent(1, "user/message", 10, 1, 1, `{"role":"user","content":[{"type":"text","text":"Первый вопрос\nподробности"}],"source":{"kind":"user"}}`),
	})
	fallback, err := ReadLive(LiveOptions{Home: home2, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive prompt fallback: %v", err)
	}
	if fallback.Title != "Первый вопрос" || fallback.TitleSource != "firstPrompt" {
		t.Fatalf("prompt fallback = %q (%s)", fallback.Title, fallback.TitleSource)
	}

	// Neither title nor human prompt: the session id is the title.
	home3 := t.TempDir()
	writeLiveZstd(t, home3, liveTestProject, "session-idonly", liveTestHeader("session-idonly"), []string{
		liveTestEvent(0, "user/message", 10, 1, 0, `{"role":"user","content":[{"type":"text","text":"checkpoint"}],"source":{"kind":"compact-checkpoint","compactionId":"c-1"}}`),
	})
	idOnly, err := ReadLive(LiveOptions{Home: home3, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive id title: %v", err)
	}
	if idOnly.Title != "session-idonly" || idOnly.TitleSource != "sessionId" {
		t.Fatalf("id title = %q (%s)", idOnly.Title, idOnly.TitleSource)
	}
}

func TestLiveEffectivePrecedence(t *testing.T) {
	home := t.TempDir()
	writeLiveZstd(t, home, liveTestProject, "session-live", liveTestHeader("session-live"), liveRichEvents())
	live, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive: %v", err)
	}

	// No state overrides: the live route and context are effective; balance is
	// unknown for the derived remote route.
	plain := Default()
	brain := liveEffectiveBrain(plain, live)
	if brain.Mode != ModeRemote || brain.Provider != "deepseek-official" || brain.Model != "deepseek-flash" || brain.Balance != nil {
		t.Fatalf("derived brain = %+v", brain)
	}
	if got := FormatBrain(brain); got != "brain: remote · deepseek-official/deepseek-flash · balance: unknown" {
		t.Fatalf("derived FormatBrain = %q", got)
	}
	if got := FormatRoute(liveEffectiveBrain(plain, live)); got != "remote · deepseek-official/deepseek-flash" {
		t.Fatalf("derived FormatRoute = %q", got)
	}
	if got := FormatContext(liveEffectiveContext(plain, live)); got != "working · 43% · 21k/49k" {
		t.Fatalf("derived context = %q", got)
	}

	// Explicit state brain (with a balance) wins the header and pane route.
	overridden := Default()
	if err := overridden.SetBrain("remote", "deepseek", "deepseek-flash", &Balance{Remaining: 12.5, Currency: "USD"}, liveTestNow()); err != nil {
		t.Fatalf("set brain: %v", err)
	}
	overrideBrain := liveEffectiveBrain(overridden, live)
	if overrideBrain.Provider != "deepseek" || overrideBrain.Balance == nil || overrideBrain.Balance.Remaining != 12.5 {
		t.Fatalf("override brain = %+v", overrideBrain)
	}
	if got := FormatBrain(overrideBrain); got != "brain: remote · deepseek/deepseek-flash · balance: 12.50 USD" {
		t.Fatalf("override FormatBrain = %q", got)
	}

	// Explicit state context wins; clearing it returns to the live context.
	ctxPercent := 34
	if err := overridden.SetContext("working", &ctxPercent, "12k/32k", liveTestNow()); err != nil {
		t.Fatalf("set context: %v", err)
	}
	if got := FormatContext(liveEffectiveContext(overridden, live)); got != "working · 34% · 12k/32k" {
		t.Fatalf("override context = %q", got)
	}
	overridden.ClearContext(liveTestNow())
	if got := FormatContext(liveEffectiveContext(overridden, live)); got != "working · 43% · 21k/49k" {
		t.Fatalf("cleared context = %q", got)
	}
	if overridden.Context.Phase != "" || overridden.Context.Percent != nil || overridden.Context.Note != "" {
		t.Fatalf("cleared state context = %+v", overridden.Context)
	}

	// BuildStatusWithLive applies the same precedence and carries the snapshot.
	status := BuildStatusWithLive(Default(), "/tmp/board-state.json", true, liveTestNow(), time.UTC, live)
	if status.BrainText != "brain: remote · deepseek-official/deepseek-flash · balance: unknown" {
		t.Fatalf("live status BrainText = %q", status.BrainText)
	}
	if status.RouteText != "remote · deepseek-official/deepseek-flash" {
		t.Fatalf("live status RouteText = %q", status.RouteText)
	}
	if status.ContextText != "working · 43% · 21k/49k" {
		t.Fatalf("live status ContextText = %q", status.ContextText)
	}
	if status.Live == nil || status.Live.SessionID != "session-live" {
		t.Fatalf("live status Live = %+v", status.Live)
	}
	overriddenStatus := BuildStatusWithLive(overridden, "/tmp/board-state.json", true, liveTestNow(), time.UTC, live)
	if overriddenStatus.BrainText != "brain: remote · deepseek/deepseek-flash · balance: 12.50 USD" || overriddenStatus.RouteText != "remote · deepseek/deepseek-flash" {
		t.Fatalf("override status = %q / %q", overriddenStatus.BrainText, overriddenStatus.RouteText)
	}
	if overriddenStatus.ContextText != "working · 43% · 21k/49k" {
		t.Fatalf("override status context = %q (cleared override should use live)", overriddenStatus.ContextText)
	}
	// Non-live BuildStatus keeps M19 behavior (no Live, raw text semantics).
	plainStatus := BuildStatus(Default(), "/tmp/board-state.json", false, liveTestNow(), time.UTC)
	if plainStatus.Live != nil || plainStatus.ContextText != "" || plainStatus.BrainText != "brain: unknown" || plainStatus.RouteText != "unknown" {
		t.Fatalf("non-live status = %+v", plainStatus)
	}

	// The live snapshot carries the fields status --live --json must expose.
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal live status: %v", err)
	}
	text := string(encoded)
	for _, want := range []string{
		`"live":{`, `"found":true`, `"sessionId":"session-live"`, `"model":"deepseek-flash"`,
		`"route":"remote · deepseek-official/deepseek-flash"`, `"activity":{`, `"context":{`,
		`"compaction":{`, `"latestTool":{`, `"status":"working"`, `"turn":2`, `"step":3`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("live status JSON missing %s:\n%s", want, text)
		}
	}
}

func TestLiveReaderMtimeCacheAndRotation(t *testing.T) {
	home := t.TempDir()
	// Two plain journals with equal byte length so a content swap can keep the
	// same (path, mtime, size) signature.
	first := []string{
		liveTestEvent(0, "session/title", 10, 1, 0, `{"title":"alpha"}`),
	}
	path := writeLivePlain(t, home, liveTestProject, "session-cache", liveTestHeader("session-cache"), first)
	firstInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat first: %v", err)
	}
	originalMtime := firstInfo.ModTime()

	reader := NewLiveReader(LiveOptions{Home: home})
	firstSnapshot, err := reader.Read(liveTestNow())
	if err != nil {
		t.Fatalf("first read: %v", err)
	}
	if firstSnapshot.Title != "alpha" {
		t.Fatalf("first title = %q", firstSnapshot.Title)
	}

	// Rewrite with a different title of the same byte length and restore the
	// original mtime: the cached (path, mtime, size) still matches, so the reader
	// returns the cached snapshot without re-decoding.
	firstBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read first bytes: %v", err)
	}
	secondBytes := []byte(strings.Replace(string(firstBytes), "alpha", "bravo", 1))
	if len(secondBytes) != len(firstBytes) {
		t.Fatalf("fixture titles differ in length: %d vs %d", len(secondBytes), len(firstBytes))
	}
	if err := os.WriteFile(path, secondBytes, 0o644); err != nil {
		t.Fatalf("rewrite journal: %v", err)
	}
	if err := os.Chtimes(path, originalMtime, originalMtime); err != nil {
		t.Fatalf("restore mtime: %v", err)
	}
	cached, err := reader.Read(liveTestNow())
	if err != nil {
		t.Fatalf("cached read: %v", err)
	}
	if cached.Title != "alpha" {
		t.Fatalf("cache missed: title = %q, want cached alpha", cached.Title)
	}

	// A newer mtime invalidates the cache and picks up the new title.
	newerMtime := originalMtime.Add(2 * time.Second)
	if err := os.Chtimes(path, newerMtime, newerMtime); err != nil {
		t.Fatalf("touch journal: %v", err)
	}
	fresh, err := reader.Read(liveTestNow())
	if err != nil {
		t.Fatalf("fresh read: %v", err)
	}
	if fresh.Title != "bravo" {
		t.Fatalf("fresh title = %q", fresh.Title)
	}

	// A corrupt journal is a cached data error for the same signature; replacing
	// it with a newer good journal recovers on the next read.
	if err := os.WriteFile(path, []byte("corrupt"), 0o644); err != nil {
		t.Fatalf("corrupt journal: %v", err)
	}
	corruptTime := time.Now().Add(4 * time.Second)
	if err := os.Chtimes(path, corruptTime, corruptTime); err != nil {
		t.Fatalf("touch corrupt: %v", err)
	}
	if _, err := reader.Read(liveTestNow()); err == nil || !journal.IsData(err) {
		t.Fatalf("corrupt read = %v (want data error)", err)
	}
	if _, err := reader.Read(liveTestNow()); err == nil || !journal.IsData(err) {
		t.Fatalf("cached corrupt read = %v (want cached data error)", err)
	}
	if err := os.WriteFile(path, firstBytes, 0o644); err != nil {
		t.Fatalf("restore good journal: %v", err)
	}
	recoveredTime := time.Now().Add(6 * time.Second)
	if err := os.Chtimes(path, recoveredTime, recoveredTime); err != nil {
		t.Fatalf("touch recovered: %v", err)
	}
	recovered, err := reader.Read(liveTestNow())
	if err != nil {
		t.Fatalf("recovered read: %v", err)
	}
	if recovered.Title != "alpha" {
		t.Fatalf("recovered title = %q", recovered.Title)
	}

	// A new session journal with a newer mtime is followed automatically.
	otherPath := writeLivePlain(t, home, liveTestProject, "session-other", liveTestHeader("session-other"), []string{
		liveTestEvent(0, "session/title", 10, 2, 0, `{"title":"other"}`),
	})
	otherTime := time.Now().Add(8 * time.Second)
	if err := os.Chtimes(otherPath, otherTime, otherTime); err != nil {
		t.Fatalf("touch other: %v", err)
	}
	rotated, err := reader.Read(liveTestNow())
	if err != nil {
		t.Fatalf("rotation read: %v", err)
	}
	if rotated.SessionID != "session-other" || rotated.Title != "other" {
		t.Fatalf("rotated snapshot = %+v", rotated)
	}
}

func TestLiveReaderReadOnlyAndFenceCompatible(t *testing.T) {
	// The reader itself does not fence (the CLI does); a copied/staged home under
	// a temp directory reads cleanly and is never written.
	home := t.TempDir()
	writeLiveZstd(t, home, liveTestProject, "session-copy", liveTestHeader("session-copy"), liveRichEvents())
	before := liveTreeSnapshot(t, home)
	reader := NewLiveReader(LiveOptions{Home: home})
	for i := 0; i < 3; i++ {
		if _, err := reader.Read(liveTestNow()); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	if after := liveTreeSnapshot(t, home); after != before {
		t.Fatalf("reader modified the copied home:\nbefore:\n%s\nafter:\n%s", before, after)
	}

	// Blank home is a usage error, not a crash.
	if _, err := NewLiveReader(LiveOptions{}).Read(liveTestNow()); err == nil || !journal.IsUsage(err) {
		t.Fatalf("blank home = %v (want usage error)", err)
	}
}

func TestLiveFormatHelpers(t *testing.T) {
	if got := FormatAge(0); got != "только что" {
		t.Fatalf("FormatAge(0) = %q", got)
	}
	if got := FormatAge(59 * time.Second); got != "только что" {
		t.Fatalf("FormatAge(59s) = %q", got)
	}
	if got := FormatAge(60 * time.Second); got != "1 мин назад" {
		t.Fatalf("FormatAge(60s) = %q", got)
	}
	if got := FormatAge(2 * time.Hour); got != "2 ч назад" {
		t.Fatalf("FormatAge(2h) = %q", got)
	}
	if got := FormatAge(3 * 24 * time.Hour); got != "3 дн назад" {
		t.Fatalf("FormatAge(3d) = %q", got)
	}
	for _, testCase := range []struct {
		count int
		want  string
	}{
		{0, "0"}, {999, "999"}, {1000, "1k"}, {1500, "1.5k"}, {4096, "4.1k"},
		{9999, "10k"}, {10000, "10k"}, {21100, "21k"}, {49152, "49k"},
	} {
		if got := formatLiveTokens(testCase.count); got != testCase.want {
			t.Fatalf("formatLiveTokens(%d) = %q, want %q", testCase.count, got, testCase.want)
		}
	}
	if got := formatLiveTokenPair(21100, 49152); got != "21k/49k" {
		t.Fatalf("formatLiveTokenPair = %q", got)
	}

	// Empty/found-false snapshots format as unknown, never as misleading zeroes.
	missing := &LiveSnapshot{Found: false, Status: "unknown", Compaction: LiveCompaction{Phase: "unknown"}}
	if got := FormatLiveStatus(missing); got != "unknown" {
		t.Fatalf("missing status = %q", got)
	}
	if got := FormatLiveCompaction(missing, liveTestNow(), time.UTC); got != "unknown" {
		t.Fatalf("missing compaction = %q", got)
	}
	if got := FormatLiveActivity(missing, liveTestNow(), time.UTC); got != "" {
		t.Fatalf("missing activity = %q", got)
	}
	if got := FormatLiveContext(missing); got != "" {
		t.Fatalf("missing context = %q", got)
	}
	if got := FormatLiveTitle(missing); got != "" {
		t.Fatalf("missing title = %q", got)
	}

	// A compaction error is bounded and sanitized when formatted.
	errorSnapshot := &LiveSnapshot{
		Found:      true,
		Status:     "idle",
		Compaction: LiveCompaction{Phase: "error", Error: "bad\x1b[31m error"},
	}
	if got := FormatLiveCompaction(errorSnapshot, liveTestNow(), time.UTC); got != "error · bad error" {
		t.Fatalf("compaction error format = %q", got)
	}
}

// TestReadLiveIgnoresUnknownAndMalformedPayloads pins the tolerant fold: the
// container/envelopes are strictly validated by Analyze, but an unknown event
// type or a known row whose data has an unexpected shape is skipped instead of
// breaking the whole screen.
func TestReadLiveIgnoresUnknownAndMalformedPayloads(t *testing.T) {
	home := t.TempDir()
	events := []string{
		liveTestEvent(0, "session/title", 10, 1, 0, `{"title":42}`),
		liveTestEvent(1, "future/event", 10, 1, 1, `{"anything":true}`),
		liveTestEvent(2, "request/header", 10, 1, 2, `"not-an-object"`),
		liveTestEvent(3, "user/message", 10, 1, 3, `{"role":"user","content":"bad","source":{"kind":"user"}}`),
		liveTestEvent(4, "assistant/message", 10, 1, 4, `{"usage":"bad"}`),
		liveTestEvent(5, "tool/call", 10, 1, 5, `{"name":123}`),
		liveTestEvent(6, "compaction/start", 10, 1, 6, `{"compactionId":99}`),
		liveTestEvent(7, "turn/start", 10, 1, 7, `{"turn":"two"}`),
	}
	writeLiveZstd(t, home, liveTestProject, "session-malformed", liveTestHeader("session-malformed"), events)
	snapshot, err := ReadLive(LiveOptions{Home: home, Now: liveTestNow()})
	if err != nil {
		t.Fatalf("ReadLive with malformed payloads: %v", err)
	}
	if !snapshot.Found || snapshot.SessionID != "session-malformed" {
		t.Fatalf("identity = %+v", snapshot)
	}
	if snapshot.Title != "session-malformed" || snapshot.TitleSource != "sessionId" {
		t.Fatalf("title fallback = %q (%s)", snapshot.Title, snapshot.TitleSource)
	}
	if snapshot.RouteSource != "none" || snapshot.Route != "unknown" || snapshot.Mode != "" {
		t.Fatalf("route = %q source=%q mode=%q", snapshot.Route, snapshot.RouteSource, snapshot.Mode)
	}
	if snapshot.Status != "idle" || snapshot.Turn != 0 || snapshot.TurnOpen || snapshot.LatestTool != nil {
		t.Fatalf("status/derived = %+v", snapshot)
	}
	if snapshot.Compaction.Phase != "ok" || snapshot.Compaction.Active {
		t.Fatalf("compaction = %+v", snapshot.Compaction)
	}
	if snapshot.Context.Percent != nil || snapshot.Context.Tokens != 0 || snapshot.Context.Window != 0 {
		t.Fatalf("context = %+v", snapshot.Context)
	}
	if snapshot.Activity.EventCount != 8 || snapshot.Activity.LastEventType != "turn/start" || snapshot.Activity.LastSeq != 7 {
		t.Fatalf("activity = %+v", snapshot.Activity)
	}
}
