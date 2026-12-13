package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	defaultReadLines = 2000
	maxReadLines     = 20000
	maxGrepMatches   = 250
	maxGlobResults   = 500
)

func (registry *Registry) read(args map[string]json.RawMessage) Result {
	filePath, err := stringArgument(args, "file_path")
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	}
	offset := 1
	if value, present, err := optionalNumberArgument(args, "offset"); err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	} else if present {
		offset = value
	}
	limit := defaultReadLines
	if value, present, err := optionalNumberArgument(args, "limit"); err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	} else if present {
		limit = value
	}
	if offset < 1 {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", "offset must be >= 1")
	}
	if limit < 1 {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", "limit must be >= 1")
	}
	if limit > maxReadLines {
		limit = maxReadLines
	}
	resolved, err := registry.resolvePath(filePath)
	if err != nil {
		return failed("PathDenied", "PATH_DENIED", err.Error())
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return failed("ReadFailed", "READ_FAILED", fmt.Sprintf("read %s: %v", registry.displayPath(resolved), err))
	}
	if info.IsDir() {
		return failed("ReadFailed", "READ_FAILED", fmt.Sprintf("read %s: is a directory", registry.displayPath(resolved)))
	}
	contents, err := os.ReadFile(resolved)
	if err != nil {
		return failed("ReadFailed", "READ_FAILED", fmt.Sprintf("read %s: %v", registry.displayPath(resolved), err))
	}
	lines := splitFileLines(contents)
	if offset > len(lines)+1 {
		return failed("ReadFailed", "READ_FAILED", fmt.Sprintf("offset %d is past the end of %s (%d lines)", offset, registry.displayPath(resolved), len(lines)))
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "%s (%d lines)\n", registry.displayPath(resolved), len(lines))
	end := offset - 1 + limit
	if end > len(lines) {
		end = len(lines)
	}
	for index := offset - 1; index < end; index++ {
		fmt.Fprintf(&builder, "%d: %s\n", index+1, lines[index])
	}
	if end < len(lines) {
		fmt.Fprintf(&builder, "... %d more lines\n", len(lines)-end)
	}
	return succeeded(builder.String())
}

func splitFileLines(contents []byte) []string {
	if len(contents) == 0 {
		return nil
	}
	trimmed := bytes.TrimSuffix(contents, []byte("\n"))
	if len(trimmed) == 0 {
		return []string{""}
	}
	lines := strings.Split(string(trimmed), "\n")
	for index, line := range lines {
		lines[index] = strings.TrimSuffix(line, "\r")
	}
	return lines
}

func (registry *Registry) write(args map[string]json.RawMessage) Result {
	filePath, err := stringArgument(args, "file_path")
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	}
	content, err := stringArgument(args, "content")
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	}
	resolved, err := registry.resolvePath(filePath)
	if err != nil {
		return failed("PathDenied", "PATH_DENIED", err.Error())
	}
	if info, err := os.Stat(resolved); err == nil && info.IsDir() {
		return failed("WriteFailed", "WRITE_FAILED", fmt.Sprintf("write %s: is a directory", registry.displayPath(resolved)))
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return failed("WriteFailed", "WRITE_FAILED", fmt.Sprintf("create parent directory: %v", err))
	}
	if err := os.WriteFile(resolved, []byte(content), 0o644); err != nil {
		return failed("WriteFailed", "WRITE_FAILED", fmt.Sprintf("write %s: %v", registry.displayPath(resolved), err))
	}
	return succeeded(fmt.Sprintf("wrote %d bytes to %s", len(content), registry.displayPath(resolved)))
}

func (registry *Registry) edit(args map[string]json.RawMessage) Result {
	filePath, err := stringArgument(args, "file_path")
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	}
	oldString, err := stringArgument(args, "old_string")
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	}
	newString, err := stringArgument(args, "new_string")
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	}
	replaceAll, err := optionalBoolArgument(args, "replace_all")
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	}
	if oldString == "" {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", "old_string must not be empty")
	}
	resolved, err := registry.resolvePath(filePath)
	if err != nil {
		return failed("PathDenied", "PATH_DENIED", err.Error())
	}
	contents, err := os.ReadFile(resolved)
	if err != nil {
		return failed("EditFailed", "EDIT_FAILED", fmt.Sprintf("edit %s: %v", registry.displayPath(resolved), err))
	}
	text := string(contents)
	count := strings.Count(text, oldString)
	if count == 0 {
		return failed("EditFailed", "EDIT_FAILED", fmt.Sprintf("edit %s: old_string does not appear in the file", registry.displayPath(resolved)))
	}
	if count > 1 && !replaceAll {
		return failed("EditFailed", "EDIT_FAILED", fmt.Sprintf("edit %s: old_string appears %d times; provide more context or set replace_all", registry.displayPath(resolved), count))
	}
	var updated string
	if !replaceAll {
		updated = strings.Replace(text, oldString, newString, 1)
	} else {
		updated = strings.ReplaceAll(text, oldString, newString)
	}
	if err := os.WriteFile(resolved, []byte(updated), 0o644); err != nil {
		return failed("EditFailed", "EDIT_FAILED", fmt.Sprintf("edit %s: %v", registry.displayPath(resolved), err))
	}
	return succeeded(fmt.Sprintf("edited %s: replaced %d occurrence(s)", registry.displayPath(resolved), count))
}

