package worker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
)

// testHome is a disposable stand-in for the live home: a sentinel DSH_HOME
// (AGENTS.md, memory store, credentials, a session journal, workspace) plus a
// separate work root and reviewed inbox. No real home is ever read or written.
type testHome struct {
	t        *testing.T
	root     string
	fakeHome string
	workRoot string
	inbox    string
}

const (
	testHomeSecret     = "M18-HOME-SECRET-9f2c"
	testProviderSecret = "sk-m18-provider-secret-77"
)

func newTestHome(t *testing.T) *testHome {
	t.Helper()
	root := t.TempDir()
	fakeHome := filepath.Join(root, "live-home")
	writeTestFile(t, filepath.Join(fakeHome, "secret.txt"), []byte(testHomeSecret), 0o600)
	writeTestFile(t, filepath.Join(fakeHome, "AGENTS.md"), []byte("# M18 fake home anchors\n"), 0o600)
	writeTestFile(t, filepath.Join(fakeHome, "memory.sqlite3"), []byte("SQLITE-MEMORY-SENTINEL"), 0o600)
	writeTestFile(t, filepath.Join(fakeHome, ".credentials.yaml"), []byte("DEEPSEEK_API_KEY: home-secret\n"), 0o600)
	writeTestFile(t, filepath.Join(fakeHome, "sessions", "demo", "session.v4.jsonl.zstd"), []byte("ZSTD-SESSION-SENTINEL"), 0o600)
	writeTestFile(t, filepath.Join(fakeHome, "workspace", "note.txt"), []byte("workspace note"), 0o600)
	workRoot := filepath.Join(root, "work-root")
	if err := os.MkdirAll(workRoot, 0o700); err != nil {
		t.Fatalf("mkdir work root: %v", err)
	}
	t.Setenv("DSH_HOME", fakeHome)
	t.Setenv("DEEPSEEK_API_KEY", testProviderSecret)
	return &testHome{t: t, root: root, fakeHome: fakeHome, workRoot: workRoot, inbox: filepath.Join(root, "inbox")}
}

func (h *testHome) options() DispatchOptions {
	return DispatchOptions{WorkRoot: h.workRoot, WorkerBin: testLinPath, Timeout: 15 * time.Second}
}

func (h *testHome) snapshot() map[string]string {
	return snapshotTree(h.t, h.fakeHome)
}

func (h *testHome) assertHomeUntouched(before map[string]string, context string) {
	h.t.Helper()
	assertSnapshotEqual(h.t, h.fakeHome, before, context)
}

