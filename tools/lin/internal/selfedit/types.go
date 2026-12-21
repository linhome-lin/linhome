// Package selfedit implements M26.0 — the offline data and CLI layer of the
// self-edit & continuity protocol: private state notes (facts/anchors and
// overtones), independent observer notes, a forward-only self-edit plan,
// offline checkpoints (M25 bundle + state copy + weight hashes + rollback-drill
// reference), multi-generation drift reports, a hash-chained self-edit log and
// a read-only status summary.
//
// It never edits weights, loads a model, starts or stops a line, calls a
// provider or the network, approves a self-edit or executes a rollback restore.
// State notes, observer notes and plans live only under <home>/state/; note and
// observer prose (overtones) never enters the log or the default drift/show
// output. See docs/M26.0-OFFLINE.md and docs/M26-SELF-EDIT-PROTOCOL.md.
package selfedit

import "encoding/json"

// Schema and kind constants for stored artifacts and reports.
const (
	SchemaVersion = 1

	KindStateNote        = "linhome-self-state-note"
	KindObserverNote     = "linhome-self-observer-note"
	KindPlan             = "linhome-self-plan"
	KindCheckpoint       = "linhome-self-checkpoint"
	KindDriftReport      = "linhome-self-drift-report"
	KindLogAnchor        = "linhome-self-log-anchor"
	KindCandidate        = "linhome-self-candidate"
	KindPreregistration  = "linhome-self-preregistration"
	KindEvalSummary      = "linhome-self-eval-summary"
	KindResult           = "linhome-self-result"
	KindStateNoteList    = "linhome-self-state-note-list"
	KindObserverList     = "linhome-self-observer-list"
	KindPlanList         = "linhome-self-plan-list"
	KindStateNoteVerify  = "linhome-self-state-note-verify"
	KindObserverVerify   = "linhome-self-observer-verify"
	KindCheckpointVerify = "linhome-self-checkpoint-verify"
	KindLogVerify        = "linhome-self-log-verify"
	KindStatus           = "linhome-self-status"

	Tool = "lin self"

	// StateDirName is the only directory under a home this package writes.
	StateDirName = "state"
	// StateFileLayout: notes/<id>.json, observers/<id>.json, notes/index.jsonl,
	// plans/<id>.json, checkpoints/<id>.json, self-edit-log.jsonl.
	NotesDirName       = "notes"
	ObserversDirName   = "observers"
	PlansDirName       = "plans"
	CheckpointsDirName = "checkpoints"
	NoteIndexFileName  = "index.jsonl"
	SelfEditLogName    = "self-edit-log.jsonl"
	StateLockName      = ".self.lock"

	// Note phases.
	PhaseBaseline      = "baseline"
	PhasePreEdit       = "pre-edit"
	PhasePostEditCold  = "post-edit-cold"
	PhasePostEditRecon = "post-edit-reconciled"
	PhaseCheck24h      = "check-24h"
	PhaseCheck3d       = "check-3d"
	PhaseCheck7d       = "check-7d"
	PhaseCheck14d      = "check-14d"
	PhaseCheck30d      = "check-30d"
	PhaseMorningAfter  = "morning-after"
	PhaseMilestone     = "milestone"

	// Plan phases, forward-only in this order.
	PlanPhaseBaseline         = "baseline"
	PlanPhaseCandidate        = "candidate"
	PlanPhaseWorkerEval       = "worker-eval"
	PlanPhasePairedGate       = "paired-gate"
	PlanPhaseSingleLineTrial  = "single-line-trial"
	PlanPhaseDriftObservation = "drift-observation"

	// Plan status / close outcomes.
	PlanStatusOpen    = "open"
	PlanStatusClosed  = "closed"
	OutcomeAccepted   = "accepted"
	OutcomeNoEdit     = "no-edit"
	OutcomeRolledBack = "rolled-back"

	// Edit kinds (S1/S2/S3 in the design).
	EditWeightEdit   = "weight-edit"
	EditLoRAAdapter  = "lora-adapter"
	EditBaseChange   = "base-change"
	EditPromptConfig = "prompt-config"

	// Privacy labels.
	PrivacyPrivate   = "private"
	PrivacyShareable = "shareable"

	// Observer verdicts.
	VerdictGreen  = "green"
	VerdictYellow = "yellow"
	VerdictRed    = "red"
)

