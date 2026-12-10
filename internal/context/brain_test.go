package context

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/workspace"
)

// Only the registry is synthetic: all notes, projections, scoped catalog reads,
// and context packets use their real implementations in isolated directories.
type contextBrainRegistry []brain.Binding

func (registry contextBrainRegistry) LookupTx(ctx context.Context, _ *sql.Tx, owner brain.Owner) (brain.Binding, error) {
	if err := ctx.Err(); err != nil {
		return brain.Binding{}, err
	}
	for _, binding := range registry {
		if binding.Owner == owner {
			return binding, nil
		}
	}
	return brain.Binding{}, brain.ErrNotFound
}
func (registry contextBrainRegistry) SelectTx(ctx context.Context, _ *sql.Tx, current brain.Owner, selection brain.Selection) ([]brain.Binding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var selected []brain.Binding
	for _, binding := range registry {
		switch selection.Mode {
		case "", brain.SelectCurrent:
			if binding.Owner != current {
				continue
			}
		case brain.SelectProjects:
			if !slices.Contains(selection.ProjectIDs, binding.Owner.ProjectID) {
				continue
			}
		case brain.SelectAll:
		default:
			return nil, brain.ErrInvalid
		}
		if len(selection.WorktreeIDs) > 0 && !slices.Contains(selection.WorktreeIDs, binding.Owner.WorktreeID) {
			continue
		}
		selected = append(selected, binding)
	}
	return selected, nil
}

type contextBrainFixture struct {
	catalog  *brain.Catalog
	registry contextBrainRegistry
	service  *Service
}

func newContextBrain(t *testing.T) contextBrainFixture {
	t.Helper()
	t.Setenv("PROWL_LEARNING", "on")
	registry := contextBrainRegistry{}
	for _, owner := range []brain.Owner{{ProjectID: "project-a", WorktreeID: "main"}, {ProjectID: "project-b", WorktreeID: "main"}, {ProjectID: "project-a", WorktreeID: "linked"}} {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "cache.go"), []byte("package cache\nfunc CachePolicy() string { return \""+owner.ProjectID+"-"+owner.WorktreeID+"\" }\n"), 0600); err != nil {
			t.Fatal(err)
		}
		registry = append(registry, brain.Binding{Owner: owner, SourceRoot: root, MemoryRoot: filepath.Join(t.TempDir(), "notes"), Policy: workspace.Policy{MemoryEnabled: true, ShareReusable: true}, PolicyVersion: 1, Available: true})
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	catalog, err := brain.Open(context.Background(), brain.Options{Home: filepath.Join(t.TempDir(), "brain"), Create: true, Registry: registry, Now: func() time.Time { return now }, Foreground: brain.Budget{MaxDuration: time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = catalog.Close() })
	return contextBrainFixture{catalog: catalog, registry: registry, service: &Service{Brain: catalog, MemoryOwner: registry[0].Owner, Root: registry[0].SourceRoot}}
}
func (fixture contextBrainFixture) put(t *testing.T, index int, id, title, body string) brain.Ref {
	t.Helper()
	ref, err := fixture.catalog.PutNote(context.Background(), brain.PutNoteRequest{Owner: fixture.registry[index].Owner, Note: knowledge.NotebookNote{Path: id + ".md", Kind: knowledge.NotebookDurable, Document: &knowledge.Document{Type: "Playbook", Title: title, Body: []byte(body), Prowl: knowledge.Metadata{ID: id}}}})
	if err != nil {
		t.Fatal(err)
	}
	return ref
}
func (fixture contextBrainFixture) observe(t *testing.T, index int, eventID, session string, event learning.Event, target *brain.Ref) brain.Ref {
	t.Helper()
	binding := fixture.registry[index]
	receipt, err := fixture.catalog.Observe(context.Background(), brain.Observation{Key: brain.EventKey{Owner: binding.Owner, ProducerID: "context-test", Epoch: "one", ID: eventID}, SessionID: session, Origin: brain.Origin{Owner: binding.Owner, Root: binding.SourceRoot, Revision: "captured-revision", Dirty: true}, Event: event, Target: target})
	if err != nil {
		t.Fatal(err)
	}
	if len(receipt.Refs) == 0 {
		t.Fatalf("no published ref: %+v", receipt)
	}
	return receipt.Refs[0]
}
func packetItem(packet Packet, id string) (Item, bool) {
	for _, item := range packet.Items {
		if item.ID == id {
			return item, true
		}
	}
	return Item{}, false
}

