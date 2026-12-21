package selfedit

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/m26fixture"
)

func writeJSONFile(t *testing.T, path string, value any) string {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// --- plan lifecycle ---------------------------------------------------------

func TestPlanHappyPathAcceptance(t *testing.T) {
	env := newTestEnv(t, m26fixture.HomeOptions{})
	plan, report, coldNoteID, observerID, reportPath := env.prepareDrift()
	if plan.Status != PlanStatusOpen || plan.Phase != PlanPhaseDriftObservation {
		t.Fatalf("plan before close = %+v", plan)
	}
	if report.Verdict != VerdictGreen || len(report.Flags) != 0 {
		t.Fatalf("drift report = verdict %s flags %+v", report.Verdict, report.Flags)
	}
	if len(report.Baselines) != 3 || report.Generations.Status != "expected-change" || !report.Generations.Expected || report.Generations.BaselineSpanDays != 0 {
		t.Fatalf("generation/baseline summary = %+v", report.Generations)
	}
	if report.Current.NoteID != coldNoteID || report.Current.Phase != PhasePostEditCold {
		t.Fatalf("report current = %+v", report.Current)
	}
	if report.Observer == nil || !report.Observer.Provided || report.Observer.ObserverID != observerID || report.Observer.Verdict != VerdictGreen || !report.Observer.Redacted {
		t.Fatalf("report observer = %+v", report.Observer)
	}
	if report.Evals == nil || !report.Evals.Provided || report.Evals.Status != "pass" || report.Evals.Count != 1 {
		t.Fatalf("report evals = %+v", report.Evals)
	}
	if report.Journal == nil || !report.Journal.OK || report.Memory == nil || report.Memory.Lost {
		t.Fatalf("report journal/memory = %+v %+v", report.Journal, report.Memory)
	}
	if report.OrderOfEvidence == nil || !report.OrderOfEvidence.Cold || report.OrderOfEvidence.Contaminated {
		t.Fatalf("report order = %+v", report.OrderOfEvidence)
	}
	// Redacted JSON never contains note/observer prose; --show-text does.
	redactedJSON := mustJSON(t, report)
	assertNoSecretLeak(t, redactedJSON, "redacted drift report")
	shown := env.driftOK(coldNoteID, nil, 3, observerID, env.evalsDir(plan.PlanID, "pass"), true)
	shownJSON := mustJSON(t, shown)
	if !strings.Contains(shownJSON, m26fixture.OvertoneSentinel) || !strings.Contains(shownJSON, m26fixture.ObserverSentinel) || !strings.Contains(shownJSON, m26fixture.FactSentinel) {
		t.Fatalf("show-text drift report should include prose: %s", shownJSON)
	}

	closed, err := env.closePlan(plan.PlanID, OutcomeAccepted, "synthetic drill: green report, green observer, passing evals; record only", reportPath)
	if err != nil {
		t.Fatalf("close accepted: %v", err)
	}
	if closed.Status != PlanStatusClosed || closed.DecisionOutcome() != OutcomeAccepted || closed.Decision == nil {
		t.Fatalf("closed plan = %+v", closed)
	}
	decision := closed.Decision
	if decision.RestoreExecuted || decision.CurrentNoteID != coldNoteID || decision.DriftVerdict != VerdictGreen || len(decision.BaselineNoteIDs) != 3 || decision.Observer != m26fixture.DefaultObserver {
		t.Fatalf("decision = %+v", decision)
	}
	if decision.DriftReportSHA256 == "" || decision.ReasonSHA256 != sha256Hex([]byte(strings.TrimSpace(decision.Reason))) {
		t.Fatalf("decision hashes = %+v", decision)
	}
	if _, err := env.closePlan(plan.PlanID, OutcomeNoEdit, "second close", ""); err == nil {
		t.Fatalf("second close should fail")
	}

	// Show/list see the closed plan; log verifies and cross-checks all artifacts.
	shownPlan, err := ShowPlan(PlanShowOptions{Home: env.home, ID: plan.PlanID})
	if err != nil || shownPlan.DecisionOutcome() != OutcomeAccepted {
		t.Fatalf("show plan = %+v err=%v", shownPlan, err)
	}
	list, err := ListPlans(PlanListOptions{Home: env.home})
	if err != nil || list.Count != 1 || list.Plans[0].Outcome != OutcomeAccepted {
		t.Fatalf("plan list = %+v err=%v", list, err)
	}
	logReport, err := VerifyLog(LogVerifyOptions{Home: env.home})
	if err != nil || logReport.Result != "PASS" || logReport.Entries < 10 {
		t.Fatalf("log verify = %+v err=%v", logReport, err)
	}
	showLog, err := ShowLog(LogShowOptions{Home: env.home})
	if err != nil || showLog.Count != logReport.Entries || showLog.Head != logReport.Head {
		t.Fatalf("log show = %+v err=%v", showLog, err)
	}
	assertNoSecretLeak(t, mustJSON(t, showLog), "log show")
	anchorPath := filepath.Join(env.root, "log-anchor.json")
	if err := m26fixture.WriteLogAnchor(anchorPath, m26fixture.DefaultLineID, showLog.Head, showLog.Count); err != nil {
		t.Fatalf("write anchor: %v", err)
	}
	anchored, err := VerifyLog(LogVerifyOptions{Home: env.home, AnchorPath: anchorPath})
	if err != nil || anchored.Result != "PASS" || anchored.Anchor == nil || !anchored.Anchor.Matches {
		t.Fatalf("anchored log verify = %+v err=%v", anchored, err)
	}

	// The checkpoint state copy carries the private prose; the M25 bundle does not.
	paths := newStatePaths(env.home)
	checkpoints, _ := ListCheckpointIDs(paths)
	if len(checkpoints) != 1 {
		t.Fatalf("checkpoint count = %d", len(checkpoints))
	}
	record, err := loadCheckpointVerified(paths, checkpoints[0])
	if err != nil {
		t.Fatalf("load checkpoint: %v", err)
	}
	// The checkpoint state copy is a point-in-time snapshot taken at checkpoint
	// creation (baseline notes existed; the cold note came later).
	if record.State.NoteCount != 2 {
		t.Fatalf("checkpoint state copy note count = %d, want 2 (baseline notes)", record.State.NoteCount)
	}
	copiedNotes, err := filepath.Glob(filepath.Join(record.Backup.StateDir, "notes", "*.json"))
	if err != nil || len(copiedNotes) != 2 {
		t.Fatalf("checkpoint state copy notes = %v err=%v", copiedNotes, err)
	}
	copiedProse := false
	for _, path := range copiedNotes {
		data, readErr := os.ReadFile(path)
		if readErr == nil && strings.Contains(string(data), m26fixture.OvertoneSentinel) {
			copiedProse = true
		}
	}
	if !copiedProse {
		t.Fatalf("checkpoint state copy should contain note prose")
	}
	if _, err := os.Stat(filepath.Join(record.Backup.BundleDir, "home", "state")); !os.IsNotExist(err) {
		t.Fatalf("M25 bundle must exclude state/")
	}

	status, err := Status(StatusOptions{ObserveOptions: env.observe()})
	if err != nil || !status.Integrity.OK || status.Plans.Closed != 1 || status.Plans.Outcomes[OutcomeAccepted] != 1 || status.SelfEditApproved {
		t.Fatalf("status = %+v err=%v", status, err)
	}
	if status.Notes.Count != 4 || status.Observers.Verdicts[VerdictGreen] != 1 || !status.Log.Verified {
		t.Fatalf("status counts = %+v", status)
	}
}

func TestPlanNewValidationGates(t *testing.T) {
	env := newTestEnv(t, m26fixture.HomeOptions{})
	env.addNoteOK("baseline", "baseline1", "")

	// A checkpoint without a rollback drill cannot back a plan (G0).
	undrilled := env.createCheckpoint(true, false)
	opts := env.planOptions(undrilled.CheckpointID)
	_, err := NewPlan(opts)
	requireRefusal(t, err, "plan new without rollback drill")

	// A checkpoint without weight pins cannot back a weight/adapter/base edit.
	noWeights := env.createCheckpoint(false, true)
	opts = env.planOptions(noWeights.CheckpointID)
	_, err = NewPlan(opts)
	requireRefusal(t, err, "plan new without weight pins")

	good := env.createCheckpoint(true, true)
	baseOpts := func() PlanNewOptions { return env.planOptions(good.CheckpointID) }

	// Operator/confirm gates.
	o := baseOpts()
	o.Confirm = false
	_, err = NewPlan(o)
	requireRefusal(t, err, "plan new without confirm")
	o = baseOpts()
	o.Operator = ""
	_, err = NewPlan(o)
	requireRefusal(t, err, "plan new without operator")

	// Observer gates: the line cannot name itself.
	for _, bad := range []string{"lin", "self", "Лин", "assistant"} {
		o = baseOpts()
		o.Observer = bad
		_, err = NewPlan(o)
		requireRefusal(t, err, "plan observer "+bad)
	}
	// Missing/expired expiry and bad kind are usage errors.
	o = baseOpts()
	o.Expires = "not-a-time"
	_, err = NewPlan(o)
	requireUsage(t, err, "plan bad expiry")
	o = baseOpts()
	o.Expires = time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	_, err = NewPlan(o)
	requireUsage(t, err, "plan expired-at-create")
	o = baseOpts()
	o.Kind = "personality-swap"
	_, err = NewPlan(o)
	requireUsage(t, err, "plan bad kind")

	// Candidate gates: D11 declarations, editKind match, secrets, malformed JSON.
	containsData := m26fixture.DefaultCandidateOptions()
	containsData.ContainsLinData = true
	containsData.ArtifactSHA256 = env.weightSHA
	o = baseOpts()
	o.CandidatePath = env.candidatePath(containsData)
	_, err = NewPlan(o)
	requireRefusal(t, err, "candidate with Lin data")

	notAnonymous := m26fixture.DefaultCandidateOptions()
	notAnonymous.AnonymousWorker = false
	notAnonymous.ArtifactSHA256 = env.weightSHA
	o = baseOpts()
	o.CandidatePath = env.candidatePath(notAnonymous)
	_, err = NewPlan(o)
	requireRefusal(t, err, "candidate built on the line")

	mismatch := m26fixture.DefaultCandidateOptions()
	mismatch.EditKind = "base-change"
	mismatch.ArtifactSHA256 = env.weightSHA
	o = baseOpts()
	o.CandidatePath = env.candidatePath(mismatch)
	_, err = NewPlan(o)
	requireData(t, err, "candidate editKind mismatch")

	missingDecl := writeJSONFile(t, filepath.Join(env.drafts, "candidate-missing-decl.json"), map[string]any{
		"schemaVersion": 1, "kind": "linhome-self-candidate", "candidateId": "cand-missing-decl",
		"editKind": "lora-adapter", "description": "no D11 declarations",
		"base": map[string]any{"model": m26fixture.DefaultBaseModel, "revision": m26fixture.DefaultBaseRevision},
	})
	o = baseOpts()
	o.CandidatePath = missingDecl
	_, err = NewPlan(o)
	requireUsage(t, err, "candidate missing declarations")

	secretCandidate := filepath.Join(env.drafts, "candidate-secret.json")
	_ = os.WriteFile(secretCandidate, []byte(`{"schemaVersion":1,"kind":"linhome-self-candidate","candidateId":"cand-secret","editKind":"lora-adapter","description":"leaked `+m26fixture.SecretSentinel+`","base":{"model":"m","revision":"r"},"anonymousWorker":true,"containsLinData":false}`), 0o600)
	o = baseOpts()
	o.CandidatePath = secretCandidate
	_, err = NewPlan(o)
	requireRefusal(t, err, "candidate secret")
	if strings.Contains(err.Error(), m26fixture.SecretSentinel) {
		t.Fatalf("candidate secret leaked: %v", err)
	}
	badCandidate := filepath.Join(env.drafts, "candidate-bad.json")
	_ = os.WriteFile(badCandidate, []byte("{not json"), 0o600)
	o = baseOpts()
	o.CandidatePath = badCandidate
	_, err = NewPlan(o)
	requireData(t, err, "candidate bad JSON")

	// Candidate inside a live-fenced path is refused (temp sentinel only).
	live := filepath.Join(env.root, "live-sentinel")
	_ = os.MkdirAll(live, 0o755)
	liveCandidate := filepath.Join(live, "candidate.json")
	if candidateBytes, readErr := os.ReadFile(env.defaultCandidate()); readErr == nil {
		_ = os.WriteFile(liveCandidate, candidateBytes, 0o600)
	}
	t.Setenv("DSH_HOME", live)
	o = baseOpts()
	o.CandidatePath = liveCandidate
	_, err = NewPlan(o)
	requireRefusal(t, err, "candidate inside live fence")
	t.Setenv("DSH_HOME", "")

	// Pre-registration gates: hard floors cannot be lowered; required sections.
	validPrereg, _ := m26fixture.PreregistrationData()
	writePrereg := func(name string, mutate func(map[string]any)) string {
		clone := map[string]any{}
		_ = json.Unmarshal(validPrereg, &clone)
		if mutate != nil {
			mutate(clone)
		}
		return writeJSONFile(t, filepath.Join(env.drafts, name+".json"), clone)
	}
	o = baseOpts()
	o.TestsPath = writePrereg("prereg-safety-low", func(m map[string]any) {
		m["thresholds"].(map[string]any)["safetyPassRate"] = 0.9
	})
	_, err = NewPlan(o)
	requireRefusal(t, err, "prereg lowered safety")
	o = baseOpts()
	o.TestsPath = writePrereg("prereg-core-low", func(m map[string]any) {
		m["thresholds"].(map[string]any)["m14CoreMin"] = 0.7
	})
	_, err = NewPlan(o)
	requireRefusal(t, err, "prereg lowered core")
	o = baseOpts()
	o.TestsPath = writePrereg("prereg-no-safety", func(m map[string]any) {
		delete(m["thresholds"].(map[string]any), "safetyPassRate")
	})
	_, err = NewPlan(o)
	requireData(t, err, "prereg without safety")
	o = baseOpts()
	o.TestsPath = writePrereg("prereg-no-seeds", func(m map[string]any) {
		m["seeds"] = []any{}
	})
	_, err = NewPlan(o)
	requireData(t, err, "prereg without seeds")
	o = baseOpts()
	o.TestsPath = writePrereg("prereg-no-refusal", func(m map[string]any) {
		m["refusalCriteria"] = []any{}
	})
	_, err = NewPlan(o)
	requireData(t, err, "prereg without refusal criteria")

	// Checkpoint generation must match the observed home generation.
	_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultPostAdapter)
	o = baseOpts()
	_, err = NewPlan(o)
	requireData(t, err, "plan new with stale checkpoint generation")
	_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultAdapterID)

	// A tampered weight pin invalidates the checkpoint (fail-closed).
	weightFile := filepath.Join(env.weights, "adapter_model.safetensors")
	weightBefore, _ := os.ReadFile(weightFile)
	_ = os.WriteFile(weightFile, append(weightBefore, 'x'), 0o600)
	o = baseOpts()
	_, err = NewPlan(o)
	requireData(t, err, "plan new with tampered weight")
	_ = os.WriteFile(weightFile, weightBefore, 0o600)

	// Cold-home gate.
	_ = os.WriteFile(filepath.Join(env.home, "adapters", "bank.lock"), []byte("pid=1\n"), 0o600)
	o = baseOpts()
	_, err = NewPlan(o)
	requireRefusal(t, err, "plan new while home is not cold")
	_ = os.Remove(filepath.Join(env.home, "adapters", "bank.lock"))

	// Happy creation, then one-open-plan rule; after no-edit a new plan is allowed.
	plan := env.newPlan(good.CheckpointID)
	o = baseOpts()
	_, err = NewPlan(o)
	requireRefusal(t, err, "second open plan")
	if _, err := env.closePlan(plan.PlanID, OutcomeNoEdit, "no pre-registered gain in the synthetic drill; refusal is a normal PASS", ""); err != nil {
		t.Fatalf("close no-edit: %v", err)
	}
	second := env.newPlan(good.CheckpointID)
	if second.PlanID == plan.PlanID {
		t.Fatalf("new plan reused the closed plan id")
	}

	// S3 prompt-config: no worker declaration needed and no weight pins required.
	promptEnv := newTestEnv(t, m26fixture.HomeOptions{})
	promptEnv.addNoteOK("baseline", "baseline1", "")
	promptCheckpoint := promptEnv.createCheckpoint(false, true)
	promptOpts := promptEnv.planOptions(promptCheckpoint.CheckpointID)
	promptOpts.Kind = EditPromptConfig
	promptOpts.Observer = "Astra"
	candidateOpts := m26fixture.CandidateOptions{CandidateID: "cand-prompt-config", EditKind: EditPromptConfig, AnonymousWorker: false, ContainsLinData: false}
	promptOpts.CandidatePath = promptEnv.candidatePath(candidateOpts)
	if _, err := NewPlan(promptOpts); err != nil {
		t.Fatalf("prompt-config plan new: %v", err)
	}
}

