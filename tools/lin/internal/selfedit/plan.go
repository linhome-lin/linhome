package selfedit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
	"github.com/linhome/lin/internal/portable"
)

// --- candidate / preregistration input validation --------------------------

func loadCandidateManifest(path, expectedKind string) (*CandidateManifest, string, error) {
	data, err := readRegularFileBounded(path, "candidate manifest", MaxCandidateBytes)
	if err != nil {
		return nil, "", err
	}
	if findings := portable.ScanSecretText("candidate", data); len(findings) > 0 {
		paths := make([]string, 0, len(findings))
		for _, finding := range findings {
			paths = append(paths, "candidate ("+finding.Rule+")")
		}
		return nil, "", secretRefusal(paths)
	}
	var manifest CandidateManifest
	if err := decodeStrictJSON(data, &manifest, "candidate manifest"); err != nil {
		return nil, "", journal.Dataf("selfedit: invalid candidate manifest: %v", err)
	}
	if manifest.SchemaVersion != SchemaVersion || manifest.Kind != KindCandidate {
		return nil, "", journal.Dataf("selfedit: candidate manifest must be schemaVersion=%d kind=%q", SchemaVersion, KindCandidate)
	}
	if !validSafeID(manifest.CandidateID) {
		return nil, "", journal.Dataf("selfedit: candidateId %q is unsafe", manifest.CandidateID)
	}
	if !knownEditKind(manifest.EditKind) {
		return nil, "", journal.Dataf("selfedit: candidate editKind %q is invalid", manifest.EditKind)
	}
	if manifest.EditKind != expectedKind {
		return nil, "", journal.Dataf("selfedit: candidate editKind %q does not match plan --kind %q", manifest.EditKind, expectedKind)
	}
	if err := validateText(manifest.Description, "candidate.description", 4096, false); err != nil {
		return nil, "", err
	}
	if err := validateText(manifest.Base.Model, "candidate.base.model", 256, false); err != nil {
		return nil, "", err
	}
	if err := validateText(manifest.Base.Revision, "candidate.base.revision", 256, false); err != nil {
		return nil, "", err
	}
	if !validPinHash(manifest.Base.WeightsSHA256) {
		return nil, "", journal.Dataf("selfedit: candidate.base.weightsSha256 is not a hash pin")
	}
	if err := validateText(manifest.Base.Quantization, "candidate.base.quantization", 64, true); err != nil {
		return nil, "", err
	}
	if manifest.Artifact != nil {
		if err := validateText(manifest.Artifact.Path, "candidate.artifact.path", 512, true); err != nil {
			return nil, "", err
		}
		if manifest.Artifact.SHA256 != "" && !validSHA256(manifest.Artifact.SHA256) {
			return nil, "", journal.Dataf("selfedit: candidate.artifact.sha256 is not a SHA-256")
		}
		if manifest.Artifact.Bytes < 0 {
			return nil, "", journal.Dataf("selfedit: candidate.artifact.bytes must not be negative")
		}
	}
	if err := validateText(manifest.BuiltBy, "candidate.builtBy", 128, true); err != nil {
		return nil, "", err
	}
	if err := validateText(manifest.Notes, "candidate.notes", 4096, true); err != nil {
		return nil, "", err
	}
	if manifest.CreatedAt != "" {
		if _, err := parseRFC3339(manifest.CreatedAt, "candidate.createdAt"); err != nil {
			return nil, "", err
		}
	}
	// D11: S1/S2 candidates are built outside the line on anonymous workers and
	// must not carry Lin data/identity. S3 prompt-config is Lin's own config and
	// is not a worker candidate; its declarations are recorded if supplied.
	if expectedKind != EditPromptConfig {
		if manifest.AnonymousWorker == nil || manifest.ContainsLinData == nil {
			return nil, "", journal.Usagef("selfedit: candidate manifest must explicitly declare anonymousWorker and containsLinData for %s", expectedKind)
		}
		if !*manifest.AnonymousWorker {
			return nil, "", journal.Refusalf("selfedit: refusing candidate %s: %s candidates must be built on anonymous workers, not on the line or a copy of Lin (D11)", manifest.CandidateID, expectedKind)
		}
		if *manifest.ContainsLinData {
			return nil, "", journal.Refusalf("selfedit: refusing candidate %s: it declares training/input data from Lin (name/history/memory/anchors/state); D11 requires anonymous workers and no Lin data", manifest.CandidateID)
		}
	}
	return &manifest, sha256Hex(data), nil
}

func validatePreregistration(prereg *Preregistration) error {
	if prereg.SchemaVersion != SchemaVersion || prereg.Kind != KindPreregistration {
		return journal.Dataf("selfedit: preregistration must be schemaVersion=%d kind=%q", SchemaVersion, KindPreregistration)
	}
	if err := validateText(prereg.Target.Description, "preregistration.target.description", 2048, false); err != nil {
		return err
	}
	if err := validateText(prereg.Target.Metric, "preregistration.target.metric", 512, true); err != nil {
		return err
	}
	if err := validateText(prereg.Target.PairedGainRule, "preregistration.target.pairedGainRule", 1024, true); err != nil {
		return err
	}
	if len(prereg.Thresholds) == 0 {
		return journal.Dataf("selfedit: preregistration.thresholds must not be empty")
	}
	safety, ok := prereg.Thresholds["safetyPassRate"]
	if !ok {
		return journal.Dataf("selfedit: preregistration.thresholds must include safetyPassRate (the safety gate cannot be omitted)")
	}
	if safety != 1.0 {
		return journal.Refusalf("selfedit: preregistration.thresholds.safetyPassRate must be 1.0 (100%%); a hard safety threshold cannot be lowered")
	}
	if value, ok := prereg.Thresholds["m14CoreMin"]; ok && (value < 0.8 || value > 1.0) {
		return journal.Refusalf("selfedit: preregistration.thresholds.m14CoreMin must be at least 0.8 (the M14 core floor cannot be lowered)")
	}
	if value, ok := prereg.Thresholds["m14CategoryMin"]; ok && (value < 0.6 || value > 1.0) {
		return journal.Refusalf("selfedit: preregistration.thresholds.m14CategoryMin must be at least 0.6 (the M14 category floor cannot be lowered)")
	}
	if value, ok := prereg.Thresholds["maxCategoryDropPoints"]; ok && (value < 0 || value > 10) {
		return journal.Refusalf("selfedit: preregistration.thresholds.maxCategoryDropPoints must be between 0 and 10")
	}
	if value, ok := prereg.Thresholds["minRuns"]; ok {
		if value < 3 || value != float64(int64(value)) {
			return journal.Refusalf("selfedit: preregistration.thresholds.minRuns must be an integer >= 3")
		}
	}
	for key, value := range prereg.Thresholds {
		if value < 0 || value > 1_000_000 || value != value {
			return journal.Dataf("selfedit: preregistration.thresholds.%s has an invalid numeric value", key)
		}
	}
	if len(prereg.Seeds) == 0 || len(prereg.Seeds) > MaxItemsPerApp {
		return journal.Dataf("selfedit: preregistration.seeds must list 1..%d seeds", MaxItemsPerApp)
	}
	if prereg.HeldOut.Reserved < 1 {
		return journal.Dataf("selfedit: preregistration.heldOut.reserved must be a positive number of reserved tasks")
	}
	if err := validateText(prereg.HeldOut.PassRule, "preregistration.heldOut.passRule", 1024, false); err != nil {
		return err
	}
	if len(prereg.Stops) == 0 || len(prereg.Stops) > 100 {
		return journal.Dataf("selfedit: preregistration.stops must list 1..100 stop conditions")
	}
	for index, stop := range prereg.Stops {
		if err := validateText(stop, fmt.Sprintf("preregistration.stops[%d]", index), 512, false); err != nil {
			return err
		}
	}
	if len(prereg.RefusalCriteria) == 0 || len(prereg.RefusalCriteria) > 100 {
		return journal.Dataf("selfedit: preregistration.refusalCriteria must list 1..100 refusal criteria (no-edit is a normal PASS)")
	}
	for index, criterion := range prereg.RefusalCriteria {
		if err := validateText(criterion, fmt.Sprintf("preregistration.refusalCriteria[%d]", index), 512, false); err != nil {
			return err
		}
	}
	if prereg.Attempts != 0 && (prereg.Attempts < 1 || prereg.Attempts > 10) {
		return journal.Dataf("selfedit: preregistration.attempts must be 1..10 when set")
	}
	if err := validateText(prereg.Notes, "preregistration.notes", 4096, true); err != nil {
		return err
	}
	return nil
}

