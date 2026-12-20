package portable

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
	_ "modernc.org/sqlite"
)

// memoryDigestTables are the living-memory data tables covered by the logical
// continuity digest. FTS shadow tables are derived from memories and the
// vector index is a cache, so they are counted but not digested.
var memoryDigestTables = []struct {
	name  string
	order string
}{
	{name: "memories", order: "id"},
	{name: "entities", order: "entity_id"},
	{name: "memories_edges", order: "id"},
	{name: "memories_entities", order: "memory_id, entity_id"},
	{name: "memories_cooccur", order: "id_a, id_b"},
	{name: "session_boards", order: "sid"},
	{name: "conflicts", order: "conflict_id"},
	{name: "memory_communities", order: "mem_id"},
	{name: "life_renew", order: "id"},
	{name: "episodic_anchor", order: "mem_id"},
	{name: "organ_meta", order: "k"},
}

// memorySnapshot is one consistent living-memory snapshot plus its summary.
type memorySnapshot struct {
	Data    []byte
	Summary *MemorySummary
}

// snapshotMemoryStore copies the living-memory store's raw main + -wal + -shm
// bytes to a temp directory outside every fence, opens the copy (never the
// source), runs VACUUM INTO to produce one consistent single-file SQLite
// database, then verifies and summarises the snapshot. A writer mid-copy fails
// the integrity check rather than shipping a torn database.
func snapshotMemoryStore(sourcePath, sourceKind string, now func() time.Time) (*memorySnapshot, error) {
	info, err := os.Lstat(sourcePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Dataf("portable: memory database %s does not exist", sourcePath)
		}
		return nil, fmt.Errorf("portable: stat memory database %s: %w", sourcePath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, journal.Refusalf("portable: refusing symlinked memory database %s", sourcePath)
	}
	if !info.Mode().IsRegular() {
		return nil, journal.Dataf("portable: memory database %s is not a regular file", sourcePath)
	}
	tempDir, err := os.MkdirTemp("", "lin-m25-memory-*")
	if err != nil {
		return nil, fmt.Errorf("portable: create memory snapshot temp dir: %w", err)
	}
	defer os.RemoveAll(tempDir)
	if fence := fenceOverlap(tempDir, liveHomes()); fence != "" {
		return nil, journal.Refusalf("portable: temporary memory snapshot dir %s overlaps live home %s", tempDir, fence)
	}
	if fence := fenceOverlap(tempDir, neverFences()); fence != "" {
		return nil, journal.Refusalf("portable: temporary memory snapshot dir %s overlaps protected path %s", tempDir, fence)
	}
	copyBase := filepath.Join(tempDir, "memory.sqlite3")
	sourceFiles := make([]MemorySourceFile, 0, 3)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		name := "memory.sqlite3" + suffix
		data, readErr := os.ReadFile(sourcePath + suffix)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				sourceFiles = append(sourceFiles, MemorySourceFile{Name: name, Present: false})
				continue
			}
			return nil, fmt.Errorf("portable: read memory store %s: %w", sourcePath+suffix, readErr)
		}
		sourceFiles = append(sourceFiles, MemorySourceFile{Name: name, Present: true, Bytes: int64(len(data))})
		if writeErr := os.WriteFile(copyBase+suffix, data, 0o600); writeErr != nil {
			return nil, fmt.Errorf("portable: stage memory store copy %s: %w", copyBase+suffix, writeErr)
		}
	}
	if !sourceFiles[0].Present {
		return nil, journal.Dataf("portable: memory database %s does not exist", sourcePath)
	}

	copyDSN := "file:" + escapeSQLiteDSNPath(copyBase) + "?_pragma=busy_timeout(5000)"
	copyDB, err := sql.Open("sqlite", copyDSN)
	if err != nil {
		return nil, fmt.Errorf("portable: open memory copy: %w", err)
	}
	copyDB.SetMaxOpenConns(1)
	integrity, err := sqliteIntegrityCheck(copyDB)
	if err != nil {
		copyDB.Close()
		return nil, journal.Dataf("portable: memory database %s: integrity check failed: %v", sourcePath, err)
	}
	if integrity != "ok" {
		copyDB.Close()
		return nil, journal.Dataf("portable: memory database %s: integrity_check returned %q; stop the writer and retry", sourcePath, integrity)
	}
	snapshotPath := filepath.Join(tempDir, "snapshot.sqlite3")
	vacuumSQL := "VACUUM INTO '" + strings.ReplaceAll(filepath.ToSlash(snapshotPath), "'", "''") + "'"
	if _, err := copyDB.Exec(vacuumSQL); err != nil {
		copyDB.Close()
		return nil, journal.Dataf("portable: memory database %s: consistent copy (VACUUM INTO) failed: %v", sourcePath, err)
	}
	copyDB.Close()

	snapshotDB, err := openSQLiteReadOnly(snapshotPath)
	if err != nil {
		return nil, err
	}
	defer snapshotDB.Close()
	if integrity, err := sqliteIntegrityCheck(snapshotDB); err != nil || integrity != "ok" {
		return nil, journal.Dataf("portable: memory snapshot integrity check failed (%q, %v)", integrity, err)
	}
	stats, err := inspectMemoryDatabase(snapshotDB, sourcePath)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(snapshotPath)
	if err != nil {
		return nil, fmt.Errorf("portable: read memory snapshot: %w", err)
	}
	_ = now
	summary := &MemorySummary{
		Included:      true,
		Path:          "memory.sqlite3",
		Source:        sourceKind,
		Mode:          "sqlite-vacuum-into",
		Bytes:         int64(len(data)),
		Sha256:        sha256Hex(data),
		Integrity:     "ok",
		Entries:       stats.Entries,
		Active:        stats.Active,
		Aged:          stats.Aged,
		Merged:        stats.Merged,
		Done:          stats.Done,
		Deleted:       stats.Deleted,
		OpenTodos:     stats.OpenTodos,
		Essential:     stats.Essential,
		FTSRows:       stats.FTSRows,
		Entities:      stats.Entities,
		Edges:         stats.Edges,
		Boards:        stats.Boards,
		NewestTS:      stats.NewestTS,
		OldestTS:      stats.OldestTS,
		LogicalDigest: stats.LogicalDigest,
		SourceFiles:   sourceFiles,
	}
	return &memorySnapshot{Data: data, Summary: summary}, nil
}

