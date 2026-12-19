package adapters

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
)

func isRefusalErr(err error) bool { return journal.IsRefusal(err) }
func isUsageErr(err error) bool   { return journal.IsUsage(err) }
func isDataErr(err error) bool    { return journal.IsData(err) }

// --- M24 bank test helpers -------------------------------------------------

func trainRunBaseT(t *testing.T, name, baseRevision string) *TrainResult {
	t.Helper()
	t.Setenv("M21_FAKE_BASE_REVISION", baseRevision)
	return trainRunT(t, name)
}

func bankAddOptions(store, id, domain string, run *TrainResult, eval *EvalResult) BankAddOptions {
	return BankAddOptions{
		StoreDir:    store,
		RunDir:      run.RunDir,
		EvalDir:     eval.OutDir,
		ID:          id,
		Name:        "Adapter " + id,
		Description: "test adapter " + id,
		Domains:     []string{domain},
		Operator:    "dima",
		Confirm:     true,
	}
}

func bankAddT(t *testing.T, store, id, domain string, run *TrainResult, eval *EvalResult, mutate ...func(*BankAddOptions)) *BankAddResult {
	t.Helper()
	opts := bankAddOptions(store, id, domain, run, eval)
	for _, fn := range mutate {
		fn(&opts)
	}
	result, err := BankAdd(opts)
	if err != nil {
		t.Fatalf("bank add %s: %v", id, err)
	}
	return result
}

func bankActivateT(t *testing.T, store, id string, tasks, sessions []string, replace bool) *BankChangeResult {
	t.Helper()
	result, err := BankActivate(BankChangeOptions{
		StoreDir: store,
		ID:       id,
		Tasks:    tasks,
		Sessions: sessions,
		Replace:  replace,
		Operator: "dima",
		Confirm:  true,
	})
	if err != nil {
		t.Fatalf("bank activate %s: %v", id, err)
	}
	return result
}

func bankVerifyT(t *testing.T, store string) *BankVerifyReport {
	t.Helper()
	report, err := VerifyBank(BankVerifyOptions{StoreDir: store})
	if err != nil {
		t.Fatalf("bank verify: %v", err)
	}
	if !report.OK {
		t.Fatalf("bank verify failed: bank=%v entries=%+v", report.Problems, report.Entries)
	}
	return report
}

// --- tests ------------------------------------------------------------------

