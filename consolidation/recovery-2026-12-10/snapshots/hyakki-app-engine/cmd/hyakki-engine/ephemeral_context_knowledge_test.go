package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestEphemeralContextIncludesOnlyProjectKnowledge(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, ".prowl", "knowledge")
	if err := os.MkdirAll(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\nconst Lantern = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	doc := "---\ntype: Note\ntitle: Lantern policy\ndescription: Lantern architecture decision\nprowl:\n  id: lantern\n---\nLantern project knowledge.\n"
	if err := os.WriteFile(filepath.Join(bundle, "lantern.md"), []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := runEphemeral(context.Background(), request{Root: root, Operation: "context", Query: "Lantern architecture"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(result.Result, []byte("Lantern policy")) || !bytes.Contains(result.Result, []byte("project-local knowledge only")) || !bytes.Contains(result.Result, []byte(".prowl/knowledge/lantern.md")) {
		t.Fatalf("project knowledge absent or unlabelled: %s", result.Result)
	}
}

func TestEphemeralContextRejectsKnowledgeOutsideProject(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\nconst Lantern = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".prowl"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("---\ntype: Note\ntitle: Secret Lantern\n---\nPrivate.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".prowl", "knowledge")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	result, err := runEphemeral(context.Background(), request{Root: root, Operation: "context", Query: "Lantern"})
	if err == nil || bytes.Contains(result.Result, []byte("Secret Lantern")) {
		t.Fatalf("outside knowledge exposed: %s %v", result.Result, err)
	}
}
