package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func snapshotDirForLeaseTest(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %s: %v", dir, err)
	}
	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatalf("info %s: %v", entry.Name(), err)
		}
		parts = append(parts, entry.Name()+":"+strings.TrimSpace(info.ModTime().UTC().Format("20060102T150405.000000000Z")))
		data, _ := os.ReadFile(filepath.Join(dir, entry.Name()))
		sum := sha256.Sum256(data)
		parts = append(parts, entry.Name()+"="+hex.EncodeToString(sum[:]))
	}
	return strings.Join(parts, ";")
}

// TestSessionLeaseHeldProbesWithoutWriting pins the M26 cold-home probe: a live
// writer is detected, a closed session is cold, missing directories are cold,
// and the probe itself never writes the session directory.
func TestSessionLeaseHeldProbesWithoutWriting(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatalf("mkdir cwd: %v", err)
	}
	// A missing session directory cannot hold a lease and is not created.
	missing := filepath.Join(home, "sessions", "missing")
	held, err := SessionLeaseHeld(missing)
	if err != nil || held {
		t.Fatalf("missing session probe = (%t, %v), want (false, nil)", held, err)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("probe created the missing session directory (err=%v)", err)
	}

	writer, err := CreateSession(home, SessionHeader{ID: "probe-session", Cwd: cwd})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	dir := filepath.Dir(writer.Path())
	before := snapshotDirForLeaseTest(t, dir)
	held, err = SessionLeaseHeld(dir)
	if err != nil || !held {
		t.Fatalf("held session probe = (%t, %v), want (true, nil)", held, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	held, err = SessionLeaseHeld(dir)
	if err != nil || held {
		t.Fatalf("closed session probe = (%t, %v), want (false, nil)", held, err)
	}
	after := snapshotDirForLeaseTest(t, dir)
	if before != after {
		t.Fatalf("lease probe changed the session directory:\nbefore=%s\nafter=%s", before, after)
	}
}
