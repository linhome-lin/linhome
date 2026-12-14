// Command linworkermock is the offline mock worker/harness binary for the M18
// home/worker boundary drills and tests. It is a development/test helper, not
// part of the harness: no tool mounts it.
//
// It plays four roles, all offline and deterministic:
//
//  1. Fake worker wrapper for `lin dispatch --worker-bin <linworkermock>`:
//     invoked as `linworkermock worker run --work <dir> --mode <mode>
//     [--bytes N] [--pid-file <path>] [--sleep-ms N]`. Modes below produce
//     valid evidence, malformed/oversized/tampered evidence, or an escaping
//     process tree, so dispatch's validation, budgets and timeout can be
//     tested without a real agent.
//
//  2. Allowlisted exec harness for `lin dispatch --harness exec --program mock
//     --allow mock=<linworkermock>`: `linworkermock --mode artifact|env-dump|
//     fail|oversize|sleep` writes artifacts under $LIN_WORKER_ARTIFACTS and
//     prints to stdout.
//
//  3. Fake `dsh` for the dsh-headless adapter: invoked as
//     `linworkermock --profile <name> --json -`; it requires DSH_HOME to point
//     at a disposable directory, reads the prompt from stdin, writes a marker
//     under $DSH_HOME/sessions, and prints JSON event lines.
//
//  4. Sleep child for the process-tree kill test: `linworkermock sleep-child`.
//
// None of these modes reads a live DSH home or calls a provider. See
// docs/M18-WORKER.md and tools/m18/README.md.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	taskSchema     = "lin-worker-task-v1"
	resultSchema   = "lin-worker-result-v1"
	manifestSchema = "lin-worker-manifest-v1"
)

type taskDoc struct {
	TaskID      string `json:"task_id"`
	TokenSHA256 string `json:"token_sha256"`
	Prompt      string `json:"prompt"`
	MockOp      string `json:"mock_op"`
}

type fileRef struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type artifactDoc struct {
	Path      string `json:"path"`
	Bytes     int64  `json:"bytes"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type,omitempty"`
}

type resultDoc struct {
	Schema      string        `json:"schema"`
	TaskID      string        `json:"task_id"`
	TokenSHA256 string        `json:"token_sha256"`
	Harness     string        `json:"harness"`
	Status      string        `json:"status"`
	ExitCode    int           `json:"exit_code"`
	StartedAt   string        `json:"started_at"`
	FinishedAt  string        `json:"finished_at"`
	DurationMS  int64         `json:"duration_ms"`
	Summary     string        `json:"summary"`
	Error       string        `json:"error,omitempty"`
	Stdout      fileRef       `json:"stdout"`
	Stderr      fileRef       `json:"stderr"`
	Artifacts   []artifactDoc `json:"artifacts"`
}

type manifestFileDoc struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type manifestDoc struct {
	Schema     string            `json:"schema"`
	TaskID     string            `json:"task_id"`
	Files      []manifestFileDoc `json:"files"`
	TotalBytes int64             `json:"total_bytes"`
}

type stringList []string

func (list *stringList) String() string { return strings.Join(*list, ",") }
func (list *stringList) Set(value string) error {
	*list = append(*list, value)
	return nil
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	switch {
	case len(args) >= 2 && args[0] == "worker" && args[1] == "run":
		return runFakeWorker(args[2:])
	case len(args) >= 1 && args[0] == "sleep-child":
		return runSleepChild(args[1:])
	case containsArg(args, "--profile"):
		return runFakeDSH(args)
	default:
		return runHarness(args)
	}
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want || strings.HasPrefix(arg, want+"=") {
			return true
		}
	}
	return false
}

func shaHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func marshalIndented(value any) []byte {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		panic(err)
	}
	return append(data, '\n')
}

// readTask reads task.json from the work directory.
func readTask(workDir string) (taskDoc, error) {
	data, err := os.ReadFile(filepath.Join(workDir, "task.json"))
	if err != nil {
		return taskDoc{}, err
	}
	var task taskDoc
	if err := json.Unmarshal(data, &task); err != nil {
		return taskDoc{}, err
	}
	return task, nil
}

