// Package memory is a read-mostly Go client for the line's living-memory
// SQLite store — the database the shipped dsh-living-memory plugin owns at
// ~/.dsh/dsh-living-memory/memory.sqlite3.
//
// M5 goal: let the own harness `lin` live with the same memory the line already
// has, without touching the plugin's contract:
//
//   - Open is read-only by default. A writable open is explicit, needs the
//     caller to pass ReadWrite, and refuses the live database path; the plugin
//     store is read and written through temp/fixture copies only.
//   - Reading covers active memories, entities, edges, session boards and the
//     organ metadata, honouring the documented status/expiry/space rules.
//   - Writing inserts one memory row with the plugin's required columns and
//     checksum shape, keeps the FTS5 trigger contract alive by registering the
//     plugin's tokenizer SQL function on the Go connection, and never rewrites
//     the schema it finds.
//
// The driver is modernc.org/sqlite (pure Go, no CGO) so `lin` stays portable:
// one binary, no mingw, no libsqlite3. The tradeoff is a large generated module
// (SQLite's C sources translated to Go) and somewhat slower raw throughput than
// mattn/go-sqlite3; see docs/M5-MEMORY.md.
package memory

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
)

// DriverName is the database/sql driver registered by modernc.org/sqlite.
const DriverName = "sqlite"

// DefaultInjectMaxBytes is the default cap for the prompt-injection block.
const DefaultInjectMaxBytes = 4096

// ErrNotFound reports a missing database file.
var ErrNotFound = errors.New("memory: database not found")

// ErrLivePath reports a path inside the live DSH home (never opened).
var ErrLivePath = errors.New("memory: refusing live memory database path")

// ErrNotLivingMemory reports a SQLite file that is not a living-memory store.
var ErrNotLivingMemory = errors.New("memory: not a dsh-living-memory database")

// ErrReadOnly reports a write attempted on a read-only store.
var ErrReadOnly = errors.New("memory: store is read-only")

// ErrEntryNotFound reports an unknown memory id.
var ErrEntryNotFound = errors.New("memory: no memory entry with that id")

// ErrInvalid reports a rejected argument.
var ErrInvalid = errors.New("memory: invalid argument")

// ErrDuplicateEntry reports the plugin's same-text write-idempotency gate.
var ErrDuplicateEntry = errors.New("memory: duplicate entry")

// lineZone is the line's fixed wall clock. The plugin timestamps every row in
// Asia/Shanghai (+08:00, no DST) on purpose; comparisons and default dates use
// the same clock so a Go-written row sorts and expires exactly like a
// plugin-written row, whichever host timezone `lin` runs in.
var lineZone = time.FixedZone("UTC+08:00", 8*60*60)

// Options is one store open.
type Options struct {
	// Path is the SQLite file. Required.
	Path string
	// ReadWrite opens for writing. It also creates a fresh schema when the file
	// does not exist yet. The live DSH path is refused in both modes.
	ReadWrite bool
	// OwnSpace is the caller's space for injection filtering and the write
	// space gate (the plugin's per-space gate). Empty disables the gate.
	OwnSpace string
	// SessionID anchors the write source and the session board lookup.
	SessionID string
	// Now is a test seam; nil uses the real clock.
	Now func() time.Time
}

// Store is one open living-memory database.
type Store struct {
	db        *sql.DB
	path      string
	readOnly  bool
	ownSpace  string
	sessionID string
	now       func() time.Time
	caps      capabilities
	spaces    []string
}

var registerOnce sync.Once

// registerTokenizer installs the plugin's SQL function on every connection
// opened afterwards. The plugin's FTS5 triggers call legion_bigram(title ||
// ' ' || content || ' ' || spoken_prefix); without this function a write into
// a plugin database (or into a fresh schema with the same triggers) fails with
// "no such function: legion_bigram".
func registerTokenizer() {
	registerOnce.Do(func() {
		err := sqlite.RegisterScalarFunction("legion_bigram", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			if len(args) == 0 || args[0] == nil {
				return "", nil
			}
			text, ok := args[0].(string)
			if !ok {
				return "", nil
			}
			return LegionBigram(text), nil
		})
		if err != nil {
			// Registration is process-global and only fails for a duplicate or an
			// unusable function definition; both are programming errors, and a
			// silent fallback would only defer the failure to the first write.
			panic(fmt.Sprintf("memory: register legion_bigram: %v", err))
		}
	})
}