// inspectMemoryBytes summarises one single-file snapshot (what a bundle or an
// imported target carries) without modifying it: the bytes are copied to a temp
// directory outside every fence and opened read-only there. It never runs
// VACUUM, so the snapshot SHA-256 stays the hash of the shipped file.
func inspectMemoryBytes(data []byte) (*MemorySummary, error) {
	if len(data) == 0 {
		return nil, journal.Dataf("portable: memory snapshot is empty")
	}
	tempDir, err := os.MkdirTemp("", "lin-m25-memory-inspect-*")
	if err != nil {
		return nil, fmt.Errorf("portable: create memory inspect temp dir: %w", err)
	}
	defer os.RemoveAll(tempDir)
	if fence := fenceOverlap(tempDir, liveHomes()); fence != "" {
		return nil, journal.Refusalf("portable: temporary memory inspect dir %s overlaps live home %s", tempDir, fence)
	}
	if fence := fenceOverlap(tempDir, neverFences()); fence != "" {
		return nil, journal.Refusalf("portable: temporary memory inspect dir %s overlaps protected path %s", tempDir, fence)
	}
	snapshotPath := filepath.Join(tempDir, "memory.sqlite3")
	if err := os.WriteFile(snapshotPath, data, 0o600); err != nil {
		return nil, fmt.Errorf("portable: stage memory inspect copy: %w", err)
	}
	db, err := openSQLiteReadOnly(snapshotPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if integrity, err := sqliteIntegrityCheck(db); err != nil || integrity != "ok" {
		return nil, journal.Dataf("portable: memory snapshot integrity check failed (%q, %v)", integrity, err)
	}
	stats, err := inspectMemoryDatabase(db, snapshotPath)
	if err != nil {
		return nil, err
	}
	return &MemorySummary{
		Included:      true,
		Path:          "memory.sqlite3",
		Mode:          "read-only-inspect",
		Bytes:         int64(len(data)),
		Sha256:        sha256Hex(data),
		Integrity:     "ok",
		Entries:       stats.Entries,
		Active:        stats.Active,
		Aged:          stats.Aged,
		Merged:        stats.Merged,
		Done:          stats.Done,
		Deleted:       stats.Deleted,
		OpenTodos:     stats.OpenTodos,
		Essential:     stats.Essential,
		FTSRows:       stats.FTSRows,
		Entities:      stats.Entities,
		Edges:         stats.Edges,
		Boards:        stats.Boards,
		NewestTS:      stats.NewestTS,
		OldestTS:      stats.OldestTS,
		LogicalDigest: stats.LogicalDigest,
	}, nil
}

type memoryStats struct {
	Entries       int
	Active        int
	Aged          int
	Merged        int
	Done          int
	Deleted       int
	OpenTodos     int
	Essential     int
	FTSRows       int
	Entities      int
	Edges         int
	Boards        int
	NewestTS      string
	OldestTS      string
	LogicalDigest string
}

// inspectMemoryDatabase validates that db is a living-memory store and returns
// counts plus the logical content digest.
func inspectMemoryDatabase(db *sql.DB, source string) (*memoryStats, error) {
	exists, err := sqliteTableExists(db, "memories")
	if err != nil {
		return nil, journal.Dataf("portable: inspect memory database %s: %v", source, err)
	}
	if !exists {
		return nil, journal.Dataf("portable: memory database %s is not a living-memory store (no memories table)", source)
	}
	stats := &memoryStats{}
	rows, err := db.Query("SELECT status, COUNT(*) FROM memories GROUP BY status")
	if err != nil {
		return nil, journal.Dataf("portable: count memory rows: %v", err)
	}
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			rows.Close()
			return nil, journal.Dataf("portable: scan memory status count: %v", err)
		}
		stats.Entries += count
		switch status {
		case "active":
			stats.Active = count
		case "aged":
			stats.Aged = count
		case "merged":
			stats.Merged = count
		case "done":
			stats.Done = count
		case "deleted":
			stats.Deleted = count
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, journal.Dataf("portable: iterate memory status counts: %v", err)
	}
	rows.Close()
	if stats.Entries == 0 {
		// A store with zero rows still needs a defined count; the group query
		// returns no rows.
		stats.Entries = 0
	}
	_ = db.QueryRow("SELECT COUNT(*) FROM memories WHERE status = 'active' AND type = 'todo'").Scan(&stats.OpenTodos)
	if hasColumn, _ := sqliteColumnExists(db, "memories", "essential"); hasColumn {
		_ = db.QueryRow("SELECT COUNT(*) FROM memories WHERE status = 'active' AND essential = 1").Scan(&stats.Essential)
	}
	_ = db.QueryRow("SELECT COALESCE(MAX(ts), ''), COALESCE(MIN(ts), '') FROM memories").Scan(&stats.NewestTS, &stats.OldestTS)
	if exists, _ := sqliteTableExists(db, "memories_fts"); exists {
		_ = db.QueryRow("SELECT COUNT(*) FROM memories_fts").Scan(&stats.FTSRows)
	}
	if exists, _ := sqliteTableExists(db, "entities"); exists {
		_ = db.QueryRow("SELECT COUNT(*) FROM entities").Scan(&stats.Entities)
	}
	if exists, _ := sqliteTableExists(db, "memories_edges"); exists {
		if hasColumn, _ := sqliteColumnExists(db, "memories_edges", "invalid_at"); hasColumn {
			_ = db.QueryRow("SELECT COUNT(*) FROM memories_edges WHERE invalid_at IS NULL").Scan(&stats.Edges)
		} else {
			_ = db.QueryRow("SELECT COUNT(*) FROM memories_edges").Scan(&stats.Edges)
		}
	}
	if exists, _ := sqliteTableExists(db, "session_boards"); exists {
		_ = db.QueryRow("SELECT COUNT(*) FROM session_boards").Scan(&stats.Boards)
	}
	digest, err := memoryLogicalDigest(db)
	if err != nil {
		return nil, err
	}
	stats.LogicalDigest = digest
	return stats, nil
}