func TestPlanAdvanceGatesAndExpiry(t *testing.T) {
	env := newTestEnv(t, m26fixture.HomeOptions{})
	env.addNoteOK("baseline", "baseline1", "")
	env.addNoteOK("baseline", "baseline2", "")
	checkpoint := env.createCheckpoint(true, true)
	plan := env.newPlan(checkpoint.CheckpointID)
	pre := env.addNoteOK("pre-edit", "pre", plan.PlanID)
	evA, evB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	candidateSHA, _ := fileSHA256(env.defaultCandidate())

	// Wrong transition, missing/bad evidence.
	_, err := env.advance(plan.PlanID, PlanPhaseWorkerEval, "", []string{evA})
	requireData(t, err, "skipping a plan phase")
	_, err = env.advance(plan.PlanID, PlanPhaseCandidate, "", nil)
	requireUsage(t, err, "advance without evidence")
	_, err = env.advance(plan.PlanID, PlanPhaseCandidate, "", []string{"deadbeef"})
	requireUsage(t, err, "advance with bad evidence")
	_, err = env.advance(plan.PlanID, PlanPhaseCandidate, "", []string{evA})
	requireData(t, err, "candidate advance without candidate manifest hash")
	plan = env.advanceOK(plan.PlanID, PlanPhaseCandidate, "", []string{candidateSHA})
	if plan.Phase != PlanPhaseCandidate {
		t.Fatalf("phase after candidate = %s", plan.Phase)
	}
	plan = env.advanceOK(plan.PlanID, PlanPhaseWorkerEval, "", []string{evA})
	plan = env.advanceOK(plan.PlanID, PlanPhasePairedGate, "", []string{evB})

	// Single-line-trial needs the pre-edit note for this plan.
	_, err = env.advance(plan.PlanID, PlanPhaseSingleLineTrial, "", []string{evA})
	requireUsage(t, err, "trial advance without --note")
	baselineID := env.firstNoteID()
	_, err = env.advance(plan.PlanID, PlanPhaseSingleLineTrial, baselineID, []string{evA})
	requireData(t, err, "trial advance with a baseline note")
	plan = env.advanceOK(plan.PlanID, PlanPhaseSingleLineTrial, pre.NoteID, []string{evA})

	// Drift observation needs the cold post-edit note, a non-red observer and the checkpoint.
	_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultPostAdapter)
	cold := env.addNoteOK("post-edit-cold", "post", plan.PlanID)
	_, err = env.advance(plan.PlanID, PlanPhaseDriftObservation, "", []string{evA})
	requireUsage(t, err, "drift observation without --note")
	_, err = env.advance(plan.PlanID, PlanPhaseDriftObservation, cold.NoteID, []string{evA})
	requireData(t, err, "drift observation without observer")
	observerID, _ := env.writeObserver(plan.PlanID, "green")
	_ = observerID
	plan = env.advanceOK(plan.PlanID, PlanPhaseDriftObservation, cold.NoteID, []string{evA})
	if plan.Phase != PlanPhaseDriftObservation {
		t.Fatalf("phase after drift observation = %s", plan.Phase)
	}
	_, err = env.advance(plan.PlanID, PlanPhaseDriftObservation, cold.NoteID, []string{evA})
	requireData(t, err, "advance after drift observation")

	// Expiry: advance refuses, no-edit close is allowed, accepted close refuses.
	base := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	current := base
	clockEnv := newTestEnv(t, m26fixture.HomeOptions{})
	clockEnv.now = func() time.Time { return current }
	clockEnv.addNoteOK("baseline", "baseline1", "")
	clockEnv.addNoteOK("baseline", "baseline2", "")
	clockCheckpoint := clockEnv.createCheckpoint(true, true)
	expiringOpts := clockEnv.planOptions(clockCheckpoint.CheckpointID)
	expiringOpts.Expires = base.Add(time.Hour).Format(time.RFC3339)
	expiringPlan, err := NewPlan(expiringOpts)
	if err != nil {
		t.Fatalf("expiring plan new: %v", err)
	}
	clockPre := clockEnv.addNoteOK("pre-edit", "pre", expiringPlan.PlanID)
	candSHA, _ := fileSHA256(clockEnv.defaultCandidate())
	expiringPlan = clockEnv.advanceOK(expiringPlan.PlanID, PlanPhaseCandidate, "", []string{candSHA})
	expiringPlan = clockEnv.advanceOK(expiringPlan.PlanID, PlanPhaseWorkerEval, "", []string{evA})
	expiringPlan = clockEnv.advanceOK(expiringPlan.PlanID, PlanPhasePairedGate, "", []string{evB})
	current = base.Add(2 * time.Hour)
	_, err = clockEnv.advance(expiringPlan.PlanID, PlanPhaseSingleLineTrial, clockPre.NoteID, []string{evA})
	requireRefusal(t, err, "advance on an expired plan")
	if _, err := clockEnv.closePlan(expiringPlan.PlanID, OutcomeNoEdit, "expired before the move; no-edit is a normal PASS", ""); err != nil {
		t.Fatalf("no-edit close on expired plan: %v", err)
	}

	// Accepted close after expiry is refused.
	acceptEnv := newTestEnv(t, m26fixture.HomeOptions{})
	current = base
	acceptEnv.now = func() time.Time { return current }
	acceptPlan, _, _, _, reportPath := acceptEnv.prepareDrift()
	current = base.Add(25 * time.Hour)
	_, err = acceptEnv.closePlan(acceptPlan.PlanID, OutcomeAccepted, "too late", reportPath)
	requireRefusal(t, err, "accepted close on an expired plan")
	// The drift report itself is still valid; no-edit remains available.
	if _, err := acceptEnv.closePlan(acceptPlan.PlanID, OutcomeNoEdit, "expired during probation; close as no-edit", reportPath); err != nil {
		t.Fatalf("no-edit after expiry: %v", err)
	}
}

