//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly || windows

package knowledge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gofrs/flock"
)

func TestPinnedLockExcludesLegacyLockAndSurvivesRootSwap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory locks unsupported")
	}
	parent := t.TempDir()
	dir := filepath.Join(parent, "inbox")
	outside := t.TempDir()
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	unlock, err := lockPinnedInbox(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	legacy := flock.New(filepath.Join(dir, ".decision.lock"))
	ok, err := legacy.TryLock()
	if err != nil || ok {
		if ok {
			_ = legacy.Unlock()
		}
		t.Fatalf("legacy lock not excluded: %v %v", ok, err)
	}
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Skipf("directory rename unavailable: %v", err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	second, err := root.OpenFile(".decision.lock", os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	ok, err = tryLockDescriptor(second)
	if err != nil || ok {
		if ok {
			_ = unlockDescriptor(second)
		}
		t.Fatalf("pinned lock not excluded after root swap: %v %v", ok, err)
	}
	if _, err := os.Stat(filepath.Join(outside, ".decision.lock")); !os.IsNotExist(err) {
		t.Fatalf("outside lock unexpectedly created: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lockPinnedInbox(ctx, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled lock: %v", err)
	}
}

func TestWorkspaceDomainStillExcludesAfterInboxReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory locks unsupported")
	}
	workspace := t.TempDir()
	inbox := filepath.Join(workspace, "inbox")
	if err := os.Mkdir(inbox, 0700); err != nil {
		t.Fatal(err)
	}
	domain, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer domain.Close()
	unlock, err := lockRootDirectory(context.Background(), domain)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := os.Rename(inbox, inbox+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(inbox, 0700); err != nil {
		t.Fatal(err)
	}
	second, err := domain.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	locked, err := tryLockDescriptor(second)
	if err != nil || locked {
		if locked {
			_ = unlockDescriptor(second)
		}
		t.Fatalf("replacement escaped workspace lock: %v %v", locked, err)
	}
}
