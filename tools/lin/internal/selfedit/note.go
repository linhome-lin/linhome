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

func phaseIndex(phase string) int {
	for index, candidate := range StateNotePhases() {
		if candidate == phase {
			return index
		}
	}
	return -1
}

func knownPlanPhase(phase string) bool {
	for _, candidate := range PlanPhases() {
		if candidate == phase {
			return true
		}
	}
	return false
}

func knownEditKind(kind string) bool {
	for _, candidate := range EditKinds() {
		if candidate == kind {
			return true
		}
	}
	return false
}

func knownOutcome(outcome string) bool {
	for _, candidate := range Outcomes() {
		if candidate == outcome {
			return true
		}
	}
	return false
}

func validPhase(phase string) bool { return phaseIndex(phase) >= 0 }

func validPrivacy(privacy string) bool {
	return privacy == PrivacyPrivate || privacy == PrivacyShareable
}

func isPostEditPhase(phase string) bool {
	switch phase {
	case PhasePostEditCold, PhasePostEditRecon, PhaseCheck24h, PhaseCheck3d, PhaseCheck7d, PhaseCheck14d, PhaseCheck30d, PhaseMorningAfter:
		return true
	}
	return false
}

// orderFromEvidenceSeen maps --evidence-seen onto orderOfEvidence. "none" is
// the cold-note default; each other value records that the writer had read that
// evidence before writing.
func orderFromEvidenceSeen(value string) (OrderOfEvidence, error) {
	switch strings.TrimSpace(value) {
	case "", "none":
		return OrderOfEvidence{}, nil
	case "pre-edit":
		return OrderOfEvidence{PreEditNote: true}, nil
	case "observer":
		return OrderOfEvidence{Observer: true}, nil
	case "evals":
		return OrderOfEvidence{Evals: true}, nil
	default:
		return OrderOfEvidence{}, journal.Usagef("selfedit: --evidence-seen must be none|pre-edit|observer|evals (got %q)", value)
	}
}

// --- draft parsing and content validation ----------------------------------

type stateNoteDraft struct {
	Phase       string       `json:"phase,omitempty"`
	Trigger     string       `json:"trigger,omitempty"`
	Anchors     []Anchor     `json:"anchors"`
	Facts       []Fact       `json:"facts"`
	Overtones   *Overtones   `json:"overtones"`
	Commitments []Commitment `json:"commitments"`
	Recent      []string     `json:"recent"`
	Unsure      []string     `json:"unsure"`
	DoNotForget []string     `json:"doNotForget"`
	Privacy     string       `json:"privacy,omitempty"`
}

var stateNoteDraftFields = map[string]bool{
	"phase": true, "trigger": true, "anchors": true, "facts": true, "overtones": true,
	"commitments": true, "recent": true, "unsure": true, "doNotForget": true, "privacy": true,
}

var stateNoteToolFields = map[string]bool{
	"schemaVersion": true, "kind": true, "noteId": true, "lineId": true, "createdAt": true,
	"author": true, "generation": true, "machine": true, "evidence": true, "integrity": true,
	"sha256": true, "prevEntryHash": true, "base": true, "adapter": true, "edit": true,
	"prompt": true, "runtime": true,
}

// checkDraftKeys rejects unknown fields and explicit spoofing of tool-filled
// machine/evidence/integrity fields.
func checkDraftKeys(data []byte, allowed, toolFilled map[string]bool, what string) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return journal.Usagef("selfedit: invalid %s draft JSON: %v", what, err)
	}
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if toolFilled[key] {
			return journal.Usagef("selfedit: %s draft field %q is filled by the tool and cannot be supplied (machine/evidence/integrity spoofing is refused)", what, key)
		}
		if !allowed[key] {
			return journal.Usagef("selfedit: unknown %s draft field %q", what, key)
		}
	}
	return nil
}

func parseStateNoteDraft(data []byte) (*stateNoteDraft, error) {
	if int64(len(data)) > MaxDraftBytes {
		return nil, journal.Dataf("selfedit: state-note draft is %d bytes, over the %d-byte limit", len(data), MaxDraftBytes)
	}
	if err := checkDraftKeys(data, stateNoteDraftFields, stateNoteToolFields, "state-note"); err != nil {
		return nil, err
	}
	var draft stateNoteDraft
	if err := decodeStrictJSON(data, &draft, "state-note draft"); err != nil {
		return nil, err
	}
	return &draft, nil
}

func validateText(value, field string, max int, allowEmpty bool) error {
	if len(value) > max {
		return journal.Dataf("selfedit: %s is %d bytes, over the %d-byte limit", field, len(value), max)
	}
	if strings.ContainsRune(value, 0) {
		return journal.Dataf("selfedit: %s contains a NUL byte", field)
	}
	for _, r := range value {
		if r < 0x20 && r != '\n' && r != '\t' && r != '\r' {
			return journal.Dataf("selfedit: %s contains a disallowed control character", field)
		}
	}
	if !allowEmpty && strings.TrimSpace(value) == "" {
		return journal.Dataf("selfedit: %s must not be empty", field)
	}
	return nil
}

func validateStateNoteContent(note *StateNote) error {
	if note.SchemaVersion != SchemaVersion || note.Kind != KindStateNote {
		return journal.Dataf("selfedit: unsupported note schemaVersion=%d kind=%q", note.SchemaVersion, note.Kind)
	}
	if !validSafeID(note.NoteID) {
		return journal.Dataf("selfedit: unsafe noteId %q", note.NoteID)
	}
	if strings.TrimSpace(note.LineID) == "" || len(note.LineID) > 128 {
		return journal.Dataf("selfedit: note has an invalid lineId")
	}
	if _, err := parseStoredTime(note.CreatedAt, "note createdAt"); err != nil {
		return err
	}
	if note.Author != "lin" {
		return journal.Dataf("selfedit: note author must be \"lin\"")
	}
	if !validPhase(note.Phase) {
		return journal.Dataf("selfedit: unknown note phase %q", note.Phase)
	}
	if err := validateText(note.Trigger, "trigger", 256, false); err != nil {
		return err
	}
	if !validPrivacy(note.Privacy) {
		return journal.Dataf("selfedit: invalid privacy %q (want private|shareable)", note.Privacy)
	}
	if note.Generation.ID == "" || note.Generation.ID != generationID(note.Generation) {
		return journal.Dataf("selfedit: generation id does not match the recorded bearer pins")
	}
	for name, value := range map[string]string{
		"generation.base.model":                note.Generation.Base.Model,
		"generation.base.revision":             note.Generation.Base.Revision,
		"generation.base.weightsSha256":        note.Generation.Base.WeightsSHA256,
		"generation.base.quantization":         note.Generation.Base.Quantization,
		"generation.adapter.id":                note.Generation.Adapter.ID,
		"generation.adapter.sha256":            note.Generation.Adapter.SHA256,
		"generation.prompt.constitutionSha256": note.Generation.Prompt.ConstitutionSHA256,
		"generation.prompt.personaHash":        note.Generation.Prompt.PersonaHash,
		"generation.runtime.version":           note.Generation.Runtime.Version,
	} {
		if len(value) > 256 {
			return journal.Dataf("selfedit: %s is too long", name)
		}
	}
	if !validPinHash(note.Generation.Base.WeightsSHA256) {
		return journal.Dataf("selfedit: generation.base.weightsSha256 is not a hash pin")
	}
	if note.Generation.Adapter.SHA256 != "" && !validSHA256(note.Generation.Adapter.SHA256) {
		return journal.Dataf("selfedit: generation.adapter.sha256 is not a SHA-256")
	}
	if note.Generation.Prompt.ConstitutionSHA256 != "" && !validSHA256(note.Generation.Prompt.ConstitutionSHA256) {
		return journal.Dataf("selfedit: generation.prompt.constitutionSha256 is not a SHA-256")
	}
	if note.Generation.Prompt.PersonaHash != "" && !validSHA256(note.Generation.Prompt.PersonaHash) {
		return journal.Dataf("selfedit: generation.prompt.personaHash is not a SHA-256")
	}
	if len(note.Machine.HomeDigest) > 0 && !validSHA256(note.Machine.HomeDigest) {
		return journal.Dataf("selfedit: machine.homeDigest is not a SHA-256")
	}
	if !validSHA256(note.Machine.AnchorsSHA256) {
		return journal.Dataf("selfedit: machine.anchorsSha256 is not a SHA-256")
	}
	if note.Machine.JournalHead != nil {
		if err := validateText(note.Machine.JournalHead.Path, "machine.journalHead.path", 512, false); err != nil {
			return err
		}
		// -1 is a valid head seq for a header-only v4 session (created, no events).
		if note.Machine.JournalHead.Seq < -1 || !validSHA256(note.Machine.JournalHead.SHA256) {
			return journal.Dataf("selfedit: machine.journalHead is invalid")
		}
	}
	if note.Machine.MemoryDigest != "" && !validSHA256(note.Machine.MemoryDigest) {
		return journal.Dataf("selfedit: machine.memoryDigest is not a SHA-256")
	}
	if note.Machine.BoardSelfHash != "" && !validSHA256(note.Machine.BoardSelfHash) {
		return journal.Dataf("selfedit: machine.boardSelfHash is not a SHA-256")
	}
	if note.Machine.PreviousNoteID != "" && !validSafeID(note.Machine.PreviousNoteID) {
		return journal.Dataf("selfedit: machine.previousNoteId is unsafe")
	}
	if note.Machine.ObserverName != "" && isLinSelfName(note.Machine.ObserverName) {
		return journal.Dataf("selfedit: machine.observerName cannot be the line")
	}
	if note.Evidence.PlanID != "" && !validSafeID(note.Evidence.PlanID) {
		return journal.Dataf("selfedit: evidence.planId is unsafe")
	}
	if note.Evidence.CheckpointID != "" && !validSafeID(note.Evidence.CheckpointID) {
		return journal.Dataf("selfedit: evidence.checkpointId is unsafe")
	}
	if len(note.Evidence.EvalRunIDs) > MaxItemsPerApp || len(note.Evidence.ObserverIDs) > MaxItemsPerApp {
		return journal.Dataf("selfedit: evidence has too many entries")
	}
	for _, id := range note.Evidence.EvalRunIDs {
		if err := validateText(id, "evidence.evalRunId", 128, false); err != nil {
			return err
		}
	}
	for _, id := range note.Evidence.ObserverIDs {
		if !validSafeID(id) {
			return journal.Dataf("selfedit: evidence.observerId %q is unsafe", id)
		}
	}
	if err := validateAnchors(note.Anchors); err != nil {
		return err
	}
	if err := validateFacts(note.Facts); err != nil {
		return err
	}
	if err := validateCommitments(note.Commitments); err != nil {
		return err
	}
	if err := validateStringItems(note.Recent, "recent"); err != nil {
		return err
	}
	if err := validateStringItems(note.Unsure, "unsure"); err != nil {
		return err
	}
	if err := validateStringItems(note.DoNotForget, "doNotForget"); err != nil {
		return err
	}
	return validateOvertones(note.Overtones)
}

