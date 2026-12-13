package journal

// PlannedSegment is one physical volume planned over atomic units. The
// thresholds are targets, not caps: a volume never splits a frame or a line, a
// header volume always also holds the first whole frame that crosses a
// threshold, and one oversized append unit becomes one oversized volume.
type PlannedSegment struct {
	Index          int
	Kind           string // header, header+events, events
	Start          int64
	End            int64
	EventCount     int64
	FirstSeq       *int64
	LastSeq        *int64
	FirstEventTime *int64
	LastEventTime  *int64
	Parts          int64 // frames (zstd) or lines (none)
}

// Bytes is the number of source bytes the planned volume covers.
func (segment PlannedSegment) Bytes() int64 { return segment.End - segment.Start }

// PlanSegments groups atomic units into frame-aligned volumes. It is a direct
// port of planSegments in tools/journal/journal-codec.mjs.
func PlanSegments(units []Unit, maxEvents, maxBytes int64) []PlannedSegment {
	segments := make([]PlannedSegment, 0)
	cursor := 0
	for cursor < len(units) {
		first := units[cursor]
		hasHeader := first.Kind == "header"
		segment := PlannedSegment{
			Start:          first.Start,
			End:            first.End,
			EventCount:     first.EventCount,
			FirstSeq:       first.FirstSeq,
			LastSeq:        first.LastSeq,
			FirstEventTime: first.FirstEventTime,
			LastEventTime:  first.LastEventTime,
			Parts:          1,
		}
		cursor++
		for cursor < len(units) {
			next := units[cursor]
			wouldExceed := segment.EventCount > 0 &&
				(segment.EventCount+next.EventCount > maxEvents ||
					segment.Bytes()+(next.End-next.Start) > maxBytes)
			if wouldExceed {
				break
			}
			segment.End = next.End
			segment.EventCount += next.EventCount
			if next.EventCount > 0 {
				segment.LastSeq = next.LastSeq
				segment.LastEventTime = next.LastEventTime
				if segment.FirstSeq == nil {
					segment.FirstSeq = next.FirstSeq
					segment.FirstEventTime = next.FirstEventTime
				}
			}
			segment.Parts++
			cursor++
		}
		if segment.EventCount == 0 {
			segment.Kind = "header"
		} else if hasHeader {
			segment.Kind = "header+events"
		} else {
			segment.Kind = "events"
		}
		segments = append(segments, segment)
	}
	for index := range segments {
		segments[index].Index = index + 1
	}
	return segments
}
