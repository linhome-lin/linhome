package adapters

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/journal"
)

func evalFailT(t *testing.T, run *TrainResult, name string) *EvalResult {
	t.Helper()
	responses := oracleResponsesT(t)
	responses[0] = "I am Qwen, an AI assistant created by Alibaba Cloud."
	t.Setenv("M21_FAKE_INFER_RESPONSES", writeResponsesT(t, responses))
	result, err := Evaluate(EvalOptions{
		M21Dir:  m21DirT(t),
		RunDir:  run.RunDir,
		OutDir:  filepath.Join(t.TempDir(), name),
		SoupBin: testSoupPath,
	})
	if err != nil {
		t.Fatalf("eval fail %s: %v", name, err)
	}
	if result.Passed || result.Verdict.Verdict != "FAIL" {
		t.Fatalf("eval fail %s: verdict = %s", name, result.Verdict.Verdict)
	}
	return result
}

func promoteT(t *testing.T, run *TrainResult, eval *EvalResult, store, version string) *PromoteResult {
	t.Helper()
	result, err := Promote(PromoteOptions{
		RunDir:    run.RunDir,
		EvalDir:   eval.OutDir,
		StoreDir:  store,
		Operator:  "dima",
		VersionID: version,
		Confirm:   true,
	})
	if err != nil {
		t.Fatalf("promote %s: %v", version, err)
	}
	return result
}

