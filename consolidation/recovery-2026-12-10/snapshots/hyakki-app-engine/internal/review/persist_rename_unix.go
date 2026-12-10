//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package review

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
)

func renameBetweenRoots(oldRoot *os.Root, oldName string, newRoot *os.Root, newName string) error {
	oldDir, err := oldRoot.Open(".")
	if err != nil {
		return err
	}
	defer oldDir.Close()
	newDir, err := newRoot.Open(".")
	if err != nil {
		return err
	}
	defer newDir.Close()
	return unix.Renameat(int(oldDir.Fd()), oldName, int(newDir.Fd()), newName)
}

const rootedLocksSupported = true

func tryRootedLock(file *os.File) (bool, error) {
	err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}
func tryRootedSharedLock(file *os.File) (bool, error) {
	err := unix.Flock(int(file.Fd()), unix.LOCK_SH|unix.LOCK_NB)
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}
func releaseRootedLock(file *os.File) error { return unix.Flock(int(file.Fd()), unix.LOCK_UN) }
