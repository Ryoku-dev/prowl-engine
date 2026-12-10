//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package review

import (
	"context"
	"github.com/gofrs/flock"
	"os"
	"path/filepath"
	"testing"
)

func TestRenameBetweenRootsIgnoresReplacedPaths(t *testing.T) {
	parent := t.TempDir()
	old := filepath.Join(parent, "old")
	dest := filepath.Join(parent, "dest")
	outside := t.TempDir()
	for _, dir := range []string{old, dest, filepath.Join(outside, "old"), filepath.Join(outside, "dest")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(old, "snapshot"), []byte("genuine"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "old", "snapshot"), []byte("decoy"), 0600); err != nil {
		t.Fatal(err)
	}
	oldRoot, err := os.OpenRoot(old)
	if err != nil {
		t.Fatal(err)
	}
	defer oldRoot.Close()
	destRoot, err := os.OpenRoot(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer destRoot.Close()
	for _, dir := range []string{old, dest} {
		if err := os.Rename(dir, dir+"-pinned"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, filepath.Base(dir)), dir); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
	}
	if err := renameBetweenRoots(oldRoot, "snapshot", destRoot, "snapshot"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest+"-pinned", "snapshot"))
	if err != nil || string(got) != "genuine" {
		t.Fatalf("pinned output %q: %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(outside, "old", "snapshot"))
	if err != nil || string(got) != "decoy" {
		t.Fatalf("outside modified %q: %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "dest", "snapshot")); !os.IsNotExist(err) {
		t.Fatalf("outside destination modified: %v", err)
	}
}

func TestRootedReviewLockIgnoresReplacedDirectory(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "locks")
	outside := t.TempDir()
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Rename(dir, dir+"-pinned"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	unlock, err := lockRootedFile(context.Background(), root, "001.lock", true)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	legacy := flock.New(filepath.Join(dir+"-pinned", "001.lock"))
	locked, err := legacy.TryLock()
	if err != nil || locked {
		if locked {
			_ = legacy.Unlock()
		}
		t.Fatalf("legacy contention: %v %v", locked, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "001.lock")); !os.IsNotExist(err) {
		t.Fatalf("outside lock created: %v", err)
	}
}
