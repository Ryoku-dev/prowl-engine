//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly && !windows

package remotegit

import (
	"context"
	"os"
	"runtime"
)

// Never silently run a persistent cache without cross-process quota locking.
func lockCacheFile(context.Context, *os.Root) (func(), error) {
	return nil, &UnsupportedError{Feature: "private-cache-locking", Value: runtime.GOOS}
}
func openCacheObject(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY, 0)
}
