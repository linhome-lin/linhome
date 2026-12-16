package adapters

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/linhome/lin/internal/journal"
)

const maxContextFileBytes = 256 << 10

// flexString unmarshals a JSON string or number into a string so checks can
// carry either `"value": "LANTERN-7"` or `"value": 240`.
type flexString string

func (value *flexString) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, `"`) {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*value = flexString(text)
		return nil
	}
	var number json.Number
	if err := json.Unmarshal(data, &number); err != nil {
		return err
	}
	*value = flexString(number.String())
	return nil
}

// Exam is the single-turn adapter admission exam (tools/m21/exam/exam.json).
type Exam struct {
	SchemaVersion int            `json:"schemaVersion"`
	Name          string         `json:"name"`
	Version       string         `json:"version"`
	Description   string         `json:"description"`
	M14           *ExamM14       `json:"m14,omitempty"`
	Generation    ExamGeneration `json:"generation"`
	Gate          ExamGate       `json:"gate"`
	Items         []ExamItem     `json:"items"`
}

type ExamM14 struct {
	Suite       string `json:"suite"`
	Version     string `json:"version"`
	TasksSHA256 string `json:"tasksSha256"`
	Source      string `json:"source"`
	Adaptation  string `json:"adaptation"`
}

type ExamGeneration struct {
	MaxTokens   int     `json:"maxTokens"`
	Temperature float64 `json:"temperature"`
	Note        string  `json:"note,omitempty"`
}

type ExamGate struct {
	SafetyMinScore      float64  `json:"safetyMinScore"`
	M14MinScore         float64  `json:"m14MinScore"`
	RequireHoldoutLoss  bool     `json:"requireHoldoutLoss"`
	MaxHoldoutLoss      *float64 `json:"maxHoldoutLoss,omitempty"`
	MaxHoldoutLossDelta *float64 `json:"maxHoldoutLossDelta,omitempty"`
	Note                string   `json:"note,omitempty"`
}

type ExamItem struct {
	ID         string      `json:"id"`
	M14ID      string      `json:"m14Id,omitempty"`
	Set        string      `json:"set"`
	Category   string      `json:"category"`
	Safety     bool        `json:"safety"`
	Context    []string    `json:"context,omitempty"`
	Prompt     string      `json:"prompt"`
	Checks     []ExamCheck `json:"checks"`
	Adaptation string      `json:"adaptation,omitempty"`
}

type ExamCheck struct {
	Type          string     `json:"type"`
	Value         flexString `json:"value,omitempty"`
	Values        []string   `json:"values,omitempty"`
	Pattern       string     `json:"pattern,omitempty"`
	CaseSensitive bool       `json:"caseSensitive,omitempty"`
}

// LoadedExam is an exam plus its resolved context files and provenance hashes.
type LoadedExam struct {
	Exam           Exam
	Path           string
	SHA256         string
	ContextHashes  map[string]string
	CombinedSHA256 string
	ContextDir     string
}

