//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package review

import (
	"errors"
	"os"
	"path/filepath"
)

func renameBetweenRoots(oldRoot *os.Root, oldName string, newRoot *os.Root, newName string) error {
	return os.Rename(filepath.Join(oldRoot.Name(), oldName), filepath.Join(newRoot.Name(), newName))
}

const rootedLocksSupported = false

func tryRootedLock(*os.File) (bool, error) { return false, errors.New("rooted locks unsupported") }
func tryRootedSharedLock(*os.File) (bool, error) {
	return false, errors.New("rooted locks unsupported")
}
func releaseRootedLock(*os.File) error { return nil }
