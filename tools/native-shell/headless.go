package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// turnOptions is one invocation of the composed headless profile.
type turnOptions struct {
	launcher       string
	launcherArgs   []string
	home           string
	profile        string
	cwd            string
	sessionID      string
	permissionMode string
	approvalPolicy string
	addDirs        []string
	task           string
	ui             *runUI
}

// turnResult is what one headless invocation reported.
type turnResult struct {
	SessionID string
	FinalText string
	Reason    *reason
	SawFinal  bool
	ExitCode  int
	Stderr    string
	Cancelled bool
	Malformed int
}

// succeeded reports whether the run completed a turn. The headless runner
// documents that exit zero alone is not the whole contract: a supervisor must
// also see a terminal `final` event with a completed reason.
func (r *turnResult) succeeded() bool {
	return r != nil && !r.Cancelled && r.ExitCode == 0 && r.SawFinal &&
		r.Reason != nil && r.Reason.Kind == "completed"
}

// describeFailure names why a run is not a completed turn.
func (r *turnResult) describeFailure() string {
	switch {
	case r == nil:
		return "no run"
	case r.Cancelled:
		return "turn cancelled"
	case !r.SawFinal:
		return fmt.Sprintf("run exited %d without a final event", r.ExitCode)
	default:
		return "turn " + r.Reason.describe()
	}
}

// headlessArgs builds the application arguments for one one-shot run. The task
// travels on stdin (`-`) so arbitrary prompt text cannot be mistaken for a
// launcher or app option.
func headlessArgs(opt turnOptions) []string {
	args := []string{"--profile", firstNonEmpty(opt.profile, "headless"), "--json"}
	if opt.sessionID != "" {
		args = append(args, "--session-id", opt.sessionID)
	}
	if opt.permissionMode != "" {
		args = append(args, "--permission-mode", opt.permissionMode)
	}
	if opt.approvalPolicy != "" {
		args = append(args, "--approval-policy", opt.approvalPolicy)
	}
	for _, dir := range opt.addDirs {
		args = append(args, "--add-dir", dir)
	}
	return append(args, "-")
}

// runTurn starts one `dsh --profile headless --json` child, feeds it the task,
// and consumes the projected event stream. Cancelling ctx kills the child
// process tree and reports a cancelled turn rather than an error.
func runTurn(ctx context.Context, opt turnOptions) (*turnResult, error) {
	cmd, err := newCommand(ctx, opt, headlessArgs(opt))
	if err != nil {
		return nil, err
	}
	if opt.cwd != "" {
		cmd.Dir = opt.cwd
	}
	cmd.Env = childEnv(opt.home)
	cmd.Stdin = strings.NewReader(opt.task + "\n")

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("stderr pipe: %w", err)
	}
	configureProcess(cmd)
	cmd.Cancel = func() error { return killTree(cmd.Process) }
	cmd.WaitDelay = 5 * time.Second

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("launch %s: %w", opt.launcher, err)
	}

	res := &turnResult{}
	var stderrBuf strings.Builder
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		reader := bufio.NewReader(stderr)
		for {
			line, readErr := reader.ReadString('\n')
			if line != "" {
				stderrBuf.WriteString(line)
				if opt.ui != nil && strings.TrimSpace(line) != "" {
					opt.ui.childStderr(line)
				}
			}
			if readErr != nil {
				return
			}
		}
	}()

	reader := bufio.NewReaderSize(stdout, 64*1024)
	for {
		line, readErr := reader.ReadString('\n')
		if line != "" {
			res.consume(line, opt)
		}
		if readErr != nil {
			break
		}
	}
	<-stderrDone
	waitErr := cmd.Wait()
	res.Stderr = stderrBuf.String()
	res.Cancelled = ctx.Err() != nil
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else if !res.Cancelled {
			return nil, fmt.Errorf("run %s: %w", opt.launcher, waitErr)
		}
	}
	if opt.ui != nil {
		opt.ui.finishTurn()
	}
	return res, nil
}

// consume decodes and renders one projected line and records terminal facts.
func (r *turnResult) consume(line string, opt turnOptions) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if opt.ui != nil && opt.ui.raw {
		opt.ui.activity("<< %s", truncateRunes(line, 4000))
	}
	ev, err := parseEventLine(line)
	if err != nil {
		r.Malformed++
		if opt.ui != nil && r.Malformed == 1 {
			opt.ui.activity("! ignored malformed event line: %s", truncateRunes(line, 160))
		}
		return
	}
	if ev.SessionID != "" {
		r.SessionID = ev.SessionID
	}
	if opt.ui != nil {
		opt.ui.event(ev)
	}
	if ev.Type == "final" {
		r.SawFinal = true
		r.FinalText = ev.Text
		r.Reason = ev.Reason
	}
}

// newCommand builds the process for one run, wrapping a Windows `.cmd`/`.bat`
// launcher in the command interpreter because CreateProcess cannot start batch
// files directly. `dsh` installed by npm is a `.cmd` shim.
func newCommand(ctx context.Context, opt turnOptions, args []string) (*exec.Cmd, error) {
	if opt.launcher == "" {
		return nil, errors.New("no dsh launcher configured")
	}
	if runtime.GOOS == "windows" && isBatchFile(opt.launcher) {
		comspec := os.Getenv("COMSPEC")
		if comspec == "" {
			comspec = "cmd.exe"
		}
		line := cmdLine(opt.launcher, append(opt.launcherArgs, args...))
		wrapped := batchCommand(ctx, comspec, line)
		if wrapped == nil {
			return nil, errors.New("batch launcher is only supported on Windows")
		}
		return wrapped, nil
	}
	full := append(append([]string{}, opt.launcherArgs...), args...)
	return exec.CommandContext(ctx, opt.launcher, full...), nil
}

// isBatchFile reports whether path names a Windows batch file.
func isBatchFile(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")
}

// cmdLine builds the quoted command line handed to `cmd.exe /s /c`. The whole
// line is wrapped in one quote pair: cmd.exe strips that pair, and a launcher
// path containing spaces keeps its own quotes around the executable.
func cmdLine(exe string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, cmdQuote(exe))
	for _, arg := range args {
		parts = append(parts, cmdQuote(arg))
	}
	return `"` + strings.Join(parts, " ") + `"`
}

// cmdQuote quotes one token for a cmd.exe command line. Argument values this
// shell forwards are paths, session ids, and preset names; tokens containing no
// whitespace or cmd metacharacter stay bare.
func cmdQuote(token string) string {
	if token == "" {
		return `""`
	}
	if !strings.ContainsAny(token, " \t\"&|<>^()%!") {
		return token
	}
	return `"` + strings.ReplaceAll(token, `"`, `\"`) + `"`
}

// childEnv returns the environment for the launcher, overriding DSH_HOME when
// the shell was given one so the child reads the same portable home the caller
// selected.
func childEnv(home string) []string {
	env := os.Environ()
	if home == "" {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		key, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(key, "DSH_HOME") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "DSH_HOME="+home)
}
