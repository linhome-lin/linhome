package worker

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
)

// RunOptions configures the worker side (`lin worker run`).
type RunOptions struct {
	// WorkDir is the home-created work directory holding task.json, input/,
	// work/ and outbox/. It must be outside every live home fence.
	WorkDir string
	// Env is the worker process environment. It must be the clean shape the
	// home builds; workerEnvAudit refuses anything else.
	Env []string
	// Allow is the home-provided harness allowlist (--allow name=path).
	Allow []AllowEntry
}

// harnessOutcome is what one harness execution produced before the worker
// writes the outbox documents. Artifacts have already been written under
// outbox/artifacts by the harness or the mock code.
type harnessOutcome struct {
	stdout   []byte
	stderr   []byte
	exitCode int
	summary  string
	errText  string
}

// RunWorker executes the task described by <WorkDir>/task.json and writes
// outbox/result.json and outbox/manifest.json. A non-nil result with a nil
// error means the task ran; result.Status says whether it succeeded. An error
// means the worker refused to run or could not write evidence.
func RunWorker(opts RunOptions) (*Result, error) {
	workAbs, err := filepath.Abs(opts.WorkDir)
	if err != nil {
		return nil, journal.Usagef("worker: resolve work directory %q: %v", opts.WorkDir, err)
	}
	workDir, err := resolveWorkPathWithFences(workAbs, "work directory", liveFencesForWorker(workAbs))
	if err != nil {
		return nil, err
	}
	if err := workerEnvAudit(opts.Env, workDir); err != nil {
		return nil, err
	}
	if err := ValidateAllowEntries(opts.Allow); err != nil {
		return nil, err
	}
	task, token, err := loadAndAuthorizeTask(workDir, opts.Env)
	if err != nil {
		return nil, err
	}
	if err := verifyWorkLayout(workDir, task); err != nil {
		return nil, err
	}
	if err := prepareOutbox(workDir); err != nil {
		return nil, err
	}

	started := time.Now().UTC()
	outcome, err := executeHarness(task, workDir, opts.Env, opts.Allow)
	if err != nil {
		return nil, err
	}
	finished := time.Now().UTC()
	result, err := finalizeOutbox(workDir, task, token, outcome, started, finished)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// loadAndAuthorizeTask reads task.json, validates it, binds it to the
// environment and checks the per-task bearer token. The token plaintext only
// lives in LIN_WORKER_TOKEN; the task file carries its SHA-256 digest.
func loadAndAuthorizeTask(workDir string, env []string) (*Task, string, error) {
	taskPath := TaskPath(workDir)
	info, err := os.Lstat(taskPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", journal.Usagef("worker: %s is missing: the work directory was not prepared by lin dispatch", taskPath)
		}
		return nil, "", fmt.Errorf("worker: stat %s: %w", taskPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, "", journal.Refusalf("worker: refusing %s: task.json must be a regular file, not a symbolic link", taskPath)
	}
	if !info.Mode().IsRegular() {
		return nil, "", journal.Refusalf("worker: refusing %s: task.json must be a regular file", taskPath)
	}
	if info.Size() > MaxTaskBytes {
		return nil, "", journal.Usagef("worker: task.json is %d bytes; the maximum is %d", info.Size(), MaxTaskBytes)
	}
	data, err := os.ReadFile(taskPath)
	if err != nil {
		return nil, "", fmt.Errorf("worker: read %s: %w", taskPath, err)
	}
	var task Task
	if err := decodeStrictJSON(data, &task); err != nil {
		return nil, "", journal.Usagef("worker: task.json is not valid: %v", err)
	}
	if err := ValidateTask(&task); err != nil {
		return nil, "", err
	}
	if err := checkTaskPaths(&task, liveFencesForWorker(workDir)); err != nil {
		return nil, "", err
	}

	parsed := parseEnv(env)
	if err := checkEnvBindings(parsed, workDir, &task); err != nil {
		return nil, "", err
	}
	token, _ := envValue(parsed, EnvToken)
	if strings.TrimSpace(token) == "" {
		return nil, "", journal.Refusalf("worker: refusing: %s is missing; the worker only runs under lin dispatch", EnvToken)
	}
	if !constantTimeEqual(HashBytes([]byte(token)), task.TokenSHA256) {
		return nil, "", journal.Refusalf("worker: refusing: the per-task token in %s does not match task.json; the task was not issued for this invocation", EnvToken)
	}
	return &task, token, nil
}

// checkEnvBindings refuses a worker environment whose LIN_WORKER_* paths or
// task id disagree with the work directory or task file. Dispatch sets these;
// a mismatch means the task directory or environment was tampered with.
func checkEnvBindings(parsed map[string]string, workDir string, task *Task) error {
	expected := map[string]string{
		EnvWorkDir:   workDir,
		EnvTaskFile:  TaskPath(workDir),
		EnvOutbox:    OutboxPath(workDir),
		EnvArtifacts: ArtifactsPath(workDir),
		EnvInputDir:  InputPath(workDir),
	}
	for key, want := range expected {
		value, present := envValue(parsed, key)
		if !present || value == "" {
			continue
		}
		if !samePath(value, want) {
			return journal.Refusalf("worker: refusing: %s=%s does not match this work directory (%s)", key, value, want)
		}
	}
	if value, present := envValue(parsed, EnvTaskID); present && value != "" && value != task.TaskID {
		return journal.Refusalf("worker: refusing: %s=%s does not match task.json's task_id %s", EnvTaskID, value, task.TaskID)
	}
	return nil
}

func samePath(left, right string) bool {
	return journal.IsPathWithin(left, right) && journal.IsPathWithin(right, left)
}

// verifyWorkLayout verifies that the home-prepared work directory has the
// expected directories, that no entry is a symlink, and that the home-copied
// inputs match the hashes recorded in task.json. If task.json, input/ or the
// work directory was altered, the worker refuses before running a harness.
func verifyWorkLayout(workDir string, task *Task) error {
	for _, name := range []string{InputDir, ScratchDir, OutboxDir} {
		path := filepath.Join(workDir, name)
		info, err := os.Lstat(path)
		if err != nil {
			return journal.Usagef("worker: work directory is missing %s/: run lin dispatch to prepare it", name)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return journal.Refusalf("worker: refusing: %s must be a real directory, not a symlink or file", path)
		}
	}
	homeDir, tmpDir := fakeDirs(workDir)
	for _, path := range []string{homeDir, tmpDir} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return journal.Usagef("worker: work directory is missing the disposable home/temp directory %s: run lin dispatch to prepare it", path)
		}
	}
	if err := verifyInputs(workDir, task); err != nil {
		return err
	}
	return nil
}

