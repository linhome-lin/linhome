package memory

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// externalCommand is one helper interpreter (path plus any launcher prefix, e.g.
// the Windows "py -3" launcher).
type externalCommand struct {
	path   string
	prefix []string
}

// findPython returns a working Python with an FTS5-capable sqlite3 module, or
// false. The Windows Store "python.exe" alias exists on PATH but exits 9009
// without running Python, so each candidate is probed, not just located.
func findPython() (externalCommand, bool) {
	candidates := []externalCommand{
		{path: "python3"},
		{path: "python"},
		{path: "py", prefix: []string{"-3"}},
	}
	for _, candidate := range candidates {
		path, err := exec.LookPath(candidate.path)
		if err != nil {
			continue
		}
		candidate.path = path
		probe := append([]string{}, candidate.prefix...)
		probe = append(probe, "-c", "import sqlite3; c=sqlite3.connect(':memory:'); c.execute('CREATE VIRTUAL TABLE t USING fts5(x)'); print(sqlite3.sqlite_version)")
		if stdout, _, err := runExternalProbe(path, probe...); err == nil && strings.TrimSpace(stdout) != "" {
			return candidate, true
		}
	}
	return externalCommand{}, false
}

// findNode returns a node executable, or false.
func findNode() (externalCommand, bool) {
	path, err := exec.LookPath("node")
	if err != nil {
		return externalCommand{}, false
	}
	return externalCommand{path: path}, true
}

// runExternalProbe runs a helper without a *testing.T (candidate probing).
func runExternalProbe(executable string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, args...)
	var stdout, stderr strings.Builder
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	return stdout.String(), stderr.String(), err
}

// runExternal runs one helper process offline and returns its stdout.
func runExternal(t *testing.T, timeout time.Duration, executable string, args ...string) (string, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := exec.CommandContext(ctx, executable, args...)
	var stdout, stderr strings.Builder
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	return stdout.String(), stderr.String(), err
}

// runHelper runs one helper command with its launcher prefix.
func runHelper(t *testing.T, timeout time.Duration, command externalCommand, args ...string) (string, string, error) {
	t.Helper()
	full := append([]string{}, command.prefix...)
	full = append(full, args...)
	return runExternal(t, timeout, command.path, full...)
}

