package portable

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/linhome/lin/internal/journal"
)

// neverFences are paths that must never be read, written or compared by this
// package under any flag: the father's private snapshot tree. They are checked
// before (and independently of) the live-home opt-in.
func neverFences() []string {
	return []string{`D:\Snapshots\father`}
}

// liveHomes mirrors internal/local.LiveHomes without importing the local
// runtime package: the DSH home (when set), the user's ~/.dsh and this line's
// documented live home. The fence is lexical (case-insensitive on Windows).
func liveHomes() []string {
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

// fenceOverlap reports which fence path overlaps path (either contains the
// other, case-insensitively).
func fenceOverlap(path string, fences []string) string {
	for _, fence := range fences {
		if strings.TrimSpace(fence) == "" {
			continue
		}
		if journal.IsPathWithin(path, fence) || journal.IsPathWithin(fence, path) {
			return fence
		}
	}
	return ""
}

// resolveRealPath follows symlinks on the deepest existing ancestor of path and
// rejoins the non-existing remainder, so a symlinked parent into a live home
// is seen before a directory is created.
func resolveRealPath(path string) (string, error) {
	existing := path
	var remainder []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		remainder = append([]string{filepath.Base(existing)}, remainder...)
		existing = parent
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", err
	}
	parts := append([]string{resolved}, remainder...)
	return filepath.Clean(filepath.Join(parts...)), nil
}

// resolvePath resolves raw to an absolute, symlink-resolved path and applies
// the never-fences and live-home fences. When allowLive is false, any overlap
// with a live home (or a live sessions path) is a safety refusal. When
// allowLive is true, a live overlap is permitted for a read-only operation and
// the matching fence is returned so the caller can record it; never-fences are
// still refused. The returned path is the resolved (real) path used for all
// filesystem operations; the lexical path is fence-checked too.
func resolvePath(raw, what string, allowLive bool) (resolved string, liveFence string, err error) {
	if strings.TrimSpace(raw) == "" {
		return "", "", journal.Usagef("portable: %s path must not be blank", what)
	}
	absolute, err := filepath.Abs(raw)
	if err != nil {
		return "", "", journal.Usagef("portable: resolve %s %q: %v", what, raw, err)
	}
	absolute = filepath.Clean(absolute)
	real, err := resolveRealPath(absolute)
	if err != nil {
		return "", "", journal.Usagef("portable: resolve %s %q: %v", what, raw, err)
	}
	candidates := []string{absolute}
	if !strings.EqualFold(real, absolute) {
		candidates = append(candidates, real)
	}
	for _, candidate := range candidates {
		if fence := fenceOverlap(candidate, neverFences()); fence != "" {
			return "", "", journal.Refusalf("portable: refusing %s %s: it overlaps protected path %s, which is never exported, imported or compared", what, candidate, fence)
		}
	}
	for _, candidate := range candidates {
		if fence := fenceOverlap(candidate, liveHomes()); fence != "" {
			if !allowLive {
				return "", "", journal.Refusalf("portable: refusing %s %s: it overlaps the live home %s; stage a copy outside live fences, or pass --allow-live-source (read-only) where the command supports it", what, candidate, fence)
			}
			if liveFence == "" {
				liveFence = fence
			}
		}
		if journal.IsLiveJournalPath(candidate) {
			if !allowLive {
				return "", "", journal.Refusalf("portable: refusing %s %s: it is a live sessions path; stage a copy outside live fences", what, candidate)
			}
			if liveFence == "" {
				liveFence = candidate
			}
		}
	}
	return real, liveFence, nil
}

// ResolvePath exposes the M25 path fence for additive milestones (M26.0): it
// resolves raw to an absolute, symlink-resolved path and refuses the protected
// never-fence; with allowLive=false it also refuses any overlap with a live
// home or live sessions path. It performs no writes.
func ResolvePath(raw, what string, allowLive bool) (string, string, error) {
	return resolvePath(raw, what, allowLive)
}

// requireNoFinalSymlink refuses a path whose final component is a symlink or
// reparse point. It returns whether the path exists and its FileInfo.
func requireNoFinalSymlink(path, what string) (bool, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil, nil
		}
		return false, nil, fmt.Errorf("portable: stat %s %s: %w", what, path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true, nil, journal.Refusalf("portable: refusing %s %s: it is a symlink/reparse point", what, path)
	}
	return true, info, nil
}

// requireRealDir checks that path exists, is a directory and is not a symlink.
func requireRealDir(path, what string) error {
	exists, info, err := requireNoFinalSymlink(path, what)
	if err != nil {
		return err
	}
	if !exists {
		return journal.Dataf("portable: %s %s does not exist", what, path)
	}
	if !info.IsDir() {
		return journal.Dataf("portable: %s %s is not a directory", what, path)
	}
	return nil
}

// isVolumeRoot reports whether path is a filesystem root (e.g. C:\ or /).
func isVolumeRoot(path string) bool {
	cleaned := filepath.Clean(path)
	parent := filepath.Dir(cleaned)
	if parent == cleaned {
		return true
	}
	// Windows drive root: Dir("C:\\") == "C:\\".
	if len(cleaned) == 3 && cleaned[1] == ':' && (cleaned[2] == '\\' || cleaned[2] == '/') {
		return true
	}
	return false
}

// pathsOverlap reports whether either path contains the other (including
// equality), case-insensitively as Windows paths are.
func pathsOverlap(left, right string) bool {
	return journal.IsPathWithin(left, right) || journal.IsPathWithin(right, left)
}

// lockPathFor returns the sibling lock path used to serialise one export or
// import operation. The lock lives in the target/output parent so the target
// directory itself stays empty/new until the swap.
func lockPathFor(kind, target string) string {
	parent := filepath.Dir(target)
	base := filepath.Base(target)
	return filepath.Join(parent, "."+base+".linhome-"+kind+".lock")
}