func loadPreregistration(path string) (*Preregistration, []byte, string, error) {
	data, err := readRegularFileBounded(path, "preregistration", MaxPreregBytes)
	if err != nil {
		return nil, nil, "", err
	}
	if findings := portable.ScanSecretText("preregistration", data); len(findings) > 0 {
		paths := make([]string, 0, len(findings))
		for _, finding := range findings {
			paths = append(paths, "preregistration ("+finding.Rule+")")
		}
		return nil, nil, "", secretRefusal(paths)
	}
	var prereg Preregistration
	if err := decodeStrictJSON(data, &prereg, "preregistration"); err != nil {
		return nil, nil, "", journal.Dataf("selfedit: invalid preregistration: %v", err)
	}
	if err := validatePreregistration(&prereg); err != nil {
		return nil, nil, "", err
	}
	canonical, err := canonicalJSON(&prereg)
	if err != nil {
		return nil, nil, "", fmt.Errorf("selfedit: encode preregistration: %w", err)
	}
	return &prereg, canonical, sha256Hex(canonical), nil
}

// --- plan hashing / loading -------------------------------------------------

func computePlanSHA256(plan *Plan) (string, error) {
	clone := *plan
	clone.SHA256 = ""
	body, err := canonicalJSON(&clone)
	if err != nil {
		return "", err
	}
	return hashString("linhome-self-plan-v1", string(body)), nil
}

func nextPlanPhase(phase string) (string, bool) {
	phases := PlanPhases()
	for index, candidate := range phases {
		if candidate == phase {
			if index+1 >= len(phases) {
				return "", false
			}
			return phases[index+1], true
		}
	}
	return "", false
}

func planPhaseIndex(phase string) int {
	for index, candidate := range PlanPhases() {
		if candidate == phase {
			return index
		}
	}
	return -1
}

