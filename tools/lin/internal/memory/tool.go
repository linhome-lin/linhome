package memory

import (
	"context"
	"fmt"
	"strings"
)

// Tool is the model-facing memory API: a thin typed dispatcher over the Store
// methods, kept free of any tool-protocol dependency so the chat package can
// project it onto its own schema.
type Tool struct {
	store      *Store
	allowWrite bool
}

// NewTool wraps a store for model-facing calls. Writes are only possible when
// allowWrite is true (the CLI's --memory-write), and even then the store itself
// must be writable.
func NewTool(store *Store, allowWrite bool) *Tool {
	return &Tool{store: store, allowWrite: allowWrite}
}

// Store returns the wrapped store.
func (tool *Tool) Store() *Store { return tool.store }

// AllowWrite reports whether the write action is enabled.
func (tool *Tool) AllowWrite() bool { return tool.allowWrite }

// Actions returns the action list for schema descriptions.
func Actions(allowWrite bool) []string {
	actions := []string{"search", "get", "timeline", "stats", "board"}
	if allowWrite {
		actions = append(actions, "write")
	}
	return actions
}

// Execute runs one action. params are decoded JSON values (numbers are float64).
// The returned map is marshalled as the tool result; an error becomes a
// model-facing tool error.
func (tool *Tool) Execute(ctx context.Context, action string, params map[string]any) (map[string]any, error) {
	switch strings.TrimSpace(action) {
	case "search":
		return tool.search(ctx, params)
	case "get":
		return tool.get(ctx, params)
	case "timeline":
		return tool.timeline(ctx, params)
	case "stats":
		return tool.stats(ctx)
	case "board":
		return tool.board(ctx, params)
	case "write":
		return tool.write(ctx, params)
	default:
		return nil, fmt.Errorf("%w: unknown memory action %q (use one of: %s)", ErrInvalid, action, strings.Join(Actions(tool.allowWrite), ", "))
	}
}

func (tool *Tool) search(ctx context.Context, params map[string]any) (map[string]any, error) {
	query := stringParam(params, "query")
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("%w: search needs a query", ErrInvalid)
	}
	result, err := tool.store.Search(ctx, SearchOptions{
		Query: query,
		Space: stringParam(params, "space"),
		Type:  stringParam(params, "type"),
		Limit: intParam(params, "limit", 10),
	})
	if err != nil {
		return nil, err
	}
	hits := make([]map[string]any, 0, len(result.Hits))
	for _, hit := range result.Hits {
		hits = append(hits, map[string]any{
			"id":        hit.ID,
			"ts":        hit.TS,
			"type":      hit.Type,
			"space":     hit.Space,
			"title":     hit.Title,
			"content":   hit.Content,
			"score":     hit.Score,
			"via":       hit.Via,
			"essential": hit.Essential,
			"valid_to":  hit.ValidTo,
		})
	}
	return map[string]any{
		"action":        "search",
		"query":         query,
		"mode":          result.Mode,
		"tokens":        result.Tokens,
		"count":         len(hits),
		"fts_hits":      result.FTSHits,
		"edge_hits":     result.EdgeHits,
		"fallback_hits": result.FallbackHits,
		"note":          result.Note,
		"hits":          hits,
	}, nil
}

func (tool *Tool) get(ctx context.Context, params map[string]any) (map[string]any, error) {
	id := int64Param(params, "id")
	if id <= 0 {
		return nil, fmt.Errorf("%w: get needs a numeric id", ErrInvalid)
	}
	result, err := tool.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"action":   "get",
		"entry":    result.Entry,
		"entities": result.Entities,
		"edges":    result.Edges,
	}, nil
}

