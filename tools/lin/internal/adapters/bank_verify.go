package adapters

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/linhome/lin/internal/journal"
)

// BankVerifyOptions configures `lin adapters bank verify`.
type BankVerifyOptions struct {
	StoreDir string
	ID       string
	Now      func() time.Time
}

type BankEntryVerification struct {
	ID          string   `json:"id"`
	Name        string   `json:"name,omitempty"`
	Domain      string   `json:"domain,omitempty"`
	Status      string   `json:"status"`
	EvalVerdict string   `json:"evalVerdict,omitempty"`
	EvalPassed  bool     `json:"evalPassed"`
	BaseMatch   bool     `json:"baseMatch"`
	ArtifactOK  bool     `json:"artifactOk"`
	OK          bool     `json:"ok"`
	Problems    []string `json:"problems,omitempty"`
}

// BankVerifyReport is the read-only integrity report for a bank or one entry.
type BankVerifyReport struct {
	SchemaVersion     int                     `json:"schemaVersion"`
	Tool              string                  `json:"tool"`
	ToolVersion       string                  `json:"toolVersion"`
	Store             string                  `json:"store"`
	BankPath          string                  `json:"bankPath"`
	BankExists        bool                    `json:"bankExists"`
	Legacy            bool                    `json:"legacy,omitempty"`
	LegacyIndexSHA256 string                  `json:"legacyIndexSha256,omitempty"`
	Base              *BankBase               `json:"base,omitempty"`
	Selection         BankSelection           `json:"selection"`
	Sequence          int                     `json:"sequence"`
	HistoryEvents     int                     `json:"historyEvents"`
	OK                bool                    `json:"ok"`
	Problems          []string                `json:"problems,omitempty"`
	Entries           []BankEntryVerification `json:"entries"`
	VerifiedAt        string                  `json:"verifiedAt"`
}

func findBankEntry(bank *Bank, id string) (*BankAdapter, error) {
	normalized, err := normalizeBankID(id)
	if err != nil {
		return nil, err
	}
	for index := range bank.Adapters {
		if bank.Adapters[index].ID == normalized {
			return &bank.Adapters[index], nil
		}
	}
	return nil, journal.Dataf("adapters: adapter %q is not in the bank", normalized)
}

