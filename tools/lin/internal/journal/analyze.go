package journal

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Journal encodings accepted by the archiver.
const (
	EncodingZstd = "zstd"
	EncodingNone = "none"
)

// SessionFormatVersion is the only journal format this archiver writes
// archives for. The live reader/writer owns the constant (SESSION_FORMAT_VERSION
// in packages/core/session/src/types.ts).
const SessionFormatVersion = 4

// Archive manifest identity.
const (
	FormatName    = "dsh-journal-segments"
	FormatVersion = 1
)

// Segment threshold defaults, matching tools/journal/segment-journal.ps1.
const (
	DefaultSegmentEvents = 512
	DefaultSegmentBytes  = 4 << 20
)

// 2^53-1, the largest integer a JavaScript number represents exactly; the
// offline codec validates seq/version/createdAt with Number.isSafeInteger.
const maxSafeInteger = 1<<53 - 1

// Header is the decoded first line of a v4 journal. Optional fields are
// pointers so a missing/ill-typed field serializes as JSON null, exactly as the
// offline codec normalizes it.
type Header struct {
	Type            string  `json:"type"`
	Version         int64   `json:"version"`
	ID              string  `json:"id"`
	CreatedAt       int64   `json:"createdAt"`
	IsSeeded        *bool   `json:"isSeeded"`
	DelegationDepth *int64  `json:"delegationDepth"`
	Cwd             *string `json:"cwd"`
	ParentSession   *string `json:"parentSession"`
	Origin          *string `json:"origin"`
	AgentPreset     *string `json:"agentPreset"`
}

// Unit is one atomic append unit: the header frame, one complete Zstandard
// frame, or one newline-terminated JSONL line. Segments never split a unit.
type Unit struct {
	Kind           string // header, frame, line
	Start          int64
	End            int64
	EventCount     int64
	FirstSeq       *int64
	LastSeq        *int64
	FirstEventTime *int64
	LastEventTime  *int64
}

// Bytes is the number of source bytes the unit covers.
func (unit Unit) Bytes() int64 { return unit.End - unit.Start }

// Journal is the decoded physical and logical state of one journal artifact.
// The JSON field order mirrors the offline codec's inspect output so the two
// can be compared field by field.
type Journal struct {
	Encoding            string  `json:"encoding"`
	Bytes               int64   `json:"bytes"`
	Sha256              string  `json:"sha256"`
	CompleteBytes       int64   `json:"completeBytes"`
	CompleteSha256      string  `json:"completeSha256"`
	TornStart           *int64  `json:"tornStart"`
	Header              *Header `json:"header"`
	HeaderLineSha256    string  `json:"headerLineSha256"`
	FrameCount          int64   `json:"frameCount,omitempty"`
	LineCount           int64   `json:"lineCount,omitempty"`
	EventCount          int64   `json:"eventCount"`
	FirstSeq            *int64  `json:"firstSeq"`
	LastSeq             *int64  `json:"lastSeq"`
	FirstEventTime      *int64  `json:"firstEventTime"`
	LastEventTime       *int64  `json:"lastEventTime"`
	EventSequenceSha256 string  `json:"eventSequenceSha256"`
	Units               []Unit  `json:"-"`
}

// AnalyzeOptions controls how a container is interpreted.
type AnalyzeOptions struct {
	// Headerless decodes a segment volume that starts with event frames (every
	// segment after the first).
	Headerless bool
	// FirstSeq is the seq expected on the first event row (0 for a whole
	// journal, the manifest's first seq for a headerless volume).
	FirstSeq int64
	// CollectUnits records frame/line atomic units for segment planning.
	CollectUnits bool
}