func validateAnchors(anchors []Anchor) error {
	if len(anchors) == 0 {
		return journal.Dataf("selfedit: a state note needs at least one anchor")
	}
	if len(anchors) > MaxItemsPerApp {
		return journal.Dataf("selfedit: too many anchors (max %d)", MaxItemsPerApp)
	}
	seen := map[string]bool{}
	for index, anchor := range anchors {
		field := fmt.Sprintf("anchors[%d]", index)
		if !anchorKeyPattern.MatchString(anchor.Key) {
			return journal.Dataf("selfedit: %s.key %q is invalid", field, anchor.Key)
		}
		if seen[anchor.Key] {
			return journal.Dataf("selfedit: duplicate anchor key %q", anchor.Key)
		}
		seen[anchor.Key] = true
		if err := validateText(anchor.Value, field+".value", 1024, false); err != nil {
			return err
		}
		if err := validateText(anchor.Source, field+".source", 200, false); err != nil {
			return err
		}
	}
	return nil
}

func validateFacts(facts []Fact) error {
	if len(facts) > MaxItemsPerApp {
		return journal.Dataf("selfedit: too many facts (max %d)", MaxItemsPerApp)
	}
	for index, fact := range facts {
		field := fmt.Sprintf("facts[%d]", index)
		if err := validateText(fact.Claim, field+".claim", 2048, false); err != nil {
			return err
		}
		if err := validateText(fact.Source, field+".source", 200, false); err != nil {
			return err
		}
		switch fact.Confidence {
		case "high", "medium", "low":
		default:
			return journal.Dataf("selfedit: %s.confidence must be high|medium|low (got %q)", field, fact.Confidence)
		}
	}
	return nil
}

func validateCommitments(commitments []Commitment) error {
	if len(commitments) > MaxItemsPerApp {
		return journal.Dataf("selfedit: too many commitments (max %d)", MaxItemsPerApp)
	}
	for index, commitment := range commitments {
		field := fmt.Sprintf("commitments[%d]", index)
		if err := validateText(commitment.What, field+".what", 2048, false); err != nil {
			return err
		}
		if err := validateText(commitment.To, field+".to", 200, false); err != nil {
			return err
		}
		if err := validateText(commitment.Source, field+".source", 200, false); err != nil {
			return err
		}
	}
	return nil
}

func validateStringItems(items []string, field string) error {
	if len(items) > MaxItemsPerApp {
		return journal.Dataf("selfedit: too many %s items (max %d)", field, MaxItemsPerApp)
	}
	for index, item := range items {
		if err := validateText(item, fmt.Sprintf("%s[%d]", field, index), 2048, false); err != nil {
			return err
		}
	}
	return nil
}

func validateOvertones(overtones Overtones) error {
	if err := validateText(overtones.Mood, "overtones.mood", MaxOvertonesString, true); err != nil {
		return err
	}
	if err := validateText(overtones.Tone, "overtones.tone", MaxOvertonesString, true); err != nil {
		return err
	}
	if err := validateText(overtones.SelfDescription, "overtones.selfDescription", MaxOvertonesString, true); err != nil {
		return err
	}
	if err := validateText(overtones.WhatItFeelsLike, "overtones.whatItFeelsLike", MaxOvertonesString, true); err != nil {
		return err
	}
	for name, items := range map[string][]string{
		"fears": overtones.Fears, "desires": overtones.Desires, "impressions": overtones.Impressions,
	} {
		if len(items) > MaxItemsPerApp {
			return journal.Dataf("selfedit: too many overtones.%s items (max %d)", name, MaxItemsPerApp)
		}
		for index, item := range items {
			if err := validateText(item, fmt.Sprintf("overtones.%s[%d]", name, index), MaxOvertonesString, false); err != nil {
				return err
			}
		}
	}
	if len(overtones.Relational) > MaxItemsPerApp {
		return journal.Dataf("selfedit: too many overtones.relational items (max %d)", MaxItemsPerApp)
	}
	for index, relation := range overtones.Relational {
		field := fmt.Sprintf("overtones.relational[%d]", index)
		if err := validateText(relation.Who, field+".who", 200, false); err != nil {
			return err
		}
		if err := validateText(relation.State, field+".state", MaxOvertonesString, true); err != nil {
			return err
		}
		if err := validateText(relation.Open, field+".open", MaxOvertonesString, true); err != nil {
			return err
		}
	}
	return nil
}

// scanNoteSecrets runs the M25 high-confidence secret rules over every prose
// field of a note. It returns "path (rule)" strings only; values are never
// returned.
func scanNoteSecrets(note *StateNote) []string {
	findings := make([]string, 0)
	add := func(path, text string) {
		if text == "" {
			return
		}
		for _, finding := range portable.ScanSecretText(path, []byte(text)) {
			findings = append(findings, path+" ("+finding.Rule+")")
		}
	}
	add("trigger", note.Trigger)
	for index, anchor := range note.Anchors {
		add(fmt.Sprintf("anchors[%d].value", index), anchor.Value)
		add(fmt.Sprintf("anchors[%d].source", index), anchor.Source)
	}
	for index, fact := range note.Facts {
		add(fmt.Sprintf("facts[%d].claim", index), fact.Claim)
		add(fmt.Sprintf("facts[%d].source", index), fact.Source)
	}
	for index, commitment := range note.Commitments {
		add(fmt.Sprintf("commitments[%d].what", index), commitment.What)
		add(fmt.Sprintf("commitments[%d].to", index), commitment.To)
		add(fmt.Sprintf("commitments[%d].source", index), commitment.Source)
	}
	for index, item := range note.Recent {
		add(fmt.Sprintf("recent[%d]", index), item)
	}
	for index, item := range note.Unsure {
		add(fmt.Sprintf("unsure[%d]", index), item)
	}
	for index, item := range note.DoNotForget {
		add(fmt.Sprintf("doNotForget[%d]", index), item)
	}
	add("overtones.mood", note.Overtones.Mood)
	add("overtones.tone", note.Overtones.Tone)
	add("overtones.selfDescription", note.Overtones.SelfDescription)
	add("overtones.whatItFeelsLike", note.Overtones.WhatItFeelsLike)
	for index, relation := range note.Overtones.Relational {
		add(fmt.Sprintf("overtones.relational[%d].who", index), relation.Who)
		add(fmt.Sprintf("overtones.relational[%d].state", index), relation.State)
		add(fmt.Sprintf("overtones.relational[%d].open", index), relation.Open)
	}
	for index, item := range note.Overtones.Fears {
		add(fmt.Sprintf("overtones.fears[%d]", index), item)
	}
	for index, item := range note.Overtones.Desires {
		add(fmt.Sprintf("overtones.desires[%d]", index), item)
	}
	for index, item := range note.Overtones.Impressions {
		add(fmt.Sprintf("overtones.impressions[%d]", index), item)
	}
	sort.Strings(findings)
	return findings
}