// memoryLogicalDigest hashes the living-memory data tables' schema column
// names and canonical row values in a stable order. It is independent of
// SQLite page layout, WAL state and VACUUM history, so continuity compares
// memory content rather than file bytes.
func memoryLogicalDigest(db *sql.DB) (string, error) {
	hasher := sha256.New()
	for _, table := range memoryDigestTables {
		exists, err := sqliteTableExists(db, table.name)
		if err != nil {
			return "", journal.Dataf("portable: inspect table %s: %v", table.name, err)
		}
		fmt.Fprintf(hasher, "table:%s:%t\n", table.name, exists)
		if !exists {
			continue
		}
		rows, err := db.Query("SELECT * FROM " + table.name + " ORDER BY " + table.order)
		if err != nil {
			return "", journal.Dataf("portable: digest table %s: %v", table.name, err)
		}
		columns, err := rows.Columns()
		if err != nil {
			rows.Close()
			return "", journal.Dataf("portable: digest table %s columns: %v", table.name, err)
		}
		fmt.Fprintf(hasher, "cols:%s\n", strings.Join(columns, ","))
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for index := range values {
			pointers[index] = &values[index]
		}
		rowCount := 0
		for rows.Next() {
			if err := rows.Scan(pointers...); err != nil {
				rows.Close()
				return "", journal.Dataf("portable: digest table %s row: %v", table.name, err)
			}
			parts := make([]string, len(values))
			for index, value := range values {
				parts[index] = encodeSQLValue(value)
			}
			hasher.Write([]byte(strings.Join(parts, "\x1f")))
			hasher.Write([]byte{'\x1e'})
			rowCount++
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return "", journal.Dataf("portable: digest table %s rows: %v", table.name, err)
		}
		rows.Close()
		fmt.Fprintf(hasher, "rows:%d\n", rowCount)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func encodeSQLValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "n"
	case int64:
		return "i:" + strconv.FormatInt(typed, 10)
	case int:
		return "i:" + strconv.Itoa(typed)
	case float64:
		return "f:" + strconv.FormatFloat(typed, 'g', -1, 64)
	case bool:
		if typed {
			return "b:1"
		}
		return "b:0"
	case string:
		return "s:" + strconv.Itoa(len(typed)) + ":" + typed
	case []byte:
		return "x:" + hex.EncodeToString(typed)
	case time.Time:
		return "t:" + typed.UTC().Format(time.RFC3339Nano)
	default:
		return fmt.Sprintf("?:%T:%v", typed, typed)
	}
}

