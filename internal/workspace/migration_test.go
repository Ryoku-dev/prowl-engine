package workspace

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gofrs/flock"
	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/store"
)

func legacyStore(t *testing.T, root string) (*Workspace, *store.Store, *sql.DB) {
	t.Helper()
	w, err := Create(root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	db, err := sql.Open("sqlite3", sqliteDSN(w.DB, "rw"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE retained_proposal_state(id TEXT PRIMARY KEY,decision TEXT); INSERT INTO retained_proposal_state VALUES('review-id','accepted'); INSERT OR REPLACE INTO meta(key,value) VALUES('index_version','legacy-generation'),('index_state','complete'),('cli_sig','old-cli');`); err != nil {
		t.Fatal(err)
	}
	return w, s, db
}

func TestManagedMigrationIncludesWALAllRetainedTablesAndLegacyIdentity(t *testing.T) {
	isolateBrain(t)
	root := t.TempDir()
	legacy, source, db := legacyStore(t, root)
	scope := pathScope(root)
	artifact := store.OutputArtifact{ID: "retained-output", Scope: scope, Title: "original", Body: "retained WAL body", Bytes: 17, Lines: 1, Generation: "old", CreatedAt: 1, ExpiresAt: 1 << 60}
	if err := source.PutArtifact(context.Background(), artifact, 10, 1<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE retained_usage(kind TEXT,count INTEGER); INSERT INTO retained_usage VALUES('query',42);`); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(legacy.Knowledge, "reviewed.md"), "accepted policy\n")
	writeFixture(t, filepath.Join(legacy.Proposals, "pending.md"), "review id preserved\n")
	beforeKnowledge := sourceBytes(t, legacy.Knowledge)
	beforeProposals := sourceBytes(t, legacy.Proposals)
	if info, err := os.Stat(legacy.DB + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("fixture has no committed WAL: %v", err)
	}
	w, err := Resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	if w.LegacyDB != legacy.DB || w.LegacyPath != legacy.Path || w.Knowledge != legacy.Knowledge || w.Proposals != legacy.Proposals || !containsScope(w.LegacyScopes, scope) {
		t.Fatalf("legacy canonical/identity contract: %+v", w)
	}
	managed, err := store.Open(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	got, err := managed.GetArtifact(context.Background(), scope, artifact.ID, 2)
	if err != nil || got.Body != artifact.Body || got.Scope != artifact.Scope || got.ID != artifact.ID {
		managed.Close()
		t.Fatalf("retained output = %+v %v", got, err)
	}
	if err := managed.Close(); err != nil {
		t.Fatal(err)
	}
	check, err := sql.Open("sqlite3", sqliteDSN(w.DB, "rw"))
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	var decision string
	var count int
	if err := check.QueryRow(`SELECT decision FROM retained_proposal_state WHERE id='review-id'`).Scan(&decision); err != nil || decision != "accepted" {
		t.Fatalf("proposal state %q %v", decision, err)
	}
	if err := check.QueryRow(`SELECT count FROM retained_usage WHERE kind='query'`).Scan(&count); err != nil || count != 42 {
		t.Fatalf("usage state %d %v", count, err)
	}
	if err := check.QueryRow(`SELECT count(*) FROM meta WHERE key IN ('index_version','index_state','cli_sig')`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("copied freshness was blessed: %d %v", count, err)
	}
	if _, err := check.Exec(`INSERT INTO retained_usage VALUES('managed-only',7)`); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(root); err != nil {
		t.Fatal(err)
	}
	if err := check.QueryRow(`SELECT count FROM retained_usage WHERE kind='managed-only'`).Scan(&count); err != nil || count != 7 {
		t.Fatalf("retry overwrote populated managed state: %d %v", count, err)
	}
	if !reflect.DeepEqual(beforeKnowledge, sourceBytes(t, legacy.Knowledge)) || !reflect.DeepEqual(beforeProposals, sourceBytes(t, legacy.Proposals)) {
		t.Fatal("migration changed canonical reviewed bytes")
	}
	if _, err := os.Stat(legacy.DB); err != nil {
		t.Fatal("migration deleted legacy DB", err)
	}
	if _, err := os.Stat(filepath.Join(w.Derived, "legacy-migration.json")); !os.IsNotExist(err) {
		t.Fatalf("completed migration journal remains: %v", err)
	}
}

func TestManagedMigrationRefusesFutureBeforeDestinationOrLegacyWrites(t *testing.T) {
	home := isolateBrain(t)
	root := t.TempDir()
	legacy, source, db := legacyStore(t, root)
	if _, err := db.Exec(`UPDATE meta SET value=? WHERE key='schema_version'`, strconv.Itoa(store.SchemaVersion+1)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(legacy.DB + suffix); !os.IsNotExist(err) {
			t.Fatalf("closed fixture has sidecar %s: %v", suffix, err)
		}
	}
	before := sourceBytes(t, legacy.Path)
	if _, err := Resolve(root); err == nil {
		t.Fatal("future schema accepted")
	}
	if !reflect.DeepEqual(before, sourceBytes(t, legacy.Path)) {
		t.Fatal("future source schema modified")
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("future migration prepared destination: %v", err)
	}
	// Lightweight boot remains independent of index compatibility and size.
	w, err := LocateContext(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.Derived); !os.IsNotExist(err) {
		t.Fatalf("boot prepared derived state: %v", err)
	}
	if _, err := EnsureDerivedContext(context.Background(), w.ProjectID, w.WorktreeID); err == nil {
		t.Fatal("explicit ensure accepted future schema")
	}
	if !reflect.DeepEqual(before, sourceBytes(t, legacy.Path)) {
		t.Fatal("explicit ensure modified future source")
	}
	if _, err := os.Stat(w.Derived); !os.IsNotExist(err) {
		t.Fatalf("explicit ensure prepared future destination: %v", err)
	}
}

func TestLegacyPreflightFullTempRetriesWithWAL(t *testing.T) {
	isolateBrain(t)
	legacy, _, db := legacyStore(t, t.TempDir())
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	if dir, err := os.UserCacheDir(); err != nil || dir != cache {
		t.Skip("cannot redirect the platform cache directory")
	}
	var attempts []string
	inspect := func(dir string) (os.FileInfo, error) {
		attempts = append(attempts, dir)
		if dir == os.TempDir() {
			return nil, &os.PathError{Op: "write", Path: "index.db-wal", Err: syscall.ENOSPC}
		}
		return inspectLegacySource(context.Background(), legacy.DB, dir)
	}
	if info, err := withPreflightTemp(inspect); err != nil || info == nil {
		t.Fatalf("usable WAL failed with full temp directory: %v", err)
	}
	if _, err := db.Exec(`UPDATE meta SET value=? WHERE key='schema_version'`, strconv.Itoa(store.SchemaVersion+1)); err != nil {
		t.Fatal(err)
	}
	before := sourceBytes(t, legacy.Path)
	attempts = nil
	_, err := withPreflightTemp(inspect)
	if !reflect.DeepEqual(attempts, []string{os.TempDir(), cache}) || err == nil || !strings.Contains(err.Error(), "newer than supported") {
		t.Fatalf("attempts %v missed the future WAL schema: %v", attempts, err)
	}
	if entries, err := os.ReadDir(cache); err != nil || len(entries) != 0 || !reflect.DeepEqual(before, sourceBytes(t, legacy.Path)) {
		t.Fatalf("fallback left temporary data or changed its source: %v, %v", entries, err)
	}
}

func TestLegacyPreflightDoesNotRetryOtherErrors(t *testing.T) {
	attempts := 0
	_, err := withPreflightTemp(func(string) (os.FileInfo, error) {
		attempts++
		return nil, boundedio.ErrChangedIdentity
	})
	if attempts != 1 || !errors.Is(err, boundedio.ErrChangedIdentity) {
		t.Fatalf("unexpected retry or error: attempts=%d, err=%v", attempts, err)
	}
}

func TestLegacyPreflightWithAliasedTempParent(t *testing.T) {
	isolateBrain(t)
	legacy, _, db := legacyStore(t, t.TempDir())
	temp := t.TempDir()
	alias := filepath.Join(t.TempDir(), "tmp")
	if err := os.Symlink(temp, alias); err != nil {
		t.Skipf("cannot create temporary directory alias: %v", err)
	}
	t.Setenv("TMPDIR", alias)
	t.Setenv("TMP", alias)
	t.Setenv("TEMP", alias)
	if err := preflightLegacy(context.Background(), legacy.DB); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE meta SET value=? WHERE key='schema_version'`, strconv.Itoa(store.SchemaVersion+1)); err != nil {
		t.Fatal(err)
	}
	if err := preflightLegacy(context.Background(), legacy.DB); err == nil || !strings.Contains(err.Error(), "newer than supported") {
		t.Fatalf("missed WAL-only schema through temporary directory alias: %v", err)
	}
	if entries, err := os.ReadDir(temp); err != nil || len(entries) != 0 {
		t.Fatalf("preflight left temporary data: %v, %v", entries, err)
	}
}

func TestManagedMigrationRefusesFutureCommittedOnlyInWALWithoutSourceWrites(t *testing.T) {
	for _, shm := range []string{"present", "absent", "empty"} {
		t.Run(shm, func(t *testing.T) {
			home := isolateBrain(t)
			root := t.TempDir()
			legacy, _, db := legacyStore(t, root)
			var busy, frames, checkpointed int
			if err := db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &checkpointed); err != nil || busy != 0 {
				t.Fatalf("checkpoint baseline: busy=%d err=%v", busy, err)
			}
			if _, err := db.Exec(`UPDATE meta SET value=? WHERE key='schema_version'`, strconv.Itoa(store.SchemaVersion+1)); err != nil {
				t.Fatal(err)
			}
			// Establish that ignoring WAL really would miss this future schema.
			base, err := sql.Open("sqlite3", sqliteDSN(legacy.DB, "ro")+"&immutable=1")
			if err != nil {
				t.Fatal(err)
			}
			var version string
			err = base.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&version)
			closeErr := base.Close()
			if err != nil || closeErr != nil || version != strconv.Itoa(store.SchemaVersion) {
				t.Fatalf("future version escaped WAL: base=%q err=%v close=%v", version, err, closeErr)
			}
			if info, err := os.Stat(legacy.DB + "-wal"); err != nil || info.Size() == 0 {
				t.Fatalf("fixture has no committed WAL: %v", err)
			}
			if shm != "present" {
				if err := os.Remove(legacy.DB + "-shm"); err != nil {
					t.Fatal(err)
				}
				if shm == "empty" {
					if err := os.WriteFile(legacy.DB+"-shm", nil, 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			before := sourceBytes(t, legacy.Path)
			if _, err := Resolve(root); err == nil || !strings.Contains(err.Error(), "newer than supported") {
				t.Fatalf("WAL-only future schema not detected: %v", err)
			}
			if !reflect.DeepEqual(before, sourceBytes(t, legacy.Path)) {
				t.Fatal("future WAL source or sidecars modified")
			}
			if _, err := os.Stat(home); !os.IsNotExist(err) {
				t.Fatalf("future WAL migration prepared destination: %v", err)
			}
		})
	}
}

func TestManagedMigrationRefusesUnsafeSidecarsWithoutSourceWrites(t *testing.T) {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		for _, kind := range []string{"symlink", "directory"} {
			t.Run(suffix+"/"+kind, func(t *testing.T) {
				home := isolateBrain(t)
				root := t.TempDir()
				legacy, err := Create(root)
				if err != nil {
					t.Fatal(err)
				}
				db, err := sql.Open("sqlite3", sqliteDSN(legacy.DB, "rwc"))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(`CREATE TABLE meta(key TEXT PRIMARY KEY,value TEXT); INSERT INTO meta VALUES('schema_version',?)`, strconv.Itoa(store.SchemaVersion+1)); err != nil {
					_ = db.Close()
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				sidecar := legacy.DB + suffix
				wantErr := boundedio.ErrNonRegular
				target := filepath.Join(t.TempDir(), "untouched")
				writeFixture(t, target, "outside source\n")
				if kind == "symlink" {
					wantErr = boundedio.ErrSymlink
					if err := os.Symlink(target, sidecar); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := os.Mkdir(sidecar, 0o700); err != nil {
						t.Fatal(err)
					}
					writeFixture(t, filepath.Join(sidecar, "untouched"), "inside unsafe sidecar\n")
				}
				identity, err := os.Lstat(sidecar)
				if err != nil {
					t.Fatal(err)
				}
				before := sourceBytes(t, legacy.Path)
				if _, err := Resolve(root); !errors.Is(err, wantErr) {
					t.Fatalf("unsafe sidecar accepted: %v", err)
				}
				current, err := os.Lstat(sidecar)
				if err != nil || !os.SameFile(identity, current) || identity.Mode() != current.Mode() {
					t.Fatalf("unsafe sidecar replaced: %v", err)
				}
				if !reflect.DeepEqual(before, sourceBytes(t, legacy.Path)) {
					t.Fatal("unsafe source bytes modified")
				}
				if data, err := os.ReadFile(target); err != nil || string(data) != "outside source\n" {
					t.Fatalf("unsafe sidecar target modified: %v", err)
				}
				if _, err := os.Stat(home); !os.IsNotExist(err) {
					t.Fatalf("unsafe migration prepared destination: %v", err)
				}
			})
		}
	}
}

func TestManagedMigrationRefusesConflictingDestinationWithoutOverwrite(t *testing.T) {
	isolateBrain(t)
	root := t.TempDir()
	legacy, _, _ := legacyStore(t, root)
	w, err := LocateContext(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := privateDirectory(w.Derived); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", sqliteDSN(w.DB, "rwc"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE unrelated(value TEXT); INSERT INTO unrelated VALUES('never overwrite')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureDerivedContext(context.Background(), w.ProjectID, w.WorktreeID); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("populated destination conflict: %v", err)
	}
	after, err := os.ReadFile(w.DB)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("conflicting destination modified: %v", err)
	}
	if _, err := os.Stat(legacy.DB); err != nil {
		t.Fatal(err)
	}
}

func TestManagedCanceledMigrationIsRetryableAndNoBackgroundMutator(t *testing.T) {
	isolateBrain(t)
	root := t.TempDir()
	legacy, _, _ := legacyStore(t, root)
	w, err := LocateContext(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	lock := flock.New(filepath.Join(legacy.Derived, "index-refresh.lock"))
	if err := lock.Lock(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := EnsureDerivedContext(ctx, w.ProjectID, w.WorktreeID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("migration cancellation: %v", err)
	}
	if err := lock.Unlock(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.DB); !os.IsNotExist(err) {
		t.Fatalf("canceled migration published DB: %v", err)
	}
	if _, err := EnsureDerivedContext(context.Background(), w.ProjectID, w.WorktreeID); err != nil {
		t.Fatal("retry failed", err)
	}
}

func TestManagedMoveInvalidatesGenerationWithoutLosingRetainedRows(t *testing.T) {
	isolateBrain(t)
	base := t.TempDir()
	old := filepath.Join(base, "old")
	gitFixture(t, old)
	w, err := Resolve(old)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", sqliteDSN(w.DB, "rwc"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE meta(key TEXT PRIMARY KEY,value TEXT); INSERT INTO meta VALUES('schema_version','8'),('index_version','fresh'),('index_state','complete'); CREATE TABLE retained(value TEXT); INSERT INTO retained VALUES('keep')`); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(base, "moved")
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	located, err := LocateContext(context.Background(), moved)
	if err != nil {
		t.Fatal(err)
	}
	if located.WorktreeID != w.WorktreeID {
		t.Fatal("move split identity")
	}
	if _, err := EnsureDerivedContext(context.Background(), w.ProjectID, w.WorktreeID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM meta WHERE key IN ('index_version','index_state')`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("moved generation not invalidated: %d %v", count, err)
	}
	var value string
	if err := db.QueryRow(`SELECT value FROM retained`).Scan(&value); err != nil || value != "keep" {
		t.Fatalf("retained state lost: %q %v", value, err)
	}
}

func TestManagedMigrationChangedLegacyIdentityCannotOverwriteManagedState(t *testing.T) {
	isolateBrain(t)
	root := t.TempDir()
	legacy, source, original := legacyStore(t, root)
	w, err := Resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(legacy.DB, legacy.DB+".retained"); err != nil {
		t.Fatal(err)
	}
	replacement, err := sql.Open("sqlite3", sqliteDSN(legacy.DB, "rwc"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := replacement.Exec(`CREATE TABLE meta(key TEXT PRIMARY KEY,value TEXT); INSERT INTO meta VALUES('schema_version','8'); CREATE TABLE foreign_state(value TEXT); INSERT INTO foreign_state VALUES('do not replace managed state')`); err != nil {
		t.Fatal(err)
	}
	if err := replacement.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(root); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("changed source identity silently adopted: %v", err)
	}
	managed, err := sql.Open("sqlite3", sqliteDSN(w.DB, "ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer managed.Close()
	var decision string
	if err := managed.QueryRow(`SELECT decision FROM retained_proposal_state WHERE id='review-id'`).Scan(&decision); err != nil || decision != "accepted" {
		t.Fatalf("managed retained state overwritten: %q %v", decision, err)
	}
}

func TestManagedFutureDerivedSchemaIsRefusedWithoutTouchingBytes(t *testing.T) {
	isolateBrain(t)
	root := t.TempDir()
	gitFixture(t, root)
	w, err := Resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", sqliteDSN(w.DB, "rwc"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE meta(key TEXT PRIMARY KEY,value TEXT); INSERT INTO meta VALUES('schema_version',?)`, strconv.Itoa(store.SchemaVersion+1)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before := sourceBytes(t, w.Derived)
	if _, err := Resolve(root); err == nil {
		t.Fatal("future managed schema accepted")
	}
	if !reflect.DeepEqual(before, sourceBytes(t, w.Derived)) {
		t.Fatal("future managed database or sidecars modified")
	}
}

func TestLegacyPreflightMissingSourceAndUnsafeAncestors(t *testing.T) {
	base, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(base, "source", Dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "index.db")
	for _, missing := range []string{path, filepath.Join(base, "absent", Dir, "index.db")} {
		if info, err := preflightLegacySource(context.Background(), missing); err != nil || info != nil {
			t.Fatalf("missing source %s: info=%v err=%v", missing, info, err)
		}
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 0 {
		t.Fatalf("missing-source preflight wrote state: entries=%v err=%v", entries, err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(filepath.Dir(parent), alias); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	for _, name := range []string{"missing.db", "index.db"} {
		if name == "index.db" {
			if err := os.WriteFile(path, []byte("not opened through alias"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		unsafe := filepath.Join(alias, Dir, name)
		if _, err := preflightLegacySource(context.Background(), unsafe); !errors.Is(err, boundedio.ErrSymlink) {
			t.Fatalf("symlink ancestor for %s not refused: %v", name, err)
		}
	}
}

func TestLegacyFileInfoReturnsVerifiedFileIdentity(t *testing.T) {
	parent, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "index.db")
	if err := os.WriteFile(path, []byte("source bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := legacyFileInfo(path)
	if err != nil || info == nil || !os.SameFile(original, info) {
		t.Fatalf("verified source identity lost: %v %v", info, err)
	}
	link := filepath.Join(parent, "linked.db")
	if err := os.Symlink(path, link); err != nil {
		t.Skipf("file symlinks unavailable: %v", err)
	}
	if _, err := legacyFileInfo(link); !errors.Is(err, boundedio.ErrSymlink) {
		t.Fatalf("final source symlink not refused: %v", err)
	}
}
