package brain

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/workspace"
)

func legacyNote(t *testing.T, f *fixture, index int, root, id string) (learning.Record, []byte) {
	t.Helper()
	b := f.bindings[index]
	r := learning.Record{ID: id, Topic: "legacy topic", Kind: "lesson", Scope: b.LegacyScopes[0], Summary: "Retained legacy summary", Content: "Legacy observational content.", Observations: 7, Helpful: 3, Status: "provisional", Trust: "user-reported", Session: "retained-session", CreatedAt: f.now.Add(-time.Hour).Format(time.RFC3339), UpdatedAt: f.now.Format(time.RFC3339), ExpiresAt: f.now.Add(24 * time.Hour).Format(time.RFC3339), Path: "learned/" + id + ".md", Freshness: "unverified"}
	doc, e := learning.RecordDocument(r)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := (okfv01.Codec{}).Marshal(doc)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(filepath.Join(root, "learned"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, r.Path), raw, 0600); e != nil {
		t.Fatal(e)
	}
	return r, raw
}
func TestLegacyImportKeepsIDsOwnersAndOriginalsThenForgetsProjections(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"}, Owner{"two", "main"})
	id := "auto_" + strings.Repeat("a", 32)
	roots := []string{t.TempDir(), t.TempDir()}
	var refs []Ref
	for index, root := range roots {
		record, original := legacyNote(t, f, index, root, id)
		legacyDB := filepath.Join(root, "legacy.db")
		db, e := sql.Open("sqlite3", dsn(legacyDB, "rwc"))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(`CREATE TABLE knowledge_search(id TEXT PRIMARY KEY,path TEXT,title TEXT,summary TEXT,body TEXT,hash TEXT,model TEXT,vector BLOB);CREATE VIRTUAL TABLE knowledge_search_fts USING fts5(id UNINDEXED,title,summary,body);CREATE TABLE knowledge_documents(id TEXT PRIMARY KEY,concept_id TEXT,path TEXT);INSERT INTO knowledge_search VALUES(?,?,?,?,'Legacy observational content.','hash','model',X'01020304');INSERT INTO knowledge_search_fts VALUES(?,?,?,'Legacy observational content.');INSERT INTO knowledge_documents VALUES('row',?,?)`, id, record.Path, record.Summary, record.Summary, id, record.Summary, record.Summary, id, record.Path); e != nil {
			t.Fatal(e)
		}
		db.Close()
		r, e := f.c.ImportLegacy(context.Background(), LegacyImportRequest{Owner: f.bindings[index].Owner, KnowledgeRoot: root, DatabasePath: legacyDB, Budget: Budget{MaxDuration: time.Second}})
		if e != nil || r.Imported != 1 {
			t.Fatalf("legacy import %+v %v", r, e)
		}
		ref := Ref{f.bindings[index].Owner, id}
		refs = append(refs, ref)
		m := getMemory(t, f.c, ref.Owner, ref)
		if m.Record.ID != id || m.Record.Observations != 7 || m.Record.Helpful != 3 || m.Record.Session != "retained-session" || m.Record.ExpiresAt != record.ExpiresAt || m.Record.CreatedAt != record.CreatedAt {
			t.Fatalf("legacy metadata lost %+v", m.Record)
		}
		after, e := os.ReadFile(filepath.Join(root, record.Path))
		if e != nil || !bytes.Equal(original, after) {
			t.Fatal("migration changed legacy bytes")
		}
		o := f.observation(index, "next", "lesson", record.Topic)
		receipt := f.observe(t, o)
		if len(receipt.Refs) != 1 || receipt.Refs[0] != ref {
			t.Fatalf("legacy topic ID renamed %+v", receipt)
		}
		m = getMemory(t, f.c, ref.Owner, ref)
		if m.Record.Observations != 8 {
			t.Fatal("legacy count reset")
		}
	}
	if refs[0] == refs[1] {
		t.Fatal("legacy IDs coalesced")
	}
	forgot, e := f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: refs[0].Owner}, Refs: []Ref{refs[0]}})
	if e != nil || forgot.Purge != PurgeComplete {
		t.Fatalf("legacy forget %+v %v", forgot, e)
	}
	if _, e = os.Stat(filepath.Join(roots[0], "learned", id+".md")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("unchanged original retained")
	}
	if _, e = os.Stat(filepath.Join(roots[1], "learned", id+".md")); e != nil {
		t.Fatal("another owner's same ID deleted")
	}
	db, e := sql.Open("sqlite3", dsn(filepath.Join(roots[0], "legacy.db"), "ro"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, table := range []string{"knowledge_search", "knowledge_search_fts", "knowledge_documents"} {
		var count int
		if e = db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&count); e != nil || count != 0 {
			t.Fatalf("legacy projection %s retained %d %v", table, count, e)
		}
	}
}
func TestLegacyEditedCopiesPreservedAndCannotReimport(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	root := t.TempDir()
	id := "auto_" + strings.Repeat("b", 32)
	record, raw := legacyNote(t, f, 0, root, id)
	r, e := f.c.ImportLegacy(context.Background(), LegacyImportRequest{Owner: f.bindings[0].Owner, KnowledgeRoot: root, Budget: Budget{MaxDuration: time.Second}})
	if e != nil || r.Imported != 1 {
		t.Fatal(r, e)
	}
	edited := append(raw, []byte("\nHuman legacy annotation.\n")...)
	path := filepath.Join(root, record.Path)
	if e = os.WriteFile(path, edited, 0600); e != nil {
		t.Fatal(e)
	}
	ref := Ref{f.bindings[0].Owner, id}
	forgot, e := f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: ref.Owner}, Refs: []Ref{ref}})
	if e != nil || len(forgot.Preserved) != 1 || forgot.Purge != PurgePending {
		t.Fatalf("legacy edit erasure claim %+v %v", forgot, e)
	}
	after, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(after, edited) {
		t.Fatal("edited legacy original changed")
	}
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	r, e = f.c.ImportLegacy(context.Background(), LegacyImportRequest{Owner: ref.Owner, KnowledgeRoot: root, Budget: Budget{MaxDuration: time.Second}})
	if e != nil || r.Imported != 0 {
		t.Fatalf("legacy copy resurrected %+v %v", r, e)
	}
}
func TestDefaultRegistryCoexistsAndVaultCASIsPerWorktree(t *testing.T) {
	t.Setenv("PROWL_BRAIN_HOME", filepath.Join(t.TempDir(), "brain"))
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PROWL_LEARNING", "")
	ctx := context.Background()
	root := t.TempDir()
	ws, e := workspace.AttachContext(ctx, root)
	if e != nil {
		t.Fatal(e)
	}
	c, e := Open(ctx, Options{Create: true})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	owner := Owner{ws.ProjectID, ws.WorktreeID}
	ref, e := c.PutNote(ctx, PutNoteRequest{Owner: owner, Note: knowledge.NotebookNote{Path: "durable.md", Kind: knowledge.NotebookDurable, Document: &knowledge.Document{Type: "Reference", Title: "Editable notebook", Body: []byte("Generated note."), Prowl: knowledge.Metadata{ID: "durable", Source: "durable"}}}})
	if e != nil {
		t.Fatal(e)
	}
	destination := t.TempDir()
	preview, e := c.PreviewVault(ctx, VaultRequest{Owner: owner, Destination: destination})
	if e != nil || len(preview.Paths) != 1 || len(preview.Collisions) != 0 {
		t.Fatalf("vault preview %+v %v", preview, e)
	}
	moved, e := c.BindVault(ctx, VaultRequest{Owner: owner, Destination: destination})
	if e != nil || moved.MemoryRoot != destination {
		t.Fatalf("vault bind %+v %v", moved, e)
	}
	looked, e := workspace.LookupContext(ctx, owner.ProjectID, owner.WorktreeID)
	if e != nil || looked.Memory != destination {
		t.Fatal("per-worktree pointer not authoritative", looked, e)
	}
	getMemory(t, c, owner, ref)
	if _, e = os.Stat(filepath.Join(destination, ".obsidian")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("vault app settings touched")
	}
	unbound, e := c.UnbindVault(ctx, owner)
	if e != nil || unbound.MemoryRoot != ws.Memory {
		t.Fatalf("vault unbind %+v %v", unbound, e)
	}
	getMemory(t, c, owner, ref)
	var registry, memory string
	if e = c.db.QueryRow(`SELECT value FROM brain_workspace_meta WHERE key='schema_version'`).Scan(&registry); e != nil || registry != "1" {
		t.Fatal("registry schema changed", registry, e)
	}
	if e = c.db.QueryRow(`SELECT value FROM brain_memory_meta WHERE key='schema_version'`).Scan(&memory); e != nil || memory != "1" {
		t.Fatal("memory schema missing", memory, e)
	}
	var sourceSchema int
	if e = c.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='symbols' OR name='meta'`).Scan(&sourceSchema); e != nil || sourceSchema != 0 {
		t.Fatal("source index schema installed globally")
	}
}
func TestAutomaticExclusionBeforeLimitAndFiniteByteIntake(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	durable := f.put(t, 0, "durable", "needle durable")
	for i := range 10 {
		f.observe(t, f.observation(0, strings.Repeat("x", i+1), "lesson", "needle auto "+strings.Repeat("needle ", i)))
	}
	r, e := f.c.Recall(context.Background(), RecallRequest{Access: Access{Current: durable.Owner}, Query: "needle", Limit: 1, ExcludeAutomatic: true})
	if e != nil || len(r.Memories) != 1 || r.Memories[0].Ref != durable {
		t.Fatalf("auto optout applied after limit %+v %v", r, e)
	}
	f.c.retention.MaxEventBytes = 1
	if _, e = f.c.Observe(context.Background(), f.observation(0, "too-large", "lesson", "byte cap")); !errors.Is(e, ErrCapacity) {
		t.Fatalf("byte cap ignored %v", e)
	}
}
func TestRefreshModelDimensionMismatchAndExplicitEmptySession(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	ref := f.put(t, 0, "note", "Embedding text")
	one := &testEmbedder{model: "fixed-model", values: []float32{1, 0}}
	if _, e := f.c.Refresh(context.Background(), RefreshRequest{Access: Access{Current: ref.Owner}, Embedder: one, Budget: Budget{MaxDuration: time.Second}}); e != nil {
		t.Fatal(e)
	}
	changed := &testEmbedder{model: "fixed-model", values: []float32{1, 0, 0}}
	if _, e := f.c.Refresh(context.Background(), RefreshRequest{Access: Access{Current: ref.Owner}, Embedder: changed, Budget: Budget{MaxDuration: time.Second}}); !errors.Is(e, ErrInvalid) {
		t.Fatalf("same model changed dimensions %v", e)
	}
	ctx := WithSession(context.Background(), "")
	if id, ok := SessionFromContext(ctx); !ok || id != "" || SessionID(ctx) != "" {
		t.Fatal("explicit empty session disappeared")
	}
	raw, e := json.Marshal(Selection{Mode: SelectProjects, ProjectIDs: []string{"one"}, WorktreeIDs: []string{"main"}})
	if e != nil || !bytes.Contains(raw, []byte(`"project_ids"`)) {
		t.Fatal("transport selection not snake_case")
	}
}

func TestCanonicalSnapshotPreservesExactBytesBeyondDisplayBudget(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	ref := f.put(t, 0, "snapshot", "Canonical generated text")
	path := filepath.Join(f.bindings[0].MemoryRoot, "notes/snapshot.md")
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	raw = append(raw, []byte("\nHuman canonical annotation.\n")...)
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = f.c.Refresh(context.Background(), RefreshRequest{Access: Access{Current: ref.Owner}}); e != nil {
		t.Fatal(e)
	}
	m, snapshot, e := f.c.GetCanonical(context.Background(), GetRequest{Ref: ref, ResponseBytes: 1})
	if e != nil || !bytes.Equal(snapshot, raw) || m.Note.Hash != hash(snapshot) {
		t.Fatalf("canonical snapshot changed bytes/hash: %v", e)
	}
	if _, e = f.c.Get(context.Background(), GetRequest{Ref: ref, ResponseBytes: 1}); !errors.Is(e, ErrCapacity) {
		t.Fatalf("display budget unexpectedly bypassed: %v", e)
	}
}

func TestLegacyCleanupPreservesReplacedRootAndDatabase(t *testing.T) {
	for _, replace := range []string{"root", "database"} {
		t.Run(replace, func(t *testing.T) {
			f := newFixture(t, Owner{"one", "main"})
			root := t.TempDir()
			id := "auto_" + strings.Repeat("c", 32)
			record, raw := legacyNote(t, f, 0, root, id)
			dbPath := filepath.Join(t.TempDir(), "legacy.db")
			db, e := sql.Open("sqlite3", dsn(dbPath, "rwc"))
			if e != nil {
				t.Fatal(e)
			}
			if _, e = db.Exec(`CREATE TABLE knowledge_search(id TEXT PRIMARY KEY,path TEXT);INSERT INTO knowledge_search VALUES(?,?)`, id, record.Path); e != nil {
				t.Fatal(e)
			}
			db.Close()
			if _, e = f.c.ImportLegacy(context.Background(), LegacyImportRequest{Owner: f.bindings[0].Owner, KnowledgeRoot: root, DatabasePath: dbPath, Budget: Budget{MaxDuration: time.Second}}); e != nil {
				t.Fatal(e)
			}
			replaced := root
			if replace == "database" {
				replaced = dbPath
			}
			if e = os.Rename(replaced, replaced+"-original"); e != nil {
				t.Fatal(e)
			}
			if replace == "root" {
				if e = os.MkdirAll(filepath.Join(root, "learned"), 0700); e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(filepath.Join(root, record.Path), raw, 0600); e != nil {
					t.Fatal(e)
				}
			} else {
				original, e := os.ReadFile(replaced + "-original")
				if e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(dbPath, original, 0600); e != nil {
					t.Fatal(e)
				}
			}
			ref := Ref{f.bindings[0].Owner, id}
			forgot, e := f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: ref.Owner}, Refs: []Ref{ref}})
			if e != nil || forgot.Purge != PurgePending || len(forgot.Preserved) != 1 {
				t.Fatalf("replacement cleanup claimed complete: %+v %v", forgot, e)
			}
			after, e := os.ReadFile(filepath.Join(root, record.Path))
			if e != nil || !bytes.Equal(after, raw) {
				t.Fatal("replacement legacy canonical content changed")
			}
			db, e = sql.Open("sqlite3", dsn(dbPath, "ro"))
			if e != nil {
				t.Fatal(e)
			}
			defer db.Close()
			var count int
			if e = db.QueryRow(`SELECT count(*) FROM knowledge_search`).Scan(&count); e != nil || count != 1 {
				t.Fatalf("replacement legacy projection changed: %d %v", count, e)
			}
		})
	}
}

func TestDisabledOwnerCanUnbindPrivateNotebookWithoutExternalPublication(t *testing.T) {
	t.Setenv("PROWL_BRAIN_HOME", filepath.Join(t.TempDir(), "brain"))
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ctx := context.Background()
	ws, e := workspace.AttachContext(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	c, e := Open(ctx, Options{Create: true})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	owner := Owner{ws.ProjectID, ws.WorktreeID}
	if _, e = c.PutNote(ctx, PutNoteRequest{Owner: owner, Note: knowledge.NotebookNote{Path: "durable.md", Kind: knowledge.NotebookDurable, Document: &knowledge.Document{Type: "Reference", Title: "Private durable note", Body: []byte("Generated private note"), Prowl: knowledge.Metadata{ID: "durable", Source: "durable"}}}}); e != nil {
		t.Fatal(e)
	}
	destination := t.TempDir()
	if _, e = c.BindVault(ctx, VaultRequest{Owner: owner, Destination: destination}); e != nil {
		t.Fatal(e)
	}
	if e = workspace.SetPolicyContext(ctx, owner.ProjectID, workspace.Policy{Sensitive: true}); e != nil {
		t.Fatal(e)
	}
	if _, e = c.BindVault(ctx, VaultRequest{Owner: owner, Destination: t.TempDir()}); !errors.Is(e, ErrPolicy) {
		t.Fatalf("disabled owner published external root: %v", e)
	}
	result, e := c.UnbindVault(ctx, owner)
	if e != nil || result.MemoryRoot != ws.Memory {
		t.Fatalf("private unbind blocked: %+v %v", result, e)
	}
	raw, e := os.ReadFile(filepath.Join(ws.Memory, "durable.md"))
	if e != nil || !bytes.Contains(raw, []byte("Generated private note")) {
		t.Fatal("private canonical note lost")
	}
}