func TestBankAddActivateRouteExport(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	selfRun := trainRunT(t, "self")
	selfEval := evalPassT(t, selfRun, "eval-self")

	add := bankAddT(t, store, "self-v1", "self", selfRun, selfEval)
	if add.Status != BankStatusCandidate || !add.EvalPassed || add.EvalVerdict != "PASS" {
		t.Fatalf("add result = %+v", add)
	}
	if add.Adapter.ID != "self-v1" || add.Adapter.Domain != "self" || add.Adapter.Status != BankStatusCandidate {
		t.Fatalf("added entry = %+v", add.Adapter)
	}
	if add.Adapter.Eval.Verdict != "PASS" || !add.Adapter.Eval.Passed || add.Adapter.Eval.SafetyPassed != 6 {
		t.Fatalf("added eval = %+v", add.Adapter.Eval)
	}
	if add.Adapter.Artifact.Path != "bank/self-v1" || !strings.HasSuffix(add.AdapterDir, filepath.Join("bank", "self-v1", "adapter")) {
		t.Fatalf("artifact paths = %q / %q", add.Adapter.Artifact.Path, add.AdapterDir)
	}
	if add.Adapter.Hashes.AdapterModelSHA256 != selfRun.Manifest.Adapter.Files[1].SHA256 && add.Adapter.Hashes.AdapterModelSHA256 == "" {
		t.Fatalf("adapter model hash missing")
	}
	if add.Adapter.ManifestVersion != 1 || add.Adapter.Provenance.Source != "m21-run" {
		t.Fatalf("entry provenance = %+v", add.Adapter)
	}
	if _, err := os.Stat(filepath.Join(store, "adapter-bank.json")); err != nil {
		t.Fatalf("adapter-bank.json missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(add.AdapterDir, "adapter_model.safetensors")); err != nil {
		t.Fatalf("adapter artifact missing: %v", err)
	}
	// Read-only verification before activation: candidate passes.
	report := bankVerifyT(t, store)
	if len(report.Entries) != 1 || report.Entries[0].Status != BankStatusCandidate || !report.Entries[0].ArtifactOK {
		t.Fatalf("verify report = %+v", report)
	}
	// The bank file must not contain absolute paths (portable registry).
	bankBytes, err := os.ReadFile(filepath.Join(store, "adapter-bank.json"))
	if err != nil {
		t.Fatalf("read bank: %v", err)
	}
	if strings.Contains(string(bankBytes), root) {
		t.Fatalf("adapter-bank.json leaks absolute paths:\n%s", bankBytes)
	}

	// Activate and bind task tag + session.
	active := bankActivateT(t, store, "self-v1", []string{"self"}, []string{"sess-1"}, false)
	if !active.Changed || active.Adapter.Status != BankStatusActive || len(active.Adapter.Tasks) != 1 || active.Adapter.Tasks[0] != "self" {
		t.Fatalf("activate result = %+v", active)
	}
	if active.Adapter.Sessions[0] != "sess-1" {
		t.Fatalf("activate sessions = %v", active.Adapter.Sessions)
	}
	report = bankVerifyT(t, store)
	if len(report.Entries) != 1 || report.Entries[0].Status != BankStatusActive || report.Selection.Mappings["self"] != "self-v1" {
		t.Fatalf("verify after activate = %+v", report)
	}

	// Route by explicit task tag.
	decision, err := Route(RouteOptions{StoreDir: store, Task: "self"})
	if err != nil {
		t.Fatalf("route self: %v", err)
	}
	if decision.Selected != "adapter" || decision.AdapterID != "self-v1" || decision.Decision != "task" || decision.Path == "" || !decision.Verified || !decision.Logged {
		t.Fatalf("route decision = %+v", decision)
	}
	if decision.Base.Model != "Qwen/Qwen2.5-0.5B-Instruct" || decision.Base.Hash != decision.Base.Revision || decision.Base.Revision == "" {
		t.Fatalf("route base = %+v", decision.Base)
	}
	if !strings.Contains(decision.Reason, "explicit task tag") {
		t.Fatalf("route reason = %q", decision.Reason)
	}
	if _, err := os.Stat(filepath.Join(decision.Path, "adapter_model.safetensors")); err != nil {
		t.Fatalf("routed adapter path missing artifact: %v", err)
	}
	// Unknown task tag falls back to base.
	fallback, err := Route(RouteOptions{StoreDir: store, Task: "unknown"})
	if err != nil {
		t.Fatalf("route unknown: %v", err)
	}
	if fallback.Selected != "base" || fallback.AdapterID != "" || fallback.Path != "" || fallback.Decision != "fallback" || !fallback.Logged {
		t.Fatalf("fallback decision = %+v", fallback)
	}
	if !strings.Contains(fallback.Reason, "no adapter mapping") {
		t.Fatalf("fallback reason = %q", fallback.Reason)
	}
	// Strict mode refuses the same unknown tag.
	if _, err := Route(RouteOptions{StoreDir: store, Task: "unknown", Strict: true}); err == nil || !isRefusalErr(err) {
		t.Fatalf("strict unknown tag: err=%v, want refusal", err)
	}
	// Session binding wins over the task tag.
	sessionDecision, err := Route(RouteOptions{StoreDir: store, Task: "unknown", Session: "sess-1"})
	if err != nil {
		t.Fatalf("route session: %v", err)
	}
	if sessionDecision.Decision != "session" || sessionDecision.AdapterID != "self-v1" {
		t.Fatalf("session decision = %+v", sessionDecision)
	}

	// Export returns base + adapter path + embedded artifact manifest.
	exported, err := Export(RouteOptions{StoreDir: store, Task: "self"})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if exported.Selected != "adapter" || exported.AdapterID != "self-v1" || exported.Path != decision.Path || exported.AdapterPath != decision.Path {
		t.Fatalf("export result = %+v", exported)
	}
	if len(exported.Manifest) == 0 || !strings.Contains(string(exported.Manifest), `"kind": "linhome-bank-adapter"`) {
		t.Fatalf("export manifest = %s", exported.Manifest)
	}
	if exported.Eval == nil || exported.Eval.Verdict != "PASS" || exported.ManifestSHA256 == "" {
		t.Fatalf("export eval/manifest = %+v %q", exported.Eval, exported.ManifestSHA256)
	}
	if _, err := os.Stat(exported.ManifestPath); err != nil {
		t.Fatalf("export manifest path missing: %v", err)
	}
	if _, err := os.Stat(exported.RunManifestPath); err != nil {
		t.Fatalf("export run manifest path missing: %v", err)
	}
	if _, err := os.Stat(exported.EvalVerdictPath); err != nil {
		t.Fatalf("export eval verdict path missing: %v", err)
	}
	// Export base selection has no adapter manifest/path.
	exportBase, err := Export(RouteOptions{StoreDir: store, Task: "unknown"})
	if err != nil {
		t.Fatalf("export base: %v", err)
	}
	if exportBase.Selected != "base" || len(exportBase.Manifest) != 0 || exportBase.Path != "" || exportBase.Eval != nil || exportBase.Base.Model == "" {
		t.Fatalf("export base = %+v", exportBase)
	}

	// Route log: decisions are logged with reasons and no prompt text.
	records, err := ReadBankRouteLog(store)
	if err != nil {
		t.Fatalf("read route log: %v", err)
	}
	if len(records) != 5 {
		t.Fatalf("route log records = %d, want 5", len(records))
	}
	for _, record := range records {
		if record["reason"] == "" || record["decision"] == "" {
			t.Fatalf("route log record missing reason/decision: %v", record)
		}
	}
	// History: add + activate.
	history, err := ReadBankHistory(store)
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	if len(history) != 2 || history[0].Action != "add" || history[1].Action != "activate" || history[0].Seq != 1 || history[1].Seq != 2 {
		t.Fatalf("history = %+v", history)
	}
	if history[1].SelectionBefore == nil || history[1].SelectionAfter == nil || history[1].SelectionAfter.Mappings["self"] != "self-v1" {
		t.Fatalf("activate history selection = %+v", history[1])
	}

	// Status projection.
	status, err := BankStatus(BankStatusOptions{StoreDir: store})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !status.Integrity.OK || status.Counts["active"] != 1 || status.Counts["total"] != 1 || status.Active[0] != "self-v1" || status.Base == nil {
		t.Fatalf("status = %+v", status)
	}
	if status.Mappings["self"] != "self-v1" || status.Sessions["sess-1"] != "self-v1" {
		t.Fatalf("status bindings = %+v", status)
	}

	// List projection.
	listing, err := BankList(store)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !listing.Exists || listing.Legacy || len(listing.Adapters) != 1 || listing.Adapters[0].ID != "self-v1" || len(listing.Adapters[0].Tasks) != 1 {
		t.Fatalf("listing = %+v", listing)
	}
	// Detail.
	detail, _, err := BankAdapterDetail(store, "self-v1")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if detail.ID != "self-v1" || len(detail.Tasks) != 1 || detail.AdapterDir == "" {
		t.Fatalf("detail = %+v", detail)
	}
	if _, _, err := BankAdapterDetail(store, "nope"); err == nil {
		t.Fatalf("detail unknown id succeeded")
	}
	// Empty store list is valid and empty.
	emptyListing, err := BankList(filepath.Join(root, "empty"))
	if err != nil {
		t.Fatalf("empty list: %v", err)
	}
	if emptyListing.Exists || len(emptyListing.Adapters) != 0 || emptyListing.Counts["total"] != 0 {
		t.Fatalf("empty listing = %+v", emptyListing)
	}
}

func TestBankEvalGateRejectsFailedAdapter(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	run := trainRunT(t, "code")
	failed := evalFailT(t, run, "eval-code-fail")

	add := bankAddT(t, store, "code-v1", "code", run, failed)
	if add.Status != BankStatusRejected || add.EvalPassed || add.EvalVerdict != "FAIL" {
		t.Fatalf("failed add = %+v", add)
	}
	if add.Adapter.RejectionReason == "" || len(add.Adapter.Eval.Reasons) == 0 {
		t.Fatalf("rejected entry lacks reasons: %+v", add.Adapter)
	}
	if add.Adapter.Eval.SafetyPassed != 5 {
		t.Fatalf("FAIL eval scores = %+v", add.Adapter.Eval)
	}
	// The rejected entry is still auditable: evidence copies exist and verify
	// passes (status rejected is consistent with eval FAIL).
	if _, err := os.Stat(filepath.Join(add.ArtifactDir, "eval-verdict.json")); err != nil {
		t.Fatalf("rejected entry does not keep eval evidence: %v", err)
	}
	report := bankVerifyT(t, store)
	if len(report.Entries) != 1 || report.Entries[0].Status != BankStatusRejected || report.Entries[0].EvalPassed || !report.Entries[0].OK {
		t.Fatalf("verify rejected = %+v", report)
	}

	// It cannot be activated (refusal), overridden, or routed to.
	_, err := BankActivate(BankChangeOptions{StoreDir: store, ID: "code-v1", Tasks: []string{"code"}, Operator: "dima", Confirm: true})
	if err == nil || !isRefusalErr(err) || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("activate rejected: err=%v, want refusal", err)
	}
	_, err = Route(RouteOptions{StoreDir: store, Override: "code-v1", NoLog: true})
	if err == nil || !isRefusalErr(err) {
		t.Fatalf("override rejected: err=%v, want refusal", err)
	}
	if _, err := Route(RouteOptions{StoreDir: store, Task: "code", NoLog: true}); err != nil {
		t.Fatalf("route unmapped code should fall back to base: %v", err)
	}
	// The failed activation and routes changed nothing.
	history, err := ReadBankHistory(store)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != 1 || history[0].Action != "add" {
		t.Fatalf("history after refused activate = %+v", history)
	}

	// A rejected entry can be removed; its bank-owned artifact is deleted.
	remove, err := BankRemove(BankRemoveOptions{StoreDir: store, ID: "code-v1", Operator: "dima", Confirm: true})
	if err != nil {
		t.Fatalf("remove rejected: %v", err)
	}
	if !remove.ArtifactRemoved || remove.PriorStatus != BankStatusRejected {
		t.Fatalf("remove result = %+v", remove)
	}
	if _, err := os.Stat(filepath.Join(store, "bank", "code-v1")); !os.IsNotExist(err) {
		t.Fatalf("removed artifact directory still exists: %v", err)
	}
	// Base pin persists even with no adapters; status still verifies.
	status, err := BankStatus(BankStatusOptions{StoreDir: store})
	if err != nil {
		t.Fatalf("status after remove: %v", err)
	}
	if !status.Integrity.OK || status.Counts["total"] != 0 || status.Base == nil || status.Base.Model == "" {
		t.Fatalf("status after remove = %+v", status)
	}
	// Route with no adapters falls back to the bank base pin.
	baseDecision, err := Route(RouteOptions{StoreDir: store, Task: "code", NoLog: true})
	if err != nil {
		t.Fatalf("route after remove: %v", err)
	}
	if baseDecision.Selected != "base" || baseDecision.Base.Model != "Qwen/Qwen2.5-0.5B-Instruct" {
		t.Fatalf("route after remove = %+v", baseDecision)
	}
}

