package brain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/learning"
)

func TestExplicitBroadCleanupAllSessionsAndDisabledPolicy(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	owner := f.bindings[0].Owner
	durable := f.put(t, 0, "user-note", "Human durable content")
	for _, session := range []string{"ended-A", "ended-B"} {
		o := f.observation(0, session, "handoff", "Ended private handoff")
		o.SessionID = session
		f.observe(t, o)
	}
	f.observe(t, f.observation(0, "project", "lesson", "Project observation"))
	status, e := f.c.Status(context.Background(), Access{Current: owner})
	if e != nil || !status.Enabled || status.Automatic != 1 || status.Durable != 1 {
		t.Fatalf("scoped metadata status %+v %v", status, e)
	}
	ordinary, e := f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: owner}, All: true})
	if e != nil || len(ordinary.Blocked) != 1 {
		t.Fatalf("default broad cleanup widened sessions %+v %v", ordinary, e)
	}
	a, e := f.c.Recall(context.Background(), RecallRequest{Access: Access{Current: owner, SessionID: "ended-A"}, Query: "Ended private handoff", IncludeStale: true})
	if e != nil || len(a.Memories) != 1 {
		t.Fatalf("default cleanup erased another session %+v %v", a, e)
	}
	b := f.bindings[0]
	b.Policy.MemoryEnabled = false
	b.Policy.Sensitive = true
	b.PolicyVersion++
	f.setBinding(t, b)
	all, e := f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: owner}, All: true, AllSessions: true})
	if e != nil || len(all.Blocked) != 2 {
		t.Fatalf("owner all-session cleanup failed %+v %v", all, e)
	}
	opaque, e := json.Marshal(all)
	if e != nil || bytes.Contains(opaque, []byte("ended-A")) || bytes.Contains(opaque, []byte("Ended private")) {
		t.Fatal("cleanup disclosed session payload")
	}
	if _, e = os.Stat(filepath.Join(b.MemoryRoot, "notes/user-note.md")); e != nil {
		t.Fatal("durable note deleted by broad automatic cleanup")
	}
	b.Policy.MemoryEnabled = true
	b.Policy.Sensitive = false
	b.PolicyVersion++
	f.setBinding(t, b)
	m := getMemory(t, f.c, owner, durable)
	if !bytes.Contains(m.Document.Body, []byte("Human durable content")) {
		t.Fatal("durable content changed")
	}
}
func TestTopicCleanupIncludesRetiredAndExpiredWithoutRecallEnumeration(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	o := f.observation(0, "retire", "lesson", "forget this topic")
	r := f.observe(t, o)
	wrong := f.observation(0, "wrong", "feedback", "")
	wrong.Target = &r.Refs[0]
	wrong.Event.Rating = "wrong"
	f.observe(t, wrong)
	if _, e := f.c.Get(context.Background(), GetRequest{Access: Access{Current: o.Key.Owner}, Ref: r.Refs[0]}); !errors.Is(e, ErrNotFound) {
		t.Fatalf("retired data eligible %v", e)
	}
	forgot, e := f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: o.Key.Owner}, Topic: "  FORGET  this TOPIC  "})
	if e != nil || len(forgot.Blocked) != 1 {
		t.Fatalf("retired topic omitted %+v %v", forgot, e)
	}
	expired := f.observe(t, f.observation(0, "expired", "lesson", "expired topic"))
	f.now = f.now.Add(91 * 24 * time.Hour)
	forgot, e = f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: o.Key.Owner}, Topic: "expired topic"})
	if e != nil || len(forgot.Blocked) != 1 || forgot.Blocked[0].Ref != expired.Refs[0] {
		t.Fatalf("expired topic omitted %+v %v", forgot, e)
	}
}
func TestExportAllDoesNotUseRecallLimitAndRefusesCollisions(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	owner := f.bindings[0].Owner
	for i := range 130 {
		f.put(t, 0, fmt.Sprint("note-", i), "Durable export note")
	}
	destination := t.TempDir()
	access := Access{Current: owner, Selection: Selection{Mode: SelectProjects, ProjectIDs: []string{owner.ProjectID}}}
	r, e := f.c.Export(context.Background(), ExportRequest{Access: access, All: true, Destination: destination, ResponseBytes: 512})
	if e != nil || r.Notes != 130 {
		t.Fatalf("broad export silently truncated %+v %v", r, e)
	}
	for _, id := range []string{"note-0", "note-129"} {
		if _, e = os.Stat(filepath.Join(destination, owner.ProjectID, owner.WorktreeID, "notes", id+".md")); e != nil {
			t.Fatal("explicit export file missing", id, e)
		}
	}
	collision := t.TempDir()
	human := filepath.Join(collision, "human.md")
	if e = os.WriteFile(human, []byte("Human-owned Markdown"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = f.c.Export(context.Background(), ExportRequest{Access: access, All: true, Destination: collision}); e == nil {
		t.Fatal("collision destination accepted")
	}
	raw, e := os.ReadFile(human)
	if e != nil || string(raw) != "Human-owned Markdown" {
		t.Fatal("human export destination overwritten")
	}
	b := f.bindings[0]
	b.Policy.MemoryEnabled = false
	b.PolicyVersion++
	f.setBinding(t, b)
	if _, e = f.c.Export(context.Background(), ExportRequest{Access: access, All: true, Destination: filepath.Join(t.TempDir(), "forbidden")}); !errors.Is(e, ErrPolicy) {
		t.Fatalf("disabled data exported %v", e)
	}
}
func TestMultiOriginRecipeRevocationAndForgetPurgeEveryDescendant(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"}, Owner{"two", "main"}, Owner{"viewer", "main"})
	parents := make([]Ref, 2)
	for index := range 2 {
		for i := range 2 {
			o := f.observation(index, fmt.Sprint("query", i), "query", "shared source recipe")
			o.Event.Query = "shared source recipe"
			o.Event.Evidence = []learning.Evidence{{Path: "source.go", LineStart: 2, LineEnd: 2}}
			r := f.observe(t, o)
			parents[index] = r.Refs[0]
		}
		help := f.observation(index, "help", "feedback", "")
		help.Target = &parents[index]
		help.Event.Rating = "helpful"
		f.observe(t, help)
		b := f.bindings[index]
		b.Policy.ShareReusable = true
		b.PolicyVersion++
		f.setBinding(t, b)
	}
	maintained(t, f, 0)
	viewer := Access{Current: f.bindings[2].Owner, IncludeReusable: true}
	r, e := f.c.Recall(context.Background(), RecallRequest{Access: viewer, Query: "shared source recipe"})
	if e != nil || len(r.Memories) != 1 || len(r.Memories[0].Parents) != 2 || len(r.Memories[0].Evidence) != 2 {
		t.Fatalf("independent origins not retained %+v %v", r, e)
	}
	recipe := r.Memories[0].Ref
	b := f.bindings[1]
	b.Policy.ShareReusable = false
	b.PolicyVersion++
	f.setBinding(t, b)
	r, e = f.c.Recall(context.Background(), RecallRequest{Access: viewer, Query: "shared source recipe"})
	if e != nil || len(r.Memories) != 0 {
		t.Fatalf("secondary origin revocation ignored %+v %v", r, e)
	}
	forgot, e := f.c.Forget(context.Background(), ForgetRequest{Access: Access{Current: parents[1].Owner}, Refs: []Ref{parents[1]}})
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, barrier := range forgot.Blocked {
		found = found || barrier.Ref == recipe
	}
	if !found {
		t.Fatalf("secondary origin did not purge descendant %+v", forgot)
	}
}
func TestStagedEvidenceDriftRepairsCanonicalWithoutRecount(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	var ref Ref
	for i := range 2 {
		o := f.observation(0, fmt.Sprint("proof", i), "query", "staged evidence")
		o.Event.Query = "staged evidence"
		o.Event.Evidence = []learning.Evidence{{Path: "source.go", LineStart: 2, LineEnd: 2}}
		ref = f.observe(t, o).Refs[0]
	}
	f.c.foreground.MaxBytes = 1
	o := f.observation(0, "staged", "query", "staged evidence")
	o.Event.Query = "staged evidence"
	o.Event.Evidence = []learning.Evidence{{Path: "source.go", LineStart: 2, LineEnd: 2}}
	if _, e := f.c.Observe(context.Background(), o); e != nil {
		t.Fatal(e)
	}
	var key string
	var data []byte
	if e := f.c.db.QueryRow(`SELECT key,payload FROM brain_memory_events WHERE state='accepted'`).Scan(&key, &data); e != nil {
		t.Fatal(e)
	}
	var j journalEvent
	if e := json.Unmarshal(data, &j); e != nil {
		t.Fatal(e)
	}
	if e := f.c.foldOne(context.Background(), f.bindings[0], key, j); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(f.bindings[0].SourceRoot, "source.go"), []byte("package source\nfunc Changed() {}\n"), 0600); e != nil {
		t.Fatal(e)
	}
	maintained(t, f, 0)
	m := getMemory(t, f.c, ref.Owner, ref)
	if m.Record.Observations != 3 || m.Record.Freshness != "stale" || m.Record.Trust == "source-verified" || m.Document.Prowl.Confidence == "verified" {
		t.Fatalf("stale snapshot published as proof %+v %+v", m.Record, m.Document.Prowl)
	}
}
func TestSecretAdmissionRejectedBeforeEventRetention(t *testing.T) {
	f := newFixture(t, Owner{"one", "main"})
	o := f.observation(0, "unsafe-admission", "lesson", "safe observation")
	o.Admission = "ghp_" + strings.Repeat("x", 30)
	if _, e := f.c.Observe(context.Background(), o); e == nil {
		t.Fatal("secret envelope admission accepted")
	}
	status, e := f.c.Status(context.Background(), Access{Current: o.Key.Owner})
	if e != nil || status.Events != 0 || status.Automatic != 0 {
		t.Fatalf("rejected envelope retained %+v %v", status, e)
	}
}
