package brain

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/workspace"
)

type testRegistry struct{}

func (testRegistry) LookupTx(ctx context.Context, tx *sql.Tx, o Owner) (Binding, error) {
	var raw []byte
	e := tx.QueryRowContext(ctx, `SELECT data FROM test_bindings WHERE project=? AND worktree=?`, o.ProjectID, o.WorktreeID).Scan(&raw)
	var b Binding
	if e == nil {
		e = json.Unmarshal(raw, &b)
	}
	return b, e
}
func (testRegistry) SelectTx(ctx context.Context, tx *sql.Tx, o Owner, s Selection) ([]Binding, error) {
	s, e := normalizeSelection(s, o)
	if e != nil {
		return nil, e
	}
	rows, e := tx.QueryContext(ctx, `SELECT data FROM test_bindings ORDER BY project,worktree`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []Binding
	for rows.Next() {
		var raw []byte
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		var b Binding
		if e = json.Unmarshal(raw, &b); e != nil {
			return nil, e
		}
		include := s.Mode == SelectAll || s.Mode == SelectCurrent && b.Owner == o
		for _, id := range s.ProjectIDs {
			include = include || id == b.Owner.ProjectID
		}
		if len(s.WorktreeIDs) > 0 {
			match := false
			for _, id := range s.WorktreeIDs {
				match = match || id == b.Owner.WorktreeID
			}
			include = include && match
		}
		if include {
			out = append(out, b)
		}
	}
	return out, rows.Err()
}

type fixture struct {
	c        *Catalog
	home     string
	bindings []Binding
	now      time.Time
}

func newFixture(t *testing.T, owners ...Owner) *fixture {
	t.Helper()
	t.Setenv("PROWL_LEARNING", "")
	f := &fixture{home: t.TempDir(), now: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}
	var e error
	f.c, e = Open(context.Background(), Options{Home: f.home, Create: true, Registry: testRegistry{}, Now: func() time.Time { return f.now }, Foreground: Budget{MaxEvents: 64, MaxNotes: 64, MaxBytes: 1 << 20, MaxDuration: time.Second}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = f.c.Close() })
	if _, e = f.c.db.Exec(`CREATE TABLE test_bindings(project TEXT,worktree TEXT,data BLOB,PRIMARY KEY(project,worktree))`); e != nil {
		t.Fatal(e)
	}
	for _, owner := range owners {
		root := t.TempDir()
		if e = os.WriteFile(filepath.Join(root, "source.go"), []byte("package source\nfunc Anchor() {}\n"), 0600); e != nil {
			t.Fatal(e)
		}
		b := Binding{Owner: owner, SourceRoot: root, MemoryRoot: filepath.Join(t.TempDir(), "notes"), Policy: workspace.Policy{MemoryEnabled: true}, PolicyVersion: 1, Available: true, LegacyScopes: []string{learning.Scope(root)}}
		f.bindings = append(f.bindings, b)
		f.setBinding(t, b)
	}
	return f
}
func (f *fixture) setBinding(t *testing.T, b Binding) {
	t.Helper()
	raw, e := marshal(b)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.c.db.Exec(`INSERT INTO test_bindings VALUES(?,?,?) ON CONFLICT(project,worktree) DO UPDATE SET data=excluded.data`, b.Owner.ProjectID, b.Owner.WorktreeID, raw); e != nil {
		t.Fatal(e)
	}
}
func (f *fixture) observation(index int, id, kind, topic string) Observation {
	b := f.bindings[index]
	return Observation{Key: EventKey{Owner: b.Owner, ProducerID: "test", Epoch: "epoch", ID: id}, Origin: Origin{Owner: b.Owner, Root: b.SourceRoot, Revision: "captured", Dirty: true}, Event: learning.Event{Version: 1, Kind: kind, Topic: topic, Summary: topic, Origin: "tool"}}
}
func (f *fixture) observe(t *testing.T, o Observation) Receipt {
	t.Helper()
	r, e := f.c.Observe(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	if r.State != "applied" && r.State != "duplicate" && r.State != "blocked" {
		t.Fatalf("unexpected receipt %+v", r)
	}
	return r
}
func (f *fixture) put(t *testing.T, index int, id, text string) Ref {
	t.Helper()
	r, e := f.c.PutNote(context.Background(), PutNoteRequest{Owner: f.bindings[index].Owner, Note: knowledge.NotebookNote{Path: "notes/" + id + ".md", Kind: knowledge.NotebookDurable, Document: &knowledge.Document{Type: "Reference", Title: text, Body: []byte(text), Prowl: knowledge.Metadata{ID: id, Source: "durable", Status: "observed"}}}})
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func getMemory(t *testing.T, c *Catalog, o Owner, r Ref) Memory {
	t.Helper()
	m, e := c.Get(context.Background(), GetRequest{Access: Access{Current: o}, Ref: r, ResponseBytes: 1 << 20})
	if e != nil {
		t.Fatal(e)
	}
	return m
}
func maintained(t *testing.T, f *fixture, index int) {
	t.Helper()
	_, e := f.c.Maintain(context.Background(), MaintenanceRequest{Current: f.bindings[index].Owner, Budget: Budget{MaxDuration: time.Second, MaxBytes: 2 << 20, MaxNotes: 64, MaxEvents: 64}})
	if e != nil {
		t.Fatal(e)
	}
}

func TestQualifiedOwnersAndSessionSelection(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"}, Owner{"one", "linked"}, Owner{"two", "main"})
	a := f.put(t, 0, "same", "collision local")
	b := f.put(t, 1, "same", "collision linked")
	c := f.put(t, 2, "same", "collision foreign")
	if a == b || a == c || b == c {
		t.Fatal("owners coalesced")
	}
	for _, ref := range []Ref{a, b, c} {
		parsed, e := ParseRef(ref.String())
		if e != nil || parsed != ref {
			t.Fatalf("qualified ref roundtrip %v %v", parsed, e)
		}
	}
	current, e := f.c.Recall(context.Background(), RecallRequest{Access: Access{Current: a.Owner}, Query: "collision", Limit: 1})
	if e != nil || len(current.Memories) != 1 || current.Memories[0].Ref != a {
		t.Fatalf("current worktree selection %+v %v", current, e)
	}
	project, e := f.c.Recall(context.Background(), RecallRequest{Access: Access{Current: a.Owner, Selection: Selection{Mode: SelectProjects, ProjectIDs: []string{"one"}}}, Query: "collision"})
	if e != nil || len(project.Memories) != 2 {
		t.Fatalf("project selection %+v %v", project, e)
	}
	for i, session := range []string{"A", "B"} {
		o := f.observation(0, fmt.Sprint("handoff", i), "handoff", "private handoff")
		o.SessionID = session
		r := f.observe(t, o)
		if len(r.Refs) != 1 {
			t.Fatal(r)
		}
	}
	for _, session := range []string{"", "A", "B"} {
		r, e := f.c.Recall(context.Background(), RecallRequest{Access: Access{Current: a.Owner, SessionID: session, Selection: Selection{Mode: SelectAll}}, Query: "private handoff", IncludeStale: true})
		want := 1
		if session == "" {
			want = 0
		}
		if e != nil || len(r.Memories) != want {
			t.Fatalf("session %q %+v %v", session, r, e)
		}
		for _, m := range r.Memories {
			if m.SessionID != session {
				t.Fatal("session crossed")
			}
		}
	}
	bad := f.observation(0, "empty", "handoff", "bad empty session")
	if _, e = f.c.Observe(context.Background(), bad); !errors.Is(e, ErrInvalid) {
		t.Fatalf("empty handoff accepted %v", e)
	}
	r, e := f.c.Recall(context.Background(), RecallRequest{Access: Access{Current: c.Owner, SessionID: "A", Selection: Selection{Mode: SelectAll}}, Query: "private handoff", IncludeStale: true})
	if e != nil || len(r.Memories) != 0 {
		t.Fatalf("foreign handoff leaked %+v %v", r, e)
	}
	if m, e := f.c.Get(context.Background(), GetRequest{Ref: a}); e != nil || m.Ref != a {
		t.Fatalf("qualified recovery outside checkout %+v %v", m, e)
	}
}

func TestReplayClaimsRestartAndTTL(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	a := f.observation(0, "A", "lesson", "stable replay")
	ra := f.observe(t, a)
	b := a
	b.Key.ID = "B"
	b.Event.Summary = "second observation"
	f.observe(t, b)
	again := f.observe(t, a)
	if again.State != "duplicate" {
		t.Fatal(again)
	}
	m := getMemory(t, f.c, a.Key.Owner, ra.Refs[0])
	if m.Record.Observations != 2 {
		t.Fatalf("A-B-A counted %d", m.Record.Observations)
	}
	conflict := a
	conflict.Event.Summary = "changed payload"
	if _, e := f.c.Observe(context.Background(), conflict); !errors.Is(e, ErrConflict) {
		t.Fatalf("key conflict accepted %v", e)
	}
	f.now = f.now.Add(31 * 24 * time.Hour)
	maintained(t, f, 0)
	if e := f.c.Close(); e != nil {
		t.Fatal(e)
	}
	var e error
	f.c, e = Open(context.Background(), Options{Home: f.home, Registry: testRegistry{}, Now: func() time.Time { return f.now }})
	if e != nil {
		t.Fatal(e)
	}
	if f.observe(t, a).State != "duplicate" {
		t.Fatal("TTL/restart lost receipt")
	}
	m = getMemory(t, f.c, a.Key.Owner, ra.Refs[0])
	if m.Record.Observations != 2 {
		t.Fatal("recovery recounted")
	}
	other, e := Open(context.Background(), Options{Home: f.home, Registry: testRegistry{}, Now: func() time.Time { return f.now }, Foreground: Budget{MaxDuration: time.Second}})
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	o := f.observation(0, "concurrent", "lesson", "concurrent claim")
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, catalog := range []*Catalog{f.c, other} {
		wg.Add(1)
		go func(c *Catalog) { defer wg.Done(); <-start; _, e := c.Observe(context.Background(), o); errs <- e }(catalog)
	}
	close(start)
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	var data []byte
	if e = f.c.db.QueryRow(`SELECT data FROM brain_memory_records WHERE topic=?`, f.c.topic(o.Key.Owner, ScopeProject, "", o.Event.Topic)).Scan(&data); e != nil {
		t.Fatal(e)
	}
	var counted Memory
	if e = json.Unmarshal(data, &counted); e != nil || counted.Record.Observations != 1 {
		t.Fatalf("concurrent double count %+v %v", counted, e)
	}
}

func TestPendingPublicationRecoveryDoesNotFoldTwice(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	f.c.foreground.MaxBytes = 1
	o := f.observation(0, "pending", "lesson", "pending publication")
	r, e := f.c.Observe(context.Background(), o)
	if e != nil || r.State != "accepted" || !r.More {
		t.Fatalf("bounded intake %+v %v", r, e)
	}
	var key string
	var raw []byte
	if e = f.c.db.QueryRow(`SELECT key,payload FROM brain_memory_events`).Scan(&key, &raw); e != nil {
		t.Fatal(e)
	}
	var j journalEvent
	if e = json.Unmarshal(raw, &j); e != nil {
		t.Fatal(e)
	}
	if e = f.c.foldOne(context.Background(), f.bindings[0], key, j); e != nil {
		t.Fatal(e)
	}
	if e = f.c.db.QueryRow(`SELECT data FROM brain_memory_notes_pending`).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	var p publication
	if e = json.Unmarshal(raw, &p); e != nil {
		t.Fatal(e)
	}
	doc, e := (okfv01.Codec{}).Parse(p.Memory.Note.Path, p.Document)
	if e != nil {
		t.Fatal(e)
	}
	n, e := knowledge.OpenNotebook(context.Background(), f.bindings[0].MemoryRoot, okfv01.Codec{}, true)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = n.Upsert(context.Background(), knowledge.NotebookNote{Path: p.Memory.Note.Path, Kind: knowledge.NotebookAutomatic, Document: doc}); e != nil {
		t.Fatal(e)
	}
	n.Close()
	if e = f.c.Close(); e != nil {
		t.Fatal(e)
	}
	f.c, e = Open(context.Background(), Options{Home: f.home, Registry: testRegistry{}, Now: func() time.Time { return f.now }})
	if e != nil {
		t.Fatal(e)
	}
	maintained(t, f, 0)
	m := getMemory(t, f.c, o.Key.Owner, j.Ref)
	if m.Record.Observations != 1 {
		t.Fatal("intent recovery folded twice")
	}
	if f.observe(t, o).State != "duplicate" {
		t.Fatal("recovered claim absent")
	}
}

func TestForgetEpochBarrierExplicitReenableAndEditedAutomatic(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	o := f.observation(0, "original", "lesson", "private remembered topic")
	r := f.observe(t, o)
	ref := r.Refs[0]
	forgot, e := f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: ref.Owner}, Refs: []Ref{ref}})
	if e != nil || len(forgot.Blocked) != 1 || len(forgot.Deleted) != 1 {
		t.Fatalf("forget %+v %v", forgot, e)
	}
	for _, id := range []string{"original", "new"} {
		again := o
		again.Key.ID = id
		again.Key.Epoch = "new-epoch"
		if f.observe(t, again).State != "blocked" {
			t.Fatal("epoch bypassed barrier")
		}
	}
	instruction := o
	instruction.Key.ID = "owner-instruction"
	instruction.Event.Origin = "user"
	enabled, e := f.c.Reenable(context.Background(), ReenableRequest{Owner: ref.Owner, Ref: ref, ExpectedGeneration: forgot.Blocked[0].Generation, Instruction: instruction})
	if e != nil || enabled.Admission == "" {
		t.Fatalf("reenable %+v %v", enabled, e)
	}
	if f.observe(t, o).State != "blocked" {
		t.Fatal("old key revived")
	}
	newEvent := o
	newEvent.Key.ID = "without-admission"
	if f.observe(t, newEvent).State != "blocked" {
		t.Fatal("automatic admission bypass")
	}
	newEvent.Key.ID = "admitted"
	newEvent.Admission = enabled.Admission
	f.observe(t, newEvent)
	m := getMemory(t, f.c, ref.Owner, ref)
	path := filepath.Join(f.bindings[0].MemoryRoot, m.Note.Path)
	before, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	edited := append(before, []byte("\nHuman annotations must survive.\n")...)
	if e = os.WriteFile(path, edited, 0600); e != nil {
		t.Fatal(e)
	}
	res, e := f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: ref.Owner}, Refs: []Ref{ref}})
	if e != nil || len(res.Preserved) != 1 || res.Purge != PurgePending {
		t.Fatalf("edited forget %+v %v", res, e)
	}
	after, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(after, edited) {
		t.Fatal("edited automatic overwritten/deleted")
	}
}

