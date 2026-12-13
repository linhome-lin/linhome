//go:build windows || linux || darwin

// M2 coexistence tests: cross-implementation journal + write-lease drills
// between the Go `lin` journal and the installed DeepSeek Harness.
//
// These tests run only when an installed DSH tree and a Node runtime are
// present (default `C:\Linhome\app` and `C:\Linhome\runtime\node.exe`; override
// with DSH_APP / LINHOME_NODE). They drive the SHIPPED DSH modules through the
// Node harness in tools/m2, on session copies under t.TempDir() only:
//
//   - no live home path is ever opened for writing (tools/m2 refuses one),
//   - no model call or network request is made (the persistence/lease layer
//     needs neither),
//   - nothing under the DSH install or `C:\Linhome\home` is modified.
//
// Without the install the tests skip, so `go test ./...` stays portable and
// offline.
package journal_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
)

const m2Timeout = 90 * time.Second

// m2Harness locates the Node runtime, the shipped DSH install, and tools/m2.
// The test skips (never fails) when any prerequisite is absent.
func m2Harness(t *testing.T) (nodePath, m2Dir, dshApp string) {
	t.Helper()
	_, testFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Skip("cannot locate the test file for the tools/m2 harness")
	}
	m2Dir = filepath.Clean(filepath.Join(filepath.Dir(testFile), "..", "..", "..", "m2"))
	for _, script := range []string{"dsh-reader.mjs", "dsh-lease.mjs", "dsh-persistence.mjs"} {
		if _, err := os.Stat(filepath.Join(m2Dir, script)); err != nil {
			t.Skipf("tools/m2 harness is incomplete (%v)", err)
		}
	}
	nodePath = os.Getenv("LINHOME_NODE")
	if nodePath == "" {
		candidates := []string{"node"}
		if runtime.GOOS == "windows" {
			candidates = append([]string{`C:\Linhome\runtime\node.exe`}, candidates...)
		}
		for _, candidate := range candidates {
			if resolved, err := exec.LookPath(candidate); err == nil {
				nodePath = resolved
				break
			}
		}
	}
	if nodePath == "" {
		t.Skip("node runtime not found; set LINHOME_NODE")
	}
	dshApp = os.Getenv("DSH_APP")
	if dshApp == "" && runtime.GOOS == "windows" {
		dshApp = `C:\Linhome\app`
	}
	if dshApp == "" {
		t.Skip("set DSH_APP to the installed DeepSeek Harness tree")
	}
	persistenceLib := filepath.Join(dshApp, "packages", "session", "session-persistence-jsonl", "lib", "index.js")
	if _, err := os.Stat(persistenceLib); err != nil {
		t.Skipf("installed DSH persistence library not found under %s: %v", dshApp, err)
	}
	t.Setenv("DSH_APP", dshApp)
	return nodePath, m2Dir, dshApp
}

// runNode runs one Node harness command to completion and returns stdout.
func runNode(t *testing.T, nodePath, script string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), m2Timeout)
	defer cancel()
	command := exec.CommandContext(ctx, nodePath, append([]string{script}, args...)...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	if ctx.Err() != nil {
		t.Fatalf("node %s timed out after %s\nstderr: %s", filepath.Base(script), m2Timeout, stderr.String())
	}
	if err != nil {
		return stdout.String(), &nodeError{script: filepath.Base(script), err: err, stderr: stderr.String()}
	}
	return stdout.String(), nil
}

type nodeError struct {
	script string
	err    error
	stderr string
}

func (failure *nodeError) Error() string {
	return "node " + failure.script + " failed: " + failure.err.Error() + "\nstderr: " + failure.stderr
}

// mustContain asserts one substring of the harness output.
func mustContain(t *testing.T, label, output, want string) {
	t.Helper()
	if !strings.Contains(output, want) {
		t.Fatalf("%s: output does not contain %q\n--- output ---\n%s", label, want, output)
	}
}

// resultJSON extracts the `RESULT_JSON=` payload from a harness run.
func resultJSON(t *testing.T, label, output string) map[string]any {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		if !strings.HasPrefix(line, "RESULT_JSON=") {
			continue
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "RESULT_JSON=")), &decoded); err != nil {
			t.Fatalf("%s: RESULT_JSON is not valid JSON: %v", label, err)
		}
		return decoded
	}
	t.Fatalf("%s: no RESULT_JSON line in output\n--- output ---\n%s", label, output)
	return nil
}

