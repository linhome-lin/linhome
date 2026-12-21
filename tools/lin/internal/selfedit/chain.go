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

// noteIndexEntry is one row of <home>/state/notes/index.jsonl: a hash chain over
// the immutable state-note files.
type noteIndexEntry struct {
	Seq           int    `json:"seq"`
	NoteID        string `json:"noteId"`
	Phase         string `json:"phase"`
	Privacy       string `json:"privacy"`
	NoteSHA256    string `json:"noteSha256"`
	PrevEntryHash string `json:"prevEntryHash"`
	EntryHash     string `json:"entryHash"`
}

func noteIndexHashInput(entry noteIndexEntry) map[string]any {
	return map[string]any{
		"seq":           entry.Seq,
		"noteId":        entry.NoteID,
		"phase":         entry.Phase,
		"privacy":       entry.Privacy,
		"noteSha256":    entry.NoteSHA256,
		"prevEntryHash": entry.PrevEntryHash,
	}
}

func computeNoteIndexEntryHash(entry noteIndexEntry) (string, error) {
	body, err := canonicalJSON(noteIndexHashInput(entry))
	if err != nil {
		return "", err
	}
	return hashString("linhome-self-note-index-entry-v1", string(body)), nil
}

// noteHashInput renders the canonical compact note with sha256 empty (the
// preimage of the note's own sha256).
func noteHashInput(note *StateNote) ([]byte, error) {
	clone := *note
	clone.SHA256 = ""
	return canonicalJSON(clone)
}

func computeNoteSHA256(note *StateNote) (string, error) {
	body, err := noteHashInput(note)
	if err != nil {
		return "", err
	}
	return hashString("linhome-self-state-note-v1", string(body)), nil
}

type noteChainState struct {
	Entries []noteIndexEntry
	Notes   map[string]*StateNote
	Head    string
	Count   int
}