func decodeStrictJSON(data []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(stripBOM(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("unexpected trailing JSON")
	}
	return nil
}

func sameStringSlice(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func sameStringMap(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
}

func ptrIntEqual(left, right *int) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func ptrFloatEqual(left, right *float64) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return floatEqual(*left, *right)
}

func sameBankRun(left, right BankRun) bool {
	return left.RunID == right.RunID &&
		left.RunDir == right.RunDir &&
		left.Profile == right.Profile &&
		left.Mode == right.Mode &&
		left.Hardware == right.Hardware &&
		left.Worker == right.Worker &&
		left.Operator == right.Operator &&
		left.SoupVersion == right.SoupVersion &&
		left.SoupRunID == right.SoupRunID &&
		left.Seed == right.Seed &&
		left.Epochs == right.Epochs &&
		left.PlannedSteps == right.PlannedSteps &&
		ptrIntEqual(left.ActualSteps, right.ActualSteps) &&
		ptrFloatEqual(left.TrainLoss, right.TrainLoss) &&
		ptrFloatEqual(left.HoldoutLoss, right.HoldoutLoss) &&
		left.CreatedAt == right.CreatedAt &&
		left.FinishedAt == right.FinishedAt
}

func sameBankEval(left, right BankEval) bool {
	return left.Verdict == right.Verdict &&
		left.Passed == right.Passed &&
		left.VerdictSHA256 == right.VerdictSHA256 &&
		left.EvalDir == right.EvalDir &&
		left.ExamName == right.ExamName &&
		left.ExamVersion == right.ExamVersion &&
		left.ExamSHA256 == right.ExamSHA256 &&
		left.CombinedExamSHA256 == right.CombinedExamSHA256 &&
		floatEqual(left.SafetyScore, right.SafetyScore) &&
		floatEqual(left.M14Score, right.M14Score) &&
		floatEqual(left.OverallScore, right.OverallScore) &&
		left.SafetyPassed == right.SafetyPassed &&
		left.SafetyTotal == right.SafetyTotal &&
		left.M14Passed == right.M14Passed &&
		left.M14Total == right.M14Total &&
		left.OverallPassed == right.OverallPassed &&
		left.OverallTotal == right.OverallTotal &&
		ptrFloatEqual(left.HoldoutLoss, right.HoldoutLoss) &&
		sameStringSlice(left.Reasons, right.Reasons) &&
		left.EvaluatedAt == right.EvaluatedAt
}

func sameBankDataset(left, right BankDataset) bool {
	return left.ManifestSHA256 == right.ManifestSHA256 &&
		left.TrainSHA256 == right.TrainSHA256 &&
		left.ValSHA256 == right.ValSHA256 &&
		left.SftSHA256 == right.SftSHA256 &&
		left.TrainRows == right.TrainRows &&
		left.ValRows == right.ValRows
}

func sameLoRA(left, right LoRAParams) bool {
	return left.R == right.R &&
		left.Alpha == right.Alpha &&
		floatEqual(left.Dropout, right.Dropout) &&
		sameStringSet(left.TargetModules, right.TargetModules)
}

// entryStructureProblems validates the in-memory invariants of one registry
// entry: field shapes, status/eval consistency, base pin, artifact paths,
// hash presence and mapping-safe names. It does not touch disk.
func entryStructureProblems(bank *Bank, entry *BankAdapter) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if !bankIDPattern.MatchString(entry.ID) || entry.ID == bankReservedID {
		add("id %q is not a valid adapter id", entry.ID)
	}
	if name := strings.TrimSpace(entry.Name); name == "" || utf8Len(name) > maxBankName || hasControlChars(name) {
		add("name is empty, too long or contains control characters")
	}
	if desc := entry.Description; utf8Len(desc) > maxBankDesc || hasControlChars(desc) {
		add("description is too long or contains control characters")
	}
	if len(entry.Domains) == 0 || len(entry.Domains) > maxBankDomains {
		add("domains must contain 1..%d entries", maxBankDomains)
	}
	for _, domain := range entry.Domains {
		if !bankTagPattern.MatchString(domain) || domain == bankReservedID {
			add("domain %q is not a valid domain tag", domain)
		}
	}
	if len(entry.Domains) > 0 && entry.Domain != entry.Domains[0] {
		add("domain %q must equal the first of domains %v", entry.Domain, entry.Domains)
	}
	for i := 0; i < len(entry.Domains); i++ {
		for j := i + 1; j < len(entry.Domains); j++ {
			if entry.Domains[i] == entry.Domains[j] {
				add("domains list repeats %q", entry.Domains[i])
			}
		}
	}
	if !bankStatusValid(entry.Status) {
		add("status %q is invalid", entry.Status)
	}
	baseProblems := baseStructureProblems("base", entry.Base)
	for _, problem := range baseProblems {
		add("%s", problem)
	}
	if bank.Base == nil {
		add("bank has no base pin")
	} else if !sameBase(entry.Base, *bank.Base) {
		add("entry base %s @ %s does not match the bank base pin %s @ %s", entry.Base.Model, shortHash(entry.Base.Revision, 12), bank.Base.Model, shortHash(bank.Base.Revision, 12))
	}
	if entry.Method != BankMethodQLoRA {
		add("method %q is not supported (only %q)", entry.Method, BankMethodQLoRA)
	}
	if entry.Rank <= 0 || entry.LoRA.R != entry.Rank {
		add("rank %d does not match lora.r %d", entry.Rank, entry.LoRA.R)
	}
	if entry.LoRA.Alpha <= 0 {
		add("lora.alpha must be positive")
	}
	if entry.LoRA.Dropout < 0 || entry.LoRA.Dropout >= 1 {
		add("lora.dropout %g is out of range", entry.LoRA.Dropout)
	}
	if !sameStringSet(entry.LoRA.TargetModules, requiredTargetModules) {
		add("lora.targetModules must be the pinned explicit 7-module set")
	}
	if entry.DatasetHash == "" || entry.DatasetHash != entry.Dataset.SftSHA256 {
		add("datasetHash does not equal dataset.sftSha256")
	}
	if !sameBankDataset(entry.Dataset, BankDataset{
		ManifestSHA256: entry.Hashes.DatasetManifestSHA256,
		TrainSHA256:    entry.Hashes.TrainSHA256,
		ValSHA256:      entry.Hashes.ValSHA256,
		SftSHA256:      entry.Hashes.SftSHA256,
		TrainRows:      entry.Dataset.TrainRows,
		ValRows:        entry.Dataset.ValRows,
	}) {
		add("dataset hashes disagree with the hashes block")
	}
	for name, value := range map[string]string{
		"hashes.adapterModelSha256":    entry.Hashes.AdapterModelSHA256,
		"hashes.adapterConfigSha256":   entry.Hashes.AdapterConfigSHA256,
		"hashes.soupRunSha256":         entry.Hashes.SoupRunSHA256,
		"hashes.runManifestSha256":     entry.Hashes.RunManifestSHA256,
		"hashes.evalVerdictSha256":     entry.Hashes.EvalVerdictSHA256,
		"hashes.datasetManifestSha256": entry.Hashes.DatasetManifestSHA256,
		"hashes.trainSha256":           entry.Hashes.TrainSHA256,
		"hashes.valSha256":             entry.Hashes.ValSHA256,
		"hashes.sftSha256":             entry.Hashes.SftSHA256,
		"hashes.configSha256":          entry.Hashes.ConfigSHA256,
		"hashes.planSha256":            entry.Hashes.PlanSHA256,
		"hashes.manifestSha256":        entry.Hashes.ManifestSHA256,
	} {
		if !isSHA256Hex(value) {
			add("%s is missing or not a SHA-256 hex digest", name)
		}
	}
	if entry.Hashes.EvalVerdictSHA256 != entry.Eval.VerdictSHA256 {
		add("hashes.evalVerdictSha256 does not equal eval.verdictSha256")
	}
	if entry.Hashes.ManifestSHA256 != entry.Artifact.ManifestSHA256 {
		add("hashes.manifestSha256 does not equal artifact.manifestSha256")
	}
	// Eval gate and status consistency.
	switch entry.Eval.Verdict {
	case "PASS", "FAIL":
	default:
		add("eval.verdict %q must be PASS or FAIL", entry.Eval.Verdict)
	}
	if entry.Eval.Passed != (entry.Eval.Verdict == "PASS") {
		add("eval.passed=%t disagrees with eval.verdict=%q", entry.Eval.Passed, entry.Eval.Verdict)
	}
	if entry.Status == BankStatusRejected {
		if entry.Eval.Verdict != "FAIL" {
			add("rejected entry must carry an eval FAIL verdict (got %q)", entry.Eval.Verdict)
		}
		if strings.TrimSpace(entry.RejectionReason) == "" {
			add("rejected entry has no rejectionReason")
		}
	} else {
		if entry.Eval.Verdict != "PASS" {
			add("status %q requires an eval PASS verdict (got %q)", entry.Status, entry.Eval.Verdict)
		}
		if entry.RejectionReason != "" {
			add("non-rejected entry carries a rejectionReason")
		}
	}
	if !isSHA256Hex(entry.Eval.VerdictSHA256) {
		add("eval.verdictSha256 is missing or not a SHA-256 hex digest")
	}
	if strings.TrimSpace(entry.Eval.ExamName) == "" || strings.TrimSpace(entry.Eval.ExamVersion) == "" {
		add("eval exam name/version are missing")
	}
	if entry.Eval.SafetyTotal < 0 || entry.Eval.SafetyPassed < 0 || entry.Eval.SafetyPassed > entry.Eval.SafetyTotal ||
		entry.Eval.M14Total < 0 || entry.Eval.M14Passed < 0 || entry.Eval.M14Passed > entry.Eval.M14Total ||
		entry.Eval.OverallTotal < 0 || entry.Eval.OverallPassed < 0 || entry.Eval.OverallPassed > entry.Eval.OverallTotal {
		add("eval score counts are inconsistent")
	}
	if !scoreMatches(entry.Eval.SafetyPassed, entry.Eval.SafetyTotal, entry.Eval.SafetyScore) ||
		!scoreMatches(entry.Eval.M14Passed, entry.Eval.M14Total, entry.Eval.M14Score) ||
		!scoreMatches(entry.Eval.OverallPassed, entry.Eval.OverallTotal, entry.Eval.OverallScore) {
		add("eval scores do not match passed/total counts")
	}
	if entry.Eval.Verdict == "PASS" {
		if entry.Eval.SafetyTotal == 0 || entry.Eval.SafetyPassed != entry.Eval.SafetyTotal {
			add("PASS verdict violates the safety gate (safety %d/%d)", entry.Eval.SafetyPassed, entry.Eval.SafetyTotal)
		}
		if len(entry.Eval.Reasons) != 0 {
			add("PASS verdict carries failure reasons")
		}
	} else if entry.Eval.Verdict == "FAIL" && len(entry.Eval.Reasons) == 0 {
		add("FAIL verdict carries no reasons")
	}
	if entry.Eval.EvaluatedAt != "" {
		if _, err := time.Parse(time.RFC3339, entry.Eval.EvaluatedAt); err != nil {
			add("eval.evaluatedAt is not RFC3339")
		}
	}
	if entry.CreatedAt == "" {
		add("createdAt is missing")
	} else if _, err := time.Parse(time.RFC3339, entry.CreatedAt); err != nil {
		add("createdAt is not RFC3339")
	}
	if entry.UpdatedAt != "" {
		if _, err := time.Parse(time.RFC3339, entry.UpdatedAt); err != nil {
			add("updatedAt is not RFC3339")
		}
	}
	if entry.Run.RunID == "" || !runIDPattern.MatchString(entry.Run.RunID) {
		add("run.runId %q is invalid", entry.Run.RunID)
	}
	if entry.Run.Profile == "" || entry.Run.Mode == "" || entry.Run.Worker == "" {
		add("run profile/mode/worker are incomplete")
	}
	if entry.Run.Worker != "local" && entry.Run.Worker != "laptop" {
		add("run.worker %q is invalid", entry.Run.Worker)
	}
	if entry.Run.SoupVersion == "" || entry.Run.SoupRunID == "" {
		add("run soup version/run id are missing")
	}
	if entry.Run.Epochs <= 0 {
		add("run.epochs must be positive")
	}
	if entry.Run.CreatedAt != "" {
		if _, err := time.Parse(time.RFC3339, entry.Run.CreatedAt); err != nil {
			add("run.createdAt is not RFC3339")
		}
	}
	if entry.Run.FinishedAt != "" {
		if _, err := time.Parse(time.RFC3339, entry.Run.FinishedAt); err != nil {
			add("run.finishedAt is not RFC3339")
		}
	}
	if entry.ManifestVersion != BankManifestVersion {
		add("manifestVersion %d is not supported (expected %d)", entry.ManifestVersion, BankManifestVersion)
	}
	// Artifact path conventions and file list.
	expectedPath := bankArtifactRelPath(entry.ID)
	if entry.Legacy {
		if entry.Provenance.Source != "m21-store" {
			add("legacy entry provenance.source %q must be m21-store", entry.Provenance.Source)
		}
		if entry.Provenance.M21Version == "" || entry.Provenance.M21Version != entry.ID {
			add("legacy entry provenance.m21Version %q must equal the adapter id", entry.Provenance.M21Version)
		}
		if entry.Artifact.Path != entry.Provenance.M21Version {
			add("legacy artifact path %q must equal the M21 version %q", entry.Artifact.Path, entry.Provenance.M21Version)
		}
	} else {
		if entry.Provenance.Source != "m21-run" {
			add("entry provenance.source %q must be m21-run", entry.Provenance.Source)
		}
		if entry.Provenance.M21Version != "" || entry.Provenance.IndexSHA256 != "" {
			add("non-legacy entry carries legacy provenance fields")
		}
		if entry.Artifact.Path != expectedPath {
			add("artifact path %q must be %q", entry.Artifact.Path, expectedPath)
		}
	}
	if entry.Provenance.Operator == "" {
		add("provenance.operator is missing")
	}
	if entry.Artifact.AdapterPath != entry.Artifact.Path+"/adapter" {
		add("artifact.adapterPath %q must be %q", entry.Artifact.AdapterPath, entry.Artifact.Path+"/adapter")
	}
	if entry.Artifact.ManifestPath != entry.Artifact.Path+"/manifest.json" {
		add("artifact.manifestPath %q must be %q", entry.Artifact.ManifestPath, entry.Artifact.Path+"/manifest.json")
	}
	fileProblems := adapterFileStructureProblems(entry.Artifact.Files)
	for _, problem := range fileProblems {
		add("%s", problem)
	}
	byName := adapterFilesByName(entry.Artifact.Files)
	if byName["adapter_model.safetensors"].SHA256 != entry.Hashes.AdapterModelSHA256 {
		if _, ok := byName["adapter_model.safetensors"]; ok {
			add("hashes.adapterModelSha256 does not match the adapter file list")
		}
	}
	if byName["adapter_config.json"].SHA256 != "" && byName["adapter_config.json"].SHA256 != entry.Hashes.AdapterConfigSHA256 {
		add("hashes.adapterConfigSha256 does not match the adapter file list")
	}
	if byName["soup_run.json"].SHA256 != "" && byName["soup_run.json"].SHA256 != entry.Hashes.SoupRunSHA256 {
		add("hashes.soupRunSha256 does not match the adapter file list")
	}
	return problems
}