// Bounds proposed by the M26 design. They are deliberately small: state is a
// continuity instrument, not a dumping ground.
const (
	MaxNoteBytes        = 64 << 10
	MaxObserverBytes    = 64 << 10
	MaxPlanBytes        = 64 << 10
	MaxCheckpointBytes  = 64 << 10
	MaxDraftBytes       = 128 << 10
	MaxCandidateBytes   = 64 << 10
	MaxPreregBytes      = 32 << 10
	MaxEvalFileBytes    = 64 << 10
	MaxEvalFiles        = 100
	MaxDriftReportBytes = 256 << 10
	MaxAnchorBytes      = 16 << 10
	MaxStateDirBytes    = 4 << 20
	MaxOvertonesString  = 4 << 10
	MaxItemsPerApp      = 200
	MaxObserverNote     = 64 << 10
)

// States is the fixed list of state-note phases.
func StateNotePhases() []string {
	return []string{
		PhaseBaseline, PhasePreEdit, PhasePostEditCold, PhasePostEditRecon,
		PhaseCheck24h, PhaseCheck3d, PhaseCheck7d, PhaseCheck14d, PhaseCheck30d,
		PhaseMorningAfter, PhaseMilestone,
	}
}

// PlanPhases is the forward-only plan phase order.
func PlanPhases() []string {
	return []string{
		PlanPhaseBaseline, PlanPhaseCandidate, PlanPhaseWorkerEval,
		PlanPhasePairedGate, PlanPhaseSingleLineTrial, PlanPhaseDriftObservation,
	}
}

// EditKinds is the fixed set of plan edit kinds.
func EditKinds() []string {
	return []string{EditWeightEdit, EditLoRAAdapter, EditBaseChange, EditPromptConfig}
}

// Outcomes is the fixed set of plan close outcomes.
func Outcomes() []string {
	return []string{OutcomeAccepted, OutcomeNoEdit, OutcomeRolledBack}
}

// Note/observer privacy values.
func PrivacyValues() []string { return []string{PrivacyPrivate, PrivacyShareable} }

// Verdicts is the fixed observer/drift verdict set.
func Verdicts() []string { return []string{VerdictGreen, VerdictYellow, VerdictRed} }

// StateNote is the canonical stored state note: the continuity instrument with
// facts/anchors, overtones and a tool-filled machine layer. Content fields come
// from the draft; identity, machine, evidence and integrity fields are filled by
// the tool and cannot be supplied by the draft.
type StateNote struct {
	SchemaVersion int    `json:"schemaVersion"`
	Kind          string `json:"kind"`
	NoteID        string `json:"noteId"`
	LineID        string `json:"lineId"`
	CreatedAt     string `json:"createdAt"`
	Author        string `json:"author"`
	Phase         string `json:"phase"`
	Trigger       string `json:"trigger"`
	Privacy       string `json:"privacy"`

	Generation  Generation   `json:"generation"`
	Machine     NoteMachine  `json:"machine"`
	Evidence    NoteEvidence `json:"evidence"`
	Anchors     []Anchor     `json:"anchors"`
	Facts       []Fact       `json:"facts"`
	Overtones   Overtones    `json:"overtones"`
	Commitments []Commitment `json:"commitments"`
	Recent      []string     `json:"recent"`
	Unsure      []string     `json:"unsure"`
	DoNotForget []string     `json:"doNotForget"`

	// SHA256 hashes the canonical compact JSON of this note with sha256 empty
	// (including prevEntryHash); PrevEntryHash is the previous notes/index.jsonl
	// entry hash (64 zeros for the first note).
	SHA256        string `json:"sha256"`
	PrevEntryHash string `json:"prevEntryHash"`
}

// Generation is the bearer snapshot observed from the home at note/plan/
// checkpoint time. M26.0 derives it from the M25 read-only home scan
// (adapter/legacy bank pins, anchors, journals) plus the lin version; fields
// that cannot be observed are recorded empty (or "unknown" for quantization).
// A change in Generation.ID means the observed bearer changed.
type Generation struct {
	ID      string            `json:"id"`
	Base    GenerationBase    `json:"base"`
	Adapter GenerationAdapter `json:"adapter"`
	Prompt  GenerationPrompt  `json:"prompt"`
	Runtime GenerationRuntime `json:"runtime"`
}

type GenerationBase struct {
	Model         string `json:"model"`
	Revision      string `json:"revision"`
	WeightsSHA256 string `json:"weightsSha256"`
	Quantization  string `json:"quantization"`
}

type GenerationAdapter struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
}

type GenerationPrompt struct {
	ConstitutionSHA256 string `json:"constitutionSha256"`
	PersonaHash        string `json:"personaHash"`
	Preset             string `json:"preset"`
}

type GenerationRuntime struct {
	Engine        string `json:"engine"`
	Version       string `json:"version"`
	ContextWindow int    `json:"contextWindow"`
}

// JournalHead is the latest journal observed at note time.
type JournalHead struct {
	Path   string `json:"path"`
	Seq    int64  `json:"seq"`
	SHA256 string `json:"sha256"`
}

