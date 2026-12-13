package memory

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// capabilities is the detected shape of one store. The plugin schema evolved by
// additive ALTERs, so a reader must work with both an old file (missing newer
// columns) and a fresh one. Queries are built from this report with constant
// strings only.
type capabilities struct {
	columns     map[string]bool
	edgeColumns map[string]bool
	tables      map[string]bool
}

// Capabilities is the public, read-only schema report.
type Capabilities struct {
	// FTS reports the plugin's memories_fts virtual table.
	FTS bool
	// Entities, Edges, MemoriesEntities report the knowledge-graph tables.
	Entities         bool
	Edges            bool
	MemoriesEntities bool
	// Boards reports session_boards (the per-session todo board layer).
	Boards bool
	// Conflicts reports the conflict-review queue.
	Conflicts bool
	// Cooccurrence reports memories_cooccur (pair statistics).
	Cooccurrence bool
	// Communities reports memory_communities.
	Communities bool
	// Vectors reports memories_vec (optional embedding channel).
	Vectors bool
	// OrganMeta reports the internal metadata keys table.
	OrganMeta bool
	// Columns lists the memories columns that exist, sorted.
	Columns []string
}

// Caps returns the detected schema capabilities.
func (store *Store) Caps() Capabilities {
	caps := Capabilities{
		FTS:              store.caps.has("tables", "memories_fts"),
		Entities:         store.caps.has("tables", "entities"),
		Edges:            store.caps.has("tables", "memories_edges"),
		MemoriesEntities: store.caps.has("tables", "memories_entities"),
		Boards:           store.caps.has("tables", "session_boards"),
		Conflicts:        store.caps.has("tables", "conflicts"),
		Cooccurrence:     store.caps.has("tables", "memories_cooccur"),
		Communities:      store.caps.has("tables", "memory_communities"),
		Vectors:          store.caps.has("tables", "memories_vec"),
		OrganMeta:        store.caps.has("tables", "organ_meta"),
		Columns:          store.caps.columnList(),
	}
	return caps
}

func (capabilities capabilities) has(kind, name string) bool {
	switch kind {
	case "tables":
		return capabilities.tables[name]
	case "columns":
		return capabilities.columns[name]
	case "edge_columns":
		return capabilities.edgeColumns[name]
	}
	return false
}

func (capabilities capabilities) columnList() []string {
	columns := make([]string, 0, len(capabilities.columns))
	for name := range capabilities.columns {
		columns = append(columns, name)
	}
	sort.Strings(columns)
	return columns
}

// requiredTables are the tables the plugin's read/write path assumes exist.
var requiredTables = []string{
	"memories",
	"memories_fts",
	"memories_edges",
	"entities",
	"memories_entities",
	"session_boards",
	"organ_meta",
	"conflicts",
	"memories_cooccur",
	"memory_communities",
	"life_renew",
	"tool_usage",
	"episodic_anchor",
}

// inspectSchema reports the tables and the memories columns of one store.
func inspectSchema(ctx context.Context, db *sql.DB) (capabilities, error) {
	caps := capabilities{columns: map[string]bool{}, edgeColumns: map[string]bool{}, tables: map[string]bool{}}
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type IN ('table','view')")
	if err != nil {
		return caps, fmt.Errorf("memory: read sqlite_master: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return caps, fmt.Errorf("memory: read sqlite_master: %w", err)
		}
		caps.tables[name] = true
	}
	if err := rows.Err(); err != nil {
		return caps, fmt.Errorf("memory: read sqlite_master: %w", err)
	}
	columns, err := tableColumns(ctx, db, "memories")
	if err != nil {
		return caps, err
	}
	for _, column := range columns {
		caps.columns[column] = true
	}
	if caps.tables["memories_edges"] {
		edgeColumns, err := tableColumns(ctx, db, "memories_edges")
		if err != nil {
			return caps, err
		}
		for _, column := range edgeColumns {
			caps.edgeColumns[column] = true
		}
	}
	return caps, nil
}

// tableExists reports whether a table exists.
func tableExists(ctx context.Context, db *sql.DB, table string) (bool, error) {
	var name string
	err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&name)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("memory: check table %s: %w", table, err)
	}
	return true, nil
}

