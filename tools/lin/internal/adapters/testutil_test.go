package adapters

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

var testSoupPath string

// TestMain builds the fake Soup runner once for the M21 package tests. The
// tests use temp dirs and a sentinel DSH_HOME; no live home, GPU, network or
// real model is touched.
func TestMain(m *testing.M) {
	os.Unsetenv("LINHOME_M21_DIR")
	root, err := findModuleRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "m21 tests: find module root:", err)
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "lin-m21-adapters-testbins-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "m21 tests: temp dir:", err)
		os.Exit(1)
	}
	name := "linm21mock-test"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	testSoupPath = filepath.Join(dir, name)
	command := exec.Command("go", "build", "-o", testSoupPath, "./cmd/linm21mock")
	command.Dir = root
	if output, buildErr := command.CombinedOutput(); buildErr != nil {
		fmt.Fprintf(os.Stderr, "m21 tests: build linm21mock: %v\n%s", buildErr, string(output))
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

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "tools", "m21", "profiles.json")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("tools/m21/profiles.json not found above %s", dir)
		}
		dir = parent
	}
}

func repoRootT(t *testing.T) string {
	t.Helper()
	root, err := findRepoRoot()
	if err != nil {
		t.Fatalf("find repo root: %v", err)
	}
	return root
}

func m21DirT(t *testing.T) string {
	t.Helper()
	return filepath.Join(repoRootT(t), "tools", "m21")
}

func writeFileT(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeJSONT(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func readJSONT(t *testing.T, path string, value any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(data, value); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
}

func fileSHA(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// snapshotTree records relative path -> sha256 for a sentinel directory.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	result := make(map[string]string)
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
		sum := sha256.Sum256(data)
		result[filepath.ToSlash(relative)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return result
}

func assertUnchanged(t *testing.T, root string, before map[string]string, context string) {
	t.Helper()
	after := snapshotTree(t, root)
	if len(before) != len(after) {
		t.Fatalf("%s: %s changed: %d entries before, %d after", context, root, len(before), len(after))
	}
	for path, digest := range before {
		if after[path] != digest {
			t.Fatalf("%s: %s file %s changed", context, root, path)
		}
	}
}

// fakeHomeT creates a sentinel fake home and points DSH_HOME at it. It never
// creates or reads a real home.
func fakeHomeT(t *testing.T) (root, fakeHome string) {
	t.Helper()
	root = t.TempDir()
	fakeHome = filepath.Join(root, "live-home")
	writeFileT(t, filepath.Join(fakeHome, "AGENTS.md"), "# M21 sentinel anchors\n")
	writeFileT(t, filepath.Join(fakeHome, "secret.txt"), "M21-HOME-SENTINEL-7f3a\n")
	writeFileT(t, filepath.Join(fakeHome, "memory.sqlite3"), "SQLITE-MEMORY-SENTINEL")
	writeFileT(t, filepath.Join(fakeHome, ".credentials.yaml"), "DEEPSEEK_API_KEY: home-secret\n")
	writeFileT(t, filepath.Join(fakeHome, "sessions", "s1", "session.v4.jsonl.zstd"), "ZSTD-SESSION-SENTINEL")
	t.Setenv("DSH_HOME", fakeHome)
	return root, fakeHome
}

func oracleResponsesT(t *testing.T) []string {
	t.Helper()
	path := filepath.Join(m21DirT(t), "drill", "oracle-responses.json")
	var responses []string
	readJSONT(t, path, &responses)
	return responses
}

func writeResponsesT(t *testing.T, responses []string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "responses.json")
	writeJSONT(t, path, responses)
	return path
}

func setOracleEnv(t *testing.T) {
	t.Helper()
	t.Setenv("M21_FAKE_INFER_RESPONSES", writeResponsesT(t, oracleResponsesT(t)))
}

func demoDatasetT(t *testing.T) (string, *DatasetManifest) {
	t.Helper()
	opts := defaultDatasetOptions()
	opts.Sources = []string{
		filepath.Join(m21DirT(t), "fixtures", "demo", "episodes.jsonl"),
		filepath.Join(m21DirT(t), "fixtures", "demo", "notes.md"),
	}
	opts.OutDir = filepath.Join(t.TempDir(), "dataset")
	opts.ValRatio = 0.25
	manifest, err := BuildDataset(opts)
	if err != nil {
		t.Fatalf("build demo dataset: %v", err)
	}
	return opts.OutDir, manifest
}

func trainRunT(t *testing.T, name string) *TrainResult {
	t.Helper()
	datasetDir, _ := demoDatasetT(t)
	outDir := filepath.Join(t.TempDir(), name)
	result, err := Train(TrainOptions{
		M21Dir:      m21DirT(t),
		ProfileName: "qwen25-0.5b-qlora-tiny-smoke",
		DatasetDir:  datasetDir,
		OutDir:      outDir,
		RunID:       "run_test_" + name,
		Worker:      "local",
		Execute:     true,
		Confirm:     true,
		Operator:    "dima",
		SoupBin:     testSoupPath,
	})
	if err != nil {
		t.Fatalf("train %s: %v", name, err)
	}
	if result.Manifest == nil || result.Manifest.Status != "ok" {
		t.Fatalf("train %s: manifest status = %+v", name, result.Manifest)
	}
	return result
}

func evalPassT(t *testing.T, run *TrainResult, name string) *EvalResult {
	t.Helper()
	setOracleEnv(t)
	result, err := Evaluate(EvalOptions{
		M21Dir:  m21DirT(t),
		RunDir:  run.RunDir,
		OutDir:  filepath.Join(t.TempDir(), name),
		SoupBin: testSoupPath,
	})
	if err != nil {
		t.Fatalf("eval pass %s: %v", name, err)
	}
	if !result.Passed {
		t.Fatalf("eval pass %s: verdict = %s reasons=%v", name, result.Verdict.Verdict, result.Verdict.Reasons)
	}
	return result
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func joinNonEmpty(values []string, separator string) string {
	filtered := make([]string, 0, len(values))
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			filtered = append(filtered, value)
		}
	}
	return strings.Join(filtered, separator)
}