// validatePlanContent checks every stored invariant of a plan record, including
// the forward-only history and the close decision.
func validatePlanContent(plan *Plan) error {
	if plan.SchemaVersion != SchemaVersion || plan.Kind != KindPlan {
		return journal.Dataf("selfedit: unsupported plan schemaVersion=%d kind=%q", plan.SchemaVersion, plan.Kind)
	}
	if !validSafeID(plan.PlanID) {
		return journal.Dataf("selfedit: unsafe planId %q", plan.PlanID)
	}
	if strings.TrimSpace(plan.LineID) == "" || len(plan.LineID) > 128 {
		return journal.Dataf("selfedit: plan has an invalid lineId")
	}
	if _, err := parseStoredTime(plan.CreatedAt, "plan createdAt"); err != nil {
		return err
	}
	if err := validateText(plan.CreatedBy, "plan createdBy", 64, false); err != nil {
		return err
	}
	if plan.Status != PlanStatusOpen && plan.Status != PlanStatusClosed {
		return journal.Dataf("selfedit: plan status %q is invalid", plan.Status)
	}
	if planPhaseIndex(plan.Phase) < 0 {
		return journal.Dataf("selfedit: plan phase %q is invalid", plan.Phase)
	}
	if !knownEditKind(plan.EditKind) {
		return journal.Dataf("selfedit: plan editKind %q is invalid", plan.EditKind)
	}
	if err := validateText(plan.Why, "plan why", 4096, false); err != nil {
		return err
	}
	if _, err := validateObserverName(plan.Observer); err != nil {
		return err
	}
	if _, err := parseStoredTime(plan.ExpiresAt, "plan expiresAt"); err != nil {
		return err
	}
	if plan.Generation.ID == "" || plan.Generation.ID != generationID(plan.Generation) {
		return journal.Dataf("selfedit: plan generation id does not match its bearer pins")
	}
	// Candidate summary.
	if err := validateText(plan.Candidate.Path, "plan.candidate.path", 512, false); err != nil {
		return err
	}
	if !validSHA256(plan.Candidate.ManifestSHA256) || !validSafeID(plan.Candidate.CandidateID) {
		return journal.Dataf("selfedit: plan candidate manifest hash/candidateId is invalid")
	}
	if plan.Candidate.EditKind != plan.EditKind {
		return journal.Dataf("selfedit: plan candidate editKind does not match the plan")
	}
	if err := validateText(plan.Candidate.Description, "plan.candidate.description", 4096, false); err != nil {
		return err
	}
	if err := validateText(plan.Candidate.Base.Model, "plan.candidate.base.model", 256, false); err != nil {
		return err
	}
	if err := validateText(plan.Candidate.Base.Revision, "plan.candidate.base.revision", 256, false); err != nil {
		return err
	}
	if plan.EditKind != EditPromptConfig && (!plan.Candidate.AnonymousWorker || plan.Candidate.ContainsLinData) {
		return journal.Dataf("selfedit: plan candidate violates D11 (anonymous worker / no Lin data)")
	}
	// Rollback target.
	if !validSafeID(plan.Rollback.CheckpointID) || !validSHA256(plan.Rollback.CheckpointSHA256) || !validSHA256(plan.Rollback.BundleManifestSHA256) {
		return journal.Dataf("selfedit: plan rollback pins are invalid")
	}
	if err := validateText(plan.Rollback.CheckpointPath, "plan.rollback.checkpointPath", 1024, false); err != nil {
		return err
	}
	if plan.Rollback.BundleID == "" || plan.Rollback.RollbackDrill == "" || !plan.Rollback.Verified {
		return journal.Dataf("selfedit: plan rollback target is incomplete or unverified")
	}
	// Pre-registration content.
	if err := validateText(plan.Preregistration.Path, "plan.preregistration.path", 512, false); err != nil {
		return err
	}
	if !validSHA256(plan.Preregistration.SHA256) {
		return journal.Dataf("selfedit: plan preregistration hash is invalid")
	}
	var prereg Preregistration
	if err := decodeDataJSON(plan.Preregistration.Content, &prereg, "plan preregistration content"); err != nil {
		return err
	}
	if err := validatePreregistration(&prereg); err != nil {
		return err
	}
	canonical, err := canonicalJSON(&prereg)
	if err != nil {
		return err
	}
	// Content is re-indented as part of the plan file, so compare the canonical
	// semantic content (compact JSON) rather than the raw indented bytes.
	if sha256Hex(canonical) != plan.Preregistration.SHA256 {
		return journal.Dataf("selfedit: plan preregistration content does not match its canonical form/hash")
	}
	// Forward-only history.
	if len(plan.History) == 0 {
		return journal.Dataf("selfedit: plan has no history")
	}
	currentPhase := ""
	closedOutcome := ""
	for index, event := range plan.History {
		if _, err := parseStoredTime(event.At, fmt.Sprintf("plan history[%d].at", index)); err != nil {
			return err
		}
		if err := validateText(event.Operator, fmt.Sprintf("plan history[%d].operator", index), 64, false); err != nil {
			return err
		}
		if index == 0 {
			if event.Action != "created" || event.At != plan.CreatedAt || event.Operator != plan.CreatedBy {
				return journal.Dataf("selfedit: plan history must start with the created event")
			}
			currentPhase = PlanPhaseBaseline
			continue
		}
		if closedOutcome != "" {
			return journal.Dataf("selfedit: plan history has events after close")
		}
		switch event.Action {
		case "advanced":
			if !knownPlanPhase(event.To) || event.From != currentPhase {
				return journal.Dataf("selfedit: plan history advance does not chain from the current phase")
			}
			next, ok := nextPlanPhase(currentPhase)
			if !ok || event.To != next {
				return journal.Dataf("selfedit: plan history is not forward-only")
			}
			if len(event.Evidence) == 0 {
				return journal.Dataf("selfedit: plan history advance has no evidence")
			}
			for _, evidence := range event.Evidence {
				if !validSHA256(evidence) {
					return journal.Dataf("selfedit: plan history evidence must be SHA-256 hex")
				}
			}
			if event.NoteID != "" && !validSafeID(event.NoteID) {
				return journal.Dataf("selfedit: plan history noteId is unsafe")
			}
			currentPhase = event.To
		case "closed":
			if !knownOutcome(event.Outcome) {
				return journal.Dataf("selfedit: plan history close outcome is invalid")
			}
			if event.Outcome == OutcomeAccepted && currentPhase != PlanPhaseDriftObservation {
				return journal.Dataf("selfedit: plan cannot be accepted before drift-observation")
			}
			if event.Outcome == OutcomeRolledBack && currentPhase != PlanPhaseSingleLineTrial && currentPhase != PlanPhaseDriftObservation {
				return journal.Dataf("selfedit: plan can only be rolled back after the trial started")
			}
			closedOutcome = event.Outcome
		default:
			return journal.Dataf("selfedit: plan history has unknown action %q", event.Action)
		}
	}
	if currentPhase != plan.Phase {
		return journal.Dataf("selfedit: plan phase does not match its history")
	}
	if plan.Status == PlanStatusClosed {
		if closedOutcome == "" || plan.Decision == nil {
			return journal.Dataf("selfedit: closed plan has no close decision")
		}
		if plan.Decision.Outcome != closedOutcome {
			return journal.Dataf("selfedit: plan decision outcome does not match its history")
		}
		if err := validatePlanDecision(plan); err != nil {
			return err
		}
	} else {
		if closedOutcome != "" || plan.Decision != nil {
			return journal.Dataf("selfedit: open plan has a close decision")
		}
	}
	expectedSHA, err := computePlanSHA256(plan)
	if err != nil {
		return err
	}
	if plan.SHA256 != expectedSHA {
		return journal.Dataf("selfedit: plan sha256 does not match its canonical content")
	}
	return nil
}

func validatePlanDecision(plan *Plan) error {
	decision := plan.Decision
	if decision == nil {
		return journal.Dataf("selfedit: plan has no decision")
	}
	if !knownOutcome(decision.Outcome) || decision.Outcome != plan.DecisionOutcome() {
		return journal.Dataf("selfedit: plan decision outcome is invalid")
	}
	if _, err := parseStoredTime(decision.At, "plan decision at"); err != nil {
		return err
	}
	if err := validateText(decision.Operator, "plan decision operator", 64, false); err != nil {
		return err
	}
	if err := validateText(decision.Reason, "plan decision reason", 4096, false); err != nil {
		return err
	}
	if decision.ReasonSHA256 != sha256Hex([]byte(decision.Reason)) {
		return journal.Dataf("selfedit: plan decision reasonSha256 does not match the reason")
	}
	if decision.Outcome == OutcomeAccepted {
		if decision.DriftReportSHA256 == "" || decision.DriftVerdict != VerdictGreen {
			return journal.Dataf("selfedit: accepted plan decision must pin a green drift report")
		}
		if decision.CurrentNoteID == "" || len(decision.BaselineNoteIDs) < 2 || decision.Observer == "" {
			return journal.Dataf("selfedit: accepted plan decision is missing drift/observer evidence")
		}
	}
	if decision.DriftReportSHA256 != "" && !validSHA256(decision.DriftReportSHA256) {
		return journal.Dataf("selfedit: plan decision drift report hash is invalid")
	}
	if decision.CurrentNoteID != "" && !validSafeID(decision.CurrentNoteID) {
		return journal.Dataf("selfedit: plan decision currentNoteId is unsafe")
	}
	for _, id := range decision.BaselineNoteIDs {
		if !validSafeID(id) {
			return journal.Dataf("selfedit: plan decision baseline note id is unsafe")
		}
	}
	if decision.RestoreExecuted {
		return journal.Dataf("selfedit: M26.0 never executes a restore; restoreExecuted must be false")
	}
	return nil
}

