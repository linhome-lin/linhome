// Package board implements the M19 minimal line board: one terminal screen with
// a status header and two panes ("Окно для тебя" for Dima's notes, "Окно для
// меня" for what Lin is doing), backed by one small JSON state file.
//
// The state file (board-state.json, schemaVersion 1) is the whole contract
// between the home/agent (which updates its own pane and the brain/availability
// header through `lin board ...` subcommands) and Dima (who reads the board and
// may add notes in the TUI). There is no database, no network call, no provider
// spend, and no live-session wiring: the board only renders the state it is
// given. See docs/M19-BOARD.md.
package board

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

const (
	// SchemaVersion is the board-state schema this build reads and writes.
	SchemaVersion = 1
	// StateFileName is the default state file name under a home.
	StateFileName = "board-state.json"
	// DefaultNoteFrom is the author shown when no note author is supplied.
	DefaultNoteFrom = "Dima"
)

// Brain modes. ModeUnknown is the zero value: the state does not say which
// brain is in use.
const (
	ModeLocal   = "local"
	ModeRemote  = "remote"
	ModeUnknown = ""
)

// Availability states.
const (
	AvailabilityFree = "free"
	AvailabilityBusy = "busy"
)

// State bounds. Lists drop their oldest entries and text fields have a hard
// cap so one long-running board cannot grow without limit. The caps are also
// enforced by the CLI and the TUI composer.
const (
	MaxNotes                 = 200
	MaxWorklog               = 100
	MaxNoteBytes             = 4096
	MaxWorklogBytes          = 4096
	MaxTaskBytes             = 1024
	MaxPhaseBytes            = 64
	MaxNoteFromBytes         = 64
	MaxAvailabilityNoteBytes = 512
	MaxBrainFieldBytes       = 128
	MaxCurrencyBytes         = 16
)

// State is the complete board-state document (schemaVersion 1).
//
// Field semantics:
//   - Brain is a snapshot of the chosen route; the board never calls a provider
//     to discover or refresh it. Balance is only meaningful for a remote
//     (rented) brain and is ignored when Mode is local.
//   - Availability is "free" or "busy"; Until is an RFC3339 instant stored in
//     UTC (a bare HH:MM is accepted from a hand-edited file and resolves to the
//     next local occurrence). A busy state whose Until has passed renders as
//     free.
//   - Notes are stored oldest-first and rendered newest-first. Read=false means
//     Lin has not acknowledged the note yet; `lin board note read` flips it.
//   - Worklog entries are stored oldest-first and rendered newest-first.
//   - Context carries a free-form phase label plus an optional percent and note
//     (context pressure / compaction status reported by the home/agent).
//   - Self is the optional M22 "Состояние Лина" block: an explicit self-report
//     plus an auto suggestion derived from local metrics. It is additive (the
//     schemaVersion stays 1); old states load with no self data, and M19/M20
//     readers ignore the unknown field. See self.go and docs/M22-STATE-INDICATOR.md.
type State struct {
	SchemaVersion int            `json:"schemaVersion"`
	UpdatedAt     string         `json:"updatedAt,omitempty"`
	Brain         Brain          `json:"brain"`
	Availability  Availability   `json:"availability"`
	Notes         []Note         `json:"notes"`
	Task          string         `json:"task,omitempty"`
	Worklog       []WorklogEntry `json:"worklog"`
	Context       Context        `json:"context"`
	Self          *SelfState     `json:"self,omitempty"`
}

// Brain is the route/account snapshot shown in the status header.
type Brain struct {
	Mode     string   `json:"mode,omitempty"` // local, remote, or absent (unknown)
	Provider string   `json:"provider,omitempty"`
	Model    string   `json:"model,omitempty"`
	Balance  *Balance `json:"balance,omitempty"`
}

// Balance is the remaining account amount for a remote (rented) brain.
type Balance struct {
	Remaining float64 `json:"remaining"`
	Currency  string  `json:"currency,omitempty"`
}

// Availability is the "Свободен" / "Занят до HH:MM — <note>" header line.
type Availability struct {
	State string `json:"state"`           // free or busy
	Until string `json:"until,omitempty"` // RFC3339 UTC instant (or bare HH:MM from a hand-edited file)
	Note  string `json:"note,omitempty"`  // short reason, e.g. "Работаю. Можешь писать"
}

