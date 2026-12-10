package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func artifactScopeStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func artifactScopeRow(id, scope, body string, created int64) OutputArtifact {
	return OutputArtifact{ID: id, Scope: scope, Title: "output", Body: body, Bytes: len(body), Lines: 1, CreatedAt: created, ExpiresAt: 100}
}

func TestArtifactScopesApplyOwnerWideItemAndByteRetention(t *testing.T) {
	for _, tc := range []struct {
		name         string
		items, bytes int
	}{
		{"items", 2, 100},
		{"bytes", 10, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s := artifactScopeStore(t)
			for _, row := range []OutputArtifact{
				artifactScopeRow("oldest", "legacy-one", "old", 1),
				artifactScopeRow("older", "legacy-two", "🌱", 2),
				artifactScopeRow("foreign", "other-owner", "private", 1),
			} {
				if err := s.PutArtifact(ctx, row, 10, 100); err != nil {
					t.Fatal(err)
				}
			}
			// Two UTF-8 bodies use six bytes, not three characters.
			latest := artifactScopeRow("current", "stable", "γ", 3)
			scopes := []string{"stable", "legacy-one", "legacy-two"}
			if err := s.PutArtifactScopes(ctx, scopes, latest, tc.items, tc.bytes); err != nil {
				t.Fatal(err)
			}
			if _, err := s.GetArtifact(ctx, "legacy-one", "oldest", 4); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("old alias bypassed owner retention: %v", err)
			}
			for _, key := range [][2]string{{"legacy-two", "older"}, {"stable", "current"}, {"other-owner", "foreign"}} {
				if _, err := s.GetArtifact(ctx, key[0], key[1], 4); err != nil {
					t.Fatalf("retention removed eligible/foreign output %v: %v", key, err)
				}
			}
			tooBig := artifactScopeRow("oversized", "stable", "🌱γx", 4)
			if err := s.PutArtifactScopes(ctx, scopes, tooBig, 10, 6); err == nil {
				t.Fatal("accepted output larger than the byte cap")
			}
			if _, err := s.GetArtifact(ctx, "stable", "current", 4); err != nil {
				t.Fatalf("rejected input changed retained rows: %v", err)
			}
		})
	}
}

func TestArtifactScopesConflictsAndUnauthorizedWritesAreAtomic(t *testing.T) {
	ctx := context.Background()
	s := artifactScopeStore(t)
	expired := artifactScopeRow("expired", "legacy", "historical", 1)
	expired.ExpiresAt = 2
	foreign := artifactScopeRow("collision", "foreign", "private", 1)
	for _, row := range []OutputArtifact{expired, foreign} {
		if err := s.PutArtifact(ctx, row, 10, 100); err != nil {
			t.Fatal(err)
		}
	}
	collision := artifactScopeRow("collision", "stable", "replacement", 3)
	if err := s.PutArtifactScopes(ctx, []string{"stable", "legacy"}, collision, 1, 100); err == nil {
		t.Fatal("foreign ID collision was silently adopted")
	}
	if err := s.PutArtifactScopes(ctx, []string{"stable", "legacy"}, foreign, 1, 100); err == nil {
		t.Fatal("write outside explicit owner selection succeeded")
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM output_artifacts WHERE id='expired'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("conflict partially pruned owner rows: %d, %v", count, err)
	}
	got, err := s.GetArtifact(ctx, "foreign", "collision", 3)
	if err != nil || got.Body != foreign.Body || got.ExpiresAt != foreign.ExpiresAt {
		t.Fatalf("conflict changed foreign output: %+v, %v", got, err)
	}
	if err := s.PutArtifactScopes(ctx, []string{"stable", "legacy"}, artifactScopeRow("fresh", "stable", "new", 3), 10, 100); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM output_artifacts WHERE id='expired'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("successful write did not prune expired alias: %d, %v", count, err)
	}
}

func TestArtifactScopesRankAfterOwnerAndExpiryFiltering(t *testing.T) {
	ctx := context.Background()
	s := artifactScopeStore(t)
	for _, row := range []OutputArtifact{
		artifactScopeRow("stable-weak", "stable", strings.Repeat("noise ", 100)+"needle", 1),
		artifactScopeRow("legacy-best", "legacy", "needle", 2),
		artifactScopeRow("foreign-best", "foreign", "needle", 3),
	} {
		if err := s.PutArtifact(ctx, row, 10, 10000); err != nil {
			t.Fatal(err)
		}
	}
	matches, err := s.SearchArtifactScopes(ctx, []string{"stable", "legacy"}, "needle", 4, 1)
	if err != nil || len(matches) != 1 || matches[0].ID != "legacy-best" {
		t.Fatalf("owner-wide ranking/limit = %+v, %v", matches, err)
	}
	matches, err = s.SearchArtifactScopes(ctx, []string{"stable", "legacy"}, "needle", 100, 1)
	if err != nil || len(matches) != 0 {
		t.Fatalf("expiry applied after ranking: %+v, %v", matches, err)
	}
	matches, err = s.SearchArtifactScopes(ctx, []string{"unknown') OR 1=1 --"}, "needle", 4, 1)
	if err != nil || len(matches) != 0 {
		t.Fatalf("scope was not a bound SQL value: %+v, %v", matches, err)
	}
}