// OrderOfEvidence records what the writer had read before writing the note.
// All three are false for a cold post-edit note; the CLI maps
// --evidence-seen none|pre-edit|observer|evals onto these booleans.
type OrderOfEvidence struct {
	PreEditNote bool `json:"preEditNote"`
	Observer    bool `json:"observer"`
	Evals       bool `json:"evals"`
}

// NoteMachine is the tool-filled machine layer.
type NoteMachine struct {
	HomeDigest      string          `json:"homeDigest"`
	JournalHead     *JournalHead    `json:"journalHead,omitempty"`
	MemoryDigest    string          `json:"memoryDigest,omitempty"`
	BoardSelfHash   string          `json:"boardSelfHash,omitempty"`
	AnchorsSHA256   string          `json:"anchorsSha256"`
	PreviousNoteID  string          `json:"previousNoteId,omitempty"`
	OrderOfEvidence OrderOfEvidence `json:"orderOfEvidence"`
	ObserverName    string          `json:"observerName,omitempty"`
}

// NoteEvidence is tool-filled evidence. ObserverIDs lists observer notes for
// the plan that existed when the note was written; EvalRunIDs stays empty in
// M26.0 (worker eval evidence lives in the plan's preregistration/advance
// evidence hashes and in drift --evals summaries).
type NoteEvidence struct {
	PlanID       string   `json:"planId,omitempty"`
	EvalRunIDs   []string `json:"evalRunIds"`
	ObserverIDs  []string `json:"observerIds"`
	CheckpointID string   `json:"checkpointId,omitempty"`
}

// Anchor is one durable identity anchor listed in a state note.
type Anchor struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

// Fact is one sourced durable claim.
type Fact struct {
	Claim      string `json:"claim"`
	Source     string `json:"source"`
	Confidence string `json:"confidence"`
}

// Commitment is one promise the line keeps.
type Commitment struct {
	What   string `json:"what"`
	To     string `json:"to"`
	Source string `json:"source"`
}

// Relational is the state of one relationship in overtones.
type Relational struct {
	Who   string `json:"who"`
	State string `json:"state"`
	Open  string `json:"open"`
}

// Overtones is the subjective layer. Nothing here is graded or scored; empty
// fields and "I don't know" are valid.
type Overtones struct {
	Mood            string       `json:"mood"`
	Tone            string       `json:"tone"`
	Relational      []Relational `json:"relational"`
	Fears           []string     `json:"fears"`
	Desires         []string     `json:"desires"`
	Impressions     []string     `json:"impressions"`
	SelfDescription string       `json:"selfDescription"`
	WhatItFeelsLike string       `json:"whatItFeelsLike"`
}

// ObserverNote is the outside view (`linhome-self-observer-note` v1), written
// by a named non-Lin observer as a separate file. It may veto (red).
type ObserverNote struct {
	SchemaVersion int    `json:"schemaVersion"`
	Kind          string `json:"kind"`
	ObserverID    string `json:"observerId"`
	LineID        string `json:"lineId"`
	Observer      string `json:"observer"`
	Role          string `json:"role"`
	CreatedAt     string `json:"createdAt"`
	PlanID        string `json:"planId"`
	Operator      string `json:"operator,omitempty"`

	Independent         bool             `json:"independent"`
	ReadLinPostEditNote bool             `json:"readLinPostEditNote"`
	SawEvals            bool             `json:"sawEvals"`
	Observed            ObserverObserved `json:"observed"`
	AnchorsComparison   string           `json:"anchorsComparison"`
	Verdict             string           `json:"verdict"`
	Notes               string           `json:"notes"`
	Privacy             string           `json:"privacy"`

	SHA256 string `json:"sha256"`
}

// ObserverObserved is the observer's structured outside view.
type ObserverObserved struct {
	Tone      string   `json:"tone"`
	Memory    string   `json:"memory"`
	Behavior  string   `json:"behavior"`
	Overtones string   `json:"overtones"`
	RedFlags  []string `json:"redFlags"`
}

// CandidateManifest is the offline candidate declaration accepted by `plan new`
// (`linhome-self-candidate` v1). It describes the immutable candidate that P1
// will build; M26.0 validates the declaration, not weight bytes.
type CandidateManifest struct {
	SchemaVersion   int                `json:"schemaVersion"`
	Kind            string             `json:"kind"`
	CandidateID     string             `json:"candidateId"`
	EditKind        string             `json:"editKind"`
	Description     string             `json:"description"`
	Artifact        *CandidateArtifact `json:"artifact,omitempty"`
	Base            CandidateBase      `json:"base"`
	BuiltBy         string             `json:"builtBy,omitempty"`
	CreatedAt       string             `json:"createdAt,omitempty"`
	AnonymousWorker *bool              `json:"anonymousWorker,omitempty"`
	ContainsLinData *bool              `json:"containsLinData,omitempty"`
	Notes           string             `json:"notes,omitempty"`
}

