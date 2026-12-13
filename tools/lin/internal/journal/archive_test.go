package journal

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/testfixture"
)

func writeCatalogJournal(t *testing.T, dir string, firstBatch, batch int) (string, []byte, string, []string) {
	t.Helper()
	header, events := testfixture.Catalog()
	data, err := testfixture.ZstdJournal(header, events, firstBatch, batch)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	path := testfixture.WriteFile(t, dir, "session.v4.jsonl.zstd", data)
	return path, data, header, events
}

func segmentFixture(t *testing.T, source string, opts SegmentOptions) *SegmentResult {
	t.Helper()
	result, err := Segment(source, opts)
	if err != nil {
		t.Fatalf("segment: %v", err)
	}
	return result
}

func loadArchiveManifest(t *testing.T, dir string) (*Manifest, []byte) {
	t.Helper()
	manifestBytes, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var manifest Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	return &manifest, manifestBytes
}

// rewriteManifest writes a mutated manifest and re-records manifest.sha256, so
// the archive stays physically consistent and only logical checks can catch it.
func rewriteManifest(t *testing.T, dir string, mutate func(*Manifest)) {
	t.Helper()
	manifest, _ := loadArchiveManifest(t, dir)
	mutate(manifest)
	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	encoded = append(encoded, '\n')
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), encoded, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.sha256"), []byte(sha256Hex(encoded)+"\n"), 0o644); err != nil {
		t.Fatalf("write manifest.sha256: %v", err)
	}
}

func archivePath(t *testing.T, dir string, entry SegmentEntry) string {
	t.Helper()
	return filepath.Join(dir, filepath.FromSlash(entry.File))
}