func TestArtifactScopesPurgeAliasesAndFTSWithoutDeletingForeignOutput(t *testing.T) {
	ctx := context.Background()
	s := artifactScopeStore(t)
	for _, row := range []OutputArtifact{
		artifactScopeRow("stable", "stable", "ownedpurgetoken", 1),
		artifactScopeRow("legacy", "legacy", "ownedpurgetoken", 1),
		artifactScopeRow("foreign", "foreign", "foreignpurgetoken", 1),
	} {
		if err := s.PutArtifact(ctx, row, 10, 100); err != nil {
			t.Fatal(err)
		}
	}
	if count, err := s.PruneArtifactScopes(ctx, []string{"stable", "legacy"}, 2, true); err != nil || count != 2 {
		t.Fatalf("alias purge = %d, %v", count, err)
	}
	if _, err := s.GetArtifact(ctx, "foreign", "foreign", 2); err != nil {
		t.Fatalf("foreign output deleted: %v", err)
	}
	for _, command := range []string{"optimize", "rebuild"} {
		if _, err := s.db.Exec(`INSERT INTO output_artifacts_fts(output_artifacts_fts) VALUES(?)`, command); err != nil {
			t.Fatal(err)
		}
		var count int
		if err := s.db.QueryRow(`SELECT count(*) FROM output_artifacts_fts WHERE output_artifacts_fts MATCH 'ownedpurgetoken'`).Scan(&count); err != nil || count != 0 {
			t.Fatalf("purged search content returned after %s: %d, %v", command, count, err)
		}
	}
}

func TestArtifactScopesRefuseImplicitAllSelection(t *testing.T) {
	ctx := context.Background()
	s := artifactScopeStore(t)
	for _, scopes := range [][]string{nil, {}, {""}, {"stable", ""}} {
		if err := s.PutArtifactScopes(ctx, scopes, artifactScopeRow("new", "stable", "body", 1), 1, 100); err == nil {
			t.Fatal("write accepted implicit or empty scope")
		}
		if _, err := s.SearchArtifactScopes(ctx, scopes, "body", 2, 1); err == nil {
			t.Fatal("search accepted implicit or empty scope")
		}
		if _, err := s.PruneArtifactScopes(ctx, scopes, 2, true); err == nil {
			t.Fatal("purge accepted implicit or empty scope")
		}
	}
}

func TestArtifactStoreOwnerClaimPersistsAndRejectsReplacement(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	owner := "v1/project/worktree"
	if err := s.BindArtifactOwner(ctx, owner); err != nil {
		s.Close()
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.BindArtifactOwner(ctx, owner); err != nil {
		t.Fatalf("same owner could not reopen retained output: %v", err)
	}
	if err := s.BindArtifactOwner(ctx, "v1/replacement/worktree"); err == nil {
		t.Fatal("replacement claimed an existing owner's retained store")
	}
	var got string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key='output_artifact_owner'`).Scan(&got); err != nil || got != owner {
		t.Fatalf("conflicting claim changed owner: %q, %v", got, err)
	}
}

func TestArtifactScopesConcurrentWritersKeepOneOwnerRetentionLimit(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := first.EnsureArtifacts(ctx); err != nil {
		t.Fatal(err)
	}
	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	start := make(chan struct{})
	results := make(chan error, 2)
	for i, s := range []*Store{first, second} {
		go func(i int, s *Store) {
			<-start
			scope := []string{"stable", "legacy"}[i]
			results <- s.PutArtifactScopes(ctx, []string{"stable", "legacy"}, artifactScopeRow(scope, scope, "body", int64(i+1)), 1, 100)
		}(i, s)
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := first.GetArtifact(ctx, "stable", "stable", 3); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("older concurrent output escaped cap: %v", err)
	}
	if _, err := first.GetArtifact(ctx, "legacy", "legacy", 3); err != nil {
		t.Fatalf("newer concurrent output lost: %v", err)
	}
}
