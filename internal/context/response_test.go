package context

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestEncodedBudgetIncludesEnvelopeAndKeepsWholeCitations(t *testing.T) {
	packet := Packet{SchemaVersion: PacketSchemaVersion, Summary: "Two cited results", Items: []Item{{ID: "first", Kind: "source", Title: "unicode.go", Summary: "A useful finding", Content: strings.Repeat("🌱", 1000), Citations: []Citation{{Path: "unicode.go", LineStart: 12, LineEnd: 25}}, DetailResource: "prowl://source/first"}, {ID: "second", Kind: "source", Title: "second.go", Summary: "Another finding", Content: strings.Repeat("second", 500), Citations: []Citation{{Path: "second.go", LineStart: 30, LineEnd: 40}}}}, Omitted: map[string]int{}, Next: []string{}}
	raw, err := EncodeBounded(&packet, ResponseBudget{Bytes: 1400}, JSONEncoder)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 1400 || packet.Budget.ResponseBytes != len(raw) {
		t.Fatalf("wire=%d report=%d", len(raw), packet.Budget.ResponseBytes)
	}
	var decoded Packet
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Omitted["response_detail"]+decoded.Omitted["response_budget"] == 0 {
		t.Fatal("loss of source bodies was not disclosed")
	}
	for _, item := range decoded.Items {
		if len(item.Citations) != 1 || item.Citations[0].LineStart == 0 || item.Citations[0].LineEnd == 0 {
			t.Fatalf("citation damaged: %+v", item)
		}
	}
	if _, err := EncodeBounded(&packet, ResponseBudget{Bytes: 1}, JSONEncoder); err == nil {
		t.Fatal("metadata-only budget was silently exceeded")
	}
}

func TestWholeItemReductionKeepsEncodedSummaryTruthful(t *testing.T) {
	packet := Packet{SchemaVersion: PacketSchemaVersion, Summary: "Selected 12 context items.", Omitted: map[string]int{}, Next: []string{}}
	for i := 0; i < 12; i++ {
		packet.Items = append(packet.Items, Item{ID: fmt.Sprintf("source-%d", i), Kind: "source", Title: "candidate.go", Summary: strings.Repeat("bounded evidence ", 12), Citations: []Citation{{Path: "candidate.go", LineStart: i + 1, LineEnd: i + 1}}})
	}
	raw, err := EncodeBounded(&packet, ResponseBudget{Bytes: 1700}, JSONEncoder)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Packet
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Omitted["response_budget"] == 0 || !strings.HasPrefix(decoded.Summary, fmt.Sprintf("Selected %d context item(s)", len(decoded.Items))) {
		t.Fatalf("summary misreports retained evidence: %s", raw)
	}
}

func TestResponseTokenLimitCoversEncodedMetadata(t *testing.T) {
	packet := Packet{SchemaVersion: PacketSchemaVersion, Summary: "A result", Items: []Item{{ID: "one", Title: "one.go", Content: strings.Repeat("payload ", 1000)}}, Omitted: map[string]int{}, Next: []string{}}
	raw, err := EncodeBounded(&packet, ResponseBudget{Tokens: 300}, JSONEncoder)
	if err != nil {
		t.Fatal(err)
	}
	if (ByteQuarterEstimator{}).Tokens(string(raw)) > 300 {
		t.Fatalf("estimated wire tokens exceed limit: %d bytes", len(raw))
	}
	if packet.Budget.ResponseEstimatedTokens != (ByteQuarterEstimator{}).Tokens(string(raw)) {
		t.Fatal("token report excludes response envelope")
	}
}

func TestPinnedSourceContinuationRejectsChangedEvidence(t *testing.T) {
	database, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	fileID, err := database.UpsertFile(store.File{RelPath: "alpha.go", Lang: "go", Hash: "old", Size: 20, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	put := func(text string) {
		t.Helper()
		if err := database.ReplaceFileGraph(fileID, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: text}}); err != nil {
			t.Fatal(err)
		}
	}
	put("const Alpha = 1\n")
	service := Service{Store: database, Root: t.TempDir()}
	request := Request{Question: "Alpha", Mode: ModeStandard, BudgetTokens: 1000}
	first, err := service.Search(request)
	if err != nil {
		t.Fatal(err)
	}
	again, err := service.Search(request)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) == 0 || first.PacketID != again.PacketID {
		t.Fatalf("unstable unchanged packet: %+v / %+v", first, again)
	}
	full, err := service.Get(Request{IDs: []string{first.Items[0].ID}, Mode: ModeFull, BudgetBytes: 8192})
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Items) != 1 || !strings.Contains(full.Items[0].Content, "Alpha = 1") {
		t.Fatalf("recovery=%+v", full)
	}
	put("const Alpha = 2\n")
	stale, err := service.Get(Request{IDs: []string{first.Items[0].ID}, Mode: ModeStandard, BudgetTokens: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if len(stale.Items) != 0 || stale.Omitted["stale"] != 1 {
		t.Fatalf("changed source reused old handle: %+v", stale)
	}
}

func TestBatchUsesOneGuardAndReferencesDisplayedEvidence(t *testing.T) {
	database, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	fileID, err := database.UpsertFile(store.File{RelPath: "alpha.go", Lang: "go", Hash: "same", Size: 20, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.ReplaceFileGraph(fileID, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "const Alpha = 1\n"}}); err != nil {
		t.Fatal(err)
	}
	acquired, released := 0, 0
	service := Service{Store: database, Root: t.TempDir(), ReadGuard: func(context.Context) (func(), error) { acquired++; return func() { released++ }, nil }}
	requests := []Request{{Question: "Alpha", Mode: ModeStandard, BudgetTokens: 500}, {Question: "Alpha", Mode: ModeStandard, BudgetTokens: 500}}
	packets, err := service.Batch(context.Background(), requests)
	if err != nil {
		t.Fatal(err)
	}
	if acquired != 1 || released != 1 {
		t.Fatalf("guards=%d/%d", acquired, released)
	}
	result, raw, err := EncodeBatch(packets, ResponseBudget{Bytes: 5000}, JSONValueEncoder)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 5000 || result.ResponseBytes != len(raw) {
		t.Fatalf("batch budget=%d/%d", len(raw), result.ResponseBytes)
	}
	if len(result.Packets) != 2 || len(result.Packets[0].Items) != 1 || len(result.Packets[1].Items) != 1 || result.Packets[1].Items[0].Kind != "reference" || result.Packets[1].Items[0].ID != result.Packets[0].Items[0].ID {
		t.Fatalf("deduplication=%+v", result)
	}
	if _, err := service.Batch(context.Background(), []Request{{Question: "Alpha", IDs: []string{"one"}}}); err == nil {
		t.Fatal("ambiguous batch read accepted")
	}
}
