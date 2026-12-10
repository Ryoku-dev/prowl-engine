package workspace

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestManagedMemoryRootCASIsPerWorktreeAndIdempotent(t *testing.T) {
	home := isolateBrain(t)
	primary := t.TempDir()
	gitFixture(t, primary)
	linked := t.TempDir()
	admin := filepath.Join(primary, ".git", "worktrees", "linked")
	writeFixture(t, filepath.Join(linked, ".git"), "gitdir: "+admin+"\n")
	writeFixture(t, filepath.Join(admin, "commondir"), "../..\n")
	writeFixture(t, filepath.Join(admin, "gitdir"), filepath.Join(linked, ".git")+"\n")
	writeFixture(t, filepath.Join(admin, "HEAD"), "ref: refs/heads/linked\n")
	a, err := LocateContext(context.Background(), primary)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LocateContext(context.Background(), linked)
	if err != nil {
		t.Fatal(err)
	}
	if a.ProjectID != b.ProjectID {
		t.Fatal("fixture did not share repository")
	}
	vault := t.TempDir()
	if err := SetPolicyContext(context.Background(), a.ProjectID, Policy{MemoryEnabled: true, VaultPath: vault}); err != nil {
		t.Fatal(err)
	}
	before, err := LookupContext(context.Background(), a.ProjectID, a.WorktreeID)
	if err != nil {
		t.Fatal(err)
	}
	if before.Memory != a.Memory {
		t.Fatal("project policy silently rebound notebook")
	}
	bound := filepath.Join(vault, "dedicated")
	writeFixture(t, filepath.Join(bound, "owned.md"), "verified transferred note\n")
	if err := SetMemoryRootContext(context.Background(), a.ProjectID, a.WorktreeID, a.Memory, bound); err != nil {
		t.Fatal(err)
	}
	if err := SetMemoryRootContext(context.Background(), a.ProjectID, a.WorktreeID, a.Memory, bound); err != nil {
		t.Fatal("retry was not idempotent", err)
	}
	found, err := LookupContext(context.Background(), a.ProjectID, a.WorktreeID)
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := LookupContext(context.Background(), b.ProjectID, b.WorktreeID)
	if err != nil {
		t.Fatal(err)
	}
	if found.Memory != bound || sibling.Memory != b.Memory {
		t.Fatalf("bindings coalesced: %+v %+v", found, sibling)
	}
	other := t.TempDir()
	if err := SetMemoryRootContext(context.Background(), a.ProjectID, a.WorktreeID, a.Memory, other); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("stale root CAS = %v", err)
	}
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(home, "brain.db"), "rw"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	transactional, info, err := LookupTxContext(context.Background(), tx, a.ProjectID, a.WorktreeID)
	if err != nil || transactional.Memory != bound || info.PolicyRevision != 3 {
		t.Fatalf("binding/revision not atomic: %+v %+v %v", transactional, info, err)
	}
	if data, err := os.ReadFile(filepath.Join(bound, "owned.md")); err != nil || string(data) != "verified transferred note\n" {
		t.Fatal("pointer update changed canonical bytes", err)
	}
}