// verifyInputs checks that input/ contains exactly the files task.json lists,
// as regular files with matching sizes and hashes.
func verifyInputs(workDir string, task *Task) error {
	inputDir := InputPath(workDir)
	entries, err := os.ReadDir(inputDir)
	if err != nil {
		return fmt.Errorf("worker: read input directory: %w", err)
	}
	expected := make(map[string]Input, len(task.Inputs))
	for _, input := range task.Inputs {
		expected[input.Name] = input
	}
	if len(entries) != len(expected) {
		return journal.Refusalf("worker: refusing: input/ holds %d entries but task.json lists %d inputs; inputs were altered", len(entries), len(expected))
	}
	for _, entry := range entries {
		want, ok := expected[entry.Name()]
		if !ok {
			return journal.Refusalf("worker: refusing: input/%s is not listed in task.json", entry.Name())
		}
		path := filepath.Join(inputDir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			return fmt.Errorf("worker: stat input %s: %w", entry.Name(), err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return journal.Refusalf("worker: refusing: input/%s must be a regular file, not a symlink or special file", entry.Name())
		}
		if info.Size() != want.Bytes {
			return journal.Refusalf("worker: refusing: input/%s is %d bytes but task.json records %d; inputs were altered", entry.Name(), info.Size(), want.Bytes)
		}
		size, sha, err := HashFileLimited(path, MaxInputFileBytes)
		if err != nil {
			return fmt.Errorf("worker: hash input %s: %w", entry.Name(), err)
		}
		if size != want.Bytes || !constantTimeEqual(sha, want.SHA256) {
			return journal.Refusalf("worker: refusing: input/%s does not match the hash recorded in task.json; inputs were altered", entry.Name())
		}
	}
	return nil
}

// prepareOutbox verifies the outbox is empty and creates artifacts/.
func prepareOutbox(workDir string) error {
	outbox := OutboxPath(workDir)
	entries, err := os.ReadDir(outbox)
	if err != nil {
		return fmt.Errorf("worker: read outbox: %w", err)
	}
	if len(entries) != 0 {
		return journal.Refusalf("worker: refusing: %s is not empty; the worker will not overwrite existing evidence", outbox)
	}
	if err := os.MkdirAll(ArtifactsPath(workDir), 0o700); err != nil {
		return fmt.Errorf("worker: create artifacts directory: %w", err)
	}
	return nil
}

// executeHarness dispatches to the allowlisted harness. Errors returned here
// are refusals or usage errors before the harness ran; a harness that started
// and failed produces an outcome, not an error.
func executeHarness(task *Task, workDir string, env []string, allow []AllowEntry) (harnessOutcome, error) {
	switch task.Harness {
	case HarnessMock:
		return executeMock(task, workDir, env)
	case HarnessExec:
		entry, ok := findAllowEntry(allow, task.Program)
		if !ok {
			return harnessOutcome{}, journal.Refusalf("worker: refusing: program %q is not on this worker's allowlist; pass --allow %s=<absolute path> from the home", task.Program, task.Program)
		}
		return runAllowlisted(task, workDir, env, entry, task.Args)
	case HarnessDSHHeadless:
		entry, ok := findAllowEntry(allow, HarnessDSHHeadless)
		if !ok {
			return harnessOutcome{}, journal.Refusalf("worker: refusing: harness dsh-headless requires an allowlisted program; pass --allow dsh-headless=<dsh executable> from the home")
		}
		return runDSHHeadless(task, workDir, env, entry)
	default:
		return harnessOutcome{}, journal.Usagef("worker: harness %q is not on the worker allowlist", task.Harness)
	}
}

func findAllowEntry(entries []AllowEntry, name string) (AllowEntry, bool) {
	for _, entry := range entries {
		if entry.Name == name {
			return entry, true
		}
	}
	return AllowEntry{}, false
}

// runDSHHeadless is the offline-testable DSH adapter. It runs the allowlisted
// dsh executable as `dsh --profile <profile> --json -` in a disposable DSH home
// inside the work directory (DSH_HOME is set only for the child, never for the
// worker), captures stdout/stderr under budget, and records the JSON event
// stream as artifacts/dsh-output.jsonl. The JSON is opaque untrusted data: this
// prototype does not interpret DSH events, and no provider credential is passed.
func runDSHHeadless(task *Task, workDir string, env []string, entry AllowEntry) (harnessOutcome, error) {
	dshHome := filepath.Join(ScratchPath(workDir), "dsh-home")
	info, err := os.Lstat(dshHome)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return harnessOutcome{}, journal.Refusalf("worker: refusing: %s must be a real directory", dshHome)
		}
		entries, readErr := os.ReadDir(dshHome)
		if readErr != nil {
			return harnessOutcome{}, fmt.Errorf("worker: read dsh temp home: %w", readErr)
		}
		if len(entries) != 0 {
			return harnessOutcome{}, journal.Refusalf("worker: refusing: the disposable dsh home %s is not empty", dshHome)
		}
	} else if os.IsNotExist(err) {
		if err := os.MkdirAll(dshHome, 0o700); err != nil {
			return harnessOutcome{}, fmt.Errorf("worker: create dsh temp home: %w", err)
		}
	} else {
		return harnessOutcome{}, fmt.Errorf("worker: stat dsh temp home: %w", err)
	}
	args := []string{"--profile", task.Profile, "--json", "-"}
	outcome, err := runAllowlistedWithEnv(task, workDir, env, entry, args, func(base []string) []string {
		// DSH_HOME points at the disposable directory inside the work root, not
		// at the home's DSH home. Every other variable stays the clean harness
		// shape (no token, no provider key, fake HOME/TEMP).
		return append(base, "DSH_HOME="+dshHome)
	})
	if err != nil {
		return harnessOutcome{}, err
	}
	if len(outcome.stdout) > 0 {
		if _, writeErr := writeArtifact(workDir, "artifacts/dsh-output.jsonl", outcome.stdout, "application/x-ndjson"); writeErr != nil {
			outcome.errText = joinErrors(outcome.errText, "artifacts: "+writeErr.Error())
			outcome.exitCode = failureExitCode(outcome.exitCode)
		}
	}
	if outcome.errText == "" && outcome.exitCode == 0 {
		outcome.summary = fmt.Sprintf("dsh-headless profile=%s claimed %d bytes of JSON events in a disposable DSH home", task.Profile, len(outcome.stdout))
	} else if outcome.errText == "" {
		outcome.errText = fmt.Sprintf("dsh-headless exited with code %d", outcome.exitCode)
		outcome.summary = fmt.Sprintf("dsh-headless profile=%s exit %d", task.Profile, outcome.exitCode)
	}
	return outcome, nil
}