// verifyNoteChain verifies notes/index.jsonl and every note file, and returns
// the loaded chain state. Missing state is an empty valid chain; a broken chain,
// missing/extra note, or tampered bytes are issues.
func verifyNoteChain(paths statePaths) (*noteChainState, []Check, []Issue) {
	state := &noteChainState{Notes: map[string]*StateNote{}, Head: GenesisHash}
	checks := make([]Check, 0, 2)
	issues := make([]Issue, 0)

	indexBytes, indexExists, err := fileBytes(paths.noteIndex)
	if err != nil {
		issues = append(issues, Issue{Code: "note-index", Path: "state/notes/index.jsonl", Detail: err.Error()})
		checks = append(checks, Check{Name: "notes-index", Status: "fail", Detail: "unreadable"})
		return state, checks, issues
	}
	entries := make([]noteIndexEntry, 0)
	if indexExists {
		for lineNumber, line := range linesOf(indexBytes) {
			var entry noteIndexEntry
			if err := decodeDataJSON([]byte(line), &entry, "note index entry"); err != nil {
				issues = append(issues, Issue{Code: "note-index", Path: "state/notes/index.jsonl", Detail: fmt.Sprintf("line %d: %v", lineNumber+1, err)})
				continue
			}
			entries = append(entries, entry)
		}
	}
	state.Entries = entries

	// Note files present on disk (for extra-file detection and lookup).
	noteFiles := map[string]bool{}
	noteDirExists := false
	if info, statErr := os.Lstat(paths.notes); statErr == nil {
		noteDirExists = true
		if info.Mode()&os.ModeSymlink != 0 {
			issues = append(issues, Issue{Code: "notes-dir", Path: "state/notes", Detail: "notes directory is a symlink/reparse point"})
		} else if entries, readErr := os.ReadDir(paths.notes); readErr != nil {
			issues = append(issues, Issue{Code: "notes-dir", Path: "state/notes", Detail: readErr.Error()})
		} else {
			for _, entry := range entries {
				if entry.IsDir() {
					issues = append(issues, Issue{Code: "note-extra", Path: "state/notes/" + entry.Name(), Detail: "unexpected directory in notes/"})
					continue
				}
				name := entry.Name()
				if name == NoteIndexFileName {
					continue
				}
				if !strings.HasSuffix(name, ".json") {
					issues = append(issues, Issue{Code: "note-extra", Path: "state/notes/" + name, Detail: "unexpected file in notes/"})
					continue
				}
				noteFiles[strings.TrimSuffix(name, ".json")] = true
			}
		}
	} else if !os.IsNotExist(statErr) {
		issues = append(issues, Issue{Code: "notes-dir", Path: "state/notes", Detail: statErr.Error()})
	}

	prevHash := GenesisHash
	seen := map[string]bool{}
	for index, entry := range entries {
		expectedSeq := index + 1
		pathLabel := "state/notes/index.jsonl"
		if entry.Seq != expectedSeq {
			issues = append(issues, Issue{Code: "note-chain", Path: pathLabel, Detail: fmt.Sprintf("entry %d has seq %d, want %d", index+1, entry.Seq, expectedSeq)})
		}
		if entry.PrevEntryHash != prevHash {
			issues = append(issues, Issue{Code: "note-chain", Path: pathLabel, Detail: fmt.Sprintf("note %s prevEntryHash does not link to the previous entry", entry.NoteID)})
		}
		if !validSafeID(entry.NoteID) {
			issues = append(issues, Issue{Code: "note-chain", Path: pathLabel, Detail: fmt.Sprintf("entry %d has an unsafe noteId %q", index+1, entry.NoteID)})
		}
		if seen[entry.NoteID] {
			issues = append(issues, Issue{Code: "note-chain", Path: pathLabel, Detail: fmt.Sprintf("duplicate noteId %s in the index", entry.NoteID)})
		}
		seen[entry.NoteID] = true
		expectedEntryHash, hashErr := computeNoteIndexEntryHash(entry)
		if hashErr != nil {
			issues = append(issues, Issue{Code: "note-chain", Path: pathLabel, Detail: hashErr.Error()})
		} else if entry.EntryHash != expectedEntryHash {
			issues = append(issues, Issue{Code: "note-chain", Path: pathLabel, Detail: fmt.Sprintf("entry %d (%s) entryHash does not match its content", index+1, entry.NoteID)})
		}
		if entry.Seq == expectedSeq && entry.EntryHash == expectedEntryHash {
			prevHash = entry.EntryHash
		} else {
			// Keep the chain moving so later entries are still checked against
			// the stored hash rather than cascading every row as a mismatch.
			prevHash = entry.EntryHash
		}

		notePath := paths.noteFile(entry.NoteID)
		noteLabel := "state/notes/" + entry.NoteID + ".json"
		if !validSafeID(entry.NoteID) {
			continue
		}
		noteBytes, exists, readErr := fileBytes(notePath)
		if readErr != nil {
			issues = append(issues, Issue{Code: "note-file", Path: noteLabel, Detail: readErr.Error()})
			continue
		}
		if !exists {
			issues = append(issues, Issue{Code: "note-missing", Path: noteLabel, Detail: "note listed in the index is missing from disk"})
			continue
		}
		if int64(len(noteBytes)) > MaxNoteBytes {
			issues = append(issues, Issue{Code: "note-bounds", Path: noteLabel, Detail: fmt.Sprintf("note is %d bytes, over the %d-byte limit", len(noteBytes), MaxNoteBytes)})
		}
		if sha256Hex(noteBytes) != entry.NoteSHA256 {
			issues = append(issues, Issue{Code: "note-hash", Path: noteLabel, Detail: "note file bytes do not match the index noteSha256"})
		}
		var note StateNote
		if decodeErr := decodeDataJSON(noteBytes, &note, "state note"); decodeErr != nil {
			issues = append(issues, Issue{Code: "note-parse", Path: noteLabel, Detail: decodeErr.Error()})
			continue
		}
		canonical, encodeErr := canonicalFileBytes(&note)
		if encodeErr != nil {
			issues = append(issues, Issue{Code: "note-parse", Path: noteLabel, Detail: encodeErr.Error()})
		} else if string(canonical) != string(noteBytes) {
			issues = append(issues, Issue{Code: "note-format", Path: noteLabel, Detail: "note file is not in canonical JSON form (formatting or bytes changed)"})
		}
		if note.SchemaVersion != SchemaVersion || note.Kind != KindStateNote {
			issues = append(issues, Issue{Code: "note-schema", Path: noteLabel, Detail: fmt.Sprintf("unsupported schemaVersion=%d kind=%q", note.SchemaVersion, note.Kind)})
		}
		if note.NoteID != entry.NoteID {
			issues = append(issues, Issue{Code: "note-schema", Path: noteLabel, Detail: fmt.Sprintf("noteId %q does not match the index entry %q", note.NoteID, entry.NoteID)})
		}
		if note.PrevEntryHash != entry.PrevEntryHash {
			issues = append(issues, Issue{Code: "note-chain", Path: noteLabel, Detail: "note prevEntryHash does not match the index entry"})
		}
		if note.Phase != entry.Phase || note.Privacy != entry.Privacy {
			issues = append(issues, Issue{Code: "note-schema", Path: noteLabel, Detail: "note phase/privacy does not match the index entry"})
		}
		if validateErr := validateStateNoteContent(&note); validateErr != nil {
			issues = append(issues, Issue{Code: "note-schema", Path: noteLabel, Detail: validateErr.Error()})
		}
		expectedNoteSHA, shaErr := computeNoteSHA256(&note)
		if shaErr != nil || note.SHA256 != expectedNoteSHA {
			issues = append(issues, Issue{Code: "note-hash", Path: noteLabel, Detail: "note sha256 does not match its canonical content"})
		}
		if findings := portable.ScanSecretText("state/notes/"+entry.NoteID+".json", noteBytes); len(findings) > 0 {
			rules := make([]string, 0, len(findings))
			for _, finding := range findings {
				rules = append(rules, finding.Rule)
			}
			sort.Strings(rules)
			issues = append(issues, Issue{Code: "secret", Path: noteLabel, Detail: "secret-like content detected (" + strings.Join(rules, ", ") + "); values are never printed"})
		}
		state.Notes[entry.NoteID] = &note
		delete(noteFiles, entry.NoteID)
	}

	for _, extra := range sortedMapKeys(noteFiles) {
		issues = append(issues, Issue{Code: "note-extra", Path: "state/notes/" + extra + ".json", Detail: "note file is not listed in the index"})
	}
	_ = noteDirExists
	state.Count = len(entries)
	if len(entries) > 0 {
		state.Head = entries[len(entries)-1].EntryHash
	}
	status := "ok"
	detail := fmt.Sprintf("%d note(s), head %s", state.Count, shortHash(state.Head))
	if len(issues) > 0 {
		status = "fail"
		detail = fmt.Sprintf("%d issue(s)", len(issues))
	}
	checks = append(checks, Check{Name: "notes-index", Status: status, Detail: detail})
	return state, checks, issues
}

// loadVerifiedNoteChain returns the chain or a classified data error if any
// note/chain invariant is broken.
func loadVerifiedNoteChain(paths statePaths) (*noteChainState, error) {
	state, _, issues := verifyNoteChain(paths)
	if len(issues) > 0 {
		return nil, journal.Dataf("selfedit: state-note chain is not valid: %s", summarizeIssues(issues))
	}
	return state, nil
}

func sortedMapKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func shortHash(value string) string {
	if len(value) <= 12 {
		return value
	}
	return value[:12]
}

func summarizeIssues(issues []Issue) string {
	parts := make([]string, 0, 3)
	for index, issue := range issues {
		if index >= 3 {
			parts = append(parts, fmt.Sprintf("... and %d more", len(issues)-3))
			break
		}
		if issue.Path != "" {
			parts = append(parts, issue.Code+" "+issue.Path+": "+issue.Detail)
		} else {
			parts = append(parts, issue.Code+": "+issue.Detail)
		}
	}
	return strings.Join(parts, "; ")
}

// --- self-edit log ----------------------------------------------------------

const (
	EventNoteAdded         = "note.added"
	EventObserverAdded     = "observer.added"
	EventPlanCreated       = "plan.created"
	EventPlanAdvanced      = "plan.advanced"
	EventPlanClosed        = "plan.closed"
	EventCheckpointCreated = "checkpoint.created"
)

var logEvents = map[string]bool{
	EventNoteAdded: true, EventObserverAdded: true, EventPlanCreated: true,
	EventPlanAdvanced: true, EventPlanClosed: true, EventCheckpointCreated: true,
}

// Payload structs: only ids, hashes, enums, short labels and counts. Note and
// observer prose (overtones) never appears in a log payload.
type noteAddedPayload struct {
	NoteID        string `json:"noteId"`
	NoteSHA256    string `json:"noteSha256"`
	Phase         string `json:"phase"`
	Privacy       string `json:"privacy"`
	LineID        string `json:"lineId"`
	GenerationID  string `json:"generationId"`
	PlanID        string `json:"planId,omitempty"`
	ChainSeq      int    `json:"chainSeq"`
	PrevEntryHash string `json:"prevEntryHash"`
}

type observerAddedPayload struct {
	ObserverID          string `json:"observerId"`
	ObserverSHA256      string `json:"observerSha256"`
	Observer            string `json:"observer"`
	Role                string `json:"role"`
	Verdict             string `json:"verdict"`
	PlanID              string `json:"planId"`
	Independent         bool   `json:"independent"`
	ReadLinPostEditNote bool   `json:"readLinPostEditNote"`
	SawEvals            bool   `json:"sawEvals"`
	RedFlagCount        int    `json:"redFlagCount"`
}

type planCreatedPayload struct {
	PlanID                  string `json:"planId"`
	PlanSHA256              string `json:"planSha256"`
	EditKind                string `json:"editKind"`
	CandidateID             string `json:"candidateId"`
	CandidateManifestSHA256 string `json:"candidateManifestSha256"`
	RollbackCheckpointID    string `json:"rollbackCheckpointId"`
	Observer                string `json:"observer"`
	ExpiresAt               string `json:"expiresAt"`
	GenerationID            string `json:"generationId"`
	Operator                string `json:"operator"`
}

type planAdvancedPayload struct {
	PlanID     string   `json:"planId"`
	PlanSHA256 string   `json:"planSha256"`
	From       string   `json:"from"`
	To         string   `json:"to"`
	Operator   string   `json:"operator"`
	NoteID     string   `json:"noteId,omitempty"`
	Evidence   []string `json:"evidence"`
}

type planClosedPayload struct {
	PlanID            string `json:"planId"`
	PlanSHA256        string `json:"planSha256"`
	Outcome           string `json:"outcome"`
	Operator          string `json:"operator"`
	ReasonSHA256      string `json:"reasonSha256"`
	DriftReportSHA256 string `json:"driftReportSha256,omitempty"`
	DriftVerdict      string `json:"driftVerdict,omitempty"`
	CurrentNoteID     string `json:"currentNoteId,omitempty"`
	CheckpointID      string `json:"checkpointId,omitempty"`
	Observer          string `json:"observer,omitempty"`
	BaselineCount     int    `json:"baselineCount,omitempty"`
	RestoreExecuted   bool   `json:"restoreExecuted"`
}

type checkpointCreatedPayload struct {
	CheckpointID         string `json:"checkpointId"`
	CheckpointSHA256     string `json:"checkpointSha256"`
	LineID               string `json:"lineId"`
	BundleID             string `json:"bundleId"`
	BundleManifestSHA256 string `json:"bundleManifestSha256"`
	GenerationID         string `json:"generationId"`
	Operator             string `json:"operator"`
	DrillRefSHA256       string `json:"drillRefSha256,omitempty"`
	Drilled              bool   `json:"drilled"`
	WeightsScanned       bool   `json:"weightsScanned"`
}

func logEntryHashInput(entry LogEntry) (map[string]any, error) {
	var payload any
	if len(entry.Payload) > 0 {
		if err := json.Unmarshal(entry.Payload, &payload); err != nil {
			return nil, err
		}
	}
	input := map[string]any{
		"seq":      entry.Seq,
		"at":       entry.At,
		"actor":    entry.Actor,
		"event":    entry.Event,
		"payload":  payload,
		"prevHash": entry.PrevHash,
	}
	if entry.PlanID != "" {
		input["planId"] = entry.PlanID
	}
	return input, nil
}

func computeLogEntryHash(entry LogEntry) (string, error) {
	input, err := logEntryHashInput(entry)
	if err != nil {
		return "", err
	}
	body, err := canonicalJSON(input)
	if err != nil {
		return "", err
	}
	return hashString("linhome-self-edit-log-entry-v1", string(body)), nil
}