func TestExpiryAllowsNewEvidenceButNotOldReplay(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	o := f.observation(0, "old", "lesson", "renewable topic")
	r := f.observe(t, o)
	f.now = f.now.Add(91 * 24 * time.Hour)
	maintained(t, f, 0)
	if f.observe(t, o).State != "blocked" {
		t.Fatal("expired raw event replay restarted retention")
	}
	fresh := o
	fresh.Key.ID = "fresh"
	r2 := f.observe(t, fresh)
	if len(r2.Refs) != 1 || r2.Refs[0] != r.Refs[0] {
		t.Fatalf("new topic generation refused %+v", r2)
	}
	m := getMemory(t, f.c, o.Key.Owner, r2.Refs[0])
	if m.Record.Observations != 1 {
		t.Fatalf("expired count retained %+v", m.Record)
	}
}

type testEmbedder struct {
	model  string
	values []float32
	calls  int
}

func (e *testEmbedder) EmbedModelID() string { return e.model }
func (e *testEmbedder) Embed(ctx context.Context, text []string) ([][]float32, error) {
	if er := ctx.Err(); er != nil {
		return nil, er
	}
	e.calls++
	out := make([][]float32, len(text))
	for i := range out {
		out[i] = append([]float32(nil), e.values...)
	}
	return out, nil
}
func TestForeignRankingFiltersAndModelIdentity(t *testing.T) {
	f := newFixture(t, Owner{"local", "main"}, Owner{"foreign", "main"})
	local := f.put(t, 0, "same", "needle local")
	for i := range 80 {
		f.put(t, 1, fmt.Sprint("foreign", i), strings.Repeat("needle ", 12))
	}
	r, e := f.c.Recall(context.Background(), RecallRequest{Access: Access{Current: local.Owner}, Query: "needle", Limit: 1})
	if e != nil || len(r.Memories) != 1 || r.Memories[0].Ref != local {
		t.Fatalf("foreign lexical limit %+v %v", r, e)
	}
	foreignModel := &testEmbedder{model: "model-one", values: []float32{1, 0}}
	if _, e = f.c.Refresh(context.Background(), RefreshRequest{Access: Access{Current: f.bindings[1].Owner}, Embedder: foreignModel, Budget: Budget{MaxNotes: 128, MaxDuration: 2 * time.Second, MaxBytes: 4 << 20}}); e != nil {
		t.Fatal(e)
	}
	model1 := &testEmbedder{model: "model-one", values: []float32{0.1, 1}}
	model2 := &testEmbedder{model: "model-two", values: []float32{1, 0, 0}}
	for _, em := range []*testEmbedder{model1, model2} {
		if _, e = f.c.Refresh(context.Background(), RefreshRequest{Access: Access{Current: local.Owner}, Embedder: em, Budget: Budget{MaxDuration: time.Second, MaxBytes: 2 << 20}}); e != nil {
			t.Fatal(e)
		}
	}
	var vectors int
	if e = f.c.db.QueryRow(`SELECT count(*) FROM brain_memory_vectors WHERE ref=?`, local.String()).Scan(&vectors); e != nil || vectors != 2 {
		t.Fatalf("model vectors mixed %d %v", vectors, e)
	}
	for _, model := range []Embedding{{ModelID: "model-one", Values: []float32{1, 0}}, {ModelID: "model-two", Values: []float32{1, 0, 0}}} {
		r, e = f.c.Recall(context.Background(), RecallRequest{Access: Access{Current: local.Owner}, Query: "no lexical matches", Embedding: &model, Limit: 1})
		if e != nil || len(r.Memories) != 1 || r.Memories[0].Ref != local {
			t.Fatalf("scoped vector %+v %v", r, e)
		}
	}
	m := getMemory(t, f.c, local.Owner, local)
	path := filepath.Join(f.bindings[0].MemoryRoot, m.Note.Path)
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	raw = append(raw, []byte("\nHuman durable annotation.\n")...)
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = f.c.Refresh(context.Background(), RefreshRequest{Access: Access{Current: local.Owner}, Budget: Budget{MaxDuration: time.Second}}); e != nil {
		t.Fatal(e)
	}
	if e = f.c.db.QueryRow(`SELECT count(*) FROM brain_memory_vectors WHERE ref=?`, local.String()).Scan(&vectors); e != nil || vectors != 0 {
		t.Fatalf("old text hashes survived %d %v", vectors, e)
	}
	for _, bad := range []Embedding{{ModelID: "", Values: []float32{1}}, {ModelID: "bad", Values: []float32{0}}, {ModelID: "bad", Values: []float32{float32(math.NaN())}}, {ModelID: "bad", Values: []float32{float32(math.Inf(1))}}} {
		if _, e = f.c.Recall(context.Background(), RecallRequest{Access: Access{Current: local.Owner}, Embedding: &bad}); !errors.Is(e, ErrInvalid) {
			t.Fatalf("invalid vector accepted %v", e)
		}
	}
}

