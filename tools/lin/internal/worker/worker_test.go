package worker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
)

func replaceEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		equals := strings.IndexByte(entry, '=')
		if equals > 0 && strings.EqualFold(entry[:equals], key) {
			continue
		}
		out = append(out, entry)
	}
	if value != "" {
		out = append(out, key+"="+value)
	}
	return out
}

func envLookupTest(env []string, key string) (string, bool) {
	for _, entry := range env {
		equals := strings.IndexByte(entry, '=')
		if equals > 0 && strings.EqualFold(entry[:equals], key) {
			return entry[equals+1:], true
		}
	}
	return "", false
}

func TestBuildWorkerEnvScrubsAndAudits(t *testing.T) {
	root := t.TempDir()
	fakeHome := filepath.Join(root, "live-home")
	workDir := filepath.Join(root, "wrap")
	for _, dir := range []string{fakeHome, workDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	t.Setenv("DSH_HOME", fakeHome)
	if err := prepareWorkLayout(workDir); err != nil {
		t.Fatalf("prepare work layout: %v", err)
	}
	source := []string{
		"DSH_HOME=" + fakeHome,
		"DEEPSEEK_API_KEY=sk-live-provider-secret",
		"LINHOME_HOME=" + fakeHome,
		"GOFLAGS=-mod=mod",
		"USERPROFILE=C:\\Users\\Somebody",
		"HOME=/home/somebody",
		"TEMP=" + filepath.Join(fakeHome, "tmp"),
		"HOMEDRIVE=C:",
		"HOMEPATH=\\Users\\Somebody",
		"SystemRoot=C:\\WINDOWS",
		"PATH=C:\\Linhome\\tools;" + filepath.Join(fakeHome, "bin"),
		"LANG=en_US.UTF-8",
	}
	env := buildWorkerEnv(source, workDir, "task-20261215T000000Z-0123456789abcdef", "per-task-token")
	parsed := parseEnv(env)
	for _, forbidden := range []string{"DSH_HOME", "DEEPSEEK_API_KEY", "LINHOME_HOME", "GOFLAGS", "HOMEDRIVE", "HOMEPATH"} {
		if _, present := parsed[forbidden]; present {
			t.Fatalf("built worker env leaks %s: %v", forbidden, env)
		}
	}
	for _, entry := range env {
		for _, needle := range []string{fakeHome, "C:\\Linhome", "C:\\Users\\Somebody", "sk-live-provider-secret"} {
			if strings.Contains(entry, needle) {
				t.Fatalf("built worker env leaks %q in %q", needle, entry)
			}
		}
	}
	if value, _ := envLookupTest(env, EnvToken); value != "per-task-token" {
		t.Fatalf("worker env token = %q", value)
	}
	if value, _ := envLookupTest(env, EnvWorkDir); value != workDir {
		t.Fatalf("LIN_WORKER_WORKDIR = %q, want %q", value, workDir)
	}
	for _, key := range append(append([]string{}, homeEnvKeys...), tempEnvKeys...) {
		value, present := envLookupTest(env, key)
		if !present || value == "" {
			t.Fatalf("worker env is missing redirected %s", key)
		}
		if !pathWithinDir(value, workDir) {
			t.Fatalf("%s=%q is outside the work directory %q", key, value, workDir)
		}
	}
	if value, _ := envLookupTest(env, "PATH"); strings.Contains(value, "Linhome") || strings.Contains(value, "Somebody") {
		t.Fatalf("minimal PATH leaks a home/user path: %q", value)
	}
	if err := workerEnvAudit(env, workDir); err != nil {
		t.Fatalf("clean worker env was refused: %v", err)
	}

	// Every shape that would leak the home or its secrets must be refused.
	refusals := []struct {
		name string
		env  []string
	}{
		{"DSH_HOME", append(append([]string{}, env...), "DSH_HOME="+fakeHome)},
		{"provider key", append(append([]string{}, env...), "DEEPSEEK_API_KEY=sk-other")},
		{"unknown var", append(append([]string{}, env...), "GOFLAGS=-mod=mod")},
		{"home value fence", replaceEnv(env, "LANG", filepath.Join(fakeHome, "x"))},
		{"real userprofile", replaceEnv(env, "USERPROFILE", "C:\\Users\\Somebody")},
		{"host temp", replaceEnv(env, "TEMP", filepath.Join(fakeHome, "tmp"))},
		{"host tmp", replaceEnv(env, "TMP", filepath.Join(fakeHome, "tmp"))},
		{"missing token", replaceEnv(env, EnvToken, "")},
		{"homedrive", append(append([]string{}, env...), "HOMEDRIVE=C:")},
	}
	for _, test := range refusals {
		t.Run(test.name, func(t *testing.T) {
			err := workerEnvAudit(test.env, workDir)
			if err == nil || !journal.IsRefusal(err) {
				t.Fatalf("workerEnvAudit(%s) = %v, want refusal", test.name, err)
			}
		})
	}
}

func TestWorkerRefusesHomeWorkDirAndTaskPaths(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("DSH_HOME", fakeHome)
	if err := os.MkdirAll(filepath.Join(fakeHome, "work"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	_, err := RunWorker(RunOptions{WorkDir: filepath.Join(fakeHome, "work"), Env: os.Environ()})
	if err == nil || !journal.IsRefusal(err) {
		t.Fatalf("worker accepted a work directory inside the live home: %v", err)
	}

	fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockEcho, Prompt: "read " + filepath.Join(fakeHome, "secret.txt")}, nil)
	_, err = RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()})
	if err == nil || !journal.IsRefusal(err) {
		t.Fatalf("worker accepted a task prompt naming a live home path: %v", err)
	}
	if entries, readErr := os.ReadDir(OutboxPath(fixture.workDir)); readErr != nil || len(entries) != 0 {
		t.Fatalf("refused worker wrote outbox evidence: entries=%v err=%v", entries, readErr)
	}
}

