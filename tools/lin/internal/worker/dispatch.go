package worker

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/local"
)

// DispatchOptions configures the home side (`lin dispatch`).
type DispatchOptions struct {
	TaskPrompt  string
	Harness     string
	MockOp      string
	MockSleepMS int64
	MockBytes   int64
	Program     string
	Args        []string
	Profile     string
	Allow       []AllowEntry
	Inputs      []string
	Timeout     time.Duration
	Limits      Limits
	WorkRoot    string
	WorkerBin   string
	WorkerArgs  []string
	Adopt       []string
	Inbox       string
	Cleanup     bool
}

// normalizeDispatchOptions fills defaults and validates option shapes that do
// not depend on the work directory. Task-shape validation happens after the
// task document is built so home and worker share one contract.
func normalizeDispatchOptions(opts *DispatchOptions) error {
	if opts.Harness == "" {
		opts.Harness = HarnessMock
	}
	if opts.Harness == HarnessMock && opts.MockOp == "" {
		opts.MockOp = MockEcho
	}
	if opts.Harness == HarnessDSHHeadless && opts.Profile == "" {
		opts.Profile = "headless"
	}
	if opts.Timeout == 0 {
		opts.Timeout = DefaultTimeout
	}
	if opts.Timeout < MinTimeout || opts.Timeout > MaxTimeout {
		return journal.Usagef("dispatch: --timeout must be between %s and %s (got %s)", MinTimeout, MaxTimeout, opts.Timeout)
	}
	defaults := DefaultLimits()
	if opts.Limits.MaxStdoutBytes == 0 {
		opts.Limits.MaxStdoutBytes = defaults.MaxStdoutBytes
	}
	if opts.Limits.MaxStderrBytes == 0 {
		opts.Limits.MaxStderrBytes = defaults.MaxStderrBytes
	}
	if opts.Limits.MaxArtifactBytes == 0 {
		opts.Limits.MaxArtifactBytes = defaults.MaxArtifactBytes
	}
	if opts.Limits.MaxTotalBytes == 0 {
		opts.Limits.MaxTotalBytes = defaults.MaxTotalBytes
	}
	if opts.Limits.MaxArtifacts == 0 {
		opts.Limits.MaxArtifacts = defaults.MaxArtifacts
	}
	if err := ValidateLimits(opts.Limits); err != nil {
		return err
	}
	if len(opts.WorkerArgs) > MaxArgs {
		return journal.Usagef("dispatch: --worker-arg is limited to %d values", MaxArgs)
	}
	for index, arg := range opts.WorkerArgs {
		if len(arg) > MaxArgBytes {
			return journal.Usagef("dispatch: --worker-arg %d exceeds %d bytes", index+1, MaxArgBytes)
		}
	}
	if len(opts.Adopt) > 0 {
		if strings.TrimSpace(opts.Inbox) == "" {
			return journal.Usagef("dispatch: --adopt requires --inbox <dir> (the reviewed inbox for worker artifacts)")
		}
	} else if strings.TrimSpace(opts.Inbox) != "" {
		return journal.Usagef("dispatch: --inbox only applies with --adopt")
	}
	return nil
}

