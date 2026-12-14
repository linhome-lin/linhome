//go:build !windows && !linux

package local

import "fmt"

// Platform host probes for the preflight. On platforms without a probe the
// preflight reports a WARN for the affected check instead of refusing a start it
// cannot measure.

// AvailableMemoryBytes is unsupported on this platform.
func AvailableMemoryBytes() (int64, error) {
	return 0, fmt.Errorf("local: available memory is not measurable on this platform")
}

// FreeDiskSpaceBytes is unsupported on this platform.
func FreeDiskSpaceBytes(path string) (int64, error) {
	return 0, fmt.Errorf("local: free disk space is not measurable on this platform (%s)", path)
}