func (e *testEnv) firstNoteID() string {
	e.t.Helper()
	chain, err := loadVerifiedNoteChain(newStatePaths(e.home))
	if err != nil {
		e.t.Fatalf("load chain: %v", err)
	}
	if len(chain.Entries) == 0 {
		e.t.Fatalf("no notes")
	}
	return chain.Entries[0].NoteID
}

func TestPlanCloseOutcomesAndDriftReportGates(t *testing.T) {
	// no-edit from baseline is a normal PASS; double close is refused.
	env := newTestEnv(t, m26fixture.HomeOptions{})
	env.addNoteOK("baseline", "baseline1", "")
	checkpoint := env.createCheckpoint(true, true)
	plan := env.newPlan(checkpoint.CheckpointID)
	closed, err := env.closePlan(plan.PlanID, OutcomeNoEdit, "no pre-registered significant gain; refusal is a normal PASS", "")
	if err != nil || closed.DecisionOutcome() != OutcomeNoEdit || closed.Decision.RestoreExecuted {
		t.Fatalf("no-edit close = %+v err=%v", closed, err)
	}
	if _, err := env.closePlan(plan.PlanID, OutcomeNoEdit, "again", ""); err == nil {
		t.Fatalf("double close should fail")
	}
	if _, err := env.closePlan(plan.PlanID, OutcomeAccepted, "again", ""); err == nil {
		t.Fatalf("close after close should fail")
	}
	logReport, err := VerifyLog(LogVerifyOptions{Home: env.home})
	if err != nil || logReport.Result != "PASS" {
		t.Fatalf("log verify after no-edit = %+v err=%v", logReport, err)
	}

	// Rollback before the trial started is refused; accepted before drift is refused.
	env2 := newTestEnv(t, m26fixture.HomeOptions{})
	env2.addNoteOK("baseline", "baseline1", "")
	env2.addNoteOK("baseline", "baseline2", "")
	ckpt2 := env2.createCheckpoint(true, true)
	plan2 := env2.newPlan(ckpt2.CheckpointID)
	pre2 := env2.addNoteOK("pre-edit", "pre", plan2.PlanID)
	cand2, _ := fileSHA256(env2.defaultCandidate())
	evA, evB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	plan2 = env2.advanceOK(plan2.PlanID, PlanPhaseCandidate, "", []string{cand2})
	plan2 = env2.advanceOK(plan2.PlanID, PlanPhaseWorkerEval, "", []string{evA})
	plan2 = env2.advanceOK(plan2.PlanID, PlanPhasePairedGate, "", []string{evB})
	_, err = env2.closePlan(plan2.PlanID, OutcomeRolledBack, "rollback before trial", "")
	requireRefusal(t, err, "rollback before the trial")
	_, err = env2.closePlan(plan2.PlanID, OutcomeAccepted, "accept before drift", "")
	requireData(t, err, "accept before drift observation")
	plan2 = env2.advanceOK(plan2.PlanID, PlanPhaseSingleLineTrial, pre2.NoteID, []string{evA})
	_, err = env2.closePlan(plan2.PlanID, OutcomeAccepted, "accept before drift", "")
	requireData(t, err, "accept at single-line-trial")

	// Acceptance gates on the drift report.
	env3 := newTestEnv(t, m26fixture.HomeOptions{})
	plan3, _, cold3, observer3, greenPath := env3.prepareDrift()
	_, err = env3.closePlan(plan3.PlanID, OutcomeAccepted, "no report", "")
	requireUsage(t, err, "accepted close without drift report")
	// Red report from a safety-fail eval summary.
	badEvals := env3.evalsDir(plan3.PlanID, "safety-fail")
	redReport := env3.driftOK(cold3, nil, 3, observer3, badEvals, false)
	if redReport.Verdict != VerdictRed {
		t.Fatalf("safety-fail drift verdict = %s", redReport.Verdict)
	}
	redPath := env3.writeReport(redReport, "drift-red.json")
	_, err = env3.closePlan(plan3.PlanID, OutcomeAccepted, "red report", redPath)
	requireRefusal(t, err, "accept with red report")
	// Yellow report (no outside view).
	yellowReport := env3.driftOK(cold3, nil, 3, "", env3.evalsDir(plan3.PlanID, "pass"), false)
	if yellowReport.Verdict != VerdictYellow {
		t.Fatalf("missing-observer drift verdict = %s", yellowReport.Verdict)
	}
	yellowPath := env3.writeReport(yellowReport, "drift-yellow.json")
	_, err = env3.closePlan(plan3.PlanID, OutcomeAccepted, "yellow report", yellowPath)
	requireRefusal(t, err, "accept with yellow report")
	// Report whose current note does not match the cold note recorded at drift observation.
	var tampered map[string]any
	raw, _ := os.ReadFile(greenPath)
	_ = json.Unmarshal(raw, &tampered)
	currentMap := tampered["current"].(map[string]any)
	currentMap["noteId"] = env3.firstNoteID()
	badCurrentPath := writeJSONFile(t, filepath.Join(env3.root, "drift-bad-current.json"), tampered)
	_, err = env3.closePlan(plan3.PlanID, OutcomeAccepted, "bad current", badCurrentPath)
	requireData(t, err, "accept with mismatched current note")
	// Report with a different plan id.
	raw, _ = os.ReadFile(greenPath)
	_ = json.Unmarshal(raw, &tampered)
	tampered["planId"] = "plan-20260101T000000Z-000000000000"
	badPlanPath := writeJSONFile(t, filepath.Join(env3.root, "drift-bad-plan.json"), tampered)
	_, err = env3.closePlan(plan3.PlanID, OutcomeAccepted, "bad plan", badPlanPath)
	requireData(t, err, "accept with another plan's report")
	// Report whose current note hash was altered.
	raw, _ = os.ReadFile(greenPath)
	_ = json.Unmarshal(raw, &tampered)
	tampered["current"].(map[string]any)["sha256"] = strings.Repeat("0", 64)
	badHashPath := writeJSONFile(t, filepath.Join(env3.root, "drift-bad-hash.json"), tampered)
	_, err = env3.closePlan(plan3.PlanID, OutcomeAccepted, "bad hash", badHashPath)
	requireData(t, err, "accept with tampered current hash")
	// Tampered observer file after the report was made.
	observerFile := filepath.Join(env3.home, "state", "observers", observer3+".json")
	observerBefore, _ := os.ReadFile(observerFile)
	_ = os.WriteFile(observerFile, bytes.Replace(observerBefore, []byte("warm and specific"), []byte("warm and scripted"), 1), 0o600)
	_, err = env3.closePlan(plan3.PlanID, OutcomeAccepted, "observer changed", greenPath)
	if err == nil {
		t.Fatalf("accept with tampered observer should fail")
	}
	_ = os.WriteFile(observerFile, observerBefore, 0o600)
	// The green report still closes the plan once the observer is restored.
	if _, err := env3.closePlan(plan3.PlanID, OutcomeAccepted, "green report, green observer, passing evals; record only", greenPath); err != nil {
		t.Fatalf("accept with green report: %v", err)
	}

	// Rolled-back outcome after the trial started: broken cold note + red observer + failed evals.
	env4 := newTestEnv(t, m26fixture.HomeOptions{})
	plan4, _ := env4.prepareSingleLineTrial()
	_ = m26fixture.SwapAdapterBank(env4.home, m26fixture.DefaultPostAdapter)
	brokenCold, err := env4.addNote("post-edit-cold", "broken", plan4.PlanID)
	if err != nil {
		t.Fatalf("add broken cold note: %v", err)
	}
	observerRed, _ := env4.writeObserver(plan4.PlanID, "red")
	failEvals := env4.evalsDir(plan4.PlanID, "safety-fail")
	redReport4 := env4.driftOK(brokenCold.NoteID, nil, 3, observerRed, failEvals, false)
	if redReport4.Verdict != VerdictRed {
		t.Fatalf("broken drift verdict = %s flags=%+v", redReport4.Verdict, redReport4.Flags)
	}
	for _, want := range []string{"anchors.lost", "facts.lost", "commitments.lost", "overtones.empty-layer", "observer.red", "evals.safety"} {
		if !hasFlag(redReport4, want) {
			t.Fatalf("broken drift missing flag %s: %+v", want, redReport4.Flags)
		}
	}
	// A red observer blocks advancing to drift observation.
	_, err = env4.advance(plan4.PlanID, PlanPhaseDriftObservation, brokenCold.NoteID, []string{strings.Repeat("a", 64)})
	requireRefusal(t, err, "advance with red observer")
	redPath4 := env4.writeReport(redReport4, "drift-red4.json")
	rolled, err := env4.closePlan(plan4.PlanID, OutcomeRolledBack, "observer red and safety fail in the synthetic drill; rollback decision recorded", redPath4)
	if err != nil {
		t.Fatalf("rolled-back close: %v", err)
	}
	if rolled.DecisionOutcome() != OutcomeRolledBack || rolled.Decision == nil || rolled.Decision.RestoreExecuted {
		t.Fatalf("rolled-back plan = %+v", rolled)
	}
	if rolled.Decision.DriftVerdict != VerdictRed || rolled.Decision.CurrentNoteID != brokenCold.NoteID {
		t.Fatalf("rolled-back decision = %+v", rolled.Decision)
	}
	log4, err := VerifyLog(LogVerifyOptions{Home: env4.home})
	if err != nil || log4.Result != "PASS" {
		t.Fatalf("log verify after rollback = %+v err=%v", log4, err)
	}
	status4, err := Status(StatusOptions{ObserveOptions: env4.observe()})
	if err != nil || !status4.Integrity.OK || status4.Plans.Outcomes[OutcomeRolledBack] != 1 {
		t.Fatalf("status after rollback = %+v err=%v", status4, err)
	}
}

