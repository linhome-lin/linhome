package bench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/chat"
	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/memory"
)

// memorySeedFile is the sanitized living-memory fixture consumed by
// BuildMemorySeed. Rows use the four plugin-writable types only.
type memorySeedFile struct {
	SchemaVersion int       `json:"schemaVersion"`
	Description   string    `json:"description,omitempty"`
	Rows          []seedRow `json:"rows"`
}

type seedRow struct {
	Type        string `json:"type"`
	Space       string `json:"space"`
	Title       string `json:"title"`
	Content     string `json:"content"`
	Essential   bool   `json:"essential,omitempty"`
	AgeDays     int    `json:"ageDays,omitempty"`
	ValidToDays int    `json:"validToDays,omitempty"`
}

// BuildMemorySeed writes one sanitized living-memory store with the plugin
// schema and triggers. Rows with ageDays > 0 are written under a past clock so
// they fall outside the 14-day "recent" injection window; all rows stay active
// (explicit valid_to when ValidToDays is set). The database is left closed and
// checkpointed for a read-only attach.
func BuildMemorySeed(seedPath, dbPath string) error {
	data, err := os.ReadFile(seedPath)
	if err != nil {
		return fmt.Errorf("bench: read memory seed %s: %w", seedPath, err)
	}
	var seed memorySeedFile
	if err := json.Unmarshal(data, &seed); err != nil {
		return fmt.Errorf("bench: parse memory seed %s: %w", seedPath, err)
	}
	if seed.SchemaVersion != 1 {
		return fmt.Errorf("bench: memory seed %s schemaVersion = %d, want 1", seedPath, seed.SchemaVersion)
	}
	if len(seed.Rows) == 0 {
		return errors.New("bench: memory seed has no rows")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return fmt.Errorf("bench: create memory directory: %w", err)
	}
	// Remove any previous store files so a task run is deterministic.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(dbPath + suffix); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("bench: remove stale memory store: %w", err)
		}
	}
	now := time.Now()
	wrote := 0
	ages := make([]int, 0, len(seed.Rows))
	seenAge := map[int]bool{}
	for _, row := range seed.Rows {
		if row.AgeDays < 0 {
			return fmt.Errorf("bench: memory seed row %q has a negative age", row.Title)
		}
		if row.AgeDays > 0 && !seenAge[row.AgeDays] {
			seenAge[row.AgeDays] = true
			ages = append(ages, row.AgeDays)
		}
	}
	// Oldest first keeps insertion deterministic; recent rows are written last
	// so injection's id-descending "recent" slice sees them first.
	sort.Sort(sort.Reverse(sort.IntSlice(ages)))
	passes := make([]int, 0, len(ages)+1)
	passes = append(passes, ages...)
	passes = append(passes, 0)
	for _, age := range passes {
		stamp := now.AddDate(0, 0, -age)
		store, err := memory.Open(memory.Options{
			Path:      dbPath,
			ReadWrite: true,
			Now:       func() time.Time { return stamp },
		})
		if err != nil {
			return fmt.Errorf("bench: open memory seed (age %d): %w", age, err)
		}
		for _, row := range seed.Rows {
			if row.AgeDays != age {
				continue
			}
			options := memory.WriteOptions{
				Type:      row.Type,
				Title:     row.Title,
				Content:   row.Content,
				Space:     row.Space,
				Essential: row.Essential,
				Source:    "handwrite",
			}
			if row.ValidToDays > 0 {
				options.ValidTo = now.AddDate(0, 0, row.ValidToDays).Format("2006-01-02")
			}
			if _, err := store.Write(context.Background(), options); err != nil {
				_ = store.Close()
				return fmt.Errorf("bench: seed memory row %q: %w", row.Title, err)
			}
			wrote++
		}
		if err := store.Close(); err != nil {
			return fmt.Errorf("bench: close memory seed: %w", err)
		}
	}
	if wrote != len(seed.Rows) {
		return fmt.Errorf("bench: memory seed wrote %d of %d rows", wrote, len(seed.Rows))
	}
	return nil
}

