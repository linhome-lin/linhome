//go:build !windows

package journal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// POSIX takes a non-blocking flock(2) on session.lock and keeps the file after
// release (the app does the same: a stable inode later lockers verify against).
type platformLease struct {
	file *os.File
}

func acquirePlatformLease(dir string) (writerLease, error) {
	path := filepath.Join(dir, LockFilename)
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open session lock: %w", err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrSessionOwned
		}
		return nil, fmt.Errorf("lock session lock: %w", err)
	}
	// A POSIX lock names an inode; after locking, verify the locked file is
	// still the file at the lock path. A recreated lock file means the locked
	// inode is orphaned and proves nothing.
	held, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("stat held session lock: %w", err)
	}
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(held, current) {
		file.Close()
		if err != nil {
			return nil, fmt.Errorf("stat session lock path: %w", err)
		}
		return nil, ErrSessionOwned
	}
	return &platformLease{file: file}, nil
}

func (lease *platformLease) Release() error {
	if lease.file == nil {
		return nil
	}
	file := lease.file
	lease.file = nil
	return file.Close()
}