// runAllowlisted runs one exec-harness program. The program is a trusted-by-
// allowlist executable, but its output is still treated as untrusted data and
// captured under the task's output budgets.
func runAllowlisted(task *Task, workDir string, env []string, entry AllowEntry, args []string) (harnessOutcome, error) {
	return runAllowlistedWithEnv(task, workDir, env, entry, args, nil)
}

func runAllowlistedWithEnv(task *Task, workDir string, env []string, entry AllowEntry, args []string, adjustEnv func([]string) []string) (harnessOutcome, error) {
	harnessEnv := buildHarnessEnv(env, workDir, task.TaskID)
	if adjustEnv != nil {
		harnessEnv = adjustEnv(harnessEnv)
	}
	cmd := exec.Command(entry.Path, args...)
	cmd.Dir = ScratchPath(workDir)
	cmd.Env = harnessEnv
	cmd.Stdin = strings.NewReader(task.Prompt)
	cmd.WaitDelay = 5 * time.Second
	configureChildCommand(cmd)

	stdout := newLimitedCapture(task.Limits.MaxStdoutBytes)
	stderr := newLimitedCapture(task.Limits.MaxStderrBytes)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	outcome := harnessOutcome{}
	if err := cmd.Start(); err != nil {
		outcome.exitCode = -1
		outcome.errText = fmt.Sprintf("start harness %q: %v", entry.Name, err)
		outcome.summary = fmt.Sprintf("harness %s did not start", entry.Name)
		return outcome, nil
	}
	stdout.SetPID(cmd.Process.Pid)
	stderr.SetPID(cmd.Process.Pid)
	waitErr := cmd.Wait()
	exitCode := 0
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	} else if waitErr != nil {
		exitCode = -1
	}
	outcome.exitCode = exitCode
	outcome.stdout = stdout.Bytes()
	outcome.stderr = stderr.Bytes()
	outcome.summary = fmt.Sprintf("harness %s exit %d", entry.Name, exitCode)
	switch {
	case stdout.Exceeded() && stderr.Exceeded():
		outcome.errText = fmt.Sprintf("output budget exceeded: stdout > %d bytes and stderr > %d bytes", task.Limits.MaxStdoutBytes, task.Limits.MaxStderrBytes)
	case stdout.Exceeded():
		outcome.errText = fmt.Sprintf("output budget exceeded: stdout > %d bytes", task.Limits.MaxStdoutBytes)
	case stderr.Exceeded():
		outcome.errText = fmt.Sprintf("output budget exceeded: stderr > %d bytes", task.Limits.MaxStderrBytes)
	case waitErr != nil:
		outcome.errText = fmt.Sprintf("harness %s exited with code %d: %v", entry.Name, exitCode, waitErr)
	}
	if outcome.errText != "" {
		outcome.exitCode = failureExitCode(outcome.exitCode)
	}
	return outcome, nil
}

