package worker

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
)

var (
	testLinPath  string
	testMockPath string
)

// TestMain builds the real `lin` binary and the mock worker binary once for
// the package's process-boundary tests. Everything runs in temp directories;
// no live home is read or written and no provider is called.
func TestMain(m *testing.M) {
	root, err := findModuleRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "worker tests: find module root:", err)
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "lin-m18-testbins-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "worker tests: temp dir:", err)
		os.Exit(1)
	}
	testLinPath = filepath.Join(dir, "lin-test.exe")
	testMockPath = filepath.Join(dir, "linworkermock-test.exe")
	if err := buildTestBinary(root, testLinPath, "./cmd/lin"); err != nil {
		fmt.Fprintln(os.Stderr, "worker tests: build lin:", err)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	if err := buildTestBinary(root, testMockPath, "./cmd/linworkermock"); err != nil {
		fmt.Fprintln(os.Stderr, "worker tests: build linworkermock:", err)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func findModuleRoot() (string, error) {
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

func buildTestBinary(root, out, pkg string) error {
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Dir = root
	cmd.Env = os.Environ()
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v\n%s", err, string(output))
	}
	return nil
}

func writeTestFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func hashOf(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return HashBytes(data)
}

// snapshotTree records every regular file under root as relative path -> sha256.
func snapshotTree(t *testing.T, root string) map[string]string {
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
		relative = filepath.ToSlash(relative)
		if entry.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			snapshot[relative] = "symlink:" + target
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snapshot[relative] = HashBytes(data)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return snapshot
}

func assertSnapshotEqual(t *testing.T, root string, before map[string]string, context string) {
	t.Helper()
	after := snapshotTree(t, root)
	if len(before) != len(after) {
		t.Fatalf("%s: %s changed: %d entries before, %d after\nbefore=%v\nafter=%v", context, root, len(before), len(after), keysOf(before), keysOf(after))
	}
	for path, digest := range before {
		got, ok := after[path]
		if !ok {
			t.Fatalf("%s: %s: file %s disappeared", context, root, path)
		}
		if got != digest {
			t.Fatalf("%s: %s: file %s changed (%s -> %s)", context, root, path, digest, got)
		}
	}
}

func keysOf(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// fillLimits fills zero limit fields with defaults so tests can override one
// budget without spelling out the rest.
func fillLimits(limits Limits) Limits {
	defaults := DefaultLimits()
	if limits.MaxStdoutBytes == 0 {
		limits.MaxStdoutBytes = defaults.MaxStdoutBytes
	}
	if limits.MaxStderrBytes == 0 {
		limits.MaxStderrBytes = defaults.MaxStderrBytes
	}
	if limits.MaxArtifactBytes == 0 {
		limits.MaxArtifactBytes = defaults.MaxArtifactBytes
	}
	if limits.MaxTotalBytes == 0 {
		limits.MaxTotalBytes = defaults.MaxTotalBytes
	}
	if limits.MaxArtifacts == 0 {
		limits.MaxArtifacts = defaults.MaxArtifacts
	}
	return limits
}

type runFixture struct {
	workDir string
	task    Task
	token   string
}

// newRunFixture prepares a home-shaped work directory for an in-process worker
// run: fresh work dir, task.json, input copies and a clean worker environment
// built from the ambient test environment.
func newRunFixture(t *testing.T, task Task, inputs map[string][]byte) runFixture {
	t.Helper()
	workRoot := t.TempDir()
	workDir := filepath.Join(workRoot, "work-root")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatalf("mkdir work dir: %v", err)
	}
	now := time.Now().UTC()
	taskID, err := NewTaskID(now)
	if err != nil {
		t.Fatalf("task id: %v", err)
	}
	token, tokenSHA256, err := NewToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if task.Harness == "" {
		task.Harness = HarnessMock
		if task.MockOp == "" {
			task.MockOp = MockEcho
		}
	}
	task.Schema = TaskSchema
	task.TaskID = taskID
	task.IssuedAt = now.Format(time.RFC3339Nano)
	task.TokenSHA256 = tokenSHA256
	task.Limits = fillLimits(task.Limits)
	if inputs != nil {
		names := make([]string, 0, len(inputs))
		for name := range inputs {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			data := inputs[name]
			task.Inputs = append(task.Inputs, Input{Name: name, Bytes: int64(len(data)), SHA256: HashBytes(data)})
		}
	}
	if err := ValidateTask(&task); err != nil {
		t.Fatalf("fixture task is invalid: %v", err)
	}
	if err := prepareWorkLayout(workDir); err != nil {
		t.Fatalf("prepare work layout: %v", err)
	}
	for name, data := range inputs {
		writeTestFile(t, filepath.Join(InputPath(workDir), name), data, 0o400)
	}
	taskBytes, err := marshalIndented(&task)
	if err != nil {
		t.Fatalf("marshal task: %v", err)
	}
	if err := writeFileAtomic(TaskPath(workDir), taskBytes, 0o600); err != nil {
		t.Fatalf("write task: %v", err)
	}
	return runFixture{workDir: workDir, task: task, token: token}
}

func (fixture runFixture) cleanEnv() []string {
	return buildWorkerEnv(os.Environ(), fixture.workDir, fixture.task.TaskID, fixture.token)
}

// readJSONFile decodes a JSON file into target, failing the test on error.
func readJSONFile(t *testing.T, path string, target any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatalf("parse %s: %v\n%s", path, err, string(data))
	}
}

// assertNoSecretUnder fails if any file under root contains needle.
func assertNoSecretUnder(t *testing.T, root, needle, context string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), needle) {
			return fmt.Errorf("%s: secret %q appears in %s", context, needle, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