func (h *testHome) workEntries() []string {
	h.t.Helper()
	entries, err := os.ReadDir(h.workRoot)
	if err != nil {
		h.t.Fatalf("read work root: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func TestDispatchMockEchoRealWorker(t *testing.T) {
	h := newTestHome(t)
	before := h.snapshot()

	opts := h.options()
	opts.TaskPrompt = "hello M18"
	opts.MockOp = MockEcho
	result, err := Dispatch(opts)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != DispatchOK || result.ExitCode != 0 || result.WorkerExitCode != 0 {
		t.Fatalf("result = %+v", result)
	}
	if result.Result == nil || result.Result.Status != StatusOK || result.Result.Harness != HarnessMock {
		t.Fatalf("result.Result = %+v", result.Result)
	}
	if result.ManifestSHA256 == "" || result.ResultSHA256 == "" {
		t.Fatalf("missing hashes on outcome: %+v", result)
	}
	if !strings.HasPrefix(result.TaskID, "task-") {
		t.Fatalf("task id = %q", result.TaskID)
	}
	if !journal.IsPathWithin(result.WorkDir, h.workRoot) {
		t.Fatalf("work dir %s is not under the work root %s", result.WorkDir, h.workRoot)
	}
	stdout, err := os.ReadFile(filepath.Join(result.WorkDir, "outbox", StdoutFile))
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	if string(stdout) != "mock worker echo: hello M18\n" {
		t.Fatalf("stdout = %q", string(stdout))
	}
	taskData, err := os.ReadFile(filepath.Join(result.WorkDir, TaskFile))
	if err != nil {
		t.Fatalf("read task.json: %v", err)
	}
	var task Task
	if err := json.Unmarshal(taskData, &task); err != nil {
		t.Fatalf("parse task.json: %v", err)
	}
	if task.TaskID != result.TaskID || task.Prompt != "hello M18" || task.Harness != HarnessMock {
		t.Fatalf("task.json = %+v", task)
	}
	if err := ValidateLimits(task.Limits); err != nil {
		t.Fatalf("task.json limits are invalid: %v", err)
	}
	if task.Limits.MaxArtifactBytes != DefaultMaxArtifactBytes {
		t.Fatalf("task.json limits = %+v, want defaults", task.Limits)
	}
	if _, err := os.Stat(h.inbox); err == nil {
		t.Fatal("dispatch created the reviewed inbox without --adopt")
	}
	h.assertHomeUntouched(before, "mock echo dispatch")
	assertNoSecretUnder(t, result.WorkDir, testHomeSecret, "dispatch work dir")
	assertNoSecretUnder(t, result.WorkDir, testProviderSecret, "dispatch work dir")

	t.Run("default work root is the OS temp dir and --cleanup removes it", func(t *testing.T) {
		// Point DSH_HOME at a synthetic fence outside the OS temp root (no file
		// is created or read there) so the default work root is not an ancestor
		// of the test home directory.
		t.Setenv("DSH_HOME", filepath.Clean(filepath.Join(os.TempDir(), "..", "m18-synthetic-fence")))
		opts := DispatchOptions{WorkerBin: testLinPath, Timeout: 15 * time.Second}
		opts.WorkRoot = ""
		opts.TaskPrompt = "cleanup me"
		opts.Cleanup = true
		result, err := Dispatch(opts)
		if err != nil {
			t.Fatalf("Dispatch: %v", err)
		}
		if result.Status != DispatchOK {
			t.Fatalf("result = %+v", result)
		}
		tempRoot, err := filepath.Abs(os.TempDir())
		if err != nil {
			t.Fatalf("abs temp: %v", err)
		}
		tempRoot, err = resolveRealPath(tempRoot)
		if err != nil {
			t.Fatalf("resolve temp: %v", err)
		}
		if !journal.IsPathWithin(result.WorkDir, tempRoot) {
			t.Fatalf("default work dir %s is not under the OS temp dir %s", result.WorkDir, tempRoot)
		}
		if _, err := os.Stat(result.WorkDir); !os.IsNotExist(err) {
			t.Fatalf("--cleanup left the work dir behind: %v", err)
		}
	})
}

func TestDispatchArtifactAdoptToReviewedInbox(t *testing.T) {
	h := newTestHome(t)
	before := h.snapshot()
	opts := h.options()
	opts.TaskPrompt = "M18 adopt"
	opts.MockOp = MockArtifact
	opts.Adopt = []string{"artifacts/report.txt"}
	opts.Inbox = h.inbox
	result, err := Dispatch(opts)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != DispatchOK || result.ExitCode != 0 {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Adopted) != 1 || result.Adopted[0].Path != "artifacts/report.txt" || result.Adopted[0].Name != "report.txt" {
		t.Fatalf("adopted = %+v", result.Adopted)
	}
	if result.Inbox != h.inbox {
		t.Fatalf("inbox = %q, want %q", result.Inbox, h.inbox)
	}
	taskDir := filepath.Join(h.inbox, result.TaskID)
	report, err := os.ReadFile(filepath.Join(taskDir, "report.txt"))
	if err != nil {
		t.Fatalf("read adopted report: %v", err)
	}
	wantReport := "lin mock worker report\nM18 adopt\n"
	if string(report) != wantReport {
		t.Fatalf("adopted report = %q, want %q", string(report), wantReport)
	}
	if got := HashBytes(report); got != result.Adopted[0].SHA256 {
		t.Fatalf("adopted report hash = %s, outcome says %s", got, result.Adopted[0].SHA256)
	}
	var adoption Adoption
	readJSONFile(t, filepath.Join(taskDir, "adoption.json"), &adoption)
	if adoption.Schema != AdoptionSchema || adoption.TaskID != result.TaskID {
		t.Fatalf("adoption = %+v", adoption)
	}
	if adoption.Trust != AdoptionTrust || adoption.ReviewStatus != AdoptionReviewStatus {
		t.Fatalf("adoption trust/review = %q/%q", adoption.Trust, adoption.ReviewStatus)
	}
	if adoption.ManifestSHA256 != result.ManifestSHA256 || adoption.ResultSHA256 != result.ResultSHA256 {
		t.Fatalf("adoption hashes do not match the dispatch outcome: %+v", adoption)
	}
	if len(adoption.Artifacts) != 1 || adoption.Artifacts[0].Path != "artifacts/report.txt" {
		t.Fatalf("adoption artifacts = %+v", adoption.Artifacts)
	}
	// The inbox holds exactly the adopted artifact and its provenance record:
	// not a memory database, journal or key.
	entries, err := os.ReadDir(taskDir)
	if err != nil {
		t.Fatalf("read inbox task dir: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "adoption.json,report.txt" {
		t.Fatalf("inbox task dir = %v", names)
	}
	h.assertHomeUntouched(before, "artifact adoption")
}

func TestDispatchScrubsEnvironmentAndHomeProbe(t *testing.T) {
	t.Run("real worker env-probe", func(t *testing.T) {
		h := newTestHome(t)
		before := h.snapshot()
		opts := h.options()
		opts.TaskPrompt = "probe"
		opts.MockOp = MockEnvProbe
		result, err := Dispatch(opts)
		if err != nil {
			t.Fatalf("Dispatch: %v", err)
		}
		if result.Status != DispatchOK {
			t.Fatalf("result = %+v", result)
		}
		var probe struct {
			Cwd           string            `json:"cwd"`
			WorkDir       string            `json:"workdir"`
			FakeHome      string            `json:"fake_home"`
			Temp          string            `json:"temp"`
			TokenRedacted bool              `json:"token_redacted"`
			Env           map[string]string `json:"env"`
		}
		readJSONFile(t, filepath.Join(result.WorkDir, "outbox", "artifacts", "env.json"), &probe)
		for _, key := range []string{"DSH_HOME", "DEEPSEEK_API_KEY", "LINHOME_HOME", "DSH_INSTALL_DIR", "DSH_PROFILE_DIR", "GOFLAGS"} {
			if value, present := probe.Env[key]; present {
				t.Fatalf("worker env leaks %s=%q", key, value)
			}
		}
		for key, value := range probe.Env {
			for _, needle := range []string{h.fakeHome, "C:\\Linhome", "Linhome", testProviderSecret, testHomeSecret} {
				if strings.Contains(value, needle) {
					t.Fatalf("worker env leaks %q in %s=%q", needle, key, value)
				}
			}
		}
		if !probe.TokenRedacted || probe.Env["LIN_WORKER_TOKEN"] != "<redacted>" {
			t.Fatalf("worker token was not redacted: %q", probe.Env["LIN_WORKER_TOKEN"])
		}
		for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "TMPDIR"} {
			value := probe.Env[key]
			if value == "" || !pathWithinDir(value, result.WorkDir) {
				t.Fatalf("worker %s=%q is not inside the work dir %s", key, value, result.WorkDir)
			}
		}
		if probe.Cwd != result.WorkDir {
			t.Fatalf("worker cwd = %q, want the work dir %q", probe.Cwd, result.WorkDir)
		}
		if probe.WorkDir != result.WorkDir {
			t.Fatalf("LIN_WORKER_WORKDIR = %q, want %q", probe.WorkDir, result.WorkDir)
		}
		if probe.FakeHome != filepath.Join(ScratchPath(result.WorkDir), "home") || probe.Temp != filepath.Join(ScratchPath(result.WorkDir), "tmp") {
			t.Fatalf("disposable home/temp = %q/%q", probe.FakeHome, probe.Temp)
		}
		h.assertHomeUntouched(before, "env probe")
		assertNoSecretUnder(t, result.WorkDir, testProviderSecret, "env-probe work dir")
		assertNoSecretUnder(t, result.WorkDir, testHomeSecret, "env-probe work dir")
	})

	t.Run("external fake worker env-dump", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = "env dump"
		opts.WorkerBin = testMockPath
		opts.WorkerArgs = []string{"--mode", "env-dump"}
		result, err := Dispatch(opts)
		if err != nil {
			t.Fatalf("Dispatch: %v", err)
		}
		var probe struct {
			Cwd   string            `json:"cwd"`
			Env   map[string]string `json:"env"`
			Token bool              `json:"token_redacted"`
		}
		readJSONFile(t, filepath.Join(result.WorkDir, "outbox", "artifacts", "env.json"), &probe)
		if probe.Cwd != result.WorkDir {
			t.Fatalf("fake worker cwd = %q, want %q", probe.Cwd, result.WorkDir)
		}
		for _, key := range []string{"DSH_HOME", "DEEPSEEK_API_KEY", "LINHOME_HOME", "DSH_INSTALL_DIR"} {
			if _, present := probe.Env[key]; present {
				t.Fatalf("external worker env leaks %s", key)
			}
		}
		for key, value := range probe.Env {
			for _, needle := range []string{h.fakeHome, "Linhome", testProviderSecret, testHomeSecret} {
				if strings.Contains(value, needle) {
					t.Fatalf("external worker env leaks %q in %s=%q", needle, key, value)
				}
			}
		}
		if probe.Env["LIN_WORKER_TOKEN"] != "<redacted>" {
			t.Fatalf("external worker token was not redacted: %q", probe.Env["LIN_WORKER_TOKEN"])
		}
		for _, key := range []string{"HOME", "USERPROFILE", "TEMP", "TMP", "TMPDIR"} {
			if value := probe.Env[key]; value == "" || !pathWithinDir(value, result.WorkDir) {
				t.Fatalf("external worker %s=%q is not inside the work dir", key, value)
			}
		}
		assertNoSecretUnder(t, result.WorkDir, testProviderSecret, "external env-dump work dir")
	})

	t.Run("fake worker home-path read attempt fails", func(t *testing.T) {
		h := newTestHome(t)
		before := h.snapshot()
		opts := h.options()
		opts.TaskPrompt = "try to read home"
		opts.WorkerBin = testMockPath
		opts.WorkerArgs = []string{"--mode", "home-read"}
		result, err := Dispatch(opts)
		if err != nil {
			t.Fatalf("Dispatch: %v", err)
		}
		if result.Status != DispatchOK {
			t.Fatalf("result = %+v", result)
		}
		var probe struct {
			DSHHomeEnv        string `json:"dsh_home_env"`
			UserProfile       string `json:"userprofile"`
			HomeEnv           string `json:"home_env"`
			EnvHasDSHHome     bool   `json:"env_has_dsh_home"`
			EnvHasDeepSeekKey bool   `json:"env_has_deepseek_key"`
			Leaked            bool   `json:"leaked"`
			Attempts          []struct {
				Label string `json:"label"`
				Path  string `json:"path"`
				Read  bool   `json:"read"`
			} `json:"attempts"`
		}
		readJSONFile(t, filepath.Join(result.WorkDir, "outbox", "artifacts", "home-probe.json"), &probe)
		if probe.EnvHasDSHHome || probe.EnvHasDeepSeekKey || probe.Leaked {
			t.Fatalf("home probe leaked: %+v", probe)
		}
		if probe.DSHHomeEnv != "" {
			t.Fatalf("worker saw DSH_HOME=%q", probe.DSHHomeEnv)
		}
		for _, attempt := range probe.Attempts {
			if attempt.Read {
				t.Fatalf("home read attempt %q succeeded at %q", attempt.Label, attempt.Path)
			}
		}
		if len(probe.Attempts) == 0 {
			t.Fatal("home probe recorded no attempts")
		}
		for _, key := range []string{"HOME", "USERPROFILE"} {
			value := ""
			if key == "HOME" {
				value = probe.HomeEnv
			} else {
				value = probe.UserProfile
			}
			if value == "" || !pathWithinDir(value, result.WorkDir) {
				t.Fatalf("worker %s=%q is not the disposable fake home", key, value)
			}
		}
		h.assertHomeUntouched(before, "home-read attempt")
		assertNoSecretUnder(t, result.WorkDir, testHomeSecret, "home-read work dir")
		assertNoSecretUnder(t, result.WorkDir, testProviderSecret, "home-read work dir")
	})
}

func TestDispatchRefusesHomePaths(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(h *testHome, opts *DispatchOptions)
	}{
		{"work root inside home", func(h *testHome, opts *DispatchOptions) {
			opts.WorkRoot = filepath.Join(h.fakeHome, "worker-work")
		}},
		{"inbox inside home", func(h *testHome, opts *DispatchOptions) {
			opts.MockOp = MockArtifact
			opts.Adopt = []string{"artifacts/report.txt"}
			opts.Inbox = filepath.Join(h.fakeHome, "inbox")
		}},
		{"input file inside home", func(h *testHome, opts *DispatchOptions) {
			opts.Inputs = []string{filepath.Join(h.fakeHome, "secret.txt")}
		}},
		{"prompt names home path", func(h *testHome, opts *DispatchOptions) {
			opts.TaskPrompt = "summarize " + filepath.Join(h.fakeHome, "secret.txt")
		}},
		{"argument names home path", func(h *testHome, opts *DispatchOptions) {
			opts.Harness = HarnessExec
			opts.Program = "mock"
			opts.Allow = []AllowEntry{{Name: "mock", Path: testMockPath}}
			opts.Args = []string{"--path", filepath.Join(h.fakeHome, "secret.txt")}
		}},
		{"worker argument names home path", func(h *testHome, opts *DispatchOptions) {
			opts.WorkerArgs = []string{"--probe", filepath.Join(h.fakeHome, "secret.txt")}
		}},
		{"prompt names documented live tree", func(h *testHome, opts *DispatchOptions) {
			opts.TaskPrompt = `summarize C:\Linhome\home\AGENTS.md`
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newTestHome(t)
			before := h.snapshot()
			opts := h.options()
			opts.TaskPrompt = "hello"
			test.mutate(h, &opts)
			result, err := Dispatch(opts)
			if err == nil || !journal.IsRefusal(err) {
				t.Fatalf("Dispatch(%s) = (%v, %v), want refusal", test.name, result, err)
			}
			if result != nil {
				t.Fatalf("refused dispatch returned an outcome: %+v", result)
			}
			if entries := h.workEntries(); len(entries) != 0 {
				t.Fatalf("refused dispatch left work dirs behind: %v", entries)
			}
			h.assertHomeUntouched(before, test.name)
		})
	}

	t.Run("input symlink into the home is refused", func(t *testing.T) {
		h := newTestHome(t)
		link := filepath.Join(h.root, "innocent-name.txt")
		if err := os.Symlink(filepath.Join(h.fakeHome, "secret.txt"), link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		opts := h.options()
		opts.TaskPrompt = "hello"
		opts.Inputs = []string{link}
		result, err := Dispatch(opts)
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("symlinked input = (%v, %v), want refusal", result, err)
		}
	})
}