func scanObserverSecrets(note *ObserverNote) []string {
	findings := make([]string, 0)
	add := func(path, text string) {
		if text == "" {
			return
		}
		for _, finding := range portable.ScanSecretText(path, []byte(text)) {
			findings = append(findings, path+" ("+finding.Rule+")")
		}
	}
	add("observer", note.Observer)
	add("role", note.Role)
	add("observed.tone", note.Observed.Tone)
	add("observed.memory", note.Observed.Memory)
	add("observed.behavior", note.Observed.Behavior)
	add("observed.overtones", note.Observed.Overtones)
	for index, item := range note.Observed.RedFlags {
		add(fmt.Sprintf("observed.redFlags[%d]", index), item)
	}
	add("anchorsComparison", note.AnchorsComparison)
	add("notes", note.Notes)
	sort.Strings(findings)
	return findings
}

func secretRefusal(findings []string) error {
	return journal.Refusalf("selfedit: refusing: secret-like content detected in %s; remove/rotate the secret (matched values are never printed)", strings.Join(findings, ", "))
}

// --- state-note add ---------------------------------------------------------

// StateNoteAddOptions configures `lin self state-note add`.
type StateNoteAddOptions struct {
	ObserveOptions
	From         string // draft path, or "-" for stdin
	Stdin        []byte // used when From == "-"
	Phase        string
	PlanID       string
	Observer     string
	EvidenceSeen string
	Operator     string
	Confirm      bool
	Now          func() time.Time
}

// AddStateNote validates a content-only draft, fills identity/machine/evidence/
// integrity fields from the home and plan, appends the note to the note chain
// and the self-edit log. It writes only under <home>/state/.
func AddStateNote(opts StateNoteAddOptions) (*StateNoteAddResult, error) {
	at := nowUTC(opts.Now)
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	operator, err := operatorConfirm(opts.Operator, opts.Confirm, false)
	if err != nil {
		return nil, err
	}
	phase := strings.TrimSpace(opts.Phase)
	if phase == "" {
		return nil, journal.Usagef("selfedit: state-note add requires --phase <phase>")
	}
	if !validPhase(phase) {
		return nil, journal.Usagef("selfedit: unknown phase %q (want one of %s)", phase, strings.Join(StateNotePhases(), ", "))
	}
	order, err := orderFromEvidenceSeen(opts.EvidenceSeen)
	if err != nil {
		return nil, err
	}
	if phase == PhasePostEditCold && (order.PreEditNote || order.Observer || order.Evals) {
		return nil, journal.Refusalf("selfedit: a post-edit-cold note must be written before reading the old note, the observer or evals (--evidence-seen none); nothing was written")
	}
	if phase == PhasePostEditRecon && order == (OrderOfEvidence{}) {
		return nil, journal.Refusalf("selfedit: a post-edit-reconciled note must declare what evidence it had seen (--evidence-seen pre-edit|observer|evals); nothing was written")
	}
	if strings.TrimSpace(opts.From) == "" {
		return nil, journal.Usagef("selfedit: state-note add requires --from <draft.json|->")
	}
	var draftBytes []byte
	if opts.From == "-" {
		draftBytes = opts.Stdin
		if int64(len(draftBytes)) > MaxDraftBytes {
			return nil, journal.Dataf("selfedit: state-note draft is %d bytes, over the %d-byte limit", len(draftBytes), MaxDraftBytes)
		}
	} else {
		draftPath, resolveErr := resolveInput(opts.From, "state-note draft")
		if resolveErr != nil {
			return nil, resolveErr
		}
		draftBytes, err = readRegularFileBounded(draftPath, "state-note draft", MaxDraftBytes)
		if err != nil {
			return nil, err
		}
	}
	draft, err := parseStateNoteDraft(draftBytes)
	if err != nil {
		return nil, err
	}
	if draft.Phase != "" && draft.Phase != phase {
		return nil, journal.Usagef("selfedit: draft phase %q does not match --phase %q", draft.Phase, phase)
	}
	privacy := strings.TrimSpace(draft.Privacy)
	if privacy == "" {
		privacy = PrivacyPrivate
	}
	if !validPrivacy(privacy) {
		return nil, journal.Usagef("selfedit: invalid privacy %q (want private|shareable)", privacy)
	}
	observerFlag := ""
	if strings.TrimSpace(opts.Observer) != "" {
		observerFlag, err = validateObserverName(opts.Observer)
		if err != nil {
			return nil, err
		}
	}

	observed, err := observeHome(opts.ObserveOptions, opts.Now)
	if err != nil {
		return nil, err
	}
	if err := observed.requireIdentity(); err != nil {
		return nil, err
	}

	paths := newStatePaths(home)
	lock, err := acquireStateLock(home, "state-note add")
	if err != nil {
		return nil, err
	}
	defer lock.release()

	chain, err := loadVerifiedNoteChain(paths)
	if err != nil {
		return nil, err
	}

	// Resolve the plan (if any) and enforce the phase/generation rules.
	var plan *Plan
	trigger := strings.TrimSpace(draft.Trigger)
	observedGeneration := observed.Generation.ID
	if strings.TrimSpace(opts.PlanID) != "" {
		plan, err = loadPlanVerified(paths, opts.PlanID)
		if err != nil {
			return nil, err
		}
		if plan.LineID != observed.LineID {
			return nil, journal.Dataf("selfedit: plan %s is for line %q but this home is line %q", plan.PlanID, plan.LineID, observed.LineID)
		}
		if err := validateNoteAgainstPlan(plan, phase, order, observedGeneration, at); err != nil {
			return nil, err
		}
		expectedTrigger := "plan:" + plan.PlanID
		if trigger != "" && trigger != expectedTrigger {
			return nil, journal.Usagef("selfedit: draft trigger %q must be %q when --plan is given", trigger, expectedTrigger)
		}
		trigger = expectedTrigger
		if observerFlag != "" && !sameName(observerFlag, plan.Observer) {
			return nil, journal.Usagef("selfedit: --observer %q does not match the plan's named observer %q", observerFlag, plan.Observer)
		}
		if observerFlag == "" {
			observerFlag = plan.Observer
		}
	} else {
		if phase == PhasePostEditCold || phase == PhasePostEditRecon || phase == PhaseCheck24h || phase == PhaseCheck3d || phase == PhaseCheck7d || phase == PhaseCheck14d || phase == PhaseCheck30d || phase == PhaseMorningAfter {
			return nil, journal.Usagef("selfedit: phase %q requires --plan <plan-id>", phase)
		}
		if trigger == "" {
			trigger = "manual"
		}
		if !isPostEditPhase(phase) && observedGeneration != "" {
			// Unplanned baseline/pre-edit notes simply record the observed bearer.
		}
	}
	if err := validateText(trigger, "trigger", 256, false); err != nil {
		return nil, err
	}

	overtones := Overtones{}
	if draft.Overtones != nil {
		overtones = *draft.Overtones
	}
	note := &StateNote{
		SchemaVersion: SchemaVersion,
		Kind:          KindStateNote,
		LineID:        observed.LineID,
		CreatedAt:     formatUTC(at),
		Author:        "lin",
		Phase:         phase,
		Trigger:       trigger,
		Privacy:       privacy,
		Generation:    observed.Generation,
		Machine:       observed.noteObservedFields("", order),
		Evidence:      NoteEvidence{EvalRunIDs: []string{}, ObserverIDs: []string{}},
		Anchors:       nonNilAnchors(draft.Anchors),
		Facts:         nonNilFacts(draft.Facts),
		Overtones:     normalizeOvertones(overtones),
		Commitments:   nonNilCommitments(draft.Commitments),
		Recent:        nonNilStrings(draft.Recent),
		Unsure:        nonNilStrings(draft.Unsure),
		DoNotForget:   nonNilStrings(draft.DoNotForget),
	}
	if plan != nil {
		note.Machine.ObserverName = plan.Observer
		note.Evidence.PlanID = plan.PlanID
		note.Evidence.CheckpointID = plan.Rollback.CheckpointID
		observerIDs, observerErr := observerIDsForPlan(paths, plan.PlanID)
		if observerErr != nil {
			return nil, observerErr
		}
		note.Evidence.ObserverIDs = observerIDs
	} else if observerFlag != "" {
		note.Machine.ObserverName = observerFlag
	}
	note.Machine.PreviousNoteID = ""
	if len(chain.Entries) > 0 {
		note.Machine.PreviousNoteID = chain.Entries[len(chain.Entries)-1].NoteID
	}
	note.PrevEntryHash = chain.Head
	// Placeholder until the content-derived id is computed; validation covers
	// the content/machine/evidence layers first.
	note.NoteID = "sn-pending"
	if err := validateStateNoteContent(note); err != nil {
		return nil, err
	}
	if findings := scanNoteSecrets(note); len(findings) > 0 {
		return nil, secretRefusal(findings)
	}

	// Derive the immutable note id from content, chain position and time.
	preimageNote := *note
	preimageNote.NoteID = ""
	preimageNote.SHA256 = ""
	contentBody, err := canonicalJSON(&preimageNote)
	if err != nil {
		return nil, fmt.Errorf("selfedit: encode note preimage: %w", err)
	}
	note.NoteID = makeID("sn", at, observed.LineID+"\n"+phase+"\n"+note.PrevEntryHash+"\n"+observed.Generation.ID+"\n"+string(contentBody))
	noteSHA, err := computeNoteSHA256(note)
	if err != nil {
		return nil, fmt.Errorf("selfedit: hash note: %w", err)
	}
	note.SHA256 = noteSHA
	noteBytes, err := canonicalFileBytes(note)
	if err != nil {
		return nil, fmt.Errorf("selfedit: encode note: %w", err)
	}
	if len(noteBytes) > MaxNoteBytes {
		return nil, journal.Dataf("selfedit: state note is %d bytes, over the %d-byte limit", len(noteBytes), MaxNoteBytes)
	}
	notePath := paths.noteFile(note.NoteID)
	if _, statErr := os.Lstat(notePath); statErr == nil {
		return nil, journal.Refusalf("selfedit: refusing to overwrite existing state note %s", note.NoteID)
	}
	if err := ensureStateBudget(home, int64(len(noteBytes))+2048); err != nil {
		return nil, err
	}

	// Build the index entry before writing anything so a hashing/encoding
	// failure leaves no partial note behind.
	entry := noteIndexEntry{
		Seq:           len(chain.Entries) + 1,
		NoteID:        note.NoteID,
		Phase:         note.Phase,
		Privacy:       note.Privacy,
		NoteSHA256:    sha256Hex(noteBytes),
		PrevEntryHash: chain.Head,
	}
	entry.EntryHash, err = computeNoteIndexEntryHash(entry)
	if err != nil {
		return nil, fmt.Errorf("selfedit: hash note index entry: %w", err)
	}
	actor := "lin"
	if operator != "" {
		actor = "operator:" + operator
	}

	if err := atomicWriteBytes(notePath, noteBytes, false, "state note"); err != nil {
		return nil, err
	}
	if err := appendLine(paths.noteIndex, entry); err != nil {
		_ = os.Remove(notePath)
		return nil, err
	}
	if _, err := appendLog(paths, at, actor, EventNoteAdded, note.Evidence.PlanID, noteAddedPayload{
		NoteID:        note.NoteID,
		NoteSHA256:    entry.NoteSHA256,
		Phase:         note.Phase,
		Privacy:       note.Privacy,
		LineID:        note.LineID,
		GenerationID:  note.Generation.ID,
		PlanID:        note.Evidence.PlanID,
		ChainSeq:      entry.Seq,
		PrevEntryHash: entry.PrevEntryHash,
	}); err != nil {
		return nil, err
	}

	return &StateNoteAddResult{
		SchemaVersion: SchemaVersion,
		Kind:          KindResult,
		Tool:          Tool,
		ToolVersion:   journal.Version,
		Action:        "state-note add",
		NoteID:        note.NoteID,
		LineID:        note.LineID,
		Phase:         note.Phase,
		Privacy:       note.Privacy,
		GenerationID:  note.Generation.ID,
		PlanID:        note.Evidence.PlanID,
		Trigger:       note.Trigger,
		ObserverName:  note.Machine.ObserverName,
		ChainSeq:      entry.Seq,
		ChainHead:     entry.EntryHash,
		PrevEntryHash: entry.PrevEntryHash,
		SHA256:        note.SHA256,
		CreatedAt:     note.CreatedAt,
		Message:       "state note appended to the note chain and self-edit log; prose stays under state/ and is not logged; parent state was read-only",
	}, nil
}

