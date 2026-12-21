package selfedit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// DefaultStateLockWait/Stale mirror the M24/M25 single-host lock: a short wait
// for a competing state mutation, then a refusal; an orphaned lock older than
// stale is quarantined and taken over.
const (
	DefaultStateLockWait  = 2 * time.Second
	DefaultStateLockStale = 10 * time.Minute
)

// stateLock serialises the state-only mutations of one home. It lives inside
// <home>/state/ and is created with O_CREATE|O_EXCL; it never blocks a line.
type stateLock struct {
	path string
}

func acquireStateLock(home, op string) (*stateLock, error) {
	stateDir := filepath.Join(home, StateDirName)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("selfedit: create state directory: %w", err)
	}
	path := filepath.Join(stateDir, StateLockName)
	deadline := time.Now().Add(DefaultStateLockWait)
	for {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(file, "pid=%d\nat=%s\nop=%s\n", os.Getpid(), formatUTC(time.Now()), op)
			_ = file.Sync()
			_ = file.Close()
			return &stateLock{path: path}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("selfedit: acquire state lock %s: %w", path, err)
		}
		if info, statErr := os.Lstat(path); statErr == nil && time.Since(info.ModTime()) > DefaultStateLockStale {
			quarantine := path + ".stale-" + fmt.Sprintf("%d-%d", time.Now().UnixNano(), os.Getpid())
			if renameErr := os.Rename(path, quarantine); renameErr == nil {
				_ = os.Remove(quarantine)
				continue
			}
		}
		if time.Now().After(deadline) {
			return nil, journal.Refusalf("selfedit: state/ is locked by another lin self mutation; wait for it to finish or remove a stale lock (%s)", path)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (lock *stateLock) release() {
	if lock == nil || lock.path == "" {
		return
	}
	_ = os.Remove(lock.path)
	lock.path = ""
}

// sessionDirs lists session directories under <home>/sessions that contain a
// v4 journal. It is read-only and never creates directories.
func sessionDirs(home string) ([]string, error) {
	root := filepath.Join(home, "sessions")
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symlink", root)
	}
	if !info.IsDir() {
		return nil, nil
	}
	dirs := make([]string, 0)
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Name() == journal.LogFilename {
			dirs = append(dirs, filepath.Dir(path))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return dirs, nil
}

// CheckCold probes the obvious writers of a home without writing it: held
// session write leases (lin chat/tui or DSH), adapter-bank mutation locks and
// the home's own adapter stores. It is best effort; the operator's explicit
// --confirm asserts that no other writer is active.
func CheckCold(home string, extraAdapterStores ...string) ColdReport {
	report := ColdReport{Cold: true, Note: "best-effort cold check: no held session write lease, no adapter-bank lock and no explicit adapter store lock was found; the operator's --confirm asserts no other writer and the line is stopped"}
	reasons := make([]string, 0)
	dirs, err := sessionDirs(home)
	if err != nil {
		report.Cold = false
		reasons = append(reasons, "cannot inspect sessions/: "+err.Error())
	} else {
		for _, dir := range dirs {
			held, probeErr := journal.SessionLeaseHeld(dir)
			if probeErr != nil {
				report.Cold = false
				reasons = append(reasons, "cannot probe session lease "+filepath.Base(dir)+": "+probeErr.Error())
				continue
			}
			if held {
				report.Cold = false
				rel, relErr := filepath.Rel(home, dir)
				if relErr != nil {
					rel = dir
				}
				reasons = append(reasons, "session write lease is held ("+filepath.ToSlash(rel)+"); the line appears live")
			}
		}
	}
	stores := []string{filepath.Join(home, "adapters"), filepath.Join(home, "adapter-bank")}
	for _, store := range extraAdapterStores {
		if strings.TrimSpace(store) != "" {
			stores = append(stores, store)
		}
	}
	seen := map[string]bool{}
	for _, store := range stores {
		if seen[store] {
			continue
		}
		seen[store] = true
		lockPath := filepath.Join(store, "bank.lock")
		if _, statErr := os.Lstat(lockPath); statErr == nil {
			report.Cold = false
			reasons = append(reasons, "adapter bank lock present ("+lockPath+"); an adapter mutation may be in progress")
		}
	}
	report.Reasons = reasons
	if !report.Cold {
		report.Note = "not cold: stop the line and any adapter/state writer, then retry; no state was written"
	}
	return report
}

func requireCold(home, what string, extraAdapterStores ...string) error {
	report := CheckCold(home, extraAdapterStores...)
	if report.Cold {
		return nil
	}
	return journal.Refusalf("selfedit: refusing %s: home is not cold (%s); stop the line and retry; nothing was written", what, strings.Join(report.Reasons, "; "))
}