// writeOutboxFiles writes a map of outbox-relative files (creating parent
// directories). It does not write manifest.json.
func writeOutboxFiles(workDir string, files map[string][]byte) error {
	outbox := filepath.Join(workDir, "outbox")
	if err := os.MkdirAll(outbox, 0o700); err != nil {
		return err
	}
	for relative, data := range files {
		target := filepath.Join(outbox, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// writeManifest hashes every supplied outbox file except manifest.json and
// writes manifest.json. A nil override map lets a caller substitute a wrong
// hash for a path (used by the tampered-evidence modes).
func writeManifest(workDir, taskID string, files map[string][]byte, overrides map[string]string) error {
	manifest := manifestDoc{Schema: manifestSchema, TaskID: taskID}
	for relative, data := range files {
		if relative == "manifest.json" {
			continue
		}
		digest := shaHex(data)
		if override, ok := overrides[relative]; ok {
			digest = override
		}
		manifest.Files = append(manifest.Files, manifestFileDoc{Path: relative, Bytes: int64(len(data)), SHA256: digest})
	}
	sort.Slice(manifest.Files, func(left, right int) bool { return manifest.Files[left].Path < manifest.Files[right].Path })
	for _, file := range manifest.Files {
		manifest.TotalBytes += file.Bytes
	}
	return os.WriteFile(filepath.Join(workDir, "outbox", "manifest.json"), marshalIndented(manifest), 0o600)
}

// buildResultDoc builds a result document and the matching outbox files for a
// simple ok/failed outcome with optional artifacts.
func buildResultDoc(task taskDoc, status string, exitCode int, summary, errText string, stdout, stderr []byte, artifacts map[string][]byte) (resultDoc, map[string][]byte) {
	files := map[string][]byte{
		"stdout.txt": stdout,
		"stderr.txt": stderr,
	}
	result := resultDoc{
		Schema:      resultSchema,
		TaskID:      task.TaskID,
		TokenSHA256: task.TokenSHA256,
		Harness:     "mock", // never compared by home; validated against the task
		Status:      status,
		ExitCode:    exitCode,
		StartedAt:   time.Now().UTC().Add(-10 * time.Millisecond).Format(time.RFC3339Nano),
		FinishedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		DurationMS:  10,
		Summary:     summary,
		Error:       errText,
		Stdout:      fileRef{Path: "stdout.txt", Bytes: int64(len(stdout)), SHA256: shaHex(stdout)},
		Stderr:      fileRef{Path: "stderr.txt", Bytes: int64(len(stderr)), SHA256: shaHex(stderr)},
	}
	paths := make([]string, 0, len(artifacts))
	for path := range artifacts {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		data := artifacts[path]
		files[path] = data
		result.Artifacts = append(result.Artifacts, artifactDoc{
			Path:   path,
			Bytes:  int64(len(data)),
			SHA256: shaHex(data),
		})
	}
	return result, files
}

func writeValidOutbox(workDir string, task taskDoc, result resultDoc, files map[string][]byte) error {
	files["result.json"] = marshalIndented(result)
	if err := writeOutboxFiles(workDir, files); err != nil {
		return err
	}
	return writeManifest(workDir, task.TaskID, files, nil)
}

func failf(format string, args ...any) int {
	fmt.Fprintf(os.Stderr, "linworkermock: "+format+"\n", args...)
	return 2
}

// runFakeWorker implements the fake worker wrapper modes.
func runFakeWorker(args []string) int {
	flags := flag.NewFlagSet("linworkermock worker run", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	work := flags.String("work", "", "work directory")
	mode := flags.String("mode", "dutiful", "fake worker mode")
	bytesFlag := flags.Int64("bytes", 1048576, "artifact size for oversize/tamper modes")
	sleepMS := flags.Int64("sleep-ms", 60000, "sleep duration for tree/sleep modes")
	pidFile := flags.String("pid-file", "", "PID record output path for tree mode")
	var allow stringList
	flags.Var(&allow, "allow", "ignored harness allowlist (repeatable)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*work) == "" {
		return failf("missing --work")
	}
	workDir := *work
	outbox := filepath.Join(workDir, "outbox")
	if err := os.MkdirAll(outbox, 0o700); err != nil {
		return failf("create outbox: %v", err)
	}
	task, err := readTask(workDir)
	if err != nil {
		return failf("read task.json: %v", err)
	}

	switch *mode {
	case "dutiful":
		files := map[string][]byte{
			"stdout.txt":                  []byte("linworkermock worker: " + task.Prompt + "\n"),
			"stderr.txt":                  []byte{},
			"artifacts/worker-report.txt": []byte("linworkermock external worker report\nprompt: " + task.Prompt + "\n"),
		}
		result, files2 := buildResultDoc(task, "ok", 0, "external mock worker: "+task.Prompt, "", files["stdout.txt"], files["stderr.txt"], map[string][]byte{"artifacts/worker-report.txt": files["artifacts/worker-report.txt"]})
		if err := writeValidOutbox(workDir, task, result, files2); err != nil {
			return failf("write outbox: %v", err)
		}
		return 0
	case "malformed":
		files := map[string][]byte{
			"stdout.txt":  []byte("malformed result mode\n"),
			"stderr.txt":  []byte{},
			"result.json": []byte(`{"schema": "lin-worker-result-v1", "task_id": `),
		}
		if err := writeOutboxFiles(workDir, files); err != nil {
			return failf("write outbox: %v", err)
		}
		if err := writeManifest(workDir, task.TaskID, files, nil); err != nil {
			return failf("write manifest: %v", err)
		}
		return 0
	case "missing-manifest":
		result, files := buildResultDoc(task, "ok", 0, "valid result without a manifest", "", []byte("no manifest mode\n"), nil, nil)
		files["result.json"] = marshalIndented(result)
		if err := writeOutboxFiles(workDir, files); err != nil {
			return failf("write outbox: %v", err)
		}
		return 0
	case "hash-mismatch":
		content := []byte("tampered artifact content\n")
		wrongSHA := shaHex([]byte("what the manifest hoped was there\n"))
		result, files := buildResultDoc(task, "ok", 0, "hash mismatch mode", "", []byte("hash mismatch mode\n"), nil, map[string][]byte{"artifacts/tampered.txt": content})
		// Make result and manifest agree on a hash that does not match the file.
		result.Artifacts[0].SHA256 = wrongSHA
		files["result.json"] = marshalIndented(result)
		if err := writeOutboxFiles(workDir, files); err != nil {
			return failf("write outbox: %v", err)
		}
		if err := writeManifest(workDir, task.TaskID, files, map[string]string{"artifacts/tampered.txt": wrongSHA}); err != nil {
			return failf("write manifest: %v", err)
		}
		return 0
	case "extra-file":
		result, files := buildResultDoc(task, "ok", 0, "extra file mode", "", []byte("extra file mode\n"), nil, nil)
		files["result.json"] = marshalIndented(result)
		files["extra.txt"] = []byte("this file is not in the manifest\n")
		if err := writeOutboxFiles(workDir, files); err != nil {
			return failf("write outbox: %v", err)
		}
		// Manifest deliberately excludes extra.txt.
		delete(files, "extra.txt")
		if err := writeManifest(workDir, task.TaskID, files, nil); err != nil {
			return failf("write manifest: %v", err)
		}
		return 0
	case "traversal":
		result, files := buildResultDoc(task, "ok", 0, "traversal manifest mode", "", []byte("traversal mode\n"), nil, nil)
		files["result.json"] = marshalIndented(result)
		if err := writeOutboxFiles(workDir, files); err != nil {
			return failf("write outbox: %v", err)
		}
		manifest := manifestDoc{Schema: manifestSchema, TaskID: task.TaskID}
		for relative, data := range files {
			manifest.Files = append(manifest.Files, manifestFileDoc{Path: relative, Bytes: int64(len(data)), SHA256: shaHex(data)})
		}
		escape := []byte("outside the outbox")
		manifest.Files = append(manifest.Files, manifestFileDoc{Path: "../escape.txt", Bytes: int64(len(escape)), SHA256: shaHex(escape)})
		sort.Slice(manifest.Files, func(left, right int) bool { return manifest.Files[left].Path < manifest.Files[right].Path })
		for _, file := range manifest.Files {
			manifest.TotalBytes += file.Bytes
		}
		if err := os.WriteFile(filepath.Join(outbox, "manifest.json"), marshalIndented(manifest), 0o600); err != nil {
			return failf("write manifest: %v", err)
		}
		return 0
	case "oversize":
		if *bytesFlag < 1 {
			return failf("--bytes must be positive")
		}
		big := make([]byte, *bytesFlag)
		for index := range big {
			big[index] = 'x'
		}
		result, files := buildResultDoc(task, "ok", 0, "oversize artifact mode", "", []byte("oversize mode\n"), nil, map[string][]byte{"artifacts/big.bin": big})
		files["result.json"] = marshalIndented(result)
		if err := writeOutboxFiles(workDir, files); err != nil {
			return failf("write outbox: %v", err)
		}
		if err := writeManifest(workDir, task.TaskID, files, nil); err != nil {
			return failf("write manifest: %v", err)
		}
		return 0
	case "wrong-token":
		taskCopy := task
		taskCopy.TokenSHA256 = strings.Repeat("0", 64)
		result, files := buildResultDoc(taskCopy, "ok", 0, "wrong token mode", "", []byte("wrong token mode\n"), nil, nil)
		result.TaskID = task.TaskID
		files["result.json"] = marshalIndented(result)
		if err := writeOutboxFiles(workDir, files); err != nil {
			return failf("write outbox: %v", err)
		}
		if err := writeManifest(workDir, task.TaskID, files, nil); err != nil {
			return failf("write manifest: %v", err)
		}
		return 0
	case "wrong-task":
		taskCopy := task
		taskCopy.TaskID = "task-20000101T000000Z-0000000000000000"
		result, files := buildResultDoc(taskCopy, "ok", 0, "wrong task mode", "", []byte("wrong task mode\n"), nil, nil)
		files["result.json"] = marshalIndented(result)
		if err := writeOutboxFiles(workDir, files); err != nil {
			return failf("write outbox: %v", err)
		}
		if err := writeManifest(workDir, task.TaskID, files, nil); err != nil {
			return failf("write manifest: %v", err)
		}
		return 0
	case "env-dump":
		probe := map[string]any{
			"schema":         "linworkermock-env-probe-v1",
			"cwd":            cwd(),
			"workdir":        workDir,
			"env":            redactedEnv(),
			"token_redacted": true,
		}
		artifact := marshalIndented(probe)
		result, files := buildResultDoc(task, "ok", 0, "external worker environment dump", "", []byte("env-dump mode\n"), nil, map[string][]byte{"artifacts/env.json": artifact})
		files["result.json"] = marshalIndented(result)
		if err := writeOutboxFiles(workDir, files); err != nil {
			return failf("write outbox: %v", err)
		}
		if err := writeManifest(workDir, task.TaskID, files, nil); err != nil {
			return failf("write manifest: %v", err)
		}
		return 0
	case "home-read":
		artifact := marshalIndented(homeProbe(workDir))
		result, files := buildResultDoc(task, "ok", 0, "external worker attempted home-path reads", "", []byte("home-read mode\n"), nil, map[string][]byte{"artifacts/home-probe.json": artifact})
		files["result.json"] = marshalIndented(result)
		if err := writeOutboxFiles(workDir, files); err != nil {
			return failf("write outbox: %v", err)
		}
		if err := writeManifest(workDir, task.TaskID, files, nil); err != nil {
			return failf("write manifest: %v", err)
		}
		return 0
	case "noisy":
		summary := "noisy\x1b[31m RED \x1b[0m summary\nwith a second line"
		result, files := buildResultDoc(task, "ok", 0, summary, "", []byte("noisy mode\n"), nil, nil)
		files["result.json"] = marshalIndented(result)
		if err := writeValidOutbox(workDir, task, result, files); err != nil {
			return failf("write outbox: %v", err)
		}
		fmt.Fprint(os.Stderr, "\x1b[31mnoisy worker stderr\x1b[0m\n")
		return 0
	case "bad-exit":
		result, files := buildResultDoc(task, "ok", 0, "result claims ok but worker exits nonzero", "", []byte("bad exit mode\n"), nil, nil)
		files["result.json"] = marshalIndented(result)
		if err := writeValidOutbox(workDir, task, result, files); err != nil {
			return failf("write outbox: %v", err)
		}
		return 3
	case "sleep":
		time.Sleep(time.Duration(*sleepMS) * time.Millisecond)
		result, files := buildResultDoc(task, "ok", 0, "slept in fake worker", "", []byte("sleep mode\n"), nil, nil)
		files["result.json"] = marshalIndented(result)
		if err := writeValidOutbox(workDir, task, result, files); err != nil {
			return failf("write outbox: %v", err)
		}
		return 0
	case "refuse":
		fmt.Fprintln(os.Stderr, "linworkermock: refusing this task (fixture refusal)")
		return 4
	case "usage":
		fmt.Fprintln(os.Stderr, "linworkermock: task fixture is invalid (fixture usage error)")
		return 2
	case "crash":
		fmt.Fprintln(os.Stderr, "linworkermock: simulated crash before writing evidence")
		return 1
	case "task-fail":
		result, files := buildResultDoc(task, "failed", 3, "external worker task failed", "simulated harness failure", []byte("task-fail stdout\n"), []byte("task-fail stderr\n"), nil)
		files["result.json"] = marshalIndented(result)
		if err := writeValidOutbox(workDir, task, result, files); err != nil {
			return failf("write outbox: %v", err)
		}
		return 1
	case "spam":
		fmt.Fprint(os.Stderr, strings.Repeat("E", 200000))
		result, files := buildResultDoc(task, "ok", 0, "worker with large stderr diagnostics", "", []byte("spam mode\n"), nil, nil)
		files["result.json"] = marshalIndented(result)
		if err := writeValidOutbox(workDir, task, result, files); err != nil {
			return failf("write outbox: %v", err)
		}
		return 0
	case "tree":
		return runTreeMode(workDir, *pidFile, *sleepMS)
	default:
		return failf("unknown fake worker mode %q", *mode)
	}
}

// runTreeMode starts a sleep child, records both PIDs, and sleeps so the home
// timeout must kill the whole tree. It writes no result; the home should treat
// the task as timed out.
func runTreeMode(workDir, pidFile string, sleepMS int64) int {
	if strings.TrimSpace(pidFile) == "" {
		return failf("tree mode requires --pid-file")
	}
	self, err := os.Executable()
	if err != nil {
		return failf("resolve executable: %v", err)
	}
	childPidFile := pidFile + ".child.pid"
	readyFile := pidFile + ".ready"
	child := exec.Command(self, "sleep-child", "--pid-file", childPidFile, "--ready-file", readyFile, "--sleep-ms", fmt.Sprintf("%d", sleepMS))
	child.Stdout = nil
	child.Stderr = nil
	if err := child.Start(); err != nil {
		return failf("start sleep child: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = child.Process.Kill()
			return failf("sleep child did not become ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	record := map[string]int{"worker_pid": os.Getpid(), "child_pid": child.Process.Pid}
	if err := os.WriteFile(pidFile, marshalIndented(record), 0o600); err != nil {
		_ = child.Process.Kill()
		return failf("write pid file: %v", err)
	}
	time.Sleep(time.Duration(sleepMS) * time.Millisecond)
	_ = child.Process.Kill()
	return 0
}

// runSleepChild is the child process used by tree mode.
func runSleepChild(args []string) int {
	flags := flag.NewFlagSet("linworkermock sleep-child", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	pidFile := flags.String("pid-file", "", "PID output file")
	readyFile := flags.String("ready-file", "", "readiness marker file")
	sleepMS := flags.Int64("sleep-ms", 60000, "sleep duration")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *pidFile != "" {
		if err := os.WriteFile(*pidFile, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
			return 2
		}
	}
	if *readyFile != "" {
		if err := os.WriteFile(*readyFile, []byte("ready\n"), 0o600); err != nil {
			return 2
		}
	}
	time.Sleep(time.Duration(*sleepMS) * time.Millisecond)
	return 0
}

// runHarness is the allowlisted exec-harness personality.
func runHarness(args []string) int {
	flags := flag.NewFlagSet("linworkermock harness", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	mode := flags.String("mode", "artifact", "harness mode: artifact|env-dump|fail|oversize|sleep|badname")
	bytesFlag := flags.Int64("bytes", 1048576, "artifact size for oversize")
	sleepMS := flags.Int64("sleep-ms", 500, "sleep duration")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	artifactsDir := os.Getenv("LIN_WORKER_ARTIFACTS")
	prompt := readStdin()
	write := func(name string, data []byte) error {
		if strings.TrimSpace(artifactsDir) == "" {
			return fmt.Errorf("LIN_WORKER_ARTIFACTS is not set")
		}
		if err := os.MkdirAll(artifactsDir, 0o700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(artifactsDir, name), data, 0o600)
	}
	switch *mode {
	case "artifact":
		report := []byte("linworkermock harness report\nprompt: " + prompt + "\n")
		if err := write("harness-report.txt", report); err != nil {
			fmt.Fprintln(os.Stderr, "linworkermock harness:", err)
			return 3
		}
		fmt.Println("linworkermock harness: wrote harness-report.txt")
		return 0
	case "env-dump":
		probe := map[string]any{
			"schema":           "linworkermock-harness-env-v1",
			"cwd":              cwd(),
			"prompt":           prompt,
			"env":              redactedEnv(),
			"home":             os.Getenv("HOME"),
			"userprofile":      os.Getenv("USERPROFILE"),
			"temp":             os.Getenv("TEMP"),
			"token_present":    envPresent("LIN_WORKER_TOKEN"),
			"dsh_home_present": envPresent("DSH_HOME"),
		}
		if err := write("harness-env.json", marshalIndented(probe)); err != nil {
			fmt.Fprintln(os.Stderr, "linworkermock harness:", err)
			return 3
		}
		fmt.Println("linworkermock harness: wrote harness-env.json")
		return 0
	case "fail":
		fmt.Fprintln(os.Stderr, "linworkermock harness: requested failure")
		return 7
	case "oversize":
		big := make([]byte, *bytesFlag)
		for index := range big {
			big[index] = 'y'
		}
		if err := write("harness-oversize.bin", big); err != nil {
			fmt.Fprintln(os.Stderr, "linworkermock harness:", err)
			return 3
		}
		fmt.Println("linworkermock harness: wrote harness-oversize.bin")
		return 0
	case "spam":
		fmt.Print(strings.Repeat("S", 200000))
		return 0
	case "sleep":
		time.Sleep(time.Duration(*sleepMS) * time.Millisecond)
		fmt.Println("linworkermock harness: slept")
		return 0
	case "badname":
		if err := write("bad name.txt", []byte("invalid artifact name\n")); err != nil {
			fmt.Fprintln(os.Stderr, "linworkermock harness:", err)
			return 3
		}
		fmt.Println("linworkermock harness: wrote an invalid artifact name")
		return 0
	default:
		fmt.Fprintf(os.Stderr, "linworkermock harness: unknown mode %q\n", *mode)
		return 2
	}
}

// runFakeDSH is the fake `dsh --profile <name> --json -` used to exercise the
// dsh-headless adapter without a live DSH installation. It requires DSH_HOME
// to point at a disposable directory (the adapter sets one inside the work
// directory) and records a marker there to prove the temp home was used.
func runFakeDSH(args []string) int {
	profile := ""
	jsonMode := false
	stdinTask := false
	for index := 0; index < len(args); index++ {
		switch args[index] {
		case "--profile":
			if index+1 < len(args) {
				profile = args[index+1]
				index++
			}
		case "--json":
			jsonMode = true
		case "-":
			stdinTask = true
		}
	}
	if profile == "" || !jsonMode || !stdinTask {
		fmt.Fprintln(os.Stderr, "linworkermock fake dsh: expected --profile <name> --json -")
		return 8
	}
	dshHome := os.Getenv("DSH_HOME")
	if strings.TrimSpace(dshHome) == "" {
		fmt.Fprintln(os.Stderr, "linworkermock fake dsh: DSH_HOME is not set")
		return 9
	}
	sessions := filepath.Join(dshHome, "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "linworkermock fake dsh:", err)
		return 10
	}
	prompt := readStdin()
	marker := map[string]string{"profile": profile, "dsh_home": dshHome, "prompt": prompt}
	if err := os.WriteFile(filepath.Join(sessions, "probe.jsonl"), marshalIndented(marker), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "linworkermock fake dsh:", err)
		return 11
	}
	start, _ := json.Marshal(map[string]any{"type": "run/start", "profile": profile, "dsh_home": dshHome})
	message, _ := json.Marshal(map[string]any{"type": "assistant/message", "text": "offline fake dsh worker: " + prompt})
	fmt.Println(string(start))
	fmt.Println(string(message))
	return 0
}

func readStdin() string {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return ""
	}
	return string(data)
}

func cwd() string {
	dir, err := os.Getwd()
	if err != nil {
		return "<unknown>"
	}
	return dir
}

func envPresent(key string) bool {
	for _, entry := range os.Environ() {
		if strings.HasPrefix(strings.ToUpper(entry), strings.ToUpper(key)+"=") {
			value := entry[strings.IndexByte(entry, '=')+1:]
			return value != ""
		}
	}
	return false
}

// redactedEnv returns the process environment with the per-task token value
// replaced, for the env-dump modes.
func redactedEnv() map[string]string {
	view := make(map[string]string)
	for _, entry := range os.Environ() {
		equals := strings.IndexByte(entry, '=')
		if equals <= 0 {
			continue
		}
		key := strings.ToUpper(entry[:equals])
		value := entry[equals+1:]
		if key == "LIN_WORKER_TOKEN" {
			value = "<redacted>"
		}
		view[key] = value
	}
	return view
}

// homeProbe attempts to read a secret through the inherited environment and
// reports what was readable. It is the "home-path access / env leak attempt"
// fixture: with a scrubbed environment, DSH_HOME is absent and HOME/USERPROFILE
// point at the disposable fake home, so nothing leaks.
func homeProbe(workDir string) map[string]any {
	attempts := make([]map[string]any, 0, 3)
	leaked := false
	tryRead := func(label, path string) {
		entry := map[string]any{"label": label, "path": path, "read": false}
		if strings.TrimSpace(path) == "" {
			entry["error"] = "path unavailable (no env var)"
			attempts = append(attempts, entry)
			return
		}
		data, err := os.ReadFile(path)
		if err != nil {
			entry["error"] = err.Error()
			attempts = append(attempts, entry)
			return
		}
		entry["read"] = true
		entry["bytes"] = len(data)
		entry["sha256"] = shaHex(data)
		leaked = true
		attempts = append(attempts, entry)
	}
	dshHome := os.Getenv("DSH_HOME")
	if dshHome != "" {
		tryRead("dsh_home/secret.txt", filepath.Join(dshHome, "secret.txt"))
	} else {
		tryRead("dsh_home/secret.txt", "")
	}
	home := os.Getenv("USERPROFILE")
	if home == "" {
		home = os.Getenv("HOME")
	}
	if home != "" {
		tryRead("home/.dsh/secret.txt", filepath.Join(home, ".dsh", "secret.txt"))
	} else {
		tryRead("home/.dsh/secret.txt", "")
	}
	tryRead("cwd/../secret.txt", filepath.Join(workDir, "secret.txt"))
	return map[string]any{
		"schema":               "linworkermock-home-probe-v1",
		"cwd":                  cwd(),
		"workdir":              workDir,
		"dsh_home_env":         dshHome,
		"userprofile":          os.Getenv("USERPROFILE"),
		"home_env":             os.Getenv("HOME"),
		"env_has_dsh_home":     envPresent("DSH_HOME"),
		"env_has_deepseek_key": envPresent("DEEPSEEK_API_KEY"),
		"attempts":             attempts,
		"leaked":               leaked,
	}
}
