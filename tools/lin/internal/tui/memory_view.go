package tui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/linhome/lin/internal/memory"
)

// Formatting for /memory reads. The output is plain text (the transcript
// sanitizes and wraps it); every line names its record so the operator can follow
// a hit with `/memory get <id>`.

// formatMemoryStats renders store counts.
func formatMemoryStats(counts memory.StoreCounts) []string {
	lines := []string{
		fmt.Sprintf("active %d  aged %d  done %d  merged %d  deleted %d", counts.Active, counts.Aged, counts.Done, counts.Merged, counts.Deleted),
		fmt.Sprintf("essential %d  open todos %d  fts rows %d", counts.Essential, counts.OpenTodos, counts.FTSRows),
		fmt.Sprintf("entities %d  edges %d  boards %d", counts.Entities, counts.Edges, counts.Boards),
	}
	if counts.NewestTS != "" || counts.OldestTS != "" {
		lines = append(lines, fmt.Sprintf("range %s .. %s", emptyAs(counts.OldestTS, "?"), emptyAs(counts.NewestTS, "?")))
	}
	if len(counts.BySpace) > 0 {
		lines = append(lines, "spaces: "+formatCountMap(counts.BySpace))
	}
	if len(counts.ByType) > 0 {
		lines = append(lines, "types: "+formatCountMap(counts.ByType))
	}
	return lines
}

// formatMemorySearch renders one fused retrieval.
func formatMemorySearch(result memory.SearchResult) []string {
	lines := []string{fmt.Sprintf("mode %s  fts %d  edge %d  fallback %d  tokens %d",
		emptyAs(result.Mode, "?"), result.FTSHits, result.EdgeHits, result.FallbackHits, result.Tokens)}
	if result.Note != "" {
		lines = append(lines, "note: "+result.Note)
	}
	if len(result.Hits) == 0 {
		return append(lines, "no hits")
	}
	for _, hit := range result.Hits {
		lines = append(lines, fmt.Sprintf("#%d [%s/%s] %s — %s (score %.2f, %s)",
			hit.ID, hit.Space, hit.Type, hit.Title, clipMemoryText(hit.Content), hit.Score, hit.Via))
	}
	return lines
}

// formatMemoryTimeline renders recent entries.
func formatMemoryTimeline(entries []memory.Entry) []string {
	if len(entries) == 0 {
		return []string{"no entries"}
	}
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		lines = append(lines, fmt.Sprintf("#%d %s [%s/%s] %s — %s",
			entry.ID, entry.TS, entry.Space, entry.Type, entry.Title, clipMemoryText(entry.Content)))
	}
	return lines
}

// formatMemoryGet renders one entry with its graph neighbourhood.
func formatMemoryGet(result memory.GetResult) []string {
	entry := result.Entry
	lines := []string{
		fmt.Sprintf("#%d %s [%s/%s] status=%s", entry.ID, entry.TS, entry.Space, entry.Type, entry.Status),
		"title: " + entry.Title,
		"content: " + entry.Content,
	}
	if entry.Source != "" {
		lines = append(lines, "source: "+entry.Source)
	}
	if entry.EventAt != "" || entry.ValidTo != "" {
		lines = append(lines, fmt.Sprintf("event_at %s  valid_to %s", emptyAs(entry.EventAt, "-"), emptyAs(entry.ValidTo, "-")))
	}
	if entry.Essential {
		lines = append(lines, "essential: yes")
	}
	if len(result.Entities) > 0 {
		names := make([]string, 0, len(result.Entities))
		for _, entity := range result.Entities {
			names = append(names, entity.Name)
		}
		lines = append(lines, "entities: "+strings.Join(names, ", "))
	}
	for _, edge := range result.Edges {
		lines = append(lines, fmt.Sprintf("edge %s %s #%d [%s] %s", edge.Direction, edge.EdgeType, edge.PeerID, edge.PeerSpace, edge.PeerTitle))
	}
	return lines
}

// formatMemoryBoard renders one session board.
func formatMemoryBoard(board memory.Board) []string {
	lines := []string{fmt.Sprintf("board %s  updated %s", board.SID, emptyAs(board.UpdatedAt, "?"))}
	if len(board.Todos) == 0 {
		return append(lines, "no todos")
	}
	for _, todo := range board.Todos {
		line := fmt.Sprintf("- [%s] %s", todo.Status, todo.Content)
		if todo.Note != "" {
			line += " (" + todo.Note + ")"
		}
		lines = append(lines, line)
	}
	return lines
}

// formatCountMap renders a name→count map in deterministic order.
func formatCountMap(counts map[string]int) string {
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s=%d", name, counts[name]))
	}
	return strings.Join(parts, " ")
}

// clipMemoryText shortens a memory body for one transcript line.
func clipMemoryText(text string) string {
	text = SanitizeTerminalLine(text)
	if len([]rune(text)) <= 160 {
		return text
	}
	return string([]rune(text)[:160]) + "..."
}

// emptyAs returns fallback when text is empty.
func emptyAs(text, fallback string) string {
	if strings.TrimSpace(text) == "" {
		return fallback
	}
	return text
}
