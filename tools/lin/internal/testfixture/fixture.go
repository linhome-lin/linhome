// Package testfixture builds synthetic v4 session journals for tests. It is
// never imported by production code.
package testfixture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// BaseCreatedAt is the fixed header created-at timestamp used by fixtures.
const BaseCreatedAt int64 = 1_760_000_000_000

// HeaderFields returns a default v4 header object. Tests may mutate the map
// (including deleting required fields) before marshaling it.
func HeaderFields(id string) map[string]any {
	return map[string]any{
		"type":            "session",
		"version":         4,
		"id":              id,
		"createdAt":       BaseCreatedAt,
		"isSeeded":        false,
		"delegationDepth": 0,
		"cwd":             `D:\Projects\LLM\Hardness\dsh-vs`,
		"parentSession":   nil,
		"origin":          nil,
		"agentPreset":     "standard",
	}
}

// RawRecord marshals a JSON object to one compact line (no trailing newline).
func RawRecord(record map[string]any) string {
	encoded, err := json.Marshal(record)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// HeaderLine returns a complete v4 header line (no trailing newline).
func HeaderLine(id string) string {
	return RawRecord(HeaderFields(id))
}

// EventLine returns one event row (no trailing newline).
func EventLine(seq int64, eventType string, at int64, dataJSON string) string {
	if dataJSON == "" {
		dataJSON = "{}"
	}
	encodedType, err := json.Marshal(eventType)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf(`{"type":%s,"seq":%d,"time":%d,"data":%s}`, encodedType, seq, at, dataJSON)
}

// Events returns count simple events starting at seq 0.
func Events(count int) []string {
	events := make([]string, 0, count)
	for index := 0; index < count; index++ {
		eventType := "user/message"
		switch index % 3 {
		case 1:
			eventType = "assistant/message"
		case 2:
			eventType = "step/end"
		}
		events = append(events, EventLine(int64(index), eventType, BaseCreatedAt+1+int64(index),
			fmt.Sprintf(`{"index":%d}`, index)))
	}
	return events
}

// Catalog returns a 40-event fixture covering user/assistant rows plus a full
// compaction bracket (start, prune, summary, replacement, end), as described by
// docs/JOURNAL-SEGMENTS.md and exercised by the PowerShell suite.
func Catalog() (header string, events []string) {
	header = HeaderLine("session-test-0001")
	events = []string{
		EventLine(0, "user/message", BaseCreatedAt+1, `{"role":"user","content":[{"type":"text","text":"hello"}]}`),
		EventLine(1, "assistant/message", BaseCreatedAt+2, `{"role":"assistant","content":[{"type":"text","text":"hi"}],"usage":{"inputTokens":10,"outputTokens":2}}`),
		EventLine(2, "step/start", BaseCreatedAt+3, `{"step":1}`),
		EventLine(3, "session/title", BaseCreatedAt+4, `{"title":"fixture"}`),
		EventLine(4, "turn/start", BaseCreatedAt+5, `{}`),
		EventLine(5, "user/message", BaseCreatedAt+6, `{"role":"user","content":[{"type":"text","text":"second"}]}`),
		EventLine(6, "tool/call", BaseCreatedAt+7, `{"name":"read","input":{"path":"a"}}`),
		EventLine(7, "tool/result", BaseCreatedAt+8, `{"name":"read","output":"A"}`),
		EventLine(8, "assistant/message", BaseCreatedAt+9, `{"role":"assistant","content":[]}`),
		EventLine(9, "step/end", BaseCreatedAt+10, `{"step":1}`),
		EventLine(10, "turn/end", BaseCreatedAt+11, `{}`),
		EventLine(11, "compaction/start", BaseCreatedAt+12, `{"reason":"manual"}`),
		EventLine(12, "compaction/prune", BaseCreatedAt+13, `{"prunedSeqs":[0,1]}`),
		EventLine(13, "compaction/summary", BaseCreatedAt+14, `{"summary":"earlier turns","shadowedRange":{"startSeq":0,"endSeq":1},"shadowedSeqs":[0,1]}`),
		EventLine(14, "user/message", BaseCreatedAt+15, `{"role":"user","content":[{"type":"text","text":"checkpoint"}],"surfaceOp":{"op":"replace","startSeq":0,"endSeq":1}}`),
		EventLine(15, "compaction/end", BaseCreatedAt+16, `{}`),
	}
	for index := 16; index < 40; index++ {
		eventType := "developer/message"
		switch index % 5 {
		case 0:
			eventType = "model/selection"
		case 1:
			eventType = "request/header"
		case 2:
			eventType = "request/context"
		case 3:
			eventType = "working-directory/change"
		}
		events = append(events, EventLine(int64(index), eventType, BaseCreatedAt+1+int64(index),
			fmt.Sprintf(`{"index":%d}`, index)))
	}
	return header, events
}

// EncodeFrame compresses one plaintext into one independent, checksummed
// Zstandard frame, the writer's publish unit.
func EncodeFrame(plaintext []byte) ([]byte, error) {
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest))
	if err != nil {
		return nil, err
	}
	defer encoder.Close()
	return encoder.EncodeAll(plaintext, nil), nil
}

// ZstdJournal builds the physical container: the header as its own first frame,
// then event frames of firstBatch and batch rows.
func ZstdJournal(header string, events []string, firstBatch, batch int) ([]byte, error) {
	if batch < 1 {
		batch = 1
	}
	if firstBatch < 1 {
		firstBatch = batch
	}
	frames := make([][]byte, 0, 2+len(events)/batch)
	appendFrame := func(lines []string) error {
		plaintext := []byte(strings.Join(lines, "\n") + "\n")
		frame, err := EncodeFrame(plaintext)
		if err != nil {
			return err
		}
		frames = append(frames, frame)
		return nil
	}
	if err := appendFrame([]string{header}); err != nil {
		return nil, err
	}
	index := 0
	take := firstBatch
	for index < len(events) {
		count := take
		if count > len(events)-index {
			count = len(events) - index
		}
		if err := appendFrame(events[index : index+count]); err != nil {
			return nil, err
		}
		index += count
		take = batch
	}
	return bytes.Join(frames, nil), nil
}

// PlainJournal builds the compression=none container: header line then events.
func PlainJournal(header string, events []string) []byte {
	lines := make([]string, 0, len(events)+1)
	lines = append(lines, header)
	lines = append(lines, events...)
	return []byte(strings.Join(lines, "\n") + "\n")
}

// WriteFile writes data into dir/name and returns the full path.
func WriteFile(t testing.TB, dir, name string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create fixture directory: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write fixture %s: %v", name, err)
	}
	return path
}

// WriteZstdJournal builds a zstd journal into dir/name and returns its path.
func WriteZstdJournal(t testing.TB, dir, name, header string, events []string, firstBatch, batch int) string {
	t.Helper()
	data, err := ZstdJournal(header, events, firstBatch, batch)
	if err != nil {
		t.Fatalf("build zstd journal: %v", err)
	}
	return WriteFile(t, dir, name, data)
}

// WritePlainJournal builds a plain JSONL journal into dir/name.
func WritePlainJournal(t testing.TB, dir, name, header string, events []string) string {
	t.Helper()
	return WriteFile(t, dir, name, PlainJournal(header, events))
}
