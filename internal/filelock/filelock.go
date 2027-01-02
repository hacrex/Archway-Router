package filelock

import (
	"fmt"
	"os"
	"time"
)

// Acquire locks a stable sidecar file. Do not remove lock files: removing one
// while held would let another process lock a different inode.
func Acquire(path string, wait time.Duration) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		if err = Lock(f); err == nil {
			return f, nil
		}
		if time.Now().After(deadline) || wait <= 0 {
			f.Close()
			return nil, fmt.Errorf("cannot lock state file: %w", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
