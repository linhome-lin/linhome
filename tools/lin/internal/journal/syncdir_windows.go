//go:build windows

package journal

// syncDir is a no-op: Windows has no directory fsync through the os package.
// The workshop home is an isolated, single-writer directory, and the v4
// container's per-append fsync still bounds crash damage to a torn tail that
// the next write truncates away.
func syncDir(string) error { return nil }
