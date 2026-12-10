//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSandboxReviewLocksResistReplacementAndSeparateDomains(t *testing.T) {
	dir := t.TempDir()
	state, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	store, err := openPlanStoreAtRoot(state, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	storeLock, err := store.lockRooted(context.Background(), store.prowlRoot, ".lock", true)
	if err != nil {
		t.Fatal(err)
	}
	defer storeLock()
	reader, err := store.lockRooted(context.Background(), store.locksRoot, "001.lock", true)
	if err != nil {
		t.Fatalf("nested separate lock domain: %v", err)
	}
	if err := store.locksRoot.Remove("001.lock"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.lockRooted(context.Background(), store.locksRoot, "001.lock", false); !errors.Is(err, ErrPlanLocked) {
		t.Fatalf("replacement bypassed reader: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := store.lockRooted(ctx, store.locksRoot, "002.lock", true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("contended lock cancellation: %v", err)
	}
	reader()
	if err := os.Rename(filepath.Join(dir, locksSubdir), filepath.Join(dir, "old-locks")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, locksSubdir), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.lockRooted(context.Background(), store.locksRoot, "001.lock", false); err == nil {
		t.Fatal("replaced lock directory accepted")
	}
}

func TestSandboxSharedReviewStateBlocksMutationAcrossLockDirectoryReplacement(t *testing.T) {
	dir := t.TempDir()
	state, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	store, err := openPlanStoreAtRoot(state, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	first, err := store.lockSandboxStateShared(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.lockSandboxStateShared(context.Background())
	if err != nil {
		t.Fatalf("shared reader lock blocked another reader: %v", err)
	}
	if err := os.Rename(filepath.Join(dir, locksSubdir), filepath.Join(dir, "old-locks")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, locksSubdir), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := store.lockRooted(ctx, store.prowlRoot, ".lock", true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("mutation bypassed active readers: %v", err)
	}
	second()
	first()
	mutation, err := store.lockRooted(context.Background(), store.prowlRoot, ".lock", true)
	if err != nil {
		t.Fatal(err)
	}
	defer mutation()
	if _, err := store.lockRooted(context.Background(), store.locksRoot, "001.lock", false); err == nil {
		t.Fatal("prune accepted replaced lock directory")
	}
}

func TestSnapshotDeviceCheckUsesPinnedDirectoriesAfterStatePathReplacement(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "state")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	state, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	store, err := openPlanStoreAtRoot(state, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lease := makeLease(t, store, "marker")
	if err := os.Rename(path, filepath.Join(base, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	result, err := store.Save(context.Background(), makeArtifacts("pinned-device"), lease)
	if err != nil {
		t.Fatalf("save using pinned roots after path replacement: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, "moved", reviewsSubdir, result.ReviewID, snapshotName, "marker")); err != nil {
		t.Fatalf("snapshot not preserved under pinned state: %v", err)
	}
}

func TestSnapshotLeaseRootRejectsReplacementAfterValidation(t *testing.T) {
	dir := t.TempDir()
	state, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	store, err := openPlanStoreAtRoot(state, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lease := makeLease(t, store, "marker")
	if err := store.validateLease(lease); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(lease.Dir(), lease.Dir()+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lease.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	root, err := lease.openRoot()
	if root != nil {
		root.Close()
	}
	if !errors.Is(err, ErrSnapshotLease) {
		t.Fatalf("opening replaced snapshot lease: %v", err)
	}
}
