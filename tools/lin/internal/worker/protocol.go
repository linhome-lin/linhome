// Package worker implements the M18 home/worker process boundary.
//
// The home process (the line: keys, memory, journals) is the trusted core. A
// worker is a disposable, untrusted process that receives one bounded task in
// its own temporary directory and returns a result plus artifacts. Home builds
// the task, scrubs the worker environment, enforces a wall-clock timeout and
// size budgets, kills the worker tree on timeout, validates the result manifest
// and hashes, and never writes anything the worker produced into memory,
// journals or keys. Only an explicit --adopt copies a verified artifact into a
// reviewed inbox, marked pending review.
//
// The protocol is deliberately small and JSON-only: task.json (home -> worker),
// outbox/result.json + outbox/manifest.json (worker -> home). See
// docs/M18-WORKER.md for the trust model, threat model and limits.
package worker

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linhome/lin/internal/journal"
)

// Schema identifiers.
const (
	TaskSchema     = "lin-worker-task-v1"
	ResultSchema   = "lin-worker-result-v1"
	ManifestSchema = "lin-worker-manifest-v1"
	AdoptionSchema = "lin-worker-adoption-v1"
	DispatchSchema = "lin-worker-dispatch-v1"
)

// Fixed names in a dispatch work directory.
const (
	TaskFile     = "task.json"
	ResultFile   = "result.json"
	ManifestFile = "manifest.json"
	StdoutFile   = "stdout.txt"
	StderrFile   = "stderr.txt"

	InputDir        = "input"     // home-copied inputs (read-only to the worker)
	ScratchDir      = "work"      // harness cwd; temp and fake home live here
	OutboxDir       = "outbox"    // worker output (the only thing home reads)
	ArtifactsDir    = "artifacts" // artifact subdirectory inside the outbox
	OutboxArtifacts = "artifacts"
)

// Harnesses the worker may run.
const (
	HarnessMock        = "mock"
	HarnessExec        = "exec"
	HarnessDSHHeadless = "dsh-headless"
)

// Built-in mock operation names.
const (
	MockEcho     = "echo"
	MockArtifact = "artifact"
	MockSleep    = "sleep"
	MockFail     = "fail"
	MockEnvProbe = "env-probe"
	MockOversize = "oversize"
)

// Worker result statuses.
const (
	StatusOK     = "ok"
	StatusFailed = "failed"
)

// Home-side dispatch statuses.
const (
	DispatchOK       = "ok"
	DispatchFailed   = "failed"
	DispatchTimeout  = "timeout"
	DispatchRejected = "rejected"
	DispatchRefused  = "refused"
)

// Budget defaults and hard bounds. The worker and the home independently
// enforce the same task limits; the home adds absolute bounds so a bad task
// file cannot ask for an unbounded read or wait.
const (
	DefaultTimeout          = 30 * time.Second
	MinTimeout              = 100 * time.Millisecond
	MaxTimeout              = 10 * time.Minute
	DefaultMaxStdoutBytes   = 256 * 1024
	DefaultMaxStderrBytes   = 64 * 1024
	DefaultMaxArtifactBytes = 4 * 1024 * 1024
	DefaultMaxTotalBytes    = 16 * 1024 * 1024
	DefaultMaxArtifacts     = 32

	HardMaxStdoutBytes   = 64 * 1024 * 1024
	HardMaxStderrBytes   = 16 * 1024 * 1024
	HardMaxArtifactBytes = 256 * 1024 * 1024
	HardMaxTotalBytes    = 512 * 1024 * 1024
	HardMaxArtifacts     = 256

	MaxTaskBytes     = 1 << 20
	MaxResultBytes   = 1 << 20
	MaxManifestBytes = 1 << 20
	MaxPromptBytes   = 64 * 1024
	MaxSummaryBytes  = 1024
	MaxErrorBytes    = 2048
	MaxArgs          = 64
	MaxArgBytes      = 4096

	MaxInputFiles      = 16
	MaxInputFileBytes  = 8 << 20
	MaxInputTotalBytes = 32 << 20

	MaxMockSleepMS = 10 * 60 * 1000
	MaxMockBytes   = HardMaxTotalBytes

	// MaxWorkerDiagnosticBytes bounds the worker process's own stdout/stderr
	// that the home captures for diagnostics. It is never part of the result.
	MaxWorkerDiagnosticBytes = 64 * 1024

	// AdoptionNote is recorded in every adoption record so a reader cannot
	// mistake the inbox for reviewed memory.
	AdoptionReviewStatus = "pending-review"
	AdoptionTrust        = "untrusted-worker-artifact"
)