func TestWorkerRefusesBadTokenAndBadEnv(t *testing.T) {
	fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockEcho, Prompt: "hello"}, nil)
	env := fixture.cleanEnv()

	t.Run("missing token", func(t *testing.T) {
		_, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: replaceEnv(env, EnvToken, "")})
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("missing token = %v, want refusal", err)
		}
	})
	t.Run("wrong token", func(t *testing.T) {
		wrong := buildWorkerEnv(os.Environ(), fixture.workDir, fixture.task.TaskID, "not-the-token")
		_, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: wrong})
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("wrong token = %v, want refusal", err)
		}
	})
	t.Run("polluted environment", func(t *testing.T) {
		_, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: append(append([]string{}, env...), "DSH_HOME="+t.TempDir())})
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("polluted env = %v, want refusal", err)
		}
	})
	t.Run("home-like environment", func(t *testing.T) {
		_, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: os.Environ()})
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("ambient home env = %v, want refusal", err)
		}
	})
}

func TestRunWorkerMockOps(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("DSH_HOME", fakeHome)
	t.Setenv("DEEPSEEK_API_KEY", "sk-m18-provider-secret")
	writeTestFile(t, filepath.Join(fakeHome, "secret.txt"), []byte("M18-HOME-SECRET"), 0o600)

	t.Run("echo", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockEcho, Prompt: "hello M18"}, nil)
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusOK || result.ExitCode != 0 {
			t.Fatalf("result = %+v, want ok", result)
		}
		verified, err := verifyOutbox(fixture.workDir, &fixture.task)
		if err != nil {
			t.Fatalf("verifyOutbox: %v", err)
		}
		if verified.Result.Stdout.Bytes == 0 || verified.Result.Stdout.SHA256 == "" {
			t.Fatalf("stdout ref = %+v", verified.Result.Stdout)
		}
		stdoutBytes, err := os.ReadFile(filepath.Join(OutboxPath(fixture.workDir), StdoutFile))
		if err != nil {
			t.Fatalf("read stdout: %v", err)
		}
		if string(stdoutBytes) != "mock worker echo: hello M18\n" {
			t.Fatalf("stdout = %q", string(stdoutBytes))
		}
		// The token is never written to the work directory or its outbox.
		assertNoSecretUnder(t, fixture.workDir, fixture.token, "worker outbox")
	})

	t.Run("artifact", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockArtifact, Prompt: "make a report"}, nil)
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusOK || len(result.Artifacts) != 1 || result.Artifacts[0].Path != "artifacts/report.txt" {
			t.Fatalf("result = %+v", result)
		}
		verified, err := verifyOutbox(fixture.workDir, &fixture.task)
		if err != nil {
			t.Fatalf("verifyOutbox: %v", err)
		}
		if verified.Result.Artifacts[0].MediaType != "text/plain" {
			t.Fatalf("artifact media type = %q", verified.Result.Artifacts[0].MediaType)
		}
		content, err := os.ReadFile(filepath.Join(OutboxPath(fixture.workDir), "artifacts", "report.txt"))
		if err != nil {
			t.Fatalf("read artifact: %v", err)
		}
		if !strings.Contains(string(content), "make a report") {
			t.Fatalf("artifact content = %q", string(content))
		}
	})

	t.Run("fail", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockFail, Prompt: "fail"}, nil)
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusFailed || result.ExitCode != 3 || !strings.Contains(result.Error, "requested a failure") {
			t.Fatalf("result = %+v", result)
		}
		if _, err := verifyOutbox(fixture.workDir, &fixture.task); err != nil {
			t.Fatalf("verifyOutbox on failed result: %v", err)
		}
	})

	t.Run("env-probe", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockEnvProbe, Prompt: "probe"}, nil)
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusOK {
			t.Fatalf("result = %+v", result)
		}
		var probe struct {
			Cwd           string            `json:"cwd"`
			FakeHome      string            `json:"fake_home"`
			Temp          string            `json:"temp"`
			TokenRedacted bool              `json:"token_redacted"`
			Env           map[string]string `json:"env"`
		}
		readJSONFile(t, filepath.Join(OutboxPath(fixture.workDir), "artifacts", "env.json"), &probe)
		if !probe.TokenRedacted || probe.Env["LIN_WORKER_TOKEN"] != "<redacted>" {
			t.Fatalf("token was not redacted: %+v", probe.Env["LIN_WORKER_TOKEN"])
		}
		for _, key := range []string{"DSH_HOME", "DEEPSEEK_API_KEY", "LINHOME_HOME", "GOFLAGS"} {
			if _, present := probe.Env[key]; present {
				t.Fatalf("env probe leaked %s: %v", key, probe.Env[key])
			}
		}
		for key, value := range probe.Env {
			for _, needle := range []string{fakeHome, "C:\\Linhome", "sk-m18-provider-secret", "M18-HOME-SECRET"} {
				if strings.Contains(value, needle) {
					t.Fatalf("env probe leaked %q in %s=%q", needle, key, value)
				}
			}
		}
		for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "TMPDIR"} {
			value := probe.Env[key]
			if value == "" || !pathWithinDir(value, fixture.workDir) {
				t.Fatalf("env probe %s=%q is not inside the work directory", key, value)
			}
		}
		if probe.Env["PATH"] == "" || strings.Contains(probe.Env["PATH"], "Linhome") {
			t.Fatalf("env probe PATH = %q", probe.Env["PATH"])
		}
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatalf("getwd: %v", err)
		}
		if probe.Cwd != cwd {
			t.Fatalf("worker cwd = %q, want the test process cwd %q (dispatch sets cwd=workDir)", probe.Cwd, cwd)
		}
		if _, err := verifyOutbox(fixture.workDir, &fixture.task); err != nil {
			t.Fatalf("verifyOutbox: %v", err)
		}
	})

	t.Run("oversize is refused by the worker", func(t *testing.T) {
		limits := fillLimits(Limits{MaxStdoutBytes: 1024, MaxStderrBytes: 1024, MaxArtifactBytes: 1024, MaxTotalBytes: 8192})
		fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockOversize, Prompt: "too big", MockBytes: 4096, Limits: limits}, nil)
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusFailed || result.ExitCode == 0 || !strings.Contains(result.Error, "budget") {
			t.Fatalf("result = %+v, want failed budget", result)
		}
		if len(result.Artifacts) != 0 {
			t.Fatalf("oversize result lists artifacts: %+v", result.Artifacts)
		}
		if _, err := os.Stat(filepath.Join(OutboxPath(fixture.workDir), "artifacts", "oversize.bin")); err == nil {
			t.Fatal("oversize artifact was left in the outbox")
		}
		if _, err := verifyOutbox(fixture.workDir, &fixture.task); err != nil {
			t.Fatalf("verifyOutbox on budget-failed result: %v", err)
		}
	})
}

