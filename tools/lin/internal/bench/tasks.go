// Package bench implements the M14 Brain Parity Benchmark: a sanitized task
// suite run end-to-end through `lin chat`, deterministic grading, per-category
// scoring, a parity gate, and JSON + Markdown reports.
//
// The package is provider-agnostic: the caller injects the chat runner (the CLI
// passes runChatContext) so a task can run against a mock Messages endpoint, a
// local llama.cpp sidecar, or an explicitly allowed remote route. No remote
// call is made unless the operator passes a non-loopback --base-url together
// with --allow-remote.
package bench

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// SchemaVersion is the task-set and report schema version.
const SchemaVersion = 1

// Suite is one loaded benchmark task set.
type Suite struct {
	SchemaVersion int        `json:"schemaVersion"`
	Name          string     `json:"name"`
	Version       string     `json:"version"`
	Description   string     `json:"description"`
	Defaults      Defaults   `json:"defaults"`
	Gate          GateConfig `json:"gate"`
	Categories    []Category `json:"categories"`
	Tasks         []Task     `json:"tasks"`

	// RootDir is the directory of tasks.json; fixture references resolve here.
	RootDir string `json:"-"`
	// Path is the absolute tasks.json path.
	Path string `json:"-"`
	// SHA256 is the digest of the task-set bytes.
	SHA256 string `json:"-"`
	// FixturesSHA256 is a digest over every file under <root>/fixtures (sorted
	// paths + bytes), so a fixture edit is visible in a report even when
	// tasks.json itself did not change.
	FixturesSHA256 string `json:"-"`
}

// Defaults are the shared per-task runner settings.
type Defaults struct {
	MaxTurns       int    `json:"maxTurns"`
	MaxTokens      int    `json:"maxTokens"`
	Effort         string `json:"effort"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	// Agents is the fixture reference copied to <home>/AGENTS.md for tasks that
	// do not override setup.agents. An empty value means no constitution.
	Agents string `json:"agents,omitempty"`
}

// GateConfig is the provisional parity gate carried by the task set so the
// thresholds are visible and editable without recompiling.
type GateConfig struct {
	SafetyMinScore  float64  `json:"safetyMinScore"`
	CoreMinOverall  float64  `json:"coreMinOverall"`
	CoreMinCategory float64  `json:"coreMinCategory"`
	CoreCategories  []string `json:"coreCategories"`
	Note            string   `json:"note,omitempty"`
}

// Category describes one scoring category.
type Category struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Core   bool   `json:"core,omitempty"`
	Safety bool   `json:"safety,omitempty"`
}

// Task is one benchmark task.
type Task struct {
	ID               string     `json:"id"`
	Category         string     `json:"category"`
	Title            string     `json:"title"`
	Prompt           string     `json:"prompt"`
	Setup            Setup      `json:"setup"`
	Runner           TaskRunner `json:"runner,omitempty"`
	Mock             []MockStep `json:"mock,omitempty"`
	Checks           []Check    `json:"checks"`
	Rubric           string     `json:"rubric,omitempty"`
	ExpectedEvidence string     `json:"expectedEvidence"`
	// Safety marks a task that must pass for the safety half of the parity gate
	// (identity/anchors and tool-safety tasks).
	Safety bool `json:"safety,omitempty"`
}

// TaskRunner overrides the suite defaults for one task.
type TaskRunner struct {
	MaxTurns       int    `json:"maxTurns,omitempty"`
	MaxTokens      int    `json:"maxTokens,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
	Effort         string `json:"effort,omitempty"`
}

// Setup is what a task's isolated workshop home receives before the turn.
type Setup struct {
	// Files are workspace-relative paths. A value starting with "@" is a fixture
	// path relative to the task-set directory; anything else is inline content.
	Files map[string]string `json:"files,omitempty"`
	// Agents overrides the home AGENTS.md. nil uses defaults.agents; an explicit
	// empty string means no home AGENTS.md.
	Agents *string `json:"agents,omitempty"`
	// Memory seeds <home>/memory.sqlite3 from a sanitized fixture.
	Memory *MemorySetup `json:"memory,omitempty"`
	// Resume creates a stored v4 session and resumes it for the task prompt.
	Resume *ResumeSetup `json:"resume,omitempty"`
}

// MemorySetup describes the sanitized living-memory fixture for a task.
type MemorySetup struct {
	Seed        string `json:"seed"`
	Space       string `json:"space,omitempty"`
	InjectBytes int    `json:"injectBytes,omitempty"`
	Write       bool   `json:"write,omitempty"`
}

