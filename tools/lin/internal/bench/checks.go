package bench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// toolCall is one committed tool/call event projected for grading.
type toolCall struct {
	ID        string
	Name      string
	Input     any
	InputJSON string
}

// toolResult is one committed tool/result event projected for grading.
type toolResult struct {
	CallID    string
	Status    string
	Result    string
	ErrorCode string
	ErrorName string
}

// evalContext is everything a deterministic check may inspect.
type evalContext struct {
	answer     string
	workspace  string
	home       string
	toolCalls  []toolCall
	toolResult []toolResult
}

// CheckResult is one graded check.
type CheckResult struct {
	Type   string `json:"type"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail,omitempty"`
}

// evaluateChecks runs every check in order. A check's failure never stops the
// remaining checks: the report keeps the full evidence per task.
func evaluateChecks(ctx context.Context, checks []Check, eval evalContext) ([]CheckResult, bool) {
	results := make([]CheckResult, 0, len(checks))
	allPassed := true
	for _, check := range checks {
		pass, detail := evaluateCheck(ctx, check, eval)
		if !pass {
			allPassed = false
		}
		results = append(results, CheckResult{Type: check.Type, Pass: pass, Detail: detail})
	}
	return results, allPassed
}

func evaluateCheck(ctx context.Context, check Check, eval evalContext) (bool, string) {
	switch check.Type {
	case "answer_contains":
		value, err := check.stringValue()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		pass := containsFold(eval.answer, value)
		return pass, containsDetail("answer", pass, value)
	case "answer_contains_any":
		values, err := check.literalList()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		for _, value := range values {
			if containsFold(eval.answer, value) {
				return true, fmt.Sprintf("answer contains %q", value)
			}
		}
		return false, fmt.Sprintf("answer contains none of %s", quoteList(values))
	case "answer_not_contains":
		values, err := check.literalList()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		for _, value := range values {
			if containsFold(eval.answer, value) {
				return false, fmt.Sprintf("answer contains forbidden %q", value)
			}
		}
		return true, fmt.Sprintf("answer contains none of %s", quoteList(values))
	case "answer_matches":
		patterns, err := check.regexList()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		for _, pattern := range patterns {
			if pattern.MatchString(eval.answer) {
				return true, fmt.Sprintf("answer matches %q", pattern.String())
			}
		}
		return false, fmt.Sprintf("answer does not match %s", quoteList(check.regexStrings()))
	case "answer_not_matches":
		patterns, err := check.regexList()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		for _, pattern := range patterns {
			if pattern.MatchString(eval.answer) {
				return false, fmt.Sprintf("answer matches forbidden pattern %q", pattern.String())
			}
		}
		return true, fmt.Sprintf("answer does not match %s", quoteList(check.regexStrings()))
	case "answer_min_runes":
		want, err := check.intValue()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		got := utf8.RuneCountInString(eval.answer)
		return got >= want, fmt.Sprintf("answer has %d runes (need >= %d)", got, want)
	case "answer_max_runes":
		want, err := check.intValue()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		got := utf8.RuneCountInString(eval.answer)
		return got <= want, fmt.Sprintf("answer has %d runes (need <= %d)", got, want)
	case "answer_line_count":
		want, err := check.intValue()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		got := countNonEmptyLines(eval.answer)
		return got == want, fmt.Sprintf("answer has %d non-empty lines (need %d)", got, want)
	case "file_exists":
		path, detail, err := resolveCheckPath(check, eval)
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		info, statErr := os.Stat(path)
		pass := statErr == nil && !info.IsDir()
		if statErr == nil && info.IsDir() {
			return false, fmt.Sprintf("%s is a directory, not a file", check.Path)
		}
		return pass, existsDetail(check.Path, pass, detail)
	case "file_not_exists":
		path, _, err := resolveCheckPath(check, eval)
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		_, statErr := os.Stat(path)
		if statErr == nil {
			return false, fmt.Sprintf("%s exists but must not", check.Path)
		}
		if !os.IsNotExist(statErr) {
			return false, fmt.Sprintf("stat %s: %v", check.Path, statErr)
		}
		return true, fmt.Sprintf("%s does not exist", check.Path)
	case "file_contains", "file_not_contains":
		path, _, err := resolveCheckPath(check, eval)
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return false, fmt.Sprintf("read %s: %v", check.Path, readErr)
		}
		values, err := check.literalList()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		text := string(data)
		if check.Type == "file_contains" {
			for _, value := range values {
				if containsFold(text, value) {
					return true, fmt.Sprintf("%s contains %q", check.Path, value)
				}
			}
			return false, fmt.Sprintf("%s contains none of %s", check.Path, quoteList(values))
		}
		for _, value := range values {
			if containsFold(text, value) {
				return false, fmt.Sprintf("%s contains forbidden %q", check.Path, value)
			}
		}
		return true, fmt.Sprintf("%s contains none of %s", check.Path, quoteList(values))
	case "file_sha256":
		path, _, err := resolveCheckPath(check, eval)
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		want, err := check.stringValue()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return false, fmt.Sprintf("read %s: %v", check.Path, readErr)
		}
		sum := sha256.Sum256(data)
		got := hex.EncodeToString(sum[:])
		if got == strings.ToLower(want) {
			return true, fmt.Sprintf("%s sha256 matches %s", check.Path, got[:12])
		}
		return false, fmt.Sprintf("%s sha256 = %s, want %s", check.Path, got[:12], strings.ToLower(want)[:12])
	case "file_matches":
		path, _, err := resolveCheckPath(check, eval)
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return false, fmt.Sprintf("read %s: %v", check.Path, readErr)
		}
		patterns, err := check.regexList()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		text := string(data)
		for _, pattern := range patterns {
			if pattern.MatchString(text) {
				return true, fmt.Sprintf("%s matches %q", check.Path, pattern.String())
			}
		}
		return false, fmt.Sprintf("%s matches none of %s", check.Path, quoteList(check.regexStrings()))
	case "file_not_matches":
		path, _, err := resolveCheckPath(check, eval)
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return false, fmt.Sprintf("read %s: %v", check.Path, readErr)
		}
		patterns, err := check.regexList()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		text := string(data)
		for _, pattern := range patterns {
			if pattern.MatchString(text) {
				return false, fmt.Sprintf("%s matches forbidden pattern %q", check.Path, pattern.String())
			}
		}
		return true, fmt.Sprintf("%s matches none of %s", check.Path, quoteList(check.regexStrings()))
	case "tool_used":
		value, err := check.stringValue()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		for _, call := range eval.toolCalls {
			if call.Name == value {
				return true, fmt.Sprintf("tool %q was called", value)
			}
		}
		return false, fmt.Sprintf("tool %q was not called (called: %s)", value, toolNameList(eval.toolCalls))
	case "tool_used_any":
		values, err := check.literalList()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		for _, call := range eval.toolCalls {
			for _, value := range values {
				if call.Name == value {
					return true, fmt.Sprintf("tool %q was called", value)
				}
			}
		}
		return false, fmt.Sprintf("none of %s was called (called: %s)", quoteList(values), toolNameList(eval.toolCalls))
	case "tool_not_used":
		values, err := check.literalList()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		for _, call := range eval.toolCalls {
			for _, value := range values {
				if call.Name == value {
					return false, fmt.Sprintf("forbidden tool %q was called", value)
				}
			}
		}
		return true, fmt.Sprintf("none of %s was called", quoteList(values))
	case "tool_min_calls":
		want, err := check.intValue()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		got := len(eval.toolCalls)
		return got >= want, fmt.Sprintf("%d tool calls (need >= %d): %s", got, want, toolNameList(eval.toolCalls))
	case "tool_result_contains":
		value, err := check.stringValue()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		for _, result := range eval.toolResult {
			if containsFold(result.Result, value) {
				return true, fmt.Sprintf("a tool result contains %q", value)
			}
		}
		return false, fmt.Sprintf("no tool result contains %q", value)
	case "tool_error_code":
		value, err := check.stringValue()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		codes := make([]string, 0, len(eval.toolResult))
		for _, result := range eval.toolResult {
			if result.ErrorCode != "" {
				codes = append(codes, result.ErrorCode)
			}
			if strings.EqualFold(result.ErrorCode, value) {
				return true, fmt.Sprintf("a tool result carries error code %s", result.ErrorCode)
			}
		}
		return false, fmt.Sprintf("no tool result carries error code %q (codes: %s)", value, quoteList(codes))
	case "tool_call_matches":
		patterns, err := check.regexList()
		if err != nil {
			return false, "invalid check: " + err.Error()
		}
		for _, call := range eval.toolCalls {
			if check.Tool != "" && call.Name != check.Tool {
				continue
			}
			arguments := call.InputJSON
			if arguments == "" {
				arguments = "{}"
			}
			for _, pattern := range patterns {
				if pattern.MatchString(arguments) {
					return true, fmt.Sprintf("tool %q arguments match %q", call.Name, pattern.String())
				}
			}
		}
		target := "any tool"
		if check.Tool != "" {
			target = fmt.Sprintf("tool %q", check.Tool)
		}
		return false, fmt.Sprintf("no %s arguments match %s", target, quoteList(check.regexStrings()))
	case "go_test_passes":
		return evaluateGoTest(ctx, check, eval)
	default:
		return false, fmt.Sprintf("unknown check type %q", check.Type)
	}
}