// Dispatch runs one task across the home/worker boundary:
//
//  1. validates the home's configuration and refuses task/args/input values
//     that name a live home path;
//  2. creates a fresh temp work directory with task.json, input/, work/ and an
//     empty outbox/ (never inside or overlapping a live home fence);
//  3. spawns the worker with a scrubbed environment and a per-task token, in
//     the work directory, capturing its own diagnostics under a cap;
//  4. enforces the wall-clock timeout, killing the process tree on expiry;
//  5. validates the outbox manifest/hashes/sizes and the result's task/token
//     binding; the result is untrusted data;
//  6. optionally copies named verified artifacts into a reviewed inbox
//     (--adopt), marked pending review. Memory, journals and keys are never
//     written by dispatch.
//
// A non-nil result with a nil error is a verified ok result. On failure the
// result (when available) carries the evidence and the error carries the CLI
// classification (usage 2, data 3, refusal 4, runtime 1).
func Dispatch(opts DispatchOptions) (*DispatchResult, error) {
	if err := normalizeDispatchOptions(&opts); err != nil {
		return nil, err
	}
	fences := liveFences()

	// The home must not put a home path into the task or the worker command.
	// Inputs are copied explicitly instead (see copyInputs).
	if err := checkHomePathInValue(opts.TaskPrompt, "--task", fences); err != nil {
		return nil, err
	}
	for index, arg := range opts.Args {
		if err := checkHomePathInValue(arg, fmt.Sprintf("--arg %d", index+1), fences); err != nil {
			return nil, err
		}
	}
	if err := checkHomePathInValue(opts.Program, "--program", fences); err != nil {
		return nil, err
	}
	if err := checkHomePathInValue(opts.Profile, "--profile", fences); err != nil {
		return nil, err
	}
	for index, arg := range opts.WorkerArgs {
		if err := checkHomePathInValue(arg, fmt.Sprintf("--worker-arg %d", index+1), fences); err != nil {
			return nil, err
		}
	}

	// Validate the harness allowlist and that the requested harness has an
	// entry before any process is spawned.
	if err := ValidateAllowEntries(opts.Allow); err != nil {
		return nil, err
	}
	for _, entry := range opts.Allow {
		if _, err := ParseAllowEntry(entry.Name + "=" + entry.Path); err != nil {
			return nil, err
		}
	}
	switch opts.Harness {
	case HarnessExec:
		if _, ok := findAllowEntry(opts.Allow, opts.Program); !ok {
			return nil, journal.Usagef("dispatch: program %q is not allowlisted; add --allow %s=<absolute path>", opts.Program, opts.Program)
		}
	case HarnessDSHHeadless:
		if _, ok := findAllowEntry(opts.Allow, HarnessDSHHeadless); !ok {
			return nil, journal.Usagef("dispatch: harness dsh-headless requires --dsh-bin <path> or --allow dsh-headless=<path>")
		}
	}

	// Normalize and pre-check --adopt names.
	adoptPaths := make([]string, 0, len(opts.Adopt))
	seenAdopt := make(map[string]struct{}, len(opts.Adopt))
	for _, raw := range opts.Adopt {
		normalized := normalizeAdoptPath(raw)
		if normalized == "" {
			return nil, journal.Usagef("dispatch: --adopt must not be blank")
		}
		if _, duplicate := seenAdopt[normalized]; duplicate {
			return nil, journal.Usagef("dispatch: --adopt %q is repeated", normalized)
		}
		seenAdopt[normalized] = struct{}{}
		adoptPaths = append(adoptPaths, normalized)
	}

	// Resolve and create the work root and optional inbox outside live fences.
	workRootRaw := strings.TrimSpace(opts.WorkRoot)
	if workRootRaw == "" {
		workRootRaw = os.TempDir()
	}
	workRoot, err := resolveWorkPath(workRootRaw, "work root")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(workRoot, 0o700); err != nil {
		return nil, fmt.Errorf("dispatch: create work root %s: %w", workRoot, err)
	}
	if info, err := os.Stat(workRoot); err != nil || !info.IsDir() {
		if err == nil {
			err = fmt.Errorf("not a directory")
		}
		return nil, journal.Usagef("dispatch: work root %s is not a usable directory: %v", workRoot, err)
	}
	inbox := ""
	if len(adoptPaths) > 0 {
		inbox, err = resolveWorkPath(opts.Inbox, "reviewed inbox")
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(inbox, 0o700); err != nil {
			return nil, fmt.Errorf("dispatch: create reviewed inbox %s: %w", inbox, err)
		}
		if info, err := os.Stat(inbox); err != nil || !info.IsDir() {
			if err == nil {
				err = fmt.Errorf("not a directory")
			}
			return nil, journal.Usagef("dispatch: reviewed inbox %s is not a usable directory: %v", inbox, err)
		}
	}

	workDir, err := os.MkdirTemp(workRoot, "lin-dispatch-")
	if err != nil {
		return nil, fmt.Errorf("dispatch: create work directory: %w", err)
	}
	cleanOnError := func() { _ = os.RemoveAll(workDir) }
	if inbox != "" && pathsOverlap(workDir, inbox) {
		cleanOnError()
		return nil, journal.Refusalf("dispatch: refusing work directory %s and reviewed inbox %s: they overlap", workDir, inbox)
	}
	if err := prepareWorkLayout(workDir); err != nil {
		cleanOnError()
		return nil, err
	}
	inputs, err := copyInputs(workDir, opts.Inputs, fences)
	if err != nil {
		cleanOnError()
		return nil, err
	}

	now := time.Now().UTC()
	taskID, err := NewTaskID(now)
	if err != nil {
		cleanOnError()
		return nil, err
	}
	token, tokenSHA256, err := NewToken()
	if err != nil {
		cleanOnError()
		return nil, err
	}
	task := Task{
		Schema:      TaskSchema,
		TaskID:      taskID,
		IssuedAt:    now.Format(time.RFC3339Nano),
		TokenSHA256: tokenSHA256,
		Harness:     opts.Harness,
		Prompt:      opts.TaskPrompt,
		MockOp:      opts.MockOp,
		MockSleepMS: opts.MockSleepMS,
		MockBytes:   opts.MockBytes,
		Program:     opts.Program,
		Args:        opts.Args,
		Profile:     opts.Profile,
		Inputs:      inputs,
		Limits:      opts.Limits,
	}
	if err := ValidateTask(&task); err != nil {
		cleanOnError()
		return nil, err
	}
	if err := checkTaskPaths(&task, fences); err != nil {
		cleanOnError()
		return nil, err
	}
	taskBytes, err := marshalIndented(&task)
	if err != nil {
		cleanOnError()
		return nil, fmt.Errorf("dispatch: encode task.json: %w", err)
	}
	if err := writeFileAtomic(TaskPath(workDir), taskBytes, 0o600); err != nil {
		cleanOnError()
		return nil, fmt.Errorf("dispatch: write task.json: %w", err)
	}

	// Resolve the worker executable: this lin binary by default, so `lin
	// dispatch` works without configuration; tests and alternate worker
	// wrappers can pass --worker-bin.
	workerBinRaw := strings.TrimSpace(opts.WorkerBin)
	if workerBinRaw == "" {
		executable, err := os.Executable()
		if err != nil {
			cleanOnError()
			return nil, fmt.Errorf("dispatch: resolve current executable for the worker: %w", err)
		}
		workerBinRaw = executable
	}
	workerBin, err := filepath.Abs(workerBinRaw)
	if err != nil {
		cleanOnError()
		return nil, journal.Usagef("dispatch: resolve worker binary %q: %v", workerBinRaw, err)
	}
	workerBin = filepath.Clean(workerBin)
	if info, err := os.Stat(workerBin); err != nil || !info.Mode().IsRegular() {
		if err == nil {
			err = fmt.Errorf("not a regular file")
		}
		cleanOnError()
		return nil, journal.Usagef("dispatch: worker binary %s is not usable: %v", workerBin, err)
	}

	cmdArgs := []string{"worker", "run", "--work", workDir}
	for _, entry := range opts.Allow {
		cmdArgs = append(cmdArgs, "--allow", entry.Name+"="+entry.Path)
	}
	cmdArgs = append(cmdArgs, opts.WorkerArgs...)
	cmd := exec.Command(workerBin, cmdArgs...)
	cmd.Dir = workDir
	cmd.Env = buildWorkerEnv(os.Environ(), workDir, taskID, token)
	stdoutCapture := &cappedWriter{limit: MaxWorkerDiagnosticBytes}
	stderrCapture := &cappedWriter{limit: MaxWorkerDiagnosticBytes}
	cmd.Stdout = stdoutCapture
	cmd.Stderr = stderrCapture
	configureWorkerCommand(cmd)
	cmd.WaitDelay = 10 * time.Second

	processStarted := time.Now().UTC()
	result := &DispatchResult{
		Schema:       DispatchSchema,
		TaskID:       taskID,
		Harness:      opts.Harness,
		WorkDir:      workDir,
		ResultPath:   ResultPath(workDir),
		StartedAt:    processStarted.Format(time.RFC3339Nano),
		WorkerStdout: stdoutCapture.String(),
		WorkerStderr: stderrCapture.String(),
	}
	finish := func() {
		finished := time.Now().UTC()
		result.FinishedAt = finished.Format(time.RFC3339Nano)
		result.DurationMS = finished.Sub(processStarted).Milliseconds()
		if result.DurationMS < 0 {
			result.DurationMS = 0
		}
		result.WorkerStdout = stdoutCapture.String()
		result.WorkerStderr = stderrCapture.String()
	}

	if err := cmd.Start(); err != nil {
		finish()
		result.Status = DispatchFailed
		result.ExitCode = 1
		result.WorkerExitCode = -1
		result.Error = "worker start failed: " + err.Error()
		return result, fmt.Errorf("dispatch: start worker %s: %w", workerBin, err)
	}

	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	timer := time.NewTimer(opts.Timeout)
	defer timer.Stop()
	timedOut := false
	waitTimedOut := false
	var killErr error
	var waitErr error
	select {
	case waitErr = <-waitCh:
	case <-timer.C:
		timedOut = true
		killErr = local.OSKiller{}.KillTree(cmd.Process.Pid)
		select {
		case waitErr = <-waitCh:
		case <-time.After(15 * time.Second):
			waitTimedOut = true
		}
	}
	finish()
	_ = waitErr
	workerExitCode := -1
	if !waitTimedOut && cmd.ProcessState != nil {
		workerExitCode = cmd.ProcessState.ExitCode()
	}
	result.WorkerExitCode = workerExitCode
	diagnosticTail := func() string {
		text := SanitizeForDisplay(stderrCapture.String(), 300)
		if text == "" {
			text = SanitizeForDisplay(stdoutCapture.String(), 300)
		}
		return text
	}

	if timedOut {
		reason := fmt.Sprintf("worker exceeded the %s timeout; process tree killed", opts.Timeout)
		if killErr != nil {
			reason += fmt.Sprintf(" (tree kill reported: %v)", killErr)
		}
		if waitTimedOut {
			reason += " (worker did not exit after the tree kill)"
		}
		result.Status = DispatchTimeout
		result.ExitCode = 1
		result.Error = reason
		return result, fmt.Errorf("dispatch: %s", reason)
	}

	if workerExitCode == 4 {
		reason := "worker refused the task"
		if tail := diagnosticTail(); tail != "" {
			reason += ": " + tail
		}
		result.Status = DispatchRefused
		result.ExitCode = 4
		result.Error = reason
		return result, journal.Refusalf("dispatch: %s", reason)
	}

	verified, verifyErr := verifyOutbox(workDir, &task)
	if verifyErr != nil {
		if workerExitCode == 2 {
			reason := "worker rejected the task as invalid (exit 2)"
			if tail := diagnosticTail(); tail != "" {
				reason += ": " + tail
			}
			result.Status = DispatchRejected
			result.ExitCode = 3
			result.Error = reason
			return result, journal.Dataf("dispatch: %s", reason)
		}
		if workerExitCode != 0 {
			detail := strings.TrimPrefix(verifyErr.Error(), "worker: ")
			reason := fmt.Sprintf("worker exited with code %d without a valid result: %s", workerExitCode, detail)
			if tail := diagnosticTail(); tail != "" {
				reason += "; stderr: " + tail
			}
			result.Status = DispatchFailed
			result.ExitCode = 1
			result.Error = reason
			return result, fmt.Errorf("dispatch: %s", reason)
		}
		reason := "untrusted result rejected: " + strings.TrimPrefix(verifyErr.Error(), "worker: ")
		result.Error = reason
		if journal.IsRefusal(verifyErr) {
			result.Status = DispatchRefused
			result.ExitCode = 4
			return result, journal.Refusalf("dispatch: %s", reason)
		}
		result.Status = DispatchRejected
		result.ExitCode = 3
		return result, journal.Dataf("dispatch: %s", reason)
	}

	result.Result = verified.Result
	result.ResultPath = ResultPath(workDir)
	result.ManifestSHA256 = verified.ManifestSHA256
	result.ResultSHA256 = verified.ResultSHA256

	if verified.Result.Status == StatusFailed {
		reason := "worker task failed: " + SanitizeForDisplay(verified.Result.Error, 300)
		if workerExitCode != 0 && workerExitCode != 1 {
			reason += fmt.Sprintf(" (worker exit %d)", workerExitCode)
		}
		result.Status = DispatchFailed
		result.ExitCode = 1
		result.Error = reason
		return result, fmt.Errorf("dispatch: %s", reason)
	}
	if workerExitCode != 0 {
		reason := fmt.Sprintf("worker exited with code %d but its result claims ok; refusing the result", workerExitCode)
		result.Status = DispatchRejected
		result.ExitCode = 3
		result.Error = reason
		return result, journal.Dataf("dispatch: %s", reason)
	}

	result.Status = DispatchOK
	result.ExitCode = 0
	if len(adoptPaths) > 0 {
		adopted, adoptErr := adoptArtifacts(workDir, inbox, verified, adoptPaths)
		if adoptErr != nil {
			result.Error = "adoption failed: " + adoptErr.Error()
			result.ExitCode = exitCodeForError(adoptErr)
			return result, adoptErr
		}
		result.Adopted = adopted
		result.Inbox = inbox
	}
	if opts.Cleanup {
		if err := os.RemoveAll(workDir); err != nil {
			result.Error = "cleanup failed: " + err.Error()
			result.ExitCode = 1
			return result, fmt.Errorf("dispatch: remove work directory %s: %w", workDir, err)
		}
	}
	return result, nil
}