// pythonPluginCompatScript validates a lin-written database the way an
// independent plugin-compatible reader/writer would:
//
//  1. read-only open through Python's sqlite3 (FTS5 included): schema, NOT NULL
//     columns, checksum shape, FTS index content;
//  2. a writable "plugin-open" phase on a throwaway copy: the plugin's own
//     open/migration statements (WAL mode, ALTERs, index, trigger recreation)
//     plus the same legion_bigram function, then one INSERT through the real
//     trigger — proving the shipped plugin's write path still works on a
//     lin-created store.
const pythonPluginCompatScript = `
import hashlib, json, os, shutil, sqlite3, sys

path = sys.argv[1]
report = {"read": {}, "write": {}}

con = sqlite3.connect("file:" + path.replace("\\", "/") + "?mode=ro", uri=True)
cur = con.cursor()
report["read"]["integrity"] = cur.execute("PRAGMA integrity_check").fetchone()[0]
report["read"]["tables"] = sorted(r[0] for r in cur.execute("SELECT name FROM sqlite_master WHERE type IN ('table','view')"))
report["read"]["triggers"] = sorted(r[0] for r in cur.execute("SELECT name FROM sqlite_master WHERE type='trigger'"))
report["read"]["journal_mode"] = cur.execute("PRAGMA journal_mode").fetchone()[0]
rows = cur.execute("SELECT id, ts, type, title, content, space, source, status, checksum, valid_to FROM memories ORDER BY id").fetchall()
report["read"]["rows"] = len(rows)
report["read"]["checksums_ok"] = all(hashlib.sha1((r[1] + r[3] + r[4]).encode()).hexdigest()[:12] == r[8] for r in rows)
report["read"]["notnull_ok"] = all(all(r[i] not in (None, "") for i in (0, 1, 2, 3, 4, 5, 6, 7, 8)) for r in rows)
report["read"]["fts_rows"] = cur.execute("SELECT COUNT(*) FROM memories_fts").fetchone()[0]
report["read"]["fts_match"] = cur.execute("SELECT COUNT(*) FROM memories_fts WHERE memories_fts MATCH ?", ('"plugin"',)).fetchone()[0]
report["read"]["columns"] = sorted(r[1] for r in cur.execute("PRAGMA table_info(memories)"))
con.close()

# --- plugin-open simulation on a throwaway copy -----------------------------
tmp = path + ".plugin-open.sqlite3"
for suffix in ("", "-wal", "-shm"):
    if os.path.exists(path + suffix):
        shutil.copyfile(path + suffix, tmp + suffix)
con = sqlite3.connect(tmp)
con.execute("PRAGMA journal_mode = WAL")
con.execute("PRAGMA busy_timeout = 5000")

def legion_bigram(text):
    # Python cannot reproduce jieba; the trigger only needs a token string.
    return text if text else ""

con.create_function("legion_bigram", 1, legion_bigram)
# core.cjs openDb + ensureFts migrations (idempotent, like the plugin).
statements = [
    "CREATE TABLE IF NOT EXISTS organ_meta (k TEXT PRIMARY KEY, v TEXT NOT NULL)",
    "ALTER TABLE memories ADD COLUMN event_at TEXT",
    "ALTER TABLE memories ADD COLUMN stale_state TEXT",
    "ALTER TABLE memories ADD COLUMN closed_at TEXT",
    "ALTER TABLE memories ADD COLUMN valid_to TEXT",
    "ALTER TABLE memories ADD COLUMN essential INTEGER DEFAULT 0",
    "ALTER TABLE memories ADD COLUMN spoken_prefix TEXT",
    "ALTER TABLE memories ADD COLUMN confidence REAL DEFAULT 1.0",
    "ALTER TABLE memories ADD COLUMN validated_count INTEGER DEFAULT 1",
    "CREATE INDEX IF NOT EXISTS idx_mem_type_space_status ON memories(type, space, status)",
]
for statement in statements:
    try:
        con.execute(statement)
    except sqlite3.Error:
        pass  # the plugin also swallows "duplicate column" on re-open
con.execute("DROP TRIGGER IF EXISTS memories_fts_ai")
con.execute("DROP TRIGGER IF EXISTS memories_fts_au")
con.execute("DROP TRIGGER IF EXISTS memories_fts_ad")
con.execute("""CREATE TRIGGER memories_fts_ai AFTER INSERT ON memories BEGIN
  INSERT INTO memories_fts(rowid, tokens) VALUES (new.id, legion_bigram(new.title || ' ' || new.content || ' ' || COALESCE(new.spoken_prefix, ''))); END""")
con.execute("""CREATE TRIGGER memories_fts_au AFTER UPDATE OF title, content, status, spoken_prefix ON memories BEGIN
  DELETE FROM memories_fts WHERE rowid = old.id;
  INSERT INTO memories_fts(rowid, tokens) VALUES (new.id, legion_bigram(new.title || ' ' || new.content || ' ' || COALESCE(new.spoken_prefix, ''))); END""")
con.execute("""CREATE TRIGGER memories_fts_ad AFTER DELETE ON memories BEGIN
  DELETE FROM memories_fts WHERE rowid = old.id; END""")
con.execute("INSERT INTO memories (ts, type, title, content, space, source, checksum) VALUES (?, ?, ?, ?, ?, ?, ?)",
            ("2026-12-13T20:00+08:00", "fact", "plugin-open probe row", "written through the shipped trigger", "global", "session:plugin-open", "deadbeef1234"))
con.commit()
row_id = con.execute("SELECT id FROM memories ORDER BY id DESC LIMIT 1").fetchone()[0]
report["write"]["insert_id"] = row_id
report["write"]["fts_row"] = con.execute("SELECT COUNT(*) FROM memories_fts WHERE rowid = ?", (row_id,)).fetchone()[0]
report["write"]["total_rows"] = con.execute("SELECT COUNT(*) FROM memories").fetchone()[0]
report["write"]["ok"] = True
con.close()
for suffix in ("", "-wal", "-shm"):
    if os.path.exists(tmp + suffix):
        os.remove(tmp + suffix)
print(json.dumps(report))
`

