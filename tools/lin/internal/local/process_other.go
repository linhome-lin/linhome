//go:build !windows && !linux

package local

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// osInspector is unsupported on this platform: the stop path refuses to signal
// a PID whose command line and start time cannot be verified.
func osInspector(pid int) (ProcessInfo, error) {
	return ProcessInfo{}, fmt.Errorf("local: process inspection is not supported on this platform (pid %d)", pid)
}

// processExists reports whether a PID is still alive.
func processExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return process.Signal(syscall.Signal(0)) == nil
}

// osKillTree kills the process (no portable tree kill here).
func osKillTree(pid int) error {
	if !processExists(pid) {
		return nil
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Errorf("local: find process %d: %w", pid, err)
	}
	if err := process.Kill(); err != nil {
		return fmt.Errorf("local: kill process %d: %w", pid, err)
	}
	return nil
}

// waitProcessGonePlatform polls the process liveness.
func waitProcessGonePlatform(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !processExists(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// configureCommandPlatform is a no-op on this platform.
func configureCommandPlatform(command *exec.Cmd) {}