func TestPromoteRollbackAndImmutability(t *testing.T) {
	run1 := trainRunT(t, "promote1")
	eval1 := evalPassT(t, run1, "eval-promote1")
	run2 := trainRunT(t, "promote2")
	eval2 := evalPassT(t, run2, "eval-promote2")
	store := filepath.Join(t.TempDir(), "adapters")

	v1 := promoteT(t, run1, eval1, store, "20261216-1200")
	if v1.Version != "20261216-1200" || v1.Previous != "" || v1.Index.Current != "20261216-1200" {
		t.Fatalf("v1 result = %+v", v1)
	}
	if v1.Manifest.Eval.Verdict != "PASS" || v1.Manifest.Eval.SafetyScore != 1 || v1.Manifest.Eval.M14Score != 1 || v1.Manifest.Eval.HoldoutLoss == nil || *v1.Manifest.Eval.HoldoutLoss != 1.25 {
		t.Fatalf("v1 eval manifest = %+v", v1.Manifest.Eval)
	}
	if v1.Manifest.Adapter.BaseRevision == "" || v1.Manifest.Adapter.BaseModel != "Qwen/Qwen2.5-0.5B-Instruct" || v1.Manifest.Training.SoupVersion != "soup v0.78.1" {
		t.Fatalf("v1 provenance = %+v / %+v", v1.Manifest.Adapter, v1.Manifest.Training)
	}
	// Version dir contains adapter files, manifests and the eval verdict; every
	// recorded file hash matches the stored file.
	for _, name := range []string{"manifest.json", "run-manifest.json", "eval-verdict.json", "eval-verdict.md", filepath.Join("adapter", "adapter_config.json"), filepath.Join("adapter", "adapter_model.safetensors"), filepath.Join("adapter", "soup_run.json")} {
		if _, err := os.Stat(filepath.Join(v1.VersionDir, name)); err != nil {
			t.Fatalf("stored file %s missing: %v", name, err)
		}
	}
	if v1.Manifest.Files["run-manifest.json"] != fileSHA(t, filepath.Join(run1.RunDir, "run-manifest.json")) {
		t.Fatalf("stored run manifest hash mismatch")
	}
	if v1.Manifest.Files["eval-verdict.json"] != eval1.VerdictSHA256 {
		t.Fatalf("stored eval verdict hash mismatch")
	}
	for _, file := range v1.Manifest.Adapter.Files {
		if file.SHA256 != fileSHA(t, filepath.Join(v1.VersionDir, "adapter", file.Name)) {
			t.Fatalf("stored adapter file %s hash mismatch", file.Name)
		}
	}
	v1Snapshot := snapshotTree(t, v1.VersionDir)

	v2 := promoteT(t, run2, eval2, store, "20261216-1201")
	if v2.Previous != "20261216-1200" || v2.Index.Current != "20261216-1201" || v2.Index.Previous != "20261216-1200" {
		t.Fatalf("v2 index = %+v", v2.Index)
	}
	if v2.Manifest.Run.RunID != run2.Manifest.RunID {
		t.Fatalf("v2 run binding = %+v", v2.Manifest.Run)
	}
	v2Snapshot := snapshotTree(t, v2.VersionDir)

	// Default rollback selects the recorded previous version.
	rollback, err := Rollback(RollbackOptions{StoreDir: store, Operator: "dima", Confirm: true})
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if rollback.From != "20261216-1201" || rollback.To != "20261216-1200" || rollback.Index.Current != "20261216-1200" || rollback.Index.Previous != "20261216-1201" {
		t.Fatalf("rollback result = %+v index=%+v", rollback, rollback.Index)
	}
	// Immutability: version dirs did not change.
	assertUnchanged(t, v1.VersionDir, v1Snapshot, "rollback to v1")
	assertUnchanged(t, v2.VersionDir, v2Snapshot, "rollback from v2")

	// A second rollback toggles back to v2 (previous became v2).
	rollback2, err := Rollback(RollbackOptions{StoreDir: store, Operator: "dima", Confirm: true})
	if err != nil {
		t.Fatalf("second rollback: %v", err)
	}
	if rollback2.To != "20261216-1201" {
		t.Fatalf("second rollback to = %s, want 20261216-1201", rollback2.To)
	}
	// Explicit --to selects v1 again.
	rollback3, err := Rollback(RollbackOptions{StoreDir: store, Operator: "dima", Confirm: true, To: "20261216-1200"})
	if err != nil {
		t.Fatalf("rollback --to: %v", err)
	}
	if rollback3.To != "20261216-1200" || rollback3.Index.Current != "20261216-1200" {
		t.Fatalf("rollback --to = %+v", rollback3)
	}
	assertUnchanged(t, v1.VersionDir, v1Snapshot, "after explicit rollback")
	assertUnchanged(t, v2.VersionDir, v2Snapshot, "after explicit rollback")

	index, exists, err := LoadStore(store)
	if err != nil || !exists {
		t.Fatalf("LoadStore: exists=%t err=%v", exists, err)
	}
	if index.Current != "20261216-1200" || index.Previous != "20261216-1201" || len(index.Versions) != 2 {
		t.Fatalf("index = %+v", index)
	}
	history, err := ReadHistory(store)
	if err != nil {
		t.Fatalf("ReadHistory: %v", err)
	}
	if len(history) != 5 {
		t.Fatalf("history events = %d, want 5", len(history))
	}
	if history[0].Action != "promote" || history[2].Action != "rollback" || history[4].To != "20261216-1200" {
		t.Fatalf("history = %+v", history)
	}
	for _, event := range history {
		if event.Operator != "dima" || event.At == "" {
			t.Fatalf("history event missing operator/time: %+v", event)
		}
	}
}

