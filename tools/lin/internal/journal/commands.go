package journal

import (
	"fmt"
	"os"
	"path/filepath"
)

func resolveEncoding(path, encodingOverride string) (string, error) {
	if encodingOverride != "" {
		if encodingOverride != EncodingZstd && encodingOverride != EncodingNone {
			return "", usagef("--encoding must be %q or %q", EncodingZstd, EncodingNone)
		}
		return encodingOverride, nil
	}
	return DetectEncoding(path)
}

// LoadJournal decodes one journal file without enforcing the v4 requirement.
// It is read-only over its input.
func LoadJournal(path, encodingOverride string) (*Journal, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", usagef("journal path is invalid: %s", path)
	}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", usagef("journal file does not exist: %s", abs)
		}
		return nil, "", fmt.Errorf("stat journal: %w", err)
	}
	if info.IsDir() {
		return nil, "", usagef("inspect expects a journal file, but %s is a directory", abs)
	}
	encoding, err := resolveEncoding(abs, encodingOverride)
	if err != nil {
		return nil, "", err
	}
	buffer, err := os.ReadFile(abs)
	if err != nil {
		return nil, "", fmt.Errorf("read journal: %w", err)
	}
	decoded, err := Analyze(buffer, encoding, AnalyzeOptions{})
	if err != nil {
		return nil, "", err
	}
	return decoded, abs, nil
}

// VerifyJournal decodes one journal file and enforces the verification
// contract: v4 header, complete frames, parseable envelope, contiguous seqs,
// and a reported torn tail (refused only when requireComplete is set).
func VerifyJournal(path, encodingOverride string, requireComplete bool) (*Journal, string, error) {
	decoded, abs, err := LoadJournal(path, encodingOverride)
	if err != nil {
		return nil, "", err
	}
	if decoded.Header == nil {
		return nil, "", dataf("the journal has no session header")
	}
	if decoded.Header.Version != SessionFormatVersion {
		return nil, "", dataf("unsupported session format version %d; verify accepts v4 journals only", decoded.Header.Version)
	}
	if decoded.TornStart != nil && requireComplete {
		return nil, "", dataf("journal ends with a torn final frame at byte %d (%d trailing bytes); --require-complete was passed", *decoded.TornStart, decoded.Bytes-*decoded.TornStart)
	}
	return decoded, abs, nil
}