func TestSegmentStitchByteIdentical(t *testing.T) {
	dir := t.TempDir()
	source, sourceData, header, events := writeCatalogJournal(t, dir, 3, 3)
	archiveDir := filepath.Join(dir, "archive")
	result := segmentFixture(t, source, SegmentOptions{
		OutputDir:     archiveDir,
		SegmentEvents: 5,
		SegmentBytes:  1 << 20,
	})
	if result.StitchMode != "byte-identical" || result.TornTail != nil {
		t.Fatalf("stitch mode = %q, torn = %v", result.StitchMode, result.TornTail)
	}
	if result.Segments < 2 {
		t.Fatalf("segments = %d, want at least 2", result.Segments)
	}
	if result.EventCount != 40 || result.FirstSeq == nil || *result.FirstSeq != 0 ||
		result.LastSeq == nil || *result.LastSeq != 39 {
		t.Fatalf("event facts = %d %v %v", result.EventCount, result.FirstSeq, result.LastSeq)
	}
	if result.SourceSha256 != shaHex(sourceData) {
		t.Fatalf("source sha256 = %s, want %s", result.SourceSha256, shaHex(sourceData))
	}
	if result.StitchSha256 != shaHex(sourceData) || result.StitchBytes != int64(len(sourceData)) {
		t.Fatalf("stitch identity mismatch")
	}
	if result.ArchivedCopy != "" {
		t.Fatalf("archived copy = %q for a non-live source", result.ArchivedCopy)
	}
	if !bytes.Equal(mustReadFile(t, source), sourceData) {
		t.Fatalf("segment modified the source journal")
	}

	manifest, manifestBytes := loadArchiveManifest(t, archiveDir)
	if manifest.Format != FormatName || manifest.FormatVersion != FormatVersion {
		t.Fatalf("manifest identity = %s v%d", manifest.Format, manifest.FormatVersion)
	}
	if manifest.Source.Encoding != EncodingZstd || manifest.Source.Bytes != int64(len(sourceData)) ||
		manifest.Source.Sha256 != shaHex(sourceData) || manifest.Source.CompleteBytes != int64(len(sourceData)) {
		t.Fatalf("manifest source identity mismatch")
	}
	if manifest.Source.HeaderLineSha256 != shaHex([]byte(header)) {
		t.Fatalf("manifest header line sha256 mismatch")
	}
	if manifest.Source.Session.ID != "session-test-0001" || manifest.Source.Session.Version != 4 {
		t.Fatalf("manifest session = %+v", manifest.Source.Session)
	}
	if manifest.Source.ArchivedCopy != nil || manifest.Source.TornTail != nil {
		t.Fatalf("manifest copy/torn tail = %v %v", manifest.Source.ArchivedCopy, manifest.Source.TornTail)
	}
	if manifest.Stitch.Mode != "byte-identical" || manifest.Stitch.Bytes != int64(len(sourceData)) ||
		manifest.Stitch.Sha256 != shaHex(sourceData) || manifest.Stitch.EventCount != 40 ||
		manifest.Stitch.EventSequenceSha256 != expectedEventDigest(events) {
		t.Fatalf("manifest stitch record mismatch")
	}
	recordedHash, err := os.ReadFile(filepath.Join(archiveDir, "manifest.sha256"))
	if err != nil {
		t.Fatalf("read manifest.sha256: %v", err)
	}
	if strings.TrimSpace(string(recordedHash)) != sha256Hex(manifestBytes) {
		t.Fatalf("manifest.sha256 does not match manifest.json bytes")
	}
	if manifest.Tool.Name != "lin" || string(manifest.Tool.Version) != Version {
		t.Fatalf("manifest tool = %+v", manifest.Tool)
	}

	var expectedOffset, expectedSeq, totalBytes, totalEvents, totalFrames int64
	for position, entry := range manifest.Segments {
		if entry.Index != position+1 {
			t.Fatalf("entry %d index = %d", position, entry.Index)
		}
		segmentData := mustReadFile(t, archivePath(t, archiveDir, entry))
		if int64(len(segmentData)) != entry.Bytes || sha256Hex(segmentData) != entry.Sha256 {
			t.Fatalf("segment %s physical identity mismatch", entry.File)
		}
		if entry.SourceOffset != expectedOffset {
			t.Fatalf("segment %s source offset = %d, want %d", entry.File, entry.SourceOffset, expectedOffset)
		}
		expectedOffset += entry.Bytes
		if position == 0 {
			if entry.Kind != "header+events" {
				t.Fatalf("first segment kind = %q", entry.Kind)
			}
			if entry.File == "" || !strings.HasPrefix(entry.File, "segments/0001-") {
				t.Fatalf("first segment file = %q", entry.File)
			}
		} else if entry.Kind != "events" {
			t.Fatalf("segment %d kind = %q", position+1, entry.Kind)
		}
		if entry.FirstSeq == nil || entry.LastSeq == nil {
			t.Fatalf("segment %s has no seq range", entry.File)
		}
		if *entry.FirstSeq != expectedSeq || entry.EventCount != *entry.LastSeq-*entry.FirstSeq+1 {
			t.Fatalf("segment %s seq range %d..%d for %d events, expected start %d",
				entry.File, *entry.FirstSeq, *entry.LastSeq, entry.EventCount, expectedSeq)
		}
		expectedSeq = *entry.LastSeq + 1
		if entry.FrameCount == nil || *entry.FrameCount < 1 {
			t.Fatalf("segment %s has no frame count", entry.File)
		}
		totalFrames += *entry.FrameCount
		totalBytes += entry.Bytes
		totalEvents += entry.EventCount
	}
	if totalBytes != int64(len(sourceData)) || totalEvents != 40 {
		t.Fatalf("segment totals = %d bytes, %d events", totalBytes, totalEvents)
	}
	if totalFrames != 15 {
		t.Fatalf("frame total = %d, want 15", totalFrames)
	}

	verified, err := VerifyArchive(archiveDir, "")
	if err != nil {
		t.Fatalf("verify archive: %v", err)
	}
	if verified.SegmentCount != len(manifest.Segments) || verified.EventCount != 40 ||
		verified.StitchMode != "byte-identical" || verified.StitchedBytes != int64(len(sourceData)) ||
		verified.StitchedSha256 != shaHex(sourceData) ||
		verified.EventSequenceSha256 != expectedEventDigest(events) || verified.TornTail != nil {
		t.Fatalf("verification facts = %+v", verified)
	}
	if verified.OutputPath != "" {
		t.Fatalf("verify-only run wrote an output")
	}

	stitchedPath := filepath.Join(dir, "stitched.v4.jsonl.zstd")
	stitched, err := VerifyArchive(archiveDir, stitchedPath)
	if err != nil {
		t.Fatalf("stitch archive: %v", err)
	}
	if stitched.OutputPath != stitchedPath {
		t.Fatalf("stitch output = %q", stitched.OutputPath)
	}
	if !bytes.Equal(mustReadFile(t, stitchedPath), sourceData) {
		t.Fatalf("stitched journal is not byte-identical to the source")
	}

	// Verification must be independent of the original journal.
	if err := os.Remove(source); err != nil {
		t.Fatalf("remove source: %v", err)
	}
	if _, err := VerifyArchive(archiveDir, ""); err != nil {
		t.Fatalf("verify with source deleted: %v", err)
	}
}

