package board

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/tui"
)

// M20 live observation: the board reads one v4 session journal under a home
// read-only (no lease, no write, no network) and derives the facts a running
// line shows: route/provider/model from request headers, session title, last
// activity, compaction/context state, current turn/step and the latest tool
// call. The M19 state file stays authoritative for Dima's notes, availability,
// worklog, task and optional overrides: an explicit brain/context in the state
// wins, and live-only facts (activity/status/tool/compaction) come from the
// journal. See docs/M20-BOARD-LIVE.md.

const (
	// livePlainLogFilename is the older plain-JSONL artifact name accepted for
	// copied homes; the current artifact is journal.LogFilename.
	livePlainLogFilename = "session.v4.jsonl"
	// liveMaxTitleRunes bounds the effective session title in the snapshot.
	liveMaxTitleRunes = 200
	// liveFallbackTitleRunes bounds the first-prompt fallback title, matching
	// the journal picker's 80-rune fallback.
	liveFallbackTitleRunes = 80
	// liveMaxFieldBytes bounds provider/model/effort/tool names from the journal.
	liveMaxFieldBytes = 128
	// liveMaxErrorRunes bounds a journal-derived error string shown in the board.
	liveMaxErrorRunes = 256
)

// LiveOptions selects the home and optional session observed in live mode.
type LiveOptions struct {
	// Home is the harness home whose sessions/ root is observed. A copied or
	// staged home is allowed; the CLI refuses a path overlapping a live home
	// before calling the reader.
	Home string
	// SessionID pins one session; empty selects the most recently modified
	// v4 journal under <Home>/sessions.
	SessionID string
	// Now fixes the clock used for activity age and timestamps (tests); zero
	// means time.Now().
	Now time.Time
}

// LiveTool is the latest recorded tool/call row.
type LiveTool struct {
	Name   string `json:"name"`
	CallID string `json:"callId,omitempty"`
	Turn   int    `json:"turn,omitempty"`
	Step   int    `json:"step,omitempty"`
	At     string `json:"at,omitempty"`
	AtMs   int64  `json:"atMs,omitempty"`
}

// LiveActivity is the last-activity view of a journal. LastAt is the last
// event time, falling back to the header createdAt for a header-only journal.
type LiveActivity struct {
	LastAt        string `json:"lastAt,omitempty"`
	LastAtMs      int64  `json:"lastAtMs,omitempty"`
	LastEventType string `json:"lastEventType,omitempty"`
	LastSeq       int64  `json:"lastSeq,omitempty"`
	EventCount    int64  `json:"eventCount"`
	AgeSeconds    int64  `json:"ageSeconds"`
	Torn          bool   `json:"torn,omitempty"`
	TornAt        int64  `json:"tornAt,omitempty"`
	Bytes         int64  `json:"bytes,omitempty"`
	Mtime         string `json:"mtime,omitempty"`
	MtimeMs       int64  `json:"mtimeMs,omitempty"`
}

