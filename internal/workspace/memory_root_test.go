package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func memoryRootWorktrees(t *testing.T) (string, *Workspace, *Workspace) {
	t.Helper()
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
	return home, a, b
}

func TestManagedMemoryRootCASIsPerWorktreeAndIdempotent(t *testing.T) {
	home, a, b := memoryRootWorktrees(t)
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

func TestManagedMemoryRootCASRechecksPolicyAfterPreview(t *testing.T) {
	for _, test := range []struct {
		name   string
		policy Policy
	}{
		{name: "disabled", policy: Policy{}},
		{name: "sensitive", policy: Policy{MemoryEnabled: true, Sensitive: true}},
		{name: "excluded", policy: Policy{MemoryEnabled: true, Excluded: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			home, a, sibling := memoryRootWorktrees(t)
			ctx := context.Background()
			external := t.TempDir()
			if err := SetMemoryRootContext(ctx, a.ProjectID, a.WorktreeID, a.Memory, external); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(home, "brain.db"), "rw"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			binding := func() (*Workspace, ProjectInfo) {
				t.Helper()
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				w, info, err := LookupTxContext(ctx, tx, a.ProjectID, a.WorktreeID)
				if err != nil {
					t.Fatal(err)
				}
				return w, info
			}
			preview, previewInfo := binding()
			if preview.Memory != external || !previewInfo.Policy.MemoryEnabled {
				t.Fatalf("preview was not an enabled external binding: %+v %+v", preview, previewInfo)
			}
			// A different committed transaction revokes policy after a caller's
			// successful preview, before it publishes the verified note transfer.
			revoke, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(test.policy)
			if err != nil {
				revoke.Rollback()
				t.Fatal(err)
			}
			if _, err := revoke.ExecContext(ctx, `UPDATE brain_projects SET policy_json=?,policy_revision=policy_revision+1 WHERE project_id=?`, string(encoded), a.ProjectID); err != nil {
				revoke.Rollback()
				t.Fatal(err)
			}
			if err := revoke.Commit(); err != nil {
				t.Fatal(err)
			}
			_, revokedInfo := binding()
			destination := t.TempDir()
			if err := SetMemoryRootContext(ctx, a.ProjectID, a.WorktreeID, preview.Memory, destination); !errors.Is(err, ErrExcluded) {
				t.Fatalf("revoked policy published external pointer: %v", err)
			}
			retained, retainedInfo := binding()
			if retained.Memory != external || retainedInfo.PolicyRevision != revokedInfo.PolicyRevision {
				t.Fatalf("denied publication changed binding or revision: %+v %+v", retained, retainedInfo)
			}
			// Recovery after a previously committed publication remains
			// idempotent despite revocation and the caller's stale old pointer.
			if err := SetMemoryRootContext(ctx, a.ProjectID, a.WorktreeID, a.Memory, external); err != nil {
				t.Fatal("already-published recovery was denied", err)
			}
			_, recoveredInfo := binding()
			if recoveredInfo.PolicyRevision != revokedInfo.PolicyRevision {
				t.Fatal("idempotent recovery changed the policy revision")
			}
			if err := os.MkdirAll(sibling.Memory, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := SetMemoryRootContext(ctx, a.ProjectID, a.WorktreeID, external, sibling.Memory); !errors.Is(err, ErrExcluded) {
				t.Fatalf("privacy-unbind exception accepted a sibling's private root: %v", err)
			}
			if err := os.MkdirAll(a.Memory, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := SetMemoryRootContext(ctx, a.ProjectID, a.WorktreeID, external, a.Memory); err != nil {
				t.Fatal("privacy policy blocked unbinding to the exact private root", err)
			}
			private, privateInfo := binding()
			if private.Memory != a.Memory || privateInfo.PolicyRevision != revokedInfo.PolicyRevision+1 {
				t.Fatalf("private unbind did not publish atomically: %+v %+v", private, privateInfo)
			}
			unchanged, err := LookupContext(ctx, sibling.ProjectID, sibling.WorktreeID)
			if err != nil {
				t.Fatal(err)
			}
			if unchanged.Memory != sibling.Memory {
				t.Fatalf("binding change moved a sibling's pointer: %+v", unchanged)
			}
		})
	}
}
