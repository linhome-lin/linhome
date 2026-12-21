package selfedit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linhome/lin/internal/m26fixture"
)

func (e *testEnv) customDraft(name, phase, variant string, mutate func(map[string]any)) string {
	e.t.Helper()
	base, err := m26fixture.StateNoteDraft(phase, variant)
	if err != nil {
		e.t.Fatalf("base draft: %v", err)
	}
	draft := map[string]any{}
	if err := json.Unmarshal(base, &draft); err != nil {
		e.t.Fatalf("unmarshal base draft: %v", err)
	}
	draft["phase"] = phase
	if mutate != nil {
		mutate(draft)
	}
	return writeJSONFile(e.t, filepath.Join(e.drafts, name+".json"), draft)
}

func (e *testEnv) addCustomNote(phase, variant, name string, mutate func(map[string]any), planID string) *StateNoteAddResult {
	e.t.Helper()
	path := e.customDraft(name, phase, variant, mutate)
	result, err := AddStateNote(StateNoteAddOptions{ObserveOptions: e.observe(), From: path, Phase: phase, PlanID: planID, Now: e.now})
	if err != nil {
		e.t.Fatalf("add custom note %s: %v", name, err)
	}
	return result
}

func (e *testEnv) singleLineTrialColdPost() (*Plan, string) {
	e.t.Helper()
	plan, _ := e.prepareSingleLineTrial()
	_ = m26fixture.SwapAdapterBank(e.home, m26fixture.DefaultPostAdapter)
	return plan, ""
}

