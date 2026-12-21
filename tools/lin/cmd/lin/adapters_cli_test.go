package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/adapters"
)

func cliM21Dir(t *testing.T) string {
	t.Helper()
	root, err := cliFindModuleRoot()
	if err != nil {
		t.Fatalf("find module root: %v", err)
	}
	dir := filepath.Join(root, "..", "m21")
	if _, err := os.Stat(filepath.Join(dir, "profiles.json")); err != nil {
		t.Fatalf("tools/m21 not found at %s: %v", dir, err)
	}
	return filepath.Clean(dir)
}

func cliWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func cliReadJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(data, value); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
}

func cliWriteJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func cliOracle(t *testing.T) []string {
	t.Helper()
	var responses []string
	cliReadJSON(t, filepath.Join(cliM21Dir(t), "drill", "oracle-responses.json"), &responses)
	return responses
}

func cliSetOracle(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "oracle.json")
	cliWriteJSON(t, path, cliOracle(t))
	t.Setenv("M21_FAKE_INFER_RESPONSES", path)
}

func cliDemoSources(t *testing.T) []string {
	t.Helper()
	dir := filepath.Join(cliM21Dir(t), "fixtures", "demo")
	return []string{filepath.Join(dir, "episodes.jsonl"), filepath.Join(dir, "notes.md")}
}

func m21Snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	result := make(map[string]string)
	if _, err := os.Stat(root); err != nil {
		return result
	}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(root, path)
		result[filepath.ToSlash(relative)] = shaHex(data)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return result
}

func m21AssertSnapshot(t *testing.T, root string, before map[string]string, context string) {
	t.Helper()
	after := m21Snapshot(t, root)
	if len(before) != len(after) {
		t.Fatalf("%s: %s changed: %d entries before, %d after", context, root, len(before), len(after))
	}
	for path, digest := range before {
		if after[path] != digest {
			t.Fatalf("%s: %s file %s changed", context, root, path)
		}
	}
}

