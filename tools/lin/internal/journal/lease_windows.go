//go:build windows

package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// The app's Windows lease is a named kernel semaphore, not a file lock:
// session-persistence-jsonl/src/win32.ts derives the object name from
// `Local\\dsh-session-lock-<sha256(resolve(session.lock).toLowerCase())>`,
// creates it with count 1/1, and waits zero milliseconds. Holding the handle
// holds the lease; the kernel destroys the object when the last handle closes,
// including on process death. This file reproduces that contract byte for
// byte so a `lin` writer and a DSH writer exclude each other.

const (
	waitObject0     = 0
	waitTimeout     = 0x00000102
	waitFailed      = 0xFFFFFFFF
	localPrefix     = `Local\`
	lockObjectLabel = "dsh-session-lock-"
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procCreateSemaphoreW    = kernel32.NewProc("CreateSemaphoreW")
	procWaitForSingleObject = kernel32.NewProc("WaitForSingleObject")
	procReleaseSemaphore    = kernel32.NewProc("ReleaseSemaphore")
	procCloseHandle         = kernel32.NewProc("CloseHandle")
)

type platformLease struct {
	handle syscall.Handle
}

// SemaphoreName returns the kernel object name the app would use for a session
// lock path. It is exported for tests that pin the contract.
func SemaphoreName(lockPath string) string {
	absolute, err := filepath.Abs(lockPath)
	if err != nil {
		absolute = lockPath
	}
	normalized := strings.ToLower(filepath.Clean(absolute))
	sum := sha256.Sum256([]byte(normalized))
	return localPrefix + lockObjectLabel + hex.EncodeToString(sum[:])
}

func acquirePlatformLease(dir string) (writerLease, error) {
	name := SemaphoreName(filepath.Join(dir, LockFilename))
	namePointer, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, fmt.Errorf("encode session lock name: %w", err)
	}
	handle, _, callErr := procCreateSemaphoreW.Call(
		0, 1, 1, uintptr(unsafe.Pointer(namePointer)),
	)
	if handle == 0 {
		return nil, fmt.Errorf("create session lock semaphore: %w", callErr)
	}
	wait, _, waitErr := procWaitForSingleObject.Call(handle, 0)
	switch uint32(wait) {
	case waitObject0:
		return &platformLease{handle: syscall.Handle(handle)}, nil
	case waitTimeout:
		procCloseHandle.Call(handle)
		return nil, ErrSessionOwned
	default:
		procCloseHandle.Call(handle)
		if wait == waitFailed {
			return nil, fmt.Errorf("wait for session lock: %w", waitErr)
		}
		return nil, fmt.Errorf("wait for session lock: unexpected status %d", uint32(wait))
	}
}

func (lease *platformLease) Release() error {
	if lease.handle == 0 {
		return nil
	}
	handle := lease.handle
	lease.handle = 0
	released, _, releaseErr := procReleaseSemaphore.Call(uintptr(handle), 1, 0)
	closed, _, closeErr := procCloseHandle.Call(uintptr(handle))
	if released == 0 {
		return fmt.Errorf("release session lock semaphore: %w", releaseErr)
	}
	if closed == 0 {
		return fmt.Errorf("close session lock semaphore handle: %w", closeErr)
	}
	return nil
}