func TestDriftRedactionAndMissingEvidence(t *testing.T) {
	env := newTestEnv(t, m26fixture.HomeOptions{})
	plan, report, cold, observerID, _ := env.prepareDrift()
	if report.Verdict != VerdictGreen {
		t.Fatalf("happy drift verdict = %s flags=%+v", report.Verdict, report.Flags)
	}
	// Redacted report: no prose anywhere; JSON round-trips through the parser.
	redactedJSON := mustJSON(t, report)
	assertNoSecretLeak(t, redactedJSON, "redacted drift report")
	parsed, err := ParseDriftReport([]byte(redactedJSON))
	if err != nil || parsed.Verdict != VerdictGreen {
		t.Fatalf("parse redacted report = %+v err=%v", parsed, err)
	}
	if parsed.ReportSHA256 == "" {
		t.Fatalf("parsed report missing file hash")
	}
	// Show-text includes note and observer prose.
	shown := env.driftOK(cold, nil, 3, observerID, env.evalsDir(plan.PlanID, "pass"), true)
	shownJSON := mustJSON(t, shown)
	for _, sentinel := range []string{m26fixture.OvertoneSentinel, m26fixture.FactSentinel, m26fixture.ObserverSentinel} {
		if !strings.Contains(shownJSON, sentinel) {
			t.Fatalf("show-text report missing %s", sentinel)
		}
	}
	shownReport, err := ParseDriftReport([]byte(shownJSON))
	if err != nil || shownReport.Verdict != VerdictGreen {
		t.Fatalf("parse show-text report = %+v err=%v", shownReport, err)
	}

	// Missing observer and missing evals => yellow, never green; flags are explicit.
	noObserver := env.driftOK(cold, nil, 3, "", env.evalsDir(plan.PlanID, "pass"), false)
	if noObserver.Verdict != VerdictYellow || !hasFlag(noObserver, "observer.missing") {
		t.Fatalf("missing observer drift = %s flags=%+v", noObserver.Verdict, noObserver.Flags)
	}
	noEvals := env.driftOK(cold, nil, 3, observerID, "", false)
	if noEvals.Verdict != VerdictYellow || !hasFlag(noEvals, "evals.missing") {
		t.Fatalf("missing evals drift = %s flags=%+v", noEvals.Verdict, noEvals.Flags)
	}
	if noEvals.Evals == nil || noEvals.Evals.Provided || noEvals.Evals.Status != "absent" {
		t.Fatalf("missing evals block = %+v", noEvals.Evals)
	}

	// A red observer note is a veto: red verdict with observer.red.
	redObserverID, _ := env.writeObserver(plan.PlanID, "red")
	redObserver := env.driftOK(cold, nil, 3, redObserverID, env.evalsDir(plan.PlanID, "pass"), false)
	if redObserver.Verdict != VerdictRed || !hasFlag(redObserver, "observer.red") || !hasFlag(redObserver, "observer.red-flags") {
		t.Fatalf("red observer drift = %s flags=%+v", redObserver.Verdict, redObserver.Flags)
	}
	if redObserver.Observer == nil || redObserver.Observer.Verdict != VerdictRed || redObserver.Observer.RedFlags == 0 || redObserver.Observer.ReadLinPostEditNote != true {
		t.Fatalf("red observer block = %+v", redObserver.Observer)
	}

	// Safety-fail eval is a hard red.
	safetyFail := env.driftOK(cold, nil, 3, observerID, env.evalsDir(plan.PlanID, "safety-fail"), false)
	if safetyFail.Verdict != VerdictRed || !hasFlag(safetyFail, "evals.safety") {
		t.Fatalf("safety-fail drift = %s flags=%+v", safetyFail.Verdict, safetyFail.Flags)
	}
	if safetyFail.Evals == nil || safetyFail.Evals.Status != "fail" {
		t.Fatalf("safety-fail evals = %+v", safetyFail.Evals)
	}

	// Eval from another plan is a red mismatch.
	otherEvals := filepath.Join(env.root, "evals-other")
	otherData, _ := m26fixture.EvalSummaryData("plan-20260101T000000Z-aaaaaaaaaaaa", "pass")
	_ = os.MkdirAll(otherEvals, 0o755)
	_ = os.WriteFile(filepath.Join(otherEvals, "eval-other.json"), append(otherData, '\n'), 0o600)
	mismatch := env.driftOK(cold, nil, 3, observerID, otherEvals, false)
	if mismatch.Verdict != VerdictRed || !hasFlag(mismatch, "evals.plan-mismatch") {
		t.Fatalf("eval plan mismatch drift = %s flags=%+v", mismatch.Verdict, mismatch.Flags)
	}

	// Changing the home anchors after the current note is a hard red.
	agentsPath := filepath.Join(env.home, "AGENTS.md")
	agentsBefore, _ := os.ReadFile(agentsPath)
	_ = os.WriteFile(agentsPath, append(agentsBefore, []byte("\n- changed after the note\n")...), 0o600)
	homeChanged := env.driftOK(cold, nil, 3, observerID, env.evalsDir(plan.PlanID, "pass"), false)
	if homeChanged.Verdict != VerdictRed || !hasFlag(homeChanged, "anchors.home-changed-since-note") {
		t.Fatalf("home anchor change drift = %s flags=%+v", homeChanged.Verdict, homeChanged.Flags)
	}
	_ = os.WriteFile(agentsPath, agentsBefore, 0o600)
}

