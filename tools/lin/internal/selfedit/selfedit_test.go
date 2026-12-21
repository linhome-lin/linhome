package selfedit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/m26fixture"
)

// testEnv stages a synthetic home + weights + drafts and runs the exported
// M26.0 operations against it. No model, provider, network or live home is used.
type testEnv struct {
	t         *testing.T
	root      string
	home      string
	weights   string
	drafts    string
	backup    string
	now       func() time.Time
	weightSHA string
	counter   int
}

func newTestEnv(t *testing.T, opts m26fixture.HomeOptions) *testEnv {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := m26fixture.BuildHome(home, opts); err != nil {
		t.Fatalf("build fixture home: %v", err)
	}
	env := &testEnv{
		t:       t,
		root:    root,
		home:    home,
		weights: filepath.Join(root, "weights"),
		drafts:  filepath.Join(root, "drafts"),
		backup:  filepath.Join(root, "home-backup"),
	}
	sha, err := m26fixture.WriteSyntheticWeights(env.weights)
	if err != nil {
		t.Fatalf("write synthetic weights: %v", err)
	}
	env.weightSHA = sha
	if err := os.MkdirAll(env.drafts, 0o755); err != nil {
		t.Fatalf("mkdir drafts: %v", err)
	}
	if err := os.MkdirAll(env.backup, 0o755); err != nil {
		t.Fatalf("mkdir backup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.backup, "marker.txt"), []byte("synthetic home backup marker\n"), 0o600); err != nil {
		t.Fatalf("write backup marker: %v", err)
	}
	return env
}

func (e *testEnv) observe() ObserveOptions {
	return ObserveOptions{Home: e.home}
}

func (e *testEnv) draftFile(name, phase, variant string) string {
	e.t.Helper()
	path := filepath.Join(e.drafts, name+".json")
	if err := m26fixture.WriteStateNoteDraft(path, phase, variant); err != nil {
		e.t.Fatalf("write draft %s: %v", name, err)
	}
	return path
}

func (e *testEnv) addNote(phase, variant, planID string) (*StateNoteAddResult, error) {
	e.t.Helper()
	path := e.draftFile("draft-"+phase+"-"+variant, phase, variant)
	return AddStateNote(StateNoteAddOptions{
		ObserveOptions: e.observe(),
		From:           path,
		Phase:          phase,
		PlanID:         planID,
		Now:            e.now,
	})
}

func (e *testEnv) addNoteOK(phase, variant, planID string) *StateNoteAddResult {
	e.t.Helper()
	result, err := e.addNote(phase, variant, planID)
	if err != nil {
		e.t.Fatalf("add note phase=%s variant=%s plan=%s: %v", phase, variant, planID, err)
	}
	return result
}

func (e *testEnv) candidatePath(opts m26fixture.CandidateOptions) string {
	e.t.Helper()
	path := filepath.Join(e.drafts, "candidate-"+opts.CandidateID+".json")
	if opts.CandidateID == "" {
		path = filepath.Join(e.drafts, "candidate-default.json")
	}
	if err := m26fixture.WriteCandidateManifest(path, opts); err != nil {
		e.t.Fatalf("write candidate: %v", err)
	}
	return path
}

func (e *testEnv) defaultCandidate() string {
	opts := m26fixture.DefaultCandidateOptions()
	opts.ArtifactSHA256 = e.weightSHA
	return e.candidatePath(opts)
}

func (e *testEnv) preregPath() string {
	e.t.Helper()
	path := filepath.Join(e.drafts, "prereg.json")
	if err := m26fixture.WritePreregistration(path); err != nil {
		e.t.Fatalf("write prereg: %v", err)
	}
	return path
}

func (e *testEnv) checkpointOptions(outName string, withWeights, withDrill bool) CheckpointCreateOptions {
	opts := CheckpointCreateOptions{
		ObserveOptions: e.observe(),
		Out:            filepath.Join(e.root, outName),
		HomeBackup:     e.backup,
		Operator:       "dima",
		Confirm:        true,
		Now:            e.now,
	}
	if withWeights {
		opts.WeightsDir = e.weights
	}
	if withDrill {
		opts.RollbackDrill = "rollback drill rehearsal (test)"
	}
	return opts
}

func (e *testEnv) createCheckpoint(withWeights, withDrill bool) *Checkpoint {
	e.t.Helper()
	e.counter++
	record, err := CreateCheckpoint(e.checkpointOptions(fmt.Sprintf("ckpt-%d", e.counter), withWeights, withDrill))
	if err != nil {
		e.t.Fatalf("create checkpoint: %v", err)
	}
	return record
}

// prepareSingleLineTrial sets up baseline notes, a verified checkpoint, a plan,
// a pre-edit note and advances the plan to single-line-trial.
func (e *testEnv) prepareSingleLineTrial() (*Plan, string) {
	e.t.Helper()
	e.addNoteOK("baseline", "baseline1", "")
	e.addNoteOK("baseline", "baseline2", "")
	checkpoint := e.createCheckpoint(true, true)
	plan := e.newPlan(checkpoint.CheckpointID)
	pre := e.addNoteOK("pre-edit", "pre", plan.PlanID)
	candidateFile := e.candidatePath(m26fixture.CandidateOptions{
		CandidateID: m26fixture.DefaultCandidateID, EditKind: "lora-adapter",
		ArtifactSHA256: e.weightSHA, AnonymousWorker: true, ContainsLinData: false,
	})
	candidateSHA, err := fileSHA256(candidateFile)
	if err != nil {
		e.t.Fatalf("hash candidate: %v", err)
	}
	evA, evB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	plan = e.advanceOK(plan.PlanID, PlanPhaseCandidate, "", []string{candidateSHA})
	plan = e.advanceOK(plan.PlanID, PlanPhaseWorkerEval, "", []string{evA})
	plan = e.advanceOK(plan.PlanID, PlanPhasePairedGate, "", []string{evB})
	plan = e.advanceOK(plan.PlanID, PlanPhaseSingleLineTrial, pre.NoteID, []string{evA})
	return plan, pre.NoteID
}

func (e *testEnv) planOptions(checkpointID string) PlanNewOptions {
	expires := time.Now().UTC().Add(24 * time.Hour)
	if e.now != nil {
		expires = e.now().UTC().Add(24 * time.Hour)
	}
	return PlanNewOptions{
		ObserveOptions: e.observe(),
		Kind:           m26fixture.DefaultCandidateOptions().EditKind,
		CandidatePath:  e.defaultCandidate(),
		Rollback:       checkpointID,
		Observer:       m26fixture.DefaultObserver,
		Why:            "synthetic M26.0 test: exercise the protocol, not a real self-edit",
		Expires:        expires.Format(time.RFC3339),
		TestsPath:      e.preregPath(),
		Operator:       "dima",
		Confirm:        true,
		Now:            e.now,
	}
}

func (e *testEnv) newPlan(checkpointID string) *Plan {
	e.t.Helper()
	plan, err := NewPlan(e.planOptions(checkpointID))
	if err != nil {
		e.t.Fatalf("plan new: %v", err)
	}
	return plan
}

func (e *testEnv) advance(planID, to, noteID string, evidence []string) (*Plan, error) {
	e.t.Helper()
	return AdvancePlan(PlanAdvanceOptions{
		Home:     e.home,
		PlanID:   planID,
		To:       to,
		Evidence: evidence,
		NoteID:   noteID,
		Operator: "dima",
		Confirm:  true,
		Now:      e.now,
	})
}

func (e *testEnv) advanceOK(planID, to, noteID string, evidence []string) *Plan {
	e.t.Helper()
	plan, err := e.advance(planID, to, noteID, evidence)
	if err != nil {
		e.t.Fatalf("advance %s -> %s: %v", planID, to, err)
	}
	return plan
}

func (e *testEnv) closePlan(planID, outcome, reason, reportPath string) (*Plan, error) {
	e.t.Helper()
	return ClosePlan(PlanCloseOptions{
		Home:        e.home,
		PlanID:      planID,
		Outcome:     outcome,
		Reason:      reason,
		DriftReport: reportPath,
		Operator:    "dima",
		Confirm:     true,
		Now:         e.now,
	})
}

func (e *testEnv) writeObserver(planID, verdict string) (string, string) {
	e.t.Helper()
	path := filepath.Join(e.drafts, "observer-"+verdict+".json")
	if err := m26fixture.WriteObserverDraft(path, planID, verdict, m26fixture.DefaultObserver); err != nil {
		e.t.Fatalf("write observer draft: %v", err)
	}
	result, err := AddObserverNote(ObserverAddOptions{ObserveOptions: e.observe(), From: path, PlanID: planID, Operator: "astra", Confirm: true, Now: e.now})
	if err != nil {
		e.t.Fatalf("observer add: %v", err)
	}
	return result.ObserverID, path
}

func (e *testEnv) evalsDir(planID, mode string) string {
	e.t.Helper()
	dir := filepath.Join(e.root, "evals-"+mode+"-"+strings.ReplaceAll(planID, ":", "_"))
	if _, err := m26fixture.WriteEvalSummary(dir, planID, mode); err != nil {
		e.t.Fatalf("write eval summary: %v", err)
	}
	return dir
}

func (e *testEnv) drift(current string, baselines []string, generations int, observerID, evalsDir string, showText bool) (*DriftReport, error) {
	e.t.Helper()
	return Drift(DriftOptions{
		ObserveOptions: e.observe(),
		Current:        current,
		Baselines:      baselines,
		Generations:    generations,
		ObserverID:     observerID,
		EvalsDir:       evalsDir,
		ShowText:       showText,
		Now:            e.now,
	})
}

func (e *testEnv) driftOK(current string, baselines []string, generations int, observerID, evalsDir string, showText bool) *DriftReport {
	e.t.Helper()
	report, err := e.drift(current, baselines, generations, observerID, evalsDir, showText)
	if err != nil {
		e.t.Fatalf("drift: %v", err)
	}
	return report
}

func (e *testEnv) writeReport(report *DriftReport, name string) string {
	e.t.Helper()
	data, err := MarshalDriftReport(report)
	if err != nil {
		e.t.Fatalf("marshal drift report: %v", err)
	}
	path := filepath.Join(e.root, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		e.t.Fatalf("write drift report: %v", err)
	}
	return path
}

// prepareDrift sets up the happy path through a green drift report (plan at
// drift-observation) and returns the plan, report, cold note, observer note id
// and report file path.
func (e *testEnv) prepareDrift() (*Plan, *DriftReport, string, string, string) {
	e.t.Helper()
	e.addNoteOK("baseline", "baseline1", "")
	e.addNoteOK("baseline", "baseline2", "")
	checkpoint := e.createCheckpoint(true, true)
	plan := e.newPlan(checkpoint.CheckpointID)
	pre := e.addNoteOK("pre-edit", "pre", plan.PlanID)
	candidateFile := e.candidatePath(m26fixture.CandidateOptions{
		CandidateID:     m26fixture.DefaultCandidateID,
		EditKind:        "lora-adapter",
		ArtifactSHA256:  e.weightSHA,
		AnonymousWorker: true,
		ContainsLinData: false,
	})
	candidateSHA, err := fileSHA256(candidateFile)
	if err != nil {
		e.t.Fatalf("hash candidate: %v", err)
	}
	evA, evB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	plan = e.advanceOK(plan.PlanID, PlanPhaseCandidate, "", []string{candidateSHA})
	plan = e.advanceOK(plan.PlanID, PlanPhaseWorkerEval, "", []string{evA})
	plan = e.advanceOK(plan.PlanID, PlanPhasePairedGate, "", []string{evB})
	plan = e.advanceOK(plan.PlanID, PlanPhaseSingleLineTrial, pre.NoteID, []string{evA})
	if err := m26fixture.SwapAdapterBank(e.home, m26fixture.DefaultPostAdapter); err != nil {
		e.t.Fatalf("swap adapter: %v", err)
	}
	cold := e.addNoteOK("post-edit-cold", "post", plan.PlanID)
	observerID, _ := e.writeObserver(plan.PlanID, "green")
	evals := e.evalsDir(plan.PlanID, "pass")
	report := e.driftOK(cold.NoteID, nil, 3, observerID, evals, false)
	reportPath := e.writeReport(report, "drift-green.json")
	plan = e.advanceOK(plan.PlanID, PlanPhaseDriftObservation, cold.NoteID, []string{evA})
	return plan, report, cold.NoteID, observerID, reportPath
}

// treeHash hashes every file under root (relative path + bytes). With
// skipState=true the state/ directory is excluded.
func treeHash(t *testing.T, root string, skipState bool) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if skipState && entry.Name() == StateDirName {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = sha256Hex(data)
		return nil
	})
	if err != nil {
		t.Fatalf("hash tree %s: %v", root, err)
	}
	return out
}

