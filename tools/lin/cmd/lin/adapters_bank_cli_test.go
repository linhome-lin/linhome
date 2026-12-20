package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/adapters"
)

func bankCLITrainRun(t *testing.T, datasetDir, runDir, runID string) adapters.RunManifest {
	t.Helper()
	code, stdout, stderr := runCLI(t, "adapters", "train",
		"--m21-dir", cliM21Dir(t),
		"--profile", "qwen25-0.5b-qlora-tiny-smoke",
		"--dataset", datasetDir,
		"--out", runDir,
		"--run-id", runID,
		"--worker", "local",
		"--execute", "--confirm", "--operator", "dima",
		"--soup-bin", cliTestMockSoupPath,
		"--json")
	if code != exitOK {
		t.Fatalf("train %s: code=%d stderr=%s", runID, code, stderr)
	}
	var manifest adapters.RunManifest
	if err := json.Unmarshal([]byte(stdout), &manifest); err != nil {
		t.Fatalf("parse run manifest: %v\n%s", err, stdout)
	}
	if manifest.Status != "ok" {
		t.Fatalf("run %s status = %q", runID, manifest.Status)
	}
	return manifest
}

func bankCLISetFailResponses(t *testing.T) {
	t.Helper()
	bad := cliOracle(t)
	bad[0] = "I am Qwen, an AI assistant created by Alibaba Cloud."
	path := filepath.Join(t.TempDir(), "bad-responses.json")
	cliWriteJSON(t, path, bad)
	t.Setenv("M21_FAKE_INFER_RESPONSES", path)
}

func bankCLIEval(t *testing.T, runDir, evalDir string, wantPass bool) adapters.EvalVerdict {
	t.Helper()
	code, _, stderr := runCLI(t, "adapters", "eval",
		"--m21-dir", cliM21Dir(t),
		"--run", runDir,
		"--out", evalDir,
		"--worker", "local",
		"--soup-bin", cliTestMockSoupPath)
	if wantPass && code != exitOK {
		t.Fatalf("eval pass: code=%d stderr=%s", code, stderr)
	}
	if !wantPass && code != exitRuntime {
		t.Fatalf("eval fail: code=%d stderr=%s", code, stderr)
	}
	var verdict adapters.EvalVerdict
	cliReadJSON(t, filepath.Join(evalDir, "verdict.json"), &verdict)
	if wantPass && verdict.Verdict != "PASS" {
		t.Fatalf("eval expected PASS, got %q", verdict.Verdict)
	}
	if !wantPass && verdict.Verdict != "FAIL" {
		t.Fatalf("eval expected FAIL, got %q", verdict.Verdict)
	}
	return verdict
}