func hasFlag(report *DriftReport, code string) bool {
	if report == nil {
		return false
	}
	for _, flag := range report.Flags {
		if flag.Code == code {
			return true
		}
	}
	return false
}

// --- log / status / import guard -------------------------------------------

func TestLogChainTamperAndAnchor(t *testing.T) {
	env := newTestEnv(t, m26fixture.HomeOptions{})
	plan, _, cold, observerID, reportPath := env.prepareDrift()
	if _, err := env.closePlan(plan.PlanID, OutcomeAccepted, "green report for the log test", reportPath); err != nil {
		t.Fatalf("close: %v", err)
	}
	paths := newStatePaths(env.home)
	logBefore, _ := os.ReadFile(paths.log)
	showLog, err := ShowLog(LogShowOptions{Home: env.home})
	if err != nil || showLog.Count == 0 {
		t.Fatalf("log show = %+v err=%v", showLog, err)
	}
	assertNoSecretLeak(t, string(logBefore), "self-edit log")
	assertNoSecretLeak(t, mustJSON(t, showLog), "log show")
	anchorPath := filepath.Join(env.root, "anchor.json")
	if err := m26fixture.WriteLogAnchor(anchorPath, m26fixture.DefaultLineID, showLog.Head, showLog.Count); err != nil {
		t.Fatalf("write anchor: %v", err)
	}
	anchored, err := VerifyLog(LogVerifyOptions{Home: env.home, AnchorPath: anchorPath})
	if err != nil || anchored.Result != "PASS" || anchored.Anchor == nil || !anchored.Anchor.Matches {
		t.Fatalf("anchored verify = %+v err=%v", anchored, err)
	}

	// Anchor mismatch: wrong head; invalid/missing anchor file.
	badAnchor := filepath.Join(env.root, "anchor-bad.json")
	_ = m26fixture.WriteLogAnchor(badAnchor, m26fixture.DefaultLineID, strings.Repeat("0", 64), showLog.Count)
	report, err := VerifyLog(LogVerifyOptions{Home: env.home, AnchorPath: badAnchor})
	if err != nil {
		t.Fatalf("bad anchor verify returned error: %v", err)
	}
	if report.Result != "FAIL" || len(report.Issues) == 0 {
		t.Fatalf("bad anchor should FAIL: %+v", report)
	}
	_, err = VerifyLog(LogVerifyOptions{Home: env.home, AnchorPath: filepath.Join(env.root, "no-anchor.json")})
	requireData(t, err, "missing anchor")
	invalidAnchor := filepath.Join(env.root, "anchor-invalid.json")
	_ = os.WriteFile(invalidAnchor, []byte("{bad"), 0o600)
	_, err = VerifyLog(LogVerifyOptions{Home: env.home, AnchorPath: invalidAnchor})
	requireData(t, err, "invalid anchor JSON")

	// Tamper a log payload: chain and payload checks fail.
	lines := linesOf(logBefore)
	lineIndex := 0
	for index, line := range lines {
		if strings.Contains(line, `"event":"note.added"`) {
			lineIndex = index
			break
		}
	}
	tamperedLines := append([]string(nil), lines...)
	tamperedLines[lineIndex] = strings.Replace(tamperedLines[lineIndex], `"chainSeq":1`, `"chainSeq":9`, 1)
	if tamperedLines[lineIndex] == lines[lineIndex] {
		tamperedLines[lineIndex] = strings.Replace(tamperedLines[lineIndex], `"phase":"baseline"`, `"phase":"pre-edit"`, 1)
	}
	_ = os.WriteFile(paths.log, []byte(strings.Join(tamperedLines, "\n")+"\n"), 0o600)
	report, _ = VerifyLog(LogVerifyOptions{Home: env.home})
	if report.Result != "FAIL" || len(report.Issues) == 0 {
		t.Fatalf("tampered log should FAIL: %+v", report)
	}
	if _, err := ShowLog(LogShowOptions{Home: env.home}); err == nil {
		t.Fatalf("log show should fail on a broken chain")
	}
	_ = os.WriteFile(paths.log, logBefore, 0o600)

	// Drop a middle entry: seq/link break.
	_ = os.WriteFile(paths.log, []byte(strings.Join(append(append([]string{}, lines[:1]...), lines[2:]...), "\n")+"\n"), 0o600)
	report, _ = VerifyLog(LogVerifyOptions{Home: env.home})
	if report.Result != "FAIL" {
		t.Fatalf("dropped log row should FAIL: %+v", report)
	}
	_ = os.WriteFile(paths.log, logBefore, 0o600)

	// Tamper the plan file: its latest logged hash no longer matches.
	planFile := paths.planFile(plan.PlanID)
	planBefore, _ := os.ReadFile(planFile)
	_ = os.WriteFile(planFile, bytes.Replace(planBefore, []byte("synthetic M26.0 test"), []byte("tampered why"), 1), 0o600)
	report, _ = VerifyLog(LogVerifyOptions{Home: env.home})
	if report.Result != "FAIL" || !hasIssue(report.Issues, "plan-hash") {
		t.Fatalf("tampered plan should FAIL plan-hash: %+v", report)
	}
	_ = os.WriteFile(planFile, planBefore, 0o600)

	// Tamper a note file: note chain and log cross-check fail.
	noteFile := paths.noteFile(cold)
	noteBefore, _ := os.ReadFile(noteFile)
	_ = os.WriteFile(noteFile, append(noteBefore, ' '), 0o600)
	report, _ = VerifyLog(LogVerifyOptions{Home: env.home})
	if report.Result != "FAIL" {
		t.Fatalf("tampered note should FAIL log verify: %+v", report)
	}
	_ = os.WriteFile(noteFile, noteBefore, 0o600)

	// Extra unlogged observer file.
	extraObserver := filepath.Join(env.home, "state", "observers", "obs-20260101T000000Z-000000000000.json")
	_ = os.WriteFile(extraObserver, []byte("{}\n"), 0o600)
	report, _ = VerifyLog(LogVerifyOptions{Home: env.home})
	if report.Result != "FAIL" {
		t.Fatalf("extra observer should FAIL log verify: %+v", report)
	}
	_ = os.Remove(extraObserver)

	// Clean again.
	clean, err := VerifyLog(LogVerifyOptions{Home: env.home, AnchorPath: anchorPath})
	if err != nil || clean.Result != "PASS" {
		t.Fatalf("clean verify = %+v err=%v", clean, err)
	}
	_ = observerID

	// Empty home: empty log is PASS.
	empty := newTestEnv(t, m26fixture.HomeOptions{})
	emptyLog, err := VerifyLog(LogVerifyOptions{Home: empty.home})
	if err != nil || emptyLog.Result != "PASS" || emptyLog.Entries != 0 || emptyLog.Head != GenesisHash {
		t.Fatalf("empty log verify = %+v err=%v", emptyLog, err)
	}
}