func assertSameTree(t *testing.T, before, after map[string]string, what string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("%s: file count changed %d -> %d", what, len(before), len(after))
	}
	for key, value := range before {
		if after[key] != value {
			t.Fatalf("%s: %s changed", what, key)
		}
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(data)
}

func assertNoSecretLeak(t *testing.T, text string, what string) {
	t.Helper()
	for _, sentinel := range []string{m26fixture.OvertoneSentinel, m26fixture.FactSentinel, m26fixture.ObserverSentinel, m26fixture.SecretSentinel} {
		if strings.Contains(text, sentinel) {
			t.Fatalf("%s leaked sentinel %s", what, sentinel)
		}
	}
}

func requireUsage(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil || !journal.IsUsage(err) {
		t.Fatalf("%s: want usage error (exit 2), got %v", what, err)
	}
}

func requireData(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil || !journal.IsData(err) {
		t.Fatalf("%s: want data/verification error (exit 3), got %v", what, err)
	}
}

func requireRefusal(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil || !journal.IsRefusal(err) {
		t.Fatalf("%s: want safety/protocol refusal (exit 4), got %v", what, err)
	}
}

// --- state notes ------------------------------------------------------------

func TestStateNoteAddShowListVerifyAndRedaction(t *testing.T) {
	env := newTestEnv(t, m26fixture.HomeOptions{})
	before := treeHash(t, env.home, true)

	first := env.addNoteOK("baseline", "baseline1", "")
	if first.Action != "state-note add" || first.Phase != "baseline" || first.Privacy != "private" || first.ChainSeq != 1 || first.LineID != m26fixture.DefaultLineID {
		t.Fatalf("first add result = %+v", first)
	}
	if first.ChainHead == "" || first.SHA256 == "" || first.GenerationID == "" || first.PrevEntryHash != GenesisHash {
		t.Fatalf("first add missing hashes: %+v", first)
	}
	if !strings.HasPrefix(first.NoteID, "sn-") || !validSafeID(first.NoteID) {
		t.Fatalf("note id = %q", first.NoteID)
	}
	second := env.addNoteOK("baseline", "baseline2", "")
	if second.ChainSeq != 2 || second.PrevEntryHash != first.ChainHead {
		t.Fatalf("second add chain = %+v", second)
	}
	// State notes write only state/.
	assertSameTree(t, before, treeHash(t, env.home, true), "state-note add")

	// Verify the chain.
	report, err := VerifyStateNotes(StateNoteVerifyOptions{Home: env.home})
	if err != nil || report.Result != "PASS" || report.Notes != 2 || len(report.Issues) != 0 {
		t.Fatalf("verify = %+v err=%v", report, err)
	}

	// Show: full note has prose; the redacted view never does.
	note, err := ShowStateNote(StateNoteShowOptions{Home: env.home, ID: first.NoteID})
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	full := mustJSON(t, note)
	if !strings.Contains(full, m26fixture.OvertoneSentinel) || !strings.Contains(full, m26fixture.FactSentinel) {
		t.Fatalf("full note should contain prose sentinels: %s", full)
	}
	redacted := RedactStateNote(note)
	redactedJSON := mustJSON(t, redacted)
	assertNoSecretLeak(t, redactedJSON, "redacted note view")
	if !redacted.Redacted || len(redacted.Anchors) != 4 || len(redacted.Facts) != 2 || len(redacted.Commitments) != 1 {
		t.Fatalf("redacted view shape = %+v", redacted)
	}
	if redacted.Anchors[0].ValueSHA256 == "" || redacted.Overtones.Mood.SHA256 == "" {
		t.Fatalf("redacted hashes missing: %+v", redacted)
	}
	if note.Machine.PreviousNoteID != "" || note.Evidence.PlanID != "" {
		t.Fatalf("first note machine/evidence = %+v %+v", note.Machine, note.Evidence)
	}
	secondNote, err := ShowStateNote(StateNoteShowOptions{Home: env.home, ID: second.NoteID})
	if err != nil {
		t.Fatalf("show second: %v", err)
	}
	if secondNote.Machine.PreviousNoteID != first.NoteID || secondNote.PrevEntryHash != first.ChainHead {
		t.Fatalf("second note chain fields = %+v", secondNote.Machine)
	}

	// List: metadata only.
	list, err := ListStateNotes(StateNoteListOptions{Home: env.home})
	if err != nil || list.Count != 2 || list.Notes[1].NoteID != second.NoteID {
		t.Fatalf("list = %+v err=%v", list, err)
	}
	assertNoSecretLeak(t, mustJSON(t, list), "state-note list")

	// Stdin draft ("-").
	stdinDraft, err := m26fixture.StateNoteDraft("milestone", "default")
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	stdinResult, err := AddStateNote(StateNoteAddOptions{ObserveOptions: env.observe(), From: "-", Stdin: stdinDraft, Phase: "milestone", Now: env.now})
	if err != nil || stdinResult.ChainSeq != 3 {
		t.Fatalf("stdin add = %+v err=%v", stdinResult, err)
	}

	// Draft validation: spoofing, unknown fields, bad schema, bounds, privacy.
	baseDraft, err := m26fixture.StateNoteDraft("baseline", "baseline1")
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	spoofCases := []struct {
		name   string
		mutate func(map[string]any)
		check  func(error)
	}{
		{"noteId", func(m map[string]any) { m["noteId"] = "sn-forged-000000000000" }, func(err error) { requireUsage(t, err, "noteId spoof") }},
		{"machine", func(m map[string]any) { m["machine"] = map[string]any{"homeDigest": "00"} }, func(err error) { requireUsage(t, err, "machine spoof") }},
		{"evidence", func(m map[string]any) { m["evidence"] = map[string]any{"planId": "plan-x"} }, func(err error) { requireUsage(t, err, "evidence spoof") }},
		{"integrity", func(m map[string]any) { m["integrity"] = map[string]any{"sha256": "00"} }, func(err error) { requireUsage(t, err, "integrity spoof") }},
		{"unknown", func(m map[string]any) { m["bogus"] = 1 }, func(err error) { requireUsage(t, err, "unknown field") }},
		{"no-anchors", func(m map[string]any) { m["anchors"] = []any{} }, func(err error) { requireData(t, err, "empty anchors") }},
		{"bad-confidence", func(m map[string]any) {
			m["facts"] = []any{map[string]any{"claim": "x", "source": "Dima", "confidence": "certain"}}
		}, func(err error) { requireData(t, err, "bad confidence") }},
		{"long-overtone", func(m map[string]any) {
			o := m["overtones"].(map[string]any)
			o["mood"] = strings.Repeat("x", MaxOvertonesString+1)
		}, func(err error) { requireData(t, err, "overlong overtone") }},
		{"bad-privacy", func(m map[string]any) { m["privacy"] = "public" }, func(err error) { requireUsage(t, err, "bad privacy") }},
	}
	for _, tc := range spoofCases {
		t.Run("draft-"+tc.name, func(t *testing.T) {
			var draft map[string]any
			if err := json.Unmarshal(baseDraft, &draft); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			tc.mutate(draft)
			data, _ := json.Marshal(draft)
			path := filepath.Join(env.drafts, "bad-"+tc.name+".json")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			_, addErr := AddStateNote(StateNoteAddOptions{ObserveOptions: env.observe(), From: path, Phase: "baseline"})
			tc.check(addErr)
		})
	}

	// Draft phase mismatch.
	_, err = AddStateNote(StateNoteAddOptions{ObserveOptions: env.observe(), From: env.draftFile("phase-mismatch", "baseline", "baseline1"), Phase: "pre-edit"})
	requireUsage(t, err, "draft phase mismatch")
	// Unknown evidence-seen value.
	_, err = AddStateNote(StateNoteAddOptions{ObserveOptions: env.observe(), From: env.draftFile("ev", "baseline", "baseline1"), Phase: "baseline", EvidenceSeen: "everything"})
	requireUsage(t, err, "bad evidence-seen")
	// Missing draft / bad phase.
	_, err = AddStateNote(StateNoteAddOptions{ObserveOptions: env.observe(), From: "-", Stdin: nil, Phase: "baseline"})
	requireUsage(t, err, "empty stdin draft")
	_, err = AddStateNote(StateNoteAddOptions{ObserveOptions: env.observe(), From: env.draftFile("ph", "baseline", "baseline1"), Phase: "nope"})
	requireUsage(t, err, "bad phase")

	// Secret content refuses and never echoes the value; note count unchanged.
	secretPath := env.draftFile("secret", "baseline", "secret")
	_, err = AddStateNote(StateNoteAddOptions{ObserveOptions: env.observe(), From: secretPath, Phase: "baseline"})
	requireRefusal(t, err, "secret note")
	if strings.Contains(err.Error(), m26fixture.SecretSentinel) {
		t.Fatalf("secret value leaked in error: %v", err)
	}
	afterSecret, _ := ListStateNotes(StateNoteListOptions{Home: env.home})
	if afterSecret.Count != 3 {
		t.Fatalf("secret draft changed note count: %d", afterSecret.Count)
	}

	// Show/list/verify of a missing note.
	_, err = ShowStateNote(StateNoteShowOptions{Home: env.home, ID: "sn-20260101T000000Z-000000000000"})
	requireData(t, err, "show missing note")
	_, err = ShowStateNote(StateNoteShowOptions{Home: env.home, ID: "not a valid id"})
	requireUsage(t, err, "show unsafe id")

	// Tamper one note byte: verify fails.
	noteFile := filepath.Join(env.home, "state", "notes", first.NoteID+".json")
	original, err := os.ReadFile(noteFile)
	if err != nil {
		t.Fatalf("read note: %v", err)
	}
	tampered := append([]byte(nil), original...)
	tampered[len(tampered)-2] ^= 0x01
	if err := os.WriteFile(noteFile, tampered, 0o600); err != nil {
		t.Fatalf("tamper note: %v", err)
	}
	tamperedReport, err := VerifyStateNotes(StateNoteVerifyOptions{Home: env.home})
	if err != nil || tamperedReport.Result != "FAIL" || len(tamperedReport.Issues) == 0 {
		t.Fatalf("tampered verify = %+v err=%v", tamperedReport, err)
	}
	if _, err := ShowStateNote(StateNoteShowOptions{Home: env.home, ID: first.NoteID}); err == nil {
		t.Fatalf("show should fail on a tampered note")
	}
	if err := os.WriteFile(noteFile, original, 0o600); err != nil {
		t.Fatalf("restore note: %v", err)
	}
	clean, err := VerifyStateNotes(StateNoteVerifyOptions{Home: env.home})
	if err != nil || clean.Result != "PASS" {
		t.Fatalf("restored verify = %+v err=%v", clean, err)
	}
}

