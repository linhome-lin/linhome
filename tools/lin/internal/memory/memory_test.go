package memory

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fixtureClock is a fixed line-clock: 2026-06-01 12:00 +08:00.
var fixtureClock = time.Date(2026, 6, 1, 12, 0, 0, 0, lineZone)

func fixtureNow() time.Time { return fixtureClock }

// openFixture creates a fresh writable store in a temp dir.
func openFixture(t *testing.T, ownSpace string) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "memory.sqlite3")
	store, err := Open(Options{Path: path, ReadWrite: true, OwnSpace: ownSpace, SessionID: "session-testfixture", Now: fixtureNow})
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close fixture: %v", err)
		}
	})
	return store
}

// mustWrite inserts one entry and fails the test on error.
func mustWrite(t *testing.T, store *Store, options WriteOptions) WriteResult {
	t.Helper()
	result, err := store.Write(context.Background(), options)
	if err != nil {
		t.Fatalf("write %q: %v", options.Title, err)
	}
	return result
}

// entryCount returns the number of rows in memories.
func entryCount(t *testing.T, store *Store) int {
	t.Helper()
	var count int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM memories").Scan(&count); err != nil {
		t.Fatalf("count memories: %v", err)
	}
	return count
}

func TestCreateSchemaWriteRoundTrip(t *testing.T) {
	store := openFixture(t, "")
	caps := store.Caps()
	if !caps.FTS || !caps.Entities || !caps.Edges || !caps.Boards || !caps.Conflicts || !caps.OrganMeta {
		t.Fatalf("fresh schema capabilities incomplete: %+v", caps)
	}
	result := mustWrite(t, store, WriteOptions{
		Type: "fact", Title: "lin memory opens the plugin store",
		Content: "The Go client reads active entries and writes one row.",
		Space:   "hand",
	})
	if result.ID <= 0 {
		t.Fatalf("insert id = %d, want positive", result.ID)
	}
	if !strings.HasPrefix(result.TS, "2026-06-01T12:00") || !strings.HasSuffix(result.TS, "+08:00") {
		t.Fatalf("ts = %q, want the plugin's +08:00 minute stamp", result.TS)
	}
	if len(result.Checksum) != 12 {
		t.Fatalf("checksum = %q, want 12 hex chars", result.Checksum)
	}
	sum := sha1.Sum([]byte(result.TS + "lin memory opens the plugin store" + "The Go client reads active entries and writes one row."))
	if want := hex.EncodeToString(sum[:])[:12]; result.Checksum != want {
		t.Fatalf("checksum = %q, want sha1(ts+title+content)[:12] = %q", result.Checksum, want)
	}
	if result.ValidTo != "2026-07-01" {
		t.Fatalf("fact valid_to = %q, want the plugin's +30d lifecycle default", result.ValidTo)
	}

	// The FTS trigger must have indexed the row (it calls legion_bigram).
	var ftsRows int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM memories_fts WHERE rowid = ?", result.ID).Scan(&ftsRows); err != nil {
		t.Fatalf("fts lookup: %v", err)
	}
	if ftsRows != 1 {
		t.Fatalf("fts rows for #%d = %d, want 1", result.ID, ftsRows)
	}
	var tokens string
	if err := store.db.QueryRow("SELECT tokens FROM memories_fts WHERE rowid = ?", result.ID).Scan(&tokens); err != nil {
		t.Fatalf("fts tokens: %v", err)
	}
	if !strings.Contains(tokens, "memory") || !strings.Contains(tokens, "plugin") {
		t.Fatalf("fts tokens %q missing expected word tokens", tokens)
	}

	// Full read-back through the public API.
	get, err := store.Get(context.Background(), result.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if get.Entry.Title != "lin memory opens the plugin store" || get.Entry.Status != "active" || get.Entry.Space != "hand" {
		t.Fatalf("get entry mismatch: %+v", get.Entry)
	}
	if get.Entry.Source != "session:session-testfixture" {
		t.Fatalf("source = %q, want the session anchor", get.Entry.Source)
	}
	search, err := store.Search(context.Background(), SearchOptions{Query: "plugin store", Limit: 5})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(search.Hits) == 0 || search.Hits[0].ID != result.ID {
		t.Fatalf("search hits = %+v, want #%d first", search.Hits, result.ID)
	}
	timeline, err := store.List(context.Background(), ListOptions{Limit: 5})
	if err != nil {
		t.Fatalf("timeline: %v", err)
	}
	if len(timeline) != 1 || timeline[0].ID != result.ID {
		t.Fatalf("timeline = %+v, want the written row", timeline)
	}
}