func TestRunWorkerExecHarness(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	allow := []AllowEntry{{Name: "mock", Path: testMockPath}}

	t.Run("artifact", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessExec, Program: "mock", Args: []string{"--mode", "artifact"}, Prompt: "exec prompt"}, nil)
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv(), Allow: allow})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusOK || result.ExitCode != 0 {
			t.Fatalf("result = %+v", result)
		}
		if len(result.Artifacts) != 1 || result.Artifacts[0].Path != "artifacts/harness-report.txt" {
			t.Fatalf("artifacts = %+v", result.Artifacts)
		}
		content, err := os.ReadFile(filepath.Join(OutboxPath(fixture.workDir), "artifacts", "harness-report.txt"))
		if err != nil {
			t.Fatalf("read artifact: %v", err)
		}
		if !strings.Contains(string(content), "exec prompt") {
			t.Fatalf("harness did not receive the prompt on stdin: %q", string(content))
		}
		if _, err := verifyOutbox(fixture.workDir, &fixture.task); err != nil {
			t.Fatalf("verifyOutbox: %v", err)
		}
		assertNoSecretUnder(t, fixture.workDir, fixture.token, "exec harness outbox")
	})

	t.Run("harness environment has no token or home", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessExec, Program: "mock", Args: []string{"--mode", "env-dump"}, Prompt: "dump"}, nil)
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv(), Allow: allow})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusOK {
			t.Fatalf("result = %+v", result)
		}
		var probe struct {
			Cwd            string            `json:"cwd"`
			Prompt         string            `json:"prompt"`
			Env            map[string]string `json:"env"`
			Home           string            `json:"home"`
			UserProfile    string            `json:"userprofile"`
			Temp           string            `json:"temp"`
			TokenPresent   bool              `json:"token_present"`
			DSHHomePresent bool              `json:"dsh_home_present"`
		}
		readJSONFile(t, filepath.Join(OutboxPath(fixture.workDir), "artifacts", "harness-env.json"), &probe)
		if probe.TokenPresent {
			t.Fatal("harness environment includes LIN_WORKER_TOKEN")
		}
		if probe.DSHHomePresent {
			t.Fatal("harness environment includes DSH_HOME")
		}
		if probe.Prompt != "dump" {
			t.Fatalf("harness stdin prompt = %q", probe.Prompt)
		}
		if probe.Cwd != ScratchPath(fixture.workDir) {
			t.Fatalf("harness cwd = %q, want %q", probe.Cwd, ScratchPath(fixture.workDir))
		}
		for _, key := range []string{"LIN_WORKER_TOKEN", "DSH_HOME", "DEEPSEEK_API_KEY"} {
			if _, present := probe.Env[key]; present {
				t.Fatalf("harness env leaked %s", key)
			}
		}
		for _, value := range []string{probe.Home, probe.UserProfile, probe.Temp} {
			if !pathWithinDir(value, fixture.workDir) {
				t.Fatalf("harness home/temp %q is outside the work directory", value)
			}
		}
		assertNoSecretUnder(t, fixture.workDir, fixture.token, "harness env outbox")
	})

	t.Run("harness failure", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessExec, Program: "mock", Args: []string{"--mode", "fail"}, Prompt: "fail"}, nil)
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv(), Allow: allow})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusFailed || result.ExitCode != 7 {
			t.Fatalf("result = %+v, want failed exit 7", result)
		}
		if _, err := verifyOutbox(fixture.workDir, &fixture.task); err != nil {
			t.Fatalf("verifyOutbox: %v", err)
		}
	})

	t.Run("harness artifact over budget is rejected by the worker", func(t *testing.T) {
		limits := fillLimits(Limits{MaxStdoutBytes: 1024, MaxStderrBytes: 1024, MaxArtifactBytes: 512, MaxTotalBytes: 4096})
		fixture := newRunFixture(t, Task{Harness: HarnessExec, Program: "mock", Args: []string{"--mode", "oversize", "--bytes", "2048"}, Prompt: "big", Limits: limits}, nil)
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv(), Allow: allow})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusFailed || !strings.Contains(result.Error, "artifacts:") {
			t.Fatalf("result = %+v, want failed artifact budget", result)
		}
		if len(result.Artifacts) != 0 {
			t.Fatalf("over-budget artifact listed: %+v", result.Artifacts)
		}
		if _, err := verifyOutbox(fixture.workDir, &fixture.task); err != nil {
			t.Fatalf("verifyOutbox: %v", err)
		}
	})

	t.Run("harness artifact with unsafe name is rejected", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessExec, Program: "mock", Args: []string{"--mode", "badname"}, Prompt: "bad"}, nil)
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv(), Allow: allow})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusFailed || !strings.Contains(result.Error, "artifacts:") {
			t.Fatalf("result = %+v, want failed artifact name", result)
		}
		if len(result.Artifacts) != 0 {
			t.Fatalf("unsafe artifact listed: %+v", result.Artifacts)
		}
		if _, err := verifyOutbox(fixture.workDir, &fixture.task); err != nil {
			t.Fatalf("verifyOutbox: %v", err)
		}
	})

	t.Run("harness stdout over budget is killed and reported", func(t *testing.T) {
		limits := fillLimits(Limits{MaxStdoutBytes: 1024, MaxStderrBytes: 1024, MaxArtifactBytes: 4096, MaxTotalBytes: 8192})
		fixture := newRunFixture(t, Task{Harness: HarnessExec, Program: "mock", Args: []string{"--mode", "spam"}, Prompt: "spam", Limits: limits}, nil)
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv(), Allow: allow})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusFailed || !strings.Contains(result.Error, "output budget exceeded") {
			t.Fatalf("result = %+v, want failed output budget", result)
		}
		if result.Stdout.Bytes != 1024 {
			t.Fatalf("captured stdout = %d bytes, want the 1024-byte cap", result.Stdout.Bytes)
		}
		if _, err := verifyOutbox(fixture.workDir, &fixture.task); err != nil {
			t.Fatalf("verifyOutbox: %v", err)
		}
	})

	t.Run("unallowlisted program is refused", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessExec, Program: "evil", Prompt: "nope"}, nil)
		_, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv(), Allow: allow})
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("unallowlisted program = %v, want refusal", err)
		}
	})
}

