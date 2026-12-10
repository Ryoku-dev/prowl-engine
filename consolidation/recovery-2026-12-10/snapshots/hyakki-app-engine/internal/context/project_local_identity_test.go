package context

import (
	"testing"

	"github.com/neur0map/prowl/internal/knowledge"
)

func TestProjectLocalKnowledgeDocumentsKeepDistinctIdentities(t *testing.T) {
	service := Service{ProjectLocalKnowledge: []*knowledge.Document{
		{Path: "first.md", Type: "Note", Title: "Lantern first", Prowl: knowledge.Metadata{ID: "same"}},
		{Path: "second.md", Type: "Note", Title: "Lantern second", Prowl: knowledge.Metadata{ID: "same"}},
	}}
	candidates, err := service.knowledgeCandidates("Lantern")
	if err != nil || len(candidates) != 2 {
		t.Fatalf("knowledge candidates: %+v, %v", candidates, err)
	}
	if candidates[0].ID == candidates[1].ID || candidates[0].DetailResource == candidates[1].DetailResource {
		t.Fatalf("different documents have the same identity: %+v", candidates)
	}
	packet, err := Pack(Request{Question: "Lantern", Mode: ModeCompact}, candidates, nil)
	if err != nil || len(packet.Items) != 2 {
		t.Fatalf("one document was discarded as duplicate: %+v, %v", packet, err)
	}
}
