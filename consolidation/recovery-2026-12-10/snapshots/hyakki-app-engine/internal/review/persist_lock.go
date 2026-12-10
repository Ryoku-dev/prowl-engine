package review

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/neur0map/prowl/internal/boundedio"
)

func (s *PlanStore) lockSandboxStateShared(ctx context.Context) (func(), error) {
	directory, err := s.prowlRoot.Open(".")
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			directory.Close()
			return nil, err
		}
		locked, err := tryRootedSharedLock(directory)
		if err != nil {
			directory.Close()
			return nil, err
		}
		if locked {
			return func() { _ = releaseRootedLock(directory); _ = directory.Close() }, nil
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			directory.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// Sandbox review readers share this directory lock because an attacker can
// replace individual stripe files. The store lock uses a different directory.
func (s *PlanStore) lockRooted(ctx context.Context, root *os.Root, name string, wait bool) (func(), error) {
	if !s.sandboxLocks {
		return lockRootedFile(ctx, root, name, wait)
	}
	directory, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			directory.Close()
			return nil, err
		}
		locked, err := tryRootedLock(directory)
		if err != nil {
			directory.Close()
			return nil, err
		}
		if locked {
			break
		}
		if !wait {
			directory.Close()
			return nil, ErrPlanLocked
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			directory.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	unlockDirectory := func() { _ = releaseRootedLock(directory); _ = directory.Close() }
	if root == s.locksRoot {
		original, originalErr := directory.Stat()
		current, currentErr := s.prowlRoot.Lstat(locksSubdir)
		if originalErr != nil || currentErr != nil || !current.IsDir() || current.Mode()&os.ModeSymlink != 0 || !os.SameFile(original, current) {
			unlockDirectory()
			return nil, errors.New("review: sandbox lock directory changed")
		}
	}
	unlockFile, err := lockRootedFile(ctx, root, name, wait)
	if err != nil {
		unlockDirectory()
		return nil, err
	}
	return func() { unlockFile(); unlockDirectory() }, nil
}

func lockRootedFile(ctx context.Context, root *os.Root, name string, wait bool) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var file *os.File
	var err error
	for attempts := 0; attempts < 3; attempts++ {
		file, err = boundedio.OpenRegularNoFollow(root, name)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		file, err = root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	for {
		locked, err := tryRootedLock(file)
		if err != nil {
			_ = file.Close()
			return nil, err
		}
		if locked {
			return func() { _ = releaseRootedLock(file); _ = file.Close() }, nil
		}
		if !wait {
			_ = file.Close()
			return nil, ErrPlanLocked
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = file.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