func TestStateNoteChainTamperMatrix(t *testing.T) {
	env := newTestEnv(t, m26fixture.HomeOptions{})
	first := env.addNoteOK("baseline", "baseline1", "")
	second := env.addNoteOK("baseline", "baseline2", "")
	paths := newStatePaths(env.home)
	noteFile := paths.noteFile(first.NoteID)
	indexFile := paths.noteIndex
	noteBytes, _ := os.ReadFile(noteFile)
	indexBytes, _ := os.ReadFile(indexFile)

	restore := func(path string, data []byte) {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("restore %s: %v", path, err)
		}
	}
	verifyFails := func(name string) {
		t.Helper()
		report, err := VerifyStateNotes(StateNoteVerifyOptions{Home: env.home})
		if err != nil {
			t.Fatalf("%s: verify error %v", name, err)
		}
		if report.Result != "FAIL" || len(report.Issues) == 0 {
			t.Fatalf("%s: want FAIL with issues, got %+v", name, report)
		}
	}

	// Missing note file.
	if err := os.Remove(noteFile); err != nil {
		t.Fatalf("remove note: %v", err)
	}
	verifyFails("missing note")
	restore(noteFile, noteBytes)

	// Extra unindexed note file.
	extra := paths.noteFile("sn-20260101T000000Z-000000000001")
	restore(extra, noteBytes)
	verifyFails("extra note")
	_ = os.Remove(extra)

	// Tampered index hash for the first entry.
	lines := linesOf(indexBytes)
	var firstEntry noteIndexEntry
	if err := json.Unmarshal([]byte(lines[0]), &firstEntry); err != nil {
		t.Fatalf("parse first index entry: %v", err)
	}
	firstEntry.NoteSHA256 = strings.Repeat("0", 64)
	broken := append([]byte(nil), indexBytes...)
	broken = []byte(strings.Replace(string(broken), lines[0], mustJSON(t, firstEntry), 1))
	restore(indexFile, broken)
	verifyFails("tampered index hash")
	restore(indexFile, indexBytes)

	// Truncated index (second note unindexed).
	restore(indexFile, []byte(lines[0]+"\n"))
	verifyFails("dropped index row")
	restore(indexFile, indexBytes)

	// Tampered note in the middle: formatting change with valid JSON must still fail.
	var note StateNote
	if err := json.Unmarshal(noteBytes, &note); err != nil {
		t.Fatalf("parse note: %v", err)
	}
	pretty := bytes.ReplaceAll(noteBytes, []byte("\n  "), []byte("\n    "))
	restore(noteFile, pretty)
	verifyFails("reformatted note")
	restore(noteFile, noteBytes)

	// Tampered note content (prefix change breaks the canonical hash and chain).
	restore(noteFile, bytes.Replace(noteBytes, []byte("baseline"), []byte("baselin3"), 1))
	verifyFails("edited note")
	restore(noteFile, noteBytes)

	// Back to clean.
	clean, err := VerifyStateNotes(StateNoteVerifyOptions{Home: env.home, ID: second.NoteID})
	if err != nil || clean.Result != "PASS" || clean.Notes != 2 {
		t.Fatalf("clean verify = %+v err=%v", clean, err)
	}
}

