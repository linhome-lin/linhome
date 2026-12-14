package doctor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/memory"
)

// memoryCandidates are the in-home store locations the doctor recognises.
// <home>/memory.sqlite3 is lin's default attachment; dsh-living-memory/ is the
// plugin's own layout when the store is kept under the home.
func memoryCandidates(home string) []string {
	return []string{
		filepath.Join(home, "memory.sqlite3"),
		filepath.Join(home, "dsh-living-memory", "memory.sqlite3"),
	}
}

// externalMemoryCandidates are the plugin store locations outside the home.
// They are discovered for reporting only: lin's memory.Open refuses every live
// path, so a home-only copy would miss the store and the operator must stage a
// copy explicitly.
func externalMemoryCandidates(opts Options, home string) []string {
	if opts.ExternalMemoryDBs != nil {
		return dedupePaths(opts.ExternalMemoryDBs)
	}
	candidates := make([]string, 0, 3)
	if dshHome := strings.TrimSpace(os.Getenv("DSH_HOME")); dshHome != "" && !samePath(dshHome, home) {
		candidates = append(candidates, filepath.Join(dshHome, "dsh-living-memory", "memory.sqlite3"))
	}
	if userHome, err := os.UserHomeDir(); err == nil && strings.TrimSpace(userHome) != "" {
		candidates = append(candidates, filepath.Join(userHome, ".dsh", "dsh-living-memory", "memory.sqlite3"))
	}
	return dedupePaths(candidates)
}

func dedupePaths(paths []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" {
			continue
		}
		absolute, err := filepath.Abs(trimmed)
		if err != nil {
			absolute = filepath.Clean(trimmed)
		}
		key := strings.ToLower(absolute)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, absolute)
	}
	return out
}

// inspectMemoryStore reads one store through a temporary copy and reports its
// schema and counts. The source file is only read as bytes, never opened by
// SQLite, so WAL side files cannot be created or modified at the source.
func inspectMemoryStore(source, home string, liveHomes []string, now func() time.Time) (*MemoryInventory, error) {
	absolute, err := filepath.Abs(source)
	if err != nil {
		absolute = filepath.Clean(source)
	}
	inventory := &MemoryInventory{Path: absolute}
	info, err := os.Stat(absolute)
	if err != nil {
		inventory.Error = err.Error()
		return inventory, err
	}
	if info.IsDir() {
		err = fmt.Errorf("%s is a directory, not a SQLite file", absolute)
		inventory.Error = err.Error()
		return inventory, err
	}
	inventory.Bytes = info.Size()
	if wal, statErr := os.Stat(absolute + "-wal"); statErr == nil {
		inventory.WALBytes = wal.Size()
	}
	if shm, statErr := os.Stat(absolute + "-shm"); statErr == nil {
		inventory.SHMBytes = shm.Size()
	}
	temp, err := safeTempDir(home, liveHomes)
	if err != nil {
		inventory.Error = err.Error()
		return inventory, err
	}
	defer os.RemoveAll(temp)
	copyPath := filepath.Join(temp, filepath.Base(absolute))
	for _, suffix := range []string{"", "-wal", "-shm"} {
		sourceFile := absolute + suffix
		contents, readErr := os.ReadFile(sourceFile)
		if readErr != nil {
			if suffix == "" {
				inventory.Error = readErr.Error()
				return inventory, readErr
			}
			continue
		}
		target := copyPath + suffix
		if writeErr := os.WriteFile(target, contents, 0o600); writeErr != nil {
			inventory.Error = writeErr.Error()
			return inventory, writeErr
		}
	}
	store, err := memory.Open(memory.Options{Path: copyPath, Now: now})
	if err != nil {
		inventory.Error = err.Error()
		return inventory, err
	}
	defer store.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	counts, err := store.Stats(ctx)
	if err != nil {
		inventory.Error = err.Error()
		return inventory, err
	}
	caps := store.Caps()
	inventory.Inspected = true
	inventory.Total = counts.Active + counts.Aged + counts.Merged + counts.Done + counts.Deleted
	inventory.Active = counts.Active
	inventory.Aged = counts.Aged
	inventory.Merged = counts.Merged
	inventory.Done = counts.Done
	inventory.Deleted = counts.Deleted
	inventory.Essential = counts.Essential
	inventory.OpenTodos = counts.OpenTodos
	inventory.ByType = counts.ByType
	inventory.BySpace = counts.BySpace
	inventory.FTSRows = counts.FTSRows
	inventory.Entities = counts.Entities
	inventory.Edges = counts.Edges
	inventory.Boards = counts.Boards
	inventory.NewestTS = counts.NewestTS
	inventory.OldestTS = counts.OldestTS
	inventory.Schema = MemorySchema{
		FTS:              caps.FTS,
		Entities:         caps.Entities,
		Edges:            caps.Edges,
		MemoriesEntities: caps.MemoriesEntities,
		Boards:           caps.Boards,
		Conflicts:        caps.Conflicts,
		Cooccurrence:     caps.Cooccurrence,
		Communities:      caps.Communities,
		Vectors:          caps.Vectors,
		OrganMeta:        caps.OrganMeta,
		Columns:          len(caps.Columns),
	}
	inventory.UnsupportedTypes = unsupportedMemoryTypes(counts.ByType)
	for _, count := range inventory.UnsupportedTypes {
		inventory.UnsupportedCount += count
	}
	return inventory, nil
}

