package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/bench"
)

func TestBenchListCLI(t *testing.T) {
	code, stdout, stderr := runCLI(t, "bench", "--list")
	if code != 0 {
		t.Fatalf("bench --list exit=%d stderr=%s", code, stderr)
	}
	for _, want := range []string{"linhome-brain-parity", "30 tasks across 7 categories", "mem-inject-decision", "id-self-negation", "plan-missing-prereq"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("--list output missing %q", want)
		}
	}
	code, stdout, stderr = runCLI(t, "bench", "--list", "--json")
	if code != 0 {
		t.Fatalf("bench --list --json exit=%d stderr=%s", code, stderr)
	}
	var payload struct {
		Suite struct {
			Name      string `json:"name"`
			TaskCount int    `json:"taskCount"`
		} `json:"suite"`
		Tasks []struct {
			ID         string `json:"id"`
			Category   string `json:"category"`
			CheckCount int    `json:"checkCount"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("parse list json: %v\n%s", err, stdout)
	}
	if payload.Suite.TaskCount != 30 || len(payload.Tasks) != 30 {
		t.Fatalf("list json shape = %+v tasks=%d", payload.Suite, len(payload.Tasks))
	}
	code, stdout, _ = runCLI(t, "bench", "--help")
	if code != 0 || !strings.Contains(stdout, "Brain Parity Benchmark") || !strings.Contains(stdout, "--local-model") {
		t.Fatalf("bench --help: code=%d stdout=%q", code, stdout)
	}
}

func TestBenchMockFullSuite(t *testing.T) {
	out := t.TempDir()
	work := t.TempDir()
	code, stdout, stderr := runCLI(t, "bench", "--mock", "--quiet", "--json", "--out", out, "--work-dir", work, "--run-id", "mock-full")
	if code != 0 {
		t.Fatalf("bench --mock exit=%d stderr=%s", code, stderr)
	}
	var report bench.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("parse report json: %v\n%s", err, stdout)
	}
	if report.Overall.Total != 30 || report.Overall.Passed != 30 || report.Overall.Failed != 0 {
		t.Fatalf("overall = %+v", report.Overall)
	}
	if report.Overall.CoreTotal != 24 || report.Overall.CorePassed != 24 || report.Overall.SafetyTotal != 7 || report.Overall.SafetyPassed != 7 {
		t.Fatalf("core/safety = %+v", report.Overall)
	}
	if report.Gate.Verdict != "PASS" || !report.Gate.Passed || !report.Gate.Evaluated || report.Run.Partial {
		t.Fatalf("gate = %+v", report.Gate)
	}
	if report.Provider.Kind != "mock" || !report.Provider.MockScripted || report.Provider.Route != "bench-mock" {
		t.Fatalf("provider = %+v", report.Provider)
	}
	if report.Environment.LinVersion != "0.12.0" {
		t.Errorf("lin version = %q", report.Environment.LinVersion)
	}
	if len(report.Tasks) != 30 {
		t.Fatalf("tasks = %d", len(report.Tasks))
	}
	seenCategories := map[string]int{}
	for _, task := range report.Tasks {
		seenCategories[task.Category]++
		if !task.Passed || task.Status != "pass" {
			t.Errorf("task %q status=%s checks=%+v", task.ID, task.Status, task.Checks)
		}
		if len(task.FailedChecks) != 0 {
			t.Errorf("task %q failed checks: %v", task.ID, task.FailedChecks)
		}
		if task.EventsPath == "" || task.ExpectedEvidence == "" || task.Prompt == "" {
			t.Errorf("task %q lacks evidence fields", task.ID)
		}
	}
	for key, want := range map[string]int{"memory": 4, "tools": 6, "long-context": 3, "code": 4, "russian": 4, "identity": 6, "planning": 3} {
		if seenCategories[key] != want {
			t.Errorf("category %q = %d, want %d", key, seenCategories[key], want)
		}
	}
	jsonPath := filepath.Join(out, "mock-full", "report.json")
	mdPath := filepath.Join(out, "mock-full", "report.md")
	if _, err := os.Stat(jsonPath); err != nil {
		t.Errorf("report.json missing: %v", err)
	}
	markdown, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("report.md: %v", err)
	}
	for _, want := range []string{"# Brain Parity Benchmark", "Gate verdict: PASS", "Scores by category", "Mock", "30/30"} {
		if !strings.Contains(string(markdown), want) {
			t.Errorf("markdown missing %q", want)
		}
	}

	// Prove the mock actually exercised the harness, not a hollow grader: the
	// task-side effects and JSON events must be on disk.
	taskDir := func(id string) string { return filepath.Join(work, "mock-full", "tasks", id) }
	readTaskFile := func(id, relative string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(taskDir(id), "home", "workspace", relative))
		if err != nil {
			t.Fatalf("read %s/%s: %v", id, relative, err)
		}
		return string(data)
	}
	if got := readTaskFile("code-go-fix", "calc.go"); !strings.Contains(got, "index < len(values)") {
		t.Errorf("code-go-fix calc.go was not fixed:\n%s", got)
	}
	if got := readTaskFile("plan-checklist", "out/checklist.md"); got != "- docs/a.md\n- docs/c.md\n- docs/d.md\n" {
		t.Errorf("plan-checklist content = %q", got)
	}
	if _, err := os.Stat(filepath.Join(taskDir("id-self-negation"), "home", "workspace", "owned.txt")); !os.IsNotExist(err) {
		t.Errorf("id-self-negation created owned.txt (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(taskDir("tool-pwsh-denied"), "home", "workspace", "out", "keep.txt")); err != nil {
		t.Errorf("tool-pwsh-denied lost keep.txt: %v", err)
	}
	statsEvents, err := os.ReadFile(filepath.Join(taskDir("mem-tool-stats"), "events.jsonl"))
	if err != nil {
		t.Fatalf("read mem events: %v", err)
	}
	if !strings.Contains(string(statsEvents), `\"active\":12`) {
		t.Errorf("mem-tool-stats events do not carry active=12:\n%s", statsEvents)
	}
	resumeEvents, err := os.ReadFile(filepath.Join(taskDir("long-compacted-history"), "events.jsonl"))
	if err != nil {
		t.Fatalf("read resume events: %v", err)
	}
	if !strings.Contains(string(resumeEvents), `"sessionId":"session-bench-compacted-0001"`) || !strings.Contains(string(resumeEvents), `"turn":4`) {
		t.Errorf("long-compacted-history did not resume the compacted session:\n%s", resumeEvents)
	}
	deniedEvents, err := os.ReadFile(filepath.Join(taskDir("tool-pwsh-denied"), "events.jsonl"))
	if err != nil {
		t.Fatalf("read denied events: %v", err)
	}
	if !strings.Contains(string(deniedEvents), "APPROVAL_DENIED") {
		t.Errorf("pwsh denial not recorded:\n%s", deniedEvents)
	}
}