// --- observers --------------------------------------------------------------

func TestObserverLifecycleAndRedaction(t *testing.T) {
	env := newTestEnv(t, m26fixture.HomeOptions{})
	env.addNoteOK("baseline", "baseline1", "")
	checkpoint := env.createCheckpoint(true, true)
	plan := env.newPlan(checkpoint.CheckpointID)

	observerID, draftPath := env.writeObserver(plan.PlanID, "green")
	if !strings.HasPrefix(observerID, "obs-") || !validSafeID(observerID) {
		t.Fatalf("observer id = %q", observerID)
	}
	verify, err := VerifyObservers(ObserverVerifyOptions{Home: env.home})
	if err != nil || verify.Result != "PASS" || verify.Observers != 1 {
		t.Fatalf("observer verify = %+v err=%v", verify, err)
	}
	note, err := ShowObserverNote(ObserverShowOptions{Home: env.home, ID: observerID})
	if err != nil {
		t.Fatalf("observer show: %v", err)
	}
	full := mustJSON(t, note)
	if !strings.Contains(full, m26fixture.ObserverSentinel) {
		t.Fatalf("full observer note missing prose: %s", full)
	}
	redacted := RedactObserverNote(note)
	redactedJSON := mustJSON(t, redacted)
	if strings.Contains(redactedJSON, m26fixture.ObserverSentinel) {
		t.Fatalf("redacted observer view leaked prose: %s", redactedJSON)
	}
	if redacted.Verdict != "green" || redacted.Observed.Tone.SHA256 == "" {
		t.Fatalf("redacted observer view = %+v", redacted)
	}
	list, err := ListObservers(ObserverListOptions{Home: env.home})
	if err != nil || list.Count != 1 || list.Observers[0].ObserverID != observerID {
		t.Fatalf("observer list = %+v err=%v", list, err)
	}
	assertNoSecretLeak(t, mustJSON(t, list), "observer list")

	// Observer prose must not be in the log or the log's verification output.
	logBytes, err := os.ReadFile(filepath.Join(env.home, "state", "self-edit-log.jsonl"))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	assertNoSecretLeak(t, string(logBytes), "self-edit log")
	logReport, err := VerifyLog(LogVerifyOptions{Home: env.home})
	if err != nil || logReport.Result != "PASS" {
		t.Fatalf("log verify = %+v err=%v", logReport, err)
	}
	assertNoSecretLeak(t, mustJSON(t, logReport), "log verify report")

	// Wrong observer name is refused (the plan named Astra).
	wrongPath := filepath.Join(env.drafts, "observer-wrong.json")
	if err := m26fixture.WriteObserverDraft(wrongPath, plan.PlanID, "green", "Mallory"); err != nil {
		t.Fatalf("write wrong observer: %v", err)
	}
	_, err = AddObserverNote(ObserverAddOptions{ObserveOptions: env.observe(), From: wrongPath, PlanID: plan.PlanID, Operator: "mallory", Confirm: true})
	requireRefusal(t, err, "observer name mismatch")

	// The line cannot be its own observer.
	linPath := filepath.Join(env.drafts, "observer-lin.json")
	if err := m26fixture.WriteObserverDraft(linPath, plan.PlanID, "green", "lin"); err != nil {
		t.Fatalf("write lin observer: %v", err)
	}
	_, err = AddObserverNote(ObserverAddOptions{ObserveOptions: env.observe(), From: linPath, PlanID: plan.PlanID, Operator: "dima", Confirm: true})
	requireRefusal(t, err, "lin as observer")

	// Missing declaration / plan / operator gates.
	var draft map[string]any
	raw, _ := os.ReadFile(draftPath)
	if err := json.Unmarshal(raw, &draft); err != nil {
		t.Fatalf("parse observer draft: %v", err)
	}
	delete(draft, "independent")
	data, _ := json.Marshal(draft)
	missingDecl := filepath.Join(env.drafts, "observer-missing-decl.json")
	_ = os.WriteFile(missingDecl, data, 0o600)
	_, err = AddObserverNote(ObserverAddOptions{ObserveOptions: env.observe(), From: missingDecl, PlanID: plan.PlanID, Operator: "astra", Confirm: true})
	requireUsage(t, err, "observer missing declaration")
	_, err = AddObserverNote(ObserverAddOptions{ObserveOptions: env.observe(), From: draftPath, PlanID: "", Operator: "astra", Confirm: true})
	requireUsage(t, err, "observer missing plan")
	_, err = AddObserverNote(ObserverAddOptions{ObserveOptions: env.observe(), From: draftPath, PlanID: plan.PlanID})
	requireRefusal(t, err, "observer missing operator")

	// Spoofed machine fields are refused.
	raw, _ = os.ReadFile(draftPath)
	draft = map[string]any{}
	_ = json.Unmarshal(raw, &draft)
	draft["observerId"] = "obs-forged"
	data, _ = json.Marshal(draft)
	spoof := filepath.Join(env.drafts, "observer-spoof.json")
	_ = os.WriteFile(spoof, data, 0o600)
	_, err = AddObserverNote(ObserverAddOptions{ObserveOptions: env.observe(), From: spoof, PlanID: plan.PlanID, Operator: "astra", Confirm: true})
	requireUsage(t, err, "observer spoof")

	// Secret in observer prose is refused without echoing the value.
	raw, _ = os.ReadFile(draftPath)
	draft = map[string]any{}
	_ = json.Unmarshal(raw, &draft)
	observed := draft["observed"].(map[string]any)
	observed["tone"] = "leaked: " + m26fixture.SecretSentinel
	data, _ = json.Marshal(draft)
	secret := filepath.Join(env.drafts, "observer-secret.json")
	_ = os.WriteFile(secret, data, 0o600)
	_, err = AddObserverNote(ObserverAddOptions{ObserveOptions: env.observe(), From: secret, PlanID: plan.PlanID, Operator: "astra", Confirm: true})
	requireRefusal(t, err, "observer secret")
	if strings.Contains(err.Error(), m26fixture.SecretSentinel) {
		t.Fatalf("observer secret leaked: %v", err)
	}

	// Tampered observer file is detected by observer verify and log verify.
	observerFile := filepath.Join(env.home, "state", "observers", observerID+".json")
	original, _ := os.ReadFile(observerFile)
	tampered := bytes.Replace(original, []byte("warm and specific"), []byte("warm and scripted"), 1)
	if err := os.WriteFile(observerFile, tampered, 0o600); err != nil {
		t.Fatalf("tamper observer: %v", err)
	}
	tamperedVerify, err := VerifyObservers(ObserverVerifyOptions{Home: env.home})
	if err != nil || tamperedVerify.Result != "FAIL" {
		t.Fatalf("tampered observer verify = %+v err=%v", tamperedVerify, err)
	}
	logTampered, err := VerifyLog(LogVerifyOptions{Home: env.home})
	if err != nil || logTampered.Result != "FAIL" {
		t.Fatalf("tampered observer log verify = %+v err=%v", logTampered, err)
	}
	if err := os.WriteFile(observerFile, original, 0o600); err != nil {
		t.Fatalf("restore observer: %v", err)
	}

	// A red observer is accepted as a record (the veto is read by drift/close).
	redID, _ := env.writeObserver(plan.PlanID, "red")
	red, err := ShowObserverNote(ObserverShowOptions{Home: env.home, ID: redID})
	if err != nil || red.Verdict != "red" || len(red.Observed.RedFlags) == 0 {
		t.Fatalf("red observer = %+v err=%v", red, err)
	}
}