var (
	taskIDPattern      = regexp.MustCompile(`^task-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{16}$`)
	namePattern        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	inputNamePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	artifactSegPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	sha256Pattern      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	mediaTypePattern   = regexp.MustCompile(`^[A-Za-z0-9.+-]{1,32}/[A-Za-z0-9.+-]{1,48}$`)
)

// Limits is the per-task budget written into the task spec. The home decides
// these values; the worker enforces them while producing the outbox and the
// home re-enforces them while accepting it.
type Limits struct {
	MaxStdoutBytes   int64 `json:"max_stdout_bytes"`
	MaxStderrBytes   int64 `json:"max_stderr_bytes"`
	MaxArtifactBytes int64 `json:"max_artifact_bytes"`
	MaxTotalBytes    int64 `json:"max_total_bytes"`
	MaxArtifacts     int   `json:"max_artifacts"`
}

// DefaultLimits returns the prototype defaults.
func DefaultLimits() Limits {
	return Limits{
		MaxStdoutBytes:   DefaultMaxStdoutBytes,
		MaxStderrBytes:   DefaultMaxStderrBytes,
		MaxArtifactBytes: DefaultMaxArtifactBytes,
		MaxTotalBytes:    DefaultMaxTotalBytes,
		MaxArtifacts:     DefaultMaxArtifacts,
	}
}

// Input describes one file the home copied into <work>/input/<name>.
type Input struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Task is the home -> worker task document (<work>/task.json). It names an
// allowlisted harness and carries budgets and (for exec) the allowlist name of
// an approved program. It never carries a home path, key or credential.
type Task struct {
	Schema      string   `json:"schema"`
	TaskID      string   `json:"task_id"`
	IssuedAt    string   `json:"issued_at"`
	TokenSHA256 string   `json:"token_sha256"`
	Harness     string   `json:"harness"`
	Prompt      string   `json:"prompt,omitempty"`
	MockOp      string   `json:"mock_op,omitempty"`
	MockSleepMS int64    `json:"mock_sleep_ms,omitempty"`
	MockBytes   int64    `json:"mock_bytes,omitempty"`
	Program     string   `json:"program,omitempty"`
	Args        []string `json:"args,omitempty"`
	Profile     string   `json:"profile,omitempty"`
	Inputs      []Input  `json:"inputs,omitempty"`
	Limits      Limits   `json:"limits"`
}

// FileRef is the hash/size of stdout.txt or stderr.txt.
type FileRef struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Artifact is one regular file under outbox/artifacts.
type Artifact struct {
	Path      string `json:"path"` // relative to the outbox, e.g. "artifacts/report.txt"
	Bytes     int64  `json:"bytes"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type,omitempty"`
}

// Result is the worker -> home result document (<work>/outbox/result.json).
type Result struct {
	Schema      string     `json:"schema"`
	TaskID      string     `json:"task_id"`
	TokenSHA256 string     `json:"token_sha256"`
	Harness     string     `json:"harness"`
	Status      string     `json:"status"`
	ExitCode    int        `json:"exit_code"`
	StartedAt   string     `json:"started_at"`
	FinishedAt  string     `json:"finished_at"`
	DurationMS  int64      `json:"duration_ms"`
	Summary     string     `json:"summary"`
	Error       string     `json:"error,omitempty"`
	Stdout      FileRef    `json:"stdout"`
	Stderr      FileRef    `json:"stderr"`
	Artifacts   []Artifact `json:"artifacts"`
}

