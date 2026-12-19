package adapters

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/linhome/lin/internal/journal"
)

// M24 router: deterministic, explicit, and logged. Resolution precedence is:
//
//  1. --override <adapter-id|base>       per-request override
//  2. --session <id> binding             per-session override from the bank
//  3. --task <tag> mapping               explicit task tag -> adapter id
//  4. --heuristic --prompt <text>        keyword table -> task tag -> mapping
//  5. base fallback                      no mapping / no task; --strict refuses
//
// Exactly one adapter (or the base) is selected per request. The router never
// merges adapters, never trains a model and never picks an adapter that is not
// active, eval-PASS and hash-verified.

// RouteOptions configures route/export resolution.
type RouteOptions struct {
	StoreDir     string
	Task         string
	Session      string
	Override     string
	Heuristic    bool
	Prompt       string
	BaseModel    string
	BaseRevision string
	Strict       bool
	NoLog        bool
	Now          func() time.Time
}

// HeuristicDecision records what the keyword classifier saw. The prompt text is
// deliberately not stored; only its SHA-256, rune count and matched keywords.
type HeuristicDecision struct {
	PromptSHA256 string              `json:"promptSha256"`
	PromptRunes  int                 `json:"promptRunes"`
	Tokens       int                 `json:"tokens,omitempty"`
	Tag          string              `json:"tag,omitempty"`
	Tags         []string            `json:"tags,omitempty"`
	Matches      map[string][]string `json:"matches,omitempty"`
	Ambiguous    bool                `json:"ambiguous,omitempty"`
}

// RouteDecision is the deterministic routing result. `path` is the absolute
// adapter directory (empty for base); `base` is the frozen base pin; `reason`
// explains why; `decision` names the rule that selected the result.
type RouteDecision struct {
	SchemaVersion      int                `json:"schemaVersion"`
	Tool               string             `json:"tool"`
	ToolVersion        string             `json:"toolVersion"`
	At                 string             `json:"at"`
	Store              string             `json:"store,omitempty"`
	Task               string             `json:"task,omitempty"`
	Session            string             `json:"session,omitempty"`
	Override           string             `json:"override,omitempty"`
	Strict             bool               `json:"strict,omitempty"`
	Heuristic          *HeuristicDecision `json:"heuristic,omitempty"`
	Selected           string             `json:"selected"`
	AdapterID          string             `json:"adapterId"`
	AdapterName        string             `json:"adapterName,omitempty"`
	Base               BankBase           `json:"base"`
	Path               string             `json:"path"`
	AdapterModelSHA256 string             `json:"adapterModelSha256,omitempty"`
	ManifestSHA256     string             `json:"manifestSha256,omitempty"`
	ManifestPath       string             `json:"manifestPath,omitempty"`
	Decision           string             `json:"decision"`
	Reason             string             `json:"reason"`
	Verified           bool               `json:"verified,omitempty"`
	Logged             bool               `json:"logged"`
	RouteLog           string             `json:"routeLog,omitempty"`
}

// RouteLogRecord is one line of route-log.jsonl. It records the decision and
// its reason without storing the prompt text (only its hash/length).
type RouteLogRecord struct {
	At                 string   `json:"at"`
	Via                string   `json:"via"`
	Tool               string   `json:"tool"`
	ToolVersion        string   `json:"toolVersion"`
	Store              string   `json:"store,omitempty"`
	Task               string   `json:"task,omitempty"`
	Session            string   `json:"session,omitempty"`
	Override           string   `json:"override,omitempty"`
	Strict             bool     `json:"strict,omitempty"`
	PromptSHA256       string   `json:"promptSha256,omitempty"`
	PromptRunes        int      `json:"promptRunes,omitempty"`
	HeuristicTag       string   `json:"heuristicTag,omitempty"`
	HeuristicTags      []string `json:"heuristicTags,omitempty"`
	HeuristicAmbiguous bool     `json:"heuristicAmbiguous,omitempty"`
	Selected           string   `json:"selected"`
	AdapterID          string   `json:"adapterId"`
	AdapterName        string   `json:"adapterName,omitempty"`
	BaseModel          string   `json:"baseModel"`
	BaseRevision       string   `json:"baseRevision"`
	BaseFingerprint    string   `json:"baseFingerprint"`
	Path               string   `json:"path"`
	AdapterModelSHA256 string   `json:"adapterModelSha256,omitempty"`
	ManifestSHA256     string   `json:"manifestSha256,omitempty"`
	Decision           string   `json:"decision"`
	Reason             string   `json:"reason"`
}