// --- checkpoints ------------------------------------------------------------

func TestCheckpointCreateVerifyShowAndTamper(t *testing.T) {
	env := newTestEnv(t, m26fixture.HomeOptions{})
	before := treeHash(t, env.home, true)
	env.addNoteOK("baseline", "baseline1", "")

	record := env.createCheckpoint(true, true)
	if record.Action != "checkpoint create" || record.LineID != m26fixture.DefaultLineID {
		t.Fatalf("checkpoint record = %+v", record)
	}
	if !record.Rollback.Drilled || record.Rollback.DrillRef == "" || len(record.Rollback.RestoreSteps) == 0 {
		t.Fatalf("rollback metadata = %+v", record.Rollback)
	}
	if !record.Weights.Scanned || len(record.Weights.Files) != 2 {
		t.Fatalf("weight pins = %+v", record.Weights)
	}
	if !record.State.Copied || len(record.State.Files) == 0 || record.State.NoteCount != 1 {
		t.Fatalf("state copy = %+v", record.State)
	}
	if !record.Privacy.ContainsPrivateState || !record.Privacy.OvertonesInCheckpoint || !record.Privacy.M25BundleExcludesState {
		t.Fatalf("checkpoint privacy = %+v", record.Privacy)
	}
	if !record.Bundle.ReadOnlySource {
		// The home is a temp dir, not under a live fence; readOnlySource is false
		// unless an external live store was read.
	}
	// The bundle must exclude state/ and weight bytes; the checkpoint state copy
	// carries the private notes.
	bundleHome := filepath.Join(record.Backup.BundleDir, "home")
	if _, err := os.Stat(filepath.Join(bundleHome, "state")); !os.IsNotExist(err) {
		t.Fatalf("M25 bundle must exclude state/")
	}
	if _, err := os.Stat(filepath.Join(bundleHome, "adapters", "bank", m26fixture.DefaultAdapterID, "adapter", "adapter_model.safetensors")); !os.IsNotExist(err) {
		t.Fatalf("M25 bundle must exclude weight bytes")
	}
	if _, err := os.Stat(filepath.Join(record.Backup.StateDir, "notes", "index.jsonl")); err != nil {
		t.Fatalf("state copy missing notes index: %v", err)
	}
	if _, err := os.Stat(filepath.Join(record.Backup.StateDir, StateLockName)); !os.IsNotExist(err) {
		t.Fatalf("state copy must not include the live state lock")
	}
	assertSameTree(t, before, treeHash(t, env.home, true), "checkpoint create read-only home")

	verify, err := VerifyCheckpoint(CheckpointVerifyOptions{Home: env.home, ID: record.CheckpointID})
	if err != nil || verify.Result != "PASS" || verify.BundleResult != "PASS" || len(verify.Issues) != 0 {
		t.Fatalf("checkpoint verify = %+v err=%v", verify, err)
	}
	shown, err := ShowCheckpoint(ShowCheckpointOptions{Home: env.home, ID: record.CheckpointID})
	if err != nil || shown.SHA256 != record.SHA256 {
		t.Fatalf("checkpoint show = %+v err=%v", shown, err)
	}

	restore := func(path string, data []byte) {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("restore %s: %v", path, err)
		}
	}
	verifyFails := func(name string) {
		t.Helper()
		report, err := VerifyCheckpoint(CheckpointVerifyOptions{Home: env.home, ID: record.CheckpointID})
		if err != nil {
			t.Fatalf("%s: verify error %v", name, err)
		}
		if report.Result != "FAIL" || len(report.Issues) == 0 {
			t.Fatalf("%s: want FAIL, got %+v", name, report)
		}
	}

	// Tampered weight file.
	weightFile := filepath.Join(env.weights, "adapter_model.safetensors")
	weightBefore, _ := os.ReadFile(weightFile)
	if err := os.WriteFile(weightFile, append(weightBefore, 'x'), 0o600); err != nil {
		t.Fatalf("tamper weight: %v", err)
	}
	verifyFails("tampered weight")
	restore(weightFile, weightBefore)

	// Tampered state copy.
	stateFile := filepath.Join(record.Backup.StateDir, record.State.Files[0].Path)
	stateBefore, _ := os.ReadFile(stateFile)
	if err := os.WriteFile(stateFile, append(stateBefore, ' '), 0o600); err != nil {
		t.Fatalf("tamper state copy: %v", err)
	}
	verifyFails("tampered state copy")
	restore(stateFile, stateBefore)

	// Tampered bundle manifest.
	manifestFile := filepath.Join(record.Backup.BundleDir, "manifest.json")
	manifestBefore, _ := os.ReadFile(manifestFile)
	if err := os.WriteFile(manifestFile, bytes.Replace(manifestBefore, []byte(m26fixture.DefaultLineID), []byte("lin-tampered"), 1), 0o600); err != nil {
		t.Fatalf("tamper manifest: %v", err)
	}
	verifyFails("tampered bundle manifest")
	restore(manifestFile, manifestBefore)

	// Tampered output checksum.
	shaFile := filepath.Join(record.Backup.CheckpointDir, CheckpointSHA256Name)
	shaBefore, _ := os.ReadFile(shaFile)
	if err := os.WriteFile(shaFile, []byte(strings.Repeat("0", 64)+"  checkpoint.json\n"), 0o600); err != nil {
		t.Fatalf("tamper checksum: %v", err)
	}
	verifyFails("tampered output checksum")
	restore(shaFile, shaBefore)

	// Tampered home record (self-hash broken): show/verify fail as data errors.
	homeRecord := filepath.Join(env.home, "state", "checkpoints", record.CheckpointID+".json")
	recordBefore, _ := os.ReadFile(homeRecord)
	if err := os.WriteFile(homeRecord, bytes.Replace(recordBefore, []byte("\"createdBy\": \"dima\""), []byte("\"createdBy\": \"mallory\""), 1), 0o600); err != nil {
		t.Fatalf("tamper record: %v", err)
	}
	if _, err := ShowCheckpoint(ShowCheckpointOptions{Home: env.home, ID: record.CheckpointID}); err == nil {
		t.Fatalf("show should fail on a tampered checkpoint record")
	}
	if _, err := VerifyCheckpoint(CheckpointVerifyOptions{Home: env.home, ID: record.CheckpointID}); err == nil {
		t.Fatalf("verify should fail on a tampered checkpoint record")
	}
	restore(homeRecord, recordBefore)

	// Clean again.
	clean, err := VerifyCheckpoint(CheckpointVerifyOptions{Home: env.home, ID: record.CheckpointID})
	if err != nil || clean.Result != "PASS" {
		t.Fatalf("clean checkpoint verify = %+v err=%v", clean, err)
	}
}