// Open opens a living-memory store. Read-only is the default.
func Open(options Options) (*Store, error) {
	if strings.TrimSpace(options.Path) == "" {
		return nil, fmt.Errorf("%w: --memory-db path is required", ErrInvalid)
	}
	path, err := filepath.Abs(options.Path)
	if err != nil {
		return nil, fmt.Errorf("memory: resolve path: %w", err)
	}
	path = filepath.Clean(path)
	if live, root := isLivePath(path); live {
		return nil, fmt.Errorf("%w: %s is inside the live home %s; copy the database first (the plugin store is never opened or written by lin)", ErrLivePath, path, root)
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	registerTokenizer()

	exists := fileExists(path)
	if !exists && !options.ReadWrite {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if options.ReadWrite {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("memory: create database directory: %w", err)
		}
	}
	db, err := sql.Open(DriverName, dataSourceName(path, options.ReadWrite))
	if err != nil {
		return nil, fmt.Errorf("memory: open %s: %w", path, err)
	}
	// One connection: the plugin's own writers are serialized by SQLite and the
	// pure-Go driver is happiest with a single connection per store.
	db.SetMaxOpenConns(1)
	db.SetConnMaxIdleTime(0)
	store := &Store{
		db:        db,
		path:      path,
		readOnly:  !options.ReadWrite,
		ownSpace:  strings.TrimSpace(options.OwnSpace),
		sessionID: strings.TrimSpace(options.SessionID),
		now:       now,
	}
	if err := store.initialize(exists); err != nil {
		db.Close()
		return nil, err
	}
	return store, nil
}

// initialize validates the schema, creates it for a writable fresh file, and
// records the capabilities used to build portable queries.
func (store *Store) initialize(existed bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := store.db.PingContext(ctx); err != nil {
		return fmt.Errorf("memory: open %s: %w", store.path, err)
	}
	hasMemories, err := tableExists(ctx, store.db, "memories")
	if err != nil {
		return fmt.Errorf("memory: inspect schema: %w", err)
	}
	if !hasMemories {
		if !store.readOnly && !existed {
			if err := createSchema(ctx, store.db); err != nil {
				return fmt.Errorf("memory: create schema: %w", err)
			}
		} else {
			return fmt.Errorf("%w: %s has no memories table", ErrNotLivingMemory, store.path)
		}
	}
	caps, err := inspectSchema(ctx, store.db)
	if err != nil {
		return err
	}
	store.caps = caps
	store.spaces = store.discoverSpaces(ctx)
	return nil
}

// discoverSpaces returns the built-in spaces plus every space already present in
// the store, mirroring the plugin's `stats.autoRegisteredSpaces` contract for
// spaces that have rows (module directories that never wrote a row are not
// visible to a reader).
func (store *Store) discoverSpaces(ctx context.Context) []string {
	seen := make(map[string]bool, len(builtinSpaces))
	spaces := make([]string, 0, len(builtinSpaces))
	for _, space := range builtinSpaces {
		seen[space] = true
		spaces = append(spaces, space)
	}
	rows, err := store.db.QueryContext(ctx, "SELECT DISTINCT space FROM memories WHERE space IS NOT NULL AND space != ''")
	if err != nil {
		return spaces
	}
	defer rows.Close()
	for rows.Next() {
		var space string
		if err := rows.Scan(&space); err != nil {
			continue
		}
		if !seen[space] {
			seen[space] = true
			spaces = append(spaces, space)
		}
	}
	return spaces
}

// Close releases the database.
func (store *Store) Close() error {
	if store == nil || store.db == nil {
		return nil
	}
	return store.db.Close()
}

// Path returns the absolute database path.
func (store *Store) Path() string { return store.path }

// ReadOnly reports whether writes are rejected.
func (store *Store) ReadOnly() bool { return store.readOnly }

// OwnSpace returns the caller space used for injection filtering and the write
// space gate.
func (store *Store) OwnSpace() string { return store.ownSpace }

// SessionID returns the session identity anchored in writes and boards.
func (store *Store) SessionID() string { return store.sessionID }

// Now returns the store clock (the line's +08:00 wall clock).
func (store *Store) Now() time.Time { return store.now().In(lineZone) }

// KnownSpace reports whether the space is a built-in space or already present in
// the store. The plugin rejects unknown spaces; lin does the same.
func (store *Store) KnownSpace(space string) bool {
	for _, known := range store.spaces {
		if known == space {
			return true
		}
	}
	return false
}

// Spaces returns the known spaces in a stable order (built-ins first).
func (store *Store) Spaces() []string {
	out := make([]string, len(store.spaces))
	copy(out, store.spaces)
	return out
}

// dataSourceName builds a modernc.org/sqlite DSN. The plain `file:` form is
// used because the driver's URI parser rejects `file://<drive>:` authorities on
// Windows; a literal space is accepted, and the three characters that would
// change the URI meaning are percent-escaped.
func dataSourceName(path string, readWrite bool) string {
	escaped := strings.ReplaceAll(filepath.ToSlash(path), "%", "%25")
	escaped = strings.ReplaceAll(escaped, "?", "%3F")
	escaped = strings.ReplaceAll(escaped, "#", "%23")
	dsn := "file:" + escaped
	if readWrite {
		return dsn + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	}
	return dsn + "?mode=ro"
}

// isLivePath reports whether path is inside one of the live home roots. This is
// the same literal safety fence M1 uses for workshop homes: the plugin's live
// store must never be opened by lin (not even read-only, because a read-only
// open of a WAL database can still create or recover side files).
func isLivePath(path string) (bool, string) {
	roots := make([]string, 0, 4)
	if dshHome := strings.TrimSpace(os.Getenv("DSH_HOME")); dshHome != "" {
		roots = append(roots, dshHome)
	}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, ".dsh"))
	}
	// This host's documented live home (the rule is a literal fence, like M1's).
	if os.PathSeparator == '\\' {
		roots = append(roots, `C:\Linhome`, `C:\Linhome\home`)
	}
	for _, root := range roots {
		if pathWithin(path, root) {
			return true, root
		}
	}
	return false, ""
}

// pathWithin reports whether path is root or below it (both cleaned absolute).
func pathWithin(path, root string) bool {
	root = filepath.Clean(root)
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)))
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// tsNow returns the plugin's minute-precision timestamp
// (YYYY-MM-DDTHH:mm+08:00) for the store clock.
func (store *Store) tsNow() string {
	clock := store.Now()
	return clock.Format("2006-01-02T15:04") + "+08:00"
}

// dateNow returns the plugin's date-only form for the store clock.
func (store *Store) dateNow() string {
	return store.Now().Format("2006-01-02")
}

// nowForRead returns the comparison timestamp for expiry checks. The plugin
// compares valid_to strings lexicographically against nowIso(), so a date-only
// valid_to on the current day already counts as expired; lin keeps that
// documented semantics.
func (store *Store) nowForRead() string { return store.tsNow() }

// Every query below is a constant string with bound parameters, and optional
// columns are chosen from a fixed allow list, never from caller input.
