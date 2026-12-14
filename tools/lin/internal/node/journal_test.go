package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/testfixture"
)

const testProject = "--D-Projects-LLM-Hardness-test--"

func writeFixtureJournal(t *testing.T, home, sessionID string, events int) string {
	t.Helper()
	dir := filepath.Join(home, "sessions", testProject, sessionID)
	header := testfixture.HeaderLine(sessionID)
	return testfixture.WriteZstdJournal(t, dir, journal.LogFilename, header, testfixture.Events(events), 2, 2)
}

func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	result := make(map[string]string)
	err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		result[filepath.ToSlash(relative)] = sha256Hex(data)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot tree %s: %v", root, err)
	}
	return result
}

func copyTree(t *testing.T, source, target string) {
	t.Helper()
	err := filepath.Walk(source, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, relative)
		if info.IsDir() {
			return os.MkdirAll(destination, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy tree %s -> %s: %v", source, target, err)
	}
}

func TestSnapshotJournalDigestAndReadOnly(t *testing.T) {
	home := t.TempDir()
	writeFixtureJournal(t, home, "session-one", 3)
	writeFixtureJournal(t, home, "session-two", 7)
	if err := os.WriteFile(filepath.Join(home, "sessions", "notes.txt"), []byte("not a journal\n"), 0o644); err != nil {
		t.Fatalf("write unrelated file: %v", err)
	}
	before := snapshotTree(t, home)

	snapshot, err := SnapshotJournal(home)
	if err != nil {
		t.Fatalf("SnapshotJournal: %v", err)
	}
	after := snapshotTree(t, home)
	if len(before) != len(after) {
		t.Fatalf("snapshot changed the home: %d files before, %d after", len(before), len(after))
	}
	for path, hash := range before {
		if after[path] != hash {
			t.Fatalf("snapshot modified %s", path)
		}
	}
	if snapshot.FileCount != 2 || len(snapshot.Files) != 2 || snapshot.TotalEvents != 10 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if snapshot.Files[0].Path >= snapshot.Files[1].Path {
		t.Fatalf("files not sorted: %q, %q", snapshot.Files[0].Path, snapshot.Files[1].Path)
	}
	if !isHex64(snapshot.Digest) {
		t.Fatalf("digest %q is not sha256 hex", snapshot.Digest)
	}
	for _, file := range snapshot.Files {
		if strings.Contains(file.Path, home) || filepath.IsAbs(file.Path) || strings.Contains(file.Path, "\\") {
			t.Fatalf("snapshot path leaks the home or is not portable: %q", file.Path)
		}
		if !strings.HasPrefix(file.Path, testProject+"/") {
			t.Fatalf("snapshot path %q is not relative to sessions/", file.Path)
		}
	}
	if err := ValidateJournalSnapshot(snapshot); err != nil {
		t.Fatalf("ValidateJournalSnapshot: %v", err)
	}
	// Deterministic over repeated reads.
	again, err := SnapshotJournal(home)
	if err != nil {
		t.Fatalf("second SnapshotJournal: %v", err)
	}
	if again.Digest != snapshot.Digest {
		t.Fatalf("digest changed between reads: %s vs %s", again.Digest, snapshot.Digest)
	}
	// The digest is location-independent: a copy of the home agrees.
	copiedHome := filepath.Join(t.TempDir(), "moved-home")
	copyTree(t, home, copiedHome)
	copied, err := SnapshotJournal(copiedHome)
	if err != nil {
		t.Fatalf("SnapshotJournal(copy): %v", err)
	}
	if copied.Digest != snapshot.Digest {
		t.Fatalf("copy digest %s != original %s", copied.Digest, snapshot.Digest)
	}
	// A changed journal changes the digest.
	writeFixtureJournal(t, home, "session-three", 2)
	changed, err := SnapshotJournal(home)
	if err != nil {
		t.Fatalf("SnapshotJournal(changed): %v", err)
	}
	if changed.Digest == snapshot.Digest {
		t.Fatal("adding a journal did not change the digest")
	}
}

func TestSnapshotJournalRefusesTornOrMissing(t *testing.T) {
	t.Run("torn journal", func(t *testing.T) {
		home := t.TempDir()
		path := writeFixtureJournal(t, home, "session-torn", 4)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read journal: %v", err)
		}
		if err := os.WriteFile(path, data[:len(data)-5], 0o644); err != nil {
			t.Fatalf("truncate journal: %v", err)
		}
		before := snapshotTree(t, home)
		if _, err := SnapshotJournal(home); err == nil {
			t.Fatal("SnapshotJournal sealed a torn journal")
		}
		after := snapshotTree(t, home)
		if len(before) != len(after) {
			t.Fatal("failed snapshot changed the home")
		}
	})

	t.Run("missing sessions root", func(t *testing.T) {
		if _, err := SnapshotJournal(t.TempDir()); err == nil {
			t.Fatal("SnapshotJournal accepted a home with no sessions root")
		}
	})

	t.Run("empty sessions root", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, "sessions"), 0o755); err != nil {
			t.Fatalf("mkdir sessions: %v", err)
		}
		if _, err := SnapshotJournal(home); err == nil {
			t.Fatal("SnapshotJournal accepted an empty sessions root")
		}
	})
}

func TestValidateJournalSnapshotRejectsTamper(t *testing.T) {
	home := t.TempDir()
	writeFixtureJournal(t, home, "session-one", 3)
	valid, err := SnapshotJournal(home)
	if err != nil {
		t.Fatalf("SnapshotJournal: %v", err)
	}
	mutations := map[string]func(*JournalSnapshot){
		"digest":      func(snapshot *JournalSnapshot) { snapshot.Digest = strings.Repeat("0", 64) },
		"file hash":   func(snapshot *JournalSnapshot) { snapshot.Files[0].Sha256 = strings.Repeat("1", 64) },
		"byte total":  func(snapshot *JournalSnapshot) { snapshot.TotalBytes++ },
		"event total": func(snapshot *JournalSnapshot) { snapshot.TotalEvents++ },
		"file count":  func(snapshot *JournalSnapshot) { snapshot.FileCount++ },
		"traversal path": func(snapshot *JournalSnapshot) {
			snapshot.Files[0].Path = "../escape/session.v4.jsonl.zstd"
		},
		"backslash path": func(snapshot *JournalSnapshot) {
			snapshot.Files[0].Path = testProject + `\session-one\session.v4.jsonl.zstd`
		},
		"wrong file name": func(snapshot *JournalSnapshot) {
			snapshot.Files[0].Path = testProject + "/session-one/other.jsonl"
		},
		"empty files": func(snapshot *JournalSnapshot) {
			snapshot.Files = nil
			snapshot.FileCount = 0
			snapshot.TotalBytes = 0
			snapshot.TotalEvents = 0
		},
		"bad last seq": func(snapshot *JournalSnapshot) { snapshot.Files[0].LastSeq = -1 },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			copySnapshot := *valid
			copySnapshot.Files = append([]JournalFile(nil), valid.Files...)
			mutate(&copySnapshot)
			if err := ValidateJournalSnapshot(&copySnapshot); err == nil {
				t.Fatalf("ValidateJournalSnapshot accepted mutated snapshot (%s)", name)
			}
		})
	}
	// The snapshot JSON must not contain the source home path.
	encoded, err := json.Marshal(valid)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if strings.Contains(string(encoded), home) {
		t.Fatalf("snapshot JSON leaks the home path: %s", encoded)
	}
}
