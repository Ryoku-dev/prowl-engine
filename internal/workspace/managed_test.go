package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/flock"
	"github.com/neur0map/prowl/internal/config"
)

func isolateBrain(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "brain")
	t.Setenv("PROWL_BRAIN_HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	return home
}

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func gitFixture(t *testing.T, root string) {
	t.Helper()
	for _, name := range []string{"objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(root, ".git", name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFixture(t, filepath.Join(root, ".git", "config"), "[core]\n\trepositoryformatversion = 0\n\tbare = false\n")
	writeFixture(t, filepath.Join(root, "main.go"), "package main\n")
}

func sourceBytes(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestManagedZeroInitGitDoesNotWriteSource(t *testing.T) {
	home := isolateBrain(t)
	root := t.TempDir()
	gitFixture(t, root)
	start := filepath.Join(root, "nested", "module")
	writeFixture(t, filepath.Join(start, "go.mod"), "module nested\ngo 1.25\n")
	before := sourceBytes(t, root)
	w, err := ResolveContext(context.Background(), start)
	if err != nil {
		t.Fatal(err)
	}
	if w.Root != root || w.ProjectID == "" || w.WorktreeID == "" {
		t.Fatalf("identity = %+v", w)
	}
	if w.DB != filepath.Join(home, "indexes", w.ProjectID, w.WorktreeID, "index.db") {
		t.Fatalf("DB = %s", w.DB)
	}
	if w.Path != filepath.Join(home, "projects", w.ProjectID, "settings") || w.Memory != filepath.Join(home, "notes", "projects", w.ProjectID, "worktrees", w.WorktreeID) {
		t.Fatalf("canonical paths = %+v", w)
	}
	if !reflect.DeepEqual(before, sourceBytes(t, root)) {
		t.Fatal("automatic resolution changed source files")
	}
	for _, name := range []string{Dir, ".gitignore"} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("created %s: %v", name, err)
		}
	}
	for _, name := range []string{"config.toml", "rules.toml", "learning.toml"} {
		if _, err := os.Lstat(filepath.Join(w.Path, name)); !os.IsNotExist(err) {
			t.Fatalf("created default %s: %v", name, err)
		}
	}
	if _, err := os.Stat(w.DB); !os.IsNotExist(err) {
		t.Fatalf("resolution unexpectedly indexed source: %v", err)
	}
}

func TestManagedRecognizedAndExplicitMarkerlessProjects(t *testing.T) {
	home := isolateBrain(t)
	unknown := t.TempDir()
	if _, err := Resolve(unknown); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown project: %v", err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("failed discovery created global state: %v", err)
	}
	w, err := AttachContext(context.Background(), unknown)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Resolve(unknown)
	if err != nil || again.WorktreeID != w.WorktreeID {
		t.Fatalf("attachment not discoverable: %+v %v", again, err)
	}
	if entries, err := os.ReadDir(unknown); err != nil || len(entries) != 0 {
		t.Fatalf("attachment wrote source: %v %v", entries, err)
	}
	project := t.TempDir()
	writeFixture(t, filepath.Join(project, "pyproject.toml"), "[project]\nname='recognized'\n")
	if recognized, err := Resolve(project); err != nil || recognized.Root != project {
		t.Fatalf("recognized project: %+v %v", recognized, err)
	}
}

