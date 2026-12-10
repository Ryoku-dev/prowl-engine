//go:build unix

package review

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotLeaseRejectsReplacementDirectory(t *testing.T) {
	store, err := openPlanStoreAt(filepath.Join(t.TempDir(), "prowl"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lease, err := store.NewSnapshotLease(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(lease.Dir(), lease.Dir()+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lease.Dir(), 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(lease.Dir(), "sentinel")
	if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := lease.Release(); err == nil {
		t.Fatal("replacement directory accepted")
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
		t.Fatalf("replacement deleted: %q %v", data, err)
	}
}

func TestSnapshotLeasePreservesReplacementDuringQuarantine(t *testing.T) {
	store, err := openPlanStoreAt(filepath.Join(t.TempDir(), "prowl"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lease, err := store.NewSnapshotLease(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	store.renameFn = func(oldRoot *os.Root, oldName string, newRoot *os.Root, newName string) error {
		if err := oldRoot.Rename(oldName, oldName+"-original"); err != nil {
			return err
		}
		if err := oldRoot.Mkdir(oldName, 0700); err != nil {
			return err
		}
		if err := oldRoot.WriteFile(filepath.Join(oldName, "sentinel"), []byte("keep"), 0600); err != nil {
			return err
		}
		return renameBetweenRoots(oldRoot, oldName, newRoot, newName)
	}
	if err := lease.Release(); err == nil {
		t.Fatal("replacement accepted")
	}
	entries, err := os.ReadDir(store.snapshotsDir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(store.snapshotsDir, entry.Name(), snapshotName, "sentinel"))
		if err == nil && string(data) == "keep" {
			found = true
		}
	}
	if !found {
		t.Fatal("replacement was not preserved in quarantine")
	}
}