// Note is one message from Dima to Lin in "Окно для тебя".
type Note struct {
	ID        string `json:"id"`
	From      string `json:"from,omitempty"`
	Text      string `json:"text"`
	CreatedAt string `json:"createdAt,omitempty"`
	Read      bool   `json:"read"`
}

// WorklogEntry is one line in the "Журнал работы" section of "Окно для меня".
type WorklogEntry struct {
	At   string `json:"at,omitempty"`
	Text string `json:"text"`
}

// Context is the context/compaction status shown in "Окно для меня".
type Context struct {
	Phase     string `json:"phase,omitempty"`
	Percent   *int   `json:"percent,omitempty"`
	Note      string `json:"note,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// Default returns an empty, valid board state: brain unknown, availability
// free, no notes, no task, no worklog, no context.
func Default() *State {
	return &State{
		SchemaVersion: SchemaVersion,
		Brain:         Brain{},
		Availability:  Availability{State: AvailabilityFree},
		Notes:         []Note{},
		Worklog:       []WorklogEntry{},
		Context:       Context{},
	}
}

// Load reads the board state at path. A missing file is not an error: it
// returns Default() with exists=false. A malformed or unsupported file returns a
// journal data error (CLI exit 3) and never mutates the file.
func Load(path string) (*State, bool, error) {
	if strings.TrimSpace(path) == "" {
		return nil, false, journal.Usagef("state path must not be blank")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Default(), false, nil
		}
		return nil, false, fmt.Errorf("read state file %s: %w", path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, true, journal.Dataf("state file %s is empty", path)
	}
	state := &State{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(state); err != nil {
		return nil, true, journal.Dataf("state file %s is not valid JSON: %v", path, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, true, journal.Dataf("state file %s has trailing JSON after the state object", path)
		}
		return nil, true, journal.Dataf("state file %s has trailing data: %v", path, err)
	}
	state.normalize()
	if err := state.validate(); err != nil {
		return nil, true, journal.Dataf("state file %s: %v", path, err)
	}
	return state, true, nil
}

// Save writes state to path with a same-directory temporary file, fsync, and a
// rename replace, so a reader never observes a torn JSON document and a crash
// cannot leave a half-written state file under the target name. The parent
// directory is created when missing; the file is chmod 0600 after creation.
// Concurrent writers are last-write-wins (there is no lock).
func Save(path string, state *State) error {
	if strings.TrimSpace(path) == "" {
		return journal.Usagef("state path must not be blank")
	}
	if state == nil {
		return errors.New("cannot save a nil board state")
	}
	document := *state
	if document.SchemaVersion == 0 {
		document.SchemaVersion = SchemaVersion
	}
	data, err := json.MarshalIndent(&document, "", "  ")
	if err != nil {
		return fmt.Errorf("encode board state: %w", err)
	}
	data = append(data, '\n')
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return fmt.Errorf("create state directory %s: %w", directory, err)
	}
	temp, err := os.CreateTemp(directory, ".board-state-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary state file in %s: %w", directory, err)
	}
	tempPath := temp.Name()
	discard := func() {
		_ = temp.Close()
		_ = os.Remove(tempPath)
	}
	if _, err := temp.Write(data); err != nil {
		discard()
		return fmt.Errorf("write state file %s: %w", path, err)
	}
	if err := temp.Sync(); err != nil {
		discard()
		return fmt.Errorf("sync state file %s: %w", path, err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("close state file %s: %w", path, err)
	}
	if err := os.Chmod(tempPath, 0o600); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("set permissions on state file %s: %w", path, err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("replace state file %s: %w", path, err)
	}
	return nil
}

// touch records the update time and keeps the schema version current.
func (s *State) touch(now time.Time) {
	if s.SchemaVersion == 0 {
		s.SchemaVersion = SchemaVersion
	}
	s.UpdatedAt = now.UTC().Format(time.RFC3339)
}

// normalize canonicalizes the fields whose spelling is not significant: the
// schema default, mode/availability case, timestamps to UTC RFC3339, missing
// note authors, and missing note ids. It does not validate; validate reports
// what is still wrong.
func (s *State) normalize() {
	if s.SchemaVersion == 0 {
		s.SchemaVersion = SchemaVersion
	}
	if s.Notes == nil {
		s.Notes = []Note{}
	}
	if s.Worklog == nil {
		s.Worklog = []WorklogEntry{}
	}
	s.UpdatedAt = canonicalTimestamp(s.UpdatedAt)
	s.Brain.Mode = normalizeMode(s.Brain.Mode)
	s.Brain.Provider = strings.TrimSpace(s.Brain.Provider)
	s.Brain.Model = strings.TrimSpace(s.Brain.Model)
	if s.Brain.Balance != nil {
		s.Brain.Balance.Currency = strings.TrimSpace(s.Brain.Balance.Currency)
	}
	s.Availability.State = strings.ToLower(strings.TrimSpace(s.Availability.State))
	if s.Availability.State == "" {
		s.Availability.State = AvailabilityFree
	}
	s.Availability.Until = normalizeUntil(s.Availability.Until)
	s.Availability.Note = strings.TrimSpace(s.Availability.Note)
	s.Task = strings.TrimSpace(s.Task)
	s.Context.Phase = strings.TrimSpace(s.Context.Phase)
	s.Context.Note = strings.TrimSpace(s.Context.Note)
	s.Context.UpdatedAt = canonicalTimestamp(s.Context.UpdatedAt)
	nextID := nextNoteNumber(s.Notes)
	for index := range s.Notes {
		note := &s.Notes[index]
		note.ID = strings.TrimSpace(note.ID)
		if note.ID == "" {
			nextID++
			note.ID = "n-" + strconv.Itoa(nextID)
		}
		note.From = strings.TrimSpace(note.From)
		if note.From == "" {
			note.From = DefaultNoteFrom
		}
		note.Text = strings.TrimSpace(note.Text)
		note.CreatedAt = canonicalTimestamp(note.CreatedAt)
	}
	for index := range s.Worklog {
		s.Worklog[index].At = canonicalTimestamp(s.Worklog[index].At)
		s.Worklog[index].Text = strings.TrimSpace(s.Worklog[index].Text)
	}
	s.normalizeSelf()
}

// validate checks the structural invariants of a normalized state.
func (s *State) validate() error {
	if s.SchemaVersion < 1 || s.SchemaVersion > SchemaVersion {
		return fmt.Errorf("unsupported schemaVersion %d (this lin understands %d)", s.SchemaVersion, SchemaVersion)
	}
	if s.UpdatedAt != "" && !validTimestamp(s.UpdatedAt) {
		return fmt.Errorf("updatedAt %q is not an RFC3339 timestamp", s.UpdatedAt)
	}
	switch s.Brain.Mode {
	case ModeUnknown, ModeLocal, ModeRemote:
	default:
		return fmt.Errorf("brain.mode %q is not local, remote, or unknown", s.Brain.Mode)
	}
	if s.Brain.Balance != nil {
		remaining := s.Brain.Balance.Remaining
		if math.IsNaN(remaining) || math.IsInf(remaining, 0) || remaining < 0 {
			return fmt.Errorf("brain.balance.remaining %v is not a finite non-negative number", remaining)
		}
	}
	switch s.Availability.State {
	case AvailabilityFree, AvailabilityBusy:
	default:
		return fmt.Errorf("availability.state %q is not free or busy", s.Availability.State)
	}
	if s.Availability.Until != "" && !validUntilSyntax(s.Availability.Until) {
		return fmt.Errorf("availability.until %q is not HH:MM or an RFC3339 timestamp", s.Availability.Until)
	}
	if s.Context.Percent != nil && (*s.Context.Percent < 0 || *s.Context.Percent > 100) {
		return fmt.Errorf("context.percent %d is not between 0 and 100", *s.Context.Percent)
	}
	if s.Context.UpdatedAt != "" && !validTimestamp(s.Context.UpdatedAt) {
		return fmt.Errorf("context.updatedAt %q is not an RFC3339 timestamp", s.Context.UpdatedAt)
	}
	seen := make(map[string]bool, len(s.Notes))
	for index, note := range s.Notes {
		if strings.TrimSpace(note.Text) == "" {
			return fmt.Errorf("notes[%d].text must not be empty", index)
		}
		if note.CreatedAt != "" && !validTimestamp(note.CreatedAt) {
			return fmt.Errorf("notes[%d].createdAt %q is not an RFC3339 timestamp", index, note.CreatedAt)
		}
		if seen[note.ID] {
			return fmt.Errorf("notes[%d] duplicates id %q", index, note.ID)
		}
		seen[note.ID] = true
	}
	for index, entry := range s.Worklog {
		if strings.TrimSpace(entry.Text) == "" {
			return fmt.Errorf("worklog[%d].text must not be empty", index)
		}
		if entry.At != "" && !validTimestamp(entry.At) {
			return fmt.Errorf("worklog[%d].at %q is not an RFC3339 timestamp", index, entry.At)
		}
	}
	if err := s.validateSelf(); err != nil {
		return err
	}
	return nil
}

// AddNote appends one note from Dima (oldest-first in the file, newest-first in
// the pane), assigns its id, and marks it unread. Notes are accepted whether or
// not the brain is busy: they wait in the pane for Lin.
func (s *State) AddNote(text, from string, now time.Time) (Note, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Note{}, journal.Usagef("note text must not be empty")
	}
	if len(text) > MaxNoteBytes {
		return Note{}, journal.Usagef("note text is %d bytes; the limit is %d", len(text), MaxNoteBytes)
	}
	from = strings.TrimSpace(from)
	if from == "" {
		from = DefaultNoteFrom
	}
	if len(from) > MaxNoteFromBytes {
		return Note{}, journal.Usagef("note author is %d bytes; the limit is %d", len(from), MaxNoteFromBytes)
	}
	note := Note{
		ID:        "n-" + strconv.Itoa(nextNoteNumber(s.Notes)+1),
		From:      from,
		Text:      text,
		CreatedAt: now.UTC().Format(time.RFC3339),
		Read:      false,
	}
	s.Notes = append(s.Notes, note)
	if len(s.Notes) > MaxNotes {
		s.Notes = append([]Note(nil), s.Notes[len(s.Notes)-MaxNotes:]...)
	}
	s.touch(now)
	return note, nil
}

// MarkRead marks the named notes read, or every note when all is true. It
// returns how many notes changed from unread to read. An unknown specific id is
// a usage error; re-marking an already read note is a no-op.
func (s *State) MarkRead(ids []string, all bool, now time.Time) (int, error) {
	if all {
		marked := 0
		for index := range s.Notes {
			if !s.Notes[index].Read {
				s.Notes[index].Read = true
				marked++
			}
		}
		if marked > 0 {
			s.touch(now)
		}
		return marked, nil
	}
	if len(ids) == 0 {
		return 0, journal.Usagef("a note id is required (or use --all)")
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			return 0, journal.Usagef("note id must not be empty")
		}
		wanted[id] = true
	}
	found := 0
	marked := 0
	for index := range s.Notes {
		if !wanted[s.Notes[index].ID] {
			continue
		}
		found++
		if !s.Notes[index].Read {
			s.Notes[index].Read = true
			marked++
		}
	}
	if found == 0 {
		return 0, journal.Usagef("no note with id %q", strings.Join(ids, ", "))
	}
	if marked > 0 {
		s.touch(now)
	}
	return marked, nil
}

// SetTask records what Lin is doing now ("Сейчас:").
func (s *State) SetTask(text string, now time.Time) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return journal.Usagef("task text must not be empty (use \"lin board task clear\")")
	}
	if len(text) > MaxTaskBytes {
		return journal.Usagef("task text is %d bytes; the limit is %d", len(text), MaxTaskBytes)
	}
	s.Task = text
	s.touch(now)
	return nil
}

// ClearTask empties the current task.
func (s *State) ClearTask(now time.Time) {
	s.Task = ""
	s.touch(now)
}

// SetBusy marks the line busy, optionally until an instant and with a short
// note. A nil until means "busy, no end time"; SetFree clears it.
func (s *State) SetBusy(until *time.Time, note string, now time.Time) error {
	note = strings.TrimSpace(note)
	if len(note) > MaxAvailabilityNoteBytes {
		return journal.Usagef("availability note is %d bytes; the limit is %d", len(note), MaxAvailabilityNoteBytes)
	}
	availability := Availability{State: AvailabilityBusy, Note: note}
	if until != nil {
		resolved := until.UTC().Truncate(time.Second)
		if !resolved.After(now) {
			return journal.Usagef("busy until %s is not in the future", resolved.Format(time.RFC3339))
		}
		availability.Until = resolved.Format(time.RFC3339)
	}
	s.Availability = availability
	s.touch(now)
	return nil
}

// SetFree marks the line free and clears the busy note and deadline.
func (s *State) SetFree(now time.Time) {
	s.Availability = Availability{State: AvailabilityFree}
	s.touch(now)
}

// AddWorklog appends one entry to Lin's work log, newest-first in the pane.
func (s *State) AddWorklog(text string, now time.Time) (WorklogEntry, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return WorklogEntry{}, journal.Usagef("worklog text must not be empty")
	}
	if len(text) > MaxWorklogBytes {
		return WorklogEntry{}, journal.Usagef("worklog text is %d bytes; the limit is %d", len(text), MaxWorklogBytes)
	}
	entry := WorklogEntry{At: now.UTC().Format(time.RFC3339), Text: text}
	s.Worklog = append(s.Worklog, entry)
	if len(s.Worklog) > MaxWorklog {
		s.Worklog = append([]WorklogEntry(nil), s.Worklog[len(s.Worklog)-MaxWorklog:]...)
	}
	s.touch(now)
	return entry, nil
}

// SetContext replaces the context/compaction status. Phase is a short
// free-form label ("ok", "working", "compacting", "compacted", ...); percent is
// optional and bounded 0..100; note is optional free text.
func (s *State) SetContext(phase string, percent *int, note string, now time.Time) error {
	phase = strings.TrimSpace(phase)
	if phase == "" {
		return journal.Usagef("context phase must not be empty")
	}
	if len(phase) > MaxPhaseBytes {
		return journal.Usagef("context phase is %d bytes; the limit is %d", len(phase), MaxPhaseBytes)
	}
	if percent != nil && (*percent < 0 || *percent > 100) {
		return journal.Usagef("context percent must be between 0 and 100 (got %d)", *percent)
	}
	note = strings.TrimSpace(note)
	if len(note) > MaxNoteBytes {
		return journal.Usagef("context note is %d bytes; the limit is %d", len(note), MaxNoteBytes)
	}
	contextState := Context{Phase: phase, Note: note, UpdatedAt: now.UTC().Format(time.RFC3339)}
	if percent != nil {
		value := *percent
		contextState.Percent = &value
	}
	s.Context = contextState
	s.touch(now)
	return nil
}

// ClearContext empties the explicit context/compaction snapshot. In live mode
// the board then falls back to journal-derived context; without a journal the
// "Контекст:" line renders "—" again.
func (s *State) ClearContext(now time.Time) {
	s.Context = Context{}
	s.touch(now)
}

// SetBrain replaces the route/account snapshot. Mode is "local", "remote", or
// "unknown" (stored as absent). A balance is accepted only for a remote
// (rented) brain; local and unknown reject it so the header never shows a
// balance for a brain that does not have one.
func (s *State) SetBrain(mode, provider, model string, balance *Balance, now time.Time) error {
	normalized := normalizeMode(mode)
	switch normalized {
	case ModeUnknown, ModeLocal, ModeRemote:
	default:
		return journal.Usagef("brain mode %q is not local, remote, or unknown", mode)
	}
	provider = strings.TrimSpace(provider)
	if len(provider) > MaxBrainFieldBytes {
		return journal.Usagef("brain provider is %d bytes; the limit is %d", len(provider), MaxBrainFieldBytes)
	}
	model = strings.TrimSpace(model)
	if len(model) > MaxBrainFieldBytes {
		return journal.Usagef("brain model is %d bytes; the limit is %d", len(model), MaxBrainFieldBytes)
	}
	brain := Brain{Mode: normalized, Provider: provider, Model: model}
	if balance != nil {
		if normalized != ModeRemote {
			return journal.Usagef("a balance applies only to a remote (rented) brain; local has no balance")
		}
		remaining := balance.Remaining
		if math.IsNaN(remaining) || math.IsInf(remaining, 0) || remaining < 0 {
			return journal.Usagef("balance remaining %v is not a finite non-negative number", remaining)
		}
		currency := strings.TrimSpace(balance.Currency)
		if len(currency) > MaxCurrencyBytes {
			return journal.Usagef("balance currency is %d bytes; the limit is %d", len(currency), MaxCurrencyBytes)
		}
		brain.Balance = &Balance{Remaining: remaining, Currency: currency}
	}
	s.Brain = brain
	s.touch(now)
	return nil
}

// UnreadCount returns how many notes Lin has not marked read yet.
func UnreadCount(notes []Note) int {
	count := 0
	for _, note := range notes {
		if !note.Read {
			count++
		}
	}
	return count
}

// normalizeMode canonicalizes a brain mode. Unknown values are returned
// trimmed/lowercased so validation and SetBrain can reject them with the
// original value in the error path.
func normalizeMode(mode string) string {
	trimmed := strings.ToLower(strings.TrimSpace(mode))
	switch trimmed {
	case "", "unknown":
		return ModeUnknown
	default:
		return trimmed
	}
}

// nextNoteNumber returns the highest numeric suffix among "n-<number>" note
// ids, so the next generated id stays unique even after pruning.
func nextNoteNumber(notes []Note) int {
	highest := 0
	for _, note := range notes {
		id := strings.TrimSpace(note.ID)
		if !strings.HasPrefix(id, "n-") {
			continue
		}
		number, err := strconv.Atoi(strings.TrimPrefix(id, "n-"))
		if err == nil && number > highest {
			highest = number
		}
	}
	return highest
}

// parseInstant parses an RFC3339 (or RFC3339Nano) timestamp.
func parseInstant(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if instant, err := time.Parse(time.RFC3339, raw); err == nil {
		return instant, true
	}
	if instant, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return instant, true
	}
	return time.Time{}, false
}

// canonicalTimestamp normalizes a valid RFC3339 timestamp to UTC RFC3339
// (second precision). Invalid non-empty input is returned trimmed so validate
// reports it rather than silently rewriting it.
func canonicalTimestamp(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if instant, ok := parseInstant(raw); ok {
		return instant.UTC().Format(time.RFC3339)
	}
	return raw
}

// validTimestamp reports whether raw is an RFC3339 timestamp.
func validTimestamp(raw string) bool {
	_, ok := parseInstant(raw)
	return ok
}

// parseClock parses HH:MM (or H:MM) into hour and minute.
func parseClock(raw string) (int, int, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 || len(parts[0]) < 1 || len(parts[0]) > 2 || len(parts[1]) != 2 {
		return 0, 0, false
	}
	hour, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, false
	}
	minute, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, false
	}
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, 0, false
	}
	return hour, minute, true
}

// validUntilSyntax reports whether raw is an RFC3339 instant or a bare HH:MM
// clock value.
func validUntilSyntax(raw string) bool {
	if _, ok := parseInstant(raw); ok {
		return true
	}
	_, _, ok := parseClock(raw)
	return ok
}

// normalizeUntil canonicalizes an RFC3339 until to UTC RFC3339; a bare HH:MM is
// kept as written (it resolves against the local clock when rendered).
func normalizeUntil(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if instant, ok := parseInstant(raw); ok {
		return instant.UTC().Format(time.RFC3339)
	}
	return raw
}

// ParseUntil resolves a `--until` value to an instant. An RFC3339 timestamp is
// used as given; a bare HH:MM (or H:MM) resolves to the next local occurrence:
// today when that wall time is still ahead of now, otherwise tomorrow. The
// returned time is in loc.
func ParseUntil(value string, now time.Time, loc *time.Location) (time.Time, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return time.Time{}, journal.Usagef("--until must not be empty")
	}
	if loc == nil {
		loc = time.Local
	}
	if instant, ok := parseInstant(raw); ok {
		return instant.In(loc), nil
	}
	hour, minute, ok := parseClock(raw)
	if !ok {
		return time.Time{}, journal.Usagef("invalid --until %q: use HH:MM or an RFC3339 timestamp (e.g. 2026-12-15T14:30:00+03:00)", value)
	}
	local := now.In(loc)
	target := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, loc)
	if !target.After(now) {
		target = target.AddDate(0, 0, 1)
	}
	return target, nil
}
