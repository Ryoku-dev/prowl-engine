package artifact

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/workspace"
)

func isolatedWorkspaceBrain(t *testing.T) {
	t.Helper()
	t.Setenv("PROWL_BRAIN_HOME", filepath.Join(t.TempDir(), "brain"))
	t.Setenv("XDG_STATE_HOME", t.TempDir())
}

func outputFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func outputStore(t *testing.T, path string) *store.Store {
	t.Helper()
	database, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func workspaceOutputs(t *testing.T, database *store.Store, ws *workspace.Workspace, now *time.Time) *Engine {
	t.Helper()
	engine, err := ForWorkspace(context.Background(), database, ws)
	if err != nil {
		t.Fatal(err)
	}
	engine.Now = func() time.Time { return *now }
	return engine
}

func TestWorkspaceOutputsSurviveLegacyWALMigrationMoveAndAlias(t *testing.T) {
	isolatedWorkspaceBrain(t)
	ctx := context.Background()
	base := t.TempDir()
	root := filepath.Join(base, "original")
	outputFile(t, filepath.Join(root, "go.mod"), "module output-fixture\n")
	legacy, err := workspace.Create(root)
	if err != nil {
		t.Fatal(err)
	}
	source := outputStore(t, legacy.DB)
	wal, err := sql.Open("sqlite3", "file:"+filepath.ToSlash(legacy.DB)+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer wal.Close()
	if _, err := wal.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	oldEngine := &Engine{Store: source, Root: root, Now: func() time.Time { return now }, Retention: time.Minute}
	text := "migrationneedle 🌱γ retained output\n"
	old, err := oldEngine.Ingest(ctx, "old compiler", strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(legacy.DB + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("missing retained WAL fixture: %v", err)
	}
	ws, err := workspace.ResolveContext(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	database := outputStore(t, ws.DB)
	engine := workspaceOutputs(t, database, ws, &now)
	engine.Retention = time.Minute
	view, err := engine.Get(ctx, old.Artifact.ID, 0, 4096)
	if err != nil || view.Text != text || view.Artifact.ID != old.Artifact.ID {
		t.Fatalf("legacy handle after migration = %+v, %v", view, err)
	}
	newOutput, err := engine.Ingest(ctx, "new compiler", strings.NewReader("migrationneedle stable owner"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(newOutput.Artifact.ID, "output:v1/"+ws.ProjectID+"/"+ws.WorktreeID+":") {
		t.Fatalf("unqualified stable handle: %s", newOutput.Artifact.ID)
	}
	if _, err := engine.Get(ctx, strings.TrimPrefix(old.Artifact.ID, "output:"+old.Artifact.Scope+":"), 0, 4096); err == nil {
		t.Fatal("accepted a bare digest as an owner selector")
	}
	if _, err := engine.Get(ctx, old.Artifact.ID, len("migrationneedle ")+1, 10); err == nil {
		t.Fatal("legacy handle bypassed UTF-8 offset guard")
	}
	moved := filepath.Join(base, "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	movedWS, err := workspace.ResolveContext(ctx, moved)
	if err != nil {
		t.Fatal(err)
	}
	if movedWS.ProjectID != ws.ProjectID || movedWS.WorktreeID != ws.WorktreeID || movedWS.DB != ws.DB {
		t.Fatal("move did not retain managed owner and database")
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(moved, alias); err != nil {
		t.Fatal(err)
	}
	aliasWS, err := workspace.ResolveContext(ctx, alias)
	if err != nil {
		t.Fatal(err)
	}
	engine = workspaceOutputs(t, database, aliasWS, &now)
	for _, handle := range []string{old.Artifact.ID, newOutput.Artifact.ID} {
		if _, err := engine.Get(ctx, handle, 0, 4096); err != nil {
			t.Fatalf("handle lost after move/alias: %v", err)
		}
	}
	matches, err := engine.Search(ctx, "migrationneedle", 5)
	if err != nil || len(matches) != 2 {
		t.Fatalf("stable and historical search = %+v, %v", matches, err)
	}
	outputFile(t, filepath.Join(root, "go.mod"), "module replacement\n")
	replacement, err := workspace.ResolveContext(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.ProjectID == ws.ProjectID || replacement.WorktreeID == ws.WorktreeID {
		t.Fatal("old root replacement stole managed identity")
	}
	if _, err := ForWorkspace(ctx, database, replacement); err == nil {
		t.Fatal("replacement rebound a long-lived transport's original store")
	}
	replacementEngine := workspaceOutputs(t, outputStore(t, replacement.DB), replacement, &now)
	for _, handle := range []string{old.Artifact.ID, newOutput.Artifact.ID} {
		if _, err := replacementEngine.Get(ctx, handle, 0, 4096); err == nil {
			t.Fatal("old root replacement recovered another owner's output")
		}
	}
	if matches, err := replacementEngine.Search(ctx, "migrationneedle", 5); err != nil || len(matches) != 0 {
		t.Fatalf("replacement search leaked output: %+v, %v", matches, err)
	}
	now = now.Add(time.Minute)
	for _, handle := range []string{old.Artifact.ID, newOutput.Artifact.ID} {
		if _, err := engine.Get(ctx, handle, 0, 4096); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("expired migrated output visible: %v", err)
		}
	}
	if count, err := engine.Prune(ctx, false); err != nil || count != 2 {
		t.Fatalf("expired alias purge = %d, %v", count, err)
	}
}

func outputGitFixture(t *testing.T, root string) {
	t.Helper()
	for _, dir := range []string{"objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(root, ".git", dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	outputFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	outputFile(t, filepath.Join(root, ".git", "config"), "[core]\n\trepositoryformatversion = 0\n\tbare = false\n")
}

func TestWorkspaceOutputsDenyOtherCloneAndLinkedWorktreeEvenInSameStore(t *testing.T) {
	isolatedWorkspaceBrain(t)
	ctx := context.Background()
	root := t.TempDir()
	outputGitFixture(t, root)
	ws, err := workspace.ResolveContext(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	database := outputStore(t, ws.DB)
	now := time.Now().UTC()
	owner := workspaceOutputs(t, database, ws, &now)
	stable, err := owner.Ingest(ctx, "private", strings.NewReader("ownerneedle stable output"))
	if err != nil {
		t.Fatal(err)
	}
	legacy := &Engine{Store: database, Root: root, Now: func() time.Time { return now }}
	old, err := legacy.Ingest(ctx, "historical", strings.NewReader("ownerneedle historical output"))
	if err != nil {
		t.Fatal(err)
	}
	linked := t.TempDir()
	admin := filepath.Join(root, ".git", "worktrees", "linked")
	outputFile(t, filepath.Join(linked, ".git"), "gitdir: "+admin+"\n")
	outputFile(t, filepath.Join(admin, "commondir"), "../..\n")
	outputFile(t, filepath.Join(admin, "gitdir"), filepath.Join(linked, ".git")+"\n")
	outputFile(t, filepath.Join(admin, "HEAD"), "ref: refs/heads/linked\n")
	clone := t.TempDir()
	outputGitFixture(t, clone)
	for _, foreignRoot := range []string{linked, clone} {
		foreignWS, err := workspace.ResolveContext(ctx, foreignRoot)
		if err != nil {
			t.Fatal(err)
		}
		if foreignWS.WorktreeID == ws.WorktreeID {
			t.Fatal("fixture did not produce a different worktree")
		}
		if _, err := ForWorkspace(ctx, database, foreignWS); err == nil {
			t.Fatal("foreign worktree claimed an already-bound output store")
		}
		foreign := workspaceOutputs(t, outputStore(t, foreignWS.DB), foreignWS, &now)
		for _, handle := range []string{stable.Artifact.ID, old.Artifact.ID} {
			if _, err := foreign.Get(ctx, handle, 0, 4096); err == nil {
				t.Fatal("foreign qualified handle was accepted")
			}
		}
		if matches, err := foreign.Search(ctx, "ownerneedle", 5); err != nil || len(matches) != 0 {
			t.Fatalf("foreign search leaked output: %+v, %v", matches, err)
		}
		if count, err := foreign.Prune(ctx, true); err != nil || count != 0 {
			t.Fatalf("foreign prune touched owner output: %d, %v", count, err)
		}
	}
	if count, err := owner.Prune(ctx, true); err != nil || count != 2 {
		t.Fatalf("owner stable+historical purge = %d, %v", count, err)
	}
	for _, handle := range []string{stable.Artifact.ID, old.Artifact.ID} {
		if _, err := owner.Get(ctx, handle, 0, 4096); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("purged output remains: %v", err)
		}
	}
	if matches, err := owner.Search(ctx, "ownerneedle", 5); err != nil || len(matches) != 0 {
		t.Fatalf("purged FTS output remains: %+v, %v", matches, err)
	}
}

func TestWorkspaceOutputFactoryRejectsUnmanagedAndUnqualifiedAliases(t *testing.T) {
	engine, _ := fixture(t)
	for _, ws := range []*workspace.Workspace{
		nil,
		{Root: engine.Root},
		{Root: engine.Root, ProjectID: strings.Repeat("a", 32), WorktreeID: strings.Repeat("b", 32), LegacyScopes: []string{"v1/foreign/owner"}},
	} {
		if _, err := ForWorkspace(context.Background(), engine.Store, ws); err == nil {
			t.Fatalf("accepted invalid workspace: %+v", ws)
		}
	}
}

func TestWorkspaceOutputsRetentionIncludesHistoricalScopes(t *testing.T) {
	isolatedWorkspaceBrain(t)
	ctx := context.Background()
	root := t.TempDir()
	outputFile(t, filepath.Join(root, "go.mod"), "module retained-output\n")
	ws, err := workspace.ResolveContext(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	database := outputStore(t, ws.DB)
	now := time.Now().UTC()
	oldEngine := &Engine{Store: database, Root: root, Now: func() time.Time { return now }}
	old, err := oldEngine.Ingest(ctx, "historical", strings.NewReader("🌱"))
	if err != nil {
		t.Fatal(err)
	}
	engine := workspaceOutputs(t, database, ws, &now)
	engine.MaxBytes = 5
	now = now.Add(time.Second)
	current, err := engine.Ingest(ctx, "current", strings.NewReader("γ"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Get(ctx, old.Artifact.ID, 0, 4096); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("historical output escaped owner byte cap: %v", err)
	}
	if _, err := engine.Get(ctx, current.Artifact.ID, 0, 1); err == nil {
		t.Fatal("stable output bypassed UTF-8 window guard")
	}
	if _, err := engine.Ingest(ctx, "binary", strings.NewReader(string([]byte{0xff}))); err == nil {
		t.Fatal("managed engine accepted binary input")
	}
	if _, err := engine.Ingest(ctx, "too large", strings.NewReader("🌱γ")); err == nil {
		t.Fatal("managed engine ignored its retention byte cap")
	}
	if count, err := engine.Prune(ctx, true); err != nil || count != 1 {
		t.Fatalf("managed output purge = %d, %v", count, err)
	}
}