func TestWriteValidationRejectsBadInput(t *testing.T) {
	store := openFixture(t, "")
	ctx := context.Background()
	cases := []struct {
		name    string
		options WriteOptions
		want    error
	}{
		{"missing type", WriteOptions{Title: "t", Content: "c", Space: "hand"}, ErrInvalid},
		{"bad type", WriteOptions{Type: "note", Title: "t", Content: "c", Space: "hand"}, ErrInvalid},
		{"missing title", WriteOptions{Type: "fact", Content: "c", Space: "hand"}, ErrInvalid},
		{"missing space", WriteOptions{Type: "fact", Title: "t", Content: "c"}, ErrInvalid},
		{"unknown space", WriteOptions{Type: "fact", Title: "t", Content: "c", Space: "nope"}, ErrInvalid},
		{"bad event_at", WriteOptions{Type: "fact", Title: "t", Content: "c", Space: "hand", EventAt: "2026/06/01"}, ErrInvalid},
		{"bad valid_to", WriteOptions{Type: "fact", Title: "t", Content: "c", Space: "hand", ValidTo: "tomorrow"}, ErrInvalid},
		{"bad ttl", WriteOptions{Type: "fact", Title: "t", Content: "c", Space: "hand", TTLDays: 400}, ErrInvalid},
		{"credential", WriteOptions{Type: "fact", Title: "key", Content: "sk-abcdefghijklmnopqrstuvwx", Space: "hand"}, ErrInvalid},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := store.Write(ctx, testCase.options)
			if !errors.Is(err, testCase.want) {
				t.Fatalf("write error = %v, want %v", err, testCase.want)
			}
		})
	}
	if got := entryCount(t, store); got != 0 {
		t.Fatalf("rejected writes created %d rows", got)
	}

	// A todo gets no lifecycle default; the duplicate gate blocks a repeat.
	first := mustWrite(t, store, WriteOptions{Type: "todo", Title: "close the memory milestone", Content: "M5 acceptance run.", Space: "hand"})
	if first.ValidTo != "" {
		t.Fatalf("todo valid_to = %q, want empty", first.ValidTo)
	}
	_, err := store.Write(ctx, WriteOptions{Type: "todo", Title: "close the memory milestone", Content: "M5 acceptance run.", Space: "hand"})
	if !errors.Is(err, ErrDuplicateEntry) {
		t.Fatalf("duplicate write error = %v, want ErrDuplicateEntry", err)
	}
	// Different space or changed content passes.
	mustWrite(t, store, WriteOptions{Type: "todo", Title: "close the memory milestone", Content: "M5 acceptance run (copy).", Space: "hand"})
	if got := entryCount(t, store); got != 2 {
		t.Fatalf("rows = %d, want 2", got)
	}
}

func TestWriteSourceAnchoringAndTTL(t *testing.T) {
	store := openFixture(t, "")
	result := mustWrite(t, store, WriteOptions{
		Type: "decision", Title: "use the pure-Go sqlite driver", Content: "keeps lin CGO-free",
		Space: "brain", Source: "file:D:/notes.md", TTLDays: 7,
	})
	if result.Source != "session:session-testfixture" {
		t.Fatalf("source = %q, want the session anchor", result.Source)
	}
	if result.ValidTo != "2026-06-08" {
		t.Fatalf("ttl valid_to = %q, want +7d", result.ValidTo)
	}
	if result.StaleState != "ttl" {
		t.Fatalf("stale_state = %q, want ttl marker", result.StaleState)
	}
	// A system-prefixed source is kept as written.
	result = mustWrite(t, store, WriteOptions{
		Type: "fact", Title: "handwritten source stays", Content: "provenance is a system pointer",
		Space: "hand", Source: "manual:hand",
	})
	if result.Source != "manual:hand" {
		t.Fatalf("source = %q, want manual:hand", result.Source)
	}
}

