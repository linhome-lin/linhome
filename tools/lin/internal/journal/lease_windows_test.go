//go:build windows

package journal

import (
	"encoding/hex"
	"strings"
	"testing"
)

// TestSemaphoreNamePinsTheAppContract fixes the Windows lease identity: a named
// kernel semaphore Local\dsh-session-lock-<sha256(lowercase(absolute lock
// path))>, derived from session.lock exactly like
// session-persistence-jsonl/src/win32.ts. If this test changes, DSH and lin can
// both think they own the same session.
func TestSemaphoreNamePinsTheAppContract(t *testing.T) {
	path := `C:\Users\lin\workshop\sessions\--D-work--\session-1\session.lock`
	name := SemaphoreName(path)
	if !strings.HasPrefix(name, `Local\dsh-session-lock-`) {
		t.Fatalf("semaphore name = %q", name)
	}
	digest := strings.TrimPrefix(name, `Local\dsh-session-lock-`)
	if len(digest) != 64 {
		t.Fatalf("digest length = %d, want 64", len(digest))
	}
	if _, err := hex.DecodeString(digest); err != nil {
		t.Fatalf("digest is not hex: %v", err)
	}
	if SemaphoreName(path) != name {
		t.Fatal("semaphore name is not deterministic")
	}
	// Windows paths are case-insensitive; the app lowercases before hashing.
	if SemaphoreName(strings.ToUpper(path)) != name {
		t.Fatal("semaphore name does not case-fold the lock path")
	}
	if SemaphoreName(path+"2") == name {
		t.Fatal("different lock paths share a semaphore name")
	}
}
