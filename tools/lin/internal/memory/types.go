package memory

// Entry is one memories row, projected onto the columns lin understands. Every
// optional column is a zero value when the store predates it.
type Entry struct {
	ID             int64   `json:"id"`
	TS             string  `json:"ts"`
	Type           string  `json:"type"`
	Title          string  `json:"title"`
	Content        string  `json:"content"`
	Space          string  `json:"space"`
	Source         string  `json:"source,omitempty"`
	Status         string  `json:"status"`
	EventAt        string  `json:"event_at,omitempty"`
	ValidTo        string  `json:"valid_to,omitempty"`
	ClosedAt       string  `json:"closed_at,omitempty"`
	SupersededBy   *int64  `json:"superseded_by,omitempty"`
	Essential      bool    `json:"essential,omitempty"`
	ValidatedCount int     `json:"validated_count,omitempty"`
	StaleState     string  `json:"stale_state,omitempty"`
	LastHitAt      string  `json:"last_hit_at,omitempty"`
	Confidence     float64 `json:"confidence,omitempty"`
}

// Hit is one search result: the entry plus why it ranked.
type Hit struct {
	Entry
	Score float64 `json:"score"`
	// Via is "fts" (full-text), "edge" (one graph hop from a full-text hit) or
	// "fallback" (LIKE scan when full-text produced too few rows).
	Via string `json:"via"`
}

// Entity is one knowledge-graph entity.
type Entity struct {
	ID           int64  `json:"entity_id"`
	Name         string `json:"name"`
	Kind         string `json:"kind,omitempty"`
	MentionCount int    `json:"mention_count,omitempty"`
}

// Edge is one graph edge seen from one memory: Direction is "out" for
// src == id and "in" for dst == id.
type Edge struct {
	ID          int64   `json:"id"`
	Direction   string  `json:"direction"`
	PeerID      int64   `json:"peer_id"`
	PeerTitle   string  `json:"peer_title,omitempty"`
	PeerType    string  `json:"peer_type,omitempty"`
	PeerSpace   string  `json:"peer_space,omitempty"`
	EdgeType    string  `json:"edge_type"`
	Weight      float64 `json:"weight"`
	ValidAt     string  `json:"valid_at,omitempty"`
	InvalidAt   string  `json:"invalid_at,omitempty"`
	Instruction string  `json:"instruction,omitempty"`
}

// Board is one session board (the plugin's session_boards row).
type Board struct {
	SID       string      `json:"sid"`
	UpdatedAt string      `json:"updated_at"`
	Todos     []BoardTodo `json:"todos"`
	Raw       string      `json:"raw,omitempty"`
	StaleDays int         `json:"stale_days,omitempty"`
}

// BoardTodo is one board item: {content, status, note?}.
type BoardTodo struct {
	Content string `json:"content"`
	Status  string `json:"status"`
	Note    string `json:"note,omitempty"`
}

// GetResult is one memory with its graph neighbourhood.
type GetResult struct {
	Entry    Entry    `json:"entry"`
	Entities []Entity `json:"entities,omitempty"`
	Edges    []Edge   `json:"edges,omitempty"`
}

// StoreCounts is the summary the injection header and the stats action report.
type StoreCounts struct {
	Active    int            `json:"active"`
	Aged      int            `json:"aged"`
	Merged    int            `json:"merged"`
	Done      int            `json:"done"`
	Deleted   int            `json:"deleted"`
	Essential int            `json:"essential"`
	OpenTodos int            `json:"open_todos"`
	ByType    map[string]int `json:"by_type,omitempty"`
	BySpace   map[string]int `json:"by_space,omitempty"`
	FTSRows   int            `json:"fts_rows"`
	Entities  int            `json:"entities"`
	Edges     int            `json:"edges"`
	Boards    int            `json:"boards"`
	NewestTS  string         `json:"newest_ts,omitempty"`
	OldestTS  string         `json:"oldest_ts,omitempty"`
}
