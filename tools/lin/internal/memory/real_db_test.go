package memory

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// liveMemoryDBCandidates lists the plugin store locations worth trying. Tests
// only ever read a copy: the live file itself must be refused by Open.
func liveMemoryDBCandidates() []string {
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
	return candidates
}

// findLiveMemoryDB returns the first existing live plugin database, or skips the
// test when this machine has none (the M5 copy tests are conditional on a real
// store being present, like the M0/M2 real-journal drills).
func findLiveMemoryDB(t *testing.T) string {
	t.Helper()
	for _, candidate := range liveMemoryDBCandidates() {
		if fileExists(candidate) {
			return candidate
		}
	}
	t.Skip("no live dsh-living-memory database on this machine; copy drill skipped")
	return ""
}

// copyDatabaseFiles copies the main file plus WAL/SHM side files into dir and
// returns the copied main file. The plugin keeps its database in WAL mode, so a
// read-only copy needs the side files SQLite would otherwise have to create.
func copyDatabaseFiles(t *testing.T, source, dir string) string {
	t.Helper()
	target := filepath.Join(dir, filepath.Base(source))
	for _, suffix := range []string{"", "-wal", "-shm"} {
		from := source + suffix
		contents, err := os.ReadFile(from)
		if err != nil {
			if suffix == "" {
				t.Fatalf("read %s: %v", from, err)
			}
			continue
		}
		if err := os.WriteFile(target+suffix, contents, 0o600); err != nil {
			t.Fatalf("copy %s: %v", from, err)
		}
	}
	return target
}

func fileSHA256(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("hash %s: %v", path, err)
	}
	return sha256.Sum256(contents)
}

// TestReadRealCopiedDatabase is the contract test the milestone asks for: a
// copy of the real line store is opened read-only, and every read path returns
// plugin-written rows without changing a byte of the copy.
func TestReadRealCopiedDatabase(t *testing.T) {
	live := findLiveMemoryDB(t)
	copyDir := t.TempDir()
	copied := copyDatabaseFiles(t, live, copyDir)
	before := fileSHA256(t, copied)

	store, err := Open(Options{Path: copied})
	if err != nil {
		t.Fatalf("open copied real store read-only: %v", err)
	}
	defer store.Close()
	if !store.ReadOnly() {
		t.Fatalf("copied real store opened writable")
	}
	caps := store.Caps()
	if !caps.FTS || !caps.Entities || !caps.Edges || !caps.Boards {
		t.Fatalf("real store capabilities look wrong: %+v", caps)
	}
	ctx := context.Background()
	counts, err := store.Stats(ctx)
	if err != nil {
		t.Fatalf("real store stats: %v", err)
	}
	if counts.Active == 0 || counts.FTSRows == 0 {
		t.Fatalf("copied real store looks empty: %+v", counts)
	}
	t.Logf("real copy: %d active / %d total FTS rows / %d entities / %d edges / %d spaces",
		counts.Active, counts.FTSRows, counts.Entities, counts.Edges, len(counts.BySpace))

	newest, err := store.List(ctx, ListOptions{Limit: 1})
	if err != nil {
		t.Fatalf("real store newest list: %v", err)
	}
	if len(newest) != 1 || newest[0].Title == "" || newest[0].TS == "" {
		t.Fatalf("real store newest row = %+v", newest)
	}
	newestEntry := newest[0]

	// Search with one token taken from a recent plugin-written title. The Go
	// tokenizer reproduces CJK bigrams and ASCII words (not Cyrillic), which is
	// the overlap the plugin's index guarantees. The live store's newest row can
	// be a Cyrillic-only title (observed 2026-12-14: the owner anchor row), so
	// walk recent rows until one yields a searchable token instead of assuming
	// the single newest title always does.
	recent, err := store.List(ctx, ListOptions{Limit: 50})
	if err != nil {
		t.Fatalf("real store recent list: %v", err)
	}
	query := ""
	searchTitle := ""
	for _, candidate := range recent {
		for _, token := range Tokens(candidate.Title) {
			if len([]rune(token)) >= 2 {
				query = token
				searchTitle = candidate.Title
				break
			}
		}
		if query != "" {
			break
		}
	}
	if query == "" {
		t.Fatalf("none of the newest %d titles produced a searchable token (newest %q)", len(recent), newestEntry.Title)
	}
	if searchTitle != newestEntry.Title {
		t.Logf("newest title %q has no CJK/ASCII token; searching with %q from %q", newestEntry.Title, query, searchTitle)
	}
	search, err := store.Search(ctx, SearchOptions{Query: query, Limit: 5})
	if err != nil {
		t.Fatalf("real store search %q: %v", query, err)
	}
	if len(search.Hits) == 0 {
		t.Fatalf("real store search %q found nothing (mode %s); newest title %q", query, search.Mode, newestEntry.Title)
	}
	if search.Hits[0].ID == 0 {
		t.Fatalf("real store search hit has no id: %+v", search.Hits[0])
	}
	t.Logf("search %q: %d hits, mode %s, first #%d %q", query, len(search.Hits), search.Mode, search.Hits[0].ID, search.Hits[0].Title)

	// Get by a real plugin-written id, with entities/edges if the store has them.
	get, err := store.Get(ctx, newestEntry.ID)
	if err != nil {
		t.Fatalf("real store get #%d: %v", newestEntry.ID, err)
	}
	if get.Entry.Title != newestEntry.Title {
		t.Fatalf("get title %q != list title %q", get.Entry.Title, newestEntry.Title)
	}
	t.Logf("get #%d: %d entities, %d edges", newestEntry.ID, len(get.Entities), len(get.Edges))

	// Timeline.
	timeline, err := store.List(ctx, ListOptions{Limit: 5})
	if err != nil || len(timeline) == 0 {
		t.Fatalf("real store timeline: %v entries=%d", err, len(timeline))
	}

	// Injection cap against real content.
	injection, err := store.BuildInjection(ctx, InjectOptions{MaxBytes: 1200})
	if err != nil {
		t.Fatalf("real store injection: %v", err)
	}
	if injection.Bytes == 0 || injection.Bytes > 1200 {
		t.Fatalf("real store injection bytes = %d (len %d), cap 1200", injection.Bytes, len(injection.Text))
	}
	t.Logf("injection: %d bytes, %d items, truncated=%v", injection.Bytes, injection.Items, injection.Truncated)

	// The copy must be byte-identical: a read-only session never migrates,
	// checkpoints or vacuum-writes the file it read.
	after := fileSHA256(t, copied)
	if before != after {
		t.Fatalf("read-only session changed the copied database file")
	}
	// Writes are refused on the copy.
	if _, err := store.Write(ctx, WriteOptions{Type: "fact", Title: "must not land", Content: "x", Space: "global"}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("write on copied real store = %v, want ErrReadOnly", err)
	}
}