func TestDurablePreservationRefreshAndSecretRejection(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	ref := f.put(t, 0, "durable", "Generated first")
	m := getMemory(t, f.c, ref.Owner, ref)
	path := filepath.Join(f.bindings[0].MemoryRoot, m.Note.Path)
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	raw = bytes.Replace(raw, []byte("title: Generated first"), []byte("title: Human title"), 1)
	raw = append(raw, []byte("\nHuman durable annotation.\n")...)
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	f.put(t, 0, "durable", "Generated second")
	after, e := os.ReadFile(path)
	if e != nil || !bytes.Contains(after, []byte("Human durable annotation")) || !bytes.Contains(after, []byte("Generated second")) {
		t.Fatal("durable edit lost")
	}
	if _, e = f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: ref.Owner}, Refs: []Ref{ref}}); !errors.Is(e, ErrInvalid) {
		t.Fatalf("durable automatic-forgotten %v", e)
	}
	secret := "ghp_" + strings.Repeat("x", 30)
	after = append(after, []byte(secret)...)
	if e = os.WriteFile(path, after, 0600); e != nil {
		t.Fatal(e)
	}
	refreshed, e := f.c.Refresh(context.Background(), RefreshRequest{Access: Access{Current: ref.Owner}, Budget: Budget{MaxDuration: time.Second}})
	if e != nil || refreshed.Conflicts != 1 {
		t.Fatalf("secret canonical refresh %+v %v", refreshed, e)
	}
	if _, e = f.c.Get(context.Background(), GetRequest{Access: Access{Current: ref.Owner}, Ref: ref}); !errors.Is(e, ErrNotFound) {
		t.Fatalf("secret note read %v", e)
	}
	if _, e = f.c.Export(context.Background(), ExportRequest{Access: Access{Current: ref.Owner}, Refs: []Ref{ref}, Destination: filepath.Join(t.TempDir(), "export")}); e == nil {
		t.Fatal("secret note exported")
	}
	var count int
	if e = f.c.db.QueryRow(`SELECT count(*) FROM brain_memory_search WHERE body LIKE ?`, "%"+secret+"%").Scan(&count); e != nil || count != 0 {
		t.Fatal("secret retained in projection")
	}
}