// tableColumns returns the declared column names of one table.
func tableColumns(ctx context.Context, db *sql.DB, table string) ([]string, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return nil, fmt.Errorf("memory: read columns of %s: %w", table, err)
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull int
		var defaultValue any
		var primaryKey int
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return nil, fmt.Errorf("memory: read columns of %s: %w", table, err)
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("memory: read columns of %s: %w", table, err)
	}
	return columns, nil
}

// schemaStatements is the DDL of the current dsh-living-memory store, verbatim
// from the plugin's core.cjs/patrol.cjs (schema generation of 0.2.7 and later).
// lin only creates this for a writable store that does not exist yet (tests and
// a fresh workshop database). It never rewrites a store it opened.
var schemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS memories (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        ts TEXT NOT NULL,
        type TEXT NOT NULL,
        title TEXT NOT NULL,
        content TEXT NOT NULL,
        space TEXT NOT NULL DEFAULT 'memory-organ',
        source TEXT,
        status TEXT NOT NULL DEFAULT 'active',
        checksum TEXT NOT NULL,
        event_at TEXT,
        stale_state TEXT,
        closed_at TEXT,
        valid_to TEXT,
        essential INTEGER DEFAULT 0,
        spoken_prefix TEXT,
        confidence REAL DEFAULT 1.0,
        stale_at TEXT,
        stale_by TEXT,
        validated_count INTEGER DEFAULT 1,
        superseded_by INTEGER,
        relevancy REAL,
        last_hit_at TEXT
      )`,
	`CREATE INDEX IF NOT EXISTS idx_mem_type_space_status ON memories(type, space, status)`,
	`CREATE INDEX IF NOT EXISTS idx_mem_essential_active ON memories(space, validated_count DESC, id DESC) WHERE essential = 1 AND status = 'active'`,
	`CREATE TABLE IF NOT EXISTS entities (
        entity_id INTEGER PRIMARY KEY AUTOINCREMENT,
        name TEXT NOT NULL UNIQUE,
        kind TEXT,
        source_space TEXT,
        mention_count INTEGER DEFAULT 1,
        first_seen TEXT NOT NULL,
        last_seen TEXT NOT NULL,
        aliases TEXT,
        canonical_id INTEGER)`,
	`CREATE TABLE IF NOT EXISTS memories_entities (
        memory_id INTEGER NOT NULL,
        entity_id INTEGER NOT NULL,
        PRIMARY KEY(memory_id, entity_id))`,
	`CREATE TABLE IF NOT EXISTS memories_edges (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        src INTEGER NOT NULL, dst INTEGER NOT NULL, edge_type TEXT NOT NULL,
        weight REAL NOT NULL, valid_at TEXT NOT NULL, invalid_at TEXT,
        source_group TEXT, last_seen TEXT NOT NULL, instruction TEXT,
        UNIQUE(src, dst, edge_type))`,
	`CREATE INDEX IF NOT EXISTS idx_edges_src ON memories_edges(src) WHERE invalid_at IS NULL`,
	`CREATE INDEX IF NOT EXISTS idx_edges_dst ON memories_edges(dst) WHERE invalid_at IS NULL`,
	`CREATE TABLE IF NOT EXISTS memories_cooccur (
        id_a INTEGER NOT NULL,
        id_b INTEGER NOT NULL,
        score REAL NOT NULL,
        source_group TEXT,
        created_at TEXT,
        PRIMARY KEY (id_a, id_b))`,
	`CREATE INDEX IF NOT EXISTS idx_cooccur_score ON memories_cooccur(score)`,
	`CREATE TABLE IF NOT EXISTS organ_meta (k TEXT PRIMARY KEY, v TEXT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS session_boards (sid TEXT PRIMARY KEY, payload TEXT NOT NULL, updated_at TEXT NOT NULL)`,
	`CREATE TABLE IF NOT EXISTS conflicts (
        conflict_id INTEGER PRIMARY KEY AUTOINCREMENT,
        new_id INTEGER NOT NULL, old_id INTEGER NOT NULL,
        basis TEXT NOT NULL, evidence TEXT,
        status TEXT NOT NULL DEFAULT 'pending',
        decided_at TEXT, decided_by TEXT, created_at TEXT NOT NULL,
        pre_verdict TEXT, pre_reason TEXT, pre_at TEXT,
        merged_count INTEGER DEFAULT 1)`,
	`CREATE TABLE IF NOT EXISTS memory_communities (
        mem_id INTEGER PRIMARY KEY,
        community INTEGER NOT NULL,
        is_rep INTEGER NOT NULL DEFAULT 0)`,
	`CREATE TABLE IF NOT EXISTS life_renew (
        id INTEGER PRIMARY KEY,
        n INTEGER NOT NULL DEFAULT 1,
        first_at TEXT, last_at TEXT, old_valid_to TEXT,
        reason TEXT,
        hits INTEGER NOT NULL DEFAULT 0)`,
	`CREATE TABLE IF NOT EXISTS memories_vec (
        id INTEGER PRIMARY KEY,
        embedding BLOB NOT NULL,
        model_version TEXT NOT NULL,
        content_hash TEXT)`,
	`CREATE TABLE IF NOT EXISTS tool_usage (
        id INTEGER PRIMARY KEY AUTOINCREMENT,
        ts TEXT NOT NULL, tool TEXT NOT NULL, caller_space TEXT, action TEXT,
        duration_ms INTEGER, result_count INTEGER, success INTEGER, error_kind TEXT,
        hit_lex INTEGER, hit_vec INTEGER, hit_fb INTEGER)`,
	`CREATE TABLE IF NOT EXISTS episodic_anchor (
        mem_id INTEGER PRIMARY KEY,
        kind TEXT NOT NULL, sid TEXT NOT NULL, msg TEXT,
        sidechain INTEGER NOT NULL DEFAULT 0, at INTEGER NOT NULL,
        body TEXT, body_sha256 TEXT, via TEXT NOT NULL, evidence TEXT,
        created_at TEXT NOT NULL)`,
	`CREATE VIRTUAL TABLE IF NOT EXISTS memories_fts USING fts5(tokens)`,
	`DROP TRIGGER IF EXISTS memories_fts_ai`,
	`DROP TRIGGER IF EXISTS memories_fts_au`,
	`DROP TRIGGER IF EXISTS memories_fts_ad`,
	`CREATE TRIGGER memories_fts_ai AFTER INSERT ON memories BEGIN
      INSERT INTO memories_fts(rowid, tokens) VALUES (new.id, legion_bigram(new.title || ' ' || new.content || ' ' || COALESCE(new.spoken_prefix, ''))); END`,
	`CREATE TRIGGER memories_fts_au AFTER UPDATE OF title, content, status, spoken_prefix ON memories BEGIN
      DELETE FROM memories_fts WHERE rowid = old.id;
      INSERT INTO memories_fts(rowid, tokens) VALUES (new.id, legion_bigram(new.title || ' ' || new.content || ' ' || COALESCE(new.spoken_prefix, ''))); END`,
	`CREATE TRIGGER memories_fts_ad AFTER DELETE ON memories BEGIN
      DELETE FROM memories_fts WHERE rowid = old.id; END`,
}

// createSchema creates the plugin's schema in an empty database.
func createSchema(ctx context.Context, db *sql.DB) error {
	for _, statement := range schemaStatements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("%w (statement: %s)", err, firstLine(statement))
		}
	}
	return nil
}

// createSchemaIfMissing creates the schema when the memories table is absent.
// It is exported for tests and for the writable-open path only.
func (store *Store) createSchemaIfMissing(ctx context.Context) error {
	exists, err := tableExists(ctx, store.db, "memories")
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	if store.readOnly {
		return ErrReadOnly
	}
	return createSchema(ctx, store.db)
}

func firstLine(statement string) string {
	line := strings.TrimSpace(statement)
	if index := strings.IndexByte(line, '\n'); index >= 0 {
		line = line[:index]
	}
	if len(line) > 80 {
		line = line[:80]
	}
	return line
}
