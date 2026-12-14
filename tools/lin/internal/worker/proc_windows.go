//go:build windows

package worker

import (
	"os/exec"
	"syscall"
)

// configureWorkerCommand hides the worker console window and keeps the worker
// as a normal child process. Windows tree kills walk parent/child relationships
// (taskkill /T), so no job object is needed for the prototype.
func configureWorkerCommand(command *exec.Cmd) {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.HideWindow = true
}

// configureChildCommand hides the harness console window. The harness stays in
// the worker's process tree so a home-side tree kill reaches it.
func configureChildCommand(command *exec.Cmd) {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.HideWindow = true
}