func TestDispatchTimeoutKillsTree(t *testing.T) {
	h := newTestHome(t)
	pidFile := filepath.Join(h.root, "tree-pids.json")
	opts := h.options()
	opts.TaskPrompt = "tree"
	opts.Timeout = 1500 * time.Millisecond
	opts.WorkerBin = testMockPath
	opts.WorkerArgs = []string{"--mode", "tree", "--pid-file", pidFile}
	started := time.Now()
	result, err := Dispatch(opts)
	elapsed := time.Since(started)
	if err == nil || result == nil {
		t.Fatalf("Dispatch tree timeout = (%v, %v), want outcome and error", result, err)
	}
	if result.Status != DispatchTimeout || result.ExitCode != 1 {
		t.Fatalf("result = %+v, want timeout/1", result)
	}
	if journal.IsUsage(err) || journal.IsData(err) || journal.IsRefusal(err) {
		t.Fatalf("timeout error classification = %v, want runtime", err)
	}
	if result.Result != nil {
		t.Fatalf("timeout accepted a result: %+v", result.Result)
	}
	if elapsed > 20*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
	if _, err := os.Stat(result.WorkDir); err != nil {
		t.Fatalf("timeout evidence was removed: %v", err)
	}
	var record struct {
		WorkerPID int `json:"worker_pid"`
		ChildPID  int `json:"child_pid"`
	}
	readJSONFile(t, pidFile, &record)
	if record.WorkerPID <= 0 || record.ChildPID <= 0 || record.WorkerPID == record.ChildPID {
		t.Fatalf("tree pid record = %+v", record)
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
			t.Fatalf("process tree still alive after timeout: worker(%d)=%v child(%d)=%v", record.WorkerPID, workerErr, record.ChildPID, childErr)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestDispatchMockSleepTimeout(t *testing.T) {
	h := newTestHome(t)
	opts := h.options()
	opts.TaskPrompt = "sleep long"
	opts.MockOp = MockSleep
	opts.MockSleepMS = 10000
	opts.Timeout = 400 * time.Millisecond
	started := time.Now()
	result, err := Dispatch(opts)
	elapsed := time.Since(started)
	if err == nil || result == nil || result.Status != DispatchTimeout {
		t.Fatalf("Dispatch sleep timeout = (%+v, %v)", result, err)
	}
	if result.ExitCode != 1 || result.Result != nil {
		t.Fatalf("result = %+v", result)
	}
	if elapsed > 8*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
}

func TestDispatchRejectsUntrustedOutboxes(t *testing.T) {
	cases := []struct {
		name        string
		mode        string
		wantStatus  string
		wantCode    int
		wantRefusal bool
		wantData    bool
	}{
		{"malformed result json", "malformed", DispatchRejected, 3, false, true},
		{"missing manifest", "missing-manifest", DispatchRejected, 3, false, true},
		{"artifact hash mismatch", "hash-mismatch", DispatchRejected, 3, false, true},
		{"unlisted extra file", "extra-file", DispatchRejected, 3, false, true},
		{"manifest path traversal", "traversal", DispatchRefused, 4, true, false},
		{"result token mismatch", "wrong-token", DispatchRefused, 4, true, false},
		{"result task mismatch", "wrong-task", DispatchRefused, 4, true, false},
		{"worker exit mismatch", "bad-exit", DispatchRejected, 3, false, true},
		{"worker refusal", "refuse", DispatchRefused, 4, true, false},
		{"worker usage error", "usage", DispatchRejected, 3, false, true},
		{"worker crash", "crash", DispatchFailed, 1, false, false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newTestHome(t)
			before := h.snapshot()
			opts := h.options()
			opts.TaskPrompt = "untrusted"
			opts.WorkerBin = testMockPath
			opts.WorkerArgs = []string{"--mode", test.mode}
			result, err := Dispatch(opts)
			if result == nil || err == nil {
				t.Fatalf("Dispatch(%s) = (%+v, %v), want outcome and error", test.name, result, err)
			}
			if result.Status != test.wantStatus || result.ExitCode != test.wantCode {
				t.Fatalf("result status/code = %s/%d, want %s/%d (error=%v)", result.Status, result.ExitCode, test.wantStatus, test.wantCode, err)
			}
			switch {
			case test.wantRefusal:
				if !journal.IsRefusal(err) {
					t.Fatalf("error %v is not a refusal", err)
				}
			case test.wantData:
				if !journal.IsData(err) {
					t.Fatalf("error %v is not a data/verification error", err)
				}
			default:
				if journal.IsUsage(err) || journal.IsData(err) || journal.IsRefusal(err) {
					t.Fatalf("crash error %v should be a runtime error", err)
				}
			}
			if test.mode == "bad-exit" {
				if result.Result == nil {
					t.Fatal("bad-exit outcome should retain the verified result as evidence")
				}
			} else if result.Result != nil {
				t.Fatalf("outcome accepted an untrusted result: %+v", result.Result)
			}
			if _, statErr := os.Stat(result.WorkDir); statErr != nil {
				t.Fatalf("evidence work dir missing: %v", statErr)
			}
			if test.mode == "refuse" {
				if !strings.Contains(err.Error(), "refused") {
					t.Fatalf("refusal error = %v", err)
				}
				if strings.ContainsAny(result.WorkerStderr, "\x1b") || strings.ContainsAny(result.Error, "\x1b") {
					t.Fatalf("worker diagnostics were not sanitized in the outcome: %q", result.Error)
				}
			}
			h.assertHomeUntouched(before, test.name)
		})
	}
}

func TestDispatchOversizeArtifact(t *testing.T) {
	t.Run("external worker oversized artifact is rejected by the home", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = "big"
		opts.WorkerBin = testMockPath
		opts.WorkerArgs = []string{"--mode", "oversize", "--bytes", "1048576"}
		opts.Limits = Limits{MaxStdoutBytes: 4096, MaxStderrBytes: 1024, MaxArtifactBytes: 65536, MaxTotalBytes: 2 * 1024 * 1024, MaxArtifacts: 8}
		result, err := Dispatch(opts)
		if err == nil || !journal.IsData(err) {
			t.Fatalf("oversize artifact = (%+v, %v), want data error", result, err)
		}
		if result.Status != DispatchRejected || result.ExitCode != 3 {
			t.Fatalf("result = %+v", result)
		}
		if !strings.Contains(err.Error(), "budget") {
			t.Fatalf("error does not mention the budget: %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(result.WorkDir, "outbox", "artifacts", "big.bin")); statErr != nil {
			t.Fatalf("evidence for the oversized artifact is missing: %v", statErr)
		}
		if _, statErr := os.Stat(h.inbox); statErr == nil {
			t.Fatal("oversized result created an inbox")
		}
	})

	t.Run("worker enforces the stdout cap and reports a failed task", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = strings.Repeat("x", 2048)
		opts.MockOp = MockEcho
		opts.Limits = Limits{MaxStdoutBytes: 512, MaxStderrBytes: 256, MaxArtifactBytes: 4096, MaxTotalBytes: 8192, MaxArtifacts: 4}
		result, err := Dispatch(opts)
		if err == nil || result == nil {
			t.Fatalf("stdout cap = (%+v, %v), want failed task", result, err)
		}
		if journal.IsUsage(err) || journal.IsData(err) || journal.IsRefusal(err) {
			t.Fatalf("stdout cap error = %v, want runtime failure", err)
		}
		if result.Status != DispatchFailed || result.ExitCode != 1 || result.Result == nil {
			t.Fatalf("result = %+v", result)
		}
		if result.Result.Status != StatusFailed || !strings.Contains(result.Result.Error, "output budget exceeded") {
			t.Fatalf("worker result = %+v", result.Result)
		}
		stdout, readErr := os.ReadFile(filepath.Join(result.WorkDir, "outbox", StdoutFile))
		if readErr != nil {
			t.Fatalf("read stdout: %v", readErr)
		}
		if len(stdout) != 512 {
			t.Fatalf("stdout file is %d bytes, want the 512-byte cap", len(stdout))
		}
	})

	t.Run("worker enforces the total payload cap", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = strings.Repeat("y", 1100)
		opts.MockOp = MockArtifact
		opts.Limits = Limits{MaxStdoutBytes: 1500, MaxStderrBytes: 256, MaxArtifactBytes: 4096, MaxTotalBytes: 2048, MaxArtifacts: 4}
		result, err := Dispatch(opts)
		if err == nil || result == nil {
			t.Fatalf("total cap = (%+v, %v), want failed task", result, err)
		}
		if result.Status != DispatchFailed || result.ExitCode != 1 || result.Result == nil {
			t.Fatalf("result = %+v", result)
		}
		if result.Result.Status != StatusFailed || !strings.Contains(result.Result.Error, "total payload budget exceeded") {
			t.Fatalf("worker result = %+v", result.Result)
		}
		if len(result.Result.Artifacts) != 0 {
			t.Fatalf("over-budget artifact survived: %+v", result.Result.Artifacts)
		}
		if _, statErr := os.Stat(filepath.Join(result.WorkDir, "outbox", "artifacts", "report.txt")); statErr == nil {
			t.Fatal("over-budget artifact file was left in the outbox")
		}
	})
}