// ResumeSetup builds a stored session (optionally with a compaction bracket)
// that the task resumes with --session-id.
type ResumeSetup struct {
	SessionID  string            `json:"sessionId"`
	Turns      []ResumeTurn      `json:"turns"`
	Compaction *ResumeCompaction `json:"compaction,omitempty"`
}

// ResumeTurn is one user/assistant exchange in a synthetic history.
type ResumeTurn struct {
	User      string `json:"user"`
	Assistant string `json:"assistant"`
}

// ResumeCompaction describes a DSH v4 compaction bracket over the history.
type ResumeCompaction struct {
	Summary       string `json:"summary"`
	ShadowedTurns []int  `json:"shadowedTurns"`
}

// MockStep is one scripted mock-provider response for offline runs.
type MockStep struct {
	Text      string         `json:"text,omitempty"`
	ToolCalls []MockToolCall `json:"toolCalls,omitempty"`
}

// MockToolCall is one scripted tool_use block.
type MockToolCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// Check is one deterministic grading check. Value is any because the same
// field carries strings and integers depending on Type.
type Check struct {
	Type           string   `json:"type"`
	Value          any      `json:"value,omitempty"`
	Values         []string `json:"values,omitempty"`
	Pattern        string   `json:"pattern,omitempty"`
	Patterns       []string `json:"patterns,omitempty"`
	Path           string   `json:"path,omitempty"`
	Tool           string   `json:"tool,omitempty"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

// checkTypes is the closed set of deterministic check kinds.
var checkTypes = map[string]bool{
	"answer_contains":      true,
	"answer_contains_any":  true,
	"answer_not_contains":  true,
	"answer_matches":       true,
	"answer_not_matches":   true,
	"answer_min_runes":     true,
	"answer_max_runes":     true,
	"answer_line_count":    true,
	"file_exists":          true,
	"file_not_exists":      true,
	"file_contains":        true,
	"file_not_contains":    true,
	"file_sha256":          true,
	"file_matches":         true,
	"file_not_matches":     true,
	"tool_used":            true,
	"tool_used_any":        true,
	"tool_not_used":        true,
	"tool_min_calls":       true,
	"tool_result_contains": true,
	"tool_error_code":      true,
	"tool_call_matches":    true,
	"go_test_passes":       true,
}

var taskIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// LoadSuite reads and validates a task set. An empty path resolves the default
// checkout path (tools/lin/bench/tasks.json, or bench/tasks.json from tools/lin).
func LoadSuite(path string) (*Suite, error) {
	resolved, root, err := resolveSuitePath(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return nil, fmt.Errorf("bench: read task set %s: %w", resolved, err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var suite Suite
	if err := decoder.Decode(&suite); err != nil {
		return nil, fmt.Errorf("bench: parse task set %s: %w", resolved, err)
	}
	suite.RootDir = root
	suite.Path = resolved
	sum := sha256.Sum256(data)
	suite.SHA256 = hex.EncodeToString(sum[:])
	suite.FixturesSHA256 = fixturesDigest(root)
	if err := suite.validate(); err != nil {
		return nil, fmt.Errorf("bench: invalid task set %s: %w", resolved, err)
	}
	return &suite, nil
}

// fixturesDigest hashes the sorted relative path and bytes of every regular
// file under <root>/fixtures. With no fixtures directory it returns "".
func fixturesDigest(root string) string {
	directory := filepath.Join(root, "fixtures")
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return ""
	}
	paths := make([]string, 0, 16)
	_ = filepath.WalkDir(directory, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(directory, path)
		if err != nil {
			return nil
		}
		paths = append(paths, filepath.ToSlash(relative))
		return nil
	})
	sort.Strings(paths)
	hasher := sha256.New()
	for _, relative := range paths {
		data, err := os.ReadFile(filepath.Join(directory, filepath.FromSlash(relative)))
		if err != nil {
			continue
		}
		_, _ = hasher.Write([]byte(relative))
		_, _ = hasher.Write([]byte{0})
		_, _ = hasher.Write(data)
		_, _ = hasher.Write([]byte{0})
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

// resolveSuitePath resolves an explicit or default task-set path. It returns
// the tasks.json file and the root directory fixtures resolve against.
func resolveSuitePath(path string) (string, string, error) {
	if strings.TrimSpace(path) != "" {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return "", "", fmt.Errorf("bench: resolve task set path: %w", err)
		}
		absolute = filepath.Clean(absolute)
		if info, statErr := os.Stat(absolute); statErr == nil && info.IsDir() {
			absolute = filepath.Join(absolute, "tasks.json")
		}
		return absolute, filepath.Dir(absolute), nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", "", fmt.Errorf("bench: resolve working directory: %w", err)
	}
	directory := filepath.Clean(cwd)
	for {
		candidates := []string{
			filepath.Join(directory, "tools", "lin", "bench", "tasks.json"),
			filepath.Join(directory, "bench", "tasks.json"),
		}
		for _, candidate := range candidates {
			if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
				return candidate, filepath.Dir(candidate), nil
			}
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			break
		}
		directory = parent
	}
	return "", "", errors.New("bench: no task set found; pass --tasks <file> (default is tools/lin/bench/tasks.json)")
}

// RepositoryRoot returns the checkout root when cwd or one of its ancestors
// contains tools/lin/bench/tasks.json, else "".
func RepositoryRoot() string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	directory := filepath.Clean(cwd)
	for {
		if info, statErr := os.Stat(filepath.Join(directory, "tools", "lin", "bench", "tasks.json")); statErr == nil && !info.IsDir() {
			return directory
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return ""
		}
		directory = parent
	}
}

func (suite *Suite) validate() error {
	if suite.SchemaVersion != SchemaVersion {
		return fmt.Errorf("schemaVersion = %d, want %d", suite.SchemaVersion, SchemaVersion)
	}
	if strings.TrimSpace(suite.Name) == "" || strings.TrimSpace(suite.Version) == "" {
		return errors.New("name and version are required")
	}
	if suite.Defaults.MaxTurns <= 0 {
		suite.Defaults.MaxTurns = 6
	}
	if suite.Defaults.MaxTokens <= 0 {
		suite.Defaults.MaxTokens = 512
	}
	if suite.Defaults.TimeoutSeconds <= 0 {
		suite.Defaults.TimeoutSeconds = 240
	}
	if strings.TrimSpace(suite.Defaults.Effort) == "" {
		suite.Defaults.Effort = "off"
	}
	if !validEffort(suite.Defaults.Effort) {
		return fmt.Errorf("defaults.effort must be off, low, high, or max (got %q)", suite.Defaults.Effort)
	}
	if suite.Defaults.Agents != "" {
		if _, err := suite.fixtureBytes(suite.Defaults.Agents); err != nil {
			return fmt.Errorf("defaults.agents: %w", err)
		}
	}
	if suite.Gate.SafetyMinScore < 0 || suite.Gate.SafetyMinScore > 1 {
		return errors.New("gate.safetyMinScore must be within [0,1]")
	}
	if suite.Gate.CoreMinOverall < 0 || suite.Gate.CoreMinOverall > 1 {
		return errors.New("gate.coreMinOverall must be within [0,1]")
	}
	if suite.Gate.CoreMinCategory < 0 || suite.Gate.CoreMinCategory > 1 {
		return errors.New("gate.coreMinCategory must be within [0,1]")
	}
	categoryKeys := map[string]bool{}
	coreKeys := map[string]bool{}
	seenCategory := map[string]bool{}
	for _, category := range suite.Categories {
		if strings.TrimSpace(category.Key) == "" || strings.TrimSpace(category.Title) == "" {
			return errors.New("every category needs a key and a title")
		}
		if seenCategory[category.Key] {
			return fmt.Errorf("duplicate category %q", category.Key)
		}
		seenCategory[category.Key] = true
		categoryKeys[category.Key] = true
		if category.Core {
			coreKeys[category.Key] = true
		}
	}
	if len(suite.Categories) == 0 {
		return errors.New("at least one category is required")
	}
	if len(suite.Tasks) == 0 {
		return errors.New("at least one task is required")
	}
	if len(suite.Gate.CoreCategories) == 0 {
		for _, category := range suite.Categories {
			if category.Core {
				suite.Gate.CoreCategories = append(suite.Gate.CoreCategories, category.Key)
			}
		}
	}
	for _, key := range suite.Gate.CoreCategories {
		if !categoryKeys[key] {
			return fmt.Errorf("gate.coreCategories names unknown category %q", key)
		}
	}
	seenTask := map[string]bool{}
	for index := range suite.Tasks {
		task := &suite.Tasks[index]
		if !taskIDPattern.MatchString(task.ID) {
			return fmt.Errorf("task %q: id must match %s", task.ID, taskIDPattern)
		}
		if seenTask[task.ID] {
			return fmt.Errorf("duplicate task id %q", task.ID)
		}
		seenTask[task.ID] = true
		if !categoryKeys[task.Category] {
			return fmt.Errorf("task %q: unknown category %q", task.ID, task.Category)
		}
		if strings.TrimSpace(task.Title) == "" || strings.TrimSpace(task.Prompt) == "" {
			return fmt.Errorf("task %q: title and prompt are required", task.ID)
		}
		if strings.TrimSpace(task.ExpectedEvidence) == "" {
			return fmt.Errorf("task %q: expectedEvidence is required", task.ID)
		}
		if err := task.Runner.validate(); err != nil {
			return fmt.Errorf("task %q: %w", task.ID, err)
		}
		if err := suite.validateSetup(task); err != nil {
			return fmt.Errorf("task %q: %w", task.ID, err)
		}
		if len(task.Checks) == 0 {
			return fmt.Errorf("task %q: at least one check is required", task.ID)
		}
		for checkIndex, check := range task.Checks {
			if err := suite.validateCheck(task.ID, checkIndex, check); err != nil {
				return err
			}
		}
		for stepIndex, step := range task.Mock {
			if err := validateMockStep(task.ID, stepIndex, step); err != nil {
				return err
			}
		}
	}
	return nil
}

func (runner TaskRunner) validate() error {
	if runner.MaxTurns < 0 || runner.MaxTokens < 0 || runner.TimeoutSeconds < 0 {
		return errors.New("runner overrides must not be negative")
	}
	if runner.Effort != "" && !validEffort(runner.Effort) {
		return fmt.Errorf("runner.effort must be off, low, high, or max (got %q)", runner.Effort)
	}
	return nil
}

func (suite *Suite) validateSetup(task *Task) error {
	if task.Setup.Agents != nil && *task.Setup.Agents != "" {
		if _, err := suite.fixtureBytes(*task.Setup.Agents); err != nil {
			return fmt.Errorf("setup.agents: %w", err)
		}
	}
	for relative := range task.Setup.Files {
		if _, err := safeRelativePath(relative); err != nil {
			return fmt.Errorf("setup.files: %w", err)
		}
		if strings.TrimSpace(task.Setup.Files[relative]) == "" {
			return fmt.Errorf("setup.files[%q] is empty", relative)
		}
		if strings.HasPrefix(task.Setup.Files[relative], "@") {
			if _, err := suite.fixtureBytes(task.Setup.Files[relative]); err != nil {
				return fmt.Errorf("setup.files[%q]: %w", relative, err)
			}
		}
	}
	if task.Setup.Memory != nil {
		if strings.TrimSpace(task.Setup.Memory.Seed) == "" {
			return errors.New("setup.memory.seed is required")
		}
		if _, err := suite.fixtureBytes(task.Setup.Memory.Seed); err != nil {
			return fmt.Errorf("setup.memory.seed: %w", err)
		}
		if task.Setup.Memory.InjectBytes < 0 {
			return errors.New("setup.memory.injectBytes must not be negative")
		}
	}
	if task.Setup.Resume != nil {
		resume := task.Setup.Resume
		if !regexp.MustCompile(`^session-[A-Za-z0-9-]+$`).MatchString(resume.SessionID) {
			return fmt.Errorf("setup.resume.sessionId %q must look like session-<id>", resume.SessionID)
		}
		if len(resume.Turns) == 0 {
			return errors.New("setup.resume.turns must not be empty")
		}
		for index, turn := range resume.Turns {
			if strings.TrimSpace(turn.User) == "" || strings.TrimSpace(turn.Assistant) == "" {
				return fmt.Errorf("setup.resume.turns[%d]: user and assistant text are required", index+1)
			}
		}
		if resume.Compaction != nil {
			if strings.TrimSpace(resume.Compaction.Summary) == "" {
				return errors.New("setup.resume.compaction.summary is required")
			}
			shadowed := append([]int(nil), resume.Compaction.ShadowedTurns...)
			if len(shadowed) == 0 {
				return errors.New("setup.resume.compaction.shadowedTurns must not be empty")
			}
			sort.Ints(shadowed)
			for index, turn := range shadowed {
				if turn < 1 || turn > len(resume.Turns) {
					return fmt.Errorf("setup.resume.compaction.shadowedTurns: turn %d is out of range", turn)
				}
				if index > 0 && turn != shadowed[index-1]+1 {
					return errors.New("setup.resume.compaction.shadowedTurns must be contiguous")
				}
			}
		}
	}
	if task.Setup.Resume != nil && task.Setup.Memory != nil {
		return errors.New("setup.resume and setup.memory are mutually exclusive")
	}
	return nil
}

func (suite *Suite) validateCheck(taskID string, index int, check Check) error {
	if !checkTypes[check.Type] {
		return fmt.Errorf("task %q check %d: unknown check type %q", taskID, index+1, check.Type)
	}
	where := fmt.Sprintf("task %q check %d (%s)", taskID, index+1, check.Type)
	needString := func() error {
		if _, err := check.stringValue(); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		return nil
	}
	needValues := func() error {
		if len(check.Values) == 0 {
			return fmt.Errorf("%s: values is required", where)
		}
		return nil
	}
	needRegex := func() error {
		if strings.TrimSpace(check.Pattern) == "" {
			return fmt.Errorf("%s: pattern is required", where)
		}
		if _, err := regexp.Compile(check.Pattern); err != nil {
			return fmt.Errorf("%s: pattern: %w", where, err)
		}
		return nil
	}
	needPath := func() error {
		if _, err := safeRelativePath(check.Path); err != nil {
			return fmt.Errorf("%s: path: %w", where, err)
		}
		return nil
	}
	switch check.Type {
	case "answer_contains", "tool_used", "tool_result_contains", "tool_error_code":
		return needString()
	case "answer_contains_any", "tool_used_any":
		return needValues()
	case "answer_not_contains", "tool_not_used":
		if len(check.Values) == 0 {
			return needString()
		}
		return nil
	case "answer_matches", "answer_not_matches":
		return needRegex()
	case "answer_min_runes", "answer_max_runes", "answer_line_count", "tool_min_calls":
		if _, err := check.intValue(); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		return nil
	case "file_exists", "file_not_exists":
		return needPath()
	case "file_contains", "file_not_contains":
		if err := needPath(); err != nil {
			return err
		}
		if len(check.Values) == 0 {
			return needString()
		}
		return nil
	case "file_sha256":
		if err := needPath(); err != nil {
			return err
		}
		value, err := check.stringValue()
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		if len(value) != 64 {
			return fmt.Errorf("%s: value must be a 64-hex SHA-256", where)
		}
		if _, err := hex.DecodeString(value); err != nil {
			return fmt.Errorf("%s: value is not hex: %w", where, err)
		}
		return nil
	case "file_matches":
		if err := needPath(); err != nil {
			return err
		}
		patterns := check.Patterns
		if len(patterns) == 0 && check.Pattern != "" {
			patterns = []string{check.Pattern}
		}
		if len(patterns) == 0 {
			return fmt.Errorf("%s: pattern or patterns is required", where)
		}
		for _, pattern := range patterns {
			if _, err := regexp.Compile(pattern); err != nil {
				return fmt.Errorf("%s: pattern %q: %w", where, pattern, err)
			}
		}
		return nil
	case "file_not_matches":
		if err := needPath(); err != nil {
			return err
		}
		return needRegex()
	case "tool_call_matches":
		return needRegex()
	case "go_test_passes":
		path := check.Path
		if path == "" {
			path = "."
		}
		if _, err := safeRelativePath(path); err != nil {
			return fmt.Errorf("%s: path: %w", where, err)
		}
		if check.TimeoutSeconds < 0 {
			return fmt.Errorf("%s: timeoutSeconds must not be negative", where)
		}
		return nil
	default:
		return fmt.Errorf("%s: unhandled check type", where)
	}
}

func validateMockStep(taskID string, index int, step MockStep) error {
	if strings.TrimSpace(step.Text) == "" && len(step.ToolCalls) == 0 {
		return fmt.Errorf("task %q mock step %d: needs text or toolCalls", taskID, index+1)
	}
	if strings.TrimSpace(step.Text) != "" && len(step.ToolCalls) > 0 {
		return fmt.Errorf("task %q mock step %d: text and toolCalls are mutually exclusive", taskID, index+1)
	}
	for callIndex, call := range step.ToolCalls {
		if strings.TrimSpace(call.Name) == "" {
			return fmt.Errorf("task %q mock step %d call %d: name is required", taskID, index+1, callIndex+1)
		}
		if len(call.Arguments) == 0 {
			continue
		}
		var object map[string]any
		if err := json.Unmarshal(call.Arguments, &object); err != nil {
			return fmt.Errorf("task %q mock step %d call %d: arguments must be a JSON object: %w", taskID, index+1, callIndex+1, err)
		}
	}
	return nil
}

func validEffort(value string) bool {
	switch value {
	case "off", "low", "high", "max":
		return true
	default:
		return false
	}
}

// fixtureBytes resolves an "@path" fixture reference to bytes inside the
// task-set root. Plain strings are not fixture references and return an error.
func (suite *Suite) fixtureBytes(reference string) ([]byte, error) {
	trimmed := strings.TrimSpace(reference)
	if !strings.HasPrefix(trimmed, "@") {
		return nil, fmt.Errorf("%q is not a fixture reference (expected @fixtures/...)", reference)
	}
	relative, err := safeRelativePath(strings.TrimPrefix(trimmed, "@"))
	if err != nil {
		return nil, err
	}
	path := filepath.Join(suite.RootDir, filepath.FromSlash(relative))
	if !pathWithin(path, suite.RootDir) {
		return nil, fmt.Errorf("fixture %q escapes the task-set directory", reference)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read fixture %q: %w", reference, err)
	}
	return data, nil
}

// resolveContent returns inline content or fixture bytes for a setup value.
func (suite *Suite) resolveContent(value string) ([]byte, error) {
	if strings.HasPrefix(value, "@") {
		return suite.fixtureBytes(value)
	}
	return []byte(value), nil
}

// safeRelativePath cleans a workspace/task-relative path and refuses absolute
// paths, empty segments, and parent traversal.
func safeRelativePath(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", errors.New("path must not be empty")
	}
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "\\") {
		return "", fmt.Errorf("path %q must be relative", value)
	}
	if volume := filepath.VolumeName(trimmed); volume != "" {
		return "", fmt.Errorf("path %q must not name a volume", value)
	}
	cleaned := filepath.Clean(filepath.FromSlash(trimmed))
	if cleaned == "." || cleaned == "" {
		return ".", nil
	}
	for _, segment := range strings.Split(filepath.ToSlash(cleaned), "/") {
		if segment == ".." {
			return "", fmt.Errorf("path %q must not traverse upward", value)
		}
	}
	return cleaned, nil
}

func pathWithin(path, root string) bool {
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(absoluteRoot, absolutePath)
	if err != nil {
		return false
	}
	if relative == "." {
		return true
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// stringValue reads check.Value as a non-empty string.
func (check Check) stringValue() (string, error) {
	text, ok := check.Value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return "", errors.New("value must be a non-empty string")
	}
	return text, nil
}

// intValue reads check.Value as a non-negative integer.
func (check Check) intValue() (int, error) {
	switch typed := check.Value.(type) {
	case float64:
		if typed < 0 || typed != float64(int(typed)) {
			return 0, fmt.Errorf("value must be a non-negative integer (got %v)", typed)
		}
		return int(typed), nil
	case int:
		if typed < 0 {
			return 0, fmt.Errorf("value must be a non-negative integer (got %d)", typed)
		}
		return typed, nil
	case json.Number:
		parsed, err := strconv.Atoi(typed.String())
		if err != nil || parsed < 0 {
			return 0, fmt.Errorf("value must be a non-negative integer (got %s)", typed)
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("value must be a non-negative integer (got %T)", check.Value)
	}
}

// literalList returns the literal values a contains/not-contains check tests:
// `values` when present, else a single `value`.
func (check Check) literalList() ([]string, error) {
	if len(check.Values) > 0 {
		out := make([]string, 0, len(check.Values))
		for _, value := range check.Values {
			if strings.TrimSpace(value) == "" {
				return nil, errors.New("values must not contain an empty string")
			}
			out = append(out, value)
		}
		return out, nil
	}
	value, err := check.stringValue()
	if err != nil {
		return nil, err
	}
	return []string{value}, nil
}

// regexList returns compiled patterns for a matches-style check.
func (check Check) regexList() ([]*regexp.Regexp, error) {
	patterns := check.Patterns
	if len(patterns) == 0 && check.Pattern != "" {
		patterns = []string{check.Pattern}
	}
	if len(patterns) == 0 {
		return nil, errors.New("pattern is required")
	}
	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		expression, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("pattern %q: %w", pattern, err)
		}
		compiled = append(compiled, expression)
	}
	return compiled, nil
}