func TestRunWorkerDSHHeadlessAdapter(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("DSH_HOME", fakeHome)
	writeTestFile(t, filepath.Join(fakeHome, "AGENTS.md"), []byte("home anchors"), 0o600)
	before := snapshotTree(t, fakeHome)
	allow := []AllowEntry{{Name: HarnessDSHHeadless, Path: testMockPath}}

	fixture := newRunFixture(t, Task{Harness: HarnessDSHHeadless, Profile: "headless", Prompt: "say hi from dsh"}, nil)
	result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv(), Allow: allow})
	if err != nil {
		t.Fatalf("RunWorker: %v", err)
	}
	if result.Status != StatusOK || result.ExitCode != 0 {
		t.Fatalf("result = %+v", result)
	}
	stdout, err := os.ReadFile(filepath.Join(OutboxPath(fixture.workDir), StdoutFile))
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	if !strings.Contains(string(stdout), "offline fake dsh worker: say hi from dsh") {
		t.Fatalf("dsh stdout = %q", string(stdout))
	}
	if len(result.Artifacts) != 1 || result.Artifacts[0].Path != "artifacts/dsh-output.jsonl" {
		t.Fatalf("artifacts = %+v", result.Artifacts)
	}
	artifactBytes, err := os.ReadFile(filepath.Join(OutboxPath(fixture.workDir), "artifacts", "dsh-output.jsonl"))
	if err != nil {
		t.Fatalf("read dsh artifact: %v", err)
	}
	if string(artifactBytes) != string(stdout) {
		t.Fatalf("dsh artifact does not mirror stdout")
	}
	// The adapter gave the child a disposable DSH home inside the work dir,
	// never the home's DSH home.
	tempHome := filepath.Join(ScratchPath(fixture.workDir), "dsh-home")
	probePath := filepath.Join(tempHome, "sessions", "probe.jsonl")
	var marker map[string]string
	readJSONFile(t, probePath, &marker)
	if marker["profile"] != "headless" || marker["prompt"] != "say hi from dsh" {
		t.Fatalf("fake dsh marker = %v", marker)
	}
	if marker["dsh_home"] != tempHome {
		t.Fatalf("fake dsh DSH_HOME = %q, want %q", marker["dsh_home"], tempHome)
	}
	assertSnapshotEqual(t, fakeHome, before, "home DSH_HOME during dsh-headless adapter")
	if _, err := os.Stat(filepath.Join(fakeHome, "sessions", "probe.jsonl")); err == nil {
		t.Fatal("dsh-headless adapter wrote into the home's DSH home")
	}
	if _, err := verifyOutbox(fixture.workDir, &fixture.task); err != nil {
		t.Fatalf("verifyOutbox: %v", err)
	}

	// The adapter refuses to run without an allowlisted dsh program.
	fixture2 := newRunFixture(t, Task{Harness: HarnessDSHHeadless, Profile: "headless", Prompt: "no dsh"}, nil)
	_, err = RunWorker(RunOptions{WorkDir: fixture2.workDir, Env: fixture2.cleanEnv()})
	if err == nil || !journal.IsRefusal(err) {
		t.Fatalf("dsh-headless without allowlist = %v, want refusal", err)
	}
}

