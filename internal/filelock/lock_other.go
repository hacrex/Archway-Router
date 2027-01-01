//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly && !windows

package filelock

import (
	"errors"
	"os"
)

func Lock(*os.File) error {
	return errors.New("gateway directory locking unsupported on this platform")
}

// File Sync is used for journal writes; directory sync is not portable here.
func SyncDirectory(string) error { return nil }