func TestSharingDefaultOffRevocationAndLineageForget(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"}, Owner{"two", "main"})
	var parent Ref
	for i := range 2 {
		o := f.observation(0, fmt.Sprint("query", i), "query", "source recipe")
		o.Event.Query = "source recipe"
		o.Event.Evidence = []learning.Evidence{{Path: "source.go", LineStart: 2, LineEnd: 2}}
		r := f.observe(t, o)
		parent = r.Refs[0]
	}
	help := f.observation(0, "help", "feedback", "")
	help.Target = &parent
	help.Event.Rating = "helpful"
	f.observe(t, help)
	maintained(t, f, 0)
	foreign := Access{Current: f.bindings[1].Owner, IncludeReusable: true}
	r, e := f.c.Recall(context.Background(), RecallRequest{Access: foreign, Query: "source recipe"})
	if e != nil || len(r.Memories) != 0 {
		t.Fatalf("default sharing enabled %+v %v", r, e)
	}
	b := f.bindings[0]
	b.Policy.ShareReusable = true
	b.PolicyVersion++
	f.setBinding(t, b)
	maintained(t, f, 0)
	r, e = f.c.Recall(context.Background(), RecallRequest{Access: foreign, Query: "source recipe"})
	if e != nil || len(r.Memories) != 1 || r.Memories[0].Scope != ScopeReusable || len(r.Memories[0].Parents) != 1 {
		t.Fatalf("recipe not evidence derived %+v %v", r, e)
	}
	recipe := r.Memories[0].Ref
	b.Policy.ShareReusable = false
	b.PolicyVersion++
	f.setBinding(t, b)
	r, e = f.c.Recall(context.Background(), RecallRequest{Access: foreign, Query: "source recipe"})
	if e != nil || len(r.Memories) != 0 {
		t.Fatalf("revocation leaked %+v %v", r, e)
	}
	b.Policy.MemoryEnabled = false
	b.Policy.Sensitive = true
	b.PolicyVersion++
	f.setBinding(t, b)
	forgot, e := f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: parent.Owner}, Refs: []Ref{parent}})
	if e != nil || len(forgot.Blocked) != 2 {
		t.Fatalf("disabled privacy cleanup/lineage %+v %v", forgot, e)
	}
	var count int
	if e = f.c.db.QueryRow(`SELECT count(*) FROM brain_memory_records WHERE ref=?`, recipe.String()).Scan(&count); e != nil || count != 0 {
		t.Fatal("descendant retained")
	}
}

