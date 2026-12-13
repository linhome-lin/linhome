package tui

import "strings"

// historyLimit bounds the input history kept in memory. The journal keeps the
// durable record; history only makes a repeated prompt cheap to recall.
const historyLimit = 200

// History is the input history with shell-like recall: Up walks toward older
// entries and Down returns toward the live draft, so a half-typed prompt is
// restored when the user walks back past the newest entry.
type History struct {
	items  []string
	cursor int
	draft  string
}

// NewHistory returns an empty history.
func NewHistory() *History {
	return &History{}
}

// Add records one submitted line. Empty lines and a repeat of the newest entry
// are ignored, so holding Enter cannot flood the recall list.
func (history *History) Add(line string) {
	trimmed := strings.TrimRight(line, "\r\n")
	if strings.TrimSpace(trimmed) == "" {
		return
	}
	if len(history.items) > 0 && history.items[len(history.items)-1] == trimmed {
		history.ResetCursor()
		return
	}
	history.items = append(history.items, trimmed)
	if len(history.items) > historyLimit {
		history.items = history.items[len(history.items)-historyLimit:]
	}
	history.ResetCursor()
}

// Up recalls the previous entry, remembering current as the draft the first time
// it leaves the bottom.
func (history *History) Up(current string) (string, bool) {
	if len(history.items) == 0 {
		return "", false
	}
	if history.cursor == len(history.items) {
		history.draft = current
	}
	if history.cursor == 0 {
		return history.items[0], true
	}
	history.cursor--
	return history.items[history.cursor], true
}

// Down recalls the next entry, returning the live draft at the bottom.
func (history *History) Down() (string, bool) {
	if len(history.items) == 0 || history.cursor >= len(history.items) {
		return "", false
	}
	history.cursor++
	if history.cursor == len(history.items) {
		return history.draft, true
	}
	return history.items[history.cursor], true
}

// ResetCursor returns navigation to the live draft.
func (history *History) ResetCursor() {
	history.cursor = len(history.items)
	history.draft = ""
}

// Len returns the number of recalled entries.
func (history *History) Len() int {
	return len(history.items)
}

// Items returns the recalled entries in order (oldest first). The returned slice
// aliases the history; callers must not modify it.
func (history *History) Items() []string {
	return history.items
}
