package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMain doubles as the fake `dsh` launcher: when DSH_SHELL_TEST_HELPER is
// set, this test binary behaves like `dsh --profile headless --json`. The child
// is the test binary itself, so the tests stay offline and spend no API budget.
func TestMain(m *testing.M) {
	if os.Getenv("DSH_SHELL_TEST_HELPER") == "1" {
		os.Exit(fakeDshMain())
	}
	os.Exit(m.Run())
}

// fakeRecord is one invocation recorded by the fake launcher.
type fakeRecord struct {
	Args  []string `json:"args"`
	Stdin string   `json:"stdin"`
}

// fakeDshMain is the fake `dsh --profile headless --json` implementation.
func fakeDshMain() int {
	args := os.Args[1:]
	stdin, _ := io.ReadAll(os.Stdin)
	task := strings.TrimSpace(string(stdin))
	mode := os.Getenv("FAKE_DSH_MODE")
	if mode == "" {
		mode = "ok"
	}
	const sessionID = "session-fake-1"

	if !hasFlag(args, "--json") || !hasFlagValue(args, "--profile", "headless") ||
		len(args) == 0 || args[len(args)-1] != "-" {
		fmt.Fprintf(os.Stderr, "fake dsh: unsupported argv %v\n", args)
		return 2
	}
	if file := os.Getenv("FAKE_DSH_ARGS_FILE"); file != "" {
		record, err := json.Marshal(fakeRecord{Args: args, Stdin: string(stdin)})
		if err != nil {
			fmt.Fprintln(os.Stderr, "fake dsh:", err)
			return 2
		}
		handle, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			fmt.Fprintln(os.Stderr, "fake dsh:", err)
			return 2
		}
		if _, err := handle.Write(append(record, '\n')); err != nil {
			fmt.Fprintln(os.Stderr, "fake dsh:", err)
		}
		handle.Close()
	}

	w := bufio.NewWriter(os.Stdout)
	emitEvent(w, map[string]any{"type": "session", "sessionId": sessionID, "cwd": "."})
	emitEvent(w, map[string]any{"type": "status", "phase": "turn_start", "turn": 1})
	emitEvent(w, map[string]any{"type": "status", "phase": "step_start", "turn": 1, "step": 1})
	emitEvent(w, map[string]any{"type": "thinking", "text": "thinking about " + task})
	switch mode {
	case "hang":
		time.Sleep(30 * time.Second)
		return 0
	case "fail":
		emitEvent(w, map[string]any{"type": "error", "message": "fake failure"})
		return 1
	case "diagnostic":
		fmt.Fprintln(os.Stderr, "dsh: fake diagnostic")
	case "badjson":
		fmt.Fprintln(w, "{this is not json")
		w.Flush()
	}

	emitEvent(w, map[string]any{"type": "tool_call", "callId": "call-1", "tool": "read", "input": map[string]string{"path": "a.txt"}})
	emitEvent(w, map[string]any{"type": "tool_result", "callId": "call-1", "status": "completed", "result": "ok"})

	switch mode {
	case "truncated":
		emitEvent(w, map[string]any{"type": "text", "text": "part one", "truncated": true})
		return fakeFinal(w, sessionID, "part one / part two")
	case "ansi":
		emitEvent(w, map[string]any{"type": "text", "text": "safe \x1b[31mred\x1b[0m"})
		return fakeFinal(w, sessionID, "safe \x1b[31mred\x1b[0m")
	default:
		answer := "echo: " + task
		emitEvent(w, map[string]any{"type": "text", "text": answer})
		return fakeFinal(w, sessionID, answer)
	}
}

// emitEvent writes one NDJSON record and flushes it, so the parent can consume
// it before the child exits.
func emitEvent(w *bufio.Writer, value map[string]any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return
	}
	fmt.Fprintln(w, string(encoded))
	w.Flush()
}

// fakeFinal emits the completed turn's terminal projection.
func fakeFinal(w *bufio.Writer, sessionID, text string) int {
	completed := map[string]any{"kind": "completed"}
	emitEvent(w, map[string]any{"type": "status", "phase": "turn_end", "turn": 1, "reason": completed})
	emitEvent(w, map[string]any{"type": "final", "sessionId": sessionID, "reason": completed, "text": text})
	return 0
}