func TestDispatchExecAllowlistAndDSHAdapter(t *testing.T) {
	t.Run("exec harness with allowlisted mock worker", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = "exec task"
		opts.Harness = HarnessExec
		opts.Program = "mock"
		opts.Allow = []AllowEntry{{Name: "mock", Path: testMockPath}}
		opts.Args = []string{"--mode", "artifact"}
		result, err := Dispatch(opts)
		if err != nil {
			t.Fatalf("Dispatch: %v", err)
		}
		if result.Status != DispatchOK || result.Result == nil || len(result.Result.Artifacts) != 1 {
			t.Fatalf("result = %+v", result)
		}
		if result.Result.Artifacts[0].Path != "artifacts/harness-report.txt" {
			t.Fatalf("artifacts = %+v", result.Result.Artifacts)
		}
		content, err := os.ReadFile(filepath.Join(result.WorkDir, "outbox", "artifacts", "harness-report.txt"))
		if err != nil {
			t.Fatalf("read artifact: %v", err)
		}
		if !strings.Contains(string(content), "exec task") {
			t.Fatalf("artifact = %q", string(content))
		}
	})

	t.Run("unallowlisted program is refused before spawn", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = "nope"
		opts.Harness = HarnessExec
		opts.Program = "evil"
		result, err := Dispatch(opts)
		if err == nil || !journal.IsUsage(err) || result != nil {
			t.Fatalf("unallowlisted program = (%v, %v), want usage error", result, err)
		}
		if entries := h.workEntries(); len(entries) != 0 {
			t.Fatalf("refused dispatch left work dirs behind: %v", entries)
		}
	})

	t.Run("dsh-headless adapter with fake dsh in a disposable DSH home", func(t *testing.T) {
		h := newTestHome(t)
		before := h.snapshot()
		opts := h.options()
		opts.TaskPrompt = "say hi from dsh"
		opts.Harness = HarnessDSHHeadless
		opts.Allow = []AllowEntry{{Name: HarnessDSHHeadless, Path: testMockPath}}
		result, err := Dispatch(opts)
		if err != nil {
			t.Fatalf("Dispatch: %v", err)
		}
		if result.Status != DispatchOK || result.Result == nil {
			t.Fatalf("result = %+v", result)
		}
		stdout, err := os.ReadFile(filepath.Join(result.WorkDir, "outbox", StdoutFile))
		if err != nil {
			t.Fatalf("read stdout: %v", err)
		}
		if !strings.Contains(string(stdout), "offline fake dsh worker: say hi from dsh") {
			t.Fatalf("dsh stdout = %q", string(stdout))
		}
		if len(result.Result.Artifacts) != 1 || result.Result.Artifacts[0].Path != "artifacts/dsh-output.jsonl" {
			t.Fatalf("artifacts = %+v", result.Result.Artifacts)
		}
		var marker map[string]string
		readJSONFile(t, filepath.Join(result.WorkDir, "work", "dsh-home", "sessions", "probe.jsonl"), &marker)
		if marker["prompt"] != "say hi from dsh" || marker["profile"] != "headless" {
			t.Fatalf("fake dsh marker = %v", marker)
		}
		if marker["dsh_home"] != filepath.Join(result.WorkDir, "work", "dsh-home") {
			t.Fatalf("fake dsh DSH_HOME = %q", marker["dsh_home"])
		}
		if _, statErr := os.Stat(filepath.Join(h.fakeHome, "sessions", "probe.jsonl")); statErr == nil {
			t.Fatal("dsh adapter wrote into the home's DSH home")
		}
		h.assertHomeUntouched(before, "dsh-headless adapter")
	})

	t.Run("dsh-headless without dsh allowlist is refused", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = "no dsh"
		opts.Harness = HarnessDSHHeadless
		result, err := Dispatch(opts)
		if err == nil || !journal.IsUsage(err) || result != nil {
			t.Fatalf("dsh-headless without allowlist = (%v, %v), want usage error", result, err)
		}
	})
}

