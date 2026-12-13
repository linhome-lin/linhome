package journal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// LogFilename is the current (v4) journal artifact name inside a session
// directory. Format generation 4 is the only generation this tool writes.
const LogFilename = "session.v4.jsonl.zstd"

// LockFilename is the POSIX lock file name inside a session directory. Windows
// uses a named kernel semaphore derived from this path and never creates the
// file (see lease_windows.go), matching the app's contract.
const LockFilename = "session.lock"

// ErrSessionNotFound reports that a session id is not stored under a home.
var ErrSessionNotFound = errors.New("session not found")

// ErrSessionExists reports that a session artifact already exists.
var ErrSessionExists = errors.New("session already exists")

// SessionsRoot returns the sessions root of an isolated harness home.
func SessionsRoot(home string) string {
	return filepath.Join(home, "sessions")
}

// EncodeSegment encodes one arbitrary string as one safe filesystem path
// segment, injectively and deterministically, exactly like the app's
// encodeSegment (session-persistence-jsonl/src/format.ts): safe code units stay
// literal, every other UTF-16 code unit becomes "~XXXX", and "." / ".." are
// escaped. A session id is an unvalidated string in the app, so this is the
// traversal fence before any path is built from it.
func EncodeSegment(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("cannot encode an empty path segment")
	}
	if raw == "." {
		return "~002E", nil
	}
	if raw == ".." {
		return "~002E~002E", nil
	}
	var builder strings.Builder
	for _, unit := range utf16.Encode([]rune(raw)) {
		character := rune(unit)
		if character != '~' && isSafePathCharacter(character) {
			builder.WriteRune(character)
			continue
		}
		fmt.Fprintf(&builder, "~%04X", unit)
	}
	return builder.String(), nil
}

// ProjectKey builds the human-navigable project directory name for a session
// working directory, exactly like the app's projectKey: path separators and the
// drive separator collapse into "-", unsafe code units become "~XXXX", the
// result is bounded (251 code units, the app's slice) and framed by "--".
func ProjectKey(cwd string) (string, error) {
	if cwd == "" {
		return "", fmt.Errorf("cannot encode an empty project path")
	}
	units := utf16.Encode([]rune(cwd))
	var builder strings.Builder
	separatorRun := false
	for _, unit := range units {
		character := rune(unit)
		switch {
		case character == '/' || character == '\\' || character == ':':
			if !separatorRun {
				builder.WriteByte('-')
			}
			separatorRun = true
		case character != '~' && isSafePathCharacter(character):
			builder.WriteRune(character)
			separatorRun = false
		default:
			fmt.Fprintf(&builder, "~%04X", unit)
			separatorRun = false
		}
	}
	readable := strings.TrimLeft(builder.String(), "-")
	if readable == "" {
		readable = "root"
	}
	if bounded := utf16.Encode([]rune(readable)); len(bounded) > 251 {
		readable = string(utf16.Decode(bounded[:251]))
	}
	return "--" + readable + "--", nil
}

func isSafePathCharacter(character rune) bool {
	return character >= 'A' && character <= 'Z' ||
		character >= 'a' && character <= 'z' ||
		character >= '0' && character <= '9' ||
		character == '.' || character == '_' || character == '-'
}

// SessionDir returns the directory that owns one session's artifacts.
func SessionDir(home, cwd, id string) (string, error) {
	segment, err := EncodeSegment(id)
	if err != nil {
		return "", err
	}
	project, err := ProjectKey(cwd)
	if err != nil {
		return "", err
	}
	return filepath.Join(SessionsRoot(home), project, segment), nil
}

// LogPath returns the current journal artifact path for one session.
func LogPath(home, cwd, id string) (string, error) {
	dir, err := SessionDir(home, cwd, id)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, LogFilename), nil
}

// FindSessionLog locates the stored journal for a session id under a home,
// scanning the project directories because the recorded working directory is
// only known after reading the header.
func FindSessionLog(home, id string) (string, error) {
	segment, err := EncodeSegment(id)
	if err != nil {
		return "", err
	}
	root := SessionsRoot(home)
	projects, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrSessionNotFound
		}
		return "", err
	}
	var matches []string
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		candidate := filepath.Join(root, project.Name(), segment, LogFilename)
		info, err := os.Stat(candidate)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		matches = append(matches, candidate)
	}
	switch len(matches) {
	case 0:
		return "", ErrSessionNotFound
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("session id %q is stored more than once under %s", id, root)
	}
}