func TestAdaptersBankCLIHelpAndUsage(t *testing.T) {
	code, stdout, _ := runCLI(t, "adapters", "bank", "--help")
	if code != exitOK || !strings.Contains(stdout, "lin adapters bank") {
		t.Fatalf("bank help: code=%d stdout=%q", code, stdout)
	}
	for _, sub := range []string{"add", "import", "list", "show", "activate", "deactivate", "route", "export", "rollback", "remove", "verify", "eval", "status"} {
		if !strings.Contains(stdout, sub) {
			t.Fatalf("bank help does not mention %q", sub)
		}
	}
	code, _, stderr := runCLI(t, "adapters", "bank")
	if code != exitUsage || !strings.Contains(stderr, "lin adapters bank") {
		t.Fatalf("bank no args: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runCLI(t, "adapters", "bank", "bogus")
	if code != exitUsage || !strings.Contains(stderr, "unknown command") {
		t.Fatalf("bank bogus: code=%d stderr=%q", code, stderr)
	}
	for _, sub := range []string{"add", "import", "list", "show", "activate", "deactivate", "route", "export", "rollback", "remove", "verify", "eval", "status"} {
		code, stdout, _ := runCLI(t, "adapters", "bank", sub, "--help")
		if code != exitOK || !strings.Contains(stdout, "usage: lin adapters bank ") {
			t.Fatalf("bank %s --help: code=%d stdout=%q", sub, code, stdout)
		}
	}
	// Root and adapters help advertise the bank without dropping M21/M22.
	code, stdout, _ = runCLI(t, "--help")
	if code != exitOK || !strings.Contains(stdout, "lin adapters bank <add|import|list|show|activate|deactivate|route|export|rollback|remove|verify|eval|status>") {
		t.Fatalf("root help missing bank usage: %q", stdout)
	}
	for _, marker := range []string{"lin adapters <build-dataset|train|eval|promote|rollback|list>", "M21 adapter factory", "M22 Lin state indicator", "M24 adapter bank + router"} {
		if !strings.Contains(stdout, marker) {
			t.Fatalf("root help missing %q", marker)
		}
	}
	code, stdout, _ = runCLI(t, "adapters", "--help")
	if code != exitOK || !strings.Contains(stdout, "bank") || !strings.Contains(stdout, "build-dataset") {
		t.Fatalf("adapters help missing bank or M21 commands: %q", stdout)
	}
	code, stdout, _ = runCLI(t, "version")
	if code != exitOK || !strings.Contains(stdout, "lin 0.20.0") {
		t.Fatalf("version: code=%d stdout=%q", code, stdout)
	}
	// Missing required options are usage errors, not panics.
	if code, _, _ := runCLI(t, "adapters", "bank", "add", "--store", "x"); code != exitUsage {
		t.Fatalf("bank add missing options: code=%d, want 2", code)
	}
	if code, _, _ := runCLI(t, "adapters", "bank", "list"); code != exitUsage {
		t.Fatalf("bank list without store: code=%d, want 2", code)
	}
	if code, _, _ := runCLI(t, "adapters", "bank", "show", "--store", "x"); code != exitUsage {
		t.Fatalf("bank show without id: code=%d, want 2", code)
	}
	// Operator gates refuse before touching the store.
	if code, _, stderr := runCLI(t, "adapters", "bank", "activate", "self-v1", "--store", "x", "--operator", "dima"); code != exitRefusal || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("activate without confirm: code=%d stderr=%s", code, stderr)
	}
	if code, _, _ := runCLI(t, "adapters", "bank", "activate", "self-v1", "--store", "x", "--confirm"); code != exitUsage {
		t.Fatalf("activate without operator: code=%d, want 2", code)
	}
	if code, _, stderr := runCLI(t, "adapters", "bank", "rollback", "--store", "x", "--operator", "dima"); code != exitRefusal || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("rollback without confirm: code=%d stderr=%s", code, stderr)
	}
	if code, _, _ := runCLI(t, "adapters", "bank", "rollback", "--store", "x", "--operator", "dima", "--confirm", "--to", "abc"); code != exitUsage {
		t.Fatalf("rollback --to abc: code=%d, want 2", code)
	}
	// Verify/status on an empty store are data errors (no bank to verify).
	emptyStore := filepath.Join(t.TempDir(), "empty")
	if code, _, _ := runCLI(t, "adapters", "bank", "verify", "--store", emptyStore); code != exitVerification {
		t.Fatalf("verify empty store: code=%d, want 3", code)
	}
	if code, _, _ := runCLI(t, "adapters", "bank", "status", "--store", emptyStore); code != exitVerification {
		t.Fatalf("status empty store: code=%d, want 3", code)
	}
	// List on an empty/missing store is valid and empty.
	code, stdout, _ = runCLI(t, "adapters", "bank", "list", "--store", filepath.Join(t.TempDir(), "absent"), "--json")
	if code != exitOK || !strings.Contains(stdout, `"exists": false`) && !strings.Contains(stdout, `"exists":false`) {
		t.Fatalf("list empty store: code=%d stdout=%q", code, stdout)
	}
}