// ManifestFile is one hashed file in the outbox.
type ManifestEntry struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Manifest lists every file in the outbox except manifest.json itself, so the
// home can verify the complete file set and detect missing, extra or altered
// files.
type Manifest struct {
	Schema     string          `json:"schema"`
	TaskID     string          `json:"task_id"`
	Files      []ManifestEntry `json:"files"`
	TotalBytes int64           `json:"total_bytes"`
}

// AdoptedArtifact is one artifact copied into the reviewed inbox.
type AdoptedArtifact struct {
	Path      string `json:"path"` // original outbox-relative path
	Name      string `json:"name"` // file name inside the inbox task directory
	Bytes     int64  `json:"bytes"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type,omitempty"`
}

// Adoption is the record written next to adopted artifacts. It is a provenance
// marker, not a memory/journal write: ReviewStatus stays "pending-review".
type Adoption struct {
	Schema         string            `json:"schema"`
	TaskID         string            `json:"task_id"`
	AdoptedAt      string            `json:"adopted_at"`
	WorkDir        string            `json:"work_dir"`
	ManifestSHA256 string            `json:"manifest_sha256"`
	ResultSHA256   string            `json:"result_sha256"`
	Trust          string            `json:"trust"`
	ReviewStatus   string            `json:"review_status"`
	Artifacts      []AdoptedArtifact `json:"artifacts"`
	Note           string            `json:"note"`
}

// DispatchResult is the home-side record printed by `lin dispatch` (and its
// JSON form). It contains only home-derived fields plus validated worker data;
// raw worker diagnostics are bounded and sanitized for human display.
type DispatchResult struct {
	Schema         string            `json:"schema"`
	TaskID         string            `json:"task_id"`
	Status         string            `json:"status"`
	ExitCode       int               `json:"exit_code"`
	WorkerExitCode int               `json:"worker_exit_code"`
	Harness        string            `json:"harness"`
	WorkDir        string            `json:"work_dir"`
	ResultPath     string            `json:"result_path,omitempty"`
	ManifestSHA256 string            `json:"manifest_sha256,omitempty"`
	ResultSHA256   string            `json:"result_sha256,omitempty"`
	StartedAt      string            `json:"started_at"`
	FinishedAt     string            `json:"finished_at"`
	DurationMS     int64             `json:"duration_ms"`
	Result         *Result           `json:"result,omitempty"`
	WorkerStdout   string            `json:"worker_stdout,omitempty"`
	WorkerStderr   string            `json:"worker_stderr,omitempty"`
	Adopted        []AdoptedArtifact `json:"adopted,omitempty"`
	Inbox          string            `json:"inbox,omitempty"`
	Error          string            `json:"error,omitempty"`
}

// AllowEntry maps an allowlist name to an absolute executable path. It is
// home-provided worker configuration, never task-controlled.
type AllowEntry struct {
	Name string
	Path string
}

// ParseAllowEntry parses "name=path" and validates the name.
func ParseAllowEntry(raw string) (AllowEntry, error) {
	raw = strings.TrimSpace(raw)
	equals := strings.IndexByte(raw, '=')
	if equals <= 0 || equals == len(raw)-1 {
		return AllowEntry{}, journal.Usagef("worker: --allow expects <name>=<absolute path> (got %q)", raw)
	}
	name := raw[:equals]
	path := raw[equals+1:]
	if !namePattern.MatchString(name) {
		return AllowEntry{}, journal.Usagef("worker: allowlist name %q must match %s", name, namePattern.String())
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return AllowEntry{}, journal.Usagef("worker: resolve allowlist path %q: %v", path, err)
	}
	absolute = filepath.Clean(absolute)
	info, err := os.Stat(absolute)
	if err != nil {
		return AllowEntry{}, journal.Usagef("worker: allowlist entry %q does not resolve to a file: %v", name, err)
	}
	if !info.Mode().IsRegular() {
		return AllowEntry{}, journal.Usagef("worker: allowlist entry %q must be a regular executable file (%s)", name, absolute)
	}
	return AllowEntry{Name: name, Path: absolute}, nil
}