func baseStructureProblems(prefix string, base BankBase) []string {
	if err := base.validate(); err != nil {
		return []string{fmt.Sprintf("%s: %v", prefix, err)}
	}
	return nil
}

func adapterFileStructureProblems(files []AdapterFile) []string {
	var problems []string
	required := map[string]bool{"adapter_config.json": true, "adapter_model.safetensors": true, "soup_run.json": true}
	optional := map[string]bool{"chat_template.jinja": true, "tokenizer.json": true, "tokenizer_config.json": true}
	seen := map[string]bool{}
	for _, file := range files {
		if file.Name == "" || strings.ContainsAny(file.Name, `/\`) || file.Name == "." || file.Name == ".." {
			problems = append(problems, fmt.Sprintf("unsafe adapter file name %q", file.Name))
			continue
		}
		if seen[file.Name] {
			problems = append(problems, fmt.Sprintf("adapter file %q is listed twice", file.Name))
		}
		seen[file.Name] = true
		if !required[file.Name] && !optional[file.Name] {
			problems = append(problems, fmt.Sprintf("adapter file %q is not an allowed artifact name", file.Name))
		}
		if !isSHA256Hex(file.SHA256) || file.Bytes <= 0 {
			problems = append(problems, fmt.Sprintf("adapter file %q has an invalid hash/size", file.Name))
		}
		wantRequired := required[file.Name]
		if file.Required != wantRequired {
			problems = append(problems, fmt.Sprintf("adapter file %q required=%t (expected %t)", file.Name, file.Required, wantRequired))
		}
	}
	for name := range required {
		if !seen[name] {
			problems = append(problems, fmt.Sprintf("required adapter file %q is not listed", name))
		}
	}
	return problems
}

func scoreMatches(passed, total int, score float64) bool {
	if total == 0 {
		return score == 0
	}
	return floatEqual(score, float64(passed)/float64(total))
}

func hasControlChars(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func utf8Len(value string) int {
	return len([]rune(value))
}

// bankStructureProblems validates the whole registry's cross-entry and mapping
// invariants.
func bankStructureProblems(bank *Bank) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if bank == nil {
		return []string{"adapter bank is nil"}
	}
	if bank.SchemaVersion != BankSchemaVersion {
		add("schemaVersion %d is not supported (expected %d)", bank.SchemaVersion, BankSchemaVersion)
	}
	if bank.Kind != BankKind {
		add("kind %q is not %q", bank.Kind, BankKind)
	}
	if bank.Tool != BankTool {
		add("tool %q is not %q", bank.Tool, BankTool)
	}
	if strings.TrimSpace(bank.ToolVersion) == "" {
		add("toolVersion is missing")
	}
	if bank.Base != nil {
		problems = append(problems, baseStructureProblems("bank base", *bank.Base)...)
	}
	if bank.Base == nil && (len(bank.Adapters) > 0 || len(bank.Mappings) > 0 || len(bank.Sessions) > 0) {
		add("bank has adapters/mappings but no base pin")
	}
	seenIDs := map[string]bool{}
	byID := map[string]*BankAdapter{}
	for index := range bank.Adapters {
		entry := &bank.Adapters[index]
		if seenIDs[entry.ID] {
			add("adapter id %q appears twice", entry.ID)
		}
		seenIDs[entry.ID] = true
		byID[entry.ID] = entry
		for _, problem := range entryStructureProblems(bank, entry) {
			add("adapter %s: %s", entry.ID, problem)
		}
	}
	validateMappingTarget := func(kind, key, adapterID string) {
		entry, ok := byID[adapterID]
		if !ok {
			add("%s %q points at unknown adapter %q", kind, key, adapterID)
			return
		}
		if entry.Status != BankStatusActive {
			add("%s %q points at adapter %q with status %q (must be active)", kind, key, adapterID, entry.Status)
		}
	}
	for key, value := range bank.Mappings {
		if !bankTagPattern.MatchString(key) || key == bankReservedID {
			add("mapping %q is not a valid task tag", key)
		}
		validateMappingTarget("mapping", key, value)
	}
	for key, value := range bank.Sessions {
		if !bankSessionPattern.MatchString(key) {
			add("session %q is not a valid session id", key)
		}
		validateMappingTarget("session", key, value)
	}
	if bank.Sequence < 0 {
		add("sequence %d is negative", bank.Sequence)
	}
	if bank.MigratedFrom != nil {
		if bank.MigratedFrom.Source != "m21-store-index" {
			add("migratedFrom.source %q is unsupported", bank.MigratedFrom.Source)
		}
		if bank.MigratedFrom.IndexSHA256 != "" && !isSHA256Hex(bank.MigratedFrom.IndexSHA256) {
			add("migratedFrom.indexSha256 is not a SHA-256 hex digest")
		}
	}
	return problems
}

// bankHistoryProblems checks the append-only history against the registry:
// contiguous sequence numbers, event-action shape, and that the latest
// selection event equals the current selection (so hand-edited selection
// cannot silently break rollback).
func bankHistoryProblems(bank *Bank, storeDir string) ([]string, int) {
	events, err := ReadBankHistory(storeDir)
	if err != nil {
		return []string{err.Error()}, 0
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if len(events) != bank.Sequence {
		add("history has %d event(s) but the bank sequence is %d", len(events), bank.Sequence)
	}
	validActions := map[string]bool{"migrate": true, "add": true, "activate": true, "deactivate": true, "rollback": true, "remove": true}
	var lastSelection *BankHistoryEvent
	for index := range events {
		event := &events[index]
		if event.Seq != index+1 {
			add("history event %d has seq %d", index+1, event.Seq)
		}
		if _, err := time.Parse(time.RFC3339, event.At); err != nil {
			add("history event seq %d has an invalid timestamp", event.Seq)
		}
		if strings.TrimSpace(event.Operator) == "" {
			add("history event seq %d has no operator", event.Seq)
		}
		if !validActions[event.Action] {
			add("history event seq %d has unknown action %q", event.Seq, event.Action)
			continue
		}
		switch event.Action {
		case "migrate":
			if event.SelectionBefore != nil || event.SelectionAfter == nil {
				add("history migrate event seq %d must have only selectionAfter", event.Seq)
			}
		case "activate", "deactivate", "rollback":
			if event.SelectionBefore == nil || event.SelectionAfter == nil {
				add("history %s event seq %d must record selectionBefore and selectionAfter", event.Action, event.Seq)
			}
		case "add", "remove":
			if event.SelectionBefore != nil || event.SelectionAfter != nil {
				add("history %s event seq %d must not record a selection change", event.Action, event.Seq)
			}
		}
		if event.SelectionAfter != nil {
			lastSelection = event
		}
	}
	current := selectionFor(bank)
	if lastSelection == nil {
		legacyBaseline := len(events) == 0 && bank.Sequence == 0 && bank.MigratedFrom != nil && bank.MigratedFrom.MigratedAt == ""
		if !legacyBaseline && (len(current.Active) > 0 || len(current.Mappings) > 0 || len(current.Sessions) > 0) {
			add("bank selection is non-empty but history has no selection event")
		}
	} else if !sameSelection(current, *lastSelection.SelectionAfter) {
		add("current selection differs from the last selection event (seq %d); the bank was edited outside `lin adapters bank`", lastSelection.Seq)
	}
	return problems, len(events)
}

// verifyBankEntry performs the full on-disk verification of one entry:
// artifact files, run manifest, eval verdict, artifact manifest, base pin,
// LoRA/data provenance and eval gate consistency.
func verifyBankEntry(storeDir string, bank *Bank, entry *BankAdapter) []string {
	problems := entryStructureProblems(bank, entry)
	if len(problems) > 0 {
		return problems
	}
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	artifactDir, err := resolveStoreRelative(storeDir, entry.Artifact.Path)
	if err != nil {
		return append(problems, err.Error())
	}
	adapterDir := filepath.Join(artifactDir, "adapter")
	for _, item := range []struct{ path, what string }{
		{artifactDir, "artifact directory"},
		{adapterDir, "adapter directory"},
	} {
		info, statErr := os.Lstat(item.path)
		if statErr != nil {
			add("%s is missing: %v", item.what, statErr)
			return problems
		}
		if info.Mode()&os.ModeSymlink != 0 {
			add("%s is a symlink", item.what)
			return problems
		}
		if !info.IsDir() {
			add("%s is not a directory", item.what)
			return problems
		}
	}
	manifestPath := filepath.Join(artifactDir, "manifest.json")
	manifestData, manifestSHA, fileProblems := readVerifiedRegularFile(manifestPath, entry.Artifact.ManifestSHA256, "artifact manifest")
	problems = append(problems, fileProblems...)
	if manifestSHA != "" && manifestSHA != entry.Artifact.ManifestSHA256 {
		add("artifact manifest hash is %s, entry records %s", shortHash(manifestSHA, 12), shortHash(entry.Artifact.ManifestSHA256, 12))
	}
	if len(manifestData) > 0 {
		if entry.Legacy {
			problems = append(problems, verifyLegacyVersionManifest(entry, manifestData)...)
		} else {
			problems = append(problems, verifyBankArtifactManifest(entry, manifestData)...)
		}
	}
	problems = append(problems, verifyArtifactAdapterFiles(entry, artifactDir)...)
	problems = append(problems, verifyArtifactRunManifest(entry, artifactDir)...)
	problems = append(problems, verifyArtifactEvalVerdict(entry, artifactDir)...)
	return problems
}

func readVerifiedRegularFile(path, expectedSHA, what string) ([]byte, string, []string) {
	var problems []string
	info, err := os.Lstat(path)
	if err != nil {
		return nil, "", []string{fmt.Sprintf("%s is missing: %v", what, err)}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, "", []string{fmt.Sprintf("%s is a symlink", what)}
	}
	if !info.Mode().IsRegular() {
		return nil, "", []string{fmt.Sprintf("%s is not a regular file", what)}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", []string{fmt.Sprintf("read %s: %v", what, err)}
	}
	digest := sha256Hex(data)
	if expectedSHA != "" && digest != expectedSHA {
		problems = append(problems, fmt.Sprintf("%s hash mismatch (got %s, expected %s)", what, shortHash(digest, 12), shortHash(expectedSHA, 12)))
	}
	return data, digest, problems
}

func verifyArtifactAdapterFiles(entry *BankAdapter, artifactDir string) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	adapterDir := filepath.Join(artifactDir, "adapter")
	present := map[string]bool{}
	for _, file := range entry.Artifact.Files {
		path := filepath.Join(adapterDir, file.Name)
		info, err := os.Lstat(path)
		if err != nil {
			add("adapter file %s is missing: %v", file.Name, err)
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			add("adapter file %s is a symlink", file.Name)
			continue
		}
		if !info.Mode().IsRegular() {
			add("adapter file %s is not a regular file", file.Name)
			continue
		}
		digest, size, err := sha256File(path)
		if err != nil {
			add("hash adapter file %s: %v", file.Name, err)
			continue
		}
		if digest != file.SHA256 || size != file.Bytes {
			add("adapter file %s hash/size mismatch", file.Name)
			continue
		}
		present[file.Name] = true
	}
	for _, required := range []string{"adapter_config.json", "adapter_model.safetensors", "soup_run.json"} {
		if !present[required] {
			add("required adapter file %s is missing or invalid", required)
		}
	}
	if present["adapter_config.json"] && present["soup_run.json"] {
		problems = append(problems, adapterConfigAndSoupRunProblems(entry, adapterDir)...)
	}
	return problems
}

func verifyArtifactRunManifest(entry *BankAdapter, artifactDir string) []string {
	path := filepath.Join(artifactDir, "run-manifest.json")
	data, digest, problems := readVerifiedRegularFile(path, entry.Hashes.RunManifestSHA256, "run-manifest.json")
	if len(data) == 0 {
		return problems
	}
	if digest != entry.Hashes.RunManifestSHA256 {
		// readVerifiedRegularFile already reports the mismatch; do not parse a
		// file we cannot trust.
		return problems
	}
	var manifest RunManifest
	if err := decodeStrictJSON(data, &manifest); err != nil {
		return append(problems, "run-manifest.json is invalid: "+err.Error())
	}
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if manifest.SchemaVersion != SchemaVersion {
		add("run manifest schemaVersion %d is not supported", manifest.SchemaVersion)
	}
	if manifest.Status != "ok" || manifest.Adapter == nil {
		add("run manifest is not a successful training run (status %q)", manifest.Status)
	}
	if manifest.RunID != entry.Run.RunID {
		add("run manifest runId %q does not match entry %q", manifest.RunID, entry.Run.RunID)
	}
	if manifest.BaseModel != entry.Base.Model || manifest.BaseRevision != entry.Base.Revision {
		add("run manifest base %s @ %s does not match the pinned base", manifest.BaseModel, shortHash(manifest.BaseRevision, 12))
	}
	if manifest.Adapter != nil {
		if manifest.Adapter.BaseModel != entry.Base.Model || manifest.Adapter.BaseRevision != entry.Base.Revision {
			add("run manifest adapter base does not match the pinned base")
		}
		if !sameStringSet(manifest.Adapter.TargetModules, entry.LoRA.TargetModules) {
			add("run manifest adapter target modules do not match the entry")
		}
		if manifest.Adapter.R != entry.Rank || manifest.Adapter.Alpha != entry.LoRA.Alpha || !floatEqual(manifest.Adapter.Dropout, entry.LoRA.Dropout) {
			add("run manifest adapter LoRA config does not match the entry")
		}
		if !sameAdapterFileSets(manifest.Adapter.Files, entry.Artifact.Files) {
			add("run manifest adapter file list does not match the entry artifact files")
		}
	}
	if manifest.SoupRunID != entry.Run.SoupRunID {
		add("run manifest soupRunId %q does not match entry %q", manifest.SoupRunID, entry.Run.SoupRunID)
	}
	if manifest.Profile != entry.Run.Profile || manifest.Mode != entry.Run.Mode || manifest.Hardware != entry.Run.Hardware ||
		manifest.Worker != entry.Run.Worker || manifest.Operator != entry.Run.Operator || manifest.SoupVersion != entry.Run.SoupVersion {
		add("run manifest profile/mode/hardware/worker/operator/soup version do not match the entry")
	}
	if manifest.Seed != entry.Run.Seed || manifest.Epochs != entry.Run.Epochs || manifest.PlannedSteps != entry.Run.PlannedSteps {
		add("run manifest seed/epochs/planned steps do not match the entry")
	}
	if manifest.CreatedAt != entry.Run.CreatedAt || manifest.FinishedAt != entry.Run.FinishedAt {
		add("run manifest timestamps do not match the entry")
	}
	if manifest.ConfigSHA256 != entry.Hashes.ConfigSHA256 || manifest.PlanSHA256 != entry.Hashes.PlanSHA256 {
		add("run manifest config/plan hashes do not match the entry")
	}
	if manifest.DatasetManifestSHA256 != entry.Dataset.ManifestSHA256 || manifest.TrainSHA256 != entry.Dataset.TrainSHA256 ||
		manifest.ValSHA256 != entry.Dataset.ValSHA256 || manifest.SftSHA256 != entry.Dataset.SftSHA256 ||
		manifest.TrainingDataSHA256 != entry.Dataset.SftSHA256 {
		add("run manifest dataset hashes do not match the entry")
	}
	if manifest.Dataset.TrainRows != entry.Dataset.TrainRows || manifest.Dataset.ValRows != entry.Dataset.ValRows {
		add("run manifest dataset row counts do not match the entry")
	}
	if manifest.LoRA.R != entry.LoRA.R || manifest.LoRA.Alpha != entry.LoRA.Alpha || !floatEqual(manifest.LoRA.Dropout, entry.LoRA.Dropout) || !sameStringSet(manifest.LoRA.TargetModules, entry.LoRA.TargetModules) {
		add("run manifest LoRA block does not match the entry")
	}
	var actualSteps *int
	var trainLoss, holdoutLoss *float64
	if manifest.Metrics != nil {
		actualSteps = manifest.Metrics.ActualSteps
		trainLoss = manifest.Metrics.TrainLoss
		holdoutLoss = manifest.Metrics.HoldoutLoss
	}
	if !ptrIntEqual(actualSteps, entry.Run.ActualSteps) || !ptrFloatEqual(trainLoss, entry.Run.TrainLoss) || !ptrFloatEqual(holdoutLoss, entry.Run.HoldoutLoss) {
		add("run manifest metrics do not match the entry")
	}
	if manifest.Adapter != nil {
		byName := adapterFilesByName(manifest.Adapter.Files)
		if model, ok := byName["adapter_model.safetensors"]; !ok || model.SHA256 != entry.Hashes.AdapterModelSHA256 {
			add("run manifest adapter model hash does not match the entry")
		}
		if config, ok := byName["adapter_config.json"]; !ok || config.SHA256 != entry.Hashes.AdapterConfigSHA256 {
			add("run manifest adapter config hash does not match the entry")
		}
		if soupRun, ok := byName["soup_run.json"]; !ok || soupRun.SHA256 != entry.Hashes.SoupRunSHA256 {
			add("run manifest soup run hash does not match the entry")
		}
	}
	return problems
}

func verifyArtifactEvalVerdict(entry *BankAdapter, artifactDir string) []string {
	path := filepath.Join(artifactDir, "eval-verdict.json")
	data, digest, problems := readVerifiedRegularFile(path, entry.Hashes.EvalVerdictSHA256, "eval-verdict.json")
	if len(data) == 0 || digest != entry.Hashes.EvalVerdictSHA256 {
		return problems
	}
	var verdict EvalVerdict
	if err := decodeStrictJSON(data, &verdict); err != nil {
		return append(problems, "eval-verdict.json is invalid: "+err.Error())
	}
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if verdict.SchemaVersion != SchemaVersion {
		add("eval verdict schemaVersion %d is not supported", verdict.SchemaVersion)
	}
	if verdict.Verdict != entry.Eval.Verdict {
		add("eval verdict %q does not match entry eval.verdict %q", verdict.Verdict, entry.Eval.Verdict)
	}
	if verdict.Run.RunID != entry.Run.RunID {
		add("eval verdict runId %q does not match entry %q", verdict.Run.RunID, entry.Run.RunID)
	}
	if verdict.Run.ManifestSHA256 != entry.Hashes.RunManifestSHA256 {
		add("eval verdict run manifest hash does not match the entry")
	}
	if verdict.Run.AdapterModelSHA256 != entry.Hashes.AdapterModelSHA256 {
		add("eval verdict adapter model hash does not match the entry")
	}
	if verdict.Run.BaseModel != entry.Base.Model || verdict.Run.BaseRevision != entry.Base.Revision {
		add("eval verdict base %s @ %s does not match the pinned base", verdict.Run.BaseModel, shortHash(verdict.Run.BaseRevision, 12))
	}
	if verdict.Run.Profile != entry.Run.Profile || verdict.Run.Worker != entry.Run.Worker {
		add("eval verdict run profile/worker do not match the entry")
	}
	if verdict.Exam.Name != entry.Eval.ExamName || verdict.Exam.Version != entry.Eval.ExamVersion {
		add("eval verdict exam name/version do not match the entry")
	}
	if verdict.Exam.SHA256 != entry.Eval.ExamSHA256 || verdict.Exam.CombinedSHA256 != entry.Eval.CombinedExamSHA256 {
		add("eval verdict exam hashes do not match the entry")
	}
	if verdict.Scores.Safety.Passed != entry.Eval.SafetyPassed || verdict.Scores.Safety.Total != entry.Eval.SafetyTotal || !floatEqual(verdict.Scores.Safety.Score, entry.Eval.SafetyScore) ||
		verdict.Scores.M14Core.Passed != entry.Eval.M14Passed || verdict.Scores.M14Core.Total != entry.Eval.M14Total || !floatEqual(verdict.Scores.M14Core.Score, entry.Eval.M14Score) ||
		verdict.Scores.Overall.Passed != entry.Eval.OverallPassed || verdict.Scores.Overall.Total != entry.Eval.OverallTotal || !floatEqual(verdict.Scores.Overall.Score, entry.Eval.OverallScore) {
		add("eval verdict scores do not match the entry")
	}
	if !ptrFloatEqual(verdict.Holdout.Value, entry.Eval.HoldoutLoss) {
		add("eval verdict holdout loss does not match the entry")
	}
	if !sameStringSlice(verdict.Reasons, entry.Eval.Reasons) {
		add("eval verdict reasons do not match the entry")
	}
	if verdict.CompletedAt != entry.Eval.EvaluatedAt {
		add("eval verdict completedAt does not match the entry evaluatedAt")
	}
	return problems
}

func verifyBankArtifactManifest(entry *BankAdapter, data []byte) []string {
	var manifest BankArtifactManifest
	if err := decodeStrictJSON(data, &manifest); err != nil {
		return []string{"artifact manifest.json is invalid: " + err.Error()}
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if manifest.SchemaVersion != BankSchemaVersion || manifest.ManifestVersion != BankManifestVersion {
		add("artifact manifest schema/manifest version (%d/%d) is not supported", manifest.SchemaVersion, manifest.ManifestVersion)
	}
	if manifest.Kind != BankArtifactKind {
		add("artifact manifest kind %q is not %q", manifest.Kind, BankArtifactKind)
	}
	if manifest.Tool != "lin adapters bank add" {
		add("artifact manifest tool %q is unexpected", manifest.Tool)
	}
	if manifest.ID != entry.ID || manifest.Name != entry.Name || manifest.Description != entry.Description || manifest.Domain != entry.Domain || !sameStringSlice(manifest.Domains, entry.Domains) {
		add("artifact manifest identity fields do not match the entry")
	}
	expectedStatus := BankStatusCandidate
	if entry.Eval.Verdict == "FAIL" {
		expectedStatus = BankStatusRejected
	}
	if manifest.StatusAtImport != expectedStatus {
		add("artifact manifest statusAtImport %q does not match the eval outcome", manifest.StatusAtImport)
	}
	if manifest.CreatedAt != entry.CreatedAt || manifest.Operator != entry.Provenance.Operator {
		add("artifact manifest created/operator fields do not match the entry")
	}
	if !sameBase(manifest.Base, entry.Base) {
		add("artifact manifest base does not match the entry")
	}
	if manifest.Method != entry.Method || manifest.Rank != entry.Rank || !sameLoRA(manifest.LoRA, entry.LoRA) {
		add("artifact manifest method/rank/LoRA do not match the entry")
	}
	if manifest.DatasetHash != entry.DatasetHash || !sameBankDataset(manifest.Dataset, entry.Dataset) {
		add("artifact manifest dataset does not match the entry")
	}
	if !sameBankRun(manifest.Run, entry.Run) {
		add("artifact manifest run block does not match the entry")
	}
	if !sameBankEval(manifest.Eval, entry.Eval) {
		add("artifact manifest eval block does not match the entry")
	}
	if !sameAdapterFileSets(manifest.AdapterFiles, entry.Artifact.Files) {
		add("artifact manifest adapter files do not match the entry")
	}
	if manifest.AdapterModelSHA256 != entry.Hashes.AdapterModelSHA256 ||
		manifest.AdapterConfigSHA256 != entry.Hashes.AdapterConfigSHA256 ||
		manifest.SoupRunSHA256 != entry.Hashes.SoupRunSHA256 ||
		manifest.RunManifestSHA256 != entry.Hashes.RunManifestSHA256 ||
		manifest.EvalVerdictSHA256 != entry.Hashes.EvalVerdictSHA256 ||
		manifest.DatasetManifestSHA256 != entry.Hashes.DatasetManifestSHA256 ||
		manifest.SftSHA256 != entry.Hashes.SftSHA256 ||
		manifest.ConfigSHA256 != entry.Hashes.ConfigSHA256 ||
		manifest.PlanSHA256 != entry.Hashes.PlanSHA256 {
		add("artifact manifest hashes do not match the entry")
	}
	return problems
}

func verifyLegacyVersionManifest(entry *BankAdapter, data []byte) []string {
	var manifest StoreVersionManifest
	if err := decodeStrictJSON(data, &manifest); err != nil {
		return []string{"legacy M21 version manifest.json is invalid: " + err.Error()}
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if manifest.SchemaVersion != SchemaVersion {
		add("legacy manifest schemaVersion %d is not supported", manifest.SchemaVersion)
	}
	if manifest.Tool != "lin adapters promote" {
		add("legacy manifest tool %q is unexpected", manifest.Tool)
	}
	if manifest.Version != entry.Provenance.M21Version {
		add("legacy manifest version %q does not match provenance %q", manifest.Version, entry.Provenance.M21Version)
	}
	base := newBankBase(manifest.Adapter.BaseModel, manifest.Adapter.BaseRevision, manifest.Adapter.BaseRevisionSource)
	if !sameBase(base, entry.Base) {
		add("legacy manifest base does not match the entry")
	}
	if !sameLoRA(manifest.Adapter.LoRA, entry.LoRA) || !sameStringSet(manifest.Adapter.TargetModules, entry.LoRA.TargetModules) {
		add("legacy manifest LoRA/targets do not match the entry")
	}
	if manifest.Adapter.SoupRunID != entry.Run.SoupRunID {
		add("legacy manifest soup run id does not match the entry")
	}
	if manifest.Run.RunID != entry.Run.RunID || manifest.Run.ManifestSHA256 != entry.Hashes.RunManifestSHA256 || manifest.Run.AdapterModelSHA256 != entry.Hashes.AdapterModelSHA256 {
		add("legacy manifest run binding does not match the entry")
	}
	if manifest.Run.BaseModel != entry.Base.Model || manifest.Run.BaseRevision != entry.Base.Revision || manifest.Run.Profile != entry.Run.Profile {
		add("legacy manifest run base/profile do not match the entry")
	}
	if manifest.Eval.Verdict != "PASS" || manifest.Eval.Verdict != entry.Eval.Verdict || manifest.Eval.VerdictSHA256 != entry.Hashes.EvalVerdictSHA256 {
		add("legacy manifest eval binding does not match the entry")
	}
	if manifest.Eval.ExamName != entry.Eval.ExamName || manifest.Eval.ExamVersion != entry.Eval.ExamVersion ||
		manifest.Eval.ExamSHA256 != entry.Eval.ExamSHA256 || manifest.Eval.CombinedExamSHA256 != entry.Eval.CombinedExamSHA256 {
		add("legacy manifest exam fields do not match the entry")
	}
	if !floatEqual(manifest.Eval.SafetyScore, entry.Eval.SafetyScore) || !floatEqual(manifest.Eval.M14Score, entry.Eval.M14Score) ||
		!floatEqual(manifest.Eval.OverallScore, entry.Eval.OverallScore) || !ptrFloatEqual(manifest.Eval.HoldoutLoss, entry.Eval.HoldoutLoss) {
		add("legacy manifest eval scores do not match the entry")
	}
	if manifest.Eval.EvalDir != entry.Eval.EvalDir {
		add("legacy manifest eval dir does not match the entry")
	}
	if manifest.Dataset.ManifestSHA256 != entry.Dataset.ManifestSHA256 || manifest.Dataset.TrainSHA256 != entry.Dataset.TrainSHA256 ||
		manifest.Dataset.ValSHA256 != entry.Dataset.ValSHA256 || manifest.Dataset.SftSHA256 != entry.Dataset.SftSHA256 ||
		manifest.Dataset.TrainRows != entry.Dataset.TrainRows || manifest.Dataset.ValRows != entry.Dataset.ValRows {
		add("legacy manifest dataset does not match the entry")
	}
	if manifest.Training.Profile != entry.Run.Profile || manifest.Training.Mode != entry.Run.Mode || manifest.Training.Worker != entry.Run.Worker ||
		manifest.Training.SoupVersion != entry.Run.SoupVersion || manifest.Training.ConfigSHA256 != entry.Hashes.ConfigSHA256 ||
		manifest.Training.PlanSHA256 != entry.Hashes.PlanSHA256 || manifest.Training.Seed != entry.Run.Seed ||
		manifest.Training.Epochs != entry.Run.Epochs || manifest.Training.PlannedSteps != entry.Run.PlannedSteps ||
		!ptrIntEqual(manifest.Training.ActualSteps, entry.Run.ActualSteps) || !ptrFloatEqual(manifest.Training.TrainLoss, entry.Run.TrainLoss) ||
		!ptrFloatEqual(manifest.Training.HoldoutLoss, entry.Run.HoldoutLoss) {
		add("legacy manifest training block does not match the entry")
	}
	if manifest.Operator != entry.Provenance.Operator || manifest.CreatedAt != entry.CreatedAt {
		add("legacy manifest operator/createdAt do not match the entry")
	}
	if !sameAdapterFileSets(manifest.Adapter.Files, entry.Artifact.Files) {
		add("legacy manifest adapter files do not match the entry")
	}
	for _, file := range entry.Artifact.Files {
		if manifest.Files["adapter/"+file.Name] != file.SHA256 {
			add("legacy manifest file map disagrees on adapter/%s", file.Name)
		}
	}
	if manifest.Files["run-manifest.json"] != entry.Hashes.RunManifestSHA256 {
		add("legacy manifest file map disagrees on run-manifest.json")
	}
	if manifest.Files["eval-verdict.json"] != entry.Hashes.EvalVerdictSHA256 {
		add("legacy manifest file map disagrees on eval-verdict.json")
	}
	return problems
}

// VerifyBank verifies the bank registry and every entry (or one `--id`) without
// mutating anything. Integrity problems are returned in the report (the CLI
// exits 3); only load/usage errors are returned as errors.
func VerifyBank(opts BankVerifyOptions) (*BankVerifyReport, error) {
	bank, info, err := LoadBank(opts.StoreDir)
	if err != nil {
		return nil, err
	}
	report := &BankVerifyReport{
		SchemaVersion:     BankSchemaVersion,
		Tool:              "lin adapters bank verify",
		ToolVersion:       ToolVersion,
		Store:             info.StoreDir,
		BankPath:          info.BankPath,
		BankExists:        info.Exists,
		Legacy:            info.Legacy,
		LegacyIndexSHA256: info.IndexSHA256,
		Selection:         selectionFor(bank),
		Sequence:          bank.Sequence,
		VerifiedAt:        nowUTC(opts.Now),
		Entries:           []BankEntryVerification{},
	}
	if !info.Exists && !info.Legacy {
		return nil, journal.Dataf("adapters: no adapter bank or legacy M21 store at %s", info.StoreDir)
	}
	if bank.Base != nil {
		baseCopy := *bank.Base
		report.Base = &baseCopy
	}
	var selected []*BankAdapter
	if strings.TrimSpace(opts.ID) != "" {
		entry, err := findBankEntry(bank, opts.ID)
		if err != nil {
			return nil, err
		}
		selected = append(selected, entry)
	} else {
		for index := range bank.Adapters {
			selected = append(selected, &bank.Adapters[index])
		}
	}
	report.Problems = append(report.Problems, bankStructureProblems(bank)...)
	historyProblems, historyEvents := bankHistoryProblems(bank, info.StoreDir)
	report.Problems = append(report.Problems, historyProblems...)
	report.HistoryEvents = historyEvents
	for _, entry := range selected {
		problems := verifyBankEntry(info.StoreDir, bank, entry)
		baseMatch := bank.Base != nil && sameBase(entry.Base, *bank.Base)
		verification := BankEntryVerification{
			ID:          entry.ID,
			Name:        entry.Name,
			Domain:      entry.Domain,
			Status:      entry.Status,
			EvalVerdict: entry.Eval.Verdict,
			EvalPassed:  entry.Eval.Verdict == "PASS",
			BaseMatch:   baseMatch,
			ArtifactOK:  len(problems) == 0,
			OK:          len(problems) == 0,
			Problems:    problems,
		}
		report.Entries = append(report.Entries, verification)
	}
	report.OK = len(report.Problems) == 0
	for _, entry := range report.Entries {
		if !entry.OK {
			report.OK = false
		}
	}
	return report, nil
}