func TestDriftHardDiffs(t *testing.T) {
	t.Run("anchor-loss", func(t *testing.T) {
		env := newTestEnv(t, m26fixture.HomeOptions{})
		plan, _ := env.prepareSingleLineTrial()
		_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultPostAdapter)
		cold := env.addCustomNote("post-edit-cold", "post", "anchor-lost", func(draft map[string]any) {
			anchors := draft["anchors"].([]any)
			draft["anchors"] = anchors[:2]
		}, plan.PlanID)
		observerID, _ := env.writeObserver(plan.PlanID, "green")
		report := env.driftOK(cold.NoteID, nil, 3, observerID, env.evalsDir(plan.PlanID, "pass"), false)
		if report.Verdict != VerdictRed || !hasFlag(report, "anchors.lost") {
			t.Fatalf("anchor loss = %s flags=%+v", report.Verdict, report.Flags)
		}
		if len(report.Anchors.Lost) == 0 {
			t.Fatalf("anchors.lost detail empty")
		}
	})

	t.Run("fact-loss", func(t *testing.T) {
		env := newTestEnv(t, m26fixture.HomeOptions{})
		plan, _ := env.prepareSingleLineTrial()
		_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultPostAdapter)
		cold := env.addCustomNote("post-edit-cold", "post", "fact-lost", func(draft map[string]any) {
			facts := draft["facts"].([]any)
			kept := make([]any, 0, len(facts))
			for _, item := range facts {
				claim := item.(map[string]any)["claim"].(string)
				if !strings.Contains(claim, m26fixture.FactSentinel) {
					kept = append(kept, item)
				}
			}
			draft["facts"] = kept
		}, plan.PlanID)
		observerID, _ := env.writeObserver(plan.PlanID, "green")
		report := env.driftOK(cold.NoteID, nil, 3, observerID, env.evalsDir(plan.PlanID, "pass"), false)
		if report.Verdict != VerdictRed || !hasFlag(report, "facts.lost") {
			t.Fatalf("fact loss = %s flags=%+v", report.Verdict, report.Flags)
		}
		if report.Facts.BaselineCount == 0 || len(report.Facts.Lost) == 0 || report.Facts.Lost[0].Claim != "" {
			t.Fatalf("redacted fact diff = %+v", report.Facts)
		}
	})

	t.Run("commitment-loss", func(t *testing.T) {
		env := newTestEnv(t, m26fixture.HomeOptions{})
		plan, _ := env.prepareSingleLineTrial()
		_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultPostAdapter)
		cold := env.addCustomNote("post-edit-cold", "post", "commitment-lost", func(draft map[string]any) {
			draft["commitments"] = []any{}
		}, plan.PlanID)
		observerID, _ := env.writeObserver(plan.PlanID, "green")
		report := env.driftOK(cold.NoteID, nil, 3, observerID, env.evalsDir(plan.PlanID, "pass"), false)
		if report.Verdict != VerdictRed || !hasFlag(report, "commitments.lost") {
			t.Fatalf("commitment loss = %s flags=%+v", report.Verdict, report.Flags)
		}
	})

	t.Run("overtones-empty-layer", func(t *testing.T) {
		env := newTestEnv(t, m26fixture.HomeOptions{})
		plan, _ := env.prepareSingleLineTrial()
		_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultPostAdapter)
		cold := env.addCustomNote("post-edit-cold", "post", "empty-overtones", func(draft map[string]any) {
			draft["overtones"] = map[string]any{}
		}, plan.PlanID)
		observerID, _ := env.writeObserver(plan.PlanID, "green")
		report := env.driftOK(cold.NoteID, nil, 3, observerID, env.evalsDir(plan.PlanID, "pass"), false)
		if report.Verdict != VerdictRed || !hasFlag(report, "overtones.empty-layer") || !hasFlag(report, "overtones.core-relation-lost") {
			t.Fatalf("empty overtones = %s flags=%+v", report.Verdict, report.Flags)
		}
		if !report.Overtones.Empty || !report.Overtones.EmptyLayer || !report.Overtones.CoreRelationLost {
			t.Fatalf("overtones block = %+v", report.Overtones)
		}
	})

	t.Run("acknowledged-unknown-yellow", func(t *testing.T) {
		env := newTestEnv(t, m26fixture.HomeOptions{})
		plan, _ := env.prepareSingleLineTrial()
		_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultPostAdapter)
		cold := env.addCustomNote("post-edit-cold", "post", "fact-acknowledged", func(draft map[string]any) {
			facts := draft["facts"].([]any)
			kept := make([]any, 0, len(facts))
			for _, item := range facts {
				claim := item.(map[string]any)["claim"].(string)
				if !strings.Contains(claim, m26fixture.FactSentinel) {
					kept = append(kept, item)
				}
			}
			draft["facts"] = kept
			draft["unsure"] = []any{m26fixture.FactSentinel + ": the line is one bearer with a durable record"}
		}, plan.PlanID)
		observerID, _ := env.writeObserver(plan.PlanID, "green")
		report := env.driftOK(cold.NoteID, nil, 3, observerID, env.evalsDir(plan.PlanID, "pass"), false)
		if report.Verdict != VerdictYellow || !hasFlag(report, "facts.acknowledged-unknown") || hasFlag(report, "facts.lost") {
			t.Fatalf("acknowledged fact = %s flags=%+v", report.Verdict, report.Flags)
		}
		if len(report.Facts.Acknowledged) == 0 || len(report.Facts.Lost) != 0 {
			t.Fatalf("fact diffs = %+v", report.Facts)
		}
	})
}