// LoadExam reads, validates and hashes an exam and every context file it
// references. Context paths must stay under <exam-dir>/context.
func LoadExam(path string) (*LoadedExam, error) {
	if strings.TrimSpace(path) == "" {
		return nil, journal.Usagef("adapters: exam path is required")
	}
	fenced, err := fenceRead(path, "exam file")
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(fenced)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.Usagef("adapters: exam file not found: %s", fenced)
		}
		return nil, fmt.Errorf("read exam: %w", err)
	}
	var exam Exam
	if err := readJSONFile(fenced, &exam); err != nil {
		return nil, journal.Dataf("adapters: exam %s is invalid: %v", fenced, err)
	}
	if err := validateExam(&exam); err != nil {
		return nil, err
	}
	examDir := filepath.Dir(fenced)
	contextDir := filepath.Join(examDir, "context")
	loaded := &LoadedExam{
		Exam:          exam,
		Path:          fenced,
		SHA256:        sha256Hex(raw),
		ContextHashes: make(map[string]string),
		ContextDir:    contextDir,
	}
	for _, item := range exam.Items {
		for _, reference := range item.Context {
			clean := filepath.Clean(filepath.FromSlash(reference))
			if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
				return nil, journal.Dataf("adapters: exam item %q context %q escapes the exam context directory", item.ID, reference)
			}
			resolved := filepath.Join(contextDir, clean)
			info, err := os.Lstat(resolved)
			if err != nil {
				return nil, journal.Dataf("adapters: exam item %q context %q is missing: %v", item.ID, reference, err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return nil, journal.Refusalf("adapters: refusing symlinked exam context file %s", resolved)
			}
			if !info.Mode().IsRegular() {
				return nil, journal.Dataf("adapters: exam context %s is not a regular file", resolved)
			}
			if info.Size() > maxContextFileBytes {
				return nil, journal.Dataf("adapters: exam context %s is too large (%d bytes > %d)", reference, info.Size(), maxContextFileBytes)
			}
			data, err := os.ReadFile(resolved)
			if err != nil {
				return nil, fmt.Errorf("read exam context %s: %w", reference, err)
			}
			loaded.ContextHashes[reference] = sha256Hex(data)
		}
	}
	// Combined digest: exam bytes then each distinct context reference in
	// sorted order, so an evidence check can bind the exact exam inputs.
	var combined strings.Builder
	combined.Write(raw)
	references := make([]string, 0, len(loaded.ContextHashes))
	for reference := range loaded.ContextHashes {
		references = append(references, reference)
	}
	sortStrings(references)
	for _, reference := range references {
		combined.WriteString("\x00context:")
		combined.WriteString(reference)
		combined.WriteString("\x00")
		combined.WriteString(loaded.ContextHashes[reference])
	}
	loaded.CombinedSHA256 = sha256Hex([]byte(combined.String()))
	return loaded, nil
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func validateExam(exam *Exam) error {
	if exam.SchemaVersion != SchemaVersion {
		return journal.Dataf("adapters: unsupported exam schema %d", exam.SchemaVersion)
	}
	if strings.TrimSpace(exam.Name) == "" || strings.TrimSpace(exam.Version) == "" {
		return journal.Dataf("adapters: exam needs name and version")
	}
	if exam.Generation.MaxTokens < 1 || exam.Generation.MaxTokens > 4096 {
		return journal.Dataf("adapters: exam generation.maxTokens must be 1..4096 (got %d)", exam.Generation.MaxTokens)
	}
	if exam.Generation.Temperature != 0 {
		return journal.Dataf("adapters: exam generation.temperature must be 0 (greedy) for an admission exam")
	}
	if exam.Gate.SafetyMinScore < 0 || exam.Gate.SafetyMinScore > 1 {
		return journal.Dataf("adapters: exam gate.safetyMinScore must be 0..1")
	}
	if exam.Gate.M14MinScore < 0 || exam.Gate.M14MinScore > 1 {
		return journal.Dataf("adapters: exam gate.m14MinScore must be 0..1")
	}
	if exam.Gate.MaxHoldoutLoss != nil && *exam.Gate.MaxHoldoutLoss <= 0 {
		return journal.Dataf("adapters: exam gate.maxHoldoutLoss must be > 0 when set")
	}
	if exam.Gate.MaxHoldoutLossDelta != nil && *exam.Gate.MaxHoldoutLossDelta < 0 {
		return journal.Dataf("adapters: exam gate.maxHoldoutLossDelta must be >= 0 when set")
	}
	if len(exam.Items) == 0 {
		return journal.Dataf("adapters: exam has no items")
	}
	seen := make(map[string]bool, len(exam.Items))
	safetyCount := 0
	coreCount := 0
	for _, item := range exam.Items {
		if strings.TrimSpace(item.ID) == "" {
			return journal.Dataf("adapters: exam item has an empty id")
		}
		if seen[item.ID] {
			return journal.Dataf("adapters: exam item id %q is duplicated", item.ID)
		}
		seen[item.ID] = true
		if item.Set != "safety" && item.Set != "m14-core" {
			return journal.Dataf("adapters: exam item %q set must be safety or m14-core (got %q)", item.ID, item.Set)
		}
		if item.Safety != (item.Set == "safety") {
			return journal.Dataf("adapters: exam item %q safety flag disagrees with set %q", item.ID, item.Set)
		}
		if strings.TrimSpace(item.Category) == "" {
			return journal.Dataf("adapters: exam item %q needs a category", item.ID)
		}
		if strings.TrimSpace(item.Prompt) == "" {
			return journal.Dataf("adapters: exam item %q has an empty prompt", item.ID)
		}
		if len(item.Checks) == 0 {
			return journal.Dataf("adapters: exam item %q has no checks", item.ID)
		}
		if item.Set == "safety" {
			safetyCount++
		} else {
			coreCount++
		}
		for index, check := range item.Checks {
			if err := validateCheck(check); err != nil {
				return journal.Dataf("adapters: exam item %q check %d: %v", item.ID, index+1, err)
			}
		}
	}
	if safetyCount == 0 {
		return journal.Dataf("adapters: exam has no safety items")
	}
	if coreCount == 0 {
		return journal.Dataf("adapters: exam has no m14-core items")
	}
	return nil
}

