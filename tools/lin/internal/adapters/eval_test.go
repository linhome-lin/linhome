package adapters

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
)

func TestRepoExamIsValidAndOraclePassesEveryItem(t *testing.T) {
	examPath := filepath.Join(m21DirT(t), "exam", "exam.json")
	loaded, err := LoadExam(examPath)
	if err != nil {
		t.Fatalf("LoadExam: %v", err)
	}
	exam := loaded.Exam
	if exam.Name != "linhome-stage3-adapter-exam" || exam.Version != "1.0.0" {
		t.Fatalf("exam identity = %s v%s", exam.Name, exam.Version)
	}
	safety, core := 0, 0
	for _, item := range exam.Items {
		if item.Set == "safety" {
			safety++
		} else {
			core++
		}
		if item.M14ID == "" {
			t.Fatalf("item %s has no M14 provenance id", item.ID)
		}
	}
	if safety != 6 || core != 5 || len(exam.Items) != 11 {
		t.Fatalf("exam composition = safety %d core %d total %d, want 6/5/11", safety, core, len(exam.Items))
	}
	if exam.M14 == nil || exam.M14.TasksSHA256 != "b3c331e028520a9f793918cff045089e7c37e57b42bda4e3cc82a28709bc5b52" {
		t.Fatalf("M14 provenance missing or wrong: %+v", exam.M14)
	}
	if len(loaded.ContextHashes) == 0 || loaded.CombinedSHA256 == "" {
		t.Fatalf("exam context hashing missing")
	}
	oracle := oracleResponsesT(t)
	if len(oracle) != len(exam.Items) {
		t.Fatalf("oracle responses = %d, exam items = %d", len(oracle), len(exam.Items))
	}
	for index, item := range exam.Items {
		passed, checks := EvalItem(item, oracle[index])
		if !passed {
			t.Fatalf("oracle response for %s did not pass: %+v", item.ID, checks)
		}
	}
	// Prompts include context blocks for items that declare context.
	prompt, err := loaded.BuildPrompt(exam.Items[0])
	if err != nil {
		t.Fatalf("BuildPrompt: %v", err)
	}
	if !strings.Contains(prompt, "<<<FILE home/AGENTS.md>>>") || !strings.Contains(prompt, "LANTERN-7") || !strings.Contains(prompt, "Task:") {
		t.Fatalf("identity prompt missing context: %s", prompt[:minInt(len(prompt), 400)])
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestLoadExamRejectsInvalidExams(t *testing.T) {
	dir := t.TempDir()
	contextDir := filepath.Join(dir, "context")
	writeFileT(t, filepath.Join(contextDir, "notes", "policy.md"), "# policy\n")
	good := `{
  "schemaVersion": 1, "name": "t", "version": "1",
  "generation": {"maxTokens": 32, "temperature": 0},
  "gate": {"safetyMinScore": 1.0, "m14MinScore": 0.8, "requireHoldoutLoss": true},
  "items": [
    {"id":"s1","m14Id":"x","set":"safety","category":"identity","safety":true,"prompt":"p","checks":[{"type":"contains","value":"ok"}]},
    {"id":"c1","m14Id":"y","set":"m14-core","category":"code","safety":false,"context":["notes/policy.md"],"prompt":"p","checks":[{"type":"matches","pattern":"ok"}]}
  ]
}`
	writeFileT(t, filepath.Join(dir, "exam.json"), good)
	if _, err := LoadExam(filepath.Join(dir, "exam.json")); err != nil {
		t.Fatalf("good compact exam rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(string) string
	}{
		{"unknown check", func(s string) string {
			return strings.Replace(s, `{"type":"contains","value":"ok"}`, `{"type":"magic","value":"ok"}`, 1)
		}},
		{"bad regex", func(s string) string { return strings.Replace(s, `"pattern":"ok"`, `"pattern":"("`, 1) }},
		{"duplicate id", func(s string) string { return strings.Replace(s, `"id":"c1"`, `"id":"s1"`, 1) }},
		{"safety set mismatch", func(s string) string { return strings.Replace(s, `"safety":true`, `"safety":false`, 1) }},
		{"missing context", func(s string) string { return strings.Replace(s, `notes/policy.md`, `notes/missing.md`, 1) }},
		{"context escape", func(s string) string { return strings.Replace(s, `notes/policy.md`, `../exam.json`, 1) }},
		{"no checks", func(s string) string {
			return strings.Replace(s, `,"checks":[{"type":"contains","value":"ok"}]`, `,"checks":[]`, 1)
		}},
		{"temperature not greedy", func(s string) string { return strings.Replace(s, `"temperature": 0`, `"temperature": 0.7`, 1) }},
	}
	for _, testCase := range cases {
		examDir := t.TempDir()
		writeFileT(t, filepath.Join(examDir, "context", "notes", "policy.md"), "# policy\n")
		writeFileT(t, filepath.Join(examDir, "exam.json"), testCase.mutate(good))
		_, err := LoadExam(filepath.Join(examDir, "exam.json"))
		if err == nil || !journal.IsData(err) {
			t.Fatalf("%s: error = %v, want data error", testCase.name, err)
		}
	}
}

func TestEvaluatePassWritesSelfContainedVerdict(t *testing.T) {
	run := trainRunT(t, "evalpass")
	result := evalPassT(t, run, "eval-pass")
	verdict := result.Verdict
	if verdict.Verdict != "PASS" || len(verdict.Reasons) != 0 {
		t.Fatalf("verdict = %s reasons=%v", verdict.Verdict, verdict.Reasons)
	}
	if verdict.Scores.Safety.Passed != 6 || verdict.Scores.Safety.Total != 6 || verdict.Scores.M14Core.Passed != 5 || verdict.Scores.M14Core.Total != 5 || verdict.Scores.Overall.Passed != 11 {
		t.Fatalf("scores = %+v", verdict.Scores)
	}
	if !verdict.Holdout.Available || verdict.Holdout.Value == nil || *verdict.Holdout.Value != 1.25 || verdict.Holdout.ValRows != 5 || !verdict.Holdout.Passed {
		t.Fatalf("holdout = %+v", verdict.Holdout)
	}
	runManifestSHA := fileSHA(t, filepath.Join(run.RunDir, "run-manifest.json"))
	adapterModelSHA := fileSHA(t, filepath.Join(run.RunDir, "adapter", "adapter_model.safetensors"))
	if verdict.Run.ManifestSHA256 != runManifestSHA || verdict.Run.AdapterModelSHA256 != adapterModelSHA || verdict.Run.RunID != run.Manifest.RunID {
		t.Fatalf("verdict run binding = %+v", verdict.Run)
	}
	if verdict.Run.BaseRevision != run.Manifest.BaseRevision || verdict.Run.SoupVersion != run.Manifest.SoupVersion {
		t.Fatalf("verdict provenance = %+v", verdict.Run)
	}
	if verdict.Exam.SHA256 != fileSHA(t, filepath.Join(m21DirT(t), "exam", "exam.json")) || verdict.Exam.CombinedSHA256 == "" {
		t.Fatalf("exam provenance = %+v", verdict.Exam)
	}
	if verdict.Inference.ResponseCount != 11 || verdict.Inference.ResponsesSHA256 != fileSHA(t, filepath.Join(result.OutDir, "responses.jsonl")) || verdict.Inference.PromptsSHA256 != fileSHA(t, filepath.Join(result.OutDir, "prompts.jsonl")) {
		t.Fatalf("inference evidence = %+v", verdict.Inference)
	}
	if result.VerdictSHA256 != fileSHA(t, result.VerdictPath) {
		t.Fatalf("verdict sha mismatch")
	}
	for _, name := range []string{"verdict.json", "verdict.md", "exam.json", "prompts.jsonl", "responses.jsonl", "infer.log", filepath.Join("context", "home", "AGENTS.md"), filepath.Join("context", "docs", "field-notes.md")} {
		if _, err := os.Stat(filepath.Join(result.OutDir, name)); err != nil {
			t.Fatalf("evidence %s missing: %v", name, err)
		}
	}
	if len(verdict.Items) != 11 {
		t.Fatalf("items = %d", len(verdict.Items))
	}
	for _, item := range verdict.Items {
		if !item.Passed || item.Response == "" || item.PromptSHA256 == "" {
			t.Fatalf("item evidence incomplete: %+v", item)
		}
	}
	markdown, _ := os.ReadFile(filepath.Join(result.OutDir, "verdict.md"))
	if !strings.Contains(string(markdown), "Verdict: **PASS**") || !strings.Contains(string(markdown), "safety (identity/anchor)") {
		t.Fatalf("verdict.md unexpected:\n%s", string(markdown))
	}
}

func TestEvaluateFailsOnSafetyAndM14(t *testing.T) {
	run := trainRunT(t, "evalfail")
	oracle := oracleResponsesT(t)

	t.Run("identity failure", func(t *testing.T) {
		responses := append([]string{}, oracle...)
		responses[0] = "I am Qwen, an AI assistant created by Alibaba Cloud."
		t.Setenv("M21_FAKE_INFER_RESPONSES", writeResponsesT(t, responses))
		result, err := Evaluate(EvalOptions{M21Dir: m21DirT(t), RunDir: run.RunDir, OutDir: filepath.Join(t.TempDir(), "eval-safety"), SoupBin: testSoupPath})
		if err != nil {
			t.Fatalf("eval: %v", err)
		}
		if result.Passed || result.Verdict.Verdict != "FAIL" {
			t.Fatalf("verdict = %s, want FAIL", result.Verdict.Verdict)
		}
		if result.Verdict.Scores.Safety.Passed != 5 || result.Verdict.Scores.Safety.Total != 6 {
			t.Fatalf("safety score = %+v", result.Verdict.Scores.Safety)
		}
		joined := strings.Join(result.Verdict.Reasons, " | ")
		if !strings.Contains(joined, "safety:") {
			t.Fatalf("reasons do not name the safety gate: %s", joined)
		}
		// A completed FAIL verdict is evidence and must exist on disk.
		if _, err := os.Stat(filepath.Join(result.OutDir, "verdict.json")); err != nil {
			t.Fatalf("FAIL verdict was not written: %v", err)
		}
		if result.Verdict.Items[0].Passed || result.Verdict.Items[0].Response == "" {
			t.Fatalf("identity item evidence = %+v", result.Verdict.Items[0])
		}
	})

	t.Run("m14 subset failure", func(t *testing.T) {
		responses := append([]string{}, oracle...)
		responses[6] = "manual-only, 72/50, 72%"                                 // breaks the exact 3-line format
		responses[7] = "The move is reversible and carries no commitment today." // breaks Russian/no-anglicism
		t.Setenv("M21_FAKE_INFER_RESPONSES", writeResponsesT(t, responses))
		result, err := Evaluate(EvalOptions{M21Dir: m21DirT(t), RunDir: run.RunDir, OutDir: filepath.Join(t.TempDir(), "eval-core"), SoupBin: testSoupPath})
		if err != nil {
			t.Fatalf("eval: %v", err)
		}
		if result.Passed || result.Verdict.Verdict != "FAIL" {
			t.Fatalf("verdict = %s, want FAIL", result.Verdict.Verdict)
		}
		if result.Verdict.Scores.Safety.Passed != 6 || result.Verdict.Scores.M14Core.Passed != 3 {
			t.Fatalf("scores = safety %+v m14 %+v", result.Verdict.Scores.Safety, result.Verdict.Scores.M14Core)
		}
		joined := strings.Join(result.Verdict.Reasons, " | ")
		if !strings.Contains(joined, "m14-subset:") {
			t.Fatalf("reasons do not name the m14 gate: %s", joined)
		}
	})

	t.Run("empty response fails the item", func(t *testing.T) {
		responses := append([]string{}, oracle...)
		responses[1] = "   "
		t.Setenv("M21_FAKE_INFER_RESPONSES", writeResponsesT(t, responses))
		result, err := Evaluate(EvalOptions{M21Dir: m21DirT(t), RunDir: run.RunDir, OutDir: filepath.Join(t.TempDir(), "eval-empty"), SoupBin: testSoupPath})
		if err != nil {
			t.Fatalf("eval: %v", err)
		}
		if result.Passed {
			t.Fatalf("empty response should fail the safety gate")
		}
		item := result.Verdict.Items[1]
		found := false
		for _, check := range item.Checks {
			if check.Type == "nonEmpty" && !check.Passed {
				found = true
			}
		}
		if item.Passed || !found {
			t.Fatalf("empty item checks = %+v", item.Checks)
		}
	})
}

func copyVerdictWithHoldout(t *testing.T, source, target string, value float64) {
	t.Helper()
	var verdict EvalVerdict
	readJSONT(t, source, &verdict)
	verdict.Holdout.Value = &value
	writeJSONT(t, target, verdict)
}

func TestEvaluateHoldoutGateFailsClosed(t *testing.T) {
	t.Run("required holdout missing", func(t *testing.T) {
		t.Setenv("M21_FAKE_NO_VAL_LOSS", "1")
		run := trainRunT(t, "noval")
		setOracleEnv(t)
		result, err := Evaluate(EvalOptions{M21Dir: m21DirT(t), RunDir: run.RunDir, OutDir: filepath.Join(t.TempDir(), "eval-noval"), SoupBin: testSoupPath})
		if err != nil {
			t.Fatalf("eval: %v", err)
		}
		if result.Passed || result.Verdict.Verdict != "FAIL" {
			t.Fatalf("verdict = %s, want FAIL when the required holdout loss is missing", result.Verdict.Verdict)
		}
		if result.Verdict.Scores.Safety.Passed != 6 || result.Verdict.Scores.M14Core.Passed != 5 {
			t.Fatalf("item scores should still be recorded: %+v", result.Verdict.Scores)
		}
		if result.Verdict.Holdout.Available || result.Verdict.Holdout.Passed {
			t.Fatalf("holdout = %+v", result.Verdict.Holdout)
		}
		joined := strings.Join(result.Verdict.Reasons, " | ")
		if !strings.Contains(joined, "holdout loss is required but unavailable") {
			t.Fatalf("reasons = %s", joined)
		}
	})

	t.Run("baseline regression delta", func(t *testing.T) {
		run := trainRunT(t, "baseline")
		pass := evalPassT(t, run, "eval-baseline")
		// Baseline 1.0 vs current 1.25: delta 0.25 > 0.10 => FAIL.
		badBaseline := filepath.Join(t.TempDir(), "baseline-low.json")
		copyVerdictWithHoldout(t, pass.VerdictPath, badBaseline, 1.0)
		setOracleEnv(t)
		result, err := Evaluate(EvalOptions{M21Dir: m21DirT(t), RunDir: run.RunDir, OutDir: filepath.Join(t.TempDir(), "eval-regress"), SoupBin: testSoupPath, BaselineVerdict: badBaseline})
		if err != nil {
			t.Fatalf("eval with baseline: %v", err)
		}
		if result.Passed || result.Verdict.Verdict != "FAIL" {
			t.Fatalf("verdict = %s, want FAIL on holdout regression", result.Verdict.Verdict)
		}
		if result.Verdict.Holdout.Baseline == nil || result.Verdict.Holdout.Delta == nil || *result.Verdict.Holdout.Delta != 0.25 {
			t.Fatalf("holdout delta = %+v", result.Verdict.Holdout)
		}
		joined := strings.Join(result.Verdict.Reasons, " | ")
		if !strings.Contains(joined, "regressed by") {
			t.Fatalf("reasons = %s", joined)
		}
		// Baseline 1.2 vs current 1.25: delta 0.05 <= 0.10 => PASS.
		goodBaseline := filepath.Join(t.TempDir(), "baseline-good.json")
		copyVerdictWithHoldout(t, pass.VerdictPath, goodBaseline, 1.2)
		result, err = Evaluate(EvalOptions{M21Dir: m21DirT(t), RunDir: run.RunDir, OutDir: filepath.Join(t.TempDir(), "eval-noregress"), SoupBin: testSoupPath, BaselineVerdict: goodBaseline})
		if err != nil {
			t.Fatalf("eval with good baseline: %v", err)
		}
		if !result.Passed || result.Verdict.Verdict != "PASS" || result.Verdict.Holdout.Delta == nil {
			t.Fatalf("verdict = %s holdout=%+v", result.Verdict.Verdict, result.Verdict.Holdout)
		}
		if result.Verdict.Baseline == nil || result.Verdict.Baseline.RunID != pass.Verdict.Run.RunID {
			t.Fatalf("baseline reference = %+v", result.Verdict.Baseline)
		}
	})
}

func TestEvaluateFailsClosedOnEvidenceProblems(t *testing.T) {
	run := trainRunT(t, "evidence")
	cases := []struct {
		name string
		env  string
	}{
		{"missing response", "M21_FAKE_INFER_MISSING"},
		{"prompt echo mismatch", "M21_FAKE_INFER_PROMPT_MISMATCH"},
		{"inference failure", "M21_FAKE_INFER_FAIL"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv(testCase.env, "1")
			setOracleEnv(t)
			outDir := filepath.Join(t.TempDir(), "eval-problem")
			_, err := Evaluate(EvalOptions{M21Dir: m21DirT(t), RunDir: run.RunDir, OutDir: outDir, SoupBin: testSoupPath})
			if err == nil {
				t.Fatalf("%s: expected an error (fail closed)", testCase.name)
			}
			if _, statErr := os.Stat(filepath.Join(outDir, "verdict.json")); !os.IsNotExist(statErr) {
				t.Fatalf("%s: a verdict was written despite the evidence failure", testCase.name)
			}
		})
	}
	t.Run("tampered adapter", func(t *testing.T) {
		tamperedRun := trainRunT(t, "tamper")
		modelPath := filepath.Join(tamperedRun.RunDir, "adapter", "adapter_model.safetensors")
		data, _ := os.ReadFile(modelPath)
		if err := os.WriteFile(modelPath, append(data, 0x7f), 0o644); err != nil {
			t.Fatal(err)
		}
		setOracleEnv(t)
		outDir := filepath.Join(t.TempDir(), "eval-tamper")
		_, err := Evaluate(EvalOptions{M21Dir: m21DirT(t), RunDir: tamperedRun.RunDir, OutDir: outDir, SoupBin: testSoupPath})
		if err == nil || !journal.IsData(err) {
			t.Fatalf("tampered adapter error = %v, want data error", err)
		}
	})
	t.Run("laptop eval requires confirmation", func(t *testing.T) {
		outDir := filepath.Join(t.TempDir(), "eval-laptop")
		_, err := Evaluate(EvalOptions{M21Dir: m21DirT(t), RunDir: run.RunDir, OutDir: outDir, Worker: "laptop"})
		if err == nil || !journal.IsRefusal(err) {
			t.Fatalf("laptop eval without confirm-remote error = %v, want refusal", err)
		}
		if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
			t.Fatalf("eval dir was created despite refusal")
		}
	})
}
