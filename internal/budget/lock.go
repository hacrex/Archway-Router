package budget

import (
	"fmt"
	"github.com/example/archway/internal/filelock"
	"os"
	"path/filepath"
)

// LockDirectory gives one gateway process exclusive ownership of a data dir.
// OS locks are released on process exit, including crashes.
func LockDirectory(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := filelock.Acquire(filepath.Join(dir, "gateway.lock"), 0)
	if err != nil {
		return nil, fmt.Errorf("data directory already in use or cannot be locked: %w", err)
	}
	return f, nil
}

func syncDirectory(dir string) error { return filelock.SyncDirectory(dir) }