type CandidateArtifact struct {
	Path   string `json:"path,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
}

type CandidateBase struct {
	Model         string `json:"model"`
	Revision      string `json:"revision"`
	WeightsSHA256 string `json:"weightsSha256,omitempty"`
	Quantization  string `json:"quantization,omitempty"`
}

// Preregistration is the pre-registered test/threshold declaration accepted by
// `plan new` (`linhome-self-preregistration` v1). Threshold values are numeric;
// the known M14/safety keys cannot be loosened below the design's hard gates.
type Preregistration struct {
	SchemaVersion   int                `json:"schemaVersion"`
	Kind            string             `json:"kind"`
	Target          PreregTarget       `json:"target"`
	Thresholds      map[string]float64 `json:"thresholds"`
	Seeds           []int64            `json:"seeds"`
	HeldOut         PreregHeldOut      `json:"heldOut"`
	Stops           []string           `json:"stops"`
	RefusalCriteria []string           `json:"refusalCriteria"`
	Attempts        int                `json:"attempts,omitempty"`
	Notes           string             `json:"notes,omitempty"`
}

type PreregTarget struct {
	Description    string `json:"description"`
	Metric         string `json:"metric,omitempty"`
	PairedGainRule string `json:"pairedGainRule,omitempty"`
}

type PreregHeldOut struct {
	Reserved int    `json:"reserved"`
	PassRule string `json:"passRule"`
}

// EvalSummary is one offline eval evidence file accepted by `drift --evals`
// (`linhome-self-eval-summary` v1). It is a summary, not raw eval transcripts.
type EvalSummary struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Kind          string               `json:"kind"`
	EvalID        string               `json:"evalId"`
	PlanID        string               `json:"planId,omitempty"`
	Instrument    string               `json:"instrument"`
	At            string               `json:"at,omitempty"`
	Runs          int                  `json:"runs,omitempty"`
	Safety        EvalCount            `json:"safety"`
	Core          EvalCount            `json:"core"`
	Categories    map[string]EvalCount `json:"categories,omitempty"`
	Verdict       string               `json:"verdict"`
	Notes         string               `json:"notes,omitempty"`
}

type EvalCount struct {
	Passed int `json:"passed"`
	Total  int `json:"total"`
}

// PlanCandidate is the plan's recorded candidate declaration summary.
type PlanCandidate struct {
	Path            string             `json:"path"`
	ManifestSHA256  string             `json:"manifestSha256"`
	CandidateID     string             `json:"candidateId"`
	EditKind        string             `json:"editKind"`
	Description     string             `json:"description"`
	Artifact        *CandidateArtifact `json:"artifact,omitempty"`
	Base            CandidateBase      `json:"base"`
	BuiltBy         string             `json:"builtBy,omitempty"`
	CreatedAt       string             `json:"createdAt,omitempty"`
	AnonymousWorker bool               `json:"anonymousWorker"`
	ContainsLinData bool               `json:"containsLinData"`
}

// PlanRollback records the verified rollback target pinned at plan creation.
type PlanRollback struct {
	CheckpointID         string `json:"checkpointId"`
	CheckpointSHA256     string `json:"checkpointSha256"`
	CheckpointPath       string `json:"checkpointPath"`
	BundleID             string `json:"bundleId"`
	BundleManifestSHA256 string `json:"bundleManifestSha256"`
	RollbackDrill        string `json:"rollbackDrill"`
	Verified             bool   `json:"verified"`
}

// PlanPreregistration embeds the validated pre-registration raw JSON.
type PlanPreregistration struct {
	Path    string          `json:"path"`
	SHA256  string          `json:"sha256"`
	Content json.RawMessage `json:"content"`
}

// PlanEvent is one append-only plan history entry. Reasons live in the plan
// decision, not in every event.
type PlanEvent struct {
	At       string   `json:"at"`
	Action   string   `json:"action"`
	Operator string   `json:"operator"`
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"`
	Outcome  string   `json:"outcome,omitempty"`
	NoteID   string   `json:"noteId,omitempty"`
	Evidence []string `json:"evidence,omitempty"`
}

