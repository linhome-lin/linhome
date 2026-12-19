package adapters

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// bankLock is a short-lived cross-process mutation lock for one adapter bank.
// It follows the repository's explicit exclusive-creation pattern
// (os.O_CREATE|os.O_EXCL, as in internal/node/keys.go and the journal writer):
// a lock file is created exclusively in the store root, mutations wait briefly
// for a competing writer, and an orphaned lock older than the stale threshold
// is moved aside. Kernel-backed journal leases stay scoped to session journals;
// the bank must also work on stores that are not sessions. This is a
// best-effort single-host lock, not a distributed lock; see
// docs/M24-ADAPTER-BANK.md.
type bankLock struct {
	path string
}

func acquireBankLock(storeDir string, wait, stale time.Duration) (*bankLock, error) {
	if wait <= 0 {
		wait = DefaultBankLockWait
	}
	if stale <= 0 {
		stale = DefaultBankLockStale
	}
	path := filepath.Join(storeDir, BankLockFileName)
	deadline := time.Now().Add(wait)
	for {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(file, "pid=%d\nat=%s\n", os.Getpid(), nowUTC(nil))
			_ = file.Sync()
			_ = file.Close()
			return &bankLock{path: path}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("adapters: acquire adapter bank lock %s: %w", path, err)
		}
		// Take over a lock whose holder may have died.
		if info, statErr := os.Lstat(path); statErr == nil && time.Since(info.ModTime()) > stale {
			quarantine := path + ".stale-" + randomSuffix()
			if renameErr := os.Rename(path, quarantine); renameErr == nil {
				_ = os.Remove(quarantine)
				continue
			}
		}
		if time.Now().After(deadline) {
			holder := readBankLockHolder(path)
			if holder != "" {
				holder = " (" + holder + ")"
			}
			return nil, journal.Refusalf("adapters: adapter bank store is locked by another mutation%s; retry in a moment", holder)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (lock *bankLock) release() {
	if lock == nil || lock.path == "" {
		return
	}
	_ = os.Remove(lock.path)
	lock.path = ""
}

func readBankLockHolder(path string) string {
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

// bankMutation holds the lock, the loaded bank and any queued history events
// for one state-changing bank operation. All validation happens before commit;
// callers must not mutate files outside store/bank/<id> before validation.
type bankMutation struct {
	storeDir string
	lock     *bankLock
	bank     *Bank
	info     BankLoadInfo
	pending  []BankHistoryEvent
}

func beginBankMutation(storeDir string, wait time.Duration) (*bankMutation, error) {
	storeAbs, err := fenceWrite(storeDir, "adapter bank store")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(storeAbs, 0o755); err != nil {
		return nil, fmt.Errorf("adapters: create adapter bank store: %w", err)
	}
	lock, err := acquireBankLock(storeAbs, wait, 0)
	if err != nil {
		return nil, err
	}
	bank, info, err := LoadBank(storeAbs)
	if err != nil {
		lock.release()
		return nil, err
	}
	if problems := bankStructureProblems(bank); len(problems) > 0 {
		lock.release()
		return nil, journal.Dataf("adapters: adapter bank state is invalid: %s", strings.Join(problems, "; "))
	}
	return &bankMutation{storeDir: storeAbs, lock: lock, bank: bank, info: info}, nil
}

// materialize converts a legacy M21 store view into a real bank file. It
// queues the baseline "migrate" history event and returns true when the view
// was legacy, along with the queued event. The caller must only call it after
// the operation validated.
func (m *bankMutation) materialize(operator, now string, baseline BankSelection) (bool, BankHistoryEvent) {
	if !m.info.Legacy {
		return false, BankHistoryEvent{}
	}
	if m.bank.MigratedFrom == nil {
		m.bank.MigratedFrom = &BankMigration{Source: "m21-store-index", IndexSHA256: m.info.IndexSHA256}
	}
	if m.bank.MigratedFrom.MigratedAt == "" {
		m.bank.MigratedFrom.MigratedAt = now
	}
	if m.bank.CreatedAt == "" {
		m.bank.CreatedAt = now
	}
	note := "migrated legacy M21 store index"
	if m.info.IndexSHA256 != "" {
		note += " (sha256 " + shortHash(m.info.IndexSHA256, 12) + ")"
	}
	event := m.recordEvent(now, BankHistoryEvent{
		Action:          "migrate",
		Operator:        operator,
		Note:            note,
		SelectionAfter:  selectionPtr(baseline),
		SelectionBefore: nil,
	})
	return true, event
}

// recordEvent appends one history event and assigns its sequence number. The
// event is written only by commit.
func (m *bankMutation) recordEvent(now string, event BankHistoryEvent) BankHistoryEvent {
	m.bank.Sequence++
	event.Seq = m.bank.Sequence
	if event.At == "" {
		event.At = now
	}
	m.pending = append(m.pending, event)
	return event
}

// commit writes adapter-bank.json atomically and then appends the queued
// history events. Registry first, history second matches M21's promote order;
// a crash between them leaves an audit gap that verify reports.
func (m *bankMutation) commit(now string) error {
	m.bank.UpdatedAt = now
	if err := writeJSONAtomic(filepath.Join(m.storeDir, BankFileName), m.bank); err != nil {
		return fmt.Errorf("adapters: write adapter bank: %w", err)
	}
	if len(m.pending) > 0 {
		if err := appendBankHistory(m.storeDir, m.pending); err != nil {
			return fmt.Errorf("adapters: append adapter bank history: %w", err)
		}
	}
	return nil
}

func (m *bankMutation) close() {
	if m != nil && m.lock != nil {
		m.lock.release()
	}
}

func appendBankHistory(storeDir string, events []BankHistoryEvent) error {
	path := filepath.Join(storeDir, BankHistoryFileName)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	for _, event := range events {
		data, err := marshalJSONLine(event)
		if err != nil {
			return err
		}
		if _, err := file.Write(data); err != nil {
			return err
		}
	}
	return file.Sync()
}