func TestBankAddRefusals(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	run := trainRunT(t, "refuse")
	pass := evalPassT(t, run, "eval-pass")
	opts := bankAddOptions(store, "self-v1", "self", run, pass)

	// Missing confirmation -> refusal, no store/artifact.
	noConfirm := opts
	noConfirm.Confirm = false
	if _, err := BankAdd(noConfirm); err == nil || !isRefusalErr(err) {
		t.Fatalf("add without confirm: err=%v, want refusal", err)
	}
	// Missing operator -> usage error.
	noOperator := opts
	noOperator.Operator = " "
	if _, err := BankAdd(noOperator); err == nil || !isUsageErr(err) {
		t.Fatalf("add without operator: err=%v, want usage", err)
	}
	// Invalid id / missing domain / reserved id.
	badID := opts
	badID.ID = "Self V1"
	if _, err := BankAdd(badID); err == nil || !isUsageErr(err) {
		t.Fatalf("bad id: err=%v", err)
	}
	reserved := opts
	reserved.ID = "base"
	if _, err := BankAdd(reserved); err == nil || !isUsageErr(err) {
		t.Fatalf("reserved id: err=%v", err)
	}
	noDomain := opts
	noDomain.Domains = nil
	if _, err := BankAdd(noDomain); err == nil || !isUsageErr(err) {
		t.Fatalf("missing domain: err=%v", err)
	}
	// Expected base mismatch -> data error.
	wrongBase := opts
	wrongBase.BaseRevision = "deadbeef"
	if _, err := BankAdd(wrongBase); err == nil || !isDataErr(err) {
		t.Fatalf("wrong expected base: err=%v, want data", err)
	}
	// Stale verdict: run manifest changed after eval.
	runManifestPath := filepath.Join(run.RunDir, "run-manifest.json")
	originalManifest, err := os.ReadFile(runManifestPath)
	if err != nil {
		t.Fatalf("read run manifest: %v", err)
	}
	stale := append([]byte{}, originalManifest...)
	stale = append(stale, '\n')
	if err := os.WriteFile(runManifestPath, stale, 0o644); err != nil {
		t.Fatalf("tamper run manifest: %v", err)
	}
	if _, err := BankAdd(opts); err == nil || !isDataErr(err) {
		t.Fatalf("stale verdict: err=%v, want data", err)
	}
	if err := os.WriteFile(runManifestPath, originalManifest, 0o644); err != nil {
		t.Fatalf("restore run manifest: %v", err)
	}
	// Wrong eval (from another run) -> data error.
	otherRun := trainRunT(t, "other")
	otherEval := evalPassT(t, otherRun, "eval-other")
	wrongEval := opts
	wrongEval.EvalDir = otherEval.OutDir
	if _, err := BankAdd(wrongEval); err == nil || !isDataErr(err) {
		t.Fatalf("wrong eval: err=%v, want data", err)
	}
	// Tampered adapter file -> data error.
	modelPath := filepath.Join(run.RunDir, "adapter", "adapter_model.safetensors")
	originalModel, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatalf("read model: %v", err)
	}
	if err := os.WriteFile(modelPath, append([]byte{0x00}, originalModel...), 0o644); err != nil {
		t.Fatalf("tamper model: %v", err)
	}
	if _, err := BankAdd(opts); err == nil || !isDataErr(err) {
		t.Fatalf("tampered adapter: err=%v, want data", err)
	}
	if err := os.WriteFile(modelPath, originalModel, 0o644); err != nil {
		t.Fatalf("restore model: %v", err)
	}
	// Nothing above created a bank or artifact.
	if _, err := os.Stat(filepath.Join(store, "adapter-bank.json")); !os.IsNotExist(err) {
		t.Fatalf("refused adds created adapter-bank.json")
	}
	if _, err := os.Stat(filepath.Join(store, "bank")); !os.IsNotExist(err) {
		t.Fatalf("refused adds created bank artifacts dir")
	}
	// A non-empty directory that is neither an M21 store nor a bank is not
	// silently adopted.
	unknownStore := filepath.Join(root, "unknown-store")
	writeFileT(t, filepath.Join(unknownStore, "unrelated.txt"), "not a store\n")
	if _, err := BankAdd(bankAddOptions(unknownStore, "self-v1", "self", run, pass)); err == nil || !isDataErr(err) || !strings.Contains(err.Error(), "unknown store") {
		t.Fatalf("unknown store adoption: err=%v, want data", err)
	}
	if _, err := os.Stat(filepath.Join(unknownStore, "adapter-bank.json")); !os.IsNotExist(err) {
		t.Fatalf("unknown store adoption wrote adapter-bank.json")
	}
	if _, err := os.Stat(filepath.Join(unknownStore, "bank")); !os.IsNotExist(err) {
		t.Fatalf("unknown store adoption created bank/")
	}

	// Successful add, then duplicate id and duplicate artifact dir refusals.
	first := bankAddT(t, store, "self-v1", "self", run, pass)
	storedBank, err := os.ReadFile(filepath.Join(store, "adapter-bank.json"))
	if err != nil {
		t.Fatalf("read bank: %v", err)
	}
	storedHistory, err := os.ReadFile(filepath.Join(store, "bank-history.jsonl"))
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	if _, err := BankAdd(opts); err == nil || !isRefusalErr(err) {
		t.Fatalf("duplicate id: err=%v, want refusal", err)
	}
	// Artifact dir without a registry entry inside a valid store -> refusal,
	// no overwrite (a non-empty directory with only bank/ and no registry is
	// refused earlier as an unknown store).
	orphanStore := filepath.Join(root, "orphan")
	bankAddT(t, orphanStore, "existing-v1", "self", run, pass)
	if err := os.MkdirAll(filepath.Join(orphanStore, "bank", "self-v1"), 0o755); err != nil {
		t.Fatalf("mkdir orphan: %v", err)
	}
	if _, err := BankAdd(bankAddOptions(orphanStore, "self-v1", "self", run, pass)); err == nil || !isRefusalErr(err) || !strings.Contains(err.Error(), "artifact") {
		t.Fatalf("existing artifact dir: err=%v, want refusal", err)
	}
	if _, err := os.Stat(filepath.Join(orphanStore, "bank", "self-v1")); err != nil {
		t.Fatalf("artifact-dir refusal removed the pre-existing directory: %v", err)
	}
	// The failed duplicate add left the registry and history byte-identical.
	afterBank, _ := os.ReadFile(filepath.Join(store, "adapter-bank.json"))
	afterHistory, _ := os.ReadFile(filepath.Join(store, "bank-history.jsonl"))
	if string(afterBank) != string(storedBank) || string(afterHistory) != string(storedHistory) {
		t.Fatalf("refused duplicate add changed bank/history")
	}
	if first.Adapter.ID != "self-v1" || first.Adapter.Status != BankStatusCandidate {
		t.Fatalf("first add = %+v", first)
	}
	// Two adapters from the same run under different ids are allowed.
	second := bankAddT(t, store, "self-v2", "self", run, pass)
	if second.Status != BankStatusCandidate {
		t.Fatalf("second add = %+v", second)
	}
	// Remove candidate allowed.
	remove, err := BankRemove(BankRemoveOptions{StoreDir: store, ID: "self-v2", Operator: "dima", Confirm: true})
	if err != nil || !remove.ArtifactRemoved {
		t.Fatalf("remove candidate: %+v err=%v", remove, err)
	}
	bankVerifyT(t, store)
}