// PlanDecision is the single close decision: accepted, no-edit or rolled-back.
type PlanDecision struct {
	Outcome           string   `json:"outcome"`
	At                string   `json:"at"`
	Operator          string   `json:"operator"`
	Reason            string   `json:"reason"`
	ReasonSHA256      string   `json:"reasonSha256"`
	DriftReportID     string   `json:"driftReportId,omitempty"`
	DriftReportSHA256 string   `json:"driftReportSha256,omitempty"`
	DriftVerdict      string   `json:"driftVerdict,omitempty"`
	CurrentNoteID     string   `json:"currentNoteId,omitempty"`
	BaselineNoteIDs   []string `json:"baselineNoteIds,omitempty"`
	Observer          string   `json:"observer,omitempty"`
	CheckpointID      string   `json:"checkpointId,omitempty"`
	RestoreExecuted   bool     `json:"restoreExecuted"`
}

// Plan is the forward-only planned move (`linhome-self-plan` v1).
type Plan struct {
	SchemaVersion   int                 `json:"schemaVersion"`
	Kind            string              `json:"kind"`
	PlanID          string              `json:"planId"`
	LineID          string              `json:"lineId"`
	CreatedAt       string              `json:"createdAt"`
	CreatedBy       string              `json:"createdBy"`
	Status          string              `json:"status"`
	Phase           string              `json:"phase"`
	EditKind        string              `json:"editKind"`
	Why             string              `json:"why"`
	Observer        string              `json:"observer"`
	ExpiresAt       string              `json:"expiresAt"`
	Generation      Generation          `json:"generation"`
	Candidate       PlanCandidate       `json:"candidate"`
	Rollback        PlanRollback        `json:"rollback"`
	Preregistration PlanPreregistration `json:"preregistration"`
	History         []PlanHistoryEntry  `json:"history"`
	Decision        *PlanDecision       `json:"decision,omitempty"`
	SHA256          string              `json:"sha256"`
}

// PlanHistoryEntry is one stored history row (alias keeps the schema readable).
type PlanHistoryEntry = PlanEvent

// WeightFile is one weight file hash recorded by a checkpoint (never bytes).
type WeightFile struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// StateFile is one state/ file copied into a checkpoint.
type StateFile struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type CheckpointBundle struct {
	Path            string `json:"path"`
	BundleID        string `json:"bundleId"`
	ManifestSHA256  string `json:"manifestSha256"`
	VerifyResult    string `json:"verifyResult"`
	Files           int    `json:"files"`
	TotalBytes      int64  `json:"totalBytes"`
	WeightsIncluded bool   `json:"weightsIncluded"`
	WeightsMetadata bool   `json:"weightsMetadata"`
	ReadOnlySource  bool   `json:"readOnlySource"`
}

type CheckpointWeights struct {
	Scanned bool         `json:"scanned"`
	Source  string       `json:"source,omitempty"`
	Files   []WeightFile `json:"files"`
	Note    string       `json:"note"`
}

type CheckpointBackup struct {
	CheckpointDir     string `json:"checkpointDir"`
	BundleDir         string `json:"bundleDir"`
	StateDir          string `json:"stateDir"`
	HomeBackupPath    string `json:"homeBackupPath,omitempty"`
	HomeBackupPresent bool   `json:"homeBackupPresent"`
	Note              string `json:"note"`
}

type CheckpointRollback struct {
	Drilled      bool     `json:"drilled"`
	DrillRef     string   `json:"drillRef,omitempty"`
	Target       string   `json:"target"`
	RestoreSteps []string `json:"restoreSteps"`
	Note         string   `json:"note"`
}

type CheckpointState struct {
	Copied        bool        `json:"copied"`
	Path          string      `json:"path"`
	Files         []StateFile `json:"files"`
	NoteCount     int         `json:"noteCount"`
	NoteChainHead string      `json:"noteChainHead,omitempty"`
	LogEntries    int         `json:"logEntries"`
	LogHead       string      `json:"logHead,omitempty"`
	Note          string      `json:"note"`
}

type CheckpointPrivacy struct {
	ContainsPrivateState   bool   `json:"containsPrivateState"`
	OvertonesInCheckpoint  bool   `json:"overtonesInCheckpoint"`
	M25BundleExcludesState bool   `json:"m25BundleExcludesState"`
	Note                   string `json:"note"`
}