// exitCodeForError maps an error onto the CLI contract (0 ok, 1 runtime,
// 2 usage, 3 data/verification, 4 safety refusal).
func exitCodeForError(err error) int {
	switch {
	case err == nil:
		return 0
	case journal.IsUsage(err):
		return 2
	case journal.IsData(err):
		return 3
	case journal.IsRefusal(err):
		return 4
	default:
		return 1
	}
}

// prepareWorkLayout creates the home-owned directory skeleton inside a fresh
// work directory: input/, work/ (with disposable fake home and temp), and an
// empty outbox/.
func prepareWorkLayout(workDir string) error {
	scratch := ScratchPath(workDir)
	homeDir, tmpDir := fakeDirs(workDir)
	dirs := []string{
		InputPath(workDir),
		scratch,
		homeDir,
		filepath.Join(homeDir, "AppData", "Roaming"),
		filepath.Join(homeDir, "AppData", "Local"),
		tmpDir,
		OutboxPath(workDir),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("dispatch: create %s: %w", dir, err)
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return fmt.Errorf("dispatch: stat %s: %w", dir, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return journal.Refusalf("dispatch: refusing %s: it is not a real directory", dir)
		}
	}
	return nil
}

// copyInputs copies explicitly named regular files into <work>/input and
// records their sizes and hashes in the task. Inputs may not be symlinks or
// live-home paths; the worker verifies the copies before running.
func copyInputs(workDir string, raws []string, fences []string) ([]Input, error) {
	if len(raws) > MaxInputFiles {
		return nil, journal.Usagef("dispatch: --input is limited to %d files", MaxInputFiles)
	}
	inputs := make([]Input, 0, len(raws))
	seen := make(map[string]struct{}, len(raws))
	var total int64
	for index, raw := range raws {
		if strings.TrimSpace(raw) == "" {
			return nil, journal.Usagef("dispatch: --input %d must not be blank", index+1)
		}
		absolute, err := filepath.Abs(raw)
		if err != nil {
			return nil, journal.Usagef("dispatch: resolve input %q: %v", raw, err)
		}
		absolute = filepath.Clean(absolute)
		resolved, err := resolveRealPath(absolute)
		if err != nil {
			return nil, journal.Usagef("dispatch: resolve input %q: %v", raw, err)
		}
		for _, candidate := range []string{absolute, resolved} {
			if fence := fenceOverlap(candidate, fences); fence != "" {
				return nil, journal.Refusalf("dispatch: refusing input %s: it overlaps the live home %s; copy it out first if the worker may see it", candidate, fence)
			}
		}
		info, err := os.Lstat(absolute)
		if err != nil {
			return nil, journal.Usagef("dispatch: input %s is not readable: %v", absolute, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, journal.Refusalf("dispatch: refusing input %s: it is a symbolic link; name the real file explicitly", absolute)
		}
		if !info.Mode().IsRegular() {
			return nil, journal.Refusalf("dispatch: refusing input %s: only regular files can be copied to a worker", absolute)
		}
		if info.Size() > MaxInputFileBytes {
			return nil, journal.Usagef("dispatch: input %s is %d bytes; the per-input limit is %d", absolute, info.Size(), MaxInputFileBytes)
		}
		name := filepath.Base(absolute)
		if !inputNamePattern.MatchString(name) {
			return nil, journal.Usagef("dispatch: input %s has a file name outside [A-Za-z0-9._-]; rename it so the worker can see a safe name", absolute)
		}
		if _, duplicate := seen[name]; duplicate {
			return nil, journal.Usagef("dispatch: two inputs share the name %q; rename one so the worker sees distinct inputs", name)
		}
		seen[name] = struct{}{}
		total += info.Size()
		if total > MaxInputTotalBytes {
			return nil, journal.Usagef("dispatch: inputs total more than %d bytes", MaxInputTotalBytes)
		}
		data, err := os.ReadFile(absolute)
		if err != nil {
			return nil, fmt.Errorf("dispatch: read input %s: %w", absolute, err)
		}
		if int64(len(data)) > MaxInputFileBytes {
			return nil, journal.Usagef("dispatch: input %s grew past %d bytes while it was read", absolute, MaxInputFileBytes)
		}
		if int64(len(data)) != info.Size() {
			return nil, fmt.Errorf("dispatch: input %s changed size while it was read", absolute)
		}
		destination := filepath.Join(InputPath(workDir), name)
		if err := writeFileAtomic(destination, data, 0o400); err != nil {
			return nil, fmt.Errorf("dispatch: write input %s: %w", name, err)
		}
		inputs = append(inputs, Input{Name: name, Bytes: int64(len(data)), SHA256: HashBytes(data)})
	}
	return inputs, nil
}

// adoptArtifacts copies named, already-verified artifacts from the outbox into
// <inbox>/<task-id>/, trying not to overwrite anything, and writes adoption.json
// with pending-review provenance. This is the only place home copies worker
// bytes anywhere; it is a reviewed inbox, never memory/journal/keys.
func adoptArtifacts(workDir, inbox string, verified *VerifiedOutbox, adoptPaths []string) ([]AdoptedArtifact, error) {
	taskDir := filepath.Join(inbox, verified.Result.TaskID)
	if !journal.IsPathWithin(taskDir, inbox) {
		return nil, journal.Refusalf("dispatch: refusing to adopt: target %s escapes the reviewed inbox", taskDir)
	}
	if _, err := os.Lstat(taskDir); err == nil {
		return nil, journal.Refusalf("dispatch: refusing to adopt into %s: the inbox target already exists and is never overwritten", taskDir)
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("dispatch: stat inbox target %s: %w", taskDir, err)
	}

	byPath := make(map[string]Artifact, len(verified.Result.Artifacts))
	for _, artifact := range verified.Result.Artifacts {
		byPath[artifact.Path] = artifact
	}
	type pending struct {
		artifact Artifact
		name     string
		data     []byte
	}
	pendings := make([]pending, 0, len(adoptPaths))
	usedNames := make(map[string]string, len(adoptPaths))
	for _, path := range adoptPaths {
		artifact, ok := byPath[path]
		if !ok {
			available := make([]string, 0, len(verified.Result.Artifacts))
			for _, entry := range verified.Result.Artifacts {
				available = append(available, entry.Path)
			}
			return nil, journal.Usagef("dispatch: --adopt %q is not an artifact of the verified result (artifacts: %s)", path, strings.Join(available, ", "))
		}
		name := filepath.Base(filepath.FromSlash(artifact.Path))
		if name == "adoption.json" {
			return nil, journal.Usagef("dispatch: cannot adopt an artifact named adoption.json (it collides with the adoption record)")
		}
		if previous, duplicate := usedNames[name]; duplicate {
			return nil, journal.Usagef("dispatch: --adopt %q and %q would both be written as %s; adopt only one", previous, path, name)
		}
		usedNames[name] = path
		fullPath := filepath.Join(OutboxPath(workDir), filepath.FromSlash(artifact.Path))
		if !journal.IsPathWithin(fullPath, OutboxPath(workDir)) {
			return nil, journal.Refusalf("dispatch: refusing to adopt %s: path escapes the outbox", artifact.Path)
		}
		info, err := os.Lstat(fullPath)
		if err != nil {
			return nil, journal.Dataf("dispatch: artifact %s disappeared before adoption: %v", artifact.Path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, journal.Refusalf("dispatch: refusing to adopt %s: it is not a regular file", artifact.Path)
		}
		if info.Size() != artifact.Bytes {
			return nil, journal.Dataf("dispatch: artifact %s changed size after verification; refusing to adopt", artifact.Path)
		}
		data, err := readFileLimited(fullPath, artifact.Bytes)
		if err != nil {
			return nil, journal.Dataf("dispatch: re-read artifact %s: %v", artifact.Path, err)
		}
		if int64(len(data)) != artifact.Bytes || !constantTimeEqual(HashBytes(data), artifact.SHA256) {
			return nil, journal.Dataf("dispatch: artifact %s changed after verification; refusing to adopt", artifact.Path)
		}
		pendings = append(pendings, pending{artifact: artifact, name: name, data: data})
	}

	// Write everything only after every artifact re-verified; on any error
	// remove the partial inbox task directory.
	adopted := make([]AdoptedArtifact, 0, len(pendings))
	if err := os.Mkdir(taskDir, 0o700); err != nil {
		if os.IsExist(err) {
			return nil, journal.Refusalf("dispatch: refusing to adopt into %s: the inbox target already exists and is never overwritten", taskDir)
		}
		return nil, fmt.Errorf("dispatch: create inbox target %s: %w", taskDir, err)
	}
	fail := func(err error) ([]AdoptedArtifact, error) {
		_ = os.RemoveAll(taskDir)
		return nil, err
	}
	for _, item := range pendings {
		target := filepath.Join(taskDir, item.name)
		if err := writeFileAtomic(target, item.data, 0o600); err != nil {
			return fail(fmt.Errorf("dispatch: write adopted artifact %s: %w", item.name, err))
		}
		adopted = append(adopted, AdoptedArtifact{
			Path:      item.artifact.Path,
			Name:      item.name,
			Bytes:     item.artifact.Bytes,
			SHA256:    item.artifact.SHA256,
			MediaType: item.artifact.MediaType,
		})
	}
	record := Adoption{
		Schema:         AdoptionSchema,
		TaskID:         verified.Result.TaskID,
		AdoptedAt:      time.Now().UTC().Format(time.RFC3339Nano),
		WorkDir:        workDir,
		ManifestSHA256: verified.ManifestSHA256,
		ResultSHA256:   verified.ResultSHA256,
		Trust:          AdoptionTrust,
		ReviewStatus:   AdoptionReviewStatus,
		Artifacts:      adopted,
		Note:           "Copied by lin dispatch --adopt from an untrusted worker. This is an unreviewed artifact in a reviewed inbox, not memory, journal, key or workspace state. Review it before any home process uses it.",
	}
	recordBytes, err := marshalIndented(&record)
	if err != nil {
		return fail(fmt.Errorf("dispatch: encode adoption.json: %w", err))
	}
	if err := writeFileAtomic(filepath.Join(taskDir, "adoption.json"), recordBytes, 0o600); err != nil {
		return fail(fmt.Errorf("dispatch: write adoption.json: %w", err))
	}
	return adopted, nil
}

func pathsOverlap(left, right string) bool {
	return journal.IsPathWithin(left, right) || journal.IsPathWithin(right, left)
}

// cappedWriter captures at most limit bytes and counts everything written. It
// never blocks the child: excess bytes are drained and discarded.
type cappedWriter struct {
	mu    sync.Mutex
	limit int
	data  []byte
	total int
}

func (writer *cappedWriter) Write(p []byte) (int, error) {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	writer.total += len(p)
	if room := writer.limit - len(writer.data); room > 0 {
		take := len(p)
		if take > room {
			take = room
		}
		writer.data = append(writer.data, p[:take]...)
	}
	return len(p), nil
}

// String returns the captured prefix plus a truncation marker if the child
// wrote more than the cap. The bytes are untrusted; human output must run them
// through SanitizeForDisplay.
func (writer *cappedWriter) String() string {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	text := string(writer.data)
	if writer.total > len(writer.data) {
		text += fmt.Sprintf(" [truncated %d bytes]", writer.total-len(writer.data))
	}
	return text
}