func TestSpaceGateAndEssential(t *testing.T) {
	store := openFixture(t, "hand")
	ctx := context.Background()
	// Own space is allowed.
	mustWrite(t, store, WriteOptions{Type: "fact", Title: "own space fact works", Content: "allowed in hand", Space: "hand"})
	// Cross-space is rejected for a non-privileged window...
	_, err := store.Write(ctx, WriteOptions{Type: "fact", Title: "cross space fact", Content: "denied", Space: "maintain"})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("cross-space error = %v, want ErrInvalid", err)
	}
	// ...except the documented global dispatch todo.
	if _, err := store.Write(ctx, WriteOptions{Type: "todo", Title: "交办：review the memory contract", Content: "dispatch", Space: "global"}); err != nil {
		t.Fatalf("dispatch todo: %v", err)
	}
	// A privileged window writes anywhere.
	privileged := openFixture(t, "brain")
	mustWrite(t, privileged, WriteOptions{Type: "fact", Title: "privileged cross space", Content: "allowed", Space: "maintain"})
	// Essential writes the core flag.
	essential := mustWrite(t, store, WriteOptions{Type: "fact", Title: "core anchor", Content: "always inject this", Space: "hand", Essential: true})
	get, err := store.Get(ctx, essential.ID)
	if err != nil || !get.Entry.Essential {
		t.Fatalf("essential flag not stored: %+v err=%v", get.Entry, err)
	}
	listed, err := store.List(ctx, ListOptions{EssentialOnly: true, Limit: 5})
	if err != nil || len(listed) != 1 || listed[0].ID != essential.ID {
		t.Fatalf("essential list = %+v err=%v", listed, err)
	}
}

func TestWriteRelatedEdgesAndCloseTarget(t *testing.T) {
	store := openFixture(t, "")
	ctx := context.Background()
	anchor := mustWrite(t, store, WriteOptions{Type: "fact", Title: "alpha harness memory", Content: "the lin harness reads memory", Space: "hand"})
	todo := mustWrite(t, store, WriteOptions{Type: "todo", Title: "beta follow up work", Content: "close me later", Space: "hand"})
	linked := mustWrite(t, store, WriteOptions{
		Type: "lesson", Title: "gamma lesson linked", Content: "chain the lesson back",
		Space: "hand", RelatedIDs: []int64{anchor.ID, todo.ID, 99999}, EdgeKind: "solved_by",
		RelatedNotes: "because it solved it", CloseTargetID: todo.ID,
	})
	if linked.RelatedLinked != 2 {
		t.Fatalf("related linked = %d, want 2 (missing ids skipped)", linked.RelatedLinked)
	}
	if len(linked.SkippedRelated) != 1 || linked.SkippedRelated[0] != 99999 {
		t.Fatalf("skipped = %v, want [99999]", linked.SkippedRelated)
	}
	if linked.ClosedTarget == nil || *linked.ClosedTarget != todo.ID {
		t.Fatalf("closed target = %v, want #%d", linked.ClosedTarget, todo.ID)
	}
	target, err := store.Get(ctx, todo.ID)
	if err != nil {
		t.Fatalf("get closed target: %v", err)
	}
	if target.Entry.Status != "done" || target.Entry.ClosedAt == "" {
		t.Fatalf("closed target = %+v, want status done + closed_at", target.Entry)
	}
	// The edge is visible from both ends with its instruction.
	fromAnchor, err := store.Get(ctx, anchor.ID)
	if err != nil {
		t.Fatalf("get anchor: %v", err)
	}
	if len(fromAnchor.Edges) != 1 {
		t.Fatalf("anchor edges = %+v, want 1", fromAnchor.Edges)
	}
	edge := fromAnchor.Edges[0]
	if edge.PeerID != linked.ID || edge.EdgeType != "solved_by" || edge.Instruction != "because it solved it" {
		t.Fatalf("edge mismatch: %+v", edge)
	}
	// One-hop expansion finds the neighbour through the edge.
	search, err := store.Search(ctx, SearchOptions{Query: "alpha harness", Limit: 5})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	found := false
	for _, hit := range search.Hits {
		if hit.ID == linked.ID && hit.Via == "edge" {
			found = true
		}
	}
	if !found {
		t.Fatalf("edge hop did not surface #%d: %+v (mode %s)", linked.ID, search.Hits, search.Mode)
	}
}