func TestActiveWALReaderReturnsPendingAndRetryPurges(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	token := "distinctive-private-token-810421"
	r := f.observe(t, f.observation(0, "private", "lesson", token))
	reader, e := sql.Open("sqlite3", "file:"+filepath.ToSlash(filepath.Join(f.home, "brain.db"))+"?mode=ro&_busy_timeout=100")
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Close()
	tx, e := reader.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if e != nil {
		t.Fatal(e)
	}
	var count int
	if e = tx.QueryRow(`SELECT count(*) FROM brain_memory_records`).Scan(&count); e != nil {
		t.Fatal(e)
	}
	forgot, e := f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: r.Refs[0].Owner}, Refs: r.Refs})
	if e != nil || forgot.Purge != PurgePending {
		t.Fatalf("reader purge %+v %v", forgot, e)
	}
	if _, e = f.c.Get(context.Background(), GetRequest{Access: Access{Current: r.Refs[0].Owner}, Ref: r.Refs[0]}); !errors.Is(e, ErrNotFound) {
		t.Fatalf("barrier not immediate %v", e)
	}
	tx.Rollback()
	retried, e := f.c.RetryPurge(context.Background(), forgot.OperationID)
	if e != nil || retried.Purge != PurgeComplete {
		t.Fatalf("resumed purge %+v %v", retried, e)
	}
	if _, e = f.c.db.Exec(`INSERT INTO brain_memory_fts(brain_memory_fts) VALUES('optimize')`); e != nil {
		t.Fatal(e)
	}
	for _, table := range []string{"brain_memory_events", "brain_memory_search", "brain_memory_vectors", "brain_memory_notes_pending", "brain_memory_lineage"} {
		if e = f.c.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&count); e != nil || count != 0 {
			t.Fatalf("private representation %s retained: %d %v", table, count, e)
		}
	}
	_, _, _, _ = f.c.checkpoint(context.Background())
	raw, e := os.ReadFile(filepath.Join(f.home, "brain.db"))
	if e != nil || bytes.Contains(raw, []byte(token)) {
		t.Fatal("deleted token remained in database")
	}
}

