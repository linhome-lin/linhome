package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	defaultShellTimeout = 60 * time.Second
	maxShellTimeout     = 300 * time.Second
)

// shellProgram is the discovered shell used to execute approved commands.
type shellProgram struct {
	executable string
	// commandFlag is "-Command" for PowerShell, "-c" for POSIX sh.
	commandFlag string
}

func detectShell() (shellProgram, error) {
	for _, candidate := range []string{"pwsh", "powershell.exe", "powershell"} {
		if resolved, err := exec.LookPath(candidate); err == nil {
			return shellProgram{executable: resolved, commandFlag: "-Command"}, nil
		}
	}
	if runtime.GOOS != "windows" {
		for _, candidate := range []string{"sh", "bash"} {
			if resolved, err := exec.LookPath(candidate); err == nil {
				return shellProgram{executable: resolved, commandFlag: "-c"}, nil
			}
		}
	}
	return shellProgram{}, fmt.Errorf("tools: no PowerShell (pwsh/powershell) shell found on PATH; the pwsh tool is unavailable")
}

func (registry *Registry) pwsh(ctx context.Context, args map[string]json.RawMessage) Result {
	command, err := stringArgument(args, "command")
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	}
	timeout := defaultShellTimeout
	if value, present, err := optionalNumberArgument(args, "timeoutMs"); err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	} else if present {
		if value < 1 {
			return failed("InvalidArguments", "INVALID_ARGUMENTS", "timeoutMs must be positive")
		}
		timeout = time.Duration(value) * time.Millisecond
		if timeout > maxShellTimeout {
			timeout = maxShellTimeout
		}
	}
	workdir := registry.workspace
	if requested := optionalStringArgument(args, "workdir"); requested != "" {
		resolved, err := registry.resolvePath(requested)
		if err != nil {
			return failed("PathDenied", "PATH_DENIED", err.Error())
		}
		workdir = resolved
	}
	if info, err := os.Stat(workdir); err != nil || !info.IsDir() {
		return failed("ShellFailed", "SHELL_FAILED", fmt.Sprintf("workdir is not a directory: %s", workdir))
	}
	if err := registry.policy.checkShellCommand(command); err != nil {
		return failed("ApprovalDenied", "APPROVAL_DENIED", err.Error())
	}

	runContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	argv := []string{registry.shell.executable, "-NoProfile", "-NonInteractive"}
	if registry.shell.commandFlag == "-Command" {
		argv = append(argv, "-Command", command)
	} else {
		argv = append(argv, "-c", command)
	}
	process := exec.CommandContext(runContext, argv[0], argv[1:]...)
	process.Dir = workdir
	process.Env = scrubEnvironment(os.Environ())
	var stdout, stderr limitedBuffer
	process.Stdout = &stdout
	process.Stderr = &stderr
	runErr := process.Run()

	exitCode := 0
	timedOut := false
	switch {
	case runErr == nil:
	case errors.Is(runContext.Err(), context.DeadlineExceeded):
		timedOut = true
		exitCode = -1
	case errors.Is(runContext.Err(), context.Canceled):
		return failed("ShellFailed", "SHELL_FAILED", "command was cancelled")
	default:
		var exitError *exec.ExitError
		if errors.As(runErr, &exitError) {
			exitCode = exitError.ExitCode()
		} else {
			return failed("ShellFailed", "SHELL_FAILED", fmt.Sprintf("start shell: %v", runErr))
		}
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "exit code: %d\n", exitCode)
	fmt.Fprintf(&builder, "cwd: %s\n", workdir)
	fmt.Fprintf(&builder, "stdout:\n%s\n", stdout.String())
	fmt.Fprintf(&builder, "stderr:\n%s\n", stderr.String())
	if timedOut {
		fmt.Fprintf(&builder, "timed out after %s\n", timeout)
	}
	return Result{Text: capText(builder.String()), IsError: exitCode != 0}
}

// limitedBuffer keeps at most limit bytes but keeps draining the pipe, so a
// verbose child cannot block on a full pipe or exhaust memory.
type limitedBuffer struct {
	buffer    bytes.Buffer
	truncated bool
}

const maxShellCapture = 256 << 10

func (writer *limitedBuffer) Write(data []byte) (int, error) {
	remaining := maxShellCapture - writer.buffer.Len()
	if remaining <= 0 {
		writer.truncated = true
		return len(data), nil
	}
	if len(data) > remaining {
		writer.buffer.Write(data[:remaining])
		writer.truncated = true
		return len(data), nil
	}
	return writer.buffer.Write(data)
}

func (writer *limitedBuffer) String() string {
	text := writer.buffer.String()
	if writer.truncated {
		text += "\n... output truncated"
	}
	return text
}

// scrubEnvironment removes credentials and harness internals from a tool
// subprocess environment. The model's tool call must not be able to read the
// API key or DSH home state from its own child processes.
func scrubEnvironment(environment []string) []string {
	scrubbed := make([]string, 0, len(environment))
	for _, entry := range environment {
		name, _, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		upper := strings.ToUpper(name)
		switch {
		case upper == "DEEPSEEK_API_KEY",
			strings.Contains(upper, "TOKEN"),
			strings.Contains(upper, "SECRET"),
			strings.Contains(upper, "PASSWORD"),
			strings.Contains(upper, "API_KEY"),
			strings.HasPrefix(upper, "DSH_"),
			strings.HasPrefix(upper, "LIN_"):
			continue
		}
		scrubbed = append(scrubbed, entry)
	}
	return scrubbed
}