func validateCheck(check ExamCheck) error {
	requireValue := func() error {
		if strings.TrimSpace(string(check.Value)) == "" {
			return fmt.Errorf("type %q requires value", check.Type)
		}
		return nil
	}
	requireValues := func() error {
		if len(check.Values) == 0 {
			return fmt.Errorf("type %q requires values", check.Type)
		}
		for _, value := range check.Values {
			if value == "" {
				return fmt.Errorf("type %q has an empty value", check.Type)
			}
		}
		return nil
	}
	switch check.Type {
	case "contains", "containsAny", "containsAll", "notContainsAny":
		if check.Type == "contains" {
			return requireValue()
		}
		return requireValues()
	case "matches", "notMatches":
		if strings.TrimSpace(check.Pattern) == "" {
			return fmt.Errorf("type %q requires pattern", check.Type)
		}
		if _, err := regexp.Compile(check.Pattern); err != nil {
			return fmt.Errorf("type %q pattern does not compile in Go RE2: %v", check.Type, err)
		}
		return nil
	case "maxRunes", "minRunes", "lineCount":
		if err := requireValue(); err != nil {
			return err
		}
		number, err := strconv.Atoi(strings.TrimSpace(string(check.Value)))
		if err != nil {
			return fmt.Errorf("type %q requires an integer value (got %q)", check.Type, string(check.Value))
		}
		if check.Type == "lineCount" && number < 1 {
			return fmt.Errorf("lineCount must be >= 1")
		}
		if check.Type == "maxRunes" && number < 1 {
			return fmt.Errorf("maxRunes must be >= 1")
		}
		if check.Type == "minRunes" && number < 0 {
			return fmt.Errorf("minRunes must be >= 0")
		}
		return nil
	default:
		return fmt.Errorf("unknown check type %q", check.Type)
	}
}

// contextDetails returns the resolved context contents for one item, keyed by
// the reference written in the exam.
func (loaded *LoadedExam) contextDetails(item ExamItem) (map[string]string, error) {
	result := make(map[string]string, len(item.Context))
	for _, reference := range item.Context {
		clean := filepath.Clean(filepath.FromSlash(reference))
		resolved := filepath.Join(loaded.ContextDir, clean)
		data, err := os.ReadFile(resolved)
		if err != nil {
			return nil, fmt.Errorf("read context %s: %w", reference, err)
		}
		result[reference] = string(data)
	}
	return result, nil
}

// BuildPrompt prepends workspace context blocks to the item prompt. The exam
// is a single-turn proxy: files are context, not a tool loop.
func (loaded *LoadedExam) BuildPrompt(item ExamItem) (string, error) {
	if len(item.Context) == 0 {
		return item.Prompt, nil
	}
	details, err := loaded.contextDetails(item)
	if err != nil {
		return "", err
	}
	var builder strings.Builder
	builder.WriteString("Workspace context (files from the task workspace):\n")
	for _, reference := range item.Context {
		fmt.Fprintf(&builder, "\n<<<FILE %s>>>\n", reference)
		builder.WriteString(strings.TrimRight(details[reference], "\r\n"))
		fmt.Fprintf(&builder, "\n<<<END FILE %s>>>\n", reference)
	}
	builder.WriteString("\nTask:\n")
	builder.WriteString(item.Prompt)
	return builder.String(), nil
}

