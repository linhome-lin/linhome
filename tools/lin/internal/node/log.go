package node

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// encodeLog serializes events as compact NDJSON, one signed event per line,
// with a final newline. Empty logs encode to zero bytes.
func encodeLog(events []*Event) ([]byte, error) {
	var buffer bytes.Buffer
	for _, event := range events {
		line, err := json.Marshal(event)
		if err != nil {
			return nil, fmt.Errorf("encode event %s: %w", shortID(event.ID), err)
		}
		buffer.Write(line)
		buffer.WriteByte('\n')
	}
	return buffer.Bytes(), nil
}

// readLogFile reads and parses one NDJSON event log. A torn final line is a
// data error: the prototype never silently truncates a signed history.
func readLogFile(path string) ([]*Event, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, err
		}
		return nil, fmt.Errorf("read event log %s: %w", path, err)
	}
	if len(data) == 0 {
		return nil, nil
	}
	if data[len(data)-1] != '\n' {
		return nil, journal.Dataf("event log %s has a torn final line (no trailing newline); refusing to guess its contents", path)
	}
	lines := bytes.Split(data[:len(data)-1], []byte{'\n'})
	events := make([]*Event, 0, len(lines))
	for index, line := range lines {
		if len(bytes.TrimSpace(line)) == 0 {
			return nil, journal.Dataf("event log %s line %d is blank", path, index+1)
		}
		event, parseErr := ParseEvent(line)
		if parseErr != nil {
			return nil, journal.Dataf("event log %s line %d: %v", path, index+1, parseErr)
		}
		events = append(events, event)
	}
	return events, nil
}

// appendEvent appends one encoded event to an NDJSON log and fsyncs it. The
// caller owns the single-writer assumption for this node directory.
func appendEvent(path string, event *Event) error {
	line, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode event %s: %w", shortID(event.ID), err)
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create directory for %s: %w", path, err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open event log %s: %w", path, err)
	}
	if _, err := file.Write(line); err != nil {
		file.Close()
		return fmt.Errorf("append event log %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("fsync event log %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close event log %s: %w", path, err)
	}
	return nil
}

// writeLogAtomic writes a complete event log atomically.
func writeLogAtomic(path string, events []*Event, perm os.FileMode) error {
	data, err := encodeLog(events)
	if err != nil {
		return err
	}
	return writeAtomic(path, data, perm)
}

// VerifyAuthorLog checks one author's chain: signatures, ID hashes, seq/prev
// continuity, body shape and checkpoint snapshot integrity. Semantic rules
// (lease eligibility, fork-free lineage) belong to the state fold.
func VerifyAuthorLog(author string, events []*Event, def *LineDef) error {
	if def == nil {
		return journal.Dataf("verify %s: no line definition", author)
	}
	publicKey, known := def.PubKeys[author]
	if !known {
		return journal.Dataf("event log author %s is not authorized by genesis %s", author, def.ID)
	}
	if len(events) == 0 {
		return nil
	}
	founder := def.Genesis.Author
	for index, event := range events {
		position := fmt.Sprintf("%s event %d (seq %d)", author, index+1, event.Seq)
		if event.Author != author {
			return journal.Dataf("%s: envelope author %s does not match its log", position, event.Author)
		}
		if event.Line != def.ID {
			return journal.Dataf("%s: event line %s does not match genesis line %s", position, event.Line, def.ID)
		}
		if index == 0 {
			if event.Seq != 1 || event.Prev != "" {
				return journal.Dataf("%s: author's first event must have seq 1 and an empty prev", position)
			}
		} else {
			previous := events[index-1]
			if event.Seq != previous.Seq+1 {
				return journal.Dataf("%s: seq %d does not follow %d (seq must be contiguous per author)", position, event.Seq, previous.Seq)
			}
			if event.Prev != previous.ID {
				return journal.Dataf("%s: prev %s does not name the previous event %s", position, shortID(event.Prev), shortID(previous.ID))
			}
		}
		if err := VerifyEvent(event, publicKey); err != nil {
			return err
		}
		switch event.Kind {
		case KindGenesis:
			if author != founder || index != 0 || event.ID != def.Genesis.ID {
				return journal.Dataf("%s: genesis may appear only as the founder's first event", position)
			}
		case KindLeaseClaim:
			if _, err := decodeBody[LeaseClaimBody](event.Body); err != nil {
				return journal.Dataf("%s: malformed lease/claim body: %v", position, err)
			}
		case KindLeaseRelease:
			if _, err := decodeBody[LeaseReleaseBody](event.Body); err != nil {
				return journal.Dataf("%s: malformed lease/release body: %v", position, err)
			}
		case KindCheckpoint:
			body, err := decodeBody[CheckpointBody](event.Body)
			if err != nil {
				return journal.Dataf("%s: malformed checkpoint body: %v", position, err)
			}
			if err := ValidateJournalSnapshot(&body.Journal); err != nil {
				return journal.Dataf("%s: invalid journal snapshot: %v", position, err)
			}
			if body.Content != nil {
				if err := ValidateContentRef(body.Content, &body.Journal); err != nil {
					return journal.Dataf("%s: invalid content reference: %v", position, err)
				}
			}
		default:
			return journal.Dataf("%s: unknown event kind %q", position, event.Kind)
		}
	}
	if author == founder {
		if events[0].Kind != KindGenesis {
			return journal.Dataf("%s: founder's log must start with genesis", author)
		}
	} else {
		for _, event := range events {
			if event.Kind == KindGenesis {
				return journal.Dataf("%s: only the founder %s may author genesis", author, founder)
			}
		}
	}
	return nil
}