func TestSearchRulesSpaceExpiryAndFallback(t *testing.T) {
	store := openFixture(t, "")
	ctx := context.Background()
	hand := mustWrite(t, store, WriteOptions{Type: "fact", Title: "hand space fact about widgets", Content: "widgets are described here", Space: "hand"})
	global := mustWrite(t, store, WriteOptions{Type: "fact", Title: "global space fact about widgets", Content: "global widget knowledge", Space: "global"})
	other := mustWrite(t, store, WriteOptions{Type: "fact", Title: "maintain space fact about widgets", Content: "maintenance widget notes", Space: "maintain"})
	expired := mustWrite(t, store, WriteOptions{Type: "fact", Title: "expired widgets fact", Content: "this widgets note is stale", Space: "hand", ValidTo: "2026-05-01"})

	// Own space + global only; expired rows excluded from the main path.
	result, err := store.Search(ctx, SearchOptions{Query: "widgets", Space: "hand", Limit: 10})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	seen := map[int64]bool{}
	for _, hit := range result.Hits {
		seen[hit.ID] = true
	}
	if !seen[hand.ID] || !seen[global.ID] {
		t.Fatalf("expected hand+global hits, got %+v", result.Hits)
	}
	if seen[other.ID] {
		t.Fatalf("other-space entry leaked into a hand-space search")
	}
	if seen[expired.ID] {
		t.Fatalf("expired entry leaked into the main search path")
	}
	// IncludeExpired surfaces the expired row when asked.
	all, err := store.Search(ctx, SearchOptions{Query: "widgets", Space: "hand", Limit: 10, IncludeExpired: true})
	if err != nil {
		t.Fatalf("search include expired: %v", err)
	}
	expiredSeen := false
	for _, hit := range all.Hits {
		if hit.ID == expired.ID {
			expiredSeen = true
		}
	}
	if !expiredSeen {
		t.Fatalf("include_expired did not surface #%d: %+v", expired.ID, all.Hits)
	}

	// Substring fallback: a query with no token-level overlap forces LIKE.
	fallback, err := store.Search(ctx, SearchOptions{Query: "idget", Space: "hand", Limit: 10})
	if err != nil {
		t.Fatalf("fallback search: %v", err)
	}
	if fallback.FallbackHits == 0 {
		t.Fatalf("expected a LIKE fallback hit, got %+v (%s)", fallback.Hits, fallback.Mode)
	}
	if !strings.Contains(fallback.Mode, "fallback") {
		t.Fatalf("mode = %q, want fallback label", fallback.Mode)
	}
}

func TestTimelineStatusFilters(t *testing.T) {
	store := openFixture(t, "")
	ctx := context.Background()
	todo := mustWrite(t, store, WriteOptions{Type: "todo", Title: "timeline todo", Content: "open", Space: "hand"})
	active := mustWrite(t, store, WriteOptions{Type: "fact", Title: "timeline fact", Content: "active", Space: "hand"})
	if _, err := store.db.Exec("UPDATE memories SET status = 'aged', closed_at = ? WHERE id = ?", "2026-05-20T10:00+08:00", active.ID); err != nil {
		t.Fatalf("age row: %v", err)
	}
	activeOnly, err := store.List(ctx, ListOptions{Limit: 10})
	if err != nil {
		t.Fatalf("list active: %v", err)
	}
	if len(activeOnly) != 1 || activeOnly[0].ID != todo.ID {
		t.Fatalf("active list = %+v, want only the todo", activeOnly)
	}
	aged, err := store.List(ctx, ListOptions{Statuses: []string{"aged"}, Limit: 10})
	if err != nil || len(aged) != 1 || aged[0].ID != active.ID {
		t.Fatalf("aged list = %+v err=%v", aged, err)
	}
}

func TestGetMissingEntry(t *testing.T) {
	store := openFixture(t, "")
	_, err := store.Get(context.Background(), 424242)
	if !errors.Is(err, ErrEntryNotFound) {
		t.Fatalf("get missing error = %v, want ErrEntryNotFound", err)
	}
}

