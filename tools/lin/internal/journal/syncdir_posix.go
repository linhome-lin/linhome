//go:build !windows

package journal

import "os"

// syncDir fsyncs a directory so a newly published entry survives power loss.
func syncDir(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}
