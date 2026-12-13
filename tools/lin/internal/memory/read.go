package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// entrySelect lists memories columns in scanEntry order. Optional columns are
// projected as constants when the opened store predates them, so one query
// shape works against every plugin schema generation.
func (store *Store) entrySelect() string {
	text := func(name string) string {
		if store.caps.has("columns", name) {
			return "COALESCE(" + name + ", '') AS " + name
		}
		return "'' AS " + name
	}
	number := func(name string) string {
		if store.caps.has("columns", name) {
			return "COALESCE(" + name + ", 0) AS " + name
		}
		return "0 AS " + name
	}
	columns := []string{
		"id", "ts", "type", "title", "content", "space", "status",
		text("source"), text("event_at"), text("valid_to"), text("closed_at"),
		text("stale_state"), text("last_hit_at"),
		number("essential"), number("validated_count"),
		"COALESCE(confidence, 1.0) AS confidence",
	}
	if store.caps.has("columns", "superseded_by") {
		columns = append(columns, "superseded_by")
	} else {
		columns = append(columns, "NULL AS superseded_by")
	}
	return strings.Join(columns, ", ")
}

// scanEntry decodes one row selected with entrySelect.
func scanEntry(scanner interface{ Scan(...any) error }) (Entry, error) {
	var entry Entry
	var essential int
	var superseded sql.NullInt64
	err := scanner.Scan(
		&entry.ID, &entry.TS, &entry.Type, &entry.Title, &entry.Content,
		&entry.Space, &entry.Status,
		&entry.Source, &entry.EventAt, &entry.ValidTo, &entry.ClosedAt,
		&entry.StaleState, &entry.LastHitAt,
		&essential, &entry.ValidatedCount, &entry.Confidence,
		&superseded,
	)
	if err != nil {
		return Entry{}, err
	}
	entry.Essential = essential != 0
	if superseded.Valid {
		value := superseded.Int64
		entry.SupersededBy = &value
	}
	return entry, nil
}

// listFilter is the internal WHERE builder shared by every read path.
type listFilter struct {
	space          string
	includeGlobal  bool
	entryType      string
	statuses       []string
	includeExpired bool
	sinceTS        string
	essentialOnly  bool
	openTodosOnly  bool
}

