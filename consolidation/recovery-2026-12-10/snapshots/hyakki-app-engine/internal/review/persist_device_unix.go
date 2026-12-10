//go:build unix

package review

import (
	"errors"
	"os"
	"syscall"
)

// sameDevice uses metadata obtained relative to the store's pinned roots.
func sameDevice(a, b os.FileInfo) (bool, error) {
	sa, okA := a.Sys().(*syscall.Stat_t)
	sb, okB := b.Sys().(*syscall.Stat_t)
	if !okA || !okB {
		return false, errors.New("review: device identity unavailable")
	}
	return sa.Dev == sb.Dev, nil
}