func TestEventCapsCancellationAndUnavailableFreshness(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	f.c.retention.MaxEventRows = 2
	f.c.foreground.MaxBytes = 1
	for i := range 2 {
		r, e := f.c.Observe(context.Background(), f.observation(0, fmt.Sprint(i), "lesson", fmt.Sprint("topic", i)))
		if e != nil || r.State != "accepted" || !r.More {
			t.Fatalf("pending intake %+v %v", r, e)
		}
	}
	if _, e := f.c.Observe(context.Background(), f.observation(0, "overflow", "lesson", "overflow")); !errors.Is(e, ErrCapacity) {
		t.Fatalf("journal grew unbounded %v", e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := f.c.Maintain(ctx, MaintenanceRequest{Current: f.bindings[0].Owner}); !errors.Is(e, context.Canceled) {
		t.Fatalf("cancelled maintenance %v", e)
	}
	maintained(t, f, 0)
	f.c.foreground.MaxBytes = 1 << 20
	o := f.observation(0, "evidence", "lesson", "fresh evidence")
	o.Event.Evidence = []learning.Evidence{{Path: "source.go", LineStart: 2, LineEnd: 2}}
	r := f.observe(t, o)
	b := f.bindings[0]
	b.Available = false
	b.PolicyVersion++
	f.setBinding(t, b)
	m := getMemory(t, f.c, b.Owner, r.Refs[0])
	if m.Record.Freshness != "unavailable" || m.Record.Trust == "source-verified" {
		t.Fatalf("unavailable root verified %+v", m.Record)
	}
	if _, e := os.Stat(filepath.Join(b.MemoryRoot, m.Note.Path)); e != nil {
		t.Fatal("unavailable project lost memory")
	}
}

func TestFutureMemorySchemaRefusedUntouched(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "brain.db")
	db, e := sql.Open("sqlite3", dsn(path, "rwc"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(`CREATE TABLE brain_memory_meta(key TEXT PRIMARY KEY,value TEXT);INSERT INTO brain_memory_meta VALUES('schema_version','999');CREATE TABLE retained_registry(value TEXT);INSERT INTO retained_registry VALUES('untouched')`); e != nil {
		t.Fatal(e)
	}
	db.Close()
	if e = os.Chmod(path, 0640); e != nil {
		t.Fatal(e)
	}
	before, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if c, e := Open(context.Background(), Options{Home: home, Create: true}); e == nil {
		c.Close()
		t.Fatal("future schema opened")
	}
	after, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(before, after) {
		t.Fatal("future schema changed")
	}
	info, e := os.Stat(path)
	if e != nil || info.Mode().Perm() != 0640 {
		t.Fatal("future file permissions changed")
	}
}