// hasFlag reports whether args contains name.
func hasFlag(args []string, name string) bool {
	for _, arg := range args {
		if arg == name {
			return true
		}
	}
	return false
}

// hasFlagValue reports whether args contains name immediately followed by value.
func hasFlagValue(args []string, name, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name && args[i+1] == value {
			return true
		}
	}
	return false
}

// helperConfig points the shell at this test binary acting as the fake launcher.
func helperConfig(t *testing.T, mode string) config {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	t.Setenv("DSH_SHELL_TEST_HELPER", "1")
	t.Setenv("FAKE_DSH_MODE", mode)
	return config{dsh: executable, profile: "headless"}
}

// runShell executes the shell against in-memory streams.
func runShell(t *testing.T, cfg config, stdin string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(cfg, strings.NewReader(stdin), &out, &errOut)
	return out.String(), errOut.String(), code
}

// readFakeRecords reads the invocation records the fake launcher appended.
func readFakeRecords(t *testing.T, file string) []fakeRecord {
	t.Helper()
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read fake records: %v", err)
	}
	var records []fakeRecord
	for _, line := range strings.Split(strings.TrimSpace(string(content)), "\n") {
		if line == "" {
			continue
		}
		var record fakeRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode fake record %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

// TestRunOnceSuccess walks one turn through argv, stdin, stdout, and stderr.
func TestRunOnceSuccess(t *testing.T) {
	cfg := helperConfig(t, "ok")
	argFile := filepath.Join(t.TempDir(), "args.jsonl")
	t.Setenv("FAKE_DSH_ARGS_FILE", argFile)
	cfg.once = "hello world"

	out, errOut, code := runShell(t, cfg, "")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, errOut)
	}
	if out != "echo: hello world\n" {
		t.Fatalf("stdout = %q", out)
	}
	for _, want := range []string{"session: session-fake-1", "[tool] read", "[tool] read -> completed ok"} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr missing %q:\n%s", want, errOut)
		}
	}
	records := readFakeRecords(t, argFile)
	if len(records) != 1 {
		t.Fatalf("fake invocations = %d, want 1", len(records))
	}
	if !hasFlag(records[0].Args, "--json") || !hasFlagValue(records[0].Args, "--profile", "headless") {
		t.Fatalf("args = %v, want --profile headless --json", records[0].Args)
	}
	if records[0].Args[len(records[0].Args)-1] != "-" {
		t.Fatalf("args = %v, want the task on stdin", records[0].Args)
	}
	if records[0].Stdin != "hello world\n" {
		t.Fatalf("stdin = %q", records[0].Stdin)
	}
}

// TestChatLoopReusesSession proves the second turn resumes the first turn's
// session id, which is how the one-shot headless runner maintains a chat.
func TestChatLoopReusesSession(t *testing.T) {
	cfg := helperConfig(t, "ok")
	argFile := filepath.Join(t.TempDir(), "args.jsonl")
	t.Setenv("FAKE_DSH_ARGS_FILE", argFile)
	cfg.cwd = t.TempDir()

	out, errOut, code := runShell(t, cfg, "first\nsecond\n/quit\n")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, errOut)
	}
	if out != "echo: first\necho: second\n" {
		t.Fatalf("stdout = %q", out)
	}
	records := readFakeRecords(t, argFile)
	if len(records) != 2 {
		t.Fatalf("fake invocations = %d, want 2", len(records))
	}
	if hasFlag(records[0].Args, "--session-id") {
		t.Fatalf("first turn unexpectedly resumed: %v", records[0].Args)
	}
	if !hasFlagValue(records[1].Args, "--session-id", "session-fake-1") {
		t.Fatalf("second turn args = %v, want --session-id session-fake-1", records[1].Args)
	}
	if records[1].Stdin != "second\n" {
		t.Fatalf("second turn stdin = %q", records[1].Stdin)
	}
}

// TestThinkingFlag checks reasoning is opt-in.
func TestThinkingFlag(t *testing.T) {
	cfg := helperConfig(t, "ok")
	cfg.once = "think"
	_, quiet, code := runShell(t, cfg, "")
	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if strings.Contains(quiet, "[thinking]") {
		t.Fatalf("thinking printed without the flag:\n%s", quiet)
	}

	cfg = helperConfig(t, "ok")
	cfg.once = "think"
	cfg.thinking = true
	_, loud, code := runShell(t, cfg, "")
	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if !strings.Contains(loud, "[thinking] thinking about think") {
		t.Fatalf("thinking missing:\n%s", loud)
	}
}

