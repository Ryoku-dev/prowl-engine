package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestEphemeralProposalListDoesNotHideMissingBundle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pinned directory locks unsupported")
	}
	root := t.TempDir()
	inbox := filepath.Join(root, ".prowl", "proposals", "existing")
	if err := os.MkdirAll(inbox, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inbox, "proposal.json"), []byte(`{"id":"existing","status":"proposed"}`), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := runEphemeral(context.Background(), request{Root: root, Operation: "knowledge-proposals"})
	if err == nil {
		t.Fatalf("existing inbox was silently reported empty: %s", result.Result)
	}
}