// sessionHome creates an isolated workshop home with an absolute workspace.
func sessionHome(t *testing.T) (home, workspace string) {
	t.Helper()
	home = t.TempDir()
	workspace = filepath.Join(home, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	return home, workspace
}

func turnBracket(turn int) []journal.Event {
	return []journal.Event{
		{Type: "turn/start", Data: map[string]any{"turn": turn}},
		{Type: "turn/end", Data: map[string]any{"turn": turn, "reason": map[string]any{"kind": "completed"}}},
	}
}

// TestM2DSHReaderAcceptsLinJournal proves the shipped DSH persistence reader
// loads a journal the Go writer produced, and that the resume-side Session data
// construction (`checkSessionLog`) accepts it. It also exercises the DSH
// write-open path (lease + full re-validation) and appends to the copy, after
// which the Go reader reads the DSH-appended bytes back.
func TestM2DSHReaderAcceptsLinJournal(t *testing.T) {
	nodePath, m2Dir, _ := m2Harness(t)
	home, workspace := sessionHome(t)
	const sessionID = "session-m2-go-reader"
	sessionsRoot := filepath.Join(home, "sessions")

	writer, err := journal.CreateSession(home, journal.SessionHeader{ID: sessionID, Cwd: workspace})
	if err != nil {
		t.Fatalf("create lin session: %v", err)
	}
	if _, err := writer.Append(turnBracket(1)...); err != nil {
		t.Fatalf("append lin turn: %v", err)
	}
	path := writer.Path()
	if err := writer.Close(); err != nil {
		t.Fatalf("close lin writer: %v", err)
	}
	t.Logf("lin journal: %s", path)

	readerScript := filepath.Join(m2Dir, "dsh-reader.mjs")
	output, err := runNode(t, nodePath, readerScript, "reader-check", "--sessions", sessionsRoot, "--id", sessionID)
	if err != nil {
		t.Fatalf("DSH reader rejected the lin journal: %v", err)
	}
	read := resultJSON(t, "reader-check", output)
	if read["ok"] != true || read["sessionModel"] != "checkSessionLog accepted" || read["eventCount"] != float64(2) {
		t.Fatalf("unexpected reader-check result: %v", read)
	}

	// The resume-side writer path: write-open acquires the lease, validates the
	// whole log, appends one turn bracket, and closes.
	output, err = runNode(t, nodePath, readerScript, "write-probe", "--sessions", sessionsRoot, "--id", sessionID)
	if err != nil {
		t.Fatalf("DSH write-open rejected the lin journal: %v", err)
	}
	probe := resultJSON(t, "write-probe", output)
	if probe["ok"] != true || probe["beforeEventCount"] != float64(2) || probe["afterEventCount"] != float64(4) {
		t.Fatalf("unexpected write-probe result: %v", probe)
	}

	// Read the DSH-appended file back with the Go reader.
	reopened, err := journal.OpenSession(home, sessionID)
	if err != nil {
		t.Fatalf("lin could not reopen the DSH-appended journal: %v", err)
	}
	if next := reopened.NextSeq(); next != 4 {
		t.Fatalf("after DSH append: nextSeq = %d, want 4", next)
	}
	if _, err := reopened.Append(turnBracket(3)...); err != nil {
		t.Fatalf("lin append after DSH append: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatalf("close reopened writer: %v", err)
	}

	// And the DSH reader still accepts the fully mixed journal.
	output, err = runNode(t, nodePath, readerScript, "reader-check", "--sessions", sessionsRoot, "--id", sessionID)
	if err != nil {
		t.Fatalf("DSH reader rejected the mixed journal: %v", err)
	}
	final := resultJSON(t, "reader-check final", output)
	if final["ok"] != true || final["eventCount"] != float64(6) {
		t.Fatalf("unexpected final reader-check result: %v", final)
	}
}

// nodeProcess is one long-lived Node harness child whose stdout is scanned
// line-by-line (used for the holder side of the lease drill).
type nodeProcess struct {
	command *exec.Cmd
	stdin   io.WriteCloser
	lines   chan string
	read    chan struct{}
	stderr  bytes.Buffer
}

func startNode(t *testing.T, nodePath, script string, args ...string) *nodeProcess {
	t.Helper()
	command := exec.Command(nodePath, append([]string{script}, args...)...)
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatalf("node stdin pipe: %v", err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatalf("node stdout pipe: %v", err)
	}
	process := &nodeProcess{command: command, stdin: stdin, lines: make(chan string, 32), read: make(chan struct{})}
	command.Stderr = &process.stderr
	if err := command.Start(); err != nil {
		t.Fatalf("start node %s: %v", filepath.Base(script), err)
	}
	go func() {
		defer close(process.read)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			process.lines <- scanner.Text()
		}
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		if command.Process != nil {
			_ = command.Process.Kill()
		}
		_ = command.Wait()
	})
	return process
}

