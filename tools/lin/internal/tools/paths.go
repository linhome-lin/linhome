package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// resolvePath maps a tool argument to an absolute path and proves it stays
// inside the workshop workspace. Relative paths resolve against the workspace.
// Absolute paths outside the workspace are refused, and a path whose existing
// part resolves through a symlink outside the workspace is refused too.
func (registry *Registry) resolvePath(input string) (string, error) {
	if strings.TrimSpace(input) == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	var resolved string
	if filepath.IsAbs(input) {
		resolved = filepath.Clean(input)
	} else {
		resolved = filepath.Join(registry.workspace, input)
	}
	if !pathWithin(resolved, registry.workspace) {
		return "", fmt.Errorf("path %q escapes the workshop workspace; tools are confined to %s", input, registry.workspace)
	}
	if err := registry.assertNoSymlinkEscape(resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

// assertNoSymlinkEscape evaluates the deepest existing ancestor of path and
// refuses a target that resolves outside the workspace.
func (registry *Registry) assertNoSymlinkEscape(path string) error {
	candidate := path
	for {
		if _, err := os.Lstat(candidate); err == nil {
			real, err := filepath.EvalSymlinks(candidate)
			if err != nil {
				return fmt.Errorf("resolve path %q: %v", path, err)
			}
			if !pathWithin(real, registry.workspace) {
				return fmt.Errorf("path %q resolves outside the workshop workspace", path)
			}
			return nil
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return nil
		}
		candidate = parent
	}
}

// pathWithin reports whether child is parent or below it, case-insensitively
// on Windows.
func pathWithin(child, parent string) bool {
	child = filepath.Clean(child)
	parent = filepath.Clean(parent)
	if runtime.GOOS == "windows" {
		child = strings.ToLower(child)
		parent = strings.ToLower(parent)
	}
	if child == parent {
		return true
	}
	return strings.HasPrefix(child, parent+string(filepath.Separator))
}

// displayPath renders an absolute path relative to the workspace for compact
// model-facing output.
func (registry *Registry) displayPath(path string) string {
	relative, err := filepath.Rel(registry.workspace, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(relative)
}