func TestRunWorkerInputs(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	t.Run("verified input is copied and recorded", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockEcho, Prompt: "with input"}, map[string][]byte{"notes.txt": []byte("input data")})
		if len(fixture.task.Inputs) != 1 || fixture.task.Inputs[0].Name != "notes.txt" {
			t.Fatalf("task inputs = %+v", fixture.task.Inputs)
		}
		result, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()})
		if err != nil {
			t.Fatalf("RunWorker: %v", err)
		}
		if result.Status != StatusOK {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("tampered input is refused", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockEcho, Prompt: "with input"}, map[string][]byte{"notes.txt": []byte("input data")})
		inputPath := filepath.Join(InputPath(fixture.workDir), "notes.txt")
		if err := os.Chmod(inputPath, 0o600); err != nil {
			t.Fatalf("chmod input for tamper: %v", err)
		}
		writeTestFile(t, inputPath, []byte("input data TAMPERED"), 0o400)
		_, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()})
		if err == nil || !journal.IsRefusal(err) || !strings.Contains(err.Error(), "altered") {
			t.Fatalf("tampered input = %v, want refusal", err)
		}
	})

	t.Run("extra input is refused", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockEcho, Prompt: "with input"}, map[string][]byte{"notes.txt": []byte("input data")})
		writeTestFile(t, filepath.Join(InputPath(fixture.workDir), "extra.txt"), []byte("extra"), 0o400)
		_, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()})
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("extra input = %v, want refusal", err)
		}
	})

	t.Run("missing input is refused", func(t *testing.T) {
		fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockEcho, Prompt: "with input"}, map[string][]byte{"notes.txt": []byte("input data")})
		if err := os.Remove(filepath.Join(InputPath(fixture.workDir), "notes.txt")); err != nil {
			t.Fatalf("remove input: %v", err)
		}
		_, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()})
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("missing input = %v, want refusal", err)
		}
	})
}