func TestBrainContextScopesBeforeRankingAndQualifiedRecovery(t *testing.T) {
	fixture := newContextBrain(t)
	current := fixture.put(t, 0, "same", "Lantern current", "Lantern current project guidance.")
	foreign := fixture.put(t, 1, "same", "Lantern foreign private collision", strings.Repeat("Lantern foreign private ", 40))
	for i := range brainRecallLimit + 2 {
		fixture.put(t, 1, fmt.Sprintf("foreign-%02d", i), "Lantern foreign private", strings.Repeat("Lantern ", 40))
	}
	packet, err := fixture.service.Execute(context.Background(), Request{Question: "Lantern", BudgetTokens: 1200})
	if err != nil {
		t.Fatal(err)
	}
	if _, found := packetItem(packet, current.String()); !found {
		t.Fatalf("current match crowded out: %+v", packet)
	}
	raw, _ := json.Marshal(packet)
	if strings.Contains(string(raw), "foreign private") || strings.Contains(string(raw), fixture.registry[1].SourceRoot) || strings.Contains(string(raw), fixture.registry[1].Owner.ProjectID) {
		t.Fatalf("foreign metadata leaked: %s", raw)
	}

	selected, err := fixture.service.SearchContext(context.Background(), Request{Question: "collision", MemorySelection: brain.Selection{Mode: brain.SelectProjects, ProjectIDs: []string{foreign.Owner.ProjectID}}, BudgetBytes: 100000})
	if err != nil {
		t.Fatal(err)
	}
	if _, found := packetItem(selected, foreign.String()); !found {
		t.Fatalf("explicit foreign note missing: %+v", selected)
	}
	if _, found := packetItem(selected, current.String()); found {
		t.Fatalf("selection widened to unrelated project: %+v", selected)
	}

	recovered, err := fixture.service.GetContext(context.Background(), Request{IDs: []string{current.String(), foreign.String()}, Mode: ModeFull, BudgetBytes: 100000})
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []brain.Ref{current, foreign} {
		item, found := packetItem(recovered, ref.String())
		if !found || item.DetailResource != ref.String() || item.Citations[0].URI != ref.String() || item.Citations[0].Origin.Owner != ref.Owner {
			t.Fatalf("qualified recovery collision: %+v", recovered)
		}
	}
}