func TestManagedNestedCanonicalAndMalformedBoundaries(t *testing.T) {
	isolateBrain(t)
	outer := t.TempDir()
	gitFixture(t, outer)
	if _, err := Create(outer); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(outer, "nested")
	writeFixture(t, filepath.Join(nested, Dir, "config.toml"), "languages = ['python']\n[ai]\nenabled = false\n")
	writeFixture(t, filepath.Join(nested, Dir, "learning.toml"), "enabled = false\n")
	writeFixture(t, filepath.Join(nested, Dir, "rules.toml"), "[[rule]]\nname='local'\nkind='custom'\n")
	writeFixture(t, filepath.Join(nested, Dir, "knowledge", "reviewed.md"), "reviewed bytes\n")
	before := sourceBytes(t, nested)
	w, err := Resolve(nested)
	if err != nil {
		t.Fatal(err)
	}
	if w.Root != nested || w.LegacyPath != filepath.Join(nested, Dir) || w.Path != w.LegacyPath {
		t.Fatalf("nested precedence = %+v", w)
	}
	cfg, err := config.LoadContext(context.Background(), w.Path)
	if err != nil || cfg.AI.Enabled || !reflect.DeepEqual(cfg.Languages, []string{"python"}) {
		t.Fatalf("legacy config = %+v %v", cfg, err)
	}
	if !reflect.DeepEqual(before, sourceBytes(t, nested)) {
		t.Fatal("legacy canonical bytes changed")
	}
	writeFixture(t, filepath.Join(nested, Dir, "config.toml"), "[broken\n")
	if _, err := Resolve(nested); err == nil {
		t.Fatal("malformed nested config fell through to ancestor")
	}
	for _, marker := range []string{"gitdir: missing\n", "gitdir: a\ngitdir: b\n", "gitdir: \x00bad\n", strings.Repeat("x", int(maxGitMetadataBytes)+1)} {
		child := filepath.Join(outer, "boundary")
		writeFixture(t, filepath.Join(child, ".git"), marker)
		writeFixture(t, filepath.Join(child, "go.mod"), "module boundary\n")
		if _, err := Resolve(child); !errors.Is(err, ErrNotFound) {
			t.Fatalf("malformed boundary inherited outer project: %v", err)
		}
	}
}

func TestManagedWorktreesShareProjectNotDerivedState(t *testing.T) {
	isolateBrain(t)
	primary := t.TempDir()
	gitFixture(t, primary)
	linked := t.TempDir()
	admin := filepath.Join(primary, ".git", "worktrees", "linked")
	writeFixture(t, filepath.Join(linked, ".git"), "gitdir: "+admin+"\n")
	writeFixture(t, filepath.Join(admin, "commondir"), "../..\n")
	writeFixture(t, filepath.Join(admin, "gitdir"), filepath.Join(linked, ".git")+"\n")
	writeFixture(t, filepath.Join(admin, "HEAD"), "ref: refs/heads/linked\n")
	beforePrimary, beforeLinked := sourceBytes(t, primary), sourceBytes(t, linked)
	a, err := Resolve(primary)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Resolve(linked)
	if err != nil {
		t.Fatal(err)
	}
	if a.ProjectID != b.ProjectID || a.WorktreeID == b.WorktreeID || a.DB == b.DB || a.Derived == b.Derived || a.Memory == b.Memory {
		t.Fatalf("worktree isolation: %+v %+v", a, b)
	}
	if !reflect.DeepEqual(beforePrimary, sourceBytes(t, primary)) || !reflect.DeepEqual(beforeLinked, sourceBytes(t, linked)) {
		t.Fatal("worktree discovery modified Git metadata")
	}
	clone := t.TempDir()
	gitFixture(t, clone)
	c, err := Resolve(clone)
	if err != nil {
		t.Fatal(err)
	}
	if c.ProjectID == a.ProjectID || c.WorktreeID == a.WorktreeID {
		t.Fatal("independent repository merged by identical content")
	}
}

