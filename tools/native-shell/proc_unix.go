//go:build !windows

package main

import (
	"context"
	"os"
	"os/exec"
	"syscall"
)

// configureProcess makes the child the leader of its own process group so a
// cancellation terminates the launcher and the runtime descendants it starts.
func configureProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// killTree terminates the child process group, falling back to the single
// process when that group no longer exists.
func killTree(process *os.Process) error {
	if process == nil {
		return nil
	}
	if err := syscall.Kill(-process.Pid, syscall.SIGKILL); err == nil {
		return nil
	}
	return process.Kill()
}

// batchCommand has no meaning off Windows; the caller only reaches it after a
// runtime.GOOS check, so a nil command reports the unsupported case.
func batchCommand(_ context.Context, _, _ string) *exec.Cmd {
	return nil
}
