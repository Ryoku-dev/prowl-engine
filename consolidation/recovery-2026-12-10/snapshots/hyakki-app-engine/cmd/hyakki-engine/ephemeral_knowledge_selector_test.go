package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestEphemeralKnowledgePathSelectorDisambiguatesIDCollision(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, ".prowl", "knowledge")
	if err := os.MkdirAll(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"first.md":  "---\ntype: Note\ntitle: First\nprowl:\n  id: second.md\n---\nFirst body.\n",
		"second.md": "---\ntype: Note\ntitle: Second\nprowl:\n  id: second\n---\nSecond body.\n",
	} {
		if err := os.WriteFile(filepath.Join(bundle, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runEphemeral(context.Background(), request{Root: root, Operation: "knowledge-show", Query: "second.md"}); err == nil {
		t.Fatal("ambiguous unqualified query was accepted")
	}
	result, err := runEphemeral(context.Background(), request{Root: root, Operation: "knowledge-show", Query: "path:second.md"})
	if err != nil || !bytes.Contains(result.Result, []byte("Second body.")) || bytes.Contains(result.Result, []byte("First body.")) {
		t.Fatalf("explicit path selector did not isolate document: %s %v", result.Result, err)
	}
}