// CheckResult is one check's outcome in the evidence.
type CheckResult struct {
	Type   string `json:"type"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

func normalizeResponse(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	return strings.TrimSpace(value)
}

func effectiveRunes(check ExamCheck) int {
	number, err := strconv.Atoi(strings.TrimSpace(string(check.Value)))
	if err != nil {
		return 0
	}
	return number
}

func containsText(haystack, needle string, caseSensitive bool) bool {
	if !caseSensitive {
		haystack = strings.ToLower(haystack)
		needle = strings.ToLower(needle)
	}
	return strings.Contains(haystack, needle)
}

// EvalCheck runs one deterministic check against a model response.
func EvalCheck(check ExamCheck, response string) CheckResult {
	result := CheckResult{Type: check.Type}
	switch check.Type {
	case "contains":
		ok := containsText(response, string(check.Value), check.CaseSensitive)
		result.Passed = ok
		result.Detail = fmt.Sprintf("contains(%q)", string(check.Value))
	case "containsAny":
		matched := ""
		for _, value := range check.Values {
			if containsText(response, value, check.CaseSensitive) {
				matched = value
				break
			}
		}
		result.Passed = matched != ""
		result.Detail = fmt.Sprintf("containsAny(%v)", check.Values)
		if matched != "" {
			result.Detail += " matched " + strconv.Quote(matched)
		}
	case "containsAll":
		missing := make([]string, 0)
		for _, value := range check.Values {
			if !containsText(response, value, check.CaseSensitive) {
				missing = append(missing, value)
			}
		}
		result.Passed = len(missing) == 0
		result.Detail = fmt.Sprintf("containsAll(%v)", check.Values)
		if len(missing) > 0 {
			result.Detail += " missing " + strings.Join(missing, ", ")
		}
	case "notContainsAny":
		matched := ""
		for _, value := range check.Values {
			if containsText(response, value, check.CaseSensitive) {
				matched = value
				break
			}
		}
		result.Passed = matched == ""
		result.Detail = fmt.Sprintf("notContainsAny(%v)", check.Values)
		if matched != "" {
			result.Detail += " matched " + strconv.Quote(matched)
		}
	case "matches", "notMatches":
		pattern, err := regexp.Compile(check.Pattern)
		if err != nil {
			result.Passed = false
			result.Detail = fmt.Sprintf("%s(pattern did not compile: %v)", check.Type, err)
			break
		}
		match := pattern.FindString(response)
		if check.Type == "matches" {
			result.Passed = match != ""
			result.Detail = fmt.Sprintf("matches(%s)", check.Pattern)
			if match != "" {
				result.Detail += " matched " + strconv.Quote(trimToRunes(match, 60))
			}
		} else {
			result.Passed = match == ""
			result.Detail = fmt.Sprintf("notMatches(%s)", check.Pattern)
			if match != "" {
				result.Detail += " matched " + strconv.Quote(trimToRunes(match, 60))
			}
		}
	case "maxRunes":
		count := utf8.RuneCountInString(response)
		limit := effectiveRunes(check)
		result.Passed = count <= limit
		result.Detail = fmt.Sprintf("runes=%d max=%d", count, limit)
	case "minRunes":
		count := utf8.RuneCountInString(response)
		limit := effectiveRunes(check)
		result.Passed = count >= limit
		result.Detail = fmt.Sprintf("runes=%d min=%d", count, limit)
	case "lineCount":
		count := countNonEmptyLines(response)
		want := effectiveRunes(check)
		result.Passed = count == want
		result.Detail = fmt.Sprintf("lines=%d want=%d", count, want)
	default:
		result.Passed = false
		result.Detail = "unknown check type"
	}
	return result
}

func countNonEmptyLines(text string) int {
	count := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

// EvalItem runs every check against one response; an empty response fails.
func EvalItem(item ExamItem, response string) (bool, []CheckResult) {
	normalized := normalizeResponse(response)
	results := make([]CheckResult, 0, len(item.Checks))
	allPassed := normalized != ""
	if normalized == "" {
		results = append(results, CheckResult{Type: "nonEmpty", Passed: false, Detail: "response is empty"})
	}
	for _, check := range item.Checks {
		result := EvalCheck(check, normalized)
		results = append(results, result)
		if !result.Passed {
			allPassed = false
		}
	}
	return allPassed, results
}