// validateLogPayload decodes and checks one event payload with its event type.
func validateLogPayload(event, planID string, payload json.RawMessage) error {
	if len(payload) == 0 {
		return journal.Dataf("selfedit: log payload is empty")
	}
	switch event {
	case EventNoteAdded:
		var value noteAddedPayload
		if err := decodeDataJSON(payload, &value, "note.added payload"); err != nil {
			return err
		}
		if !validSafeID(value.NoteID) || !validSHA256(value.NoteSHA256) || !validSHA256(value.PrevEntryHash) || value.ChainSeq < 1 || value.LineID == "" || value.GenerationID == "" {
			return journal.Dataf("selfedit: note.added payload is incomplete or malformed")
		}
		if phaseIndex(value.Phase) < 0 || (value.Privacy != PrivacyPrivate && value.Privacy != PrivacyShareable) {
			return journal.Dataf("selfedit: note.added payload has an invalid phase/privacy")
		}
		if planID != "" && value.PlanID != "" && planID != value.PlanID {
			return journal.Dataf("selfedit: note.added planId mismatch")
		}
		if value.PlanID != "" && planID != value.PlanID {
			return journal.Dataf("selfedit: note.added planId does not match the log entry")
		}
	case EventObserverAdded:
		var value observerAddedPayload
		if err := decodeDataJSON(payload, &value, "observer.added payload"); err != nil {
			return err
		}
		if !validSafeID(value.ObserverID) || !validSHA256(value.ObserverSHA256) || value.Observer == "" || value.Role == "" || value.PlanID == "" {
			return journal.Dataf("selfedit: observer.added payload is incomplete or malformed")
		}
		if value.Verdict != VerdictGreen && value.Verdict != VerdictYellow && value.Verdict != VerdictRed {
			return journal.Dataf("selfedit: observer.added payload has an invalid verdict")
		}
		if planID != "" && planID != value.PlanID {
			return journal.Dataf("selfedit: observer.added planId mismatch")
		}
		if value.RedFlagCount < 0 {
			return journal.Dataf("selfedit: observer.added payload has a negative redFlagCount")
		}
	case EventPlanCreated:
		var value planCreatedPayload
		if err := decodeDataJSON(payload, &value, "plan.created payload"); err != nil {
			return err
		}
		if !validSafeID(value.PlanID) || !validSHA256(value.PlanSHA256) || !validSafeID(value.CandidateID) || !validSHA256(value.CandidateManifestSHA256) || !validSafeID(value.RollbackCheckpointID) || value.Observer == "" || value.ExpiresAt == "" || value.GenerationID == "" || value.Operator == "" {
			return journal.Dataf("selfedit: plan.created payload is incomplete or malformed")
		}
		if planID != value.PlanID {
			return journal.Dataf("selfedit: plan.created planId mismatch")
		}
		if !knownEditKind(value.EditKind) {
			return journal.Dataf("selfedit: plan.created payload has an invalid editKind")
		}
	case EventPlanAdvanced:
		var value planAdvancedPayload
		if err := decodeDataJSON(payload, &value, "plan.advanced payload"); err != nil {
			return err
		}
		if !validSafeID(value.PlanID) || !validSHA256(value.PlanSHA256) || value.Operator == "" || !knownPlanPhase(value.From) || !knownPlanPhase(value.To) || len(value.Evidence) == 0 {
			return journal.Dataf("selfedit: plan.advanced payload is incomplete or malformed")
		}
		if planID != value.PlanID {
			return journal.Dataf("selfedit: plan.advanced planId mismatch")
		}
		for _, evidence := range value.Evidence {
			if !validSHA256(evidence) {
				return journal.Dataf("selfedit: plan.advanced evidence must be SHA-256 hex")
			}
		}
		if value.NoteID != "" && !validSafeID(value.NoteID) {
			return journal.Dataf("selfedit: plan.advanced noteId is unsafe")
		}
	case EventPlanClosed:
		var value planClosedPayload
		if err := decodeDataJSON(payload, &value, "plan.closed payload"); err != nil {
			return err
		}
		if !validSafeID(value.PlanID) || !validSHA256(value.PlanSHA256) || value.Operator == "" || !validSHA256(value.ReasonSHA256) || !knownOutcome(value.Outcome) {
			return journal.Dataf("selfedit: plan.closed payload is incomplete or malformed")
		}
		if planID != value.PlanID {
			return journal.Dataf("selfedit: plan.closed planId mismatch")
		}
		if value.DriftReportSHA256 != "" && !validSHA256(value.DriftReportSHA256) {
			return journal.Dataf("selfedit: plan.closed drift report hash is invalid")
		}
		if value.CurrentNoteID != "" && !validSafeID(value.CurrentNoteID) {
			return journal.Dataf("selfedit: plan.closed currentNoteId is unsafe")
		}
		if value.CheckpointID != "" && !validSafeID(value.CheckpointID) {
			return journal.Dataf("selfedit: plan.closed checkpointId is unsafe")
		}
		if value.DriftVerdict != "" && value.DriftVerdict != VerdictGreen && value.DriftVerdict != VerdictYellow && value.DriftVerdict != VerdictRed {
			return journal.Dataf("selfedit: plan.closed drift verdict is invalid")
		}
	case EventCheckpointCreated:
		var value checkpointCreatedPayload
		if err := decodeDataJSON(payload, &value, "checkpoint.created payload"); err != nil {
			return err
		}
		if !validSafeID(value.CheckpointID) || !validSHA256(value.CheckpointSHA256) || value.LineID == "" || value.BundleID == "" || !validSHA256(value.BundleManifestSHA256) || value.GenerationID == "" || value.Operator == "" {
			return journal.Dataf("selfedit: checkpoint.created payload is incomplete or malformed")
		}
		if planID != "" {
			return journal.Dataf("selfedit: checkpoint.created must not carry a planId")
		}
		if value.DrillRefSHA256 != "" && !validSHA256(value.DrillRefSHA256) {
			return journal.Dataf("selfedit: checkpoint.created drill ref hash is invalid")
		}
	default:
		return journal.Dataf("selfedit: unknown log event %q", event)
	}
	return nil
}