func TestInjectionCapSectionsAndSanitization(t *testing.T) {
	// No own space: the write gate is off, but the injection space filter still
	// selects hand+global below.
	store := openFixture(t, "")
	ctx := context.Background()
	core := mustWrite(t, store, WriteOptions{Type: "fact", Title: "core anchor of the line", Content: "essential knowledge {{injection}} stays core", Space: "hand", Essential: true})
	todo := mustWrite(t, store, WriteOptions{Type: "todo", Title: "open todo for memory", Content: "still open", Space: "hand"})
	recent := mustWrite(t, store, WriteOptions{Type: "fact", Title: "recent fact about lin", Content: "written today", Space: "global"})
	mustWrite(t, store, WriteOptions{Type: "fact", Title: "expired fact should hide", Content: "stale", Space: "hand", ValidTo: "2026-05-01"})
	mustWrite(t, store, WriteOptions{Type: "fact", Title: "other space should hide", Content: "not visible", Space: "maintain"})
	boardSID := "session-boardtest01"
	if _, err := store.db.Exec(`INSERT INTO session_boards (sid, payload, updated_at) VALUES (?, ?, ?)`,
		boardSID, `{"todos":[{"content":"board item one","status":"in_progress","note":"waiting"},{"content":"board item done","status":"completed"}]}`, "2026-05-31T22:00+08:00"); err != nil {
		t.Fatalf("insert board: %v", err)
	}
	// Link an entity to the core memory for the graph anchor line.
	if _, err := store.db.Exec(`INSERT INTO entities (name, kind, first_seen, last_seen, mention_count) VALUES ('lin', 'organ', ?, ?, 3)`, "2026-05-01T00:00+08:00", "2026-06-01T00:00+08:00"); err != nil {
		t.Fatalf("insert entity: %v", err)
	}
	var entityID int64
	if err := store.db.QueryRow("SELECT entity_id FROM entities WHERE name = 'lin'").Scan(&entityID); err != nil {
		t.Fatalf("entity id: %v", err)
	}
	if _, err := store.db.Exec("INSERT INTO memories_entities (memory_id, entity_id) VALUES (?, ?)", core.ID, entityID); err != nil {
		t.Fatalf("link entity: %v", err)
	}

	injection, err := store.BuildInjection(ctx, InjectOptions{Space: "hand", BoardSID: boardSID, MaxBytes: 4096})
	if err != nil {
		t.Fatalf("injection: %v", err)
	}
	text := injection.Text
	for _, want := range []string{
		"## Living memory (read-only injection)",
		"### Core (essential)",
		"core anchor of the line",
		"### Open todos",
		"open todo for memory",
		"### Recent (14d)",
		"recent fact about lin",
		"### Board (session boardtes",
		"board item one",
		"### Graph anchors",
		"lin",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("injection missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{"expired fact should hide", "other space should hide", "{{injection}}"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("injection contains %q:\n%s", unwanted, text)
		}
	}
	if !strings.Contains(text, "{\u200b{injection}\u200b}") {
		t.Fatalf("template braces were not neutralized:\n%s", text)
	}
	if injection.Bytes != len(text) || injection.Bytes > 4096 {
		t.Fatalf("injection bytes = %d (len %d), cap 4096", injection.Bytes, len(text))
	}
	// Section priority: core before todos before recent.
	coreAt := strings.Index(text, "### Core (essential)")
	todoAt := strings.Index(text, "### Open todos")
	recentAt := strings.Index(text, "### Recent (14d)")
	if !(coreAt >= 0 && todoAt > coreAt && recentAt > todoAt) {
		t.Fatalf("section order wrong: core=%d todo=%d recent=%d", coreAt, todoAt, recentAt)
	}
	_ = recent
	_ = todo

	// Hard cap: a tiny budget truncates instead of overflowing.
	tiny, err := store.BuildInjection(ctx, InjectOptions{Space: "hand", MaxBytes: 260})
	if err != nil {
		t.Fatalf("tiny injection: %v", err)
	}
	if len(tiny.Text) > 260 {
		t.Fatalf("tiny injection is %d bytes, cap 260:\n%s", len(tiny.Text), tiny.Text)
	}
	if !tiny.Truncated {
		t.Fatalf("tiny injection should report truncation: %q", tiny.Text)
	}
}