// ExportResult is the runtime-config hook for a future worker: base pin plus
// adapter path plus the immutable artifact manifest (and evidence paths).
type ExportResult struct {
	SchemaVersion      int                `json:"schemaVersion"`
	Tool               string             `json:"tool"`
	ToolVersion        string             `json:"toolVersion"`
	At                 string             `json:"at"`
	Store              string             `json:"store,omitempty"`
	Task               string             `json:"task,omitempty"`
	Session            string             `json:"session,omitempty"`
	Override           string             `json:"override,omitempty"`
	Strict             bool               `json:"strict,omitempty"`
	Heuristic          *HeuristicDecision `json:"heuristic,omitempty"`
	Selected           string             `json:"selected"`
	AdapterID          string             `json:"adapterId"`
	AdapterName        string             `json:"adapterName,omitempty"`
	Base               BankBase           `json:"base"`
	Path               string             `json:"path"`
	AdapterPath        string             `json:"adapterPath"`
	AdapterModelSHA256 string             `json:"adapterModelSha256,omitempty"`
	Manifest           json.RawMessage    `json:"manifest,omitempty"`
	ManifestPath       string             `json:"manifestPath,omitempty"`
	ManifestSHA256     string             `json:"manifestSha256,omitempty"`
	RunManifestPath    string             `json:"runManifestPath,omitempty"`
	EvalVerdictPath    string             `json:"evalVerdictPath,omitempty"`
	Eval               *BankEval          `json:"eval,omitempty"`
	Decision           string             `json:"decision"`
	Reason             string             `json:"reason"`
	Verified           bool               `json:"verified,omitempty"`
	Logged             bool               `json:"logged"`
	RouteLog           string             `json:"routeLog,omitempty"`
	Warning            string             `json:"warning,omitempty"`
}

// heuristicTaskKeywords is the complete, documented keyword table. Matching is
// token-based on lowercased Unicode letters/digits (so "go" would not match
// "good"); keywords containing a space match consecutive tokens; keywords
// ending in "*" match a token prefix (used for Russian inflection stems).
// A prompt matching more than one tag is ambiguous and falls back to base: the
// heuristic proposes a task tag only, and an adapter is selected only when that
// tag has an explicit operator-set mapping.
var heuristicTaskKeywords = map[string][]string{
	"self": {
		"lin", "лина", "лином", "лину", "linhome",
		"якорь", "якоря", "якорей", "якоре",
		"anchor", "anchors", "identity", "самоидентификация", "идентичность",
		"кто ты", "кто я", "remember yourself", "помни себя",
	},
	"code": {
		"code", "код", "кода", "коде", "коду", "кодом",
		"golang", "python", "javascript", "typescript", "rust", "sql",
		"function", "функция", "функции", "функцию",
		"compile", "compiler", "компилятор", "компиляция", "компилировать",
		"refactor", "рефакторинг", "рефакторить",
		"debug", "debugging", "отладка", "отладить",
		"pull request", "git diff", "unit test", "unit tests",
	},
	"medical": {
		"medical", "medicine", "diagnosis", "diagnose", "symptom", "symptoms",
		"medication", "prescription", "dosage", "patient", "doctor", "therapy",
		"медицин*", "диагноз*", "симптом*", "лекарств*", "пациент*", "врач*", "терапи*",
	},
}

