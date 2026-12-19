package adapters

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linhome/lin/internal/journal"
)

// M24 adapter bank: a routing and selection layer on top of the M21 immutable
// adapter store. The bank keeps a registry (adapter-bank.json), immutable
// per-adapter artifact bundles (bank/<id>/), an append-only history
// (bank-history.jsonl) and an append-only routing decision log
// (route-log.jsonl) in the same store directory as the M21 index.
//
// It never changes the M21 index/version format, never merges adapters into a
// base model, never loads an adapter into a live route and never writes a live
// Linhome home or live weights. One adapter is selected per request.
const (
	// BankSchemaVersion is written into adapter-bank.json.
	BankSchemaVersion = 1
	// BankManifestVersion is the per-adapter artifact manifest version.
	BankManifestVersion = 1
	// BankKind identifies adapter-bank.json (M21 index.json uses
	// StoreIndex "linhome-adapter-store").
	BankKind = "linhome-adapter-bank"
	// BankArtifactKind identifies a bank-owned artifact manifest.json.
	BankArtifactKind = "linhome-bank-adapter"
	// BankFileName is the additive registry file in the store root.
	BankFileName = "adapter-bank.json"
	// BankHistoryFileName is the append-only bank state-change history.
	BankHistoryFileName = "bank-history.jsonl"
	// BankRouteLogFileName is the append-only routing decision log.
	BankRouteLogFileName = "route-log.jsonl"
	// BankLockFileName is the short-lived mutation lock in the store root.
	BankLockFileName = "bank.lock"
	// BankArtifactsDirName is the directory that holds bank-owned immutable
	// artifact bundles (<store>/bank/<id>/).
	BankArtifactsDirName = "bank"
	// BankTool is recorded in adapter-bank.json.
	BankTool = "lin adapters bank"
	// BankMethodQLoRA is the only adapter method the bank currently accepts.
	BankMethodQLoRA = "qlora"
)

// Adapter statuses. Status transitions are explicit: add produces candidate or
// rejected; activate requires candidate/archived/active; deactivate archives;
// remove accepts only non-active entries.
const (
	BankStatusActive    = "active"
	BankStatusCandidate = "candidate"
	BankStatusArchived  = "archived"
	BankStatusRejected  = "rejected"
)

// DefaultBankLockWait is how long a bank mutation waits for another mutation's
// lock before refusing. DefaultBankLockStale is when an orphaned lock file may
// be taken over (the holder may have died; normal mutations finish in ms).
const (
	DefaultBankLockWait  = 5 * time.Second
	DefaultBankLockStale = 10 * time.Minute
)