func (tool *Tool) timeline(ctx context.Context, params map[string]any) (map[string]any, error) {
	statuses := stringSliceParam(params, "statuses")
	if len(statuses) == 0 {
		statuses = []string{"active"}
	}
	entries, err := tool.store.List(ctx, ListOptions{
		Space:     stringParam(params, "space"),
		Type:      stringParam(params, "type"),
		Statuses:  statuses,
		Limit:     intParam(params, "limit", 20),
		SinceDays: intParam(params, "since_days", 0),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"action":  "timeline",
		"count":   len(entries),
		"entries": entries,
	}, nil
}

func (tool *Tool) stats(ctx context.Context) (map[string]any, error) {
	counts, err := tool.store.Stats(ctx)
	if err != nil {
		return nil, err
	}
	caps := tool.store.Caps()
	return map[string]any{
		"action":   "stats",
		"path":     tool.store.path,
		"readOnly": tool.store.readOnly,
		"spaces":   tool.store.Spaces(),
		"counts":   counts,
		"capabilities": map[string]any{
			"fts":              caps.FTS,
			"entities":         caps.Entities,
			"edges":            caps.Edges,
			"boards":           caps.Boards,
			"conflicts":        caps.Conflicts,
			"vectors":          caps.Vectors,
			"cooccurrence":     caps.Cooccurrence,
			"communities":      caps.Communities,
			"organ_meta":       caps.OrganMeta,
			"memories_columns": caps.Columns,
		},
	}, nil
}

func (tool *Tool) board(ctx context.Context, params map[string]any) (map[string]any, error) {
	sid := stringParam(params, "sid")
	if sid == "" {
		sid = tool.store.sessionID
	}
	board, err := tool.store.Board(ctx, sid)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"action": "board",
		"board":  board,
	}, nil
}

func (tool *Tool) write(ctx context.Context, params map[string]any) (map[string]any, error) {
	if !tool.allowWrite {
		return nil, fmt.Errorf("%w: memory write is disabled; start lin chat with --memory-write to enable it", ErrReadOnly)
	}
	if tool.store.readOnly {
		return nil, ErrReadOnly
	}
	result, err := tool.store.Write(ctx, WriteOptions{
		Type:          stringParam(params, "type"),
		Title:         stringParam(params, "title"),
		Content:       stringParam(params, "content"),
		Space:         stringParam(params, "space"),
		Source:        stringParam(params, "source"),
		EventAt:       stringParam(params, "event_at"),
		ValidTo:       stringParam(params, "valid_to"),
		TTLDays:       intParam(params, "ttl_days", 0),
		Essential:     boolParam(params, "essential"),
		RelatedIDs:    int64SliceParam(params, "related_ids"),
		RelatedNotes:  stringParam(params, "related_notes"),
		EdgeKind:      stringParam(params, "edge_kind"),
		CloseTargetID: int64Param(params, "close_target_id"),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"action": "write",
		"result": result,
	}, nil
}

// stringParam reads one string argument.
func stringParam(params map[string]any, name string) string {
	if params == nil {
		return ""
	}
	value, ok := params[name]
	if !ok || value == nil {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

// intParam reads one integer argument with a default.
func intParam(params map[string]any, name string, fallback int) int {
	if params == nil {
		return fallback
	}
	value, ok := params[name]
	if !ok || value == nil {
		return fallback
	}
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	case string:
		var parsed int
		if _, err := fmt.Sscanf(typed, "%d", &parsed); err == nil {
			return parsed
		}
	}
	return fallback
}

// int64Param reads one integer argument (zero when absent).
func int64Param(params map[string]any, name string) int64 {
	if params == nil {
		return 0
	}
	value, ok := params[name]
	if !ok || value == nil {
		return 0
	}
	switch typed := value.(type) {
	case float64:
		return int64(typed)
	case int:
		return int64(typed)
	case int64:
		return typed
	}
	return 0
}

// boolParam reads one boolean argument.
func boolParam(params map[string]any, name string) bool {
	if params == nil {
		return false
	}
	value, ok := params[name]
	if !ok || value == nil {
		return false
	}
	boolean, ok := value.(bool)
	return ok && boolean
}

// int64SliceParam reads a list of ids (JSON numbers become float64).
func int64SliceParam(params map[string]any, name string) []int64 {
	if params == nil {
		return nil
	}
	value, ok := params[name]
	if !ok || value == nil {
		return nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		switch typed := item.(type) {
		case float64:
			if typed > 0 {
				ids = append(ids, int64(typed))
			}
		case int64:
			if typed > 0 {
				ids = append(ids, typed)
			}
		}
	}
	return ids
}

// stringSliceParam reads a list of strings.
func stringSliceParam(params map[string]any, name string) []string {
	if params == nil {
		return nil
	}
	value, ok := params[name]
	if !ok || value == nil {
		return nil
	}
	items, ok := value.([]any)
	if !ok {
		if single, ok := value.(string); ok && single != "" {
			return []string{single}
		}
		return nil
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
			values = append(values, strings.TrimSpace(text))
		}
	}
	return values
}