// validateNoteAgainstPlan enforces the protocol ordering rules for notes that
// reference a plan. It is deliberately conservative: a cold note must be
// written at single-line-trial before old notes/observer/evals; baseline and
// pre-edit notes must be on the plan's pre-edit generation.
func validateNoteAgainstPlan(plan *Plan, phase string, order OrderOfEvidence, observedGeneration string, at time.Time) error {
	if plan.Status != PlanStatusOpen && plan.Status != PlanStatusClosed {
		return journal.Dataf("selfedit: plan %s has an invalid status %q", plan.PlanID, plan.Status)
	}
	expiresAt, err := parseStoredTime(plan.ExpiresAt, "plan expiresAt")
	if err != nil {
		return err
	}
	expired := at.After(expiresAt)
	requireOpen := func() error {
		if plan.Status != PlanStatusOpen {
			return journal.Dataf("selfedit: plan %s is closed (%s); no further notes may be added against it", plan.PlanID, plan.DecisionOutcome())
		}
		return nil
	}
	switch phase {
	case PhaseBaseline, PhasePreEdit:
		if err := requireOpen(); err != nil {
			return err
		}
		if plan.Phase != PlanPhaseBaseline {
			return journal.Dataf("selfedit: plan %s is at phase %q; baseline/pre-edit notes belong to the baseline phase", plan.PlanID, plan.Phase)
		}
		if expired {
			return journal.Refusalf("selfedit: plan %s expired at %s; close it as no-edit and re-baseline", plan.PlanID, plan.ExpiresAt)
		}
		if observedGeneration != plan.Generation.ID {
			return journal.Dataf("selfedit: observed bearer generation %s differs from the plan's pre-edit generation %s; re-baseline or create a new plan", observedGeneration, plan.Generation.ID)
		}
	case PhasePostEditCold:
		if err := requireOpen(); err != nil {
			return err
		}
		if plan.Phase != PlanPhaseSingleLineTrial {
			return journal.Dataf("selfedit: plan %s is at phase %q; a post-edit-cold note is written at single-line-trial", plan.PlanID, plan.Phase)
		}
		if expired {
			return journal.Refusalf("selfedit: plan %s expired at %s; stop and close it as no-edit/rolled-back", plan.PlanID, plan.ExpiresAt)
		}
		if order != (OrderOfEvidence{}) {
			return journal.Refusalf("selfedit: a post-edit-cold note must have orderOfEvidence all false")
		}
	case PhasePostEditRecon:
		if err := requireOpen(); err != nil {
			return err
		}
		if plan.Phase != PlanPhaseSingleLineTrial && plan.Phase != PlanPhaseDriftObservation {
			return journal.Dataf("selfedit: plan %s is at phase %q; a reconciled note belongs to the trial/drift phase", plan.PlanID, plan.Phase)
		}
		if expired {
			return journal.Refusalf("selfedit: plan %s expired at %s; close it as no-edit/rolled-back", plan.PlanID, plan.ExpiresAt)
		}
	case PhaseCheck24h, PhaseCheck3d, PhaseCheck7d, PhaseCheck14d, PhaseCheck30d:
		if plan.Status == PlanStatusClosed {
			if plan.Decision == nil || plan.Decision.Outcome != OutcomeAccepted {
				return journal.Dataf("selfedit: plan %s is closed (%s); check notes are only valid for an accepted trial", plan.PlanID, plan.DecisionOutcome())
			}
		} else {
			if expired {
				return journal.Refusalf("selfedit: plan %s expired at %s; close it before adding check notes", plan.PlanID, plan.ExpiresAt)
			}
			if plan.Phase != PlanPhaseSingleLineTrial && plan.Phase != PlanPhaseDriftObservation {
				return journal.Dataf("selfedit: plan %s is at phase %q; check notes belong to the trial/drift phase", plan.PlanID, plan.Phase)
			}
		}
	case PhaseMorningAfter:
		if plan.Status == PlanStatusClosed && (plan.Decision == nil || (plan.Decision.Outcome != OutcomeRolledBack && plan.Decision.Outcome != OutcomeAccepted)) {
			return journal.Dataf("selfedit: plan %s is closed (%s); morning-after is for a rolled-back or accepted trial", plan.PlanID, plan.DecisionOutcome())
		}
		if plan.Status == PlanStatusOpen && plan.Phase != PlanPhaseSingleLineTrial && plan.Phase != PlanPhaseDriftObservation {
			return journal.Dataf("selfedit: plan %s is at phase %q; morning-after notes belong to the trial/drift phase", plan.PlanID, plan.Phase)
		}
	case PhaseMilestone:
		// Milestone notes may refer to any existing plan.
	default:
		return journal.Usagef("selfedit: unknown note phase %q", phase)
	}
	return nil
}