func TestRunWorkerRefusesNonEmptyOutbox(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockEcho, Prompt: "hello"}, nil)
	writeTestFile(t, filepath.Join(OutboxPath(fixture.workDir), "leftover.txt"), []byte("old evidence"), 0o600)
	_, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()})
	if err == nil || !journal.IsRefusal(err) || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("non-empty outbox = %v, want refusal", err)
	}
}

func TestVerifyOutboxDetectsTampering(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	fixture := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockArtifact, Prompt: "verify"}, nil)
	if _, err := RunWorker(RunOptions{WorkDir: fixture.workDir, Env: fixture.cleanEnv()}); err != nil {
		t.Fatalf("RunWorker: %v", err)
	}
	if _, err := verifyOutbox(fixture.workDir, &fixture.task); err != nil {
		t.Fatalf("verifyOutbox baseline: %v", err)
	}

	// Appending to stdout.txt after the manifest was written is a hash mismatch.
	stdoutPath := filepath.Join(OutboxPath(fixture.workDir), StdoutFile)
	data, err := os.ReadFile(stdoutPath)
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	if err := os.WriteFile(stdoutPath, append(data, []byte("tampered")...), 0o600); err != nil {
		t.Fatalf("tamper stdout: %v", err)
	}
	if _, err := verifyOutbox(fixture.workDir, &fixture.task); err == nil || !journal.IsData(err) {
		t.Fatalf("tampered stdout = %v, want data error", err)
	}

	// Adding an unlisted file is refused even when all listed files verify.
	fixture2 := newRunFixture(t, Task{Harness: HarnessMock, MockOp: MockArtifact, Prompt: "verify"}, nil)
	if _, err := RunWorker(RunOptions{WorkDir: fixture2.workDir, Env: fixture2.cleanEnv()}); err != nil {
		t.Fatalf("RunWorker: %v", err)
	}
	writeTestFile(t, filepath.Join(OutboxPath(fixture2.workDir), "unlisted.txt"), []byte("extra"), 0o600)
	if _, err := verifyOutbox(fixture2.workDir, &fixture2.task); err == nil || !journal.IsData(err) {
		t.Fatalf("unlisted outbox file = %v, want data error", err)
	}
}

