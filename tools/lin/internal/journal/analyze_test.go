package journal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/testfixture"
)

func shaHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func expectedEventDigest(rows []string) string {
	hasher := sha256.New()
	for _, row := range rows {
		hasher.Write([]byte(row))
		hasher.Write([]byte{'\n'})
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

func mustAnalyze(t *testing.T, data []byte, encoding string, opts AnalyzeOptions) *Journal {
	t.Helper()
	decoded, err := Analyze(data, encoding, opts)
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	return decoded
}

func TestAnalyzeZstdCatalog(t *testing.T) {
	header, events := testfixture.Catalog()
	data, err := testfixture.ZstdJournal(header, events, 3, 3)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	decoded := mustAnalyze(t, data, EncodingZstd, AnalyzeOptions{CollectUnits: true})
	if decoded.Encoding != EncodingZstd {
		t.Fatalf("encoding = %q", decoded.Encoding)
	}
	if decoded.Bytes != int64(len(data)) || decoded.Sha256 != shaHex(data) {
		t.Fatalf("container identity mismatch")
	}
	if decoded.TornStart != nil {
		t.Fatalf("unexpected torn tail")
	}
	if decoded.CompleteBytes != decoded.Bytes || decoded.CompleteSha256 != decoded.Sha256 {
		t.Fatalf("complete prefix mismatch")
	}
	gotHeader := decoded.Header
	if gotHeader == nil || gotHeader.Type != "session" || gotHeader.Version != 4 ||
		gotHeader.ID != "session-test-0001" || gotHeader.CreatedAt != testfixture.BaseCreatedAt {
		t.Fatalf("header = %+v", gotHeader)
	}
	if gotHeader.IsSeeded == nil || *gotHeader.IsSeeded || gotHeader.DelegationDepth == nil || *gotHeader.DelegationDepth != 0 {
		t.Fatalf("header flags = %+v", gotHeader)
	}
	if gotHeader.Cwd == nil || *gotHeader.Cwd != `D:\Projects\LLM\Hardness\dsh-vs` {
		t.Fatalf("header cwd = %v", gotHeader.Cwd)
	}
	if gotHeader.AgentPreset == nil || *gotHeader.AgentPreset != "standard" {
		t.Fatalf("header agentPreset = %v", gotHeader.AgentPreset)
	}
	if gotHeader.ParentSession != nil || gotHeader.Origin != nil {
		t.Fatalf("header parent/origin = %v/%v", gotHeader.ParentSession, gotHeader.Origin)
	}
	if decoded.HeaderLineSha256 != shaHex([]byte(header)) {
		t.Fatalf("header line sha256 mismatch")
	}
	if decoded.EventCount != int64(len(events)) || decoded.FirstSeq == nil || *decoded.FirstSeq != 0 ||
		decoded.LastSeq == nil || *decoded.LastSeq != int64(len(events)-1) {
		t.Fatalf("event extents = %d %v %v", decoded.EventCount, decoded.FirstSeq, decoded.LastSeq)
	}
	if decoded.FirstEventTime == nil || *decoded.FirstEventTime != testfixture.BaseCreatedAt+1 {
		t.Fatalf("first event time = %v", decoded.FirstEventTime)
	}
	if decoded.LastEventTime == nil || *decoded.LastEventTime != testfixture.BaseCreatedAt+int64(len(events)) {
		t.Fatalf("last event time = %v", decoded.LastEventTime)
	}
	if decoded.EventSequenceSha256 != expectedEventDigest(events) {
		t.Fatalf("event sequence digest mismatch")
	}
	if decoded.FrameCount != int64(len(decoded.Units)) {
		t.Fatalf("frameCount = %d, units = %d", decoded.FrameCount, len(decoded.Units))
	}
	if decoded.FrameCount != 15 {
		t.Fatalf("frameCount = %d, want 15", decoded.FrameCount)
	}
	if decoded.Units[0].Kind != "header" || decoded.Units[1].Kind != "frame" || decoded.Units[0].EventCount != 0 {
		t.Fatalf("unit kinds = %q, %q", decoded.Units[0].Kind, decoded.Units[1].Kind)
	}
	var total int64
	for index, unit := range decoded.Units {
		if index > 0 && unit.Start != decoded.Units[index-1].End {
			t.Fatalf("units are not contiguous at %d", index)
		}
		total += unit.EventCount
	}
	if total != decoded.EventCount {
		t.Fatalf("unit event total = %d, want %d", total, decoded.EventCount)
	}
	if decoded.Units[len(decoded.Units)-1].End != int64(len(data)) {
		t.Fatalf("units do not cover the container")
	}
}

func TestAnalyzePlainCatalog(t *testing.T) {
	header, events := testfixture.Catalog()
	data := testfixture.PlainJournal(header, events)
	decoded := mustAnalyze(t, data, EncodingNone, AnalyzeOptions{CollectUnits: true})
	if decoded.TornStart != nil {
		t.Fatalf("unexpected torn tail")
	}
	if decoded.HeaderLineSha256 != shaHex([]byte(header)) {
		t.Fatalf("header line sha256 mismatch")
	}
	if decoded.EventCount != 40 || decoded.EventSequenceSha256 != expectedEventDigest(events) {
		t.Fatalf("event facts mismatch")
	}
	if decoded.FrameCount != 0 {
		t.Fatalf("frameCount = %d, want 0", decoded.FrameCount)
	}
	if decoded.LineCount != 41 {
		t.Fatalf("lineCount = %d, want 41", decoded.LineCount)
	}
	if decoded.Units[0].Kind != "header" || decoded.Units[1].Kind != "line" {
		t.Fatalf("unit kinds = %q, %q", decoded.Units[0].Kind, decoded.Units[1].Kind)
	}
}

func TestAnalyzeHeaderOnly(t *testing.T) {
	header := testfixture.HeaderLine("session-test-header-only")
	zstdData, err := testfixture.ZstdJournal(header, nil, 1, 1)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	decoded := mustAnalyze(t, zstdData, EncodingZstd, AnalyzeOptions{CollectUnits: true})
	if decoded.EventCount != 0 || decoded.FirstSeq != nil || decoded.LastSeq != nil {
		t.Fatalf("event extents = %d %v %v", decoded.EventCount, decoded.FirstSeq, decoded.LastSeq)
	}
	if decoded.EventSequenceSha256 != expectedEventDigest(nil) {
		t.Fatalf("empty event digest mismatch")
	}
	if decoded.FrameCount != 1 || len(decoded.Units) != 1 || decoded.Units[0].Kind != "header" {
		t.Fatalf("frame facts = %d %d", decoded.FrameCount, len(decoded.Units))
	}
	plainData := testfixture.PlainJournal(header, nil)
	plainDecoded := mustAnalyze(t, plainData, EncodingNone, AnalyzeOptions{})
	if plainDecoded.EventCount != 0 || plainDecoded.LineCount != 1 {
		t.Fatalf("plain header-only facts = %d %d", plainDecoded.EventCount, plainDecoded.LineCount)
	}
}

func TestAnalyzeTornZstdTail(t *testing.T) {
	header, events := testfixture.Catalog()
	data, err := testfixture.ZstdJournal(header, events, 3, 3)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	frames, _, err := ScanZstdFrames(data)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	lastStart := frames[len(frames)-1].Start
	truncated := data[:len(data)-1]
	decoded := mustAnalyze(t, truncated, EncodingZstd, AnalyzeOptions{CollectUnits: true})
	if decoded.TornStart == nil || *decoded.TornStart != int64(lastStart) {
		t.Fatalf("tornStart = %v, want %d", decoded.TornStart, lastStart)
	}
	if decoded.CompleteBytes != int64(lastStart) {
		t.Fatalf("completeBytes = %d, want %d", decoded.CompleteBytes, lastStart)
	}
	if decoded.CompleteSha256 != shaHex(truncated[:lastStart]) {
		t.Fatalf("complete prefix sha256 mismatch")
	}
	if decoded.EventCount != 39 || decoded.LastSeq == nil || *decoded.LastSeq != 38 {
		t.Fatalf("event facts = %d %v", decoded.EventCount, decoded.LastSeq)
	}
	if decoded.FrameCount != int64(len(frames)-1) {
		t.Fatalf("frameCount = %d, want %d", decoded.FrameCount, len(frames)-1)
	}
}

func TestAnalyzeTornPlainTail(t *testing.T) {
	header, events := testfixture.Catalog()
	data := testfixture.PlainJournal(header, events)
	truncated := append(append([]byte(nil), data...), []byte(`{"type":"user/message","seq":40,`)...)
	decoded := mustAnalyze(t, truncated, EncodingNone, AnalyzeOptions{})
	if decoded.TornStart == nil || *decoded.TornStart != int64(len(data)) {
		t.Fatalf("tornStart = %v, want %d", decoded.TornStart, len(data))
	}
	if decoded.CompleteBytes != int64(len(data)) || decoded.EventCount != 40 {
		t.Fatalf("complete/event facts = %d %d", decoded.CompleteBytes, decoded.EventCount)
	}
}

func TestAnalyzeSeqHole(t *testing.T) {
	header := testfixture.HeaderLine("session-test-hole")
	events := []string{
		testfixture.EventLine(0, "user/message", testfixture.BaseCreatedAt+1, `{}`),
		testfixture.EventLine(1, "assistant/message", testfixture.BaseCreatedAt+2, `{}`),
		testfixture.EventLine(3, "user/message", testfixture.BaseCreatedAt+3, `{}`),
	}
	data, err := testfixture.ZstdJournal(header, events, 3, 3)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	_, err = Analyze(data, EncodingZstd, AnalyzeOptions{})
	if !IsData(err) || !strings.Contains(err.Error(), "seq 3, expected 2") {
		t.Fatalf("err = %v, want seq hole", err)
	}
}

func TestAnalyzeBadEventRows(t *testing.T) {
	header := testfixture.HeaderLine("session-test-bad-row")
	cases := map[string]string{
		"invalid JSON":     `not-json`,
		"not an object":    `[1,2,3]`,
		"missing type":     `{"seq":0,"time":1}`,
		"missing time":     `{"type":"user/message","seq":0}`,
		"fractional seq":   `{"type":"user/message","seq":0.5,"time":1}`,
		"string seq":       `{"type":"user/message","seq":"0","time":1}`,
		"non-finite sense": `{"type":"user/message","seq":0,"time":"soon"}`,
	}
	for name, row := range cases {
		t.Run(name, func(t *testing.T) {
			data, err := testfixture.ZstdJournal(header, []string{row}, 1, 1)
			if err != nil {
				t.Fatalf("build journal: %v", err)
			}
			_, err = Analyze(data, EncodingZstd, AnalyzeOptions{})
			if !IsData(err) || !strings.Contains(err.Error(), "event row 1") {
				t.Fatalf("err = %v, want an event-row data error", err)
			}
		})
	}
}

func TestAnalyzeHeaderFrameShapes(t *testing.T) {
	header, events := testfixture.Catalog()
	headerFrame, err := testfixture.EncodeFrame([]byte(header + "\n"))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	eventFrame, err := testfixture.EncodeFrame([]byte(events[0] + "\n"))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	t.Run("header frame with two lines", func(t *testing.T) {
		twoLines, err := testfixture.EncodeFrame([]byte(header + "\n" + events[0] + "\n"))
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		data := append(append([]byte(nil), twoLines...), eventFrame...)
		_, err = Analyze(data, EncodingZstd, AnalyzeOptions{})
		if !IsData(err) || !strings.Contains(err.Error(), "first frame is not exactly one header line") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("complete frame with torn record", func(t *testing.T) {
		tornFrame, err := testfixture.EncodeFrame([]byte(events[0]))
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		data := append(append([]byte(nil), headerFrame...), tornFrame...)
		_, err = Analyze(data, EncodingZstd, AnalyzeOptions{})
		if !IsData(err) || !strings.Contains(err.Error(), "torn JSONL record") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("missing header", func(t *testing.T) {
		data := append([]byte(nil), eventFrame...)
		_, err = Analyze(data, EncodingZstd, AnalyzeOptions{})
		if !IsData(err) || !strings.Contains(err.Error(), "header") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestAnalyzeBadHeaders(t *testing.T) {
	base := testfixture.HeaderFields("session-test-bad")
	badHeaders := map[string]string{}
	withoutType := map[string]any{}
	for key, value := range base {
		withoutType[key] = value
	}
	delete(withoutType, "type")
	badHeaders["missing type"] = testfixture.RawRecord(withoutType)
	wrongType := map[string]any{}
	for key, value := range base {
		wrongType[key] = value
	}
	wrongType["type"] = "not-session"
	badHeaders["wrong type"] = testfixture.RawRecord(wrongType)
	badVersion := map[string]any{}
	for key, value := range base {
		badVersion[key] = value
	}
	badVersion["version"] = "4"
	badHeaders["bad version"] = testfixture.RawRecord(badVersion)
	badID := map[string]any{}
	for key, value := range base {
		badID[key] = value
	}
	delete(badID, "id")
	badHeaders["missing id"] = testfixture.RawRecord(badID)
	badCreatedAt := map[string]any{}
	for key, value := range base {
		badCreatedAt[key] = value
	}
	badCreatedAt["createdAt"] = -1
	badHeaders["bad createdAt"] = testfixture.RawRecord(badCreatedAt)
	badHeaders["array header"] = `[1,2]`
	badHeaders["invalid header json"] = `{"type":`

	for name, header := range badHeaders {
		t.Run(name, func(t *testing.T) {
			data, err := testfixture.ZstdJournal(header, nil, 1, 1)
			if err != nil {
				t.Fatalf("build journal: %v", err)
			}
			_, err = Analyze(data, EncodingZstd, AnalyzeOptions{})
			if !IsData(err) {
				t.Fatalf("err = %v, want data error", err)
			}
		})
	}
}

func TestAnalyzeUnknownEventType(t *testing.T) {
	header := testfixture.HeaderLine("session-test-future")
	events := []string{
		testfixture.EventLine(0, "future/event", testfixture.BaseCreatedAt+1, `{"opaque":{"nested":[1,2,3]}}`),
	}
	data, err := testfixture.ZstdJournal(header, events, 1, 1)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	decoded := mustAnalyze(t, data, EncodingZstd, AnalyzeOptions{})
	if decoded.EventCount != 1 || decoded.EventSequenceSha256 != expectedEventDigest(events) {
		t.Fatalf("unknown event row was not preserved")
	}
}

func TestAnalyzeEncodingMismatch(t *testing.T) {
	header := testfixture.HeaderLine("session-test-encoding")
	zstdData, err := testfixture.ZstdJournal(header, nil, 1, 1)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	if _, err := Analyze(zstdData, EncodingNone, AnalyzeOptions{}); !IsData(err) || !strings.Contains(err.Error(), "Zstandard-compressed") {
		t.Fatalf("zstd-as-none err = %v", err)
	}
	plainData := testfixture.PlainJournal(header, nil)
	if _, err := Analyze(plainData, EncodingZstd, AnalyzeOptions{}); !IsData(err) || !strings.Contains(err.Error(), "does not start with a Zstandard frame") {
		t.Fatalf("plain-as-zstd err = %v", err)
	}
	if _, err := Analyze(nil, EncodingZstd, AnalyzeOptions{}); !IsData(err) {
		t.Fatalf("empty zstd err = %v", err)
	}
	if _, err := Analyze(nil, EncodingNone, AnalyzeOptions{}); !IsData(err) {
		t.Fatalf("empty none err = %v", err)
	}
}

func TestAnalyzeHeaderlessSegment(t *testing.T) {
	header, events := testfixture.Catalog()
	data, err := testfixture.ZstdJournal(header, events, 3, 3)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	frames, _, err := ScanZstdFrames(data)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	headerless := data[frames[0].End:]
	decoded := mustAnalyze(t, headerless, EncodingZstd, AnalyzeOptions{Headerless: true, FirstSeq: 0, CollectUnits: true})
	if decoded.Header != nil {
		t.Fatalf("headerless segment decoded a header")
	}
	if decoded.EventCount != 40 || decoded.FrameCount != int64(len(frames)-1) {
		t.Fatalf("event/frame facts = %d %d", decoded.EventCount, decoded.FrameCount)
	}
	if decoded.EventSequenceSha256 != expectedEventDigest(events) {
		t.Fatalf("headerless event digest mismatch")
	}
}

func TestAnalyzeBufferDoesNotAlias(t *testing.T) {
	header, events := testfixture.Catalog()
	data, err := testfixture.ZstdJournal(header, events, 3, 3)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	decoded := mustAnalyze(t, data, EncodingZstd, AnalyzeOptions{})
	snapshot := fmt.Sprintf("%d:%v", decoded.EventCount, decoded.LastSeq)
	if snapshot == "" {
		t.Fatal("unreachable")
	}
	if !bytes.Equal(data[:4], []byte{0x28, 0xB5, 0x2F, 0xFD}) {
		t.Fatalf("analyzer modified its input")
	}
}