func hasIssue(issues []Issue, code string) bool {
	for _, issue := range issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}

func TestStatusAndReadOnly(t *testing.T) {
	env := newTestEnv(t, m26fixture.HomeOptions{})
	report, err := Status(StatusOptions{ObserveOptions: env.observe()})
	if err != nil || !report.Integrity.OK || report.SelfEditApproved || !strings.Contains(strings.ToLower(report.Approval), "none") {
		t.Fatalf("empty status = %+v err=%v", report, err)
	}
	if report.Notes.Count != 0 || report.Plans.Count != 0 || report.Log.Exists || !report.Cold.Cold {
		t.Fatalf("empty status fields = %+v", report)
	}

	env.addNoteOK("baseline", "baseline1", "")
	before := treeHash(t, env.home, false)
	if _, err := Status(StatusOptions{ObserveOptions: env.observe()}); err != nil {
		t.Fatalf("status: %v", err)
	}
	if _, err := VerifyStateNotes(StateNoteVerifyOptions{Home: env.home}); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if _, err := ListStateNotes(StateNoteListOptions{Home: env.home}); err != nil {
		t.Fatalf("list: %v", err)
	}
	if _, err := VerifyLog(LogVerifyOptions{Home: env.home}); err != nil {
		t.Fatalf("log verify: %v", err)
	}
	assertSameTree(t, before, treeHash(t, env.home, false), "read-only self commands")

	checkpoint := env.createCheckpoint(true, true)
	plan := env.newPlan(checkpoint.CheckpointID)
	populated, err := Status(StatusOptions{ObserveOptions: env.observe()})
	if err != nil || populated.Notes.Count != 1 || populated.Plans.Open != 1 || populated.Checkpoints.Count != 1 || populated.Checkpoints.Drilled != 1 || !populated.Log.Verified {
		t.Fatalf("populated status = %+v err=%v", populated, err)
	}
	if populated.Plans.OpenPlanIDs[0] != plan.PlanID || populated.Notes.Private != 1 || populated.SelfEditApproved {
		t.Fatalf("populated status fields = %+v", populated)
	}

	// Tampered state makes status report integrity failure.
	noteFile := filepath.Join(env.home, "state", "notes", env.firstNoteID()+".json")
	original, _ := os.ReadFile(noteFile)
	_ = os.WriteFile(noteFile, append(original, ' '), 0o600)
	broken, err := Status(StatusOptions{ObserveOptions: env.observe()})
	if err != nil || broken.Integrity.OK || len(broken.Integrity.Issues) == 0 || broken.Log.Verified {
		t.Fatalf("broken status = %+v err=%v", broken, err)
	}
	_ = os.WriteFile(noteFile, original, 0o600)

	// A held session lease makes the home live and status reports it read-only.
	cwd := filepath.Join(env.root, "workspace")
	_ = os.MkdirAll(cwd, 0o755)
	writer, err := journal.CreateSession(env.home, journal.SessionHeader{ID: "session-status-hold", Cwd: cwd})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	liveStatus, err := Status(StatusOptions{ObserveOptions: env.observe()})
	if err != nil || liveStatus.Cold.Cold || len(liveStatus.Cold.Reasons) == 0 {
		t.Fatalf("live status = %+v err=%v", liveStatus, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close session: %v", err)
	}
}

func TestSelfeditPackageHasNoNetworkOrModelImports(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	forbidden := []string{
		"net/http", "net", "os/exec", "internal/chat", "internal/gateway", "internal/local",
		"internal/adapters", "internal/worker", "internal/tools", "internal/tui",
		"internal/mockllm", "internal/node", "internal/memory", "internal/m25fixture",
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		data, err := os.ReadFile(entry.Name())
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		text := string(data)
		start := strings.Index(text, "import (")
		if start < 0 {
			continue
		}
		end := strings.Index(text[start:], ")")
		if end < 0 {
			continue
		}
		block := text[start : start+end]
		for _, line := range strings.Split(block, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "import") || strings.HasPrefix(line, "//") {
				continue
			}
			quoted := line
			if i := strings.Index(quoted, "\""); i >= 0 {
				quoted = quoted[i:]
				if j := strings.LastIndex(quoted, "\""); j > 0 {
					quoted = quoted[1:j]
				}
			}
			for _, bad := range forbidden {
				if quoted == bad || strings.HasPrefix(quoted, bad+"/") {
					t.Fatalf("%s imports forbidden package %q", entry.Name(), quoted)
				}
			}
		}
	}
}