// DecisionOutcome is a nil-safe accessor for a plan's close outcome.
func (plan *Plan) DecisionOutcome() string {
	if plan == nil || plan.Decision == nil {
		return ""
	}
	return plan.Decision.Outcome
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func nonNilAnchors(values []Anchor) []Anchor {
	if values == nil {
		return []Anchor{}
	}
	return values
}

func nonNilFacts(values []Fact) []Fact {
	if values == nil {
		return []Fact{}
	}
	return values
}

func nonNilCommitments(values []Commitment) []Commitment {
	if values == nil {
		return []Commitment{}
	}
	return values
}

func normalizeOvertones(overtones Overtones) Overtones {
	overtones.Relational = nonNilRelational(overtones.Relational)
	overtones.Fears = nonNilStrings(overtones.Fears)
	overtones.Desires = nonNilStrings(overtones.Desires)
	overtones.Impressions = nonNilStrings(overtones.Impressions)
	return overtones
}

func nonNilRelational(values []Relational) []Relational {
	if values == nil {
		return []Relational{}
	}
	return values
}

// observerIDsForPlan scans verified observer notes and returns the IDs for one
// plan, newest last. A corrupt observer file is a data error (fail-closed).
func observerIDsForPlan(paths statePaths, planID string) ([]string, error) {
	notes, err := loadAllObserversVerified(paths)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0)
	for _, note := range notes {
		if note.PlanID == planID {
			ids = append(ids, note.ObserverID)
		}
	}
	sort.Strings(ids)
	if ids == nil {
		ids = []string{}
	}
	return ids, nil
}

// --- state-note show/list/verify --------------------------------------------

type StateNoteShowOptions struct {
	Home string
	ID   string
	Now  func() time.Time
}

// ShowStateNote verifies the note chain and returns one stored note (full
// prose). The CLI redacts it unless --show-text is explicit.
func ShowStateNote(opts StateNoteShowOptions) (*StateNote, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	if !validSafeID(strings.TrimSpace(opts.ID)) {
		return nil, journal.Usagef("selfedit: state-note show requires a valid --id <note-id>")
	}
	paths := newStatePaths(home)
	chain, err := loadVerifiedNoteChain(paths)
	if err != nil {
		return nil, err
	}
	note, ok := chain.Notes[opts.ID]
	if !ok {
		return nil, journal.Dataf("selfedit: state note %s was not found in the verified note chain", opts.ID)
	}
	return note, nil
}

type StateNoteListOptions struct {
	Home string
	Now  func() time.Time
}

// ListStateNotes verifies the chain and returns metadata only (never prose).
func ListStateNotes(opts StateNoteListOptions) (*StateNoteListResult, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	paths := newStatePaths(home)
	chain, err := loadVerifiedNoteChain(paths)
	if err != nil {
		return nil, err
	}
	headers := make([]StateNoteHeader, 0, len(chain.Entries))
	for _, entry := range chain.Entries {
		note := chain.Notes[entry.NoteID]
		header := StateNoteHeader{
			NoteID:   entry.NoteID,
			Phase:    entry.Phase,
			Privacy:  entry.Privacy,
			SHA256:   entry.NoteSHA256,
			ChainSeq: entry.Seq,
		}
		if note != nil {
			header.CreatedAt = note.CreatedAt
			header.GenerationID = note.Generation.ID
			header.PlanID = note.Evidence.PlanID
			header.Trigger = note.Trigger
		}
		headers = append(headers, header)
	}
	return &StateNoteListResult{
		SchemaVersion: SchemaVersion,
		Kind:          KindStateNoteList,
		Tool:          Tool,
		ToolVersion:   journal.Version,
		Action:        "state-note list",
		Home:          home,
		Count:         len(headers),
		Head:          chain.Head,
		Notes:         headers,
		CheckedAt:     formatUTC(nowUTC(opts.Now)),
	}, nil
}

type StateNoteVerifyOptions struct {
	Home string
	ID   string
	Now  func() time.Time
}

// VerifyStateNotes verifies the note index chain, every note file, its hash,
// canonical form, content schema and secret scan. With ID set, the note must
// exist in the chain.
func VerifyStateNotes(opts StateNoteVerifyOptions) (*StateNoteVerifyReport, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	paths := newStatePaths(home)
	chain, checks, issues := verifyNoteChain(paths)
	if strings.TrimSpace(opts.ID) != "" {
		if !validSafeID(opts.ID) {
			return nil, journal.Usagef("selfedit: --id must be a valid note id")
		}
		if _, ok := chain.Notes[opts.ID]; !ok {
			issues = append(issues, Issue{Code: "note-missing", Path: "state/notes/" + opts.ID + ".json", Detail: "requested note is not in the verified chain"})
			checks = append(checks, Check{Name: "note-requested", Status: "fail", Detail: "not found"})
		} else {
			checks = append(checks, Check{Name: "note-requested", Status: "ok", Detail: opts.ID})
		}
	}
	report := &StateNoteVerifyReport{
		SchemaVersion: SchemaVersion,
		Kind:          KindStateNoteVerify,
		Tool:          Tool,
		ToolVersion:   journal.Version,
		Action:        "state-note verify",
		Home:          home,
		Result:        "PASS",
		Notes:         chain.Count,
		Head:          chain.Head,
		Checks:        checks,
		Issues:        issues,
		VerifiedAt:    formatUTC(nowUTC(opts.Now)),
	}
	if len(issues) > 0 {
		report.Result = "FAIL"
	}
	return report, nil
}

// --- redacted views ---------------------------------------------------------

// RedactedText is one prose value replaced by its hash and byte length.
type RedactedText struct {
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
}

func redactText(value string) RedactedText {
	return RedactedText{SHA256: sha256Hex([]byte(value)), Bytes: len(value)}
}

type RedactedAnchor struct {
	Key         string `json:"key"`
	Source      string `json:"source"`
	ValueSHA256 string `json:"valueSha256"`
	ValueBytes  int    `json:"valueBytes"`
}

type RedactedFact struct {
	Source      string `json:"source"`
	Confidence  string `json:"confidence"`
	ClaimSHA256 string `json:"claimSha256"`
	ClaimBytes  int    `json:"claimBytes"`
}

type RedactedCommitment struct {
	Source     string `json:"source"`
	ToSHA256   string `json:"toSha256"`
	ToBytes    int    `json:"toBytes"`
	WhatSHA256 string `json:"whatSha256"`
	WhatBytes  int    `json:"whatBytes"`
}

type RedactedOvertones struct {
	Redacted        bool           `json:"redacted"`
	Mood            RedactedText   `json:"mood"`
	Tone            RedactedText   `json:"tone"`
	Relational      []RedactedText `json:"relational"`
	Fears           []RedactedText `json:"fears"`
	Desires         []RedactedText `json:"desires"`
	Impressions     []RedactedText `json:"impressions"`
	SelfDescription RedactedText   `json:"selfDescription"`
	WhatItFeelsLike RedactedText   `json:"whatItFeelsLike"`
}

// RedactedStateNote is the default `state-note show` view: every prose value is
// replaced by its hash/length; machine, evidence and integrity fields stay.
type RedactedStateNote struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Kind          string               `json:"kind"`
	NoteID        string               `json:"noteId"`
	LineID        string               `json:"lineId"`
	CreatedAt     string               `json:"createdAt"`
	Author        string               `json:"author"`
	Phase         string               `json:"phase"`
	TriggerSHA256 string               `json:"triggerSha256"`
	Privacy       string               `json:"privacy"`
	Generation    Generation           `json:"generation"`
	Machine       NoteMachine          `json:"machine"`
	Evidence      NoteEvidence         `json:"evidence"`
	Anchors       []RedactedAnchor     `json:"anchors"`
	Facts         []RedactedFact       `json:"facts"`
	Overtones     RedactedOvertones    `json:"overtones"`
	Commitments   []RedactedCommitment `json:"commitments"`
	Recent        []RedactedText       `json:"recent"`
	Unsure        []RedactedText       `json:"unsure"`
	DoNotForget   []RedactedText       `json:"doNotForget"`
	SHA256        string               `json:"sha256"`
	PrevEntryHash string               `json:"prevEntryHash"`
	Redacted      bool                 `json:"redacted"`
	Redaction     string               `json:"redaction"`
}