// TestVerboseStatus checks the opt-in status rendering.
func TestVerboseStatus(t *testing.T) {
	cfg := helperConfig(t, "ok")
	cfg.once = "status"
	cfg.verbose = true
	_, errOut, code := runShell(t, cfg, "")
	if code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if !strings.Contains(errOut, "status: phase=turn_start") {
		t.Fatalf("status events missing:\n%s", errOut)
	}
}

// TestFailedTurn checks a non-completed run reports the failure and exits 1.
func TestFailedTurn(t *testing.T) {
	cfg := helperConfig(t, "fail")
	cfg.once = "fail"
	out, errOut, code := runShell(t, cfg, "")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr:\n%s", code, errOut)
	}
	if out != "" {
		t.Fatalf("stdout = %q, want no answer", out)
	}
	for _, want := range []string{"[error] fake failure", "without a final event"} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr missing %q:\n%s", want, errOut)
		}
	}
}

// TestTimeoutKillsChild checks the per-turn deadline terminates the process
// tree and reports a timeout instead of hanging.
func TestTimeoutKillsChild(t *testing.T) {
	cfg := helperConfig(t, "hang")
	cfg.once = "hang"
	cfg.timeout = 300 * time.Millisecond
	started := time.Now()
	_, errOut, code := runShell(t, cfg, "")
	elapsed := time.Since(started)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr:\n%s", code, errOut)
	}
	if elapsed > 20*time.Second {
		t.Fatalf("timeout took %s, child tree was not terminated", elapsed)
	}
	if !strings.Contains(errOut, "turn timed out after 300ms") {
		t.Fatalf("stderr missing timeout report:\n%s", errOut)
	}
}

// TestMalformedLineTolerated checks one bad record does not abort the stream.
func TestMalformedLineTolerated(t *testing.T) {
	cfg := helperConfig(t, "badjson")
	cfg.once = "bad"
	out, errOut, code := runShell(t, cfg, "")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, errOut)
	}
	if out != "echo: bad\n" {
		t.Fatalf("stdout = %q", out)
	}
	if !strings.Contains(errOut, "ignored malformed event line") {
		t.Fatalf("stderr missing malformed report:\n%s", errOut)
	}
}

// TestTruncatedAnswerIsLossless checks the final event restores a cut answer.
func TestTruncatedAnswerIsLossless(t *testing.T) {
	cfg := helperConfig(t, "truncated")
	cfg.once = "truncate"
	out, errOut, code := runShell(t, cfg, "")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, errOut)
	}
	if !strings.Contains(out, "part two") {
		t.Fatalf("stdout = %q, want the lossless final text", out)
	}
}

// TestANSIEscapeIsStripped checks model output cannot drive the terminal.
func TestANSIEscapeIsStripped(t *testing.T) {
	cfg := helperConfig(t, "ansi")
	cfg.once = "ansi"
	out, errOut, code := runShell(t, cfg, "")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, errOut)
	}
	if strings.ContainsRune(out, '\x1b') {
		t.Fatalf("stdout carries an escape byte: %q", out)
	}
	if !strings.Contains(out, "safe") {
		t.Fatalf("stdout = %q", out)
	}
}

// TestChildStderrForwarded checks launcher diagnostics reach the user.
func TestChildStderrForwarded(t *testing.T) {
	cfg := helperConfig(t, "diagnostic")
	cfg.once = "diag"
	_, errOut, code := runShell(t, cfg, "")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, errOut)
	}
	if !strings.Contains(errOut, "! dsh: fake diagnostic") {
		t.Fatalf("child stderr missing:\n%s", errOut)
	}
}

// TestWindowsBatchLauncher checks a `.cmd` launcher is wrapped for CreateProcess.
func TestWindowsBatchLauncher(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cmd.exe shim handling is Windows-only")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := t.TempDir()
	shim := filepath.Join(dir, "dsh.cmd")
	script := "@echo off\r\n\"" + executable + "\" %*\r\n"
	if err := os.WriteFile(shim, []byte(script), 0o600); err != nil {
		t.Fatalf("write shim: %v", err)
	}
	t.Setenv("DSH_SHELL_TEST_HELPER", "1")
	t.Setenv("FAKE_DSH_MODE", "ok")
	cfg := config{dsh: shim, profile: "headless", once: "batch"}
	out, errOut, code := runShell(t, cfg, "")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, errOut)
	}
	if out != "echo: batch\n" {
		t.Fatalf("stdout = %q", out)
	}
}