// LiveContext is the context-pressure view derived from the journal: the tied
// context window comes from the last request/context row (or the legacy
// request/header config.contextWindow), and the billed prompt size comes from
// the last assistant/message usage (input + cache read + cache write). Percent
// is only reported when both are known.
type LiveContext struct {
	Phase     string `json:"phase,omitempty"` // working, ok, or empty (unknown)
	Percent   *int   `json:"percent,omitempty"`
	Note      string `json:"note,omitempty"` // e.g. "21k/49k" (approximate)
	Window    int    `json:"window,omitempty"`
	Tokens    int    `json:"tokens,omitempty"`
	Source    string `json:"source,omitempty"` // usage, or empty when no billed usage row exists
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// LiveCompaction is the compaction-bracket view: compacting while a
// compaction/start has no matching compaction/end, compacted after at least one
// successful close, error after the latest close carried an error, else ok.
type LiveCompaction struct {
	Phase    string `json:"phase,omitempty"` // ok, compacting, compacted, error, unknown
	Active   bool   `json:"active"`
	Count    int    `json:"count"`
	ID       string `json:"id,omitempty"`
	LastAt   string `json:"lastAt,omitempty"`
	LastAtMs int64  `json:"lastAtMs,omitempty"`
	Error    string `json:"error,omitempty"`
}

// LiveSnapshot is the complete read-only derived view of one session journal.
// Found=false means live mode is active but no journal was discovered (or an
// explicit session was not found; the CLI reports that case as an error).
type LiveSnapshot struct {
	Home         string `json:"home,omitempty"`
	SessionsRoot string `json:"sessionsRoot,omitempty"`
	Found        bool   `json:"found"`
	Error        string `json:"error,omitempty"`

	SessionID   string `json:"sessionId,omitempty"`
	JournalPath string `json:"journalPath,omitempty"`
	Project     string `json:"project,omitempty"`
	Title       string `json:"title,omitempty"`
	TitleSource string `json:"titleSource,omitempty"` // session/title, firstPrompt, or sessionId
	Cwd         string `json:"cwd,omitempty"`
	AgentPreset string `json:"agentPreset,omitempty"`
	CreatedAt   string `json:"createdAt,omitempty"`
	CreatedAtMs int64  `json:"createdAtMs,omitempty"`

	Provider    string `json:"provider,omitempty"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	Mode        string `json:"mode,omitempty"` // local, remote, or empty (unknown)
	Route       string `json:"route,omitempty"`
	RouteSource string `json:"routeSource,omitempty"` // request/header, request/context, model/selection, or none
	MaxTokens   int    `json:"maxTokens,omitempty"`

	Status         string    `json:"status,omitempty"` // working, idle, compacting, error, aborted, max-tokens, or unknown
	Turn           int       `json:"turn,omitempty"`
	Step           int       `json:"step,omitempty"`
	TurnOpen       bool      `json:"turnOpen"`
	StepOpen       bool      `json:"stepOpen"`
	LastTurnReason string    `json:"lastTurnReason,omitempty"`
	LatestTool     *LiveTool `json:"latestTool,omitempty"`

	Activity   LiveActivity   `json:"activity"`
	Context    LiveContext    `json:"context"`
	Compaction LiveCompaction `json:"compaction"`
}

// liveCandidate is one discoverable journal artifact under <home>/sessions.
type liveCandidate struct {
	path       string
	project    string
	sessionDir string
	mtimeNs    int64
	mtimeMs    int64
	size       int64
}

// LiveReader is a stateful, read-only journal observer. It caches the last
// successful read by (path, mtime, size) so a ~1s poll does not re-decode an
// unchanged journal, and caches a decode error for the same unchanged signature
// so a corrupt tail is not re-parsed every tick. It never writes, takes no
// lease, and makes no network call.
type LiveReader struct {
	opts LiveOptions

	mu       sync.Mutex
	lastSig  string
	lastSnap *LiveSnapshot
	lastErr  error
}

// NewLiveReader builds a reader for one home/session selection.
func NewLiveReader(opts LiveOptions) *LiveReader {
	return &LiveReader{opts: opts}
}

// ReadLive performs one read-only observation (a fresh, uncached reader).
func ReadLive(opts LiveOptions) (*LiveSnapshot, error) {
	return NewLiveReader(opts).Read(opts.Now)
}

// DiscoverLiveJournal locates a v4 journal without reading its body. With an
// empty sessionID it returns the newest candidate under <home>/sessions and
// found=false when there is none; a pinned but missing session id is a data
// error. It is used by the CLI to fail fast on a mistyped --session before the
// TUI takes over the terminal.
func DiscoverLiveJournal(home, sessionID string) (path, project string, found bool, err error) {
	home = strings.TrimSpace(home)
	if home == "" {
		return "", "", false, journal.Usagef("live home must not be blank")
	}
	homeAbs, absErr := filepath.Abs(home)
	if absErr != nil {
		return "", "", false, fmt.Errorf("resolve live home %q: %w", home, absErr)
	}
	candidate, findErr := findLiveCandidate(filepath.Clean(homeAbs), strings.TrimSpace(sessionID))
	if findErr != nil {
		return "", "", false, findErr
	}
	if candidate == nil {
		return "", "", false, nil
	}
	return candidate.path, candidate.project, true, nil
}

// Read returns the current journal snapshot. It discovers the newest (or the
// pinned) journal on every call, re-decodes only when the path, mtime or size
// changed, and never writes or locks the home. A journal with a torn final frame
// yields a snapshot of its complete prefix with Activity.Torn=true. A missing
// auto-discovered session yields a Found=false snapshot with a reason; a missing
// explicit session is a data error. A corrupt container is a data error.
func (r *LiveReader) Read(now time.Time) (*LiveSnapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now.IsZero() {
		now = r.opts.Now
	}
	if now.IsZero() {
		now = time.Now()
	}
	home := strings.TrimSpace(r.opts.Home)
	if home == "" {
		return nil, journal.Usagef("live home must not be blank")
	}
	homeAbs, err := filepath.Abs(home)
	if err != nil {
		return nil, fmt.Errorf("resolve live home %q: %w", home, err)
	}
	homeAbs = filepath.Clean(homeAbs)
	sessionID := strings.TrimSpace(r.opts.SessionID)
	root := journal.SessionsRoot(homeAbs)

	for attempt := 0; attempt < 2; attempt++ {
		candidate, findErr := findLiveCandidate(homeAbs, sessionID)
		if findErr != nil {
			r.lastSig = ""
			return nil, findErr
		}
		if candidate == nil {
			snap := missingLiveSnapshot(homeAbs, root)
			r.lastSig = ""
			r.lastSnap = nil
			r.lastErr = nil
			return withLiveAge(snap, now), nil
		}
		signature := liveSignature(candidate)
		if signature == r.lastSig {
			if r.lastErr != nil {
				return nil, r.lastErr
			}
			if r.lastSnap != nil {
				return withLiveAge(r.lastSnap, now), nil
			}
		}
		snap, readErr := readLiveCandidate(candidate, homeAbs, root, now)
		if readErr != nil {
			if errors.Is(readErr, fs.ErrNotExist) && attempt == 0 {
				// The journal rotated between discovery and read; rediscover once.
				continue
			}
			r.lastSig = signature
			r.lastErr = readErr
			return nil, readErr
		}
		r.lastSig = signature
		r.lastSnap = snap
		r.lastErr = nil
		return snap, nil
	}
	return nil, journal.Dataf("live journal under %s changed while it was being read", root)
}

// liveSignature identifies one candidate's observed bytes for the mtime cache.
func liveSignature(candidate *liveCandidate) string {
	return fmt.Sprintf("%s|%d|%d", candidate.path, candidate.mtimeNs, candidate.size)
}

// findLiveCandidate discovers the pinned session journal, or the most recently
// modified v4 journal under <home>/sessions. It returns (nil, nil) when no
// journal exists and no session id was pinned. An unreadable sessions root or a
// pinned-but-missing session is an error.
func findLiveCandidate(home, sessionID string) (*liveCandidate, error) {
	candidates, err := liveCandidates(home)
	if err != nil {
		return nil, err
	}
	if sessionID != "" {
		segment, encodeErr := journal.EncodeSegment(sessionID)
		if encodeErr != nil {
			return nil, journal.Usagef("live session id %q: %v", sessionID, encodeErr)
		}
		for index := range candidates {
			if candidates[index].sessionDir == segment {
				return &candidates[index], nil
			}
		}
		return nil, journal.Dataf("live session %q not found under %s", sessionID, journal.SessionsRoot(home))
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	return &candidates[0], nil
}

// liveCandidates scans <home>/sessions for v4 journals, newest mtime first.
// Subagent journals are not filtered: the newest journal wins and --session pins
// an exact session id (docs/M20-BOARD-LIVE.md § limits).
func liveCandidates(home string) ([]liveCandidate, error) {
	root := journal.SessionsRoot(home)
	projects, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read live sessions root %s: %w", root, err)
	}
	candidates := make([]liveCandidate, 0, len(projects))
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		projectDir := filepath.Join(root, project.Name())
		sessions, readErr := os.ReadDir(projectDir)
		if readErr != nil {
			continue
		}
		for _, session := range sessions {
			if !session.IsDir() {
				continue
			}
			directory := filepath.Join(projectDir, session.Name())
			path := liveJournalInDir(directory)
			if path == "" {
				continue
			}
			info, statErr := os.Stat(path)
			if statErr != nil || !info.Mode().IsRegular() {
				continue
			}
			candidates = append(candidates, liveCandidate{
				path:       path,
				project:    project.Name(),
				sessionDir: session.Name(),
				mtimeNs:    info.ModTime().UnixNano(),
				mtimeMs:    info.ModTime().UnixMilli(),
				size:       info.Size(),
			})
		}
	}
	sort.SliceStable(candidates, func(left, right int) bool {
		if candidates[left].mtimeNs != candidates[right].mtimeNs {
			return candidates[left].mtimeNs > candidates[right].mtimeNs
		}
		if candidates[left].size != candidates[right].size {
			return candidates[left].size > candidates[right].size
		}
		return candidates[left].path < candidates[right].path
	})
	return candidates, nil
}

// liveJournalInDir returns the v4 journal artifact inside one session directory:
// the current zstd artifact first, then the older plain JSONL name.
func liveJournalInDir(directory string) string {
	for _, name := range []string{journal.LogFilename, livePlainLogFilename} {
		path := filepath.Join(directory, name)
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

// missingLiveSnapshot is the snapshot of a home with no discoverable session.
func missingLiveSnapshot(home, root string) *LiveSnapshot {
	return &LiveSnapshot{
		Home:         home,
		SessionsRoot: root,
		Found:        false,
		Error:        fmt.Sprintf("no session journal found under %s", root),
		Status:       "unknown",
		Compaction:   LiveCompaction{Phase: "unknown"},
	}
}

// readLiveCandidate reads and derives one candidate journal. The read is
// strictly read-only (os.ReadFile); a torn final frame is decoded from the
// complete prefix that Analyze validated.
func readLiveCandidate(candidate *liveCandidate, home, root string, now time.Time) (*LiveSnapshot, error) {
	contents, err := os.ReadFile(candidate.path)
	if err != nil {
		return nil, fmt.Errorf("read live journal %s: %w", candidate.path, err)
	}
	encoding, err := journal.DetectEncoding(candidate.path)
	if err != nil {
		return nil, journal.Dataf("live journal %s: %v", candidate.path, err)
	}
	analyzed, err := journal.Analyze(contents, encoding, journal.AnalyzeOptions{})
	if err != nil {
		return nil, journal.Dataf("live journal %s: %v", candidate.path, err)
	}
	if analyzed.Header == nil {
		return nil, journal.Dataf("live journal %s has no session header", candidate.path)
	}
	if analyzed.Header.Version != journal.SessionFormatVersion {
		return nil, journal.Dataf("live journal %s is v%d; live observation reads v%d only", candidate.path, analyzed.Header.Version, journal.SessionFormatVersion)
	}
	complete := contents
	if analyzed.TornStart != nil {
		complete = contents[:analyzed.CompleteBytes]
	}
	events, err := decodeLiveEvents(complete, encoding)
	if err != nil {
		return nil, journal.Dataf("live journal %s: %v", candidate.path, err)
	}
	return withLiveAge(deriveLiveSnapshot(analyzed, events, candidate, home, root), now), nil
}

// decodeLiveEvents decodes every event row of an already validated complete
// prefix. The header row/frame is skipped. Unknown event types are kept as raw
// rows so the derivation can ignore them.
func decodeLiveEvents(complete []byte, encoding string) ([]journal.RawEvent, error) {
	switch encoding {
	case journal.EncodingZstd:
		frames, tornStart, err := journal.ScanZstdFrames(complete)
		if err != nil {
			return nil, err
		}
		if tornStart >= 0 {
			return nil, fmt.Errorf("unexpected torn frame at byte %d in the complete prefix", tornStart)
		}
		events := make([]journal.RawEvent, 0, len(frames))
		for index, frame := range frames {
			plaintext, err := journal.DecodeFrame(complete, frame)
			if err != nil {
				return nil, err
			}
			if index == 0 {
				continue // the first frame is exactly the session header line
			}
			rows, terminated := splitLiveRecords(plaintext)
			if !terminated {
				return nil, fmt.Errorf("frame at byte %d contains an unterminated row", frame.Start)
			}
			for _, row := range rows {
				event, err := decodeLiveRow(row)
				if err != nil {
					return nil, err
				}
				events = append(events, event)
			}
		}
		return events, nil
	case journal.EncodingNone:
		lines := bytes.Split(complete, []byte{'\n'})
		events := make([]journal.RawEvent, 0, len(lines))
		for index, line := range lines {
			row := bytes.TrimSuffix(line, []byte{'\r'})
			if len(row) == 0 {
				continue
			}
			if index == 0 {
				continue // header line
			}
			event, err := decodeLiveRow(row)
			if err != nil {
				return nil, err
			}
			events = append(events, event)
		}
		return events, nil
	default:
		return nil, fmt.Errorf("unsupported journal encoding %q", encoding)
	}
}

// splitLiveRecords splits newline-terminated JSONL bytes into event rows.
func splitLiveRecords(plaintext []byte) ([][]byte, bool) {
	if len(plaintext) == 0 {
		return nil, true
	}
	if plaintext[len(plaintext)-1] != '\n' {
		return nil, false
	}
	return bytes.Split(plaintext[:len(plaintext)-1], []byte{'\n'}), true
}

// decodeLiveRow parses one stored event row envelope.
func decodeLiveRow(row []byte) (journal.RawEvent, error) {
	var event journal.RawEvent
	if err := json.Unmarshal(row, &event); err != nil {
		return journal.RawEvent{}, fmt.Errorf("event row is not a JSON object: %w", err)
	}
	if event.Type == "" {
		return journal.RawEvent{}, fmt.Errorf("event row has no type")
	}
	return event, nil
}

// deriveLiveSnapshot folds the decoded event rows into the live view. Known
// rows are parsed tolerantly: an unknown or malformed payload is ignored rather
// than breaking the whole board (the container itself was validated by Analyze).
func deriveLiveSnapshot(analyzed *journal.Journal, events []journal.RawEvent, candidate *liveCandidate, home, root string) *LiveSnapshot {
	header := analyzed.Header
	snap := &LiveSnapshot{
		Home:         home,
		SessionsRoot: root,
		Found:        true,
		JournalPath:  candidate.path,
		Project:      candidate.project,
		TitleSource:  "sessionId",
		Status:       "unknown",
	}
	if header != nil {
		snap.SessionID = header.ID
		if snap.SessionID == "" {
			snap.SessionID = candidate.sessionDir
		}
		if header.Cwd != nil {
			snap.Cwd = clipRunes(strings.TrimSpace(*header.Cwd), liveMaxFieldBytes*4)
		}
		if header.AgentPreset != nil {
			snap.AgentPreset = clipRunes(strings.TrimSpace(*header.AgentPreset), liveMaxFieldBytes)
		}
		if header.CreatedAt > 0 {
			snap.CreatedAtMs = header.CreatedAt
			snap.CreatedAt = formatLiveInstant(header.CreatedAt)
		}
	}
	if snap.SessionID == "" {
		snap.SessionID = candidate.sessionDir
	}

	// Activity: last event time/type/seq, torn flag, artifact facts.
	snap.Activity = LiveActivity{
		EventCount: analyzed.EventCount,
		Torn:       analyzed.TornStart != nil,
		Bytes:      analyzed.Bytes,
		MtimeMs:    candidate.mtimeMs,
		Mtime:      formatLiveInstant(candidate.mtimeMs),
	}
	if analyzed.TornStart != nil {
		snap.Activity.TornAt = *analyzed.TornStart
	}
	lastAtMs := snap.CreatedAtMs
	if len(events) > 0 {
		last := events[len(events)-1]
		lastAtMs = last.Time
		snap.Activity.LastEventType = last.Type
		snap.Activity.LastSeq = last.Seq
	} else if analyzed.LastEventTime != nil {
		lastAtMs = *analyzed.LastEventTime
	}
	if lastAtMs > 0 {
		snap.Activity.LastAtMs = lastAtMs
		snap.Activity.LastAt = formatLiveInstant(lastAtMs)
	}

	// Derivation accumulators.
	var (
		titleValue string

		firstPrompt string

		selectionProvider, selectionModel, selectionEffort string

		headerProvider, headerModel, headerEffort string
		headerMaxTokens                           int
		headerWindow                              int
		headerAt                                  int64

		contextProvider, contextModel string
		contextWindow                 int
		contextAt                     int64

		usageTokens int
		usageAt     int64
		usageSeen   bool

		turn            int
		step            int
		turnOpen        bool
		stepOpen        bool
		lastTurnReason  string
		latestTool      *LiveTool
		compactionOpen  *liveCompactionOpen
		compactionCount int
		compactionID    string
		compactionAt    int64
		compactionOut   string
		compactionErr   string
	)

	for _, event := range events {
		switch event.Type {
		case "session/title":
			var payload struct {
				Title string `json:"title"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				if title := strings.TrimSpace(payload.Title); title != "" {
					titleValue = title
				}
			}
		case "user/message":
			if firstPrompt != "" {
				continue
			}
			var payload struct {
				Role    string `json:"role"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
				Source struct {
					Kind string `json:"kind"`
				} `json:"source"`
			}
			if json.Unmarshal(event.Data, &payload) == nil && payload.Source.Kind == "user" {
				var text strings.Builder
				for _, block := range payload.Content {
					if block.Type == "text" {
						text.WriteString(block.Text)
					}
				}
				firstPrompt = strings.TrimSpace(text.String())
			}
		case "model/selection":
			var payload struct {
				Provider        string `json:"provider"`
				Model           string `json:"model"`
				ReasoningEffort string `json:"reasoningEffort"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				if provider := clipRunes(strings.TrimSpace(payload.Provider), liveMaxFieldBytes); provider != "" {
					selectionProvider = provider
				}
				if model := clipRunes(strings.TrimSpace(payload.Model), liveMaxFieldBytes); model != "" {
					selectionModel = model
				}
				if effort := clipRunes(strings.TrimSpace(payload.ReasoningEffort), liveMaxFieldBytes); effort != "" {
					selectionEffort = effort
				}
			}
		case "request/header":
			var payload struct {
				Header struct {
					Config struct {
						Provider        string `json:"provider"`
						Model           string `json:"model"`
						ReasoningEffort string `json:"reasoningEffort"`
						MaxTokens       int    `json:"maxTokens"`
						ContextWindow   int    `json:"contextWindow"` // M2 wrote the window here; reader tolerated it
					} `json:"config"`
				} `json:"header"`
				Provider string `json:"provider"`
				Model    string `json:"model"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				provider := strings.TrimSpace(payload.Header.Config.Provider)
				if provider == "" {
					provider = strings.TrimSpace(payload.Provider)
				}
				model := strings.TrimSpace(payload.Header.Config.Model)
				if model == "" {
					model = strings.TrimSpace(payload.Model)
				}
				effort := strings.TrimSpace(payload.Header.Config.ReasoningEffort)
				changed := false
				if provider != "" {
					headerProvider = clipRunes(provider, liveMaxFieldBytes)
					changed = true
				}
				if model != "" {
					headerModel = clipRunes(model, liveMaxFieldBytes)
					changed = true
				}
				if effort != "" {
					headerEffort = clipRunes(effort, liveMaxFieldBytes)
					changed = true
				}
				if payload.Header.Config.MaxTokens > 0 {
					headerMaxTokens = payload.Header.Config.MaxTokens
				}
				if payload.Header.Config.ContextWindow > 0 {
					headerWindow = payload.Header.Config.ContextWindow
				}
				if changed || payload.Header.Config.MaxTokens > 0 || payload.Header.Config.ContextWindow > 0 {
					headerAt = event.Time
				}
			}
		case "request/context":
			var payload struct {
				Provider      string `json:"provider"`
				Model         string `json:"model"`
				ContextWindow int    `json:"contextWindow"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				changed := false
				if provider := clipRunes(strings.TrimSpace(payload.Provider), liveMaxFieldBytes); provider != "" {
					contextProvider = provider
					changed = true
				}
				if model := clipRunes(strings.TrimSpace(payload.Model), liveMaxFieldBytes); model != "" {
					contextModel = model
					changed = true
				}
				if payload.ContextWindow > 0 {
					contextWindow = payload.ContextWindow
					changed = true
				}
				if changed {
					contextAt = event.Time
				}
			}
		case "assistant/message":
			var payload struct {
				Turn  int `json:"turn"`
				Step  int `json:"step"`
				Usage *struct {
					InputTokens      int  `json:"inputTokens"`
					OutputTokens     int  `json:"outputTokens"`
					CacheReadTokens  *int `json:"cacheReadTokens"`
					CacheWriteTokens *int `json:"cacheWriteTokens"`
				} `json:"usage"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				if payload.Turn > 0 {
					turn = payload.Turn
				}
				if payload.Step > 0 {
					step = payload.Step
				}
				if payload.Usage != nil {
					total := payload.Usage.InputTokens
					if payload.Usage.CacheReadTokens != nil {
						total += *payload.Usage.CacheReadTokens
					}
					if payload.Usage.CacheWriteTokens != nil {
						total += *payload.Usage.CacheWriteTokens
					}
					if total < 0 {
						total = 0
					}
					usageTokens = total
					usageAt = event.Time
					usageSeen = true
				}
			}
		case "turn/start":
			var payload struct {
				Turn int `json:"turn"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				turnOpen = true
				stepOpen = false
				step = 0
				lastTurnReason = ""
				if payload.Turn > 0 {
					turn = payload.Turn
				}
			}
		case "step/start":
			var payload struct {
				Turn int `json:"turn"`
				Step int `json:"step"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				turnOpen = true
				stepOpen = true
				if payload.Turn > 0 {
					turn = payload.Turn
				}
				if payload.Step > 0 {
					step = payload.Step
				}
				lastTurnReason = ""
			}
		case "step/end":
			stepOpen = false
		case "turn/end":
			var payload struct {
				Turn   int             `json:"turn"`
				Reason json.RawMessage `json:"reason"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				turnOpen = false
				stepOpen = false
				if payload.Turn > 0 {
					turn = payload.Turn
				}
				lastTurnReason = liveReasonKind(payload.Reason)
			}
		case "tool/call":
			var payload struct {
				Turn   int    `json:"turn"`
				Step   int    `json:"step"`
				CallID string `json:"callId"`
				Name   string `json:"name"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				if payload.Turn > 0 {
					turn = payload.Turn
				}
				if payload.Step > 0 {
					step = payload.Step
				}
				name := clipRunes(strings.TrimSpace(payload.Name), liveMaxFieldBytes)
				if name != "" {
					latestTool = &LiveTool{
						Name:   name,
						CallID: clipRunes(strings.TrimSpace(payload.CallID), liveMaxFieldBytes),
						Turn:   payload.Turn,
						Step:   payload.Step,
						AtMs:   event.Time,
						At:     formatLiveInstant(event.Time),
					}
				}
			}
		case "compaction/start":
			var payload struct {
				CompactionID string `json:"compactionId"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				compactionOpen = &liveCompactionOpen{
					id:   clipRunes(strings.TrimSpace(payload.CompactionID), liveMaxFieldBytes),
					atMs: event.Time,
				}
			}
		case "compaction/summary":
			var payload struct {
				CompactionID string `json:"compactionId"`
			}
			if json.Unmarshal(event.Data, &payload) == nil && compactionOpen != nil {
				id := strings.TrimSpace(payload.CompactionID)
				if id == compactionOpen.id || id == "" {
					compactionOpen.atMs = event.Time
				}
			}
		case "compaction/end":
			var payload struct {
				CompactionID string          `json:"compactionId"`
				Error        json.RawMessage `json:"error"`
			}
			if json.Unmarshal(event.Data, &payload) == nil {
				id := clipRunes(strings.TrimSpace(payload.CompactionID), liveMaxFieldBytes)
				if compactionOpen != nil && (id == compactionOpen.id || id == "") {
					compactionID = compactionOpen.id
					if compactionID == "" {
						compactionID = id
					}
					compactionAt = event.Time
					if reason := liveErrorText(payload.Error); reason != "" {
						compactionOut = "error"
						compactionErr = clipRunes(reason, liveMaxErrorRunes)
					} else {
						compactionOut = "success"
						compactionErr = ""
						compactionCount++
					}
					compactionOpen = nil
				}
			}
		case "session/end-seed":
			// An end-seed boundary ends an earlier lifecycle; an unmatched
			// compaction/start before it is historical, not live (the DSH
			// region.ts rule the M6 surface fold applies).
			compactionOpen = nil
		}
	}

	// Route precedence: the latest request/header (the route the session
	// actually last ran) wins; request/context fills gaps; model/selection is
	// the durable fallback when no request row exists.
	provider, model, effort := "", "", ""
	routeSource := "none"
	if selectionProvider != "" || selectionModel != "" || selectionEffort != "" {
		provider, model, effort = selectionProvider, selectionModel, selectionEffort
		routeSource = "model/selection"
	}
	if contextProvider != "" || contextModel != "" {
		if contextProvider != "" {
			provider = contextProvider
		}
		if contextModel != "" {
			model = contextModel
		}
		routeSource = "request/context"
	}
	if headerProvider != "" || headerModel != "" || headerEffort != "" {
		if headerProvider != "" {
			provider = headerProvider
		}
		if headerModel != "" {
			model = headerModel
		}
		if headerEffort != "" {
			effort = headerEffort
		}
		routeSource = "request/header"
	}
	snap.Provider = provider
	snap.Model = model
	snap.Effort = effort
	snap.RouteSource = routeSource
	snap.MaxTokens = headerMaxTokens
	liveBrain := liveBrainFor(provider, model)
	snap.Mode = liveBrain.Mode
	snap.Route = FormatRoute(liveBrain)

	// Effective title: explicit session/title, then the first human prompt
	// (first line, bounded), then the session id.
	switch {
	case strings.TrimSpace(titleValue) != "":
		snap.Title = clipRunes(strings.TrimSpace(titleValue), liveMaxTitleRunes)
		snap.TitleSource = "session/title"
	case firstPrompt != "":
		line := firstPrompt
		if index := strings.IndexByte(line, '\n'); index >= 0 {
			line = line[:index]
		}
		snap.Title = clipRunes(strings.TrimSpace(line), liveFallbackTitleRunes)
		snap.TitleSource = "firstPrompt"
	default:
		snap.Title = snap.SessionID
		snap.TitleSource = "sessionId"
	}

	// Turn/step/status.
	snap.Turn = turn
	snap.Step = step
	snap.TurnOpen = turnOpen
	snap.StepOpen = stepOpen
	snap.LastTurnReason = lastTurnReason
	snap.LatestTool = latestTool
	switch {
	case compactionOpen != nil:
		snap.Status = "compacting"
	case turnOpen:
		snap.Status = "working"
	case lastTurnReason != "":
		switch lastTurnReason {
		case "completed":
			snap.Status = "idle"
		default:
			snap.Status = lastTurnReason
		}
	case len(events) > 0:
		snap.Status = "idle"
	default:
		snap.Status = "unknown"
	}

	// Context pressure. The window is the last routed request/context window
	// (falling back to the legacy request/header config.contextWindow); the
	// billed prompt size is the last assistant/message usage.
	window := contextWindow
	if window <= 0 {
		window = headerWindow
	}
	liveContext := LiveContext{Phase: ""}
	if len(events) > 0 {
		liveContext.Phase = "ok"
		if turnOpen || compactionOpen != nil {
			liveContext.Phase = "working"
		}
	}
	liveContext.Window = window
	if usageSeen {
		liveContext.Tokens = usageTokens
		liveContext.Source = "usage"
		if window > 0 {
			percent := int(math.Round(float64(usageTokens) * 100 / float64(window)))
			if percent < 0 {
				percent = 0
			}
			if percent > 100 {
				percent = 100
			}
			liveContext.Percent = &percent
			liveContext.Note = formatLiveTokenPair(usageTokens, window)
		}
	}
	contextUpdated := maxLiveInt64(usageAt, contextAt, headerAt)
	if contextUpdated > 0 {
		liveContext.UpdatedAt = formatLiveInstant(contextUpdated)
	}
	snap.Context = liveContext

	// Compaction phase.
	compaction := LiveCompaction{Phase: "ok", Count: compactionCount}
	switch {
	case compactionOpen != nil:
		compaction.Phase = "compacting"
		compaction.Active = true
		compaction.ID = compactionOpen.id
		compaction.LastAtMs = compactionOpen.atMs
	case compactionOut == "error":
		compaction.Phase = "error"
		compaction.ID = compactionID
		compaction.Error = compactionErr
		compaction.LastAtMs = compactionAt
	case compactionCount > 0:
		compaction.Phase = "compacted"
		compaction.ID = compactionID
		compaction.LastAtMs = compactionAt
	}
	if compaction.LastAtMs > 0 {
		compaction.LastAt = formatLiveInstant(compaction.LastAtMs)
	}
	snap.Compaction = compaction

	return snap
}

