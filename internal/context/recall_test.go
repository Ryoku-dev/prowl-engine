package context

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/store"
)

type recallEmbedder struct {
	identity string
	fail     bool
}

func (model *recallEmbedder) EmbedModelID() string { return model.identity }
func (model *recallEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if model.fail {
		return nil, errors.New("model unavailable")
	}
	out := make([][]float32, len(texts))
	for i, text := range texts {
		if strings.Contains(text, "bounded storage") || strings.Contains(text, "Evict") {
			out[i] = []float32{1, 0}
		} else {
			out[i] = []float32{0, 1}
		}
	}
	return out, ctx.Err()
}

func knowledgeFixture(t *testing.T) (*Service, *knowledge.Repository) {
	t.Helper()
	root := t.TempDir()
	database, err := store.Open(filepath.Join(root, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	repo := knowledge.NewRepository(filepath.Join(root, "knowledge"), okfv01.Codec{})
	if err := repo.Init(); err != nil {
		t.Fatal(err)
	}
	writeKnowledge(t, repo, "cache.md", "cache-policy", "Cache policy", "Evict records beyond capacity to keep the cache small.")
	writeKnowledge(t, repo, "network.md", "network-policy", "Network policy", "HTTPS connections authenticate the remote endpoint.")
	return &Service{Store: database, Knowledge: repo, Root: root}, repo
}
func writeKnowledge(t *testing.T, repo *knowledge.Repository, path, id, title, body string) {
	t.Helper()
	doc, err := (okfv01.Codec{}).Parse(path, []byte("---\ntype: Decision\ntitle: "+title+"\nprowl:\n  id: "+id+"\n  confidence: verified\n---\n"+body+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Write(doc); err != nil {
		t.Fatal(err)
	}
}

func TestInlineKnowledgeHasUsefulCompactContent(t *testing.T) {
	service, _ := knowledgeFixture(t)
	packet, err := service.Search(Request{Question: "cache capacity", Mode: ModeCompact, BudgetTokens: 1000})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range packet.Items {
		if item.ID == "concept:cache-policy" {
			found = true
			if !strings.Contains(item.Summary+"\n"+item.Content, "Evict records") {
				t.Fatalf("empty compact decision: %+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("decision not recalled: %+v", packet)
	}
}

func TestKnowledgeSemanticRecallCachesByTextAndModelIdentity(t *testing.T) {
	service, repo := knowledgeFixture(t)
	model := &recallEmbedder{identity: "test-companion-v1"}
	service.KnowledgeEmbedder = model
	first, err := service.SyncKnowledge(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if first.Embedded < 2 {
		t.Fatalf("not embedded: %+v", first)
	}
	unchanged, err := service.SyncKnowledge(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Embedded != 0 || unchanged.Updated != 0 {
		t.Fatalf("unchanged notes recomputed: %+v", unchanged)
	}
	packet, err := service.Search(Request{Question: "bounded storage", Mode: ModeCompact, BudgetTokens: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(packet.Items) == 0 || packet.Items[0].ID != "concept:cache-policy" {
		t.Fatalf("paraphrased memory miss: %+v", packet)
	}
	writeKnowledge(t, repo, "cache.md", "cache-policy", "Cache policy", "Evict records after the configured capacity is reached.")
	changed, err := service.SyncKnowledge(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if changed.Embedded != 1 {
		t.Fatalf("changed note not selectively re-embedded: %+v", changed)
	}
	model.identity = "test-companion-v2"
	newModel, err := service.SyncKnowledge(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if newModel.Embedded != newModel.Documents {
		t.Fatalf("old model vectors reused: %+v", newModel)
	}
	model.fail = true
	packet, err = service.Search(Request{Question: "cache capacity", Mode: ModeCompact, BudgetTokens: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(packet.Items) == 0 || packet.Items[0].ID != "concept:cache-policy" {
		t.Fatalf("lexical fallback lost useful knowledge: %+v", packet)
	}
}
