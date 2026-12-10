//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// clearEphemeralReviewState only operates inside the calling sandbox. It retains
// the namespace directory so unlinking cannot target a replacement by pathname.
func clearEphemeralReviewState(key string) error {
	if !reviewStateKey.MatchString(key) {
		return errors.New("review state key is unavailable")
	}
	temp, err := os.OpenRoot(os.TempDir())
	if err != nil {
		return err
	}
	defer temp.Close()
	dir, err := temp.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("review state is busy: %w", err)
	}
	defer unix.Flock(int(dir.Fd()), unix.LOCK_UN)
	fd, err := unix.Openat(int(dir.Fd()), "hyakki-review-"+key, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), "review-state")
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm() != 0700 {
		return errors.New("review state directory is not private")
	}
	root, err := os.OpenRoot(filepath.Join("/proc/self/fd", fmt.Sprint(fd)))
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range []string{"reviews", "locks", "snapshots", ".lock"} {
		if err := root.RemoveAll(name); err != nil {
			return err
		}
	}
	return nil
}