// TestMissingLauncher checks the prerequisite failure is reported before use.
func TestMissingLauncher(t *testing.T) {
	cfg := config{dsh: filepath.Join(t.TempDir(), "missing-dsh"), profile: "headless", once: "x"}
	_, errOut, code := runShell(t, cfg, "")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(errOut, "dsh launcher") {
		t.Fatalf("stderr = %q", errOut)
	}
}

// TestParseFlags covers defaults, repeatable options, and rejected values.
func TestParseFlags(t *testing.T) {
	t.Setenv("DSH_BIN", `C:\tools\dsh.cmd`)
	cfg, err := parseFlags(nil, io.Discard)
	if err != nil {
		t.Fatalf("parseFlags(nil): %v", err)
	}
	if cfg.dsh != `C:\tools\dsh.cmd` || cfg.profile != "headless" {
		t.Fatalf("defaults = %+v", cfg)
	}

	cfg, err = parseFlags([]string{
		"-dsh-arg", "bin.js", "-dsh-arg", "--enable-source",
		"-add-dir", "a", "-add-dir", "b",
		"-permission-mode", "workspace-write", "-approval-policy", "never",
	}, io.Discard)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	if len(cfg.dshArgs) != 2 || cfg.dshArgs[0] != "bin.js" || cfg.dshArgs[1] != "--enable-source" {
		t.Fatalf("dshArgs = %v", cfg.dshArgs)
	}
	if len(cfg.addDirs) != 2 || cfg.addDirs[0] != "a" || cfg.addDirs[1] != "b" {
		t.Fatalf("addDirs = %v", cfg.addDirs)
	}
	if cfg.permissionMode != "workspace-write" || cfg.approvalPolicy != "never" {
		t.Fatalf("policy flags = %+v", cfg)
	}

	if _, err := parseFlags([]string{"-profile", "web"}, io.Discard); err == nil {
		t.Fatal("expected an error for an unimplemented profile")
	}
	if _, err := parseFlags([]string{"stray-task"}, io.Discard); err == nil {
		t.Fatal("expected an error for a stray positional argument")
	}
	if _, err := parseFlags([]string{"-timeout", "-1s"}, io.Discard); err == nil {
		t.Fatal("expected an error for a negative timeout")
	}
	if _, err := parseFlags([]string{"-h"}, io.Discard); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseFlags(-h) error = %v, want flag.ErrHelp", err)
	}
}

// TestHeadlessArgs pins the app-argument contract this shell relies on.
func TestHeadlessArgs(t *testing.T) {
	args := headlessArgs(turnOptions{
		profile:        "headless",
		sessionID:      "session-1",
		permissionMode: "workspace-write",
		approvalPolicy: "never",
		addDirs:        []string{"C:\\repo\\.git", "C:\\repo"},
	})
	want := []string{
		"--profile", "headless", "--json",
		"--session-id", "session-1",
		"--permission-mode", "workspace-write",
		"--approval-policy", "never",
		"--add-dir", "C:\\repo\\.git", "--add-dir", "C:\\repo",
		"-",
	}
	if len(args) != len(want) {
		t.Fatalf("args = %v, want %v", args, want)
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("args[%d] = %q, want %q (all: %v)", i, args[i], want[i], args)
		}
	}
}

// TestCmdLine pins the cmd.exe wrapping used for a `.cmd` launcher.
func TestCmdLine(t *testing.T) {
	line := cmdLine(`C:\path with space\dsh.cmd`, []string{"--profile", "headless", "--json", "-"})
	want := `""C:\path with space\dsh.cmd" --profile headless --json -"`
	if line != want {
		t.Fatalf("cmdLine = %q, want %q", line, want)
	}
	line = cmdLine(`C:\tools\dsh.cmd`, nil)
	if line != `"C:\tools\dsh.cmd"` {
		t.Fatalf("cmdLine = %q", line)
	}
}