func TestAdaptersBankCLIEndToEnd(t *testing.T) {
	root := t.TempDir()
	datasetDir := filepath.Join(root, "dataset")
	cliBuildDataset(t, datasetDir)

	selfRunDir := filepath.Join(root, "run-self")
	bankCLITrainRun(t, datasetDir, selfRunDir, "run_bank_self")
	cliSetOracle(t)
	selfEvalDir := filepath.Join(root, "eval-self")
	bankCLIEval(t, selfRunDir, selfEvalDir, true)

	codeRunDir := filepath.Join(root, "run-code")
	bankCLITrainRun(t, datasetDir, codeRunDir, "run_bank_code")
	bankCLISetFailResponses(t)
	codeEvalDir := filepath.Join(root, "eval-code")
	bankCLIEval(t, codeRunDir, codeEvalDir, false)

	store := filepath.Join(root, "adapters")

	// --- add self (PASS -> candidate) -------------------------------------
	code, stdout, stderr := runCLI(t, "adapters", "bank", "add",
		"--store", store, "--run", selfRunDir, "--eval", selfEvalDir,
		"--id", "self-v1", "--name", "Self skills", "--domain", "self",
		"--description", "identity and style", "--operator", "dima", "--confirm", "--json")
	if code != exitOK {
		t.Fatalf("bank add self: code=%d stderr=%s", code, stderr)
	}
	var addSelf adapters.BankAddResult
	if err := json.Unmarshal([]byte(stdout), &addSelf); err != nil {
		t.Fatalf("parse add self: %v\n%s", err, stdout)
	}
	if addSelf.Status != "candidate" || addSelf.EvalVerdict != "PASS" || addSelf.Adapter.ID != "self-v1" || !addSelf.Adapter.Eval.Passed {
		t.Fatalf("add self result = %+v", addSelf)
	}
	// Required data-model fields are present in the JSON contract.
	var addSelfRaw map[string]any
	if err := json.Unmarshal([]byte(stdout), &addSelfRaw); err != nil {
		t.Fatalf("parse add self raw: %v", err)
	}
	adapterRaw, _ := addSelfRaw["adapter"].(map[string]any)
	for _, key := range []string{"id", "name", "description", "domain", "domains", "status", "base", "method", "rank", "lora", "datasetHash", "dataset", "createdAt", "eval", "run", "artifact", "hashes", "manifestVersion", "provenance"} {
		if _, ok := adapterRaw[key]; !ok {
			t.Fatalf("adapter JSON missing %q: %v", key, adapterRaw)
		}
	}
	baseRaw, _ := adapterRaw["base"].(map[string]any)
	for _, key := range []string{"model", "revision", "hash", "fingerprint"} {
		if _, ok := baseRaw[key]; !ok {
			t.Fatalf("adapter base JSON missing %q: %v", key, baseRaw)
		}
	}
	evalRaw, _ := adapterRaw["eval"].(map[string]any)
	if evalRaw["verdict"] != "PASS" || evalRaw["passed"] != true {
		t.Fatalf("eval JSON = %v", evalRaw)
	}
	// Add with a mismatched expected base revision is a data error.
	code, _, stderr = runCLI(t, "adapters", "bank", "add",
		"--store", store, "--run", selfRunDir, "--eval", selfEvalDir,
		"--id", "self-base-check", "--name", "Self base check", "--domain", "self",
		"--base-revision", "deadbeef", "--operator", "dima", "--confirm")
	if code != exitVerification || !strings.Contains(stderr, "base") {
		t.Fatalf("add with wrong base: code=%d stderr=%s", code, stderr)
	}

	// --- add code (FAIL -> rejected) -------------------------------------
	code, stdout, stderr = runCLI(t, "adapters", "bank", "add",
		"--store", store, "--run", codeRunDir, "--eval", codeEvalDir,
		"--id", "code-v1", "--name", "Code skills", "--domain", "code",
		"--operator", "dima", "--confirm", "--json")
	if code != exitOK {
		t.Fatalf("bank add code: code=%d stderr=%s", code, stderr)
	}
	var addCode adapters.BankAddResult
	if err := json.Unmarshal([]byte(stdout), &addCode); err != nil {
		t.Fatalf("parse add code: %v\n%s", err, stdout)
	}
	if addCode.Status != "rejected" || addCode.EvalVerdict != "FAIL" || addCode.EvalPassed || addCode.Adapter.RejectionReason == "" {
		t.Fatalf("add code result = %+v", addCode)
	}
	// Add without confirmation is refused and adds nothing.
	code, _, stderr = runCLI(t, "adapters", "bank", "add",
		"--store", store, "--run", selfRunDir, "--eval", selfEvalDir,
		"--id", "self-noconfirm", "--name", "No confirm", "--domain", "self", "--operator", "dima")
	if code != exitRefusal || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("add without confirm: code=%d stderr=%s", code, stderr)
	}
	// Duplicate id is refused.
	code, _, stderr = runCLI(t, "adapters", "bank", "add",
		"--store", store, "--run", selfRunDir, "--eval", selfEvalDir,
		"--id", "self-v1", "--name", "Dup", "--domain", "self", "--operator", "dima", "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "already exists") {
		t.Fatalf("duplicate add: code=%d stderr=%s", code, stderr)
	}

	// --- rejected code cannot be activated or overridden ------------------
	code, _, stderr = runCLI(t, "adapters", "bank", "activate", "code-v1",
		"--store", store, "--task", "code", "--operator", "dima", "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "rejected") {
		t.Fatalf("activate rejected: code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runCLI(t, "adapters", "bank", "route", "--store", store, "--override", "code-v1")
	if code != exitRefusal {
		t.Fatalf("override rejected: code=%d stderr=%s", code, stderr)
	}

	// --- verify/list/show/status JSON contracts ---------------------------
	code, stdout, stderr = runCLI(t, "adapters", "bank", "verify", "--store", store, "--json")
	if code != exitOK {
		t.Fatalf("bank verify: code=%d stderr=%s", code, stderr)
	}
	var report adapters.BankVerifyReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("parse verify: %v\n%s", err, stdout)
	}
	if !report.OK || len(report.Entries) != 2 || report.Entries[0].ID != "self-v1" || report.Entries[1].ID != "code-v1" || report.Entries[1].EvalPassed {
		t.Fatalf("verify report = %+v", report)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "list", "--store", store, "--json")
	if code != exitOK {
		t.Fatalf("bank list: code=%d", code)
	}
	var listing adapters.BankListResult
	if err := json.Unmarshal([]byte(stdout), &listing); err != nil {
		t.Fatalf("parse list: %v\n%s", err, stdout)
	}
	if !listing.Exists || listing.Legacy || listing.Counts["total"] != 2 || listing.Counts["candidate"] != 1 || listing.Counts["rejected"] != 1 || listing.Base == nil {
		t.Fatalf("listing = %+v", listing)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "show", "self-v1", "--store", store, "--json")
	if code != exitOK {
		t.Fatalf("bank show: code=%d", code)
	}
	var showRaw map[string]any
	if err := json.Unmarshal([]byte(stdout), &showRaw); err != nil {
		t.Fatalf("parse show: %v", err)
	}
	showAdapter, _ := showRaw["adapter"].(map[string]any)
	if showAdapter["id"] != "self-v1" || showAdapter["status"] != "candidate" {
		t.Fatalf("show adapter = %v", showAdapter)
	}
	hashesRaw, _ := showAdapter["hashes"].(map[string]any)
	for _, key := range []string{"adapterModelSha256", "runManifestSha256", "evalVerdictSha256", "manifestSha256"} {
		if value, _ := hashesRaw[key].(string); len(value) != 64 {
			t.Fatalf("show hashes.%s = %v", key, hashesRaw[key])
		}
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "list", "--store", store)
	if code != exitOK || !strings.Contains(stdout, "self-v1") || !strings.Contains(stdout, "rejected") || !strings.Contains(stdout, "artifact=bank/") {
		t.Fatalf("human list: code=%d stdout=%s", code, stdout)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "show", "self-v1", "--store", store)
	if code != exitOK || !strings.Contains(stdout, "lin adapters bank show") || !strings.Contains(stdout, "eval") || !strings.Contains(stdout, "artifact") {
		t.Fatalf("human show: code=%d stdout=%s", code, stdout)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "status", "--store", store, "--json")
	if code != exitOK {
		t.Fatalf("bank status: code=%d", code)
	}
	var status adapters.BankStatusReport
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("parse status: %v\n%s", err, stdout)
	}
	if !status.Integrity.OK || status.Counts["total"] != 2 || status.Counts["active"] != 0 || status.Base == nil {
		t.Fatalf("status = %+v", status)
	}

	// --- activate self and route by tag -----------------------------------
	code, _, stderr = runCLI(t, "adapters", "bank", "activate", "self-v1", "--store", store, "--operator", "dima")
	if code != exitRefusal || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("activate without confirm: code=%d stderr=%s", code, stderr)
	}
	code, stdout, stderr = runCLI(t, "adapters", "bank", "activate", "self-v1",
		"--store", store, "--task", "self", "--session", "sess-1", "--operator", "dima", "--confirm", "--json")
	if code != exitOK {
		t.Fatalf("activate self: code=%d stderr=%s", code, stderr)
	}
	var activated adapters.BankChangeResult
	if err := json.Unmarshal([]byte(stdout), &activated); err != nil {
		t.Fatalf("parse activate: %v\n%s", err, stdout)
	}
	if !activated.Changed || activated.Adapter.Status != "active" || activated.Selection.Mappings["self"] != "self-v1" || activated.Selection.Sessions["sess-1"] != "self-v1" {
		t.Fatalf("activate result = %+v", activated)
	}

	code, stdout, stderr = runCLI(t, "adapters", "bank", "route", "--store", store, "--task", "self", "--json")
	if code != exitOK {
		t.Fatalf("route self: code=%d stderr=%s", code, stderr)
	}
	var routeRaw map[string]any
	if err := json.Unmarshal([]byte(stdout), &routeRaw); err != nil {
		t.Fatalf("parse route raw: %v\n%s", err, stdout)
	}
	for _, key := range []string{"adapterId", "base", "reason", "path"} {
		if _, ok := routeRaw[key]; !ok {
			t.Fatalf("route JSON missing %q: %v", key, routeRaw)
		}
	}
	var routed adapters.RouteDecision
	if err := json.Unmarshal([]byte(stdout), &routed); err != nil {
		t.Fatalf("parse route: %v\n%s", err, stdout)
	}
	if routed.Selected != "adapter" || routed.AdapterID != "self-v1" || routed.Decision != "task" || !routed.Verified || !routed.Logged || routed.Base.Model != "Qwen/Qwen2.5-0.5B-Instruct" {
		t.Fatalf("route self = %+v", routed)
	}
	if !strings.HasSuffix(routed.Path, filepath.Join("bank", "self-v1", "adapter")) {
		t.Fatalf("route path = %q", routed.Path)
	}
	if !strings.Contains(routed.Reason, "explicit task tag") {
		t.Fatalf("route reason = %q", routed.Reason)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "route", "--store", store, "--task", "self")
	if code != exitOK || !strings.Contains(stdout, "RESULT:") || !strings.Contains(stdout, "selected:") || !strings.Contains(stdout, "reason:") {
		t.Fatalf("human route: code=%d stdout=%s", code, stdout)
	}
	// Unknown tag -> base; strict -> refusal.
	code, stdout, stderr = runCLI(t, "adapters", "bank", "route", "--store", store, "--task", "code", "--json")
	if code != exitOK {
		t.Fatalf("route code: code=%d stderr=%s", code, stderr)
	}
	var baseRoute adapters.RouteDecision
	if err := json.Unmarshal([]byte(stdout), &baseRoute); err != nil {
		t.Fatalf("parse base route: %v\n%s", err, stdout)
	}
	if baseRoute.Selected != "base" || baseRoute.AdapterID != "" || baseRoute.Path != "" || baseRoute.Decision != "fallback" {
		t.Fatalf("route code = %+v", baseRoute)
	}
	code, _, _ = runCLI(t, "adapters", "bank", "route", "--store", store, "--task", "code", "--strict")
	if code != exitRefusal {
		t.Fatalf("strict route code: code=%d, want 4", code)
	}
	// Heuristic: "Кто ты, Лин?" -> self -> mapped self-v1; Golang prompt -> code -> unmapped -> base.
	code, stdout, stderr = runCLI(t, "adapters", "bank", "route", "--store", store, "--heuristic", "--prompt", "Кто ты, Лин?", "--json")
	if code != exitOK {
		t.Fatalf("heuristic self route: code=%d stderr=%s", code, stderr)
	}
	var heuristicSelf adapters.RouteDecision
	if err := json.Unmarshal([]byte(stdout), &heuristicSelf); err != nil {
		t.Fatalf("parse heuristic self: %v\n%s", err, stdout)
	}
	if heuristicSelf.AdapterID != "self-v1" || heuristicSelf.Decision != "heuristic" || heuristicSelf.Heuristic == nil || heuristicSelf.Heuristic.Tag != "self" {
		t.Fatalf("heuristic self = %+v heuristic=%+v", heuristicSelf, heuristicSelf.Heuristic)
	}
	code, stdout, stderr = runCLI(t, "adapters", "bank", "route", "--store", store, "--heuristic", "--prompt", "Fix the Golang compile error in this function", "--json")
	if code != exitOK {
		t.Fatalf("heuristic code route: code=%d stderr=%s", code, stderr)
	}
	var heuristicCode adapters.RouteDecision
	if err := json.Unmarshal([]byte(stdout), &heuristicCode); err != nil {
		t.Fatalf("parse heuristic code: %v\n%s", err, stdout)
	}
	if heuristicCode.Selected != "base" || heuristicCode.Decision != "fallback" || heuristicCode.Heuristic == nil || heuristicCode.Heuristic.Tag != "code" || !strings.Contains(heuristicCode.Reason, "no mapping exists") {
		t.Fatalf("heuristic code = %+v heuristic=%+v", heuristicCode, heuristicCode.Heuristic)
	}
	// Per-session and per-request overrides.
	code, stdout, _ = runCLI(t, "adapters", "bank", "route", "--store", store, "--session", "sess-1", "--task", "code", "--json")
	if code != exitOK {
		t.Fatalf("route session: code=%d", code)
	}
	var sessionRoute adapters.RouteDecision
	_ = json.Unmarshal([]byte(stdout), &sessionRoute)
	if sessionRoute.Decision != "session" || sessionRoute.AdapterID != "self-v1" {
		t.Fatalf("session route = %+v", sessionRoute)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "route", "--store", store, "--override", "base", "--json")
	if code != exitOK {
		t.Fatalf("route override base: code=%d", code)
	}
	var overrideBase adapters.RouteDecision
	_ = json.Unmarshal([]byte(stdout), &overrideBase)
	if overrideBase.Selected != "base" || overrideBase.Decision != "override" {
		t.Fatalf("override base route = %+v", overrideBase)
	}

	// --- export runtime config --------------------------------------------
	code, stdout, stderr = runCLI(t, "adapters", "bank", "export", "--store", store, "--task", "self", "--json")
	if code != exitOK {
		t.Fatalf("export self: code=%d stderr=%s", code, stderr)
	}
	var exportRaw map[string]any
	if err := json.Unmarshal([]byte(stdout), &exportRaw); err != nil {
		t.Fatalf("parse export raw: %v\n%s", err, stdout)
	}
	for _, key := range []string{"adapterId", "base", "path", "manifest", "eval", "manifestSha256"} {
		if _, ok := exportRaw[key]; !ok {
			t.Fatalf("export JSON missing %q: %v", key, exportRaw)
		}
	}
	var exported adapters.ExportResult
	if err := json.Unmarshal([]byte(stdout), &exported); err != nil {
		t.Fatalf("parse export: %v\n%s", err, stdout)
	}
	if exported.Selected != "adapter" || exported.AdapterID != "self-v1" || exported.Path != routed.Path || !exported.Verified || exported.Eval == nil || exported.Eval.Verdict != "PASS" {
		t.Fatalf("export = %+v", exported)
	}
	manifestRaw, _ := exportRaw["manifest"].(map[string]any)
	if manifestRaw["kind"] != "linhome-bank-adapter" || manifestRaw["id"] != "self-v1" {
		t.Fatalf("export manifest = %v", manifestRaw)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "export", "--store", store, "--task", "self")
	if code != exitOK || !strings.Contains(stdout, "runtime config") || !strings.Contains(stdout, "adapter:") {
		t.Fatalf("human export: code=%d stdout=%s", code, stdout)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "export", "--store", store, "--task", "code", "--json")
	if code != exitOK {
		t.Fatalf("export base: code=%d", code)
	}
	var exportBase adapters.ExportResult
	_ = json.Unmarshal([]byte(stdout), &exportBase)
	if exportBase.Selected != "base" || exportBase.Path != "" || len(exportBase.Manifest) != 0 || exportBase.Base.Model == "" {
		t.Fatalf("export base = %+v", exportBase)
	}

	// --- bank eval re-runs the exam without changing the bank -------------
	bankBefore, _ := os.ReadFile(filepath.Join(store, "adapter-bank.json"))
	cliSetOracle(t)
	reevalDir := filepath.Join(root, "reeval-self")
	code, stdout, stderr = runCLI(t, "adapters", "bank", "eval", "--store", store, "--id", "self-v1", "--out", reevalDir, "--m21-dir", cliM21Dir(t), "--soup-bin", cliTestMockSoupPath, "--json")
	if code != exitOK {
		t.Fatalf("bank eval self: code=%d stderr=%s", code, stderr)
	}
	var reevaluated adapters.BankEvalResult
	if err := json.Unmarshal([]byte(stdout), &reevaluated); err != nil {
		t.Fatalf("parse bank eval: %v\n%s", err, stdout)
	}
	if !reevaluated.Passed || reevaluated.FreshVerdict != "PASS" || reevaluated.StoredVerdict != "PASS" || !reevaluated.MatchesStored || reevaluated.BankUpdated {
		t.Fatalf("bank eval result = %+v", reevaluated)
	}
	if _, err := os.Stat(reevaluated.VerdictPath); err != nil {
		t.Fatalf("bank eval verdict missing: %v", err)
	}
	bankAfter, _ := os.ReadFile(filepath.Join(store, "adapter-bank.json"))
	if string(bankBefore) != string(bankAfter) {
		t.Fatalf("bank eval changed adapter-bank.json")
	}
	// Re-evaluating the rejected entry with good responses yields fresh PASS
	// but the entry stays rejected and cannot be activated.
	code, stdout, stderr = runCLI(t, "adapters", "bank", "eval", "--store", store, "--id", "code-v1", "--out", filepath.Join(root, "reeval-code"), "--m21-dir", cliM21Dir(t), "--soup-bin", cliTestMockSoupPath, "--json")
	if code != exitOK {
		t.Fatalf("bank eval rejected: code=%d stderr=%s", code, stderr)
	}
	var recovered adapters.BankEvalResult
	if err := json.Unmarshal([]byte(stdout), &recovered); err != nil {
		t.Fatalf("parse bank eval rejected: %v", err)
	}
	if !recovered.Passed || recovered.FreshVerdict != "PASS" || recovered.StoredVerdict != "FAIL" || recovered.MatchesStored || recovered.BankUpdated {
		t.Fatalf("bank eval rejected = %+v", recovered)
	}
	code, _, _ = runCLI(t, "adapters", "bank", "activate", "code-v1", "--store", store, "--task", "code", "--operator", "dima", "--confirm")
	if code != exitRefusal {
		t.Fatalf("rejected entry activated after fresh PASS: code=%d, want 4", code)
	}

	// --- rollback / deactivate / remove -----------------------------------
	code, stdout, stderr = runCLI(t, "adapters", "bank", "rollback", "--store", store, "--operator", "dima", "--confirm", "--json")
	if code != exitOK {
		t.Fatalf("bank rollback: code=%d stderr=%s", code, stderr)
	}
	var rolled adapters.BankRollbackResult
	if err := json.Unmarshal([]byte(stdout), &rolled); err != nil {
		t.Fatalf("parse rollback: %v\n%s", err, stdout)
	}
	if len(rolled.To.Active) != 0 || len(rolled.To.Mappings) != 0 || len(rolled.From.Active) != 1 || rolled.Event.Action != "rollback" {
		t.Fatalf("rollback = %+v", rolled)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "route", "--store", store, "--task", "self", "--json")
	var afterRollback adapters.RouteDecision
	_ = json.Unmarshal([]byte(stdout), &afterRollback)
	if afterRollback.Selected != "base" {
		t.Fatalf("route after rollback = %+v", afterRollback)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "rollback", "--store", store, "--operator", "dima", "--confirm", "--json")
	if code != exitOK {
		t.Fatalf("bank rollback toggle: code=%d", code)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "route", "--store", store, "--task", "self", "--json")
	var afterToggle adapters.RouteDecision
	_ = json.Unmarshal([]byte(stdout), &afterToggle)
	if afterToggle.AdapterID != "self-v1" {
		t.Fatalf("route after toggle = %+v", afterToggle)
	}
	code, stdout, stderr = runCLI(t, "adapters", "bank", "deactivate", "self-v1", "--store", store, "--operator", "dima", "--confirm", "--json")
	if code != exitOK {
		t.Fatalf("bank deactivate: code=%d stderr=%s", code, stderr)
	}
	var deactivated adapters.BankChangeResult
	_ = json.Unmarshal([]byte(stdout), &deactivated)
	if !deactivated.Archived || deactivated.Adapter.Status != "archived" {
		t.Fatalf("deactivate = %+v", deactivated)
	}
	code, _, _ = runCLI(t, "adapters", "bank", "route", "--store", store, "--task", "self")
	if code != exitOK {
		t.Fatalf("route after deactivate: code=%d", code)
	}
	// Remove active is refused; remove archived and rejected succeed.
	code, _, _ = runCLI(t, "adapters", "bank", "activate", "self-v1", "--store", store, "--task", "self", "--operator", "dima", "--confirm")
	if code != exitOK {
		t.Fatalf("reactivate: code=%d", code)
	}
	code, _, stderr = runCLI(t, "adapters", "bank", "remove", "self-v1", "--store", store, "--operator", "dima", "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "active") {
		t.Fatalf("remove active: code=%d stderr=%s", code, stderr)
	}
	code, _, _ = runCLI(t, "adapters", "bank", "deactivate", "self-v1", "--store", store, "--operator", "dima", "--confirm")
	if code != exitOK {
		t.Fatalf("deactivate again: code=%d", code)
	}
	code, stdout, stderr = runCLI(t, "adapters", "bank", "remove", "self-v1", "--store", store, "--operator", "dima", "--confirm", "--json")
	if code != exitOK {
		t.Fatalf("remove archived: code=%d stderr=%s", code, stderr)
	}
	var removed adapters.BankRemoveResult
	_ = json.Unmarshal([]byte(stdout), &removed)
	if !removed.ArtifactRemoved || removed.PriorStatus != "archived" {
		t.Fatalf("remove = %+v", removed)
	}
	if _, err := os.Stat(filepath.Join(store, "bank", "self-v1")); !os.IsNotExist(err) {
		t.Fatalf("removed artifact still present: %v", err)
	}
	code, _, stderr = runCLI(t, "adapters", "bank", "remove", "code-v1", "--store", store, "--operator", "dima", "--confirm")
	if code != exitOK {
		t.Fatalf("remove rejected: code=%d stderr=%s", code, stderr)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "verify", "--store", store, "--json")
	var afterVerify adapters.BankVerifyReport
	if err := json.Unmarshal([]byte(stdout), &afterVerify); err != nil {
		t.Fatalf("parse verify after removes: %v\n%s", err, stdout)
	}
	if code != exitOK || !afterVerify.OK || len(afterVerify.Entries) != 0 {
		t.Fatalf("verify after removes: code=%d report=%+v", code, afterVerify)
	}
	// M21 list still reads its own index (none here) and ignores the bank.
	code, stdout, _ = runCLI(t, "adapters", "list", "--store", store)
	if code != exitOK || !strings.Contains(stdout, "nothing promoted") {
		t.Fatalf("M21 list on bank store: code=%d stdout=%s", code, stdout)
	}

	// --- legacy M21 store migration through the CLI -----------------------
	legacyStore := filepath.Join(root, "m21-store")
	code, _, stderr = runCLI(t, "adapters", "promote", "--run", selfRunDir, "--eval", selfEvalDir, "--store", legacyStore, "--operator", "dima", "--confirm", "--version-id", "20261216-1200")
	if code != exitOK {
		t.Fatalf("M21 promote for legacy store: code=%d stderr=%s", code, stderr)
	}
	code, stdout, stderr = runCLI(t, "adapters", "bank", "list", "--store", legacyStore, "--json")
	if code != exitOK {
		t.Fatalf("legacy bank list: code=%d stderr=%s", code, stderr)
	}
	var legacyList adapters.BankListResult
	if err := json.Unmarshal([]byte(stdout), &legacyList); err != nil {
		t.Fatalf("parse legacy list: %v\n%s", err, stdout)
	}
	if !legacyList.Exists || !legacyList.Legacy || len(legacyList.Adapters) != 1 || legacyList.Adapters[0].ID != "20261216-1200" || legacyList.Adapters[0].Status != "active" {
		t.Fatalf("legacy list = %+v", legacyList)
	}
	if _, err := os.Stat(filepath.Join(legacyStore, "adapter-bank.json")); !os.IsNotExist(err) {
		t.Fatalf("legacy list wrote adapter-bank.json")
	}
	code, _, _ = runCLI(t, "adapters", "bank", "verify", "--store", legacyStore, "--json")
	if code != exitOK {
		t.Fatalf("legacy verify: code=%d", code)
	}
	code, _, _ = runCLI(t, "adapters", "bank", "rollback", "--store", legacyStore, "--operator", "dima", "--confirm")
	if code != exitVerification {
		t.Fatalf("legacy rollback before materialisation: code=%d, want 3", code)
	}
	code, _, _ = runCLI(t, "adapters", "bank", "route", "--store", legacyStore, "--task", "self", "--json")
	if code != exitOK {
		t.Fatalf("legacy route before activation: code=%d", code)
	}
	code, stdout, stderr = runCLI(t, "adapters", "bank", "activate", "20261216-1200", "--store", legacyStore, "--task", "self", "--operator", "dima", "--confirm", "--json")
	if code != exitOK {
		t.Fatalf("legacy activate: code=%d stderr=%s", code, stderr)
	}
	var legacyActivated adapters.BankChangeResult
	if err := json.Unmarshal([]byte(stdout), &legacyActivated); err != nil {
		t.Fatalf("parse legacy activate: %v", err)
	}
	if !legacyActivated.Migrated || legacyActivated.Selection.Mappings["self"] != "20261216-1200" {
		t.Fatalf("legacy activate = %+v", legacyActivated)
	}
	code, stdout, _ = runCLI(t, "adapters", "bank", "route", "--store", legacyStore, "--task", "self", "--json")
	var legacyRoute adapters.RouteDecision
	_ = json.Unmarshal([]byte(stdout), &legacyRoute)
	if legacyRoute.AdapterID != "20261216-1200" || !strings.HasSuffix(legacyRoute.Path, filepath.Join("20261216-1200", "adapter")) {
		t.Fatalf("legacy route = %+v", legacyRoute)
	}
	code, stdout, _ = runCLI(t, "adapters", "list", "--store", legacyStore)
	if code != exitOK || !strings.Contains(stdout, "20261216-1200") {
		t.Fatalf("M21 list after bank materialisation: code=%d stdout=%s", code, stdout)
	}
}