// liveCompactionOpen is one unmatched compaction/start bracket.
type liveCompactionOpen struct {
	id   string
	atMs int64
}

// liveBrainFor projects a journal route onto the board's Brain display model.
// The durable local route name (local-llama-cpp) maps to the "local" mode.
func liveBrainFor(provider, model string) Brain {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if provider == "" && model == "" {
		return Brain{}
	}
	mode := ModeRemote
	if strings.EqualFold(provider, local.LocalRouteName) || strings.EqualFold(provider, "local") {
		mode = ModeLocal
	}
	return Brain{Mode: mode, Provider: provider, Model: model}
}

// FormatLiveContext renders the journal-derived context/compaction pressure:
// "working · 43% · 21k/49k", "working", "ok", or "" when nothing is derivable.
func FormatLiveContext(live *LiveSnapshot) string {
	if live == nil || !live.Found {
		return ""
	}
	return FormatContext(Context{Phase: live.Context.Phase, Percent: live.Context.Percent, Note: live.Context.Note})
}

// FormatLiveTitle renders the effective session title (fallback: session id),
// terminal-sanitized; "" when no session is found.
func FormatLiveTitle(live *LiveSnapshot) string {
	if live == nil || !live.Found {
		return ""
	}
	title := strings.TrimSpace(tui.SanitizeTerminalLine(live.Title))
	if title == "" {
		title = strings.TrimSpace(tui.SanitizeTerminalLine(live.SessionID))
	}
	return title
}

