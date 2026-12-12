package context

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

type cachedResearchFixture struct {
	hits  []ResearchHit
	calls int
}

func (f *cachedResearchFixture) Search(context.Context, string, int) ([]ResearchHit, bool, error) {
	f.calls++
	return f.hits, false, nil
}
func (f *cachedResearchFixture) Get(_ context.Context, ref string) (ResearchHit, bool, error) {
	for _, hit := range f.hits {
		if hit.Ref == ref {
			return hit, true, nil
		}
	}
	return ResearchHit{}, false, nil
}

type rejectExternalReranker struct{ t *testing.T }

func (r rejectExternalReranker) Scores(_ string, candidates []Candidate) (map[string]float64, error) {
	for _, candidate := range candidates {
		if candidate.Kind == "research" {
			r.t.Fatal("external text supplied to model reranker")
		}
	}
	return nil, nil
}

func TestCachedResearchStaysSeparateAndWholeBudgeted(t *testing.T) {
	db, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fixture := &cachedResearchFixture{}
	for i := range 4 {
		fixture.hits = append(fixture.hits, ResearchHit{Ref: fmt.Sprintf("research:v1/p/w/s/%064d", i), URI: "https://example.org/observation", Title: "external finding", Snippet: strings.Repeat("untrusted ", 50), Hash: strings.Repeat("a", 64), Offset: 7, End: 507})
	}
	service := Service{Store: db, Research: fixture, Reranker: rejectExternalReranker{t}}
	packet, err := service.SearchContext(context.Background(), Request{Question: "finding", BudgetBytes: 4096, Mode: ModeCompact})
	if err != nil {
		t.Fatal(err)
	}
	if len(packet.Items) == 0 {
		t.Fatal("scoped cached evidence disappeared")
	}
	if packet.Budget.EstimatedBytes > 1024 {
		t.Fatalf("research exceeded quarter budget: %d", packet.Budget.EstimatedBytes)
	}
	for _, item := range packet.Items {
		if item.Kind != "research" || !strings.Contains(item.Summary, "untrusted") || item.Citations[0].ByteOffset != 7 || item.Citations[0].ByteEnd != 507 || item.Citations[0].ContentHash != strings.Repeat("a", 64) {
			t.Fatalf("lost exact recovery/trust: %+v", item)
		}
	}
	raw, err := EncodeBounded(&packet, ResponseBudget{Bytes: 1600}, JSONEncoder)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 1600 {
		t.Fatalf("whole response exceeded cap: %d", len(raw))
	}
	for _, item := range packet.Items {
		if len(item.Citations) != 1 || item.Citations[0].URI != item.ID {
			t.Fatalf("partial recovery citation: %+v", item)
		}
	}
}

func TestCachedResearchNeverDisplacesLocalEvidence(t *testing.T) {
	external := researchCandidate(ResearchHit{Ref: "research:v1/p/w/s/id", Title: "outside", Snippet: strings.Repeat("external ", 40)})
	external.DirectMatch = true
	local := Candidate{Item: Item{ID: "local", Kind: "source", Title: "local.go", Summary: "func Local()", Confidence: 1}, FullContent: "func Local() {}"}
	packet, err := Pack(Request{Question: "Local", BudgetBytes: 700, Mode: ModeCompact}, []Candidate{external, local}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(packet.Items) == 0 || packet.Items[0].ID != "local" {
		t.Fatalf("external evidence displaced code: %+v", packet.Items)
	}
	fixture := &cachedResearchFixture{hits: []ResearchHit{{Ref: "research:v1/p/w/s/id"}}}
	service := Service{Research: fixture, IgnoreAutomatic: true}
	if hits, _, err := service.researchCandidates(context.Background(), Request{Question: "Local"}); err != nil || len(hits) != 0 || fixture.calls != 0 {
		t.Fatalf("automatic opt-out leaked cached research: %v %v", hits, err)
	}
}