func (store *Store) whereClause(filter listFilter) (string, []any) {
	clauses := make([]string, 0, 6)
	args := make([]any, 0, 6)
	if len(filter.statuses) == 0 {
		clauses = append(clauses, "status = 'active'")
	} else {
		placeholders := make([]string, 0, len(filter.statuses))
		for _, status := range filter.statuses {
			if !entryStatuses[status] {
				continue
			}
			placeholders = append(placeholders, "?")
			args = append(args, status)
		}
		if len(placeholders) == 0 {
			clauses = append(clauses, "status = 'active'")
		} else {
			clauses = append(clauses, "status IN ("+strings.Join(placeholders, ", ")+")")
		}
	}
	if filter.space != "" {
		if filter.includeGlobal && filter.space != "global" {
			clauses = append(clauses, "(space = ? OR space = 'global')")
		} else {
			clauses = append(clauses, "space = ?")
		}
		args = append(args, filter.space)
	}
	if filter.entryType != "" {
		clauses = append(clauses, "type = ?")
		args = append(args, filter.entryType)
	}
	// The plugin excludes an active row whose valid_to is at or before "now" from
	// every main retrieval path; date-only valid_to on the current day already
	// counts as expired because the comparison is a string compare against a
	// minute-precision timestamp (documented quirk, kept for compatibility).
	if !filter.includeExpired && store.caps.has("columns", "valid_to") {
		clauses = append(clauses, "(valid_to IS NULL OR valid_to = '' OR valid_to > ?)")
		args = append(args, store.nowForRead())
	}
	if filter.sinceTS != "" {
		clauses = append(clauses, "ts >= ?")
		args = append(args, filter.sinceTS)
	}
	if filter.essentialOnly {
		if store.caps.has("columns", "essential") {
			clauses = append(clauses, "essential = 1")
			if store.caps.has("columns", "superseded_by") {
				clauses = append(clauses, "superseded_by IS NULL")
			}
		} else {
			clauses = append(clauses, "0 = 1")
		}
	}
	if filter.openTodosOnly {
		clauses = append(clauses, "type = 'todo'")
		if store.caps.has("columns", "closed_at") {
			clauses = append(clauses, "closed_at IS NULL")
		}
	}
	if len(clauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

// ListOptions selects a list of memories. Zero values mean: newest first, all
// spaces, 20 rows.
type ListOptions struct {
	Space          string
	Type           string
	Statuses       []string
	Limit          int
	SinceDays      int
	IncludeExpired bool
	EssentialOnly  bool
	OpenTodosOnly  bool
	OrderAscending bool
}

// List returns memories matching options.
func (store *Store) List(ctx context.Context, options ListOptions) ([]Entry, error) {
	limit := options.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	filter := listFilter{
		space:          strings.TrimSpace(options.Space),
		includeGlobal:  true,
		entryType:      strings.TrimSpace(options.Type),
		statuses:       options.Statuses,
		includeExpired: options.IncludeExpired,
		essentialOnly:  options.EssentialOnly,
		openTodosOnly:  options.OpenTodosOnly,
	}
	if options.SinceDays > 0 {
		filter.sinceTS = store.Now().AddDate(0, 0, -options.SinceDays).Format("2006-01-02T15:04") + "+08:00"
	}
	where, args := store.whereClause(filter)
	order := "id DESC"
	if options.OrderAscending {
		order = "id ASC"
	}
	rows, err := store.db.QueryContext(ctx,
		"SELECT "+store.entrySelect()+" FROM memories"+where+" ORDER BY "+order+" LIMIT ?",
		append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("memory: list: %w", err)
	}
	defer rows.Close()
	entries := make([]Entry, 0, limit)
	for rows.Next() {
		entry, err := scanEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("memory: list: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("memory: list: %w", err)
	}
	return entries, nil
}

// SearchOptions is one retrieval request.
type SearchOptions struct {
	Query          string
	Space          string
	Type           string
	Limit          int
	IncludeExpired bool
}

// SearchResult reports the fused retrieval and which paths produced the rows.
type SearchResult struct {
	Hits         []Hit  `json:"hits"`
	Mode         string `json:"mode"`
	Tokens       int    `json:"tokens"`
	FTSHits      int    `json:"fts_hits"`
	EdgeHits     int    `json:"edge_hits"`
	FallbackHits int    `json:"fallback_hits"`
	Note         string `json:"note,omitempty"`
}

// Search runs the M5 retrieval: FTS5 over the plugin's index (when present),
// one graph hop through memories_edges, then a LIKE fallback that keeps the tool
// useful on stores whose FTS index is absent or cold. This is FTS + recency/
// quality + graph proximity — a deliberate subset of the plugin's seven-signal
// hybrid rank (vector, co-occurrence, PPR, decay curves and online reranking are
// not implemented; see docs/M5-MEMORY.md).
func (store *Store) Search(ctx context.Context, options SearchOptions) (SearchResult, error) {
	limit := options.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}
	result := SearchResult{Hits: []Hit{}, Mode: "fallback"}
	filter := listFilter{
		space:          strings.TrimSpace(options.Space),
		includeGlobal:  true,
		entryType:      strings.TrimSpace(options.Type),
		includeExpired: options.IncludeExpired,
	}
	where, whereArgs := store.whereClause(filter)
	query := strings.TrimSpace(options.Query)
	tokens := Tokens(query)
	result.Tokens = len(tokens)
	seen := make(map[int64]bool, limit)
	scoreOf := make(map[int64]float64, limit)

	// 1. Full-text over the plugin's FTS5 index.
	if query != "" && len(tokens) > 0 && store.caps.has("tables", "memories_fts") {
		ftsQuery, _ := ftsQuery(query)
		pool := limit * 4
		if pool < 20 {
			pool = 20
		}
		if pool > 200 {
			pool = 200
		}
		statement := "SELECT " + store.entrySelect() +
			", bm25(memories_fts) AS rank FROM memories_fts JOIN memories m ON m.id = memories_fts.rowid" +
			" WHERE memories_fts MATCH ?" + andClause(where) + " ORDER BY rank LIMIT ?"
		args := append([]any{ftsQuery}, whereArgs...)
		args = append(args, pool)
		found, err := store.searchRows(ctx, statement, args, "fts")
		if err != nil {
			// A malformed FTS query must degrade, not fail the whole search.
			result.Note = "fts failed: " + err.Error()
		} else {
			for _, hit := range found {
				if seen[hit.ID] {
					continue
				}
				seen[hit.ID] = true
				scoreOf[hit.ID] = hit.Score
				result.Hits = append(result.Hits, hit)
				result.FTSHits++
			}
			if result.FTSHits > 0 {
				result.Mode = "fts"
			}
		}
	}

	// 2. One graph hop from the best full-text hits: explicit/auto edges are how
	// the plugin propagates relevance, and they are cheap to read.
	if len(result.Hits) > 0 && store.caps.has("tables", "memories_edges") {
		expanded, err := store.expandOneHop(ctx, result.Hits, where, whereArgs, seen, limit)
		if err == nil {
			for _, hit := range expanded {
				if seen[hit.ID] {
					continue
				}
				seen[hit.ID] = true
				scoreOf[hit.ID] = hit.Score
				result.Hits = append(result.Hits, hit)
				result.EdgeHits++
			}
			if result.EdgeHits > 0 && result.Mode == "fts" {
				result.Mode = "fts+edge"
			}
		}
	}

	// 3. LIKE fallback for the remaining slots: no FTS module, an exotic query,
	// or a store whose index is cold.
	if len(result.Hits) < limit && query != "" {
		found, err := store.searchLike(ctx, query, where, whereArgs, limit-len(result.Hits), seen)
		if err == nil {
			for _, hit := range found {
				if seen[hit.ID] {
					continue
				}
				seen[hit.ID] = true
				scoreOf[hit.ID] = hit.Score
				result.Hits = append(result.Hits, hit)
				result.FallbackHits++
			}
			if result.FallbackHits > 0 {
				result.Mode = chooseMode(result.Mode, "fallback")
			}
		}
	}

	sort.SliceStable(result.Hits, func(left, right int) bool {
		if result.Hits[left].Score != result.Hits[right].Score {
			return result.Hits[left].Score > result.Hits[right].Score
		}
		return result.Hits[left].ID > result.Hits[right].ID
	})
	if len(result.Hits) > limit {
		result.Hits = result.Hits[:limit]
	}
	return result, nil
}

// searchRows runs a SELECT that projects entrySelect plus a trailing bm25 rank
// float and reports hits scored as -rank (bm25 is lower-is-better).
func (store *Store) searchRows(ctx context.Context, statement string, args []any, via string) ([]Hit, error) {
	rows, err := store.db.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hits := make([]Hit, 0, len(args))
	for rows.Next() {
		var entry Entry
		var essential int
		var superseded sql.NullInt64
		var rank float64
		if err := rows.Scan(
			&entry.ID, &entry.TS, &entry.Type, &entry.Title, &entry.Content,
			&entry.Space, &entry.Status,
			&entry.Source, &entry.EventAt, &entry.ValidTo, &entry.ClosedAt,
			&entry.StaleState, &entry.LastHitAt,
			&essential, &entry.ValidatedCount, &entry.Confidence,
			&superseded, &rank,
		); err != nil {
			return nil, err
		}
		entry.Essential = essential != 0
		if superseded.Valid {
			value := superseded.Int64
			entry.SupersededBy = &value
		}
		hits = append(hits, Hit{Entry: entry, Score: -rank, Via: via})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return hits, nil
}

// expandOneHop adds active neighbours of the strongest hits, scored from the
// same full-text rank plus the edge weight.
func (store *Store) expandOneHop(ctx context.Context, hits []Hit, where string, whereArgs []any, seen map[int64]bool, limit int) ([]Hit, error) {
	seedCount := len(hits)
	if seedCount > 8 {
		seedCount = 8
	}
	seedScore := make(map[int64]float64, seedCount)
	placeholders := make([]string, 0, seedCount)
	args := make([]any, 0, seedCount*2)
	for index := 0; index < seedCount; index++ {
		hit := hits[index]
		seedScore[hit.ID] = hit.Score
		placeholders = append(placeholders, "?")
		args = append(args, hit.ID)
	}
	statement := "SELECT src, dst, weight FROM memories_edges WHERE invalid_at IS NULL AND (src IN (" +
		strings.Join(placeholders, ", ") + ") OR dst IN (" + strings.Join(placeholders, ", ") + ")) LIMIT 200"
	args = append(args, args...)
	rows, err := store.db.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		peerID int64
		score  float64
	}
	candidates := make([]candidate, 0, 16)
	for rows.Next() {
		var src, dst int64
		var weight float64
		if err := rows.Scan(&src, &dst, &weight); err != nil {
			rows.Close()
			return nil, err
		}
		peer, base, ok := int64(0), 0.0, false
		if base, ok = seedScore[src]; ok {
			peer = dst
		} else if base, ok = seedScore[dst]; ok {
			peer = src
		}
		if !ok || peer == 0 || seen[peer] {
			continue
		}
		candidates = append(candidates, candidate{peerID: peer, score: base*0.5 + weight*0.1})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	sort.SliceStable(candidates, func(left, right int) bool {
		return candidates[left].score > candidates[right].score
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	ids := make([]any, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.peerID)
	}
	placeholders = make([]string, 0, len(ids))
	for range ids {
		placeholders = append(placeholders, "?")
	}
	statement = "SELECT " + store.entrySelect() + " FROM memories WHERE id IN (" +
		strings.Join(placeholders, ", ") + ")" + andClause(where)
	args = append(ids, whereArgs...)
	rows, err = store.db.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := make(map[int64]Entry, len(ids))
	for rows.Next() {
		entry, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		entries[entry.ID] = entry
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	hitsOut := make([]Hit, 0, len(candidates))
	for _, candidate := range candidates {
		entry, ok := entries[candidate.peerID]
		if !ok {
			continue // neighbour is not active or already expired
		}
		hitsOut = append(hitsOut, Hit{Entry: entry, Score: candidate.score, Via: "edge"})
	}
	return hitsOut, nil
}

// searchLike is the substring fallback over title and content.
func (store *Store) searchLike(ctx context.Context, query string, where string, whereArgs []any, limit int, seen map[int64]bool) ([]Hit, error) {
	if limit <= 0 {
		return nil, nil
	}
	trimmed := clipRunes(query, 80)
	pattern := "%" + escapeLike(trimmed) + "%"
	statement := "SELECT " + store.entrySelect() + " FROM memories WHERE (title LIKE ? ESCAPE '\\' OR content LIKE ? ESCAPE '\\')" +
		andClause(where) + " ORDER BY id DESC LIMIT ?"
	args := []any{pattern, pattern}
	args = append(args, whereArgs...)
	args = append(args, limit)
	rows, err := store.db.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hits := make([]Hit, 0, limit)
	for rows.Next() {
		entry, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		if seen[entry.ID] {
			continue
		}
		hits = append(hits, Hit{Entry: entry, Score: 0.05, Via: "fallback"})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return hits, nil
}

// andClause turns a WHERE string into " AND <rest>" (or "" when empty) so it can
// be appended to a query that already has a WHERE.
func andClause(where string) string {
	if where == "" {
		return ""
	}
	return " AND " + strings.TrimPrefix(where, " WHERE ")
}

// escapeLike escapes LIKE wildcards for an ESCAPE '\' pattern.
func escapeLike(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, "%", `\%`)
	return strings.ReplaceAll(value, "_", `\_`)
}

// chooseMode keeps the strongest mode in the result label.
func chooseMode(current, added string) string {
	if current == "fts" || current == "fts+edge" {
		return current + "+" + added
	}
	if current == "fallback" {
		return added
	}
	return current
}

// Get returns one memory (any status) with its entities and active edges. The
// plugin's `memory get` also reads aged/merged rows; lin mirrors that.
func (store *Store) Get(ctx context.Context, id int64) (GetResult, error) {
	row := store.db.QueryRowContext(ctx, "SELECT "+store.entrySelect()+" FROM memories WHERE id = ?", id)
	entry, err := scanEntry(row)
	if errors.Is(err, sql.ErrNoRows) {
		return GetResult{}, fmt.Errorf("%w: %d", ErrEntryNotFound, id)
	}
	if err != nil {
		return GetResult{}, fmt.Errorf("memory: get %d: %w", id, err)
	}
	result := GetResult{Entry: entry}
	if store.caps.has("tables", "memories_entities") && store.caps.has("tables", "entities") {
		entities, err := store.entitiesFor(ctx, id)
		if err == nil {
			result.Entities = entities
		}
	}
	if store.caps.has("tables", "memories_edges") {
		edges, err := store.edgesFor(ctx, id)
		if err == nil {
			result.Edges = edges
		}
	}
	return result, nil
}

// entitiesFor reads the entity links of one memory.
func (store *Store) entitiesFor(ctx context.Context, id int64) ([]Entity, error) {
	rows, err := store.db.QueryContext(ctx,
		`SELECT e.entity_id, e.name, COALESCE(e.kind, ''), COALESCE(e.mention_count, 0)
		 FROM entities e JOIN memories_entities me ON me.entity_id = e.entity_id
		 WHERE me.memory_id = ? ORDER BY e.mention_count DESC, e.name ASC LIMIT 20`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entities := make([]Entity, 0, 8)
	for rows.Next() {
		var entity Entity
		if err := rows.Scan(&entity.ID, &entity.Name, &entity.Kind, &entity.MentionCount); err != nil {
			return nil, err
		}
		entities = append(entities, entity)
	}
	return entities, rows.Err()
}

// edgesFor reads both directions of one memory's active edges with the peer's
// identity so a tool result is useful without a second lookup.
func (store *Store) edgesFor(ctx context.Context, id int64) ([]Edge, error) {
	instruction := "COALESCE(e.instruction, '')"
	if !store.caps.has("edge_columns", "instruction") {
		instruction = "''"
	}
	statement := `SELECT e.id, e.src, e.dst, e.edge_type, e.weight,
	        COALESCE(e.valid_at, ''), COALESCE(e.invalid_at, ''),
	        ` + instruction + `,
	        COALESCE(p.title, ''), COALESCE(p.type, ''), COALESCE(p.space, '')
	 FROM memories_edges e
	 LEFT JOIN memories p ON p.id = CASE WHEN e.src = ? THEN e.dst ELSE e.src END
	 WHERE (e.src = ? OR e.dst = ?) AND e.invalid_at IS NULL
	 ORDER BY e.weight DESC, e.id DESC LIMIT 40`
	rows, err := store.db.QueryContext(ctx, statement, id, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	edges := make([]Edge, 0, 8)
	for rows.Next() {
		var edge Edge
		var src, dst int64
		if err := rows.Scan(&edge.ID, &src, &dst, &edge.EdgeType, &edge.Weight,
			&edge.ValidAt, &edge.InvalidAt, &edge.Instruction,
			&edge.PeerTitle, &edge.PeerType, &edge.PeerSpace); err != nil {
			return nil, err
		}
		if src == id {
			edge.Direction = "out"
			edge.PeerID = dst
		} else {
			edge.Direction = "in"
			edge.PeerID = src
		}
		edges = append(edges, edge)
	}
	return edges, rows.Err()
}

// topEntitiesForIDs returns the strongest entities linked to the given memories;
// the injection block uses it as a compact "graph anchors" line.
func (store *Store) topEntitiesForIDs(ctx context.Context, ids []int64, limit int) ([]Entity, error) {
	if len(ids) == 0 || !store.caps.has("tables", "memories_entities") || !store.caps.has("tables", "entities") {
		return nil, nil
	}
	placeholders := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	statement := `SELECT e.entity_id, e.name, COALESCE(e.kind, ''), COALESCE(e.mention_count, 0)
	 FROM entities e JOIN memories_entities me ON me.entity_id = e.entity_id
	 WHERE me.memory_id IN (` + strings.Join(placeholders, ", ") + `)
	 GROUP BY e.entity_id ORDER BY SUM(COALESCE(e.mention_count, 1)) DESC, e.name ASC LIMIT ?`
	args = append(args, limit)
	rows, err := store.db.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entities := make([]Entity, 0, limit)
	for rows.Next() {
		var entity Entity
		if err := rows.Scan(&entity.ID, &entity.Name, &entity.Kind, &entity.MentionCount); err != nil {
			return nil, err
		}
		entities = append(entities, entity)
	}
	return entities, rows.Err()
}

// Board reads one session board by sid. A board payload is the plugin's JSON
// {todos:[{content,status,note?}]}; a malformed payload is preserved raw rather
// than failing the read.
func (store *Store) Board(ctx context.Context, sid string) (Board, error) {
	if !store.caps.has("tables", "session_boards") {
		return Board{}, fmt.Errorf("%w: this store has no session_boards table", ErrNotLivingMemory)
	}
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return Board{}, fmt.Errorf("%w: board sid is required", ErrInvalid)
	}
	var board Board
	var payload string
	err := store.db.QueryRowContext(ctx,
		"SELECT sid, payload, COALESCE(updated_at, '') FROM session_boards WHERE sid = ?", sid).
		Scan(&board.SID, &payload, &board.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Board{}, fmt.Errorf("%w: board %s", ErrEntryNotFound, sid)
	}
	if err != nil {
		return Board{}, fmt.Errorf("memory: read board: %w", err)
	}
	board.Raw = payload
	var decoded struct {
		Todos []BoardTodo `json:"todos"`
	}
	if err := json.Unmarshal([]byte(payload), &decoded); err == nil {
		board.Todos = decoded.Todos
	} else if clipped, _ := clipBytes(payload, 400); clipped != "" {
		board.Raw = clipped
	}
	board.StaleDays = staleDays(board.UpdatedAt, store.Now())
	return board, nil
}

// staleDays reports how old an updated_at stamp is, tolerating both the plugin's
// minute timestamp and RFC3339; unknown formats report 0.
func staleDays(updatedAt string, now time.Time) int {
	for _, layout := range []string{"2006-01-02T15:04-07:00", time.RFC3339, "2006-01-02T15:04:05-07:00", "2006-01-02"} {
		stamp, err := time.Parse(layout, strings.TrimSpace(updatedAt))
		if err == nil {
			days := int(now.Sub(stamp).Hours() / 24)
			if days < 0 {
				return 0
			}
			return days
		}
	}
	return 0
}

// Stats reports the store summary used by the injection header and the tool's
// stats action.
func (store *Store) Stats(ctx context.Context) (StoreCounts, error) {
	counts := StoreCounts{
		ByType:  map[string]int{},
		BySpace: map[string]int{},
	}
	rows, err := store.db.QueryContext(ctx, "SELECT status, COUNT(*) FROM memories GROUP BY status")
	if err != nil {
		return counts, fmt.Errorf("memory: stats: %w", err)
	}
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			rows.Close()
			return counts, fmt.Errorf("memory: stats: %w", err)
		}
		switch status {
		case "active":
			counts.Active = count
		case "aged":
			counts.Aged = count
		case "merged":
			counts.Merged = count
		case "done":
			counts.Done = count
		case "deleted":
			counts.Deleted = count
		}
	}
	rows.Close()
	rows, err = store.db.QueryContext(ctx, "SELECT type, COUNT(*) FROM memories WHERE status = 'active' GROUP BY type")
	if err != nil {
		return counts, fmt.Errorf("memory: stats: %w", err)
	}
	for rows.Next() {
		var kind string
		var count int
		if err := rows.Scan(&kind, &count); err != nil {
			rows.Close()
			return counts, fmt.Errorf("memory: stats: %w", err)
		}
		counts.ByType[kind] = count
	}
	rows.Close()
	rows, err = store.db.QueryContext(ctx, "SELECT space, COUNT(*) FROM memories WHERE status = 'active' GROUP BY space")
	if err != nil {
		return counts, fmt.Errorf("memory: stats: %w", err)
	}
	for rows.Next() {
		var space string
		var count int
		if err := rows.Scan(&space, &count); err != nil {
			rows.Close()
			return counts, fmt.Errorf("memory: stats: %w", err)
		}
		counts.BySpace[space] = count
	}
	rows.Close()
	_ = store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM memories WHERE status = 'active' AND type = 'todo'").Scan(&counts.OpenTodos)
	if store.caps.has("columns", "essential") {
		_ = store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM memories WHERE status = 'active' AND essential = 1").Scan(&counts.Essential)
	}
	_ = store.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(ts), ''), COALESCE(MIN(ts), '') FROM memories").Scan(&counts.NewestTS, &counts.OldestTS)
	if store.caps.has("tables", "memories_fts") {
		_ = store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM memories_fts").Scan(&counts.FTSRows)
	}
	if store.caps.has("tables", "entities") {
		_ = store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM entities").Scan(&counts.Entities)
	}
	if store.caps.has("tables", "memories_edges") {
		_ = store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM memories_edges WHERE invalid_at IS NULL").Scan(&counts.Edges)
	}
	if store.caps.has("tables", "session_boards") {
		_ = store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM session_boards").Scan(&counts.Boards)
	}
	return counts, nil
}

// organMeta reads one plugin metadata value (used by doctor/evidence paths).
func (store *Store) organMeta(ctx context.Context, key string) (string, bool) {
	if !store.caps.has("tables", "organ_meta") {
		return "", false
	}
	var value string
	if err := store.db.QueryRowContext(ctx, "SELECT v FROM organ_meta WHERE k = ?", key).Scan(&value); err != nil {
		return "", false
	}
	return value, true
}
