package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestEphemeralKnowledgeProposalLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pinned directory locking unsupported")
	}
	root := t.TempDir()
	ctx := context.Background()
	run := func(req request) map[string]json.RawMessage {
		t.Helper()
		req.Root = root
		result, err := runEphemeral(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", req.Operation, err)
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(result.Result, &body); err != nil {
			t.Fatal(err)
		}
		if string(body["scope"]) != `"project-local-only"` {
			t.Fatalf("scope: %s", result.Result)
		}
		return body
	}
	run(request{Operation: "knowledge-proposals"})
	if _, err := os.Stat(filepath.Join(root, ".prowl")); !os.IsNotExist(err) {
		t.Fatalf("read created state: %v", err)
	}
	draft := run(request{Operation: "knowledge-propose", Proposal: &proposalInput{Target: "note.md", Candidate: "---\ntype: Note\ntitle: Test\n---\nBody.\n"}})
	var proposal struct {
		ID string `json:"id"`
	}
	var version string
	if err := json.Unmarshal(draft["proposal"], &proposal); err != nil || proposal.ID == "" {
		t.Fatalf("proposal: %s %v", draft["proposal"], err)
	}
	if err := json.Unmarshal(draft["version"], &version); err != nil || version == "" {
		t.Fatalf("version %s %v", draft["version"], err)
	}
	run(request{Operation: "knowledge-proposals"})
	run(request{Operation: "knowledge-proposal-show", Query: proposal.ID})
	decision := &decisionInput{ID: proposal.ID, Action: "accept", Version: version, IdempotencyKey: "test-key"}
	run(request{Operation: "knowledge-decide", Decision: decision})
	replay := run(request{Operation: "knowledge-decide", Decision: decision})
	if string(replay["idempotent"]) != "true" {
		t.Fatalf("not idempotent: %s", replay["idempotent"])
	}
	result, err := os.ReadFile(filepath.Join(root, ".prowl", "knowledge", "note.md"))
	if err != nil || len(result) == 0 {
		t.Fatalf("missing accepted document: %v", err)
	}
}

func TestEphemeralKnowledgeProposeRejectsOutsideSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pinned directory locking unsupported")
	}
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".prowl")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	_, err := runEphemeral(context.Background(), request{Root: root, Operation: "knowledge-propose", Proposal: &proposalInput{Target: "note.md", Candidate: "---\ntype: Note\ntitle: Test\n---\nBody.\n"}})
	if err == nil {
		t.Fatal("followed outside symlink")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("outside modified %v: %v", entries, err)
	}
}