func TestReadOnlyStoreRefusesWritesAndKeepsFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "memory.sqlite3")
	writable, err := Open(Options{Path: path, ReadWrite: true, Now: fixtureNow})
	if err != nil {
		t.Fatalf("open writable: %v", err)
	}
	mustWrite(t, writable, WriteOptions{Type: "fact", Title: "read only target", Content: "content", Space: "hand"})
	if err := writable.Close(); err != nil {
		t.Fatalf("close writable: %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read db bytes: %v", err)
	}
	readOnly, err := Open(Options{Path: path, Now: fixtureNow})
	if err != nil {
		t.Fatalf("open read-only: %v", err)
	}
	defer readOnly.Close()
	if !readOnly.ReadOnly() {
		t.Fatalf("store is not read-only")
	}
	if _, err := readOnly.Write(context.Background(), WriteOptions{Type: "fact", Title: "should fail", Content: "no", Space: "hand"}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only write error = %v, want ErrReadOnly", err)
	}
	tool := NewTool(readOnly, true)
	if _, err := tool.Execute(context.Background(), "write", map[string]any{"type": "fact", "title": "no", "content": "no", "space": "hand"}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only tool write error = %v, want ErrReadOnly", err)
	}
	// Reads work and leave the file byte-identical.
	if _, err := readOnly.Search(context.Background(), SearchOptions{Query: "read only", Limit: 5}); err != nil {
		t.Fatalf("read-only search: %v", err)
	}
	if _, err := readOnly.BuildInjection(context.Background(), InjectOptions{MaxBytes: 512}); err != nil {
		t.Fatalf("read-only injection: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("re-read db bytes: %v", err)
	}
	if sha1.Sum(before) != sha1.Sum(after) {
		t.Fatalf("read-only session modified the database file")
	}
	// SQLite keeps WAL side files for a WAL-mode database: a read-only open of
	// the copy may create <db>-wal/<db>-shm next to it (never in the live home,
	// which lin refuses). Nothing may touch the database file itself.
	leftovers, err := filepath.Glob(filepath.Join(dir, "memory.sqlite3-*"))
	if err != nil {
		t.Fatalf("glob side files: %v", err)
	}
	for _, leftover := range leftovers {
		base := filepath.Base(leftover)
		if base != "memory.sqlite3-wal" && base != "memory.sqlite3-shm" && base != "memory.sqlite3-journal" {
			t.Fatalf("read-only open left an unexpected side file: %v", leftover)
		}
	}
}

func TestOpenRefusesLivePaths(t *testing.T) {
	liveHome := t.TempDir()
	t.Setenv("DSH_HOME", liveHome)
	liveDir := filepath.Join(liveHome, "dsh-living-memory")
	if err := os.MkdirAll(liveDir, 0o755); err != nil {
		t.Fatalf("mkdir live dir: %v", err)
	}
	livePath := filepath.Join(liveDir, "memory.sqlite3")
	if err := os.WriteFile(livePath, []byte("not a database"), 0o600); err != nil {
		t.Fatalf("write live file: %v", err)
	}
	if _, err := Open(Options{Path: livePath}); !errors.Is(err, ErrLivePath) {
		t.Fatalf("read-only live open error = %v, want ErrLivePath", err)
	}
	if _, err := Open(Options{Path: livePath, ReadWrite: true}); !errors.Is(err, ErrLivePath) {
		t.Fatalf("read-write live open error = %v, want ErrLivePath", err)
	}
	if got := fileExists(livePath); !got {
		t.Fatalf("refused open touched the live file?")
	}
}

func TestTokensApproximatePluginTokenizer(t *testing.T) {
	tokens := Tokens("lin 记忆库 M5 harness")
	want := map[string]bool{"lin": true, "记忆": true, "忆库": true, "m5": true, "harness": true}
	for token := range want {
		found := false
		for _, got := range tokens {
			if got == token {
				found = true
			}
		}
		if !found {
			t.Fatalf("tokens %v missing %q", tokens, token)
		}
	}
	if got := LegionBigram(""); got != "" {
		t.Fatalf("empty bigram = %q", got)
	}
	if got := Tokens("a"); len(got) != 0 {
		t.Fatalf("single-character token kept: %v", got)
	}
}

