package journal

import (
	"testing"

	"github.com/linhome/lin/internal/testfixture"
)

func catalogUnits(t *testing.T) (*Journal, []Unit, []byte) {
	t.Helper()
	header, events := testfixture.Catalog()
	data, err := testfixture.ZstdJournal(header, events, 3, 3)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	decoded := mustAnalyze(t, data, EncodingZstd, AnalyzeOptions{CollectUnits: true})
	return decoded, decoded.Units, data
}

func TestPlanSegmentsWholeJournal(t *testing.T) {
	decoded, units, data := catalogUnits(t)
	segments := PlanSegments(units, 1_000_000, 1_000_000)
	if len(segments) != 1 {
		t.Fatalf("segments = %d, want 1", len(segments))
	}
	segment := segments[0]
	if segment.Index != 1 || segment.Kind != "header+events" {
		t.Fatalf("segment identity = %+v", segment)
	}
	if segment.Start != 0 || segment.End != int64(len(data)) || segment.Bytes() != int64(len(data)) {
		t.Fatalf("segment bytes = %d..%d", segment.Start, segment.End)
	}
	if segment.EventCount != decoded.EventCount || segment.Parts != int64(len(units)) {
		t.Fatalf("segment counts = %d events, %d parts", segment.EventCount, segment.Parts)
	}
	if segment.FirstSeq == nil || *segment.FirstSeq != 0 || segment.LastSeq == nil || *segment.LastSeq != 39 {
		t.Fatalf("segment seq range = %v..%v", segment.FirstSeq, segment.LastSeq)
	}
}

func TestPlanSegmentsEventThreshold(t *testing.T) {
	decoded, units, data := catalogUnits(t)
	const maxEvents = 4
	segments := PlanSegments(units, maxEvents, 1_000_000)
	if len(segments) < 2 {
		t.Fatalf("segments = %d, want at least 2", len(segments))
	}
	assertSegmentsAlignToUnits(t, segments, units, int64(len(data)))
	var totalEvents int64
	for _, segment := range segments {
		if segment.EventCount > maxEvents && segment.Kind != "header+events" && segment.Kind != "header" {
			t.Fatalf("segment %d has %d events > %d without a header frame", segment.Index, segment.EventCount, maxEvents)
		}
		totalEvents += segment.EventCount
	}
	if totalEvents != decoded.EventCount {
		t.Fatalf("total events = %d, want %d", totalEvents, decoded.EventCount)
	}
	for index := 1; index < len(segments); index++ {
		if segments[index].Start != segments[index-1].End {
			t.Fatalf("segment %d is not contiguous", index+1)
		}
	}
}

func TestPlanSegmentsByteThreshold(t *testing.T) {
	decoded, units, data := catalogUnits(t)
	frameBytes := units[1].Bytes()
	maxBytes := frameBytes * 2
	segments := PlanSegments(units, 1_000_000, maxBytes)
	if len(segments) < 2 {
		t.Fatalf("segments = %d, want at least 2", len(segments))
	}
	assertSegmentsAlignToUnits(t, segments, units, int64(len(data)))
	for _, segment := range segments {
		if segment.Index == 1 {
			continue
		}
		if segment.Bytes() > maxBytes && segment.Parts > 1 {
			t.Fatalf("segment %d groups %d parts into %d bytes > %d", segment.Index, segment.Parts, segment.Bytes(), maxBytes)
		}
	}
	var totalEvents int64
	for _, segment := range segments {
		totalEvents += segment.EventCount
	}
	if totalEvents != decoded.EventCount {
		t.Fatalf("total events = %d, want %d", totalEvents, decoded.EventCount)
	}
}