func TestSegmentByteThreshold(t *testing.T) {
	dir := t.TempDir()
	source, sourceData, _, _ := writeCatalogJournal(t, dir, 3, 3)
	archiveDir := filepath.Join(dir, "archive")
	maxBytes := int64(len(sourceData) / 4)
	result := segmentFixture(t, source, SegmentOptions{
		OutputDir:     archiveDir,
		SegmentEvents: 1_000_000,
		SegmentBytes:  maxBytes,
	})
	if result.Segments < 3 {
		t.Fatalf("segments = %d, want at least 3", result.Segments)
	}
	manifest, _ := loadArchiveManifest(t, archiveDir)
	var totalBytes int64
	for position, entry := range manifest.Segments {
		totalBytes += entry.Bytes
		if position > 0 && entry.Bytes > maxBytes && entry.FrameCount != nil && *entry.FrameCount > 1 {
			t.Fatalf("segment %d groups %d frames into %d bytes > %d", position+1, *entry.FrameCount, entry.Bytes, maxBytes)
		}
	}
	if totalBytes != int64(len(sourceData)) {
		t.Fatalf("segment bytes total = %d, want %d", totalBytes, len(sourceData))
	}
	if _, err := VerifyArchive(archiveDir, ""); err != nil {
		t.Fatalf("verify archive: %v", err)
	}
}