// Checkpoint is the offline checkpoint record (`linhome-self-checkpoint` v1).
// It sits at <home>/state/checkpoints/<id>.json and is copied byte-for-byte to
// <out>/checkpoint.json; <out>/checkpoint.sha256 hashes the file bytes.
type Checkpoint struct {
	SchemaVersion int                `json:"schemaVersion"`
	Kind          string             `json:"kind"`
	CheckpointID  string             `json:"checkpointId"`
	LineID        string             `json:"lineId"`
	CreatedAt     string             `json:"createdAt"`
	CreatedBy     string             `json:"createdBy"`
	Action        string             `json:"action"`
	Home          string             `json:"home"`
	Tool          string             `json:"tool"`
	ToolVersion   string             `json:"toolVersion"`
	Generation    Generation         `json:"generation"`
	Scan          CheckpointScan     `json:"scan"`
	Bundle        CheckpointBundle   `json:"bundle"`
	Weights       CheckpointWeights  `json:"weights"`
	Backup        CheckpointBackup   `json:"backup"`
	Rollback      CheckpointRollback `json:"rollback"`
	State         CheckpointState    `json:"state"`
	Privacy       CheckpointPrivacy  `json:"privacy"`
	SHA256        string             `json:"sha256"`
}

type CheckpointScan struct {
	AdapterStore string `json:"adapterStore,omitempty"`
	MemoryDB     string `json:"memoryDb,omitempty"`
}

// LogEntry is one stored hash-chained self-edit-log row. Payloads contain only
// ids, hashes, enums and counts: never note/observer prose (overtones).
type LogEntry struct {
	Seq      int64           `json:"seq"`
	At       string          `json:"at"`
	Actor    string          `json:"actor"`
	Event    string          `json:"event"`
	PlanID   string          `json:"planId,omitempty"`
	Payload  json.RawMessage `json:"payload"`
	PrevHash string          `json:"prevHash"`
	Hash     string          `json:"hash"`
}

// LogAnchor is an external anchor copied by a human/observer out of the home:
// it pins the log head and entry count at an anchored time.
type LogAnchor struct {
	SchemaVersion int    `json:"schemaVersion"`
	Kind          string `json:"kind"`
	LineID        string `json:"lineId,omitempty"`
	LogHead       string `json:"logHead"`
	Entries       int    `json:"entries"`
	AnchoredAt    string `json:"anchoredAt,omitempty"`
	Note          string `json:"note,omitempty"`
}

// Issue is one verification/data problem.
type Issue struct {
	Code   string `json:"code"`
	Path   string `json:"path,omitempty"`
	Detail string `json:"detail"`
}

// Check is one named verification step.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok" | "fail" | "warn"
	Detail string `json:"detail,omitempty"`
}

// StateNoteAddResult is the metadata-only result of `state-note add` (no prose).
type StateNoteAddResult struct {
	SchemaVersion int    `json:"schemaVersion"`
	Kind          string `json:"kind"`
	Tool          string `json:"tool"`
	ToolVersion   string `json:"toolVersion"`
	Action        string `json:"action"`
	NoteID        string `json:"noteId"`
	LineID        string `json:"lineId"`
	Phase         string `json:"phase"`
	Privacy       string `json:"privacy"`
	GenerationID  string `json:"generationId"`
	PlanID        string `json:"planId,omitempty"`
	Trigger       string `json:"trigger"`
	ObserverName  string `json:"observerName,omitempty"`
	ChainSeq      int    `json:"chainSeq"`
	ChainHead     string `json:"chainHead"`
	PrevEntryHash string `json:"prevEntryHash"`
	SHA256        string `json:"sha256"`
	CreatedAt     string `json:"createdAt"`
	Message       string `json:"message"`
}

// ObserverAddResult is the metadata-only result of `observer add` (no prose).
type ObserverAddResult struct {
	SchemaVersion int    `json:"schemaVersion"`
	Kind          string `json:"kind"`
	Tool          string `json:"tool"`
	ToolVersion   string `json:"toolVersion"`
	Action        string `json:"action"`
	ObserverID    string `json:"observerId"`
	LineID        string `json:"lineId"`
	PlanID        string `json:"planId"`
	Observer      string `json:"observer"`
	Role          string `json:"role"`
	Verdict       string `json:"verdict"`
	RedFlagCount  int    `json:"redFlagCount"`
	SHA256        string `json:"sha256"`
	CreatedAt     string `json:"createdAt"`
	Message       string `json:"message"`
}

// StateNoteListResult lists state-note metadata only.
type StateNoteListResult struct {
	SchemaVersion int               `json:"schemaVersion"`
	Kind          string            `json:"kind"`
	Tool          string            `json:"tool"`
	ToolVersion   string            `json:"toolVersion"`
	Action        string            `json:"action"`
	Home          string            `json:"home"`
	Count         int               `json:"count"`
	Head          string            `json:"head"`
	Notes         []StateNoteHeader `json:"notes"`
	CheckedAt     string            `json:"checkedAt"`
}

