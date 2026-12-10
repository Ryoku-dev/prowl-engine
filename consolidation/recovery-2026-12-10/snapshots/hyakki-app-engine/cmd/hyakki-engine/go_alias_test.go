package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerFindGoTypeAlias(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "alias.go"), []byte("package demo\ntype CacheLimit = int\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	res, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "CacheLimit"})
	if err != nil {
		t.Fatal(err)
	}
	var hits []struct{ Name, Kind, File string }
	if err := json.Unmarshal(res.Result, &hits); err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		if h.Name == "CacheLimit" && h.Kind == "type" && h.File == "alias.go" {
			return
		}
	}
	t.Fatalf("missing Go type alias: %s", res.Result)
}