// unsupportedMemoryTypes returns the active rows whose type lin can read and
// inject but refuses to write (the plugin store's wider operative vocabulary).
func unsupportedMemoryTypes(byType map[string]int) map[string]int {
	if len(byType) == 0 {
		return nil
	}
	writable := map[string]bool{}
	for _, kind := range WritableMemoryTypes {
		writable[kind] = true
	}
	unsupported := map[string]int{}
	for kind, count := range byType {
		if !writable[kind] && count > 0 {
			unsupported[kind] = count
		}
	}
	if len(unsupported) == 0 {
		return nil
	}
	return unsupported
}

// memoryCheck discovers and inspects the living-memory store and returns the
// check plus the inventory (which may be populated for an external store even
// when the check fails).
func memoryCheck(opts Options, home string, liveHomes []string) (Check, *MemoryInventory) {
	check := newCheck("memory", "Living-memory store and M5 contract", GateHandover, 3)
	check.Workaround = "stage a consistent copy at <home>/memory.sqlite3 and attach it read-only (--memory-db); keep DSH as the only memory writer until lin owns the write gate"

	// 1. An explicit --memory-db is the operator's chosen attachment. It may live
	// outside the home, but never inside a live home (lin refuses that path).
	if strings.TrimSpace(opts.MemoryDB) != "" {
		absolute, err := filepath.Abs(opts.MemoryDB)
		if err != nil {
			absolute = filepath.Clean(opts.MemoryDB)
		}
		inventory, inspectErr := inspectMemoryStore(absolute, home, liveHomes, opts.Now)
		inventory.Location = "supplied"
		if inspectErr != nil {
			check.fail(fmt.Sprintf("supplied memory store %s could not be inspected: %v", absolute, inspectErr),
				"pass a readable copy of the living-memory SQLite database")
			return check, inventory
		}
		if overlap := overlapPath(absolute, liveHomes); overlap != "" {
			check.fail(fmt.Sprintf("supplied memory store %s is inside the live home %s; lin's memory.Open refuses every live path, read-only included", absolute, overlap),
				"copy the database (main + -wal + -shm) outside the live home and pass the copy")
			check.Evidence = memoryEvidence(inventory)
			return check, inventory
		}
		finishMemoryCheck(&check, inventory, "supplied", home)
		return check, inventory
	}

	// 2. In-home store first: lin defaults to <home>/memory.sqlite3.
	for _, candidate := range memoryCandidates(home) {
		info, err := os.Stat(candidate)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		inventory, inspectErr := inspectMemoryStore(candidate, home, liveHomes, opts.Now)
		inventory.Location = "home"
		if inspectErr != nil {
			check.fail(fmt.Sprintf("memory store %s failed inspection: %v", candidate, inspectErr),
				"restore the store from a snapshot/backup or re-copy it from the live store")
			return check, inventory
		}
		finishMemoryCheck(&check, inventory, "home", home)
		return check, inventory
	}

	// 3. External plugin store: report it, but a home-only copy misses it.
	for _, candidate := range externalMemoryCandidates(opts, home) {
		info, err := os.Stat(candidate)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		inventory, inspectErr := inspectMemoryStore(candidate, home, liveHomes, opts.Now)
		inventory.Location = "external"
		if inspectErr != nil {
			check.fail(fmt.Sprintf("external memory store %s could not be inspected: %v", candidate, inspectErr),
				"copy the live store (main + -wal + -shm) into the target home and re-run doctor")
			return check, inventory
		}
		check.fail(fmt.Sprintf("memory store is outside --home: %s; a home-only copy would miss it. Store: %d active row(s) (%d total); schema FTS=%t, boards=%d, edges=%d, entities=%d",
			candidate, inventory.Active, inventory.Total, inventory.Schema.FTS, inventory.Boards, inventory.Edges, inventory.Entities),
			"stage a consistent copy at <home>/memory.sqlite3 (copy main + -wal + -shm together, or stop DSH / use a SQLite backup) and re-run doctor; lin attaches copies only")
		check.Workaround = "copy the live store into the target home (main + -wal + -shm) or pass the copy with --memory-db; the live plugin path is refused by lin in every mode"
		check.Evidence = memoryEvidence(inventory)
		check.Evidence = append(check.Evidence, "the living-memory plugin keeps its store outside the DSH home at ~/.dsh/dsh-living-memory; a home-only copy does not carry memory")
		return check, inventory
	}

	// 4. Nothing anywhere.
	missing := &MemoryInventory{Path: filepath.Join(home, "memory.sqlite3"), Location: "missing"}
	checked := append(memoryCandidates(home), externalMemoryCandidates(opts, home)...)
	check.fail("no living-memory store found (checked "+strings.Join(checked, ", ")+"); memory continuity would be lost",
		"copy the live plugin store into <home>/memory.sqlite3 (or pass a copy with --memory-db) before handover")
	check.Workaround = "stage the live store copy; lin can run without memory, but the line's memory injection would be empty"
	return check, missing
}