func failureExitCode(code int) int {
	if code == 0 {
		return 1
	}
	return code
}

func joinErrors(left, right string) string {
	switch {
	case left == "":
		return right
	case right == "":
		return left
	default:
		return left + "; " + right
	}
}

// limitedCapture collects at most limit bytes of a child's output, counts the
// total, and kills the child tree once the limit is exceeded so an unbounded
// writer cannot hold the worker (or its home timeout) hostage.
type limitedCapture struct {
	mu       sync.Mutex
	limit    int64
	data     []byte
	total    int64
	exceeded bool
	killed   bool
	pid      int
}

func newLimitedCapture(limit int64) *limitedCapture {
	return &limitedCapture{limit: limit}
}

func (capture *limitedCapture) Write(p []byte) (int, error) {
	capture.mu.Lock()
	capture.total += int64(len(p))
	if room := capture.limit - int64(len(capture.data)); room > 0 {
		take := int64(len(p))
		if take > room {
			take = room
		}
		capture.data = append(capture.data, p[:take]...)
	}
	exceeded := capture.total > capture.limit
	if exceeded {
		capture.exceeded = true
	}
	var killPID int
	if exceeded && !capture.killed && capture.pid > 0 {
		capture.killed = true
		killPID = capture.pid
	}
	capture.mu.Unlock()
	if killPID > 0 {
		killTreeAsync(killPID)
	}
	return len(p), nil
}