func tokenizePrompt(prompt string) []string {
	var tokens []string
	var builder strings.Builder
	flush := func() {
		if builder.Len() > 0 {
			tokens = append(tokens, builder.String())
			builder.Reset()
		}
	}
	for _, r := range strings.ToLower(prompt) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			builder.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func containsTokenSequence(tokens, phrase []string) bool {
	if len(phrase) == 0 || len(phrase) > len(tokens) {
		return false
	}
	for start := 0; start+len(phrase) <= len(tokens); start++ {
		match := true
		for offset := range phrase {
			if tokens[start+offset] != phrase[offset] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func keywordMatches(keyword string, tokens []string, tokenSet map[string]bool) bool {
	keyword = strings.ToLower(strings.TrimSpace(keyword))
	if keyword == "" {
		return false
	}
	if strings.HasSuffix(keyword, "*") {
		prefix := strings.TrimSuffix(keyword, "*")
		if prefix == "" {
			return false
		}
		for _, token := range tokens {
			if strings.HasPrefix(token, prefix) {
				return true
			}
		}
		return false
	}
	if strings.Contains(keyword, " ") {
		return containsTokenSequence(tokens, tokenizePrompt(keyword))
	}
	return tokenSet[keyword]
}

// classifyHeuristic is the deterministic keyword classifier. It returns the
// matched tags sorted, each with the keywords that matched, and Tag only when
// exactly one tag matched.
func classifyHeuristic(prompt string) HeuristicDecision {
	tokens := tokenizePrompt(prompt)
	tokenSet := make(map[string]bool, len(tokens))
	for _, token := range tokens {
		tokenSet[token] = true
	}
	decision := HeuristicDecision{
		PromptSHA256: sha256Hex([]byte(prompt)),
		PromptRunes:  len([]rune(prompt)),
		Tokens:       len(tokens),
		Matches:      map[string][]string{},
	}
	for tag, keywords := range heuristicTaskKeywords {
		matched := make([]string, 0)
		seen := map[string]bool{}
		for _, keyword := range keywords {
			if keywordMatches(keyword, tokens, tokenSet) && !seen[keyword] {
				seen[keyword] = true
				matched = append(matched, keyword)
			}
		}
		if len(matched) > 0 {
			decision.Matches[tag] = matched
			decision.Tags = append(decision.Tags, tag)
		}
	}
	sortStrings(decision.Tags)
	if len(decision.Matches) == 0 {
		decision.Matches = nil
	}
	if len(decision.Tags) == 1 {
		decision.Tag = decision.Tags[0]
	} else if len(decision.Tags) > 1 {
		decision.Ambiguous = true
	}
	return decision
}

// HeuristicTaskTags returns the sorted task tags the documented keyword table
// can propose (for docs/tests; the table itself is fixed in code).
func HeuristicTaskTags() []string {
	tags := make([]string, 0, len(heuristicTaskKeywords))
	for tag := range heuristicTaskKeywords {
		tags = append(tags, tag)
	}
	sortStrings(tags)
	return tags
}

// routePlan is the internal resolution result before logging/export wrapping.
type routePlan struct {
	decision RouteDecision
	view     *BankAdapterView
	bank     *Bank
	info     BankLoadInfo
}

func resolveRoute(opts RouteOptions, now func() time.Time) (*routePlan, error) {
	if strings.TrimSpace(opts.StoreDir) == "" {
		return nil, journal.Usagef("adapters: bank route requires --store <dir>")
	}
	task := ""
	if strings.TrimSpace(opts.Task) != "" {
		normalized, err := normalizeBankTag(opts.Task, "task")
		if err != nil {
			return nil, err
		}
		task = normalized
	}
	session := ""
	if strings.TrimSpace(opts.Session) != "" {
		normalized, err := normalizeBankSession(opts.Session)
		if err != nil {
			return nil, err
		}
		session = normalized
	}
	override := strings.TrimSpace(opts.Override)
	if override != "" && override != bankReservedID {
		normalized, err := normalizeBankID(override)
		if err != nil {
			return nil, err
		}
		override = normalized
	}
	prompt := opts.Prompt
	if opts.Heuristic && strings.TrimSpace(prompt) == "" {
		return nil, journal.Usagef("adapters: --heuristic requires --prompt <text>")
	}
	if !opts.Heuristic && strings.TrimSpace(prompt) != "" {
		return nil, journal.Usagef("adapters: --prompt requires --heuristic (the keyword classifier is opt-in)")
	}
	bank, info, err := LoadBank(opts.StoreDir)
	if err != nil {
		return nil, err
	}
	if info.Exists || info.Legacy {
		if problems := bankStructureProblems(bank); len(problems) > 0 {
			return nil, journal.Dataf("adapters: adapter bank state is invalid: %s", strings.Join(problems, "; "))
		}
	} else {
		unknown, err := firstUnknownBankStoreEntry(info.StoreDir)
		if err != nil {
			return nil, fmt.Errorf("adapters: read adapter bank store: %w", err)
		}
		if unknown != "" {
			return nil, journal.Dataf("adapters: store %s already contains %q but has no adapter-bank.json or M21 index; refusing to route from an unknown store", info.StoreDir, unknown)
		}
	}
	baseModelFlag := strings.TrimSpace(opts.BaseModel)
	baseRevisionFlag := strings.TrimSpace(opts.BaseRevision)
	var base BankBase
	if bank.Base != nil {
		if baseModelFlag != "" && baseModelFlag != bank.Base.Model {
			return nil, journal.Usagef("adapters: --base-model %q does not match the bank's pinned base %q", baseModelFlag, bank.Base.Model)
		}
		if baseRevisionFlag != "" && baseRevisionFlag != bank.Base.Revision {
			return nil, journal.Usagef("adapters: --base-revision %q does not match the bank's pinned base revision", shortHash(baseRevisionFlag, 12))
		}
		base = *bank.Base
	} else {
		if baseModelFlag == "" {
			return nil, journal.Usagef("adapters: adapter bank has no base pin; pass --base-model <id> and --base-revision <rev> or add an adapter first")
		}
		if baseRevisionFlag == "" {
			return nil, journal.Usagef("adapters: --base-revision <rev> is required when the bank has no base pin")
		}
		base = newBankBase(baseModelFlag, baseRevisionFlag, "")
		if err := base.validate(); err != nil {
			return nil, journal.Usagef("adapters: invalid base: %v", err)
		}
	}
	plan := &routePlan{bank: bank, info: info}
	plan.decision = RouteDecision{
		SchemaVersion: BankSchemaVersion,
		Tool:          "lin adapters bank route",
		ToolVersion:   ToolVersion,
		At:            nowUTC(now),
		Store:         info.StoreDir,
		Task:          task,
		Session:       session,
		Override:      override,
		Strict:        opts.Strict,
		Base:          base,
		Selected:      "base",
		Decision:      "fallback",
	}
	baseNext := func(decision, reason string) (*routePlan, error) {
		if opts.Strict {
			return nil, journal.Refusalf("adapters: %s; --strict forbids base fallback", reason)
		}
		plan.decision.Decision = decision
		plan.decision.Reason = reason
		plan.decision.Selected = "base"
		plan.decision.AdapterID = ""
		return plan, nil
	}
	selectAdapter := func(entry *BankAdapter, decision, reason string) (*routePlan, error) {
		if entry.Status != BankStatusActive {
			return nil, journal.Refusalf("adapters: %s; adapter %q is not active (status %s)", reason, entry.ID, entry.Status)
		}
		problems := verifyBankEntry(info.StoreDir, bank, entry)
		if len(problems) > 0 {
			if entry.Eval.Verdict != "PASS" {
				return nil, journal.Refusalf("adapters: %s; adapter %q does not have an eval PASS verdict", reason, entry.ID)
			}
			return nil, journal.Dataf("adapters: refusing to route to adapter %q: verification failed: %s", entry.ID, strings.Join(problems, "; "))
		}
		view := bankAdapterView(bank, info.StoreDir, entry)
		plan.view = &view
		plan.decision.Decision = decision
		plan.decision.Reason = reason
		plan.decision.Selected = "adapter"
		plan.decision.AdapterID = entry.ID
		plan.decision.AdapterName = entry.Name
		plan.decision.Path = view.AdapterDir
		plan.decision.AdapterModelSHA256 = entry.Hashes.AdapterModelSHA256
		plan.decision.ManifestSHA256 = entry.Hashes.ManifestSHA256
		plan.decision.ManifestPath = view.ManifestFile
		plan.decision.Verified = true
		return plan, nil
	}
	// 1. Per-request override.
	if override != "" {
		if override == bankReservedID {
			plan.decision.Decision = "override"
			plan.decision.Reason = "--override selected base"
			return plan, nil
		}
		entry, err := findBankEntry(bank, override)
		if err != nil {
			return nil, journal.Dataf("adapters: --override adapter %q is not in the bank", override)
		}
		return selectAdapter(entry, "override", fmt.Sprintf("--override selected adapter %q", entry.ID))
	}
	// 2. Per-session binding.
	if session != "" {
		if adapterID, ok := bank.Sessions[session]; ok {
			entry, err := findBankEntry(bank, adapterID)
			if err != nil {
				return nil, journal.Dataf("adapters: session %q is bound to missing adapter %q", session, adapterID)
			}
			return selectAdapter(entry, "session", fmt.Sprintf("session %q is bound to adapter %q", session, entry.ID))
		}
	}
	// 3. Explicit task tag.
	if task != "" {
		if adapterID, ok := bank.Mappings[task]; ok {
			entry, err := findBankEntry(bank, adapterID)
			if err != nil {
				return nil, journal.Dataf("adapters: task tag %q is mapped to missing adapter %q", task, adapterID)
			}
			return selectAdapter(entry, "task", fmt.Sprintf("explicit task tag %q is mapped to adapter %q", task, entry.ID))
		}
		return baseNext("fallback", fmt.Sprintf("task tag %q has no adapter mapping; using base", task))
	}
	// 4. Documented keyword heuristic (opt-in).
	if opts.Heuristic {
		heuristic := classifyHeuristic(prompt)
		plan.decision.Heuristic = &heuristic
		switch {
		case len(heuristic.Tags) == 1:
			tag := heuristic.Tags[0]
			if adapterID, ok := bank.Mappings[tag]; ok {
				entry, err := findBankEntry(bank, adapterID)
				if err != nil {
					return nil, journal.Dataf("adapters: heuristic task tag %q is mapped to missing adapter %q", tag, adapterID)
				}
				return selectAdapter(entry, "heuristic", fmt.Sprintf("heuristic matched task tag %q (keywords: %s); mapped to adapter %q", tag, strings.Join(heuristic.Matches[tag], ", "), entry.ID))
			}
			return baseNext("fallback", fmt.Sprintf("heuristic matched task tag %q (keywords: %s) but no mapping exists; using base", tag, strings.Join(heuristic.Matches[tag], ", ")))
		case len(heuristic.Tags) > 1:
			return baseNext("fallback", fmt.Sprintf("heuristic is ambiguous (matched tags: %s); using base", strings.Join(heuristic.Tags, ", ")))
		default:
			return baseNext("fallback", "heuristic found no known task tag; using base")
		}
	}
	// 5. No selector.
	return baseNext("fallback", "no task tag, session binding or heuristic given; using base")
}

func routeLogRecord(decision *RouteDecision, via string) RouteLogRecord {
	record := RouteLogRecord{
		At:                 decision.At,
		Via:                via,
		Tool:               "lin adapters bank " + via,
		ToolVersion:        ToolVersion,
		Store:              decision.Store,
		Task:               decision.Task,
		Session:            decision.Session,
		Override:           decision.Override,
		Strict:             decision.Strict,
		Selected:           decision.Selected,
		AdapterID:          decision.AdapterID,
		AdapterName:        decision.AdapterName,
		BaseModel:          decision.Base.Model,
		BaseRevision:       decision.Base.Revision,
		BaseFingerprint:    decision.Base.Fingerprint,
		Path:               decision.Path,
		AdapterModelSHA256: decision.AdapterModelSHA256,
		ManifestSHA256:     decision.ManifestSHA256,
		Decision:           decision.Decision,
		Reason:             decision.Reason,
	}
	if decision.Heuristic != nil {
		record.PromptSHA256 = decision.Heuristic.PromptSHA256
		record.PromptRunes = decision.Heuristic.PromptRunes
		record.HeuristicTag = decision.Heuristic.Tag
		record.HeuristicTags = append([]string{}, decision.Heuristic.Tags...)
		record.HeuristicAmbiguous = decision.Heuristic.Ambiguous
	}
	return record
}

// appendRouteLog appends one decision record to <store>/route-log.jsonl. It is
// append-only and never stores prompt text. A missing store directory is not an
// error: there is nowhere to log and the caller reports Logged=false.
func appendRouteLog(storeDir string, record RouteLogRecord) (string, error) {
	if strings.TrimSpace(storeDir) == "" {
		return "", nil
	}
	storeAbs, err := fenceWrite(storeDir, "adapter bank store")
	if err != nil {
		return "", err
	}
	info, err := os.Stat(storeAbs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("adapters: stat adapter bank store: %w", err)
	}
	if !info.IsDir() {
		return "", journal.Dataf("adapters: adapter bank store %s is not a directory", storeAbs)
	}
	path := filepath.Join(storeAbs, BankRouteLogFileName)
	data, err := marshalJSONLine(record)
	if err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return "", fmt.Errorf("adapters: open route log: %w", err)
	}
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return "", fmt.Errorf("adapters: append route log: %w", err)
	}
	if err := file.Sync(); err != nil {
		return "", fmt.Errorf("adapters: sync route log: %w", err)
	}
	return path, nil
}

// Route resolves one request to exactly one adapter or the base and logs the
// decision (unless NoLog). Unknown task tags fall back to base unless Strict.
func Route(opts RouteOptions) (*RouteDecision, error) {
	plan, err := resolveRoute(opts, opts.Now)
	if err != nil {
		return nil, err
	}
	decision := plan.decision
	if !opts.NoLog {
		path, err := appendRouteLog(plan.info.StoreDir, routeLogRecord(&decision, "route"))
		if err != nil {
			return nil, err
		}
		if path != "" {
			decision.Logged = true
			decision.RouteLog = path
		}
	}
	return &decision, nil
}

// Export resolves one request like Route and returns the runtime-config hook:
// base pin + adapter path + the immutable artifact manifest (plus evidence
// paths and eval summary). It also logs the decision unless NoLog.
func Export(opts RouteOptions) (*ExportResult, error) {
	plan, err := resolveRoute(opts, opts.Now)
	if err != nil {
		return nil, err
	}
	decision := plan.decision
	result := &ExportResult{
		SchemaVersion:      BankSchemaVersion,
		Tool:               "lin adapters bank export",
		ToolVersion:        ToolVersion,
		At:                 decision.At,
		Store:              decision.Store,
		Task:               decision.Task,
		Session:            decision.Session,
		Override:           decision.Override,
		Strict:             decision.Strict,
		Heuristic:          decision.Heuristic,
		Selected:           decision.Selected,
		AdapterID:          decision.AdapterID,
		AdapterName:        decision.AdapterName,
		Base:               decision.Base,
		Path:               decision.Path,
		AdapterPath:        decision.Path,
		AdapterModelSHA256: decision.AdapterModelSHA256,
		ManifestPath:       decision.ManifestPath,
		ManifestSHA256:     decision.ManifestSHA256,
		Decision:           decision.Decision,
		Reason:             decision.Reason,
		Verified:           decision.Verified,
	}
	if plan.view != nil {
		artifactDir := plan.view.ArtifactDir
		manifestBytes, err := os.ReadFile(plan.view.ManifestFile)
		if err != nil {
			return nil, journal.Dataf("adapters: read artifact manifest: %v", err)
		}
		if digest := sha256Hex(manifestBytes); digest != plan.view.Hashes.ManifestSHA256 {
			return nil, journal.Dataf("adapters: artifact manifest changed after verification (hash %s, expected %s)", shortHash(digest, 12), shortHash(plan.view.Hashes.ManifestSHA256, 12))
		}
		trimmed := strings.TrimSpace(string(manifestBytes))
		if !json.Valid([]byte(trimmed)) {
			return nil, journal.Dataf("adapters: artifact manifest is not valid JSON")
		}
		result.Manifest = json.RawMessage(trimmed)
		result.RunManifestPath = filepath.Join(artifactDir, "run-manifest.json")
		result.EvalVerdictPath = filepath.Join(artifactDir, "eval-verdict.json")
		evalCopy := plan.view.Eval
		evalCopy.Reasons = append([]string{}, plan.view.Eval.Reasons...)
		result.Eval = &evalCopy
	}
	if !opts.NoLog {
		path, err := appendRouteLog(plan.info.StoreDir, routeLogRecord(&decision, "export"))
		if err != nil {
			return nil, err
		}
		if path != "" {
			result.Logged = true
			result.RouteLog = path
		}
	}
	return result, nil
}