// TestRefusesRealLivePath proves the safety fence on the actual live path: lin
// never opens the plugin's database, not even read-only.
func TestRefusesRealLivePath(t *testing.T) {
	live := findLiveMemoryDB(t)
	for _, readWrite := range []bool{false, true} {
		_, err := Open(Options{Path: live, ReadWrite: readWrite})
		if !errors.Is(err, ErrLivePath) {
			t.Fatalf("Open(%s, readWrite=%v) error = %v, want ErrLivePath", live, readWrite, err)
		}
	}
}

// TestCopiedSchemaMatchesRealStore compares the schema lin creates for a fresh
// writable store with the schema of the real plugin store: a plugin can open a
// lin-created database only if the tables, triggers, indexes and columns agree.
func TestCopiedSchemaMatchesRealStore(t *testing.T) {
	live := findLiveMemoryDB(t)
	copyDir := t.TempDir()
	copied := copyDatabaseFiles(t, live, copyDir)
	realStore, err := Open(Options{Path: copied})
	if err != nil {
		t.Fatalf("open real copy: %v", err)
	}
	defer realStore.Close()

	freshDir := t.TempDir()
	fresh, err := Open(Options{Path: filepath.Join(freshDir, "fresh.sqlite3"), ReadWrite: true, Now: fixtureNow})
	if err != nil {
		t.Fatalf("open fresh store: %v", err)
	}
	defer fresh.Close()

	realTables := schemaNames(t, realStore, "table")
	freshTables := schemaNames(t, fresh, "table")
	for table := range realTables {
		if !freshTables[table] {
			t.Errorf("lin-created schema is missing table %q (real store has it)", table)
		}
	}
	for _, table := range []string{"memories", "memories_fts", "memories_edges", "memories_entities", "entities", "session_boards", "organ_meta", "conflicts", "memories_cooccur", "memory_communities", "life_renew", "tool_usage", "episodic_anchor"} {
		if !freshTables[table] {
			t.Errorf("lin-created schema is missing required table %q", table)
		}
	}
	realTriggers := schemaNames(t, realStore, "trigger")
	freshTriggers := schemaNames(t, fresh, "trigger")
	for trigger := range realTriggers {
		if !freshTriggers[trigger] {
			t.Errorf("lin-created schema is missing trigger %q", trigger)
		}
	}
	realIndexes := schemaNames(t, realStore, "index")
	freshIndexes := schemaNames(t, fresh, "index")
	for index := range realIndexes {
		if !freshIndexes[index] {
			t.Errorf("lin-created schema is missing index %q", index)
		}
	}
	// memories column parity: the plugin's INSERT/ALTER paths assume these names.
	realColumns, err := tableColumns(context.Background(), realStore.db, "memories")
	if err != nil {
		t.Fatalf("real columns: %v", err)
	}
	for _, column := range realColumns {
		if !fresh.caps.has("columns", column) {
			t.Errorf("lin-created memories is missing column %q", column)
		}
	}
}

// schemaNames returns the sqlite_master names of one object type.
func schemaNames(t *testing.T, store *Store, kind string) map[string]bool {
	t.Helper()
	rows, err := store.db.Query("SELECT name FROM sqlite_master WHERE type = ?", kind)
	if err != nil {
		t.Fatalf("read sqlite_master %s: %v", kind, err)
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}
		names[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("sqlite_master rows: %v", err)
	}
	return names
}