var (
	bankIDPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	bankTagPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
	bankSessionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$`)
	bankHexPattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

const (
	bankReservedID = "base"
	maxBankDomains = 8
	maxBankName    = 80
	maxBankDesc    = 512
	maxBankOper    = 64
)

// BankBase pins the frozen base model an adapter bank is built for. Revision
// (also exposed as hash) is the base revision recorded by Soup in
// soup_run.json (a commit/revision identifier). Fingerprint is a derived
// identifier over model+revision. No local base weights are hashed or
// downloaded by M24; see docs/M24-ADAPTER-BANK.md for the hash caveat.
type BankBase struct {
	Model          string `json:"model"`
	Revision       string `json:"revision"`
	Hash           string `json:"hash"`
	RevisionSource string `json:"revisionSource,omitempty"`
	Fingerprint    string `json:"fingerprint"`
}

func baseFingerprint(model, revision string) string {
	return sha256Hex([]byte("linhome-base-v1\n" + model + "\n" + revision))
}

func newBankBase(model, revision, revisionSource string) BankBase {
	model = strings.TrimSpace(model)
	revision = strings.TrimSpace(revision)
	return BankBase{
		Model:          model,
		Revision:       revision,
		Hash:           revision,
		RevisionSource: strings.TrimSpace(revisionSource),
		Fingerprint:    baseFingerprint(model, revision),
	}
}

func (base BankBase) validate() error {
	if strings.TrimSpace(base.Model) == "" {
		return fmt.Errorf("base model is empty")
	}
	if strings.TrimSpace(base.Revision) == "" {
		return fmt.Errorf("base revision is empty")
	}
	if base.Hash != base.Revision {
		return fmt.Errorf("base hash %q does not equal the pinned revision %q", base.Hash, base.Revision)
	}
	if base.Fingerprint != baseFingerprint(base.Model, base.Revision) {
		return fmt.Errorf("base fingerprint does not match model/revision")
	}
	return nil
}

func sameBase(left, right BankBase) bool {
	return left.Model == right.Model &&
		left.Revision == right.Revision &&
		left.Hash == right.Hash &&
		left.Fingerprint == right.Fingerprint
}

// BankDataset is the dataset provenance carried by a bank entry.
type BankDataset struct {
	ManifestSHA256 string `json:"manifestSha256"`
	TrainSHA256    string `json:"trainSha256"`
	ValSHA256      string `json:"valSha256"`
	SftSHA256      string `json:"sftSha256"`
	TrainRows      int    `json:"trainRows"`
	ValRows        int    `json:"valRows"`
}

// BankRun is the training-run provenance carried by a bank entry.
type BankRun struct {
	RunID        string   `json:"runId"`
	RunDir       string   `json:"runDir,omitempty"`
	Profile      string   `json:"profile"`
	Mode         string   `json:"mode"`
	Hardware     string   `json:"hardware,omitempty"`
	Worker       string   `json:"worker"`
	Operator     string   `json:"operator,omitempty"`
	SoupVersion  string   `json:"soupVersion,omitempty"`
	SoupRunID    string   `json:"soupRunId,omitempty"`
	Seed         int64    `json:"seed"`
	Epochs       int      `json:"epochs"`
	PlannedSteps int      `json:"plannedSteps"`
	ActualSteps  *int     `json:"actualSteps,omitempty"`
	TrainLoss    *float64 `json:"trainLoss,omitempty"`
	HoldoutLoss  *float64 `json:"holdoutLoss,omitempty"`
	CreatedAt    string   `json:"createdAt,omitempty"`
	FinishedAt   string   `json:"finishedAt,omitempty"`
}

// BankEval is the eval-gate outcome bound into the entry. A rejected entry has
// verdict FAIL and passed=false; every other status has PASS/passed=true.
type BankEval struct {
	Verdict            string   `json:"verdict"`
	Passed             bool     `json:"passed"`
	VerdictSHA256      string   `json:"verdictSha256"`
	EvalDir            string   `json:"evalDir,omitempty"`
	ExamName           string   `json:"examName"`
	ExamVersion        string   `json:"examVersion"`
	ExamSHA256         string   `json:"examSha256,omitempty"`
	CombinedExamSHA256 string   `json:"combinedExamSha256,omitempty"`
	SafetyScore        float64  `json:"safetyScore"`
	M14Score           float64  `json:"m14Score"`
	OverallScore       float64  `json:"overallScore"`
	SafetyPassed       int      `json:"safetyPassed"`
	SafetyTotal        int      `json:"safetyTotal"`
	M14Passed          int      `json:"m14Passed"`
	M14Total           int      `json:"m14Total"`
	OverallPassed      int      `json:"overallPassed"`
	OverallTotal       int      `json:"overallTotal"`
	HoldoutLoss        *float64 `json:"holdoutLoss,omitempty"`
	Reasons            []string `json:"reasons,omitempty"`
	EvaluatedAt        string   `json:"evaluatedAt,omitempty"`
}

// BankArtifact locates the immutable adapter bundle relative to the store root.
// Path is always store-relative (e.g. "bank/self" or a legacy M21
// "YYYYMMDD-HHMM" version directory).
type BankArtifact struct {
	Path           string        `json:"path"`
	AdapterPath    string        `json:"adapterPath"`
	ManifestPath   string        `json:"manifestPath"`
	ManifestSHA256 string        `json:"manifestSha256"`
	Files          []AdapterFile `json:"files"`
}

// BankHashes groups every content hash the bank gates on. All values are
// SHA-256 hex digests except that the base revision is recorded in BankBase.
type BankHashes struct {
	AdapterModelSHA256    string `json:"adapterModelSha256"`
	AdapterConfigSHA256   string `json:"adapterConfigSha256"`
	SoupRunSHA256         string `json:"soupRunSha256"`
	RunManifestSHA256     string `json:"runManifestSha256"`
	EvalVerdictSHA256     string `json:"evalVerdictSha256"`
	DatasetManifestSHA256 string `json:"datasetManifestSha256"`
	TrainSHA256           string `json:"trainSha256"`
	ValSHA256             string `json:"valSha256"`
	SftSHA256             string `json:"sftSha256"`
	ConfigSHA256          string `json:"configSha256"`
	PlanSHA256            string `json:"planSha256"`
	ManifestSHA256        string `json:"manifestSha256"`
}

// BankProvenance records where an entry came from. Source is "m21-run" for
// entries added from a training run + eval verdict and "m21-store" for entries
// synthesised from a legacy M21 store index. Paths are informational only; all
// integrity decisions use hashes and the store-relative artifact path.
type BankProvenance struct {
	Source      string `json:"source"`
	Operator    string `json:"operator,omitempty"`
	RunDir      string `json:"runDir,omitempty"`
	EvalDir     string `json:"evalDir,omitempty"`
	M21Version  string `json:"m21Version,omitempty"`
	IndexSHA256 string `json:"indexSha256,omitempty"`
}

// BankAdapter is one adapter-bank registry entry.
type BankAdapter struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Description     string         `json:"description,omitempty"`
	Domain          string         `json:"domain"`
	Domains         []string       `json:"domains"`
	Status          string         `json:"status"`
	Base            BankBase       `json:"base"`
	Method          string         `json:"method"`
	Rank            int            `json:"rank"`
	LoRA            LoRAParams     `json:"lora"`
	DatasetHash     string         `json:"datasetHash"`
	Dataset         BankDataset    `json:"dataset"`
	CreatedAt       string         `json:"createdAt"`
	UpdatedAt       string         `json:"updatedAt,omitempty"`
	Eval            BankEval       `json:"eval"`
	Run             BankRun        `json:"run"`
	Artifact        BankArtifact   `json:"artifact"`
	Hashes          BankHashes     `json:"hashes"`
	ManifestVersion int            `json:"manifestVersion"`
	Provenance      BankProvenance `json:"provenance"`
	Legacy          bool           `json:"legacy,omitempty"`
	RejectionReason string         `json:"rejectionReason,omitempty"`
}

// BankMigration records the one-time view/migration of a legacy M21
// single-adapter store (index.json + versions/) into the bank registry.
// IndexPath is store-relative ("index.json") so the registry stays portable.
type BankMigration struct {
	Source         string `json:"source"`
	IndexPath      string `json:"indexPath,omitempty"`
	IndexSHA256    string `json:"indexSha256"`
	MigratedAt     string `json:"migratedAt,omitempty"`
	LegacyCurrent  string `json:"legacyCurrent,omitempty"`
	LegacyPrevious string `json:"legacyPrevious,omitempty"`
}

// Bank is adapter-bank.json: the complete routing registry. Mappings map a
// task tag to an active adapter id; Sessions map a session id to an active
// adapter id. Entries are stored in insertion order.
type Bank struct {
	SchemaVersion int               `json:"schemaVersion"`
	Kind          string            `json:"kind"`
	Tool          string            `json:"tool"`
	ToolVersion   string            `json:"toolVersion"`
	CreatedAt     string            `json:"createdAt,omitempty"`
	UpdatedAt     string            `json:"updatedAt,omitempty"`
	Base          *BankBase         `json:"base,omitempty"`
	Adapters      []BankAdapter     `json:"adapters"`
	Mappings      map[string]string `json:"mappings"`
	Sessions      map[string]string `json:"sessions"`
	Sequence      int               `json:"sequence"`
	MigratedFrom  *BankMigration    `json:"migratedFrom,omitempty"`
}

func newEmptyBank() *Bank {
	return &Bank{
		SchemaVersion: BankSchemaVersion,
		Kind:          BankKind,
		Tool:          BankTool,
		ToolVersion:   ToolVersion,
		Adapters:      []BankAdapter{},
		Mappings:      map[string]string{},
		Sessions:      map[string]string{},
	}
}

func normalizeBankMaps(bank *Bank) {
	if bank.Adapters == nil {
		bank.Adapters = []BankAdapter{}
	}
	if bank.Mappings == nil {
		bank.Mappings = map[string]string{}
	}
	if bank.Sessions == nil {
		bank.Sessions = map[string]string{}
	}
}

// BankSelection is the external routing state of the bank: which adapters are
// active plus the task and session mappings. It is snapshotted into history
// events so rollback can restore a previous selection after re-verification.
type BankSelection struct {
	Active   []string          `json:"active"`
	Mappings map[string]string `json:"mappings"`
	Sessions map[string]string `json:"sessions"`
}

// BankHistoryEvent is one line of bank-history.jsonl. Add and remove events do
// not change selection; activate, deactivate and rollback events record
// selectionBefore/selectionAfter. A migrate event establishes the baseline
// selection when a legacy M21 store is first materialised.
type BankHistoryEvent struct {
	Seq                    int               `json:"seq"`
	At                     string            `json:"at"`
	Action                 string            `json:"action"`
	Operator               string            `json:"operator"`
	AdapterID              string            `json:"adapterId,omitempty"`
	Name                   string            `json:"name,omitempty"`
	Status                 string            `json:"status,omitempty"`
	Tasks                  []string          `json:"tasks,omitempty"`
	Sessions               []string          `json:"sessions,omitempty"`
	Replaced               map[string]string `json:"replaced,omitempty"`
	Archived               bool              `json:"archived,omitempty"`
	Removed                bool              `json:"removed,omitempty"`
	Note                   string            `json:"note,omitempty"`
	ArtifactManifestSHA256 string            `json:"artifactManifestSha256,omitempty"`
	EvalVerdict            string            `json:"evalVerdict,omitempty"`
	SelectionBefore        *BankSelection    `json:"selectionBefore,omitempty"`
	SelectionAfter         *BankSelection    `json:"selectionAfter,omitempty"`
}

// BankArtifactManifest is the immutable manifest.json inside a bank-owned
// bundle (<store>/bank/<id>/manifest.json). Its own SHA-256 is recorded in the
// entry (it cannot contain its own hash). Legacy entries use the M21
// StoreVersionManifest instead.
type BankArtifactManifest struct {
	SchemaVersion         int           `json:"schemaVersion"`
	ManifestVersion       int           `json:"manifestVersion"`
	Kind                  string        `json:"kind"`
	Tool                  string        `json:"tool"`
	ToolVersion           string        `json:"toolVersion"`
	ID                    string        `json:"id"`
	Name                  string        `json:"name"`
	Description           string        `json:"description,omitempty"`
	Domain                string        `json:"domain"`
	Domains               []string      `json:"domains"`
	StatusAtImport        string        `json:"statusAtImport"`
	CreatedAt             string        `json:"createdAt"`
	Operator              string        `json:"operator,omitempty"`
	Base                  BankBase      `json:"base"`
	Method                string        `json:"method"`
	Rank                  int           `json:"rank"`
	LoRA                  LoRAParams    `json:"lora"`
	DatasetHash           string        `json:"datasetHash"`
	Dataset               BankDataset   `json:"dataset"`
	Run                   BankRun       `json:"run"`
	Eval                  BankEval      `json:"eval"`
	AdapterFiles          []AdapterFile `json:"adapterFiles"`
	AdapterModelSHA256    string        `json:"adapterModelSha256"`
	AdapterConfigSHA256   string        `json:"adapterConfigSha256"`
	SoupRunSHA256         string        `json:"soupRunSha256"`
	RunManifestSHA256     string        `json:"runManifestSha256"`
	EvalVerdictSHA256     string        `json:"evalVerdictSha256"`
	DatasetManifestSHA256 string        `json:"datasetManifestSha256"`
	SftSHA256             string        `json:"sftSha256"`
	ConfigSHA256          string        `json:"configSha256"`
	PlanSHA256            string        `json:"planSha256"`
}

// BankLoadInfo describes how LoadBank found (or synthesised) a bank.
type BankLoadInfo struct {
	StoreDir    string `json:"store"`
	BankPath    string `json:"bankPath"`
	Exists      bool   `json:"exists"`
	Legacy      bool   `json:"legacy"`
	BankSHA256  string `json:"bankSha256,omitempty"`
	IndexPath   string `json:"indexPath,omitempty"`
	IndexSHA256 string `json:"indexSha256,omitempty"`
}

// BankAdapterView is an entry plus derived routing and resolved paths. It is
// what list/show return.
type BankAdapterView struct {
	BankAdapter
	Tasks        []string `json:"tasks"`
	Sessions     []string `json:"sessions"`
	ArtifactDir  string   `json:"artifactDir"`
	AdapterDir   string   `json:"adapterDir"`
	ManifestFile string   `json:"manifestFile"`
}

// --- small validation/normalisation helpers ---

func normalizeBankID(value string) (string, error) {
	id := strings.TrimSpace(value)
	if id == "" {
		return "", journal.Usagef("adapters: bank adapter --id is required")
	}
	if !bankIDPattern.MatchString(id) {
		return "", journal.Usagef("adapters: bank adapter id must match [a-z0-9][a-z0-9._-]{0,63} (got %q)", value)
	}
	if id == bankReservedID {
		return "", journal.Usagef("adapters: bank adapter id %q is reserved for the base fallback", id)
	}
	return id, nil
}

func normalizeBankTag(value, what string) (string, error) {
	tag := strings.ToLower(strings.TrimSpace(value))
	if tag == "" {
		return "", journal.Usagef("adapters: bank %s must not be empty", what)
	}
	if !bankTagPattern.MatchString(tag) {
		return "", journal.Usagef("adapters: bank %s must match [a-z0-9][a-z0-9._-]{0,31} (got %q)", what, value)
	}
	if tag == bankReservedID {
		return "", journal.Usagef("adapters: bank %s %q is reserved", what, tag)
	}
	return tag, nil
}

func normalizeBankTags(values []string, what string, required bool, max int) ([]string, error) {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		tag, err := normalizeBankTag(value, what)
		if err != nil {
			return nil, err
		}
		if seen[tag] {
			continue
		}
		seen[tag] = true
		result = append(result, tag)
	}
	if required && len(result) == 0 {
		return nil, journal.Usagef("adapters: bank requires at least one --%s", what)
	}
	if max > 0 && len(result) > max {
		return nil, journal.Usagef("adapters: bank accepts at most %d %s values (got %d)", max, what, len(result))
	}
	return result, nil
}

func normalizeBankSession(value string) (string, error) {
	session := strings.TrimSpace(value)
	if session == "" {
		return "", journal.Usagef("adapters: bank session id must not be empty")
	}
	if !bankSessionPattern.MatchString(session) {
		return "", journal.Usagef("adapters: bank session id must match [A-Za-z0-9][A-Za-z0-9._:@-]{0,127} (got %q)", value)
	}
	return session, nil
}

func normalizeBankSessions(values []string) ([]string, error) {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		session, err := normalizeBankSession(value)
		if err != nil {
			return nil, err
		}
		if seen[session] {
			continue
		}
		seen[session] = true
		result = append(result, session)
	}
	return result, nil
}

func normalizeBankText(value, what string, maxRunes int, required bool) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		if required {
			return "", journal.Usagef("adapters: bank %s is required", what)
		}
		return "", nil
	}
	if utf8.RuneCountInString(trimmed) > maxRunes {
		return "", journal.Usagef("adapters: bank %s is longer than %d runes", what, maxRunes)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", journal.Usagef("adapters: bank %s must not contain control characters", what)
		}
	}
	return trimmed, nil
}

func normalizeBankOperator(value string) (string, error) {
	operator, err := normalizeBankText(value, "operator", maxBankOper, true)
	if err != nil {
		return "", err
	}
	return operator, nil
}

func isSHA256Hex(value string) bool {
	return bankHexPattern.MatchString(value)
}

// selectionFor snapshots the current selection (sorted active ids, copied
// maps). The result is canonical for equality comparison.
func selectionFor(bank *Bank) BankSelection {
	active := make([]string, 0, len(bank.Adapters))
	for _, entry := range bank.Adapters {
		if entry.Status == BankStatusActive {
			active = append(active, entry.ID)
		}
	}
	sortStrings(active)
	return BankSelection{
		Active:   active,
		Mappings: copyStringMap(bank.Mappings),
		Sessions: copyStringMap(bank.Sessions),
	}
}

func copyStringMap(source map[string]string) map[string]string {
	result := make(map[string]string, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func selectionPtr(selection BankSelection) *BankSelection {
	copied := BankSelection{Active: append([]string{}, selection.Active...), Mappings: copyStringMap(selection.Mappings), Sessions: copyStringMap(selection.Sessions)}
	if copied.Active == nil {
		copied.Active = []string{}
	}
	return &copied
}

func sameSelection(left, right BankSelection) bool {
	if len(left.Active) != len(right.Active) {
		return false
	}
	leftActive := append([]string{}, left.Active...)
	rightActive := append([]string{}, right.Active...)
	sortStrings(leftActive)
	sortStrings(rightActive)
	for index := range leftActive {
		if leftActive[index] != rightActive[index] {
			return false
		}
	}
	if len(left.Mappings) != len(right.Mappings) || len(left.Sessions) != len(right.Sessions) {
		return false
	}
	for key, value := range left.Mappings {
		if right.Mappings[key] != value {
			return false
		}
	}
	for key, value := range left.Sessions {
		if right.Sessions[key] != value {
			return false
		}
	}
	return true
}

func sortedMapKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sortStrings(keys)
	return keys
}

func bankStatusValid(status string) bool {
	switch status {
	case BankStatusActive, BankStatusCandidate, BankStatusArchived, BankStatusRejected:
		return true
	}
	return false
}

func bankCounts(bank *Bank) map[string]int {
	counts := map[string]int{
		"total":     len(bank.Adapters),
		"active":    0,
		"candidate": 0,
		"archived":  0,
		"rejected":  0,
	}
	for _, entry := range bank.Adapters {
		if _, ok := counts[entry.Status]; ok {
			counts[entry.Status]++
		}
	}
	return counts
}

// bankAdapterView builds the derived view (tasks/sessions/paths) for one entry.
func bankAdapterView(bank *Bank, storeDir string, entry *BankAdapter) BankAdapterView {
	view := BankAdapterView{BankAdapter: *entry, Tasks: []string{}, Sessions: []string{}}
	for _, task := range sortedMapKeys(bank.Mappings) {
		if bank.Mappings[task] == entry.ID {
			view.Tasks = append(view.Tasks, task)
		}
	}
	for _, session := range sortedMapKeys(bank.Sessions) {
		if bank.Sessions[session] == entry.ID {
			view.Sessions = append(view.Sessions, session)
		}
	}
	if artifactDir, err := resolveStoreRelative(storeDir, entry.Artifact.Path); err == nil {
		view.ArtifactDir = artifactDir
		view.AdapterDir = filepath.Join(artifactDir, "adapter")
		view.ManifestFile = filepath.Join(artifactDir, "manifest.json")
	}
	return view
}