func TestPlanSegmentsOversizedUnit(t *testing.T) {
	fifty := testfixture.Events(50)
	bigFrame, err := testfixture.EncodeFrame([]byte(joinLines(fifty) + "\n"))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	smallFrame, err := testfixture.EncodeFrame([]byte(`{"type":"user/message","seq":50,"time":2,"data":{}}` + "\n"))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	headerFrame, err := testfixture.EncodeFrame([]byte(testfixture.HeaderLine("session-test-oversized") + "\n"))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	units := []Unit{
		{Kind: "header", Start: 0, End: int64(len(headerFrame))},
		{
			Kind: "frame", Start: int64(len(headerFrame)), End: int64(len(headerFrame) + len(bigFrame)),
			EventCount: 50, FirstSeq: int64ptr(0), LastSeq: int64ptr(49),
			FirstEventTime: int64ptr(2), LastEventTime: int64ptr(51),
		},
		{
			Kind: "frame", Start: int64(len(headerFrame) + len(bigFrame)),
			End:        int64(len(headerFrame) + len(bigFrame) + len(smallFrame)),
			EventCount: 1, FirstSeq: int64ptr(50), LastSeq: int64ptr(50),
			FirstEventTime: int64ptr(2), LastEventTime: int64ptr(2),
		},
	}
	segments := PlanSegments(units, 10, 100)
	if len(segments) != 2 {
		t.Fatalf("segments = %d, want 2", len(segments))
	}
	if segments[0].EventCount != 50 || segments[0].Parts != 2 || segments[0].End != units[1].End {
		t.Fatalf("oversized first segment = %+v", segments[0])
	}
	if segments[1].EventCount != 1 || segments[1].Start != units[2].Start {
		t.Fatalf("second segment = %+v", segments[1])
	}
}

func TestPlanSegmentsHeaderOnly(t *testing.T) {
	header := testfixture.HeaderLine("session-test-plan-header")
	data, err := testfixture.ZstdJournal(header, nil, 1, 1)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	decoded := mustAnalyze(t, data, EncodingZstd, AnalyzeOptions{CollectUnits: true})
	segments := PlanSegments(decoded.Units, 512, 4<<20)
	if len(segments) != 1 || segments[0].Kind != "header" || segments[0].EventCount != 0 {
		t.Fatalf("segments = %+v", segments)
	}
	if segments[0].FirstSeq != nil || segments[0].Bytes() != int64(len(data)) {
		t.Fatalf("header segment facts = %+v", segments[0])
	}
}

func TestPlanSegmentsEmpty(t *testing.T) {
	if segments := PlanSegments(nil, 10, 10); len(segments) != 0 {
		t.Fatalf("segments = %d, want 0", len(segments))
	}
}

func TestPlanSegmentsPlainLines(t *testing.T) {
	header, events := testfixture.Catalog()
	data := testfixture.PlainJournal(header, events)
	decoded := mustAnalyze(t, data, EncodingNone, AnalyzeOptions{CollectUnits: true})
	segments := PlanSegments(decoded.Units, 5, 1<<20)
	assertSegmentsAlignToUnits(t, segments, decoded.Units, int64(len(data)))
	var total int64
	for _, segment := range segments {
		if segment.Parts == 0 {
			t.Fatalf("segment %d has no lines", segment.Index)
		}
		total += segment.EventCount
	}
	if total != 40 {
		t.Fatalf("event total = %d, want 40", total)
	}
}

func assertSegmentsAlignToUnits(t *testing.T, segments []PlannedSegment, units []Unit, totalBytes int64) {
	t.Helper()
	unitStarts := make(map[int64]bool, len(units))
	unitEnds := make(map[int64]bool, len(units))
	for _, unit := range units {
		unitStarts[unit.Start] = true
		unitEnds[unit.End] = true
	}
	var offset int64
	var parts int64
	for _, segment := range segments {
		if segment.Start != offset {
			t.Fatalf("segment %d starts at %d, want %d", segment.Index, segment.Start, offset)
		}
		if !unitStarts[segment.Start] {
			t.Fatalf("segment %d does not start on a unit boundary", segment.Index)
		}
		if !unitEnds[segment.End] {
			t.Fatalf("segment %d does not end on a unit boundary", segment.Index)
		}
		parts += segment.Parts
		offset = segment.End
	}
	if offset != totalBytes {
		t.Fatalf("segments cover %d bytes, want %d", offset, totalBytes)
	}
	if parts != int64(len(units)) {
		t.Fatalf("segment parts = %d, want %d", parts, len(units))
	}
}

func joinLines(lines []string) string {
	result := ""
	for index, line := range lines {
		if index > 0 {
			result += "\n"
		}
		result += line
	}
	return result
}
