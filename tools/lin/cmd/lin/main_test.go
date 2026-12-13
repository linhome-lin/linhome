package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/testfixture"
)

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func shaHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestVersionAndUsage(t *testing.T) {
	code, stdout, _ := runCLI(t, "version")
	if code != 0 || !strings.Contains(stdout, "lin "+journal.Version) {
		t.Fatalf("version: code=%d stdout=%q", code, stdout)
	}
	code, _, stderr := runCLI(t)
	if code != exitUsage || !strings.Contains(stderr, "usage:") {
		t.Fatalf("no args: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, "journal")
	if code != exitUsage || !strings.Contains(stderr, "lin journal") {
		t.Fatalf("journal no args: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, "journal", "bogus")
	if code != exitUsage {
		t.Fatalf("unknown journal command: code=%d stderr=%q", code, stderr)
	}
	code, stdout, _ = runCLI(t, "journal", "inspect", "--help")
	if code != 0 || !strings.Contains(stdout, "lin journal inspect") {
		t.Fatalf("inspect help: code=%d stdout=%q", code, stdout)
	}
	code, _, _ = runCLI(t, "journal", "inspect")
	if code != exitUsage {
		t.Fatalf("inspect without path: code=%d", code)
	}
	code, _, _ = runCLI(t, "journal", "inspect", "a", "b")
	if code != exitUsage {
		t.Fatalf("inspect with two paths: code=%d", code)
	}
	code, _, _ = runCLI(t, "journal", "segment", "nope")
	if code != exitUsage {
		t.Fatalf("segment without --out: code=%d", code)
	}
	code, _, _ = runCLI(t, "journal", "inspect", "--bogus", "x")
	if code != exitUsage {
		t.Fatalf("unknown flag: code=%d", code)
	}
}

func TestInspectCLI(t *testing.T) {
	dir := t.TempDir()
	header, events := testfixture.Catalog()
	source := testfixture.WriteZstdJournal(t, dir, "session.v4.jsonl.zstd", header, events, 3, 3)

	code, stdout, stderr := runCLI(t, "journal", "inspect", source)
	if code != 0 {
		t.Fatalf("inspect: code=%d stderr=%q", code, stderr)
	}
	for _, marker := range []string{"encoding:", "sha256:", "frame-count:", "header:", "events:", "seq-range:", "first-event-time:", "last-event-time:", "event-sequence-sha256:"} {
		if !strings.Contains(stdout, marker) {
			t.Fatalf("inspect output is missing %q:\n%s", marker, stdout)
		}
	}
	if !strings.Contains(stdout, "frame-count:             15") {
		t.Fatalf("inspect frame count is missing:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "journal", "inspect", "--json", source)
	if code != 0 {
		t.Fatalf("inspect --json: code=%d stderr=%q", code, stderr)
	}
	var decoded journal.Journal
	if err := json.Unmarshal([]byte(stdout), &decoded); err != nil {
		t.Fatalf("parse inspect json: %v", err)
	}
	if decoded.Header == nil || decoded.Header.ID != "session-test-0001" || decoded.EventCount != 40 {
		t.Fatalf("inspect json facts = %+v", decoded.Header)
	}
	if decoded.FrameCount != 15 || decoded.Sha256 == "" || decoded.EventSequenceSha256 == "" {
		t.Fatalf("inspect json digests = %+v", decoded)
	}

	code, _, stderr = runCLI(t, "journal", "inspect", filepath.Join(dir, "absent.v4.jsonl.zstd"))
	if code != exitUsage || !strings.Contains(stderr, "does not exist") {
		t.Fatalf("inspect missing file: code=%d stderr=%q", code, stderr)
	}
}

func TestVerifyCLI(t *testing.T) {
	dir := t.TempDir()
	header, events := testfixture.Catalog()
	source := testfixture.WriteZstdJournal(t, dir, "session.v4.jsonl.zstd", header, events, 3, 3)

	code, stdout, stderr := runCLI(t, "journal", "verify", source)
	if code != 0 || !strings.Contains(stdout, "RESULT:") || !strings.Contains(stdout, "VERIFIED") {
		t.Fatalf("verify: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "seq-contiguity:") {
		t.Fatalf("verify output is missing seq-contiguity:\n%s", stdout)
	}

	// Seq hole: replace the second event row with seq 2.
	holeRows := append([]string(nil), events...)
	holeRows[1] = testfixture.EventLine(2, "assistant/message", testfixture.BaseCreatedAt+2, `{}`)
	holeSource := testfixture.WriteZstdJournal(t, dir, "hole.v4.jsonl.zstd", header, holeRows, 3, 3)
	code, _, stderr = runCLI(t, "journal", "verify", holeSource)
	if code != exitVerification || !strings.Contains(stderr, "seq 2, expected 1") {
		t.Fatalf("verify seq hole: code=%d stderr=%q", code, stderr)
	}

	// Corrupt container.
	corruptSource := testfixture.WriteFile(t, dir, "corrupt.v4.jsonl.zstd", []byte("not a journal"))
	code, _, stderr = runCLI(t, "journal", "verify", corruptSource)
	if code != exitVerification {
		t.Fatalf("verify corrupt: code=%d stderr=%q", code, stderr)
	}

	// Torn tail: reported by default, refused with --require-complete.
	data := mustRead(t, source)
	tornSource := testfixture.WriteFile(t, dir, "torn.v4.jsonl.zstd", data[:len(data)-2])
	code, stdout, stderr = runCLI(t, "journal", "verify", tornSource)
	if code != 0 || !strings.Contains(stdout, "VERIFIED WITH TORN TAIL") {
		t.Fatalf("verify torn tail: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, _, stderr = runCLI(t, "journal", "verify", "--require-complete", tornSource)
	if code != exitVerification || !strings.Contains(stderr, "torn final frame") {
		t.Fatalf("verify --require-complete: code=%d stderr=%q", code, stderr)
	}

	if code, _, _ := runCLI(t, "journal", "verify", filepath.Join(dir, "absent")); code != exitUsage {
		t.Fatalf("verify missing path: code=%d", code)
	}
}

func TestSegmentStitchCLI(t *testing.T) {
	dir := t.TempDir()
	header, events := testfixture.Catalog()
	source := testfixture.WriteZstdJournal(t, dir, "session.v4.jsonl.zstd", header, events, 3, 3)
	sourceData := mustRead(t, source)
	archiveDir := filepath.Join(dir, "archive")

	code, stdout, stderr := runCLI(t, "journal", "segment", source, "--out", archiveDir, "--segment-events", "5")
	if code != 0 || !strings.Contains(stdout, "RESULT:") || !strings.Contains(stdout, "ARCHIVED") {
		t.Fatalf("segment: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "source-unchanged:") {
		t.Fatalf("segment output is missing source-unchanged:\n%s", stdout)
	}

	code, stdout, stderr = runCLI(t, "journal", "verify", archiveDir)
	if code != 0 || !strings.Contains(stdout, "VERIFIED") {
		t.Fatalf("verify archive: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	stitchedPath := filepath.Join(dir, "stitched.v4.jsonl.zstd")
	code, stdout, stderr = runCLI(t, "journal", "stitch", archiveDir, "--out", stitchedPath)
	if code != 0 || !strings.Contains(stdout, "STITCHED") {
		t.Fatalf("stitch: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !bytes.Equal(mustRead(t, stitchedPath), sourceData) {
		t.Fatalf("stitched output is not byte-identical")
	}
	if code, _, stderr := runCLI(t, "journal", "stitch", archiveDir, "--out", stitchedPath); code != exitUsage || !strings.Contains(stderr, "already exists") {
		t.Fatalf("stitch existing output: code=%d stderr=%q", code, stderr)
	}
	if !bytes.Equal(mustRead(t, source), sourceData) {
		t.Fatalf("CLI segment/stitch modified the source")
	}
}

func TestSegmentSafetyRefusalsCLI(t *testing.T) {
	dir := t.TempDir()
	header, events := testfixture.Catalog()
	liveSource := testfixture.WriteZstdJournal(t, filepath.Join(dir, ".dsh", "sessions", "--proj--", "session-x"), "session.v4.jsonl.zstd", header, events, 3, 3)
	archiveDir := filepath.Join(dir, "archive")
	if code, _, stderr := runCLI(t, "journal", "segment", liveSource, "--out", archiveDir); code != exitRefusal || !strings.Contains(stderr, "--allow-copy") {
		t.Fatalf("live input refusal: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runCLI(t, "journal", "segment", liveSource, "--out", archiveDir, "--allow-copy"); code != 0 {
		t.Fatalf("live copy segment: code=%d stderr=%q", code, stderr)
	}
	code, stdout, _ := runCLI(t, "journal", "verify", archiveDir)
	if code != 0 || !strings.Contains(stdout, "VERIFIED") {
		t.Fatalf("verify live-copy archive: code=%d stdout=%q", code, stdout)
	}
	liveOutput := filepath.Join(dir, ".dsh", "sessions", "out")
	if code, _, stderr := runCLI(t, "journal", "segment", mustRealPath(t, liveSource), "--out", liveOutput, "--allow-copy"); code != exitRefusal {
		t.Fatalf("live output refusal: code=%d stderr=%q", code, stderr)
	}
}

func TestSegmentArgumentErrorsCLI(t *testing.T) {
	dir := t.TempDir()
	header, events := testfixture.Catalog()
	source := testfixture.WriteZstdJournal(t, dir, "session.v4.jsonl.zstd", header, events, 3, 3)
	cases := [][]string{
		{"journal", "segment", source, "--out", filepath.Join(dir, "a"), "--segment-events", "0"},
		{"journal", "segment", source, "--out", filepath.Join(dir, "b"), "--segment-bytes", "-1"},
		{"journal", "segment", source, "--out", filepath.Join(dir, "c"), "--segment-events", "abc"},
		{"journal", "segment", source, "--out", filepath.Join(dir, "d"), "--unknown"},
	}
	for _, args := range cases {
		if code, _, _ := runCLI(t, args...); code != exitUsage {
			t.Fatalf("%v: code=%d, want %d", args, code, exitUsage)
		}
	}
}

// --- live journals, read-only copies -------------------------------------------------

func realJournalRoot(t *testing.T) string {
	t.Helper()
	root := os.Getenv("LINHOME_LIVE_SESSIONS")
	if root == "" {
		root = filepath.Join("C:", "Linhome", "home", "sessions")
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		t.Skipf("live sessions root is not available (%s): %v", root, err)
	}
	return root
}

func findRealJournals(t *testing.T) []string {
	t.Helper()
	root := realJournalRoot(t)
	var paths []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if strings.HasSuffix(entry.Name(), "session.v4.jsonl.zstd") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk live sessions root: %v", err)
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		t.Skipf("no live journals under %s", root)
	}
	return paths
}

// decodeConcatenated decodes the whole concatenated Zstandard container with a
// streaming decoder. It is deliberately independent of the package's frame
// scanner, so the logical digest comparison is a real cross-check.
func decodeConcatenated(t *testing.T, data []byte) []byte {
	t.Helper()
	decoder, err := zstd.NewReader(bytes.NewReader(data), zstd.WithDecoderConcurrency(1))
	if err != nil {
		t.Fatalf("independent zstd decoder: %v", err)
	}
	defer decoder.Close()
	plaintext, err := io.ReadAll(decoder)
	if err != nil {
		t.Fatalf("independent zstd stream decode: %v", err)
	}
	return plaintext
}

// independentLogicalFacts recomputes the header digest, event-sequence digest,
// event count and seq contiguity straight from the decoded JSONL stream.
func independentLogicalFacts(t *testing.T, complete []byte, inspected *journal.Journal) {
	t.Helper()
	plaintext := decodeConcatenated(t, complete)
	lines := bytes.Split(plaintext, []byte{'\n'})
	if len(lines) == 0 || len(lines[len(lines)-1]) != 0 {
		t.Fatalf("independent decode is not newline-terminated")
	}
	lines = lines[:len(lines)-1]
	if len(lines) == 0 {
		t.Fatalf("independent decode has no header line")
	}
	headerLine, rows := lines[0], lines[1:]
	hasher := sha256.New()
	for _, row := range rows {
		hasher.Write(row)
		hasher.Write([]byte{'\n'})
	}
	if got := hex.EncodeToString(hasher.Sum(nil)); got != inspected.EventSequenceSha256 {
		t.Fatalf("independent event digest = %s, inspect says %s", got, inspected.EventSequenceSha256)
	}
	if got := shaHex(headerLine); got != inspected.HeaderLineSha256 {
		t.Fatalf("independent header line sha256 = %s, inspect says %s", got, inspected.HeaderLineSha256)
	}
	if int64(len(rows)) != inspected.EventCount {
		t.Fatalf("independent event count = %d, inspect says %d", len(rows), inspected.EventCount)
	}
	for index, row := range rows {
		var envelope struct {
			Type string  `json:"type"`
			Seq  int64   `json:"seq"`
			Time float64 `json:"time"`
		}
		if err := json.Unmarshal(row, &envelope); err != nil {
			t.Fatalf("independent row %d is not JSON: %v", index, err)
		}
		if envelope.Type == "" {
			t.Fatalf("independent row %d has no type", index)
		}
		if envelope.Seq != int64(index) {
			t.Fatalf("independent row %d has seq %d", index, envelope.Seq)
		}
		if envelope.Time <= 0 {
			t.Fatalf("independent row %d has time %v", index, envelope.Time)
		}
	}
}

func makeCopy(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create copy dir: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write copy: %v", err)
	}
	return path
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func mustRealPath(t *testing.T, path string) string {
	t.Helper()
	absolute, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("abs %s: %v", path, err)
	}
	return absolute
}

func TestRealJournalCopiesReadOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live-journal copies in short mode")
	}
	journals := findRealJournals(t)
	t.Logf("live journals found: %d", len(journals))
	for index, livePath := range journals {
		livePath := livePath
		sessionID := filepath.Base(filepath.Dir(livePath))
		t.Run(fmt.Sprintf("%02d-%s", index+1, sessionID), func(t *testing.T) {
			dir := t.TempDir()
			liveData := mustRead(t, livePath) // a read-only snapshot; the live file is never opened for writing
			copyPath := makeCopy(t, dir, "session.v4.jsonl.zstd", liveData)

			code, stdout, stderr := runCLI(t, "journal", "inspect", "--json", copyPath)
			if code != 0 {
				t.Fatalf("inspect copy: code=%d stderr=%q", code, stderr)
			}
			var inspected journal.Journal
			if err := json.Unmarshal([]byte(stdout), &inspected); err != nil {
				t.Fatalf("parse inspect json: %v", err)
			}
			if inspected.Encoding != journal.EncodingZstd {
				t.Fatalf("encoding = %q", inspected.Encoding)
			}
			if inspected.Bytes != int64(len(liveData)) || inspected.Sha256 != shaHex(liveData) {
				t.Fatalf("copy identity = %d bytes / %s", inspected.Bytes, inspected.Sha256)
			}
			if inspected.Header == nil || inspected.Header.Type != "session" || inspected.Header.Version != journal.SessionFormatVersion || inspected.Header.ID == "" {
				t.Fatalf("header = %+v", inspected.Header)
			}
			if inspected.EventCount == 0 || inspected.FirstSeq == nil || *inspected.FirstSeq != 0 {
				t.Fatalf("event extents = %d %v", inspected.EventCount, inspected.FirstSeq)
			}
			if inspected.LastSeq == nil || inspected.EventCount != *inspected.LastSeq+1 {
				t.Fatalf("event count %d and lastSeq %v disagree", inspected.EventCount, inspected.LastSeq)
			}
			if inspected.FrameCount < 1 {
				t.Fatalf("frameCount = %d", inspected.FrameCount)
			}
			completeEnd := int64(len(liveData))
			if inspected.TornStart != nil {
				completeEnd = *inspected.TornStart
				if completeEnd != inspected.CompleteBytes {
					t.Fatalf("torn start %d != complete bytes %d", completeEnd, inspected.CompleteBytes)
				}
			}
			independentLogicalFacts(t, liveData[:completeEnd], &inspected)

			code, verifyOut, verifyErr := runCLI(t, "journal", "verify", copyPath)
			if code != 0 || !strings.Contains(verifyOut, "VERIFIED") {
				t.Fatalf("verify copy: code=%d stdout=%q stderr=%q", code, verifyOut, verifyErr)
			}
			if inspected.TornStart != nil {
				if code, _, _ := runCLI(t, "journal", "verify", "--require-complete", copyPath); code != exitVerification {
					t.Fatalf("--require-complete on a torn copy: code=%d", code)
				}
			}

			archiveDir := filepath.Join(dir, "archive")
			segmentArgs := []string{"journal", "segment", copyPath, "--out", archiveDir, "--segment-events", "512", "--segment-bytes", "4194304"}
			if inspected.TornStart != nil {
				segmentArgs = append(segmentArgs, "--allow-torn-tail")
			}
			code, segmentOut, segmentErr := runCLI(t, segmentArgs...)
			if code != 0 || !strings.Contains(segmentOut, "ARCHIVED") {
				t.Fatalf("segment copy: code=%d stdout=%q stderr=%q", code, segmentOut, segmentErr)
			}
			code, archiveOut, archiveErr := runCLI(t, "journal", "verify", archiveDir)
			if code != 0 || !strings.Contains(archiveOut, "VERIFIED") {
				t.Fatalf("verify archive: code=%d stdout=%q stderr=%q", code, archiveOut, archiveErr)
			}
			manifestBytes := mustRead(t, filepath.Join(archiveDir, "manifest.json"))
			var manifest journal.Manifest
			if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
				t.Fatalf("parse manifest: %v", err)
			}
			if manifest.Stitch.EventCount != inspected.EventCount ||
				manifest.Stitch.EventSequenceSha256 != inspected.EventSequenceSha256 ||
				manifest.Source.CompleteBytes != inspected.CompleteBytes ||
				manifest.Source.CompleteSha256 != inspected.CompleteSha256 {
				t.Fatalf("manifest does not match inspect facts")
			}
			var frameTotal int64
			for _, entry := range manifest.Segments {
				if entry.FrameCount == nil {
					t.Fatalf("segment %d has no frame count", entry.Index)
				}
				frameTotal += *entry.FrameCount
			}
			if frameTotal != inspected.FrameCount {
				t.Fatalf("manifest frame total = %d, inspect frameCount = %d", frameTotal, inspected.FrameCount)
			}

			stitchedPath := filepath.Join(dir, "stitched.v4.jsonl.zstd")
			code, stitchOut, stitchErr := runCLI(t, "journal", "stitch", archiveDir, "--out", stitchedPath)
			if code != 0 || !strings.Contains(stitchOut, "STITCHED") {
				t.Fatalf("stitch archive: code=%d stdout=%q stderr=%q", code, stitchOut, stitchErr)
			}
			expected := liveData[:inspected.CompleteBytes]
			stitchedData := mustRead(t, stitchedPath)
			if !bytes.Equal(stitchedData, expected) {
				t.Fatalf("stitched copy is not byte-identical to the complete prefix")
			}
			if shaHex(stitchedData) != inspected.CompleteSha256 {
				t.Fatalf("stitched sha256 does not match complete prefix")
			}
			if inspected.TornStart == nil && !bytes.Equal(stitchedData, liveData) {
				t.Fatalf("stitched copy is not byte-identical to the source journal")
			}
			if !bytes.Equal(mustRead(t, copyPath), liveData) {
				t.Fatalf("the read-only copy changed during journal operations")
			}
			t.Logf("%s: bytes=%d frames=%d events=%d seq=%d..%d segments=%d tornTail=%v stitchMode=%s restoredBytes=%d fullJournalSha256=%s",
				sessionID, inspected.Bytes, inspected.FrameCount, inspected.EventCount, *inspected.FirstSeq, *inspected.LastSeq,
				len(manifest.Segments), inspected.TornStart != nil, manifest.Stitch.Mode, len(stitchedData), inspected.Sha256)
		})
	}
}
