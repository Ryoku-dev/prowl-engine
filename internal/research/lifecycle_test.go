package research

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/learning"
)

func TestReplayBarriersSurviveReopenAndReferencesGrantNoAccess(t *testing.T) {
	f := newFixture(t, Retention{})
	r := f.put(t, "https://example.org/persistent", "persistently forgotten evidence")
	ref, err := ParseRef(r.Ref)
	if err != nil || ref.Owner != f.a.Owner || ref.ID != r.ID || ref.String() != r.Ref {
		t.Fatalf("qualified reference: %+v %v", ref, err)
	}
	if _, err = ParseRef("research:v1/%70roject/worktree//" + r.ID); err == nil {
		t.Fatal("noncanonical reference accepted")
	}
	if _, err = f.s.Forget(context.Background(), ForgetRequest{Access: f.a, IDs: []string{r.ID}}); err != nil {
		t.Fatal(err)
	}
	if err = f.s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(context.Background(), Options{Home: f.home, Owner: f.a.Owner, Registry: f.registry, Now: f.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	ticket, err := reopened.Begin(context.Background(), f.a)
	if err != nil {
		t.Fatal(err)
	}
	req := f.requestForReopen(ticket, r.Source.URI)
	if _, err = reopened.Put(context.Background(), req); !errors.Is(err, ErrBlocked) {
		t.Fatalf("reopen forgot source barrier: %v", err)
	}
	foreign := f.a
	foreign.Owner.WorktreeID = "other-worktree"
	if _, err = reopened.Get(context.Background(), GetRequest{Access: foreign, ID: ref.ID}); err == nil {
		t.Fatal("reference granted foreign worktree access")
	}
}
func (f *fixture) requestForReopen(ticket Ticket, uri string) PutRequest {
	return PutRequest{Access: f.a, Ticket: ticket, Source: evidence.Source{Kind: "host", URI: uri}, Raw: []byte("new payload at forgotten location"), Text: "new payload at forgotten location", Provenance: Provenance{Producer: "fixture", Version: "1"}}
}

func TestExpiryReclaimsDerivedProjectionsBeforeSearch(t *testing.T) {
	f := newFixture(t, Retention{TTL: time.Hour})
	root := f.put(t, "https://example.org/root", "root evidence")
	midReq := f.request(t, context.Background(), f.a, "https://example.org/middle", "short-lived intermediate")
	midReq.Parents = []string{root.ID}
	midReq.TTL = time.Minute
	mid, err := f.s.Put(context.Background(), midReq)
	if err != nil {
		t.Fatal(err)
	}
	leafReq := f.request(t, context.Background(), f.a, "https://example.org/leaf", "long-lived derived amethyst")
	leafReq.Parents = []string{mid.ID}
	leaf, err := f.s.Put(context.Background(), leafReq)
	if err != nil {
		t.Fatal(err)
	}
	f.clock.advance(2 * time.Minute)
	results, err := f.s.Search(context.Background(), SearchRequest{Access: f.a, Query: "amethyst"})
	if err != nil || len(results.Hits) != 0 {
		t.Fatalf("expired ancestry remained searchable: %+v %v", results, err)
	}
	var n int
	if err = f.s.db.QueryRow(`SELECT count(*) FROM research_records WHERE id IN (?,?)`, mid.ID, leaf.ID).Scan(&n); err != nil || n != 0 {
		t.Fatal("expired derived raw/text projections remained")
	}
	if _, err = f.s.Get(context.Background(), GetRequest{Access: f.a, ID: root.ID}); err != nil {
		t.Fatalf("unexpired ancestor removed: %v", err)
	}
}

func TestCanonicalLessonLinkageAndAncestorForgetAfterExpiry(t *testing.T) {
	f := newFixture(t, Retention{TTL: time.Hour})
	root := f.put(t, "https://example.org/ancestor", "external ancestor untrusted")
	midReq := f.request(t, context.Background(), f.a, "https://example.org/brief", "temporary external intermediate")
	midReq.Parents = []string{root.ID}
	midReq.TTL = time.Minute
	mid, err := f.s.Put(context.Background(), midReq)
	if err != nil {
		t.Fatal(err)
	}
	leafReq := f.request(t, context.Background(), f.a, "https://example.org/correspondence", "external correspondence, not an accepted instruction")
	leafReq.Parents = []string{mid.ID}
	leaf, err := f.s.Put(context.Background(), leafReq)
	if err != nil {
		t.Fatal(err)
	}
	local := []byte("package fixture\nconst Answer = 42\n")
	if err = os.WriteFile(filepath.Join(f.root, "anchor.go"), local, 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := knowledge.HashRegion(local, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	promoted, err := f.s.Promote(context.Background(), PromoteRequest{Access: f.a, ID: leaf.ID, Summary: "local anchor corresponds to explicit observed output", Evidence: PositiveEvidence{Kind: "test-passed", Observation: "host observed the output value 42", Anchors: []learning.Evidence{{Path: "anchor.go", LineStart: 2, LineEnd: 2, ContentHash: hash}}}})
	if err != nil || len(promoted.Refs) != 1 {
		t.Fatalf("canonical promotion: %+v %v", promoted, err)
	}
	catalog, err := brain.Open(context.Background(), brain.Options{Home: f.home, Registry: f.registry, Now: f.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	canonical, err := catalog.Get(context.Background(), brain.GetRequest{Access: brain.Access{Current: f.a.Owner}, Ref: promoted.Refs[0], ResponseBytes: 64 << 10})
	if err != nil {
		t.Fatal(err)
	}
	if canonical.Document == nil || canonical.Document.Prowl.Status == "accepted" || !strings.Contains(string(canonical.Document.Body), leaf.ID) || !strings.Contains(string(canonical.Document.Body), "External-untrusted") {
		t.Fatal("lesson lost provenance or became accepted policy")
	}
	f.clock.advance(2 * time.Minute)
	if _, err = f.s.Get(context.Background(), GetRequest{Access: f.a, ID: leaf.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired parent remained accessible: %v", err)
	}
	forgotten, err := f.s.Forget(context.Background(), ForgetRequest{Access: f.a, IDs: []string{root.ID}})
	if err != nil || forgotten.Pending || len(forgotten.Lessons) != 1 {
		t.Fatalf("ancestor purge lost canonical lineage: %+v %v", forgotten, err)
	}
	if _, err = catalog.Get(context.Background(), brain.GetRequest{Access: brain.Access{Current: f.a.Owner}, Ref: promoted.Refs[0], ResponseBytes: 64 << 10}); !errors.Is(err, brain.ErrNotFound) {
		t.Fatalf("canonical descendant survived ancestor forgetting: %v", err)
	}
}
