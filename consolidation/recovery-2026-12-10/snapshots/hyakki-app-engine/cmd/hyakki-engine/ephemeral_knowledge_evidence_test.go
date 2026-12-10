package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestEphemeralKnowledgeShowIncludesUnverifiedEvidence(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, ".prowl", "knowledge")
	if err := os.MkdirAll(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	document := "---\ntype: Decision\ntitle: Durable\nprowl:\n  id: decision\n  anchors:\n    - path: src/a.go\n      line_start: 4\n      content_hash: sha256:abc\n---\nA claim.\n"
	if err := os.WriteFile(filepath.Join(bundle, "note.md"), []byte(document), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := runEphemeral(context.Background(), request{Root: root, Operation: "knowledge-show", Query: "decision"})
	if err != nil {
		t.Fatal(err)
	}
	var actual struct {
		Scope     string `json:"scope"`
		Documents []struct {
			Type      string `json:"type"`
			Freshness string `json:"freshness"`
			Anchors   []struct {
				Path        string
				LineStart   int
				ContentHash string
			} `json:"anchors"`
		} `json:"documents"`
	}
	if err := json.Unmarshal(result.Result, &actual); err != nil {
		t.Fatal(err)
	}
	if actual.Scope != "project-local-only" || len(actual.Documents) != 1 || actual.Documents[0].Type != "Decision" || actual.Documents[0].Freshness != "unverified" || len(actual.Documents[0].Anchors) != 1 || actual.Documents[0].Anchors[0].Path != "src/a.go" || actual.Documents[0].Anchors[0].LineStart != 4 || actual.Documents[0].Anchors[0].ContentHash != "sha256:abc" {
		t.Fatalf("source evidence missing or presented as verified: %s", result.Result)
	}
}