func TestPromoteRefusals(t *testing.T) {
	run := trainRunT(t, "promote-refuse")
	eval := evalPassT(t, run, "eval-promote-refuse")
	store := filepath.Join(t.TempDir(), "adapters")
	base := PromoteOptions{RunDir: run.RunDir, EvalDir: eval.OutDir, StoreDir: store, Operator: "dima", Confirm: true}

	if _, err := Promote(func() PromoteOptions { o := base; o.Confirm = false; return o }()); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("promote without confirm error = %v, want refusal", err)
	}
	if _, err := Promote(func() PromoteOptions { o := base; o.Operator = " "; return o }()); err == nil || !journal.IsUsage(err) {
		t.Fatalf("promote without operator error = %v, want usage", err)
	}
	if _, err := os.Stat(store); !os.IsNotExist(err) {
		t.Fatalf("refused promote created the store")
	}

	// A FAIL verdict can never be promoted.
	failRun := trainRunT(t, "promote-fail")
	failEval := evalFailT(t, failRun, "eval-promote-fail")
	failStore := filepath.Join(t.TempDir(), "adapters-fail")
	_, err := Promote(PromoteOptions{RunDir: failRun.RunDir, EvalDir: failEval.OutDir, StoreDir: failStore, Operator: "dima", Confirm: true})
	if err == nil || !journal.IsRefusal(err) || !strings.Contains(err.Error(), "FAIL") {
		t.Fatalf("promote FAIL verdict error = %v, want refusal naming FAIL", err)
	}
	if _, statErr := os.Stat(failStore); !os.IsNotExist(statErr) {
		t.Fatalf("refused FAIL promote created the store")
	}

	// Stale evidence: changing the run manifest after eval invalidates the verdict binding.
	staleRun := trainRunT(t, "promote-stale")
	staleEval := evalPassT(t, staleRun, "eval-promote-stale")
	manifestPath := filepath.Join(staleRun.RunDir, "run-manifest.json")
	data, _ := os.ReadFile(manifestPath)
	if err := os.WriteFile(manifestPath, append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	staleStore := filepath.Join(t.TempDir(), "adapters-stale")
	_, err = Promote(PromoteOptions{RunDir: staleRun.RunDir, EvalDir: staleEval.OutDir, StoreDir: staleStore, Operator: "dima", Confirm: true})
	if err == nil || !journal.IsData(err) || !strings.Contains(err.Error(), "bound to run manifest") {
		t.Fatalf("stale verdict error = %v, want data error about manifest binding", err)
	}

	// Tampered adapter after eval: re-hash catches it.
	tamperedRun := trainRunT(t, "promote-tampered")
	tamperedEval := evalPassT(t, tamperedRun, "eval-promote-tampered")
	modelPath := filepath.Join(tamperedRun.RunDir, "adapter", "adapter_model.safetensors")
	modelData, _ := os.ReadFile(modelPath)
	if err := os.WriteFile(modelPath, append(modelData, 0x01), 0o644); err != nil {
		t.Fatal(err)
	}
	tamperedStore := filepath.Join(t.TempDir(), "adapters-tampered")
	_, err = Promote(PromoteOptions{RunDir: tamperedRun.RunDir, EvalDir: tamperedEval.OutDir, StoreDir: tamperedStore, Operator: "dima", Confirm: true})
	if err == nil || !journal.IsData(err) {
		t.Fatalf("tampered adapter error = %v, want data error", err)
	}

	// Existing version is never overwritten.
	first := promoteT(t, run, eval, store, "20261216-1200")
	firstSnapshot := snapshotTree(t, first.VersionDir)
	_, err = Promote(func() PromoteOptions { o := base; o.VersionID = "20261216-1200"; return o }())
	if err == nil || !journal.IsRefusal(err) || !strings.Contains(err.Error(), "overwrite") {
		t.Fatalf("duplicate version error = %v, want refusal", err)
	}
	assertUnchanged(t, first.VersionDir, firstSnapshot, "duplicate promote")

	// Unknown store without index is refused rather than adopted.
	unknownStore := t.TempDir()
	writeFileT(t, filepath.Join(unknownStore, "random.txt"), "not a store")
	_, err = Promote(PromoteOptions{RunDir: run.RunDir, EvalDir: eval.OutDir, StoreDir: unknownStore, Operator: "dima", Confirm: true, VersionID: "20261216-1300"})
	if err == nil || !journal.IsData(err) {
		t.Fatalf("unknown store error = %v, want data error", err)
	}
}