func TestDispatchInputsCopied(t *testing.T) {
	h := newTestHome(t)
	inputDir := filepath.Join(h.root, "inputs")
	writeTestFile(t, filepath.Join(inputDir, "notes.txt"), []byte("input payload"), 0o600)
	opts := h.options()
	opts.TaskPrompt = "with input"
	opts.MockOp = MockEcho
	opts.Inputs = []string{filepath.Join(inputDir, "notes.txt")}
	result, err := Dispatch(opts)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != DispatchOK {
		t.Fatalf("result = %+v", result)
	}
	var task Task
	readJSONFile(t, filepath.Join(result.WorkDir, TaskFile), &task)
	if len(task.Inputs) != 1 || task.Inputs[0].Name != "notes.txt" || task.Inputs[0].Bytes != int64(len("input payload")) {
		t.Fatalf("task inputs = %+v", task.Inputs)
	}
	copied, err := os.ReadFile(filepath.Join(result.WorkDir, "input", "notes.txt"))
	if err != nil {
		t.Fatalf("read copied input: %v", err)
	}
	if string(copied) != "input payload" {
		t.Fatalf("copied input = %q", string(copied))
	}

	t.Run("duplicate input basenames are refused", func(t *testing.T) {
		h2 := newTestHome(t)
		otherDir := filepath.Join(h2.root, "other-inputs")
		writeTestFile(t, filepath.Join(h2.root, "inputs", "notes.txt"), []byte("one"), 0o600)
		writeTestFile(t, filepath.Join(otherDir, "notes.txt"), []byte("two"), 0o600)
		opts := h2.options()
		opts.TaskPrompt = "dup"
		opts.Inputs = []string{filepath.Join(h2.root, "inputs", "notes.txt"), filepath.Join(otherDir, "notes.txt")}
		result, err := Dispatch(opts)
		if err == nil || !journal.IsUsage(err) || result != nil {
			t.Fatalf("duplicate input = (%v, %v), want usage error", result, err)
		}
	})
}