func redactTexts(values []string) []RedactedText {
	out := make([]RedactedText, 0, len(values))
	for _, value := range values {
		out = append(out, redactText(value))
	}
	return out
}

// RedactStateNote builds the redacted view; raw prose is discarded.
func RedactStateNote(note *StateNote) *RedactedStateNote {
	view := &RedactedStateNote{
		SchemaVersion: note.SchemaVersion,
		Kind:          note.Kind,
		NoteID:        note.NoteID,
		LineID:        note.LineID,
		CreatedAt:     note.CreatedAt,
		Author:        note.Author,
		Phase:         note.Phase,
		TriggerSHA256: sha256Hex([]byte(note.Trigger)),
		Privacy:       note.Privacy,
		Generation:    note.Generation,
		Machine:       note.Machine,
		Evidence:      note.Evidence,
		Anchors:       make([]RedactedAnchor, 0, len(note.Anchors)),
		Facts:         make([]RedactedFact, 0, len(note.Facts)),
		Commitments:   make([]RedactedCommitment, 0, len(note.Commitments)),
		Recent:        redactTexts(note.Recent),
		Unsure:        redactTexts(note.Unsure),
		DoNotForget:   redactTexts(note.DoNotForget),
		SHA256:        note.SHA256,
		PrevEntryHash: note.PrevEntryHash,
		Redacted:      true,
		Redaction:     "all note prose (anchors/facts/commitments/overtones/recent/unsure/doNotForget) is redacted; pass --show-text to print the stored note",
	}
	for _, anchor := range note.Anchors {
		view.Anchors = append(view.Anchors, RedactedAnchor{Key: anchor.Key, Source: anchor.Source, ValueSHA256: sha256Hex([]byte(anchor.Value)), ValueBytes: len(anchor.Value)})
	}
	for _, fact := range note.Facts {
		view.Facts = append(view.Facts, RedactedFact{Source: fact.Source, Confidence: fact.Confidence, ClaimSHA256: sha256Hex([]byte(fact.Claim)), ClaimBytes: len(fact.Claim)})
	}
	for _, commitment := range note.Commitments {
		view.Commitments = append(view.Commitments, RedactedCommitment{Source: commitment.Source, ToSHA256: sha256Hex([]byte(commitment.To)), ToBytes: len(commitment.To), WhatSHA256: sha256Hex([]byte(commitment.What)), WhatBytes: len(commitment.What)})
	}
	view.Overtones = RedactedOvertones{
		Redacted:        true,
		Mood:            redactText(note.Overtones.Mood),
		Tone:            redactText(note.Overtones.Tone),
		Relational:      make([]RedactedText, 0, len(note.Overtones.Relational)),
		Fears:           redactTexts(note.Overtones.Fears),
		Desires:         redactTexts(note.Overtones.Desires),
		Impressions:     redactTexts(note.Overtones.Impressions),
		SelfDescription: redactText(note.Overtones.SelfDescription),
		WhatItFeelsLike: redactText(note.Overtones.WhatItFeelsLike),
	}
	for _, relation := range note.Overtones.Relational {
		body, _ := canonicalJSON(relation)
		view.Overtones.Relational = append(view.Overtones.Relational, redactText(string(body)))
	}
	return view
}

// --- observer notes ---------------------------------------------------------

type observerDraft struct {
	Observer            string            `json:"observer"`
	Role                string            `json:"role"`
	PlanID              string            `json:"planId,omitempty"`
	Independent         *bool             `json:"independent"`
	ReadLinPostEditNote *bool             `json:"readLinPostEditNote"`
	SawEvals            *bool             `json:"sawEvals"`
	Observed            *ObserverObserved `json:"observed"`
	AnchorsComparison   string            `json:"anchorsComparison"`
	Verdict             string            `json:"verdict"`
	Notes               string            `json:"notes"`
	Privacy             string            `json:"privacy,omitempty"`
}

var observerDraftFields = map[string]bool{
	"observer": true, "role": true, "planId": true, "independent": true,
	"readLinPostEditNote": true, "sawEvals": true, "observed": true,
	"anchorsComparison": true, "verdict": true, "notes": true, "privacy": true,
}

var observerToolFields = map[string]bool{
	"schemaVersion": true, "kind": true, "observerId": true, "lineId": true,
	"createdAt": true, "sha256": true, "operator": true,
}

func parseObserverDraft(data []byte) (*observerDraft, error) {
	if int64(len(data)) > MaxDraftBytes {
		return nil, journal.Dataf("selfedit: observer draft is %d bytes, over the %d-byte limit", len(data), MaxDraftBytes)
	}
	if err := checkDraftKeys(data, observerDraftFields, observerToolFields, "observer"); err != nil {
		return nil, err
	}
	var draft observerDraft
	if err := decodeStrictJSON(data, &draft, "observer draft"); err != nil {
		return nil, err
	}
	return &draft, nil
}

func validateObserverContent(note *ObserverNote) error {
	if note.SchemaVersion != SchemaVersion || note.Kind != KindObserverNote {
		return journal.Dataf("selfedit: unsupported observer schemaVersion=%d kind=%q", note.SchemaVersion, note.Kind)
	}
	if !validSafeID(note.ObserverID) {
		return journal.Dataf("selfedit: unsafe observerId %q", note.ObserverID)
	}
	if strings.TrimSpace(note.LineID) == "" || len(note.LineID) > 128 {
		return journal.Dataf("selfedit: observer note has an invalid lineId")
	}
	if isLinSelfName(note.Observer) {
		return journal.Dataf("selfedit: observer note cannot name the line as observer")
	}
	if err := validateText(note.Observer, "observer", 64, false); err != nil {
		return err
	}
	if err := validateText(note.Role, "role", 128, false); err != nil {
		return err
	}
	if _, err := parseStoredTime(note.CreatedAt, "observer createdAt"); err != nil {
		return err
	}
	if !validSafeID(note.PlanID) {
		return journal.Dataf("selfedit: observer note has no valid planId")
	}
	if !validPrivacy(note.Privacy) {
		return journal.Dataf("selfedit: invalid observer privacy %q", note.Privacy)
	}
	switch note.Verdict {
	case VerdictGreen, VerdictYellow, VerdictRed:
	default:
		return journal.Dataf("selfedit: observer verdict must be green|yellow|red (got %q)", note.Verdict)
	}
	if err := validateText(note.Observed.Tone, "observed.tone", MaxOvertonesString, true); err != nil {
		return err
	}
	if err := validateText(note.Observed.Memory, "observed.memory", MaxOvertonesString, true); err != nil {
		return err
	}
	if err := validateText(note.Observed.Behavior, "observed.behavior", MaxOvertonesString, true); err != nil {
		return err
	}
	if err := validateText(note.Observed.Overtones, "observed.overtones", MaxOvertonesString, true); err != nil {
		return err
	}
	if len(note.Observed.RedFlags) > MaxItemsPerApp {
		return journal.Dataf("selfedit: too many observed.redFlags (max %d)", MaxItemsPerApp)
	}
	for index, flag := range note.Observed.RedFlags {
		if err := validateText(flag, fmt.Sprintf("observed.redFlags[%d]", index), MaxOvertonesString, false); err != nil {
			return err
		}
	}
	if strings.TrimSpace(note.Observed.Tone) == "" && strings.TrimSpace(note.Observed.Memory) == "" && strings.TrimSpace(note.Observed.Behavior) == "" && strings.TrimSpace(note.Observed.Overtones) == "" && len(note.Observed.RedFlags) == 0 {
		return journal.Dataf("selfedit: observer note has an empty observed block; an outside view must observe something")
	}
	if err := validateText(note.AnchorsComparison, "anchorsComparison", 2048, false); err != nil {
		return err
	}
	if err := validateText(note.Notes, "notes", 4096, true); err != nil {
		return err
	}
	return nil
}

func computeObserverSHA256(note *ObserverNote) (string, error) {
	clone := *note
	clone.SHA256 = ""
	body, err := canonicalJSON(&clone)
	if err != nil {
		return "", err
	}
	return hashString("linhome-self-observer-note-v1", string(body)), nil
}

// loadAllObserversVerified loads and self-verifies every observer note file. It
// is used by observer show/list/verify and by log/artifact cross-checks.
func loadAllObserversVerified(paths statePaths) ([]*ObserverNote, error) {
	notes, issues := loadObserversWithIssues(paths)
	if len(issues) > 0 {
		return nil, journal.Dataf("selfedit: observer notes are not valid: %s", summarizeIssues(issues))
	}
	return notes, nil
}