func TestManagedMoveAliasAndOldPathReplacement(t *testing.T) {
	isolateBrain(t)
	base := t.TempDir()
	old := filepath.Join(base, "old")
	gitFixture(t, old)
	a, err := Resolve(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(a.Memory, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(a.Memory, "durable.md"), "private memory\n")
	moved := filepath.Join(base, "moved")
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	b, err := Resolve(moved)
	if err != nil {
		t.Fatal(err)
	}
	if b.ProjectID != a.ProjectID || b.WorktreeID != a.WorktreeID || b.DB != a.DB || b.Memory != a.Memory {
		t.Fatalf("move lost identity: %+v %+v", a, b)
	}
	if !containsScope(b.LegacyScopes, pathScope(old)) || !containsScope(b.LegacyScopes, pathScope(moved)) {
		t.Fatalf("move aliases = %v", b.LegacyScopes)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(moved, alias); err != nil {
		t.Fatal(err)
	}
	c, err := Resolve(alias)
	if err != nil {
		t.Fatal(err)
	}
	if c.Root != moved || c.WorktreeID != a.WorktreeID {
		t.Fatalf("symlink alias = %+v", c)
	}
	gitFixture(t, old)
	replacement, err := Resolve(old)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.ProjectID == a.ProjectID || replacement.WorktreeID == a.WorktreeID {
		t.Fatal("replacement stole previous path identity")
	}
	if _, err := os.Stat(filepath.Join(b.Memory, "durable.md")); err != nil {
		t.Fatal(err)
	}
}

func containsScope(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func TestManagedNoncreatingLookupAndUnavailableMemory(t *testing.T) {
	home := isolateBrain(t)
	if _, err := ProjectsContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := List(); err != nil {
		t.Fatal(err)
	}
	if _, err := LookupContext(context.Background(), "missing", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("lookup/list created state: %v", err)
	}
	root := t.TempDir()
	gitFixture(t, root)
	w, err := Resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(w.Memory, "durable.md"), "keep\n")
	if err := os.Rename(root, root+"-offline"); err != nil {
		t.Fatal(err)
	}
	projects, err := ProjectsContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].Available || projects[0].WorktreeID != w.WorktreeID {
		t.Fatalf("unavailable project dropped: %+v", projects)
	}
	found, err := LookupContext(context.Background(), w.ProjectID, w.WorktreeID)
	if err != nil || found.Memory != w.Memory {
		t.Fatalf("unavailable lookup: %+v %v", found, err)
	}
	removed, err := Remove(root)
	if err != nil || !removed {
		t.Fatalf("remove: %v %v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(w.Memory, "durable.md")); err != nil {
		t.Fatal("unregister deleted memory", err)
	}
}

func TestManagedConcurrentClaimAndCanceledLock(t *testing.T) {
	home := isolateBrain(t)
	root := t.TempDir()
	gitFixture(t, root)
	const n = 12
	results := make([]*Workspace, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(i int) { defer wg.Done(); results[i], errs[i] = LocateContext(context.Background(), root) }(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
		if results[i].WorktreeID != results[0].WorktreeID || results[i].ProjectID != results[0].ProjectID {
			t.Fatal("concurrent claim split identity")
		}
	}
	if _, err := os.Stat(results[0].Derived); !os.IsNotExist(err) {
		t.Fatalf("lightweight resolution prepared an index: %v", err)
	}
	lock := flock.New(filepath.Join(home, "catalog.lock"))
	if err := lock.Lock(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	other := t.TempDir()
	gitFixture(t, other)
	_, err := ResolveContext(ctx, other)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled claim = %v", err)
	}
	if err := lock.Unlock(); err != nil {
		t.Fatal(err)
	}
	projects, err := ProjectsContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 {
		t.Fatalf("canceled resolver left a mutator/claim: %+v", projects)
	}
}

func TestManagedPolicyAndTransactionalBinding(t *testing.T) {
	home := isolateBrain(t)
	root := t.TempDir()
	gitFixture(t, root)
	w, err := LocateContext(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetPolicyContext(context.Background(), w.ProjectID, Policy{MemoryEnabled: true, Sensitive: true, ShareReusable: true, VaultPath: "ignored"}); err != nil {
		t.Fatal(err)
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
	bound, info, err := LookupTxContext(context.Background(), tx, w.ProjectID, w.WorktreeID)
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if bound.Memory != w.Memory || !info.Policy.Sensitive || info.Policy.MemoryEnabled || info.Policy.ShareReusable || info.Policy.VaultPath != "" || info.PolicyRevision != 2 {
		t.Fatalf("current transactional privacy binding: %+v", info)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := SetPolicyContext(context.Background(), w.ProjectID, Policy{Excluded: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(root); !errors.Is(err, ErrExcluded) {
		t.Fatalf("excluded project resolved: %v", err)
	}
	projects, err := ProjectsContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if projects[0].PolicyRevision != 3 || !projects[0].Policy.Excluded {
		t.Fatalf("policy version = %+v", projects)
	}
	if _, err := os.Stat(w.Derived); !os.IsNotExist(err) {
		t.Fatalf("excluded project prepared index: %v", err)
	}
}

func TestManagedRegistryImportRetainsMissingProjects(t *testing.T) {
	home := isolateBrain(t)
	present := t.TempDir()
	gitFixture(t, present)
	missing := filepath.Join(t.TempDir(), "missing")
	path, _ := registryPath()
	entries := []Entry{{Root: present, CreatedAt: 10, AI: false}, {Root: missing, CreatedAt: 20, AI: true}, {Root: present, CreatedAt: 5, AI: true}}
	data, _ := json.Marshal(entries)
	writeFixture(t, path, string(data))
	projects, err := ProjectsContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 2 {
		t.Fatalf("legacy noncreating list: %+v", projects)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("legacy listing created catalog")
	}
	if _, err := Resolve(present); err != nil {
		t.Fatal(err)
	}
	projects, err = ProjectsContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 2 {
		t.Fatalf("import dropped missing project: %+v", projects)
	}
	var missingID string
	for _, project := range projects {
		if project.Root == missing {
			missingID = project.WorktreeID
			if project.Available {
				t.Fatal("missing project available")
			}
		}
	}
	gitFixture(t, missing)
	returned, err := Resolve(missing)
	if err != nil {
		t.Fatal(err)
	}
	if returned.WorktreeID != missingID {
		t.Fatal("returning legacy root lost its reserved identity")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(data) {
		t.Fatalf("legacy registry bytes rewritten: %v", err)
	}
}

func TestManagedExplicitRelocationRejectsLiveAndClaimedCopies(t *testing.T) {
	isolateBrain(t)
	old := filepath.Join(t.TempDir(), "old")
	gitFixture(t, old)
	w, err := Resolve(old)
	if err != nil {
		t.Fatal(err)
	}
	copy := t.TempDir()
	gitFixture(t, copy)
	if _, err := RelocateContext(context.Background(), w.ProjectID, w.WorktreeID, copy); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("live copy relocation: %v", err)
	}
	if err := os.RemoveAll(old); err != nil {
		t.Fatal(err)
	}
	moved, err := RelocateContext(context.Background(), w.ProjectID, w.WorktreeID, copy)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ProjectID != w.ProjectID || moved.WorktreeID != w.WorktreeID || moved.Memory != w.Memory {
		t.Fatalf("explicit relocation lost identity: %+v", moved)
	}
	other := t.TempDir()
	gitFixture(t, other)
	if _, err := Resolve(other); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(copy); err != nil {
		t.Fatal(err)
	}
	if _, err := RelocateContext(context.Background(), w.ProjectID, w.WorktreeID, other); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("claimed copy relocation: %v", err)
	}
}

func TestManagedHomeStorageAndSymlinkMetadataBoundaries(t *testing.T) {
	brain := isolateBrain(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	gitFixture(t, home)
	if _, err := Resolve(home); !errors.Is(err, ErrNotFound) {
		t.Fatalf("implicitly attached home: %v", err)
	}
	gitFixture(t, brain)
	if _, err := Resolve(brain); !errors.Is(err, ErrNotFound) {
		t.Fatalf("implicitly attached brain storage: %v", err)
	}
	outer := t.TempDir()
	if _, err := Create(outer); err != nil {
		t.Fatal(err)
	}
	real := t.TempDir()
	gitFixture(t, real)
	child := filepath.Join(outer, "child")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(real, ".git"), filepath.Join(child, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(child); !errors.Is(err, ErrNotFound) {
		t.Fatalf("symlinked Git marker inherited project: %v", err)
	}
	if err := os.Remove(filepath.Join(child, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outer, Dir), filepath.Join(child, Dir)); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(child); !errors.Is(err, ErrNotFound) {
		t.Fatalf("symlinked local settings inherited project: %v", err)
	}
}

func TestManagedMalformedAndSymlinkLegacyRegistryFailClosed(t *testing.T) {
	brain := isolateBrain(t)
	path, _ := registryPath()
	writeFixture(t, path, "[not-json")
	root := t.TempDir()
	gitFixture(t, root)
	if _, err := Resolve(root); err == nil {
		t.Fatal("malformed old registry silently discarded")
	}
	// The catalog may contain its own schema, but import is not marked complete
	// and a corrected legacy file can be retried without losing entries.
	writeFixture(t, path, "[]")
	if _, err := Resolve(root); err != nil {
		t.Fatal("registry import retry failed", err)
	}
	if _, err := os.Stat(filepath.Join(brain, "brain.db")); err != nil {
		t.Fatal(err)
	}
	isolateBrain(t)
	path, _ = registryPath()
	target := filepath.Join(t.TempDir(), "registry.json")
	writeFixture(t, target, "[]")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := List(); err == nil {
		t.Fatal("symlink legacy registry accepted")
	}
}

func TestManagedRelocationRejectsLiveSourceWithChangedGitMetadata(t *testing.T) {
	for _, change := range []string{"removed", "replaced", "malformed"} {
		t.Run(change, func(t *testing.T) {
			isolateBrain(t)
			old := filepath.Join(t.TempDir(), "old")
			gitFixture(t, old)
			w, err := Resolve(old)
			if err != nil {
				t.Fatal(err)
			}
			writeFixture(t, filepath.Join(w.Memory, "durable.md"), "original private memory\n")
			copy := t.TempDir()
			gitFixture(t, copy)
			switch change {
			case "removed":
				if err := os.RemoveAll(filepath.Join(old, ".git")); err != nil {
					t.Fatal(err)
				}
			case "replaced":
				if err := os.Rename(filepath.Join(old, ".git"), filepath.Join(t.TempDir(), "original-git")); err != nil {
					t.Fatal(err)
				}
				gitFixture(t, old)
			case "malformed":
				writeFixture(t, filepath.Join(old, ".git", "HEAD"), "invalid Git HEAD\n")
			}
			if _, err := RelocateContext(context.Background(), w.ProjectID, w.WorktreeID, copy); !errors.Is(err, ErrIdentityConflict) {
				t.Fatalf("live source with %s Git metadata transferred identity: %v", change, err)
			}
			retained, err := LookupContext(context.Background(), w.ProjectID, w.WorktreeID)
			if err != nil {
				t.Fatal(err)
			}
			if retained.Root != old || retained.Memory != w.Memory {
				t.Fatalf("refused relocation changed binding: %+v", retained)
			}
			if data, err := os.ReadFile(filepath.Join(retained.Memory, "durable.md")); err != nil || string(data) != "original private memory\n" {
				t.Fatalf("refused relocation lost owner memory: %q %v", data, err)
			}
		})
	}
}

func TestManagedRelocationPreservesIdentityForSourceAliasesAndMoves(t *testing.T) {
	for _, change := range []string{"alias", "move"} {
		t.Run(change, func(t *testing.T) {
			isolateBrain(t)
			base := t.TempDir()
			old := filepath.Join(base, "old")
			gitFixture(t, old)
			w, err := Resolve(old)
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(base, change)
			canonical := old
			if change == "alias" {
				if err := os.Symlink(old, target); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Rename(old, target); err != nil {
					t.Fatal(err)
				}
				canonical = target
			}
			moved, err := RelocateContext(context.Background(), w.ProjectID, w.WorktreeID, target)
			if err != nil {
				t.Fatal(err)
			}
			if moved.Root != canonical || moved.ProjectID != w.ProjectID || moved.WorktreeID != w.WorktreeID || moved.Memory != w.Memory {
				t.Fatalf("%s lost source identity: %+v", change, moved)
			}
		})
	}
}

func TestManagedRelocationRejectsOldPathReplacement(t *testing.T) {
	isolateBrain(t)
	base := t.TempDir()
	old := filepath.Join(base, "old")
	gitFixture(t, old)
	w, err := Resolve(old)
	if err != nil {
		t.Fatal(err)
	}
	actual := filepath.Join(base, "actual-move")
	if err := os.Rename(old, actual); err != nil {
		t.Fatal(err)
	}
	gitFixture(t, old)
	if _, err := RelocateContext(context.Background(), w.ProjectID, w.WorktreeID, old); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("old-path replacement adopted prior identity: %v", err)
	}
	moved, err := RelocateContext(context.Background(), w.ProjectID, w.WorktreeID, actual)
	if err != nil {
		t.Fatal(err)
	}
	if moved.Root != actual || moved.WorktreeID != w.WorktreeID || moved.ProjectID != w.ProjectID || moved.Memory != w.Memory {
		t.Fatalf("replacement prevented genuine move from retaining identity: %+v", moved)
	}
	replacement, err := Resolve(old)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.ProjectID == w.ProjectID || replacement.WorktreeID == w.WorktreeID || replacement.Memory == w.Memory {
		t.Fatalf("replacement stole moved source memory: %+v", replacement)
	}
}