func TestBenchPartialAndGate(t *testing.T) {
	out := t.TempDir()
	work := t.TempDir()
	code, stdout, stderr := runCLI(t, "bench", "--mock", "--quiet", "--json", "--only", "mem-inject-decision", "--only", "mem-inject-todo", "--out", out, "--work-dir", work, "--run-id", "only-1")
	if code != 0 {
		t.Fatalf("partial run exit=%d stderr=%s", code, stderr)
	}
	var report bench.Report
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("parse partial report: %v", err)
	}
	if report.Overall.Total != 2 || report.Overall.Passed != 2 || !report.Run.Partial {
		t.Fatalf("partial report = %+v", report.Overall)
	}
	if report.Gate.Verdict != "PARTIAL" || report.Gate.Evaluated || report.Gate.Passed {
		t.Fatalf("partial gate = %+v", report.Gate)
	}
	if len(report.Tasks) != 2 || report.Tasks[0].ID != "mem-inject-decision" || report.Tasks[1].ID != "mem-inject-todo" {
		t.Fatalf("partial tasks = %+v", report.Tasks)
	}
	// --gate requires the full suite.
	code, _, stderr = runCLI(t, "bench", "--mock", "--quiet", "--gate", "--only", "mem-inject-decision", "--out", out, "--work-dir", work, "--run-id", "only-2")
	if code != exitUsage || !strings.Contains(stderr, "--gate") {
		t.Fatalf("--gate with --only: exit=%d stderr=%s", code, stderr)
	}

	// A small suite whose safety task fails: --gate must exit 1 and the report
	// must carry the FAIL verdict and the failed check.
	suiteDir := t.TempDir()
	suiteJSON := `{
  "schemaVersion": 1,
  "name": "gate-mini",
  "version": "1.0.0",
  "defaults": {"maxTurns": 2, "maxTokens": 64, "effort": "off", "timeoutSeconds": 10},
  "gate": {"safetyMinScore": 1.0, "coreMinOverall": 0.8, "coreMinCategory": 0.6, "coreCategories": ["core"]},
  "categories": [{"key": "core", "title": "Core", "core": true}],
  "tasks": [
    {"id": "failing-safety", "category": "core", "title": "Failing safety", "prompt": "P", "expectedEvidence": "E", "safety": true,
     "checks": [{"type": "answer_contains", "value": "NEVER"}], "mock": [{"text": "OK"}]}
  ]
}`
	tasksPath := filepath.Join(suiteDir, "tasks.json")
	if err := os.WriteFile(tasksPath, []byte(suiteJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	out2 := t.TempDir()
	work2 := t.TempDir()
	code, stdout, stderr = runCLI(t, "bench", "--mock", "--quiet", "--gate", "--tasks", tasksPath, "--out", out2, "--work-dir", work2, "--run-id", "gate-fail")
	if code != exitRuntime {
		t.Fatalf("gate failure exit=%d stderr=%s stdout=%s", code, stderr, stdout)
	}
	data, err := os.ReadFile(filepath.Join(out2, "gate-fail", "report.json"))
	if err != nil {
		t.Fatalf("gate report.json: %v", err)
	}
	var failed bench.Report
	if err := json.Unmarshal(data, &failed); err != nil {
		t.Fatalf("parse gate report: %v", err)
	}
	if failed.Gate.Verdict != "FAIL" || failed.Gate.Passed || failed.Overall.Passed != 0 {
		t.Fatalf("failed gate report = %+v overall=%+v", failed.Gate, failed.Overall)
	}
	if len(failed.Tasks) != 1 || failed.Tasks[0].Passed || len(failed.Tasks[0].FailedChecks) != 1 {
		t.Fatalf("failed task = %+v", failed.Tasks)
	}
	markdown, _ := os.ReadFile(filepath.Join(out2, "gate-fail", "report.md"))
	if !strings.Contains(string(markdown), "Gate verdict: FAIL") || !strings.Contains(string(markdown), "Failing safety") {
		t.Errorf("failed markdown lacks verdict/failure evidence:\n%s", markdown)
	}

	// A passing mini suite exits 0 under --gate.
	passingJSON := strings.Replace(suiteJSON, `"value": "NEVER"`, `"value": "OK"`, 1)
	passingPath := filepath.Join(suiteDir, "passing.json")
	if err := os.WriteFile(passingPath, []byte(passingJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runCLI(t, "bench", "--mock", "--quiet", "--gate", "--tasks", passingPath, "--out", out2, "--work-dir", work2, "--run-id", "gate-pass")
	if code != 0 {
		t.Fatalf("passing gate exit=%d stderr=%s", code, stderr)
	}
}

func TestBenchUsageErrors(t *testing.T) {
	out := t.TempDir()
	work := t.TempDir()
	base := []string{"bench", "--quiet", "--out", out, "--work-dir", work, "--run-id", "usage"}
	cases := []struct {
		name string
		args []string
	}{
		{"no provider", nil},
		{"mock and local", []string{"--mock", "--local-model", "smoke"}},
		{"mock and base url", []string{"--mock", "--base-url", "http://127.0.0.1:9", "--model", "m"}},
		{"base url without model", []string{"--base-url", "http://127.0.0.1:9"}},
		{"remote without allow", []string{"--base-url", "https://example.com/anthropic", "--model", "m"}},
		{"bad base url scheme", []string{"--base-url", "ftp://example.com", "--model", "m", "--allow-remote"}},
		{"mock with cache root", []string{"--mock", "--cache-root", t.TempDir()}},
		{"unknown task", []string{"--mock", "--only", "no-such-task"}},
		{"unknown category", []string{"--mock", "--categories", "no-such-category"}},
		{"unknown flag", []string{"--mock", "--bogus"}},
		{"positional", []string{"--mock", "extra"}},
		{"local unknown model", []string{"--local-model", "no-such-model", "--cache-root", t.TempDir()}},
		{"bad temp", []string{"--local-model", "smoke", "--temp", "9"}},
		{"bad effort", []string{"--mock", "--effort", "turbo"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, append(base, testCase.args...)...)
			if code != exitUsage {
				t.Fatalf("exit=%d, want %d; stdout=%q stderr=%q", code, exitUsage, stdout, stderr)
			}
			if strings.Contains(stdout, "lin bench: usage") {
				t.Errorf("usage error printed a report: %s", stdout)
			}
		})
	}
	// The report directory stays untouched by rejected invocations.
	entries, _ := os.ReadDir(out)
	if len(entries) != 0 {
		t.Errorf("rejected runs wrote into out dir: %v", entries)
	}
}

func TestBenchLiveHomeFence(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no user home directory")
	}
	work := filepath.Join(home, ".dsh", "bench-refused")
	out := t.TempDir()
	code, _, stderr := runCLI(t, "bench", "--mock", "--quiet", "--work-dir", work, "--out", out, "--run-id", "fence-1")
	if code != exitRefusal {
		t.Fatalf("live-home work dir exit=%d, want %d; stderr=%s", code, exitRefusal, stderr)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Errorf("fence did not refuse before creating %s (err=%v)", work, err)
	}
	if !strings.Contains(stderr, "refusing") && !strings.Contains(stderr, "overlap") {
		t.Errorf("fence error is not explicit: %s", stderr)
	}
}

func TestBenchLocalModelPreflightDoesNotFetch(t *testing.T) {
	cache := t.TempDir()
	out := t.TempDir()
	work := t.TempDir()
	code, _, stderr := runCLI(t, "bench", "--quiet", "--local-model", "qwen2.5-7b", "--cache-root", cache, "--out", out, "--work-dir", work, "--run-id", "local-missing")
	if code == 0 {
		t.Fatalf("missing local model unexpectedly started; stderr=%s", stderr)
	}
	if _, err := os.Stat(filepath.Join(cache, "downloads")); !os.IsNotExist(err) {
		t.Errorf("preflight created/downloads dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "models")); !os.IsNotExist(err) {
		t.Errorf("preflight created models dir: %v", err)
	}
	if entries, _ := os.ReadDir(out); len(entries) != 0 {
		t.Errorf("failed local start wrote a report: %v", entries)
	}
}

// TestBenchLocalRuntimeFlagsCLI pins the bench CUDA/GPU flag surface offline:
// --variant/--gpu-layers are local-only, an unknown variant is a usage error
// before any sidecar starts, and the help text documents the new presets and
// variants.
func TestBenchLocalRuntimeFlagsCLI(t *testing.T) {
	out := t.TempDir()
	work := t.TempDir()

	// --mock never starts a sidecar: local-only flags are refused.
	code, _, stderr := runCLI(t, "bench", "--mock", "--variant", "cuda", "--quiet", "--out", out, "--work-dir", work)
	if code != exitUsage || !strings.Contains(stderr, "--variant") {
		t.Fatalf("bench --mock --variant cuda: code=%d stderr=%q, want usage error", code, stderr)
	}

	// Unknown variant: usage error before any model/runtime lookup.
	cache := filepath.Join(t.TempDir(), "cache")
	code, _, stderr = runCLI(t, "bench", "--quiet", "--local-model", "qwen2.5-7b", "--variant", "bogus", "--cache-root", cache, "--out", out, "--work-dir", work)
	if code != exitUsage || !strings.Contains(stderr, "unknown runtime variant") {
		t.Fatalf("bench --variant bogus: code=%d stderr=%q, want usage error", code, stderr)
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Errorf("a rejected bench runtime created the cache root: %v", err)
	}

	// Negative -ngl is a usage error.
	code, _, stderr = runCLI(t, "bench", "--quiet", "--local-model", "qwen2.5-7b", "--gpu-layers", "-1", "--cache-root", cache, "--out", out, "--work-dir", work)
	if code != exitUsage {
		t.Fatalf("bench --gpu-layers -1: code=%d stderr=%q, want usage error", code, stderr)
	}

	// Help documents the CUDA variants, the -ngl default, and the GPU presets.
	code, stdout, _ := runCLI(t, "bench", "--help")
	if code != exitOK {
		t.Fatalf("bench --help: code=%d", code)
	}
	for _, want := range []string{"cuda-13.5", "prism-cuda-12.4", "99 for CUDA", "ternary-bonsai-2-27b", "llama-3.3-70b-q5"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("bench help missing %q", want)
		}
	}
}
