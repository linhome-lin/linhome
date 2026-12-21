package journal

import (
	"errors"
	"fmt"
	"os"
)

// ErrSessionOwned reports that another live writer holds the session lease.
var ErrSessionOwned = errors.New("session is already owned by another writer")

// writerLease is one held cross-process write lock. Closing the underlying
// kernel object releases it; a dead process releases it automatically.
type writerLease interface {
	Release() error
}

// acquireLease creates the session directory and takes its write lease.
func acquireLease(dir string) (writerLease, error) {
	if err := ensureDir(dir); err != nil {
		return nil, err
	}
	return acquirePlatformLease(dir)
}

// SessionLeaseHeld reports whether another live writer currently holds the
// session write lease for dir. It is a read-only probe used by M26 cold-home
// checks and never writes the session directory: on Windows it tests the
// app-compatible named semaphore without creating a file; on POSIX it takes
// and immediately releases a non-blocking flock on an existing session.lock.
// It is best effort: a writer can start immediately after the probe returns.
func SessionLeaseHeld(dir string) (bool, error) {
	return sessionLeaseHeld(dir)
}

// ensureDir creates the session directory (owner-only, like the app's
// materializer) before the lease file or semaphore name is derived from it.
func ensureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create session directory: %w", err)
	}
	return nil
}
