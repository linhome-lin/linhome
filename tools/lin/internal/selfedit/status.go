package selfedit

import (
	"os"
	"sort"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// StatusOptions configures `lin self status`.
type StatusOptions struct {
	ObserveOptions
	Now func() time.Time
}

// Status is the read-only summary of M26.0 protocol artifacts and their
// integrity. It reports no approval: a plan existing, a checkpoint or a note
// never means a self-edit is approved, started or implied.
func Status(opts StatusOptions) (*StatusReport, error) {
	at := nowUTC(opts.Now)
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	observed, err := observeHome(opts.ObserveOptions, opts.Now)
	if err != nil {
		return nil, err
	}
	adapterStore, _ := resolveObserveInput(opts.AdapterStore, "adapter store")
	cold := CheckCold(home, adapterStore)
	paths := newStatePaths(home)

	issues := make([]Issue, 0)
	warnings := make([]string, 0)

	// Notes.
	chain, _, noteIssues := verifyNoteChain(paths)
	issues = append(issues, noteIssues...)
	notes := StatusNotes{ChainHead: chain.Head, Phases: map[string]int{}, Count: chain.Count}
	for _, entry := range chain.Entries {
		notes.Phases[entry.Phase]++
		switch entry.Privacy {
		case PrivacyPrivate:
			notes.Private++
		case PrivacyShareable:
			notes.Shareable++
		}
	}
	if len(chain.Entries) > 0 {
		notes.LatestNoteID = chain.Entries[len(chain.Entries)-1].NoteID
	}

	// Observers.
	observers, observerIssues := loadObserversWithIssues(paths)
	issues = append(issues, observerIssues...)
	observerStatus := StatusObservers{Count: len(observers), Verdicts: map[string]int{}}
	for _, observer := range observers {
		observerStatus.Verdicts[observer.Verdict]++
	}

	// Plans.
	plans, planIssues := loadPlansWithIssues(paths)
	issues = append(issues, planIssues...)
	planStatus := StatusPlans{Count: len(plans), Outcomes: map[string]int{}}
	for _, plan := range plans {
		if plan.Status == PlanStatusOpen {
			planStatus.Open++
			planStatus.OpenPlanIDs = append(planStatus.OpenPlanIDs, plan.PlanID)
		} else {
			planStatus.Closed++
			planStatus.Outcomes[plan.DecisionOutcome()]++
		}
	}
	sort.Strings(planStatus.OpenPlanIDs)

	// Checkpoints.
	checkpoints, checkpointIssues := loadCheckpointsWithIssues(paths)
	issues = append(issues, checkpointIssues...)
	checkpointStatus := StatusCheckpoints{Count: len(checkpoints)}
	for _, checkpoint := range checkpoints {
		if checkpoint.Rollback.Drilled {
			checkpointStatus.Drilled++
		}
	}

	// Log chain + cross-artifact references.
	logChain, _, logChainIssues := verifyLogChain(paths)
	_, logArtifactIssues := verifyLogArtifacts(paths, logChain)
	issues = append(issues, logChainIssues...)
	issues = append(issues, logArtifactIssues...)
	logStatus := StatusLog{
		Exists:   logChain.Exists,
		Entries:  len(logChain.Entries),
		Head:     logChain.Head,
		Verified: len(logChainIssues) == 0 && len(logArtifactIssues) == 0,
	}

	// Deduplicate issues produced by overlapping checks.
	issues = dedupeIssues(issues)
	if !logChain.Exists && len(chain.Entries) == 0 && len(plans) == 0 && len(observers) == 0 && len(checkpoints) == 0 {
		warnings = append(warnings, "no state/ artifacts yet (no notes, observers, plans, checkpoints or log)")
	}
	if observed.LineID == "" {
		warnings = append(warnings, "home has no line identity (AGENTS.md anchors and lineId are required for notes/plans/checkpoints)")
	}
	if !cold.Cold {
		warnings = append(warnings, "home is not cold: "+strings.Join(cold.Reasons, "; "))
	}

	report := &StatusReport{
		SchemaVersion:    SchemaVersion,
		Kind:             KindStatus,
		Tool:             Tool,
		ToolVersion:      journal.Version,
		Action:           "status",
		Home:             home,
		LineID:           observed.LineID,
		ReadOnlySource:   observed.ReadOnlySource,
		LiveFence:        observed.LiveFence,
		Approval:         "none — M26.0 reports protocol artifacts and integrity only; no self-edit is approved, started or implied",
		SelfEditApproved: false,
		Cold:             cold,
		Notes:            notes,
		Observers:        observerStatus,
		Plans:            planStatus,
		Checkpoints:      checkpointStatus,
		Log:              logStatus,
		Integrity:        StatusIntegrity{OK: len(issues) == 0, Issues: issues},
		Warnings:         warnings,
		CheckedAt:        formatUTC(at),
	}
	return report, nil
}

func loadPlansWithIssues(paths statePaths) ([]*Plan, []Issue) {
	plans := make([]*Plan, 0)
	issues := make([]Issue, 0)
	entries, err := os.ReadDir(paths.plans)
	if err != nil {
		if os.IsNotExist(err) {
			return plans, issues
		}
		return plans, []Issue{{Code: "plans-dir", Path: "state/plans", Detail: err.Error()}}
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			issues = append(issues, Issue{Code: "plan-extra", Path: "state/plans/" + entry.Name(), Detail: "unexpected entry in plans/"})
			continue
		}
		planID := strings.TrimSuffix(entry.Name(), ".json")
		plan, loadErr := loadPlanVerified(paths, planID)
		if loadErr != nil {
			issues = append(issues, Issue{Code: "plan", Path: "state/plans/" + entry.Name(), Detail: loadErr.Error()})
			continue
		}
		plans = append(plans, plan)
	}
	return plans, issues
}

func loadCheckpointsWithIssues(paths statePaths) ([]*Checkpoint, []Issue) {
	checkpoints := make([]*Checkpoint, 0)
	issues := make([]Issue, 0)
	ids, err := ListCheckpointIDs(paths)
	if err != nil {
		return checkpoints, []Issue{{Code: "checkpoints-dir", Path: "state/checkpoints", Detail: err.Error()}}
	}
	entries, _ := os.ReadDir(paths.checkpoints)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			issues = append(issues, Issue{Code: "checkpoint-extra", Path: "state/checkpoints/" + entry.Name(), Detail: "unexpected entry in checkpoints/"})
		}
	}
	for _, id := range ids {
		record, loadErr := loadCheckpointVerified(paths, id)
		if loadErr != nil {
			issues = append(issues, Issue{Code: "checkpoint", Path: "state/checkpoints/" + id + ".json", Detail: loadErr.Error()})
			continue
		}
		checkpoints = append(checkpoints, record)
	}
	return checkpoints, issues
}

func dedupeIssues(issues []Issue) []Issue {
	seen := map[string]bool{}
	out := make([]Issue, 0, len(issues))
	for _, issue := range issues {
		key := issue.Code + "\x00" + issue.Path + "\x00" + issue.Detail
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, issue)
	}
	return out
}