// finishMemoryCheck classifies an in-home or supplied store: the store is
// attachable, so the only failures left are contract gaps (readable but not
// writable types, a missing FTS index).
func finishMemoryCheck(check *Check, inventory *MemoryInventory, location, home string) {
	var gaps []string
	if inventory.UnsupportedCount > 0 {
		gaps = append(gaps, fmt.Sprintf("%d active row(s) have types lin can read/inject but not write (%s)", inventory.UnsupportedCount, formatTypeCounts(inventory.UnsupportedTypes)))
	}
	if !inventory.Schema.FTS {
		gaps = append(gaps, "memories_fts is missing: lin search falls back to LIKE scans")
	}
	base := fmt.Sprintf("store at %s: %d active (%d total); %d schema column(s); FTS=%t (%d row(s)); edges=%d; entities=%d; boards=%d; spaces: %s",
		inventory.Path, inventory.Active, inventory.Total, inventory.Schema.Columns, inventory.Schema.FTS, inventory.FTSRows,
		inventory.Edges, inventory.Entities, inventory.Boards, formatCounts(inventory.BySpace))
	if location == "supplied" && !journal.IsPathWithin(inventory.Path, home) {
		base += " (supplied outside --home; lin can attach it with --memory-db)"
	}
	check.Evidence = memoryEvidence(inventory)
	if len(gaps) > 0 {
		check.warn(base+"; gaps: "+strings.Join(gaps, "; "), "lin reads and injects every type, but writes stay limited to fact/decision/todo/lesson; keep DSH the writer or widen lin's write gate before handing memory writes over")
		check.Workaround = "keep DSH as the sole memory writer while lin reads a refreshed copy; widen the write gate (and extraction/patrol) before memory moves"
		return
	}
	check.pass(base, "")
}

func memoryEvidence(inventory *MemoryInventory) []string {
	evidence := []string{
		fmt.Sprintf("schema: FTS=%t entities=%t edges=%t boards=%t vectors=%t columns=%d",
			inventory.Schema.FTS, inventory.Schema.Entities, inventory.Schema.Edges, inventory.Schema.Boards, inventory.Schema.Vectors, inventory.Schema.Columns),
		fmt.Sprintf("active types: %s; spaces: %s; open todos=%d; essential=%d; newest ts=%s",
			formatCounts(inventory.ByType), formatCounts(inventory.BySpace), inventory.OpenTodos, inventory.Essential, inventory.NewestTS),
	}
	if inventory.WALBytes > 0 || inventory.SHMBytes > 0 {
		evidence = append(evidence, fmt.Sprintf("WAL mode: main %s + -wal %s + -shm %s; copy all three together, or checkpoint with DSH stopped, so no committed row is left only in the WAL",
			humanBytes(inventory.Bytes), humanBytes(inventory.WALBytes), humanBytes(inventory.SHMBytes)))
	}
	if inventory.UnsupportedCount > 0 {
		evidence = append(evidence, "write types lin supports: fact, decision, todo, lesson; readable-only active types: "+formatTypeCounts(inventory.UnsupportedTypes))
	}
	evidence = append(evidence, "M5 limits: no vector/PPR/rerank hybrid ranking, Go approximation of the plugin tokenizer, no guard-rules engine, no nightly patrol, no memory_extract")
	return evidence
}

func formatCounts(counts map[string]int) string {
	if len(counts) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", key, counts[key]))
	}
	return strings.Join(parts, ", ")
}

func formatTypeCounts(counts map[string]int) string {
	if len(counts) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", key, counts[key]))
	}
	return strings.Join(parts, ", ")
}
