package journal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// SessionHeader is the mutable header a new session is created with. Optional
// fields are omitted rather than written as null, matching the app's
// toHeaderLine. Version is stamped to SessionFormatVersion when zero.
type SessionHeader struct {
	Type            string `json:"type"`
	Version         int    `json:"version"`
	ID              string `json:"id"`
	CreatedAt       int64  `json:"createdAt"`
	Cwd             string `json:"cwd,omitempty"`
	ParentSession   string `json:"parentSession,omitempty"`
	IsSeeded        bool   `json:"isSeeded"`
	Origin          string `json:"origin,omitempty"`
	DelegationDepth int    `json:"delegationDepth"`
	AgentPreset     string `json:"agentPreset,omitempty"`
}

// Event is one append proposal. The writer assigns seq and (unless Time is
// set) the wall-clock time. SurfaceOp is nil, the string "append", or a
// replace object; SourceEventSeqs and Ignorable are copied verbatim.
type Event struct {
	Type            string
	Data            any
	Time            int64
	SurfaceOp       any
	SourceEventSeqs []int64
	Ignorable       bool
}

// RawEvent is one stored row, envelope parsed and data left opaque. Unknown
// event types survive a read/append cycle as raw JSON, as the v4 contract
// requires.
type RawEvent struct {
	Type            string          `json:"type"`
	Seq             int64           `json:"seq"`
	Time            int64           `json:"time"`
	Data            json.RawMessage `json:"data"`
	SurfaceOp       json.RawMessage `json:"surfaceOp,omitempty"`
	SourceEventSeqs []int64         `json:"sourceEventSeqs,omitempty"`
	Ignorable       bool            `json:"ignorable,omitempty"`
}

// Writer appends to one v4 session journal. It owns the session's write lease
// for its whole life: creating a session or opening an existing one acquires
// the lease, and Close releases it. One writer per journal is a hard invariant;
// the lease is what enforces it across processes.
type Writer struct {
	mu      sync.Mutex
	home    string
	header  SessionHeader
	dir     string
	path    string
	file    *os.File
	lease   writerLease
	nextSeq int64
	events  []RawEvent
	closed  bool
}

// CreateSession durably creates a new header-only journal and takes its lease.
// The header's Cwd decides the project directory; an empty Cwd is refused
// because a workshop session always records the workspace it runs in.
func CreateSession(home string, header SessionHeader) (*Writer, error) {
	if header.ID == "" {
		return nil, usagef("session id must not be empty")
	}
	if header.Type != "" && header.Type != "session" {
		return nil, usagef("session header type must be %q (got %q)", "session", header.Type)
	}
	if header.Cwd == "" || !filepath.IsAbs(header.Cwd) {
		return nil, usagef("session header cwd must be an absolute path (got %q)", header.Cwd)
	}
	if header.IsSeeded || header.ParentSession != "" || header.Origin != "" || header.DelegationDepth != 0 {
		return nil, usagef("this writer creates unseeded top-level sessions only")
	}
	if err := refuseLiveJournalRoot(home); err != nil {
		return nil, err
	}
	dir, err := SessionDir(home, header.Cwd, header.ID)
	if err != nil {
		return nil, usagef("%v", err)
	}
	path := filepath.Join(dir, LogFilename)
	lease, err := acquireLease(dir)
	if err != nil {
		return nil, err
	}
	writer := &Writer{home: home, header: header, dir: dir, path: path, lease: lease}
	fail := func(cause error) (*Writer, error) {
		lease.Release()
		return nil, cause
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fail(&sessionExistsError{id: header.ID, path: path})
		}
		return fail(fmt.Errorf("create session journal: %w", err))
	}
	if header.Type == "" {
		header.Type = "session"
	}
	if header.Version == 0 {
		header.Version = SessionFormatVersion
	}
	header.CreatedAt = normalizeCreatedAt(header.CreatedAt)
	writer.header = header
	headerLine, err := encodeJSON(header)
	if err != nil {
		file.Close()
		os.Remove(path)
		return fail(fmt.Errorf("encode session header: %w", err))
	}
	frame, err := encodeFrame(append(headerLine, '\n'))
	if err != nil {
		file.Close()
		os.Remove(path)
		return fail(fmt.Errorf("compress session header: %w", err))
	}
	if err := writeAndSync(file, frame); err != nil {
		file.Close()
		os.Remove(path)
		return fail(fmt.Errorf("write session header: %w", err))
	}
	writer.file = file
	if err := syncDir(dir); err != nil {
		file.Close()
		os.Remove(path)
		return fail(fmt.Errorf("sync session directory: %w", err))
	}
	return writer, nil
}

