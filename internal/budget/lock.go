package budget

import (
	"fmt"
	"os"
	"path/filepath"
)

// LockDirectory gives one gateway process exclusive ownership of a data dir.
// OS locks are released on process exit, including crashes.
func LockDirectory(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "gateway.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("data directory already in use or cannot be locked: %w", err)
	}
	return f, nil
}