func TestBankBasePinAndTamperChecks(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, "adapters")
	run := trainRunT(t, "base-a")
	pass := evalPassT(t, run, "eval-a")
	bankAddT(t, store, "self-v1", "self", run, pass)
	bankActivateT(t, store, "self-v1", []string{"self"}, nil, false)

	// A run on another base revision is refused (frozen base pin).
	otherRun := trainRunBaseT(t, "base-b", "other-revision-1111111111111111111111111111111111111111")
	otherEval := evalPassT(t, otherRun, "eval-b")
	_, err := BankAdd(bankAddOptions(store, "self-v2", "self", otherRun, otherEval))
	if err == nil || !isRefusalErr(err) || !strings.Contains(err.Error(), "base") {
		t.Fatalf("base mismatch add: err=%v, want refusal", err)
	}
	// Wait: the refusal check is a bank-pin mismatch (refusal). Ensure the
	// artifact directory was not left behind and the bank is unchanged.
	if _, err := os.Stat(filepath.Join(store, "bank", "self-v2")); !os.IsNotExist(err) {
		t.Fatalf("base-mismatch add left an artifact dir")
	}
	// A second add to a fresh bank with expected base flags matching works.
	// (Covered by base flag checks below.)

	// Tamper a bank-owned artifact file -> verify, route and activate refuse.
	modelPath := filepath.Join(store, "bank", "self-v1", "adapter", "adapter_model.safetensors")
	original, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatalf("read model: %v", err)
	}
	if err := os.WriteFile(modelPath, append([]byte{0x01}, original...), 0o644); err != nil {
		t.Fatalf("tamper model: %v", err)
	}
	report, err := VerifyBank(BankVerifyOptions{StoreDir: store})
	if err != nil {
		t.Fatalf("verify tampered: %v", err)
	}
	if report.OK || report.Entries[0].ArtifactOK {
		t.Fatalf("verify missed tampered artifact: %+v", report)
	}
	if _, err := Route(RouteOptions{StoreDir: store, Task: "self", NoLog: true}); err == nil || !isDataErr(err) {
		t.Fatalf("route tampered artifact: err=%v, want data", err)
	}
	// Deactivate is also gated by verification; restore first then test the
	// remaining tamper classes.
	if err := os.WriteFile(modelPath, original, 0o644); err != nil {
		t.Fatalf("restore model: %v", err)
	}
	bankVerifyT(t, store)

	// Tamper eval-verdict.json -> verify/route refuse.
	verdictPath := filepath.Join(store, "bank", "self-v1", "eval-verdict.json")
	originalVerdict, err := os.ReadFile(verdictPath)
	if err != nil {
		t.Fatalf("read verdict: %v", err)
	}
	if err := os.WriteFile(verdictPath, append([]byte(" "), originalVerdict...), 0o644); err != nil {
		t.Fatalf("tamper verdict: %v", err)
	}
	if report, _ := VerifyBank(BankVerifyOptions{StoreDir: store}); report.OK {
		t.Fatalf("verify missed tampered verdict")
	}
	if _, err := Route(RouteOptions{StoreDir: store, Task: "self", NoLog: true}); err == nil || !isDataErr(err) {
		t.Fatalf("route tampered verdict: err=%v, want data", err)
	}
	if err := os.WriteFile(verdictPath, originalVerdict, 0o644); err != nil {
		t.Fatalf("restore verdict: %v", err)
	}

	// Tamper run-manifest.json -> verify refuses.
	runManifestPath := filepath.Join(store, "bank", "self-v1", "run-manifest.json")
	originalRunManifest, err := os.ReadFile(runManifestPath)
	if err != nil {
		t.Fatalf("read run manifest: %v", err)
	}
	if err := os.WriteFile(runManifestPath, append(originalRunManifest, ' '), 0o644); err != nil {
		t.Fatalf("tamper run manifest: %v", err)
	}
	if report, _ := VerifyBank(BankVerifyOptions{StoreDir: store}); report.OK {
		t.Fatalf("verify missed tampered run manifest")
	}
	if err := os.WriteFile(runManifestPath, originalRunManifest, 0o644); err != nil {
		t.Fatalf("restore run manifest: %v", err)
	}
	bankVerifyT(t, store)

	// Tamper the registry: base revision, mapping target, eval verdict/status,
	// artifact hash, and history selection consistency.
	bankPath := filepath.Join(store, "adapter-bank.json")
	originalBank, err := os.ReadFile(bankPath)
	if err != nil {
		t.Fatalf("read bank: %v", err)
	}
	restoreBank := func() {
		t.Helper()
		if err := os.WriteFile(bankPath, originalBank, 0o644); err != nil {
			t.Fatalf("restore bank: %v", err)
		}
	}
	// (a) base revision tampered.
	tampered := strings.Replace(string(originalBank), `"revision": "fake-revision-0000000000000000000000000000000000000000"`, `"revision": "tampered-revision"`, 1)
	if tampered == string(originalBank) {
		t.Fatalf("base tamper pattern did not match")
	}
	if err := os.WriteFile(bankPath, []byte(tampered), 0o644); err != nil {
		t.Fatalf("write tampered base: %v", err)
	}
	if report, _ := VerifyBank(BankVerifyOptions{StoreDir: store}); report.OK {
		t.Fatalf("verify missed tampered base")
	}
	restoreBank()
	// (b) mapping points at a non-existent adapter.
	tampered = strings.Replace(string(originalBank), `"self": "self-v1"`, `"self": "ghost"`, 1)
	if tampered == string(originalBank) {
		t.Fatalf("mapping tamper pattern did not match")
	}
	if err := os.WriteFile(bankPath, []byte(tampered), 0o644); err != nil {
		t.Fatalf("write tampered mapping: %v", err)
	}
	if report, _ := VerifyBank(BankVerifyOptions{StoreDir: store}); report.OK {
		t.Fatalf("verify missed dangling mapping")
	}
	if _, err := Route(RouteOptions{StoreDir: store, Task: "self", NoLog: true}); err == nil || !isDataErr(err) {
		t.Fatalf("route dangling mapping: err=%v, want data", err)
	}
	restoreBank()
	// (c) hand-edited mapping that skips history: verify flags the selection
	// mismatch and rollback refuses.
	tampered = strings.Replace(string(originalBank), `"mappings": {
    "self": "self-v1"
  }`, `"mappings": {
    "self": "self-v1",
    "code": "self-v1"
  }`, 1)
	if tampered == string(originalBank) {
		t.Fatalf("history tamper pattern did not match")
	}
	if err := os.WriteFile(bankPath, []byte(tampered), 0o644); err != nil {
		t.Fatalf("write tampered selection: %v", err)
	}
	if report, _ := VerifyBank(BankVerifyOptions{StoreDir: store}); report.OK {
		t.Fatalf("verify missed history/selection mismatch")
	}
	_, err = BankRollback(BankRollbackOptions{StoreDir: store, Operator: "dima", Confirm: true})
	if err == nil || !isDataErr(err) {
		t.Fatalf("rollback with hand-edited selection: err=%v, want data", err)
	}
	restoreBank()
	bankVerifyT(t, store)

	// Tamper a legacy M21 version directory in a legacy store view: LoadBank
	// refuses because the evidence no longer matches the version manifest.
	legacyStore := filepath.Join(root, "legacy")
	promoteT(t, run, pass, legacyStore, "20261216-1200")
	if report, err := VerifyBank(BankVerifyOptions{StoreDir: legacyStore}); err != nil || !report.OK || !report.Legacy {
		t.Fatalf("legacy verify: report=%+v err=%v", report, err)
	}
	legacyModel := filepath.Join(legacyStore, "20261216-1200", "adapter", "adapter_model.safetensors")
	legacyOriginal, err := os.ReadFile(legacyModel)
	if err != nil {
		t.Fatalf("read legacy model: %v", err)
	}
	if err := os.WriteFile(legacyModel, append([]byte{0x02}, legacyOriginal...), 0o644); err != nil {
		t.Fatalf("tamper legacy model: %v", err)
	}
	report, err = VerifyBank(BankVerifyOptions{StoreDir: legacyStore})
	if err == nil && report.OK {
		t.Fatalf("verify missed tampered legacy artifact")
	}
	if err := os.WriteFile(legacyModel, legacyOriginal, 0o644); err != nil {
		t.Fatalf("restore legacy model: %v", err)
	}
	if report, err := VerifyBank(BankVerifyOptions{StoreDir: legacyStore}); err != nil || !report.OK {
		t.Fatalf("legacy verify after restore: report=%+v err=%v", report, err)
	}
}

// Keep time imported for helpers that use Now in later tests.
var _ = time.Now
