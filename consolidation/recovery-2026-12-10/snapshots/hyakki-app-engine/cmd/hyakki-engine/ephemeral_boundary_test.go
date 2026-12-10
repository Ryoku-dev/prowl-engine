package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestEphemeralProcessDoesNotIndexSymlinksOutsideProject(t *testing.T) {
	root, outside, temp := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "source.ts"), []byte("export const PublicLantern = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.ts")
	if err := os.WriteFile(secret, []byte("export const OutsideOrchid = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "external.ts")); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}
	input, err := json.Marshal(request{Root: root, Operation: "find", Query: "OutsideOrchid"})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestEphemeralProcessHelper$")
	cmd.Env = append(os.Environ(), "HYAKKI_EPHEMERAL_TEST=1", "TMPDIR="+temp)
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.CombinedOutput()
	if err != nil || bytes.Contains(output, []byte("OutsideOrchid")) {
		t.Fatalf("ephemeral index followed a source symlink outside the project: %s, %v", output, err)
	}
}

func TestEphemeralRejectsOptionsThatRequireDurableOrDifferentOperations(t *testing.T) {
	features := []string{"feature"}
	for name, req := range map[string]request{
		"reference cursor":       {Operation: "find", ReferenceCursor: "cursor"},
		"reference offset":       {Operation: "find", ReferenceOffset: 2},
		"reference generation":   {Operation: "find", ReferenceGeneration: "generation"},
		"reference limit":        {Operation: "find", ReferenceLimit: 1},
		"cargo features":         {Operation: "find", CargoFeatures: &features},
		"cargo package features": {Operation: "find", CargoPackageFeatures: map[string][]string{"Cargo.toml": {"feature"}}},
		"rust cfg":               {Operation: "find", RustCfg: &features},
		"review":                 {Operation: "find", Review: &reviewInput{Commit: "HEAD"}},
		"review report":          {Operation: "find", Report: json.RawMessage(`{}`)},
		"knowledge proposal":     {Operation: "find", Proposal: &proposalInput{Target: "note.md"}},
		"knowledge decision":     {Operation: "find", Decision: &decisionInput{ID: "id"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := runEphemeral(context.Background(), req)
			if err == nil || err.Error() != "options require a supported operation with persistent code intelligence state" {
				t.Fatalf("expected options to be rejected before project access, got %v", err)
			}
		})
	}
}

func TestEphemeralProjectKnowledgeIsScoped(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, ".prowl", "knowledge")
	if err := os.MkdirAll(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "note.md"), []byte("---\ntype: Note\ntitle: Local\nprowl:\n  id: local\n---\nLocal body.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"knowledge-list", "knowledge-show"} {
		result, err := runEphemeral(context.Background(), request{Root: root, Operation: operation, Query: "local"})
		if err != nil || !bytes.Contains(result.Result, []byte("project-local-only")) || !bytes.Contains(result.Result, []byte("Local")) {
			t.Fatalf("%s: %s %v", operation, result.Result, err)
		}
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("---\ntype: Note\ntitle: Secret\n---\nPrivate.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(bundle, bundle+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, bundle); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	result, err := runEphemeral(context.Background(), request{Root: root, Operation: "knowledge-list"})
	if err == nil || bytes.Contains(result.Result, []byte("Secret")) {
		t.Fatalf("outside knowledge exposed: %s %v", result.Result, err)
	}
}