// SetPID records the child PID and kills it immediately if the output limit
// was already exceeded before the PID was known.
func (capture *limitedCapture) SetPID(pid int) {
	capture.mu.Lock()
	capture.pid = pid
	var killPID int
	if capture.exceeded && !capture.killed && pid > 0 {
		capture.killed = true
		killPID = pid
	}
	capture.mu.Unlock()
	if killPID > 0 {
		killTreeAsync(killPID)
	}
}

func (capture *limitedCapture) Exceeded() bool {
	capture.mu.Lock()
	defer capture.mu.Unlock()
	return capture.exceeded
}

func (capture *limitedCapture) Bytes() []byte {
	capture.mu.Lock()
	defer capture.mu.Unlock()
	return append([]byte(nil), capture.data...)
}

func killTreeAsync(pid int) {
	go func() {
		_ = local.OSKiller{}.KillTree(pid)
	}()
}

// writeArtifact writes one artifact file under outbox/artifacts, refusing
// unsafe paths and files outside the artifacts directory.
func writeArtifact(workDir, relative string, data []byte, mediaType string) (Artifact, error) {
	if err := validateArtifactPath(relative); err != nil {
		return Artifact{}, err
	}
	path := filepath.Join(OutboxPath(workDir), filepath.FromSlash(relative))
	artifactsRoot := ArtifactsPath(workDir)
	if !journal.IsPathWithin(path, artifactsRoot) {
		return Artifact{}, fmt.Errorf("artifact path %q escapes the artifacts directory", relative)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Artifact{}, err
	}
	if err := writeFileAtomic(path, data, 0o600); err != nil {
		return Artifact{}, err
	}
	return Artifact{Path: relative, Bytes: int64(len(data)), SHA256: HashBytes(data), MediaType: mediaType}, nil
}

// artifactScan is the worker-side validation of outbox/artifacts.
type artifactScan struct {
	artifacts []Artifact
	total     int64
}