func TestValidateTaskUnits(t *testing.T) {
	base := func() Task {
		now := time.Now().UTC()
		return Task{
			Schema:      TaskSchema,
			TaskID:      "task-20261215T000000Z-0123456789abcdef",
			IssuedAt:    now.Format(time.RFC3339Nano),
			TokenSHA256: strings.Repeat("a", 64),
			Harness:     HarnessMock,
			MockOp:      MockEcho,
			Prompt:      "hello",
			Limits:      DefaultLimits(),
		}
	}
	valid := base()
	if err := ValidateTask(&valid); err != nil {
		t.Fatalf("valid task rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*Task)
	}{
		{"schema", func(task *Task) { task.Schema = "other" }},
		{"task id", func(task *Task) { task.TaskID = "task-bad" }},
		{"issued_at", func(task *Task) { task.IssuedAt = "yesterday" }},
		{"token digest", func(task *Task) { task.TokenSHA256 = "zz" }},
		{"harness", func(task *Task) { task.Harness = "shell" }},
		{"mock op", func(task *Task) { task.MockOp = "rm-rf" }},
		{"mock sleep without ms", func(task *Task) { task.MockOp = MockSleep }},
		{"exec without program", func(task *Task) { task.Harness = HarnessExec }},
		{"exec with profile", func(task *Task) {
			task.Harness = HarnessExec
			task.Program = "mock"
			task.Profile = "headless"
		}},
		{"dsh without profile", func(task *Task) {
			task.Harness = HarnessDSHHeadless
			task.MockOp = ""
		}},
		{"mock with args", func(task *Task) { task.Args = []string{"--x"} }},
		{"bad input name", func(task *Task) {
			task.Inputs = []Input{{Name: "../secret", Bytes: 1, SHA256: strings.Repeat("a", 64)}}
		}},
		{"bad limits", func(task *Task) { task.Limits.MaxArtifacts = 0 }},
		{"total below stdout+stderr", func(task *Task) {
			task.Limits.MaxStdoutBytes = 100
			task.Limits.MaxStderrBytes = 100
			task.Limits.MaxTotalBytes = 150
		}},
		{"prompt too long", func(task *Task) { task.Prompt = strings.Repeat("x", MaxPromptBytes+1) }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			task := base()
			test.mutate(&task)
			if err := ValidateTask(&task); err == nil || !journal.IsUsage(err) {
				t.Fatalf("ValidateTask(%s) = %v, want usage error", test.name, err)
			}
		})
	}
}

func TestArtifactPathGrammar(t *testing.T) {
	valid := []string{"artifacts/a.txt", "artifacts/report.txt", "artifacts/sub/dir/notes-1.md"}
	for _, path := range valid {
		if err := validateArtifactPath(path); err != nil {
			t.Fatalf("valid artifact path %q rejected: %v", path, err)
		}
	}
	invalid := []string{
		"", "report.txt", "/artifacts/a.txt", `artifacts\a.txt`, "artifacts/../a.txt",
		"artifacts/./a.txt", "artifacts//a.txt", "artifacts/a b.txt", "artifacts/a:b",
		"artifacts/", "../artifacts/a.txt", "result.json",
	}
	for _, path := range invalid {
		if err := validateArtifactPath(path); err == nil {
			t.Fatalf("invalid artifact path %q accepted", path)
		}
	}
}