// ValidateAllowEntries checks a list of allowlist entries (unique names, valid
// shapes). It does not touch the filesystem beyond the stat performed by
// ParseAllowEntry.
func ValidateAllowEntries(entries []AllowEntry) error {
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if !namePattern.MatchString(entry.Name) {
			return journal.Usagef("worker: allowlist name %q must match %s", entry.Name, namePattern.String())
		}
		if strings.TrimSpace(entry.Path) == "" || !filepath.IsAbs(entry.Path) {
			return journal.Usagef("worker: allowlist entry %q needs an absolute path", entry.Name)
		}
		if _, duplicate := seen[entry.Name]; duplicate {
			return journal.Usagef("worker: allowlist name %q is repeated", entry.Name)
		}
		seen[entry.Name] = struct{}{}
	}
	return nil
}

// ValidateLimits checks a task's budgets against the prototype's hard bounds.
func ValidateLimits(limits Limits) error {
	check := func(name string, value, hard int64) error {
		if value < 1 {
			return journal.Usagef("worker: limit %s must be a positive integer (got %d)", name, value)
		}
		if value > hard {
			return journal.Usagef("worker: limit %s=%d exceeds the prototype maximum %d", name, value, hard)
		}
		return nil
	}
	if err := check("max_stdout_bytes", limits.MaxStdoutBytes, HardMaxStdoutBytes); err != nil {
		return err
	}
	if err := check("max_stderr_bytes", limits.MaxStderrBytes, HardMaxStderrBytes); err != nil {
		return err
	}
	if err := check("max_artifact_bytes", limits.MaxArtifactBytes, HardMaxArtifactBytes); err != nil {
		return err
	}
	if err := check("max_total_bytes", limits.MaxTotalBytes, HardMaxTotalBytes); err != nil {
		return err
	}
	if limits.MaxArtifacts < 1 || limits.MaxArtifacts > HardMaxArtifacts {
		return journal.Usagef("worker: limit max_artifacts must be in [1, %d] (got %d)", HardMaxArtifacts, limits.MaxArtifacts)
	}
	// A failed task still writes its captured stdout and stderr, so the total
	// budget must at least cover both output caps; otherwise a failed worker
	// could never produce an acceptable result.
	if limits.MaxTotalBytes < limits.MaxStdoutBytes+limits.MaxStderrBytes {
		return journal.Usagef("worker: limit max_total_bytes (%d) must be at least max_stdout_bytes + max_stderr_bytes (%d)",
			limits.MaxTotalBytes, limits.MaxStdoutBytes+limits.MaxStderrBytes)
	}
	return nil
}

// NewTaskID returns a fresh task identifier: task-YYYYMMDDTHHMMSSZ-<16 hex>.
func NewTaskID(now time.Time) (string, error) {
	random, err := randomHex(8)
	if err != nil {
		return "", err
	}
	return "task-" + now.UTC().Format("20060102T150405Z") + "-" + random, nil
}

// NewToken returns a fresh per-task bearer token and its SHA-256 digest. The
// plaintext token goes only into the worker process environment; the task file
// carries the digest.
func NewToken() (token string, tokenSHA256 string, err error) {
	token, err = randomHex(32)
	if err != nil {
		return "", "", err
	}
	return token, HashBytes([]byte(token)), nil
}

