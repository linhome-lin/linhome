package journal

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// liveSessionsPattern is the PowerShell prototype's safety rule: a live home
// stores journals under a `.dsh/sessions` directory.
var liveSessionsPattern = regexp.MustCompile(`(?i)(^|[\\/])\.dsh[\\/]sessions([\\/]|$)`)

// IsLiveJournalPath reports whether path lives inside a live DSH sessions root.
//
// Two rules are applied:
//  1. the PowerShell prototype's pattern, a path containing a `.dsh/sessions`
//     segment;
//  2. when DSH_HOME is set, anything under `<DSH_HOME>/sessions`. This install's
//     live home is C:\Linhome\home and its journals are under
//     C:\Linhome\home\sessions, which rule 1 does not cover; the wider rule
//     keeps the Go port from writing into the live home.
func IsLiveJournalPath(path string) bool {
	cleaned := filepath.Clean(path)
	if liveSessionsPattern.MatchString(cleaned) {
		return true
	}
	home := os.Getenv("DSH_HOME")
	if home == "" {
		return false
	}
	return IsPathWithin(cleaned, filepath.Join(home, "sessions"))
}

// IsPathWithin reports whether child is parent or below it (case-insensitive,
// as Windows paths are).
func IsPathWithin(child, parent string) bool {
	child = filepath.Clean(child)
	parent = filepath.Clean(parent)
	if strings.EqualFold(child, parent) {
		return true
	}
	return strings.HasPrefix(strings.ToLower(child), strings.ToLower(parent)+string(os.PathSeparator))
}

// safeRelativePath rejects manifest segment paths that are absolute, drive
// relative, or escape their archive (the same safety rule the PowerShell
// verifier applies).
func safeRelativePath(relative string) bool {
	if relative == "" || filepath.IsAbs(relative) {
		return false
	}
	if strings.ContainsAny(relative[:1], `/\`) {
		return false
	}
	if len(relative) > 1 && relative[1] == ':' {
		return false
	}
	for _, part := range strings.FieldsFunc(relative, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return false
		}
	}
	return true
}