func TestBrainContextReusableEvidenceKeepsForeignOrigin(t *testing.T) {
	fixture := newContextBrain(t)
	var parent brain.Ref
	for i, session := range []string{"one", "two"} {
		parent = fixture.observe(t, 1, fmt.Sprintf("query-%d", i), session, learning.Event{Kind: "query", Query: "Lantern cache recipe", Evidence: []learning.Evidence{{Path: "cache.go", LineStart: 2, LineEnd: 2}}}, nil)
	}
	fixture.observe(t, 1, "helpful", "two", learning.Event{Kind: "feedback", Rating: "helpful"}, &parent)
	_, err := fixture.catalog.Maintain(context.Background(), brain.MaintenanceRequest{Current: parent.Owner, Budget: brain.Budget{MaxDuration: time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	packet, err := fixture.service.SearchContext(context.Background(), Request{Question: "Lantern cache recipe", Mode: ModeFull, BudgetBytes: 20000})
	if err != nil {
		t.Fatal(err)
	}
	var reusable *Item
	for i := range packet.Items {
		if packet.Items[i].Kind == "memory:reusable" {
			reusable = &packet.Items[i]
			break
		}
	}
	if reusable == nil {
		t.Fatalf("eligible reusable recipe missing: %+v", packet)
	}
	if _, found := packetItem(packet, parent.String()); found {
		t.Fatalf("private parent leaked alongside reusable: %+v", packet)
	}
	if reusable.Freshness != "current" || len(reusable.Citations) < 2 {
		t.Fatalf("foreign evidence resolved against requester: %+v", reusable)
	}
	for _, citation := range reusable.Citations {
		if citation.Origin == nil || citation.Origin.Owner != parent.Owner || citation.Origin.Root != fixture.registry[1].SourceRoot || citation.Origin.Revision != "captured-revision" || !citation.Origin.Dirty {
			t.Fatalf("lost origin: %+v", citation)
		}
		if strings.HasPrefix(citation.URI, "prowl://source/") {
			t.Fatalf("foreign evidence used local resource: %+v", citation)
		}
	}
}

func TestBrainContextSessionIsolationIncludingExplicitEmpty(t *testing.T) {
	fixture := newContextBrain(t)
	one := fixture.observe(t, 0, "handoff-one", "one", learning.Event{Kind: "handoff", Topic: "Lantern handoff", Summary: "Lantern private session one"}, nil)
	two := fixture.observe(t, 0, "handoff-two", "two", learning.Event{Kind: "handoff", Topic: "Lantern handoff", Summary: "Lantern private session two"}, nil)
	foreign := fixture.observe(t, 1, "handoff-foreign", "one", learning.Event{Kind: "handoff", Topic: "Lantern handoff", Summary: "Lantern foreign session"}, nil)
	fixture.service.MemorySession = func(context.Context) string { return "one" }
	for _, test := range []struct {
		session string
		want    string
	}{{"one", one.String()}, {"two", two.String()}, {"", ""}} {
		ctx := brain.WithSession(context.Background(), test.session)
		packet, err := fixture.service.SearchContext(ctx, Request{Question: "Lantern", MemorySelection: brain.Selection{Mode: brain.SelectAll}, BudgetBytes: 20000})
		if err != nil {
			t.Fatal(err)
		}
		for _, ref := range []brain.Ref{one, two, foreign} {
			_, found := packetItem(packet, ref.String())
			if found != (ref.String() == test.want) {
				t.Fatalf("session %q: %+v", test.session, packet)
			}
		}
		get, err := fixture.service.GetContext(ctx, Request{IDs: []string{foreign.String(), one.String(), two.String()}, BudgetBytes: 20000})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range get.Items {
			if item.ID != test.want {
				t.Fatalf("qualified ref bypassed session privacy: %+v", get)
			}
		}
	}
	packet, err := fixture.service.SearchContext(brain.WithSession(context.Background(), "one"), Request{Question: "Lantern", SessionID: "two", BudgetBytes: 20000})
	if err != nil {
		t.Fatal(err)
	}
	if _, found := packetItem(packet, two.String()); !found {
		t.Fatalf("explicit request session lost: %+v", packet)
	}
}

func TestBrainContextCanonicalChangesAndBudgetRecovery(t *testing.T) {
	fixture := newContextBrain(t)
	ref := fixture.put(t, 0, "canonical", "Lantern canonical", strings.Repeat("Canonical payload is never stale. ", 100))
	packet, err := fixture.service.Search(Request{Question: "Lantern", BudgetBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(packet.Items) != 0 || !slices.Contains(packet.OmittedIDs, ref.String()) || packet.Omitted["budget"] == 0 {
		t.Fatalf("missing qualified omission: %+v", packet)
	}
	recovered, err := fixture.service.Get(Request{IDs: []string{ref.String()}, Mode: ModeFull, BudgetBytes: 12000})
	if err != nil {
		t.Fatal(err)
	}
	if item, found := packetItem(recovered, ref.String()); !found || !strings.Contains(item.Content, "Canonical payload") {
		t.Fatalf("qualified recovery failed: %+v", recovered)
	}
	if err := os.Remove(filepath.Join(fixture.registry[0].MemoryRoot, "canonical.md")); err != nil {
		t.Fatal(err)
	}
	for _, request := range []Request{{Question: "Lantern", BudgetBytes: 12000}, {IDs: []string{ref.String()}, BudgetBytes: 12000}} {
		packet, err := fixture.service.Execute(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		if _, found := packetItem(packet, ref.String()); found {
			t.Fatalf("deleted canonical text returned: %+v", packet)
		}
	}
}

func TestBrainContextBatchFreezesBoundedCanonicalCandidates(t *testing.T) {
	fixture := newContextBrain(t)
	ref := fixture.put(t, 0, "batch", "Lantern batch", "Canonical batch snapshot before mutation.")
	calls := 0
	fixture.service.OnSearch = func(context.Context, Request, Packet) {
		calls++
		if calls == 1 {
			fixture.put(t, 0, "batch", "Lantern batch", "Replacement canonical text after first query.")
		}
	}
	packets, err := fixture.service.Batch(context.Background(), []Request{{Question: "Lantern", Mode: ModeFull, BudgetBytes: 20000}, {IDs: []string{ref.String()}, Mode: ModeFull, BudgetBytes: 20000}})
	if err != nil {
		t.Fatal(err)
	}
	for _, packet := range packets {
		item, found := packetItem(packet, ref.String())
		if !found || !strings.Contains(item.Content, "before mutation") || strings.Contains(item.Content, "Replacement") {
			t.Fatalf("batch mixed canonical generations: %+v", packets)
		}
	}
	packet, err := fixture.service.Get(Request{IDs: []string{ref.String()}, Mode: ModeFull, BudgetBytes: 20000})
	if err != nil {
		t.Fatal(err)
	}
	if item, found := packetItem(packet, ref.String()); !found || !strings.Contains(item.Content, "Replacement") {
		t.Fatalf("snapshot escaped batch: %+v", packet)
	}
	_, raw, err := EncodeBatch(packets, ResponseBudget{Bytes: 6000}, JSONValueEncoder)
	if err != nil || len(raw) > 6000 {
		t.Fatalf("whole batch budget: bytes=%d err=%v", len(raw), err)
	}
}

type contextCancelReranker struct{ cancel context.CancelFunc }

func (reranker contextCancelReranker) Scores(string, []Candidate) (map[string]float64, error) {
	reranker.cancel()
	return nil, nil
}
func TestContextCallbackReceivesActualCanceledRequestAndSession(t *testing.T) {
	type key struct{}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "execution"))
	defer cancel()
	service := &Service{ProjectLocalKnowledge: []*knowledge.Document{{Path: "note.md", Type: "Note", Title: "Lantern", Body: []byte("Request context observation.")}}}
	service.Reranker = contextCancelReranker{cancel: cancel}
	called := false
	service.OnSearch = func(actual context.Context, request Request, packet Packet) {
		called = true
		if !errors.Is(actual.Err(), context.Canceled) || actual.Value(key{}) != "execution" || brain.SessionID(actual) != "request-session" || request.Context != actual || packet.TraceID == "" {
			t.Fatalf("stale assembly context: request=%+v err=%v session=%q", request, actual.Err(), brain.SessionID(actual))
		}
	}
	if _, err := service.Execute(ctx, Request{Question: "Lantern", SessionID: "request-session"}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("successful packed search did not notify observer")
	}
}

func TestBrainBatchCanonicalSnapshotHasFiniteBytesAndRecoverableOmissions(t *testing.T) {
	fixture := newContextBrain(t)
	var ids []string
	payload := strings.Repeat("canonical payload ", brainBatchBytes/(6*len("canonical payload ")))
	for i := range 8 {
		ref := fixture.put(t, 0, fmt.Sprintf("large-%d", i), "Lantern bounded snapshot", payload)
		ids = append(ids, ref.String())
	}
	packets, err := fixture.service.Batch(context.Background(), []Request{{IDs: ids, Mode: ModeFull, BudgetBytes: brainBatchBytes}})
	if err != nil {
		t.Fatal(err)
	}
	packet := packets[0]
	if packet.Omitted["memory_budget"] == 0 || len(packet.OmittedIDs) == 0 {
		t.Fatalf("snapshot was not bounded: %+v", packet.Budget)
	}
	bytes := 0
	for _, item := range packet.Items {
		bytes += len(item.Content)
	}
	if bytes > brainBatchBytes {
		t.Fatalf("snapshot exceeds byte cap: %d", bytes)
	}
	// Omitted refs remain recoverable outside this batch's finite snapshot.
	recovered, err := fixture.service.Get(Request{IDs: packet.OmittedIDs, Mode: ModeFull, BudgetBytes: brainBatchBytes})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range packet.OmittedIDs {
		if item, found := packetItem(recovered, id); !found || !strings.Contains(item.Content, "canonical payload") {
			t.Fatalf("snapshot omission cannot be recovered: %+v", recovered)
		}
	}
	_, raw, err := EncodeBatch(packets, ResponseBudget{Bytes: 6000}, JSONValueEncoder)
	if err != nil || len(raw) > 6000 {
		t.Fatalf("shared batch envelope: bytes=%d err=%v", len(raw), err)
	}
}

func TestBrainAutomaticOptOutKeepsDurableNotesAndReviewedPolicy(t *testing.T) {
	fixture := newContextBrain(t)
	durable := fixture.put(t, 0, "durable", "Lantern durable", "Explicit durable user note.")
	handoff := fixture.observe(t, 0, "optout-handoff", "one", learning.Event{Kind: "handoff", Topic: "Lantern automatic", Summary: "Lantern automatic handoff"}, nil)
	fixture.service.IgnoreAutomatic = true
	ctx := brain.WithSession(context.Background(), "one")
	for _, request := range []Request{{Question: "Lantern", BudgetBytes: 20000}, {IDs: []string{durable.String(), handoff.String()}, BudgetBytes: 20000}} {
		packet, err := fixture.service.Execute(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		if _, found := packetItem(packet, durable.String()); !found {
			t.Fatalf("automatic optout hid durable note: %+v", packet)
		}
		if _, found := packetItem(packet, handoff.String()); found {
			t.Fatalf("automatic optout leaked handoff: %+v", packet)
		}
	}

	service, repo := knowledgeFixture(t)
	writeKnowledge(t, repo, "reviewed.md", "reviewed", "Lantern reviewed policy", "Reviewed repository policy remains independent.")
	record := learning.Record{ID: "auto_0123456789abcdef0123456789abcdef", Topic: "Lantern legacy", Kind: "lesson", Status: "provisional", Trust: "agent-suggestion", Scope: learning.Scope(service.Root), Summary: "Lantern legacy automatic", Content: "Legacy automatic body must not be duplicated.", Observations: 1, CreatedAt: "2026-12-10T00:00:00Z", UpdatedAt: "2026-12-10T00:00:00Z", ExpiresAt: "2099-01-01T00:00:00Z", Path: "learned/auto_0123456789abcdef0123456789abcdef.md"}
	doc, err := learning.RecordDocument(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Write(doc); err != nil {
		t.Fatal(err)
	}
	before, err := service.Search(Request{Question: "Lantern", BudgetBytes: 20000})
	if err != nil {
		t.Fatal(err)
	}
	if _, found := packetItem(before, "concept:"+record.ID); !found {
		t.Fatalf("legacy fixture was not retrievable: %+v", before)
	}
	service.Brain = fixture.catalog
	service.MemoryOwner = fixture.registry[0].Owner
	service.AdditionalKnowledge = []*knowledge.Repository{repo}
	service.ProjectLocalKnowledge = []*knowledge.Document{doc}
	packet, err := service.Search(Request{Question: "Lantern", BudgetBytes: 20000})
	if err != nil {
		t.Fatal(err)
	}
	if _, found := packetItem(packet, "concept:reviewed"); !found {
		t.Fatalf("accepted policy was filtered with automatic memory: %+v", packet)
	}
	raw, _ := json.Marshal(packet)
	if strings.Contains(string(raw), record.ID) || strings.Contains(string(raw), "Legacy automatic body") {
		t.Fatalf("migrated legacy automatic duplicated: %s", raw)
	}
}

func TestBrainContextDefaultWorktreeAndNamedProjectSelection(t *testing.T) {
	fixture := newContextBrain(t)
	current := fixture.put(t, 0, "same", "Lantern main worktree", "Main worktree observation.")
	linked := fixture.put(t, 2, "same", "Lantern linked worktree", "Linked worktree observation.")
	private := fixture.observe(t, 2, "linked-session", "one", learning.Event{Kind: "handoff", Topic: "Lantern linked", Summary: "Lantern linked private handoff"}, nil)
	ctx := brain.WithSession(context.Background(), "one")
	packet, err := fixture.service.SearchContext(ctx, Request{Question: "Lantern", BudgetBytes: 20000})
	if err != nil {
		t.Fatal(err)
	}
	if _, found := packetItem(packet, current.String()); !found {
		t.Fatalf("current worktree omitted: %+v", packet)
	}
	if _, found := packetItem(packet, linked.String()); found {
		t.Fatalf("default crossed worktree: %+v", packet)
	}
	selected, err := fixture.service.SearchContext(ctx, Request{Question: "Lantern", MemorySelection: brain.Selection{Mode: brain.SelectProjects, ProjectIDs: []string{current.Owner.ProjectID}}, BudgetBytes: 20000})
	if err != nil {
		t.Fatal(err)
	}
	if _, found := packetItem(selected, linked.String()); !found {
		t.Fatalf("named project did not include selected worktrees: %+v", selected)
	}
	if _, found := packetItem(selected, private.String()); found {
		t.Fatalf("named project widened session authority: %+v", selected)
	}
}

func TestBrainContextQueryEmbeddingsRequireExplicitMatchingModelIdentity(t *testing.T) {
	fixture := newContextBrain(t)
	ref := fixture.put(t, 0, "cache", "Cache", "Evict records beyond capacity.")
	model := &recallEmbedder{identity: "brain-context-model-v1"}
	_, err := fixture.catalog.Refresh(context.Background(), brain.RefreshRequest{Access: brain.Access{Current: fixture.registry[0].Owner}, Embedder: model})
	if err != nil {
		t.Fatal(err)
	}
	fixture.service.KnowledgeEmbedder = model
	packet, err := fixture.service.Search(Request{Question: "bounded storage", BudgetBytes: 20000})
	if err != nil {
		t.Fatal(err)
	}
	if _, found := packetItem(packet, ref.String()); !found {
		t.Fatalf("explicit query embedding was not used: %+v", packet)
	}
	fixture.service.KnowledgeEmbedder = &recallEmbedder{identity: "brain-context-model-v2"}
	packet, err = fixture.service.Search(Request{Question: "bounded storage", BudgetBytes: 20000})
	if err != nil {
		t.Fatal(err)
	}
	if _, found := packetItem(packet, ref.String()); found {
		t.Fatalf("query reused a different model projection: %+v", packet)
	}
}
