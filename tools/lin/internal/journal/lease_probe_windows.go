//go:build windows

package journal

import (
	"fmt"
	"path/filepath"
	"syscall"
	"unsafe"
)

// sessionLeaseHeld probes the app-compatible named semaphore without creating
// a file. When the semaphore is free (or absent) it acquires and immediately
// releases it; when another writer holds it, the zero-timeout wait times out.
func sessionLeaseHeld(dir string) (bool, error) {
	name := SemaphoreName(filepath.Join(dir, LockFilename))
	namePointer, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return false, fmt.Errorf("encode session lock name: %w", err)
	}
	handle, _, callErr := procCreateSemaphoreW.Call(0, 1, 1, uintptr(unsafe.Pointer(namePointer)))
	if handle == 0 {
		return false, fmt.Errorf("probe session lock semaphore: %w", callErr)
	}
	wait, _, waitErr := procWaitForSingleObject.Call(handle, 0)
	switch uint32(wait) {
	case waitObject0:
		_, _, _ = procReleaseSemaphore.Call(handle, 1, 0)
		procCloseHandle.Call(handle)
		return false, nil
	case waitTimeout:
		procCloseHandle.Call(handle)
		return true, nil
	default:
		procCloseHandle.Call(handle)
		if wait == waitFailed {
			return false, fmt.Errorf("probe session lock: %w", waitErr)
		}
		return false, fmt.Errorf("probe session lock: unexpected status %d", uint32(wait))
	}
}
