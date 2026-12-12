package context

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	indexquery "github.com/neur0map/prowl/internal/query"
)

func structuralDefinition(truncated bool) indexquery.Definition {
	signature := "func Recover(\n    owner Owner,\n    evidence []Citation,\n) (Packet, error)"
	return indexquery.Definition{Name: "Recover", File: "recovery.go", LineStart: 7, LineEnd: 512, Signature: signature, Code: signature + " {\n" + strings.Repeat("    preserveEvidence()\n", 240) + "    return packet, nil\n}", Truncated: truncated}
}

func TestStructureCompactKeepsCompleteSignatureAndRecovery(t *testing.T) {
	definition := structuralDefinition(false)
	candidate := namedDefinitionCandidate(definition, nil)
	for _, mode := range []Mode{ModeCompact, ModeStandard, ModeFull} {
		packet, err := Pack(Request{Mode: mode, BudgetBytes: 512}, []Candidate{candidate}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(packet.Items) != 1 {
			t.Fatalf("small budget lost useful signature in %s: %+v", mode, packet)
		}
		item := packet.Items[0]
		if item.Summary != definition.Signature || item.Content != sourceSynopsisLabel {
			t.Fatalf("signature clipped or body misrepresented: %+v", item)
		}
		hash := sha256.Sum256([]byte(definition.Code))
		if len(item.Citations) != 1 || item.Citations[0].LineStart != 7 || item.Citations[0].LineEnd != 512 || item.Citations[0].ContentHash != hex.EncodeToString(hash[:]) {
			t.Fatalf("lost exact recovery evidence: %+v", item.Citations)
		}
		if packet.Omitted["definition_body"] != 1 || !strings.Contains(strings.Join(packet.Next, "\n"), "recovery.go:7-512") {
			t.Fatalf("body omission is not recoverable: %+v", packet)
		}
	}
	full, err := Pack(Request{Mode: ModeFull, BudgetBytes: 16384}, []Candidate{candidate}, nil)
	if err != nil || len(full.Items) != 1 || full.Items[0].Content != definition.Code || full.Omitted["definition_body"] != 0 {
		t.Fatalf("full recovery changed a structural unit: %+v %v", full, err)
	}
}

func TestStructureUpstreamTruncationRetainsHonestSignatureHit(t *testing.T) {
	definition := structuralDefinition(true)
	candidate := namedDefinitionCandidate(definition, nil)
	packet, err := Pack(Request{Mode: ModeFull, BudgetBytes: 16384}, []Candidate{candidate}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(packet.Items) != 1 || packet.Items[0].Summary != definition.Signature || packet.Items[0].Content != sourceSynopsisLabel {
		t.Fatalf("incomplete definition lost signature or appeared complete: %+v", packet)
	}
	citation := packet.Items[0].Citations[0]
	if packet.Omitted["incomplete_structure"] != 1 || citation.HashLineEnd != definition.LineStart+strings.Count(definition.Code, "\n") || citation.LineEnd != 512 {
		t.Fatalf("upstream excerpt hash incorrectly claimed full body: %+v %+v", packet.Omitted, citation)
	}
}

func TestStructureStableRenderingPreservesCitationOrder(t *testing.T) {
	candidate := namedDefinitionCandidate(structuralDefinition(false), nil)
	candidate.Citations = append(candidate.Citations, Citation{URI: "prowl://recovery/second", Path: "z.go", LineStart: 20, LineEnd: 21}, Citation{URI: "prowl://recovery/third", Path: "a.go", LineStart: 1, LineEnd: 2})
	request := Request{Question: "recover", Mode: ModeCompact, BudgetBytes: 512}
	first, err := Pack(request, []Candidate{candidate}, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Pack(request, []Candidate{candidate}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := MarshalCanonicalProjection(first)
	if err != nil {
		t.Fatal(err)
	}
	b, err := MarshalCanonicalProjection(second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatalf("unchanged evidence rendered differently:\n%s\n%s", a, b)
	}
	citations := second.Items[0].Citations
	if citations[1].Path != "z.go" || citations[2].Path != "a.go" || citations[1].ContentHash != "" {
		t.Fatal("semantic citation order changed or a foreign citation inherited the wrong hash")
	}
}

func TestStructureWireBudgetKeepsSignatureOrRecoverableWholeOmission(t *testing.T) {
	definition := structuralDefinition(false)
	packet, err := Pack(Request{Mode: ModeFull, BudgetBytes: 16384}, []Candidate{namedDefinitionCandidate(definition, nil)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EncodeBounded(&packet, ResponseBudget{Bytes: 1600}, JSONEncoder)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 1600 {
		t.Fatal("wire budget exceeded")
	}
	if len(packet.Items) == 1 {
		if packet.Items[0].Summary != definition.Signature || packet.Items[0].Content != sourceSynopsisLabel || packet.Items[0].Citations[0].LineEnd != 512 {
			t.Fatalf("wire reduction damaged required signature/recovery: %+v", packet.Items[0])
		}
	} else if len(packet.OmittedIDs) != 1 || packet.Omitted["response_budget"] != 1 {
		t.Fatalf("whole omission not recoverable: %+v", packet)
	}
}

func TestStructureCompleteDeclarationDoesNotInventBodyOmission(t *testing.T) {
	definition := indexquery.Definition{Name: "Read", File: "reader.go", LineStart: 4, LineEnd: 4, Signature: "Read(path string) ([]byte, error)", Code: "Read(path string) ([]byte, error)"}
	packet, err := Pack(Request{Mode: ModeCompact, BudgetBytes: 64}, []Candidate{namedDefinitionCandidate(definition, nil)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(packet.Items) != 1 || packet.Items[0].Summary != definition.Signature || packet.Omitted["definition_body"] != 0 || packet.Omitted["budget"] != 0 {
		t.Fatalf("complete declaration lost to an invented omission label: %+v", packet)
	}
}