type logState struct {
	Entries []LogEntry
	Raw     []string
	Head    string
	Exists  bool
}

// verifyLogChain verifies only the log's internal hash chain, seq contiguity,
// actor/event/payload shape and payload hashes (no cross-artifact checks).
func verifyLogChain(paths statePaths) (*logState, []Check, []Issue) {
	state := &logState{Head: GenesisHash, Entries: []LogEntry{}, Raw: []string{}}
	checks := make([]Check, 0, 1)
	issues := make([]Issue, 0)
	data, exists, err := fileBytes(paths.log)
	if err != nil {
		issues = append(issues, Issue{Code: "log-file", Path: "state/self-edit-log.jsonl", Detail: err.Error()})
		checks = append(checks, Check{Name: "log-chain", Status: "fail", Detail: "unreadable"})
		return state, checks, issues
	}
	state.Exists = exists
	if !exists {
		checks = append(checks, Check{Name: "log-chain", Status: "ok", Detail: "no log yet (empty chain)"})
		return state, checks, issues
	}
	lines := linesOf(data)
	state.Raw = lines
	prevHash := GenesisHash
	for index, line := range lines {
		expectedSeq := index + 1
		var entry LogEntry
		if err := decodeDataJSON([]byte(line), &entry, "self-edit log entry"); err != nil {
			issues = append(issues, Issue{Code: "log-parse", Path: "state/self-edit-log.jsonl", Detail: fmt.Sprintf("line %d: %v", expectedSeq, err)})
			continue
		}
		state.Entries = append(state.Entries, entry)
		label := fmt.Sprintf("state/self-edit-log.jsonl line %d", expectedSeq)
		if entry.Seq != int64(expectedSeq) {
			issues = append(issues, Issue{Code: "log-chain", Path: label, Detail: fmt.Sprintf("seq is %d, want %d", entry.Seq, expectedSeq)})
		}
		if entry.PrevHash != prevHash {
			issues = append(issues, Issue{Code: "log-chain", Path: label, Detail: "prevHash does not link to the previous entry"})
		}
		if !logEvents[entry.Event] {
			issues = append(issues, Issue{Code: "log-schema", Path: label, Detail: fmt.Sprintf("unknown event %q", entry.Event)})
		}
		if strings.TrimSpace(entry.Actor) == "" || len(entry.Actor) > 80 || strings.ContainsAny(entry.Actor, "\r\n") {
			issues = append(issues, Issue{Code: "log-schema", Path: label, Detail: "actor is empty or malformed"})
		}
		if entry.PlanID != "" && !validSafeID(entry.PlanID) {
			issues = append(issues, Issue{Code: "log-schema", Path: label, Detail: "planId is unsafe"})
		}
		expectedHash, hashErr := computeLogEntryHash(entry)
		if hashErr != nil {
			issues = append(issues, Issue{Code: "log-hash", Path: label, Detail: hashErr.Error()})
		} else if entry.Hash != expectedHash {
			issues = append(issues, Issue{Code: "log-chain", Path: label, Detail: "entry hash does not match its content"})
		}
		if validateErr := validateLogPayload(entry.Event, entry.PlanID, entry.Payload); validateErr != nil {
			issues = append(issues, Issue{Code: "log-payload", Path: label, Detail: validateErr.Error()})
		}
		prevHash = entry.Hash
	}
	state.Head = prevHash
	status := "ok"
	detail := fmt.Sprintf("%d entry(ies), head %s", len(state.Entries), shortHash(state.Head))
	if len(issues) > 0 {
		status = "fail"
		detail = fmt.Sprintf("%d issue(s)", len(issues))
	}
	checks = append(checks, Check{Name: "log-chain", Status: status, Detail: detail})
	return state, checks, issues
}

func loadVerifiedLogChain(paths statePaths) (*logState, error) {
	state, _, issues := verifyLogChain(paths)
	if len(issues) > 0 {
		return nil, journal.Dataf("selfedit: self-edit log chain is not valid: %s", summarizeIssues(issues))
	}
	return state, nil
}

// appendLog appends one hash-chained entry after verifying the existing chain.
func appendLog(paths statePaths, at time.Time, actor, event, planID string, payload any) (*LogEntry, error) {
	state, err := loadVerifiedLogChain(paths)
	if err != nil {
		return nil, err
	}
	payloadBytes, err := canonicalJSON(payload)
	if err != nil {
		return nil, fmt.Errorf("selfedit: encode %s payload: %w", event, err)
	}
	entry := LogEntry{
		Seq:      int64(len(state.Entries) + 1),
		At:       formatUTC(at),
		Actor:    actor,
		Event:    event,
		PlanID:   planID,
		Payload:  payloadBytes,
		PrevHash: state.Head,
	}
	hash, err := computeLogEntryHash(entry)
	if err != nil {
		return nil, fmt.Errorf("selfedit: hash %s entry: %w", event, err)
	}
	entry.Hash = hash
	if err := validateLogPayload(entry.Event, entry.PlanID, entry.Payload); err != nil {
		return nil, err
	}
	if err := appendLine(paths.log, entry); err != nil {
		return nil, err
	}
	return &entry, nil
}

