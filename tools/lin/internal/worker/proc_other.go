//go:build !windows

package worker

import (
	"os/exec"
	"syscall"
)

// configureWorkerCommand puts the worker in its own process group so a
// home-side tree kill (kill -pid) reaches the worker and every descendant that
// did not create a new session or process group.
func configureWorkerCommand(command *exec.Cmd) {
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{}
	}
	command.SysProcAttr.Setpgid = true
}

// configureChildCommand leaves the harness in the worker's process group: the
// home's tree kill then covers both the worker and its harness. The worker's own
// early kill of an over-budget harness targets the harness PID directly.
func configureChildCommand(command *exec.Cmd) {}
