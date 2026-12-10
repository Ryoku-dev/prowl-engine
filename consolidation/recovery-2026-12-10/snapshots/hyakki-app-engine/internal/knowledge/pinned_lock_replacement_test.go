//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package knowledge

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPinnedLockResistsLockFileReplacement(t *testing.T) {
	dir := t.TempDir()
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
	if err := os.Remove(filepath.Join(dir, ".decision.lock")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	second, err := lockPinnedInbox(ctx, root)
	if err == nil {
		second()
		t.Fatal("replacement lock admitted concurrent decision")
	}
}