// buildResumeSession writes one stored v4 session that `lin chat --session-id`
// can resume. With Compaction set it writes the shipped DSH compaction bracket
// (compaction/start -> compaction/summary + compact-checkpoint surface replace
// -> compaction/end) over the shadowed turns, leaving retained turns on the
// surface after the checkpoint.
func buildResumeSession(home, workspace string, resume *ResumeSetup) error {
	if resume == nil {
		return nil
	}
	writer, err := journal.CreateSession(home, journal.SessionHeader{
		Type:        "session",
		ID:          resume.SessionID,
		Cwd:         workspace,
		AgentPreset: "standard",
	})
	if err != nil {
		return fmt.Errorf("bench: create resume session: %w", err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = writer.Close()
		}
	}()
	if _, err := writer.Append(journal.Event{Type: "model/selection", Data: map[string]any{
		"provider": "bench-fixture", "model": "fixture-oracle", "reasoningEffort": "off",
	}}); err != nil {
		return fmt.Errorf("bench: append fixture model selection: %w", err)
	}
	userSeqs := make([]int64, len(resume.Turns)+1)
	assistantSeqs := make([]int64, len(resume.Turns)+1)
	for index, turn := range resume.Turns {
		number := index + 1
		rows := []journal.Event{
			{Type: "turn/start", Data: map[string]any{"turn": number}},
			{Type: "step/start", Data: map[string]any{"turn": number, "step": 1}},
		}
		if number == 1 {
			rows = append(rows, journal.Event{
				Type: "system/message",
				Data: map[string]any{
					"turn": 1, "step": 1,
					"message": map[string]any{
						"role":    "system",
						"content": []any{map[string]any{"type": "text", "text": "bench fixture system prompt"}},
						"source":  map[string]any{"kind": "system-prompt", "sections": []any{}},
						"id":      "system-bench-fixture",
					},
				},
				SurfaceOp: "append",
			})
		}
		rows = append(rows,
			journal.Event{
				Type: "user/message",
				Data: map[string]any{
					"role":    "user",
					"content": []any{map[string]any{"type": "text", "text": turn.User}},
					"source":  map[string]any{"kind": "user"},
					"id":      fmt.Sprintf("user-%d", number),
				},
				SurfaceOp: "append",
			},
			journal.Event{
				Type: "request/header",
				Data: map[string]any{
					"header": map[string]any{"config": map[string]any{
						"provider": "bench-fixture", "model": "fixture-oracle", "reasoningEffort": "off", "maxTokens": 128,
					}},
					"reason": "change",
				},
			},
			journal.Event{
				Type: "assistant/message",
				Data: map[string]any{
					"turn": number, "step": 1,
					"message": map[string]any{
						"role":    "assistant",
						"content": []any{map[string]any{"type": "text", "text": turn.Assistant}},
						"source":  map[string]any{"kind": "model", "provider": "bench-fixture", "model": "fixture-oracle"},
						"id":      fmt.Sprintf("assistant-%d", number),
					},
					"usage": map[string]any{"inputTokens": 100, "outputTokens": 20},
				},
				SurfaceOp: "append",
			},
			journal.Event{Type: "step/end", Data: map[string]any{"turn": number, "step": 1}},
			journal.Event{Type: "turn/end", Data: map[string]any{"turn": number, "reason": map[string]any{"kind": "completed"}}},
		)
		seqs, err := writer.Append(rows...)
		if err != nil {
			return fmt.Errorf("bench: append fixture turn %d: %w", number, err)
		}
		userOffset := 2
		if number == 1 {
			userOffset = 3
		}
		userSeqs[number] = seqs[userOffset]
		assistantSeqs[number] = seqs[userOffset+2]
	}
	if resume.Compaction != nil {
		if err := appendCompaction(writer, resume, userSeqs, assistantSeqs); err != nil {
			return err
		}
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("bench: close resume session: %w", err)
	}
	closed = true
	return nil
}