// OpenSession resumes an existing journal: it validates the container and seq
// contiguity, repairs a torn final frame by truncating to the last complete
// frame, takes the write lease, and positions the writer at the next seq.
func OpenSession(home, id string) (*Writer, error) {
	if err := refuseLiveJournalRoot(home); err != nil {
		return nil, err
	}
	path, err := FindSessionLog(home, id)
	if err != nil {
		return nil, err
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read session journal: %w", err)
	}
	decoded, err := Analyze(contents, EncodingZstd, AnalyzeOptions{})
	if err != nil {
		return nil, err
	}
	if decoded.Header == nil {
		return nil, dataf("session journal has no header")
	}
	dir := filepath.Dir(path)
	lease, err := acquireLease(dir)
	if err != nil {
		return nil, err
	}
	writer := &Writer{home: home, dir: dir, path: path, lease: lease}
	fail := func(cause error) (*Writer, error) {
		lease.Release()
		return nil, cause
	}
	// Re-read under the lease: a previous writer may have appended between the
	// first read and lease acquisition, and a crashed writer's torn tail must
	// be repaired before this writer appends.
	contents, err = os.ReadFile(path)
	if err != nil {
		return fail(fmt.Errorf("read session journal: %w", err))
	}
	decoded, err = Analyze(contents, EncodingZstd, AnalyzeOptions{})
	if err != nil {
		return fail(err)
	}
	if decoded.Header == nil {
		return fail(dataf("session journal has no header"))
	}
	if decoded.Header.Version != SessionFormatVersion {
		return fail(dataf("session journal is v%d; this tool reads and writes v%d only", decoded.Header.Version, SessionFormatVersion))
	}
	if decoded.TornStart != nil {
		if err := truncateAndSync(path, decoded.CompleteBytes); err != nil {
			return fail(fmt.Errorf("repair torn journal tail: %w", err))
		}
		contents = contents[:decoded.CompleteBytes]
	}
	events, err := decodeStoredEvents(contents)
	if err != nil {
		return fail(err)
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		return fail(fmt.Errorf("open session journal: %w", err))
	}
	writer.file = file
	writer.nextSeq = decoded.EventCount
	writer.events = events
	writer.header = SessionHeader{
		Type:            "session",
		Version:         int(decoded.Header.Version),
		ID:              decoded.Header.ID,
		CreatedAt:       decoded.Header.CreatedAt,
		IsSeeded:        decoded.Header.IsSeeded != nil && *decoded.Header.IsSeeded,
		DelegationDepth: int(optionalInt64(decoded.Header.DelegationDepth)),
	}
	if decoded.Header.Cwd != nil {
		writer.header.Cwd = *decoded.Header.Cwd
	}
	if decoded.Header.ParentSession != nil {
		writer.header.ParentSession = *decoded.Header.ParentSession
	}
	if decoded.Header.Origin != nil {
		writer.header.Origin = *decoded.Header.Origin
	}
	if decoded.Header.AgentPreset != nil {
		writer.header.AgentPreset = *decoded.Header.AgentPreset
	}
	return writer, nil
}