// verifyLogArtifacts cross-checks the log against the immutable artifacts:
// notes/index chain, observer files, latest plan hashes and checkpoint records.
func verifyLogArtifacts(paths statePaths, log *logState) ([]Check, []Issue) {
	checks := make([]Check, 0, 4)
	issues := make([]Issue, 0)

	// Notes: log events must match the note index chain exactly (order, hashes).
	noteChain, _, noteIssues := verifyNoteChain(paths)
	issues = append(issues, noteIssues...)
	logNoteIDs := make([]string, 0)
	noteEvents := map[string]noteAddedPayload{}
	for _, entry := range log.Entries {
		if entry.Event != EventNoteAdded {
			continue
		}
		var payload noteAddedPayload
		if err := decodeDataJSON(entry.Payload, &payload, "note.added payload"); err != nil {
			issues = append(issues, Issue{Code: "log-artifact", Path: "state/self-edit-log.jsonl", Detail: err.Error()})
			continue
		}
		logNoteIDs = append(logNoteIDs, payload.NoteID)
		noteEvents[payload.NoteID] = payload
	}
	indexIDs := make([]string, 0, len(noteChain.Entries))
	for _, entry := range noteChain.Entries {
		indexIDs = append(indexIDs, entry.NoteID)
		payload, ok := noteEvents[entry.NoteID]
		if !ok {
			issues = append(issues, Issue{Code: "log-artifact", Path: "state/notes/" + entry.NoteID + ".json", Detail: "note has no note.added log event"})
			continue
		}
		if payload.NoteSHA256 != entry.NoteSHA256 || payload.Phase != entry.Phase || payload.Privacy != entry.Privacy || payload.PrevEntryHash != entry.PrevEntryHash || payload.ChainSeq != entry.Seq {
			issues = append(issues, Issue{Code: "log-artifact", Path: "state/notes/" + entry.NoteID + ".json", Detail: "note.added log payload does not match the note index entry"})
		}
	}
	for _, noteID := range logNoteIDs {
		if _, ok := noteChain.Notes[noteID]; !ok {
			issues = append(issues, Issue{Code: "log-artifact", Path: "state/self-edit-log.jsonl", Detail: "note.added event references a note missing from the index: " + noteID})
		}
	}
	if len(logNoteIDs) != len(indexIDs) {
		issues = append(issues, Issue{Code: "log-artifact", Path: "state/notes/index.jsonl", Detail: fmt.Sprintf("note count mismatch: log has %d note.added event(s), index has %d note(s)", len(logNoteIDs), len(indexIDs))})
	}
	checks = append(checks, checkFromIssues("log-notes", issues))

	// Observers: every observer file has a matching observer.added event and
	// every event references a file with matching bytes.
	observerIssues := make([]Issue, 0)
	observerEvents := map[string]observerAddedPayload{}
	for _, entry := range log.Entries {
		if entry.Event != EventObserverAdded {
			continue
		}
		var payload observerAddedPayload
		if err := decodeDataJSON(entry.Payload, &payload, "observer.added payload"); err != nil {
			observerIssues = append(observerIssues, Issue{Code: "log-artifact", Path: "state/self-edit-log.jsonl", Detail: err.Error()})
			continue
		}
		if _, duplicate := observerEvents[payload.ObserverID]; duplicate {
			observerIssues = append(observerIssues, Issue{Code: "log-artifact", Path: "state/observers/" + payload.ObserverID + ".json", Detail: "duplicate observer.added event"})
		}
		observerEvents[payload.ObserverID] = payload
		bytes, exists, readErr := fileBytes(paths.observerFile(payload.ObserverID))
		if readErr != nil {
			observerIssues = append(observerIssues, Issue{Code: "observer-file", Path: "state/observers/" + payload.ObserverID + ".json", Detail: readErr.Error()})
			continue
		}
		if !exists {
			observerIssues = append(observerIssues, Issue{Code: "observer-missing", Path: "state/observers/" + payload.ObserverID + ".json", Detail: "observer note referenced by the log is missing"})
			continue
		}
		if sha256Hex(bytes) != payload.ObserverSHA256 {
			observerIssues = append(observerIssues, Issue{Code: "observer-hash", Path: "state/observers/" + payload.ObserverID + ".json", Detail: "observer file bytes do not match the observer.added log hash"})
		}
	}
	observerFiles := map[string]bool{}
	if entries, readErr := os.ReadDir(paths.observers); readErr == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.HasSuffix(name, ".json") {
				observerIssues = append(observerIssues, Issue{Code: "observer-extra", Path: "state/observers/" + name, Detail: "unexpected file in observers/"})
				continue
			}
			observerID := strings.TrimSuffix(name, ".json")
			observerFiles[observerID] = true
			if _, ok := observerEvents[observerID]; !ok {
				observerIssues = append(observerIssues, Issue{Code: "log-artifact", Path: "state/observers/" + name, Detail: "observer note has no observer.added log event"})
			}
		}
	} else if !os.IsNotExist(readErr) {
		observerIssues = append(observerIssues, Issue{Code: "observers-dir", Path: "state/observers", Detail: readErr.Error()})
	}
	for observerID := range observerEvents {
		if !observerFiles[observerID] {
			observerIssues = append(observerIssues, Issue{Code: "observer-missing", Path: "state/observers/" + observerID + ".json", Detail: "observer.added event references a missing observer file"})
		}
	}
	issues = append(issues, observerIssues...)
	checks = append(checks, checkFromIssues("log-observers", observerIssues))

	// Plans: latest logged plan hash must match the current plan file hash.
	planIssues := make([]Issue, 0)
	lastPlanSha := map[string]string{}
	planIDsLogged := map[string]bool{}
	for _, entry := range log.Entries {
		if entry.Event != EventPlanCreated && entry.Event != EventPlanAdvanced && entry.Event != EventPlanClosed {
			continue
		}
		var planID, planSHA string
		switch entry.Event {
		case EventPlanCreated:
			var payload planCreatedPayload
			if err := decodeDataJSON(entry.Payload, &payload, "plan.created payload"); err != nil {
				planIssues = append(planIssues, Issue{Code: "log-artifact", Path: "state/self-edit-log.jsonl", Detail: err.Error()})
				continue
			}
			planID, planSHA = payload.PlanID, payload.PlanSHA256
		case EventPlanAdvanced:
			var payload planAdvancedPayload
			if err := decodeDataJSON(entry.Payload, &payload, "plan.advanced payload"); err != nil {
				planIssues = append(planIssues, Issue{Code: "log-artifact", Path: "state/self-edit-log.jsonl", Detail: err.Error()})
				continue
			}
			planID, planSHA = payload.PlanID, payload.PlanSHA256
		case EventPlanClosed:
			var payload planClosedPayload
			if err := decodeDataJSON(entry.Payload, &payload, "plan.closed payload"); err != nil {
				planIssues = append(planIssues, Issue{Code: "log-artifact", Path: "state/self-edit-log.jsonl", Detail: err.Error()})
				continue
			}
			planID, planSHA = payload.PlanID, payload.PlanSHA256
		}
		planIDsLogged[planID] = true
		lastPlanSha[planID] = planSHA
	}
	planFiles := map[string]bool{}
	if entries, readErr := os.ReadDir(paths.plans); readErr == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.HasSuffix(name, ".json") {
				planIssues = append(planIssues, Issue{Code: "plan-extra", Path: "state/plans/" + name, Detail: "unexpected file in plans/"})
				continue
			}
			planID := strings.TrimSuffix(name, ".json")
			planFiles[planID] = true
			wantSha, logged := lastPlanSha[planID]
			if !logged {
				planIssues = append(planIssues, Issue{Code: "log-artifact", Path: "state/plans/" + name, Detail: "plan has no plan log event"})
				continue
			}
			bytes, exists, readErr := fileBytes(paths.planFile(planID))
			if readErr != nil {
				planIssues = append(planIssues, Issue{Code: "plan-file", Path: "state/plans/" + name, Detail: readErr.Error()})
				continue
			}
			if !exists {
				planIssues = append(planIssues, Issue{Code: "plan-missing", Path: "state/plans/" + name, Detail: "plan file disappeared"})
				continue
			}
			if sha256Hex(bytes) != wantSha {
				planIssues = append(planIssues, Issue{Code: "plan-hash", Path: "state/plans/" + name, Detail: "plan file bytes do not match its latest logged planSha256"})
			}
		}
	} else if !os.IsNotExist(readErr) {
		planIssues = append(planIssues, Issue{Code: "plans-dir", Path: "state/plans", Detail: readErr.Error()})
	}
	for planID := range planIDsLogged {
		if !planFiles[planID] {
			planIssues = append(planIssues, Issue{Code: "plan-missing", Path: "state/plans/" + planID + ".json", Detail: "plan referenced by the log is missing"})
		}
	}
	issues = append(issues, planIssues...)
	checks = append(checks, checkFromIssues("log-plans", planIssues))

	// Checkpoints: every checkpoint record has a matching checkpoint.created event.
	checkpointIssues := make([]Issue, 0)
	checkpointEvents := map[string]checkpointCreatedPayload{}
	for _, entry := range log.Entries {
		if entry.Event != EventCheckpointCreated {
			continue
		}
		var payload checkpointCreatedPayload
		if err := decodeDataJSON(entry.Payload, &payload, "checkpoint.created payload"); err != nil {
			checkpointIssues = append(checkpointIssues, Issue{Code: "log-artifact", Path: "state/self-edit-log.jsonl", Detail: err.Error()})
			continue
		}
		checkpointEvents[payload.CheckpointID] = payload
		bytes, exists, readErr := fileBytes(paths.checkpointFile(payload.CheckpointID))
		if readErr != nil {
			checkpointIssues = append(checkpointIssues, Issue{Code: "checkpoint-file", Path: "state/checkpoints/" + payload.CheckpointID + ".json", Detail: readErr.Error()})
			continue
		}
		if !exists {
			checkpointIssues = append(checkpointIssues, Issue{Code: "checkpoint-missing", Path: "state/checkpoints/" + payload.CheckpointID + ".json", Detail: "checkpoint referenced by the log is missing"})
			continue
		}
		if sha256Hex(bytes) != payload.CheckpointSHA256 {
			checkpointIssues = append(checkpointIssues, Issue{Code: "checkpoint-hash", Path: "state/checkpoints/" + payload.CheckpointID + ".json", Detail: "checkpoint record bytes do not match the checkpoint.created log hash"})
		}
	}
	checkpointFiles := map[string]bool{}
	if entries, readErr := os.ReadDir(paths.checkpoints); readErr == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.HasSuffix(name, ".json") {
				checkpointIssues = append(checkpointIssues, Issue{Code: "checkpoint-extra", Path: "state/checkpoints/" + name, Detail: "unexpected file in checkpoints/"})
				continue
			}
			checkpointID := strings.TrimSuffix(name, ".json")
			checkpointFiles[checkpointID] = true
			if _, ok := checkpointEvents[checkpointID]; !ok {
				checkpointIssues = append(checkpointIssues, Issue{Code: "log-artifact", Path: "state/checkpoints/" + name, Detail: "checkpoint record has no checkpoint.created log event"})
			}
		}
	} else if !os.IsNotExist(readErr) {
		checkpointIssues = append(checkpointIssues, Issue{Code: "checkpoints-dir", Path: "state/checkpoints", Detail: readErr.Error()})
	}
	for checkpointID := range checkpointEvents {
		if !checkpointFiles[checkpointID] {
			checkpointIssues = append(checkpointIssues, Issue{Code: "checkpoint-missing", Path: "state/checkpoints/" + checkpointID + ".json", Detail: "checkpoint.created event references a missing record"})
		}
	}
	issues = append(issues, checkpointIssues...)
	checks = append(checks, checkFromIssues("log-checkpoints", checkpointIssues))
	return checks, issues
}

