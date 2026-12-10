//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package knowledge

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
)

func tryLockDescriptor(file *os.File) (bool, error) {
	err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return false, nil
	}
	return err == nil, err
}
func unlockDescriptor(file *os.File) error { return unix.Flock(int(file.Fd()), unix.LOCK_UN) }