// Append durably writes one batch of events as exactly one checksummed
// Zstandard frame: the rows are encoded, the frame is appended, and the file is
// fsynced before Append returns. A failed write or sync truncates the file back
// to the previous size before returning, so a retry cannot duplicate seqs. The
// assigned seqs are returned.
func (writer *Writer) Append(events ...Event) ([]int64, error) {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if writer.closed || writer.file == nil {
		return nil, errors.New("session writer is closed")
	}
	if len(events) == 0 {
		return nil, nil
	}
	now := time.Now().UnixMilli()
	rows := make([]RawEvent, 0, len(events))
	seqs := make([]int64, 0, len(events))
	for index, event := range events {
		if event.Type == "" {
			return nil, usagef("event %d has an empty type", index)
		}
		data, err := encodeJSON(event.Data)
		if err != nil {
			return nil, fmt.Errorf("encode %s event data: %w", event.Type, err)
		}
		if event.Data == nil {
			data = []byte("null")
		}
		at := event.Time
		if at == 0 {
			at = now
		}
		var surfaceOp json.RawMessage
		if event.SurfaceOp != nil {
			surfaceOp, err = encodeJSON(event.SurfaceOp)
			if err != nil {
				return nil, fmt.Errorf("encode %s surfaceOp: %w", event.Type, err)
			}
		}
		seq := writer.nextSeq + int64(index)
		rows = append(rows, RawEvent{
			Type:            event.Type,
			Seq:             seq,
			Time:            at,
			Data:            data,
			SurfaceOp:       surfaceOp,
			SourceEventSeqs: event.SourceEventSeqs,
			Ignorable:       event.Ignorable,
		})
		seqs = append(seqs, seq)
	}
	var plaintext bytes.Buffer
	for _, row := range rows {
		line, err := encodeJSON(row)
		if err != nil {
			return nil, fmt.Errorf("encode journal row: %w", err)
		}
		plaintext.Write(line)
		plaintext.WriteByte('\n')
	}
	frame, err := encodeFrame(plaintext.Bytes())
	if err != nil {
		return nil, fmt.Errorf("compress append batch: %w", err)
	}
	before, err := writer.file.Seek(0, 2)
	if err != nil {
		return nil, fmt.Errorf("seek session journal: %w", err)
	}
	if _, err := writer.file.Write(frame); err != nil {
		return nil, writer.rollback(before, fmt.Errorf("append journal frame: %w", err))
	}
	if err := writer.file.Sync(); err != nil {
		return nil, writer.rollback(before, fmt.Errorf("sync journal frame: %w", err))
	}
	writer.nextSeq += int64(len(rows))
	writer.events = append(writer.events, rows...)
	return seqs, nil
}

// rollback truncates a partial append back to its starting size and fsyncs the
// rollback, so a failed batch leaves no bytes behind.
func (writer *Writer) rollback(size int64, cause error) error {
	if err := writer.file.Truncate(size); err != nil {
		return fmt.Errorf("%w (rollback failed: %v)", cause, err)
	}
	if _, err := writer.file.Seek(0, 2); err != nil {
		return fmt.Errorf("%w (rollback seek failed: %v)", cause, err)
	}
	if err := writer.file.Sync(); err != nil {
		return fmt.Errorf("%w (rollback sync failed: %v)", cause, err)
	}
	return cause
}

// Header returns the session header this writer opened or created.
func (writer *Writer) Header() SessionHeader {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.header
}

// SessionID returns the writer's session id.
func (writer *Writer) SessionID() string { return writer.Header().ID }

// Path returns the journal artifact path.
func (writer *Writer) Path() string {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.path
}

// NextSeq returns the seq the next appended event will receive.
func (writer *Writer) NextSeq() int64 {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.nextSeq
}

// Events returns a snapshot of every row the writer read or appended.
func (writer *Writer) Events() []RawEvent {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	snapshot := make([]RawEvent, len(writer.events))
	copy(snapshot, writer.events)
	return snapshot
}

// Close releases the write lease and closes the file. The journal itself needs
// no close marker; every append is already durable.
func (writer *Writer) Close() error {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	if writer.closed {
		return nil
	}
	writer.closed = true
	var failures []error
	if writer.file != nil {
		if err := writer.file.Close(); err != nil {
			failures = append(failures, err)
		}
		writer.file = nil
	}
	if writer.lease != nil {
		if err := writer.lease.Release(); err != nil {
			failures = append(failures, err)
		}
		writer.lease = nil
	}
	return errors.Join(failures...)
}

// LoadFile reads a stored v4 journal without taking the lease and returns its
// header plus every event row. Read-only callers (reports, tests) use it; a
// writer must use OpenSession.
func LoadFile(path string) (SessionHeader, []RawEvent, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return SessionHeader{}, nil, fmt.Errorf("read session journal: %w", err)
	}
	decoded, err := Analyze(contents, EncodingZstd, AnalyzeOptions{})
	if err != nil {
		return SessionHeader{}, nil, err
	}
	if decoded.TornStart != nil {
		return SessionHeader{}, nil, dataf("session journal has a torn tail at byte %d", *decoded.TornStart)
	}
	if decoded.Header == nil {
		return SessionHeader{}, nil, dataf("session journal has no header")
	}
	events, err := decodeStoredEvents(contents)
	if err != nil {
		return SessionHeader{}, nil, err
	}
	header := SessionHeader{
		Type:            "session",
		Version:         int(decoded.Header.Version),
		ID:              decoded.Header.ID,
		CreatedAt:       decoded.Header.CreatedAt,
		IsSeeded:        decoded.Header.IsSeeded != nil && *decoded.Header.IsSeeded,
		DelegationDepth: int(optionalInt64(decoded.Header.DelegationDepth)),
	}
	if decoded.Header.Cwd != nil {
		header.Cwd = *decoded.Header.Cwd
	}
	if decoded.Header.ParentSession != nil {
		header.ParentSession = *decoded.Header.ParentSession
	}
	if decoded.Header.Origin != nil {
		header.Origin = *decoded.Header.Origin
	}
	if decoded.Header.AgentPreset != nil {
		header.AgentPreset = *decoded.Header.AgentPreset
	}
	return header, events, nil
}