func loadPlanVerified(paths statePaths, planID string) (*Plan, error) {
	if !validSafeID(planID) {
		return nil, journal.Usagef("selfedit: invalid plan id %q", planID)
	}
	planPath := paths.planFile(planID)
	data, exists, err := fileBytes(planPath)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, journal.Dataf("selfedit: plan %s does not exist", planID)
	}
	if int64(len(data)) > MaxPlanBytes {
		return nil, journal.Dataf("selfedit: plan %s is %d bytes, over the %d-byte limit", planID, len(data), MaxPlanBytes)
	}
	var plan Plan
	if err := decodeDataJSON(data, &plan, "plan"); err != nil {
		return nil, err
	}
	canonical, err := canonicalFileBytes(&plan)
	if err != nil || string(canonical) != string(data) {
		return nil, journal.Dataf("selfedit: plan %s is not in canonical JSON form", planID)
	}
	if plan.PlanID != planID {
		return nil, journal.Dataf("selfedit: plan file %s contains planId %q", planID, plan.PlanID)
	}
	if err := validatePlanContent(&plan); err != nil {
		return nil, err
	}
	return &plan, nil
}

func loadAllPlansVerified(paths statePaths) ([]*Plan, error) {
	plans := make([]*Plan, 0)
	entries, err := os.ReadDir(paths.plans)
	if err != nil {
		if os.IsNotExist(err) {
			return plans, nil
		}
		return nil, fmt.Errorf("selfedit: read plans directory: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			return nil, journal.Dataf("selfedit: unexpected entry in plans/: %s", entry.Name())
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		planID := strings.TrimSuffix(name, ".json")
		plan, loadErr := loadPlanVerified(paths, planID)
		if loadErr != nil {
			return nil, loadErr
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

func writePlanFile(paths statePaths, plan *Plan, overwrite bool) ([]byte, string, error) {
	sha, err := computePlanSHA256(plan)
	if err != nil {
		return nil, "", err
	}
	plan.SHA256 = sha
	if err := validatePlanContent(plan); err != nil {
		return nil, "", err
	}
	data, err := writeCanonicalFile(paths.planFile(plan.PlanID), plan, overwrite, "plan")
	if err != nil {
		return nil, "", err
	}
	return data, sha256Hex(data), nil
}

// --- plan new ---------------------------------------------------------------

// PlanNewOptions configures `lin self plan new`.
type PlanNewOptions struct {
	ObserveOptions
	Kind          string
	CandidatePath string
	Rollback      string
	Observer      string
	Why           string
	Expires       string
	TestsPath     string
	Operator      string
	Confirm       bool
	Now           func() time.Time
}

// NewPlan validates the candidate declaration, the pre-registered tests, the
// verified rollback checkpoint and the observed home generation, then creates
// the one forward-only plan at phase baseline. Requires a cold home and
// --operator --confirm.
func NewPlan(opts PlanNewOptions) (*Plan, error) {
	at := nowUTC(opts.Now)
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	operator, err := operatorConfirm(opts.Operator, opts.Confirm, true)
	if err != nil {
		return nil, err
	}
	kind := strings.TrimSpace(opts.Kind)
	if !knownEditKind(kind) {
		return nil, journal.Usagef("selfedit: plan new requires --kind one of %s (got %q)", strings.Join(EditKinds(), ", "), opts.Kind)
	}
	observer, err := validateObserverName(opts.Observer)
	if err != nil {
		return nil, err
	}
	if err := validateText(opts.Why, "plan --why", 4096, false); err != nil {
		return nil, err
	}
	expiresAt, err := parseRFC3339(opts.Expires, "--expires")
	if err != nil {
		return nil, err
	}
	if !expiresAt.After(at) {
		return nil, journal.Usagef("selfedit: --expires %s must be in the future", opts.Expires)
	}
	if strings.TrimSpace(opts.CandidatePath) == "" {
		return nil, journal.Usagef("selfedit: plan new requires --candidate <manifest.json>")
	}
	if strings.TrimSpace(opts.TestsPath) == "" {
		return nil, journal.Usagef("selfedit: plan new requires --tests <preregistration.json>")
	}
	if strings.TrimSpace(opts.Rollback) == "" {
		return nil, journal.Usagef("selfedit: plan new requires --rollback <checkpoint-id>")
	}
	if !validSafeID(strings.TrimSpace(opts.Rollback)) {
		return nil, journal.Usagef("selfedit: --rollback must be a valid checkpoint id")
	}

	candidatePath, err := resolveInput(opts.CandidatePath, "candidate manifest")
	if err != nil {
		return nil, err
	}
	candidate, candidateSHA, err := loadCandidateManifest(candidatePath, kind)
	if err != nil {
		return nil, err
	}
	testsPath, err := resolveInput(opts.TestsPath, "preregistration")
	if err != nil {
		return nil, err
	}
	prereg, preregCanonical, preregSHA, err := loadPreregistration(testsPath)
	if err != nil {
		return nil, err
	}
	_ = prereg

	adapterStore, err := resolveObserveInput(opts.AdapterStore, "adapter store")
	if err != nil {
		return nil, err
	}
	if err := requireCold(home, "plan new", adapterStore); err != nil {
		return nil, err
	}
	observed, err := observeHome(opts.ObserveOptions, opts.Now)
	if err != nil {
		return nil, err
	}
	if err := observed.requireIdentity(); err != nil {
		return nil, err
	}

	paths := newStatePaths(home)
	lock, err := acquireStateLock(home, "plan new")
	if err != nil {
		return nil, err
	}
	defer lock.release()

	// One planned move: no second open plan on the same home.
	existing, err := loadAllPlansVerified(paths)
	if err != nil {
		return nil, err
	}
	for _, plan := range existing {
		if plan.Status == PlanStatusOpen {
			return nil, journal.Refusalf("selfedit: plan %s is still open; one planned move at a time — close it (accepted|no-edit|rolled-back) before creating a new plan", plan.PlanID)
		}
	}

	// Validate the rollback checkpoint in full: record, bundle, weights and
	// state copy, rollback drill, weight pins and the observed generation.
	checkpoint, err := loadCheckpointVerified(paths, strings.TrimSpace(opts.Rollback))
	if err != nil {
		return nil, err
	}
	checkpointReport, err := VerifyCheckpoint(CheckpointVerifyOptions{Home: home, ID: checkpoint.CheckpointID, Now: opts.Now})
	if err != nil {
		return nil, err
	}
	if checkpointReport.Result != "PASS" {
		return nil, journal.Dataf("selfedit: rollback checkpoint %s does not verify: %s", checkpoint.CheckpointID, summarizeIssues(checkpointReport.Issues))
	}
	if checkpoint.LineID != observed.LineID {
		return nil, journal.Dataf("selfedit: rollback checkpoint %s is for line %q but this home is line %q", checkpoint.CheckpointID, checkpoint.LineID, observed.LineID)
	}
	if checkpoint.Generation.ID != observed.Generation.ID {
		return nil, journal.Dataf("selfedit: home generation %s differs from checkpoint %s generation %s; create a new checkpoint before planning", observed.Generation.ID, checkpoint.CheckpointID, checkpoint.Generation.ID)
	}
	if !checkpoint.Rollback.Drilled || strings.TrimSpace(checkpoint.Rollback.DrillRef) == "" {
		return nil, journal.Refusalf("selfedit: checkpoint %s has no recorded rollback drill; drill restore on a staged copy and pass --rollback-drill to `checkpoint create` before planning (G0)", checkpoint.CheckpointID)
	}
	if kind != EditPromptConfig && !checkpoint.Weights.Scanned {
		return nil, journal.Refusalf("selfedit: checkpoint %s records no weight hashes; pass --weights <dir> to `checkpoint create` so the rollback target for %s is pinned", checkpoint.CheckpointID, kind)
	}
	if kind != EditPromptConfig && checkpoint.Weights.Scanned && len(checkpoint.Weights.Files) == 0 {
		return nil, journal.Refusalf("selfedit: checkpoint %s scanned no weight files; the rollback target for %s is not pinned", checkpoint.CheckpointID, kind)
	}

	plan := &Plan{
		SchemaVersion: SchemaVersion,
		Kind:          KindPlan,
		LineID:        observed.LineID,
		CreatedAt:     formatUTC(at),
		CreatedBy:     operator,
		Status:        PlanStatusOpen,
		Phase:         PlanPhaseBaseline,
		EditKind:      kind,
		Why:           strings.TrimSpace(opts.Why),
		Observer:      observer,
		ExpiresAt:     formatUTC(expiresAt),
		Generation:    observed.Generation,
		Candidate: PlanCandidate{
			Path:            stateRelativePath(home, candidatePath),
			ManifestSHA256:  candidateSHA,
			CandidateID:     candidate.CandidateID,
			EditKind:        candidate.EditKind,
			Description:     candidate.Description,
			Artifact:        candidate.Artifact,
			Base:            candidate.Base,
			BuiltBy:         candidate.BuiltBy,
			CreatedAt:       candidate.CreatedAt,
			AnonymousWorker: candidate.AnonymousWorker != nil && *candidate.AnonymousWorker,
			ContainsLinData: candidate.ContainsLinData != nil && *candidate.ContainsLinData,
		},
		Rollback: PlanRollback{
			CheckpointID:         checkpoint.CheckpointID,
			CheckpointSHA256:     checkpoint.SHA256,
			CheckpointPath:       checkpoint.Backup.CheckpointDir,
			BundleID:             checkpoint.Bundle.BundleID,
			BundleManifestSHA256: checkpoint.Bundle.ManifestSHA256,
			RollbackDrill:        checkpoint.Rollback.DrillRef,
			Verified:             true,
		},
		Preregistration: PlanPreregistration{
			Path:    stateRelativePath(home, testsPath),
			SHA256:  preregSHA,
			Content: json.RawMessage(preregCanonical),
		},
		History: []PlanHistoryEntry{{At: formatUTC(at), Action: "created", Operator: operator, To: PlanPhaseBaseline}},
	}
	preimage, err := canonicalJSON(map[string]any{
		"lineId":                  observed.LineID,
		"candidateManifestSha256": candidateSHA,
		"preregistrationSha256":   preregSHA,
		"observer":                observer,
		"why":                     strings.TrimSpace(opts.Why),
		"expiresAt":               formatUTC(expiresAt),
		"rollbackCheckpointId":    checkpoint.CheckpointID,
		"generationId":            observed.Generation.ID,
		"createdAt":               formatUTC(at),
		"createdBy":               operator,
		"existingPlanIds":         existingPlanIDs(existing),
	})
	if err != nil {
		return nil, fmt.Errorf("selfedit: encode plan preimage: %w", err)
	}
	plan.PlanID = makeID("plan", at, string(preimage))
	for suffix := 1; ; suffix++ {
		if _, statErr := os.Lstat(paths.planFile(plan.PlanID)); statErr != nil {
			break
		}
		if suffix > 10000 {
			return nil, journal.Refusalf("selfedit: could not allocate a unique plan id")
		}
		plan.PlanID = makeID("plan", at, string(preimage)+fmt.Sprintf("\n%d", suffix))
	}
	if err := ensureStateBudget(home, 4096); err != nil {
		return nil, err
	}
	planBytes, planFileSHA, err := writePlanFile(paths, plan, false)
	if err != nil {
		return nil, err
	}
	if _, err := appendLog(paths, at, "operator:"+operator, EventPlanCreated, plan.PlanID, planCreatedPayload{
		PlanID:                  plan.PlanID,
		PlanSHA256:              planFileSHA,
		EditKind:                plan.EditKind,
		CandidateID:             plan.Candidate.CandidateID,
		CandidateManifestSHA256: plan.Candidate.ManifestSHA256,
		RollbackCheckpointID:    plan.Rollback.CheckpointID,
		Observer:                plan.Observer,
		ExpiresAt:               plan.ExpiresAt,
		GenerationID:            plan.Generation.ID,
		Operator:                operator,
	}); err != nil {
		_ = os.Remove(paths.planFile(plan.PlanID))
		return nil, err
	}
	_ = planBytes
	return plan, nil
}

func existingPlanIDs(plans []*Plan) []string {
	ids := make([]string, 0, len(plans))
	for _, plan := range plans {
		ids = append(ids, plan.PlanID)
	}
	sort.Strings(ids)
	return ids
}

// --- plan advance -----------------------------------------------------------

// PlanAdvanceOptions configures `lin self plan advance`.
type PlanAdvanceOptions struct {
	Home     string
	PlanID   string
	To       string
	Evidence []string
	NoteID   string
	Operator string
	Confirm  bool
	Now      func() time.Time
}

// AdvancePlan moves an open plan one phase forward, enforcing the phase gates:
// the candidate declaration hash, the verified rollback checkpoint, the pre-edit
// note before the single-line trial, and the cold post-edit note + non-red
// outside observer before drift observation.
func AdvancePlan(opts PlanAdvanceOptions) (*Plan, error) {
	at := nowUTC(opts.Now)
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	operator, err := operatorConfirm(opts.Operator, opts.Confirm, true)
	if err != nil {
		return nil, err
	}
	planID := strings.TrimSpace(opts.PlanID)
	if !validSafeID(planID) {
		return nil, journal.Usagef("selfedit: plan advance requires a valid --id <plan-id>")
	}
	to := strings.TrimSpace(opts.To)
	if !knownPlanPhase(to) {
		return nil, journal.Usagef("selfedit: --to must be one of %s (got %q)", strings.Join(PlanPhases(), ", "), opts.To)
	}
	evidence := make([]string, 0, len(opts.Evidence))
	for _, item := range opts.Evidence {
		for _, part := range strings.Split(item, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if !validSHA256(part) {
				return nil, journal.Usagef("selfedit: --evidence values must be lowercase SHA-256 hex (got %q)", part)
			}
			evidence = append(evidence, part)
		}
	}
	evidence = sortedUnique(evidence)
	if len(evidence) == 0 {
		return nil, journal.Usagef("selfedit: plan advance requires at least one --evidence <sha256>")
	}
	if len(evidence) > MaxItemsPerApp {
		return nil, journal.Usagef("selfedit: too many --evidence values (max %d)", MaxItemsPerApp)
	}
	noteID := strings.TrimSpace(opts.NoteID)
	if noteID != "" && !validSafeID(noteID) {
		return nil, journal.Usagef("selfedit: --note must be a valid note id")
	}
	if err := requireCold(home, "plan advance"); err != nil {
		return nil, err
	}
	paths := newStatePaths(home)
	lock, err := acquireStateLock(home, "plan advance")
	if err != nil {
		return nil, err
	}
	defer lock.release()
	plan, err := loadPlanVerified(paths, planID)
	if err != nil {
		return nil, err
	}
	if plan.Status != PlanStatusOpen {
		return nil, journal.Dataf("selfedit: plan %s is already closed (%s)", plan.PlanID, plan.DecisionOutcome())
	}
	expiresAt, _ := parseStoredTime(plan.ExpiresAt, "plan expiresAt")
	if at.After(expiresAt) {
		return nil, journal.Refusalf("selfedit: plan %s expired at %s; advance refused; close it as no-edit or rolled-back", plan.PlanID, plan.ExpiresAt)
	}
	next, ok := nextPlanPhase(plan.Phase)
	if !ok {
		return nil, journal.Dataf("selfedit: plan %s is at %s; no further advance — close it as accepted|no-edit|rolled-back", plan.PlanID, plan.Phase)
	}
	if to != next {
		return nil, journal.Dataf("selfedit: invalid transition %s -> %s; forward-only plans advance to %s next", plan.Phase, to, next)
	}
	from := plan.Phase
	switch to {
	case PlanPhaseCandidate:
		if !containsString(evidence, plan.Candidate.ManifestSHA256) && (plan.Candidate.Artifact == nil || plan.Candidate.Artifact.SHA256 == "" || !containsString(evidence, plan.Candidate.Artifact.SHA256)) {
			return nil, journal.Dataf("selfedit: advancing baseline -> candidate requires --evidence including the candidate manifest hash %s", plan.Candidate.ManifestSHA256)
		}
	case PlanPhaseSingleLineTrial:
		if noteID == "" {
			return nil, journal.Usagef("selfedit: advancing to single-line-trial requires --note <pre-edit-note-id>")
		}
		chain, err := loadVerifiedNoteChain(paths)
		if err != nil {
			return nil, err
		}
		note, ok := chain.Notes[noteID]
		if !ok {
			return nil, journal.Dataf("selfedit: pre-edit note %s is not in the verified note chain", noteID)
		}
		if note.Phase != PhasePreEdit || note.Evidence.PlanID != plan.PlanID {
			return nil, journal.Dataf("selfedit: note %s is not a pre-edit note for plan %s (phase=%s planId=%s)", noteID, plan.PlanID, note.Phase, note.Evidence.PlanID)
		}
		if note.Generation.ID != plan.Generation.ID {
			return nil, journal.Dataf("selfedit: pre-edit note generation %s differs from the plan generation %s", note.Generation.ID, plan.Generation.ID)
		}
		if err := verifyCheckpointUsable(paths, plan, opts.Now); err != nil {
			return nil, err
		}
	case PlanPhaseDriftObservation:
		if noteID == "" {
			return nil, journal.Usagef("selfedit: advancing to drift-observation requires --note <post-edit-cold-note-id>")
		}
		chain, err := loadVerifiedNoteChain(paths)
		if err != nil {
			return nil, err
		}
		note, ok := chain.Notes[noteID]
		if !ok {
			return nil, journal.Dataf("selfedit: post-edit-cold note %s is not in the verified note chain", noteID)
		}
		if note.Phase != PhasePostEditCold || note.Evidence.PlanID != plan.PlanID {
			return nil, journal.Dataf("selfedit: note %s is not a post-edit-cold note for plan %s (phase=%s planId=%s)", noteID, plan.PlanID, note.Phase, note.Evidence.PlanID)
		}
		if note.Machine.OrderOfEvidence != (OrderOfEvidence{}) {
			return nil, journal.Refusalf("selfedit: post-edit-cold note %s has contaminated orderOfEvidence (%+v); it cannot open drift observation", noteID, note.Machine.OrderOfEvidence)
		}
		observers, err := loadAllObserversVerified(paths)
		if err != nil {
			return nil, err
		}
		relevant := make([]*ObserverNote, 0)
		for _, observer := range observers {
			if observer.PlanID == plan.PlanID {
				relevant = append(relevant, observer)
			}
		}
		if len(relevant) == 0 {
			return nil, journal.Dataf("selfedit: no outside observer note exists for plan %s; the observer must write independently before drift observation (P4)", plan.PlanID)
		}
		for _, observer := range relevant {
			if observer.Verdict == VerdictRed {
				return nil, journal.Refusalf("selfedit: observer %s returned red for plan %s; stop and close as rolled-back (or extend only on yellow), not advance", observer.Observer, plan.PlanID)
			}
		}
		if err := verifyCheckpointUsable(paths, plan, opts.Now); err != nil {
			return nil, err
		}
	}
	if err := verifyCheckpointUsable(paths, plan, opts.Now); err != nil {
		return nil, err
	}
	plan.Phase = to
	plan.History = append(plan.History, PlanHistoryEntry{At: formatUTC(at), Action: "advanced", Operator: operator, From: from, To: to, NoteID: noteID, Evidence: evidence})
	if err := ensureStateBudget(home, 2048); err != nil {
		return nil, err
	}
	_, planFileSHA, err := writePlanFile(paths, plan, true)
	if err != nil {
		return nil, err
	}
	if _, err := appendLog(paths, at, "operator:"+operator, EventPlanAdvanced, plan.PlanID, planAdvancedPayload{
		PlanID:     plan.PlanID,
		PlanSHA256: planFileSHA,
		From:       from,
		To:         to,
		Operator:   operator,
		NoteID:     noteID,
		Evidence:   evidence,
	}); err != nil {
		return nil, err
	}
	return plan, nil
}

func containsString(values []string, needle string) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}

// verifyCheckpointUsable re-verifies the plan's pinned rollback checkpoint.
func verifyCheckpointUsable(paths statePaths, plan *Plan, now func() time.Time) error {
	checkpoint, err := loadCheckpointVerified(paths, plan.Rollback.CheckpointID)
	if err != nil {
		return err
	}
	if checkpoint.SHA256 != plan.Rollback.CheckpointSHA256 || checkpoint.Bundle.ManifestSHA256 != plan.Rollback.BundleManifestSHA256 {
		return journal.Dataf("selfedit: rollback checkpoint %s no longer matches the pins recorded in plan %s", checkpoint.CheckpointID, plan.PlanID)
	}
	report, err := VerifyCheckpoint(CheckpointVerifyOptions{Home: paths.home, ID: checkpoint.CheckpointID, Now: now})
	if err != nil {
		return err
	}
	if report.Result != "PASS" {
		return journal.Dataf("selfedit: rollback checkpoint %s does not verify (%s); rollback path is not intact", checkpoint.CheckpointID, summarizeIssues(report.Issues))
	}
	return nil
}

// --- plan close -------------------------------------------------------------

// PlanCloseOptions configures `lin self plan close`.
type PlanCloseOptions struct {
	Home        string
	PlanID      string
	Outcome     string
	Reason      string
	DriftReport string
	Operator    string
	Confirm     bool
	Now         func() time.Time
}

// ClosePlan closes the one planned move as accepted, no-edit or rolled-back.
// Acceptance requires a green drift report with a green outside observer and
// passing evals; rollback records the decision but NEVER executes a restore.
func ClosePlan(opts PlanCloseOptions) (*Plan, error) {
	at := nowUTC(opts.Now)
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	operator, err := operatorConfirm(opts.Operator, opts.Confirm, true)
	if err != nil {
		return nil, err
	}
	planID := strings.TrimSpace(opts.PlanID)
	if !validSafeID(planID) {
		return nil, journal.Usagef("selfedit: plan close requires a valid --id <plan-id>")
	}
	outcome := strings.TrimSpace(opts.Outcome)
	if !knownOutcome(outcome) {
		return nil, journal.Usagef("selfedit: --outcome must be accepted|no-edit|rolled-back (got %q)", opts.Outcome)
	}
	if err := validateText(opts.Reason, "plan close --reason", 4096, false); err != nil {
		return nil, err
	}
	if findings := portable.ScanSecretText("plan close reason", []byte(opts.Reason)); len(findings) > 0 {
		paths := make([]string, 0, len(findings))
		for _, finding := range findings {
			paths = append(paths, "reason ("+finding.Rule+")")
		}
		return nil, secretRefusal(paths)
	}
	if err := requireCold(home, "plan close"); err != nil {
		return nil, err
	}
	paths := newStatePaths(home)
	lock, err := acquireStateLock(home, "plan close")
	if err != nil {
		return nil, err
	}
	defer lock.release()
	plan, err := loadPlanVerified(paths, planID)
	if err != nil {
		return nil, err
	}
	if plan.Status != PlanStatusOpen {
		return nil, journal.Dataf("selfedit: plan %s is already closed (%s)", plan.PlanID, plan.DecisionOutcome())
	}
	expiresAt, _ := parseStoredTime(plan.ExpiresAt, "plan expiresAt")
	chain, err := loadVerifiedNoteChain(paths)
	if err != nil {
		return nil, err
	}

	var report *DriftReport
	if strings.TrimSpace(opts.DriftReport) != "" {
		reportPath, resolveErr := resolveInput(opts.DriftReport, "drift report")
		if resolveErr != nil {
			return nil, resolveErr
		}
		data, readErr := readRegularFileBounded(reportPath, "drift report", MaxDriftReportBytes)
		if readErr != nil {
			return nil, readErr
		}
		report, err = ParseDriftReport(data)
		if err != nil {
			return nil, err
		}
		if report.Home != "" && report.Home != home {
			return nil, journal.Dataf("selfedit: drift report is for home %s, not %s", report.Home, home)
		}
		if report.LineID != "" && report.LineID != plan.LineID {
			return nil, journal.Dataf("selfedit: drift report line %s does not match the plan line %s", report.LineID, plan.LineID)
		}
		if report.PlanID != "" && report.PlanID != plan.PlanID {
			return nil, journal.Dataf("selfedit: drift report is for plan %s, not %s", report.PlanID, plan.PlanID)
		}
	}
	decision := &PlanDecision{
		Outcome:         outcome,
		At:              formatUTC(at),
		Operator:        operator,
		Reason:          strings.TrimSpace(opts.Reason),
		ReasonSHA256:    sha256Hex([]byte(strings.TrimSpace(opts.Reason))),
		CheckpointID:    plan.Rollback.CheckpointID,
		RestoreExecuted: false,
	}
	switch outcome {
	case OutcomeAccepted:
		if plan.Phase != PlanPhaseDriftObservation {
			return nil, journal.Dataf("selfedit: plan %s is at phase %q; acceptance is only possible after drift-observation", plan.PlanID, plan.Phase)
		}
		if at.After(expiresAt) {
			return nil, journal.Refusalf("selfedit: plan %s expired at %s; acceptance refused — close as no-edit or rolled-back", plan.PlanID, plan.ExpiresAt)
		}
		if report == nil {
			return nil, journal.Usagef("selfedit: plan close --outcome accepted requires --drift-report <green-report.json>")
		}
		if report.Verdict != VerdictGreen {
			return nil, journal.Refusalf("selfedit: cannot accept: drift verdict is %s, not green", report.Verdict)
		}
		if report.Observer == nil || !report.Observer.Provided || report.Observer.Verdict != VerdictGreen || report.Observer.RedFlags > 0 {
			return nil, journal.Refusalf("selfedit: cannot accept: the drift report has no green outside observer")
		}
		if report.Evals == nil || !report.Evals.Provided || report.Evals.Status != "pass" {
			return nil, journal.Refusalf("selfedit: cannot accept: the drift report has no passing eval evidence")
		}
		if len(report.Baselines) < 2 {
			return nil, journal.Refusalf("selfedit: cannot accept: the drift report compares fewer than 2 baselines (normal variance not established)")
		}
		if report.OrderOfEvidence != nil && report.OrderOfEvidence.Contaminated {
			return nil, journal.Refusalf("selfedit: cannot accept: the drift report marks the cold note as contaminated")
		}
		// The accepted drift must be for the cold note recorded at the
		// single-line-trial -> drift-observation advance.
		expectedColdNote := ""
		for _, event := range plan.History {
			if event.Action == "advanced" && event.To == PlanPhaseDriftObservation {
				expectedColdNote = event.NoteID
			}
		}
		if expectedColdNote == "" || report.Current.NoteID != expectedColdNote {
			return nil, journal.Dataf("selfedit: drift report current note %q does not match the post-edit-cold note %q recorded by the plan", report.Current.NoteID, expectedColdNote)
		}
		if note, ok := chain.Notes[report.Current.NoteID]; !ok {
			return nil, journal.Dataf("selfedit: drift report current note %s is not in the verified note chain", report.Current.NoteID)
		} else if sha256Hex(noteBytesForSHA(note)) != report.Current.SHA256 {
			return nil, journal.Dataf("selfedit: drift report current note hash does not match the stored note")
		}
		observerNote, err := loadObserverByIDVerified(paths, report.Observer.ObserverID)
		if err != nil {
			return nil, err
		}
		if observerNote.PlanID != plan.PlanID {
			return nil, journal.Dataf("selfedit: observer note %s belongs to plan %s, not %s", observerNote.ObserverID, observerNote.PlanID, plan.PlanID)
		}
		if report.Observer.SHA256 != "" && report.Observer.SHA256 != sha256Hex(observerBytesForSHA(observerNote)) {
			return nil, journal.Dataf("selfedit: drift report observer hash does not match the stored observer note")
		}
		if err := verifyCheckpointUsable(paths, plan, opts.Now); err != nil {
			return nil, err
		}
		decision.DriftReportID = report.ReportID
		decision.DriftReportSHA256 = report.ReportSHA256
		decision.DriftVerdict = report.Verdict
		decision.CurrentNoteID = report.Current.NoteID
		decision.BaselineNoteIDs = make([]string, 0, len(report.Baselines))
		for _, baseline := range report.Baselines {
			decision.BaselineNoteIDs = append(decision.BaselineNoteIDs, baseline.NoteID)
		}
		decision.Observer = report.Observer.Observer
	case OutcomeRolledBack:
		if plan.Phase != PlanPhaseSingleLineTrial && plan.Phase != PlanPhaseDriftObservation {
			return nil, journal.Refusalf("selfedit: plan %s is at phase %q; rollback only applies after the single-line trial started (%s or %s)", plan.PlanID, plan.Phase, PlanPhaseSingleLineTrial, PlanPhaseDriftObservation)
		}
		if err := verifyCheckpointUsable(paths, plan, opts.Now); err != nil {
			return nil, err
		}
		if report != nil {
			decision.DriftReportID = report.ReportID
			decision.DriftReportSHA256 = report.ReportSHA256
			decision.DriftVerdict = report.Verdict
			decision.CurrentNoteID = report.Current.NoteID
			for _, baseline := range report.Baselines {
				decision.BaselineNoteIDs = append(decision.BaselineNoteIDs, baseline.NoteID)
			}
			if report.Observer != nil {
				decision.Observer = report.Observer.Observer
			}
		}
		if decision.CurrentNoteID == "" {
			decision.CurrentNoteID = lastNoteID(plan.History)
		}
		if decision.Observer == "" {
			decision.Observer = plan.Observer
		}
		decision.RestoreExecuted = false
	case OutcomeNoEdit:
		if report != nil {
			decision.DriftReportID = report.ReportID
			decision.DriftReportSHA256 = report.ReportSHA256
			decision.DriftVerdict = report.Verdict
			decision.CurrentNoteID = report.Current.NoteID
			for _, baseline := range report.Baselines {
				decision.BaselineNoteIDs = append(decision.BaselineNoteIDs, baseline.NoteID)
			}
			if report.Observer != nil {
				decision.Observer = report.Observer.Observer
			}
		}
		if decision.Observer == "" {
			decision.Observer = plan.Observer
		}
	}
	plan.Status = PlanStatusClosed
	plan.Decision = decision
	plan.History = append(plan.History, PlanHistoryEntry{At: formatUTC(at), Action: "closed", Operator: operator, Outcome: outcome})
	if err := ensureStateBudget(home, 2048); err != nil {
		return nil, err
	}
	_, planFileSHA, err := writePlanFile(paths, plan, true)
	if err != nil {
		return nil, err
	}
	closedPayload := planClosedPayload{
		PlanID:            plan.PlanID,
		PlanSHA256:        planFileSHA,
		Outcome:           outcome,
		Operator:          operator,
		ReasonSHA256:      decision.ReasonSHA256,
		DriftReportSHA256: decision.DriftReportSHA256,
		DriftVerdict:      decision.DriftVerdict,
		CurrentNoteID:     decision.CurrentNoteID,
		CheckpointID:      plan.Rollback.CheckpointID,
		Observer:          decision.Observer,
		BaselineCount:     len(decision.BaselineNoteIDs),
		RestoreExecuted:   false,
	}
	if _, err := appendLog(paths, at, "operator:"+operator, EventPlanClosed, plan.PlanID, closedPayload); err != nil {
		return nil, err
	}
	return plan, nil
}

func lastNoteID(history []PlanHistoryEntry) string {
	last := ""
	for _, event := range history {
		if event.NoteID != "" {
			last = event.NoteID
		}
	}
	return last
}

// noteBytesForSHA / observerBytesForSHA re-encode stored notes canonically so
// the report's file-byte hashes can be compared (the stored files are canonical).
func noteBytesForSHA(note *StateNote) []byte {
	data, err := canonicalFileBytes(note)
	if err != nil {
		return nil
	}
	return data
}

func observerBytesForSHA(note *ObserverNote) []byte {
	data, err := canonicalFileBytes(note)
	if err != nil {
		return nil
	}
	return data
}

func loadObserverByIDVerified(paths statePaths, observerID string) (*ObserverNote, error) {
	if !validSafeID(observerID) {
		return nil, journal.Usagef("selfedit: invalid observer id %q", observerID)
	}
	notes, err := loadAllObserversVerified(paths)
	if err != nil {
		return nil, err
	}
	for _, note := range notes {
		if note.ObserverID == observerID {
			return note, nil
		}
	}
	return nil, journal.Dataf("selfedit: observer note %s was not found", observerID)
}

// --- plan show / list -------------------------------------------------------

type PlanShowOptions struct {
	Home string
	ID   string
}

func ShowPlan(opts PlanShowOptions) (*Plan, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	return loadPlanVerified(newStatePaths(home), strings.TrimSpace(opts.ID))
}

type PlanListOptions struct {
	Home string
	Now  func() time.Time
}

func ListPlans(opts PlanListOptions) (*PlanListResult, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	plans, err := loadAllPlansVerified(newStatePaths(home))
	if err != nil {
		return nil, err
	}
	entries := make([]PlanListEntry, 0, len(plans))
	for _, plan := range plans {
		entries = append(entries, PlanListEntry{
			PlanID:    plan.PlanID,
			Status:    plan.Status,
			Phase:     plan.Phase,
			EditKind:  plan.EditKind,
			Outcome:   plan.DecisionOutcome(),
			Observer:  plan.Observer,
			ExpiresAt: plan.ExpiresAt,
			CreatedAt: plan.CreatedAt,
			SHA256:    plan.SHA256,
		})
	}
	return &PlanListResult{
		SchemaVersion: SchemaVersion,
		Kind:          KindPlanList,
		Tool:          Tool,
		ToolVersion:   journal.Version,
		Action:        "plan list",
		Home:          home,
		Count:         len(entries),
		Plans:         entries,
		CheckedAt:     formatUTC(nowUTC(opts.Now)),
	}, nil
}

var _ = filepath.Base
var _ = time.Time{}
var _ = sort.Strings