func (registry *Registry) grep(args map[string]json.RawMessage) Result {
	pattern, err := stringArgument(args, "pattern")
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	}
	expression, err := regexp.Compile(pattern)
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", fmt.Sprintf("invalid regular expression: %v", err))
	}
	include := optionalStringArgument(args, "include")
	searchRoot := optionalStringArgument(args, "path")
	if searchRoot == "" {
		searchRoot = registry.workspace
	}
	resolved, err := registry.resolvePath(searchRoot)
	if err != nil {
		return failed("PathDenied", "PATH_DENIED", err.Error())
	}
	var (
		matches   []string
		truncated bool
	)
	visit := func(filePath string, info os.FileInfo) error {
		if info.IsDir() {
			if info.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		relative, err := filepath.Rel(resolved, filePath)
		if err != nil {
			return nil
		}
		relative = filepath.ToSlash(relative)
		if include != "" && !matchInclude(include, relative, info.Name()) {
			return nil
		}
		contents, err := os.ReadFile(filePath)
		if err != nil || isBinary(contents) {
			return nil
		}
		lines := splitFileLines(contents)
		for index, line := range lines {
			if !expression.MatchString(line) {
				continue
			}
			if len(matches) >= maxGrepMatches {
				truncated = true
				return errStopWalk
			}
			outputPath := registry.displayPath(filePath)
			matches = append(matches, fmt.Sprintf("%s:%d: %s", outputPath, index+1, line))
		}
		return nil
	}
	err = walkFiles(resolved, visit)
	if err != nil && err != errStopWalk {
		return failed("GrepFailed", "GREP_FAILED", fmt.Sprintf("grep: %v", err))
	}
	if len(matches) == 0 {
		return succeeded("no matches")
	}
	var builder strings.Builder
	builder.WriteString(strings.Join(matches, "\n"))
	builder.WriteByte('\n')
	if truncated {
		fmt.Fprintf(&builder, "... stopped after %d matches\n", maxGrepMatches)
	}
	return succeeded(builder.String())
}

// matchInclude applies one include glob to a file. A glob without a slash
// matches the base name; one with a slash matches the walk-relative path.
func matchInclude(pattern, relative, base string) bool {
	if !strings.Contains(pattern, "/") && !strings.Contains(pattern, "\\") {
		matched, err := path.Match(pattern, base)
		return err == nil && matched
	}
	normalized := strings.ReplaceAll(pattern, "\\", "/")
	return matchGlob(normalized, relative)
}

func (registry *Registry) glob(args map[string]json.RawMessage) Result {
	pattern, err := stringArgument(args, "pattern")
	if err != nil {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", err.Error())
	}
	pattern = strings.ReplaceAll(pattern, "\\", "/")
	if pattern == "" {
		return failed("InvalidArguments", "INVALID_ARGUMENTS", "pattern must not be empty")
	}
	searchRoot := optionalStringArgument(args, "path")
	if searchRoot == "" {
		searchRoot = registry.workspace
	}
	resolved, err := registry.resolvePath(searchRoot)
	if err != nil {
		return failed("PathDenied", "PATH_DENIED", err.Error())
	}
	var paths []string
	visit := func(filePath string, info os.FileInfo) error {
		if info.IsDir() {
			if info.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		relative, err := filepath.Rel(resolved, filePath)
		if err != nil {
			return nil
		}
		relative = filepath.ToSlash(relative)
		if globMatches(pattern, relative) {
			paths = append(paths, relative)
		}
		if len(paths) >= maxGlobResults {
			return errStopWalk
		}
		return nil
	}
	if err := walkFiles(resolved, visit); err != nil && err != errStopWalk {
		return failed("GlobFailed", "GLOB_FAILED", fmt.Sprintf("glob: %v", err))
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return succeeded("no files matched")
	}
	var builder strings.Builder
	for _, matched := range paths {
		builder.WriteString(matched)
		builder.WriteByte('\n')
	}
	if len(paths) >= maxGlobResults {
		fmt.Fprintf(&builder, "... stopped after %d files\n", maxGlobResults)
	}
	return succeeded(builder.String())
}

// globMatches matches one slash-separated pattern. A pattern without a slash
// matches a file name at any depth; "**" matches zero or more path segments.
func globMatches(pattern, relative string) bool {
	if !strings.Contains(pattern, "/") {
		matched, err := path.Match(pattern, path.Base(relative))
		return err == nil && matched
	}
	return matchGlob(pattern, relative)
}

func matchGlob(pattern, relative string) bool {
	patternSegments := strings.Split(pattern, "/")
	pathSegments := strings.Split(relative, "/")
	return matchSegment(patternSegments, pathSegments)
}

func matchSegment(patternSegments, pathSegments []string) bool {
	if len(patternSegments) == 0 {
		return len(pathSegments) == 0
	}
	if patternSegments[0] == "**" {
		for index := 0; index <= len(pathSegments); index++ {
			if matchSegment(patternSegments[1:], pathSegments[index:]) {
				return true
			}
		}
		return false
	}
	if len(pathSegments) == 0 {
		return false
	}
	matched, err := path.Match(patternSegments[0], pathSegments[0])
	if err != nil || !matched {
		return false
	}
	return matchSegment(patternSegments[1:], pathSegments[1:])
}

// errStopWalk ends a workspace walk early without being an error.
var errStopWalk = fmt.Errorf("stop walk")

// walkFiles walks root and calls visit for every directory and file. Symlinks
// are not followed (neither into nor out of the workspace).
func walkFiles(root string, visit func(path string, info os.FileInfo) error) error {
	return filepath.Walk(root, func(current string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		return visit(current, info)
	})
}

func isBinary(contents []byte) bool {
	probe := contents
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	return bytes.IndexByte(probe, 0) >= 0
}

// capText bounds one tool result before it enters the model context.
func capText(text string) string {
	if len(text) <= maxToolTextBytes {
		return text
	}
	return text[:maxToolTextBytes] + fmt.Sprintf("\n... output truncated at %d bytes", maxToolTextBytes)
}

const maxToolTextBytes = 64 << 10
