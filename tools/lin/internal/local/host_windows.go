//go:build windows

package local

import (
	"fmt"
	"syscall"
	"unsafe"
)

// Platform host probes for the preflight: free disk space and available physical
// memory. Both are read-only kernel32 calls; no dependency beyond the standard
// library's syscall package (and no CGO).

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetDiskFreeSpaceExW  = kernel32.NewProc("GetDiskFreeSpaceExW")
)

// memoryStatusEx mirrors MEMORYSTATUSEX.
type memoryStatusEx struct {
	length               uint32
	memoryLoad           uint32
	totalPhys            uint64
	availPhys            uint64
	totalPageFile        uint64
	availPageFile        uint64
	totalVirtual         uint64
	availVirtual         uint64
	availExtendedVirtual uint64
}

// AvailableMemoryBytes returns the physical memory available to the process now.
func AvailableMemoryBytes() (int64, error) {
	status := memoryStatusEx{length: uint32(unsafe.Sizeof(memoryStatusEx{}))}
	result, _, callErr := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status)))
	if result == 0 {
		return 0, fmt.Errorf("local: GlobalMemoryStatusEx failed: %v", callErr)
	}
	return int64(status.availPhys), nil
}

// FreeDiskSpaceBytes returns the free bytes available to the caller on the
// volume that holds path. path must be an existing directory (the preflight
// resolves the nearest existing ancestor before calling).
func FreeDiskSpaceBytes(path string) (int64, error) {
	pointer, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, fmt.Errorf("local: resolve volume path %q: %w", path, err)
	}
	var available, total, totalFree uint64
	result, _, callErr := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(pointer)),
		uintptr(unsafe.Pointer(&available)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if result == 0 {
		return 0, fmt.Errorf("local: GetDiskFreeSpaceEx(%s) failed: %v", path, callErr)
	}
	return int64(available), nil
}
