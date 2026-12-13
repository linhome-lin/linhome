package journal

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DefaultSessionListLimit bounds one session-listing read: the newest journals
// are parsed and the rest are left alone. A workshop home holds a handful of
// sessions; a copied real home can hold hundreds, and every listed journal has to
// be decoded to recover its title and model.
const DefaultSessionListLimit = 50

// SessionSummary is the read-only picker record of one stored v4 session: the
// facts the TUI session picker shows before a resume. It never writes.
type SessionSummary struct {
	// ID is the header session identity.
	ID string `json:"id"`
	// Path is the journal artifact path.
	Path string `json:"path"`
	// Project is the path-encoded project directory under sessions/.
	Project string `json:"project"`
	// Cwd is the working directory recorded in the header (empty when absent).
	Cwd string `json:"cwd,omitempty"`
	// AgentPreset is the header's recorded composition (empty when absent).
	AgentPreset string `json:"agentPreset,omitempty"`
	// CreatedAt is the header creation time in epoch milliseconds.
	CreatedAt int64 `json:"createdAt"`
	// UpdatedAt is the last event time (fallback: the header creation time).
	UpdatedAt int64 `json:"updatedAt"`
	// Bytes is the artifact size.
	Bytes int64 `json:"bytes"`
	// EventCount is the number of event rows (the header line excluded).
	EventCount int64 `json:"eventCount"`
	// Title is the last explicit or fallback session/title row, if any.
	Title string `json:"title,omitempty"`
	// FirstPrompt is the first human-authored user message's text; the picker
	// falls back to it when the log has no title row.
	FirstPrompt string `json:"firstPrompt,omitempty"`
	// Provider and Model are the last recorded model/selection route.
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	// Torn reports a torn final frame; lin repairs it on resume, but the picker
	// flags it so an operator knows the tail is incomplete.
	Torn bool `json:"torn,omitempty"`
}