// waitForLine consumes stdout lines until `want` appears or the timeout fires.
func (process *nodeProcess) waitForLine(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(m2Timeout)
	for {
		select {
		case line, open := <-process.lines:
			if !open {
				t.Fatalf("node exited before printing %q\nstderr: %s", want, process.stderr.String())
			}
			if strings.Contains(line, want) {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q\nstderr: %s", want, process.stderr.String())
		}
	}
}

// finish closes stdin (the holder's release signal), drains stdout, and waits.
func (process *nodeProcess) finish(t *testing.T) {
	t.Helper()
	if err := process.stdin.Close(); err != nil {
		t.Fatalf("close holder stdin: %v", err)
	}
	<-process.read
	if err := process.command.Wait(); err != nil {
		t.Fatalf("holder exited with error: %v\nstderr: %s", err, process.stderr.String())
	}
}

// crash kills the holder without any release path, like a wedged or crashed
// writer; the kernel must drop its lock with the process.
func (process *nodeProcess) crash(t *testing.T) {
	t.Helper()
	if process.command.Process != nil {
		_ = process.command.Process.Kill()
	}
	_ = process.stdin.Close()
	<-process.read
	_ = process.command.Wait()
}

// TestM2CrossProcessWriteLease is the M2 lease drill: a real DSH persistence
// writer and the Go `lin` writer contend on the same session directory in one
// kernel arbitrated lease, in both directions, and hand over cleanly.
//
// The equality of the Windows semaphore name (and the POSIX flock inode) is
// proven empirically here: if the two implementations derived different names,
// both would report ACQUIRED instead of OWNED.
func TestM2CrossProcessWriteLease(t *testing.T) {
	nodePath, m2Dir, _ := m2Harness(t)
	home, workspace := sessionHome(t)
	const sessionID = "session-m2-lease"
	sessionsRoot := filepath.Join(home, "sessions")
	sessionDir, err := journal.SessionDir(home, workspace, sessionID)
	if err != nil {
		t.Fatalf("derive session directory: %v", err)
	}

	// 1. A real DSH persistence writer creates the session and holds its lease.
	holder := startNode(t, nodePath, filepath.Join(m2Dir, "dsh-persistence.mjs"),
		"hold", "--sessions", sessionsRoot, "--id", sessionID, "--cwd", workspace)
	holder.waitForLine(t, "HOLDING")
	t.Log("DSH writer holds the session lease")

	// 2. The Go writer must be excluded by the kernel object DSH holds.
	if _, err := journal.OpenSession(home, sessionID); !errors.Is(err, journal.ErrSessionOwned) {
		t.Fatalf("lin OpenSession while DSH holds the lease: err = %v, want ErrSessionOwned", err)
	}
	t.Log("lin writer excluded while DSH holds the lease")

	// 3. DSH releases; the Go writer takes over immediately (kernel release).
	holder.finish(t)
	writer, err := journal.OpenSession(home, sessionID)
	if err != nil {
		t.Fatalf("lin could not take over after DSH release: %v", err)
	}
	if next := writer.NextSeq(); next != 2 {
		t.Fatalf("after DSH holder: nextSeq = %d, want 2", next)
	}
	if _, err := writer.Append(turnBracket(2)...); err != nil {
		t.Fatalf("lin append under its own lease: %v", err)
	}

	// 4. While Go holds the lease, the shipped DSH lease must report OWNED.
	leaseScript := filepath.Join(m2Dir, "dsh-lease.mjs")
	output, err := runNode(t, nodePath, leaseScript, "try", "--dir", sessionDir)
	if err != nil {
		t.Fatalf("DSH lease probe failed: %v", err)
	}
	mustContain(t, "DSH lease while lin holds", output, "OWNED")
	t.Log("DSH lease excluded while lin holds the lease")

	// 5. After the Go writer closes, DSH acquires the same lease immediately.
	if err := writer.Close(); err != nil {
		t.Fatalf("close lin writer: %v", err)
	}
	output, err = runNode(t, nodePath, leaseScript, "try", "--dir", sessionDir)
	if err != nil {
		t.Fatalf("DSH lease probe after release failed: %v", err)
	}
	mustContain(t, "DSH lease after lin release", output, "ACQUIRED")

	// 5b. A crashed DSH holder must not wedge the session: the kernel drops the
	// named semaphore with the dead process, and the Go writer takes over.
	crashed := startNode(t, nodePath, leaseScript, "hold", "--dir", sessionDir)
	crashed.waitForLine(t, "HOLDING")
	if _, err := journal.OpenSession(home, sessionID); !errors.Is(err, journal.ErrSessionOwned) {
		t.Fatalf("lin OpenSession while crashed DSH holder lives: err = %v, want ErrSessionOwned", err)
	}
	crashed.crash(t)
	takeover, err := journal.OpenSession(home, sessionID)
	if err != nil {
		t.Fatalf("lin could not take over after the DSH holder was killed: %v", err)
	}
	if err := takeover.Close(); err != nil {
		t.Fatalf("close crash-takeover writer: %v", err)
	}
	t.Log("lin took over the lease after the DSH holder was killed")

	// 6. The real DSH persistence writer write-opens and appends to the journal
	//    the Go writer just left, then the Go reader reads those bytes back.
	output, err = runNode(t, nodePath, filepath.Join(m2Dir, "dsh-persistence.mjs"),
		"try-write", "--sessions", sessionsRoot, "--id", sessionID, "--append")
	if err != nil {
		t.Fatalf("DSH write-open on the lin journal failed: %v", err)
	}
	mustContain(t, "DSH write on lin journal", output, "WROTE")
	final, err := journal.OpenSession(home, sessionID)
	if err != nil {
		t.Fatalf("lin could not reopen after DSH append: %v", err)
	}
	defer final.Close()
	if next := final.NextSeq(); next != 6 {
		t.Fatalf("after DSH append: nextSeq = %d, want 6", next)
	}
}
