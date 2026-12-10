//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly && !windows

package knowledge

import (
	"errors"
	"os"
)

func tryLockDescriptor(*os.File) (bool, error) {
	return false, errors.New("pinned knowledge locks are unsupported on this platform")
}
func unlockDescriptor(*os.File) error { return nil }