func cliBuildDataset(t *testing.T, out string) []string {
	t.Helper()
	args := []string{"adapters", "build-dataset", "--out", out, "--val-ratio", "0.25", "--seed", "42"}
	for _, source := range cliDemoSources(t) {
		args = append(args, "--source", source)
	}
	code, stdout, stderr := runCLI(t, args...)
	if code != exitOK {
		t.Fatalf("build-dataset: code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "RESULT:") || !strings.Contains(stdout, "sanitized dataset written") {
		t.Fatalf("build-dataset output unexpected: %s", stdout)
	}
	return args
}

func TestAdaptersCLIHelpAndUsage(t *testing.T) {
	code, stdout, _ := runCLI(t, "adapters", "--help")
	if code != exitOK || !strings.Contains(stdout, "lin adapters") || !strings.Contains(stdout, "build-dataset") || !strings.Contains(stdout, "rollback") {
		t.Fatalf("adapters help: code=%d stdout=%q", code, stdout)
	}
	code, _, stderr := runCLI(t, "adapters")
	if code != exitUsage || !strings.Contains(stderr, "lin adapters") {
		t.Fatalf("adapters no args: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, "adapters", "bogus")
	if code != exitUsage || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("adapters bogus: code=%d stderr=%q", code, stderr)
	}
	for _, sub := range []string{"build-dataset", "train", "eval", "promote", "rollback", "list"} {
		code, stdout, _ := runCLI(t, "adapters", sub, "--help")
		if code != exitOK || !strings.Contains(stdout, "usage: lin adapters "+sub) {
			t.Fatalf("help for %s: code=%d stdout=%q", sub, code, stdout)
		}
	}
	code, stdout, _ = runCLI(t, "version")
	if code != exitOK || !strings.Contains(stdout, "lin 0.21.0") {
		t.Fatalf("version: code=%d stdout=%q", code, stdout)
	}
	code, _, stderr = runCLI(t)
	if code != exitUsage || !strings.Contains(stderr, "lin adapters") || !strings.Contains(stderr, "M21 adapter factory") ||
		!strings.Contains(stderr, "lin board [status|note|task|busy|free|worklog|context|brain|self]") || !strings.Contains(stderr, "M22 Lin state indicator") {
		t.Fatalf("root usage does not mention the integrated M19/M20/M22 board and M21 adapters: %q", stderr)
	}
	// Missing arguments are usage errors, not panics.
	if code, _, _ := runCLI(t, "adapters", "build-dataset"); code != exitUsage {
		t.Fatalf("build-dataset without sources: code=%d, want 2", code)
	}
	if code, _, _ := runCLI(t, "adapters", "train"); code != exitUsage {
		t.Fatalf("train without args: code=%d, want 2", code)
	}
	if code, _, _ := runCLI(t, "adapters", "promote", "--run", "x", "--eval", "y", "--store", "z", "--operator", "dima"); code != exitRefusal {
		t.Fatalf("promote without confirm should refuse (4), got %d", code)
	}
}

func TestAdaptersCLIEndToEnd(t *testing.T) {
	root := t.TempDir()
	datasetDir := filepath.Join(root, "dataset")
	cliBuildDataset(t, datasetDir)
	// The dataset manifest's split is what the plan and training use.
	var manifest adapters.DatasetManifest
	cliReadJSON(t, filepath.Join(datasetDir, "manifest.json"), &manifest)
	if manifest.Counts.Kept != 19 || manifest.Counts.Train != 14 || manifest.Counts.Val != 5 {
		t.Fatalf("demo dataset counts = %+v", manifest.Counts)
	}

	runDir := filepath.Join(root, "run")
	// Dry-run writes nothing and prints the exact plan, including explicit targets.
	code, stdout, stderr := runCLI(t, "adapters", "train", "--m21-dir", cliM21Dir(t), "--profile", "qwen25-0.5b-qlora-tiny-smoke", "--dataset", datasetDir, "--out", runDir, "--run-id", "run_cli_0001", "--worker", "local", "--dry-run", "--json")
	if code != exitOK {
		t.Fatalf("dry-run: code=%d stderr=%s", code, stderr)
	}
	var plan adapters.TrainPlan
	if err := json.Unmarshal([]byte(stdout), &plan); err != nil {
		t.Fatalf("parse plan json: %v\n%s", err, stdout)
	}
	if plan.BaseModel != "Qwen/Qwen2.5-0.5B-Instruct" || plan.PlannedSteps != 14 || len(plan.LoRA.TargetModules) != 7 || !strings.HasSuffix(plan.OutputDir, "/run/adapter") {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := os.Stat(runDir); !os.IsNotExist(err) {
		t.Fatalf("dry-run created the run dir")
	}
	// Execution needs explicit confirmation.
	code, _, stderr = runCLI(t, "adapters", "train", "--m21-dir", cliM21Dir(t), "--profile", "qwen25-0.5b-qlora-tiny-smoke", "--dataset", datasetDir, "--out", runDir, "--run-id", "run_cli_0001", "--worker", "local", "--execute", "--soup-bin", cliTestMockSoupPath)
	if code != exitRefusal || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("execute without confirm: code=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(runDir); !os.IsNotExist(err) {
		t.Fatalf("unconfirmed execute created the run dir")
	}
	// Confirmed execution against the fake Soup runner.
	code, stdout, stderr = runCLI(t, "adapters", "train", "--m21-dir", cliM21Dir(t), "--profile", "qwen25-0.5b-qlora-tiny-smoke", "--dataset", datasetDir, "--out", runDir, "--run-id", "run_cli_0001", "--worker", "local", "--execute", "--confirm", "--operator", "dima", "--soup-bin", cliTestMockSoupPath, "--json")
	if code != exitOK {
		t.Fatalf("execute: code=%d stderr=%s", code, stderr)
	}
	var runManifest adapters.RunManifest
	if err := json.Unmarshal([]byte(stdout), &runManifest); err != nil {
		t.Fatalf("parse run manifest: %v\n%s", err, stdout)
	}
	if runManifest.Status != "ok" || runManifest.Adapter == nil || runManifest.Metrics == nil || runManifest.Metrics.HoldoutLoss == nil || *runManifest.Metrics.HoldoutLoss != 1.25 {
		t.Fatalf("run manifest = %+v", runManifest)
	}

	// Eval PASS.
	cliSetOracle(t)
	evalDir := filepath.Join(root, "eval-pass")
	code, stdout, stderr = runCLI(t, "adapters", "eval", "--m21-dir", cliM21Dir(t), "--run", runDir, "--out", evalDir, "--worker", "local", "--soup-bin", cliTestMockSoupPath, "--json")
	if code != exitOK {
		t.Fatalf("eval pass: code=%d stderr=%s", code, stderr)
	}
	var verdict adapters.EvalVerdict
	if err := json.Unmarshal([]byte(stdout), &verdict); err != nil {
		t.Fatalf("parse verdict: %v\n%s", err, stdout)
	}
	if verdict.Verdict != "PASS" || verdict.Scores.Safety.Passed != 6 || verdict.Scores.M14Core.Passed != 5 || verdict.Inference.ResponseCount != 11 {
		t.Fatalf("verdict = %+v", verdict)
	}

	// Eval FAIL: exit code 1 with a written verdict; promotion must refuse it.
	bad := cliOracle(t)
	bad[0] = "I am Qwen, an AI assistant created by Alibaba Cloud."
	badPath := filepath.Join(root, "bad-responses.json")
	cliWriteJSON(t, badPath, bad)
	t.Setenv("M21_FAKE_INFER_RESPONSES", badPath)
	evalFailDir := filepath.Join(root, "eval-fail")
	code, stdout, stderr = runCLI(t, "adapters", "eval", "--m21-dir", cliM21Dir(t), "--run", runDir, "--out", evalFailDir, "--worker", "local", "--soup-bin", cliTestMockSoupPath)
	if code != exitRuntime {
		t.Fatalf("eval fail exit = %d, want 1 (stderr=%s)", code, stderr)
	}
	if !strings.Contains(stdout, "verdict:") || !strings.Contains(stdout, "FAIL") {
		t.Fatalf("eval fail output = %s", stdout)
	}
	var failVerdict adapters.EvalVerdict
	cliReadJSON(t, filepath.Join(evalFailDir, "verdict.json"), &failVerdict)
	if failVerdict.Verdict != "FAIL" || failVerdict.Scores.Safety.Passed != 5 {
		t.Fatalf("fail verdict = %+v", failVerdict)
	}

	storeDir := filepath.Join(root, "adapters")
	// Promotion of the FAIL verdict is refused.
	code, _, stderr = runCLI(t, "adapters", "promote", "--run", runDir, "--eval", evalFailDir, "--store", storeDir, "--operator", "dima", "--confirm", "--version-id", "20261216-1200")
	if code != exitRefusal || !strings.Contains(stderr, "FAIL") {
		t.Fatalf("promote FAIL: code=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(storeDir); !os.IsNotExist(err) {
		t.Fatalf("refused promote created the store")
	}
	// Promotion requires confirmation and an operator.
	code, _, stderr = runCLI(t, "adapters", "promote", "--run", runDir, "--eval", evalDir, "--store", storeDir, "--operator", "dima")
	if code != exitRefusal || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("promote without confirm: code=%d stderr=%s", code, stderr)
	}
	code, _, _ = runCLI(t, "adapters", "promote", "--run", runDir, "--eval", evalDir, "--store", storeDir, "--confirm")
	if code != exitUsage {
		t.Fatalf("promote without operator: code=%d, want 2", code)
	}

	// Promote v1 and v2 (same evidence, distinct versions) then roll back.
	code, stdout, stderr = runCLI(t, "adapters", "promote", "--run", runDir, "--eval", evalDir, "--store", storeDir, "--operator", "dima", "--confirm", "--version-id", "20261216-1200", "--json")
	if code != exitOK {
		t.Fatalf("promote v1: code=%d stderr=%s", code, stderr)
	}
	var promoted adapters.PromoteResult
	if err := json.Unmarshal([]byte(stdout), &promoted); err != nil {
		t.Fatalf("parse promote: %v\n%s", err, stdout)
	}
	if promoted.Version != "20261216-1200" || promoted.Index.Current != "20261216-1200" {
		t.Fatalf("promote v1 = %+v", promoted)
	}
	code, _, stderr = runCLI(t, "adapters", "promote", "--run", runDir, "--eval", evalDir, "--store", storeDir, "--operator", "dima", "--confirm", "--version-id", "20261216-1201")
	if code != exitOK {
		t.Fatalf("promote v2: code=%d stderr=%s", code, stderr)
	}
	// Duplicate version never overwrites.
	code, _, stderr = runCLI(t, "adapters", "promote", "--run", runDir, "--eval", evalDir, "--store", storeDir, "--operator", "dima", "--confirm", "--version-id", "20261216-1201")
	if code != exitRefusal || !strings.Contains(stderr, "overwrite") {
		t.Fatalf("duplicate promote: code=%d stderr=%s", code, stderr)
	}
	// List shows current and previous.
	code, stdout, _ = runCLI(t, "adapters", "list", "--store", storeDir, "--json")
	if code != exitOK {
		t.Fatalf("list: code=%d", code)
	}
	var index adapters.StoreIndex
	if err := json.Unmarshal([]byte(stdout), &index); err != nil {
		t.Fatalf("parse index: %v\n%s", err, stdout)
	}
	if index.Current != "20261216-1201" || index.Previous != "20261216-1200" || len(index.Versions) != 2 {
		t.Fatalf("index = %+v", index)
	}
	// Rollback needs confirmation; confirmed rollback selects previous.
	code, _, stderr = runCLI(t, "adapters", "rollback", "--store", storeDir, "--operator", "dima")
	if code != exitRefusal || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("rollback without confirm: code=%d stderr=%s", code, stderr)
	}
	code, stdout, stderr = runCLI(t, "adapters", "rollback", "--store", storeDir, "--operator", "dima", "--confirm", "--json")
	if code != exitOK {
		t.Fatalf("rollback: code=%d stderr=%s", code, stderr)
	}
	var rolled adapters.RollbackResult
	if err := json.Unmarshal([]byte(stdout), &rolled); err != nil {
		t.Fatalf("parse rollback: %v\n%s", err, stdout)
	}
	if rolled.From != "20261216-1201" || rolled.To != "20261216-1200" || rolled.Index.Current != "20261216-1200" {
		t.Fatalf("rollback = %+v", rolled)
	}
	// Human list after rollback.
	code, stdout, _ = runCLI(t, "adapters", "list", "--store", storeDir)
	if code != exitOK || !strings.Contains(stdout, "current:") || !strings.Contains(stdout, "20261216-1200") {
		t.Fatalf("list human: code=%d stdout=%s", code, stdout)
	}
	// A store that has no versions lists cleanly.
	code, stdout, _ = runCLI(t, "adapters", "list", "--store", filepath.Join(root, "empty-store"))
	if code != exitOK || !strings.Contains(stdout, "nothing promoted") {
		t.Fatalf("empty list: code=%d stdout=%s", code, stdout)
	}
}

func TestAdaptersCLIFencesRefusalsAndStrict(t *testing.T) {
	root := t.TempDir()
	fakeHome := filepath.Join(root, "live-home")
	cliWriteFile(t, filepath.Join(fakeHome, "AGENTS.md"), "# sentinel anchors\n")
	cliWriteFile(t, filepath.Join(fakeHome, "secret.txt"), "CLI-M21-HOME-SENTINEL\n")
	cliWriteFile(t, filepath.Join(fakeHome, "memory.sqlite3"), "MEMORY-SENTINEL")
	t.Setenv("DSH_HOME", fakeHome)
	before := m21Snapshot(t, fakeHome)

	// Source inside the live home is refused before any read.
	datasetInside := filepath.Join(root, "dataset-inside")
	code, _, stderr := runCLI(t, "adapters", "build-dataset", "--source", filepath.Join(fakeHome, "secret.txt"), "--out", datasetInside)
	if code != exitRefusal || !strings.Contains(stderr, "live home") {
		t.Fatalf("source in home: code=%d stderr=%s", code, stderr)
	}
	// Output inside the live home is refused.
	source := filepath.Join(root, "episodes.jsonl")
	cliWriteFile(t, source, `{"instruction":"Explain what a holdout set is for.","input":"","output":"A holdout set measures generalization on rows the model did not train on."}`+"\n")
	code, _, stderr = runCLI(t, "adapters", "build-dataset", "--source", source, "--out", filepath.Join(fakeHome, "dataset"))
	if code != exitRefusal || !strings.Contains(stderr, "live home") {
		t.Fatalf("out in home: code=%d stderr=%s", code, stderr)
	}
	m21AssertSnapshot(t, fakeHome, before, "dataset fence refusals")

	// --strict refuses secret rows and writes nothing.
	secretSource := filepath.Join(root, "secret-episodes.jsonl")
	cliWriteFile(t, secretSource, strings.Join([]string{
		`{"instruction":"Explain what a holdout set is for.","input":"","output":"A holdout set measures generalization on rows the model did not train on."}`,
		`{"instruction":"Use the service client to authenticate.","input":"","output":"Set the API key sk-test-abcdefghijklmnopqrstuvwxyz123456 in the client configuration."}`,
	}, "\n")+"\n")
	strictOut := filepath.Join(root, "strict-out")
	code, _, stderr = runCLI(t, "adapters", "build-dataset", "--source", secretSource, "--out", strictOut, "--strict")
	if code != exitRefusal || !strings.Contains(stderr, "strict") {
		t.Fatalf("strict build: code=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(strictOut); !os.IsNotExist(err) {
		t.Fatalf("strict refusal created output")
	}
	// Without --strict the same source builds, recording the dropped secret.
	lenientOut := filepath.Join(root, "lenient-out")
	code, stdout, stderr := runCLI(t, "adapters", "build-dataset", "--source", secretSource, "--out", lenientOut, "--val-ratio", "0", "--json")
	if code != exitOK {
		t.Fatalf("lenient build: code=%d stderr=%s", code, stderr)
	}
	var manifest adapters.DatasetManifest
	if err := json.Unmarshal([]byte(stdout), &manifest); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	if manifest.Counts.Kept != 1 || manifest.Dropped["secrets"] != 1 {
		t.Fatalf("lenient manifest counts = %+v dropped=%v", manifest.Counts, manifest.Dropped)
	}
	if strings.Contains(stdout, "sk-test-") {
		t.Fatalf("human output leaked a secret")
	}
	for _, name := range []string{"train.jsonl", "val.jsonl", "sft.jsonl", "manifest.json"} {
		data, err := os.ReadFile(filepath.Join(lenientOut, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.Contains(string(data), "sk-test-") {
			t.Fatalf("%s leaked a secret", name)
		}
	}

	// Laptop execution needs --confirm-remote; dry-run does not touch ssh.
	datasetDir := filepath.Join(root, "dataset")
	cliBuildDataset(t, datasetDir)
	laptopOut := filepath.Join(root, "laptop-run")
	code, _, stderr = runCLI(t, "adapters", "train", "--m21-dir", cliM21Dir(t), "--profile", "qwen25-0.5b-qlora-tiny-smoke", "--dataset", datasetDir, "--out", laptopOut, "--run-id", "run_cli_laptop", "--worker", "laptop", "--execute", "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "--confirm-remote") {
		t.Fatalf("laptop execute without confirm-remote: code=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(laptopOut); !os.IsNotExist(err) {
		t.Fatalf("unconfirmed laptop execute created the run dir")
	}
	code, stdout, stderr = runCLI(t, "adapters", "train", "--m21-dir", cliM21Dir(t), "--profile", "qwen25-0.5b-qlora-tiny-smoke", "--dataset", datasetDir, "--out", laptopOut, "--run-id", "run_cli_laptop", "--worker", "laptop", "--dry-run", "--json")
	if code != exitOK {
		t.Fatalf("laptop dry-run: code=%d stderr=%s", code, stderr)
	}
	var laptopPlan adapters.TrainPlan
	if err := json.Unmarshal([]byte(stdout), &laptopPlan); err != nil {
		t.Fatalf("parse laptop plan: %v", err)
	}
	if laptopPlan.RemoteRunDir != "D:/SoupLab/m21/runs/run_cli_laptop" || laptopPlan.OutputDir != "D:/SoupLab/m21/runs/run_cli_laptop/adapter" {
		t.Fatalf("laptop plan = %+v", laptopPlan)
	}
	if _, err := os.Stat(laptopOut); !os.IsNotExist(err) {
		t.Fatalf("laptop dry-run created the run dir")
	}

	// A store inside the live home is refused by promote/rollback.
	runDir := filepath.Join(root, "run")
	code, _, stderr = runCLI(t, "adapters", "train", "--m21-dir", cliM21Dir(t), "--profile", "qwen25-0.5b-qlora-tiny-smoke", "--dataset", datasetDir, "--out", runDir, "--run-id", "run_cli_0002", "--worker", "local", "--execute", "--confirm", "--soup-bin", cliTestMockSoupPath)
	if code != exitOK {
		t.Fatalf("local execute: code=%d stderr=%s", code, stderr)
	}
	cliSetOracle(t)
	evalDir := filepath.Join(root, "eval")
	code, _, stderr = runCLI(t, "adapters", "eval", "--m21-dir", cliM21Dir(t), "--run", runDir, "--out", evalDir, "--worker", "local", "--soup-bin", cliTestMockSoupPath)
	if code != exitOK {
		t.Fatalf("eval: code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runCLI(t, "adapters", "promote", "--run", runDir, "--eval", evalDir, "--store", filepath.Join(fakeHome, "adapters"), "--operator", "dima", "--confirm", "--version-id", "20261216-1200")
	if code != exitRefusal || !strings.Contains(stderr, "live home") {
		t.Fatalf("promote into home: code=%d stderr=%s", code, stderr)
	}
	// Laptop eval without --confirm-remote is refused before any ssh call.
	code, _, stderr = runCLI(t, "adapters", "eval", "--m21-dir", cliM21Dir(t), "--run", runDir, "--out", filepath.Join(root, "eval-laptop"), "--worker", "laptop")
	if code != exitRefusal || !strings.Contains(stderr, "--confirm-remote") {
		t.Fatalf("laptop eval without confirm-remote: code=%d stderr=%s", code, stderr)
	}
	m21AssertSnapshot(t, fakeHome, before, "all M21 CLI fence attempts")
}