func TestSegmentHeaderOnlyJournals(t *testing.T) {
	t.Run("zstd", func(t *testing.T) {
		dir := t.TempDir()
		header := testfixture.HeaderLine("session-test-header-only")
		data, err := testfixture.ZstdJournal(header, nil, 1, 1)
		if err != nil {
			t.Fatalf("build journal: %v", err)
		}
		source := testfixture.WriteFile(t, dir, "session.v4.jsonl.zstd", data)
		archiveDir := filepath.Join(dir, "archive")
		result := segmentFixture(t, source, SegmentOptions{OutputDir: archiveDir, SegmentEvents: 512, SegmentBytes: 4 << 20})
		if result.Segments != 1 || result.EventCount != 0 || result.FirstSeq != nil {
			t.Fatalf("result = %+v", result)
		}
		manifest, _ := loadArchiveManifest(t, archiveDir)
		entry := manifest.Segments[0]
		if entry.Kind != "header" || entry.File != "segments/0001-header.jsonl.zstd" || entry.EventCount != 0 || entry.FirstSeq != nil {
			t.Fatalf("header-only entry = %+v", entry)
		}
		if entry.FrameCount == nil || *entry.FrameCount != 1 {
			t.Fatalf("header-only frameCount = %v", entry.FrameCount)
		}
		out := filepath.Join(dir, "stitched.v4.jsonl.zstd")
		if _, err := VerifyArchive(archiveDir, out); err != nil {
			t.Fatalf("verify header-only archive: %v", err)
		}
		if !bytes.Equal(mustReadFile(t, out), data) {
			t.Fatalf("header-only stitch is not byte-identical")
		}
	})
	t.Run("plain", func(t *testing.T) {
		dir := t.TempDir()
		header := testfixture.HeaderLine("session-test-header-only-plain")
		data := testfixture.PlainJournal(header, nil)
		source := testfixture.WriteFile(t, dir, "session.v4.jsonl", data)
		archiveDir := filepath.Join(dir, "archive")
		result := segmentFixture(t, source, SegmentOptions{OutputDir: archiveDir, SegmentEvents: 512, SegmentBytes: 4 << 20})
		if result.Segments != 1 || result.Encoding != EncodingNone {
			t.Fatalf("result = %+v", result)
		}
		manifest, _ := loadArchiveManifest(t, archiveDir)
		entry := manifest.Segments[0]
		if entry.Kind != "header" || entry.File != "segments/0001-header.jsonl" {
			t.Fatalf("header-only plain entry = %+v", entry)
		}
		if entry.LineCount == nil || *entry.LineCount != 1 || entry.FrameCount != nil {
			t.Fatalf("header-only plain counts = %v/%v", entry.LineCount, entry.FrameCount)
		}
		out := filepath.Join(dir, "stitched.v4.jsonl")
		if _, err := VerifyArchive(archiveDir, out); err != nil {
			t.Fatalf("verify plain header-only archive: %v", err)
		}
		if !bytes.Equal(mustReadFile(t, out), data) {
			t.Fatalf("plain header-only stitch is not byte-identical")
		}
	})
}

func TestSegmentPlainRoundTrip(t *testing.T) {
	dir := t.TempDir()
	header, events := testfixture.Catalog()
	data := testfixture.PlainJournal(header, events)
	source := testfixture.WriteFile(t, dir, "session.v4.jsonl", data)
	archiveDir := filepath.Join(dir, "archive")
	result := segmentFixture(t, source, SegmentOptions{OutputDir: archiveDir, SegmentEvents: 7, SegmentBytes: 1 << 20})
	if result.Encoding != EncodingNone || result.Segments < 2 {
		t.Fatalf("result = %+v", result)
	}
	manifest, _ := loadArchiveManifest(t, archiveDir)
	if manifest.Source.Encoding != EncodingNone || manifest.Stitch.EventSequenceSha256 != expectedEventDigest(events) {
		t.Fatalf("plain manifest mismatch")
	}
	var totalLines int64
	for position, entry := range manifest.Segments {
		if entry.FrameCount != nil {
			t.Fatalf("plain segment %d has a frame count", position+1)
		}
		if entry.LineCount == nil || *entry.LineCount < 1 {
			t.Fatalf("plain segment %d has no line count", position+1)
		}
		if !strings.HasSuffix(entry.File, ".jsonl") {
			t.Fatalf("plain segment file = %q", entry.File)
		}
		totalLines += *entry.LineCount
	}
	if totalLines != 41 {
		t.Fatalf("line total = %d, want 41", totalLines)
	}
	out := filepath.Join(dir, "stitched.v4.jsonl")
	if _, err := VerifyArchive(archiveDir, out); err != nil {
		t.Fatalf("verify plain archive: %v", err)
	}
	if !bytes.Equal(mustReadFile(t, out), data) {
		t.Fatalf("plain stitch is not byte-identical")
	}
}