// scanArtifacts walks outbox/artifacts, refusing symlinks, special files,
// unsafe names, too many artifacts, or a single oversized artifact. The total
// payload budget is enforced by the caller together with stdout/stderr.
func scanArtifacts(workDir string, limits Limits) (artifactScan, error) {
	root := ArtifactsPath(workDir)
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return artifactScan{artifacts: []Artifact{}}, nil
		}
		return artifactScan{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return artifactScan{}, fmt.Errorf("artifacts path is not a real directory")
	}
	entries := 0
	scan := artifactScan{artifacts: []Artifact{}}
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		entries++
		if entries > HardMaxArtifacts*4+64 {
			return fmt.Errorf("artifacts directory holds too many entries")
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("artifact %s is a symbolic link; artifacts must be regular files", relative)
		}
		if entry.IsDir() {
			// Validate directory segment names now so a file beneath a bad
			// name cannot slip through.
			for _, segment := range strings.Split(relative, "/") {
				if segment == "" || segment == "." || segment == ".." || !artifactSegPattern.MatchString(segment) {
					return fmt.Errorf("artifact directory %q has a name outside [A-Za-z0-9._-]", relative)
				}
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("artifact %s is not a regular file", relative)
		}
		fullPath := "artifacts/" + relative
		if err := validateArtifactPath(fullPath); err != nil {
			return err
		}
		stat, err := entry.Info()
		if err != nil {
			return err
		}
		if stat.Size() > limits.MaxArtifactBytes {
			return fmt.Errorf("artifact %s is %d bytes; the per-artifact budget is %d", fullPath, stat.Size(), limits.MaxArtifactBytes)
		}
		if len(scan.artifacts) >= limits.MaxArtifacts {
			return fmt.Errorf("artifacts exceed the budget of %d files", limits.MaxArtifacts)
		}
		size, sha, err := HashFileLimited(path, limits.MaxArtifactBytes)
		if err != nil {
			return err
		}
		if size != stat.Size() {
			return fmt.Errorf("artifact %s changed size while it was hashed", fullPath)
		}
		scan.artifacts = append(scan.artifacts, Artifact{
			Path:      fullPath,
			Bytes:     size,
			SHA256:    sha,
			MediaType: inferMediaType(fullPath),
		})
		scan.total += size
		if scan.total > limits.MaxTotalBytes {
			return fmt.Errorf("artifact bytes exceed the total payload budget of %d", limits.MaxTotalBytes)
		}
		return nil
	})
	if err != nil {
		return artifactScan{}, err
	}
	sort.Slice(scan.artifacts, func(left, right int) bool { return scan.artifacts[left].Path < scan.artifacts[right].Path })
	return scan, nil
}

func inferMediaType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json":
		return "application/json"
	case ".jsonl", ".ndjson":
		return "application/x-ndjson"
	case ".txt", ".md":
		return "text/plain"
	case ".bin":
		return "application/octet-stream"
	default:
		return ""
	}
}

// clearArtifacts removes all artifact files after a budget or shape violation
// so the failed result still fits the task's caps and the home sees no
// unlisted files.
func clearArtifacts(workDir string) error {
	root := ArtifactsPath(workDir)
	if err := os.RemoveAll(root); err != nil {
		return err
	}
	return os.MkdirAll(root, 0o700)
}