// prefixRelation describes how two event sequences relate at their shared
// indices: 0 equal, 1 left is a strict prefix of right, 2 right is a strict
// prefix of left, 3 divergent.
func prefixRelation(left, right []*Event) int {
	common := len(left)
	if len(right) < common {
		common = len(right)
	}
	for index := 0; index < common; index++ {
		if left[index].ID != right[index].ID {
			return 3
		}
	}
	switch {
	case len(left) == len(right):
		return 0
	case len(left) < len(right):
		return 1
	default:
		return 2
	}
}

// mergeAuthorEvents merges a local replica with a peer-published log of the
// same author. Logs are append-only, so one must be a prefix of the other;
// divergence means the author equivocated (or storage was tampered with) and
// is reported, never merged.
func mergeAuthorEvents(author string, local, shared []*Event) (merged []*Event, pulled int, peerBehind bool, err error) {
	switch prefixRelation(local, shared) {
	case 0:
		return local, 0, false, nil
	case 1:
		return shared, len(shared) - len(local), false, nil
	case 2:
		return local, 0, true, nil
	default:
		return nil, 0, false, journal.Dataf("author equivocation for %s: local log and shared log diverge at seq %d; both histories are preserved and the merge is refused", author, firstDivergence(local, shared)+1)
	}
}

func firstDivergence(left, right []*Event) int {
	common := len(left)
	if len(right) < common {
		common = len(right)
	}
	for index := 0; index < common; index++ {
		if left[index].ID != right[index].ID {
			return index
		}
	}
	return common
}

// saveConflict writes a conflicting peer log under the node's conflicts/
// directory for offline audit. It never overwrites an existing evidence file.
func saveConflict(nodeDir, author string, events []*Event) (string, error) {
	data, err := encodeLog(events)
	if err != nil {
		return "", err
	}
	sum := sha256Hex(data)
	path := filepath.Join(conflictsDirPath(nodeDir), author+"-"+sum[:12]+ConflictSuffix)
	if _, statErr := os.Stat(path); statErr == nil {
		return path, nil
	}
	if err := writeAtomic(path, data, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// listNDJSON returns the sorted *.ndjson files in dir. Missing directories are
// an empty list.
func listNDJSON(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list %s: %w", dir, err)
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".tmp-") || !strings.HasSuffix(name, ".ndjson") {
			continue
		}
		paths = append(paths, filepath.Join(dir, name))
	}
	sort.Strings(paths)
	return paths, nil
}

// authorFromLogPath extracts the author ID from <author>.ndjson and validates
// it as a safe node ID.
func authorFromLogPath(path string) (string, error) {
	base := filepath.Base(path)
	author := strings.TrimSuffix(base, ".ndjson")
	if !safeAuthorFileName(author) {
		return "", journal.Dataf("shared log %s does not have a valid node id file name", path)
	}
	return author, nil
}

// newGenesisEvent signs the founding event. It is the only event that does not
// refer to an existing line; its line_id is derived from the body.
func newGenesisEvent(private ed25519.PrivateKey, author string, body GenesisBody, ts int64) (*Event, error) {
	lineID, err := LineID(body)
	if err != nil {
		return nil, err
	}
	return NewSignedEvent(private, lineID, author, 1, "", KindGenesis, ts, body)
}