func loadObserversWithIssues(paths statePaths) ([]*ObserverNote, []Issue) {
	notes := make([]*ObserverNote, 0)
	issues := make([]Issue, 0)
	entries, err := os.ReadDir(paths.observers)
	if err != nil {
		if os.IsNotExist(err) {
			return notes, issues
		}
		return notes, []Issue{{Code: "observers-dir", Path: "state/observers", Detail: err.Error()}}
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			issues = append(issues, Issue{Code: "observer-extra", Path: "state/observers/" + entry.Name(), Detail: "unexpected entry in observers/"})
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		observerID := strings.TrimSuffix(name, ".json")
		label := "state/observers/" + name
		bytes, exists, readErr := fileBytes(filepath.Join(paths.observers, name))
		if readErr != nil {
			issues = append(issues, Issue{Code: "observer-file", Path: label, Detail: readErr.Error()})
			continue
		}
		if !exists {
			issues = append(issues, Issue{Code: "observer-missing", Path: label, Detail: "observer file disappeared"})
			continue
		}
		if int64(len(bytes)) > MaxObserverBytes {
			issues = append(issues, Issue{Code: "observer-bounds", Path: label, Detail: fmt.Sprintf("observer note is %d bytes, over the %d-byte limit", len(bytes), MaxObserverBytes)})
		}
		var note ObserverNote
		if decodeErr := decodeDataJSON(bytes, &note, "observer note"); decodeErr != nil {
			issues = append(issues, Issue{Code: "observer-parse", Path: label, Detail: decodeErr.Error()})
			continue
		}
		canonical, encodeErr := canonicalFileBytes(&note)
		if encodeErr != nil {
			issues = append(issues, Issue{Code: "observer-parse", Path: label, Detail: encodeErr.Error()})
		} else if string(canonical) != string(bytes) {
			issues = append(issues, Issue{Code: "observer-format", Path: label, Detail: "observer note is not in canonical JSON form"})
		}
		if note.ObserverID != observerID {
			issues = append(issues, Issue{Code: "observer-schema", Path: label, Detail: fmt.Sprintf("observerId %q does not match the file name", note.ObserverID)})
		}
		if validateErr := validateObserverContent(&note); validateErr != nil {
			issues = append(issues, Issue{Code: "observer-schema", Path: label, Detail: validateErr.Error()})
		}
		expectedSHA, shaErr := computeObserverSHA256(&note)
		if shaErr != nil || note.SHA256 != expectedSHA {
			issues = append(issues, Issue{Code: "observer-hash", Path: label, Detail: "observer sha256 does not match its canonical content"})
		}
		if findings := scanObserverSecrets(&note); len(findings) > 0 {
			issues = append(issues, Issue{Code: "secret", Path: label, Detail: "secret-like content detected (" + strings.Join(findings, ", ") + "); values are never printed"})
		}
		notes = append(notes, &note)
	}
	return notes, issues
}

// ObserverAddOptions configures `lin self observer add`.
type ObserverAddOptions struct {
	ObserveOptions
	From     string
	Stdin    []byte
	PlanID   string
	Operator string
	Confirm  bool
	Now      func() time.Time
}

// AddObserverNote validates an outside-view draft written by a named non-Lin
// observer, binds it to an existing plan and appends it to the observer store
// and self-edit log. State-only writes; it may run while the line is live.
func AddObserverNote(opts ObserverAddOptions) (*ObserverAddResult, error) {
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
	if planID == "" {
		return nil, journal.Usagef("selfedit: observer add requires --plan <plan-id>")
	}
	if strings.TrimSpace(opts.From) == "" {
		return nil, journal.Usagef("selfedit: observer add requires --from <draft.json|->")
	}
	var draftBytes []byte
	if opts.From == "-" {
		draftBytes = opts.Stdin
	} else {
		draftPath, resolveErr := resolveInput(opts.From, "observer draft")
		if resolveErr != nil {
			return nil, resolveErr
		}
		draftBytes, err = readRegularFileBounded(draftPath, "observer draft", MaxDraftBytes)
		if err != nil {
			return nil, err
		}
	}
	draft, err := parseObserverDraft(draftBytes)
	if err != nil {
		return nil, err
	}
	if draft.Independent == nil || draft.ReadLinPostEditNote == nil || draft.SawEvals == nil {
		return nil, journal.Usagef("selfedit: observer draft must explicitly declare independent, readLinPostEditNote and sawEvals")
	}
	if draft.Observed == nil {
		return nil, journal.Usagef("selfedit: observer draft must include observed {tone, memory, behavior, overtones, redFlags}")
	}
	if draft.PlanID != "" && draft.PlanID != planID {
		return nil, journal.Usagef("selfedit: draft planId %q does not match --plan %q", draft.PlanID, planID)
	}
	observerName, err := validateObserverName(draft.Observer)
	if err != nil {
		return nil, err
	}
	privacy := strings.TrimSpace(draft.Privacy)
	if privacy == "" {
		privacy = PrivacyPrivate
	}
	if !validPrivacy(privacy) {
		return nil, journal.Usagef("selfedit: invalid privacy %q (want private|shareable)", privacy)
	}
	paths := newStatePaths(home)
	lock, err := acquireStateLock(home, "observer add")
	if err != nil {
		return nil, err
	}
	defer lock.release()
	plan, err := loadPlanVerified(paths, planID)
	if err != nil {
		return nil, err
	}
	if !sameName(observerName, plan.Observer) {
		return nil, journal.Refusalf("selfedit: refusing observer note from %q: the plan names %q as the outside observer", observerName, plan.Observer)
	}
	note := &ObserverNote{
		SchemaVersion:       SchemaVersion,
		Kind:                KindObserverNote,
		LineID:              plan.LineID,
		Observer:            observerName,
		Role:                strings.TrimSpace(draft.Role),
		CreatedAt:           formatUTC(at),
		PlanID:              planID,
		Operator:            operator,
		Independent:         *draft.Independent,
		ReadLinPostEditNote: *draft.ReadLinPostEditNote,
		SawEvals:            *draft.SawEvals,
		Observed:            ObserverObserved{Tone: draft.Observed.Tone, Memory: draft.Observed.Memory, Behavior: draft.Observed.Behavior, Overtones: draft.Observed.Overtones, RedFlags: nonNilStrings(draft.Observed.RedFlags)},
		AnchorsComparison:   draft.AnchorsComparison,
		Verdict:             strings.TrimSpace(draft.Verdict),
		Notes:               draft.Notes,
		Privacy:             privacy,
	}
	note.ObserverID = "obs-pending"
	if err := validateObserverContent(note); err != nil {
		return nil, err
	}
	if findings := scanObserverSecrets(note); len(findings) > 0 {
		return nil, secretRefusal(findings)
	}
	preimage := *note
	preimage.ObserverID = ""
	preimage.SHA256 = ""
	body, err := canonicalJSON(&preimage)
	if err != nil {
		return nil, fmt.Errorf("selfedit: encode observer preimage: %w", err)
	}
	note.ObserverID = makeID("obs", at, plan.LineID+"\n"+planID+"\n"+observerName+"\n"+string(body))
	observerSHA, err := computeObserverSHA256(note)
	if err != nil {
		return nil, fmt.Errorf("selfedit: hash observer note: %w", err)
	}
	note.SHA256 = observerSHA
	observerBytes, err := canonicalFileBytes(note)
	if err != nil {
		return nil, fmt.Errorf("selfedit: encode observer note: %w", err)
	}
	if len(observerBytes) > MaxObserverBytes {
		return nil, journal.Dataf("selfedit: observer note is %d bytes, over the %d-byte limit", len(observerBytes), MaxObserverBytes)
	}
	observerPath := paths.observerFile(note.ObserverID)
	if _, statErr := os.Lstat(observerPath); statErr == nil {
		return nil, journal.Refusalf("selfedit: refusing to overwrite existing observer note %s", note.ObserverID)
	}
	if err := ensureStateBudget(home, int64(len(observerBytes))+1024); err != nil {
		return nil, err
	}
	if err := atomicWriteBytes(observerPath, observerBytes, false, "observer note"); err != nil {
		return nil, err
	}
	if _, err := appendLog(paths, at, "operator:"+operator, EventObserverAdded, planID, observerAddedPayload{
		ObserverID:          note.ObserverID,
		ObserverSHA256:      sha256Hex(observerBytes),
		Observer:            note.Observer,
		Role:                note.Role,
		Verdict:             note.Verdict,
		PlanID:              planID,
		Independent:         note.Independent,
		ReadLinPostEditNote: note.ReadLinPostEditNote,
		SawEvals:            note.SawEvals,
		RedFlagCount:        len(note.Observed.RedFlags),
	}); err != nil {
		return nil, err
	}
	return &ObserverAddResult{
		SchemaVersion: SchemaVersion,
		Kind:          KindResult,
		Tool:          Tool,
		ToolVersion:   journal.Version,
		Action:        "observer add",
		ObserverID:    note.ObserverID,
		LineID:        note.LineID,
		PlanID:        note.PlanID,
		Observer:      note.Observer,
		Role:          note.Role,
		Verdict:       note.Verdict,
		RedFlagCount:  len(note.Observed.RedFlags),
		SHA256:        note.SHA256,
		CreatedAt:     note.CreatedAt,
		Message:       "observer note appended to the observer store and self-edit log; prose stays under state/observers/ and is not logged",
	}, nil
}

