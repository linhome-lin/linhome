package journal

import (
	"encoding/binary"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// zstdMagic is the little-endian Zstandard frame magic (0xFD2FB528).
const zstdMagic = 0xFD2FB528

// Frame is one complete Zstandard frame boundary in a journal container.
type Frame struct {
	Start int
	End   int
}

// ScanZstdFrames walks a Zstandard container without decompressing its blocks
// and returns every complete frame boundary in file order.
//
// This is a byte-for-byte port of the app's structural scanner
// (session-persistence-jsonl/src/zstd.ts) as mirrored by the offline codec
// tools/journal/journal-codec.mjs: invalid complete structure is rejected, and
// an EOF inside the final frame is returned as tornStart for the caller's
// torn-tail policy instead of being treated as corruption.
func ScanZstdFrames(buffer []byte) (frames []Frame, tornStart int, err error) {
	tornStart = -1
	offset := 0
	for offset < len(buffer) {
		start := offset
		if len(buffer)-offset < 4 {
			return frames, start, nil
		}
		if binary.LittleEndian.Uint32(buffer[offset:]) != zstdMagic {
			return frames, -1, dataf("corrupt Zstandard journal: invalid frame magic at byte %d", offset)
		}
		offset += 4
		if offset == len(buffer) {
			return frames, start, nil
		}
		descriptor := buffer[offset]
		offset++
		if descriptor&0x18 != 0 {
			return frames, -1, dataf("corrupt Zstandard journal: reserved frame-header bit at byte %d", offset-1)
		}
		contentSizeFlag := descriptor >> 6
		singleSegment := descriptor&0x20 != 0
		checksum := descriptor&0x04 != 0
		dictionaryFlag := descriptor & 0x03
		dictionaryBytes := int(dictionaryFlag)
		if dictionaryFlag == 3 {
			dictionaryBytes = 4
		}
		contentSizeBytes := 0
		if contentSizeFlag != 0 {
			contentSizeBytes = 1 << contentSizeFlag
		} else if singleSegment {
			contentSizeBytes = 1
		}
		remainingHeaderBytes := dictionaryBytes + contentSizeBytes
		if !singleSegment {
			remainingHeaderBytes++
		}
		if len(buffer)-offset < remainingHeaderBytes {
			return frames, start, nil
		}
		offset += remainingHeaderBytes
		for {
			if len(buffer)-offset < 3 {
				return frames, start, nil
			}
			blockHeader := int(buffer[offset]) | int(buffer[offset+1])<<8 | int(buffer[offset+2])<<16
			offset += 3
			lastBlock := blockHeader&1 != 0
			blockType := (blockHeader >> 1) & 0x03
			blockSize := blockHeader >> 3
			if blockType == 0x03 {
				return frames, -1, dataf("corrupt Zstandard journal: reserved block type at byte %d", offset-3)
			}
			payloadBytes := blockSize
			if blockType == 0x01 {
				payloadBytes = 1
			}
			if len(buffer)-offset < payloadBytes {
				return frames, start, nil
			}
			offset += payloadBytes
			if lastBlock {
				break
			}
		}
		if checksum {
			if len(buffer)-offset < 4 {
				return frames, start, nil
			}
			offset += 4
		}
		frames = append(frames, Frame{Start: start, End: offset})
	}
	return frames, -1, nil
}

var (
	decoderOnce sync.Once
	decoder     *zstd.Decoder
	decoderErr  error
)

func frameDecoder() (*zstd.Decoder, error) {
	decoderOnce.Do(func() {
		decoder, decoderErr = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	})
	return decoder, decoderErr
}

// DecodeFrame decodes one structurally complete frame and validates its
// checksum. Decoding a frame on its own is required because a one-shot decode
// of the whole container may stop after the first frame.
func DecodeFrame(buffer []byte, frame Frame) ([]byte, error) {
	dec, err := frameDecoder()
	if err != nil {
		return nil, err
	}
	plaintext, err := dec.DecodeAll(buffer[frame.Start:frame.End], nil)
	if err != nil {
		return nil, dataf("corrupt Zstandard journal: frame at byte %d failed validation: %v", frame.Start, err)
	}
	return plaintext, nil
}