// finalizeOutbox enforces the remaining budgets, writes stdout.txt, stderr.txt,
// result.json and finally manifest.json, and returns the result document.
func finalizeOutbox(workDir string, task *Task, token string, outcome harnessOutcome, started, finished time.Time) (*Result, error) {
	limits := task.Limits
	stdout := outcome.stdout
	stderr := outcome.stderr
	errText := outcome.errText
	exitCode := outcome.exitCode

	// Bound captured output (a harness may have exited before its kill landed).
	if int64(len(stdout)) > limits.MaxStdoutBytes {
		stdout = stdout[:limits.MaxStdoutBytes]
		errText = joinErrors(errText, fmt.Sprintf("output budget exceeded: stdout > %d bytes", limits.MaxStdoutBytes))
	}
	if int64(len(stderr)) > limits.MaxStderrBytes {
		stderr = stderr[:limits.MaxStderrBytes]
		errText = joinErrors(errText, fmt.Sprintf("output budget exceeded: stderr > %d bytes", limits.MaxStderrBytes))
	}
	if errText != "" {
		exitCode = failureExitCode(exitCode)
	}

	// Scan and validate artifacts (the harness wrote them, so they are
	// untrusted even when the program is allowlisted).
	scan, scanErr := scanArtifacts(workDir, limits)
	if scanErr != nil {
		if clearErr := clearArtifacts(workDir); clearErr != nil {
			return nil, fmt.Errorf("worker: clear rejected artifacts: %w", clearErr)
		}
		scan = artifactScan{artifacts: []Artifact{}}
		errText = joinErrors(errText, "artifacts: "+scanErr.Error())
		exitCode = failureExitCode(exitCode)
	}
	payload := int64(len(stdout)) + int64(len(stderr)) + scan.total
	if payload > limits.MaxTotalBytes {
		if clearErr := clearArtifacts(workDir); clearErr != nil {
			return nil, fmt.Errorf("worker: clear over-budget artifacts: %w", clearErr)
		}
		scan = artifactScan{artifacts: []Artifact{}}
		errText = joinErrors(errText, fmt.Sprintf("total payload budget exceeded: %d bytes > %d", payload, limits.MaxTotalBytes))
		exitCode = failureExitCode(exitCode)
	}

	status := StatusOK
	if errText != "" {
		status = StatusFailed
	}
	if len(errText) > MaxErrorBytes {
		errText = errText[:MaxErrorBytes]
	}
	summary := outcome.summary
	if summary == "" {
		if status == StatusOK {
			summary = "worker task completed"
		} else {
			summary = "worker task failed"
		}
	}
	if utf8.RuneCountInString(summary) > MaxSummaryBytes {
		runes := []rune(summary)
		summary = string(runes[:MaxSummaryBytes])
	}

	// Write stdout.txt and stderr.txt.
	stdoutPath := filepath.Join(OutboxPath(workDir), StdoutFile)
	stderrPath := filepath.Join(OutboxPath(workDir), StderrFile)
	if err := writeFileAtomic(stdoutPath, stdout, 0o600); err != nil {
		return nil, fmt.Errorf("worker: write stdout.txt: %w", err)
	}
	if err := writeFileAtomic(stderrPath, stderr, 0o600); err != nil {
		return nil, fmt.Errorf("worker: write stderr.txt: %w", err)
	}

	result := &Result{
		Schema:      ResultSchema,
		TaskID:      task.TaskID,
		TokenSHA256: task.TokenSHA256,
		Harness:     task.Harness,
		Status:      status,
		ExitCode:    exitCode,
		StartedAt:   started.Format(time.RFC3339Nano),
		FinishedAt:  finished.Format(time.RFC3339Nano),
		DurationMS:  finished.Sub(started).Milliseconds(),
		Summary:     summary,
		Error:       errText,
		Stdout:      FileRef{Path: StdoutFile, Bytes: int64(len(stdout)), SHA256: HashBytes(stdout)},
		Stderr:      FileRef{Path: StderrFile, Bytes: int64(len(stderr)), SHA256: HashBytes(stderr)},
		Artifacts:   scan.artifacts,
	}
	if result.DurationMS < 0 {
		result.DurationMS = 0
	}
	// Validate our own document before writing it: a worker bug should not
	// produce a result the home will reject for an avoidable reason.
	if err := ValidateResultShape(result, task); err != nil {
		return nil, fmt.Errorf("worker: internal result validation failed: %w", err)
	}
	resultBytes, err := marshalIndented(result)
	if err != nil {
		return nil, fmt.Errorf("worker: encode result.json: %w", err)
	}
	if err := writeFileAtomic(ResultPath(workDir), resultBytes, 0o600); err != nil {
		return nil, fmt.Errorf("worker: write result.json: %w", err)
	}

	manifest := Manifest{Schema: ManifestSchema, TaskID: task.TaskID}
	manifest.Files = append(manifest.Files,
		ManifestEntry{Path: StdoutFile, Bytes: int64(len(stdout)), SHA256: result.Stdout.SHA256},
		ManifestEntry{Path: StderrFile, Bytes: int64(len(stderr)), SHA256: result.Stderr.SHA256},
	)
	for _, artifact := range result.Artifacts {
		manifest.Files = append(manifest.Files, ManifestEntry{Path: artifact.Path, Bytes: artifact.Bytes, SHA256: artifact.SHA256})
	}
	manifest.Files = append(manifest.Files, ManifestEntry{Path: ResultFile, Bytes: int64(len(resultBytes)), SHA256: HashBytes(resultBytes)})
	manifest.Files = sortedManifestFiles(manifest.Files)
	for _, file := range manifest.Files {
		manifest.TotalBytes += file.Bytes
	}
	if err := ValidateManifestShape(&manifest, task); err != nil {
		return nil, fmt.Errorf("worker: internal manifest validation failed: %w", err)
	}
	manifestBytes, err := marshalIndented(&manifest)
	if err != nil {
		return nil, fmt.Errorf("worker: encode manifest.json: %w", err)
	}
	if err := writeFileAtomic(ManifestPath(workDir), manifestBytes, 0o600); err != nil {
		return nil, fmt.Errorf("worker: write manifest.json: %w", err)
	}
	return result, nil
}

func marshalIndented(value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