func TestSanitizeForDisplay(t *testing.T) {
	dirty := "ok\x1b[31mRED\x1b[0m\nsecond\tline\r\n"
	got := SanitizeForDisplay(dirty, 100)
	if strings.ContainsAny(got, "\x1b\r\n\t") {
		t.Fatalf("sanitized text still carries control characters: %q", got)
	}
	if !strings.Contains(got, "RED") || !strings.Contains(got, "second") {
		t.Fatalf("sanitized text lost content: %q", got)
	}
	if long := SanitizeForDisplay(strings.Repeat("a", 50), 10); len(long) > 13 || !strings.HasSuffix(long, "...") {
		t.Fatalf("truncated text = %q", long)
	}
	if empty := SanitizeForDisplay("", 10); empty != "" {
		t.Fatalf("empty text = %q", empty)
	}
}

func TestParseAllowEntryUnits(t *testing.T) {
	if _, err := ParseAllowEntry("noequals"); err == nil {
		t.Fatal("allow entry without = accepted")
	}
	if _, err := ParseAllowEntry("bad name=" + testMockPath); err == nil {
		t.Fatal("allow entry with a bad name accepted")
	}
	if _, err := ParseAllowEntry("mock=" + filepath.Join(t.TempDir(), "missing.exe")); err == nil {
		t.Fatal("allow entry for a missing file accepted")
	}
	entry, err := ParseAllowEntry("mock=" + testMockPath)
	if err != nil || entry.Name != "mock" || !filepath.IsAbs(entry.Path) {
		t.Fatalf("ParseAllowEntry = %+v, err=%v", entry, err)
	}
	if err := ValidateAllowEntries([]AllowEntry{entry, entry}); err == nil {
		t.Fatal("duplicate allow entry accepted")
	}
}

func TestSanitizeResultShapes(t *testing.T) {
	task := Task{
		Schema:      TaskSchema,
		TaskID:      "task-20261215T000000Z-0123456789abcdef",
		IssuedAt:    time.Now().UTC().Format(time.RFC3339Nano),
		TokenSHA256: strings.Repeat("a", 64),
		Harness:     HarnessMock,
		MockOp:      MockEcho,
		Limits:      DefaultLimits(),
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result := Result{
		Schema:      ResultSchema,
		TaskID:      task.TaskID,
		TokenSHA256: task.TokenSHA256,
		Harness:     task.Harness,
		Status:      StatusOK,
		ExitCode:    0,
		StartedAt:   now,
		FinishedAt:  now,
		Summary:     "ok",
		Stdout:      FileRef{Path: StdoutFile, Bytes: 0, SHA256: HashBytes(nil)},
		Stderr:      FileRef{Path: StderrFile, Bytes: 0, SHA256: HashBytes(nil)},
	}
	if err := ValidateResultShape(&result, &task); err != nil {
		t.Fatalf("valid result rejected: %v", err)
	}
	bad := result
	bad.TokenSHA256 = strings.Repeat("b", 64)
	if err := ValidateResultShape(&bad, &task); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("wrong token shape = %v, want refusal", err)
	}
	bad = result
	bad.Status = StatusFailed
	if err := ValidateResultShape(&bad, &task); err == nil || !journal.IsData(err) {
		t.Fatalf("failed result without error = %v, want data error", err)
	}
	bad = result
	bad.Stdout.Path = "other.txt"
	if err := ValidateResultShape(&bad, &task); err == nil || !journal.IsData(err) {
		t.Fatalf("wrong stdout path = %v, want data error", err)
	}
}

// TestResultJSONIsStrict ensures unknown fields in a result are rejected, so a
// worker cannot smuggle a home directive into the result document.
func TestResultJSONIsStrict(t *testing.T) {
	var result Result
	err := decodeStrictJSON([]byte(`{"schema":"lin-worker-result-v1","unexpected":"home directive"}`), &result)
	if err == nil {
		t.Fatal("unknown result field accepted")
	}
	var probe map[string]any
	if err := json.Unmarshal([]byte(`{"schema":"lin-worker-result-v1"}`), &probe); err != nil {
		t.Fatalf("sanity json: %v", err)
	}
}