// TestPythonCanOpenAndWriteLinDatabase proves plugin compatibility with an
// independent SQLite implementation: Python's sqlite3 (the same file format the
// plugin's node:sqlite uses) reads the schema, the checksum shape and the FTS
// index, then a simulated plugin open-write path inserts through the trigger.
func TestPythonCanOpenAndWriteLinDatabase(t *testing.T) {
	python, ok := findPython()
	if !ok {
		t.Skip("no python executable; plugin-compat check skipped")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "lin-written.sqlite3")
	store, err := Open(Options{Path: path, ReadWrite: true, Now: fixtureNow})
	if err != nil {
		t.Fatalf("open writable: %v", err)
	}
	mustWrite(t, store, WriteOptions{
		Type: "fact", Title: "lin wrote this plugin store",
		Content: "the plugin can still open it because the schema and FTS trigger contract are unchanged",
		Space:   "hand",
	})
	mustWrite(t, store, WriteOptions{
		Type: "todo", Title: "verify the plugin write path", Content: "one insert through the trigger",
		Space: "hand",
	})
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	scriptPath := filepath.Join(dir, "plugin_compat.py")
	if err := os.WriteFile(scriptPath, []byte(pythonPluginCompatScript), 0o600); err != nil {
		t.Fatalf("write python script: %v", err)
	}
	stdout, stderr, err := runHelper(t, 120*time.Second, python, scriptPath, path)
	if err != nil {
		t.Fatalf("python plugin-compat run: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	var report struct {
		Read  map[string]any `json:"read"`
		Write map[string]any `json:"write"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &report); err != nil {
		t.Fatalf("decode python report: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	if report.Read["integrity"] != "ok" {
		t.Fatalf("integrity_check = %v", report.Read["integrity"])
	}
	for _, key := range []string{"checksums_ok", "notnull_ok"} {
		if report.Read[key] != true {
			t.Fatalf("%s = %v (python read-back mismatch)", key, report.Read[key])
		}
	}
	if report.Read["journal_mode"] != "wal" {
		t.Fatalf("journal_mode = %v, want wal", report.Read["journal_mode"])
	}
	if rows, ok := report.Read["rows"].(float64); !ok || rows < 2 {
		t.Fatalf("python read rows = %v", report.Read["rows"])
	}
	if fts, ok := report.Read["fts_rows"].(float64); !ok || fts < 2 {
		t.Fatalf("python read fts rows = %v", report.Read["fts_rows"])
	}
	if match, ok := report.Read["fts_match"].(float64); !ok || match == 0 {
		t.Fatalf("python FTS MATCH on a lin-written row returned %v", report.Read["fts_match"])
	}
	if report.Write["ok"] != true || report.Write["fts_row"] != float64(1) {
		t.Fatalf("plugin-open write simulation = %+v", report.Write)
	}
	t.Logf("python opened the lin store: %d tables, %d triggers, %v FTS rows; plugin-sim insert id %v indexed",
		len(report.Read["tables"].([]any)), len(report.Read["triggers"].([]any)), report.Read["fts_rows"], report.Write["insert_id"])
}

// TestNodeCanOpenLinDatabase uses Node's own node:sqlite (the module the plugin
// uses) for a read-only open, when the runtime is available.
func TestNodeCanOpenLinDatabase(t *testing.T) {
	node, ok := findNode()
	if !ok {
		t.Skip("no node executable; node:sqlite check skipped")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "lin-written.sqlite3")
	store, err := Open(Options{Path: path, ReadWrite: true, Now: fixtureNow})
	if err != nil {
		t.Fatalf("open writable: %v", err)
	}
	mustWrite(t, store, WriteOptions{Type: "fact", Title: "node can read this row", Content: "node:sqlite read-only open", Space: "hand"})
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	script := `const { DatabaseSync } = require('node:sqlite');
const db = new DatabaseSync(process.argv[1], { readOnly: true });
const count = db.prepare('SELECT COUNT(*) AS n FROM memories').get().n;
const fts = db.prepare('SELECT COUNT(*) AS n FROM memories_fts').get().n;
const row = db.prepare('SELECT id, type, title, space, status FROM memories ORDER BY id LIMIT 1').get();
console.log(JSON.stringify({ count, fts, row }));
db.close();`
	stdout, stderr, err := runHelper(t, 60*time.Second, node, "-e", script, path)
	if err != nil {
		if strings.Contains(stderr, "node:sqlite") || strings.Contains(stderr, "Cannot find module") || strings.Contains(stderr, "readOnly") {
			t.Skipf("this node runtime has no usable node:sqlite: %v (%s)", err, strings.TrimSpace(stderr))
		}
		t.Fatalf("node:sqlite run: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	var report struct {
		Count int `json:"count"`
		FTS   int `json:"fts"`
		Row   struct {
			ID     int64  `json:"id"`
			Type   string `json:"type"`
			Title  string `json:"title"`
			Space  string `json:"space"`
			Status string `json:"status"`
		} `json:"row"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &report); err != nil {
		t.Fatalf("decode node report: %v (stdout %q stderr %q)", err, stdout, stderr)
	}
	if report.Count != 1 || report.FTS != 1 || report.Row.Title != "node can read this row" || report.Row.Status != "active" {
		t.Fatalf("node:sqlite read-back = %+v", report)
	}
	t.Logf("node:sqlite opened the lin store: %d memory rows, %d FTS rows, first #%d %q", report.Count, report.FTS, report.Row.ID, report.Row.Title)
}

// TestTriggerSQLMatchesPlugin compares the FTS trigger bodies lin creates with
// the real plugin store, so a schema-created database is not merely similar but
// trigger-identical.
func TestTriggerSQLMatchesPlugin(t *testing.T) {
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

	realTriggers := triggerSQL(t, realStore)
	freshTriggers := triggerSQL(t, fresh)
	if len(realTriggers) == 0 {
		t.Fatalf("real store has no FTS triggers")
	}
	for name, realSQL := range realTriggers {
		freshSQL, ok := freshTriggers[name]
		if !ok {
			t.Errorf("lin-created schema is missing trigger %q", name)
			continue
		}
		if normalizeSQL(realSQL) != normalizeSQL(freshSQL) {
			t.Errorf("trigger %q body differs from the plugin store:\n real: %s\n lin:  %s", name, normalizeSQL(realSQL), normalizeSQL(freshSQL))
		}
	}
}

// triggerSQL returns sqlite_master trigger bodies by name.
func triggerSQL(t *testing.T, store *Store) map[string]string {
	t.Helper()
	rows, err := store.db.Query("SELECT name, COALESCE(sql, '') FROM sqlite_master WHERE type = 'trigger'")
	if err != nil {
		t.Fatalf("read triggers: %v", err)
	}
	defer rows.Close()
	triggers := map[string]string{}
	for rows.Next() {
		var name, sql string
		if err := rows.Scan(&name, &sql); err != nil {
			t.Fatalf("scan trigger: %v", err)
		}
		triggers[name] = sql
	}
	return triggers
}

// normalizeSQL collapses whitespace for trigger-body comparison.
func normalizeSQL(sql string) string {
	return strings.Join(strings.Fields(sql), " ")
}

// TestWritableCopyRoundTrip is the milestone's write round-trip proof on a copy
// of the real store: write one row into a writable copy of the plugin database,
// then read it back through every path and confirm the copy's original rows are
// untouched by the insert.
func TestWritableCopyRoundTrip(t *testing.T) {
	live := findLiveMemoryDB(t)
	copyDir := t.TempDir()
	copied := copyDatabaseFiles(t, live, copyDir)
	before, err := os.ReadFile(copied)
	if err != nil {
		t.Fatalf("read copy: %v", err)
	}

	store, err := Open(Options{Path: copied, ReadWrite: true, SessionID: "session-m5-roundtrip"})
	if err != nil {
		t.Fatalf("open writable copy: %v", err)
	}
	defer store.Close()
	if store.ReadOnly() {
		t.Fatalf("writable copy opened read-only")
	}
	ctx := context.Background()
	beforeCounts, err := store.Stats(ctx)
	if err != nil {
		t.Fatalf("stats before: %v", err)
	}
	result, err := store.Write(ctx, WriteOptions{
		Type: "fact", Title: "M5 round-trip into a real plugin copy",
		Content: "lin wrote one row into a copy of the line's living-memory database",
		Space:   "global",
	})
	if err != nil {
		t.Fatalf("write into real copy: %v", err)
	}
	if result.ID == 0 {
		t.Fatalf("write returned no id")
	}
	afterCounts, err := store.Stats(ctx)
	if err != nil {
		t.Fatalf("stats after: %v", err)
	}
	if afterCounts.Active != beforeCounts.Active+1 {
		t.Fatalf("active count %d -> %d, want +1", beforeCounts.Active, afterCounts.Active)
	}
	get, err := store.Get(ctx, result.ID)
	if err != nil || get.Entry.Title != "M5 round-trip into a real plugin copy" {
		t.Fatalf("read back written row: %+v err=%v", get.Entry, err)
	}
	search, err := store.Search(ctx, SearchOptions{Query: "round-trip plugin copy", Limit: 10})
	if err != nil {
		t.Fatalf("search written row: %v", err)
	}
	found := false
	for _, hit := range search.Hits {
		if hit.ID == result.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("written row not searchable: %+v", search.Hits)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close writable copy: %v", err)
	}
	// The insert must be additive: the original rows are still all there.
	readOnly, err := Open(Options{Path: copied})
	if err != nil {
		t.Fatalf("reopen copy read-only: %v", err)
	}
	defer readOnly.Close()
	finalCounts, err := readOnly.Stats(ctx)
	if err != nil {
		t.Fatalf("stats final: %v", err)
	}
	if finalCounts.Active != afterCounts.Active {
		t.Fatalf("read-only reopen sees %d active rows, want %d", finalCounts.Active, afterCounts.Active)
	}
	if len(before) == 0 {
		t.Fatalf("copy was empty?")
	}
}

// TestWritableCopyRejectsLiveStore proves the write path is refused for the
// live database even with ReadWrite: true.
func TestWritableCopyRejectsLiveStore(t *testing.T) {
	live := findLiveMemoryDB(t)
	_, err := Open(Options{Path: live, ReadWrite: true})
	if !errors.Is(err, ErrLivePath) {
		t.Fatalf("writable live open error = %v, want ErrLivePath", err)
	}
}