func checkFromIssues(name string, issues []Issue) Check {
	if len(issues) == 0 {
		return Check{Name: name, Status: "ok"}
	}
	return Check{Name: name, Status: "fail", Detail: fmt.Sprintf("%d issue(s)", len(issues))}
}

// LogVerifyOptions configures `lin self log verify`.
type LogVerifyOptions struct {
	Home       string
	AnchorPath string
	Now        func() time.Time
}

// VerifyLog verifies the self-edit log chain, its cross-references to notes,
// observers, plans and checkpoints, and an optional external anchor file.
func VerifyLog(opts LogVerifyOptions) (*LogVerifyReport, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	now := nowUTC(opts.Now)
	paths := newStatePaths(home)
	log, checks, issues := verifyLogChain(paths)
	artifactChecks, artifactIssues := verifyLogArtifacts(paths, log)
	checks = append(checks, artifactChecks...)
	issues = append(issues, artifactIssues...)

	report := &LogVerifyReport{
		SchemaVersion: SchemaVersion,
		Kind:          KindLogVerify,
		Tool:          Tool,
		ToolVersion:   journal.Version,
		Action:        "log verify",
		Home:          home,
		Entries:       len(log.Entries),
		Head:          log.Head,
		Checks:        checks,
		Issues:        issues,
		VerifiedAt:    formatUTC(now),
	}
	if strings.TrimSpace(opts.AnchorPath) != "" {
		anchorPath, resolveErr := resolveInput(opts.AnchorPath, "log anchor")
		if resolveErr != nil {
			return nil, resolveErr
		}
		data, readErr := readRegularFileBounded(anchorPath, "log anchor", MaxAnchorBytes)
		if readErr != nil {
			return nil, readErr
		}
		var anchor LogAnchor
		if decodeErr := decodeDataJSON(data, &anchor, "log anchor"); decodeErr != nil {
			return nil, journal.Dataf("selfedit: invalid log anchor %s: %v", anchorPath, decodeErr)
		}
		anchorCheck := &AnchorCheck{Path: anchorPath, Present: true}
		if anchor.SchemaVersion != SchemaVersion || anchor.Kind != KindLogAnchor || !validSHA256(anchor.LogHead) || anchor.Entries < 0 {
			anchorCheck.Matches = false
			anchorCheck.Detail = "anchor schema/kind/hash is invalid"
			issues = append(issues, Issue{Code: "anchor", Path: anchorPath, Detail: anchorCheck.Detail})
		} else if anchor.LogHead != log.Head || anchor.Entries != len(log.Entries) {
			anchorCheck.Matches = false
			anchorCheck.Detail = fmt.Sprintf("anchor pins head %s (%d entries); log is at %s (%d entries)", shortHash(anchor.LogHead), anchor.Entries, shortHash(log.Head), len(log.Entries))
			issues = append(issues, Issue{Code: "anchor-mismatch", Path: anchorPath, Detail: anchorCheck.Detail})
		} else {
			anchorCheck.Matches = true
			anchorCheck.Detail = fmt.Sprintf("anchor matches head %s (%d entries)", shortHash(log.Head), len(log.Entries))
		}
		if anchor.LineID != "" {
			if lineID, lineErr := readLineID(home); lineErr == nil && lineID != "" && anchor.LineID != lineID {
				anchorCheck.Matches = false
				issues = append(issues, Issue{Code: "anchor", Path: anchorPath, Detail: "anchor lineId does not match the home line identity"})
			}
		}
		report.Anchor = anchorCheck
		checks = append(checks, Check{Name: "log-anchor", Status: checkStatus(anchorCheck.Matches), Detail: anchorCheck.Detail})
	} else {
		checks = append(checks, Check{Name: "log-anchor", Status: "ok", Detail: "no external anchor supplied; pass --anchor <file> to compare against a copy held outside the home"})
	}
	report.Checks = checks
	report.Issues = issues
	report.Result = "PASS"
	if len(issues) > 0 {
		report.Result = "FAIL"
	}
	return report, nil
}

