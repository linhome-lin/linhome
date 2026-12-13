package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// SegmentOptions configures one segment run.
type SegmentOptions struct {
	OutputDir     string
	SegmentEvents int64
	SegmentBytes  int64
	AllowLiveCopy bool
	AllowTornTail bool
}

// SegmentResult reports what a segment run archived.
type SegmentResult struct {
	OutputDir           string
	SourcePath          string
	Encoding            string
	SourceBytes         int64
	SourceSha256        string
	ArchivedCopy        string
	ArchivedCopySha256  string
	Segments            int
	EventCount          int64
	FirstSeq            *int64
	LastSeq             *int64
	TornTail            *TornTail
	StitchMode          string
	StitchBytes         int64
	StitchSha256        string
	EventSequenceSha256 string
	ManifestSha256      string
	// SourceAppended is true when a live source was appended to after the
	// verified copy was taken; the archive itself is from the verified copy.
	SourceAppended bool
}

// Segment archives one journal into a dsh-journal-segments archive directory.
// Segment boundaries are complete Zstandard frame boundaries (or complete JSONL
// lines for compression none), so stitching the volumes reproduces the source
// bytes exactly. The source is only ever opened for reading.
func Segment(sourcePath string, opts SegmentOptions) (*SegmentResult, error) {
	sourceAbs, err := filepath.Abs(sourcePath)
	if err != nil {
		return nil, usagef("input path is invalid: %s", sourcePath)
	}
	sourceInfo, err := os.Stat(sourceAbs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, usagef("input journal does not exist: %s", sourceAbs)
		}
		return nil, fmt.Errorf("stat input journal: %w", err)
	}
	if sourceInfo.IsDir() {
		return nil, usagef("input journal is a directory: %s", sourceAbs)
	}
	encoding, err := DetectEncoding(sourceAbs)
	if err != nil {
		return nil, err
	}
	if opts.SegmentEvents < 1 {
		return nil, usagef("--segment-events must be at least 1")
	}
	if opts.SegmentBytes < 1 {
		return nil, usagef("--segment-bytes must be at least 1")
	}
	outputAbs, err := filepath.Abs(opts.OutputDir)
	if err != nil {
		return nil, usagef("output directory path is invalid: %s", opts.OutputDir)
	}
	if IsLiveJournalPath(outputAbs) {
		return nil, refusef("refusing to write an archive under a live sessions path: %s", outputAbs)
	}
	liveInput := IsLiveJournalPath(sourceAbs)
	if liveInput && !opts.AllowLiveCopy {
		return nil, refusef("refusing to read a live session journal: %s; pass --allow-copy to archive a verified copy (the original is never modified)", sourceAbs)
	}
	if outputInfo, err := os.Stat(outputAbs); err == nil {
		if !outputInfo.IsDir() {
			return nil, usagef("output path exists and is not a directory: %s", outputAbs)
		}
		entries, err := os.ReadDir(outputAbs)
		if err != nil {
			return nil, fmt.Errorf("read output directory: %w", err)
		}
		if len(entries) > 0 {
			return nil, usagef("output directory must be absent or empty: %s", outputAbs)
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("stat output directory: %w", err)
	}
	if err := os.MkdirAll(outputAbs, 0o755); err != nil {
		return nil, fmt.Errorf("create output directory: %w", err)
	}

	analysisPath := sourceAbs
	sourceSha256 := ""
	archivedCopy := ""
	archivedCopySha256 := ""
	if liveInput {
		copyDir := filepath.Join(outputAbs, "source")
		if err := os.MkdirAll(copyDir, 0o755); err != nil {
			return nil, fmt.Errorf("create source copy directory: %w", err)
		}
		leaf := filepath.Base(sourceAbs)
		copyPath := filepath.Join(copyDir, leaf)
		preCopySha256, err := sha256File(sourceAbs)
		if err != nil {
			return nil, fmt.Errorf("hash live source journal: %w", err)
		}
		if err := copyFile(sourceAbs, copyPath); err != nil {
			return nil, fmt.Errorf("copy live source journal: %w", err)
		}
		copySha256, err := sha256File(copyPath)
		if err != nil {
			return nil, fmt.Errorf("hash live source copy: %w", err)
		}
		if copySha256 != preCopySha256 {
			return nil, dataf("the live journal changed while it was copied (sha256 %s -> %s); rerun when the session is idle", preCopySha256, copySha256)
		}
		analysisPath = copyPath
		sourceSha256 = copySha256
		archivedCopy = "source/" + leaf
		archivedCopySha256 = copySha256
	}

	buffer, err := os.ReadFile(analysisPath)
	if err != nil {
		return nil, fmt.Errorf("read journal: %w", err)
	}
	if sourceSha256 == "" {
		sourceSha256 = sha256Hex(buffer)
	} else if sha256Hex(buffer) != sourceSha256 {
		return nil, dataf("the verified source copy changed after it was hashed (sha256 %s); rerun when the session is idle", sourceSha256)
	}
	decoded, err := Analyze(buffer, encoding, AnalyzeOptions{CollectUnits: true})
	if err != nil {
		return nil, err
	}
	if decoded.Header == nil {
		return nil, dataf("the journal has no session header")
	}
	if decoded.Header.Version != SessionFormatVersion {
		return nil, dataf("unsupported session format version %d; this tool archives v4 journals only", decoded.Header.Version)
	}
	var tornTail *TornTail
	if decoded.TornStart != nil {
		tornBytes := decoded.Bytes - *decoded.TornStart
		if !opts.AllowTornTail {
			return nil, dataf("source journal ends with a torn final frame at byte %d (%d trailing bytes); the running app repairs a torn tail on its next write — rerun after that repair, or pass --allow-torn-tail to archive only the complete prefix", *decoded.TornStart, tornBytes)
		}
		tornTail = &TornTail{Offset: *decoded.TornStart, Bytes: tornBytes}
	}

	planned := PlanSegments(decoded.Units, opts.SegmentEvents, opts.SegmentBytes)
	segmentsDir := filepath.Join(outputAbs, "segments")
	if err := os.MkdirAll(segmentsDir, 0o755); err != nil {
		return nil, fmt.Errorf("create segments directory: %w", err)
	}
	extension := ".jsonl.zstd"
	if encoding == EncodingNone {
		extension = ".jsonl"
	}
	seqWidth := 6
	if decoded.LastSeq != nil {
		if width := len(fmt.Sprintf("%d", *decoded.LastSeq)); width > seqWidth {
			seqWidth = width
		}
	}
	entries := make([]SegmentEntry, 0, len(planned))
	var totalBytes, totalEvents, expectedOffset, expectedSeq int64
	for _, segment := range planned {
		if segment.Start != expectedOffset {
			return nil, dataf("segment %d is not contiguous with its predecessor (expected source offset %d, got %d)", segment.Index, expectedOffset, segment.Start)
		}
		if segment.FirstSeq != nil {
			if *segment.FirstSeq != expectedSeq {
				return nil, dataf("segment %d starts at seq %d but the journal expects seq %d", segment.Index, *segment.FirstSeq, expectedSeq)
			}
			if segment.LastSeq == nil || segment.EventCount != *segment.LastSeq-*segment.FirstSeq+1 {
				return nil, dataf("segment %d has an inconsistent seq range %d..%d for %d events", segment.Index, *segment.FirstSeq, *segment.LastSeq, segment.EventCount)
			}
			expectedSeq = *segment.LastSeq + 1
		}
		if segment.Index == 1 {
			if segment.Kind != "header" && segment.Kind != "header+events" {
				return nil, dataf("segment 1 must carry the journal header")
			}
		} else if segment.Kind != "events" {
			return nil, dataf("segment %d must carry events only, not a header", segment.Index)
		}
		if segment.Kind == "header" && len(planned) != 1 {
			return nil, dataf("a header-only segment must be the only segment")
		}
		if segment.Kind == "header" && segment.FirstSeq != nil {
			return nil, dataf("a header-only segment cannot contain events")
		}
		var leaf string
		if segment.Kind == "header" {
			leaf = fmt.Sprintf("%04d-header%s", segment.Index, extension)
		} else {
			leaf = fmt.Sprintf("%04d-%0*d-%0*d%s", segment.Index, seqWidth, *segment.FirstSeq, seqWidth, *segment.LastSeq, extension)
		}
		leafPath := filepath.Join(segmentsDir, leaf)
		segmentData := buffer[int(segment.Start):int(segment.End)]
		if err := writeFileDurable(leafPath, segmentData, 0o644); err != nil {
			return nil, fmt.Errorf("write segment %s: %w", leaf, err)
		}
		writtenInfo, err := os.Stat(leafPath)
		if err != nil {
			return nil, fmt.Errorf("stat written segment %s: %w", leaf, err)
		}
		if writtenInfo.Size() != segment.Bytes() {
			return nil, dataf("segment %d byte count mismatch after copy: expected %d, wrote %d", segment.Index, segment.Bytes(), writtenInfo.Size())
		}
		entry := SegmentEntry{
			Index:          segment.Index,
			File:           "segments/" + leaf,
			Kind:           segment.Kind,
			SourceOffset:   segment.Start,
			Bytes:          segment.Bytes(),
			Sha256:         sha256Hex(segmentData),
			EventCount:     segment.EventCount,
			FirstSeq:       segment.FirstSeq,
			LastSeq:        segment.LastSeq,
			FirstEventTime: segment.FirstEventTime,
			LastEventTime:  segment.LastEventTime,
		}
		if encoding == EncodingZstd {
			entry.FrameCount = int64ptr(segment.Parts)
		} else {
			entry.LineCount = int64ptr(segment.Parts)
		}
		entries = append(entries, entry)
		totalBytes += entry.Bytes
		totalEvents += entry.EventCount
		expectedOffset += entry.Bytes
	}
	if totalBytes != decoded.CompleteBytes {
		return nil, dataf("segmented byte total %d does not equal the complete source prefix %d", totalBytes, decoded.CompleteBytes)
	}
	if totalEvents != decoded.EventCount {
		return nil, dataf("segmented event total %d does not equal the source event count %d", totalEvents, decoded.EventCount)
	}
	if tornTail == nil && decoded.CompleteBytes != decoded.Bytes {
		return nil, dataf("segmentation claim is inconsistent: a complete journal has a shorter complete prefix")
	}

	stitchMode := "byte-identical"
	if tornTail != nil {
		stitchMode = "byte-identical-prefix"
	}
	var archivedCopyPtr *string
	if archivedCopy != "" {
		archivedCopyPtr = &archivedCopy
	}
	session := SessionInfo{
		ID:              decoded.Header.ID,
		Version:         decoded.Header.Version,
		CreatedAt:       decoded.Header.CreatedAt,
		IsSeeded:        decoded.Header.IsSeeded,
		DelegationDepth: decoded.Header.DelegationDepth,
		Cwd:             decoded.Header.Cwd,
		ParentSession:   decoded.Header.ParentSession,
		Origin:          decoded.Header.Origin,
		AgentPreset:     decoded.Header.AgentPreset,
	}
	manifest := &Manifest{
		Format:        FormatName,
		FormatVersion: FormatVersion,
		CreatedAt:     time.Now().UTC().Format(createdAtLayout),
		Tool:          ToolInfo{Name: "lin", Version: ToolVersion(Version)},
		Source: SourceRecord{
			Path:             sourceAbs,
			Encoding:         encoding,
			Bytes:            decoded.Bytes,
			Sha256:           decoded.Sha256,
			CompleteBytes:    decoded.CompleteBytes,
			CompleteSha256:   decoded.CompleteSha256,
			HeaderLineSha256: decoded.HeaderLineSha256,
			ArchivedCopy:     archivedCopyPtr,
			TornTail:         tornTail,
			Session:          session,
		},
		Stitch: StitchRecord{
			Mode:                stitchMode,
			Bytes:               decoded.CompleteBytes,
			Sha256:              decoded.CompleteSha256,
			EventCount:          decoded.EventCount,
			FirstSeq:            decoded.FirstSeq,
			LastSeq:             decoded.LastSeq,
			EventSequenceSha256: decoded.EventSequenceSha256,
		},
		Segments: entries,
	}
	manifestSha256, err := WriteManifest(outputAbs, manifest)
	if err != nil {
		return nil, fmt.Errorf("write manifest: %w", err)
	}

	result := &SegmentResult{
		OutputDir:           outputAbs,
		SourcePath:          sourceAbs,
		Encoding:            encoding,
		SourceBytes:         decoded.Bytes,
		SourceSha256:        decoded.Sha256,
		ArchivedCopy:        archivedCopy,
		ArchivedCopySha256:  archivedCopySha256,
		Segments:            len(entries),
		EventCount:          decoded.EventCount,
		FirstSeq:            decoded.FirstSeq,
		LastSeq:             decoded.LastSeq,
		TornTail:            tornTail,
		StitchMode:          stitchMode,
		StitchBytes:         decoded.CompleteBytes,
		StitchSha256:        decoded.CompleteSha256,
		EventSequenceSha256: decoded.EventSequenceSha256,
		ManifestSha256:      manifestSha256,
	}
	if liveInput {
		if afterSha256, err := sha256File(sourceAbs); err == nil && afterSha256 != sourceSha256 {
			result.SourceAppended = true
		}
		return result, nil
	}
	afterSha256, err := sha256File(sourceAbs)
	if err != nil {
		return nil, fmt.Errorf("re-hash source journal: %w", err)
	}
	if afterSha256 != sourceSha256 {
		return nil, dataf("the source journal changed while it was archived (sha256 %s -> %s); rerun when it is stable", sourceSha256, afterSha256)
	}
	return result, nil
}