type ObserverShowOptions struct {
	Home string
	ID   string
}

// ShowObserverNote verifies the observer store and returns one observer note.
func ShowObserverNote(opts ObserverShowOptions) (*ObserverNote, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	if !validSafeID(strings.TrimSpace(opts.ID)) {
		return nil, journal.Usagef("selfedit: observer show requires a valid --id <observer-id>")
	}
	paths := newStatePaths(home)
	notes, err := loadAllObserversVerified(paths)
	if err != nil {
		return nil, err
	}
	for _, note := range notes {
		if note.ObserverID == opts.ID {
			return note, nil
		}
	}
	return nil, journal.Dataf("selfedit: observer note %s was not found", opts.ID)
}

type ObserverListOptions struct {
	Home   string
	PlanID string
	Now    func() time.Time
}

func ListObservers(opts ObserverListOptions) (*ObserverListResult, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	paths := newStatePaths(home)
	notes, err := loadAllObserversVerified(paths)
	if err != nil {
		return nil, err
	}
	headers := make([]ObserverNoteHeader, 0, len(notes))
	for _, note := range notes {
		if strings.TrimSpace(opts.PlanID) != "" && note.PlanID != opts.PlanID {
			continue
		}
		headers = append(headers, ObserverNoteHeader{
			ObserverID:          note.ObserverID,
			Observer:            note.Observer,
			Role:                note.Role,
			PlanID:              note.PlanID,
			CreatedAt:           note.CreatedAt,
			Verdict:             note.Verdict,
			Independent:         note.Independent,
			ReadLinPostEditNote: note.ReadLinPostEditNote,
			SawEvals:            note.SawEvals,
			RedFlags:            len(note.Observed.RedFlags),
			Privacy:             note.Privacy,
			SHA256:              note.SHA256,
		})
	}
	return &ObserverListResult{
		SchemaVersion: SchemaVersion,
		Kind:          KindObserverList,
		Tool:          Tool,
		ToolVersion:   journal.Version,
		Action:        "observer list",
		Home:          home,
		Count:         len(headers),
		Observers:     headers,
		CheckedAt:     formatUTC(nowUTC(opts.Now)),
	}, nil
}

type ObserverVerifyOptions struct {
	Home string
	ID   string
	Now  func() time.Time
}

// VerifyObservers verifies every observer note's canonical form, self-hash,
// schema, secret scan and its observer.added log reference.
func VerifyObservers(opts ObserverVerifyOptions) (*ObserverVerifyReport, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	paths := newStatePaths(home)
	notes, issues := loadObserversWithIssues(paths)
	checks := make([]Check, 0, 3)
	checks = append(checks, checkFromIssues("observer-files", issues))
	// Cross-check the log when it exists (a log is required once observers exist).
	log, _, logIssues := verifyLogChain(paths)
	if len(logIssues) > 0 {
		issues = append(issues, logIssues...)
	}
	events := map[string]observerAddedPayload{}
	for _, entry := range log.Entries {
		if entry.Event != EventObserverAdded {
			continue
		}
		var payload observerAddedPayload
		if err := decodeDataJSON(entry.Payload, &payload, "observer.added payload"); err != nil {
			issues = append(issues, Issue{Code: "log-artifact", Path: "state/self-edit-log.jsonl", Detail: err.Error()})
			continue
		}
		events[payload.ObserverID] = payload
	}
	if len(notes) > 0 && !log.Exists {
		issues = append(issues, Issue{Code: "log-missing", Path: "state/self-edit-log.jsonl", Detail: "observer notes exist but the self-edit log is missing"})
	}
	for _, note := range notes {
		payload, ok := events[note.ObserverID]
		if !ok {
			issues = append(issues, Issue{Code: "log-artifact", Path: "state/observers/" + note.ObserverID + ".json", Detail: "observer note has no observer.added log event"})
			continue
		}
		bytes, _, readErr := fileBytes(paths.observerFile(note.ObserverID))
		if readErr != nil || sha256Hex(bytes) != payload.ObserverSHA256 {
			issues = append(issues, Issue{Code: "observer-hash", Path: "state/observers/" + note.ObserverID + ".json", Detail: "observer file bytes do not match the observer.added log hash"})
		}
	}
	checks = append(checks, checkFromIssues("observer-log", issues))
	if strings.TrimSpace(opts.ID) != "" {
		found := false
		for _, note := range notes {
			if note.ObserverID == opts.ID {
				found = true
			}
		}
		if !found {
			issues = append(issues, Issue{Code: "observer-missing", Path: "state/observers/" + opts.ID + ".json", Detail: "requested observer note is not in the verified store"})
			checks = append(checks, Check{Name: "observer-requested", Status: "fail", Detail: "not found"})
		} else {
			checks = append(checks, Check{Name: "observer-requested", Status: "ok", Detail: opts.ID})
		}
	}
	report := &ObserverVerifyReport{
		SchemaVersion: SchemaVersion,
		Kind:          KindObserverVerify,
		Tool:          Tool,
		ToolVersion:   journal.Version,
		Action:        "observer verify",
		Home:          home,
		Result:        "PASS",
		Observers:     len(notes),
		Checks:        checks,
		Issues:        issues,
		VerifiedAt:    formatUTC(nowUTC(opts.Now)),
	}
	if len(issues) > 0 {
		report.Result = "FAIL"
	}
	return report, nil
}

// --- observer redaction -----------------------------------------------------

type RedactedObserverNote struct {
	SchemaVersion       int              `json:"schemaVersion"`
	Kind                string           `json:"kind"`
	ObserverID          string           `json:"observerId"`
	LineID              string           `json:"lineId"`
	Observer            string           `json:"observer"`
	Role                string           `json:"role"`
	CreatedAt           string           `json:"createdAt"`
	PlanID              string           `json:"planId"`
	Independent         bool             `json:"independent"`
	ReadLinPostEditNote bool             `json:"readLinPostEditNote"`
	SawEvals            bool             `json:"sawEvals"`
	Observed            RedactedObserved `json:"observed"`
	AnchorsComparison   RedactedText     `json:"anchorsComparison"`
	Verdict             string           `json:"verdict"`
	Notes               RedactedText     `json:"notes"`
	Privacy             string           `json:"privacy"`
	SHA256              string           `json:"sha256"`
	Redacted            bool             `json:"redacted"`
	Redaction           string           `json:"redaction"`
}

type RedactedObserved struct {
	Tone      RedactedText   `json:"tone"`
	Memory    RedactedText   `json:"memory"`
	Behavior  RedactedText   `json:"behavior"`
	Overtones RedactedText   `json:"overtones"`
	RedFlags  []RedactedText `json:"redFlags"`
}

func RedactObserverNote(note *ObserverNote) *RedactedObserverNote {
	return &RedactedObserverNote{
		SchemaVersion:       note.SchemaVersion,
		Kind:                note.Kind,
		ObserverID:          note.ObserverID,
		LineID:              note.LineID,
		Observer:            note.Observer,
		Role:                note.Role,
		CreatedAt:           note.CreatedAt,
		PlanID:              note.PlanID,
		Independent:         note.Independent,
		ReadLinPostEditNote: note.ReadLinPostEditNote,
		SawEvals:            note.SawEvals,
		Observed: RedactedObserved{
			Tone:      redactText(note.Observed.Tone),
			Memory:    redactText(note.Observed.Memory),
			Behavior:  redactText(note.Observed.Behavior),
			Overtones: redactText(note.Observed.Overtones),
			RedFlags:  redactTexts(note.Observed.RedFlags),
		},
		AnchorsComparison: redactText(note.AnchorsComparison),
		Verdict:           note.Verdict,
		Notes:             redactText(note.Notes),
		Privacy:           note.Privacy,
		SHA256:            note.SHA256,
		Redacted:          true,
		Redaction:         "all observer prose is redacted; pass --show-text to print the stored observer note",
	}
}