// ListSessions reads the stored v4 journals under home's sessions root and
// returns the newest first, bounded by limit (limit <= 0 uses
// DefaultSessionListLimit). Individual unreadable journals are skipped: a
// workshop home can contain an experiment that is not a session, and one bad
// file must not hide every other session. When the newest candidates all fail to
// parse, the first failure is returned so the caller can report a real cause.
//
// The only reads are the journals themselves; the sessions tree is never
// modified and the write lease is not taken.
func ListSessions(home string, limit int) ([]SessionSummary, error) {
	if limit <= 0 {
		limit = DefaultSessionListLimit
	}
	root := SessionsRoot(home)
	projects, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	type candidate struct {
		project string
		path    string
		updated int64
	}
	candidates := make([]candidate, 0, len(projects))
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		projectDir := filepath.Join(root, project.Name())
		entries, readErr := os.ReadDir(projectDir)
		if readErr != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			path := filepath.Join(projectDir, entry.Name(), LogFilename)
			info, statErr := os.Stat(path)
			if statErr != nil || !info.Mode().IsRegular() {
				continue
			}
			candidates = append(candidates, candidate{
				project: project.Name(),
				path:    path,
				updated: info.ModTime().UnixMilli(),
			})
		}
	}
	sort.SliceStable(candidates, func(left, right int) bool {
		return candidates[left].updated > candidates[right].updated
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	summaries := make([]SessionSummary, 0, len(candidates))
	var firstErr error
	for _, candidate := range candidates {
		summary, parseErr := readSessionSummary(candidate.project, candidate.path)
		if parseErr != nil {
			if firstErr == nil {
				firstErr = parseErr
			}
			continue
		}
		summaries = append(summaries, *summary)
	}
	if len(summaries) == 0 && firstErr != nil {
		return nil, firstErr
	}
	sort.SliceStable(summaries, func(left, right int) bool {
		if summaries[left].UpdatedAt != summaries[right].UpdatedAt {
			return summaries[left].UpdatedAt > summaries[right].UpdatedAt
		}
		return summaries[left].CreatedAt > summaries[right].CreatedAt
	})
	return summaries, nil
}

// readSessionSummary decodes one stored journal far enough to paint it in the
// picker. A torn tail is truncated to its complete prefix (the same rule the
// writer applies on open) so the prefix's title/model rows still count.
func readSessionSummary(project, path string) (*SessionSummary, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read session journal %s: %w", path, err)
	}
	decoded, err := Analyze(contents, EncodingZstd, AnalyzeOptions{})
	if err != nil {
		return nil, fmt.Errorf("decode session journal %s: %v", path, err)
	}
	if decoded.Header == nil {
		return nil, dataf("session journal %s has no header", path)
	}
	if decoded.Header.Version != SessionFormatVersion {
		return nil, dataf("session journal %s is v%d; listing reads v%d only", path, decoded.Header.Version, SessionFormatVersion)
	}
	summary := &SessionSummary{
		ID:         decoded.Header.ID,
		Path:       path,
		Project:    project,
		CreatedAt:  decoded.Header.CreatedAt,
		UpdatedAt:  decoded.Header.CreatedAt,
		Bytes:      decoded.Bytes,
		EventCount: decoded.EventCount,
		Torn:       decoded.TornStart != nil,
	}
	if decoded.Header.Cwd != nil {
		summary.Cwd = *decoded.Header.Cwd
	}
	if decoded.Header.AgentPreset != nil {
		summary.AgentPreset = *decoded.Header.AgentPreset
	}
	if decoded.LastEventTime != nil {
		summary.UpdatedAt = *decoded.LastEventTime
	}
	complete := contents
	if decoded.TornStart != nil {
		complete = contents[:decoded.CompleteBytes]
	}
	events, err := decodeStoredEvents(complete)
	if err != nil {
		return nil, fmt.Errorf("read session events %s: %v", path, err)
	}
	for _, event := range events {
		switch event.Type {
		case "session/title":
			var data struct {
				Title string `json:"title"`
			}
			if err := json.Unmarshal(event.Data, &data); err == nil && strings.TrimSpace(data.Title) != "" {
				summary.Title = data.Title
			}
		case "model/selection":
			var data struct {
				Provider string `json:"provider"`
				Model    string `json:"model"`
			}
			if err := json.Unmarshal(event.Data, &data); err == nil {
				if data.Provider != "" {
					summary.Provider = data.Provider
				}
				if data.Model != "" {
					summary.Model = data.Model
				}
			}
		case "user/message":
			if summary.FirstPrompt != "" {
				continue
			}
			var data struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
				Source struct {
					Kind string `json:"kind"`
				} `json:"source"`
			}
			if err := json.Unmarshal(event.Data, &data); err != nil {
				continue
			}
			// A compact-checkpoint or injected-context row is source kind
			// "compact-checkpoint"/"context"; only a human prompt names the session.
			if data.Source.Kind != "user" {
				continue
			}
			var text strings.Builder
			for _, block := range data.Content {
				if block.Type == "text" {
					text.WriteString(block.Text)
				}
			}
			summary.FirstPrompt = strings.TrimSpace(text.String())
		}
	}
	return summary, nil
}

// SessionTitle returns the display title of a summary: the explicit title when
// the log carries one, else the first human prompt (bounded), else the id.
func (summary SessionSummary) SessionTitle() string {
	if title := strings.TrimSpace(summary.Title); title != "" {
		return title
	}
	if prompt := strings.TrimSpace(summary.FirstPrompt); prompt != "" {
		if index := strings.IndexByte(prompt, '\n'); index >= 0 {
			prompt = prompt[:index]
		}
		return truncateRunesSummary(prompt, 80)
	}
	return summary.ID
}

// truncateRunesSummary shortens text to at most limit runes, marking the cut.
func truncateRunesSummary(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "..."
}