func randomHex(n int) (string, error) {
	buffer := make([]byte, n)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("worker: read random bytes: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}

// HashBytes returns the lowercase hex SHA-256 digest of data.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// HashFileLimited hashes at most limit bytes of a regular file and reports the
// number of bytes read. The caller checks the file size first, so this is a
// second bound rather than the primary cap.
func HashFileLimited(path string, limit int64) (int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	hasher := sha256.New()
	copied, err := io.Copy(hasher, io.LimitReader(file, limit+1))
	if err != nil {
		return copied, "", err
	}
	if copied > limit {
		return copied, "", fmt.Errorf("file %s is larger than the %d-byte limit", path, limit)
	}
	return copied, hex.EncodeToString(hasher.Sum(nil)), nil
}

// ValidateTask checks the full task contract. The worker calls it on task.json
// before running anything; the home calls it before writing the file.
func ValidateTask(task *Task) error {
	if task == nil {
		return journal.Usagef("worker: task is missing")
	}
	if task.Schema != TaskSchema {
		return journal.Usagef("worker: task schema is %q, want %q", task.Schema, TaskSchema)
	}
	if !taskIDPattern.MatchString(task.TaskID) {
		return journal.Usagef("worker: task_id %q is not a valid task identifier", task.TaskID)
	}
	if _, err := time.Parse(time.RFC3339Nano, task.IssuedAt); err != nil {
		return journal.Usagef("worker: task issued_at %q is not an RFC3339 timestamp", task.IssuedAt)
	}
	if !sha256Pattern.MatchString(task.TokenSHA256) {
		return journal.Usagef("worker: task token_sha256 %q is not a SHA-256 hex digest", task.TokenSHA256)
	}
	if utf8.RuneCountInString(task.Prompt) > MaxPromptBytes {
		return journal.Usagef("worker: task prompt exceeds %d characters", MaxPromptBytes)
	}
	if len(task.Args) > MaxArgs {
		return journal.Usagef("worker: task has %d arguments; the maximum is %d", len(task.Args), MaxArgs)
	}
	for index, arg := range task.Args {
		if len(arg) > MaxArgBytes {
			return journal.Usagef("worker: task argument %d exceeds %d bytes", index+1, MaxArgBytes)
		}
	}
	if task.Program != "" && !namePattern.MatchString(task.Program) {
		return journal.Usagef("worker: task program %q must match %s", task.Program, namePattern.String())
	}
	if task.Profile != "" && !namePattern.MatchString(task.Profile) {
		return journal.Usagef("worker: task profile %q must match %s", task.Profile, namePattern.String())
	}
	if err := ValidateLimits(task.Limits); err != nil {
		return err
	}
	if len(task.Inputs) > MaxInputFiles {
		return journal.Usagef("worker: task lists %d inputs; the maximum is %d", len(task.Inputs), MaxInputFiles)
	}
	seenInputs := make(map[string]struct{}, len(task.Inputs))
	var inputTotal int64
	for index, input := range task.Inputs {
		if !inputNamePattern.MatchString(input.Name) {
			return journal.Usagef("worker: task input %d name %q is not a safe file name", index+1, input.Name)
		}
		if _, duplicate := seenInputs[input.Name]; duplicate {
			return journal.Usagef("worker: task input name %q is repeated", input.Name)
		}
		seenInputs[input.Name] = struct{}{}
		if input.Bytes < 0 || input.Bytes > MaxInputFileBytes {
			return journal.Usagef("worker: task input %q size %d is outside [0, %d]", input.Name, input.Bytes, MaxInputFileBytes)
		}
		if !sha256Pattern.MatchString(input.SHA256) {
			return journal.Usagef("worker: task input %q sha256 is not a SHA-256 hex digest", input.Name)
		}
		inputTotal += input.Bytes
	}
	if inputTotal > MaxInputTotalBytes {
		return journal.Usagef("worker: task inputs total %d bytes; the maximum is %d", inputTotal, MaxInputTotalBytes)
	}

	switch task.Harness {
	case HarnessMock:
		if task.Program != "" || len(task.Args) != 0 || task.Profile != "" {
			return journal.Usagef("worker: harness mock does not take program, args or profile")
		}
		switch task.MockOp {
		case MockEcho, MockArtifact, MockFail, MockEnvProbe:
			if task.MockSleepMS != 0 || task.MockBytes != 0 {
				return journal.Usagef("worker: mock op %q does not take mock_sleep_ms or mock_bytes", task.MockOp)
			}
		case MockSleep:
			if task.MockSleepMS < 1 || task.MockSleepMS > MaxMockSleepMS {
				return journal.Usagef("worker: mock op sleep requires mock_sleep_ms in [1, %d] (got %d)", MaxMockSleepMS, task.MockSleepMS)
			}
			if task.MockBytes != 0 {
				return journal.Usagef("worker: mock op sleep does not take mock_bytes")
			}
		case MockOversize:
			if task.MockBytes < 1 || task.MockBytes > MaxMockBytes {
				return journal.Usagef("worker: mock op oversize requires mock_bytes in [1, %d] (got %d)", MaxMockBytes, task.MockBytes)
			}
			if task.MockSleepMS != 0 {
				return journal.Usagef("worker: mock op oversize does not take mock_sleep_ms")
			}
		default:
			return journal.Usagef("worker: mock_op %q is not on the worker allowlist (want echo, artifact, sleep, fail, env-probe or oversize)", task.MockOp)
		}
	case HarnessExec:
		if task.Program == "" {
			return journal.Usagef("worker: harness exec requires an allowlisted --program name")
		}
		if task.MockOp != "" || task.MockSleepMS != 0 || task.MockBytes != 0 || task.Profile != "" {
			return journal.Usagef("worker: harness exec does not take mock_* or profile fields")
		}
	case HarnessDSHHeadless:
		if task.Program != "" || len(task.Args) != 0 || task.MockOp != "" || task.MockSleepMS != 0 || task.MockBytes != 0 {
			return journal.Usagef("worker: harness dsh-headless does not take program, args or mock_* fields")
		}
		if task.Profile == "" {
			return journal.Usagef("worker: harness dsh-headless requires a profile name")
		}
	default:
		return journal.Usagef("worker: harness %q is not on the worker allowlist (want mock, exec or dsh-headless)", task.Harness)
	}
	return nil
}

// ValidateResultShape checks a result document's schema-level invariants
// independent of the outbox files. The home additionally cross-checks every
// file against the manifest.
func ValidateResultShape(result *Result, task *Task) error {
	if result == nil {
		return journal.Dataf("worker: result is missing")
	}
	if result.Schema != ResultSchema {
		return journal.Dataf("worker: result schema is %q, want %q", result.Schema, ResultSchema)
	}
	if result.TaskID != task.TaskID {
		return journal.Refusalf("worker: result task_id %q does not match the dispatched task %q", result.TaskID, task.TaskID)
	}
	if !constantTimeEqual(result.TokenSHA256, task.TokenSHA256) {
		return journal.Refusalf("worker: result token digest does not match this task's per-task token")
	}
	if result.Harness != task.Harness {
		return journal.Dataf("worker: result harness %q does not match the task harness %q", result.Harness, task.Harness)
	}
	switch result.Status {
	case StatusOK:
		if result.ExitCode != 0 {
			return journal.Dataf("worker: result status is ok but exit_code is %d", result.ExitCode)
		}
		if result.Error != "" {
			return journal.Dataf("worker: result status is ok but carries an error message")
		}
	case StatusFailed:
		if strings.TrimSpace(result.Error) == "" {
			return journal.Dataf("worker: result status is failed but carries no error message")
		}
	default:
		return journal.Dataf("worker: result status %q is not ok or failed", result.Status)
	}
	if len(result.Summary) > MaxSummaryBytes {
		return journal.Dataf("worker: result summary is %d bytes; the maximum is %d", len(result.Summary), MaxSummaryBytes)
	}
	if len(result.Error) > MaxErrorBytes {
		return journal.Dataf("worker: result error is %d bytes; the maximum is %d", len(result.Error), MaxErrorBytes)
	}
	if _, err := time.Parse(time.RFC3339Nano, result.StartedAt); err != nil {
		return journal.Dataf("worker: result started_at %q is not an RFC3339 timestamp", result.StartedAt)
	}
	if _, err := time.Parse(time.RFC3339Nano, result.FinishedAt); err != nil {
		return journal.Dataf("worker: result finished_at %q is not an RFC3339 timestamp", result.FinishedAt)
	}
	if result.DurationMS < 0 {
		return journal.Dataf("worker: result duration_ms must not be negative")
	}
	if result.Stdout.Path != StdoutFile {
		return journal.Dataf("worker: result stdout path is %q, want %q", result.Stdout.Path, StdoutFile)
	}
	if result.Stderr.Path != StderrFile {
		return journal.Dataf("worker: result stderr path is %q, want %q", result.Stderr.Path, StderrFile)
	}
	if err := validateFileRef(result.Stdout, StdoutFile); err != nil {
		return err
	}
	if err := validateFileRef(result.Stderr, StderrFile); err != nil {
		return err
	}
	if len(result.Artifacts) > task.Limits.MaxArtifacts {
		return journal.Dataf("worker: result lists %d artifacts; the maximum is %d", len(result.Artifacts), task.Limits.MaxArtifacts)
	}
	seen := make(map[string]struct{}, len(result.Artifacts))
	for index, artifact := range result.Artifacts {
		if err := validateArtifactPath(artifact.Path); err != nil {
			return journal.Dataf("worker: result artifact %d: %v", index+1, err)
		}
		if err := validateFileRef(FileRef{Path: artifact.Path, Bytes: artifact.Bytes, SHA256: artifact.SHA256}, artifact.Path); err != nil {
			return err
		}
		if artifact.Bytes > task.Limits.MaxArtifactBytes {
			return journal.Dataf("worker: artifact %s is %d bytes; the per-artifact budget is %d", artifact.Path, artifact.Bytes, task.Limits.MaxArtifactBytes)
		}
		if artifact.MediaType != "" && !mediaTypePattern.MatchString(artifact.MediaType) {
			return journal.Dataf("worker: artifact %s media_type %q is not a simple type/subtype", artifact.Path, artifact.MediaType)
		}
		if _, duplicate := seen[artifact.Path]; duplicate {
			return journal.Dataf("worker: result artifact path %q is listed twice", artifact.Path)
		}
		seen[artifact.Path] = struct{}{}
	}
	payload := result.Stdout.Bytes + result.Stderr.Bytes
	for _, artifact := range result.Artifacts {
		payload += artifact.Bytes
	}
	if payload > task.Limits.MaxTotalBytes {
		return journal.Dataf("worker: result payload is %d bytes; the total budget is %d", payload, task.Limits.MaxTotalBytes)
	}
	return nil
}

func validateFileRef(ref FileRef, what string) error {
	if ref.Bytes < 0 {
		return journal.Dataf("worker: %s has a negative size", what)
	}
	if !sha256Pattern.MatchString(ref.SHA256) {
		return journal.Dataf("worker: %s sha256 is not a SHA-256 hex digest", what)
	}
	return nil
}

// validateArtifactPath enforces the artifact path grammar:
//
//	artifacts/<segment>(/<segment>)*
//
// where every segment is a safe file name (letters, digits, dot, underscore,
// dash), with no empty, "." or ".." segment. Backslashes, drive prefixes,
// absolute paths and control characters are refused.
func validateArtifactPath(path string) error {
	if path == "" {
		return fmt.Errorf("empty path")
	}
	if len(path) > 300 {
		return fmt.Errorf("path is longer than 300 bytes")
	}
	if strings.HasPrefix(path, "/") || strings.Contains(path, "\\") || strings.Contains(path, ":") {
		return fmt.Errorf("path %q must be a relative forward-slash path with no drive or backslash", path)
	}
	if !utf8.ValidString(path) {
		return fmt.Errorf("path is not valid UTF-8")
	}
	parts := strings.Split(path, "/")
	if len(parts) < 2 || len(parts) > 9 {
		return fmt.Errorf("path %q must be artifacts/<one or more safe segments>", path)
	}
	if parts[0] != ArtifactsDir {
		return fmt.Errorf("path %q must start with %s/", path, ArtifactsDir)
	}
	for _, segment := range parts[1:] {
		if segment == "" || segment == "." || segment == ".." {
			return fmt.Errorf("path %q contains an empty or dot segment", path)
		}
		if !artifactSegPattern.MatchString(segment) {
			return fmt.Errorf("path %q has a segment %q outside [A-Za-z0-9._-]", path, segment)
		}
	}
	return nil
}

// validateManifestPath allows exactly the three fixed files and artifact paths.
func validateManifestPath(path string) error {
	switch path {
	case ResultFile, StdoutFile, StderrFile:
		return nil
	case ManifestFile:
		return fmt.Errorf("manifest.json must not list itself")
	}
	return validateArtifactPath(path)
}

// ValidateManifestShape checks the manifest document before file cross-checks.
func ValidateManifestShape(manifest *Manifest, task *Task) error {
	if manifest == nil {
		return journal.Dataf("worker: manifest is missing")
	}
	if manifest.Schema != ManifestSchema {
		return journal.Dataf("worker: manifest schema is %q, want %q", manifest.Schema, ManifestSchema)
	}
	if manifest.TaskID != task.TaskID {
		return journal.Refusalf("worker: manifest task_id %q does not match the dispatched task %q", manifest.TaskID, task.TaskID)
	}
	if len(manifest.Files) > task.Limits.MaxArtifacts+3 {
		return journal.Dataf("worker: manifest lists %d files; the maximum is %d", len(manifest.Files), task.Limits.MaxArtifacts+3)
	}
	seen := make(map[string]struct{}, len(manifest.Files))
	var total int64
	for index, file := range manifest.Files {
		if err := validateManifestPath(file.Path); err != nil {
			return journal.Refusalf("worker: manifest entry %d: %v", index+1, err)
		}
		if _, duplicate := seen[file.Path]; duplicate {
			return journal.Dataf("worker: manifest lists %q twice", file.Path)
		}
		seen[file.Path] = struct{}{}
		if file.Bytes < 0 {
			return journal.Dataf("worker: manifest entry %s has a negative size", file.Path)
		}
		if !sha256Pattern.MatchString(file.SHA256) {
			return journal.Dataf("worker: manifest entry %s sha256 is not a SHA-256 hex digest", file.Path)
		}
		total += file.Bytes
	}
	if _, ok := seen[ResultFile]; !ok {
		return journal.Dataf("worker: manifest does not list result.json")
	}
	if _, ok := seen[StdoutFile]; !ok {
		return journal.Dataf("worker: manifest does not list stdout.txt")
	}
	if _, ok := seen[StderrFile]; !ok {
		return journal.Dataf("worker: manifest does not list stderr.txt")
	}
	if manifest.TotalBytes != total {
		return journal.Dataf("worker: manifest total_bytes is %d but its files sum to %d", manifest.TotalBytes, total)
	}
	return nil
}

// constantTimeEqual compares two token digests without short-circuiting.
func constantTimeEqual(left, right string) bool {
	if len(left) != len(right) {
		return false
	}
	var difference byte
	for index := 0; index < len(left); index++ {
		difference |= left[index] ^ right[index]
	}
	return difference == 0
}

// decodeStrictJSON decodes exactly one JSON value with unknown fields refused.
func decodeStrictJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return fmt.Errorf("trailing JSON value")
		}
		return err
	}
	return nil
}

