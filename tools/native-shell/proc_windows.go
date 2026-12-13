//go:build windows

package main

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// configureProcess installs no process-group attributes: Windows process-tree
// termination goes through taskkill in killTree.
func configureProcess(cmd *exec.Cmd) {}

// killTree terminates the launcher process tree. A Windows `dsh` installation
// is a `.cmd` shim that starts node.exe, so killing only the shim would leave
// the runtime holding the pipes; taskkill /T walks the tree. The direct kill is
// the fallback when taskkill is unavailable.
func killTree(process *os.Process) error {
	if process == nil {
		return nil
	}
	killer := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(process.Pid))
	if err := killer.Run(); err == nil {
		return nil
	}
	return process.Kill()
}

// batchCommand builds the cmd.exe process for a batch launcher. CreateProcess
// cannot start a `.cmd` file, and cmd.exe does not follow CommandLineToArgvW
// quoting, so the full command line is supplied verbatim through
// SysProcAttr.CmdLine instead of letting os/exec quote one argument.
func batchCommand(ctx context.Context, comspec, line string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, comspec, "/d", "/s", "/c")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: quoteWindowsToken(comspec) + " /d /s /c " + line,
	}
	return cmd
}

// quoteWindowsToken quotes a path containing whitespace for the raw command line.
func quoteWindowsToken(token string) string {
	if token == "" || !strings.ContainsAny(token, " \t") {
		return token
	}
	return `"` + token + `"`
}
