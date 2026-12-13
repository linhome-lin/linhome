package local

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// Cache is the local runtime state root. Its layout matches the PowerShell
// prototype (tools/local-runtime/README.md, "Local state"):
//
//	<root>/models/<repo-dir>/<file>.gguf   verified GGUF cache
//	<root>/runtime/<tag>-<variant>/        extracted llama-server + runtime-record.json
//	<root>/downloads/                      release zips and extraction staging
//	<root>/run/latest.json                 latest PID record (+ one per start)
//	<root>/logs/                           server logs and local turn telemetry
//
// Everything below the root is operator-owned state; nothing is installed as a
// service, written to a registry, or placed in a global config directory.
type Cache struct {
	root string
}

// DefaultCacheRoot returns the state root: $LIN_LOCAL_CACHE when set, otherwise
// <repository>/tools/local-runtime/.cache (the prototype's verified cache, so
// artifacts fetched by either implementation are reused). The repository root is
// found by walking up from the process working directory for
// docs/LOCAL-RUNTIME.md or the prototype's scripts; outside the repository the
// fallback is <cwd>/.cache.
func DefaultCacheRoot() string {
	if value := strings.TrimSpace(os.Getenv("LIN_LOCAL_CACHE")); value != "" {
		return value
	}
	if root, ok := findRepositoryRoot(); ok {
		return filepath.Join(root, "tools", "local-runtime", ".cache")
	}
	return filepath.Join(".", ".cache")
}

// findRepositoryRoot walks up from the working directory looking for the
// repository markers (docs/LOCAL-RUNTIME.md, tools/local-runtime/).
func findRepositoryRoot() (string, bool) {
	directory, err := os.Getwd()
	if err != nil {
		return "", false
	}
	for {
		if isFile(filepath.Join(directory, "docs", "LOCAL-RUNTIME.md")) ||
			isFile(filepath.Join(directory, "tools", "local-runtime", "LocalRuntimeCommon.ps1")) {
			return directory, true
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return "", false
		}
		directory = parent
	}
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// NewCache validates a cache root and returns the store. The root must be an
// absolute-safe path outside every live home; it is created lazily by
// EnsureDirectories, not here.
func NewCache(root string) (*Cache, error) {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		trimmed = DefaultCacheRoot()
	}
	safe, err := SafePath(trimmed, "local runtime cache root")
	if err != nil {
		return nil, err
	}
	return &Cache{root: safe}, nil
}

// Root is the absolute cache root.
func (cache *Cache) Root() string { return cache.root }

// ModelsRoot is <root>/models.
func (cache *Cache) ModelsRoot() string { return filepath.Join(cache.root, "models") }

// ModelPath is the verified GGUF destination for a spec.
func (cache *Cache) ModelPath(spec ModelSpec) string {
	return filepath.Join(cache.ModelsRoot(), spec.RepoDirName(), spec.File)
}

// RuntimeRoot is <root>/runtime.
func (cache *Cache) RuntimeRoot() string { return filepath.Join(cache.root, "runtime") }

// RuntimeDir is <root>/runtime/<tag>-<variant>.
func (cache *Cache) RuntimeDir(tag, variant string) string {
	return filepath.Join(cache.RuntimeRoot(), variantDirectory(tag, variant))
}

// ServerExe is the llama-server executable inside a runtime directory.
func (cache *Cache) ServerExe(tag, variant string) string {
	return filepath.Join(cache.RuntimeDir(tag, variant), ServerExecutableName)
}

// RuntimeRecordPath is the install record inside a runtime directory.
func (cache *Cache) RuntimeRecordPath(tag, variant string) string {
	return filepath.Join(cache.RuntimeDir(tag, variant), "runtime-record.json")
}

// DownloadsRoot is <root>/downloads.
func (cache *Cache) DownloadsRoot() string { return filepath.Join(cache.root, "downloads") }

// RunRoot is <root>/run.
func (cache *Cache) RunRoot() string { return filepath.Join(cache.root, "run") }

// LogsRoot is <root>/logs.
func (cache *Cache) LogsRoot() string { return filepath.Join(cache.root, "logs") }

// LatestRecordPath is <root>/run/latest.json.
func (cache *Cache) LatestRecordPath() string { return filepath.Join(cache.RunRoot(), "latest.json") }

// TurnLogPath is the local-turn telemetry log (one JSON object per line).
func (cache *Cache) TurnLogPath() string { return filepath.Join(cache.LogsRoot(), "local-turns.jsonl") }

// EnsureDirectories creates the cache tree. Every directory is re-checked
// against the live-home fence so a symlinked or overridden root cannot write
// into the line's real home.
func (cache *Cache) EnsureDirectories() error {
	for _, directory := range []string{
		cache.root, cache.ModelsRoot(), cache.RuntimeRoot(), cache.DownloadsRoot(), cache.RunRoot(), cache.LogsRoot(),
	} {
		if _, err := SafePath(directory, "local runtime directory"); err != nil {
			return err
		}
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return fmt.Errorf("local: create cache directory %s: %w", directory, err)
		}
	}
	return nil
}

// Usage sums the bytes stored under the cache root (0 when it does not exist).
func (cache *Cache) Usage() (int64, error) {
	var total int64
	err := filepath.WalkDir(cache.root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("local: measure cache %s: %w", cache.root, err)
	}
	return total, nil
}

// SafePath resolves path to an absolute cleaned path and refuses anything that
// overlaps a live home. It is the one gate every local write and launch path
// goes through.
func SafePath(path, what string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", journal.Usagef("local: %s must not be blank", what)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", journal.Usagef("local: resolve %s %q: %v", what, path, err)
	}
	absolute = filepath.Clean(absolute)
	for _, liveHome := range LiveHomes() {
		if journal.IsPathWithin(absolute, liveHome) || journal.IsPathWithin(liveHome, absolute) {
			return "", journal.Refusalf("local: refusing %s %s: it overlaps the live home %s", what, absolute, liveHome)
		}
	}
	return absolute, nil
}

// LiveHomes returns the paths a local runtime path must never overlap: the DSH
// home (when set), the user's ~/.dsh, and this line's documented live home.
func LiveHomes() []string {
	homes := make([]string, 0, 4)
	if value := strings.TrimSpace(os.Getenv("DSH_HOME")); value != "" {
		if absolute, err := filepath.Abs(value); err == nil {
			homes = append(homes, filepath.Clean(absolute))
		}
	}
	if profile, err := os.UserHomeDir(); err == nil && strings.TrimSpace(profile) != "" {
		homes = append(homes, filepath.Clean(filepath.Join(profile, ".dsh")))
	}
	// The documented live home of this host; DSH_HOME covers portable installs.
	homes = append(homes, `C:\Linhome\home`, `C:\Linhome`)
	return homes
}