// appendCompaction writes the DSH v4 compaction sequence over the shadowed
// turns: start marker, summary + checkpoint surface replacement, end marker.
func appendCompaction(writer *journal.Writer, resume *ResumeSetup, userSeqs, assistantSeqs []int64) error {
	shadowed := append([]int(nil), resume.Compaction.ShadowedTurns...)
	sort.Ints(shadowed)
	first := shadowed[0]
	last := shadowed[len(shadowed)-1]
	startRange := userSeqs[first]
	endRange := assistantSeqs[last]
	shadowedSeqs := make([]int64, 0, len(shadowed)*2)
	for _, turn := range shadowed {
		shadowedSeqs = append(shadowedSeqs, userSeqs[turn], assistantSeqs[turn])
	}
	const compactionID = "compaction-bench-0001"
	startSeq := writer.NextSeq()
	summarySeq := startSeq + 1
	checkpointSeq := startSeq + 2
	if _, err := writer.Append(journal.Event{
		Type: "compaction/start",
		Data: map[string]any{"compactionId": compactionID, "turn": nil},
	}); err != nil {
		return fmt.Errorf("bench: append compaction start: %w", err)
	}
	summaryData := map[string]any{
		"compactionId":  compactionID,
		"summary":       []any{map[string]any{"type": "text", "text": resume.Compaction.Summary}},
		"shadowedRange": map[string]any{"start": startRange, "end": endRange},
		"shadowedSeqs":  shadowedSeqs,
		// The fixture price is the DSH fixed heuristic, not a real model usage.
		"shadowedTokenCount": 120,
		"provider":           "bench-fixture",
		"model":              "fixture-oracle",
	}
	sourceSeqs := append([]int64{startSeq, summarySeq}, shadowedSeqs...)
	checkpointEvent := journal.Event{
		Type: "user/message",
		Data: map[string]any{
			"role":    "user",
			"content": []any{map[string]any{"type": "text", "text": chat.FrameCheckpointText(resume.Compaction.Summary)}},
			"source":  map[string]any{"kind": "compact-checkpoint", "compactionId": compactionID},
			"id":      fmt.Sprintf("checkpoint-%d", checkpointSeq),
		},
		SurfaceOp:       map[string]any{"op": "replace", "startSeq": startRange, "endSeq": endRange},
		SourceEventSeqs: sourceSeqs,
	}
	if _, err := writer.Append(
		journal.Event{Type: "compaction/summary", Data: summaryData},
		checkpointEvent,
	); err != nil {
		return fmt.Errorf("bench: append compaction summary/checkpoint: %w", err)
	}
	if _, err := writer.Append(journal.Event{
		Type: "compaction/end",
		Data: map[string]any{"compactionId": compactionID, "turn": nil},
	}); err != nil {
		return fmt.Errorf("bench: append compaction end: %w", err)
	}
	return nil
}

// writeSetupFiles writes workspace files for a task. Values starting with "@"
// resolve to fixtures; all paths are validated workspace-relative.
func writeSetupFiles(suite *Suite, workspace string, files map[string]string) error {
	paths := make([]string, 0, len(files))
	for relative := range files {
		paths = append(paths, relative)
	}
	sort.Strings(paths)
	for _, relative := range paths {
		cleaned, err := safeRelativePath(relative)
		if err != nil {
			return err
		}
		target := filepath.Join(workspace, cleaned)
		if !pathWithin(target, workspace) {
			return fmt.Errorf("bench: workspace path %q escapes the workspace", relative)
		}
		data, err := suite.resolveContent(files[relative])
		if err != nil {
			return fmt.Errorf("bench: setup file %q: %w", relative, err)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("bench: create directory for %q: %w", relative, err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return fmt.Errorf("bench: write setup file %q: %w", relative, err)
		}
	}
	return nil
}

// agentsContent resolves the home AGENTS.md for a task. A nil setup.agents
// inherits defaults.agents; an explicit empty string disables the file.
func agentsContent(suite *Suite, task Task) (string, error) {
	reference := suite.Defaults.Agents
	if task.Setup.Agents != nil {
		reference = *task.Setup.Agents
	}
	if strings.TrimSpace(reference) == "" {
		return "", nil
	}
	data, err := suite.fixtureBytes(reference)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