// Analyze decodes a complete journal container into its physical and logical
// facts. It never writes to its input.
func Analyze(buffer []byte, encoding string, opts AnalyzeOptions) (*Journal, error) {
	journal := &Journal{
		Encoding: encoding,
		Bytes:    int64(len(buffer)),
		Sha256:   sha256Hex(buffer),
	}
	eventHash := sha256.New()
	expectedSeq := opts.FirstSeq
	rowNumber := 0
	var completeLines int64

	acceptEvent := func(row []byte) (int64, int64, error) {
		rowNumber++
		record, err := decodeJSONObject(row, fmt.Sprintf("event row %d", rowNumber))
		if err != nil {
			return 0, 0, err
		}
		seq, ok := parseUnsignedInteger(record["seq"])
		if !ok {
			return 0, 0, dataf("corrupt journal: event row %d has an invalid seq", rowNumber)
		}
		eventType, ok := parseJSONString(record["type"])
		if !ok || eventType == "" {
			return 0, 0, dataf("corrupt journal: event row %d has no type", rowNumber)
		}
		eventTime, ok := parseJSONNumber(record["time"])
		if !ok {
			return 0, 0, dataf("corrupt journal: event row %d has no valid time", rowNumber)
		}
		if seq != expectedSeq {
			return 0, 0, dataf("corrupt journal: event row %d has seq %d, expected %d (the seq = log.length contract)", rowNumber, seq, expectedSeq)
		}
		expectedSeq++
		journal.EventCount++
		timeMillis := int64(eventTime)
		if journal.FirstSeq == nil {
			journal.FirstSeq = int64ptr(seq)
			journal.FirstEventTime = int64ptr(timeMillis)
		}
		journal.LastSeq = int64ptr(seq)
		journal.LastEventTime = int64ptr(timeMillis)
		eventHash.Write(row)
		eventHash.Write([]byte{'\n'})
		return seq, timeMillis, nil
	}

	var completeBytes int
	switch encoding {
	case EncodingZstd:
		if len(buffer) < 4 || binary.LittleEndian.Uint32(buffer[:4]) != zstdMagic {
			return nil, dataf("not a Zstandard journal: the file does not start with a Zstandard frame")
		}
		frames, tornStart, err := ScanZstdFrames(buffer)
		if err != nil {
			return nil, err
		}
		completeBytes = len(buffer)
		if tornStart >= 0 {
			journal.TornStart = int64ptr(int64(tornStart))
			completeBytes = tornStart
		}
		journal.FrameCount = int64(len(frames))
		if len(frames) == 0 {
			return nil, dataf("empty or header-less Zstandard journal")
		}
		startFrame := 0
		if !opts.Headerless {
			headerFrame := frames[0]
			plaintext, err := DecodeFrame(buffer, headerFrame)
			if err != nil {
				return nil, err
			}
			if len(plaintext) == 0 || plaintext[len(plaintext)-1] != '\n' || bytes.IndexByte(plaintext[:len(plaintext)-1], '\n') != -1 {
				return nil, dataf("corrupt Zstandard journal: first frame is not exactly one header line")
			}
			header, headerLineSha256, err := parseHeaderRow(plaintext[:len(plaintext)-1])
			if err != nil {
				return nil, err
			}
			journal.Header = header
			journal.HeaderLineSha256 = headerLineSha256
			if opts.CollectUnits {
				journal.Units = append(journal.Units, Unit{
					Kind:  "header",
					Start: int64(headerFrame.Start),
					End:   int64(headerFrame.End),
				})
			}
			startFrame = 1
		}
		for frameIndex := startFrame; frameIndex < len(frames); frameIndex++ {
			frame := frames[frameIndex]
			plaintext, err := DecodeFrame(buffer, frame)
			if err != nil {
				return nil, err
			}
			rows, terminated := splitRecords(plaintext)
			if !terminated {
				return nil, dataf("corrupt Zstandard journal: complete frame at byte %d contains a torn JSONL record", frame.Start)
			}
			unit := Unit{
				Kind:       "frame",
				Start:      int64(frame.Start),
				End:        int64(frame.End),
				EventCount: int64(len(rows)),
			}
			for _, row := range rows {
				seq, eventTime, err := acceptEvent(row)
				if err != nil {
					return nil, err
				}
				if unit.FirstSeq == nil {
					unit.FirstSeq = int64ptr(seq)
					unit.FirstEventTime = int64ptr(eventTime)
				}
				unit.LastSeq = int64ptr(seq)
				unit.LastEventTime = int64ptr(eventTime)
			}
			if opts.CollectUnits {
				journal.Units = append(journal.Units, unit)
			}
		}

	case EncodingNone:
		if len(buffer) >= 4 && binary.LittleEndian.Uint32(buffer[:4]) == zstdMagic {
			return nil, dataf("the file is Zstandard-compressed but encoding %q was requested", EncodingNone)
		}
		cursor := 0
		if !opts.Headerless {
			headerEnd := bytes.IndexByte(buffer, '\n')
			if headerEnd < 0 {
				return nil, dataf("empty or header-less journal: no complete header line")
			}
			header, headerLineSha256, err := parseHeaderRow(buffer[:headerEnd])
			if err != nil {
				return nil, err
			}
			journal.Header = header
			journal.HeaderLineSha256 = headerLineSha256
			completeLines++
			if opts.CollectUnits {
				journal.Units = append(journal.Units, Unit{Kind: "header", Start: 0, End: int64(headerEnd + 1)})
			}
			cursor = headerEnd + 1
		}
		lastNewline := bytes.LastIndexByte(buffer, '\n')
		terminatedEnd := lastNewline + 1
		completeBytes = len(buffer)
		if terminatedEnd < len(buffer) {
			journal.TornStart = int64ptr(int64(terminatedEnd))
			completeBytes = terminatedEnd
		}
		lineStart := cursor
		for lineStart < terminatedEnd {
			lineEnd := bytes.IndexByte(buffer[lineStart:terminatedEnd], '\n')
			if lineEnd < 0 {
				lineEnd = terminatedEnd
			} else {
				lineEnd += lineStart
			}
			seq, eventTime, err := acceptEvent(buffer[lineStart:lineEnd])
			if err != nil {
				return nil, err
			}
			completeLines++
			if opts.CollectUnits {
				journal.Units = append(journal.Units, Unit{
					Kind:           "line",
					Start:          int64(lineStart),
					End:            int64(lineEnd + 1),
					EventCount:     1,
					FirstSeq:       int64ptr(seq),
					LastSeq:        int64ptr(seq),
					FirstEventTime: int64ptr(eventTime),
					LastEventTime:  int64ptr(eventTime),
				})
			}
			lineStart = lineEnd + 1
		}
		journal.LineCount = completeLines

	default:
		return nil, usagef("encoding must be %q or %q", EncodingZstd, EncodingNone)
	}

	journal.CompleteBytes = int64(completeBytes)
	journal.CompleteSha256 = sha256Hex(buffer[:completeBytes])
	journal.EventSequenceSha256 = hex.EncodeToString(eventHash.Sum(nil))
	return journal, nil
}