func TestSegmentTornTail(t *testing.T) {
	dir := t.TempDir()
	source, sourceData, _, events := writeCatalogJournal(t, dir, 3, 3)
	frames, _, err := ScanZstdFrames(sourceData)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	lastStart := frames[len(frames)-1].Start
	tornData := sourceData[:len(sourceData)-2]
	if err := os.WriteFile(source, tornData, 0o644); err != nil {
		t.Fatalf("write torn journal: %v", err)
	}

	archiveDir := filepath.Join(dir, "archive")
	_, err = Segment(source, SegmentOptions{OutputDir: archiveDir, SegmentEvents: 512, SegmentBytes: 4 << 20})
	if !IsData(err) || !strings.Contains(err.Error(), "torn final frame at byte") {
		t.Fatalf("refusal err = %v", err)
	}

	archiveDir = filepath.Join(dir, "archive-torn")
	result, err := Segment(source, SegmentOptions{
		OutputDir:     archiveDir,
		SegmentEvents: 512,
		SegmentBytes:  4 << 20,
		AllowTornTail: true,
	})
	if err != nil {
		t.Fatalf("torn-tail segment: %v", err)
	}
	if result.StitchMode != "byte-identical-prefix" || result.TornTail == nil {
		t.Fatalf("torn-tail result = %+v", result)
	}
	if result.TornTail.Offset != int64(lastStart) || result.TornTail.Bytes != int64(len(tornData)-lastStart) {
		t.Fatalf("torn tail = %+v", result.TornTail)
	}
	if result.StitchBytes != int64(lastStart) || result.StitchSha256 != shaHex(tornData[:lastStart]) {
		t.Fatalf("prefix stitch identity mismatch")
	}
	if result.EventCount != 39 {
		t.Fatalf("prefix event count = %d, want 39", result.EventCount)
	}
	manifest, _ := loadArchiveManifest(t, archiveDir)
	if manifest.Source.TornTail == nil || manifest.Source.TornTail.Offset != int64(lastStart) ||
		manifest.Source.Bytes != int64(len(tornData)) || manifest.Source.CompleteBytes != int64(lastStart) ||
		manifest.Stitch.Mode != "byte-identical-prefix" {
		t.Fatalf("manifest torn-tail record mismatch: %+v / %+v", manifest.Source.TornTail, manifest.Stitch)
	}
	out := filepath.Join(dir, "stitched-prefix.v4.jsonl.zstd")
	if _, err := VerifyArchive(archiveDir, out); err != nil {
		t.Fatalf("verify torn-tail archive: %v", err)
	}
	if !bytes.Equal(mustReadFile(t, out), tornData[:lastStart]) {
		t.Fatalf("prefix stitch bytes mismatch")
	}
	if expected := expectedEventDigest(events[:39]); manifest.Stitch.EventSequenceSha256 != expected {
		t.Fatalf("prefix event digest mismatch")
	}
}

func TestSegmentLiveCopyRefusal(t *testing.T) {
	liveRoot := filepath.Join(t.TempDir(), ".dsh", "sessions", "--proj--", "session-abc")
	source, sourceData, _, _ := writeCatalogJournal(t, liveRoot, 3, 3)
	if !IsLiveJournalPath(source) {
		t.Fatalf("fixture is not recognized as a live path: %s", source)
	}
	archiveDir := filepath.Join(t.TempDir(), "archive")
	_, err := Segment(source, SegmentOptions{OutputDir: archiveDir, SegmentEvents: 512, SegmentBytes: 4 << 20})
	if !IsRefusal(err) || !strings.Contains(err.Error(), "--allow-copy") {
		t.Fatalf("live input refusal err = %v", err)
	}
	_, err = Segment(source, SegmentOptions{
		OutputDir:     filepath.Join(t.TempDir(), ".dsh", "sessions", "archive"),
		SegmentEvents: 512,
		SegmentBytes:  4 << 20,
		AllowLiveCopy: true,
	})
	if !IsRefusal(err) || !strings.Contains(err.Error(), "refusing to write an archive") {
		t.Fatalf("live output refusal err = %v", err)
	}
	result, err := Segment(source, SegmentOptions{
		OutputDir:     archiveDir,
		SegmentEvents: 512,
		SegmentBytes:  4 << 20,
		AllowLiveCopy: true,
	})
	if err != nil {
		t.Fatalf("live copy segment: %v", err)
	}
	if result.ArchivedCopy != "source/session.v4.jsonl.zstd" {
		t.Fatalf("archived copy = %q", result.ArchivedCopy)
	}
	copied := mustReadFile(t, filepath.Join(archiveDir, "source", "session.v4.jsonl.zstd"))
	if !bytes.Equal(copied, sourceData) || result.ArchivedCopySha256 != shaHex(sourceData) {
		t.Fatalf("archived copy identity mismatch")
	}
	if !bytes.Equal(mustReadFile(t, source), sourceData) {
		t.Fatalf("live copy path modified the source")
	}
	manifest, _ := loadArchiveManifest(t, archiveDir)
	if manifest.Source.ArchivedCopy == nil || *manifest.Source.ArchivedCopy != "source/session.v4.jsonl.zstd" {
		t.Fatalf("manifest archivedCopy = %v", manifest.Source.ArchivedCopy)
	}
	if manifest.Source.Path != source {
		t.Fatalf("manifest source path = %q, want %q", manifest.Source.Path, source)
	}
	if _, err := VerifyArchive(archiveDir, ""); err != nil {
		t.Fatalf("verify live-copy archive: %v", err)
	}
}

