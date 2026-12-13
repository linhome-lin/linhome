//go:build linux

package local

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// osInspector reads /proc/<pid> for the identity snapshot.
func osInspector(pid int) (ProcessInfo, error) {
	if pid <= 0 {
		return ProcessInfo{}, fmt.Errorf("local: invalid process id %d", pid)
	}
	base := filepath.Join("/proc", strconv.Itoa(pid))
	commandLineBytes, err := os.ReadFile(filepath.Join(base, "cmdline"))
	if err != nil {
		return ProcessInfo{}, fmt.Errorf("local: read process %d command line: %w", pid, err)
	}
	commandLine := strings.TrimSpace(strings.ReplaceAll(string(commandLineBytes), "\x00", " "))
	executable, _ := os.Readlink(filepath.Join(base, "exe"))
	startTime, err := linuxStartTime(pid)
	if err != nil {
		return ProcessInfo{}, err
	}
	return ProcessInfo{PID: pid, StartTime: startTime, Executable: executable, CommandLine: commandLine}, nil
}

// linuxStartTime reads the process start time (field 22 of /proc/<pid>/stat,
// clock ticks since boot) and converts it with /proc/stat's btime.
func linuxStartTime(pid int) (time.Time, error) {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return time.Time{}, fmt.Errorf("local: read process %d stat: %w", pid, err)
	}
	// The command name may contain spaces and parentheses; fields after the
	// final ')' are space separated starting at field 3 (state).
	text := string(stat)
	end := strings.LastIndex(text, ")")
	if end < 0 {
		return time.Time{}, fmt.Errorf("local: malformed /proc/%d/stat", pid)
	}
	fields := strings.Fields(text[end+1:])
	// fields[0] is state (field 3), so starttime (field 22) is fields[19].
	if len(fields) < 20 {
		return time.Time{}, fmt.Errorf("local: short /proc/%d/stat", pid)
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("local: parse start time for process %d: %w", pid, err)
	}
	bootTime, err := linuxBootTime()
	if err != nil {
		return time.Time{}, err
	}
	// CLK_TCK is 100 on essentially every Linux userspace; the 10 ms tolerance
	// is far inside StopStartTimeTolerance.
	return bootTime.Add(time.Duration(ticks) * 10 * time.Millisecond).UTC(), nil
}

// linuxBootTime reads btime from /proc/stat.
func linuxBootTime() (time.Time, error) {
	contents, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, fmt.Errorf("local: read /proc/stat: %w", err)
	}
	for _, line := range strings.Split(string(contents), "\n") {
		if !strings.HasPrefix(line, "btime ") {
			continue
		}
		seconds, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "btime ")), 10, 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("local: parse btime: %w", err)
		}
		return time.Unix(seconds, 0).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("local: no btime in /proc/stat")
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

// osKillTree kills the process group (the launcher puts the sidecar in its own
// group) and then the process itself.
func osKillTree(pid int) error {
	if !processExists(pid) {
		return nil
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	if waitProcessGonePlatform(pid, 10*time.Second) {
		return nil
	}
	return fmt.Errorf("local: process %d is still running after a tree kill", pid)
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

// configureCommandPlatform puts the sidecar in its own process group.
func configureCommandPlatform(command *exec.Cmd) {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.Setpgid = true
}