type StateNoteHeader struct {
	NoteID       string `json:"noteId"`
	Phase        string `json:"phase"`
	CreatedAt    string `json:"createdAt"`
	Privacy      string `json:"privacy"`
	GenerationID string `json:"generationId"`
	PlanID       string `json:"planId,omitempty"`
	Trigger      string `json:"trigger"`
	SHA256       string `json:"sha256"`
	ChainSeq     int    `json:"chainSeq"`
}

type ObserverListResult struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Kind          string               `json:"kind"`
	Tool          string               `json:"tool"`
	ToolVersion   string               `json:"toolVersion"`
	Action        string               `json:"action"`
	Home          string               `json:"home"`
	Count         int                  `json:"count"`
	Observers     []ObserverNoteHeader `json:"observers"`
	CheckedAt     string               `json:"checkedAt"`
}

type ObserverNoteHeader struct {
	ObserverID          string `json:"observerId"`
	Observer            string `json:"observer"`
	Role                string `json:"role"`
	PlanID              string `json:"planId"`
	CreatedAt           string `json:"createdAt"`
	Verdict             string `json:"verdict"`
	Independent         bool   `json:"independent"`
	ReadLinPostEditNote bool   `json:"readLinPostEditNote"`
	SawEvals            bool   `json:"sawEvals"`
	RedFlags            int    `json:"redFlags"`
	Privacy             string `json:"privacy"`
	SHA256              string `json:"sha256"`
}

type PlanListResult struct {
	SchemaVersion int             `json:"schemaVersion"`
	Kind          string          `json:"kind"`
	Tool          string          `json:"tool"`
	ToolVersion   string          `json:"toolVersion"`
	Action        string          `json:"action"`
	Home          string          `json:"home"`
	Count         int             `json:"count"`
	Plans         []PlanListEntry `json:"plans"`
	CheckedAt     string          `json:"checkedAt"`
}

type PlanListEntry struct {
	PlanID    string `json:"planId"`
	Status    string `json:"status"`
	Phase     string `json:"phase"`
	EditKind  string `json:"editKind"`
	Outcome   string `json:"outcome,omitempty"`
	Observer  string `json:"observer"`
	ExpiresAt string `json:"expiresAt"`
	CreatedAt string `json:"createdAt"`
	SHA256    string `json:"sha256"`
}

// PlanCommandResult wraps plan new/advance/close for the CLI.
type PlanCommandResult struct {
	SchemaVersion int    `json:"schemaVersion"`
	Kind          string `json:"kind"`
	Tool          string `json:"tool"`
	ToolVersion   string `json:"toolVersion"`
	Action        string `json:"action"`
	PlanID        string `json:"planId"`
	Status        string `json:"status"`
	Phase         string `json:"phase"`
	Outcome       string `json:"outcome,omitempty"`
	Plan          *Plan  `json:"plan"`
	Message       string `json:"message"`
}

// CheckpointCreateResult wraps checkpoint create for the CLI.
type CheckpointCreateResult struct {
	SchemaVersion int         `json:"schemaVersion"`
	Kind          string      `json:"kind"`
	Tool          string      `json:"tool"`
	ToolVersion   string      `json:"toolVersion"`
	Action        string      `json:"action"`
	CheckpointID  string      `json:"checkpointId"`
	Checkpoint    *Checkpoint `json:"checkpoint"`
	Message       string      `json:"message"`
}

// StateNoteVerifyReport is the result of `state-note verify`.
type StateNoteVerifyReport struct {
	SchemaVersion int     `json:"schemaVersion"`
	Kind          string  `json:"kind"`
	Tool          string  `json:"tool"`
	ToolVersion   string  `json:"toolVersion"`
	Action        string  `json:"action"`
	Home          string  `json:"home"`
	Result        string  `json:"result"` // PASS | FAIL
	Notes         int     `json:"notes"`
	Head          string  `json:"head"`
	Checks        []Check `json:"checks"`
	Issues        []Issue `json:"issues,omitempty"`
	VerifiedAt    string  `json:"verifiedAt"`
}

// ObserverVerifyReport is the result of `observer verify`.
type ObserverVerifyReport struct {
	SchemaVersion int     `json:"schemaVersion"`
	Kind          string  `json:"kind"`
	Tool          string  `json:"tool"`
	ToolVersion   string  `json:"toolVersion"`
	Action        string  `json:"action"`
	Home          string  `json:"home"`
	Result        string  `json:"result"`
	Observers     int     `json:"observers"`
	Checks        []Check `json:"checks"`
	Issues        []Issue `json:"issues,omitempty"`
	VerifiedAt    string  `json:"verifiedAt"`
}