// readFileLimited reads a regular file of at most limit bytes. A symlink or
// non-regular file is refused.
func readFileLimited(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symbolic link", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s is %d bytes; the limit is %d", path, info.Size(), limit)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s grew past the %d-byte limit while reading", path, limit)
	}
	return data, nil
}

// SanitizeForDisplay makes untrusted text safe for a single printable field:
// control characters (including ESC/ANSI sequences), tabs and newlines become
// spaces, runs collapse, and the result is capped in characters. JSON output
// does not need this because encoding/json escapes control characters.
func SanitizeForDisplay(text string, maxRunes int) string {
	var builder strings.Builder
	for _, r := range text {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			builder.WriteByte(' ')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			builder.WriteByte(' ')
		default:
			builder.WriteRune(r)
		}
	}
	collapsed := strings.Join(strings.Fields(builder.String()), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(collapsed) <= maxRunes {
		return collapsed
	}
	runes := []rune(collapsed)
	return string(runes[:maxRunes]) + "..."
}

// sortedManifestFiles returns the manifest entries in a deterministic path
// order. It is used when writing the manifest.
func sortedManifestFiles(files []ManifestEntry) []ManifestEntry {
	ordered := append([]ManifestEntry(nil), files...)
	sort.Slice(ordered, func(left, right int) bool { return ordered[left].Path < ordered[right].Path })
	return ordered
}

// writeFileAtomic writes data to path through a temp file in the same
// directory and renames it into place.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".tmp-worker-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	cleanup := func() {
		temp.Close()
		os.Remove(tempPath)
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := temp.Close(); err != nil {
		os.Remove(tempPath)
		return err
	}
	if err := os.Chmod(tempPath, perm); err != nil {
		os.Remove(tempPath)
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		os.Remove(tempPath)
		return err
	}
	return nil
}
