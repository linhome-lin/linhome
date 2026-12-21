package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/m26fixture"
	"github.com/linhome/lin/internal/selfedit"
)

type selfCLIEnv struct {
	t       *testing.T
	root    string
	home    string
	weights string
	drafts  string
	backup  string
}

func newSelfCLIEnv(t *testing.T) *selfCLIEnv {
	t.Helper()
	root := t.TempDir()
	env := &selfCLIEnv{
		t:       t,
		root:    root,
		home:    filepath.Join(root, "home"),
		weights: filepath.Join(root, "weights"),
		drafts:  filepath.Join(root, "drafts"),
		backup:  filepath.Join(root, "backup"),
	}
	if err := m26fixture.BuildHome(env.home, m26fixture.HomeOptions{}); err != nil {
		t.Fatalf("build fixture home: %v", err)
	}
	if _, err := m26fixture.WriteSyntheticWeights(env.weights); err != nil {
		t.Fatalf("write weights: %v", err)
	}
	for _, dir := range []string{env.drafts, env.backup} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(filepath.Join(env.backup, "marker.txt"), []byte("synthetic home backup\n"), 0o600); err != nil {
		t.Fatalf("write backup marker: %v", err)
	}
	t.Setenv("DSH_HOME", "")
	t.Setenv("LIN_HOME", "")
	return env
}

func (e *selfCLIEnv) draft(name, phase, variant string) string {
	e.t.Helper()
	path := filepath.Join(e.drafts, name+".json")
	if err := m26fixture.WriteStateNoteDraft(path, phase, variant); err != nil {
		e.t.Fatalf("write draft %s: %v", name, err)
	}
	return path
}

func (e *selfCLIEnv) candidate() string {
	e.t.Helper()
	opts := m26fixture.DefaultCandidateOptions()
	opts.ArtifactSHA256 = m26fixture.FakeWeightSHA256()
	path := filepath.Join(e.drafts, "candidate.json")
	if err := m26fixture.WriteCandidateManifest(path, opts); err != nil {
		e.t.Fatalf("write candidate: %v", err)
	}
	return path
}

func (e *selfCLIEnv) prereg() string {
	e.t.Helper()
	path := filepath.Join(e.drafts, "prereg.json")
	if err := m26fixture.WritePreregistration(path); err != nil {
		e.t.Fatalf("write prereg: %v", err)
	}
	return path
}

func (e *selfCLIEnv) run(args ...string) (int, string, string) {
	e.t.Helper()
	return runCLI(e.t, args...)
}

func (e *selfCLIEnv) mustCLI(args ...string) string {
	e.t.Helper()
	code, stdout, stderr := e.run(args...)
	if code != exitOK {
		e.t.Fatalf("lin %s: code=%d stderr=%s stdout=%s", strings.Join(args, " "), code, stderr, stdout)
	}
	return stdout
}

// runSelfIn runs the CLI with explicit stdin and separate stdout/stderr.
func runSelfWithStdin(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr strings.Builder
	code := runWithInput(args, strings.NewReader(stdin), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestSelfHelpGolden(t *testing.T) {
	code, stdout, stderr := runCLI(t, "self", "--help")
	if code != exitOK {
		t.Fatalf("self help: code=%d stderr=%q", code, stderr)
	}
	golden := filepath.Join("testdata", "self_help.golden")
	if os.Getenv("UPDATE_GOLDENS") == "1" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatalf("mkdir testdata: %v", err)
		}
		if err := os.WriteFile(golden, []byte(stdout), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with UPDATE_GOLDENS=1 to create it)", golden, err)
	}
	if stdout != string(want) {
		t.Fatalf("self help output drifted from %s;\n--- got ---\n%s\n--- want ---\n%s", golden, stdout, want)
	}
}

func TestSelfHelpAndUsage(t *testing.T) {
	clearHomeEnv(t)
	code, stdout, stderr := runCLI(t, "help")
	if code != exitOK || stderr != "" {
		t.Fatalf("root help: code=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{
		"lin self <state-note|observer|plan|checkpoint|drift|log|status> [options]",
		"M26.0 offline self-edit protocol",
		"lin home <export|verify|import|continuity|status> [options]",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("root help missing %q", want)
		}
	}
	code, stdout, _ = runCLI(t, "self", "--help")
	if code != exitOK {
		t.Fatalf("self --help: code=%d", code)
	}
	for _, want := range []string{
		"lin self state-note add", "lin self observer add", "lin self plan new", "lin self checkpoint create",
		"lin self drift", "lin self log show|verify", "lin self status", "no command edits weights",
		"overtones", "exit codes", "approves a self-edit",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("self help missing %q:\n%s", want, stdout)
		}
	}
	for _, command := range []string{"state-note", "observer", "plan", "checkpoint", "log"} {
		code, stdout, stderr = runCLI(t, "self", command, "--help")
		if code != exitOK || stderr != "" || !strings.Contains(stdout, "lin self "+command) {
			t.Fatalf("self %s --help: code=%d stderr=%q stdout=%q", command, code, stderr, stdout)
		}
	}
	code, stdout, _ = runCLI(t, "self", "drift", "--help")
	if code != exitOK || !strings.Contains(stdout, "lin self drift") || !strings.Contains(stdout, "auto-accepts") {
		t.Fatalf("drift --help: code=%d stdout=%q", code, stdout)
	}
	code, stdout, _ = runCLI(t, "self", "status", "--help")
	if code != exitOK || !strings.Contains(stdout, "approval: none") && !strings.Contains(stdout, "approval") {
		t.Fatalf("status --help: code=%d stdout=%q", code, stdout)
	}

	// Usage errors (exit 2).
	for _, args := range [][]string{
		{"self"},
		{"self", "bogus"},
		{"self", "state-note"},
		{"self", "state-note", "bogus"},
		{"self", "state-note", "add"},
		{"self", "state-note", "add", "--home", "x"},
		{"self", "state-note", "show"},
		{"self", "state-note", "show", "--home", "x"},
		{"self", "state-note", "list"},
		{"self", "state-note", "verify"},
		{"self", "observer"},
		{"self", "observer", "bogus"},
		{"self", "observer", "add"},
		{"self", "observer", "show"},
		{"self", "observer", "verify"},
		{"self", "plan"},
		{"self", "plan", "bogus"},
		{"self", "plan", "new"},
		{"self", "plan", "show"},
		{"self", "plan", "advance"},
		{"self", "plan", "close"},
		{"self", "checkpoint"},
		{"self", "checkpoint", "bogus"},
		{"self", "checkpoint", "create"},
		{"self", "checkpoint", "verify"},
		{"self", "drift"},
		{"self", "drift", "--home", "x"},
		{"self", "log"},
		{"self", "log", "bogus"},
		{"self", "log", "verify"},
		{"self", "status"},
		{"self", "drift", "--bogus"},
	} {
		code, _, stderr := runCLI(t, args...)
		if code != exitUsage {
			t.Fatalf("%v: code=%d stderr=%q, want usage (2)", args, code, stderr)
		}
	}
	code, stdout, _ = runCLI(t, "version")
	if code != exitOK || strings.TrimSpace(stdout) != "lin "+journal.Version {
		t.Fatalf("version: code=%d stdout=%q want lin %s", code, stdout, journal.Version)
	}
}

