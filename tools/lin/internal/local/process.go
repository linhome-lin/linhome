package local

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// ProcessInfo is the identity snapshot Stop re-reads before it kills a PID:
// start time (to refuse a reused PID), executable image, and command line.
type ProcessInfo struct {
	PID         int
	StartTime   time.Time
	Executable  string
	CommandLine string
}

// ProcessInspector reads the identity of a live process. The OS implementation
// is used by default; tests inject a fake so PID validation is exercised without
// spawning anything.
type ProcessInspector interface {
	Inspect(pid int) (ProcessInfo, error)
}

// ProcessTreeKiller terminates a process and its children.
type ProcessTreeKiller interface {
	KillTree(pid int) error
}

// OSInspector is the platform process inspector.
type OSInspector struct{}

// Inspect reads one live process.
func (OSInspector) Inspect(pid int) (ProcessInfo, error) { return osInspector(pid) }

// OSKiller is the platform process-tree killer.
type OSKiller struct{}

// KillTree terminates one process tree.
func (OSKiller) KillTree(pid int) error { return osKillTree(pid) }

// ValidateOwnedProcess applies the stop contract: the recorded PID must be alive,
// its command line must name llama-server and the recorded model, its executable
// image must still be llama-server, and its start time must match the record
// within StopStartTimeTolerance. Any mismatch is a safety refusal (exit 4).
func ValidateOwnedProcess(record PIDRecord, info ProcessInfo) error {
	if record.PID <= 0 {
		return journal.Usagef("local: the PID record carries no usable pid (%d)", record.PID)
	}
	if info.PID != 0 && info.PID != record.PID {
		return journal.Refusalf("local: refusing to stop PID %d: the process identity reports PID %d", record.PID, info.PID)
	}
	commandLine := strings.TrimSpace(info.CommandLine)
	if commandLine == "" {
		return journal.Refusalf("local: refusing to stop PID %d: the process command line is unavailable, so ownership cannot be proven", record.PID)
	}
	if !strings.Contains(strings.ToLower(commandLine), ServerExecutableBaseName) {
		return journal.Refusalf("local: refusing to stop PID %d: its command line does not name %s", record.PID, ServerExecutableBaseName)
	}
	if modelPath := strings.TrimSpace(record.ModelPath); modelPath != "" {
		if !strings.Contains(strings.ToLower(commandLine), strings.ToLower(modelPath)) {
			return journal.Refusalf("local: refusing to stop PID %d: its command line does not name the recorded model %s", record.PID, modelPath)
		}
	}
	if executable := strings.TrimSpace(info.Executable); executable != "" && strings.TrimSpace(record.ServerExe) != "" {
		if !strings.Contains(strings.ToLower(filepath.Base(executable)), ServerExecutableBaseName) {
			return journal.Refusalf("local: refusing to stop PID %d: its executable is %s, not a %s build", record.PID, executable, ServerExecutableBaseName)
		}
	}
	recordedStart, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(record.StartedAtUTC))
	if err != nil {
		// Records written by the prototype use .NET's "o" format; accept the
		// common shapes rather than failing a legitimate record.
		recordedStart, err = time.Parse(time.RFC3339, strings.TrimSpace(record.StartedAtUTC))
	}
	if err != nil {
		return journal.Dataf("local: the PID record's startedAtUtc %q is not a valid timestamp", record.StartedAtUTC)
	}
	if info.StartTime.IsZero() {
		return journal.Refusalf("local: refusing to stop PID %d: the process start time is unavailable, so PID reuse cannot be ruled out", record.PID)
	}
	difference := info.StartTime.Sub(recordedStart)
	if difference < 0 {
		difference = -difference
	}
	if difference > StopStartTimeTolerance {
		return journal.Refusalf("local: refusing to stop PID %d: its start time does not match the record (possible PID reuse)", record.PID)
	}
	return nil
}

// WaitProcessGone waits for a PID to disappear from the inspector's view.
func WaitProcessGone(inspector ProcessInspector, pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := inspector.Inspect(pid); err != nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// configureCommand applies platform spawn attributes (hidden window on Windows,
// process group on Linux) so the sidecar is a well-behaved child and the tree
// kill can reach it.
func configureCommand(command *exec.Cmd) { configureCommandPlatform(command) }

// wrapSpawnError formats a spawn failure without leaking the full command line.
func wrapSpawnError(exe string, err error) error {
	return fmt.Errorf("local: start %s: %w", filepath.Base(exe), err)
}