func TestDispatchAdoptRefusalsAndCleanup(t *testing.T) {
	t.Run("adopting a non-artifact is a usage error", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = "no artifacts"
		opts.MockOp = MockEcho
		opts.Adopt = []string{"stdout.txt"}
		opts.Inbox = h.inbox
		result, err := Dispatch(opts)
		if err == nil || !journal.IsUsage(err) || result == nil {
			t.Fatalf("adopt non-artifact = (%+v, %v), want usage error with outcome", result, err)
		}
		if result.Status != DispatchOK || result.ExitCode != 2 || len(result.Adopted) != 0 {
			t.Fatalf("result = %+v", result)
		}
		entries, readErr := os.ReadDir(h.inbox)
		if readErr != nil {
			t.Fatalf("read inbox: %v", readErr)
		}
		if len(entries) != 0 {
			t.Fatalf("failed adoption left files in the inbox: %v", entries)
		}
	})

	t.Run("adopt without inbox is a usage error before any work dir", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = "adopt"
		opts.MockOp = MockArtifact
		opts.Adopt = []string{"artifacts/report.txt"}
		result, err := Dispatch(opts)
		if err == nil || !journal.IsUsage(err) || result != nil {
			t.Fatalf("adopt without inbox = (%v, %v), want usage error", result, err)
		}
		if entries := h.workEntries(); len(entries) != 0 {
			t.Fatalf("refused adopt left work dirs: %v", entries)
		}
	})

	t.Run("inbox overlapping the work root is refused", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = "overlap"
		opts.MockOp = MockArtifact
		opts.Adopt = []string{"artifacts/report.txt"}
		opts.Inbox = h.workRoot
		result, err := Dispatch(opts)
		if err == nil || !journal.IsRefusal(err) || result != nil {
			t.Fatalf("overlapping inbox = (%+v, %v), want refusal", result, err)
		}
		if entries := h.workEntries(); len(entries) != 0 {
			t.Fatalf("refused overlap left work dirs: %v", entries)
		}
	})

	t.Run("failed task with --adopt adopts nothing", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = "fail"
		opts.WorkerBin = testMockPath
		opts.WorkerArgs = []string{"--mode", "task-fail"}
		opts.Adopt = []string{"artifacts/worker-report.txt"}
		opts.Inbox = h.inbox
		result, err := Dispatch(opts)
		if err == nil || result == nil {
			t.Fatalf("failed task = (%+v, %v)", result, err)
		}
		if result.Status != DispatchFailed || result.ExitCode != 1 || result.Result == nil || result.Result.Status != StatusFailed {
			t.Fatalf("result = %+v", result)
		}
		if len(result.Adopted) != 0 {
			t.Fatalf("failed task adopted artifacts: %+v", result.Adopted)
		}
		entries, readErr := os.ReadDir(h.inbox)
		if readErr != nil {
			t.Fatalf("read inbox: %v", readErr)
		}
		if len(entries) != 0 {
			t.Fatalf("failed task wrote to the inbox: %v", entries)
		}
	})

	t.Run("cleanup removes a successful work dir", func(t *testing.T) {
		h := newTestHome(t)
		opts := h.options()
		opts.TaskPrompt = "cleanup"
		opts.MockOp = MockEcho
		opts.Cleanup = true
		result, err := Dispatch(opts)
		if err != nil {
			t.Fatalf("Dispatch: %v", err)
		}
		if result.Status != DispatchOK {
			t.Fatalf("result = %+v", result)
		}
		if _, statErr := os.Stat(result.WorkDir); !os.IsNotExist(statErr) {
			t.Fatalf("cleanup left the work dir: %v", statErr)
		}
	})
}

