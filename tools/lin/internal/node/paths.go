package node

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// liveFences mirrors internal/local.LiveHomes: a node directory or shared
// transport directory must never overlap a live DSH home. The private node key
// never belongs in a live home, and the shared directory is by definition
// replicated to other machines.
func liveFences() []string {
	fences := make([]string, 0, 4)
	if value := strings.TrimSpace(os.Getenv("DSH_HOME")); value != "" {
		if absolute, err := filepath.Abs(value); err == nil {
			fences = append(fences, filepath.Clean(absolute))
		}
	}
	if profile, err := os.UserHomeDir(); err == nil && strings.TrimSpace(profile) != "" {
		fences = append(fences, filepath.Clean(filepath.Join(profile, ".dsh")))
	}
	fences = append(fences, `C:\Linhome\home`, `C:\Linhome`)
	return fences
}

func overlapFence(path string, fences []string) string {
	for _, fence := range fences {
		if journal.IsPathWithin(path, fence) || journal.IsPathWithin(fence, path) {
			return fence
		}
	}
	return ""
}

// resolveNodePath resolves a node directory or shared directory and refuses any
// path that overlaps a live DSH home. Both directories are written by this
// package.
func resolveNodePath(raw, what string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", journal.Usagef("node: %s path must not be blank", what)
	}
	absolute, err := filepath.Abs(raw)
	if err != nil {
		return "", journal.Usagef("node: resolve %s %q: %v", what, raw, err)
	}
	absolute = filepath.Clean(absolute)
	if fence := overlapFence(absolute, liveFences()); fence != "" {
		return "", journal.Refusalf("node: refusing %s %s: it overlaps live home %s", what, absolute, fence)
	}
	if journal.IsLiveJournalPath(absolute) {
		return "", journal.Refusalf("node: refusing %s %s: it is a live sessions path", what, absolute)
	}
	return absolute, nil
}

// resolveNodeAndShared resolves both paths and enforces the key-safety rule:
// the node directory (holding node.key) and the shared transport directory must
// not contain one another. Otherwise a shared-folder sync could replicate the
// private key or a node backup could absorb other nodes' logs.
func resolveNodeAndShared(nodeDirRaw, sharedRaw string) (string, string, error) {
	nodeDir, err := resolveNodePath(nodeDirRaw, "node directory")
	if err != nil {
		return "", "", err
	}
	shared, err := resolveNodePath(sharedRaw, "shared directory")
	if err != nil {
		return "", "", err
	}
	if journal.IsPathWithin(nodeDir, shared) || journal.IsPathWithin(shared, nodeDir) {
		return "", "", journal.Refusalf("node: refusing node directory %s and shared directory %s: they must not overlap (the private key must never enter the shared transport)", nodeDir, shared)
	}
	return nodeDir, shared, nil
}

func nodeDirFiles(nodeDir string) string   { return filepath.Join(nodeDir, NodeConfigFile) }
func nodeKeyPath(nodeDir string) string    { return filepath.Join(nodeDir, NodeKeyFile) }
func ownLogPath(nodeDir string) string     { return filepath.Join(nodeDir, OwnLogFile) }
func replicaDirPath(nodeDir string) string { return filepath.Join(nodeDir, ReplicaDir) }
func replicaLogPath(nodeDir, author string) string {
	return filepath.Join(nodeDir, ReplicaDir, author+".ndjson")
}
func conflictsDirPath(nodeDir string) string { return filepath.Join(nodeDir, ConflictsDir) }
func localContentDir(nodeDir string) string  { return filepath.Join(nodeDir, ContentDir) }
func localContentPath(nodeDir, bundleSha string) string {
	return filepath.Join(nodeDir, ContentDir, bundleSha+".linc")
}
func sharedNodesPath(shared string) string   { return filepath.Join(shared, SharedNodesDir) }
func sharedLogsPath(shared string) string    { return filepath.Join(shared, SharedLogsDir) }
func sharedContentRoot(shared string) string { return filepath.Join(shared, ContentDir) }
func sharedContentAuthorDir(shared, author string) string {
	return filepath.Join(shared, ContentDir, author)
}
func sharedContentPath(shared, author, bundleSha string) string {
	return filepath.Join(shared, ContentDir, author, bundleSha+".linc")
}
func sharedNodePath(shared, nodeID string) string {
	return filepath.Join(shared, SharedNodesDir, nodeID+DescriptorSuffix)
}
func sharedLogPath(shared, author string) string {
	return filepath.Join(shared, SharedLogsDir, author+".ndjson")
}

// writeAtomic writes data to path through a temp file in the same directory,
// fsyncs, and renames into place so readers never observe a partial file.
func writeAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	temp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tempPath := temp.Name()
	cleanup := func() {
		temp.Close()
		os.Remove(tempPath)
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("fsync %s: %w", path, err)
	}
	if err := temp.Close(); err != nil {
		os.Remove(tempPath)
		return fmt.Errorf("close %s: %w", path, err)
	}
	if err := os.Chmod(tempPath, perm); err != nil {
		os.Remove(tempPath)
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		os.Remove(tempPath)
		return fmt.Errorf("rename %s into place: %w", path, err)
	}
	return nil
}
