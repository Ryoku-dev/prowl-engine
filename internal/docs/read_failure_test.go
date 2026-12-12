package docs

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSearchMissingCorpusDoesNotCreateState(t *testing.T) {
	home := filepath.Join(t.TempDir(), "absent")
	if _, err := Search(home, "battery", 500); err == nil {
		t.Fatal("missing corpus accepted")
	}
	if _, err := os.Lstat(home); !os.IsNotExist(err) {
		t.Fatalf("failed search created corpus: %v", err)
	}
}

func TestSharedLockFailureDoesNotCreateLockOrDatabase(t *testing.T) {
	home := t.TempDir()
	if release, err := lockHome(context.Background(), home, false); err == nil {
		release()
		t.Fatal("reader established publication lock")
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed shared lock left files: %v", entries)
	}
}