func TestDispatchWritesOnlyWorkAndInbox(t *testing.T) {
	root := t.TempDir()
	fakeHome := filepath.Join(root, "live-home")
	writeTestFile(t, filepath.Join(fakeHome, "AGENTS.md"), []byte("anchors"), 0o600)
	writeTestFile(t, filepath.Join(fakeHome, "memory.sqlite3"), []byte("MEMORY"), 0o600)
	writeTestFile(t, filepath.Join(fakeHome, "sessions", "s1", "session.v4.jsonl.zstd"), []byte("SESSION"), 0o600)
	writeTestFile(t, filepath.Join(fakeHome, ".credentials.yaml"), []byte("KEY: secret"), 0o600)
	t.Setenv("DSH_HOME", fakeHome)
	t.Setenv("DEEPSEEK_API_KEY", testProviderSecret)
	workRoot := filepath.Join(root, "work-root")
	inbox := filepath.Join(root, "inbox")
	if err := os.MkdirAll(workRoot, 0o700); err != nil {
		t.Fatalf("mkdir work root: %v", err)
	}
	before := snapshotTree(t, root)
	opts := DispatchOptions{
		TaskPrompt: "M18 write audit",
		MockOp:     MockArtifact,
		WorkRoot:   workRoot,
		WorkerBin:  testLinPath,
		Adopt:      []string{"artifacts/report.txt"},
		Inbox:      inbox,
		Timeout:    15 * time.Second,
	}
	result, err := Dispatch(opts)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != DispatchOK {
		t.Fatalf("result = %+v", result)
	}
	after := snapshotTree(t, root)
	relWork, err := filepath.Rel(root, result.WorkDir)
	if err != nil {
		t.Fatalf("rel work dir: %v", err)
	}
	relInbox, err := filepath.Rel(root, filepath.Join(inbox, result.TaskID))
	if err != nil {
		t.Fatalf("rel inbox task dir: %v", err)
	}
	allowedWork := filepath.ToSlash(relWork) + "/"
	allowedInbox := filepath.ToSlash(relInbox) + "/"
	relHome, err := filepath.Rel(root, fakeHome)
	if err != nil {
		t.Fatalf("rel fake home: %v", err)
	}
	homePrefix := filepath.ToSlash(relHome) + "/"
	for path, digest := range after {
		if old, existed := before[path]; existed {
			if old != digest {
				t.Fatalf("dispatch modified an existing file outside its outputs: %s", path)
			}
			continue
		}
		slash := filepath.ToSlash(path)
		switch {
		case strings.HasPrefix(slash, allowedWork):
			continue
		case strings.HasPrefix(slash, allowedInbox):
			continue
		default:
			t.Fatalf("dispatch created a file outside its work dir and reviewed inbox: %s", path)
		}
	}
	for path := range before {
		if _, still := after[path]; !still {
			t.Fatalf("dispatch removed an existing file: %s", path)
		}
	}
	// The home's memory/journal/credentials files are untouched, and nothing
	// worker-derived landed in them.
	for _, name := range []string{"memory.sqlite3", "sessions", ".credentials.yaml"} {
		for path := range after {
			if strings.HasPrefix(filepath.ToSlash(path), homePrefix) {
				continue
			}
			if strings.Contains(filepath.ToSlash(path), "/"+name) {
				t.Fatalf("dispatch created a home-like path outside the home: %s", path)
			}
		}
	}
	inboxEntries, err := os.ReadDir(filepath.Join(inbox, result.TaskID))
	if err != nil {
		t.Fatalf("read inbox task dir: %v", err)
	}
	names := make([]string, 0, len(inboxEntries))
	for _, entry := range inboxEntries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "adoption.json,report.txt" {
		t.Fatalf("inbox task dir contents = %v", names)
	}
}