func checkStatus(ok bool) string {
	if ok {
		return "ok"
	}
	return "fail"
}

// ShowLog returns the verified log entries and head (read-only).
type LogShowOptions struct {
	Home string
	Now  func() time.Time
}

func ShowLog(opts LogShowOptions) (*LogShowResult, error) {
	home, _, err := resolveHome(opts.Home)
	if err != nil {
		return nil, err
	}
	paths := newStatePaths(home)
	log, err := loadVerifiedLogChain(paths)
	if err != nil {
		return nil, err
	}
	return &LogShowResult{
		SchemaVersion: SchemaVersion,
		Kind:          "linhome-self-log",
		Tool:          Tool,
		ToolVersion:   journal.Version,
		Action:        "log show",
		Home:          home,
		Count:         len(log.Entries),
		Head:          log.Head,
		Entries:       log.Entries,
		CheckedAt:     formatUTC(nowUTC(opts.Now)),
	}, nil
}

// readLineID reads the line identity from line.json, falling back to the M25
// read-only home scan when line.json is absent.
func readLineID(home string) (string, error) {
	linePath := filepath.Join(home, "line.json")
	if data, exists, err := fileBytes(linePath); err == nil && exists {
		var file struct {
			SchemaVersion int    `json:"schemaVersion"`
			LineID        string `json:"lineId"`
		}
		if decodeErr := decodeStrictJSON(data, &file, "line.json"); decodeErr == nil && file.LineID != "" {
			return file.LineID, nil
		}
	}
	report, err := portable.Status(portable.StatusOptions{Home: home, AllowLiveSource: true})
	if err != nil {
		return "", err
	}
	return report.Line.ID, nil
}