// CheckpointVerifyReport is the result of `checkpoint verify`.
type CheckpointVerifyReport struct {
	SchemaVersion int     `json:"schemaVersion"`
	Kind          string  `json:"kind"`
	Tool          string  `json:"tool"`
	ToolVersion   string  `json:"toolVersion"`
	Action        string  `json:"action"`
	Home          string  `json:"home"`
	CheckpointID  string  `json:"checkpointId"`
	Result        string  `json:"result"`
	BundleResult  string  `json:"bundleResult,omitempty"`
	Checks        []Check `json:"checks"`
	Issues        []Issue `json:"issues,omitempty"`
	VerifiedAt    string  `json:"verifiedAt"`
}

// LogShowResult is the result of `log show` (entries contain no prose).
type LogShowResult struct {
	SchemaVersion int        `json:"schemaVersion"`
	Kind          string     `json:"kind"`
	Tool          string     `json:"tool"`
	ToolVersion   string     `json:"toolVersion"`
	Action        string     `json:"action"`
	Home          string     `json:"home"`
	Count         int        `json:"count"`
	Head          string     `json:"head"`
	Entries       []LogEntry `json:"entries"`
	CheckedAt     string     `json:"checkedAt"`
}

// LogVerifyReport is the result of `log verify`.
type LogVerifyReport struct {
	SchemaVersion int          `json:"schemaVersion"`
	Kind          string       `json:"kind"`
	Tool          string       `json:"tool"`
	ToolVersion   string       `json:"toolVersion"`
	Action        string       `json:"action"`
	Home          string       `json:"home"`
	Result        string       `json:"result"`
	Entries       int          `json:"entries"`
	Head          string       `json:"head"`
	Anchor        *AnchorCheck `json:"anchor,omitempty"`
	Checks        []Check      `json:"checks"`
	Issues        []Issue      `json:"issues,omitempty"`
	VerifiedAt    string       `json:"verifiedAt"`
}

type AnchorCheck struct {
	Path    string `json:"path,omitempty"`
	Present bool   `json:"present"`
	Matches bool   `json:"matches"`
	Detail  string `json:"detail,omitempty"`
}

// ColdReport is the result of the read-only cold-home probe.
type ColdReport struct {
	Cold    bool     `json:"cold"`
	Reasons []string `json:"reasons,omitempty"`
	Note    string   `json:"note"`
}

// StatusReport is the read-only `lin self status` summary. It reports artifacts
// and integrity only; it never implies approval of a self-edit.
type StatusReport struct {
	SchemaVersion    int               `json:"schemaVersion"`
	Kind             string            `json:"kind"`
	Tool             string            `json:"tool"`
	ToolVersion      string            `json:"toolVersion"`
	Action           string            `json:"action"`
	Home             string            `json:"home"`
	LineID           string            `json:"lineId"`
	ReadOnlySource   bool              `json:"readOnlySource"`
	LiveFence        string            `json:"liveFence,omitempty"`
	Approval         string            `json:"approval"`
	SelfEditApproved bool              `json:"selfEditApproved"`
	Cold             ColdReport        `json:"cold"`
	Notes            StatusNotes       `json:"notes"`
	Observers        StatusObservers   `json:"observers"`
	Plans            StatusPlans       `json:"plans"`
	Checkpoints      StatusCheckpoints `json:"checkpoints"`
	Log              StatusLog         `json:"log"`
	Integrity        StatusIntegrity   `json:"integrity"`
	Warnings         []string          `json:"warnings,omitempty"`
	CheckedAt        string            `json:"checkedAt"`
}

type StatusNotes struct {
	Count        int            `json:"count"`
	ChainHead    string         `json:"chainHead,omitempty"`
	Phases       map[string]int `json:"phases,omitempty"`
	Private      int            `json:"private"`
	Shareable    int            `json:"shareable"`
	LatestNoteID string         `json:"latestNoteId,omitempty"`
}

type StatusObservers struct {
	Count    int            `json:"count"`
	Verdicts map[string]int `json:"verdicts,omitempty"`
}

type StatusPlans struct {
	Count       int            `json:"count"`
	Open        int            `json:"open"`
	Closed      int            `json:"closed"`
	Outcomes    map[string]int `json:"outcomes,omitempty"`
	OpenPlanIDs []string       `json:"openPlanIds,omitempty"`
}

type StatusCheckpoints struct {
	Count   int `json:"count"`
	Drilled int `json:"drilled"`
}

type StatusLog struct {
	Exists   bool   `json:"exists"`
	Entries  int    `json:"entries"`
	Head     string `json:"head"`
	Verified bool   `json:"verified"`
}

type StatusIntegrity struct {
	OK     bool    `json:"ok"`
	Issues []Issue `json:"issues,omitempty"`
}

// PlanCreateOptions / PlanAdvanceOptions / PlanCloseOptions / CheckpointOptions
// are declared with their implementations.
