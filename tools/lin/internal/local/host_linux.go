//go:build linux

package local

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Platform host probes for the preflight: free disk space and available physical
// memory. Linux reads /proc/meminfo (MemAvailable) and statfs; no CGO.

// AvailableMemoryBytes returns the physical memory available to the process now.
func AvailableMemoryBytes() (int64, error) {
	contents, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, fmt.Errorf("local: read /proc/meminfo: %w", err)
	}
	for _, line := range strings.Split(string(contents), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "MemAvailable:" {
			continue
		}
		kilobytes, parseErr := strconv.ParseInt(fields[1], 10, 64)
		if parseErr != nil {
			return 0, fmt.Errorf("local: parse MemAvailable %q: %w", fields[1], parseErr)
		}
		return kilobytes * 1024, nil
	}
	return 0, fmt.Errorf("local: /proc/meminfo does not report MemAvailable")
}

// FreeDiskSpaceBytes returns the free bytes available on the filesystem that
// holds path.
func FreeDiskSpaceBytes(path string) (int64, error) {
	var status syscall.Statfs_t
	if err := syscall.Statfs(path, &status); err != nil {
		return 0, fmt.Errorf("local: statfs %s: %w", path, err)
	}
	return int64(status.Bavail) * int64(status.Bsize), nil
}