func TestStatsAndBoard(t *testing.T) {
	store := openFixture(t, "")
	ctx := context.Background()
	mustWrite(t, store, WriteOptions{Type: "fact", Title: "stats fact", Content: "content", Space: "hand"})
	mustWrite(t, store, WriteOptions{Type: "todo", Title: "stats todo", Content: "content", Space: "hand"})
	if _, err := store.db.Exec(`INSERT INTO session_boards (sid, payload, updated_at) VALUES ('session-statsboard', '{"todos":[]}', '2026-06-01T11:00+08:00')`); err != nil {
		t.Fatalf("insert board: %v", err)
	}
	counts, err := store.Stats(ctx)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if counts.Active != 2 || counts.OpenTodos != 1 || counts.Boards != 1 {
		t.Fatalf("stats = %+v", counts)
	}
	if counts.BySpace["hand"] != 2 {
		t.Fatalf("by space = %+v", counts.BySpace)
	}
	board, err := store.Board(ctx, "session-statsboard")
	if err != nil {
		t.Fatalf("board: %v", err)
	}
	if board.SID != "session-statsboard" || board.StaleDays != 0 {
		t.Fatalf("board = %+v", board)
	}
	if _, err := store.Board(ctx, "session-missing"); !errors.Is(err, ErrEntryNotFound) {
		t.Fatalf("missing board error = %v, want ErrEntryNotFound", err)
	}
}

func TestToolActionsAndWriteGate(t *testing.T) {
	store := openFixture(t, "")
	ctx := context.Background()
	mustWrite(t, store, WriteOptions{Type: "fact", Title: "tool searchable memory", Content: "the tool finds this", Space: "hand"})
	readTool := NewTool(store, false)
	result, err := readTool.Execute(ctx, "search", map[string]any{"query": "searchable", "limit": float64(3)})
	if err != nil {
		t.Fatalf("tool search: %v", err)
	}
	if result["count"].(int) == 0 {
		t.Fatalf("tool search found nothing: %+v", result)
	}
	if _, err := readTool.Execute(ctx, "stats", nil); err != nil {
		t.Fatalf("tool stats: %v", err)
	}
	if _, err := readTool.Execute(ctx, "get", map[string]any{"id": float64(1)}); err != nil {
		t.Fatalf("tool get: %v", err)
	}
	if _, err := readTool.Execute(ctx, "write", map[string]any{"type": "fact", "title": "t", "content": "c", "space": "hand"}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("disabled write error = %v, want ErrReadOnly", err)
	}
	if _, err := readTool.Execute(ctx, "nonsense", nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown action error = %v, want ErrInvalid", err)
	}
	writableTool := NewTool(store, true)
	written, err := writableTool.Execute(ctx, "write", map[string]any{
		"type": "fact", "title": "written through the tool", "content": "tool path works", "space": "hand",
	})
	if err != nil {
		t.Fatalf("tool write: %v", err)
	}
	if written["action"] != "write" {
		t.Fatalf("tool write result = %+v", written)
	}
	if entryCount(t, store) != 2 {
		t.Fatalf("tool write did not add a row")
	}
	if got := Actions(false); len(got) != 5 {
		t.Fatalf("read actions = %v", got)
	}
	if got := Actions(true); len(got) != 6 {
		t.Fatalf("write actions = %v", got)
	}
}

func TestDatabasePathWithSpaces(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dir with spaces")
	path := filepath.Join(dir, "mem db.sqlite3")
	store, err := Open(Options{Path: path, ReadWrite: true, Now: fixtureNow})
	if err != nil {
		t.Fatalf("open path with spaces: %v", err)
	}
	mustWrite(t, store, WriteOptions{Type: "fact", Title: "spaces path fact", Content: "content", Space: "hand"})
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	readOnly, err := Open(Options{Path: path, Now: fixtureNow})
	if err != nil {
		t.Fatalf("reopen path with spaces: %v", err)
	}
	defer readOnly.Close()
	if _, err := readOnly.List(context.Background(), ListOptions{Limit: 3}); err != nil {
		t.Fatalf("list: %v", err)
	}
}

func TestNeedAtLeastOneActiveRowForSearch(t *testing.T) {
	store := openFixture(t, "")
	result, err := store.Search(context.Background(), SearchOptions{Query: "nothing matches"})
	if err != nil {
		t.Fatalf("empty search: %v", err)
	}
	if len(result.Hits) != 0 {
		t.Fatalf("empty store returned hits: %+v", result.Hits)
	}
}

// debugStore exposes the *sql.DB to tests in this package.
func debugStore(store *Store) *sql.DB { return store.db }
