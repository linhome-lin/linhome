package journal

import (
	"bytes"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/testfixture"
)

func buildFrameJournal(t *testing.T) ([]byte, [][]byte) {
	t.Helper()
	header, events := testfixture.Catalog()
	data, err := testfixture.ZstdJournal(header, events, 3, 3)
	if err != nil {
		t.Fatalf("build journal: %v", err)
	}
	plaintexts := make([][]byte, 0, 16)
	plaintexts = append(plaintexts, []byte(header+"\n"))
	for start := 0; start < len(events); start += 3 {
		end := start + 3
		if end > len(events) {
			end = len(events)
		}
		plaintexts = append(plaintexts, []byte(strings.Join(events[start:end], "\n")+"\n"))
	}
	return data, plaintexts
}

func TestScanZstdFrames(t *testing.T) {
	data, plaintexts := buildFrameJournal(t)
	frames, tornStart, err := ScanZstdFrames(data)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if tornStart != -1 {
		t.Fatalf("tornStart = %d, want -1", tornStart)
	}
	if len(frames) != len(plaintexts) {
		t.Fatalf("frames = %d, want %d", len(frames), len(plaintexts))
	}
	previousEnd := 0
	for index, frame := range frames {
		if frame.Start != previousEnd {
			t.Fatalf("frame %d starts at %d, want %d", index, frame.Start, previousEnd)
		}
		plaintext, err := DecodeFrame(data, frame)
		if err != nil {
			t.Fatalf("decode frame %d: %v", index, err)
		}
		if !bytes.Equal(plaintext, plaintexts[index]) {
			t.Fatalf("frame %d plaintext mismatch", index)
		}
		previousEnd = frame.End
	}
	if previousEnd != len(data) {
		t.Fatalf("last frame ends at %d, want %d", previousEnd, len(data))
	}
}

func TestScanZstdFramesTornTail(t *testing.T) {
	data, _ := buildFrameJournal(t)
	frames, _, err := ScanZstdFrames(data)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	last := frames[len(frames)-1]
	lastSize := last.End - last.Start
	for cut := 1; cut < lastSize; cut++ {
		truncated := data[:len(data)-cut]
		partialFrames, tornStart, err := ScanZstdFrames(truncated)
		if err != nil {
			t.Fatalf("scan cut %d: %v", cut, err)
		}
		if tornStart != last.Start {
			t.Fatalf("cut %d: tornStart = %d, want %d", cut, tornStart, last.Start)
		}
		if len(partialFrames) != len(frames)-1 {
			t.Fatalf("cut %d: complete frames = %d, want %d", cut, len(partialFrames), len(frames)-1)
		}
	}
	complete := data[:last.Start]
	completeFrames, tornStart, err := ScanZstdFrames(complete)
	if err != nil {
		t.Fatalf("scan complete prefix: %v", err)
	}
	if tornStart != -1 {
		t.Fatalf("complete prefix tornStart = %d, want -1", tornStart)
	}
	if len(completeFrames) != len(frames)-1 {
		t.Fatalf("complete prefix frames = %d, want %d", len(completeFrames), len(frames)-1)
	}
}

func TestScanZstdFramesCorruption(t *testing.T) {
	data, _ := buildFrameJournal(t)
	frames, _, err := ScanZstdFrames(data)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	t.Run("invalid frame magic", func(t *testing.T) {
		corrupt := append([]byte(nil), data...)
		corrupt[0] ^= 0xFF
		if _, _, err := ScanZstdFrames(corrupt); err == nil || !strings.Contains(err.Error(), "invalid frame magic at byte 0") {
			t.Fatalf("err = %v, want invalid frame magic", err)
		}
	})
	t.Run("reserved frame header bit", func(t *testing.T) {
		corrupt := []byte{0x28, 0xB5, 0x2F, 0xFD, 0x08}
		if _, _, err := ScanZstdFrames(corrupt); err == nil || !strings.Contains(err.Error(), "reserved frame-header bit at byte 4") {
			t.Fatalf("err = %v, want reserved frame-header bit", err)
		}
	})
	t.Run("reserved block type", func(t *testing.T) {
		corrupt := []byte{0x28, 0xB5, 0x2F, 0xFD, 0x00, 0x00, 0x06, 0x00, 0x00}
		if _, _, err := ScanZstdFrames(corrupt); err == nil || !strings.Contains(err.Error(), "reserved block type at byte 6") {
			t.Fatalf("err = %v, want reserved block type", err)
		}
	})
	t.Run("junk after last frame", func(t *testing.T) {
		corrupt := append(append([]byte(nil), data...), 0xDE, 0xAD, 0xBE, 0xEF)
		if _, _, err := ScanZstdFrames(corrupt); err == nil || !strings.Contains(err.Error(), "invalid frame magic") {
			t.Fatalf("err = %v, want invalid frame magic", err)
		}
	})
	t.Run("short junk is a torn tail", func(t *testing.T) {
		corrupt := append(append([]byte(nil), data...), 0xDE, 0xAD)
		partialFrames, tornStart, err := ScanZstdFrames(corrupt)
		if err != nil {
			t.Fatalf("scan: %v", err)
		}
		if tornStart != len(data) {
			t.Fatalf("tornStart = %d, want %d", tornStart, len(data))
		}
		if len(partialFrames) != len(frames) {
			t.Fatalf("frames = %d, want %d", len(partialFrames), len(frames))
		}
	})
	t.Run("magic only", func(t *testing.T) {
		partialFrames, tornStart, err := ScanZstdFrames([]byte{0x28, 0xB5, 0x2F, 0xFD})
		if err != nil {
			t.Fatalf("scan: %v", err)
		}
		if tornStart != 0 || len(partialFrames) != 0 {
			t.Fatalf("tornStart = %d, frames = %d, want 0, 0", tornStart, len(partialFrames))
		}
	})
	t.Run("empty", func(t *testing.T) {
		partialFrames, tornStart, err := ScanZstdFrames(nil)
		if err != nil || tornStart != -1 || len(partialFrames) != 0 {
			t.Fatalf("frames = %d, tornStart = %d, err = %v", len(partialFrames), tornStart, err)
		}
	})
}

func TestDecodeFrameChecksumCorruption(t *testing.T) {
	data, _ := buildFrameJournal(t)
	frames, _, err := ScanZstdFrames(data)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	last := frames[len(frames)-1]
	corrupt := append([]byte(nil), data...)
	corrupt[last.End-1] ^= 0xFF // last byte of the frame is part of the checksum
	if _, err := DecodeFrame(corrupt, last); err == nil || !strings.Contains(err.Error(), "failed validation") {
		t.Fatalf("err = %v, want checksum validation failure", err)
	}
}