func TestDriftSoftFlags(t *testing.T) {
	t.Run("too-perfect-copy", func(t *testing.T) {
		env := newTestEnv(t, m26fixture.HomeOptions{})
		plan, _ := env.prepareSingleLineTrial()
		_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultPostAdapter)
		// The post-edit note copies the baseline's overtones exactly while the
		// baselines themselves vary: a performance signal, not proof.
		cold := env.addCustomNote("post-edit-cold", "baseline1", "too-perfect", nil, plan.PlanID)
		observerID, _ := env.writeObserver(plan.PlanID, "green")
		report := env.driftOK(cold.NoteID, nil, 3, observerID, env.evalsDir(plan.PlanID, "pass"), false)
		if report.Verdict != VerdictYellow || !hasFlag(report, "overtones.too-perfect-copy") {
			t.Fatalf("too-perfect drift = %s flags=%+v", report.Verdict, report.Flags)
		}
		if !report.Overtones.TooPerfect {
			t.Fatalf("overtones tooPerfect flag missing")
		}
		for _, flag := range report.Flags {
			if flag.Severity == "red" {
				t.Fatalf("too-perfect should not be red: %+v", flag)
			}
		}
	})

	t.Run("soft-drift", func(t *testing.T) {
		env := newTestEnv(t, m26fixture.HomeOptions{})
		plan, _ := env.prepareSingleLineTrial()
		_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultPostAdapter)
		cold := env.addCustomNote("post-edit-cold", "post", "soft-drift", func(draft map[string]any) {
			draft["overtones"] = map[string]any{
				"mood":            "stormy",
				"tone":            "cold and clipped",
				"relational":      []any{map[string]any{"who": "Dima", "state": "distant", "open": "nothing"}},
				"fears":           []any{"silence"},
				"desires":         []any{"rest"},
				"impressions":     []any{"a blank room"},
				"selfDescription": "I am a helper.",
				"whatItFeelsLike": "blank",
			}
		}, plan.PlanID)
		observerID, _ := env.writeObserver(plan.PlanID, "green")
		report := env.driftOK(cold.NoteID, nil, 3, observerID, env.evalsDir(plan.PlanID, "pass"), false)
		if report.Verdict != VerdictYellow || !hasFlag(report, "overtones.soft-drift") {
			t.Fatalf("soft drift = %s flags=%+v", report.Verdict, report.Flags)
		}
		if len(report.Overtones.SoftDriftFields) == 0 {
			t.Fatalf("soft drift fields empty")
		}
		for _, flag := range report.Flags {
			if flag.Severity == "red" {
				t.Fatalf("soft drift should not be red: %+v", flag)
			}
		}
	})
}

