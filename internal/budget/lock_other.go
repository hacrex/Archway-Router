//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly && !windows

package budget

import (
	"errors"
	"os"
)

func lockFile(*os.File) error {
	return errors.New("gateway directory locking unsupported on this platform")
}

// File Sync is used for journal writes; directory sync is not portable here.
func syncDirectory(string) error { return nil }
