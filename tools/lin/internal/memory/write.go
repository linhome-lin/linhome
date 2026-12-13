package memory

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// WriteOptions is one memory_write-equivalent insert. Required fields are Type,
// Title, Content and Space; every other field mirrors one optional parameter of
// the plugin's write tool.
type WriteOptions struct {
	Type    string
	Title   string
	Content string
	Space   string
	// Source is the provenance pointer. A value that does not carry one of the
	// plugin's system prefixes is rewritten to the session anchor.
	Source string
	// EventAt is the optional event clock (YYYY-MM-DD[THH:mm]).
	EventAt string
	// ValidTo is the optional event-axis expiry (YYYY-MM-DD[THH:mm]).
	ValidTo string
	// TTLDays (1-365) declares the row's lifetime and writes the plugin's "ttl"
	// stale marker; nightly patrol turns it into an aged row after that date.
	TTLDays int
	// Essential marks a core entry (constant injection seat, no decay).
	Essential bool
	// RelatedIDs creates explicit graph edges to existing memories (max 5).
	RelatedIDs   []int64
	RelatedNotes string
	EdgeKind     string
	// CloseTargetID also closes one active todo in the same space (the plugin's
	// closeTargetId dual action).
	CloseTargetID int64
}

// WriteResult reports one inserted memory.
type WriteResult struct {
	ID             int64    `json:"id"`
	TS             string   `json:"ts"`
	Checksum       string   `json:"checksum"`
	Type           string   `json:"type"`
	Space          string   `json:"space"`
	Status         string   `json:"status"`
	Source         string   `json:"source"`
	ValidTo        string   `json:"valid_to,omitempty"`
	StaleState     string   `json:"stale_state,omitempty"`
	Essential      bool     `json:"essential,omitempty"`
	RelatedLinked  int      `json:"related_linked,omitempty"`
	SkippedRelated []int64  `json:"skipped_related,omitempty"`
	ClosedTarget   *int64   `json:"closed_target,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
}

const (
	maxTitleRunes   = 300
	maxContentBytes = 32 << 10
	maxRelated      = 5
	duplicateWindow = 24 * time.Hour
)

// Write inserts one memory row using the plugin's required column set, checksum
// shape and FTS trigger contract. It refuses to run on a read-only store and
// applies: type/space validation, the per-space write gate when an own space is
// configured, the plugin's same-text 24h idempotency gate, the fact +30d
// lifecycle default, source anchoring, optional edges and the closeTargetId dual
// action.
func (store *Store) Write(ctx context.Context, options WriteOptions) (WriteResult, error) {
	if store.readOnly {
		return WriteResult{}, ErrReadOnly
	}
	kind := strings.TrimSpace(options.Type)
	if !validMemoryType(kind) {
		return WriteResult{}, fmt.Errorf("%w: type must be fact, decision, todo or lesson (got %q)", ErrInvalid, kind)
	}
	title := strings.TrimSpace(options.Title)
	content := strings.TrimSpace(options.Content)
	if title == "" || content == "" {
		return WriteResult{}, fmt.Errorf("%w: type, title and content are required", ErrInvalid)
	}
	if len([]rune(title)) > maxTitleRunes {
		return WriteResult{}, fmt.Errorf("%w: title exceeds %d characters", ErrInvalid, maxTitleRunes)
	}
	if len(content) > maxContentBytes {
		return WriteResult{}, fmt.Errorf("%w: content exceeds %d bytes", ErrInvalid, maxContentBytes)
	}
	space := strings.TrimSpace(options.Space)
	if space == "" {
		return WriteResult{}, fmt.Errorf("%w: space is required", ErrInvalid)
	}
	if !store.KnownSpace(space) {
		return WriteResult{}, fmt.Errorf("%w: unknown space %q (known: %s)", ErrInvalid, space, strings.Join(store.Spaces(), ", "))
	}
	// The plugin's per-space gate: a window writes its own space; brain and
	// memory-organ may write anywhere; a cross-space dispatch todo into global is
	// the documented exception. lin only applies the gate when --memory-space is
	// configured, because a workshop home has no directory-to-space mapping.
	warnings := make([]string, 0, 2)
	if own := store.ownSpace; own != "" && !privilegedSpaces[own] && own != space {
		dispatch := space == "global" && kind == "todo" &&
			(strings.HasPrefix(title, "交办：") || strings.HasPrefix(title, "呈裁："))
		if !dispatch {
			return WriteResult{}, fmt.Errorf("%w: space gate: this window belongs to %q but the target space is %q", ErrInvalid, own, space)
		}
	}
	if containsCredentialShape(title) || containsCredentialShape(content) || privateKeyPattern.MatchString(title+"\n"+content) {
		return WriteResult{}, fmt.Errorf("%w: the text carries a credential-shaped string; memory must not store secrets", ErrInvalid)
	}

	title = promptSafe(title)
	content = promptSafe(content)

	eventAt := strings.TrimSpace(options.EventAt)
	if eventAt != "" && !validTimestamp(eventAt) {
		return WriteResult{}, fmt.Errorf("%w: event_at must be YYYY-MM-DD or YYYY-MM-DDTHH:mm", ErrInvalid)
	}
	validTo := strings.TrimSpace(options.ValidTo)
	if validTo != "" && !validTimestamp(validTo) {
		return WriteResult{}, fmt.Errorf("%w: valid_to must be YYYY-MM-DD or YYYY-MM-DDTHH:mm", ErrInvalid)
	}
	if options.TTLDays != 0 && (options.TTLDays < 1 || options.TTLDays > 365) {
		return WriteResult{}, fmt.Errorf("%w: ttl_days must be 1..365", ErrInvalid)
	}
	staleState := ""
	if options.TTLDays != 0 {
		if validTo == "" {
			validTo = store.Now().AddDate(0, 0, options.TTLDays).Format("2006-01-02")
		}
		staleState = "ttl"
	} else if validTo == "" && kind == "fact" && !options.Essential {
		// Lifecycle tiering, plugin default: a plain fact softly expires after 30
		// days unless it reads as a directive.
		if !directivePattern.MatchString(title + " " + clipRunes(content, 200)) {
			validTo = store.Now().AddDate(0, 0, 30).Format("2006-01-02")
			warnings = append(warnings, "lifecycle: fact default valid_to is +30 days (pass valid_to or ttl_days to override)")
		}
	}

	sessionID := store.sessionID
	if sessionID != "" && !strings.HasPrefix(sessionID, "session-") {
		sessionID = "session-" + sessionID
	}
	source := strings.TrimSpace(options.Source)
	if source == "" || !validSource(source) {
		switch {
		case sessionID != "":
			if source != "" {
				warnings = append(warnings, "source: "+source+" is not a system prefix; anchored to session:"+sessionID)
			}
			source = "session:" + sessionID
		default:
			if source != "" {
				warnings = append(warnings, "source: "+source+" is not a system prefix; anchored to handwrite")
			}
			source = "handwrite"
		}
	}

	ts := store.tsNow()
	checksum := checksumOf(ts, title, content)

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return WriteResult{}, fmt.Errorf("memory: write: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Same-text idempotency gate (the plugin's hard block): identical
	// title+content in the same space within 24 hours is rejected instead of
	// creating a duplicate row.
	since := store.Now().Add(-duplicateWindow).Format("2006-01-02T15:04") + "+08:00"
	var existing int64
	err = tx.QueryRowContext(ctx,
		"SELECT id FROM memories WHERE space = ? AND status = 'active' AND ts >= ? AND title = ? AND content = ? LIMIT 1",
		space, since, title, content).Scan(&existing)
	if err == nil {
		return WriteResult{}, fmt.Errorf("%w: #%d already holds this title+content in space %q within 24h (pass different content or another space)", ErrDuplicateEntry, existing, space)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return WriteResult{}, fmt.Errorf("memory: duplicate check: %w", err)
	}

	columns := []string{"ts", "type", "title", "content", "space", "source", "checksum"}
	values := []any{ts, kind, title, content, space, source, checksum}
	if store.caps.has("columns", "event_at") {
		columns = append(columns, "event_at")
		values = append(values, nullableString(eventAt))
	}
	if store.caps.has("columns", "valid_to") {
		columns = append(columns, "valid_to")
		values = append(values, nullableString(validTo))
	}
	if staleState != "" && store.caps.has("columns", "stale_state") {
		columns = append(columns, "stale_state")
		values = append(values, staleState)
	}
	placeholders := make([]string, len(columns))
	for index := range placeholders {
		placeholders[index] = "?"
	}
	result, err := tx.ExecContext(ctx,
		"INSERT INTO memories ("+strings.Join(columns, ", ")+") VALUES ("+strings.Join(placeholders, ", ")+")",
		values...)
	if err != nil {
		return WriteResult{}, fmt.Errorf("memory: write: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return WriteResult{}, fmt.Errorf("memory: write: %w", err)
	}

	writeResult := WriteResult{
		ID:         id,
		TS:         ts,
		Checksum:   checksum,
		Type:       kind,
		Space:      space,
		Status:     "active",
		Source:     source,
		ValidTo:    validTo,
		StaleState: staleState,
	}
	if options.Essential {
		if store.caps.has("columns", "essential") {
			if _, err := tx.ExecContext(ctx, "UPDATE memories SET essential = 1 WHERE id = ?", id); err != nil {
				return WriteResult{}, fmt.Errorf("memory: mark essential: %w", err)
			}
			writeResult.Essential = true
		} else {
			warnings = append(warnings, "essential: this store has no essential column; the flag was not stored")
		}
	}

	if options.CloseTargetID > 0 {
		closed, closeWarnings, err := store.closeTarget(ctx, tx, options.CloseTargetID, space, ts)
		if err != nil {
			return WriteResult{}, err
		}
		warnings = append(warnings, closeWarnings...)
		writeResult.ClosedTarget = closed
	}

	if len(options.RelatedIDs) > 0 {
		if !store.caps.has("tables", "memories_edges") {
			warnings = append(warnings, "related: this store has no memories_edges table; no edges were written")
		} else {
			linked, skipped, edgeWarnings, err := store.linkRelated(ctx, tx, id, options)
			if err != nil {
				return WriteResult{}, err
			}
			writeResult.RelatedLinked = linked
			writeResult.SkippedRelated = skipped
			warnings = append(warnings, edgeWarnings...)
		}
	}

	if err := tx.Commit(); err != nil {
		return WriteResult{}, fmt.Errorf("memory: write commit: %w", err)
	}
	writeResult.Warnings = warnings
	return writeResult, nil
}

// closeTarget closes one active todo in the same space (status=done + closed_at),
// mirroring the plugin's closeTargetId dual action. A target that is already
// done is an idempotent no-op; a missing or foreign target is a warning, not a
// failed write.
func (store *Store) closeTarget(ctx context.Context, tx *sql.Tx, targetID int64, space, ts string) (*int64, []string, error) {
	warnings := make([]string, 0, 2)
	var targetSpace, targetStatus, targetType string
	err := tx.QueryRowContext(ctx, "SELECT space, status, type FROM memories WHERE id = ?", targetID).
		Scan(&targetSpace, &targetStatus, &targetType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, []string{fmt.Sprintf("close_target: #%d does not exist; nothing was closed", targetID)}, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("memory: close target: %w", err)
	}
	if targetType != "todo" {
		return nil, []string{fmt.Sprintf("close_target: #%d is a %s, not a todo; nothing was closed", targetID, targetType)}, nil
	}
	if targetSpace != space {
		return nil, []string{fmt.Sprintf("close_target: #%d belongs to space %q, not %q; nothing was closed", targetID, targetSpace, space)}, nil
	}
	if targetStatus == "done" {
		return nil, []string{fmt.Sprintf("close_target: #%d is already done", targetID)}, nil
	}
	if targetStatus != "active" {
		return nil, []string{fmt.Sprintf("close_target: #%d is %s; only active todos can be closed", targetID, targetStatus)}, nil
	}
	if store.caps.has("columns", "closed_at") {
		_, err = tx.ExecContext(ctx, "UPDATE memories SET status = 'done', closed_at = ? WHERE id = ?", ts, targetID)
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE memories SET status = 'done' WHERE id = ?", targetID)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("memory: close target: %w", err)
	}
	return &targetID, warnings, nil
}

// linkRelated inserts the plugin's explicit edges (weight 1.0, manual source
// group, UPSERT refresh semantics, max 5).
func (store *Store) linkRelated(ctx context.Context, tx *sql.Tx, id int64, options WriteOptions) (int, []int64, []string, error) {
	warnings := make([]string, 0, 2)
	kind := strings.TrimSpace(options.EdgeKind)
	if kind == "" {
		kind = "explicit"
	}
	if !validEdgeKind(kind) {
		return 0, nil, nil, fmt.Errorf("%w: edge_kind %q is not one of the plugin's semantic edge types", ErrInvalid, kind)
	}
	note := clipRunes(strings.TrimSpace(options.RelatedNotes), 300)
	seen := map[int64]bool{}
	ids := make([]int64, 0, maxRelated)
	for _, candidate := range options.RelatedIDs {
		if candidate <= 0 || candidate == id || seen[candidate] {
			continue
		}
		seen[candidate] = true
		ids = append(ids, candidate)
		if len(ids) == maxRelated {
			break
		}
	}
	if len(ids) == 0 {
		return 0, nil, warnings, nil
	}
	instruction := ""
	if store.caps.has("edge_columns", "instruction") {
		instruction = "COALESCE(excluded.instruction, memories_edges.instruction)"
	}
	upsert := `INSERT INTO memories_edges (src, dst, edge_type, weight, valid_at, source_group, last_seen`
	values := `VALUES (?, ?, ?, 1.0, ?, 'manual:' || ?, ?`
	if instruction != "" {
		upsert += ", instruction"
		values += ", ?"
	}
	statement := upsert + ") " + values + ") ON CONFLICT(src, dst, edge_type) DO UPDATE SET last_seen = excluded.last_seen, weight = weight + 0.1"
	if instruction != "" {
		statement += ", instruction = " + instruction
	}
	ts := store.tsNow()
	linked := 0
	skipped := make([]int64, 0)
	for _, relatedID := range ids {
		var presence int64
		err := tx.QueryRowContext(ctx, "SELECT id FROM memories WHERE id = ?", relatedID).Scan(&presence)
		if errors.Is(err, sql.ErrNoRows) {
			skipped = append(skipped, relatedID)
			continue
		}
		if err != nil {
			return 0, nil, nil, fmt.Errorf("memory: related check: %w", err)
		}
		args := []any{id, relatedID, kind, ts, optionsTypeSource(store), ts}
		if instruction != "" {
			args = append(args, nullableString(note))
		}
		if _, err := tx.ExecContext(ctx, statement, args...); err != nil {
			warnings = append(warnings, "related: edge to #"+formatID(relatedID)+" failed: "+err.Error())
			continue
		}
		linked++
	}
	if len(skipped) > 0 {
		warnings = append(warnings, "related: skipped missing memories")
	}
	return linked, skipped, warnings, nil
}

// optionsTypeSource returns the provenance group for edges written by this row.
func optionsTypeSource(store *Store) string {
	if store.sessionID == "" {
		return "handwrite"
	}
	sessionID := store.sessionID
	if !strings.HasPrefix(sessionID, "session-") {
		sessionID = "session-" + sessionID
	}
	return "session:" + sessionID
}

// nullableString maps "" to SQL NULL.
func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// checksumOf reproduces the plugin's sha1(ts + title + content) truncated to 12
// hex characters (the shape stored in memories.checksum).
func checksumOf(ts, title, content string) string {
	sum := sha1.Sum([]byte(ts + title + content))
	return hex.EncodeToString(sum[:])[:12]
}

// formatID renders an int64 without a fmt import at the call site.
func formatID(id int64) string {
	return fmt.Sprintf("%d", id)
}
