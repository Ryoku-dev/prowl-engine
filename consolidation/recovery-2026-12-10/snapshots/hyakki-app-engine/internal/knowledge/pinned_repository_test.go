package knowledge

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestPinnedRepositoryOperationsAfterDirectoryReplacement(t *testing.T) {
	parent, other := t.TempDir(), t.TempDir()
	dir := filepath.Join(parent, "knowledge")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "a.md"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	repo := NewPinnedRepository(root, &atomicTestCodec{})
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, dir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	data, err := repo.ReadBundleFile("a.md")
	if err != nil || string(data) != "original" {
		t.Fatalf("read %q: %v", data, err)
	}
	docs, err := repo.ListContextBounded(context.Background(), ListLimits{Documents: 10, Entries: 10})
	if err != nil || len(docs) != 1 {
		t.Fatalf("list %v: %v", docs, err)
	}
	if err := repo.Write(&Document{Path: "a.md", Title: "Updated", Type: "Note"}); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(other, "a.md"))
	if err != nil || string(data) != "outside" {
		t.Fatalf("outside modified %q: %v", data, err)
	}
}

func TestPinnedInboxReadsAndMetadataWritesAfterReplacement(t *testing.T) {
	parent, other := t.TempDir(), t.TempDir()
	dir := filepath.Join(parent, "inbox")
	id := "proposal1"
	if err := os.MkdirAll(filepath.Join(dir, id), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(other, id), 0700); err != nil {
		t.Fatal(err)
	}
	original := `{"id":"proposal1","status":"proposed"}`
	if err := os.WriteFile(filepath.Join(dir, id, "proposal.json"), []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, id, "proposal.json"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	inbox := &ReviewInbox{Root: dir, pinnedRoot: root}
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, dir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	proposal, err := inbox.load(id)
	if err != nil || proposal.Status != "proposed" {
		t.Fatalf("load %+v: %v", proposal, err)
	}
	proposal.Status = "rejected"
	if err := inbox.writeProposal(proposal); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(other, id, "proposal.json"))
	if err != nil || string(data) != "outside" {
		t.Fatalf("outside changed %q: %v", data, err)
	}
}
