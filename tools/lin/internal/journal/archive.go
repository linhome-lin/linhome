package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ArchiveVerification reports the facts proven by verifying an archive,
// including the byte-identical stitch contract.
type ArchiveVerification struct {
	Dir                 string
	Manifest            *Manifest
	ManifestSha256      string
	Format              string
	FormatVersion       int
	Encoding            string
	SegmentCount        int
	SourceBytes         int64
	SourceSha256        string
	CompleteBytes       int64
	HeaderLineSha256    string
	TornTail            *TornTail
	EventCount          int64
	FirstSeq            *int64
	LastSeq             *int64
	StitchMode          string
	StitchedBytes       int64
	StitchedSha256      string
	EventSequenceSha256 string
	OutputPath          string
}

// VerifyArchive verifies a dsh-journal-segments archive independently of the
// original journal: manifest digest, per-volume size/hash/offset, every volume
// decoded on its own, contiguous seq ranges across volumes, a fresh byte-
// identical stitch, and the logical event-sequence digest of the stitched
// journal.
//
// When outputPath is non-empty the verified stitch is published there. The
// caller has already checked that outputPath does not exist.
func VerifyArchive(dir, outputPath string) (*ArchiveVerification, error) {
	archiveDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, usagef("archive directory path is invalid: %s", dir)
	}
	archiveInfo, err := os.Stat(archiveDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, usagef("archive directory does not exist: %s", archiveDir)
		}
		return nil, fmt.Errorf("stat archive directory: %w", err)
	}
	if !archiveInfo.IsDir() {
		return nil, usagef("archive path is not a directory: %s", archiveDir)
	}
	manifest, manifestSha256, err := readManifest(archiveDir)
	if err != nil {
		return nil, err
	}
	if manifest.Format != FormatName {
		return nil, dataf("not a %s archive (format: %s)", FormatName, manifest.Format)
	}
	if manifest.FormatVersion != FormatVersion {
		return nil, dataf("unsupported archive format version %d", manifest.FormatVersion)
	}
	encoding := manifest.Source.Encoding
	if encoding != EncodingZstd && encoding != EncodingNone {
		return nil, dataf("archive records an unknown source encoding: %s", encoding)
	}
	segments := manifest.Segments
	if len(segments) == 0 {
		return nil, dataf("archive manifest lists no segments")
	}
	source := manifest.Source
	if source.Bytes < 0 || source.CompleteBytes < 0 || source.CompleteBytes > source.Bytes {
		return nil, dataf("manifest source byte counts are inconsistent: complete %d of %d", source.CompleteBytes, source.Bytes)
	}
	if source.TornTail != nil {
		if source.TornTail.Offset != source.CompleteBytes || source.TornTail.Bytes != source.Bytes-source.CompleteBytes {
			return nil, dataf("manifest torn-tail record is inconsistent: offset %d, bytes %d, complete %d of %d", source.TornTail.Offset, source.TornTail.Bytes, source.CompleteBytes, source.Bytes)
		}
	} else if source.CompleteBytes != source.Bytes {
		return nil, dataf("manifest records a complete prefix but no torn tail: complete %d of %d", source.CompleteBytes, source.Bytes)
	}

	verification := &ArchiveVerification{
		Dir:              archiveDir,
		Manifest:         manifest,
		ManifestSha256:   manifestSha256,
		Format:           manifest.Format,
		FormatVersion:    manifest.FormatVersion,
		Encoding:         encoding,
		SourceBytes:      source.Bytes,
		SourceSha256:     source.Sha256,
		CompleteBytes:    source.CompleteBytes,
		HeaderLineSha256: source.HeaderLineSha256,
		TornTail:         source.TornTail,
	}
	segmentPaths := make([]string, 0, len(segments))
	var expectedOffset, expectedSeq, totalEvents int64
	for position, segment := range segments {
		if segment.Index != position+1 {
			return nil, dataf("manifest segment order is broken at row %d (index %d)", position, segment.Index)
		}
		if segment.Bytes < 0 || segment.SourceOffset < 0 || segment.EventCount < 0 {
			return nil, dataf("manifest segment %d has negative size/offset/count", segment.Index)
		}
		relative := segment.File
		if !safeRelativePath(relative) {
			return nil, dataf("manifest segment path is not a safe relative path: %s", relative)
		}
		fullPath := filepath.Join(archiveDir, filepath.FromSlash(relative))
		if !IsPathWithin(fullPath, archiveDir) {
			return nil, dataf("manifest segment path escapes the archive: %s", relative)
		}
		segmentInfo, err := os.Stat(fullPath)
		if err != nil || segmentInfo.IsDir() {
			return nil, dataf("missing segment file: %s", relative)
		}
		if segmentInfo.Size() != segment.Bytes {
			return nil, dataf("segment %s size mismatch: manifest says %d, file has %d", relative, segment.Bytes, segmentInfo.Size())
		}
		segmentBytes, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, fmt.Errorf("read segment %s: %w", relative, err)
		}
		actualSha256 := sha256Hex(segmentBytes)
		if !strings.EqualFold(actualSha256, segment.Sha256) {
			return nil, dataf("segment %s sha256 mismatch: manifest says %s, file has %s", relative, segment.Sha256, actualSha256)
		}
		if segment.SourceOffset != expectedOffset {
			return nil, dataf("segment %s is not contiguous: expected source offset %d, manifest says %d", relative, expectedOffset, segment.SourceOffset)
		}
		expectedOffset += segment.Bytes
		if segment.FirstSeq != nil {
			if *segment.FirstSeq != expectedSeq {
				return nil, dataf("segment %s starts at seq %d but the journal expects seq %d", relative, *segment.FirstSeq, expectedSeq)
			}
			if segment.LastSeq == nil || segment.EventCount != *segment.LastSeq-*segment.FirstSeq+1 {
				return nil, dataf("segment %s has an inconsistent seq range for %d events", relative, segment.EventCount)
			}
			expectedSeq = *segment.LastSeq + 1
		} else {
			if segment.EventCount != 0 {
				return nil, dataf("segment %s claims events without a seq range", relative)
			}
			if position != 0 {
				return nil, dataf("segment %s has no events but is not the header segment", relative)
			}
		}
		totalEvents += segment.EventCount
		if position == 0 {
			if segment.Kind != "header" && segment.Kind != "header+events" {
				return nil, dataf("segment 1 must carry the journal header")
			}
		} else if segment.Kind != "events" {
			return nil, dataf("segment %s must carry events only, not a header", relative)
		}
		if segment.Kind == "header" && len(segments) != 1 {
			return nil, dataf("a header-only segment must be the only segment")
		}
		if segment.Kind == "header" && segment.FirstSeq != nil {
			return nil, dataf("a header-only segment cannot contain events")
		}

		firstSeq := int64(0)
		if segment.FirstSeq != nil {
			firstSeq = *segment.FirstSeq
		}
		decoded, err := Analyze(segmentBytes, encoding, AnalyzeOptions{Headerless: position > 0, FirstSeq: firstSeq})
		if err != nil {
			return nil, dataf("segment %s: %v", relative, err)
		}
		if decoded.TornStart != nil {
			return nil, dataf("segment %s ends with a torn frame at byte %d; segments must end on complete frames", relative, *decoded.TornStart)
		}
		if decoded.EventCount != segment.EventCount {
			return nil, dataf("segment %s decodes to %d events, manifest says %d", relative, decoded.EventCount, segment.EventCount)
		}
		if segment.FirstSeq == nil {
			if decoded.FirstSeq != nil {
				return nil, dataf("segment %s decodes to no events but the manifest records seq %d", relative, *decoded.FirstSeq)
			}
		} else {
			if decoded.FirstSeq == nil || decoded.LastSeq == nil || *decoded.FirstSeq != *segment.FirstSeq || *decoded.LastSeq != *segment.LastSeq {
				return nil, dataf("segment %s decodes to a seq range that does not match the manifest", relative)
			}
			if segment.FirstEventTime != nil && (decoded.FirstEventTime == nil || *decoded.FirstEventTime != *segment.FirstEventTime) {
				return nil, dataf("segment %s first event time mismatch", relative)
			}
			if segment.LastEventTime != nil && (decoded.LastEventTime == nil || *decoded.LastEventTime != *segment.LastEventTime) {
				return nil, dataf("segment %s last event time mismatch", relative)
			}
		}
		if encoding == EncodingZstd && segment.FrameCount != nil && decoded.FrameCount != *segment.FrameCount {
			return nil, dataf("segment %s frame count mismatch: manifest says %d, decodes to %d", relative, *segment.FrameCount, decoded.FrameCount)
		}
		if encoding == EncodingNone && segment.LineCount != nil && decoded.LineCount != *segment.LineCount {
			return nil, dataf("segment %s line count mismatch: manifest says %d, decodes to %d", relative, *segment.LineCount, decoded.LineCount)
		}
		if position == 0 {
			if decoded.Header == nil {
				return nil, dataf("segment 1 does not decode to a session header")
			}
			if !strings.EqualFold(decoded.HeaderLineSha256, source.HeaderLineSha256) {
				return nil, dataf("segment 1 header line sha256 does not match the archive manifest")
			}
		} else if decoded.Header != nil {
			return nil, dataf("segment %s must not start with a header", relative)
		}
		segmentPaths = append(segmentPaths, fullPath)
	}

	stitch := manifest.Stitch
	if expectedOffset != stitch.Bytes {
		return nil, dataf("stitched byte total %d does not match the manifest stitch size %d", expectedOffset, stitch.Bytes)
	}
	if totalEvents != stitch.EventCount {
		return nil, dataf("segmented event total %d does not match the manifest stitch event count %d", totalEvents, stitch.EventCount)
	}
	if source.CompleteBytes != stitch.Bytes {
		return nil, dataf("manifest source complete bytes %d do not match the stitch size %d", source.CompleteBytes, stitch.Bytes)
	}
	stitchMode := stitch.Mode
	if stitchMode != "byte-identical" && stitchMode != "byte-identical-prefix" {
		return nil, dataf("archives with unknown stitch mode %q cannot be verified", stitchMode)
	}
	if stitchMode == "byte-identical" && source.TornTail != nil {
		return nil, dataf("archive claims byte-identical stitching but records a torn tail")
	}
	if stitchMode == "byte-identical" && !strings.EqualFold(stitch.Sha256, source.Sha256) {
		return nil, dataf("archive claims byte-identical stitching but its stitch and source sha256 differ")
	}

	var outputAbs string
	stitchDir := os.TempDir()
	if outputPath != "" {
		outputAbs, err = filepath.Abs(outputPath)
		if err != nil {
			return nil, usagef("output path is invalid: %s", outputPath)
		}
		if IsLiveJournalPath(outputAbs) {
			return nil, refusef("refusing to write a stitched journal under a live sessions path: %s", outputAbs)
		}
		if _, statErr := os.Lstat(outputAbs); statErr == nil {
			return nil, usagef("stitch output already exists: %s", outputAbs)
		} else if !os.IsNotExist(statErr) {
			return nil, fmt.Errorf("stat stitch output: %w", statErr)
		}
		if err := os.MkdirAll(filepath.Dir(outputAbs), 0o755); err != nil {
			return nil, fmt.Errorf("create stitch output directory: %w", err)
		}
		stitchDir = filepath.Dir(outputAbs)
	}
	temporaryFile, err := os.CreateTemp(stitchDir, ".lin-journal-stitch-*")
	if err != nil {
		return nil, fmt.Errorf("create stitch temporary file: %w", err)
	}
	temporaryPath := temporaryFile.Name()
	defer os.Remove(temporaryPath)
	hasher := sha256.New()
	stitchedBytes := int64(0)
	for _, segmentPath := range segmentPaths {
		input, err := os.Open(segmentPath)
		if err != nil {
			temporaryFile.Close()
			return nil, fmt.Errorf("open segment %s: %w", segmentPath, err)
		}
		written, err := io.Copy(io.MultiWriter(temporaryFile, hasher), input)
		input.Close()
		if err != nil {
			temporaryFile.Close()
			return nil, fmt.Errorf("stitch segment %s: %w", segmentPath, err)
		}
		stitchedBytes += written
	}
	if err := temporaryFile.Sync(); err != nil {
		temporaryFile.Close()
		return nil, fmt.Errorf("sync stitch temporary file: %w", err)
	}
	if err := temporaryFile.Close(); err != nil {
		return nil, fmt.Errorf("close stitch temporary file: %w", err)
	}
	if stitchedBytes != stitch.Bytes {
		return nil, dataf("stitched file size %d does not match the manifest stitch size %d", stitchedBytes, stitch.Bytes)
	}
	stitchedSha256 := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(stitchedSha256, stitch.Sha256) {
		return nil, dataf("stitched sha256 %s does not match the manifest stitch sha256 %s", stitchedSha256, stitch.Sha256)
	}
	stitched, err := os.ReadFile(temporaryPath)
	if err != nil {
		return nil, fmt.Errorf("read stitched journal: %w", err)
	}
	analysis, err := Analyze(stitched, encoding, AnalyzeOptions{})
	if err != nil {
		return nil, dataf("stitched journal: %v", err)
	}
	if analysis.TornStart != nil {
		return nil, dataf("stitched journal ends with a torn frame")
	}
	if analysis.EventCount != stitch.EventCount {
		return nil, dataf("stitched journal decodes to %d events, manifest records %d", analysis.EventCount, stitch.EventCount)
	}
	if !strings.EqualFold(analysis.EventSequenceSha256, stitch.EventSequenceSha256) {
		return nil, dataf("stitched journal event sequence digest differs from the manifest (logical sequence is not reproduced)")
	}
	if analysis.FirstSeq == nil {
		if stitch.FirstSeq != nil {
			return nil, dataf("stitched journal has no events but the manifest records a seq range")
		}
	} else if stitch.FirstSeq == nil || *analysis.FirstSeq != *stitch.FirstSeq || analysis.LastSeq == nil || *analysis.LastSeq != *stitch.LastSeq {
		return nil, dataf("stitched journal decodes to a seq range that does not match the manifest")
	}
	if !strings.EqualFold(analysis.HeaderLineSha256, source.HeaderLineSha256) {
		return nil, dataf("stitched journal header line sha256 does not match the manifest")
	}
	if stitchMode == "byte-identical" && !strings.EqualFold(stitchedSha256, source.Sha256) {
		return nil, dataf("stitched sha256 %s differs from the recorded source sha256 %s", stitchedSha256, source.Sha256)
	}
	if outputPath != "" {
		if err := os.Rename(temporaryPath, outputAbs); err != nil {
			return nil, fmt.Errorf("publish stitched journal: %w", err)
		}
		verification.OutputPath = outputAbs
	}

	verification.SegmentCount = len(segments)
	verification.EventCount = totalEvents
	verification.FirstSeq = stitch.FirstSeq
	verification.LastSeq = stitch.LastSeq
	verification.StitchMode = stitchMode
	verification.StitchedBytes = stitchedBytes
	verification.StitchedSha256 = stitchedSha256
	verification.EventSequenceSha256 = analysis.EventSequenceSha256
	return verification, nil
}
