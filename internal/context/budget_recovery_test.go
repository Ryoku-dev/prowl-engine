package context

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestTightReplyKeepsEvidenceAheadOfRecoveryBookkeeping(t *testing.T) {
	packet := Packet{SchemaVersion: PacketSchemaVersion, Summary: "Selected useful evidence.", Omitted: map[string]int{}, Next: []string{}}
	for i := 0; i < 9; i++ {
		packet.Items = append(packet.Items, Item{ID: fmt.Sprintf("source:%s.%064d", strings.Repeat("c291cmNl", 8), i), Kind: "source", Title: "service.ts", Summary: strings.Repeat("Useful source evidence. ", 8), Citations: []Citation{{Path: "service.ts", LineStart: i + 1, LineEnd: i + 1}}})
	}
	first := packet.Items[0].ID
	raw, err := EncodeBounded(&packet, ResponseBudget{Bytes: 1800}, JSONEncoder)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Packet
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Items) == 0 || decoded.Items[0].ID != first || len(decoded.OmittedIDs) == 0 || decoded.Omitted["recovery_ids"] == 0 || len(raw) > 1800 {
		t.Fatalf("recovery bookkeeping displaced useful evidence: %s", raw)
	}
}
