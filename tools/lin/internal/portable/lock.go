package portable

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// pathLock is a short-lived single-host lock for one export/import operation.
// It uses the repository's explicit exclusive-create pattern (os.O_CREATE |
// os.O_EXCL): a sibling lock file is created in the target/out parent,
// competing processes wait briefly and then refuse, and an orphaned lock older
// than the stale threshold is quarantined and taken over. It is best-effort
// single-host serialisation, not a distributed lock.
type pathLock struct {
	path string
}

func acquirePathLock(lockPath, what string, wait, stale time.Duration) (*pathLock, error) {
	if wait <= 0 {
		wait = DefaultLockWait
	}
	if stale <= 0 {
		stale = DefaultLockStale
	}
	deadline := time.Now().Add(wait)
	for {
		file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(file, "pid=%d\nat=%s\nwhat=%s\n", os.Getpid(), nowUTC(nil), what)
			_ = file.Sync()
			_ = file.Close()
			return &pathLock{path: lockPath}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("portable: acquire %s lock %s: %w", what, lockPath, err)
		}
		if info, statErr := os.Lstat(lockPath); statErr == nil && time.Since(info.ModTime()) > stale {
			quarantine := lockPath + ".stale-" + randomSuffix()
			if renameErr := os.Rename(lockPath, quarantine); renameErr == nil {
				_ = os.Remove(quarantine)
				continue
			}
		}
		if time.Now().After(deadline) {
			holder := readLockHolder(lockPath)
			if holder != "" {
				holder = " (" + holder + ")"
			}
			return nil, journal.Refusalf("portable: %s is locked by another operation%s; wait for it to finish or remove a stale lock file (%s)", what, holder, lockPath)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (lock *pathLock) release() {
	if lock == nil || lock.path == "" {
		return
	}
	_ = os.Remove(lock.path)
	lock.path = ""
}

func readLockHolder(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	parts := make([]string, 0, 2)
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, ", ")
}

// lockExists reports whether a lock file currently exists (used by status-like
// diagnostics and tests).
func lockExists(lockPath string) bool {
	_, err := os.Lstat(lockPath)
	return err == nil
}

// randomSuffix returns a short random suffix for staging/quarantine names.
func randomSuffix() string {
	return fmt.Sprintf("%d-%d", time.Now().UnixNano(), os.Getpid())
}

// cleanupStaleSibling removes leftover staging/tombstone siblings created by a
// previous crashed run only when the caller owns them; the normal path removes
// its own staging explicitly. It is a no-op helper kept for symmetry.
func filepathBase(path string) string { return filepath.Base(path) }
