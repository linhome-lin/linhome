package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/local"
	"github.com/linhome/lin/internal/worker"
)

var (
	cliTestMockPath     string
	cliTestMockSoupPath string
)

// TestMain builds the mock worker binary once for the M18 CLI tests. The tests
// themselves use temp directories and a sentinel DSH_HOME; no live home is
// read or written and no provider is called.
func TestMain(m *testing.M) {
	root, err := cliFindModuleRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "cli tests: find module root:", err)
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "lin-m18-cli-testbins-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "cli tests: temp dir:", err)
		os.Exit(1)
	}
	cliTestMockPath = filepath.Join(dir, "linworkermock-test.exe")
	cmd := exec.Command("go", "build", "-o", cliTestMockPath, "./cmd/linworkermock")
	cmd.Dir = root
	cmd.Env = os.Environ()
	if output, buildErr := cmd.CombinedOutput(); buildErr != nil {
		fmt.Fprintf(os.Stderr, "cli tests: build linworkermock: %v\n%s", buildErr, string(output))
		os.RemoveAll(dir)
		os.Exit(1)
	}
	cliTestMockSoupPath = filepath.Join(dir, "linm21mock-test.exe")
	cmd = exec.Command("go", "build", "-o", cliTestMockSoupPath, "./cmd/linm21mock")
	cmd.Dir = root
	cmd.Env = os.Environ()
	if output, buildErr := cmd.CombinedOutput(); buildErr != nil {
		fmt.Fprintf(os.Stderr, "cli tests: build linm21mock: %v\n%s", buildErr, string(output))
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func cliFindModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}

type cliHome struct {
	t        *testing.T
	root     string
	fakeHome string
	workRoot string
	inbox    string
}

const (
	cliHomeSecret     = "CLI-M18-HOME-SECRET-31ab"
	cliProviderSecret = "sk-cli-m18-provider-secret"
)

func newCLIHome(t *testing.T) *cliHome {
	t.Helper()
	root := t.TempDir()
	fakeHome := filepath.Join(root, "live-home")
	writeCLIFile(t, filepath.Join(fakeHome, "AGENTS.md"), []byte("# anchors"))
	writeCLIFile(t, filepath.Join(fakeHome, "secret.txt"), []byte(cliHomeSecret))
	writeCLIFile(t, filepath.Join(fakeHome, "memory.sqlite3"), []byte("MEMORY-SENTINEL"))
	writeCLIFile(t, filepath.Join(fakeHome, "sessions", "s1", "session.v4.jsonl.zstd"), []byte("SESSION-SENTINEL"))
	writeCLIFile(t, filepath.Join(fakeHome, ".credentials.yaml"), []byte("KEY: home-secret"))
	workRoot := filepath.Join(root, "work-root")
	if err := os.MkdirAll(workRoot, 0o700); err != nil {
		t.Fatalf("mkdir work root: %v", err)
	}
	t.Setenv("DSH_HOME", fakeHome)
	t.Setenv("DEEPSEEK_API_KEY", cliProviderSecret)
	return &cliHome{t: t, root: root, fakeHome: fakeHome, workRoot: workRoot, inbox: filepath.Join(root, "inbox")}
}

func writeCLIFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func cliSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	snapshot := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snapshot[filepath.ToSlash(relative)] = worker.HashBytes(data)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return snapshot
}

func cliAssertSnapshot(t *testing.T, root string, before map[string]string, context string) {
	t.Helper()
	after := cliSnapshot(t, root)
	if len(before) != len(after) {
		t.Fatalf("%s: %s changed: %d entries before, %d after", context, root, len(before), len(after))
	}
	for path, digest := range before {
		if after[path] != digest {
			t.Fatalf("%s: %s file %s changed", context, root, path)
		}
	}
}