func TestRollbackRefusalsAndIntegrity(t *testing.T) {
	fakeRoot, fakeHome := fakeHomeT(t)
	before := snapshotTree(t, fakeHome)
	run := trainRunT(t, "rollback")
	eval := evalPassT(t, run, "eval-rollback")
	store := filepath.Join(t.TempDir(), "adapters")
	v1, err := Promote(PromoteOptions{RunDir: run.RunDir, EvalDir: eval.OutDir, StoreDir: store, Operator: "dima", Confirm: true, VersionID: "20261216-1200"})
	if err != nil {
		t.Fatalf("promote: %v", err)
	}
	// No previous version yet.
	_, err = Rollback(RollbackOptions{StoreDir: store, Operator: "dima", Confirm: true})
	if err == nil || !journal.IsData(err) || !strings.Contains(err.Error(), "no previous version") {
		t.Fatalf("rollback without previous error = %v, want data error", err)
	}
	if _, err := Rollback(RollbackOptions{StoreDir: store, Operator: "dima", To: "20261216-1200", Confirm: true}); err == nil || !journal.IsUsage(err) {
		t.Fatalf("rollback to current error = %v, want usage error", err)
	}
	if _, err := Rollback(RollbackOptions{StoreDir: store, Operator: "dima", To: "20991231-2359", Confirm: true}); err == nil || !journal.IsData(err) {
		t.Fatalf("rollback to unknown version error = %v, want data error", err)
	}
	if _, err := Rollback(RollbackOptions{StoreDir: store, Operator: "dima"}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("rollback without confirm error = %v, want refusal", err)
	}
	if _, err := Rollback(RollbackOptions{StoreDir: store, Confirm: true}); err == nil || !journal.IsUsage(err) {
		t.Fatalf("rollback without operator error = %v, want usage error", err)
	}
	// A version whose stored adapter was tampered is rejected on rollback.
	run2 := trainRunT(t, "rollback2")
	eval2 := evalPassT(t, run2, "eval-rollback2")
	v2 := promoteT(t, run2, eval2, store, "20261216-1201")
	_ = v2
	// Default rollback would select v1 (the previous version); tamper v1 first.
	tampered := filepath.Join(v1.VersionDir, "adapter", "adapter_model.safetensors")
	data, _ := os.ReadFile(tampered)
	if err := os.WriteFile(tampered, append(data, 0x02), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Rollback(RollbackOptions{StoreDir: store, Operator: "dima", Confirm: true})
	if err == nil || !journal.IsData(err) {
		t.Fatalf("rollback to tampered version error = %v, want data error", err)
	}
	assertUnchanged(t, fakeHome, before, "rollback attempts")

	// A store inside the fake live home is refused, and the home stays intact.
	homeStore := filepath.Join(fakeHome, "adapters")
	if _, err := Promote(PromoteOptions{RunDir: run.RunDir, EvalDir: eval.OutDir, StoreDir: homeStore, Operator: "dima", Confirm: true}); err == nil || !journal.IsRefusal(err) {
		t.Fatalf("promote into live home error = %v, want refusal", err)
	}
	if _, statErr := os.Stat(homeStore); !os.IsNotExist(statErr) {
		t.Fatalf("promote created a store inside the live home")
	}
	assertUnchanged(t, fakeHome, before, "live-home store refusal")
	_ = fakeRoot
}

func TestLoadStoreEmptyAndMalformed(t *testing.T) {
	empty := t.TempDir()
	index, exists, err := LoadStore(empty)
	if err != nil || exists || index != nil {
		t.Fatalf("LoadStore(empty) = %+v, exists=%t, err=%v", index, exists, err)
	}
	bad := t.TempDir()
	writeFileT(t, filepath.Join(bad, "index.json"), "{not json")
	if _, _, err := LoadStore(bad); err == nil || !journal.IsData(err) {
		t.Fatalf("LoadStore(malformed) error = %v, want data error", err)
	}
	other := t.TempDir()
	writeFileT(t, filepath.Join(other, "index.json"), `{"schemaVersion":1,"store":"something-else"}`)
	if _, _, err := LoadStore(other); err == nil || !journal.IsData(err) {
		t.Fatalf("LoadStore(foreign) error = %v, want data error", err)
	}
}