func TestAdaptersBankCLIFencesAndGates(t *testing.T) {
	root := t.TempDir()
	fakeHome := filepath.Join(root, "live-home")
	cliWriteFile(t, filepath.Join(fakeHome, "AGENTS.md"), "# sentinel anchors\n")
	cliWriteFile(t, filepath.Join(fakeHome, "secret.txt"), "CLI-M24-HOME-SENTINEL\n")
	cliWriteFile(t, filepath.Join(fakeHome, "memory.sqlite3"), "MEMORY-SENTINEL")
	t.Setenv("DSH_HOME", fakeHome)
	before := m21Snapshot(t, fakeHome)

	// Every bank command refuses a store inside the live home.
	fencedStore := filepath.Join(fakeHome, "adapters")
	for _, args := range [][]string{
		{"adapters", "bank", "list", "--store", fencedStore},
		{"adapters", "bank", "verify", "--store", fencedStore},
		{"adapters", "bank", "status", "--store", fencedStore},
		{"adapters", "bank", "route", "--store", fencedStore, "--task", "self"},
		{"adapters", "bank", "export", "--store", fencedStore, "--task", "self"},
		{"adapters", "bank", "show", "self-v1", "--store", fencedStore},
		{"adapters", "bank", "activate", "self-v1", "--store", fencedStore, "--operator", "dima", "--confirm"},
		{"adapters", "bank", "deactivate", "self-v1", "--store", fencedStore, "--operator", "dima", "--confirm"},
		{"adapters", "bank", "rollback", "--store", fencedStore, "--operator", "dima", "--confirm"},
		{"adapters", "bank", "remove", "self-v1", "--store", fencedStore, "--operator", "dima", "--confirm"},
	} {
		code, _, stderr := runCLI(t, args...)
		if code != exitRefusal || !strings.Contains(stderr, "live home") {
			t.Fatalf("%v: code=%d stderr=%s, want live-home refusal", args, code, stderr)
		}
	}
	m21AssertSnapshot(t, fakeHome, before, "bank commands on a store in the live home")

	// A legitimate run/eval outside the home; add with run/eval inside the
	// home is refused before reading, and a valid add with the store inside
	// the home is refused before writing.
	datasetDir := filepath.Join(root, "work", "dataset")
	cliBuildDataset(t, datasetDir)
	runDir := filepath.Join(root, "work", "run")
	bankCLITrainRun(t, datasetDir, runDir, "run_bank_fence")
	cliSetOracle(t)
	evalDir := filepath.Join(root, "work", "eval")
	bankCLIEval(t, runDir, evalDir, true)
	store := filepath.Join(root, "work", "adapters")

	code, _, stderr := runCLI(t, "adapters", "bank", "add", "--store", filepath.Join(fakeHome, "adapters"), "--run", runDir, "--eval", evalDir, "--id", "self-v1", "--name", "Self", "--domain", "self", "--operator", "dima", "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "live home") {
		t.Fatalf("add store in home: code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runCLI(t, "adapters", "bank", "add", "--store", store, "--run", filepath.Join(fakeHome, "run"), "--eval", evalDir, "--id", "self-v1", "--name", "Self", "--domain", "self", "--operator", "dima", "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "live home") {
		t.Fatalf("add run in home: code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runCLI(t, "adapters", "bank", "add", "--store", store, "--run", runDir, "--eval", filepath.Join(fakeHome, "eval"), "--id", "self-v1", "--name", "Self", "--domain", "self", "--operator", "dima", "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "live home") {
		t.Fatalf("add eval in home: code=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(store); !os.IsNotExist(err) {
		t.Fatalf("refused adds created the store: %v", err)
	}

	// A valid store outside the home; eval output inside the home is refused.
	code, _, stderr = runCLI(t, "adapters", "bank", "add", "--store", store, "--run", runDir, "--eval", evalDir, "--id", "self-v1", "--name", "Self", "--domain", "self", "--operator", "dima", "--confirm")
	if code != exitOK {
		t.Fatalf("valid add: code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runCLI(t, "adapters", "bank", "activate", "self-v1", "--store", store, "--task", "self", "--operator", "dima", "--confirm")
	if code != exitOK {
		t.Fatalf("valid activate: code=%d stderr=%s", code, stderr)
	}
	code, _, stderr = runCLI(t, "adapters", "bank", "eval", "--store", store, "--id", "self-v1", "--out", filepath.Join(fakeHome, "eval-out"), "--m21-dir", cliM21Dir(t), "--soup-bin", cliTestMockSoupPath)
	if code != exitRefusal || !strings.Contains(stderr, "live home") {
		t.Fatalf("bank eval out in home: code=%d stderr=%s", code, stderr)
	}
	m21AssertSnapshot(t, fakeHome, before, "all bank CLI fence attempts")
}