// splitRecords splits newline-terminated JSONL bytes into rows. A plaintext
// that does not end in a line feed is a torn record and is reported instead.
func splitRecords(plaintext []byte) ([][]byte, bool) {
	if len(plaintext) == 0 {
		return nil, true
	}
	if plaintext[len(plaintext)-1] != '\n' {
		return nil, false
	}
	return bytes.Split(plaintext[:len(plaintext)-1], []byte{'\n'}), true
}

func decodeJSONObject(raw []byte, label string) (map[string]json.RawMessage, error) {
	var record map[string]json.RawMessage
	if err := json.Unmarshal(raw, &record); err != nil || record == nil {
		if json.Valid(raw) {
			return nil, dataf("corrupt journal: %s is not a JSON object", label)
		}
		return nil, dataf("corrupt journal: %s is not valid JSON", label)
	}
	return record, nil
}

func parseHeaderRow(row []byte) (*Header, string, error) {
	record, err := decodeJSONObject(row, "header record")
	if err != nil {
		return nil, "", err
	}
	headerType, ok := parseJSONString(record["type"])
	if !ok || headerType != "session" {
		return nil, "", dataf("corrupt journal: first record is not a session header")
	}
	version, ok := parseUnsignedInteger(record["version"])
	if !ok {
		return nil, "", dataf("corrupt journal: header has no valid format version")
	}
	id, ok := parseJSONString(record["id"])
	if !ok || id == "" {
		return nil, "", dataf("corrupt journal: header has no session id")
	}
	createdAt, ok := parseUnsignedInteger(record["createdAt"])
	if !ok {
		return nil, "", dataf("corrupt journal: header has no valid createdAt")
	}
	header := &Header{
		Type:            "session",
		Version:         version,
		ID:              id,
		CreatedAt:       createdAt,
		IsSeeded:        optionalBool(record["isSeeded"]),
		DelegationDepth: optionalSafeInteger(record["delegationDepth"]),
		Cwd:             optionalString(record["cwd"]),
		ParentSession:   optionalString(record["parentSession"]),
		Origin:          optionalString(record["origin"]),
		AgentPreset:     optionalString(record["agentPreset"]),
	}
	return header, sha256Hex(row), nil
}

// parseJSONNumber accepts any finite JSON number.
func parseJSONNumber(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

// parseSafeInteger accepts any safe integer; the optional header fields use it.
func parseSafeInteger(raw json.RawMessage) (int64, bool) {
	value, ok := parseJSONNumber(raw)
	if !ok || math.Trunc(value) != value || value < -maxSafeInteger || value > maxSafeInteger {
		return 0, false
	}
	return int64(value), true
}

// parseUnsignedInteger mirrors the codec's Number.isSafeInteger(x) && x >= 0.
func parseUnsignedInteger(raw json.RawMessage) (int64, bool) {
	value, ok := parseSafeInteger(raw)
	return value, ok && value >= 0
}

func parseJSONString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return "", false
	}
	return *value, true
}

func optionalBool(raw json.RawMessage) *bool {
	if len(raw) == 0 {
		return nil
	}
	var value *bool
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return nil
	}
	return value
}

func optionalSafeInteger(raw json.RawMessage) *int64 {
	value, ok := parseSafeInteger(raw)
	if !ok {
		return nil
	}
	return int64ptr(value)
}

func optionalString(raw json.RawMessage) *string {
	value, ok := parseJSONString(raw)
	if !ok {
		return nil
	}
	return &value
}
