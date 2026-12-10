//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

	"golang.org/x/sys/unix"
)

var reviewStateKey = regexp.MustCompile(`^[0-9a-f]{64}$`)

// openEphemeralReviewState keeps a no-follow descriptor open across the worker request.
func openEphemeralReviewState(key string) (*os.Root, string, func(), error) {
	if !reviewStateKey.MatchString(key) {
		return nil, "", nil, errors.New("review state key is unavailable")
	}
	temp, err := os.OpenRoot(os.TempDir())
	if err != nil {
		return nil, "", nil, err
	}
	defer temp.Close()
	dir, err := temp.Open(".")
	if err != nil {
		return nil, "", nil, err
	}
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		_ = dir.Close()
		return nil, "", nil, fmt.Errorf("review state is busy: %w", err)
	}
	release := func() { _ = unix.Flock(int(dir.Fd()), unix.LOCK_UN); _ = dir.Close() }
	name := "hyakki-review-" + key
	if err := unix.Mkdirat(int(dir.Fd()), name, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
		release()
		return nil, "", nil, err
	}
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		release()
		return nil, "", nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		release()
		return nil, "", nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm() != 0700 {
		_ = file.Close()
		release()
		return nil, "", nil, errors.New("review state directory is not private")
	}
	stable := filepath.Join("/proc/self/fd", fmt.Sprint(fd))
	root, err := os.OpenRoot(stable)
	if err != nil {
		_ = file.Close()
		release()
		return nil, "", nil, err
	}
	return root, stable, func() { _ = root.Close(); _ = file.Close(); release() }, nil
}