func TestCheckpointGatesAndColdHome(t *testing.T) {
	env := newTestEnv(t, m26fixture.HomeOptions{})
	env.addNoteOK("baseline", "baseline1", "")

	// Operator/confirm gates.
	opts := env.checkpointOptions("ckpt-noconfirm", true, true)
	opts.Confirm = false
	_, err := CreateCheckpoint(opts)
	requireRefusal(t, err, "checkpoint without confirm")
	opts = env.checkpointOptions("ckpt-noop", true, true)
	opts.Operator = ""
	_, err = CreateCheckpoint(opts)
	requireRefusal(t, err, "checkpoint without operator")

	// Output inside the home is refused; non-empty output is refused.
	opts = env.checkpointOptions("ckpt", true, true)
	opts.Out = filepath.Join(env.home, "nested-ckpt")
	_, err = CreateCheckpoint(opts)
	requireRefusal(t, err, "checkpoint out inside home")
	nonEmpty := filepath.Join(env.root, "nonempty")
	if err := os.MkdirAll(nonEmpty, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	_ = os.WriteFile(filepath.Join(nonEmpty, "x.txt"), []byte("x"), 0o600)
	opts = env.checkpointOptions("nonempty", true, true)
	_, err = CreateCheckpoint(opts)
	requireRefusal(t, err, "checkpoint non-empty out")

	// Missing / empty weights dir and missing backup path are data errors.
	opts = env.checkpointOptions("ckpt-missing-weights", true, true)
	opts.WeightsDir = filepath.Join(env.root, "no-such-weights")
	_, err = CreateCheckpoint(opts)
	requireData(t, err, "checkpoint missing weights")
	emptyWeights := filepath.Join(env.root, "empty-weights")
	_ = os.MkdirAll(emptyWeights, 0o755)
	opts = env.checkpointOptions("ckpt-empty-weights", true, true)
	opts.WeightsDir = emptyWeights
	_, err = CreateCheckpoint(opts)
	requireData(t, err, "checkpoint empty weights")
	opts = env.checkpointOptions("ckpt-missing-backup", true, true)
	opts.HomeBackup = filepath.Join(env.root, "no-such-backup")
	_, err = CreateCheckpoint(opts)
	requireData(t, err, "checkpoint missing backup")

	// Live-fenced output is refused (temp DSH_HOME sentinel; never a real home).
	live := filepath.Join(env.root, "live-sentinel")
	if err := os.MkdirAll(live, 0o755); err != nil {
		t.Fatalf("mkdir live sentinel: %v", err)
	}
	_ = os.WriteFile(filepath.Join(live, "sentinel.txt"), []byte(m26fixture.LiveSentinel+"\n"), 0o600)
	liveBefore := treeHash(t, live, false)
	t.Setenv("DSH_HOME", live)
	opts = env.checkpointOptions("ckpt", true, true)
	opts.Out = filepath.Join(live, "ckpt")
	_, err = CreateCheckpoint(opts)
	requireRefusal(t, err, "checkpoint out inside live fence")
	assertSameTree(t, liveBefore, treeHash(t, live, false), "live sentinel home")
	t.Setenv("DSH_HOME", "")

	// Cold-home gates: an adapter bank lock and a held session write lease.
	bankLock := filepath.Join(env.home, "adapters", "bank.lock")
	if err := os.WriteFile(bankLock, []byte("pid=99999\n"), 0o600); err != nil {
		t.Fatalf("write bank lock: %v", err)
	}
	opts = env.checkpointOptions("ckpt-cold", true, true)
	_, err = CreateCheckpoint(opts)
	requireRefusal(t, err, "checkpoint with bank lock")
	report := CheckCold(env.home)
	if report.Cold || len(report.Reasons) == 0 {
		t.Fatalf("cold report with bank lock = %+v", report)
	}
	_ = os.Remove(bankLock)

	cwd := filepath.Join(env.root, "workspace")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	writer, err := journal.CreateSession(env.home, journal.SessionHeader{ID: "session-hold", Cwd: cwd})
	if err != nil {
		t.Fatalf("create session writer: %v", err)
	}
	// While the line is live: plan/checkpoint mutations refuse, state-note add
	// still works (state-only) and the rest of the home is untouched.
	report = CheckCold(env.home)
	if report.Cold || len(report.Reasons) == 0 {
		t.Fatalf("cold report with held lease = %+v", report)
	}
	opts = env.checkpointOptions("ckpt-live", true, true)
	_, err = CreateCheckpoint(opts)
	requireRefusal(t, err, "checkpoint while session lease held")
	nonStateBefore := treeHash(t, env.home, true)
	liveNote := env.addNoteOK("baseline", "baseline2", "")
	if liveNote.ChainSeq == 0 {
		t.Fatalf("state-note add while live failed: %+v", liveNote)
	}
	assertSameTree(t, nonStateBefore, treeHash(t, env.home, true), "state-note add while live")
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	// Cold again: checkpoint create succeeds, and the new session is in the bundle.
	record, err := CreateCheckpoint(env.checkpointOptions("ckpt-after-close", true, true))
	if err != nil {
		t.Fatalf("checkpoint after close: %v", err)
	}
	if record.State.NoteCount != 2 {
		t.Fatalf("checkpoint state note count = %d, want 2", record.State.NoteCount)
	}
}