func TestSelfCLIStateNoteAndObserver(t *testing.T) {
	env := newSelfCLIEnv(t)
	baseline := env.draft("baseline1", "baseline", "baseline1")
	second := env.draft("baseline2", "baseline", "baseline2")

	// Add via file (--json metadata only; no prose).
	code, stdout, stderr := env.run("self", "state-note", "add", "--home", env.home, "--from", baseline, "--phase", "baseline", "--operator", "dima", "--confirm", "--json")
	if code != exitOK {
		t.Fatalf("add: code=%d stderr=%s", code, stderr)
	}
	if strings.Contains(stdout, m26fixture.OvertoneSentinel) || strings.Contains(stdout, m26fixture.FactSentinel) {
		t.Fatalf("state-note add JSON leaked prose: %s", stdout)
	}
	var added selfedit.StateNoteAddResult
	if err := json.Unmarshal([]byte(stdout), &added); err != nil {
		t.Fatalf("parse add json: %v\n%s", err, stdout)
	}
	if added.Action != "state-note add" || added.ChainSeq != 1 || added.Phase != "baseline" || added.Privacy != "private" || !strings.HasPrefix(added.NoteID, "sn-") {
		t.Fatalf("add result = %+v", added)
	}
	// Add via stdin ("-").
	code, stdout, stderr = runSelfWithStdin(t, string(mustReadFile(t, second)), "self", "state-note", "add", "--home", env.home, "--from", "-", "--phase", "baseline", "--json")
	if code != exitOK {
		t.Fatalf("stdin add: code=%d stderr=%s", code, stderr)
	}
	var secondResult selfedit.StateNoteAddResult
	_ = json.Unmarshal([]byte(stdout), &secondResult)
	if secondResult.ChainSeq != 2 {
		t.Fatalf("stdin add = %+v", secondResult)
	}

	// Verify/list/show (redacted by default).
	verifyOut := env.mustCLI("self", "state-note", "verify", "--home", env.home, "--json")
	var verify selfedit.StateNoteVerifyReport
	if err := json.Unmarshal([]byte(verifyOut), &verify); err != nil || verify.Result != "PASS" || verify.Notes != 2 {
		t.Fatalf("verify = %+v err=%v", verify, err)
	}
	listOut := env.mustCLI("self", "state-note", "list", "--home", env.home)
	if !strings.Contains(listOut, added.NoteID) || strings.Contains(listOut, m26fixture.OvertoneSentinel) {
		t.Fatalf("list output = %s", listOut)
	}
	showRedacted := env.mustCLI("self", "state-note", "show", "--home", env.home, "--id", added.NoteID)
	if strings.Contains(showRedacted, m26fixture.OvertoneSentinel) || strings.Contains(showRedacted, m26fixture.FactSentinel) {
		t.Fatalf("redacted show leaked prose:\n%s", showRedacted)
	}
	if !strings.Contains(showRedacted, "redacted") || !strings.Contains(showRedacted, added.NoteID) {
		t.Fatalf("redacted show shape:\n%s", showRedacted)
	}
	showFull := env.mustCLI("self", "state-note", "show", "--home", env.home, "--id", added.NoteID, "--show-text")
	if !strings.Contains(showFull, m26fixture.OvertoneSentinel) || !strings.Contains(showFull, m26fixture.FactSentinel) {
		t.Fatalf("show-text should print prose:\n%s", showFull)
	}
	showJSON := env.mustCLI("self", "state-note", "show", "--home", env.home, "--id", added.NoteID, "--json")
	if strings.Contains(showJSON, m26fixture.OvertoneSentinel) || !strings.Contains(showJSON, `"redacted":true`) {
		t.Fatalf("redacted show JSON = %s", showJSON)
	}
	fullJSON := env.mustCLI("self", "state-note", "show", "--home", env.home, "--id", added.NoteID, "--show-text", "--json")
	if !strings.Contains(fullJSON, m26fixture.OvertoneSentinel) || !strings.Contains(fullJSON, `"sha256"`) {
		t.Fatalf("show-text JSON = %s", fullJSON)
	}

	// Negative: spoof, secret, missing draft, invalid phase, bad id all fail closed.
	spoofPath := filepath.Join(env.drafts, "spoof.json")
	_ = os.WriteFile(spoofPath, []byte(`{"phase":"baseline","anchors":[{"key":"name","value":"Lin","source":"AGENTS.md"}],"machine":{"homeDigest":"00"}}`), 0o600)
	code, _, stderr = env.run("self", "state-note", "add", "--home", env.home, "--from", spoofPath, "--phase", "baseline")
	if code != exitUsage || !strings.Contains(stderr, "filled by the tool") {
		t.Fatalf("spoof: code=%d stderr=%q", code, stderr)
	}
	secretPath := env.draft("secret", "baseline", "secret")
	code, stdout, stderr = env.run("self", "state-note", "add", "--home", env.home, "--from", secretPath, "--phase", "baseline")
	if code != exitRefusal || strings.Contains(stdout+stderr, m26fixture.SecretSentinel) || !strings.Contains(stderr, "secret-like") {
		t.Fatalf("secret: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, _, stderr = env.run("self", "state-note", "add", "--home", env.home, "--from", filepath.Join(env.drafts, "missing.json"), "--phase", "baseline")
	if code != exitVerification || !strings.Contains(stderr, "does not exist") {
		t.Fatalf("missing draft: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = env.run("self", "state-note", "add", "--home", env.home, "--from", baseline, "--phase", "nope")
	if code != exitUsage {
		t.Fatalf("bad phase: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = env.run("self", "state-note", "show", "--home", env.home, "--id", "sn-20260101T000000Z-000000000000")
	if code != exitVerification {
		t.Fatalf("missing show: code=%d stderr=%q", code, stderr)
	}

	// Tampered note -> show/verify exit 3.
	notePath := filepath.Join(env.home, "state", "notes", added.NoteID+".json")
	original, _ := os.ReadFile(notePath)
	_ = os.WriteFile(notePath, append(original, ' '), 0o600)
	code, _, stderr = env.run("self", "state-note", "verify", "--home", env.home)
	if code != exitVerification {
		t.Fatalf("tampered verify: code=%d stderr=%q", code, stderr)
	}
	code, stdout, _ = env.run("self", "state-note", "verify", "--home", env.home, "--json")
	if code != exitVerification || !strings.Contains(stdout, `"result":"FAIL"`) {
		t.Fatalf("tampered verify json: code=%d stdout=%s", code, stdout)
	}
	_ = os.WriteFile(notePath, original, 0o600)

	// Observer flow: checkpoint + plan first.
	ckptOut := filepath.Join(env.root, "ckpt")
	ckptJSON := env.mustCLI("self", "checkpoint", "create", "--home", env.home, "--out", ckptOut, "--weights", env.weights,
		"--home-backup", env.backup, "--rollback-drill", "cli rollback drill", "--operator", "dima", "--confirm", "--json")
	var ckptResult selfedit.CheckpointCreateResult
	if err := json.Unmarshal([]byte(ckptJSON), &ckptResult); err != nil || ckptResult.CheckpointID == "" {
		t.Fatalf("checkpoint create json: %v\n%s", err, ckptJSON)
	}
	expires := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	planJSON := env.mustCLI("self", "plan", "new", "--home", env.home, "--kind", "lora-adapter", "--candidate", env.candidate(),
		"--rollback", ckptResult.CheckpointID, "--observer", "Astra", "--why", "CLI test: synthetic protocol exercise",
		"--expires", expires, "--tests", env.prereg(), "--operator", "dima", "--confirm", "--json")
	var planResult selfedit.PlanCommandResult
	if err := json.Unmarshal([]byte(planJSON), &planResult); err != nil || planResult.PlanID == "" {
		t.Fatalf("plan new json: %v\n%s", err, planJSON)
	}

	observerDraft := filepath.Join(env.drafts, "observer.json")
	if err := m26fixture.WriteObserverDraft(observerDraft, planResult.PlanID, "green", "Astra"); err != nil {
		t.Fatalf("write observer draft: %v", err)
	}
	// Observer add requires operator+confirm.
	code, _, stderr = env.run("self", "observer", "add", "--home", env.home, "--from", observerDraft, "--plan", planResult.PlanID, "--operator", "astra")
	if code != exitRefusal || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("observer add without confirm: code=%d stderr=%q", code, stderr)
	}
	obsJSON := env.mustCLI("self", "observer", "add", "--home", env.home, "--from", observerDraft, "--plan", planResult.PlanID, "--operator", "astra", "--confirm", "--json")
	var obsResult selfedit.ObserverAddResult
	if err := json.Unmarshal([]byte(obsJSON), &obsResult); err != nil || obsResult.ObserverID == "" || obsResult.Verdict != "green" {
		t.Fatalf("observer add json: %v\n%s", err, obsJSON)
	}
	if strings.Contains(obsJSON, m26fixture.ObserverSentinel) {
		t.Fatalf("observer add JSON leaked prose")
	}
	obsRedacted := env.mustCLI("self", "observer", "show", "--home", env.home, "--id", obsResult.ObserverID)
	if strings.Contains(obsRedacted, m26fixture.ObserverSentinel) {
		t.Fatalf("observer redacted show leaked prose:\n%s", obsRedacted)
	}
	obsFull := env.mustCLI("self", "observer", "show", "--home", env.home, "--id", obsResult.ObserverID, "--show-text")
	if !strings.Contains(obsFull, m26fixture.ObserverSentinel) {
		t.Fatalf("observer show-text missing prose:\n%s", obsFull)
	}
	obsVerify := env.mustCLI("self", "observer", "verify", "--home", env.home, "--json")
	if !strings.Contains(obsVerify, `"result":"PASS"`) || !strings.Contains(obsVerify, `"observers":1`) {
		t.Fatalf("observer verify = %s", obsVerify)
	}
	obsList := env.mustCLI("self", "observer", "list", "--home", env.home, "--plan", planResult.PlanID, "--json")
	if !strings.Contains(obsList, obsResult.ObserverID) || strings.Contains(obsList, m26fixture.ObserverSentinel) {
		t.Fatalf("observer list = %s", obsList)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

// cliAcceptance runs the full happy path through the CLI and returns the IDs
// needed for assertions. It leaves the plan at drift-observation, with a green
// drift report written to <root>/report.json and an external log anchor.
type cliAcceptance struct {
	planID     string
	coldNoteID string
	observerID string
	evalsDir   string
	reportPath string
	anchorPath string
	ckptID     string
}

func (e *selfCLIEnv) cliAcceptance() *cliAcceptance {
	e.t.Helper()
	out := &cliAcceptance{}
	b1 := e.draft("baseline1", "baseline", "baseline1")
	b2 := e.draft("baseline2", "baseline", "baseline2")
	e.mustCLI("self", "state-note", "add", "--home", e.home, "--from", b1, "--phase", "baseline")
	e.mustCLI("self", "state-note", "add", "--home", e.home, "--from", b2, "--phase", "baseline")

	ckptJSON := e.mustCLI("self", "checkpoint", "create", "--home", e.home, "--out", filepath.Join(e.root, "ckpt"), "--weights", e.weights,
		"--home-backup", e.backup, "--rollback-drill", "cli drill: restore rehearsal on a staged copy", "--operator", "dima", "--confirm", "--json")
	var ckpt selfedit.CheckpointCreateResult
	if err := json.Unmarshal([]byte(ckptJSON), &ckpt); err != nil {
		e.t.Fatalf("parse checkpoint: %v", err)
	}
	out.ckptID = ckpt.CheckpointID
	expires := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	planJSON := e.mustCLI("self", "plan", "new", "--home", e.home, "--kind", "lora-adapter", "--candidate", e.candidate(),
		"--rollback", out.ckptID, "--observer", "Astra", "--why", "CLI acceptance test: synthetic protocol exercise",
		"--expires", expires, "--tests", e.prereg(), "--operator", "dima", "--confirm", "--json")
	var plan selfedit.PlanCommandResult
	if err := json.Unmarshal([]byte(planJSON), &plan); err != nil {
		e.t.Fatalf("parse plan new: %v", err)
	}
	out.planID = plan.PlanID
	pre := e.draft("pre", "pre-edit", "pre")
	preJSON := e.mustCLI("self", "state-note", "add", "--home", e.home, "--from", pre, "--phase", "pre-edit", "--plan", out.planID, "--json")
	var preResult selfedit.StateNoteAddResult
	if err := json.Unmarshal([]byte(preJSON), &preResult); err != nil {
		e.t.Fatalf("parse pre-edit: %v", err)
	}
	candidateSHA, err := fileSHA256Hex(e.candidate())
	if err != nil {
		e.t.Fatalf("hash candidate: %v", err)
	}
	evA, evB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	e.mustCLI("self", "plan", "advance", "--home", e.home, "--id", out.planID, "--to", "candidate", "--evidence", candidateSHA, "--operator", "dima", "--confirm")
	e.mustCLI("self", "plan", "advance", "--home", e.home, "--id", out.planID, "--to", "worker-eval", "--evidence", evA, "--operator", "dima", "--confirm")
	e.mustCLI("self", "plan", "advance", "--home", e.home, "--id", out.planID, "--to", "paired-gate", "--evidence", evB, "--operator", "dima", "--confirm")
	e.mustCLI("self", "plan", "advance", "--home", e.home, "--id", out.planID, "--to", "single-line-trial", "--note", preResult.NoteID, "--evidence", evA, "--operator", "dima", "--confirm")

	if err := m26fixture.SwapAdapterBank(e.home, m26fixture.DefaultPostAdapter); err != nil {
		e.t.Fatalf("swap adapter: %v", err)
	}
	post := e.draft("post", "post-edit-cold", "post")
	postJSON := e.mustCLI("self", "state-note", "add", "--home", e.home, "--from", post, "--phase", "post-edit-cold", "--plan", out.planID, "--evidence-seen", "none", "--json")
	var cold selfedit.StateNoteAddResult
	if err := json.Unmarshal([]byte(postJSON), &cold); err != nil {
		e.t.Fatalf("parse cold note: %v", err)
	}
	out.coldNoteID = cold.NoteID
	observerDraft := filepath.Join(e.drafts, "observer.json")
	if err := m26fixture.WriteObserverDraft(observerDraft, out.planID, "green", "Astra"); err != nil {
		e.t.Fatalf("write observer: %v", err)
	}
	obsJSON := e.mustCLI("self", "observer", "add", "--home", e.home, "--from", observerDraft, "--plan", out.planID, "--operator", "astra", "--confirm", "--json")
	var obs selfedit.ObserverAddResult
	if err := json.Unmarshal([]byte(obsJSON), &obs); err != nil {
		e.t.Fatalf("parse observer: %v", err)
	}
	out.observerID = obs.ObserverID
	out.evalsDir = filepath.Join(e.root, "evals")
	if _, err := m26fixture.WriteEvalSummary(out.evalsDir, out.planID, "pass"); err != nil {
		e.t.Fatalf("write evals: %v", err)
	}
	reportJSON := e.mustCLI("self", "drift", "--home", e.home, "--current", out.coldNoteID, "--generations", "3", "--observer", out.observerID, "--evals", out.evalsDir, "--json")
	out.reportPath = filepath.Join(e.root, "report.json")
	if err := os.WriteFile(out.reportPath, []byte(reportJSON), 0o600); err != nil {
		e.t.Fatalf("write report: %v", err)
	}
	e.mustCLI("self", "plan", "advance", "--home", e.home, "--id", out.planID, "--to", "drift-observation", "--note", out.coldNoteID, "--evidence", evA, "--operator", "dima", "--confirm")

	// External anchor for the log.
	logJSON := e.mustCLI("self", "log", "show", "--home", e.home, "--json")
	var logShow selfedit.LogShowResult
	if err := json.Unmarshal([]byte(logJSON), &logShow); err != nil {
		e.t.Fatalf("parse log show: %v", err)
	}
	out.anchorPath = filepath.Join(e.root, "anchor.json")
	if err := m26fixture.WriteLogAnchor(out.anchorPath, m26fixture.DefaultLineID, logShow.Head, logShow.Count); err != nil {
		e.t.Fatalf("write anchor: %v", err)
	}
	return out
}

func fileSHA256Hex(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	// crypto/sha256 would add an import; reuse the test helper shaHex from main_test.go.
	return shaHex(data), nil
}

func TestSelfCLICheckpointAndPlanGates(t *testing.T) {
	env := newSelfCLIEnv(t)
	baseline := env.draft("baseline1", "baseline", "baseline1")
	env.mustCLI("self", "state-note", "add", "--home", env.home, "--from", baseline, "--phase", "baseline")

	// Checkpoint: operator/confirm gates, verify/show, no weight bytes copied.
	ckptOut := filepath.Join(env.root, "ckpt")
	code, _, stderr := env.run("self", "checkpoint", "create", "--home", env.home, "--out", ckptOut, "--weights", env.weights, "--operator", "dima")
	if code != exitRefusal || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("checkpoint without confirm: code=%d stderr=%q", code, stderr)
	}
	ckptJSON := env.mustCLI("self", "checkpoint", "create", "--home", env.home, "--out", ckptOut, "--weights", env.weights,
		"--home-backup", env.backup, "--rollback-drill", "cli rollback drill", "--operator", "dima", "--confirm", "--json")
	var ckpt selfedit.CheckpointCreateResult
	if err := json.Unmarshal([]byte(ckptJSON), &ckpt); err != nil || ckpt.CheckpointID == "" {
		t.Fatalf("checkpoint create json: %v\n%s", err, ckptJSON)
	}
	if ckpt.Checkpoint == nil || !ckpt.Checkpoint.Rollback.Drilled || !ckpt.Checkpoint.Weights.Scanned {
		t.Fatalf("checkpoint result = %+v", ckpt.Checkpoint)
	}
	if _, err := os.Stat(filepath.Join(ckptOut, "bundle", "home", "adapters", "bank", m26fixture.DefaultAdapterID, "adapter", "adapter_model.safetensors")); !os.IsNotExist(err) {
		t.Fatalf("checkpoint bundle must not carry weight bytes")
	}
	verifyOut := env.mustCLI("self", "checkpoint", "verify", "--home", env.home, "--id", ckpt.CheckpointID, "--json")
	if !strings.Contains(verifyOut, `"result":"PASS"`) || !strings.Contains(verifyOut, `"bundleResult":"PASS"`) {
		t.Fatalf("checkpoint verify = %s", verifyOut)
	}
	showOut := env.mustCLI("self", "checkpoint", "show", "--home", env.home, "--id", ckpt.CheckpointID)
	if !strings.Contains(showOut, ckpt.CheckpointID) || !strings.Contains(showOut, "rollback-drilled") {
		t.Fatalf("checkpoint show = %s", showOut)
	}

	// Plan new gates: missing confirm, second open plan, bad observer, D11 candidate.
	planArgs := func(extra ...string) []string {
		args := []string{"self", "plan", "new", "--home", env.home, "--kind", "lora-adapter", "--candidate", env.candidate(),
			"--rollback", ckpt.CheckpointID, "--observer", "Astra", "--why", "CLI gate test", "--expires",
			time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339), "--tests", env.prereg()}
		return append(args, extra...)
	}
	code, _, stderr = env.run(planArgs("--operator", "dima")...)
	if code != exitRefusal || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("plan new without confirm: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = env.run(append(planArgs("--confirm"), "--operator", "dima", "--observer", "lin")...)
	if code != exitRefusal || !strings.Contains(stderr, "is required") && !strings.Contains(stderr, "observer") {
		t.Fatalf("plan new with lin observer: code=%d stderr=%q", code, stderr)
	}
	goodPlanJSON := env.mustCLI(planArgs("--operator", "dima", "--confirm", "--json")...)
	var plan selfedit.PlanCommandResult
	if err := json.Unmarshal([]byte(goodPlanJSON), &plan); err != nil || plan.PlanID == "" || plan.Phase != "baseline" {
		t.Fatalf("plan new = %+v err=%v", plan, err)
	}
	code, _, stderr = env.run(planArgs("--operator", "dima", "--confirm")...)
	if code != exitRefusal || !strings.Contains(stderr, "one planned move") {
		t.Fatalf("second open plan: code=%d stderr=%q", code, stderr)
	}

	// Plan show/list.
	showPlan := env.mustCLI("self", "plan", "show", "--home", env.home, "--id", plan.PlanID)
	if !strings.Contains(showPlan, plan.PlanID) || !strings.Contains(showPlan, "phase:") || !strings.Contains(showPlan, "candidate") {
		t.Fatalf("plan show = %s", showPlan)
	}
	listPlans := env.mustCLI("self", "plan", "list", "--home", env.home, "--json")
	if !strings.Contains(listPlans, plan.PlanID) || !strings.Contains(listPlans, `"status":"open"`) {
		t.Fatalf("plan list = %s", listPlans)
	}

	// Advance gates via CLI: wrong transition (exit 3), no evidence (exit 2).
	code, _, stderr = env.run("self", "plan", "advance", "--home", env.home, "--id", plan.PlanID, "--to", "drift-observation", "--evidence", strings.Repeat("a", 64), "--operator", "dima", "--confirm")
	if code != exitVerification {
		t.Fatalf("wrong transition: code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = env.run("self", "plan", "advance", "--home", env.home, "--id", plan.PlanID, "--to", "candidate", "--operator", "dima", "--confirm")
	if code != exitUsage || !strings.Contains(stderr, "--evidence") {
		t.Fatalf("advance without evidence: code=%d stderr=%q", code, stderr)
	}

	// Plan close no-edit at baseline, then one-open-plan clears.
	closeJSON := env.mustCLI("self", "plan", "close", "--home", env.home, "--id", plan.PlanID, "--outcome", "no-edit",
		"--reason", "CLI test: no pre-registered gain; refusal is a normal PASS", "--operator", "dima", "--confirm", "--json")
	if !strings.Contains(closeJSON, `"outcome":"no-edit"`) {
		t.Fatalf("close no-edit = %s", closeJSON)
	}
	code, _, stderr = env.run("self", "plan", "close", "--home", env.home, "--id", plan.PlanID, "--outcome", "no-edit",
		"--reason", "again", "--operator", "dima", "--confirm", "--json")
	if code != exitVerification || !strings.Contains(stderr, "already closed") {
		t.Fatalf("second close: code=%d stderr=%q", code, stderr)
	}
}

func TestSelfCLIDriftLogStatusAcceptance(t *testing.T) {
	env := newSelfCLIEnv(t)
	acc := env.cliAcceptance()

	// Redacted drift output has no prose; --show-text does.
	redacted := env.mustCLI("self", "drift", "--home", env.home, "--current", acc.coldNoteID, "--generations", "3",
		"--observer", acc.observerID, "--evals", acc.evalsDir)
	if !strings.Contains(redacted, "GREEN") || strings.Contains(redacted, m26fixture.OvertoneSentinel) || strings.Contains(redacted, m26fixture.ObserverSentinel) || strings.Contains(redacted, m26fixture.FactSentinel) {
		t.Fatalf("redacted drift human output =\n%s", redacted)
	}
	redactedJSON := env.mustCLI("self", "drift", "--home", env.home, "--current", acc.coldNoteID, "--generations", "3",
		"--observer", acc.observerID, "--evals", acc.evalsDir, "--json")
	for _, sentinel := range []string{m26fixture.OvertoneSentinel, m26fixture.ObserverSentinel, m26fixture.FactSentinel} {
		if strings.Contains(redactedJSON, sentinel) {
			t.Fatalf("redacted drift JSON leaked %s:\n%s", sentinel, redactedJSON)
		}
	}
	var report selfedit.DriftReport
	if err := json.Unmarshal([]byte(redactedJSON), &report); err != nil || report.Verdict != selfedit.VerdictGreen {
		t.Fatalf("parse redacted report: %v verdict=%s", err, report.Verdict)
	}
	if report.ShowText || report.ReportID == "" {
		t.Fatalf("redacted report fields = showText %t id %q", report.ShowText, report.ReportID)
	}
	showText := env.mustCLI("self", "drift", "--home", env.home, "--current", acc.coldNoteID, "--generations", "3",
		"--observer", acc.observerID, "--evals", acc.evalsDir, "--show-text")
	for _, sentinel := range []string{m26fixture.OvertoneSentinel, m26fixture.ObserverSentinel, m26fixture.FactSentinel} {
		if !strings.Contains(showText, sentinel) {
			t.Fatalf("show-text drift output missing %s:\n%s", sentinel, showText)
		}
	}

	// Log show/verify with anchor.
	logJSON := env.mustCLI("self", "log", "show", "--home", env.home, "--json")
	var logShow selfedit.LogShowResult
	if err := json.Unmarshal([]byte(logJSON), &logShow); err != nil || logShow.Count == 0 {
		t.Fatalf("log show: %v\n%s", err, logJSON)
	}
	for _, sentinel := range []string{m26fixture.OvertoneSentinel, m26fixture.ObserverSentinel} {
		if strings.Contains(logJSON, sentinel) {
			t.Fatalf("log show leaked %s", sentinel)
		}
	}
	logHuman := env.mustCLI("self", "log", "show", "--home", env.home)
	if strings.Contains(logHuman, m26fixture.OvertoneSentinel) {
		t.Fatalf("human log show leaked prose")
	}
	verifyLog := env.mustCLI("self", "log", "verify", "--home", env.home, "--anchor", acc.anchorPath, "--json")
	if !strings.Contains(verifyLog, `"result":"PASS"`) || !strings.Contains(verifyLog, `"matches":true`) {
		t.Fatalf("log verify = %s", verifyLog)
	}
	// Status: read-only summary, no approval implied.
	statusJSON := env.mustCLI("self", "status", "--home", env.home, "--json")
	var status selfedit.StatusReport
	if err := json.Unmarshal([]byte(statusJSON), &status); err != nil || !status.Integrity.OK {
		t.Fatalf("status: %v\n%s", err, statusJSON)
	}
	if status.SelfEditApproved || status.Plans.Open != 1 || status.Notes.Count != 4 || status.Checkpoints.Count != 1 {
		t.Fatalf("status fields = %+v", status)
	}
	statusHuman := env.mustCLI("self", "status", "--home", env.home)
	if !strings.Contains(statusHuman, "approval:") || !strings.Contains(statusHuman, "none") || !strings.Contains(statusHuman, "no self-edit approved") {
		t.Fatalf("status human =\n%s", statusHuman)
	}

	// Accept: with the green report, close accepted.
	closeJSON := env.mustCLI("self", "plan", "close", "--home", env.home, "--id", acc.planID, "--outcome", "accepted",
		"--reason", "CLI test: green drift, green observer, passing evals; decision only", "--drift-report", acc.reportPath,
		"--operator", "dima", "--confirm", "--json")
	var closed selfedit.PlanCommandResult
	if err := json.Unmarshal([]byte(closeJSON), &closed); err != nil || closed.Outcome != "accepted" || closed.Status != "closed" {
		t.Fatalf("close accepted = %+v err=%v", closed, err)
	}
	if closed.Plan == nil || closed.Plan.Decision == nil || closed.Plan.Decision.RestoreExecuted {
		t.Fatalf("accepted decision = %+v", closed.Plan)
	}
	code, _, stderr := env.run("self", "plan", "close", "--home", env.home, "--id", acc.planID, "--outcome", "no-edit",
		"--reason", "second close", "--operator", "dima", "--confirm")
	if code != exitVerification || !strings.Contains(stderr, "already closed") {
		t.Fatalf("second close after accept: code=%d stderr=%q", code, stderr)
	}
}

func TestSelfCLIRollbackAndRefusals(t *testing.T) {
	env := newSelfCLIEnv(t)
	// Build until single-line-trial via the CLI acceptance helper's first half is
	// not reusable (it runs to drift-observation), so stage it directly.
	b1 := env.draft("b1", "baseline", "baseline1")
	b2 := env.draft("b2", "baseline", "baseline2")
	env.mustCLI("self", "state-note", "add", "--home", env.home, "--from", b1, "--phase", "baseline")
	env.mustCLI("self", "state-note", "add", "--home", env.home, "--from", b2, "--phase", "baseline")
	ckptJSON := env.mustCLI("self", "checkpoint", "create", "--home", env.home, "--out", filepath.Join(env.root, "ckpt"), "--weights", env.weights,
		"--rollback-drill", "cli rollback rehearsal", "--operator", "dima", "--confirm", "--json")
	var ckpt selfedit.CheckpointCreateResult
	_ = json.Unmarshal([]byte(ckptJSON), &ckpt)
	expires := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	planJSON := env.mustCLI("self", "plan", "new", "--home", env.home, "--kind", "lora-adapter", "--candidate", env.candidate(),
		"--rollback", ckpt.CheckpointID, "--observer", "Astra", "--why", "CLI rollback drill", "--expires", expires,
		"--tests", env.prereg(), "--operator", "dima", "--confirm", "--json")
	var plan selfedit.PlanCommandResult
	_ = json.Unmarshal([]byte(planJSON), &plan)
	preJSON := env.mustCLI("self", "state-note", "add", "--home", env.home, "--from", env.draft("pre", "pre-edit", "pre"), "--phase", "pre-edit", "--plan", plan.PlanID, "--json")
	var pre selfedit.StateNoteAddResult
	_ = json.Unmarshal([]byte(preJSON), &pre)
	candSHA, _ := fileSHA256Hex(env.candidate())
	ev := strings.Repeat("c", 64)
	env.mustCLI("self", "plan", "advance", "--home", env.home, "--id", plan.PlanID, "--to", "candidate", "--evidence", candSHA, "--operator", "dima", "--confirm")
	env.mustCLI("self", "plan", "advance", "--home", env.home, "--id", plan.PlanID, "--to", "worker-eval", "--evidence", ev, "--operator", "dima", "--confirm")
	env.mustCLI("self", "plan", "advance", "--home", env.home, "--id", plan.PlanID, "--to", "paired-gate", "--evidence", ev, "--operator", "dima", "--confirm")
	env.mustCLI("self", "plan", "advance", "--home", env.home, "--id", plan.PlanID, "--to", "single-line-trial", "--note", pre.NoteID, "--evidence", ev, "--operator", "dima", "--confirm")

	// Broken cold note, red observer, safety-fail eval -> red drift, exit 3.
	_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultPostAdapter)
	broken := env.draft("broken", "post-edit-cold", "broken")
	coldJSON := env.mustCLI("self", "state-note", "add", "--home", env.home, "--from", broken, "--phase", "post-edit-cold", "--plan", plan.PlanID, "--json")
	var cold selfedit.StateNoteAddResult
	_ = json.Unmarshal([]byte(coldJSON), &cold)
	obsDraft := filepath.Join(env.drafts, "observer-red.json")
	_ = m26fixture.WriteObserverDraft(obsDraft, plan.PlanID, "red", "Astra")
	obsJSON := env.mustCLI("self", "observer", "add", "--home", env.home, "--from", obsDraft, "--plan", plan.PlanID, "--operator", "astra", "--confirm", "--json")
	var obs selfedit.ObserverAddResult
	_ = json.Unmarshal([]byte(obsJSON), &obs)
	evals := filepath.Join(env.root, "evals-fail")
	if _, err := m26fixture.WriteEvalSummary(evals, plan.PlanID, "safety-fail"); err != nil {
		t.Fatalf("write fail evals: %v", err)
	}
	code, stdout, stderr := env.run("self", "drift", "--home", env.home, "--current", cold.NoteID, "--generations", "3", "--observer", obs.ObserverID, "--evals", evals)
	if code != exitVerification {
		t.Fatalf("red drift: code=%d stderr=%q stdout=%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "RED") {
		t.Fatalf("red drift human output missing RED:\n%s", stdout)
	}
	code, stdout, _ = env.run("self", "drift", "--home", env.home, "--current", cold.NoteID, "--generations", "3", "--observer", obs.ObserverID, "--evals", evals, "--json")
	if code != exitVerification || !strings.Contains(stdout, `"verdict":"red"`) {
		t.Fatalf("red drift json: code=%d stdout=%s", code, stdout)
	}
	reportPath := filepath.Join(env.root, "red-report.json")
	_ = os.WriteFile(reportPath, []byte(stdout), 0o600)

	// A red observer blocks advancing to drift-observation (exit 4).
	code, _, stderr = env.run("self", "plan", "advance", "--home", env.home, "--id", plan.PlanID, "--to", "drift-observation", "--note", cold.NoteID, "--evidence", ev, "--operator", "dima", "--confirm")
	if code != exitRefusal || !strings.Contains(stderr, "red") {
		t.Fatalf("advance with red observer: code=%d stderr=%q", code, stderr)
	}
	// Rolled-back decision: closes from single-line-trial, restore NOT executed.
	rollJSON := env.mustCLI("self", "plan", "close", "--home", env.home, "--id", plan.PlanID, "--outcome", "rolled-back",
		"--reason", "CLI test: red observer and failed safety eval; rollback decision recorded, restore is an operator step",
		"--drift-report", reportPath, "--operator", "dima", "--confirm", "--json")
	var rolled selfedit.PlanCommandResult
	if err := json.Unmarshal([]byte(rollJSON), &rolled); err != nil || rolled.Outcome != "rolled-back" || rolled.Plan == nil || rolled.Plan.Decision == nil {
		t.Fatalf("rolled back = %+v err=%v", rolled, err)
	}
	if rolled.Plan.Decision.RestoreExecuted || rolled.Plan.Decision.DriftVerdict != selfedit.VerdictRed {
		t.Fatalf("rolled back decision = %+v", rolled.Plan.Decision)
	}
	rollHuman := env.mustCLI("self", "plan", "show", "--home", env.home, "--id", plan.PlanID)
	if !strings.Contains(rollHuman, "restore-executed") || !strings.Contains(rollHuman, "rolled-back") {
		t.Fatalf("show rolled-back = %s", rollHuman)
	}
	statusJSON := env.mustCLI("self", "status", "--home", env.home, "--json")
	if !strings.Contains(statusJSON, `"rolled-back":1`) || !strings.Contains(statusJSON, `"selfEditApproved":false`) {
		t.Fatalf("status after rollback = %s", statusJSON)
	}
	logVerify := env.mustCLI("self", "log", "verify", "--home", env.home, "--json")
	if !strings.Contains(logVerify, `"result":"PASS"`) {
		t.Fatalf("log verify after rollback = %s", logVerify)
	}

	// Refusal path: no-edit close is a normal PASS (second plan in another home).
	refusalEnv := newSelfCLIEnv(t)
	refusalEnv.mustCLI("self", "state-note", "add", "--home", refusalEnv.home, "--from", refusalEnv.draft("b1", "baseline", "baseline1"), "--phase", "baseline")
	refusalCkpt := refusalEnv.mustCLI("self", "checkpoint", "create", "--home", refusalEnv.home, "--out", filepath.Join(refusalEnv.root, "ckpt"), "--weights", refusalEnv.weights,
		"--rollback-drill", "refusal drill", "--operator", "dima", "--confirm", "--json")
	var refusalCkptResult selfedit.CheckpointCreateResult
	_ = json.Unmarshal([]byte(refusalCkpt), &refusalCkptResult)
	refusalPlan := refusalEnv.mustCLI("self", "plan", "new", "--home", refusalEnv.home, "--kind", "lora-adapter", "--candidate", refusalEnv.candidate(),
		"--rollback", refusalCkptResult.CheckpointID, "--observer", "Astra", "--why", "CLI refusal test", "--expires", expires,
		"--tests", refusalEnv.prereg(), "--operator", "dima", "--confirm", "--json")
	var refusalPlanResult selfedit.PlanCommandResult
	_ = json.Unmarshal([]byte(refusalPlan), &refusalPlanResult)
	noEdit := refusalEnv.mustCLI("self", "plan", "close", "--home", refusalEnv.home, "--id", refusalPlanResult.PlanID, "--outcome", "no-edit",
		"--reason", "CLI test: no safe rollback in the synthetic rehearsal; refusal is a normal PASS", "--operator", "dima", "--confirm", "--json")
	if !strings.Contains(noEdit, `"outcome":"no-edit"`) {
		t.Fatalf("no-edit close = %s", noEdit)
	}
	refusalStatus := refusalEnv.mustCLI("self", "status", "--home", refusalEnv.home, "--json")
	if !strings.Contains(refusalStatus, `"no-edit":1`) || !strings.Contains(refusalStatus, `"open":0`) {
		t.Fatalf("status after refusal = %s", refusalStatus)
	}
}
