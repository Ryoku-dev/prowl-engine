package review

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// openPlanStoreAtRoot creates and opens state only through the caller's pinned root.
// stablePath must continue to address that root while the returned store is open.
func openPlanStoreAtRoot(state *os.Root, stablePath string) (*PlanStore, error) {
	if state == nil || !filepath.IsAbs(stablePath) {
		return nil, errors.New("review: pinned state root and stable path required")
	}
	rootInfo, err := state.Stat(".")
	if err != nil {
		return nil, err
	}
	pathInfo, err := os.Stat(stablePath)
	if err != nil || !os.SameFile(rootInfo, pathInfo) {
		return nil, errors.New("review: state path does not match pinned root")
	}
	prowl, err := state.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*PlanStore, error) { _ = prowl.Close(); return nil, err }
	for _, dir := range []string{reviewsSubdir, locksSubdir, snapshotsSubdir} {
		if err := prowl.MkdirAll(dir, 0700); err != nil {
			return fail(err)
		}
		info, err := prowl.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fail(errors.New("review: invalid state directory"))
		}
	}
	root, err := prowl.OpenRoot(reviewsSubdir)
	if err != nil {
		return fail(err)
	}
	locks, err := prowl.OpenRoot(locksSubdir)
	if err != nil {
		_ = root.Close()
		return fail(err)
	}
	snapshots, err := prowl.OpenRoot(snapshotsSubdir)
	if err != nil {
		_ = locks.Close()
		_ = root.Close()
		return fail(err)
	}
	return &PlanStore{sandboxLocks: true, root: filepath.Join(stablePath, reviewsSubdir), rootDir: root, prowlRoot: prowl, locksRoot: locks, locksDir: filepath.Join(stablePath, locksSubdir), snapshotsDir: filepath.Join(stablePath, snapshotsSubdir), snapshotsRoot: snapshots, lockPath: filepath.Join(stablePath, storeLockName), lockTimeout: defaultLockTimeout, maxManifest: maxManifestBytesV1, digest: func(b []byte) Digest { return sha256.Sum256(b) }, now: time.Now, sameDevice: sameDevice, renameFn: renameBetweenRoots}, nil
}