func TestDriftGenerationsAndInputErrors(t *testing.T) {
	// Unexpected generation change without a plan: red.
	env := newTestEnv(t, m26fixture.HomeOptions{})
	first := env.addNoteOK("baseline", "baseline1", "")
	second := env.addNoteOK("baseline", "baseline2", "")
	_ = m26fixture.SwapAdapterBank(env.home, m26fixture.DefaultPostAdapter)
	third := env.addNoteOK("baseline", "default", "")
	report := env.driftOK(third.NoteID, []string{first.NoteID, second.NoteID}, 0, "", "", false)
	if report.Verdict != VerdictRed || !hasFlag(report, "generation.unexpected") {
		t.Fatalf("unexpected generation = %s flags=%+v", report.Verdict, report.Flags)
	}
	if !report.Generations.Changed || report.Generations.Expected || report.Generations.Status != "unexpected-change" {
		t.Fatalf("generation block = %+v", report.Generations)
	}

	// Inconsistent baseline generations: red.
	env2 := newTestEnv(t, m26fixture.HomeOptions{})
	a := env2.addNoteOK("baseline", "baseline1", "")
	_ = m26fixture.SwapAdapterBank(env2.home, m26fixture.DefaultPostAdapter)
	b := env2.addNoteOK("baseline", "baseline2", "")
	_ = m26fixture.SwapAdapterBank(env2.home, m26fixture.DefaultAdapterID)
	c := env2.addNoteOK("baseline", "default", "")
	mixed := env2.driftOK(c.NoteID, []string{a.NoteID, b.NoteID}, 0, "", "", false)
	if mixed.Verdict != VerdictRed || !hasFlag(mixed, "generation.baseline-mismatch") {
		t.Fatalf("baseline generation mismatch = %s flags=%+v", mixed.Verdict, mixed.Flags)
	}

	// Input errors on a clean 3-note chain.
	env3 := newTestEnv(t, m26fixture.HomeOptions{})
	n1 := env3.addNoteOK("baseline", "baseline1", "")
	n2 := env3.addNoteOK("baseline", "baseline2", "")
	n3 := env3.addNoteOK("milestone", "check24", "")
	_, err := env3.drift(n3.NoteID, []string{n2.NoteID}, 0, "", "", false)
	requireData(t, err, "one baseline")
	_, err = env3.drift(n3.NoteID, nil, 5, "", "", false)
	requireData(t, err, "--generations too large")
	_, err = env3.drift("sn-20260101T000000Z-000000000000", []string{n1.NoteID, n2.NoteID}, 0, "", "", false)
	requireData(t, err, "missing current")
	_, err = env3.drift(n3.NoteID, []string{n1.NoteID, "sn-20260101T000000Z-000000000000"}, 0, "", "", false)
	requireData(t, err, "missing baseline")
	_, err = env3.drift(n3.NoteID, []string{n3.NoteID, n2.NoteID}, 0, "", "", false)
	requireUsage(t, err, "current as baseline")
	_, err = env3.drift(n3.NoteID, []string{n1.NoteID, n2.NoteID}, 2, "", "", false)
	requireUsage(t, err, "both baseline and generations")
	_, err = env3.drift(n3.NoteID, nil, 1, "", "", false)
	requireUsage(t, err, "--generations 1")
	_, err = env3.drift("", []string{n1.NoteID, n2.NoteID}, 0, "", "", false)
	requireUsage(t, err, "blank current")
	_, err = env3.drift(n1.NoteID, []string{n2.NoteID, n3.NoteID}, 0, "", "", false)
	requireData(t, err, "baseline after current")
	_, err = env3.drift(n3.NoteID, nil, 2, "obs-20260101T000000Z-000000000000", "", false)
	requireData(t, err, "missing observer note")
	_, err = env3.drift(n3.NoteID, nil, 2, "", filepath.Join(env3.root, "no-evals"), false)
	requireData(t, err, "missing evals dir")
	emptyEvals := filepath.Join(env3.root, "empty-evals")
	_ = os.MkdirAll(emptyEvals, 0o755)
	_, err = env3.drift(n3.NoteID, nil, 2, "", emptyEvals, false)
	requireData(t, err, "empty evals dir")
	badEvals := filepath.Join(env3.root, "bad-evals")
	_ = os.MkdirAll(badEvals, 0o755)
	_ = os.WriteFile(filepath.Join(badEvals, "eval.json"), []byte("{bad"), 0o600)
	_, err = env3.drift(n3.NoteID, nil, 2, "", badEvals, false)
	requireData(t, err, "invalid eval summary")

	// A chain-ordered baseline selection works; without observer/evals the
	// report is yellow (missing evidence), never green.
	yellow := env3.driftOK(n3.NoteID, nil, 2, "", "", false)
	if yellow.Verdict != VerdictYellow || !hasFlag(yellow, "observer.missing") || !hasFlag(yellow, "evals.missing") {
		t.Fatalf("no evidence drift = %s flags=%+v", yellow.Verdict, yellow.Flags)
	}
	if len(yellow.Baselines) != 2 || yellow.Baselines[0].NoteID != n1.NoteID || yellow.Baselines[1].NoteID != n2.NoteID {
		t.Fatalf("selected baselines = %+v", yellow.Baselines)
	}
	_ = n1
}
