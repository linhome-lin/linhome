package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// stringList is a repeatable string flag.
type stringList []string

// String renders the collected values for flag help output.
func (s *stringList) String() string { return strings.Join(*s, ",") }

// Set appends one flag occurrence.
func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

// config is one shell invocation.
type config struct {
	dsh            string
	dshArgs        []string
	home           string
	profile        string
	cwd            string
	session        string
	once           string
	permissionMode string
	approvalPolicy string
	addDirs        []string
	timeout        time.Duration
	thinking       bool
	verbose        bool
	raw            bool
}

// parseFlags parses the shell's command line. The headless profile is the only
// implemented backend; ACP and SDK serve a persistent protocol the client does
// not speak yet.
func parseFlags(args []string, errOut io.Writer) (config, error) {
	cfg := config{
		dsh:     envOr("DSH_BIN", "dsh"),
		profile: "headless",
	}
	fs := flag.NewFlagSet("dsh-shell", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&cfg.dsh, "dsh", cfg.dsh, "dsh launcher executable; env DSH_BIN or a path, default \"dsh\"")
	fs.Var((*stringList)(&cfg.dshArgs), "dsh-arg", "extra leading launcher argument, e.g. a bin.js path when -dsh is node (repeatable)")
	fs.StringVar(&cfg.home, "home", "", "DSH_HOME for the child; keeps sessions inside a portable home")
	fs.StringVar(&cfg.profile, "profile", cfg.profile, "composed profile; only \"headless\" is implemented")
	fs.StringVar(&cfg.cwd, "cwd", "", "working directory for the run and for session adoption (default: process cwd)")
	fs.StringVar(&cfg.session, "session", "", "existing session id to resume")
	fs.StringVar(&cfg.once, "once", "", "run one task and exit instead of an interactive loop")
	fs.StringVar(&cfg.permissionMode, "permission-mode", "", "pass --permission-mode to the headless app")
	fs.StringVar(&cfg.approvalPolicy, "approval-policy", "", "pass --approval-policy to the headless app (ask|never)")
	fs.Var((*stringList)(&cfg.addDirs), "add-dir", "pass --add-dir to the headless app (repeatable)")
	fs.DurationVar(&cfg.timeout, "timeout", 0, "per-turn deadline; 0 waits indefinitely")
	fs.BoolVar(&cfg.thinking, "thinking", false, "print committed reasoning text")
	fs.BoolVar(&cfg.verbose, "verbose", false, "print status events and unknown event kinds")
	fs.BoolVar(&cfg.raw, "raw", false, "echo raw NDJSON event lines to stderr")
	fs.Usage = func() {
		fmt.Fprint(errOut, `dsh-shell - native terminal client for Linhome (DeepSeek Harness)

Runs the composed headless profile as a child process and renders its
newline-delimited JSON events. No browser, Electron, or WebView; no listening port.

Usage:
  dsh-shell                    interactive chat loop
  dsh-shell -once "run tests"  one turn, then exit
  dsh-shell -session session-… continue an existing session (same -cwd required)

Assistant text goes to stdout; session identity, tool activity, and diagnostics
go to stderr. Ctrl+C cancels the current turn; /quit exits; /help lists commands.

A portable kit has no dsh on PATH; point the shell at the kit runtime:
  dsh-shell -dsh <kit>\runtime\node.exe -dsh-arg <kit>\app\apps\cli\lib\bin.js -home <kit>\home

Options:
`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if fs.NArg() > 0 {
		return cfg, fmt.Errorf("unexpected argument %q: pass the task with -once or on stdin", fs.Args()[0])
	}
	if cfg.profile != "headless" {
		return cfg, fmt.Errorf("profile %q is not implemented: this client speaks the headless --json stream", cfg.profile)
	}
	if cfg.timeout < 0 {
		return cfg, errors.New("-timeout must not be negative")
	}
	return cfg, nil
}

// envOr reads an environment variable, falling back to value when empty.
func envOr(name, value string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return value
}

// main runs the shell and maps its result to an exit code.
func main() {
	cfg, err := parseFlags(os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, "dsh-shell:", err)
		os.Exit(2)
	}
	os.Exit(run(cfg, os.Stdin, os.Stdout, os.Stderr))
}

// run drives either one turn or the interactive loop. stdin, stdout, and stderr
// are injected so tests can exercise the whole shell without a terminal.
func run(cfg config, stdin io.Reader, stdout, stderr io.Writer) int {
	if cfg.cwd != "" {
		abs, err := filepath.Abs(cfg.cwd)
		if err != nil {
			fmt.Fprintf(stderr, "dsh-shell: -cwd: %v\n", err)
			return 2
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			fmt.Fprintf(stderr, "dsh-shell: -cwd %q is not a directory\n", cfg.cwd)
			return 2
		}
		cfg.cwd = abs
	}
	launcher, err := resolveLauncher(cfg.dsh)
	if err != nil {
		fmt.Fprintln(stderr, "dsh-shell:", err)
		return 1
	}
	cfg.dsh = launcher

	ui := newRunUI(stdout, stderr, cfg.thinking, cfg.verbose, cfg.raw)
	ctx, cancelAll := context.WithCancel(context.Background())
	defer cancelAll()

	var turnMu sync.Mutex
	var turnCancel context.CancelFunc
	setTurnCancel := func(cancel context.CancelFunc) {
		turnMu.Lock()
		turnCancel = cancel
		turnMu.Unlock()
	}
	var interrupts atomic.Int32
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)
	stopSignals := make(chan struct{})
	defer close(stopSignals)
	go func() {
		for {
			select {
			case <-stopSignals:
				return
			case <-sigCh:
				turnMu.Lock()
				cancel := turnCancel
				turnMu.Unlock()
				if interrupts.Add(1) == 1 && cancel != nil {
					cancel()
					fmt.Fprintln(stderr, "\n^C cancelling turn (press again to quit)")
					continue
				}
				fmt.Fprintln(stderr, "\n^C quit")
				os.Exit(130)
			}
		}
	}()

	// runOne executes one headless turn and reports (result, exit code).
	runOne := func(task, sessionID string) (*turnResult, int) {
		interrupts.Store(0)
		var turnCtx context.Context
		var cancel context.CancelFunc
		if cfg.timeout > 0 {
			turnCtx, cancel = context.WithTimeout(ctx, cfg.timeout)
		} else {
			turnCtx, cancel = context.WithCancel(ctx)
		}
		setTurnCancel(cancel)
		res, err := runTurn(turnCtx, turnOptions{
			launcher:       cfg.dsh,
			launcherArgs:   cfg.dshArgs,
			home:           cfg.home,
			profile:        cfg.profile,
			cwd:            cfg.cwd,
			sessionID:      sessionID,
			permissionMode: cfg.permissionMode,
			approvalPolicy: cfg.approvalPolicy,
			addDirs:        cfg.addDirs,
			task:           task,
			ui:             ui,
		})
		setTurnCancel(nil)
		timedOut := cfg.timeout > 0 && errors.Is(turnCtx.Err(), context.DeadlineExceeded)
		cancel()
		if err != nil {
			fmt.Fprintln(stderr, "dsh-shell:", err)
			return nil, 1
		}
		if res.Cancelled {
			if timedOut {
				fmt.Fprintf(stderr, "dsh-shell: turn timed out after %s\n", cfg.timeout)
				return res, 1
			}
			if interrupts.Load() > 0 {
				return res, 130
			}
			return res, 1
		}
		if !res.succeeded() {
			fmt.Fprintf(stderr, "dsh-shell: %s (exit %d)\n", res.describeFailure(), res.ExitCode)
			return res, 1
		}
		return res, 0
	}

	if cfg.once != "" {
		res, code := runOne(cfg.once, cfg.session)
		if res != nil && res.SessionID != "" && cfg.verbose {
			fmt.Fprintf(stderr, "dsh-shell: session %s\n", res.SessionID)
		}
		return code
	}

	cwd, _ := os.Getwd()
	if cfg.cwd != "" {
		cwd = cfg.cwd
	}
	fmt.Fprintln(stderr, "dsh-shell - native terminal client (headless backend)")
	fmt.Fprintf(stderr, "launcher: %s\n", cfg.dsh)
	if cfg.home != "" {
		fmt.Fprintf(stderr, "home: %s\n", cfg.home)
	}
	fmt.Fprintf(stderr, "cwd: %s\n", cwd)
	if cfg.session != "" {
		fmt.Fprintf(stderr, "resuming session: %s\n", cfg.session)
	} else {
		fmt.Fprintln(stderr, "session: new")
	}
	if cfg.permissionMode != "" {
		fmt.Fprintf(stderr, "permission mode: %s\n", cfg.permissionMode)
	}
	fmt.Fprintln(stderr, "Ctrl+C cancels the current turn; /quit exits; /help lists commands")

	sessionID := cfg.session
	reader := bufio.NewReaderSize(stdin, 4096)
	for {
		fmt.Fprint(stderr, "you> ")
		line, readErr := reader.ReadString('\n')
		line = strings.TrimSpace(line)
		if line == "" {
			if readErr != nil {
				break
			}
			continue
		}
		if strings.HasPrefix(line, "/") {
			switch strings.ToLower(line) {
			case "/quit", "/exit":
				return 0
			case "/session":
				if sessionID == "" {
					fmt.Fprintln(stderr, "dsh-shell: no session yet")
				} else {
					fmt.Fprintln(stderr, sessionID)
				}
			case "/help":
				fmt.Fprintln(stderr, loopHelp)
			default:
				fmt.Fprintf(stderr, "dsh-shell: unknown command %q (try /help)\n", line)
			}
			if readErr != nil {
				break
			}
			continue
		}
		res, code := runOne(line, sessionID)
		if res != nil && res.SessionID != "" {
			sessionID = res.SessionID
		}
		if res == nil {
			return code
		}
		if readErr != nil {
			break
		}
	}
	return 0
}

// loopHelp documents the interactive slash commands.
const loopHelp = `/quit, /exit  end the shell
/session      print the session id to resume later
/help         show this help
any other line is sent as a user turn to the headless run`

// resolveLauncher turns the configured launcher name into something executable.
func resolveLauncher(name string) (string, error) {
	if name == "" {
		return "", errors.New("no dsh launcher configured")
	}
	if filepath.IsAbs(name) || strings.ContainsAny(name, `/\`) {
		if _, err := os.Stat(name); err != nil {
			return "", fmt.Errorf("dsh launcher %q: %w", name, err)
		}
		return name, nil
	}
	path, err := exec.LookPath(name)
	if err == nil {
		return path, nil
	}
	return "", fmt.Errorf("dsh launcher %q not found on PATH: install DeepSeek Harness, pass -dsh <path>, set DSH_BIN, or in a portable kit use -dsh <kit>\\runtime\\node.exe -dsh-arg <kit>\\app\\apps\\cli\\lib\\bin.js", name)
}