func TestSegmentOutputDirectoryRules(t *testing.T) {
	dir := t.TempDir()
	source, _, _, _ := writeCatalogJournal(t, dir, 3, 3)
	nonEmpty := filepath.Join(dir, "non-empty")
	if err := os.MkdirAll(nonEmpty, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	testfixture.WriteFile(t, nonEmpty, "existing.txt", []byte("x"))
	if _, err := Segment(source, SegmentOptions{OutputDir: nonEmpty, SegmentEvents: 512, SegmentBytes: 4 << 20}); !IsUsage(err) {
		t.Fatalf("non-empty output dir err = %v, want usage", err)
	}
	existingFile := testfixture.WriteFile(t, dir, "already-a-file", []byte("x"))
	if _, err := Segment(source, SegmentOptions{OutputDir: existingFile, SegmentEvents: 512, SegmentBytes: 4 << 20}); !IsUsage(err) {
		t.Fatalf("file output dir err = %v, want usage", err)
	}
	emptyDir := filepath.Join(dir, "empty")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := Segment(source, SegmentOptions{OutputDir: emptyDir, SegmentEvents: 512, SegmentBytes: 4 << 20}); err != nil {
		t.Fatalf("empty output dir should be accepted: %v", err)
	}
	if _, err := Segment(source, SegmentOptions{OutputDir: emptyDir, SegmentEvents: 512, SegmentBytes: 4 << 20}); !IsUsage(err) {
		t.Fatalf("now non-empty output dir err = %v, want usage", err)
	}
}

func TestSegmentRejectsNonV4AndCorrupt(t *testing.T) {
	dir := t.TempDir()
	v3Header := testfixture.RawRecord(func() map[string]any {
		fields := testfixture.HeaderFields("session-test-v3")
		fields["version"] = 3
		return fields
	}())
	v3Source := testfixture.WriteZstdJournal(t, dir, "v3-session.v4.jsonl.zstd", v3Header, nil, 1, 1)
	_, err := Segment(v3Source, SegmentOptions{OutputDir: filepath.Join(dir, "v3-archive"), SegmentEvents: 512, SegmentBytes: 4 << 20})
	if !IsData(err) || !strings.Contains(err.Error(), "unsupported session format version 3") {
		t.Fatalf("v3 err = %v", err)
	}
	corruptSource := testfixture.WriteFile(t, dir, "corrupt.v4.jsonl.zstd", []byte("this is not a journal at all"))
	_, err = Segment(corruptSource, SegmentOptions{OutputDir: filepath.Join(dir, "corrupt-archive"), SegmentEvents: 512, SegmentBytes: 4 << 20})
	if !IsData(err) {
		t.Fatalf("corrupt err = %v, want data error", err)
	}
}

func TestVerifyArchiveCorruption(t *testing.T) {
	buildArchive := func(t *testing.T) (string, string) {
		t.Helper()
		dir := t.TempDir()
		source, _, _, _ := writeCatalogJournal(t, dir, 3, 3)
		archiveDir := filepath.Join(dir, "archive")
		segmentFixture(t, source, SegmentOptions{OutputDir: archiveDir, SegmentEvents: 5, SegmentBytes: 1 << 20})
		return dir, archiveDir
	}

	t.Run("flipped segment byte", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		manifest, _ := loadArchiveManifest(t, archiveDir)
		target := archivePath(t, archiveDir, manifest.Segments[len(manifest.Segments)-1])
		data := mustReadFile(t, target)
		data[len(data)/2] ^= 0xFF
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatalf("corrupt segment: %v", err)
		}
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) || !strings.Contains(err.Error(), "sha256 mismatch") {
			t.Fatalf("err = %v, want segment sha256 mismatch", err)
		}
	})
	t.Run("broken manifest sha256", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		if err := os.WriteFile(filepath.Join(archiveDir, "manifest.sha256"), []byte("deadbeef\n"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) || !strings.Contains(err.Error(), "manifest integrity check failed") {
			t.Fatalf("err = %v, want manifest integrity failure", err)
		}
	})
	t.Run("missing manifest sha256", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		if err := os.Remove(filepath.Join(archiveDir, "manifest.sha256")); err != nil {
			t.Fatalf("remove: %v", err)
		}
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) || !strings.Contains(err.Error(), "manifest.sha256") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("missing manifest", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		if err := os.Remove(filepath.Join(archiveDir, "manifest.json")); err != nil {
			t.Fatalf("remove: %v", err)
		}
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) || !strings.Contains(err.Error(), "manifest.json") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("missing segment", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		manifest, _ := loadArchiveManifest(t, archiveDir)
		if err := os.Remove(archivePath(t, archiveDir, manifest.Segments[0])); err != nil {
			t.Fatalf("remove: %v", err)
		}
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) || !strings.Contains(err.Error(), "missing segment") {
			t.Fatalf("err = %v, want missing segment", err)
		}
	})
	t.Run("unknown format", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		rewriteManifest(t, archiveDir, func(manifest *Manifest) { manifest.Format = "other" })
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) || !strings.Contains(err.Error(), "not a dsh-journal-segments archive") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("unknown stitch mode", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		rewriteManifest(t, archiveDir, func(manifest *Manifest) { manifest.Stitch.Mode = "guess" })
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) || !strings.Contains(err.Error(), "unknown stitch mode") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("tampered physical sha", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		rewriteManifest(t, archiveDir, func(manifest *Manifest) {
			manifest.Segments[0].Sha256 = manifest.Segments[1].Sha256
		})
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) || !strings.Contains(err.Error(), "sha256 mismatch") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("tampered logical digest", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		rewriteManifest(t, archiveDir, func(manifest *Manifest) {
			manifest.Stitch.EventSequenceSha256 = strings.Repeat("0", 64)
		})
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) || !strings.Contains(err.Error(), "event sequence digest differs") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("tampered seq range", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		rewriteManifest(t, archiveDir, func(manifest *Manifest) {
			manifest.Segments[1].FirstSeq = int64ptr(999)
			manifest.Segments[1].LastSeq = int64ptr(1001)
		})
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) {
			t.Fatalf("err = %v, want data error", err)
		}
	})
	t.Run("tampered event count", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		rewriteManifest(t, archiveDir, func(manifest *Manifest) {
			manifest.Stitch.EventCount = 999
		})
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) {
			t.Fatalf("err = %v, want data error", err)
		}
	})
	t.Run("torn tail inconsistency", func(t *testing.T) {
		_, archiveDir := buildArchive(t)
		rewriteManifest(t, archiveDir, func(manifest *Manifest) {
			manifest.Source.TornTail = &TornTail{Offset: 0, Bytes: 1}
		})
		if _, err := VerifyArchive(archiveDir, ""); !IsData(err) {
			t.Fatalf("err = %v, want data error", err)
		}
	})
	t.Run("not an archive directory", func(t *testing.T) {
		if _, err := VerifyArchive(t.TempDir(), ""); !IsData(err) || !strings.Contains(err.Error(), "manifest.json") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestVerifyArchiveDoesNotModifyArchive(t *testing.T) {
	dir := t.TempDir()
	source, _, _, _ := writeCatalogJournal(t, dir, 3, 3)
	archiveDir := filepath.Join(dir, "archive")
	segmentFixture(t, source, SegmentOptions{OutputDir: archiveDir, SegmentEvents: 5, SegmentBytes: 1 << 20})
	before := directoryHashes(t, archiveDir)
	if _, err := VerifyArchive(archiveDir, ""); err != nil {
		t.Fatalf("verify: %v", err)
	}
	after := directoryHashes(t, archiveDir)
	if len(before) != len(after) {
		t.Fatalf("archive file count changed: %d -> %d", len(before), len(after))
	}
	for path, hash := range before {
		if after[path] != hash {
			t.Fatalf("archive file %s changed during verification", path)
		}
	}
}

func TestVerifyArchiveAcceptsPowerShellToolVersion(t *testing.T) {
	dir := t.TempDir()
	source, _, _, _ := writeCatalogJournal(t, dir, 3, 3)
	archiveDir := filepath.Join(dir, "archive")
	segmentFixture(t, source, SegmentOptions{OutputDir: archiveDir, SegmentEvents: 5, SegmentBytes: 1 << 20})

	// The PowerShell archiver records tool.version as the number 1, not a string.
	manifestPath := filepath.Join(archiveDir, "manifest.json")
	raw := mustReadFile(t, manifestPath)
	replaced := bytes.Replace(raw, []byte(`"version": "`+Version+`"`), []byte(`"version": 1`), 1)
	if bytes.Equal(replaced, raw) {
		t.Fatalf("could not find the tool version to rewrite")
	}
	if err := os.WriteFile(manifestPath, replaced, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(archiveDir, "manifest.sha256"), []byte(sha256Hex(replaced)+"\n"), 0o644); err != nil {
		t.Fatalf("write manifest.sha256: %v", err)
	}
	verified, err := VerifyArchive(archiveDir, "")
	if err != nil {
		t.Fatalf("verify PowerShell-style tool version: %v", err)
	}
	if string(verified.Manifest.Tool.Version) != "1" {
		t.Fatalf("tool version = %q, want 1", verified.Manifest.Tool.Version)
	}
}

func TestStitchRefusals(t *testing.T) {
	dir := t.TempDir()
	source, _, _, _ := writeCatalogJournal(t, dir, 3, 3)
	archiveDir := filepath.Join(dir, "archive")
	segmentFixture(t, source, SegmentOptions{OutputDir: archiveDir, SegmentEvents: 512, SegmentBytes: 4 << 20})
	existing := testfixture.WriteFile(t, dir, "existing.v4.jsonl.zstd", []byte("keep"))
	if _, err := VerifyArchive(archiveDir, existing); !IsUsage(err) || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("existing output err = %v", err)
	}
	if got := mustReadFile(t, existing); string(got) != "keep" {
		t.Fatalf("existing output file was modified")
	}
	liveOut := filepath.Join(t.TempDir(), ".dsh", "sessions", "proj", "session.v4.jsonl.zstd")
	if _, err := VerifyArchive(archiveDir, liveOut); !IsRefusal(err) {
		t.Fatalf("live output err = %v, want refusal", err)
	}
}

func TestVerifyArchiveMissingDirectory(t *testing.T) {
	if _, err := VerifyArchive(filepath.Join(t.TempDir(), "absent"), ""); !IsUsage(err) {
		t.Fatalf("err = %v, want usage error", err)
	}
}

func directoryHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	hashes := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		hashes[path] = shaHex(mustReadFile(t, path))
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return hashes
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}