// decodeStoredEvents parses the header frame separately and every later frame
// as event rows. Analyze has already validated the physical container, the
// header, and seq contiguity.
func decodeStoredEvents(contents []byte) ([]RawEvent, error) {
	frames, tornStart, err := ScanZstdFrames(contents)
	if err != nil {
		return nil, err
	}
	if tornStart >= 0 {
		return nil, dataf("session journal has a torn tail at byte %d", tornStart)
	}
	if len(frames) == 0 {
		return nil, dataf("empty or header-less Zstandard journal")
	}
	events := make([]RawEvent, 0, len(frames))
	for index, frame := range frames {
		plaintext, err := DecodeFrame(contents, frame)
		if err != nil {
			return nil, err
		}
		rows, terminated := splitRecords(plaintext)
		if !terminated {
			return nil, dataf("corrupt Zstandard journal: complete frame at byte %d contains a torn JSONL record", frame.Start)
		}
		if index == 0 {
			if len(rows) != 1 {
				return nil, dataf("corrupt Zstandard journal: first frame is not exactly one header line")
			}
			continue
		}
		for _, row := range rows {
			var event RawEvent
			if err := json.Unmarshal(row, &event); err != nil {
				return nil, dataf("corrupt journal: event row is not a JSON object: %v", err)
			}
			if event.Type == "" {
				return nil, dataf("corrupt journal: event row has no type")
			}
			events = append(events, event)
		}
	}
	return events, nil
}

// refuseLiveJournalRoot refuses to create or resume sessions under a live DSH
// home. Workshop homes only: the writer must never be the second writer of the
// live line's sessions.
func refuseLiveJournalRoot(home string) error {
	if IsLiveJournalPath(home) || IsLiveJournalPath(filepath.Join(home, "sessions")) {
		return refusef("refusing to use a live DSH sessions root as a workshop home: %s", home)
	}
	return nil
}

func normalizeCreatedAt(createdAt int64) int64 {
	if createdAt > 0 {
		return createdAt
	}
	return time.Now().UnixMilli()
}

func optionalInt64(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

// encodeJSON marshals compact JSON without HTML escaping, matching the app's
// JSON.stringify byte conventions for ordinary text.
func encodeJSON(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte{'\n'}), nil
}

var (
	encoderOnce sync.Once
	encoder     *zstd.Encoder
	encoderErr  error
	encoderMu   sync.Mutex
)

// encodeFrame compresses one batch into one independent, checksummed
// Zstandard frame: the writer's publish unit (the app sets
// ZSTD_c_checksumFlag and compresses one frame per durable append batch).
func encodeFrame(plaintext []byte) ([]byte, error) {
	encoderOnce.Do(func() {
		encoder, encoderErr = zstd.NewWriter(nil,
			zstd.WithEncoderLevel(zstd.SpeedFastest),
			zstd.WithEncoderCRC(true),
			zstd.WithEncoderConcurrency(1),
		)
	})
	if encoderErr != nil {
		return nil, encoderErr
	}
	encoderMu.Lock()
	defer encoderMu.Unlock()
	return encoder.EncodeAll(plaintext, nil), nil
}

func writeAndSync(file *os.File, data []byte) error {
	if _, err := file.Write(data); err != nil {
		return err
	}
	return file.Sync()
}

func truncateAndSync(path string, size int64) error {
	if err := os.Truncate(path, size); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := file.Sync(); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// sessionExistsError distinguishes "already stored" from other open failures.
type sessionExistsError struct {
	id   string
	path string
}

func (err *sessionExistsError) Error() string {
	return fmt.Sprintf("session %q already exists at %s", err.id, err.path)
}

func (err *sessionExistsError) Is(target error) bool { return target == ErrSessionExists }

// IsSessionExists reports whether err means the session artifact already exists.
func IsSessionExists(err error) bool { return errors.Is(err, ErrSessionExists) }