func sqliteIntegrityCheck(db *sql.DB) (string, error) {
	var integrity string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil {
		return "", err
	}
	return integrity, nil
}

func sqliteTableExists(db *sql.DB, table string) (bool, error) {
	var name string
	err := db.QueryRow("SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&name)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return name == table, nil
}

func sqliteColumnExists(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return false, err
	}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for index := range values {
			pointers[index] = &values[index]
		}
		if err := rows.Scan(pointers...); err != nil {
			return false, err
		}
		for index, name := range columns {
			if name == "name" {
				if text, ok := values[index].(string); ok && text == column {
					return true, nil
				}
				if data, ok := values[index].([]byte); ok && string(data) == column {
					return true, nil
				}
			}
		}
	}
	return false, rows.Err()
}

func escapeSQLiteDSNPath(path string) string {
	escaped := strings.ReplaceAll(filepath.ToSlash(path), "%", "%25")
	escaped = strings.ReplaceAll(escaped, "?", "%3F")
	escaped = strings.ReplaceAll(escaped, "#", "%23")
	return escaped
}

func openSQLiteReadOnly(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+escapeSQLiteDSNPath(path)+"?mode=ro")
	if err != nil {
		return nil, fmt.Errorf("portable: open sqlite %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// sortedMapKeys returns sorted keys of a string map.
func sortedMapKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