// FormatLiveActivity renders the last activity as "11:21 · 1 мин назад" (local
// time), optionally marked " · torn" when the journal's final frame is
// incomplete. "" when no activity is known.
func FormatLiveActivity(live *LiveSnapshot, now time.Time, loc *time.Location) string {
	if live == nil || !live.Found || live.Activity.LastAtMs <= 0 {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	if loc == nil {
		loc = time.Local
	}
	at := time.UnixMilli(live.Activity.LastAtMs)
	when := FormatWhen(at.UTC().Format(time.RFC3339), now, loc)
	duration := now.Sub(at)
	if duration < 0 {
		duration = 0
	}
	age := FormatAge(duration)
	parts := make([]string, 0, 3)
	if when != "" {
		parts = append(parts, when)
	}
	if age != "" {
		parts = append(parts, age)
	}
	if live.Activity.Torn {
		parts = append(parts, "torn")
	}
	return strings.Join(parts, " · ")
}

// FormatAge renders a duration as a short Russian relative age: "только что"
// under a minute, then minutes, hours, or days.
func FormatAge(duration time.Duration) string {
	if duration < time.Minute {
		return "только что"
	}
	if duration < time.Hour {
		return fmt.Sprintf("%d мин назад", int(duration/time.Minute))
	}
	if duration < 24*time.Hour {
		return fmt.Sprintf("%d ч назад", int(duration/time.Hour))
	}
	return fmt.Sprintf("%d дн назад", int(duration/(24*time.Hour)))
}

// FormatLiveStatus renders the current status/step/tool summary:
//
//	working · turn 2 · step 3 · tool read
//	idle · turn 2
//	compacting · turn 2
//	unknown
//
// Only an open step shows its number; a closed step keeps the last number in
// the snapshot but is not painted as current.
func FormatLiveStatus(live *LiveSnapshot) string {
	if live == nil || !live.Found {
		return "unknown"
	}
	status := strings.TrimSpace(tui.SanitizeTerminalLine(live.Status))
	if status == "" {
		status = "unknown"
	}
	parts := []string{status}
	if live.Turn > 0 {
		parts = append(parts, fmt.Sprintf("turn %d", live.Turn))
	}
	if live.StepOpen && live.Step > 0 {
		parts = append(parts, fmt.Sprintf("step %d", live.Step))
	}
	// The latest tool is a *current* step detail: paint it while a turn is open;
	// after the turn ends it stays in the snapshot (latestTool) without reading
	// as the current action.
	if live.TurnOpen && live.LatestTool != nil {
		if name := strings.TrimSpace(tui.SanitizeTerminalLine(live.LatestTool.Name)); name != "" {
			parts = append(parts, "tool "+name)
		}
	}
	return strings.Join(parts, " · ")
}

// FormatLiveCompaction renders the compaction phase:
//
//	ok
//	compacting
//	compacted · 1 · 11:15
//	error · <reason>
//	unknown
func FormatLiveCompaction(live *LiveSnapshot, now time.Time, loc *time.Location) string {
	if live == nil || !live.Found {
		return "unknown"
	}
	phase := strings.TrimSpace(tui.SanitizeTerminalLine(live.Compaction.Phase))
	switch phase {
	case "", "unknown":
		return "unknown"
	case "compacting":
		return "compacting"
	case "compacted":
		parts := []string{"compacted"}
		if live.Compaction.Count > 0 {
			parts = append(parts, strconv.Itoa(live.Compaction.Count))
		}
		if when := liveTimeText(live.Compaction.LastAtMs, now, loc); when != "" {
			parts = append(parts, when)
		}
		return strings.Join(parts, " · ")
	case "error":
		reason := strings.TrimSpace(tui.SanitizeTerminalLine(live.Compaction.Error))
		if reason == "" {
			return "error"
		}
		return "error · " + reason
	default:
		return phase
	}
}

// FormatLiveRoute renders the journal-derived route together with its source:
// "remote · deepseek-official/deepseek-flash (request/header)".
func FormatLiveRoute(live *LiveSnapshot) string {
	if live == nil || !live.Found {
		return "unknown"
	}
	route := strings.TrimSpace(live.Route)
	if route == "" {
		route = "unknown"
	}
	route = tui.SanitizeTerminalLine(route)
	if source := strings.TrimSpace(live.RouteSource); source != "" && source != "none" {
		route += " (" + tui.SanitizeTerminalLine(source) + ")"
	}
	return route
}

// withLiveAge returns a shallow copy of snap with Activity.AgeSeconds refreshed
// against now, so cached snapshots still report a current age.
func withLiveAge(snap *LiveSnapshot, now time.Time) *LiveSnapshot {
	if snap == nil {
		return nil
	}
	copy := *snap
	if copy.Activity.LastAtMs > 0 && !now.IsZero() {
		age := now.Sub(time.UnixMilli(copy.Activity.LastAtMs))
		if age < 0 {
			age = 0
		}
		copy.Activity.AgeSeconds = int64(age / time.Second)
	}
	return &copy
}

// liveEffectiveBrain returns the header/pane route in live mode: an explicit
// state brain (any of mode/provider/model set) wins, including its balance;
// otherwise the journal-derived route is used and balance stays unknown.
func liveEffectiveBrain(state *State, live *LiveSnapshot) Brain {
	if state != nil && liveStateBrainExplicit(state.Brain) {
		return state.Brain
	}
	if live != nil && live.Found {
		if derived := liveBrainFor(live.Provider, live.Model); derived.Mode != ModeUnknown || derived.Provider != "" || derived.Model != "" {
			return derived
		}
	}
	if state != nil {
		return state.Brain
	}
	return Brain{}
}

// liveEffectiveContext returns the context in live mode: an explicit state
// context (phase/percent/note set) wins; otherwise the journal-derived context
// is used. Clear the explicit snapshot with `lin board context clear`.
func liveEffectiveContext(state *State, live *LiveSnapshot) Context {
	if state != nil && liveStateContextExplicit(state.Context) {
		return state.Context
	}
	if live != nil && live.Found && liveStateContextExplicit(Context{Phase: live.Context.Phase, Percent: live.Context.Percent, Note: live.Context.Note}) {
		out := Context{Phase: live.Context.Phase, Note: live.Context.Note}
		if live.Context.Percent != nil {
			value := *live.Context.Percent
			out.Percent = &value
		}
		return out
	}
	return Context{}
}

// liveStateBrainExplicit reports whether the state carries an explicit brain
// snapshot (so live mode does not replace it).
func liveStateBrainExplicit(brain Brain) bool {
	return brain.Mode != ModeUnknown || strings.TrimSpace(brain.Provider) != "" || strings.TrimSpace(brain.Model) != ""
}

// liveStateContextExplicit reports whether the state carries an explicit
// context snapshot (so live mode does not replace it).
func liveStateContextExplicit(context Context) bool {
	return strings.TrimSpace(context.Phase) != "" || context.Percent != nil || strings.TrimSpace(context.Note) != ""
}

// liveReasonKind extracts the turn/end reason kind from the durable reason
// value (an object {kind, ...}, a string, or absent).
func liveReasonKind(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return clipRunes(strings.TrimSpace(text), liveMaxFieldBytes)
	}
	var object struct {
		Kind    string `json:"kind"`
		Reason  string `json:"reason"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &object) == nil {
		switch {
		case strings.TrimSpace(object.Kind) != "":
			return clipRunes(strings.TrimSpace(object.Kind), liveMaxFieldBytes)
		case strings.TrimSpace(object.Error) != "":
			return "error"
		case strings.TrimSpace(object.Message) != "":
			return "error"
		case strings.TrimSpace(object.Reason) != "":
			return clipRunes(strings.TrimSpace(object.Reason), liveMaxFieldBytes)
		}
	}
	return ""
}

// liveErrorText extracts an error message from a compaction/end error value:
// a string, an object with message/error/code, or any non-null non-empty
// scalar. An absent/null/empty value means success.
func liveErrorText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return clipRunes(strings.TrimSpace(text), liveMaxErrorRunes)
	}
	var object struct {
		Message string `json:"message"`
		Error   string `json:"error"`
		Code    string `json:"code"`
	}
	if json.Unmarshal(raw, &object) == nil {
		switch {
		case strings.TrimSpace(object.Message) != "":
			return clipRunes(strings.TrimSpace(object.Message), liveMaxErrorRunes)
		case strings.TrimSpace(object.Error) != "":
			return clipRunes(strings.TrimSpace(object.Error), liveMaxErrorRunes)
		case strings.TrimSpace(object.Code) != "":
			return clipRunes(strings.TrimSpace(object.Code), liveMaxErrorRunes)
		}
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "{}" || trimmed == `""` || trimmed == "false" {
		return ""
	}
	return clipRunes(trimmed, liveMaxErrorRunes)
}

// formatLiveInstant renders epoch milliseconds as UTC RFC3339.
func formatLiveInstant(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

// liveTimeText renders a stored instant in the board's local time format.
func liveTimeText(ms int64, now time.Time, loc *time.Location) string {
	if ms <= 0 {
		return ""
	}
	return FormatWhen(formatLiveInstant(ms), now, loc)
}

// formatLiveTokenPair renders "21k/49k" (approximate, rounded) for the context
// note. Small counts stay exact ("950/4096").
func formatLiveTokenPair(tokens, window int) string {
	if window <= 0 {
		return ""
	}
	return formatLiveTokens(tokens) + "/" + formatLiveTokens(window)
}

// formatLiveTokens renders a token count compactly: exact below 1000, one
// decimal below 10k, whole thousands at or above 10k.
func formatLiveTokens(count int) string {
	if count < 0 {
		count = 0
	}
	if count < 1000 {
		return strconv.Itoa(count)
	}
	if count >= 10_000 {
		return strconv.Itoa(int(math.Round(float64(count)/1000))) + "k"
	}
	value := math.Round(float64(count)/100) / 10
	if value == math.Trunc(value) {
		return strconv.FormatFloat(value, 'f', 0, 64) + "k"
	}
	return strconv.FormatFloat(value, 'f', 1, 64) + "k"
}

// maxLiveInt64 returns the largest value.
func maxLiveInt64(values ...int64) int64 {
	var highest int64
	for _, value := range values {
		if value > highest {
			highest = value
		}
	}
	return highest
}

// clipRunes bounds a display string to limit runes, marking a cut with "…".
func clipRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	if limit == 1 {
		return "…"
	}
	return string(runes[:limit-1]) + "…"
}