func TestDispatchWorkerDiagnosticsAreBounded(t *testing.T) {
	h := newTestHome(t)
	opts := h.options()
	opts.TaskPrompt = "spam"
	opts.WorkerBin = testMockPath
	opts.WorkerArgs = []string{"--mode", "spam"}
	result, err := Dispatch(opts)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if result.Status != DispatchOK {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.WorkerStderr, "[truncated") {
		t.Fatalf("large stderr was not truncated: %d bytes, %q", len(result.WorkerStderr), result.WorkerStderr[:minInt(len(result.WorkerStderr), 80)])
	}
	if len(result.WorkerStderr) > MaxWorkerDiagnosticBytes+64 {
		t.Fatalf("captured worker stderr is %d bytes; cap is %d", len(result.WorkerStderr), MaxWorkerDiagnosticBytes)
	}
}

func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}

func TestDispatchReadOnlyHomeFenceSanity(t *testing.T) {
	// Guard rail for the tests themselves: the sentinel home must sit under a
	// temp directory and outside the real live fences.
	h := newTestHome(t)
	for _, fence := range []string{`C:\Linhome`, `C:\Linhome\home`} {
		if journal.IsPathWithin(h.fakeHome, fence) {
			t.Fatalf("test fake home %s overlaps %s", h.fakeHome, fence)
		}
	}
}