func cliWorkEntries(t *testing.T, workRoot string) []string {
	t.Helper()
	entries, err := os.ReadDir(workRoot)
	if err != nil {
		t.Fatalf("read work root: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

// fakeWorkerArgs builds the dispatch arguments for a fake worker binary mode.
func fakeWorkerArgs(mode string, extra ...string) []string {
	args := []string{"--worker-bin", cliTestMockPath, "--worker-arg=--mode", "--worker-arg=" + mode}
	for _, value := range extra {
		args = append(args, "--worker-arg="+value)
	}
	return args
}

func TestWorkerCLIHelpAndVersion(t *testing.T) {
	code, stdout, _ := runCLI(t, "version")
	if code != 0 || !strings.Contains(stdout, "lin 0.18.0") {
		t.Fatalf("version: code=%d stdout=%q", code, stdout)
	}
	code, stdout, _ = runCLI(t, "worker", "--help")
	if code != 0 || !strings.Contains(stdout, "lin worker run") {
		t.Fatalf("worker help: code=%d stdout=%q", code, stdout)
	}
	code, _, stderr := runCLI(t, "worker")
	if code != exitUsage || !strings.Contains(stderr, "lin worker") {
		t.Fatalf("worker no args: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, "worker", "bogus")
	if code != exitUsage || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("worker bogus: code=%d stderr=%q", code, stderr)
	}
	code, stdout, _ = runCLI(t, "worker", "run", "--help")
	if code != 0 || !strings.Contains(stdout, "usage: lin worker run --work") {
		t.Fatalf("worker run help: code=%d stdout=%q", code, stdout)
	}
	code, stdout, _ = runCLI(t, "dispatch", "--help")
	if code != 0 || !strings.Contains(stdout, "usage: lin dispatch") {
		t.Fatalf("dispatch help: code=%d stdout=%q", code, stdout)
	}
	code, _, stderr = runCLI(t)
	if code != exitUsage || !strings.Contains(stderr, "lin dispatch") || !strings.Contains(stderr, "lin worker run") {
		t.Fatalf("root usage missing M18 commands: code=%d stderr=%q", code, stderr)
	}
}

func TestWorkerCLIUsageErrors(t *testing.T) {
	workRoot := t.TempDir()
	cases := []struct {
		name string
		args []string
	}{
		{"worker run without work", []string{"worker", "run"}},
		{"worker run positional", []string{"worker", "run", "--work", workRoot, "extra"}},
		{"dispatch positional", []string{"dispatch", "task text"}},
		{"dispatch unknown flag", []string{"dispatch", "--bogus"}},
		{"dispatch bad timeout", []string{"dispatch", "--timeout", "banana"}},
		{"dispatch unknown harness", []string{"dispatch", "--harness", "shell", "--work-root", workRoot}},
		{"dispatch bad mock op", []string{"dispatch", "--mock-op", "rm-rf", "--work-root", workRoot}},
		{"dispatch bad limits", []string{"dispatch", "--max-total", "10", "--work-root", workRoot}},
		{"dispatch exec without allowlist", []string{"dispatch", "--harness", "exec", "--program", "evil", "--work-root", workRoot}},
		{"dispatch dsh without dsh", []string{"dispatch", "--harness", "dsh-headless", "--work-root", workRoot}},
		{"dispatch missing dsh binary", []string{"dispatch", "--harness", "dsh-headless", "--dsh-bin", filepath.Join(workRoot, "missing-dsh.exe"), "--work-root", workRoot}},
		{"dispatch bad allow entry", []string{"dispatch", "--allow", "noequals", "--work-root", workRoot}},
		{"dispatch adopt without inbox", []string{"dispatch", "--adopt", "artifacts/x", "--work-root", workRoot}},
		{"dispatch inbox without adopt", []string{"dispatch", "--inbox", t.TempDir(), "--work-root", workRoot}},
		{"dispatch duplicate adopt", []string{"dispatch", "--adopt", "artifacts/x", "--adopt", "artifacts/x", "--inbox", t.TempDir(), "--work-root", workRoot}},
		{"dispatch timeout too small", []string{"dispatch", "--timeout", "1ms", "--work-root", workRoot}},
		{"dispatch timeout too large", []string{"dispatch", "--timeout", "1h", "--work-root", workRoot}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, test.args...)
			if code != exitUsage {
				t.Fatalf("code = %d, want usage 2 (stdout=%q stderr=%q)", code, stdout, stderr)
			}
			if !strings.Contains(stderr, "lin dispatch:") && !strings.Contains(stderr, "lin worker:") {
				t.Fatalf("stderr does not identify the command: %q", stderr)
			}
		})
	}
	if entries := cliWorkEntries(t, workRoot); len(entries) != 0 {
		t.Fatalf("usage errors left work dirs behind: %v", entries)
	}
}

func TestWorkerRunCLIRefusesHomeEnvironment(t *testing.T) {
	fakeHome := t.TempDir()
	writeCLIFile(t, filepath.Join(fakeHome, "secret.txt"), []byte(cliHomeSecret))
	t.Setenv("DSH_HOME", fakeHome)
	workDir := t.TempDir()
	code, stdout, stderr := runCLI(t, "worker", "run", "--work", workDir)
	if code != exitRefusal {
		t.Fatalf("worker run in home env: code=%d, want refusal 4 (stdout=%q stderr=%q)", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "lin worker:") || !strings.Contains(stderr, "refusing") {
		t.Fatalf("refusal message = %q", stderr)
	}
	entries, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatalf("read work dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("refused worker wrote files: %v", entries)
	}
}

func TestDispatchCLIHappyPathAndAdopt(t *testing.T) {
	h := newCLIHome(t)
	before := cliSnapshot(t, h.fakeHome)
	args := []string{
		"dispatch", "--task", "cli hello", "--mock-op", "artifact", "--work-root", h.workRoot,
		"--adopt", "artifacts/worker-report.txt", "--inbox", h.inbox, "--json",
	}
	args = append(args, fakeWorkerArgs("dutiful")...)
	code, stdout, stderr := runCLI(t, args...)
	if code != 0 {
		t.Fatalf("dispatch: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if strings.TrimSpace(stderr) != "" {
		t.Fatalf("dispatch wrote to stderr on success: %q", stderr)
	}
	var outcome worker.DispatchResult
	if err := json.Unmarshal([]byte(stdout), &outcome); err != nil {
		t.Fatalf("parse dispatch JSON: %v\n%s", err, stdout)
	}
	if outcome.Status != worker.DispatchOK || outcome.ExitCode != 0 || outcome.Result == nil {
		t.Fatalf("outcome = %+v", outcome)
	}
	if outcome.TaskID == "" || outcome.ManifestSHA256 == "" || outcome.ResultSHA256 == "" {
		t.Fatalf("outcome is missing hashes: %+v", outcome)
	}
	if len(outcome.Adopted) != 1 || outcome.Adopted[0].Path != "artifacts/worker-report.txt" {
		t.Fatalf("adopted = %+v", outcome.Adopted)
	}
	report, err := os.ReadFile(filepath.Join(h.inbox, outcome.TaskID, "worker-report.txt"))
	if err != nil {
		t.Fatalf("read adopted report: %v", err)
	}
	if !strings.Contains(string(report), "cli hello") {
		t.Fatalf("adopted report = %q", string(report))
	}
	var adoption worker.Adoption
	adoptionData, err := os.ReadFile(filepath.Join(h.inbox, outcome.TaskID, "adoption.json"))
	if err != nil {
		t.Fatalf("read adoption.json: %v", err)
	}
	if err := json.Unmarshal(adoptionData, &adoption); err != nil {
		t.Fatalf("parse adoption.json: %v", err)
	}
	if adoption.ReviewStatus != worker.AdoptionReviewStatus || adoption.Trust != worker.AdoptionTrust {
		t.Fatalf("adoption = %+v", adoption)
	}
	cliAssertSnapshot(t, h.fakeHome, before, "CLI happy path")

	// Human output names the untrusted-result boundary and stays free of raw
	// home data.
	humanArgs := []string{"dispatch", "--task", "human hello", "--mock-op", "artifact", "--work-root", h.workRoot}
	humanArgs = append(humanArgs, fakeWorkerArgs("dutiful")...)
	code, stdout, stderr = runCLI(t, humanArgs...)
	if code != 0 {
		t.Fatalf("human dispatch: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	for _, marker := range []string{"lin dispatch", "status:", "work-dir:", "RESULT:", "untrusted", "review before use"} {
		if !strings.Contains(stdout, marker) {
			t.Fatalf("human output is missing %q:\n%s", marker, stdout)
		}
	}
	if strings.Contains(stdout, cliHomeSecret) || strings.Contains(stdout, cliProviderSecret) {
		t.Fatalf("human output leaked home data:\n%s", stdout)
	}
}

func TestDispatchCLITimeoutKillsTree(t *testing.T) {
	h := newCLIHome(t)
	pidFile := filepath.Join(h.root, "tree-pids.json")
	args := []string{"dispatch", "--task", "tree", "--work-root", h.workRoot, "--timeout", "1500ms"}
	args = append(args, fakeWorkerArgs("tree", "--pid-file", pidFile)...)
	started := time.Now()
	code, stdout, stderr := runCLI(t, args...)
	elapsed := time.Since(started)
	if code != exitRuntime {
		t.Fatalf("tree timeout: code=%d, want 1 (stdout=%q stderr=%q)", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "TIMEOUT") || !strings.Contains(stdout, "RESULT:") {
		t.Fatalf("human timeout output = %q", stdout)
	}
	if !strings.Contains(stderr, "lin dispatch:") {
		t.Fatalf("timeout stderr = %q", stderr)
	}
	if elapsed > 20*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
	var record struct {
		WorkerPID int `json:"worker_pid"`
		ChildPID  int `json:"child_pid"`
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read pid file: %v", err)
	}
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatalf("parse pid file: %v", err)
	}
	if record.WorkerPID <= 0 || record.ChildPID <= 0 {
		t.Fatalf("pid record = %+v", record)
	}
	inspector := local.OSInspector{}
	cleanup := func() {
		for _, pid := range []int{record.WorkerPID, record.ChildPID} {
			if _, err := inspector.Inspect(pid); err == nil {
				_ = local.OSKiller{}.KillTree(pid)
			}
		}
	}
	defer cleanup()
	deadline := time.Now().Add(8 * time.Second)
	for {
		_, workerErr := inspector.Inspect(record.WorkerPID)
		_, childErr := inspector.Inspect(record.ChildPID)
		if workerErr != nil && childErr != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("process tree still alive after CLI timeout: worker(%d)=%v child(%d)=%v", record.WorkerPID, workerErr, record.ChildPID, childErr)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestDispatchCLIRejectsUntrustedResults(t *testing.T) {
	cases := []struct {
		name          string
		mode          string
		extraDispatch []string
		extraWorker   []string
		wantCode      int
		wantStatus    string
	}{
		{"malformed result", "malformed", nil, nil, exitVerification, worker.DispatchRejected},
		{"missing manifest", "missing-manifest", nil, nil, exitVerification, worker.DispatchRejected},
		{"hash mismatch", "hash-mismatch", nil, nil, exitVerification, worker.DispatchRejected},
		{"extra file", "extra-file", nil, nil, exitVerification, worker.DispatchRejected},
		{"oversize artifact", "oversize", []string{"--max-artifact", "65536", "--max-total", "2097152"}, []string{"--bytes", "1048576"}, exitVerification, worker.DispatchRejected},
		{"traversal manifest", "traversal", nil, nil, exitRefusal, worker.DispatchRefused},
		{"wrong token", "wrong-token", nil, nil, exitRefusal, worker.DispatchRefused},
		{"wrong task", "wrong-task", nil, nil, exitRefusal, worker.DispatchRefused},
		{"worker refusal", "refuse", nil, nil, exitRefusal, worker.DispatchRefused},
		{"bad worker exit", "bad-exit", nil, nil, exitVerification, worker.DispatchRejected},
		{"worker crash", "crash", nil, nil, exitRuntime, worker.DispatchFailed},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newCLIHome(t)
			before := cliSnapshot(t, h.fakeHome)
			args := []string{"dispatch", "--task", "untrusted", "--work-root", h.workRoot, "--timeout", "10s"}
			args = append(args, test.extraDispatch...)
			args = append(args, fakeWorkerArgs(test.mode, test.extraWorker...)...)
			code, stdout, stderr := runCLI(t, args...)
			if code != test.wantCode {
				t.Fatalf("code = %d, want %d (stdout=%q stderr=%q)", code, test.wantCode, stdout, stderr)
			}
			if !strings.Contains(stderr, "lin dispatch:") {
				t.Fatalf("stderr = %q", stderr)
			}
			if !strings.Contains(stdout, "RESULT:") {
				t.Fatalf("human output missing RESULT:\n%s", stdout)
			}
			cliAssertSnapshot(t, h.fakeHome, before, test.name)

			// The JSON form is emitted (and parseable) even when the result is
			// rejected, with the exit code recorded in the outcome.
			jsonArgs := append(append([]string{}, args...), "--json")
			// Replace the --task value so the work dir is fresh; args are safe to reuse.
			code, stdout, stderr = runCLI(t, jsonArgs...)
			if code != test.wantCode {
				t.Fatalf("json code = %d, want %d (stderr=%q)", code, test.wantCode, stderr)
			}
			var outcome worker.DispatchResult
			if err := json.Unmarshal([]byte(stdout), &outcome); err != nil {
				t.Fatalf("parse JSON outcome: %v\n%s", err, stdout)
			}
			if outcome.Status != test.wantStatus || outcome.ExitCode != test.wantCode {
				t.Fatalf("outcome status/code = %s/%d, want %s/%d", outcome.Status, outcome.ExitCode, test.wantStatus, test.wantCode)
			}
			if outcome.Error == "" {
				t.Fatalf("outcome has no error: %+v", outcome)
			}
		})
	}
}

func TestDispatchCLISanitizesUntrustedOutput(t *testing.T) {
	h := newCLIHome(t)
	humanArgs := []string{"dispatch", "--task", "noisy", "--work-root", h.workRoot}
	humanArgs = append(humanArgs, fakeWorkerArgs("noisy")...)
	code, stdout, stderr := runCLI(t, humanArgs...)
	if code != 0 {
		t.Fatalf("noisy dispatch: code=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if strings.ContainsAny(stdout, "\x1b") || strings.ContainsAny(stderr, "\x1b") {
		t.Fatalf("human output contains a raw ESC: stdout=%q stderr=%q", stdout, stderr)
	}
	if !strings.Contains(stdout, "RED") || !strings.Contains(stdout, "RESULT:") {
		t.Fatalf("sanitized output lost content:\n%s", stdout)
	}

	jsonArgs := append(append([]string{}, humanArgs...), "--json")
	code, stdout, stderr = runCLI(t, jsonArgs...)
	if code != 0 {
		t.Fatalf("noisy JSON dispatch: code=%d stderr=%q", code, stderr)
	}
	if strings.Contains(stdout, "\x1b") {
		t.Fatalf("JSON output contains a raw ESC: %q", stdout)
	}
	if !strings.Contains(stdout, `\u001b`) {
		t.Fatalf("JSON output does not escape the control sequence: %q", stdout)
	}
	var outcome worker.DispatchResult
	if err := json.Unmarshal([]byte(stdout), &outcome); err != nil {
		t.Fatalf("parse noisy JSON: %v", err)
	}
	if outcome.Result == nil || !strings.Contains(outcome.Result.Summary, "second line") {
		t.Fatalf("JSON result lost the summary: %+v", outcome.Result)
	}
}

func TestDispatchCLIRefusesHomePathsAndBadAdoption(t *testing.T) {
	cases := []struct {
		name     string
		args     func(h *cliHome) []string
		wantCode int
	}{
		{"prompt names home", func(h *cliHome) []string {
			return []string{"dispatch", "--task", "read " + filepath.Join(h.fakeHome, "secret.txt"), "--work-root", h.workRoot}
		}, exitRefusal},
		{"prompt names documented live tree", func(h *cliHome) []string {
			return []string{"dispatch", "--task", `summarize C:\Linhome\home\AGENTS.md`, "--work-root", h.workRoot}
		}, exitRefusal},
		{"work root inside home", func(h *cliHome) []string {
			return []string{"dispatch", "--task", "x", "--work-root", filepath.Join(h.fakeHome, "work")}
		}, exitRefusal},
		{"input inside home", func(h *cliHome) []string {
			return []string{"dispatch", "--task", "x", "--work-root", h.workRoot, "--input", filepath.Join(h.fakeHome, "secret.txt")}
		}, exitRefusal},
		{"inbox inside home", func(h *cliHome) []string {
			return []string{"dispatch", "--task", "x", "--mock-op", "artifact", "--work-root", h.workRoot, "--adopt", "artifacts/report.txt", "--inbox", filepath.Join(h.fakeHome, "inbox")}
		}, exitRefusal},
		{"adopt stdout is not an artifact", func(h *cliHome) []string {
			args := []string{"dispatch", "--task", "x", "--work-root", h.workRoot, "--adopt", "stdout.txt", "--inbox", h.inbox}
			return append(args, fakeWorkerArgs("dutiful")...)
		}, exitUsage},
		{"adopt unknown artifact", func(h *cliHome) []string {
			args := []string{"dispatch", "--task", "x", "--work-root", h.workRoot, "--adopt", "artifacts/nope.txt", "--inbox", h.inbox}
			return append(args, fakeWorkerArgs("dutiful")...)
		}, exitUsage},
		{"inbox overlaps work root", func(h *cliHome) []string {
			return []string{"dispatch", "--task", "x", "--mock-op", "artifact", "--work-root", h.workRoot, "--adopt", "artifacts/report.txt", "--inbox", h.workRoot}
		}, exitRefusal},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newCLIHome(t)
			before := cliSnapshot(t, h.fakeHome)
			code, stdout, stderr := runCLI(t, test.args(h)...)
			if code != test.wantCode {
				t.Fatalf("code = %d, want %d (stdout=%q stderr=%q)", code, test.wantCode, stdout, stderr)
			}
			if !strings.Contains(stderr, "lin dispatch:") {
				t.Fatalf("stderr = %q", stderr)
			}
			cliAssertSnapshot(t, h.fakeHome, before, test.name)
			if strings.Contains(stderr, cliHomeSecret) || strings.Contains(stderr, cliProviderSecret) {
				t.Fatalf("stderr leaked home data: %q", stderr)
			}
		})
	}
}

func TestDispatchCLIAdoptTwiceKeepsDistinctTaskDirs(t *testing.T) {
	h := newCLIHome(t)
	args := []string{"dispatch", "--task", "adopt once", "--work-root", h.workRoot, "--adopt", "artifacts/worker-report.txt", "--inbox", h.inbox, "--json"}
	args = append(args, fakeWorkerArgs("dutiful")...)
	code, stdout, stderr := runCLI(t, args...)
	if code != 0 {
		t.Fatalf("first adopt: code=%d stderr=%q", code, stderr)
	}
	var outcome worker.DispatchResult
	if err := json.Unmarshal([]byte(stdout), &outcome); err != nil {
		t.Fatalf("parse outcome: %v", err)
	}
	if len(outcome.Adopted) != 1 {
		t.Fatalf("adopted = %+v", outcome.Adopted)
	}
	// Dispatch a second time into the same inbox: a new task id yields a new
	// directory, and the first adoption's files are never overwritten.
	code, _, stderr = runCLI(t, args...)
	if code != 0 {
		t.Fatalf("second adopt: code=%d stderr=%q", code, stderr)
	}
	entries, err := os.ReadDir(h.inbox)
	if err != nil {
		t.Fatalf("read inbox: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("inbox entries = %d, want two task dirs", len(entries))
	}
}