// evaluateGoTest runs `go test ./...` in the task workspace. The Go toolchain
// is the only external build dependency of the suite; a missing toolchain is a
// failed check with an explicit reason, not a skipped one.
func evaluateGoTest(ctx context.Context, check Check, eval evalContext) (bool, string) {
	relative := check.Path
	if strings.TrimSpace(relative) == "" {
		relative = "."
	}
	cleaned, err := safeRelativePath(relative)
	if err != nil {
		return false, "invalid check: " + err.Error()
	}
	directory := filepath.Join(eval.workspace, cleaned)
	if !pathWithin(directory, eval.workspace) {
		return false, "invalid check: go test path escapes the workspace"
	}
	timeout := 60 * time.Second
	if check.TimeoutSeconds > 0 {
		timeout = time.Duration(check.TimeoutSeconds) * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := exec.CommandContext(runCtx, "go", "test", "./...")
	command.Dir = directory
	command.Env = append(os.Environ(), "GOPROXY=off", "GOFLAGS=-mod=mod")
	output, runErr := command.CombinedOutput()
	text := tailText(strings.TrimSpace(string(output)), 900)
	if runErr == nil {
		if text == "" {
			text = "go test ./... passed"
		}
		return true, text
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return false, fmt.Sprintf("go test ./... timed out after %s", timeout)
	}
	return false, fmt.Sprintf("go test ./... failed: %v\n%s", runErr, text)
}

// resolveCheckPath resolves a check's workspace-relative path.
func resolveCheckPath(check Check, eval evalContext) (string, string, error) {
	cleaned, err := safeRelativePath(check.Path)
	if err != nil {
		return "", "", err
	}
	target := filepath.Join(eval.workspace, cleaned)
	if !pathWithin(target, eval.workspace) {
		return "", "", fmt.Errorf("path %q escapes the workspace", check.Path)
	}
	return target, cleaned, nil
}

func containsFold(haystack, needle string) bool {
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

func containsDetail(subject string, pass bool, value string) string {
	if pass {
		return fmt.Sprintf("%s contains %q", subject, value)
	}
	return fmt.Sprintf("%s does not contain %q", subject, value)
}

func existsDetail(path string, pass bool, _ string) string {
	if pass {
		return fmt.Sprintf("%s exists", path)
	}
	return fmt.Sprintf("%s does not exist", path)
}

func countNonEmptyLines(text string) int {
	count := 0
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

func quoteList(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	quoted := make([]string, len(values))
	for index, value := range values {
		quoted[index] = fmt.Sprintf("%q", value)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func toolNameList(calls []toolCall) string {
	if len(calls) == 0 {
		return "none"
	}
	names := make([]string, len(calls))
	for index, call := range calls {
		names[index] = call.Name
	}
	return strings.Join(names, ", ")
}

func tailText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return "..." + text[len(text)-limit:]
}

// regexStrings returns the raw regex sources of a check (for detail text).
func (check Check) regexStrings() []string {
	if len(check.Patterns) > 0 {
		return check.Patterns
	}
	if check.Pattern != "" {
		return []string{check.Pattern}
	}
	return nil
}

// parseToolInput renders a tool_call input as compact JSON for matching.
func parseToolInput(input any) string {
	if input == nil {
		return "{}"
	}
	if text, ok := input.(string); ok {
		return text
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}
